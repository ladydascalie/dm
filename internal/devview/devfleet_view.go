package devview

// The dev fleet's frame: a header over the registry rows, the selected run's
// pane under them, and the two cards the keys open. The rows are painted with
// the fleet vocabulary internal/planview exports, so the two fleet views cannot
// drift apart in style, width or clipping.

import (
	"fmt"
	"strings"
	"time"

	"dm/internal/cells"
	"dm/internal/dev"
	"dm/internal/segment"
	"dm/internal/tui"
)

// devFleetMetrics are the column widths one frame's rows are painted with. Each
// is as wide as its widest cell, capped at what an eye can follow; the command
// takes whatever the row has left.
type devFleetMetrics struct {
	state, pid, ports, repo, worktree, branch int
	// commandRoom is the frame the path columns share between them.
	commandRoom int
}

func devFleetMetricsFor(rows []devFleetRow, width int) devFleetMetrics {
	mt := devFleetMetrics{
		state: 5, pid: 5, ports: 5, repo: 4, worktree: 8, branch: 6,
		commandRoom: max(6, width),
	}
	for _, row := range rows {
		mt.state = max(mt.state, cells.Cells(row.state()))
		mt.pid = max(mt.pid, cells.Cells(row.pidCell()))
		mt.ports = max(mt.ports, cells.Cells(row.portsCell()))
		mt.repo = max(mt.repo, cells.Cells(devFleetRepo(row)))
		mt.worktree = max(mt.worktree, cells.Cells(devFleetWorktree(row)))
		mt.branch = max(mt.branch, cells.Cells(devFleetBranch(row)))
	}
	// The three path columns share the frame: a repo path can be long, and a
	// column that took whatever it wanted would push the command off the row.
	// A value over its cap is elided with the theme's mark.
	pathCap := max(10, mt.commandRoom/6)
	mt.repo = min(mt.repo, pathCap)
	mt.worktree = min(mt.worktree, pathCap)
	mt.branch = min(mt.branch, pathCap)
	return mt
}

// devFleetRepo is the repo column: the main checkout's top level.
func devFleetRepo(row devFleetRow) string { return tui.OrDash(row.entry.Repo) }

// devFleetWorktree is the worktree column: the linked worktree, a dash in the
// main checkout.
func devFleetWorktree(row devFleetRow) string { return tui.OrDash(row.entry.Worktree) }

// devFleetBranch is the branch column: a dash on a detached HEAD.
func devFleetBranch(row devFleetRow) string { return tui.OrDash(row.entry.Branch) }

// devFleetCommand is the command column: the command line a human reads. A
// file the registry could not use has no command, so its error prints there
// instead of vanishing from the screen.
func devFleetCommand(row devFleetRow) string {
	if row.entry.Err != nil {
		// dev.List names the file in the error, so the row says it once.
		return row.entry.Err.Error()
	}
	if row.entry.Command != "" {
		return row.entry.Command
	}
	return tui.OrDash(strings.Join(row.entry.Argv, " "))
}

// rowLine draws one row: STATE, PID, PORTS, REPO, WORKTREE, BRANCH, COMMAND,
// with the cursor's row painted on the focus ground to the frame edge.
func devFleetLine(row devFleetRow, mt devFleetMetrics, width int, selected bool) []segment.Seg {
	state := cells.Pad(cells.Elide(row.state(), mt.state), mt.state)
	pid := cells.Pad(cells.Elide(row.pidCell(), mt.pid), mt.pid)
	ports := cells.Pad(cells.Elide(row.portsCell(), mt.ports), mt.ports)
	repo := cells.Pad(cells.Elide(devFleetRepo(row), mt.repo), mt.repo)
	worktree := cells.Pad(cells.Elide(devFleetWorktree(row), mt.worktree), mt.worktree)
	branch := cells.Pad(cells.Elide(devFleetBranch(row), mt.branch), mt.branch)
	tail := strings.Join([]string{pid, ports, repo, worktree, branch, devFleetCommand(row)}, "  ")
	if selected {
		// The cursor covers the whole row, so the ground reaches the frame edge.
		plain := cells.Elide(state+"  "+tail, max(1, width))
		return []segment.Seg{tui.FleetSelected(cells.Pad(plain, width))}
	}
	// The state cell keeps the colour of the row's band; the rest is quiet, the
	// way the table paints a row it is not pointing at. The clip runs over the
	// runs, so a narrow frame never cuts a rune.
	band := "stale"
	if row.entry.Live {
		band = "working"
	}
	if row.entry.Err != nil {
		band = "blocked"
	}
	return segment.ClipSegs([]segment.Seg{tui.FleetStatus(band, state), tui.FleetDim("  " + tail)}, max(1, width))
}

