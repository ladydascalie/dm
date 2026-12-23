package planview

import (
	"fmt"
	"strings"

	"dm/internal/cells"
	"dm/internal/plan"
	"dm/internal/segment"
	"dm/internal/tui"
)

type fleetMetrics struct {
	status  int
	repo    int
	id      int
	lane    int
	pane    int
	branch  int
	changed int
	age     int
}

// metrics measures the columns for the rows about to be drawn. Each column is
// as wide as its widest cell, with the cap the operator's eye needs and the
// floor that keeps a column from vanishing when no row fills it.
func (m fleetViewModel) metrics(items []fleetItem) fleetMetrics {
	mt := fleetMetrics{status: 6, id: 4, lane: 4, pane: 4, branch: 4, changed: 6, age: 4}
	multi := m.multiRepo()
	if multi {
		mt.repo = 4
	}
	for _, it := range items {
		mt.status = max(mt.status, cells.Cells(it.status))
		if multi {
			mt.repo = max(mt.repo, cells.Cells(fleetItemRepo(m.model, it)))
		}
		mt.id = max(mt.id, cells.Cells(it.label))
		mt.lane = max(mt.lane, cells.Cells(fleetItemLane(it)))
		mt.pane = max(mt.pane, cells.Cells(fleetItemPane(it)))
		mt.branch = max(mt.branch, cells.Cells(fleetItemBranch(it)))
		mt.changed = max(mt.changed, cells.Cells(fleetItemChanged(it)))
		mt.age = max(mt.age, cells.Cells(tui.FleetAge(it.lastTouch)))
	}
	mt.repo = min(mt.repo, 16)
	mt.id = min(mt.id, 28)
	mt.lane = min(mt.lane, 20)
	mt.pane = min(mt.pane, 8)
	mt.branch = min(mt.branch, 26)
	return mt
}

// rowLine draws one row: seven fixed cells and the did column. A cell longer
// than its column is elided with the theme's mark. The assembled row can still
// outrun a narrow terminal, so the last rule is the frame's: the cursor row is
// elided with a mark and padded to the edge, and every other row is clipped
// where the old frame clamp cut it, without one.
func (m fleetViewModel) rowLine(it fleetItem, mt fleetMetrics, width int, selected bool) []segment.Seg {
	status := cells.Pad(cells.Elide(it.status, mt.status), mt.status)
	repo := cells.Pad(cells.Elide(fleetItemRepo(m.model, it), mt.repo), mt.repo)
	id := cells.Pad(cells.Elide(it.label, mt.id), mt.id)
	lane := cells.Pad(cells.Elide(fleetItemLane(it), mt.lane), mt.lane)
	pane := cells.Pad(cells.Elide(fleetItemPane(it), mt.pane), mt.pane)
	branch := cells.Pad(cells.Elide(fleetItemBranch(it), mt.branch), mt.branch)
	changed := cells.Pad(cells.Elide(fleetItemChanged(it), mt.changed), mt.changed)
	when := cells.Pad(cells.Elide(tui.FleetAge(it.lastTouch), mt.age), mt.age)
	did := fleetItemDid(it)
	cellsIn := []string{status}
	// The repo column sits where an encounter column would, ahead of the unit:
	// the encounter is already the section's own grouping.
	if mt.repo > 0 {
		cellsIn = append(cellsIn, repo)
	}
	cellsIn = append(cellsIn, id, lane, pane, branch, changed, when, did)
	plain := strings.Join(cellsIn, "  ")
	plain = cells.Elide(plain, max(1, width))
	if selected {
		// The cursor covers the whole row, so the ground reaches the frame edge.
		return []segment.Seg{tui.FleetSelected(cells.Pad(plain, width))}
	}
	state := it.status
	if it.broken {
		state = "blocked"
	}
	runs := []segment.Seg{tui.FleetStatus(state, status), tui.FleetPlain("  ")}
	if mt.repo > 0 {
		runs = append(runs, tui.FleetDim(repo), tui.FleetPlain("  "))
	}
	runs = append(runs,
		tui.FleetBold(id), tui.FleetPlain("  "),
		tui.FleetDim(lane+"  "+pane+"  "+branch+"  "+changed+"  "+when+"  "+did),
	)
	return segment.ClipSegs(runs, max(1, width))
}

