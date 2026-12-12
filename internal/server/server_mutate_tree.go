package server

import (
	"fmt"
	"math"
	"strings"

	"dm/internal/layout"
	"dm/internal/session"
	"dm/internal/wire"
)

// killPanes sends the kill frame to every pane and closes the socket. It
// runs off s.mu: a pane that has stopped reading its socket would hold the
// write, and with it the whole session, for as long as the send blocks.
func killPanes(pcs []*paneConn) {
	for _, pc := range pcs {
		_ = pc.send(wire.Msg{Action: "kill"})
		_ = pc.c.Close()
	}
}

// removeWorkspaceLocked drops the workspace at idx and takes every pane under
// it out of the state. The caller holds s.mu and leaves at least one
// workspace behind, so the active index can be clamped to a real workspace.
// It returns the panes to kill; the caller calls killPanes after unlocking.
func (s *server) removeWorkspaceLocked(idx int) []*paneConn {
	ws := s.st.Workspaces[idx]
	var ids []string
	for _, w := range ws.Windows {
		ids = append(ids, layout.AllPanes(w.Root)...)
	}
	s.st.Workspaces = append(s.st.Workspaces[:idx], s.st.Workspaces[idx+1:]...)
	if s.st.Active >= len(s.st.Workspaces) {
		s.st.Active = len(s.st.Workspaces) - 1
	}
	var kill []*paneConn
	for _, pid := range ids {
		if pc := s.panes[pid]; pc != nil {
			delete(s.panes, pid)
			kill = append(kill, pc)
		}
		delete(s.st.Panes, pid)
		s.dropPaneAsksLocked(pid)
	}
	return kill
}

