package rail

import (
	"bytes"
	"strconv"
	"unicode/utf8"

	"dm/internal/cells"
	"dm/internal/segment"
	"dm/internal/theme"
)

// WriteRailSeg paints one run on the rail's row ground. The rail carries one
// background and one weight per row, so they arrive from the caller and ride
// the run only for the length of this write. The switcher's rail rows call it
// too.
func WriteRailSeg(buf *bytes.Buffer, s segment.Seg, ground theme.RGB, bold bool) {
	s.BG = ground
	s.Bold = s.Bold || bold
	segment.Write(buf, s)
}

// RailBar is the bar cell of an item row: the theme's workspace-bar glyph
// in the row's project accent, or a blank outside a project. Both rails paint
// it in the row's first cell, before the agent mark. The full rail draws it in
// the writer's column, so its rows compose one cell narrower to keep the right
// edge stable.
func RailBar(th theme.Theme, it RailItem) segment.Seg {
	if it.Project == "" {
		return segment.Seg{Text: " ", FG: th.Palette.RailDim}
	}
	return segment.Seg{Text: th.Glyphs.WorkspaceBar, FG: RailAccentColour(th, it.ProjectAccent)}
}

// railGroupTail composes the right run of a project or workspace row: the
// count of hidden members while the row is folded, then the row's rolled-up
// state at the margin. An open row paints the state alone, because its members
// are right there and the row needs no count to say so.
func railGroupTail(th theme.Theme, it RailItem, showCount bool, set theme.GlyphSet) []segment.Seg {
	state := railStateSeg(th, it.State, set)
	if !showCount {
		return []segment.Seg{state}
	}
	return []segment.Seg{
		{Text: strconv.Itoa(it.Count), FG: th.Palette.RailDim},
		{Text: " ", FG: th.Palette.RailDim},
		state,
	}
}

// windowLabelText is the text a window row paints: the rendered label, the
// folder below the repository root, or the window's own name.
func windowLabelText(it RailItem) string {
	for _, s := range []string{it.Label, it.Folder, it.Text} {
		if s != "" {
			return s
		}
	}
	return ""
}

// railTailFits reports whether a window row of width w can keep a right run of
// rightCells beside its whole label. It is the rent the field pays: a field that
// does not fit beside the name stands down whole rather than take a cell from
// it, so the label elides before the field is squeezed.
func railTailFits(it RailItem, w, rightCells int) bool {
	return windowChrome+cells.Cells(windowLabelText(it))+rightCells+rowGapCells <= w
}

// railMarginFits reports whether a window row of width w can keep a right run of
// rightCells beside a label that may elide but must still keep half the row. It
// is the rent the mark pays, and it is cheaper than the field's: the mark comes
// after the label's suffix in the ladder, so it is the last thing a narrow row
// gives up.
func railMarginFits(it RailItem, w, rightCells int) bool {
	budget := w - rightCells - rowGapCells
	if windowChrome+cells.Cells(windowLabelText(it)) <= budget {
		return true
	}
	return budget-windowChrome >= (w+1)/2
}

// railMarkShown reports whether a window row's git mark has something to say:
// uncommitted work in the tree, or commits the branch has that its upstream
// does not or the other way round. A clean row in step with its upstream keeps
// the cell blank until the pointer rests on it.
func railMarkShown(it RailItem) bool {
	return it.Dirty || it.Ahead > 0 || it.Behind > 0
}

// railWindowTail composes the right run of a window row: the git field when the
// row is in a repository, the mark cell, one cell of air and the state at the
// margin. The ladder drops the field whole first and the mark last, so a narrow
// row keeps its way into the facts box and elides its name instead. It returns
// the run and the index of the mark cell in it, -1 when the ladder dropped the
// mark.
func railWindowTail(th theme.Theme, it RailItem, w int, set theme.GlyphSet) ([]segment.Seg, int) {
	p := th.Palette
	state := railStateSeg(th, it.State, set)
	if !it.InRepo {
		return []segment.Seg{state}, -1
	}
	mark := segment.Seg{Text: " ", FG: gitMarkQuiet(p)}
	if railMarkShown(it) {
		mark.Text = th.Glyphs.GitMark
	}
	air := segment.Seg{Text: " ", FG: p.RailDim}
	if railTailFits(it, w, gitFieldCells+gitMarkCells+gitAirCells+1) {
		right := append(railGitField(th, it), mark, air, state)
		return right, gitFieldCells
	}
	if railMarginFits(it, w, gitMarkCells+gitAirCells+1) {
		return []segment.Seg{mark, air, state}, 0
	}
	return []segment.Seg{state}, -1
}

