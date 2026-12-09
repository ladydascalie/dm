package client

import (
	"dm/internal/rail"
	"dm/internal/wire"
)

// railClick consumes a mouse event over the sidebar. A left press on the bottom
// control row toggles the rail full <-> thin. A left press on a workspace row
// focuses its first pane; a second press within the double click window opens
// the workspace's rename prompt; a left press on the workspace caret toggles
// its fold.
// A left press on a window row focuses the window's first pane; a left press on
// the window caret toggles the window fold; a second press within the double
// click window opens the window's rename prompt. A left press on a pane row
// focuses that pane; a second press within the double click window opens the
// pane's rename prompt. Every other rail event is swallowed so it never reaches
// a pane, and a drag that began in the rail stays swallowed outside it.
func (t *tui) railClick(ev mouseEvent, x, y int) bool {
	if t.snap == nil || t.snap.Rail <= 0 {
		return false
	}
	if x < 0 || x >= t.snap.Rail || y < 0 || y >= t.snap.Rows-1 {
		return t.railOutside(ev)
	}
	if ev.release {
		t.railPress = false
		if t.winDrag != nil {
			t.winDragRelease()
		} else if t.wsDrag != nil {
			t.wsDragRelease()
		}
		return true
	}
	// A held press in the rail belongs to a drag when one is armed. The rail
	// keeps owning the pointer, so a pane never sees the motion.
	if ev.btn&32 != 0 && t.railDragMove(y) {
		return true
	}
	// A right press on a row opens that row's menu. The control row is the
	// session's own menu. The press arms railPress and the menu swallows its
	// release, so the pane menu never sees it.
	if ev.btn&3 == 2 && ev.btn&32 == 0 && ev.btn&64 == 0 {
		t.railRightPress(x, y)
		return true
	}
	if ev.btn&3 == 0 && ev.btn&32 == 0 && ev.btn&64 == 0 {
		t.railLeftPress(x, y)
	}
	return true
}

// railOutside handles a rail event that lands off the rail columns. A press that
// began in the rail keeps owning its motion, and a drag dropped outside the rail
// cancels. It reports false when no rail press is outstanding, so the event goes
// to the pane under the pointer.
func (t *tui) railOutside(ev mouseEvent) bool {
	if !t.railPress {
		return false
	}
	if ev.release {
		t.railPress = false
		t.cancelWinDrag() // a drop outside the rail cancels
		t.cancelWsDrag()
		return true
	}
	if ev.btn&32 != 0 {
		return true // an armed drag keeps owning motion off the rail
	}
	t.railPress = false
	return false
}

// railDragMove follows a held press inside the rail when a window or workspace
// drag is armed. It reports whether a drag took the motion.
func (t *tui) railDragMove(y int) bool {
	if t.winDrag != nil {
		t.winDragMove(y)
		return true
	}
	if t.wsDrag != nil {
		t.wsDragMove(y)
		return true
	}
	return false
}

// railRightPress opens the menu of the row under the press. The control row is
// the session's own menu.
func (t *tui) railRightPress(x, y int) {
	t.railPress = true
	if rail.RailControlAt(t.snap, x, y) {
		t.openSessionMenu(x, y)
	} else if it, ok := rail.RailItemAt(t.snap, x, y, t.railOff); ok {
		t.openRailMenu(it, x, y)
	}
}

// railLeftPress runs a left press on the rail: the bottom control row, a git
// mark and a tree row answer in that order. A press that names no row is spent
// on the rail, so it never reaches the pane under it.
func (t *tui) railLeftPress(x, y int) {
	t.railPress = true
	if t.railControlPress(x, y) {
		return
	}
	if t.railMarkPress(x, y) {
		return
	}
	if t.railRowPress(x, y) {
		return
	}
	t.clearRailPress()
}

// railControlPress handles a press on the rail's bottom control row: it toggles
// the rail and never focuses a pane or folds a window.
func (t *tui) railControlPress(x, y int) bool {
	if !rail.RailControlAt(t.snap, x, y) {
		return false
	}
	t.clearRailPress()
	if t.conn != nil {
		t.toggleRailControl()
	}
	return true
}

