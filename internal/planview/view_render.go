package planview

import (
	"dm/internal/cells"
	"dm/internal/plan"
	"dm/internal/tui"
	"fmt"
	"strings"
	"time"
)

// compose is the frame as text: the header, the body and the footer, in that
// order, at the model's geometry. Screen turns the same lines into rows.
func (m viewModel) compose() string {
	if m.choiceMode() {
		return m.choiceView()
	}
	if m.err != nil {
		return titleStyle.Render("dungeon") + "\n\n" + m.err.Error() + "\n\n" + dimStyle.Render("space r to retry, space q to quit") + "\n"
	}

	var body string
	switch {
	case m.help:
		body = m.helpView()
	case m.overlay == "loop":
		body = m.loopOverlay()
	case m.overlay == "detail":
		body = m.detailOverlay()
	case m.overlay == "reader":
		body = m.readerView()
		// The reader carries its own hint line, and the frame clamp can hide the
		// footer. Put a notice where the hint was, so the operator still sees it.
		if m.notice != "" {
			if i := strings.LastIndex(body, "\n"); i >= 0 {
				body = body[:i+1] + dimStyle.Render(m.notice)
			}
		}
	default:
		body = m.bodyView()
	}
	if m.prefix {
		body = overlayBottomRight(body, m.prefixBox(), m.width)
	}
	return m.headerView() + "\n" + body + "\n" + m.footerView()
}

// helpView is the legend. The glyphs mean nothing without one, and a screen of
// coloured marks is not a substitute for naming them.
func (m viewModel) helpView() string {
	status := []string{
		"The id and lane are bold. The right column names the state in words, and says",
		"what the unit waits for, which pane it is in, or that it needs you.",
	}
	keys := []string{
		"j / k      move",
		"g / G      first and last",
		"enter / d  detail pane for the selected unit or loop",
		"esc        close the overlay or legend",
		"ctrl+c     quit",
		"",
		"space      then an action:",
		"  space    fold the selected branch",
		"  f        jump to the selected unit's pane",
		"  w        open the unit's worktree in $EDITOR",
		"  o        open the unit's link (a pull request, a review)",
		"  r        re-read plan, state and the multiplexer",
		"  t / s    tree and sections layouts",
		"  h        hide done and canceled",
		"  c / e    collapse and expand every branch",
		"  ?        this legend",
		"  q        quit",
	}
	var b strings.Builder
	b.WriteString(sectionStyle.Render("STATUS") + "\n")
	for _, line := range status {
		b.WriteString(line + "\n")
	}
	b.WriteString("\n" + sectionStyle.Render("KEYS") + "\n")
	for _, line := range keys {
		b.WriteString(line + "\n")
	}
	b.WriteString("\n" + dimStyle.Render("∧N on a row: it joins N inputs. [+N] on a folded row: N units hidden."))
	width := min(max(60, m.width/2), m.width-2)
	return centerBlock(box(strings.TrimSuffix(b.String(), "\n"), width, viewStyle{}), m.width, max(4, m.height-5))
}

func (m viewModel) headerView() string {
	s := m.snap
	left := titleStyle.Render("dungeon") + "  " + s.Encounter
	_, counts, _ := m.tree()
	status := m.mode + " · state " + s.StateAge
	if n := len(counts); n > 0 {
		status = fmt.Sprintf("%s · %d folded", m.mode, n) + " · state " + s.StateAge
	}
	if s.PlanDrift {
		status += " · plan drift"
	}
	if m.prefix {
		status += " · PREFIX"
	}
	right := dimStyle.Render(status)
	chips := ""
	for _, sec := range plan.Sections {
		if n := s.Counts[sec.Status]; n > 0 {
			chips += "  " + statusStyles[sec.Status].Render(fmt.Sprintf("%d %s", n, strings.ToLower(sec.Label)))
		}
	}
	return spread(left, right, m.width) + "\n" + chips + "\n" +
		ruleStyle.Render(strings.Repeat("─", max(0, m.width)))
}

func (m viewModel) bodyView() string {
	detailH := 0
	if m.height >= 22 {
		detailH = 7
	}
	rows := max(3, m.height-5-detailH)
	width := m.width
	lines, cursorLine := m.listLines(width)
	lines = window(lines, cursorLine, rows)
	body := strings.Join(lines, "\n")
	if detailH == 0 {
		return body
	}
	return padLines(body, rows) + "\n" + m.detailBox(width, detailH)
}

// listLines renders the left column and returns the line the cursor is on, so
// the viewport can follow it.
func (m viewModel) listLines(width int) ([]string, int) {
	if m.mode == "tree" {
		return m.treeLines(width)
	}
	return m.sectionLines(width)
}

