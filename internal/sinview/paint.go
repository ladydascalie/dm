package sinview

// The sin frame, built as rows of styled runs and painted through the runtime's
// Screen. Every row is exactly cols wide: a row the screen does not paint is
// erased, and a row that runs past cols is cut, so the renderer never leaves a
// hole in the frame.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"dm/internal/cells"
	"dm/internal/hintbar"
	"dm/internal/markdown"
	"dm/internal/segment"
	"dm/internal/sin"
	"dm/internal/theme"
	"dm/internal/tui"
)

// th is the frame's palette: the built-in theme, so the rest of dm's surfaces
// and this one share one vocabulary.
var th = theme.DefaultTheme()

// toolBodyLines caps a tool block at the rows the eye will read in place. The
// rest is behind ctrl+o.
const toolBodyLines = 12

// toolSummaryLines caps the args summary at the rows a single line command is
// worth inside the box. The rest is named on the cap's last row. A command
// written as a script earns toolScriptLines instead: the lines under its first
// are the command, and three of them is not a script an operator can read.
const toolSummaryLines = 3

// toolScriptLines is the summary cap for a command that holds line breaks.
const toolScriptLines = 8

// spinnerFrames are the busy mark's rotation.
var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// rowRun is one painted row: its runs, and the cell that holds the cursor.
// caret is -1 for every row but the prompt.
type rowRun struct {
	segs  []segment.Seg
	caret int
}

// layout is the frame's geometry. The header is pinned to the top, the footer,
// prompt block and rule to the bottom, and the body takes what is left. A frame
// too short for a piece drops it whole rather than clipping it mid-glyph.
type layout struct {
	header   int
	bodyTop  int
	bodyRows int
	rule     int // -1 when the frame has no room for it
	// queued is the first row of the queue block, -1 when the queue is empty.
	// queuedRows is how many rows it took: one per message.
	queued     int
	queuedRows int
	// anStrip is the annotate mode's row just above the prompt, -1 when the
	// mode is closed. It costs one row of the body, so the mode never paints
	// over the transcript, the header or the footer.
	anStrip    int
	strip      int // -1 when no images are attached
	prompt     int // the prompt block's first row, -1 when the frame has no room for it
	promptRows int // the block's rows: one or more whenever prompt is set
	footer     int // -1 when the frame has no room for it
	margin     int
	width      int
}

// layoutOf fits the five pieces into cols by rows. One cell of margin each side
// keeps the content off the pane's edge; below four columns the margin goes and
// the content takes the whole row.
func (m *model) layoutOf() layout {
	l := layout{header: 0, rule: -1, queued: -1, anStrip: -1, strip: -1, prompt: -1, footer: -1}
	if m.cols >= 4 {
		l.margin = 1
	}
	l.width = max(m.cols-2*l.margin, 0)
	if m.rows >= 3 {
		l.footer = m.rows - 1
	}
	// The prompt is a block of one to eight rows whose last row is pinned where
	// the single prompt row was, two rows above the pane's foot. The block takes
	// its room first, because the line decides how many rows it needs; the body
	// gets what the block, the strip and the rule leave.
	if m.rows >= 2 {
		bottom := m.rows - 2
		l.promptRows = max(min(m.promptHeight(l.width), max(bottom-l.header, 1)), 1)
		l.prompt = bottom - l.promptRows + 1
	}
	// Above the prompt, upward: the queue, the attachment strip, the rule.
	top := l.prompt
	if len(m.images) > 0 && top-1 > l.header {
		l.strip = top - 1
		top = l.strip
	}
	// The annotate strip sits above the attachment strip, for the same reason:
	// it is the mode's own text, and it reads before the conversation does. It
	// takes one row and only while the mode is open, so a closed mode costs no
	// row at all.
	if m.annotate && top-1 > l.header {
		l.anStrip = top - 1
		top = l.anStrip
	}
	// The queue block sits above the attachment strip. It needs one row per
	// message and one body row must be left for the conversation, so a frame
	// too short for the whole queue drops it rather than crowding out the body.
	if n := min(len(m.queued), top-l.header-1); n > 0 {
		l.queuedRows = n
		l.queued = top - n
		top = l.queued
	}
	if top > l.header+1 {
		l.rule = top - 1
	}
	end := m.rows
	switch {
	case l.rule >= 0:
		end = l.rule
	case l.queued >= 0:
		end = l.queued
	case l.anStrip >= 0:
		end = l.anStrip
	case l.strip >= 0:
		end = l.strip
	case l.prompt >= 0:
		end = l.prompt
	}
	l.bodyTop = l.header + 1
	l.bodyRows = max(end-l.bodyTop, 0)
	return l
}

// newerTop is the body row the "new messages" bar paints on, or -1 when the bar
// has nothing to say. The bar is an overlay, not a piece of the layout: it sits
// on the body's last row, over whatever the window put there, so it costs the
// conversation no row and appears without moving anything.
//
// It speaks only while rows have arrived below a window the operator left above
// the tail. A frame with the tail in view has nothing below it, and a window
// above the tail with nothing new behind it has nothing to report.
func (m *model) newerTop(l layout) int {
	if m.blockOpen() {
		return -1
	}
	if l.bodyRows <= 0 || l.bodyTop+l.bodyRows > m.rows {
		return -1
	}
	if m.offset <= 0 || m.newerCount() <= 0 {
		return -1
	}
	return l.bodyTop + l.bodyRows - 1
}

// frame is the whole frame's rows, top to bottom.
func (m *model) frame() []rowRun {
	if m.cols <= 0 || m.rows <= 0 {
		return nil
	}
	l := m.layoutOf()
	rows := make([]rowRun, m.rows)
	for y := range rows {
		rows[y] = rowRun{segs: m.groundRow(), caret: -1}
	}
	rows[l.header] = rowRun{segs: m.headerRow(l), caret: -1}
	for i, segs := range m.body(l) {
		y := l.bodyTop + i
		if y >= 0 && y < len(rows) {
			rows[y] = rowRun{segs: segs, caret: -1}
		}
	}
	if l.rule >= 0 {
		rows[l.rule] = rowRun{segs: m.ruleRow(l), caret: -1}
	}
	if l.queued >= 0 {
		for i, segs := range m.queuedRows(l) {
			y := l.queued + i
			if y >= 0 && y < len(rows) {
				rows[y] = rowRun{segs: segs, caret: -1}
			}
		}
	}
	if l.strip >= 0 {
		rows[l.strip] = rowRun{segs: m.stripRow(l), caret: -1}
	}
	if l.anStrip >= 0 {
		rows[l.anStrip] = rowRun{segs: m.anStripRow(l), caret: -1}
	}
	if l.prompt >= 0 {
		for i, r := range m.promptRowsOf(l) {
			y := l.prompt + i
			if y >= 0 && y < len(rows) {
				rows[y] = r
			}
		}
	}
	if l.footer >= 0 {
		rows[l.footer] = rowRun{segs: m.footerRow(l), caret: -1}
	}
	// The "new messages" bar is painted last, over the body's last row, so it is
	// an overlay on the page rather than a row taken from it.
	if y := m.newerTop(l); y >= 0 {
		rows[y] = rowRun{segs: m.newerSegs(l), caret: -1}
	}
	// The notes column is painted last of all, over every row, so it reads as a
	// side panel beside the frame and not as a block inside the conversation. A
	// closed column paints nothing and the frame is the frame it always was.
	if m.notesOpen {
		m.overlayNotes(rows)
	}
	return rows
}

// newerText is the bar's words: an arrow, the fact, and the key that reaches
// the rows it names. The whole bar is one string so its width is measured once.
const newerText = " ↓ New messages · Ctrl+End  now "

// newerBare is the bar for a row too narrow for the key. It is the shortest
// shape that still says what it is.
const newerBare = " ↓ New messages "

// newerSegs is the "new messages" bar: rows arrived below the window while the
// operator was reading above them, and this bar says so and says how to reach
// them. It is pushed to the right edge of the body's last row, so a message the
// operator is reading stays readable for all of it but the last few cells.
//
// It is an overlay, so it paints over whatever the window put on the row rather
// than taking a row of its own. The ground is the raised one, so it reads as a
// thing on top of the page and not as a part of it.
func (m *model) newerSegs(l layout) []segment.Seg {
	text := newerText
	if cells.Cells(text) > l.width {
		text = newerBare
	}
	if l.width <= 0 || cells.Cells(text) > l.width {
		return nil
	}
	bg := th.Palette.RailFocusBG
	// The bar is painted on the whole row, margins included, so the raised
	// ground reads as a band across the pane and not as a patch in the middle of
	// a page. That is also what keeps the row exactly cols cells wide.
	lead := m.cols - cells.Cells(text)
	rows := []segment.Seg{{Text: strings.Repeat(" ", max(lead, 0)), BG: bg}}
	// The arrow is the accent, the tone the queued strip uses for what waits,
	// and the fact after it carries the theme's own text ink.
	mark, rest, _ := strings.Cut(text, "New messages")
	rows = append(rows, segment.Seg{Text: mark, FG: th.Palette.BarAccent, BG: bg, Bold: true})
	rows = append(rows, segment.Seg{Text: "New messages" + rest, FG: th.Palette.RailHeader, BG: bg})
	return rows
}

// body lays the conversation out in the rows between the header and the rule.
// A panel replaces the conversation for as long as it is open.
func (m *model) body(l layout) [][]segment.Seg {
	if l.bodyRows <= 0 || l.width <= 0 {
		return nil
	}
	var rows [][]segment.Seg
	switch {
	case m.panel != nil:
		rows = m.panelRows(l)
	case m.resumeOpen:
		rows = m.pickerBody(l)
	case m.modelOpen:
		rows = m.pickerBody(l)
	case m.keyOpen:
		rows = m.pickerBody(l)
	case m.mentionOpen():
		rows = m.pickerBody(l)
	case m.pickerOpen():
		rows = m.pickerBody(l)
	default:
		rows = append([][]segment.Seg{}, m.transcript(l.width)...)
		rows = append(rows, m.liveRows(l.width)...)
		// The window is placed from its anchor here, from the rows just built, so
		// a rewrap, a new record or a streamed tick that moved them cannot slide
		// the page under the operator's eye.
		m.settleWindow(len(rows), l.bodyRows)
		rows, m.offset = window(rows, l.bodyRows, l.width, m.offset)
	}
	return m.withMargins(l, rows)
}

// withMargins wraps each content row in the layout's ground margins, the way
// every other painted row is wrapped.
func (m *model) withMargins(l layout, rows [][]segment.Seg) [][]segment.Seg {
	if l.margin == 0 {
		return rows
	}
	for i := range rows {
		row := make([]segment.Seg, 0, len(rows[i])+2)
		row = append(row, m.marginSeg())
		row = append(row, rows[i]...)
		row = append(row, m.marginSeg())
		rows[i] = row
	}
	return rows
}

// windowRows fits n rows into height, following the tail unless offset says
// otherwise. It returns the index of the first row the window shows and how many
// ground rows sit above it: a short conversation sits at the bottom, against the
// prompt, so its first row is below the ground.
//
// The paint and the mouse both read this one arithmetic, so a click cannot name
// a row the frame did not draw.
func windowRows(n, height, offset int) (start, pad int) {
	if n <= height {
		return 0, height - n
	}
	offset = min(max(offset, 0), n-height)
	return max(0, n-offset-height), 0
}

// window clips the rows to the body, following the tail unless the operator
// scrolled up. A short conversation sits at the bottom, against the prompt, the
// way a conversation grows upward from where it is typed.
//
// offset is how many rows the window keeps below itself. It comes back clamped
// to the rows there are, so the caller stores what was painted and the footer,
// the wheel and the paint cannot disagree about where the window is.
func window(rows [][]segment.Seg, height, width, offset int) ([][]segment.Seg, int) {
	ground := segment.Seg{
		Text: strings.Repeat(" ", max(width, 0)),
		FG:   th.Palette.RailBG,
		BG:   th.Palette.RailBG,
	}
	start, pad := windowRows(len(rows), height, offset)
	offset = len(rows) - height - start
	if offset < 0 {
		offset = 0
	}
	out := make([][]segment.Seg, 0, height)
	for i := 0; i < pad; i++ {
		out = append(out, []segment.Seg{ground})
	}
	out = append(out, rows[start:min(start+height-pad, len(rows))]...)
	for len(out) < height {
		out = append(out, []segment.Seg{ground})
	}
	return out, offset
}

// panelRows is a transient view over the body: the title, then the lines,
// wrapped to the content width.
func (m *model) panelRows(l layout) [][]segment.Seg {
	rows := make([][]segment.Seg, 0, l.bodyRows)
	for _, line := range m.panel {
		for _, row := range wrapLine(line, l.width) {
			rows = append(rows, []segment.Seg{{
				Text: padTo(row, l.width),
				FG:   th.Palette.RailDim,
				BG:   th.Palette.RailBG,
			}})
		}
	}
	rows, m.panelScroll = window(rows, l.bodyRows, l.width, m.panelScroll)
	return rows
}

// The picker's shape: the list sets its names in from the content margin, the
// hint column is fixed by the table rather than by the rows on screen, and the
// list is a block with air above and below it. The air is a taste value like
// turnGap, and the gap is what a name needs after it before its hint.
const (
	pickerInset = 2
	pickerGap   = 2
)

// pickerBody lays the picker under the conversation as a block of its own: one
// blank ground row above the list and one below, so the conversation, the list
// and the prompt rule never touch. The block spends the body's rows and the
// conversation keeps the ones it does not take, so a command being picked never
// covers what the operator just read. The panel, when one is open, keeps the
// body to itself.
func (m *model) pickerBody(l layout) [][]segment.Seg {
	if l.bodyRows <= 0 {
		return nil
	}
	var list [][]segment.Seg
	var sel int
	switch {
	case m.resumeOpen:
		rows := m.resumeMatches()
		sel = selIn(rows, m.resumeSel)
		list = m.resumeRows(m.resumeListWidth(l.width), rows)
	case m.modelOpen:
		rows := m.modelMatches()
		sel = selIn(rows, m.modelSel)
		list = m.modelRows(l.width, rows)
	case m.keyOpen:
		rows := m.keyMatches()
		sel = selIn(rows, m.keySel)
		list = m.keyRows(l.width, rows)
	case m.mentionOpen():
		// The file list is read the way the model list is: the filter's answer
		// and the pick as the last key settled it. Paint changes no state, so a
		// query typed since the last key leaves the selection on the first row
		// until a key settles it.
		//
		// It is the one list a workspace can make long: the tree is capped at
		// five thousand paths and the body shows a couple of dozen rows, so the
		// rows are built for the window and not for the list. Ranking is cached
		// by query for the same reason: a frame that re-ranked five thousand
		// paths on every tick would spend a turn's frames on a list nobody is
		// reading.
		rows := m.fileMatches()
		sel = m.filePickSel(rows)
		start, visible := listWindow(len(rows), l.bodyRows, sel)
		// start is not needed again: fileRows returns exactly the rows that fit
		// the body, so pickerBlock's own window finds a list no longer than its
		// budget and keeps the whole of it. The selection stays an index into
		// the whole list, which is only ever compared against that same
		// already-fitted length, so it slides nothing.
		list = m.fileRows(l.width, rows, start, visible)
	default:
		matches := m.pickerMatches()
		sel = m.pickerSel(matches)
		list = m.pickerListRows(l.width, matches, sel)
	}
	block := m.pickerBlock(l.width, l.bodyRows, list, sel)
	if m.resumeOpen && m.resumeSplitWide(l.width) {
		block = m.splitRows(l.width, l.bodyRows, list, sel)
	}
	if above := l.bodyRows - len(block); above > 0 {
		conv := append([][]segment.Seg{}, m.transcript(l.width)...)
		conv = append(conv, m.liveRows(l.width)...)
		var rowsAbove [][]segment.Seg
		rowsAbove, m.offset = window(conv, above, l.width, m.offset)
		return append(rowsAbove, block...)
	}
	return block
}