// railPaneMarkCells is the right run of a pane row beside its own mark: the
// state at the margin, and each badge with the air after it: the ask badge when
// the pane carries a question and the gate badge when it reported a kind. The
// mark stands in the cell before the state either way.
func railPaneMarkCells(it RailItem) int {
	n := 1
	if it.Ask {
		n += 2
	}
	if it.Gate {
		n += 2
	}
	return n
}

// railPaneMarkFits reports whether a pane row of width w keeps its own git mark
// beside a label that is whole. The mark drops before the label elides, so it
// stays only while the name needs no elision to pay for it, and the state never
// drops at all.
func railPaneMarkFits(it RailItem, w int) bool {
	return paneChrome+cells.Cells(it.Text)+railPaneMarkCells(it)+gitMarkCells+rowGapCells <= w
}

// railPaneTail composes the right run of a pane row: the ask badge when the
// pane carries one, the gate badge when it reported a kind, the pane's own git
// mark when the row sits in a repository the window line does not speak for,
// and the state at the margin. It returns the run and the index of the mark
// cell in it, -1 when the row carries none or the ladder dropped it.
func railPaneTail(th theme.Theme, it RailItem, w int, set theme.GlyphSet) ([]segment.Seg, int) {
	p := th.Palette
	var right []segment.Seg
	if it.Ask {
		// The badge stands left of everything, so the state keeps the margin
		// and a question never pushes a pane's name out.
		right = append(right,
			segment.Seg{Text: "?", FG: p.BarAccent, Bold: true},
			segment.Seg{Text: " ", FG: p.RailDim})
	}
	if it.Gate {
		// The gate badge takes the ask badge's shape one cell further left, so
		// a pane that both asks and gates paints both and the state still owns
		// the margin. Its colour is the border's amber, so the row and the box
		// agree.
		right = append(right,
			segment.Seg{Text: GateMark(set), FG: p.RailWorking, Bold: true},
			segment.Seg{Text: " ", FG: p.RailDim})
	}
	markAt := -1
	if it.PaneMark && railPaneMarkFits(it, w) {
		mark := segment.Seg{Text: " ", FG: gitMarkQuiet(p)}
		if railMarkShown(it) {
			mark.Text = th.Glyphs.GitMark
		}
		markAt = len(right)
		right = append(right, mark)
	}
	return append(right, railStateSeg(th, it.Status, set)), markAt
}

// thinCell names one content cell of a thin rail row.
type thinCell int

const (
	thinBar thinCell = iota
	thinAgent
	thinGit
	thinState
	thinBadge
)

// thinCells is the composition of a thin row that has w cells to paint, in paint
// order: the project bar, the agent mark, the git cell, the state and the badge
// cell. The row gives up cells as the rail narrows, the badge first, then the
// git cell, then the agent mark, and the bar after them: the state is the one
// cell a row keeps while it has any, so a narrow rail still says how the pane is
// doing. A rail of four cells paints the bar, the agent mark and the state, five
// adds the git cell and six adds the badge. The badge cell shows the question
// mark for a pane with an ask, and the gate flag for a kind-bearing pane that has
// no ask.
func thinCells(w int) []thinCell {
	var out []thinCell
	if w >= 2 {
		out = append(out, thinBar)
	}
	if w >= 3 {
		out = append(out, thinAgent)
	}
	if w >= 4 {
		out = append(out, thinGit)
	}
	if w >= 1 {
		out = append(out, thinState)
	}
	if w >= thinRowCells {
		out = append(out, thinBadge)
	}
	return out
}