// railMarkPress handles a press on a git mark before the row it closes: the
// mark's cells are the row's own cells, so the row branch would focus a pane for
// a press that asked for facts. A pane's own mark comes first because it names a
// pane rather than a window.
func (t *tui) railMarkPress(x, y int) bool {
	if id := rail.RailPaneGitMarkAt(t.snap, x, y, t.railOff); id != "" {
		t.clearRailPress()
		t.gitPaneMarkPress(id)
		return true
	}
	if id := rail.RailGitMarkAt(t.snap, x, y, t.railOff); id != "" {
		t.clearRailPress()
		t.gitWindowMarkPress(id)
		return true
	}
	return false
}

// railRowPress runs a press on a project, pane, fold, shelf group, shelf
// header, window, workspace or shelf row. It reports false when the press names
// no row.
func (t *tui) railRowPress(x, y int) bool {
	if it, ok := rail.RailItemAt(t.snap, x, y, t.railOff); ok && it.Kind == rail.Project {
		return t.railProjectPress(it, x, y)
	}
	if id := rail.RailPaneAt(t.snap, x, y, t.railOff); id != "" {
		return t.railPanePress(x, y, id)
	}
	if id := rail.RailFoldAt(t.snap, x, y, t.railOff); id != "" {
		return t.railFoldPress(id)
	}
	if group, ok := rail.RailShelfGroupAt(t.snap, x, y, t.railOff); ok {
		// A group subheader folds that group alone. The section's own fold is
		// the header above it and stays independent of every group fold.
		t.clearRailPress()
		if t.conn != nil {
			_ = t.conn.Send(wire.Msg{Type: "req", Action: "toggle-fold", Target: wire.ShelfGroupTarget(group)})
		}
		return true
	}
	if rail.RailShelfHeaderAt(t.snap, x, y, t.railOff) {
		// The header's body summons the shelf float, the way the status bar's
		// chip does. The mark the row paints is a control, so a press on it
		// answers.
		t.clearRailPress()
		t.shelfToggle()
		return true
	}
	if id := rail.RailWindowAt(t.snap, x, y, t.railOff); id != "" {
		return t.railWindowPress(x, y, id)
	}
	if ws := rail.RailWorkspaceAt(t.snap, x, y, t.railOff); ws != "" {
		return t.railWorkspacePress(x, y, ws)
	}
	if id := rail.RailShelfAt(t.snap, x, y, t.railOff); id != "" {
		return t.railShelfPress(x, y, id)
	}
	return false
}

// railProjectPress runs a press on a project header: its caret toggles the fold,
// and any other cell focuses the first pane of the group's first workspace. A
// second press does nothing, and the row never opens a menu.
func (t *tui) railProjectPress(it rail.RailItem, x, y int) bool {
	if id := rail.RailFoldAt(t.snap, x, y, t.railOff); id != "" {
		return t.railFoldPress(id)
	}
	if t.isRailDoubleClick(y) {
		return true
	}
	if id := t.firstPaneInProject(it.Project); id != "" && t.conn != nil {
		_ = t.conn.Send(wire.Msg{Type: "req", Action: "focus", Target: id})
	}
	return true
}

// railPanePress runs a press on a pane row: it focuses the pane, and a second
// press on the same row within the double click window opens the pane's rename
// prompt.
func (t *tui) railPanePress(x, y int, id string) bool {
	if t.isRailDoubleClick(y) {
		if it, ok := rail.RailItemAt(t.snap, x, y, t.railOff); ok {
			t.openRenamePromptFor("pane", it.Pane, it.PaneName)
		}
	} else if t.conn != nil {
		_ = t.conn.Send(wire.Msg{Type: "req", Action: "focus", Target: id})
	}
	return true
}

// railFoldPress toggles the fold of the workspace, window, shelf section or
// shelf group whose caret took the press. Nothing moves focus.
func (t *tui) railFoldPress(id string) bool {
	t.clearRailPress()
	if t.conn != nil {
		_ = t.conn.Send(wire.Msg{Type: "req", Action: "toggle-fold", Target: id})
	}
	return true
}