// listLines draws the two bands and marks the cursor's line in the block.
func (m devFleetModel) listLines(width int) ([][]segment.Seg, int) {
	if m.loading {
		// One line, the way the plan pane names its own load: an empty table
		// must not read as an empty registry.
		return [][]segment.Seg{{tui.FleetDim(cells.Truncate("loading the registry …", max(1, width)))}}, 0
	}
	if m.loadErr != "" {
		return [][]segment.Seg{{tui.FleetStatus("blocked", cells.Truncate(m.loadErr, max(1, width)))}}, 0
	}
	if len(m.rows) == 0 {
		return [][]segment.Seg{{tui.FleetDim(cells.Truncate("no dev runs registered under "+dev.DirAt(m.root), max(1, width)))}}, 0
	}
	mt := devFleetMetricsFor(m.rows, width)
	var lines [][]segment.Seg
	cursorLine := 0
	section := -1
	for i, row := range m.rows {
		if sec := row.section(); sec != section {
			if section != -1 {
				lines = append(lines, nil)
			}
			lines = append(lines, []segment.Seg{
				tui.FleetSection(fmt.Sprintf("%s %d", devFleetSectionLabels[sec], m.count(sec))),
			})
			section = sec
		}
		if i == m.cursor {
			cursorLine = len(lines)
		}
		lines = append(lines, devFleetLine(row, mt, width, i == m.cursor))
	}
	return lines, cursorLine
}

// sourceLine names where the rows came from and how old they are: the registry
// path and the age of the snapshot, which is the only clock the view holds.
func (m devFleetModel) sourceLine() string {
	line := "registry " + dev.DirAt(m.root)
	if m.loadedAt.IsZero() {
		return line
	}
	return line + " · updated " + tui.FleetAge(m.loadedAt)
}

// header is the top block: the title, the band counts, the source line and the
// rule under them.
func (m devFleetModel) header() [][]segment.Seg {
	right := tui.FleetDim(fmt.Sprintf("%d live · %d stale", m.count(devFleetSectionLive), m.count(devFleetSectionStale)))
	out := [][]segment.Seg{
		tui.FleetSpread([]segment.Seg{tui.FleetBold("dm dev fleet")}, []segment.Seg{right}, m.width),
		{tui.FleetDim(cells.Truncate(m.sourceLine(), max(1, m.width)))},
	}
	return append(out, tui.FleetRule(m.width))
}

// headerHeight counts the rows header draws, so the list keeps the frame inside
// the terminal.
func (m devFleetModel) headerHeight() int { return 3 }

// listBody is the list and the preview over the room the header and footer
// leave.
func (m devFleetModel) listBody() [][]segment.Seg {
	lines, cursorLine := m.listLines(m.width)
	return tui.FleetListBody(tui.FleetList{Height: m.height, HeaderHeight: m.headerHeight(), Cursor: cursorLine}, lines, m.previewRows)
}

// previewRows is the selected run's pane under the list: the header naming the
// pane and whether it is live, the error beside it, then the screen.
func (m devFleetModel) previewRows(height int) [][]segment.Seg {
	return tui.FleetPreviewRows(tui.FleetPreview{
		Width:  m.width,
		Header: m.previewHeader,
		Err:    m.previewErr,
		Text:   m.preview,
		Empty:  "no run selected",
	}, height)
}

// detailCard is the card `enter` and `d` open: every field the record carries,
// then the same preview, in a full frame.
func (m devFleetModel) detailCard() [][]segment.Seg {
	row, ok := m.selected()
	if !ok {
		return [][]segment.Seg{{tui.FleetDim("no run selected")}}
	}
	inner := max(30, min(m.width-6, 110))
	rows := [][]segment.Seg{
		{tui.FleetBold(row.entry.Name), tui.FleetPlain("  "), tui.FleetStatus(row.state(), row.state())},
		nil,
	}
	for _, field := range devFleetFields(row) {
		rows = append(rows, []segment.Seg{
			tui.FleetDim(fmt.Sprintf("%-12s", field[0])),
			tui.FleetPlain(cells.Truncate(field[1], max(1, inner-12))),
		})
	}
	rows = append(rows, m.detailPreviewRows(inner)...)
	rows = append(rows, nil)
	return tui.FleetBox(rows, inner, tui.FleetTheme.Palette.RailDim)
}