// pickerSel is the row the list paints as selected. The model's pick is read as
// it last settled it; a query typed since then puts the selection on the first
// row without writing the model, because paint is not a place that changes
// state. A list with no rows has no selection.
func (m *model) pickerSel(matches []int) int {
	if len(matches) == 0 {
		return -1
	}
	sel := m.pick
	if m.pickerQuery() != m.pickQuery {
		sel = 0
	}
	return selIn(matches, sel)
}

// selIn clamps a list's selection to the rows the filter keeps. One helper for
// every list the frame shows: the command picker, the session picker and the
// model picker read the same rule, and a row index past the list is never
// handed back. An empty list has no rows to point at, so the answer is zero.
func selIn(rows []int, sel int) int {
	if len(rows) == 0 {
		return 0
	}
	return min(max(sel, 0), len(rows)-1)
}

// pickerListRows paints every command the filter keeps, in ranked order, or one
// dim row when it keeps none, so the picker never collapses to nothing while
// the operator types.
func (m *model) pickerListRows(width int, matches []int, sel int) [][]segment.Seg {
	if len(matches) == 0 {
		return [][]segment.Seg{m.pickerNoteRow(width, "no command matches")}
	}
	out := make([][]segment.Seg, 0, len(matches))
	for i, at := range matches {
		out = append(out, m.pickerRow(width, commandTable[at], i == sel))
	}
	return out
}

// resumeRows paints the session picker: one row per log the filter keeps, or
// one dim row when it keeps none, so the list never collapses while the
// operator types. rows are indexes into m.resume, best match first.
func (m *model) resumeRows(width int, rows []int) [][]segment.Seg {
	if len(rows) == 0 {
		return [][]segment.Seg{m.pickerNoteRow(width, "no session matches")}
	}
	sel := selIn(rows, m.resumeSel)
	out := make([][]segment.Seg, 0, len(rows))
	for i, at := range rows {
		out = append(out, m.resumeRow(width, m.resume[at], i == sel))
	}
	return out
}

// resumeRow is one session: a mark for the log being written, the line that
// opened it, then the age and size that settle two similar openings, on the
// focus ground when selected.
//
// The meta never takes more than half the row, because the opening line is what
// the operator is choosing between and a meta that grew with the facts would
// squeeze it to an ellipsis. What it drops first is its own tail: the size, then
// the name, and the age last, because the age is the fact that reads at a
// glance.
func (m *model) resumeRow(width int, p sessionPick, selected bool) []segment.Seg {
	bg := th.Palette.RailBG
	fg := th.Palette.RailText
	if selected {
		bg = th.Palette.RailFocusBG
		fg = th.Palette.BarAccent
	}
	line := p.line
	if line == "" {
		// The log holds a user turn with no text: an image-only turn, or one
		// that attached a file and said nothing.
		line = "(no text)"
	}
	mark := " "
	if p.current {
		mark = th.Glyphs.ActiveMark
	}
	meta := m.resumeHint(p)
	// The row's fixed cells: the inset, the mark, the space after it, and the
	// gap before the meta. The rest is the opening line and the meta.
	const fixed, gap = pickerInset + 2, 2
	metaRoom := max(width/2, 8)
	if cells.Cells(meta) > metaRoom {
		meta = segment.Elide(meta, metaRoom, th.Glyphs.Ellipsis)
	}
	room := max(width-fixed-gap-cells.Cells(meta), 4)
	segs := []segment.Seg{
		{Text: strings.Repeat(" ", pickerInset), BG: bg},
		{Text: mark, FG: th.Palette.BarAccent, BG: bg},
		{Text: " ", BG: bg},
		{Text: padTo(line, room), FG: fg, BG: bg},
		{Text: strings.Repeat(" ", gap) + meta, FG: th.Palette.RailDim, BG: bg},
	}
	if pad := width - segment.SegCells(segs); pad > 0 {
		segs = append(segs, segment.Seg{Text: strings.Repeat(" ", pad), BG: bg})
	}
	return segs
}

// modelRows paints the model picker: one row per catalog entry the filter
// keeps, or one dim row when it keeps none, so the list never collapses while
// the operator types. rows are indexes into m.models, best match first. The
// name column is the widest name in the catalog, so the ids stay still as the
// query narrows.
func (m *model) modelRows(width int, rows []int) [][]segment.Seg {
	if len(rows) == 0 {
		return [][]segment.Seg{m.pickerNoteRow(width, "no model matches")}
	}
	col := m.modelNameWidth()
	sel := selIn(rows, m.modelSel)
	out := make([][]segment.Seg, 0, len(rows))
	for i, at := range rows {
		e := m.models[at]
		out = append(out, rowWithHint(width, modelName(e), modelHint(e, m.modelID), col, i == sel))
	}
	return out
}

// modelNameWidth is the widest name in the catalog. Measuring the catalog and
// not the filtered rows keeps the hint column still as the query narrows.
func (m *model) modelNameWidth() int {
	w := 0
	for _, e := range m.models {
		w = max(w, cells.Cells(modelName(e)))
	}
	return w
}

// keyRows paints the key picker: one row per name the block holds and the
// filter keeps, or one dim row when it keeps none, so the list never collapses
// while the operator types. rows are indexes into the loop's names, best match
// first. The name column is the widest name in the block, so the current mark
// stays still as the query narrows.
func (m *model) keyRows(width int, rows []int) [][]segment.Seg {
	if len(rows) == 0 {
		return [][]segment.Seg{m.pickerNoteRow(width, "no key matches")}
	}
	names := m.keyNames()
	col := keyNameWidth(names)
	sel := selIn(rows, m.keySel)
	out := make([][]segment.Seg, 0, len(rows))
	for i, at := range rows {
		name := names[at]
		out = append(out, rowWithHint(width, name, m.keyHint(name), col, i == sel))
	}
	return out
}

// keyNameWidth is the widest name the block holds. Measuring the whole set and
// not the filtered rows keeps the hint column still as the query narrows.
func keyNameWidth(names []string) int {
	w := 0
	for _, name := range names {
		w = max(w, cells.Cells(name))
	}
	return w
}

// pickerBlock fits the list and its air into the body's rows. The air comes off
// first, the trailing blank before the leading one, because a list that fills
// the body is more use than a blank row. A list still longer than the body
// keeps its head, where the best matches are, and slides only as far as the
// selection needs, so the row the operator picked is never the one dropped.
func (m *model) pickerBlock(width, budget int, list [][]segment.Seg, sel int) [][]segment.Seg {
	airAbove := len(list)+1 <= budget
	airBelow := len(list)+2 <= budget
	start, visible := listWindow(len(list), budget, sel)
	out := make([][]segment.Seg, 0, budget)
	if airAbove {
		out = append(out, m.ground(width))
	}
	out = append(out, list[start:start+visible]...)
	if airBelow {
		out = append(out, m.ground(width))
	}
	return out
}

// listWindow is the slice of a list the block paints: how many rows fit the
// body and where the slice starts. It is one function so the list that paints
// every row and the list that paints only these two cannot disagree about which
// rows the operator is looking at. The head is kept where it can be, because the
// best matches are there, and the window slides only as far as the selection
// needs, so the row the operator picked is never the one dropped.
func listWindow(total, budget, sel int) (start, visible int) {
	visible = min(total, max(budget, 0))
	if sel >= visible {
		start = sel - visible + 1
	}
	start = min(max(start, 0), max(total-visible, 0))
	return start, visible
}

// The split's shape: the list takes a share of the content width and the
// preview takes the rest, less one gutter cell between them. The list is the
// narrower column because a row is an opening line and a short meta, and the
// preview is what the operator actually reads to choose. Below the two floors
// the split does not happen and the picker keeps its whole width.
const (
	splitListShare   = 40 // percent of the content width the list takes
	splitListMin     = 32 // content cells the list keeps, narrowest useful
	splitPreviewMin  = 40 // content cells the preview keeps, narrowest readable
	splitGutter      = 1  // cells between the two columns
	splitPreviewRows = 12 // preview rows the block never drops below
)

// resumeSplitWide says the frame is wide enough to paint the sessions and one
// log's turns side by side. A narrow pane keeps the list alone: a preview
// squeezed under its own minimum is a column of cut words.
func (m *model) resumeSplitWide(width int) bool {
	return width >= splitListMin+splitPreviewMin+splitGutter
}

// resumeListWidth is the width the session list paints at: its share of the
// content width when the split runs, the whole of it when it does not. The
// share is capped so the preview keeps its minimum and floored at the list's
// own, so neither column is squeezed to answer the other.
func (m *model) resumeListWidth(width int) int {
	if !m.resumeSplitWide(width) {
		return width
	}
	share := width * splitListShare / 100
	return min(max(share, splitListMin), width-splitPreviewMin-splitGutter)
}

// splitRows paints the session picker as two columns: the list on the left and
// the selected log's tail on the right. The block is as tall as the taller of
// the two columns needs, so the conversation above it keeps the rows the picker
// does not spend. The preview has a floor, because a preview shorter than a few
// turns answers nothing the opening line did not.
//
// The preview is the log's recent turns, laid out bottom up: the newest turn is
// the one against the rule, so the operator sees the conversation's tail and
// not its top. One dim line says so when the log holds no turn.
func (m *model) splitRows(width, budget int, list [][]segment.Seg, sel int) [][]segment.Seg {
	listWidth := m.resumeListWidth(width)
	previewWidth := width - listWidth - splitGutter
	left := m.pickerBlock(listWidth, budget, list, sel)
	height := min(max(len(left), splitPreviewRows), budget)
	right := m.previewRows(previewWidth, height)
	out := make([][]segment.Seg, 0, height)
	for i := 0; i < height; i++ {
		row := fitColumn(rowAt(left, i), listWidth)
		row = append(row, segment.Seg{Text: strings.Repeat(" ", splitGutter), FG: th.Palette.RailBG, BG: th.Palette.RailBG})
		row = append(row, fitColumn(rowAt(right, i), previewWidth)...)
		out = append(out, row)
	}
	return out
}

// rowAt is one row of a column, or nil past its end. A column shorter than the
// block is the block's own ground below, which fitColumn pads.
func rowAt(rows [][]segment.Seg, i int) []segment.Seg {
	if i < 0 || i >= len(rows) {
		return nil
	}
	return rows[i]
}

// fitColumn clips a row to its column and pads it to the same width, so a row
// wider than its pane narrows the pane's neighbour by nothing. A narrow list
// clips its hint column off the end, which is the part a narrow pane can lose.
func fitColumn(row []segment.Seg, width int) []segment.Seg {
	segs := segment.ClipSegs(row, max(width, 0))
	if pad := width - segment.SegCells(segs); pad > 0 {
		segs = append(segs, ground(pad))
	}
	return segs
}

// previewRows is the selected log as preview rows, padded to width and fitted
// to the block's budget. The rows are cached the way transcript caches its own:
// a repaint on a tick must not re-read a log or re-wrap its turns, and the cache
// is derived state, not a decision, so paint may fill it.
func (m *model) previewRows(width, budget int) [][]segment.Seg {
	if width <= 0 || budget <= 0 {
		return nil
	}
	key := m.selectedID()
	if key != m.resumePreviewKey || width != m.resumePreviewWide {
		m.resumePreview = nil
		if key != "" {
			m.resumePreview = sin.ReadSessionTail(filepath.Join(m.state, key+".jsonl"), previewBytes)
		}
		m.resumePreviewKey = key
		// The preview goes through the conversation's own painter, so the
		// operator cannot see one thing in the column and another after
		// choosing the log.
		m.resumePreviewRuns, _ = m.buildRows(width, m.resumePreview)
		m.resumePreviewWide = width
	}
	rows := m.resumePreviewRuns
	if len(rows) == 0 {
		// The filter kept nothing, so there is no log to preview: one dim line
		// says so, because an empty column with no words reads as a broken panel.
		// A log the filter does keep has a turn, so its preview is never empty.
		text := "no session"
		rows = [][]segment.Seg{{{
			Text: padTo(text, width),
			FG:   th.Palette.RailDim,
			BG:   th.Palette.RailBG,
		}}}
	}
	rows, _ = window(rows, budget, width, 0)
	return rows
}

// previewBytes bounds the tail a preview reads. A long session is tens of
// megabytes, and a preview shows the last turns alone, so reading the whole log
// on a keypress is work the operator cannot see.
const previewBytes = 256 << 10

// pickerRow paints one command row: a two-cell inset, the name in a column, the
// hint where that column puts it, and the row's own ground to the content
// width. The selected row keeps the focus ground across the whole width, with
// the accent name; the hint stays dim on both.
func (m *model) pickerRow(width int, entry commandEntry, selected bool) []segment.Seg {
	return rowWithHint(width, entry.Name, entry.Hint, pickerNameWidth(), selected)
}

// rowWithHint paints one row of any list the frame shows: the inset, the name
// in a column nameWidth cells wide, the hint where that column puts it, and the
// row's ground to the content width. The selected row takes the focus ground
// and the accent name. Every list shares this painter, so a row looks the same
// whatever opened it.
func rowWithHint(width int, name, hint string, nameWidth int, selected bool) []segment.Seg {
	bg := th.Palette.RailBG
	nameFG := th.Palette.RailText
	if selected {
		bg = th.Palette.RailFocusBG
		nameFG = th.Palette.BarAccent
	}
	segs := []segment.Seg{
		{Text: strings.Repeat(" ", pickerInset), FG: bg, BG: bg},
		{Text: padTo(name, nameWidth), FG: nameFG, BG: bg},
	}
	if hint != "" {
		segs = append(segs, segment.Seg{
			Text: strings.Repeat(" ", pickerGap) + hint,
			FG:   th.Palette.RailDim,
			BG:   bg,
		})
	}
	segs = segment.ClipSegs(segs, max(width, 0))
	if pad := width - segment.SegCells(segs); pad > 0 {
		segs = append(segs, segment.Seg{Text: strings.Repeat(" ", pad), FG: bg, BG: bg})
	}
	return segs
}

// pickerNoteRow is the picker's one row for a query that matches nothing: dim,
// inset like a command, and padded to the content width so the block keeps its
// shape.
func (m *model) pickerNoteRow(width int, text string) []segment.Seg {
	segs := []segment.Seg{{
		Text: strings.Repeat(" ", pickerInset) + text,
		FG:   th.Palette.RailDim,
		BG:   th.Palette.RailBG,
	}}
	segs = segment.ClipSegs(segs, max(width, 0))
	if pad := width - segment.SegCells(segs); pad > 0 {
		segs = append(segs, segment.Seg{Text: strings.Repeat(" ", pad), FG: th.Palette.RailBG, BG: th.Palette.RailBG})
	}
	return segs
}

// pickerNameWidth is the widest name in the whole table, which fixes the hint
// column. Measuring the table and not the filtered rows keeps the hints still
// as the query narrows.
func pickerNameWidth() int {
	w := 0
	for _, c := range commandTable {
		w = max(w, cells.Cells(c.Name))
	}
	return w
}