// thinGitCol is the column of a thin row's git cell among w painted cells, -1
// when the row has no room for one. The painter and the hit test both read
// this, so a cell that is not painted is never answered.
func thinGitCol(w int) int {
	for i, c := range thinCells(w) {
		if c == thinGit {
			return i
		}
	}
	return -1
}

// thinRowSegs composes a thin rail row of w content cells. The agent mark takes
// the rail's dim tone, so the state is the coloured cell that says how the pane
// is doing. The badge cell is the other coloured cell: the question mark for a
// pane with an ask, and the gate flag in amber for a kind-bearing pane that has
// no ask. A pane that never reported and a shell leave the state cell blank, the
// same silence the full rail keeps, and a shell keeps its terminal mark: the mark
// says what runs in the pane, never how it is.
func thinRowSegs(th theme.Theme, it RailItem, set theme.GlyphSet, w int) []segment.Seg {
	p, g := th.Palette, th.Glyphs
	// The mark takes its first cell: an agent's icon, or a shell's terminal,
	// which the glyph set decides.
	m, _ := utf8.DecodeRuneInString(RailMark(it.Agent, it.App, set))
	agent := string(m)
	git := segment.Seg{Text: " ", FG: gitMarkQuiet(p)}
	if it.PaneMark && it.InRepo && railMarkShown(it) {
		git.Text = g.GitMark
	}
	badge := segment.Seg{Text: " ", FG: p.RailDim}
	switch {
	case it.Ask:
		badge = segment.Seg{Text: "?", FG: p.BarAccent, Bold: true}
	case it.Gate:
		badge = segment.Seg{Text: GateMark(set), FG: p.RailWorking, Bold: true}
	}
	cells := thinCells(w)
	out := make([]segment.Seg, 0, len(cells))
	for _, cell := range cells {
		switch cell {
		case thinBar:
			out = append(out, RailBar(th, it))
		case thinAgent:
			out = append(out, segment.Seg{Text: agent, FG: p.RailDim})
		case thinGit:
			out = append(out, git)
		case thinState:
			out = append(out, railStateSeg(th, it.Status, set))
		case thinBadge:
			out = append(out, badge)
		}
	}
	return out
}

// RailRow composes one sidebar row at width w. left is the row's own run,
// right the run pinned to the right edge and tail the run that follows left
// and yields first. compact and set are the rail's own switches.
func RailRow(th theme.Theme, it RailItem, w int, compact bool, set theme.GlyphSet) (left, right, tail []segment.Seg) {
	switch it.Kind {
	case Project:
		left, right = railRowProject(th, it, compact, set)
	case Workspace:
		left, right = railRowWorkspace(th, it, compact, set)
	case Window:
		left, right = railRowWindow(th, it, w, compact, set)
	case WindowNote:
		left = railRowNote(th, it, compact)
	case Pane:
		left, right = railRowPane(th, it, w, compact, set)
	case ShelfHeader:
		left, right = railRowShelfHeader(th, it, compact, set)
	case ShelfGroupHeader:
		left, right = railRowShelfGroupHeader(th, it, compact)
	case Shelf:
		left, right = railRowShelf(th, it, w, compact, set)
	}
	return railRowFit(th, left, right, tail, w)
}

// railRowProject is a project row: the caret, a space and the project's name in
// its accent. A folded row carries the group's workspace count, the only
// evidence of what it hides; an open row carries none, because its workspaces
// are right there. The state rolls up from the group and sits at the margin.
// The bar in column 0 is the writer's.
func railRowProject(th theme.Theme, it RailItem, compact bool, set theme.GlyphSet) (left, right []segment.Seg) {
	if compact {
		return nil, nil
	}
	name := RailAccentColour(th, it.ProjectAccent)
	caret := th.Glyphs.FoldOpen
	if it.Folded {
		caret = th.Glyphs.FoldClosed
	}
	left = []segment.Seg{
		{Text: caret, FG: name},
		{Text: " ", FG: name},
		{Text: it.Text, FG: name, Bold: true},
	}
	return left, railGroupTail(th, it, it.Folded, set)
}

