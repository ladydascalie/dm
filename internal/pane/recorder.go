package pane

import (
	"slices"

	"dm/internal/vt"
)

// Recorder builds a pane's record stream from the VT the pane already runs. It
// taps the grid for the rows that leave and, after each publish, settles what
// the write did to the rest: the modes, the rows rewritten in place and the
// cursor.
//
// Records queue as encoded JSON until the caller takes them. The zero value is
// not usable; NewRecorder is.
type Recorder struct {
	term *vt.Term

	seq uint64
	// styles is every entry the table has ever held, so a span index means the
	// same thing for the life of the stream. added holds the entries no styles
	// record has carried yet.
	styles []StyleEntry
	index  map[StyleEntry]int
	added  []StyleEntry
	// announced is true once a styles record has carried the table. The first
	// one carries it whole, index 0 included, so a client that joins the stream
	// at its start knows every entry it will be told to draw.
	announced bool

	out [][]byte

	// entries mirrors the visible rows: the log's current record for each row,
	// nil for a row the log does not hold. It shifts with the grid.
	entries []*entry
	// attached says the grid's tap is this recorder. A second subscriber must
	// not clear the mirror a live stream is keeping.
	attached bool

	// The modes as the client last heard them.
	alt, mouse, paste bool

	// The coalesced heartbeat: the last cursor a record carried, whether a
	// newer one waits, and the last picture sent while the alternate screen was
	// on.
	cur        cursorState
	curSet     bool
	curPending bool
	frame      string
	frameCut   bool
	frameSet   bool
}

// NewRecorder returns a recorder for term, attached to its grid. A caller that
// hands a recorder to a pane still calls Attach when the first subscriber
// arrives: the pane, not this constructor, is where "a record subscriber exists"
// turns into a tap on the grid.
func NewRecorder(term *vt.Term) *Recorder {
	r := &Recorder{term: term, index: map[StyleEntry]int{}}
	// Index 0 is the default style: a span that names it asks for the client's
	// own colours.
	def := styleEntry(vt.DefaultStyle())
	r.styles = []StyleEntry{def}
	r.index[def] = 0
	term.Grid().SetTap(r)
	r.attached = true
	return r
}

// Attach puts the recorder on the grid. A recorder that is already attached is
// left alone, mirror included: a second subscriber joins the stream a live
// recorder is keeping, and clearing the mirror would repeat every visible row in
// the log. One that was detached has a stale mirror, so the next Sync reads the
// screen fresh.
func (r *Recorder) Attach() {
	if r == nil || r.attached {
		return
	}
	r.term.Grid().SetTap(r)
	r.attached = true
	r.entries = nil
}

// Detach takes the recorder off the grid: no tap runs, so a pane nobody watches
// for records does no record work. A recorder that is already off is unchanged.
// What the stream held is dropped, because a subscriber that arrives later
// starts from the visible screen and is told so by its first lines record.
func (r *Recorder) Detach() {
	if r == nil || !r.attached {
		return
	}
	r.term.Grid().SetTap(nil)
	r.attached = false
	r.entries = nil
	r.out = nil
}

// Take returns the records built since the last call, in order, and empties the
// queue. A caller that never takes leaves the queue to its bound, which then
// says so with a drop.
func (r *Recorder) Take() [][]byte {
	if r == nil {
		return nil
	}
	out := r.out
	r.out = nil
	return out
}

// Subscribe queues what a subscriber needs before the stream continues: the
// whole style table, the modes, the visible screen and the cursor.
func (r *Recorder) Subscribe() {
	if r == nil {
		return
	}
	r.emitTable()
	alt, mouse, paste := modeInfo(r.term.Grid().Modes())
	r.alt, r.mouse, r.paste = alt, mouse, paste
	r.emitMode(alt, mouse, paste)
	if alt {
		r.emitScreen(true)
	} else {
		r.emitLines()
	}
	// A subscriber that arrives draws the cursor now, not on the next
	// heartbeat, even when it sits where the last subscriber left it.
	r.curSet, r.curPending = false, false
	r.noteCursor()
	r.emitCursor()
}

// Sync settles what the write since the last call did: the tap has already
// queued the rows that left and the lines a feed committed, so this covers the
// modes, the rows rewritten in place and the cursor. The pane calls it after
// every publish, with the pane lock held.
func (r *Recorder) Sync() {
	if r == nil {
		return
	}
	r.syncMode()
	if !r.alt {
		r.syncRows()
	}
	r.noteCursor()
}

// Tick is the coalescing heartbeat: it queues the pending cursor and, while the
// alternate screen is on, the picture if it changed. The pane arms it on the
// same window it uses for pictures, so a burst costs one record of each.
func (r *Recorder) Tick() {
	if r == nil {
		return
	}
	r.emitCursor()
	if r.alt {
		r.emitScreen(false)
	}
}

// RowsOff implements vt.Tap: the rows a scroll moved off the top of the screen.
func (r *Recorder) RowsOff(rows []vt.OffRow) {
	if r == nil || r.onAlt() {
		return
	}
	r.fit()
	for i := range rows {
		if i >= len(r.entries) {
			break
		}
		r.settle(i, rows[i])
	}
	if len(rows) >= len(r.entries) {
		for i := range r.entries {
			r.entries[i] = nil
		}
		return
	}
	copy(r.entries, r.entries[len(rows):])
	for i := len(r.entries) - len(rows); i < len(r.entries); i++ {
		r.entries[i] = nil
	}
}