// pickerHintCol is where a hint starts, counted from the content margin: the
// inset, the name column, and the gap.
func pickerHintCol() int {
	return pickerInset + pickerNameWidth() + pickerGap
}

// transcript is the conversation read from the log: user turns as focus bands,
// answers as plain text, and every tool call paired with its result as one
// titled block. It is cached, because a long session would otherwise be
// rewrapped on every tick.
func (m *model) transcript(width int) [][]segment.Seg {
	recs := 0
	session := ""
	// A call the log has not answered paints an age that moves with no record,
	// so the key carries that age. Nothing waiting answers zero, and a lookup
	// costs nothing until a call is actually out.
	running := 0
	if m.log != nil {
		recs = m.log.Records()
		session = m.session
		if start, ok := m.log.Waiting(); ok {
			running = ageKey(start, m.clock())
		}
	}
	key := rowsKey{width: width, session: session, recs: recs, think: m.showThink, expand: m.expandTools, running: running}
	// The annotate selection is a ground painted into the answer rows, so the
	// key carries it: moving the selection repaints, and a closed mode leaves the
	// key as it was.
	if m.annotate {
		key.anSeq, key.anStart, key.anEnd = m.anSeq, m.anStart, m.anEnd
	}
	if key == m.cacheKey && m.cache != nil {
		return m.cache
	}
	if m.log == nil {
		m.cache, m.cacheOrigins, m.cacheKey, m.bill = nil, nil, key, ""
		return m.cache
	}
	// One snapshot serves the rows and the bill: the turn may append while the
	// view is reading, so the copy is the frame's whole conversation.
	snapshot := m.log.Transcript()
	m.cache, m.cacheOrigins = m.buildRows(width, snapshot)
	m.cacheKey = key
	// The bill is folded to this frame's width: it is pinned on the header, so
	// a narrow pane is the meter's own business, not the row's.
	m.bill = sin.TurnMeter(snapshot, m.window, width)
	m.used, m.known = sin.PromptShare(snapshot, m.window)
	return m.cache
}

// failLine renders one failed turn as the transcript's error line: the mark the
// theme gives an error, then the source that raised it. The record's Body is the
// full error text and stays in the log; a turn row says what stopped it and no
// more, so a long provider message cannot push the conversation off the frame.
// An empty source paints the mark alone: a malformed record still says the turn
// failed, and the row invents no words of its own.
func failLine(r sin.Record) string {
	return th.States["error"].Glyph + " " + r.Note
}

// sweepLine renders one sweep record as the transcript's dim line: the sweep
// closed a shelf pane whose owner is gone, which is the harness doing its job.
// It is not a failure and takes no error ink, and the row names the pane and
// the dead owner so the operator can tell what went away.
func sweepLine(r sin.Record) string {
	if r.Note == "" {
		return "⤷ sweep"
	}
	return "⤷ sweep: " + r.Note
}

// hookLine renders one lifecycle hook record as the transcript's dim line: the
// hook command the loop ran, named so a replay says what checked the turn. A
// hook that failed says so in its own output, so the row carries no error mark
// and takes the quiet ink whether it passed or not.
func hookLine(r sin.Record) string {
	if r.Note == "" {
		return "⚙ turn.complete"
	}
	return "⚙ turn.complete " + r.Note
}

// abortLine renders one aborted turn: the operator's own stop, in the quiet ink
// so it never reads as a failure. The record's body is the message the model
// reads, which is the conversation's business and not the row's.
func abortLine(r sin.Record) string {
	if r.Note == "" {
		return "⤷ turn aborted"
	}
	return "⤷ " + r.Note
}

// gateLine renders one gate record as the transcript's one dim line: the answer
// the operator gave, and the size a Continue bought. The record keeps the
// question, so the size is read from there rather than repeated in a field.
func gateLine(r sin.Record) string {
	line := "⤷ gate: " + r.Note
	if !strings.HasPrefix(r.Note, "continue") {
		return line
	}
	if bought, ok := gateBlock(r.Prompt); ok {
		line += ", " + bought
	}
	return line
}

// routeLine renders one route record as the transcript's dim line. The record
// keeps the whole table in its body, so the line is built from the pick the
// record names rather than from the live router, and a replay draws what the
// turn was actually pinned to.
func routeLine(r sin.Record) string {
	var t sin.RouteTable
	if r.Body == "" || json.Unmarshal([]byte(r.Body), &t) != nil {
		return "route: " + r.Note
	}
	if line := t.Line(); line != "" {
		return line
	}
	return "route: " + r.Note
}

// gateBlock reads how much more a Continue bought from the question the record
// kept: "Continue for 24 more" at the round boundary, and the same shape in
// tokens at the cap. A question this gate no longer asks gives no size, and the
// line still reads on its own.
func gateBlock(question string) (string, bool) {
	const marker = "Continue for "
	i := strings.Index(question, marker)
	if i < 0 {
		return "", false
	}
	rest := question[i+len(marker):]
	j := 0
	for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
		j++
	}
	if j == 0 {
		return "", false
	}
	// The two boundaries spend different things: a round is a turn, and a cap
	// is a bill.
	unit := "rounds"
	if strings.Contains(question, "tokens") {
		unit = "tokens"
	}
	return rest[:j] + " more " + unit, true
}

// buildRows renders one conversation at width, with the origin each row carries
// back into the record it came from. The caller hands in the snapshot it read
// from the log, so the rows and the bill come from one read.
//
// It takes records and not the log alone, because the session picker previews
// a log this view has not opened. The preview and the resumed conversation then
// read the same records the same way, so the operator cannot see one thing in
// the column and another after choosing the log.
func (m *model) buildRows(width int, recs []sin.Record) ([][]segment.Seg, []answerOrigin) {
	var rows [][]segment.Seg
	var origins []answerOrigin
	// push appends rows that are not answer text: each carries no record and no
	// offsets, so a click on one names nothing.
	push := func(rs [][]segment.Seg) {
		rows = append(rows, rs...)
		for range rs {
			origins = append(origins, noneOrigin)
		}
	}
	// pushAnswer appends answer rows beside the origins they were painted with.
	pushAnswer := func(rs [][]segment.Seg, os []answerOrigin) {
		rows = append(rows, rs...)
		origins = append(origins, os...)
	}
	blank := false
	line := func(text string, fg theme.RGB) {
		for _, row := range m.textRows(text, width, fg) {
			push([][]segment.Seg{row})
			blank = strings.TrimSpace(plainRow(row)) == ""
		}
	}
	// space is one blank ground row, and it does not double: a tool block or an
	// answer that already ends with one leaves the log as it is.
	space := func() {
		if !blank {
			push([][]segment.Seg{m.ground(width)})
			blank = true
		}
	}
	// pad is the gap between a human turn and the turn on either side: turnGap
	// blank rows, counting the blank a previous turn already left as the first.
	pad := func() {
		if turnGap <= 0 {
			return
		}
		space()
		for i := 1; i < turnGap; i++ {
			push([][]segment.Seg{m.ground(width)})
		}
		blank = true
	}
	// gap pads above a human turn. A session that opens with one has no ground
	// above it, so nothing is added.
	gap := func() {
		if len(rows) > 0 {
			pad()
		}
	}

	// stamped reads a record's start as the panel measures it. A stamp the
	// parser rejects is no stamp: the block says "running" and invents nothing.
	stamped := func(r sin.Record) time.Time {
		at, err := time.Parse(time.RFC3339Nano, r.TS)
		if err != nil {
			return time.Time{}
		}
		return at
	}

	// Tool results are their own records; the call is on the assistant message
	// before them. Index them first so a call and its result draw as one
	// block, in the order the loop ran them. Each result keeps the stamp the log
	// wrote it with, because that instant is when the call landed, and the
	// title's duration is the two stamps apart.
	results := map[string]blockResult{}
	called := map[string]bool{}
	for _, r := range recs {
		if r.Kind != "msg" || r.Msg == nil {
			continue
		}
		switch r.Msg.Role {
		case "assistant":
			for _, call := range r.Msg.ToolCalls {
				called[call.ID] = true
			}
		case "tool":
			results[r.Msg.ToolCallID] = blockResult{content: r.Msg.Content, at: stamped(r)}
		}
	}

	for _, r := range recs {
		switch r.Kind {
		case "compact":
			line(fmt.Sprintf("⟲ folded %s messages into a summary (%s)", r.Note, sizeBytes(len(r.Body))), th.Palette.RailDim)
		case "gate":
			// The boundary is one dim line, so a replay shows why the turn ran
			// on or stopped.
			line(gateLine(r), th.Palette.RailDim)
		case "fail":
			// A turn that failed says so where it stopped, so a replay does not
			// read as an answer that never came. The line names the source and
			// stays short of the error text: the Body is the provider's own
			// words, kept in the log for --stats and too long for a turn row.
			line(failLine(r), th.States["error"].Colour)
			space()
		case "abort":
			// The operator cut the turn short. It is not a failure, so the row
			// takes the quiet ink: it names the actor and says the conversation
			// goes on. The message the model reads stays in the record and out
			// of the row.
			line(abortLine(r), th.Palette.RailDim)
			space()
		case "sweep":
			// The shelf sweep closed a pane whose owner is dead. That is the
			// harness doing its job at start, not a turn failing, so the row
			// takes the quiet ink and the error mark stays for a real failure.
			line(sweepLine(r), th.Palette.RailDim)
		case "route":
			// A routing decision is one dim line, written when the pick changes
			// and not once a turn: the header stays identity only.
			line(routeLine(r), th.Palette.RailDim)
		case "hook":
			// A lifecycle hook command is a check running, not a failure: the
			// row names the command in the quiet ink, and the clipped output
			// hangs under it in the same ink a shell command's output takes. A
			// hook that fails says so in its own text, so no error mark.
			line(hookLine(r), th.Palette.RailDim)
			if body := strings.TrimRight(r.Body, "\n"); strings.TrimSpace(body) != "" {
				for _, out := range strings.Split(body, "\n") {
					line("  "+out, th.Palette.RailDim)
				}
			}
		case "think":
			if !m.showThink {
				continue
			}
			line("⋯ thinking", th.Palette.RailDim)
			line(r.Body, th.Palette.RailDim)
			space()
		case "tool-load":
			// A search declared this tool for the rest of the session, so a
			// replay says why the surface grew.
			line("⊕ loaded "+r.Note, th.Palette.RailDim)
		case "cmd":
			gap()
			line("!"+r.Note, warnInk())
			for _, out := range strings.Split(strings.TrimRight(r.Body, "\n"), "\n") {
				line("  "+out, th.Palette.RailDim)
			}
			space()
		case "msg":
			if r.Msg == nil {
				continue
			}
			switch r.Msg.Role {
			case "user":
				// The typed line is what the operator sent; a skill expands it.
				text := r.Input
				if text == "" {
					text = r.Msg.Content
				}
				gap()
				push(m.bandRows(width, text, r.Msg.Images))
				blank = false
				pad()
			case "assistant":
				if strings.TrimSpace(r.Msg.Content) != "" {
					if md, os, ok := m.answerRowsOrigin(width, r.Seq, r.Msg.Content); ok {
						pushAnswer(md, os)
						blank = strings.TrimSpace(plainRow(md[len(md)-1])) == ""
					} else {
						line(r.Msg.Content, th.Palette.RailText)
					}
				}
				for _, call := range r.Msg.ToolCalls {
					space()
					got := results[call.ID]
					push(m.blockRows(width, blockCall{
						name:   call.Function.Name,
						args:   call.Function.Arguments,
						result: got.content,
						found:  hasResult(results, call.ID),
						start:  stamped(r),
						end:    got.at,
					}))
					blank = false
					space()
				}
			case "tool":
				// A result whose call is in the log already drew with it.
				if called[r.Msg.ToolCallID] {
					continue
				}
				space()
				push(m.blockRows(width, blockCall{
					name:   "tool",
					result: r.Msg.Content,
					found:  true,
				}))
				blank = false
				space()
			}
		}
	}
	return rows, origins
}

// hasResult says whether the log holds a result for one call. An empty result
// is a result: the tool ran and said nothing, which the block names.
func hasResult(results map[string]blockResult, id string) bool {
	_, ok := results[id]
	return ok
}

// textRows wraps text to the content width, one row per line, and pads every
// row to the width so the ground is the row's own.
func (m *model) textRows(text string, width int, fg theme.RGB) [][]segment.Seg {
	var out [][]segment.Seg
	text = strings.TrimRight(text, "\n")
	for _, src := range strings.Split(text, "\n") {
		for _, line := range wrapLine(src, max(width, 1)) {
			out = append(out, []segment.Seg{{
				Text: padTo(line, width),
				FG:   fg,
				BG:   th.Palette.RailBG,
			}})
		}
	}
	return out
}

// answerRows paints a settled answer through the markdown renderer, one row per
// markdown row at the content width. The streaming tail stays plain, because
// markdown needs the whole answer: a half-arrived one parsed on every chunk
// would flicker between punctuation and paint. ok is false when the renderer
// yields no row for text that is not blank, so the caller keeps the plain rows.
//
// The rows carry their own block spacing, including the blank above a heading,
// so this paints every row as it comes and never inserts ground of its own.
func (m *model) answerRows(width int, text string) ([][]segment.Seg, bool) {
	rows, _, ok := m.answerRowsOrigin(width, noOrigin, text)
	return rows, ok
}

// answerRowsOrigin is answerRows with the origin of every row it paints, for a
// record's Seq. seq is -1 for a caller that has no record, such as the streaming
// prefix a view has not written to the log yet: the rows are the same and their
// origins name nothing.
func (m *model) answerRowsOrigin(width int, seq int, text string) ([][]segment.Seg, []answerOrigin, bool) {
	mdRows := markdown.Rows(text, width)
	if len(mdRows) == 0 {
		return nil, nil, false
	}
	rows := make([][]segment.Seg, 0, len(mdRows))
	origins := make([]answerOrigin, 0, len(mdRows))
	for _, row := range mdRows {
		segs, offs := m.answerRowOrigin(width, seq, row)
		rows = append(rows, segs)
		origins = append(origins, answerOriginOf(seq, segs, offs))
	}
	return rows, origins, true
}

// answerRow maps one markdown row to its runs and pads it to the content width,
// so every painted row owns its ground end to end.
func (m *model) answerRow(width int, row markdown.Row) []segment.Seg {
	segs, _ := m.answerRowOrigin(width, noOrigin, row)
	return segs
}

// answerRowOrigin is answerRow with the offset each painted segment names in the
// record's own bytes. A span with no rune in the source, and the pad the row
// carries to the content width, both name no offset.
//
// seq is the record the row was painted for, so the annotate mode can paint the
// selection over the target answer alone: a span of another record, or a span
// with no rune in the source, is never selected.
func (m *model) answerRowOrigin(width int, seq int, row markdown.Row) ([]segment.Seg, []int) {
	segs := make([]segment.Seg, 0, len(row)+1)
	offs := make([]int, 0, len(row)+1)
	for _, span := range row {
		if span.Text == "" {
			continue
		}
		for _, part := range m.coverSpan(seq, span) {
			segs = append(segs, part.seg)
			offs = append(offs, part.src)
		}
	}
	if pad := max(width-segment.SegCells(segs), 0); pad > 0 {
		segs = append(segs, segment.Seg{Text: strings.Repeat(" ", pad), FG: th.Palette.RailBG, BG: th.Palette.RailBG})
		offs = append(offs, noOrigin)
	}
	return segs, offs
}

// segPart is one painted run and the byte its first rune sits at.
type segPart struct {
	seg segment.Seg
	src int
}

