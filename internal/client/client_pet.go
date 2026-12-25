package client

import (
	"bytes"
	"fmt"
	"strings"
	"time"

	"dm/internal/cells"
	"dm/internal/layout"
	"dm/internal/panel"
	"dm/internal/pet"
	"dm/internal/rail"
	"dm/internal/theme"
	"dm/internal/vt"
	"dm/internal/wire"
)

// The pet screen's entry geometry, row by row inside a slot: the name row, the
// creature's rows, the state word, the bubble row holding the pane's last line,
// and one blank row between entries. Each entry is one cell wider than the
// creature on either side, and wide enough to hold petBubbleText cells of
// elided text.
const (
	petEntryW = 24
	petEntryH = pet.CellsH + 4
	// petBubbleText is the elide budget, in cells, for the bubble text.
	petBubbleText = 20
)

// petBubbleEvery is the cadence the pet screen's remote bubbles ride on: one
// read request per pane per interval while the screen is open.
const petBubbleEvery = time.Second

// petScreen is the open pet screen. It is client-owned state: it opens on the
// action, ends on esc, q or the action again, and never enters the session
// tree.
type petScreen struct {
	// openedAt is when the screen opened, so every creature's frame comes from
	// the time elapsed since.
	openedAt time.Time
	// frames holds the frame index each drawn pane showed at the last step, so
	// stepPet marks the frame dirty only when one moved.
	frames map[string]int
	// pending maps a read request id to the pane it asked about, so a reply
	// fills the bubble of the pane the request named.
	pending map[int]string
	// asked is when each pane was last asked for its last line, so the screen
	// asks at most once per pane per petBubbleEvery.
	asked map[string]time.Time
	// lines holds the last line each pane without a local terminal reported.
	// It dies with the screen.
	lines map[string]string
}

// openPet raises the pet screen over the panes. A second call while it is open
// closes it, as the dashboard toggles.
func openPet(t *tui) {
	if t.pet != nil {
		closePet(t)
		return
	}
	if t.snap == nil || t.snap.Cols < 1 || t.snap.Rows < 1 {
		return
	}
	// The screen takes the desk, so the facts box stands down under it.
	t.takeDesk()
	p := &petScreen{
		openedAt: t.panNow(),
		frames:   map[string]int{},
		pending:  map[int]string{},
		asked:    map[string]time.Time{},
		lines:    map[string]string{},
	}
	for _, pane := range petPanes(t.snap) {
		p.frames[pane.ID] = pet.Frame(pet.Mood(pane.Status), 0)
	}
	t.pet = p
	t.mode = "pet"
	t.disarm()
	t.dirty = true
}

// closePet drops the pet screen without sending anything. Its buffered input
// goes with it, so no key pressed over it reaches a pane afterwards.
func closePet(t *tui) {
	if t.pet == nil && t.mode != "pet" {
		return
	}
	t.pet = nil
	if t.mode == "pet" {
		t.mode = ""
	}
	t.inbuf = nil
	t.pending = false
	t.dirty = true
	t.openDeferredFloats()
}

// petPanes lists the panes the pet screen draws: every live pane in the
// session that is not shelved, in the session order the snapshot carries.
func petPanes(win *wire.Snapshot) []wire.AllPane {
	if win == nil {
		return nil
	}
	out := make([]wire.AllPane, 0, len(win.All))
	for _, p := range win.All {
		if p.Shelf {
			continue
		}
		out = append(out, p)
	}
	return out
}

// petPaneName is the entry's label: the pane name, falling back to its app and
// then its id, as a rail row does.
func petPaneName(p wire.AllPane) string {
	switch {
	case p.Name != "":
		return p.Name
	case p.App != "":
		return p.App
	}
	return p.ID
}

// petKey consumes one key while the pet screen is open. esc and q close it and
// every other key is swallowed, so no key reaches a pane. It returns false
// when it needs more bytes for an escape sequence or a rune.
func (t *tui) petKey() bool {
	if t.pet == nil {
		closePet(t)
		return true
	}
	if len(t.inbuf) == 0 {
		return true
	}
	if p := t.km().PrefixBytes(); len(p) > 0 && bytes.HasPrefix(t.inbuf, p) {
		// The prefix key pressed again closes the pet screen, as it closes the
		// dashboard: the screen owns its keys raw, so the prefix never arms.
		t.takePetBytes(len(p))
		closePet(t)
		return true
	}
	b := t.inbuf[0]
	switch {
	case b == 0x1b:
		return t.petEscapeKey()
	case b == 'q':
		t.takePetBytes(1)
		closePet(t)
	case b >= 0x80:
		return t.petRuneKey()
	default:
		// Any other key is swallowed whole and reaches no pane.
		t.takePetBytes(1)
	}
	return true
}