// railRowWorkspace is a workspace row: the caret, a space and the name, with no
// bullet after it. A workspace reads as a project does, and only the caret and
// the name say which level a row is.
func railRowWorkspace(th theme.Theme, it RailItem, compact bool, set theme.GlyphSet) (left, right []segment.Seg) {
	if compact {
		return nil, nil
	}
	// The project owns the colour: the active workspace is bright, the others
	// header grey, both bold.
	name := th.Palette.RailHeader
	if it.Active {
		name = th.Palette.RailText
	}
	caret := th.Glyphs.FoldOpen
	if it.Folded {
		caret = th.Glyphs.FoldClosed
	}
	left = []segment.Seg{
		{Text: caret, FG: name},
		{Text: " ", FG: name},
		{Text: it.Text, FG: name, Bold: true},
	}
	return left, railGroupTail(th, it, it.Folded, set)
}

// railRowWindow is a window row: two cells of indent, the caret, a space and the
// label, with the git field, the mark, one cell of air and the state at the
// margin.
func railRowWindow(th theme.Theme, it RailItem, w int, compact bool, set theme.GlyphSet) (left, right []segment.Seg) {
	if compact {
		return nil, nil
	}
	base := th.Palette.RailWindow
	caret := th.Glyphs.FoldOpen
	if it.Folded {
		caret = th.Glyphs.FoldClosed
	}
	left = []segment.Seg{
		{Text: "  ", FG: base},
		{Text: caret, FG: base},
		{Text: " ", FG: base},
		{Text: windowLabelText(it), FG: base},
	}
	right, _ = railWindowTail(th, it, w, set)
	return left, right
}

// railRowNote is a window's dim second line: four cells of indent and the
// message.
func railRowNote(th theme.Theme, it RailItem, compact bool) []segment.Seg {
	if compact {
		return nil
	}
	base := th.Palette.RailDim
	return []segment.Seg{
		{Text: "    ", FG: base},
		{Text: it.Text, FG: base},
	}
}

// railRowPane is a pane row. Four cells of indent, the agent mark in one cell, a
// space, then the name from column 7: the mark takes an indent cell rather than
// a new column, so a pane row costs no more width than the silent version. It
// sits under the window label's first letter, and a shell leaves it blank
// because a shell is not an agent. The state glyph keeps the margin, with the
// pane's own git mark in the cell before it when the pane sits in a repository
// of its own.
func railRowPane(th theme.Theme, it RailItem, w int, compact bool, set theme.GlyphSet) (left, right []segment.Seg) {
	p := th.Palette
	base := p.RailDim
	if it.Focus {
		base = p.RailText
	}
	// The thin rail has no room for a name, so the row is all it can say: the
	// cells that fit, in thinCells' order.
	if compact {
		return thinRowSegs(th, it, set, w), nil
	}
	mark := " "
	if it.Agent {
		m, _ := utf8.DecodeRuneInString(RailMark(it.Agent, it.App, set))
		mark = string(m)
	}
	left = []segment.Seg{
		{Text: "    ", FG: base},
		{Text: mark, FG: p.RailHeader},
		{Text: " ", FG: base},
		{Text: it.Text, FG: base},
	}
	right, _ = railPaneTail(th, it, w, set)
	return left, right
}

// railRowShelfHeader is the shelf section's header: the caret, a space, the
// name and the shelf mark. A folded section carries the count of what it hides,
// the way a folded project or workspace does. An open one lists its members, so
// it needs no count to say so.
func railRowShelfHeader(th theme.Theme, it RailItem, compact bool, set theme.GlyphSet) (left, right []segment.Seg) {
	if compact {
		return nil, nil
	}
	p, g := th.Palette, th.Glyphs
	base := p.RailHeader
	caret := g.FoldOpen
	if it.Folded {
		caret = g.FoldClosed
	}
	left = []segment.Seg{
		{Text: caret, FG: base},
		{Text: " ", FG: base},
		{Text: it.Text, FG: base, Bold: true},
		{Text: " " + ShelfMark(set), FG: base},
	}
	if it.Folded {
		right = []segment.Seg{{Text: strconv.Itoa(it.Count), FG: p.RailDim}}
	}
	return left, right
}