// coverSpan paints one markdown span, cut where the annotate selection covers
// part of it. The selection is a solid band: the covered bytes take the accent
// as their ground and the rail ground as their ink, so no span role colour sits
// on the band at 2:1 or under, and weight and slant stay. A span with no source
// rune, or one from another record, is painted whole.
func (m *model) coverSpan(seq int, span markdown.Span) []segPart {
	seg := answerSeg(span)
	from, to, ok := m.selectionCover(seq, span.Src, span.Text)
	if !ok {
		return []segPart{{seg: seg, src: span.Src}}
	}
	out := make([]segPart, 0, 3)
	// The text before the selection, the selection, the text after it. Each
	// piece carries the offset of its own first rune, so the map stays true
	// inside a selected span.
	for _, cut := range []struct {
		at, end int
		covered bool
	}{
		{0, from, false},
		{from, to, true},
		{to, len(span.Text), false},
	} {
		if cut.at >= cut.end {
			continue
		}
		part := seg
		part.Text = span.Text[cut.at:cut.end]
		if cut.covered {
			part.FG, part.BG = selInk(), selGround()
		}
		src := noOrigin
		if span.Src != noOrigin {
			src = span.Src + cut.at
		}
		out = append(out, segPart{seg: part, src: src})
	}
	return out
}

// answerSeg paints one span in sin's own palette: prose in the rail text, the
// weight and slant the terminal already understands, code, links and the top two
// heading levels in the accent, the third level and the quiet parts, strike
// included, dim. A fence body span takes the tint its token came from on top of
// its role, and a span of TintNone keeps the rail text. No role or tint takes a
// background: the answer sits on the rail ground.
func answerSeg(span markdown.Span) segment.Seg {
	seg := segment.Seg{Text: span.Text, FG: th.Palette.RailText, BG: th.Palette.RailBG}
	switch span.Role {
	case markdown.Bold:
		seg.Bold = true
	case markdown.Italic:
		seg.Italic = true
	case markdown.Code:
		seg.FG = th.Palette.BarAccent
	case markdown.Heading1:
		seg.FG = th.Palette.BarAccent
		seg.Bold = true
	case markdown.Heading2:
		seg.FG = th.Palette.BarAccent
	case markdown.Heading3:
		seg.FG = th.Palette.RailDim
		seg.Bold = true
	case markdown.TableHeader:
		seg.FG = th.Palette.BarAccent
		seg.Bold = true
	case markdown.Bullet, markdown.Quote, markdown.Rule:
		seg.FG = th.Palette.RailDim
	case markdown.FenceLabel:
		seg.FG = fenceLabelColour()
	case markdown.FenceBody:
		seg.FG, seg.Bold = tintPaint(span.Tint)
	case markdown.Strike:
		// A struck word is quiet: the text is still read, the mark is not.
		seg.FG = th.Palette.RailDim
	case markdown.Link:
		// A link has no destination to show, so the accent is its only mark.
		seg.FG = th.Palette.BarAccent
	}
	return seg
}

// tintPaint is the ink a fence body span takes from the tint its token came
// from, and whether it takes weight. A tint no ink is named for keeps the rail
// text, so an unknown language and an unclassified token paint exactly as
// before. Only a keyword and a diff heading take weight; nothing takes slant,
// and no tint takes a background.
func tintPaint(t markdown.Tint) (theme.RGB, bool) {
	ink, ok := tintInk[t]
	if !ok {
		return th.Palette.RailText, false
	}
	return ink, t == markdown.TintKeyword || t == markdown.TintHeading
}

// tintInk is the colour each tint a fence body span can carry is painted in.
// Every one is a value the theme already holds, so dm keeps its one palette,
// and every one is measured against the rail ground #14131a on 2026-12-18 to
// clear WCAG AA 4.5:1:
//
//	keyword     BarAccent   9.29:1
//	type        Accents[1] 11.51:1 (cyan)
//	string      Accents[5] 10.82:1 (green)
//	number      Accents[4]  8.68:1 (orange)
//	comment     Accents[0]  7.98:1 (violet)
//	function    Accents[3]  7.92:1 (blue)
//	operator    RailDim     6.07:1
//	punctuation RailDim     6.07:1
//	constant    Accents[2]  8.29:1 (magenta)
//	variable    RailText   15.38:1
//	deleted     RailDiffDel 7.45:1
//	inserted    RailDiffAdd 10.86:1
//	heading     RailHeader  7.94:1
//	none        RailText   15.38:1
//
// The inks separate by hue where the eye must tell two roles apart inside one
// expression. Measured in CIEDE2000 on 2026-12-18: a number from a constant is
// 42.2 (orange against magenta, 13.1 before), a comment from the punctuation is
// 16.4, from the operator 16.4 and from a function name 16.7, against the 0.0 a
// comment and the punctuation shared before. The theme holds seven hues plus the
// rails, so 16 is what a muted comment reaches and the smallest gap over two
// distinct inks is 5.6, string against inserted, which never share a fence: no
// lexer emits both a Go string and a diff insert.
//
// Two roles share one colour where the sharing costs the reader nothing: an
// operator and punctuation are both the code's quiet scaffolding and share the
// rail dim, and a heading is the grey the diff lexer alone emits, where an
// operator never appears.
var tintInk = map[markdown.Tint]theme.RGB{
	markdown.TintNone:        th.Palette.RailText,
	markdown.TintKeyword:     th.Palette.BarAccent,
	markdown.TintType:        th.Accents[1],
	markdown.TintString:      th.Accents[5],
	markdown.TintNumber:      th.Accents[4],
	markdown.TintComment:     th.Accents[0],
	markdown.TintFunction:    th.Accents[3],
	markdown.TintOperator:    th.Palette.RailDim,
	markdown.TintPunctuation: th.Palette.RailDim,
	markdown.TintConstant:    th.Accents[2],
	markdown.TintVariable:    th.Palette.RailText,
	markdown.TintDeleted:     th.Palette.RailDiffDel,
	markdown.TintInserted:    th.Palette.RailDiffAdd,
	markdown.TintHeading:     th.Palette.RailHeader,
}

// fenceLabelColour is the accent laid low: a fence's language names the block
// without competing with the code under it.
func fenceLabelColour() theme.RGB {
	return mixRGB(th.Palette.RailBG, th.Palette.BarAccent, 0.55)
}

// mixRGB returns the colour rot of the way from from to to, where rot is 0 to 1.
func mixRGB(from, to theme.RGB, rot float64) theme.RGB {
	blend := func(a, b int) int { return int(float64(a) + (float64(b)-float64(a))*rot) }
	return theme.RGB{R: blend(from.R, to.R), G: blend(from.G, to.G), B: blend(from.B, to.B)}
}

// plainRow is a row's text, for the blank check between turns.
func plainRow(segs []segment.Seg) string {
	var b strings.Builder
	for _, s := range segs {
		b.WriteString(s.Text)
	}
	return b.String()
}

// ground is one row of the rail ground at the content width.
func (m *model) ground(width int) []segment.Seg {
	return []segment.Seg{{
		Text: strings.Repeat(" ", max(width, 0)),
		FG:   th.Palette.RailBG,
		BG:   th.Palette.RailBG,
	}}
}

// liveRows is the turn streaming now: the reasoning behind ctrl+t, then the
// answer in two parts. Every block the answer has closed is painted the way the
// settled copy in the log will paint it, and the block still arriving stays
// plain, so a block never changes its shape twice.
func (m *model) liveRows(width int) [][]segment.Seg {
	var out [][]segment.Seg
	if m.showThink && strings.TrimSpace(m.think) != "" {
		out = append(out, m.textRows("⋯ thinking", width, th.Palette.RailDim)...)
		out = append(out, m.textRows(m.think, width, th.Palette.RailDim)...)
	}
	if strings.TrimSpace(m.live) == "" {
		return out
	}
	styled, plain := m.liveSplit(width)
	out = append(out, styled...)
	for _, row := range m.textRows(plain, width, th.Palette.RailText) {
		// A blank row here is a blank line inside a fence that has not closed,
		// and the renderer drops an empty code line, so the plain part does too.
		if strings.TrimSpace(plainRow(row)) == "" {
			continue
		}
		out = append(out, row)
	}
	return out
}

// livePrefix is the styled part of the answer streaming now: the rows built for
// the closed prefix, the width and byte offset they were built at, and whether
// the renderer glues the next block to the one that closed last, as it glues a
// heading to its body.
type livePrefix struct {
	width int
	at    int
	glues bool
	// refused says the renderer reads nothing in the prefix, as it reads
	// nothing in a settled answer of the same shape: the tail stays plain.
	refused bool
	rows    [][]segment.Seg
}

// liveSentinel is the one-cell paragraph the closed prefix is parsed with. The
// parse of the prefix and the sentinel together tells this side whether a
// heading glues to the block below it, which the prefix alone cannot say.
const liveSentinel = "s"

// liveSplit renders the answer streaming now in two parts: the closed prefix
// through the same markdown path as a settled answer, and the open block after
// it as plain text. A block closes at a blank line outside an unclosed fence,
// so a fence still arriving is plain and a finished one is styled.
//
// The closed prefix is styled once and kept, so a tick that closes nothing
// parses nothing: only a width change or a newly closed block costs a parse.
func (m *model) liveSplit(width int) ([][]segment.Seg, string) {
	end := closedEnd(m.live)
	// A new width, or an answer shorter than the rows already styled, makes the
	// kept rows somebody else's: rebuild from the start.
	if width != m.liveStyled.width || end < m.liveStyled.at {
		m.liveStyled = livePrefix{width: width}
	}
	if end > m.liveStyled.at {
		rows, glues := m.renderLivePrefix(width, m.live[:end])
		refused := rows == nil && strings.TrimSpace(m.live[:end]) != ""
		m.liveStyled = livePrefix{width: width, at: end, glues: glues, refused: refused, rows: rows}
	}
	if m.liveStyled.refused {
		// An answer the renderer reads nothing in keeps today's plain rows, the
		// way the settled copy falls back to them.
		return nil, m.live
	}
	styled := m.liveStyled.rows
	plain := dropBlankTail(m.live[end:])
	if plain != "" && !m.liveStyled.glues {
		// The open block sits below the prefix the way the settled copy spaces
		// it: one blank row, unless the prefix ends in a heading that glues to
		// it.
		gap := m.answerRow(width, markdown.Row{{Text: " ", Role: markdown.Text}})
		spaced := make([][]segment.Seg, 0, len(styled)+1)
		spaced = append(spaced, styled...)
		styled = append(spaced, gap)
	}
	return styled, plain
}

// renderLivePrefix renders a closed prefix and reports whether the renderer
// glues the block after it to the prefix's last block. The sentinel paragraph is
// parsed with the prefix, so the answer comes from the renderer and not from a
// guess about the prefix's last block.
func (m *model) renderLivePrefix(width int, prefix string) ([][]segment.Seg, bool) {
	m.liveParses++
	mdRows := markdown.Rows(prefix+liveSentinel, width)
	if len(mdRows) == 0 {
		return nil, true
	}
	// The sentinel's row is last, and the row above it is the separator the
	// renderer puts before it: that is the separator the open block needs.
	mdRows = mdRows[:len(mdRows)-1]
	glues := true
	if n := len(mdRows); n > 0 && spaceRow(mdRows[n-1]) {
		mdRows, glues = mdRows[:n-1], false
	}
	if len(mdRows) == 0 {
		return nil, glues
	}
	out := make([][]segment.Seg, 0, len(mdRows))
	for _, row := range mdRows {
		out = append(out, m.answerRow(width, row))
	}
	return out, glues
}

// spaceRow says whether a markdown row is a block separator: no ink in it.
func spaceRow(row markdown.Row) bool {
	for _, span := range row {
		if strings.TrimSpace(span.Text) != "" {
			return false
		}
	}
	return true
}

// dropBlankTail drops a last line that holds nothing but spaces. A partial line
// of whitespace is not text yet, and painting it would move the tail by a row
// between two ticks.
func dropBlankTail(s string) string {
	i := strings.LastIndexByte(s, '\n') + 1
	if strings.TrimSpace(s[i:]) == "" {
		return s[:i]
	}
	return s
}

// closedEnd is the byte offset where the answer's last closed block ends: just
// past the blank line that follows it, or past the fence that closes it. A blank
// line inside a fence that has not closed is code, not a block boundary, so the
// fence stays open here until its own closing line arrives. Zero means no block
// has closed yet, so the whole answer is still the open block.
func closedEnd(text string) int {
	end := 0
	ink := false
	var fence byte // the fence's character while one is open
	var run int    // its opening run of that character
	for i := 0; i < len(text); {
		line, next, blank := text[i:], len(text), false
		if j := strings.IndexByte(line, '\n'); j >= 0 {
			line, next, blank = line[:j], i+j+1, strings.TrimSpace(line[:j]) == ""
		}
		c, n, rest := fenceMarks(line)
		switch {
		case fence != 0:
			// A closing fence is a run of the fence's own character at least as
			// long as the one that opened it, and nothing else on the line.
			if c == fence && n >= run && strings.TrimSpace(rest) == "" {
				fence, run = 0, 0
				end = next
			}
		case c != 0:
			fence, run = c, n
		case blank && ink:
			end = next
		}
		if strings.TrimSpace(line) != "" {
			ink = true
		}
		i = next
	}
	return end
}

// fenceMarks reads a fence line: the run of backticks or tildes that opens it,
// and whatever follows the run. A line with no run of three is not a fence.
func fenceMarks(line string) (byte, int, string) {
	s := strings.TrimLeft(line, " \t")
	if len(s) == 0 || (s[0] != '`' && s[0] != '~') {
		return 0, 0, ""
	}
	n := 0
	for n < len(s) && s[n] == s[0] {
		n++
	}
	if n < 3 {
		return 0, 0, ""
	}
	return s[0], n, s[n:]
}

// turnGap is the blank ground rows between a human turn and the turn on either
// side. The band keeps its own rows, so the gap sits outside it. It is a taste
// value: raise it and the space grows on both sides.
const turnGap = 1

// bandRows draws the human turn as a filled band: a blank band row, the turn
// wrapped to the inset width, any image label, and a closing band row. All of
// them are the content width, so the band is one block of ground with the text
// inset two cells.
func (m *model) bandRows(width int, text string, images []string) [][]segment.Seg {
	band := func(s string) []segment.Seg {
		return []segment.Seg{{
			Text: padTo(s, width),
			FG:   th.Palette.RailText,
			BG:   th.Palette.RailFocusBG,
		}}
	}
	out := [][]segment.Seg{band("")}
	for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		for _, row := range wrapLineAt(line, max(width-4, 1), bandInset) {
			out = append(out, band(strings.Repeat(" ", bandInset)+row))
		}
	}
	if len(images) > 0 {
		out = append(out, band(strings.Repeat(" ", bandInset)+imageLabel(images)))
	}
	return append(out, band(""))
}

// blockCall is one tool call as the panel draws it.
type blockCall struct {
	// name is the tool's name, the panel's title row.
	name string
	// args is the call's arguments, painted as the summary under the title.
	args string
	// result is what the tool printed, empty when it printed nothing or has
	// not answered yet.
	result string
	// found says the log holds a result for this call. A call without one is
	// still out, so the panel names how long.
	found bool
	// start is when the model asked for the call, read from the log's stamp.
	// Zero when the stamp is missing or rejected, and then the panel says
	// "running" alone rather than inventing an age.
	start time.Time
	// end is when the result landed, read from the tool record's stamp. Zero
	// when the log holds no result for the call, and then there is no duration
	// to name.
	end time.Time
}