// petEscapeKey consumes the escape sequence at the head of the buffer. It
// reports false while a CSI sequence is still arriving, so the caller waits for
// the rest of it; the expiry closes on a stall. A lone esc closes the screen
// and a longer sequence is swallowed whole.
func (t *tui) petEscapeKey() bool {
	n := escapeRun(t.inbuf)
	if n == len(t.inbuf) && n > 1 && (t.inbuf[1] == '[' || t.inbuf[1] == 'O') {
		// The head of a CSI sequence is still arriving. Wait for the rest; the
		// expiry closes on a stall.
		if !t.pending {
			t.pending = true
			t.escAt = time.Now()
		}
		return false
	}
	t.takePetBytes(n)
	if n == 1 {
		closePet(t)
	}
	return true
}

// petRuneKey swallows one multi-byte rune from the head of the buffer. It
// reports false while the rune is still arriving, so the caller waits for the
// rest of it.
func (t *tui) petRuneKey() bool {
	_, size, _, wait := textRune(t.inbuf)
	if wait {
		if !t.pending {
			t.pending = true
			t.escAt = time.Now()
		}
		return false
	}
	t.takePetBytes(size)
	return true
}

// takePetBytes consumes n bytes of buffered input and clears the wait for a
// sequence's tail.
func (t *tui) takePetBytes(n int) {
	t.inbuf = append([]byte(nil), t.inbuf[n:]...)
	t.pending = false
}

// expirePet closes a pet screen whose lone esc never finished arriving. A bare
// esc is the close key, so a stalled one means close.
func (t *tui) expirePet(now time.Time) {
	if t.pet == nil || !t.pending {
		return
	}
	if now.Sub(t.escAt) <= escTimeout {
		return
	}
	t.pending = false
	t.inbuf = t.inbuf[:0]
	closePet(t)
}

// stepPet advances the creatures to now and reports whether any drawn pane's
// frame index moved since the last step, so tick marks the frame dirty only
// then. The tick's now is the same clock the screen opened on, so a test that
// sets the client clock steps the animation without sleeping.
func (t *tui) stepPet(now time.Time) bool {
	if t.pet == nil || t.snap == nil {
		return false
	}
	elapsed := now.Sub(t.pet.openedAt)
	moved := false
	next := make(map[string]int, len(t.pet.frames))
	for _, p := range petPanes(t.snap) {
		idx := pet.Frame(pet.Mood(p.Status), elapsed)
		next[p.ID] = idx
		if t.pet.frames[p.ID] != idx {
			moved = true
		}
	}
	t.pet.frames = next
	return moved
}

// petLastLine returns the bottom-most non-blank line of a read reply's lines,
// and "" when every line is blank.
func petLastLine(lines []string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			return lines[i]
		}
	}
	return ""
}

// petTermLine returns the bottom-most non-blank row of a local terminal, and ""
// when every row is blank.
func petTermLine(term *vt.Term) string {
	if term == nil {
		return ""
	}
	_, rows := term.Grid().Size()
	for y := rows - 1; y >= 0; y-- {
		if line := term.Grid().Text(y); strings.TrimSpace(line) != "" {
			return line
		}
	}
	return ""
}

// petLines is the pane id to bubble line map drawPet paints from: a pane with a
// local terminal in t.vts says its own last line, and every other pane uses the
// last line kept from its read reply.
func (t *tui) petLines() map[string]string {
	out := make(map[string]string)
	if t.pet == nil || t.snap == nil {
		return out
	}
	for _, p := range petPanes(t.snap) {
		if term := t.vts[p.ID]; term != nil {
			out[p.ID] = petTermLine(term)
			continue
		}
		out[p.ID] = t.pet.lines[p.ID]
	}
	return out
}

// petBubbleTick asks each pane without a local terminal for its visible screen,
// at most once per pane per petBubbleEvery, and prunes the lines of panes that
// vanished. It reports whether the frame needs redrawing: a stored line changed
// or a pane without a local terminal has not been fetched yet.
func (t *tui) petBubbleTick(now time.Time) bool {
	if t.pet == nil || t.snap == nil {
		return false
	}
	live := make(map[string]bool, len(t.snap.All))
	for _, p := range petPanes(t.snap) {
		live[p.ID] = true
	}
	changed := false
	for id := range t.pet.lines {
		if !live[id] {
			delete(t.pet.lines, id)
			delete(t.pet.asked, id)
			changed = true
		}
	}
	for rid, id := range t.pet.pending {
		if !live[id] {
			delete(t.pet.pending, rid)
		}
	}
	unfetched := false
	for _, p := range petPanes(t.snap) {
		if t.vts[p.ID] != nil {
			continue
		}
		if _, ok := t.pet.lines[p.ID]; !ok && !t.petAsking(p.ID) {
			unfetched = true
		}
		if at, asked := t.pet.asked[p.ID]; asked && now.Sub(at) < petBubbleEvery {
			continue
		}
		t.pet.asked[p.ID] = now
		if t.conn == nil {
			continue
		}
		t.readID++
		t.pet.pending[t.readID] = p.ID
		_ = t.conn.Send(wire.Msg{Type: "req", Action: "read", Target: p.ID, ID: t.readID})
	}
	return changed || unfetched
}

