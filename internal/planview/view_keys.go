package planview

import (
	"dm/internal/cells"
	"dm/internal/plan"
	"dm/internal/tui"
	"fmt"
	"strings"
)

// prefixMenu is the set of actions behind space. Motion, fold, detail and the
// overlays stay direct; everything that changes the view or leaves it is here.
var prefixMenu = []struct{ key, label string }{
	{" ", "fold selected"},
	{"f", "focus lane"},
	{"w", "open worktree in $EDITOR"},
	{"o", "open link"},
	{"r", "reload"},
	{"t", "tree"},
	{"s", "sections"},
	{"h", "hide settled"},
	{"c", "collapse all"},
	{"e", "expand all"},
	{"?", "help"},
	{"q", "quit"},
}

// prefixKey executes one prefixed action. esc cancels; an unknown key says so
// and returns, so a stray press never changes the run.
func (m viewModel) prefixKey(name string) (viewModel, keyAction) {
	switch name {
	case "esc":
		return m, keyNone
	case "ctrl+c":
		return m, keyQuit
	case " ":
		m.toggleFold()
	case "o":
		u, ok := m.cardRow()
		if !ok || u.Link == "" {
			m.notice = "no link on this unit"
			return m, keyNone
		}
		if err := OpenURL(u.Link); err != nil {
			m.notice = "cannot open: " + err.Error()
		}
		return m, keyNone
	case "f":
		u, ok := m.focusTarget()
		if !ok {
			return m, keyNone
		}
		if u.Agent == "" {
			m.openReport(u)
			return m, keyNone
		}
		return m, keyFocus
	case "w":
		return m.editWorktree()
	case "r":
		return m, keyReload
	case "t":
		m.mode = "tree"
		m.rebuildOrder(m.selectedID())
	case "s":
		m.mode = "sections"
		m.rebuildOrder(m.selectedID())
	case "h":
		m.hideSettled = !m.hideSettled
		m.rebuildOrder(m.selectedID())
	case "c":
		for _, id := range plan.Foldable(plan.PruneForest(plan.BuildForest(m.snap), m.hidden)) {
			m.folded[id] = true
			m.foldExplicit[id] = true
		}
		m.rebuildOrder(m.selectedID())
	case "e":
		m.folded = map[string]bool{}
		m.foldExplicit = map[string]bool{}
		for _, l := range m.snap.Loops {
			m.foldExplicit[l.ID] = true // an explicit unfold beats an unstarted loop's auto fold
		}
		m.rebuildOrder(m.selectedID())
	case "?":
		m.help = !m.help
	case "q":
		return m, keyQuit
	default:
		m.notice = "no action on " + name
	}
	m.clampCursor()
	return m, keyNone
}

// prefixBox is the which-key pane: every action the prefix can take, drawn
// bottom right while the prefix is open.
func (m viewModel) prefixBox() string {
	keyLabel := func(k string) string {
		if k == " " {
			return "space"
		}
		return k
	}
	keyW, labelW := 0, 0
	for _, a := range prefixMenu {
		keyW = max(keyW, cells.RuneLen(keyLabel(a.key)))
		labelW = max(labelW, cells.RuneLen(a.label))
	}
	var rows []string
	for i := 0; i < len(prefixMenu); i += 2 {
		row := fmt.Sprintf("%-*s %-*s", keyW, keyLabel(prefixMenu[i].key), labelW, prefixMenu[i].label)
		if i+1 < len(prefixMenu) {
			row += "   " + fmt.Sprintf("%-*s %-*s", keyW, keyLabel(prefixMenu[i+1].key), labelW, prefixMenu[i+1].label)
		}
		rows = append(rows, row)
	}
	head := dimStyle.Render("space") + "   " + dimStyle.Render("esc cancels")
	return box(head+"\n"+strings.Join(rows, "\n"), 0, borderStyle)
}

// overlayBottomRight draws box over the last rows of body, flush right. Each
// covered row is replaced whole: splicing styled text by column would cut
// escape sequences.
func overlayBottomRight(body, box string, width int) string {
	lines := strings.Split(body, "\n")
	boxLines := strings.Split(box, "\n")
	pad := width - tui.DisplayWidth(box)
	if pad < 0 {
		pad = 0
	}
	offset := len(lines) - len(boxLines)
	for i, line := range boxLines {
		row := offset + i
		if row < 0 || row >= len(lines) {
			continue
		}
		lines[row] = strings.Repeat(" ", pad) + line
	}
	return strings.Join(lines, "\n")
}

func (m viewModel) choiceMode() bool { return len(m.choosing) > 0 }

// choose moves the picker and opens the selected encounter. No plan is loaded
// until a choice is made.
func (m viewModel) choose(name string) (viewModel, keyAction) {
	switch name {
	case "j", "down":
		m.choice++
	case "k", "up":
		m.choice--
	case "enter":
		e := m.choosing[m.choice]
		m.choosing = nil
		if e.Err != nil {
			m.err = fmt.Errorf("%s: %w", plan.ShortPath(e.Path), e.Err)
			return m, keyNone
		}
		m.planPath, m.statePath = e.Path, plan.StatePath(e.Path)
		return m, keyReload
	case "q", "esc", "ctrl+c":
		return m, keyQuit
	}
	if m.choice < 0 {
		m.choice = 0
	}
	if m.choice >= len(m.choosing) {
		m.choice = len(m.choosing) - 1
	}
	return m, keyNone
}

// choiceView is the encounter picker: one line per plan, most recently touched first.
func (m viewModel) choiceView() string {
	width := 0
	for _, e := range m.choosing {
		width = max(width, cells.RuneLen(plan.ShortPath(e.Path)))
	}
	var b strings.Builder
	for i, e := range m.choosing {
		cursor := "  "
		if i == m.choice {
			cursor = "❯ "
		}
		name := e.Name
		if e.Err != nil {
			name = "unreadable"
		}
		fmt.Fprintf(&b, "%s%s  %s", cursor, plan.Pad(plan.ShortPath(e.Path), width), name)
		if i+1 < len(m.choosing) {
			b.WriteString("\n")
		}
	}
	content := titleStyle.Render("dungeon") + "  choose an encounter\n\n" + box(b.String(), 0, viewStyle{}) + "\n\n" +
		dimStyle.Render("j/k move · enter open · q quit")
	return centerBlock(content, max(40, m.width), max(12, m.height))
}