func (m viewModel) treeLines(width int) ([]string, int) {
	type row struct {
		d                    displayRow
		prefix, suffix, fold string
	}
	var rows []row
	tree, counts, branches := m.tree()
	for _, line := range tree {
		// A leaf keeps an empty fold cell so the ids stay aligned.
		suffix, fold := "", " "
		switch {
		case counts[line.ID] > 0:
			suffix, fold = fmt.Sprintf("  [+%d]", counts[line.ID]), "⛧"
		case branches[line.ID]:
			fold = "⛧"
		}
		var d displayRow
		switch {
		case line.Loop:
			l := m.snapLoop(line.ID)
			if l == nil {
				continue
			}
			// The loop glyph is its own mark, folded or not: a summary row must
			// never read as a unit.
			fold = "⛧"
			d = m.loopDisplay(*l)
		case line.Label != "":
			d = unitRow(m.rowByID(line.ID))
			d.id = line.Label
			d.goal = loopChildGoal(line.Label)
		default:
			d = unitRow(m.rowByID(line.ID))
		}
		rows = append(rows, row{d, line.Prefix, suffix, fold})
	}

	parts := make([]rowCells, 0, len(rows))
	for _, r := range rows {
		parts = append(parts, m.rowParts(r.d, r.prefix, r.suffix, r.fold))
	}
	mt := m.metricsOf(parts, max(10, width-1))

	var lines []string
	cursorLine := 0
	cursor := m.selectedID()
	for _, r := range rows {
		if r.d.u.ID == cursor {
			cursorLine = len(lines)
		}
		lines = append(lines, m.rowLine(r.d, width, r.prefix, r.suffix, r.fold, mt))
	}
	return lines, cursorLine
}

// loopDisplay is the loop summary row: the id, its round progress and focus in
// the goal column, its aggregate state in the status column, and no lane.
func (m viewModel) loopDisplay(l plan.LoopRow) displayRow {
	u := m.loopRow(l)
	return displayRow{
		u:    u,
		id:   l.ID,
		goal: fmt.Sprintf("⟳ %d/%d %s", l.Round, l.Rounds, collapseSpace(l.Focus)),
		lane: "",
	}
}

// loopChildGoal is the short label a generated row shows. The full generated
// goal stays in the card, which reads the unit itself.
func loopChildGoal(label string) string {
	i := strings.LastIndex(label, "-")
	if i < 0 {
		return label
	}
	kind, round := label[:i], label[i+1:]
	if kind != "review" && kind != "fix" {
		return label
	}
	return kind + ", round " + round
}

func (m viewModel) sectionLines(width int) ([]string, int) {
	var lines []string
	cursorLine := 0
	cursor := m.selectedID()
	for _, sec := range plan.Sections {
		var rows []plan.UnitRow
		for _, u := range m.snap.Units {
			if u.Status == sec.Status && !m.hidden(u.ID) {
				rows = append(rows, u)
			}
		}
		if len(rows) == 0 {
			continue
		}
		var parts []rowCells
		for _, u := range rows {
			parts = append(parts, m.rowParts(unitRow(u), "", "", ""))
		}
		mt := m.metricsOf(parts, max(10, width-1))

		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, sectionStyle.Render(fmt.Sprintf("%s %d", sec.Label, len(rows))))
		for _, u := range rows {
			if u.ID == cursor {
				cursorLine = len(lines)
			}
			lines = append(lines, m.rowLine(unitRow(u), width, "", "", "", mt))
		}
	}
	return lines, cursorLine
}

// statusText is the row's right hand column for this view's snapshot.
func (m viewModel) statusText(u plan.UnitRow) string { return StatusText(m.snap, u) }

// StatusText is the right hand column: what this unit is doing, or waiting for.
// It says more than the status word, because "planned" hides the difference
// between a unit that wants a person and one that is only waiting.
func StatusText(s plan.Snapshot, u plan.UnitRow) string {
	switch u.Status {
	case "blocked":
		return "needs you"
	case "working":
		if u.Pane != "" {
			return "working " + u.Pane
		}
		return "working"
	case "waiting":
		if len(u.WaitsOn) == 1 {
			return "waits " + displayUnitID(s, u.WaitsOn[0])
		}
		if len(u.WaitsOn) > 1 {
			return fmt.Sprintf("waits %d", len(u.WaitsOn))
		}
		return "waiting"
	}
	return u.Status
}

// rowMetrics sizes the two columns for the rows that are about to be drawn: the
// right column as wide as its longest status, a small fixed gap, and the left
// column taking the rest of the frame.
type rowMetrics struct {
	left  int
	right int
	pad   int
}