// railRowShelfGroupHeader is one shelf group's subheader: two cells of indent,
// then ShelfGroupHeaderSegs. The thin rail paints no section header, so it
// paints no subheader either.
func railRowShelfGroupHeader(th theme.Theme, it RailItem, compact bool) (left, right []segment.Seg) {
	if compact {
		return nil, nil
	}
	base := th.Palette.RailWindow
	left = append([]segment.Seg{{Text: "  ", FG: base}}, ShelfGroupHeaderSegs(th, it.Text, it.Count, it.Folded, false)...)
	return left, nil
}

// ShelfGroupHeaderSegs is the run a shelf group paints: the caret, a space, the
// group's name and its member count in brackets, so a folded group still says
// how many members it hides. The rail indents it as a subheader. The shelf
// float's strip reads no fold, so it paints only the group's name and its count,
// with no caret. focus gives the run the focus ground and a bright bold name, for
// a folded group holding the member the shelf body shows.
func ShelfGroupHeaderSegs(th theme.Theme, label string, count int, folded, focus bool) []segment.Seg {
	p, g := th.Palette, th.Glyphs
	base := p.RailWindow
	caret := g.FoldOpen
	if folded {
		caret = g.FoldClosed
	}
	ground := p.RailBG
	if focus {
		ground = p.RailFocusBG
	}
	name := segment.Seg{Text: label, FG: base, BG: ground}
	if focus {
		name.FG, name.Bold = p.RailText, true
	}
	return []segment.Seg{
		{Text: caret, FG: base, BG: ground},
		{Text: " ", FG: base, BG: ground},
		name,
		{Text: " (" + strconv.Itoa(count) + ")", FG: p.RailDim, BG: ground},
	}
}

// railRowShelf is a shelved pane's row. In the thin rail it takes the thin row's
// composition, and a shelved pane arrives as a PaneInfo that carries no
// repository, so its git cell stays blank. In the full rail it takes the pane
// row's shape: six cells of indent, no icon, the name and the state in the
// margin cell, so the shelf reads as the live rows above it do and no row has
// two shapes.
func railRowShelf(th theme.Theme, it RailItem, w int, compact bool, set theme.GlyphSet) (left, right []segment.Seg) {
	p := th.Palette
	if compact {
		return thinRowSegs(th, it, set, w), nil
	}
	base := p.RailDim
	if it.Focus {
		base = p.RailText
	}
	left = []segment.Seg{
		{Text: "      ", FG: base},
		{Text: it.Text, FG: base},
	}
	right = []segment.Seg{railStateSeg(th, it.Status, set)}
	if it.Gate {
		right = append([]segment.Seg{
			{Text: GateMark(set), FG: p.RailWorking, Bold: true},
			{Text: " ", FG: p.RailDim},
		}, right...)
	}
	if it.Ask {
		right = append([]segment.Seg{
			{Text: "?", FG: p.BarAccent, Bold: true},
			{Text: " ", FG: p.RailDim},
		}, right...)
	}
	return left, right
}

// railRowFit fits the runs a row composed into the row's width. A right run that
// does not fit goes whole: half a field lies. A row gives up its tail whole
// before the left run elides, so a tail is never truncated.
func railRowFit(th theme.Theme, left, right, tail []segment.Seg, w int) ([]segment.Seg, []segment.Seg, []segment.Seg) {
	rightCells := segment.SegCells(right)
	if rightCells > w {
		right, rightCells = nil, 0
	}
	budget := w - rightCells
	if rightCells > 0 && budget > 0 {
		budget--
	}
	tailCells := segment.SegCells(tail)
	leftCells := segment.SegCells(left) + tailCells
	if tailCells > 0 && leftCells > budget {
		tail, leftCells = nil, segment.SegCells(left)
	}
	if leftCells > budget {
		left = segment.ElideSegs(th, left, budget)
	}
	return left, right, tail
}