// devFleetFields is every fact the record carries, in the order a reader wants
// it: what ran, from where, on which pane, and for how long.
func devFleetFields(row devFleetRow) [][2]string {
	e := row.entry
	started := "-"
	if !e.Started.IsZero() {
		started = e.Started.Local().Format(time.RFC3339)
	}
	fields := [][2]string{
		{"state", row.state()},
		{"pid", row.pidCell()},
		{"repo", devFleetRepo(row)},
		{"worktree", devFleetWorktree(row)},
		{"branch", devFleetBranch(row)},
		{"cwd", tui.OrDash(e.Cwd)},
		{"command", tui.OrDash(e.Command)},
		{"argv", tui.OrDash(strings.Join(e.Argv, " "))},
		{"started", started},
		{"session", tui.OrDash(e.Session)},
		{"pane", tui.OrDash(e.Pane)},
		{"ports", row.portsCell()},
	}
	if e.Err != nil {
		fields = append(fields, [2]string{"file", e.Name}, [2]string{"error", e.Err.Error()})
	}
	return fields
}

// detailPreviewRows is the preview under the card: the run's screen, or the
// reason there is none.
func (m devFleetModel) detailPreviewRows(inner int) [][]segment.Seg {
	rows := [][]segment.Seg{nil, {tui.FleetSection("PREVIEW")}}
	if m.previewHeader != "" {
		rows = append(rows, []segment.Seg{tui.FleetDim(cells.Truncate(m.previewHeader, inner))})
	}
	if m.previewErr != "" {
		rows = append(rows, []segment.Seg{tui.FleetStatus("blocked", cells.Truncate("! "+m.previewErr, inner))})
	}
	if m.preview != "" {
		preview := strings.Split(strings.ReplaceAll(m.preview, "\t", "    "), "\n")
		if len(preview) > 12 {
			preview = preview[len(preview)-12:]
		}
		for _, line := range preview {
			rows = append(rows, []segment.Seg{tui.FleetPlain(cells.Truncate(line, inner))})
		}
	}
	return rows
}

// actionBox is the box `space` opens: the two asks the view can make.
func (m devFleetModel) actionBox() [][]segment.Seg {
	return tui.FleetActionBox(devFleetActions, m.action)
}

// footer is the rule and the key line, or the last action's answer.
func (m devFleetModel) footer() [][]segment.Seg {
	keys := "j/k move · enter detail · space actions · q quit"
	if m.overlay == "detail" {
		keys = "esc close · q quit"
	}
	if m.overlay == "actions" {
		keys = "f/c run · j/k choose · enter run · esc close · q quit"
	}
	if m.notice != "" {
		keys = m.notice
	}
	return [][]segment.Seg{tui.FleetRule(m.width), {tui.FleetDim(cells.Truncate(keys, max(1, m.width)))}}
}

// render is the whole frame, top down, before it is clipped to the window.
func (m devFleetModel) render() []tui.FleetRow {
	if m.overlay == "detail" {
		// The card is a full frame: a card squeezed into the top third is
		// unreadable, and esc brings the list back.
		out := m.header()
		out = append(out, m.detailCard()...)
		return tui.FleetRuns(append(out, m.footer()...))
	}
	body := m.listBody()
	if m.overlay == "actions" {
		body = tui.FleetOverlay(body, m.actionBox(), m.width)
	}
	out := m.header()
	return tui.FleetRuns(append(out, append(body, m.footer()...)...))
}

// frameRows is the frame clipped to the window: a frame one line taller than
// the screen scrolls the alt screen and pushes the header off the top.
func (m devFleetModel) frameRows() []tui.FleetRow {
	return tui.FleetClamp(m.render(), m.width, m.height)
}

// fill paints the frame into s, one row per screen row. The loop owns the
// screen transitions and the write; this only fills the rows.
func (m devFleetModel) fill(s *tui.Screen) {
	if s == nil {
		return
	}
	m.width, m.height = s.Cols, s.Rows
	tui.FleetPaint(s, m.frameRows())
}

// View is the frame as text with the runs' escapes: what --once prints.
func (m devFleetModel) View() string {
	return tui.FleetText(m.frameRows())
}