// railWindowPress runs a press on a window row: it focuses the first available
// pane in that window, which also makes the window active, and a second press on
// the same row opens the window's rename prompt. A first press arms a possible
// drag: the focus stays, and the drag arms only when the pointer moves to
// another rail row. A second press renames and arms nothing, so a pointer that
// wanders while the prompt is open cannot reorder the window it names.
func (t *tui) railWindowPress(x, y int, id string) bool {
	if t.isRailDoubleClick(y) {
		t.cancelWinDrag()
		if it, ok := rail.RailItemAt(t.snap, x, y, t.railOff); ok {
			t.openRenamePromptFor("window", it.Window, it.WindowName)
		}
		return true
	}
	if pid := t.firstPaneInWindow(id); pid != "" && t.conn != nil {
		_ = t.conn.Send(wire.Msg{Type: "req", Action: "focus", Target: pid})
	}
	if it, ok := rail.RailItemAt(t.snap, x, y, t.railOff); ok {
		t.winDragStart(it, y)
	}
	return true
}

// railWorkspacePress runs a press on a workspace row: it focuses the first pane
// in the workspace, a second press on the same row opens the workspace's rename
// prompt, and a first press arms a possible drag the way a window row does. A
// second press renames and arms nothing, so a pointer that wanders while the
// prompt is open cannot reorder the workspace it names.
func (t *tui) railWorkspacePress(x, y int, ws string) bool {
	if t.isRailDoubleClick(y) {
		t.cancelWsDrag()
		if it, ok := rail.RailItemAt(t.snap, x, y, t.railOff); ok {
			t.openRenamePromptFor("workspace", it.Workspace, it.Text)
		}
		return true
	}
	if t.conn != nil {
		for _, p := range t.snap.All {
			if p.Workspace == ws {
				_ = t.conn.Send(wire.Msg{Type: "req", Action: "focus", Target: p.ID})
				break
			}
		}
	}
	if it, ok := rail.RailItemAt(t.snap, x, y, t.railOff); ok {
		t.wsDragStart(it, y)
	}
	return true
}

// railShelfPress runs a press on a shelf member row: it selects the member and
// opens the float when it was closed, and a second press on the same row opens
// the member's rename prompt instead.
func (t *tui) railShelfPress(x, y int, id string) bool {
	if t.isRailDoubleClick(y) {
		if it, ok := rail.RailItemAt(t.snap, x, y, t.railOff); ok {
			t.renameShelfMember(it.Pane)
		}
		return true
	}
	// A shelved pane is in no tree, so the server moves the shelf's active index
	// and leaves the window focus alone. The float opens when it was closed, so
	// the click both selects the member and shows it.
	if t.conn != nil {
		_ = t.conn.Send(wire.Msg{Type: "req", Action: "focus", Target: id})
	}
	if t.shelf == nil {
		t.shelfToggle()
	}
	return true
}

// windowForPane resolves a pane id to its window id from the snapshot. An
// unknown pane returns "".
func (t *tui) windowForPane(pane string) string {
	if t.snap == nil {
		return ""
	}
	for _, p := range t.snap.All {
		if p.ID == pane {
			return p.Window
		}
	}
	return ""
}

// firstPaneInProject returns the first pane of the group's first workspace, or
// "" when the group or that workspace has no pane. A project row click goes
// here: the row names the group, and the group's first workspace is the first
// workspace row tagged with that project.
func (t *tui) firstPaneInProject(project string) string {
	if t.snap == nil || project == "" {
		return ""
	}
	workspace := ""
	for _, it := range rail.RailItems(t.snap) {
		if it.Kind == rail.Workspace && it.Project == project {
			workspace = it.Workspace
			break
		}
	}
	if workspace == "" {
		return ""
	}
	for _, p := range t.snap.All {
		if p.Workspace == workspace {
			return p.ID
		}
	}
	return ""
}

// firstPaneInWindow returns the first pane in the window from the snapshot, or
// "" when the window has no pane. A window row click and its menu Focus both
// go here.
func (t *tui) firstPaneInWindow(window string) string {
	if t.snap == nil {
		return ""
	}
	for _, p := range t.snap.All {
		if p.Window == window {
			return p.ID
		}
	}
	return ""
}