// petAsking reports whether a read request for the pane is still in flight.
func (t *tui) petAsking(pane string) bool {
	for _, id := range t.pet.pending {
		if id == pane {
			return true
		}
	}
	return false
}

// takePetRead routes a read reply whose id the pet screen asked for. A pending
// reply stores the pane's last line and marks the frame dirty. A reply whose id
// is not pending is ignored, and a failure toasts nothing and stores nothing.
func (t *tui) takePetRead(m wire.Msg) bool {
	if t.pet == nil {
		return false
	}
	pane, ok := t.pet.pending[m.ID]
	if !ok {
		return false
	}
	delete(t.pet.pending, m.ID)
	if m.OK {
		t.pet.lines[pane] = petLastLine(previewLines(m))
	}
	t.dirty = true
	return true
}

// petGrid is where the pet screen paints: the panel's interior and the entry
// slots it holds. Zero columns is a screen too small for one entry.
type petGrid struct {
	rect       layout.Rect
	cols, rows int
}

// slots is how many entries the grid holds, so the panes past the last slot
// are neither drawn nor hit.
func (g petGrid) slots() int {
	if g.cols < 1 || g.rows < 1 {
		return 0
	}
	return g.cols * g.rows
}

// slot is the rect one entry is drawn in: the interior packed left to right at
// petEntryW and wrapped down at petEntryH. Drawing and hit testing both ask
// this, so a click lands on the entry the reader sees.
func (g petGrid) slot(i int) layout.Rect {
	return layout.Rect{
		X: g.rect.X + (i%g.cols)*petEntryW,
		Y: g.rect.Y + (i/g.cols)*petEntryH,
		W: petEntryW,
		H: petEntryH,
	}
}

// petLayout sizes the pet screen: the panel's interior over the whole
// terminal, packed with as many entries as fit left to right and wrapped down.
func petLayout(win *wire.Snapshot) petGrid {
	if win == nil || win.Cols < 1 || win.Rows < 1 {
		return petGrid{}
	}
	inner := layout.Rect{X: 1, Y: 1, W: win.Cols - 2, H: win.Rows - 2}
	if inner.W < petEntryW || inner.H < petEntryH {
		return petGrid{rect: inner}
	}
	return petGrid{rect: inner, cols: inner.W / petEntryW, rows: inner.H / petEntryH}
}

// petAt returns the pane whose entry holds the cell, and reports whether one
// does. Only the entries the grid draws count, so a pane packed past the last
// slot is never hit.
func (t *tui) petAt(x, y int) (wire.AllPane, bool) {
	g := petLayout(t.snap)
	slots := g.slots()
	for i, p := range petPanes(t.snap) {
		if i >= slots {
			break
		}
		s := g.slot(i)
		if x >= s.X && x < s.X+s.W && y >= s.Y && y < s.Y+s.H {
			return p, true
		}
	}
	return wire.AllPane{}, false
}

// petMouse runs one pointer event while the pet screen is open. A left press on
// an entry closes the screen and focuses that pane, the way picking a dashboard
// row does. The wheel, motion, a right or middle press, any modifier and every
// release are swallowed and do nothing, and a press outside every entry leaves
// the screen open.
func (t *tui) petMouse(ev mouseEvent) {
	if ev.btn&64 != 0 || ev.btn&32 != 0 || ev.btn&3 != 0 || ev.release {
		return
	}
	// A left press with a modifier held is not a pick.
	if ev.btn&^3 != 0 {
		return
	}
	p, ok := t.petAt(ev.x-1, ev.y-1)
	if !ok {
		return
	}
	closePet(t)
	t.dispatchPick(p.ID)
}