func (m fleetViewModel) listLines(width int) ([][]segment.Seg, int) {
	if m.loading {
		// One line, the way the plan pane names its own load: an empty table
		// must not read as an empty fleet.
		return [][]segment.Seg{{tui.FleetDim(cells.Truncate("loading the fleet …", max(1, width)))}}, 0
	}
	items := m.items()
	if len(items) == 0 {
		return [][]segment.Seg{{tui.FleetDim("no encounters under .dungeon")}}, 0
	}
	mt := m.metrics(items)
	var lines [][]segment.Seg
	cursorLine := 0
	selected := m.selectedKey()
	section := -1
	sectionCount := fleetSectionCounts(items)
	for _, it := range items {
		sec := fleetSectionOf(it.status)
		if sec != section {
			if section != -1 {
				lines = append(lines, nil)
			}
			lines = append(lines, []segment.Seg{
				tui.FleetSection(fmt.Sprintf("%s %d", fleetSectionDefs[sec].label, sectionCount[sec])),
			})
			section = sec
		}
		if fleetItemKey(it) == selected {
			cursorLine = len(lines)
		}
		lines = append(lines, m.rowLine(it, mt, width, fleetItemKey(it) == selected))
	}
	return lines, cursorLine
}

// render is the whole frame, top down, before the frame is clipped to the
// window. View paints it as text; fill writes it into the runtime's Screen.
func (m fleetViewModel) render() []tui.FleetRow {
	if m.err != nil {
		return tui.FleetRuns([][]segment.Seg{
			{tui.FleetBold("dungeon fleet")},
			nil,
			{tui.FleetPlain(m.err.Error())},
			nil,
			{tui.FleetDim("r retry · q quit")},
			nil,
		})
	}
	if m.overlay == "detail" {
		// The card is a full frame: a card squeezed into the top third is
		// unreadable, and esc brings the split back.
		out := m.header()
		out = append(out, m.detailOverlay()...)
		return tui.FleetRuns(append(out, m.footer()...))
	}
	if m.plan != nil {
		return m.splitView()
	}
	out := m.header()
	if m.overlay == "actions" {
		return tui.FleetRuns(append(out, append(tui.FleetOverlay(m.listBody(), m.actionBox(), m.width), m.footer()...)...))
	}
	return tui.FleetRuns(append(out, append(m.listBody(), m.footer()...)...))
}

// rows is the frame clipped to the window: a frame one line taller than the
// screen scrolls the alt screen and pushes the header off the top, and the
// operator then loses the counts they were reading. The clamp is the guarantee:
// the renderer may be wrong about its budget, the frame still fits.
func (m fleetViewModel) rows() []tui.FleetRow {
	return tui.FleetClamp(m.render(), m.width, m.height)
}

// fill paints the frame into s, one row per screen row. The loop owns the screen
// transitions and the write; this only fills the rows.
func (m fleetViewModel) fill(s *tui.Screen) {
	if s == nil {
		return
	}
	m.width, m.height = s.Cols, s.Rows
	tui.FleetPaint(s, m.rows())
}

// View is the frame as text with the runs' escapes: what --once prints and what
// the program in frame.go draws.
func (m fleetViewModel) View() string {
	return tui.FleetText(m.rows())
}

// splitView puts the fleet on top and the open plan underneath. The plan keeps
// its own header, its own footer and its own keys: the split is a geometry,
// not a second renderer.
func (m fleetViewModel) splitView() []tui.FleetRow {
	if m.height < 16 {
		// Too short for two panes: the plan takes the frame, and the fleet keeps
		// only the footer hint that names it.
		out := m.planPane(max(4, m.height-2))
		return append(out, tui.FleetRuns(m.footer())...)
	}
	fleetH, planH := m.splitHeights()
	if m.overlay == "actions" {
		// The box needs its rows, and the plan lends them while it is open.
		fleetH = min(max(fleetH, 10), max(3, m.height-9))
		planH = max(4, m.height-fleetH-2)
	}
	top := m.fleetPane(fleetH)
	if m.overlay == "actions" {
		top = tui.FleetOverlay(top, m.actionBox(), m.width)
	}
	out := append(tui.FleetRuns(top), m.planPane(planH)...)
	return append(out, tui.FleetRuns(m.footer())...)
}

// fleetPane draws the list without the preview, sized to the split.
func (m fleetViewModel) fleetPane(height int) [][]segment.Seg {
	rows := max(1, height-m.headerHeight())
	lines, cursorLine := m.listLines(m.width)
	lines = tui.FleetWindow(lines, cursorLine, rows)
	out := append(m.header(), lines...)
	for len(out) < m.headerHeight()+rows {
		out = append(out, nil)
	}
	return out
}