// blockResult is one tool record as the panel reads it: what the tool printed,
// and the instant the log wrote it, which is when the call landed. The pair
// rides the map the transcript indexes, so a call and its result stay one read.
type blockResult struct {
	content string
	at      time.Time
}

// blockRows draws one tool call as a panel: the tool's name on the first row,
// the args summary on dim rows, then one padded row per result line. A running
// call names how long it has been out; an empty result says so; a long result is
// capped until ctrl+o lifts the cap.
//
// There is no frame. A character cell is larger than the box glyph drawn in it,
// so a frame leaves a strip of ground between the line and the panel, and the
// tint cannot reach the edge it belongs to. The panel's own edge is the edge:
// every row runs the full content width on the block's surface.
//
// The edge is one cell of the theme's workspace bar in the call's state colour,
// then two cells of pad, the text, and two cells of pad. It marks where a block
// starts without a box, and it is its own run, so the edge and the body stay
// distinguishable in a row.
//
// A skill is the exception: its result is instructions, not output, so it is
// one line naming what loaded. The body is still in the log; a panel of it
// would bury the turn it was meant to serve.
func (m *model) blockRows(width int, c blockCall) [][]segment.Seg {
	if width < 4 {
		return nil
	}
	if c.name == "skill" {
		return m.skillRows(width, c)
	}
	// The edge and the title carry the call's state; the title's run is one
	// cell further in than the edge's. The title also carries the outcome, so a
	// settled call reads its duration and size without a row of its own.
	edge := blockStateInk(c)
	inner := max(width-blockOverhead, 1)
	out := [][]segment.Seg{m.blockTitle(width, c, edge)}
	summaryText := toolSummary(c.args)
	rank := blockRank(c.name)
	summary := blockInks{body: rank.summary, edge: edge}
	for _, line := range summaryBody(summaryText, inner, m.toolSummaryRows(summaryText)) {
		out = append(out, m.blockDimLine(width, line, summary))
	}
	var body []string
	switch {
	case !c.found:
		body = []string{runningLine(c.start, m.clock())}
	case strings.TrimSpace(c.result) == "":
		body = []string{"(no output)"}
	default:
		body = toolBody(bodyText(c.name, c.result), inner, m.toolLines())
	}
	ink := blockInks{body: rank.body, edge: edge}
	for _, line := range body {
		out = append(out, m.blockLine(width, line, ink))
	}
	// The foot closes the panel: the tint across the width, the gutter on it
	// in the call's state ink, and nothing else. Two stacked calls then read
	// as two panels with the ground row between them, not as one panel with a
	// hole.
	out = append(out, m.blockFoot(width, edge))
	return out
}

// statusTools decides both where a status is painted and whether it is read:
// these are the tools whose result carries a harness-written exit status line.
// bash appends one on every run, clean and failed. run and code append one when
// the command returned non-zero. Every other tool returns its content and no
// status: a line like that in their result is the content itself, the body
// paints it, and no state or meta is read from it.
var statusTools = map[string]bool{"bash": true, "run": true, "code": true}

// statusOf is the one predicate for whether a result carries a harness status,
// and what that status is: ok says the tool is one that writes a status line
// and the result ends with one, read through exitStatus. A tool outside
// statusTools answers false whatever its content says, so its own last line can
// never be read as a status. The lowercase is read here once, so no caller
// lowercases again.
func statusOf(name, result string) (code int, ok bool) {
	if !statusTools[strings.ToLower(name)] {
		return 0, false
	}
	return exitStatus(result)
}

// bodyText is a result as the body paints it: the harness's exit status line is
// taken off the tools that write one, so the status costs no row and skews no
// count, and the content of every other tool passes whole. The line is read
// with exitStatus, so the two can never disagree about the shape: a trailing
// line beginning "exit: " whose remainder is an integer is the status, and
// anything else is the command's own output and stays. The exec-failure branch
// appends its error line before the status, so the error line is what the
// operator is left to read. blockMeta is the only place the status appears.
func bodyText(name, result string) string {
	if _, ok := statusOf(name, result); !ok {
		return result
	}
	text := strings.TrimRight(result, "\n")
	if i := strings.LastIndexByte(text, '\n'); i >= 0 {
		return text[:i]
	}
	return ""
}

// blockFoot is the panel's last row: the tint across the content width, the
// gutter on it in the call's state ink, and nothing else. The block is frameless
// by design, so the foot is a row of the panel and not a frame: the panel
// visibly ends, and the ground row after it reads as the gap between two tinted
// panels.
func (m *model) blockFoot(width int, edge theme.RGB) []segment.Seg {
	width = max(width, 0)
	if width == 0 {
		return nil
	}
	bg := blockBG()
	return []segment.Seg{
		{Text: th.Glyphs.WorkspaceBar, FG: edge, BG: bg},
		{Text: strings.Repeat(" ", width-blockGutter), FG: edge, BG: bg},
	}
}

// skillRows is a skill load as a block of one row: the block title, then the
// foot. The gutter and the name carry the call's state ink on the block tint,
// the name run reads "⊕ skill <name>", and the outcome sits flush right through
// the same blockMeta every other block uses. The summary and the body stay off:
// a skill's result is instructions, and a panel of them would bury the turn the
// load was meant to serve. The title clips the name rather than wrapping it, so
// the one-row promise holds at every width the block paints at.
func (m *model) skillRows(width int, c blockCall) [][]segment.Seg {
	// The mark rides the name, so it takes the state ink the name takes and
	// clips with it: the painted title reads "⊕ skill <name>".
	name := skillMark + " skill"
	if short := toolSummary(c.args); short != "" {
		name += " " + short
	}
	out := [][]segment.Seg{m.blockTitle(width, blockCall{
		name:   name,
		args:   c.args,
		result: c.result,
		found:  c.found,
		start:  c.start,
		end:    c.end,
	}, blockStateInk(c))}
	out = append(out, m.blockFoot(width, blockStateInk(c)))
	return out
}

// skillMark is the mark a skill load paints before its name, the same mark the
// transcript's tool-load line carries.
const skillMark = "⊕"

// blockInkRank is the two inks a tool's block paints its content in, ranked by
// what the output is for. One table, read once per block, so the summary and the
// body can never drift apart.
type blockInkRank struct {
	summary theme.RGB
	body    theme.RGB
}

// blockRank reads the ranking for one tool's name. For bash, write and edit the
// command is the artefact and the dump is context, so the summary paints
// RailHeader, brighter than the body's RailDim. For read, code, ask and any mcp
// call the output is the answer, so the summary paints RailDim and the body
// RailText. An unknown name keeps the answer ranking, because a new tool's
// output is more likely the answer than noise.
func blockRank(name string) blockInkRank {
	switch strings.ToLower(name) {
	case "bash", "write", "edit":
		return blockInkRank{summary: th.Palette.RailHeader, body: th.Palette.RailDim}
	}
	return blockInkRank{summary: th.Palette.RailDim, body: th.Palette.RailText}
}

// blockStateInk is the colour of the call's edge and its name: a call still out
// is working, a failed call is an error, and every other answered call is done.
// failed reads the shape of the result, not a search of it, so a command whose
// own output mentions an error is still its command's business.
func blockStateInk(c blockCall) theme.RGB {
	switch {
	case !c.found:
		return th.States["working"].Colour
	case c.failed():
		return th.States["error"].Colour
	}
	return th.States["done"].Colour
}

// failed says the call went wrong. Two shapes say so, and the shape of the
// result decides which rule reads it. A result that carries an exit line is a
// command's own business: bash appends its status on every run, clean and
// failed, so its result always ends with the fact, and a non-zero status is the
// failure. Every other tool reports its own refusal as one line beginning
// "error: ", so that is the fallback: one line, no exit line, the prefix. A
// result with more lines and no exit line is not a refusal: a command's output
// can begin with those bytes, and a tool that always reports a status never
// produces the shape.
func (c blockCall) failed() bool {
	code, hasStatus := statusOf(c.name, c.result)
	if hasStatus {
		return code != 0
	}
	return strings.HasPrefix(c.result, "error: ") && !strings.Contains(c.result, "\n")
}

// span is how long the call took: the assistant message's stamp to the result's.
// Zero when either stamp is missing, and then the title names no duration
// rather than inventing one.
func (c blockCall) span() time.Duration {
	if !c.found || c.start.IsZero() || c.end.IsZero() {
		return 0
	}
	if d := c.end.Sub(c.start); d > 0 {
		return d
	}
	return 0
}

// blockMinSpan is the shortest duration the title names. A call that came back
// under a tenth of a second has no whole tenth to report, and "0.0s" reads as a
// stuck counter; the tick and the size say enough on their own.
const blockMinSpan = 100 * time.Millisecond

// blockDuration is how long a call ran, in the units runningLine already picks:
// seconds under a minute, minutes under an hour, and hours with their minutes
// above.
func blockDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

// exitStatus reads the status registry.bash appends to a failed result. The line
// is appended last, so only the last line is read: a command whose own output
// happens to say "exit: 1" is not the call's status. A result the output cap cut
// before the line reads as no status at all.
func exitStatus(result string) (int, bool) {
	text := strings.TrimRight(result, "\n")
	last := text[strings.LastIndexByte(text, '\n')+1:]
	rest, ok := strings.CutPrefix(last, "exit: ")
	if !ok {
		return 0, false
	}
	code, err := strconv.Atoi(strings.TrimSpace(rest))
	if err != nil {
		return 0, false
	}
	return code, true
}

// blockMeta is the call's outcome on its title row: the outcome, then the
// duration, then the size. A settled call reads a tick, and a failed one reads
// its exit status instead. A call still out has no outcome and no size, so its
// meta is the running line alone.
func (m *model) blockMeta(c blockCall) string {
	if !c.found {
		return runningLine(c.start, m.clock())
	}
	outcome := th.States["done"].Glyph
	if c.failed() {
		if code, ok := statusOf(c.name, c.result); ok {
			outcome = fmt.Sprintf("exit %d", code)
		} else {
			outcome = "error"
		}
	}
	parts := []string{outcome}
	if d := c.span(); d >= blockMinSpan {
		parts = append(parts, blockDuration(d))
	}
	return strings.Join(append(parts, sizeBytes(len(c.result))), " ")
}

// ageKey is a waiting call's age in whole seconds, kept non-zero so it can never
// be mistaken for the "nothing waiting" key. Every label the block paints is
// derived from this age, so a key that moves once a second is fine enough for
// all of them: the second, minute and hour boundaries of the label all fall on a
// second boundary. The cost is one rows rebuild per second while a call is out,
// which is a tenth of what one tick of a long session already does.
func ageKey(start, now time.Time) int {
	d := now.Sub(start)
	if d < 0 {
		d = 0
	}
	return int(d.Seconds()) + 1
}