// drawPet paints the pet screen: a full-screen panel titled " pet " holding one
// entry per live non-shelved pane, or one line when the screen cannot hold a
// single entry.
func drawPet(buf *bytes.Buffer, th theme.Theme, win *wire.Snapshot, elapsed time.Duration, set theme.GlyphSet, lines map[string]string) {
	g := petLayout(win)
	if g.cols < 1 || g.rows < 1 {
		petTooSmall(buf, th, win)
		return
	}
	panel.PaintPanel(buf, panel.Box{
		Theme: th, Rect: g.rect,
		Title: panel.PanelTitle{
			Text:  th.Glyphs.BorderHorizontal + " pet ",
			Style: "\x1b[0m\x1b[90m" + groundSGR(th.Palette.RailBG),
			Fill:  th.Glyphs.BorderHorizontal,
		},
	}, func(b *bytes.Buffer, _ layout.Rect) {
		slots := g.slots()
		for i, p := range petPanes(win) {
			if i >= slots {
				break
			}
			paintPetEntry(b, th, p, g.slot(i), elapsed, set, lines[p.ID])
		}
	})
	buf.WriteString("\x1b[0m")
}

// petTooSmall paints the one line a screen too small for a single entry shows,
// and nothing else. The whole grid is filled with the rail ground first, so the
// panes and the rail do not show through around the line.
func petTooSmall(buf *bytes.Buffer, th theme.Theme, win *wire.Snapshot) {
	if win == nil || win.Cols < 1 || win.Rows < 1 {
		return
	}
	ground := groundSGR(th.Palette.RailBG)
	blank := strings.Repeat(" ", win.Cols)
	for y := 0; y < win.Rows; y++ {
		fmt.Fprintf(buf, "\x1b[%d;1H%s%s\x1b[0m", y+1, ground, blank)
	}
	line := cells.Clip(" too small for the pet screen ", win.Cols)
	fmt.Fprintf(buf, "\x1b[1;1H%s%s%s\x1b[0m", ground, th.Palette.RailDim.FG(), line)
}

// paintPetEntry paints one pane's entry in its slot: the pane name clipped to
// the creature's width, the creature in its state colour on the rail ground,
// the state word the pane reported and the bubble row holding the pane's last
// line, elided to petBubbleText cells. The creature is pet.CellsH rows of half
// blocks from pet.Cell, or one row of pet.Face and blank rows under it on the
// ASCII glyph set. The slot's last row stays blank, as the gap between entries.
func paintPetEntry(b *bytes.Buffer, th theme.Theme, p wire.AllPane, slot layout.Rect, elapsed time.Duration, set theme.GlyphSet, line string) {
	ground := groundSGR(th.Palette.RailBG)
	mood := pet.Mood(p.Status)
	// One foreground and one background pair colours every cell of the
	// creature: the pane state's theme colour on the rail ground.
	creature := theme.Style{
		Fg: styleColor(rail.StateStyle(th, p.Status).Colour),
		Bg: styleColor(th.Palette.RailBG),
	}.SGR()

	name := cells.Pad(cells.Clip(petPaneName(p), pet.CellsW), petEntryW)
	fmt.Fprintf(b, "\x1b[%d;%dH%s%s%s\x1b[0m",
		slot.Y+1, slot.X+1, ground, th.Palette.RailText.FG(), name)

	frame := pet.Frame(mood, elapsed)
	for cy := 0; cy < pet.CellsH; cy++ {
		var row strings.Builder
		row.WriteString(" ")
		if set == theme.GlyphASCII {
			if cy == 0 {
				row.WriteString(cells.Pad(pet.Face(mood), pet.CellsW))
			} else {
				row.WriteString(cells.Pad("", pet.CellsW))
			}
		} else {
			for cx := 0; cx < pet.CellsW; cx++ {
				row.WriteRune(pet.Cell(mood, frame, cx, cy))
			}
		}
		row.WriteString(" ")
		fmt.Fprintf(b, "\x1b[%d;%dH%s%s\x1b[0m", slot.Y+2+cy, slot.X+1, creature, row.String())
	}

	// A pane that reported no state word draws the row blank, as it reported
	// nothing. The creature is the egg in that case.
	word := cells.Pad(cells.Clip(p.Status, pet.CellsW), petEntryW)
	fmt.Fprintf(b, "\x1b[%d;%dH%s%s%s\x1b[0m",
		slot.Y+2+pet.CellsH, slot.X+1, ground, th.Palette.RailDim.FG(), word)

	// The bubble row holds the pane's last line, elided to the bubble budget
	// and padded across the entry. An empty line paints the row blank.
	bubble := cells.Pad(cells.Elide(line, petBubbleText), petEntryW)
	fmt.Fprintf(b, "\x1b[%d;%dH%s%s%s\x1b[0m",
		slot.Y+2+pet.CellsH+1, slot.X+1, ground, th.Palette.RailText.FG(), bubble)
}