// RowsDown implements vt.Tap: a scroll down pushed rows off the bottom.
func (r *Recorder) RowsDown(n int) {
	if r == nil || r.onAlt() || n <= 0 {
		return
	}
	r.fit()
	if n > len(r.entries) {
		n = len(r.entries)
	}
	if n == 0 {
		return
	}
	// The rows that left at the bottom are gone from the screen and the log
	// cannot place the ones that entered above it; the drop says how many.
	r.emitDrop("scroll", n)
	copy(r.entries[n:], r.entries[:len(r.entries)-n])
	for i := 0; i < n; i++ {
		r.entries[i] = nil
	}
}

// RowCommit implements vt.Tap: a line feed left row y behind.
func (r *Recorder) RowCommit(y int, row vt.OffRow) {
	if r == nil || r.onAlt() {
		return
	}
	r.fit()
	if y < 0 || y >= len(r.entries) {
		return
	}
	spans := r.rowSpans(row.Cells)
	e := r.entries[y]
	switch {
	case len(spans) == 0:
		// A blank row commits nothing: there is no line to log.
		r.entries[y] = nil
	case e == nil:
		seq := r.emitLine(wrapWord(row.Wrapped), spans)
		r.entries[y] = &entry{of: seq, spans: spans, done: true}
	case e.done:
		// The log carries this line already, and a rewrite of a committed line
		// cannot be expressed in an append-only log.
		if !slices.Equal(e.spans, spans) {
			r.emitDrop("history", 1)
			e.spans = spans
		}
	case !slices.Equal(e.spans, spans):
		r.emitUpdate(e.of, spans)
		e.spans, e.done = spans, true
	default:
		e.done = true
	}
}

// ContentLost implements vt.Tap: a change threw rows away or rewrote them.
func (r *Recorder) ContentLost(reason string, rows int) {
	if r == nil || r.onAlt() {
		return
	}
	// Every row has to be read again: what the log holds no longer names what
	// the screen shows.
	r.entries = nil
	r.emitDrop(reason, rows)
}

// onAlt reports whether the alternate screen is visible. The tap reads the grid
// rather than the last mode record, because a program can enter and paint inside
// one chunk, before any record is built.
func (r *Recorder) onAlt() bool { return r.term.Grid().Modes().AltScreen }

// settle turns one row that left the grid into the record it needs: nothing
// when the log already carries it unchanged, an update when it changed while it
// was live, and a line when the log never saw it.
func (r *Recorder) settle(i int, row vt.OffRow) {
	spans := r.rowSpans(row.Cells)
	e := r.entries[i]
	switch {
	case e != nil && e.done:
		if !slices.Equal(e.spans, spans) {
			r.emitDrop("history", 1)
		}
	case e == nil:
		if len(spans) == 0 {
			return
		}
		r.emitLine(wrapWord(row.Wrapped), spans)
	case !slices.Equal(e.spans, spans):
		// The row changed while it was live, so the log's version of it is the
		// one an update replaces.
		r.emitUpdate(e.of, spans)
	}
	r.entries[i] = nil
}

// syncMode queues a mode record when the modes a client lives by changed, and
// the picture when the alternate screen took over.
func (r *Recorder) syncMode() {
	alt, mouse, paste := modeInfo(r.term.Grid().Modes())
	if alt == r.alt && mouse == r.mouse && paste == r.paste {
		return
	}
	entered := alt && !r.alt
	r.alt, r.mouse, r.paste = alt, mouse, paste
	r.emitMode(alt, mouse, paste)
	if entered {
		// A program on the alternate screen has cells, not lines: the mode
		// record says why the frames change shape, and the picture follows it.
		r.emitScreen(true)
	}
}

// syncRows queues the records for the rows the log's mirror disagrees with.
func (r *Recorder) syncRows() {
	r.fit()
	g := r.term.Grid()
	_, rows := g.Size()
	history := 0
	for y := 0; y < rows; y++ {
		spans := r.spansOf(y)
		e := r.entries[y]
		switch {
		case e != nil && e.done:
			// The line is committed. A rewrite of one cannot be expressed in an
			// append-only log, so the log keeps what the line was; the drop says
			// that content the screen shows is not in it.
			if !slices.Equal(e.spans, spans) {
				history++
				e.spans = spans
			}
		case e == nil:
			if len(spans) == 0 {
				continue
			}
			seq := r.emitLine(wrapWord(g.LineWrapped(y)), spans)
			r.entries[y] = &entry{of: seq, spans: spans}
		case !slices.Equal(e.spans, spans):
			r.emitUpdate(e.of, spans)
			e.spans = spans
		}
	}
	if history > 0 {
		r.emitDrop("history", history)
	}
}

// noteCursor records the cursor for the next heartbeat, so a burst of moves
// inside one window costs one record.
func (r *Recorder) noteCursor() {
	c := r.term.Grid().Cursor()
	want := cursorState{row: c.Y, col: c.X, shape: cursorShape(r.term.CursorStyle()), on: c.Visible}
	if r.curSet && want == r.cur {
		return
	}
	r.cur, r.curSet, r.curPending = want, true, true
}