// runningLine is a call with no result as the operator asks it: how long the
// wait has been. It names the coarsest unit that is still honest, seconds under
// a minute, minutes under an hour, and hours with their minutes above, so a
// long command reads as long instead of as a spinner that never moves.
//
// A call whose start is unknown still says it is running. An invented age would
// be worse than a short label.
func runningLine(start, now time.Time) string {
	if start.IsZero() {
		return "running"
	}
	d := now.Sub(start)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Second:
		// A call that has been out for no whole second has no age to name. A
		// "0s" would read as a stuck counter.
		return "running"
	case d < time.Minute:
		return fmt.Sprintf("running for %ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("running for %dm", int(d.Minutes()))
	default:
		return fmt.Sprintf("running for %dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

// clock is the instant a running block measures against. The live view leaves
// now zero, so the wall clock is the answer; a test pins it.
func (m *model) clock() time.Time {
	if m.now.IsZero() {
		return time.Now()
	}
	return m.now
}

// toolSummaryRows is how much of a tool's summary the block shows: everything
// when the operator expands it, the script cap for a command written as a
// script, and the three rows a one line command is worth otherwise. ctrl+o lifts
// this cap as it lifts the body's, so a script that runs past the cap is behind
// the same key and not cut off with no way to read it.
func (m *model) toolSummaryRows(summary string) int {
	if m.expandTools {
		return 1 << 20
	}
	if strings.Contains(summary, "\n") {
		return toolScriptLines
	}
	return toolSummaryLines
}

// toolLines is how much of a tool result the block shows: the cap by default,
// everything when the operator expands it.
func (m *model) toolLines() int {
	if m.expandTools {
		return 1 << 20
	}
	return toolBodyLines
}

// toolBody wraps the result to the inside of the block and caps it, because a
// result that prints a thousand lines would bury the conversation.
func toolBody(result string, width, maxLines int) []string {
	var out []string
	for _, line := range strings.Split(strings.TrimRight(result, "\n"), "\n") {
		out = append(out, wrapLineAt(line, max(1, width), blockInset)...)
	}
	if len(out) > maxLines {
		more := len(out) - maxLines
		out = append(out[:maxLines], fmt.Sprintf("… %d more lines", more))
	}
	return out
}

// summaryBody wraps the args summary to the inside of the block and caps it at
// maxLines rows, because the top border holds only the name. The cap's last row
// names the rows it left out, so a long command says how much of it is off
// screen. The caller picks the cap: a script earns more rows than a one line
// command, so a here-doc is shown as the lines the operator wrote.
//
// A script's lines are expanded and wrapped at column 0, not at the block's
// inset: a tab in a Makefile recipe means the next tab stop from the start of
// its own line, and measuring it from the inset would flatten the recipe the
// operator needs to copy back. The expanded line lands at blockInset as one
// unit, so its relative indentation survives. A single line summary keeps the
// inset column, because a tab there is alignment against the terminal and not a
// script's structure.
func summaryBody(summary string, width, maxLines int) []string {
	if strings.TrimSpace(summary) == "" {
		return nil
	}
	var out []string
	for i, line := range strings.Split(summary, "\n") {
		if i == 0 {
			out = append(out, wrapLineAt(line, max(1, width), blockInset)...)
			continue
		}
		out = append(out, wrapLineAt(line, max(1, width), 0)...)
	}
	if len(out) > maxLines {
		more := len(out) - maxLines
		out = append(out[:maxLines], fmt.Sprintf("… %d more rows", more))
	}
	return out
}

// toolSummary is the argument line as one string. A known key reads as a
// command or a path; otherwise the raw JSON is the honest thing to show.
func toolSummary(args string) string {
	var obj map[string]any
	if json.Unmarshal([]byte(args), &obj) == nil {
		for _, key := range []string{"command", "path", "url", "query", "pattern", "name", "prompt"} {
			if s, ok := obj[key].(string); ok && strings.TrimSpace(s) != "" {
				return summaryOf(s)
			}
		}
	}
	return collapse(args)
}

// summaryOf keeps the lines of a value that was written as a script: a here-doc
// or a python block is whitespace sensitive, and folding it to one line would
// cut a token in half and the block with it. A single line value still
// collapses, because that is what keeps a path and a raw JSON argument on one
// line. A trailing newline is dropped, since a blank last row is the cap's
// business and not the command's; the lines under the first are kept verbatim,
// leading whitespace included, so an indented block stays an indented block.
func summaryOf(s string) string {
	if strings.Contains(s, "\n") {
		return strings.TrimRight(s, "\n")
	}
	return collapse(s)
}

// collapse folds whitespace so an argument summary stays one line.
func collapse(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// imageLabel names the images attached to a turn, for the transcript.
func imageLabel(images []string) string {
	names := make([]string, len(images))
	for i, path := range images {
		names[i] = filepath.Base(path)
	}
	label := fmt.Sprintf("%d image", len(names))
	if len(names) > 1 {
		label = fmt.Sprintf("%d images", len(names))
	}
	return label + "  ·  " + strings.Join(names, ", ")
}

// sizeBytes names a byte count in the units a summary line uses.
func sizeBytes(n int) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}

// blockTitle is the panel's first row: the tool's name in the call's state ink,
// riding the surface rather than sitting on a border above it, and the call's
// outcome flush right in the dim ink. The row is built the way rowWithHint builds
// a picker row: two runs and a stretch of the surface between them.
//
// The name sits flush against the edge. It is the panel's label and not its
// content: the pad indents what the tool printed, and the name is what says
// whose output that indentation belongs to. Only the trailing pad is kept, so
// the outcome still stands off the last cell.
//
// The name is what identifies the row, so it is the last thing to give way. The
// meta is elided from its tail at half the content width, and dropped whole when
// the row has no room for a name and any meta at all. A name wider than the room
// it keeps is cut at the edge, as it always was.
func (m *model) blockTitle(width int, c blockCall, edge theme.RGB) []segment.Seg {
	width = max(width, 0)
	if width == 0 {
		return nil
	}
	room := max(width-blockTitleOverhead, 0)
	name := markdown.Sanitize(c.name, max(room, 1))
	left := cells.Cells(name)

	// The half-width ceiling is the first bound, so the meta can never squeeze
	// the name. What the meta can take beyond it is the cells the name leaves
	// of the inner width, less the gap: a meta the ceiling allowed but the row
	// cannot hold is elided from its tail, never cut bare, so a byte count is
	// never read as a wrong one. A room that cannot hold the mark and one cell
	// of meta drops the meta whole.
	metaRoom := max(room/2, 1)
	if have := room - left - blockTitleGap; have < metaRoom {
		metaRoom = have
	}
	meta := m.blockMeta(c)
	if meta != "" && left < room {
		meta = segment.Elide(meta, metaRoom, th.Glyphs.ElideMark())
	}
	if meta == "" || cells.Cells(meta) > room-left-blockTitleGap {
		return m.titleRow(width, cells.Clip(name, room), blockInks{body: edge, edge: edge})
	}
	// The name opens the row on the edge and the meta closes it with the
	// trailing pad, and the gap takes exactly the cells the name leaves of the
	// inner width, so the runs total the content width.
	gap := max(room-left-cells.Cells(meta), 0)
	return []segment.Seg{
		{Text: th.Glyphs.WorkspaceBar, FG: edge, BG: blockBG()},
		{Text: name + strings.Repeat(" ", gap), FG: edge, BG: blockBG()},
		{Text: meta + strings.Repeat(" ", blockPad), FG: th.Palette.RailDim, BG: blockBG()},
	}
}

// blockTitleGap is the fewest cells of surface between a call's name and its
// outcome, so the two never run together into one word.
const blockTitleGap = 1

// blockTitleOverhead is what a title row spends of the content width: the edge
// and the trailing pad. A title does not pay the body's leading pad, because the
// name is the panel's label and the pad indents the content under it.
const blockTitleOverhead = blockGutter + blockPad

// titleRow is one title row that carries no outcome: the edge, the name against
// it, then the surface to the content width.
func (m *model) titleRow(width int, text string, in blockInks) []segment.Seg {
	width = max(width, 0)
	if width == 0 {
		return nil
	}
	inner := max(width-blockGutter, 0)
	return []segment.Seg{
		{Text: th.Glyphs.WorkspaceBar, FG: in.edge, BG: blockBG()},
		{Text: padTo(text, inner), FG: in.body, BG: blockBG()},
	}
}

// blockBG is the panel's surface: the rail ground lifted toward the palette's
// green, so a call reads as its own surface against an answer. The amount is
// taste, so it is a constant here rather than a theme key.
func blockBG() theme.RGB {
	return mixRGB(th.Palette.RailBG, th.Accents[5], 0.14)
}

// blockLine is one body row of the panel, in the ink the tool's output earns.
func (m *model) blockLine(width int, text string, in blockInks) []segment.Seg {
	return m.blockRow(width, text, in)
}

// blockDimLine is one summary row: the dim ink, so the command reads as context
// and the result as the answer.
func (m *model) blockDimLine(width int, text string, in blockInks) []segment.Seg {
	return m.blockRow(width, text, in)
}

// blockInks are the two colours one panel row paints: the text's ink and the
// edge's. The edge is the call's state mark, the body is the tool's own ink.
type blockInks struct {
	body theme.RGB
	edge theme.RGB
}

// blockRow is one panel row: the edge, two cells of pad, the text padded to the
// panel's inner width, two cells of pad, all on the panel's surface. The edge is
// its own run, so a row reads as one cell of state and one run of body. The
// two-cell pad keeps a tab at the start of a line on the stop the wrapped text
// was measured at.
//
// The row is clipped to the content width, so a pane too narrow for the edge and
// its pads paints what fits instead of a row wider than the frame.
func (m *model) blockRow(width int, text string, in blockInks) []segment.Seg {
	width = max(width, 0)
	if width == 0 {
		return nil
	}
	inner := max(width-blockOverhead, 0)
	body := "  " + padTo(cells.Clip(text, inner), inner) + "  "
	return []segment.Seg{
		{Text: th.Glyphs.WorkspaceBar, FG: in.edge, BG: blockBG()},
		{Text: padTo(body, width-blockGutter), FG: in.body, BG: blockBG()},
	}
}

// headerFloor is the cells the left half keeps before the bill gives way. A
// header with no name says nothing about where the view runs, which is the one
// reason the name is there at all, so the bill elides into its own tail instead
// of crowding the name off a narrow pane.
const headerFloor = 8

// headerRow is the frame's identity and its bill: the workspace's base name,
// then the model, on the left; the measured bill flush right. The base name is
// the working directory's last path element, because that is the part worth
// reading; when the pane is too narrow for the whole name it is cut from the
// head, so the end of the name is what survives and two checkouts whose names
// differ at the end still read apart. The session is not named: the screen is
// one conversation, so its name is the one fact the header can do without, and
// the bill is the fact that moves every turn.
func (m *model) headerRow(l layout) []segment.Seg {
	model := shortModel(m.modelID)
	name, sep := "", ""
	if m.workspace != "" {
		// filepath.Base drops a trailing separator, so a path written with one
		// still paints the directory's own name.
		name, sep = filepath.Base(m.workspace), " · "
	}
	var right []segment.Seg
	if bill := m.meter(); bill != "" {
		right = append(right, segment.Seg{Text: bill, FG: m.meterFG(), BG: th.Palette.RailBG})
	}
	// The bill gives way down to one cell so the left half keeps its floor: a
	// narrow pane still names where the view runs.
	right = trimRight(right, max(l.width-headerFloor-1, 1))
	left := headerLeft(name, sep, model, m.gateLabel(), l.width-segment.SegCells(right)-1)
	return m.row(l, spread(left, right, l.width))
}

// headerLeft is the header's left half in the room the bill leaves: the base
// name, then the model, then the tool gate while it is on. The name is the half
// that says where the view runs, so it is served first and cut from the head
// when the pane is narrow, which keeps the end of the name. The model follows
// only when the whole name fits, because a model clipped to two cells is not a
// name an operator can use. The gate is the last field and whole or absent: a
// clipped "gate 1" would be a count the operator reads wrong, and the header is
// the one place that says a run will ask before every call.
func headerLeft(name, sep, model, gate string, room int) []segment.Seg {
	if room < 1 {
		return nil
	}
	if name == "" {
		out := []segment.Seg{{Text: cells.Clip(model, room), FG: th.Palette.RailDim, BG: th.Palette.RailBG}}
		if gate != "" && room-cells.Cells(out[0].Text) >= cells.Cells(sep)+cells.Cells(gate) {
			out = append(out, segment.Seg{Text: sep + gate, FG: th.Palette.RailDim, BG: th.Palette.RailBG})
		}
		return out
	}
	nameSeg := func(text string) segment.Seg {
		return segment.Seg{Text: text, FG: th.Palette.RailHeader, BG: th.Palette.RailBG, Bold: true}
	}
	modelSeg := func(text string) segment.Seg {
		return segment.Seg{Text: sep + text, FG: th.Palette.RailDim, BG: th.Palette.RailBG}
	}
	// The whole name and the whole model, when the row holds both.
	if rest := room - cells.Cells(name) - cells.Cells(sep); rest >= cells.Cells(model) {
		out := []segment.Seg{nameSeg(name), modelSeg(model)}
		if gate != "" && rest-cells.Cells(model) >= cells.Cells(sep)+cells.Cells(gate) {
			out = append(out, modelSeg(gate))
		}
		return out
	}
	// The whole name alone, with as much model as the rest of the row buys. The
	// gate is dropped here: a name and a clipped model already spend the room.
	if rest := room - cells.Cells(name) - cells.Cells(sep); rest > 0 {
		return []segment.Seg{nameSeg(name), modelSeg(cells.Clip(model, rest))}
	}
	return []segment.Seg{nameSeg(cells.ClipTail(name, room))}
}

// billSep is the separator the bill's fields are joined by. The bill is built
// from fields: the measured prompt, the session cost, the open turn's cost, its
// round count and the share of the window.
const billSep = " · "

// trimRight cuts a run from its head so it fits budget cells, marking the cut
// with the elide mark. A run that already fits is untouched.
//
// The cut lands on a field boundary, never inside one. A bill cut mid-number
// paints a fragment like "$0.42000…" with no unit beside it, and a cut just past
// a separator leaves the separator leading the run, so the row reads
// "dm · mod · $0.42000". So the fold keeps the last whole fields that fit and
// drops the rest: a folded bill is a whole field or fields, or it is absent.
func trimRight(segs []segment.Seg, budget int) []segment.Seg {
	if segment.SegCells(segs) <= budget {
		return segs
	}
	// The bill is one run of plain text, so its fields are a split of its
	// string.
	var text string
	for _, seg := range segs {
		text += seg.Text
	}
	fields := strings.Split(text, billSep)
	// The mark and its space lead, and whole fields follow: "… · 1% of 1M" or
	// "… $0.42000". One shape, whether or not the cut landed on a boundary.
	lead := th.Glyphs.ElideMark() + " "
	for kept := len(fields) - 1; kept >= 1; kept-- {
		form := lead + strings.Join(fields[len(fields)-kept:], billSep)
		if cells.Cells(form) > budget {
			continue
		}
		out := append([]segment.Seg{}, segs...)
		out[0].Text = form
		return out[:1]
	}
	// No whole field fits: the bill is absent rather than a fragment of one.
	return nil
}

// The meter's two warnings, as a share of the model's window. Amber says the
// conversation is filling; red says the next long turn can be refused, which is
// the moment to fold it or start again. Nothing acts on either: the operator
// reads the colour and decides.
const (
	meterWarnPct  = 70
	meterAlertPct = 90
)

// meterFG is the bill's colour, from the same measured share the bill prints.
// A session that cannot measure its prompt keeps the dim colour: a warning it
// cannot back with a number is noise.
func (m *model) meterFG() theme.RGB {
	switch {
	case !m.known:
		return th.Palette.RailDim
	case m.used >= meterAlertPct:
		return th.Palette.RailDiffDel
	case m.used >= meterWarnPct:
		return th.Palette.RailWorking
	}
	return th.Palette.RailDim
}

// meter is the measured bill, read from the same snapshot the rows are built
// from. The header paints the bill first, and reading it builds the transcript,
// so the body's own read hits the cache this one warmed.
func (m *model) meter() string {
	if m.log == nil {
		return ""
	}
	m.transcript(m.layoutOf().width)
	return m.bill
}

// ruleLead is the rule glyphs before the busy caption: enough that the row
// reads as a rule that has started, short enough to leave the caption its
// label. It gives way first when the pane is narrow.
const ruleLead = 6

// ruleRow is the horizontal rule above the prompt. It is the dim grey for a
// message to the model, because the rule is chrome. It is the warn amber for a
// command, because the mode is the widest mark the frame has and the bar that
// separates the input from the content should say so too.
//
// While a turn runs the row sets the spinner and its label into the rule. The
// spinner belongs on the row the frame always paints, so the busy mark is
// steady there instead of arriving and leaving with a status line. An idle rule
// is one unbroken run of glyphs, as it has always been.
func (m *model) ruleRow(l layout) []segment.Seg {
	fg := th.Palette.RailDim
	if isLocalLine(m.prompt) {
		fg = warnInk()
	}
	rule := func(n int) string {
		return strings.Repeat(th.Glyphs.BorderHorizontal, max(n, 0))
	}
	caption, head := m.ruleCaption(l.width)
	if caption == "" {
		return m.row(l, []segment.Seg{{Text: rule(l.width), FG: fg, BG: th.Palette.RailBG}})
	}
	return m.row(l, []segment.Seg{
		{Text: rule(head), FG: fg, BG: th.Palette.RailBG},
		{Text: caption, FG: th.States["working"].Colour, BG: th.Palette.RailBG},
		{Text: rule(l.width - head - cells.Cells(caption)), FG: fg, BG: th.Palette.RailBG},
	})
}

// ruleCaption is the busy mark as the rule paints it, and the rule glyphs that
// lead it. The mark is a space, the spinner frame, the label, then a space. It
// is empty when no turn is running, and empty when the row cannot hold the
// spinner with one glyph of rule on either side, because a rule that reads as
// no rule at all is worse than no busy mark.
//
// The lead is ruleLead while the row has room, and shrinks before the label
// does. A label wider than what is left is clipped, then dropped whole, so the
// row never paints past the pane and never loses the rule it is.
func (m *model) ruleCaption(width int) (caption string, head int) {
	if !m.busy {
		return "", 0
	}
	label := m.busyLabel()
	bare := " " + spinnerFrames[m.spin%len(spinnerFrames)] + " "
	// The two spaces around the spinner's row, and the one after it. Two more
	// cells are the rule's own, one each side.
	if cells.Cells(bare)+3 > width {
		return "", 0
	}
	// fit clips the label to what the row holds once the lead, the trailing
	// space and the cells of rule are paid for. A clipped label may end on the
	// space the cut landed in, so the cut is trimmed.
	fit := func(room int) string {
		return strings.TrimRight(cells.Clip(label, room), " ")
	}
	room := width - ruleLead - cells.Cells(bare) - 2
	if room >= 1 {
		return bare + fit(room) + " ", ruleLead
	}
	// No room for a lead: keep one glyph each side and clip the label to fit.
	room = width - cells.Cells(bare) - 3
	if room < 1 {
		return bare, min(ruleLead, width-cells.Cells(bare)-1)
	}
	return bare + fit(room) + " ", 1
}

// promptMaxRows caps the prompt block. A line with more rows than this keeps
// the block at eight and windows over the line, so a pasted wall of text cannot
// bury the conversation.
const promptMaxRows = 8

// promptRoom is the cells of text a prompt row holds at width. A message spends
// no cell on an indent, so its first cell is the first cell of the content and
// the caret has one place to be. A command line spends its mode mark and a space
// before its text, so its text is that much narrower and the row is no wider
// than a message's.
func (m *model) promptRoom(width int) int {
	return max(width-m.promptLead(), 0)
}

// promptLead is the cells a prompt row spends before the line's text: the mode's
// mark and a space on a command, and nothing at all on a message to the model.
func (m *model) promptLead() int {
	if isLocalLine(m.prompt) {
		return cells.Cells(th.States["shell"].Glyph) + 1
	}
	return 0
}

// promptRow is one row of the prompt block: the runes of the line it holds, as
// indexes into the line. A newline between two rows belongs to neither, so it
// paints nothing: the row break is what it does. An empty range at the end of
// the line is the row a caret past the last cell sits on.
type promptRow struct {
	start, end int
}

// promptRuneCells is the cells one rune of the line paints. ASCII is one cell
// and is asked for every rune of every frame, so it is answered without a
// lookup. A placeholder rune measures its label, so it wraps as one unit and
// never re-wraps the block behind it.
func promptRuneCells(store []pasteBlock, r rune) int {
	if r < utf8.RuneSelf {
		return 1
	}
	if b, ok := placeholderBlock(store, r); ok {
		return cells.Cells(b.label)
	}
	return cells.Cells(string(r))
}

// promptFit is the line as the block paints it: the row each part of the line
// lands on, and the row and column the caret lands on. The column is counted in
// cells from the row's first text cell.
type promptFit struct {
	rows     []promptRow
	caretRow int
	caretCol int
}

// promptFitOf wraps the line to the room by cells, so the caret maps one to one
// onto a row and a column. A newline always starts a new row, before any wrap:
// the typed newline is the row break, and the caret after it sits at column 0.
// A row holds at most room cells of text; a wide rune that does not fit what is
// left of the row starts the next one, so its two cells are never split, and a
// cluster wider than the whole room takes a row of its own. A caret at the end
// of a row that is already full needs a cell of its own, so the block grows one
// empty row and the caret sits on it. An empty line is one row.
func promptFitOf(prompt []rune, caret, room int, store []pasteBlock) promptFit {
	if room < 1 {
		return promptFit{rows: []promptRow{{0, 0}}}
	}
	rows := []promptRow{}
	start, used := 0, 0
	for i, r := range prompt {
		if r == '\n' {
			rows = append(rows, promptRow{start, i})
			start, used = i+1, 0
			continue
		}
		w := promptRuneCells(store, r)
		if used+w > room && i > start {
			rows = append(rows, promptRow{start, i})
			start, used = i, 0
		}
		used += w
	}
	rows = append(rows, promptRow{start, len(prompt)})

	caret = min(max(caret, 0), len(prompt))
	// The caret belongs to the last row that starts at or before it. A soft
	// wrap starts its next row at the index a caret at the row's end holds,
	// so that caret goes to the next row. A newline does not start a row there,
	// so a caret before the newline stays on the row it ends.
	row := 0
	for i := 1; i < len(rows); i++ {
		if rows[i].start > caret {
			break
		}
		row = i
	}
	// The column is counted in painted cells, so a caret behind a placeholder
	// sits where the label ends and not where one rune ends.
	col := cells.Cells(paintRunes(store, prompt[rows[row].start:caret]))
	if col == room && caret == len(prompt) {
		rows = append(rows, promptRow{caret, caret})
		return promptFit{rows: rows, caretRow: len(rows) - 1, caretCol: 0}
	}
	// A cluster wider than the room, or a caret before a newline after a full
	// row, paints clipped: the caret marks its row rather than running past it.
	return promptFit{rows: rows, caretRow: row, caretCol: min(col, room-1)}
}

// warnInk is the amber a warning paints in: the rail's working state, the
// meter's warn band, and the command mode. One colour, so an operator learns it
// once and reads it everywhere.
func warnInk() theme.RGB { return th.Palette.RailWorking }

// promptInk is the ink the prompt block uses. A line that starts with "!" is a
// shell command, not a message for the model: it paints in the warn amber, so
// the mode is visible before enter is pressed. The amber contrasts 10.9:1
// against the rail ground, far past the 4.5:1 the body ink clears, so the mode
// costs no legibility.
func (m *model) promptInk() theme.RGB {
	if isLocalLine(m.prompt) {
		return warnInk()
	}
	return th.Palette.RailText
}

// promptGlyph opens a command line: the shell mark and a space, in the warn
// amber. A message to the model has no glyph at all: the field is a plain block
// and the caret is the only mark in it. Only a command keeps the mark, because
// the mode is the one thing the field must say before enter is pressed, and the
// mark carries the colour so the glyph and the ink agree.
func (m *model) promptGlyph() segment.Seg {
	return segment.Seg{Text: th.States["shell"].Glyph + " ", FG: warnInk(), BG: th.Palette.RailBG}
}

// isLocalLine reports whether the line is a shell command: the "!" prefix the
// enter door splits on. It reads the trimmed line, so a stray leading space
// does not hide the mode the operator is in.
func isLocalLine(prompt []rune) bool {
	for _, r := range prompt {
		if unicode.IsSpace(r) {
			continue
		}
		return r == '!'
	}
	return false
}

// promptHeight is the block's height at width: the line's rows, capped at
// promptMaxRows.
func (m *model) promptHeight(width int) int {
	return min(len(promptFitOf(m.prompt, m.caret, m.promptRoom(width), m.pastes).rows), promptMaxRows)
}

// promptRowsOf lays the prompt block: one row per wrapped or newline-broken row
// of the line, one cell of indent at every row's head, the row's text, the
// caret as reverse video where it lands, and the row's ground to the content
// width. Past promptMaxRows the block keeps its rows and windows over the line,
// so the row the caret is on is always painted.
func (m *model) promptRowsOf(l layout) []rowRun {
	room := m.promptRoom(l.width)
	height := max(l.promptRows, 1)
	out := make([]rowRun, 0, height)
	if room < 1 {
		// Too narrow for the indent and nothing else: the rows are ground alone.
		for i := 0; i < height; i++ {
			out = append(out, rowRun{segs: m.row(l, []segment.Seg{ground(l.width)}), caret: -1})
		}
		return out
	}
	fit := promptFitOf(m.prompt, m.caret, room, m.pastes)
	start := min(max(fit.caretRow-height+1, 0), max(len(fit.rows)-height, 0))
	for i := 0; i < height; i++ {
		out = append(out, m.promptBlockRow(l, fit, start+i, room))
	}
	return out
}

// promptBlockRow paints one row of the block: the indent, the row's text, the
// caret cell where the caret lands, and the ground to the content width. It is
// handed the line's row at index at, which the window chose.
func (m *model) promptBlockRow(l layout, fit promptFit, at, room int) rowRun {
	fg, bg := m.promptInk(), th.Palette.RailBG
	run := func(text string) segment.Seg {
		return segment.Seg{Text: text, FG: fg, BG: bg}
	}
	runs := []segment.Seg{}
	if l.margin > 0 {
		runs = append(runs, m.marginSeg())
	}
	// A message to the model opens on its own first cell: the field is a plain
	// block with no chrome of its own, so the line starts where the content
	// starts and the caret sits under the first cell of its row. A command line
	// keeps the mode mark and a space on every row it wraps to, because the mode
	// is the one thing the field must say before enter is pressed, and the row's
	// room already paid for those cells.
	if lead := m.promptLead(); lead > 0 {
		glyph := segment.Seg{Text: strings.Repeat(" ", lead), FG: bg, BG: bg}
		if at == 0 {
			glyph = m.promptGlyph()
		}
		runs = append(runs, glyph)
	}

	row := fit.rows[at]
	caretCol := -1
	text := ""
	// from is the painted index of text's first rune: the accent's span is
	// carried into painted runes the same way, so the two agree even with a
	// placeholder label in the row. A clipped row keeps its head, so this is the
	// row's start; the caret row drops its head to keep the caret on the pane,
	// so the head's loss is counted here.
	from := paintedLen(m.pastes, m.prompt, row.start)
	// opensOnSlash says this row's first cell is the picker's own mark. The
	// slash names the mode for as long as the picker stands, so it is painted
	// in the accent and the rest of the row in the line's ink, the way the shell
	// mark names a command line. v7 paints it so in every picker frame.
	opensOnSlash := false
	if at == fit.caretRow {
		caretAt := min(max(m.caret, row.start), row.end)
		whole := paintRunes(m.pastes, m.prompt[row.start:caretAt])
		before := whole
		caretCh := " "
		after := ""
		if caretAt < row.end {
			caretCh = paintRune(m.pastes, m.prompt[caretAt])
			after = paintRunes(m.pastes, m.prompt[caretAt+1:row.end])
		}
		if cells.Cells(caretCh) > room {
			caretCh = " "
		}
		before = cells.ClipTail(before, max(room-cells.Cells(caretCh), 0))
		after = cells.Clip(after, max(room-cells.Cells(before)-cells.Cells(caretCh), 0))
		caretCol = l.margin + m.promptLead() + cells.Cells(before)
		text = before + caretCh + after
		from = paintedLen(m.pastes, m.prompt, caretAt) - len([]rune(before))
		// The head survived the clip, so the row still opens where the line does.
		opensOnSlash = row.start == 0 && before == whole
	} else {
		text = cells.Clip(paintRunes(m.pastes, m.prompt[row.start:row.end]), room)
		opensOnSlash = row.start == 0
	}
	switch {
	case opensOnSlash && m.commandPickerOpen():
		runs = append(runs, pickerSlashRuns(text, fg, bg)...)
	case m.mentionOpen():
		// The mention keeps its own span in the whole line, not in the row's
		// text: a caret in the middle of the word, or a row that clipped the
		// token's head, still paints the run that is really there, and an
		// accent on a half-clipped word would name a token the line does not
		// hold.
		// The accent's span is in the line's runes, and text's first rune is a
		// painted one, so the span is carried across before it is laid down.
		runs = append(runs, accentedRuns(text, from, paintedMention(m.pastes, m.prompt, m.mentionSpan()), fg, bg)...)
	default:
		runs = append(runs, run(text))
	}
	if pad := room - cells.Cells(text); pad > 0 {
		runs = append(runs, run(strings.Repeat(" ", pad)))
	}
	if l.margin > 0 {
		runs = append(runs, m.marginSeg())
	}
	return rowRun{segs: runs, caret: caretCol}
}

// accentedRuns lays one row's text with a span of the line in the accent and the
// rest in the given ink. The span is in the line's own rune indexes and text's
// first rune is the line's index from, so a token that sits mid-line, crosses a
// soft wrap or lost its head to a clip is painted where it really is. A row that
// holds no part of the span is one run.
func accentedRuns(text string, start int, span mention, fg, bg theme.RGB) []segment.Seg {
	if span.end <= start {
		return []segment.Seg{{Text: text, FG: fg, BG: bg}}
	}
	whole := []rune(text)
	lo := min(max(span.start-start, 0), len(whole))
	hi := min(max(span.end-start, lo), len(whole))
	out := make([]segment.Seg, 0, 3)
	if head := string(whole[:lo]); head != "" {
		out = append(out, segment.Seg{Text: head, FG: fg, BG: bg})
	}
	if mark := string(whole[lo:hi]); mark != "" {
		out = append(out, segment.Seg{Text: mark, FG: th.Palette.BarAccent, BG: bg})
	}
	if tail := string(whole[hi:]); tail != "" {
		out = append(out, segment.Seg{Text: tail, FG: fg, BG: bg})
	}
	return out
}

// pickerSlashRuns lays one row's text with the picker's leading slash in the
// accent and the rest in the line's ink. A row whose head was clipped no longer
// opens on the slash, and it paints as one run in the line's ink.
func pickerSlashRuns(text string, fg, bg theme.RGB) []segment.Seg {
	r, n := utf8.DecodeRuneInString(text)
	if r != '/' {
		return []segment.Seg{{Text: text, FG: fg, BG: bg}}
	}
	out := []segment.Seg{{Text: text[:n], FG: th.Palette.BarAccent, BG: bg}}
	if rest := text[n:]; rest != "" {
		out = append(out, segment.Seg{Text: rest, FG: fg, BG: bg})
	}
	return out
}

// queuedRows lays the queue block: one row per message the turn has not read
// yet, marked steer or follow-up. The strip is the operator's own text, so it
// sits above the attachment strip and above the line, and the mark is what says
// which door the line went through.
//
// Every row is elided to the content width and padded to it, so the block never
// paints a row wider than the pane. The count is layoutOf's, which caps the
// block so one body row survives for the conversation.
func (m *model) queuedRows(l layout) [][]segment.Seg {
	// The block's row count is layoutOf's, which already capped it so one body
	// row survives. Slicing by it keeps the paint and the geometry in step.
	held := m.queued
	if l.queuedRows < len(held) {
		held = held[:max(l.queuedRows, 0)]
	}
	out := make([][]segment.Seg, 0, len(held))
	for _, line := range held {
		out = append(out, m.row(l, m.queuedRow(l, line)))
	}
	return out
}

// queuedRow is one queued message: its mark, then its text elided to what the
// row leaves, then ground to the content width.
func (m *model) queuedRow(l layout, line sin.QueuedLine) []segment.Seg {
	mark := "steer  "
	if line.Kind == "follow-up" {
		mark = "follow  "
	}
	head := segment.Seg{Text: mark, FG: th.Palette.BarAccent, BG: th.Palette.RailBG}
	room := max(l.width-cells.Cells(mark), 0)
	text := segment.Seg{Text: cells.Elide(flattenLines(line.Input), room), FG: th.Palette.RailText, BG: th.Palette.RailBG}
	// Clip before padding, the way the attachment strip does: a mark is wider
	// than a very narrow pane, and a row that keeps it would paint past the
	// edge. Clipping first means the pad is measured on what actually fits.
	segs := segment.ClipSegs([]segment.Seg{head, text}, l.width)
	if pad := l.width - segment.SegCells(segs); pad > 0 {
		segs = append(segs, segment.Seg{
			Text: strings.Repeat(" ", pad),
			FG:   th.Palette.RailBG,
			BG:   th.Palette.RailBG,
		})
	}
	return segs
}

// stripRow is the attachment strip above the prompt: what is waiting to be sent,
// and the key that drops it. It exists only while images are attached, so a line
// typed alone keeps the row.
func (m *model) stripRow(l layout) []segment.Seg {
	segs := []segment.Seg{
		{Text: imageLabel(m.images), FG: th.Palette.BarAccent, BG: th.Palette.RailBG},
		{Text: "  ·  ctrl+x clears", FG: th.Palette.RailDim, BG: th.Palette.RailBG},
	}
	segs = segment.ClipSegs(segs, l.width)
	if pad := l.width - segment.SegCells(segs); pad > 0 {
		segs = append(segs, segment.Seg{
			Text: strings.Repeat(" ", pad),
			FG:   th.Palette.RailBG,
			BG:   th.Palette.RailBG,
		})
	}
	return m.row(l, segs)
}

// idleHints is the hint row an empty prompt wears: the prefixes the field
// understands. It is built by the same hintbar every other row uses, so the caps
// and the pipes match the picker's bar.
func idleHints() []hintbar.Hint {
	return []hintbar.Hint{
		{Keys: []string{"/"}, Label: "commands"},
		{Keys: []string{"@"}, Label: "files"},
		{Keys: []string{"!"}, Label: "shell"},
	}
}

// promptIdle reports whether the field is the frame's only surface and nothing
// is typed on it, which is when the footer may teach the prefixes. A picker or a
// list owns the line, a panel owns the body, and the annotate mode owns both its
// own strip and every key: under any of them the hint would teach keys the frame
// does not honour, so the hint waits. The file list is asked the same way and not
// by its token alone: a token holds text, so the empty line never opens one, and
// it is named here so a future door cannot open it on nothing.
func (m *model) promptIdle() bool {
	return len(m.prompt) == 0 && !m.pickerOpen() && !m.resumeOpen && !m.modelOpen &&
		!m.keyOpen && !m.mentionOpen() && !m.notesOpen && m.panel == nil && !m.annotate
}

// footerRow is the row that speaks only when it has something to say: a notice,
// the scroll position, the picker's keys, or the busy mark when the rule has no
// row to carry it. The bill lives on the header and the busy mark lives in the
// rule, so an idle frame paints plain ground here and the chrome stays off the
// operator's eye. The layout keeps the row either way, so nothing jumps when the
// footer has a word to add.
func (m *model) footerRow(l layout) []segment.Seg {
	// Only the picker wears a bar: its keys are the only ones live behind it,
	// and it has no command line to reach /keybindings from.
	var hints []hintbar.Hint
	if m.resumeOpen {
		hints = []hintbar.Hint{
			{Keys: []string{"enter"}, Label: "open"},
			{Keys: []string{"ctrl+d"}, Label: "delete"},
			{Keys: []string{"esc"}, Label: "quit"},
		}
	}
	// An idle empty prompt names the two modes the field can be in. It is the
	// one moment the footer has a feature to teach and nothing else to say, so
	// the hint costs no fact: a notice, a scroll, a busy mark or a picker takes
	// the row back, and the hint appears only when all four are quiet.
	if len(hints) == 0 && m.notice == "" && m.scrollLabel() == "" && !m.busy && m.promptIdle() {
		hints = idleHints()
	}
	if len(hints) == 0 && m.notice == "" && m.scrollLabel() == "" && !m.busyHere(l) && !m.notesHidden() {
		return m.row(l, m.ground(l.width))
	}
	bar := hintbar.Bar{
		Hints: hints,
		Right: m.statusSegs(l),
	}
	segs := segment.ClipSegs(bar.Segments(l.width, th), l.width)
	if pad := l.width - segment.SegCells(segs); pad > 0 {
		segs = append(segs, segment.Seg{
			Text: strings.Repeat(" ", pad),
			FG:   th.Palette.RailBG,
			BG:   th.Palette.RailBG,
		})
	}
	return m.row(l, segs)
}

// busyLabel is the word the busy mark carries: the run's own label, or the
// fallback when the run named none.
func (m *model) busyLabel() string {
	if m.label == "" {
		return "thinking"
	}
	return m.label
}

// busyHere reports whether the footer is the frame's only home for the busy
// mark. The rule is the mark's primary home, but layoutOf drops the rule on a
// frame too short and ruleCaption refuses it on a row too narrow, and a turn
// that runs with no mark anywhere reads as a hung program. So the mark falls
// back to the footer in exactly the case where the rule cannot paint it: when
// there is no rule row, or when the rule has no caption to paint. The rule keeps
// the mark whenever it can carry one, so the fallback never doubles it.
func (m *model) busyHere(l layout) bool {
	if !m.busy {
		return false
	}
	caption, _ := m.ruleCaption(l.width)
	return l.rule < 0 || caption == ""
}

// statusSegs is the footer's right side: what the last action said, then the
// busy mark while it has nowhere else to go, then the scroll position while the
// operator is away from the tail. The bill is not here: it is the header's.
//
// The mark is reserved its cells before the notice is given any. hintbar gives
// the right-hand runs the cells the hints leave and clips them from the head, so
// a mark appended after a long notice is the run that disappears, and a turn
// that paints no mark reads as a hung program. A clipped notice still reads as a
// notice, so the notice yields: that is the only order that keeps the mark on
// every frame the rule cannot carry it.
func (m *model) statusSegs(l layout) []segment.Seg {
	spacer := segment.Seg{Text: "  ", FG: th.Palette.RailBG, BG: th.Palette.RailBG}
	spacerCells := segment.SegCells([]segment.Seg{spacer})

	// The mark first, clipped only by the whole row: it survives every notice.
	var mark []segment.Seg
	if m.busyHere(l) {
		text := spinnerFrames[m.spin%len(spinnerFrames)] + " " + m.busyLabel()
		mark = segment.ClipSegs([]segment.Seg{
			{Text: text, FG: th.States["working"].Colour, BG: th.Palette.RailBG},
		}, max(l.width, 0))
	}
	var scroll []segment.Seg
	if label := m.scrollLabel(); label != "" {
		scroll = []segment.Seg{{Text: label, FG: th.Palette.BarAccent, BG: th.Palette.RailBG}}
	}

	// The notes column standing down on a frame too narrow to paint it. It sits
	// beside the scroll position and not in the notice, because it is a state
	// the frame is in and not something the last action said: resizing back over
	// the floor clears it without a key.
	var hidden []segment.Seg
	if m.notesHidden() {
		hidden = []segment.Seg{{
			Text: "notes hidden: under " + strconv.Itoa(notesMinCols) + " columns",
			FG:   th.Palette.BarAccent,
			BG:   th.Palette.RailBG,
		}}
	}

	// What the notice may spend: the row, less the groups beside it and the gaps
	// between them. The groups are the same list the notice is sewn in front of,
	// so the count and the paint cannot disagree: k groups cost k-1 gaps, and one
	// more gap stands between them and a notice.
	groups := 0
	room := max(l.width, 0)
	for _, group := range [][]segment.Seg{hidden, mark, scroll} {
		if len(group) == 0 {
			continue
		}
		groups++
		room -= segment.SegCells(group)
	}
	if groups > 0 {
		room -= (groups - 1) * spacerCells
		room -= spacerCells
	}
	var notice []segment.Seg
	// A visible notes column paints the notice on its own bottom row. Keeping
	// it out of the footer here avoids painting the same message twice.
	noticeInColumn := m.notesOpen && !m.notesHidden()
	if m.notice != "" && !noticeInColumn && room > 0 {
		fg := th.Palette.RailDim
		if m.noticeErr {
			fg = th.States["error"].Colour
		}
		notice = segment.ClipSegs([]segment.Seg{
			{Text: markdown.Sanitize(m.notice, 0), FG: fg, BG: th.Palette.RailBG},
		}, room)
	}

	segs := append([]segment.Seg{}, notice...)
	for _, group := range [][]segment.Seg{hidden, mark, scroll} {
		if len(group) == 0 {
			continue
		}
		if len(segs) > 0 {
			segs = append(segs, spacer)
		}
		segs = append(segs, group...)
	}
	// The row is the pane's: a run that still overflows is cut here, never left
	// to push the row past the edge.
	return segment.ClipSegs(segs, max(l.width, 0))
}

// scrollLabel is how far up the transcript the operator has gone, as a share of
// the rows there are above the window. The tail has no label: it is where a
// conversation lives, and the operator asked for nothing.
func (m *model) scrollLabel() string {
	max := m.maxOffset()
	if m.offset <= 0 || max <= 0 {
		return ""
	}
	// Round up, so one notch reads as moved rather than as zero percent.
	pct := (100*m.offset + max - 1) / max
	return fmt.Sprintf("↑ %d%%", min(pct, 100))
}

// groundRow is an empty row on the rail ground.
func (m *model) groundRow() []segment.Seg {
	return []segment.Seg{ground(m.cols)}
}

// ground is n cells of the rail ground.
func ground(n int) segment.Seg {
	return segment.Seg{
		Text: strings.Repeat(" ", max(n, 0)),
		FG:   th.Palette.RailBG,
		BG:   th.Palette.RailBG,
	}
}

// marginSeg is the one-cell ground margin beside the content.
func (m *model) marginSeg() segment.Seg {
	return segment.Seg{Text: " ", FG: th.Palette.RailBG, BG: th.Palette.RailBG}
}

// row wraps content runs in the margins. The layout's width already excludes
// them, so a caller hands the content alone.
func (m *model) row(l layout, segs []segment.Seg) []segment.Seg {
	if l.margin == 0 {
		return segs
	}
	out := make([]segment.Seg, 0, len(segs)+2)
	out = append(out, m.marginSeg())
	out = append(out, segs...)
	out = append(out, m.marginSeg())
	return out
}

// spread puts left and right on one row, right flush against the width, with
// ground between them. A left run that would collide with the right is elided.
func spread(left, right []segment.Seg, width int) []segment.Seg {
	rightCells := segment.SegCells(right)
	if rightCells >= width {
		return segment.ClipSegs(right, width)
	}
	if segment.SegCells(left)+rightCells+1 > width {
		left = segment.ElideSegs(th, left, width-rightCells-1)
	}
	gap := width - segment.SegCells(left) - rightCells
	out := append([]segment.Seg{}, left...)
	if gap > 0 {
		out = append(out, segment.Seg{
			Text: strings.Repeat(" ", gap),
			FG:   th.Palette.RailBG,
			BG:   th.Palette.RailBG,
		})
	}
	return append(out, right...)
}

// tabStop is the column a tab advances to: the next multiple of four cells. It
// is the view's own stop, not the terminal's eight, because the frame never
// hands a tab to the terminal at all.
const tabStop = 4

// bandInset and blockInset are the cells a wrapped line is indented by after it
// is wrapped: the band's two pad cells, and the block's edge and its space. A
// tab is expanded against the column the row paints at, so the wrap is told the
// inset and the row paints the same number of cells.
//
// blockGutter is the panel's one-cell edge, blockPad the space on either side of
// the text, and blockOverhead what the two spend of the content width.
const (
	bandInset     = 2
	blockInset    = blockGutter + blockPad
	blockGutter   = 1
	blockPad      = 2
	blockOverhead = blockGutter + 2*blockPad
)

// wrapLine breaks text into rows of at most width cells, at its spaces. A word
// wider than the row hard-breaks at the width, because the body has no room to
// elide and a long address must still be readable. Cutting walks grapheme
// clusters, so a wide rune counts its cells and is never split.
func wrapLine(text string, width int) []string {
	return wrapLineAt(text, width, 0)
}

// wrapLineAt is wrapLine for a line painted from column col. The text is
// sanitized before any width math, because a tab measured as zero cells is what
// let it through: the measurement agreed with the row and not with the cursor.
// A row the wrap breaks off is expanded against the first row's column; a break
// lands at a space, so a tab past it has already become spaces.
func wrapLineAt(text string, width, col int) []string {
	text = markdown.Sanitize(text, col)
	total := cells.Cells(text)
	if width < 1 || total <= width {
		return []string{text}
	}
	var rows []string
	// drop takes n bytes off the head and their cells off the total, so a row
	// costs one measurement and not one walk over the rest of the text. A log
	// that echoed a pane's repaints holds a line of tens of megabytes, and
	// re-measuring it for every row never returns: the pane reads as crashed.
	drop := func(n int) {
		total -= cells.Cells(text[:n])
		text = text[n:]
	}
	for total > width {
		cut := len(cells.Clip(rowWindow(text, width), width))
		if j := strings.LastIndex(text[:cut], " "); j > 0 {
			rows = append(rows, text[:j])
			drop(j)
			rest := strings.TrimLeft(text, " ")
			drop(len(text) - len(rest))
			continue
		}
		if cut == 0 { // one cluster wider than the whole row
			first, _ := cells.FirstCluster(text)
			cut = len(first)
		}
		rows = append(rows, text[:cut])
		drop(cut)
	}
	if text != "" {
		rows = append(rows, text)
	}
	// A wrapped row never ends in spaces: the break consumed them.
	for i := range rows {
		rows[i] = strings.TrimRight(rows[i], " ")
	}
	return rows
}

// rowWindow is the head of text a row is cut from: enough bytes to hold width
// cells and one cluster past them. It grows until its own measure says so,
// because one cluster may be many bytes, and it never asks for more than the
// text holds.
//
// A clip scans every byte after the cut for a trailing escape sequence, so a
// clip of the whole remainder costs the line's length for every row of it: one
// line of tens of megabytes took hours to wrap, and the pane that opened that
// log read as crashed. The window bounds that scan to one row.
func rowWindow(text string, width int) string {
	n := min(len(text), width+16)
	for n < len(text) && cells.Cells(text[:n]) <= width {
		n = min(len(text), n*2)
	}
	return text[:n]
}

// padTo clips text to width cells and pads it with spaces to exactly width.
func padTo(text string, width int) string {
	text = cells.Clip(text, width)
	if gap := width - cells.Cells(text); gap > 0 {
		text += strings.Repeat(" ", gap)
	}
	return text
}

// rgb is a theme colour as the style vocabulary names it.
func rgb(c theme.RGB) theme.Color {
	return theme.RGBColor(uint8(c.R), uint8(c.G), uint8(c.B))
}

// fill writes the frame to a screen. The prompt row is split at the caret so
// that one cell goes out as reverse video: Screen writes runs in order, so the
// caret cannot be painted over the row afterwards.
func (m *model) fill(s *tui.Screen) {
	for y, r := range m.frame() {
		if r.caret < 0 {
			s.Row(0, y, r.segs)
			continue
		}
		before, caretCh, after, ink := splitAt(r.segs, r.caret)
		s.Row(0, y, before)
		// The caret is reverse video in the line's own ink: the ink of the run
		// it lands on, so a command line reads amber and the picker's slash
		// reads accent through the reverse video. Every other run in the prompt
		// carries the line's ink, so this is the same cell it always was.
		caretStyle := theme.Style{
			Fg:    rgb(ink),
			Bg:    rgb(th.Palette.RailBG),
			Attrs: theme.AttrReverse,
		}
		ground := theme.Style{Fg: rgb(th.Palette.RailText), Bg: rgb(th.Palette.RailBG)}
		s.Raw(r.caret, y, caretStyle.SGR()+caretCh+ground.SGR())
		s.Row(r.caret+cells.Cells(caretCh), y, after)
	}
}

// splitAt cuts a row at cell col: the runs before it, the cluster at it, the
// runs after, and the ink of the run the cluster belongs to. The caret cell is
// always inside a text run the renderer laid, so the ink is that run's own.
func splitAt(segs []segment.Seg, col int) (before []segment.Seg, ch string, after []segment.Seg, ink theme.RGB) {
	before = []segment.Seg{}
	after = []segment.Seg{}
	x := 0
	i := 0
	ink = th.Palette.RailText
	for ; i < len(segs); i++ {
		seg := segs[i]
		w := cells.Cells(seg.Text)
		if x+w <= col {
			before = append(before, seg)
			x += w
			continue
		}
		// The cluster lands in this run, so this run's ink is the caret's.
		ink = seg.FG
		head := cells.Clip(seg.Text, col-x)
		rest := seg.Text[len(head):]
		if head != "" {
			hs := seg
			hs.Text = head
			before = append(before, hs)
		}
		r, n := utf8.DecodeRuneInString(rest)
		ch = string(r)
		if tail := rest[n:]; tail != "" {
			ts := seg
			ts.Text = tail
			after = append(after, ts)
		}
		i++
		break
	}
	after = append(after, segs[i:]...)
	if ch == "" {
		ch = " "
	}
	return before, ch, after, ink
}

// screen is the frame on a screen of its own size, ready for Paint or Bytes.
func (m *model) screen() *tui.Screen {
	s := tui.NewScreen(max(m.cols, 1), max(m.rows, 1))
	m.fill(s)
	return s
}

// paint draws one frame to w in one write.
func (m *model) paint(w io.Writer) error {
	return m.screen().Paint(w)
}

// view is the frame as plain text: one row per line, no escapes. It is what a
// pipe gets, and the caret cell is an ordinary cell there.
func (m *model) view() string {
	var buf bytes.Buffer
	for _, r := range m.frame() {
		var line strings.Builder
		for _, s := range r.segs {
			line.WriteString(s.Text)
		}
		buf.WriteString(padTo(line.String(), m.cols))
		buf.WriteByte('\n')
	}
	return buf.String()
}