func (m viewModel) paintRight(u plan.UnitRow, right string) string {
	if u.ID == m.selectedID() {
		return selectedStyle.Render(right)
	}
	// The right column uses the same palette as the header counts and the
	// detail bar, so a done unit is green everywhere it is named.
	return statusStyles[u.Status].Render(right)
}

func (m viewModel) detailBox(width, height int) string {
	u, ok := m.selected()
	if !ok {
		return ""
	}
	inner := width - 4
	var lines []string
	if l := m.snapLoop(u.ID); l != nil {
		lines = m.loopDetailLines(*l, inner)
	} else {
		lines = m.unitDetailLines(u, inner)
	}

	for len(lines) < height-2 {
		lines = append(lines, "")
	}
	lines = lines[:max(0, height-2)]

	// The border and the padding are the box's own cells, so the interior is
	// height-2 rows and width-2 cells: the box sits exactly on the frame.
	return box(strings.Join(lines, "\n"), max(10, inner+2), viewStyle{})
}

// unitDetailLines is the bottom strip for a unit: what it is, what it waits
// for, and its latest note or change.
func (m viewModel) unitDetailLines(u plan.UnitRow, inner int) []string {
	var lines []string
	head := titleStyle.Render(u.ID) + "  " + statusStyles[u.Status].Render(u.Status)
	tail := u.Role + " " + u.Minion
	if u.Pane != "" {
		tail += " " + u.Pane
		if u.Agent != "" {
			tail += " (" + u.Agent + ")"
		}
	}
	head += dimStyle.Render(cells.Truncate("  "+tail, max(0, inner-cells.RuneLen(u.ID)-cells.RuneLen(u.Status)-4)))
	lines = append(lines, head)

	lines = append(lines, cells.Truncate(collapseSpace(u.Goal), inner))

	deps := fmt.Sprintf("deps %d/%d", u.DepsDone, u.DepsTotal)
	if len(u.WaitsOn) > 0 {
		deps += " · waits " + strings.Join(u.WaitsOn, " ")
	} else if len(u.Inputs) > 0 {
		deps += " · all inputs landed"
	}
	lines = append(lines, dimStyle.Render(cells.Truncate(deps, inner)))

	if u.Note != "" {
		lines = append(lines, cells.Truncate("note: "+collapseSpace(u.Note), inner))
	} else if us, ok := m.state.Units[u.ID]; ok && len(us.History) > 0 {
		last := us.History[len(us.History)-1]
		when := last.At
		if t, err := time.Parse(time.RFC3339, last.At); err == nil {
			when = t.Local().Format("15:04")
		}
		line := fmt.Sprintf("%s %s → %s", when, tui.OrDash(last.From), last.To)
		if last.Note != "" {
			line += "  " + collapseSpace(last.Note)
		}
		lines = append(lines, dimStyle.Render(cells.Truncate(line, inner)))
	}

	if u.Link != "" {
		lines = append(lines, dimStyle.Render(cells.Truncate("link: "+u.Link, inner)))
	}
	return lines
}

// loopDetailLines is the bottom strip for a loop summary row. The row carries
// the loop, not a unit, so the strip names the round the loop is on and the
// unit that round is working.
func (m viewModel) loopDetailLines(l plan.LoopRow, inner int) []string {
	head := titleStyle.Render(l.ID) + "  " + statusStyles[l.State].Render(l.State) + dimStyle.Render("  loop")
	lines := []string{head}
	lines = append(lines, cells.Truncate("focus: "+collapseSpace(l.Focus), inner))

	rows := m.loopRounds(l)
	if len(rows) == 0 {
		lines = append(lines, dimStyle.Render(cells.Truncate(fmt.Sprintf("cap: %d", l.Rounds), inner)))
	} else {
		lines = append(lines, dimStyle.Render(cells.Truncate(fmt.Sprintf("round %d/%d", l.Round, l.Rounds), inner)))
		if u, ok := m.roundPick(rows[m.currentRoundIndex(l)]); ok {
			kind, round, _ := plan.LoopChildKind(l.ID, u.ID)
			now := fmt.Sprintf("%s, round %d", kind, round)
			lines = append(lines, cells.Truncate("now: "+now+" · "+collapseSpace(u.Goal), inner))
		}
	}
	lines = append(lines, dimStyle.Render(cells.Truncate("d opens the round timeline", inner)))
	return lines
}

func (m viewModel) footerView() string {
	keys := "j/k move · enter detail · space actions"
	if m.prefix {
		keys = "space: choose an action · esc cancels"
	}
	if m.state.UpdatedAt == "" && !m.prefix {
		keys = "no state yet · " + keys
	}
	if m.notice != "" {
		keys = m.notice
	}
	return ruleStyle.Render(strings.Repeat("─", max(0, m.width))) + "\n" + dimStyle.Render(keys)
}