// planPane draws the open plan at the height the split gives it. The plan
// renders to its own size, so the split hands it one before every frame. Its
// rows come from the same frameLines the standalone loop paints, not from
// View(): the plan's spans keep their own SGR and reach the screen verbatim, so
// the embed cannot drift from the view it embeds.
func (m fleetViewModel) planPane(height int) []tui.FleetRow {
	if m.plan == nil {
		return nil
	}
	if m.planLoading {
		return tui.FleetRuns([][]segment.Seg{{tui.FleetDim(cells.Truncate("loading "+m.planName+" …", max(1, m.width)))}})
	}
	m.plan.width, m.plan.height = m.width, height
	lines := frameLines(*m.plan)
	if len(lines) > height {
		lines = lines[:height]
	}
	out := make([]tui.FleetRow, 0, height)
	for _, line := range lines {
		out = append(out, tui.FleetRow{Text: line, Painted: true})
	}
	for len(out) < height {
		out = append(out, tui.FleetRow{Painted: true})
	}
	return out
}

func (m fleetViewModel) header() [][]segment.Seg {
	counts := fleetSectionCounts(m.items())
	right := tui.FleetDim(fleetCountsLine(m.model))
	var chips []segment.Seg
	for i, sec := range fleetSectionDefs {
		if n := counts[i]; n > 0 {
			chips = append(chips, tui.FleetPlain("  "), tui.FleetStatus(sec.status, fmt.Sprintf("%d %s", n, strings.ToLower(sec.label))))
		}
	}
	out := [][]segment.Seg{
		tui.FleetSpread([]segment.Seg{tui.FleetBold("dungeon fleet")}, []segment.Seg{right}, m.width),
		chips,
		{tui.FleetDim(cells.Truncate(fleetSourceLine(m.model, m.modelAt), max(1, m.width)))},
	}
	if missing := fleetMissingState(m.model); len(missing) > 0 {
		note := "state  no state.json for " + strings.Join(missing, ", ") + ": those units read as planned"
		out = append(out, []segment.Seg{tui.FleetStatus("blocked", cells.Truncate(note, max(1, m.width)))})
	}
	return append(out, tui.FleetRule(m.width))
}

// headerHeight counts the rows header draws, so the list keeps the frame
// inside the terminal.
func (m fleetViewModel) headerHeight() int {
	h := 4 // title, chips, sources, rule
	if len(fleetMissingState(m.model)) > 0 {
		h++
	}
	return h
}

func (m fleetViewModel) listBody() [][]segment.Seg {
	lines, cursorLine := m.listLines(m.width)
	return tui.FleetListBody(tui.FleetList{Height: m.height, HeaderHeight: m.headerHeight(), Cursor: cursorLine}, lines, m.previewRows)
}

func (m fleetViewModel) previewRows(height int) [][]segment.Seg {
	return tui.FleetPreviewRows(tui.FleetPreview{
		Width:  m.width,
		Header: m.previewHeader,
		Err:    m.previewErr,
		Text:   m.preview,
		Empty:  "no lane selected",
	}, height)
}

func (m fleetViewModel) detailOverlay() [][]segment.Seg {
	it, ok := m.selectedItem()
	if !ok {
		return [][]segment.Seg{{tui.FleetDim("no row selected")}}
	}
	inner := max(30, min(m.width-6, 110))
	var rows [][]segment.Seg
	switch {
	case it.broken:
		rows = detailBrokenRows(it, inner)
	case it.summary:
		rows = detailSummaryRows(it, inner)
	default:
		rows = m.detailUnitRows(it, inner)
	}
	rows = append(rows, m.detailPreviewRows(inner)...)
	// The text the card is built from ends on a newline, and the box it was
	// drawn in kept that last empty line.
	rows = append(rows, nil)
	return tui.FleetBox(rows, inner, tui.FleetTheme.Palette.RailDim)
}

// detailBrokenRows is the card for a unit whose plan could not be read: the
// reason is the whole card.
func detailBrokenRows(it fleetItem, inner int) [][]segment.Seg {
	rows := [][]segment.Seg{
		{tui.FleetBold(it.label), tui.FleetPlain("  "), tui.FleetStatus("blocked", "unreadable")},
		nil,
	}
	for _, line := range strings.Split(wrap(it.err, inner), "\n") {
		rows = append(rows, []segment.Seg{tui.FleetPlain(cells.Truncate(line, inner))})
	}
	return rows
}

// detailSummaryRows is the card for a folded encounter: what the fold holds,
// how much of it, and whether anything in it is still live.
func detailSummaryRows(it fleetItem, inner int) [][]segment.Seg {
	noun := fleetFoldedNoun(it)
	rows := [][]segment.Seg{
		{tui.FleetBold(it.label), tui.FleetPlain("  "), tui.FleetStatus(it.status, noun)},
		nil,
		{tui.FleetPlain(cells.Truncate(fmt.Sprintf("%d %s units · newest %s", it.count, noun, tui.FleetAge(it.lastTouch)), inner))},
	}
	if it.live {
		rows = append(rows, []segment.Seg{tui.FleetDim("the encounter still has units outside this fold")})
	} else {
		rows = append(rows, []segment.Seg{tui.FleetDim("nothing live in this encounter")})
	}
	return rows
}