func (s *server) closeWorkspace(id string) error {
	s.mu.Lock()
	idx := -1
	for i, ws := range s.st.Workspaces {
		if ws.ID == id {
			idx = i
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return fmt.Errorf("no workspace %q", id)
	}
	if len(s.st.Workspaces) == 1 {
		s.mu.Unlock()
		return fmt.Errorf("cannot close the last workspace")
	}
	kill := s.removeWorkspaceLocked(idx)
	// The workspace may have been the project's last one, so its slot frees.
	s.refreshProjectAccentsLocked()
	s.mu.Unlock()
	killPanes(kill)
	return nil
}

// closeWindow removes a window and kills its panes. A window that is the only
// one in its workspace takes the workspace with it. It refuses only the last
// window of the last workspace, so a close never ends the session. Any window
// left behind stays active with its active index on a real window.
func (s *server) closeWindow(id string) error {
	s.mu.Lock()
	var ws *session.Workspace
	idx, wsIdx := -1, -1
	for i, w := range s.st.Workspaces {
		for j, win := range w.Windows {
			if win.ID == id {
				ws, idx, wsIdx = w, j, i
			}
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return fmt.Errorf("no window %q", id)
	}
	if len(ws.Windows) == 1 {
		if len(s.st.Workspaces) == 1 {
			s.mu.Unlock()
			return fmt.Errorf("cannot close the last window")
		}
		kill := s.removeWorkspaceLocked(wsIdx)
		// The workspace may have been the project's last one, so its slot
		// frees.
		s.refreshProjectAccentsLocked()
		s.mu.Unlock()
		killPanes(kill)
		return nil
	}
	win := ws.Windows[idx]
	ids := layout.AllPanes(win.Root)
	ws.Windows = append(ws.Windows[:idx], ws.Windows[idx+1:]...)
	switch {
	case idx < ws.Active:
		ws.Active--
	case idx == ws.Active:
		ws.Active = len(ws.Windows) - 1
	}
	if ws.Active >= len(ws.Windows) {
		ws.Active = len(ws.Windows) - 1
	}
	var kill []*paneConn
	for _, pid := range ids {
		if pc := s.panes[pid]; pc != nil {
			delete(s.panes, pid)
			kill = append(kill, pc)
		}
		delete(s.st.Panes, pid)
		s.dropPaneAsksLocked(pid)
	}
	s.mu.Unlock()
	killPanes(kill)
	return nil
}

// validateArgv refuses an argv the pane flag cannot carry back: every element
// must be non-empty and free of NUL bytes, the rules the __pane --argv flag
// enforces, plus commas, which are the flag's separator. A comma inside an
// element would split on the way back to the daemon and respawn a different
// program, so it is refused here; what the server stores is exactly what the
// restart runs.
func validateArgv(argv []string) error {
	if len(argv) == 0 {
		return nil
	}
	for _, a := range argv {
		if a == "" {
			return fmt.Errorf("argv has an empty element")
		}
		if strings.ContainsRune(a, ',') {
			return fmt.Errorf("argv element %q contains a comma", a)
		}
		if strings.ContainsRune(a, '\x00') {
			return fmt.Errorf("argv element contains a NUL byte")
		}
	}
	return nil
}

// swapPanes exchanges the ids of two leaves of the same tree. The panes trade
// ids in place, so every rectangle keeps its shape and both ids stay leaves.
// Focus is untouched: the focused pane's id survives the swap, so it keeps
// focus wherever the swap leaves it. A swap is a manual tree change, so it
// forgets the window's stored preset layout.
func (s *server) swapPanes(a, b string) error {
	if a == "" || b == "" || a == b {
		return fmt.Errorf("swap-panes needs two panes")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ws := range s.st.Workspaces {
		for _, win := range ws.Windows {
			if !layout.FindLeaf(win.Root, a) || !layout.FindLeaf(win.Root, b) {
				continue
			}
			if !layout.Swap(win.Root, a, b) {
				return fmt.Errorf("no pane %q or %q", a, b)
			}
			win.Layout = ""
			return nil
		}
	}
	return fmt.Errorf("no pane %q", a)
}

// swapByDir swaps the active window's focused pane with the neighbour
// focus-dir would reach in dir. It reuses activeNeighbor, so the pane it
// swaps is exactly the one focus-dir would focus. No neighbour fails with the
// same error focus-dir gives, naming the direction and the pane. A swap is a
// manual tree change, so it forgets the window's stored preset layout.
func (s *server) swapByDir(dir string) error {
	switch dir {
	case "left", "right", "up", "down":
	default:
		return fmt.Errorf("dir must be left, right, up or down")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	win := s.st.ActiveWindow()
	n, err := s.activeNeighbor(dir)
	if err != nil {
		return err
	}
	if !layout.Swap(win.Root, win.Focus, n) {
		return fmt.Errorf("no pane %q or %q", win.Focus, n)
	}
	win.Layout = ""
	return nil
}

// movePane moves the leaf pane id to the edge of target in dir. Both ids must
// be leaves of the same window; the moved pane takes the focus.
func (s *server) movePane(id, target, dir string) error {
	switch dir {
	case "left", "right", "up", "down":
	default:
		return fmt.Errorf("dir must be left, right, up or down")
	}
	if id == "" || target == "" {
		return fmt.Errorf("move-pane needs a pane and a target")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ws := range s.st.Workspaces {
		for _, win := range ws.Windows {
			if !layout.FindLeaf(win.Root, id) || !layout.FindLeaf(win.Root, target) {
				continue
			}
			if !layout.Move(win.Root, id, target, dir) {
				return fmt.Errorf("no pane %q", id)
			}
			win.Focus = id
			win.Layout = ""
			return nil
		}
	}
	return fmt.Errorf("no pane %q", id)
}

// splitSpec is one split request: the pane to split, the side the new pane
// takes, the folder and the program it opens, the name the pane carries from
// its first state, the shelf group it joins when it is shelved, who owns it,
// whether it keeps the focus, and whether it goes to the shelf instead of the
// grid.
type splitSpec struct {
	target    string
	dir       string
	cwd       string
	name      string
	group     string
	owner     string
	ratio     float64
	noFocus   bool
	shelf     bool
	argv      []string
	pluginEnv []string
}

func (s *server) split(spec splitSpec) (string, error) {
	target := spec.target
	cwd := spec.cwd
	// A split opens in the folder its source pane stands in now. Ask before
	// taking the lock, for the same reason a window asks.
	if cwd == "" {
		cwd = s.inheritedCwd(target)
	}
	switch spec.dir {
	case "left", "right", "up", "down":
	default:
		return "", fmt.Errorf("dir must be left, right, up or down")
	}
	if err := validateArgv(spec.argv); err != nil {
		return "", err
	}
	// The name is checked before the lock, so a bad one creates no pane and
	// leaves the tree as it was. A group is a label on the shelf's rail row,
	// so it takes the same rule.
	if err := checkName(spec.name); err != nil {
		return "", err
	}
	if err := checkGroup(spec.group); err != nil {
		return "", err
	}
	s.mu.Lock()
	if target == "" {
		target = s.st.ActiveWindow().Focus
	}
	var win *session.Window
	var ws *session.Workspace
	for _, cand := range s.st.Workspaces {
		for _, w := range cand.Windows {
			if layout.FindLeaf(w.Root, target) {
				ws, win = cand, w
			}
		}
	}
	if win == nil {
		s.mu.Unlock()
		return "", fmt.Errorf("no pane %q", target)
	}
	id := win.NewPaneID()
	layout.SplitLeaf(win.Root, target, spec.dir, id, spec.ratio)
	win.Layout = ""
	s.addPaneStateAt(id, cwd, spec.argv, spec.pluginEnv)
	// The name, the shelf group and the owner land with the first state, so
	// the shelf chip and the rail row say which run the pane is instead of its
	// id, the rail draws a shelved pane under its group's subheader, and a
	// sweep can tell a live pane from an orphan. The owner is opaque here.
	if ps := s.st.Panes[id]; ps != nil {
		if spec.name != "" {
			ps.Name = spec.name
		}
		ps.Group = spec.group
		ps.Owner = spec.owner
	}
	if spec.shelf {
		// The pane never reaches the grid: the split gave the window a pane
		// for the length of this call, and the prune takes it back before
		// anything is drawn, so no client can focus it or type into it.
		// shelvePane's last-pane refusal cannot fire here: the split left
		// the window with the pane it split, so the prune never empties it.
		// The shelf needs no lock of its own: this section holds s.mu.
		if root, ok := layout.PruneLeaf(win.Root, id); ok && root != nil {
			win.Root = root
		}
		win.Layout = ""
		s.st.AddShelf(id)
	}
	// A shelved pane takes no focus: it is in no window, so there is nothing
	// to focus, and the shelf's active member stays where it was.
	if !spec.shelf && !spec.noFocus {
		for i, cand := range s.st.Workspaces {
			if cand == ws {
				s.st.Active = i
			}
		}
		for i, cand := range ws.Windows {
			if cand == win {
				ws.Active = i
			}
		}
		win.Focus = id
	}
	s.mu.Unlock()

	if err := s.ensurePane(id); err != nil {
		return id, err
	}
	s.watchPane(id)
	return id, nil
}

// resizeSplit sets the weights of the split between two adjacent panes. Ratio
// is the share the first child keeps, clamped so both sides keep three cells.
func (s *server) resizeSplit(first, second string, ratio float64) error {
	if math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		return fmt.Errorf("bad ratio")
	}
	if first == "" || second == "" || first == second {
		return fmt.Errorf("resize-split needs two panes")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ws := range s.st.Workspaces {
		for _, win := range ws.Windows {
			if !layout.FindLeaf(win.Root, first) || !layout.FindLeaf(win.Root, second) {
				continue
			}
			pa := layout.AncestorPath(win.Root, first, nil)
			pb := layout.AncestorPath(win.Root, second, nil)
			split := layout.LowestCommonAncestor(pa, pb)
			if split == nil || split.Pane != "" {
				return fmt.Errorf("panes %q and %q share no split", first, second)
			}
			if len(split.Kids) != 2 {
				return fmt.Errorf("split has %d panes, want 2", len(split.Kids))
			}
			r, ok := layout.NodeRect(win.Root, split,
				layout.PaneAreaForWithTabBar(s.cols, s.rows, s.railLocked()), s.cfg.Padding())
			if !ok {
				return fmt.Errorf("no rect for split of %q", first)
			}
			horizontal := split.Dir == "row"
			space := r.W
			if !horizontal {
				space = r.H
			}
			// A pane box is border + padding + content + padding + border.
			// The smallest content a drag may leave is 3 cells, so padding
			// does not shrink the floor a pane can be dragged to.
			minBox := 5 + 2*s.cfg.Padding()
			if space < 2 {
				return fmt.Errorf("split between %q and %q is too small", first, second)
			}
			if space < 2*minBox {
				split.Sizes = []float64{0.5, 0.5}
				return nil
			}
			const eps = 1e-9
			lo := float64(minBox)/float64(space) + eps
			hi := 1 - float64(minBox)/float64(space) + eps
			if ratio < lo {
				ratio = lo
			}
			if ratio > hi {
				ratio = hi
			}
			split.Sizes = []float64{ratio, 1 - ratio}
			return nil
		}
	}
	return fmt.Errorf("no pane %q", first)
}

// setFocus takes the lock and moves the focus to a pane.
func (s *server) setFocus(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.setFocusLocked(id)
}

// setFocusLocked moves the focus to a pane, activating its workspace and its
// window, so a client standing in another workspace follows. The caller holds
// s.mu.
func (s *server) setFocusLocked(id string) error {
	for i, ws := range s.st.Workspaces {
		for j, w := range ws.Windows {
			if layout.FindLeaf(w.Root, id) {
				s.st.Active = i
				ws.Active = j
				w.Focus = id
				return nil
			}
		}
	}
	return fmt.Errorf("no pane %q", id)
}

// activeNeighbor is the pane focus-dir would reach from the active window's
// focused pane in dir. It is the one resolution swap-by-dir reuses, so a swap
// key moves a window exactly where its focus-dir twin would. No neighbour
// fails and names the direction and the focused pane.
func (s *server) activeNeighbor(dir string) (string, error) {
	win := s.st.ActiveWindow()
	rects := map[string]layout.Rect{}
	layout.Layout(win.Root, layout.PaneAreaForWithTabBar(s.cols, s.rows, s.railLocked()), s.cfg.Padding(), rects)
	n := layout.Neighbor(rects, win.Focus, dir)
	if n == "" {
		return "", fmt.Errorf("no pane %s of %s", dir, win.Focus)
	}
	return n, nil
}

func (s *server) focusDir(dir string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.activeNeighbor(dir)
	if err != nil {
		return err
	}
	s.st.ActiveWindow().Focus = n
	return nil
}

func (s *server) cyclePane(step int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	win := s.st.ActiveWindow()
	ids := layout.AllPanes(win.Root)
	if len(ids) == 0 {
		return fmt.Errorf("no panes")
	}
	at := 0
	for i, id := range ids {
		if id == win.Focus {
			at = i
		}
	}
	win.Focus = ids[(at+step+len(ids))%len(ids)]
	return nil
}

// presetOrder is the fixed cycle select-layout next walks. It wraps: the name
// after tiled is even-horizontal again.
var presetOrder = []string{"even-horizontal", "even-vertical", "main-horizontal", "main-vertical", "tiled"}

// selectLayout rebuilds the active window's tree as one of the preset
// layouts, over the window's pane ids in tree order. The pane set is exactly
// preserved, so the focus survives untouched. A window with fewer than two
// panes refuses: there is nothing to arrange. An explicit name is stored on
// the window and returned; the name "next" applies the name after the stored
// one around presetOrder, or the first name when nothing is stored, and stores
// it. A manual tree change clears the stored name, so next starts over after
// one.
func (s *server) selectLayout(name string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	win := s.st.ActiveWindow()
	ids := layout.AllPanes(win.Root)
	if len(ids) < 2 {
		return name, fmt.Errorf("select-layout needs at least two panes, window %s has %d", win.ID, len(ids))
	}
	if name == "next" {
		idx := -1
		for i, p := range presetOrder {
			if p == win.Layout {
				idx = i
			}
		}
		name = presetOrder[(idx+1)%len(presetOrder)]
	}
	area := layout.PaneAreaForWithTabBar(s.cols, s.rows, s.railLocked())
	root, ok := layout.ApplyPreset(win.Root, name, ids, area.W, area.H)
	if !ok {
		return name, fmt.Errorf("no layout %q", name)
	}
	win.Root = root
	win.Layout = name
	return name, nil
}

// closePane ends a pane: it leaves the layout, its conn goes, and the daemon is
// killed after the unlock. The pane's files are retired here, in the defer, and
// not left to the exit path.
//
// The exit path is not enough. closePane deletes s.panes before the kill, and
// the watcher's redialPane stands down without pruning when the pane has left
// that map already, so paneExited never runs for this kind of close. Measured:
// closing a pane left its log and pid file behind while every server-side test
// stayed green, because those tests call paneExited by hand.
//
// Do not move the delete of s.panes after the kill to make the exit see the
// pane. That map is also what the exit reads to decide whether the pane was
// operator-visible, so moving it would change which exits notify.
func (s *server) closePane(target string) error {
	s.mu.Lock()
	var kill []*paneConn
	// retired is set once this call has proved the id names a pane it is
	// ending, so the defer never removes files for an id it refused or never
	// found. removePaneFiles joins the id into a path under the session dir.
	retired := ""
	defer func() {
		s.mu.Unlock()
		killPanes(kill)
		if retired != "" {
			s.removePaneFiles(retired)
		}
	}()
	win := s.st.ActiveWindow()
	if target == "" {
		target = win.Focus
	}
	// A shelved pane is in no tree, so the window and the last-pane rules
	// below do not apply to it: it gives up its shelf row and its own conn, and
	// no window moves. The exit path clears the rest, the way it does for a
	// pane the layout has already forgotten.
	if s.st.Shelved(target) {
		if pc := s.panes[target]; pc != nil {
			delete(s.panes, target)
			kill = append(kill, pc)
		}
		s.st.DropShelf(target)
		delete(s.st.Panes, target)
		s.dropPaneAsksLocked(target)
		retired = target
		return nil
	}
	ids := layout.AllPanes(win.Root)
	if len(ids) <= 1 {
		// The last tree pane of the session cannot go while the shelf holds a
		// pane: the session would keep a live shelf with no window to pop it
		// into. A shelf panes pop into a window, so one window must stay.
		if shelf := len(s.st.Shelf); shelf > 0 && s.treePaneCountLocked() <= 1 {
			what := "panes are"
			if shelf == 1 {
				what = "pane is"
			}
			return fmt.Errorf("cannot close %q: it is the last pane in the layout and %d %s on the shelf: pop one into a window first", target, shelf, what)
		}
		// Closing the last pane empties the window. Let the pane's exit drive
		// the normal path, which drops the window and ends the session when
		// nothing is left, exactly like a shell exiting.
		pc := s.panes[target]
		if pc == nil {
			return fmt.Errorf("no pane %q", target)
		}
		s.dropPaneAsksLocked(target)
		kill = append(kill, pc)
		retired = target
		return nil
	}
	at := 0
	for i, id := range ids {
		if id == target {
			at = i
		}
	}
	root, ok := layout.PruneLeaf(win.Root, target)
	if !ok {
		return fmt.Errorf("no pane %q", target)
	}
	win.Root = root
	win.Layout = ""
	if win.Focus == target {
		rest := layout.AllPanes(root)
		if len(rest) > 0 {
			if at >= len(rest) {
				at = len(rest) - 1
			}
			win.Focus = rest[at]
		}
	}
	if pc := s.panes[target]; pc != nil {
		delete(s.panes, target)
		kill = append(kill, pc)
	}
	delete(s.st.Panes, target)
	s.dropPaneAsksLocked(target)
	retired = target
	return nil
}