// detailUnitRows is the card for one unit: its id and state, then the fields a
// reader needs, then the source the numbers came from.
func (m fleetViewModel) detailUnitRows(it fleetItem, inner int) [][]segment.Seg {
	row := it.row
	rows := [][]segment.Seg{
		{
			tui.FleetBold(row.ID), tui.FleetPlain("  "), tui.FleetStatus(row.Status, row.Status),
			tui.FleetDim(fmt.Sprintf("  %s %s", row.Role, row.Minion)),
		},
		nil,
	}
	for _, field := range m.detailFields(row) {
		rows = append(rows, []segment.Seg{
			tui.FleetDim(fmt.Sprintf("%-14s", field[0])),
			tui.FleetPlain(cells.Truncate(field[1], max(1, inner-14))),
		})
	}
	return append(rows, []segment.Seg{tui.FleetDim(cells.Truncate(fleetSourceLine(m.model, m.modelAt), max(1, inner)))})
}

// detailFields is the labelled facts one unit contributes to its card.
func (m fleetViewModel) detailFields(row plan.FleetRow) [][2]string {
	fields := [][2]string{
		{"encounter", row.Encounter},
		{"pane", fleetPane(row)},
		{"branch", fleetBranch(row)},
		{"worktree", orUnknown(row.Worktree)},
		{"changed", fleetChanged(row)},
		{"ahead / dirty", fleetAheadDirty(row)},
		{"accept", tui.OrDash(row.Accept)},
		{"last report", "-"},
		{"last touch", tui.FleetAge(fleetRowTouch(row))},
	}
	if row.LastReport != nil {
		fields[7][1] = tui.FleetAge(*row.LastReport)
	}
	if row.Worktree != "" {
		switch {
		case row.Review != nil && row.Review.Session != "":
			fields = append(fields, [2]string{"hunk session", row.Review.Session})
		case !m.model.Sources.Hunk.Available:
			fields = append(fields, [2]string{"hunk session", "unknown, hunk could not be asked"})
		default:
			fields = append(fields, [2]string{"hunk session", "none open"})
		}
	}
	if row.WT != nil {
		fields = append(fields, [2]string{"checks", fleetChecks(row.WT.Checks)})
		if row.WT.PR != nil {
			fields = append(fields, [2]string{"pull request", fleetPR(row.WT.PR)})
		}
	} else if row.Worktree != "" {
		fields = append(fields, [2]string{"wt", "no fact for this worktree, changed and checks unknown"})
	}
	if fleetStateMissing(m.model, row.Encounter) {
		fields = append(fields, [2]string{"state", "no state.json, this unit reads as planned"})
	}
	return fields
}

// detailPreviewRows is the report preview under the card: the lane's own text,
// or the reason there is none.
func (m fleetViewModel) detailPreviewRows(inner int) [][]segment.Seg {
	if m.preview != "" {
		rows := [][]segment.Seg{nil, {tui.FleetSection("PREVIEW")}}
		if m.previewErr != "" {
			rows = append(rows, []segment.Seg{tui.FleetStatus("blocked", cells.Truncate("! "+m.previewErr, inner))})
		}
		preview := strings.Split(strings.ReplaceAll(m.preview, "\t", "    "), "\n")
		if len(preview) > 12 {
			preview = preview[len(preview)-12:]
		}
		for _, line := range preview {
			rows = append(rows, []segment.Seg{tui.FleetPlain(cells.Truncate(line, inner))})
		}
		return rows
	}
	if m.previewErr != "" {
		return [][]segment.Seg{nil, {tui.FleetDim(cells.Truncate(m.previewErr, inner))}}
	}
	return nil
}

func (m fleetViewModel) actionBox() [][]segment.Seg {
	return tui.FleetActionBox(fleetActions, m.action)
}

func (m fleetViewModel) footer() [][]segment.Seg {
	keys := "j/k move · enter plan · d detail · space actions · q quit"
	if m.plan != nil {
		keys = "FLEET · tab plan · j/k move · enter plan · d detail · space actions · q quit"
		if m.focus == "plan" {
			keys = "PLAN · tab fleet · esc back · ctrl+c quit"
		}
	}
	if m.overlay == "detail" {
		keys = "esc close · q quit"
	}
	if m.overlay == "actions" {
		keys = "f/h/c/e run · j/k choose · enter run · esc close · q quit"
	}
	if m.notice != "" {
		keys = m.notice
	}
	return [][]segment.Seg{tui.FleetRule(m.width), {tui.FleetDim(keys)}}
}
