package server

import (
	"os"
	"path/filepath"
	"time"

	"dm/internal/box"
	"dm/internal/layout"
	"dm/internal/session"
	"dm/internal/theme"
	"dm/internal/wire"
)

// fitToClientsLocked takes the shared session size from the largest attached
// sizing client. Every client draws the same layout, but a small one, such as a
// dm nested in one of this session's own panes, must not shrink the display of
// the others. A viewer is no entry in this fit: it never sizes the session, so
// with only viewers attached the size stays what it was. The caller holds s.mu
// and reports whether the size changed.
func (s *server) fitToClientsLocked() bool {
	cols, rows := 0, 0
	for cl := range s.clients {
		if cl.role == wire.RoleViewer {
			continue
		}
		if cl.cols > cols {
			cols = cl.cols
		}
		if cl.rows > rows {
			rows = cl.rows
		}
	}
	if cols < 20 || rows < 5 {
		return false
	}
	if cols == s.cols && rows == s.rows {
		return false
	}
	s.cols, s.rows = cols, rows
	return true
}

// requestedRailLocked is the stored width, floored at zero, before the screen
// clamp. The caller holds s.mu.
func (s *server) requestedRailLocked() int {
	if !s.st.RailSet {
		return layout.DefaultRail
	}
	if s.st.Rail < 0 {
		return 0
	}
	return s.st.Rail
}

// railLocked is the effective sidebar width for the current screen. The caller
// holds s.mu.
func (s *server) railLocked() int {
	return layout.EffectiveRail(s.cols, s.requestedRailLocked())
}

// setRail records the requested width and returns the effective one. A
// requested 0 hides the rail. The value is clamped when it is used, not when
// it is stored, so a wider terminal restores a wider rail.
func (s *server) setRail(requested int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.st.Rail = requested
	s.st.RailSet = true
	rail := s.railLocked()
	_ = s.st.Save()
	return rail
}

// paneRectsLocked is the active window's layout with the zoom applied: the
// zoomed pane takes the box a single unsplit pane gets, and every sibling keeps
// its layout rectangle. A zoom that no longer names a pane of the window is
// dropped here, so a dead or switched-away pane cannot hold it. The caller
// holds s.mu.
func (s *server) paneRectsLocked() map[string]layout.Rect {
	win := s.st.ActiveWindow()
	area := layout.PaneAreaForWithTabBar(s.cols, s.rows, s.railLocked())
	rects := s.windowRectsLocked(win, area)
	if _, ok := rects[s.zoom]; !ok {
		s.zoom = ""
		return rects
	}
	rects[s.zoom] = layout.InsetBox(area, s.cfg.Padding())
	return rects
}

// windowRectsLocked is the one place a window's pane rects come from, so the
// snapshot, the pty sizing, the claims and focus-dir all agree on where a pane
// sits. A window with the scroll flag on is a horizontal strip of columns: one
// pane per column in tree order, filled from the left at offset zero, so the
// strip runs past the screen edge and every pane keeps a rect. Each column
// takes the config's scroll-size share of the area width, so the default fills
// the view with one pane and a reload changes the width on the next resync. The client owns
// the camera and clips; the server sizes each off-screen column to its column
// width before anybody sees it. With the flag off this is the split tree,
// exactly as it was. The caller holds s.mu.
func (s *server) windowRectsLocked(win *session.Window, area layout.Rect) map[string]layout.Rect {
	rects := map[string]layout.Rect{}
	if win.Scroll {
		// The column share comes from the config, so a reload that changes
		// scroll-size resizes every column on the next resync.
		s := layout.NewStrip(layout.AllPanes(win.Root), area.W, s.cfg.ScrollSize())
		layout.StripRects(s, area, s.Gap, 0, rects)
		return rects
	}
	layout.Layout(win.Root, area, s.cfg.Padding(), rects)
	return rects
}

// cloneTree copies a layout tree. A snapshot holds the copy so the client
// writer's marshal, which runs off s.mu, cannot race a split that rewrites
// the live tree's Kids slice.
func cloneTree(n *layout.Node) *layout.Node {
	if n == nil {
		return nil
	}
	cp := &layout.Node{Pane: n.Pane, Dir: n.Dir}
	if len(n.Kids) > 0 {
		cp.Kids = make([]*layout.Node, len(n.Kids))
		for i, k := range n.Kids {
			cp.Kids[i] = cloneTree(k)
		}
	}
	if len(n.Sizes) > 0 {
		cp.Sizes = append([]float64(nil), n.Sizes...)
	}
	return cp
}

// clearZoom drops the zoom. It is one view of one focus, so a focus or layout
// change ends it.
func (s *server) clearZoom() {
	s.mu.Lock()
	s.zoom = ""
	s.mu.Unlock()
}

func (s *server) snapshotLocked() *wire.Snapshot {
	win := s.st.ActiveWindow()
	rects := s.paneRectsLocked()
	snap := &wire.Snapshot{
		Version:      wire.StreamVersion,
		Session:      s.st.Name,
		Workspace:    s.st.ActiveWorkspace().Name,
		Windows:      []wire.WindowInfo{},
		ActiveWindow: s.st.ActiveWorkspace().Active,
		Focus:        win.Focus,
		Cols:         s.cols,
		Rows:         s.rows,
		Rail:         s.railLocked(),
		RailWant:     s.requestedRailLocked(),
		Zoom:         s.zoom,
		Pad:          s.cfg.Padding(),
		Fold:         s.cfg.DefaultFold(),
		FoldKnown:    true,
		Root:         cloneTree(win.Root),
		Sync:         win.Sync,
		Scroll:       win.Scroll,
		Web:          s.web != nil,
		Ask:          wireAsks(s.st.Ask),
		Form:         wireForms(s.st.Form),
	}
	for _, w := range s.st.ActiveWorkspace().Windows {
		snap.Windows = append(snap.Windows, wire.WindowInfo{
			ID: w.ID, Name: w.Name, Named: w.Named, Layout: w.Layout, Scroll: w.Scroll})
	}
	paneInfo := func(id string, rect layout.Rect) wire.PaneInfo {
		info := wire.PaneInfo{ID: id, Rect: rect}
		if pc := s.panes[id]; pc != nil {
			st := pc.status()
			info.Status = st.State
			info.Message = st.Message
			info.Kind = st.Kind
			info.Alt = pc.alt
			info.Mouse = pc.mouse
			info.Paste = pc.paste
		}
		if ps := s.st.Panes[id]; ps != nil {
			info.Name = ps.Name
			info.Group = ps.Group
			info.Owner = ps.Owner
			info.Cols, info.Rows = ps.Cols, ps.Rows
			if ps.Restarted {
				info.Restart = true
			}
		}
		return info
	}
	for _, id := range layout.AllPanes(win.Root) {
		snap.Panes = append(snap.Panes, paneInfo(id, rects[id]))
	}
	// The shelved panes follow the window's panes in shelf order. Each keeps
	// its id, its name and its status, and carries no rect and the shelf
	// flag: a client draws none of them as a pane, and every walk that feeds
	// geometry or reflow skips them.
	for _, id := range s.st.Shelf {
		info := paneInfo(id, layout.Rect{})
		info.Shelf = true
		snap.Panes = append(snap.Panes, info)
	}
	snap.ShelfActive = s.st.ShelfActive
	snap.ShelfFolded = s.st.ShelfFolded
	// The fold map is copied, not shared: a toggle writes it under s.mu while
	// a snapshot handed to a client is marshaled outside the lock.
	if len(s.st.ShelfGroupFolded) > 0 {
		snap.ShelfGroupFolded = make(map[string]bool, len(s.st.ShelfGroupFolded))
		for name, folded := range s.st.ShelfGroupFolded {
			snap.ShelfGroupFolded[name] = folded
		}
	}
	snap.All = s.allPanesLocked()
	return snap
}

// noteStatusChange stamps the second a pane's agent state moved. A repeat of
// the same state is not a change, so a chatty program that reports working
// every second keeps its first stamp.
func (s *server) noteStatusChange(id, from, to string) {
	if from == to {
		return
	}
	s.mu.Lock()
	if s.statusChangedAt == nil {
		s.statusChangedAt = map[string]int64{}
	}
	s.statusChangedAt[id] = time.Now().Unix()
	s.mu.Unlock()
}

// noteStatus persists the agent mark and the reporting app. Both keep the
// sidebar calling a pane an agent after state=clear, and both survive a server
// or pane restart because they live in the state file.
func (s *server) noteStatus(id string, st wire.Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ps := s.st.Panes[id]
	if ps == nil {
		return
	}
	changed := false
	if !ps.Reported {
		ps.Reported = true
		changed = true
	}
	if st.App != "" && ps.App != st.App {
		ps.App = st.App
		changed = true
	}
	if changed {
		_ = s.st.Save()
	}
}

// fillPaneFactsLocked fills the facts a pane carries wherever it sits: the
// name and app from its state, the folder and git facts, the live status,
// title and session from its pane connection, and the agent mark. A pane is
// an agent when it has a recorded name, reported the status protocol at least
// once, or has a status other than empty or unknown; otherwise it is a shell.
// A window row and a shelf row read the same fields this way. The caller holds
// s.mu.
func (s *server) fillPaneFactsLocked(info *wire.AllPane) {
	ps := s.st.Panes[info.ID]
	if ps != nil {
		info.Name = ps.Name
		info.App = ps.App
		info.Owner = ps.Owner
		gi := s.gitFor(ps.Cwd)
		info.Cwd = ps.Cwd
		info.Root = gi.root
		info.Branch = gi.branch
		info.Worktree = gi.worktree
		info.InRepo = gi.inRepo
		info.Dirty = gi.dirty
		info.Added = gi.added
		info.Deleted = gi.deleted
		info.Head = gi.head
		info.HeadSubject = gi.headSubject
		info.Upstream = gi.upstream
		info.Ahead = gi.ahead
		info.Behind = gi.behind
		info.Files = gi.files
		info.FileNames = gi.fileNames
	}
	if pc := s.panes[info.ID]; pc != nil {
		pst := pc.status()
		info.Status = pst.State
		info.Message = pst.Message
		info.Kind = pst.Kind
		info.Title = pc.title
		info.SessionFile, info.SessionID = pc.session()
		info.StatusChangedAt = s.statusChangedAt[info.ID]
	}
	info.Agent = info.Name != "" || (ps != nil && ps.Reported) ||
		(info.Status != "" && info.Status != "unknown")
}

// allPanesLocked lists every pane in the session in workspace, window, tree
// order, then the shelf in the shelf's own order. A shelved pane is in no
// workspace and no window, so those fields stay empty and Shelf is the whole
// of its place. The caller holds s.mu.
func (s *server) allPanesLocked() []wire.AllPane {
	out := make([]wire.AllPane, 0, len(s.st.Panes))
	for i, ws := range s.st.Workspaces {
		wsActive := i == s.st.Active
		for j, w := range ws.Windows {
			winActive := wsActive && j == ws.Active
			for _, id := range layout.AllPanes(w.Root) {
				info := wire.AllPane{
					ID: id, Workspace: ws.ID, WorkspaceName: ws.Name, Project: ws.Project,
					Window: w.ID, WindowName: w.Name, WindowNamed: w.Named,
					WorkspaceActive: wsActive, WindowActive: winActive,
					Focus: winActive && id == w.Focus,
				}
				info.WindowUnfolded = w.Unfolded
				info.WorkspaceUnfolded = ws.Unfolded
				info.ProjectFolded = s.st.ProjectFold[ws.Project]
				if ws.Project != "" {
					if slot, ok := s.st.ProjectAccent[ws.Project]; ok &&
						slot >= 0 && slot < len(theme.DefaultTheme().Accents) {
						info.ProjectAccent = slot
						info.ProjectAccentSet = true
					}
				}
				s.fillPaneFactsLocked(&info)
				out = append(out, info)
			}
		}
	}
	// The shelf follows the window rows. It carries the pane's own facts, so
	// the page lists it like any other row, and its empty workspace and window
	// are what tell a reader it is in none.
	for _, id := range s.st.Shelf {
		info := wire.AllPane{ID: id, Shelf: true}
		if ps := s.st.Panes[id]; ps != nil {
			info.Group = ps.Group
		}
		s.fillPaneFactsLocked(&info)
		out = append(out, info)
	}
	return out
}

// removePaneFiles deletes the three files a pane owns in the session dir: its
// socket, the daemon's pid file and its log. A pane daemon removes only its own
// socket on the way out, so every path that retires a closed pane calls this or
// the log and the pid file stay behind. The error is dropped because the caller
// is retiring a pane either way, and a file that is already gone is the normal
// case here. Call it after s.mu.Unlock: the removal is filesystem work and not
// worth serialising the session for.
//
// Only a close calls this. A pane that exited on its own keeps its log, which is
// the record of why it went, so the natural-exit tail removes the socket and the
// pid file and leaves the log alone.
//
// The caller must pass an id it has just taken out of this session's state. The
// id is joined into a path under the session dir, so an id straight from a
// client would make this a way to delete arbitrary files. Every caller retires a
// pane the session owned at that moment, and a close naming an unknown id never
// reaches here.
func (s *server) removePaneFiles(id string) {
	sock := s.st.PaneSock(id)
	_ = os.Remove(sock)
	_ = os.Remove(sock + ".pid")
	// The log is the one file the daemon never removes: a close that skips it
	// leaves one log per closed pane for the life of the session dir.
	_ = os.Remove(filepath.Join(s.st.SessionDir(), "panes", id+".log"))
}

// paneExited removes a dead pane from the layout. A split collapses, focus
// moves to a live neighbour, an empty window closes. When the session has no
// panes left the server ends the session and every client detaches.
func (s *server) paneExited(id string) {
	s.mu.Lock()
	pc := s.panes[id]
	// An exit interrupts the operator unless a client is attached and the pane
	// is the focus it is looking at. The decision and the pane's last message
	// are taken before the pane leaves the state, because its recorded name
	// and message go with it.
	notifyExit := !s.operatorSeesLocked(id)
	exitBody := ""
	if pc != nil {
		exitBody = pc.status().Message
	}
	// The pane's record conn goes with it: nothing on the other end will speak
	// again, and a client that asked for records is owed the exit frame only.
	if rc := s.recPanes[id]; rc != nil {
		delete(s.recPanes, id)
		if rc.c != nil {
			_ = rc.c.Close()
		}
	}
	delete(s.panes, id)
	delete(s.st.Panes, id)
	delete(s.statusChangedAt, id)
	delete(s.paneSpawn, id)
	delete(s.paneWatch, id)
	// The pane's forwarded count goes with it: a row for an id that is gone
	// would read as a pane still producing zero bytes.
	delete(s.produced, id)
	// A shelf member's exit leaves the shelf: a row naming a dead id would
	// focus nothing. The active index follows the member it named.
	s.st.DropShelf(id)
	// The pane's asks go with it, answered or not: nobody can answer a dead
	// pane, so a listed ask would be a ghost.
	asksDropped := s.dropPaneAsksLocked(id)

	// The window this exit empties, so the shelf can refill it below.
	found, emptyWindow, emptied := s.prunePaneTreeLocked(id)
	if !found && pc == nil {
		// The layout and the map forgot the pane before its daemon died, the
		// path a close-pane kill takes. The daemon's own cleanup removes only
		// the socket, so take the pane's files here: a close must leave neither
		// the log nor the pid file in the session dir.
		if asksDropped {
			_ = s.st.Save()
			s.pushAskLocked()
		}
		s.mu.Unlock()
		s.removePaneFiles(id)
		return
	}
	// A session with a live shelf never loses its last window.
	if emptyWindow && emptied != nil && s.treePaneCountLocked() == 0 {
		emptyWindow = !s.refillWindowFromShelfLocked(emptied)
	}
	if emptyWindow {
		s.dropEmptyWindows()
	}
	// The exit may have closed a project's last workspace, so its slot frees
	// before the state saves further down.
	s.refreshProjectAccentsLocked()
	// The exit joins the box before the teardown, so the entry names the pane
	// while the suppression decision is still the one on screen.
	if found || pc != nil {
		s.notePaneExitLocked(id, exitBody, !found || !notifyExit)
	}
	if s.countPanes() == 0 {
		s.mu.Unlock()
		if pc != nil {
			_ = pc.c.Close()
		}
		// The session is over, so the files go with the last pane rather than
		// waiting on endSession: a server that dies inside endSession must not
		// leave the log of the pane that ended it.
		s.removePaneFiles(id)
		s.endSession()
		return
	}
	s.mu.Unlock()
	if pc != nil {
		_ = pc.c.Close()
	}
	// The socket and the pid file go, but not the log. A natural exit is not a
	// close: the log is what a dead pane leaves behind to say why it went, and
	// the reaper writes its reason there. Removing it here would take that
	// diagnostic away, and the blackbox reaper test reads it. A close retires
	// the files through removePaneFiles; an exit keeps its log.
	sock := s.st.PaneSock(id)
	_ = os.Remove(sock)
	_ = os.Remove(sock + ".pid")

	s.broadcastPaneExit(id)
}

// prunePaneTreeLocked removes the pane from every window's tree and moves the
// focus to a live neighbour. It reports whether a tree held the pane, whether
// the exit emptied a window, and which window it emptied.
func (s *server) prunePaneTreeLocked(id string) (found, emptyWindow bool, emptied *session.Window) {
	for _, ws := range s.st.Workspaces {
		for _, w := range ws.Windows {
			if !layout.FindLeaf(w.Root, id) {
				continue
			}
			found = true
			ids := layout.AllPanes(w.Root)
			at := 0
			for i, pid := range ids {
				if pid == id {
					at = i
				}
			}
			if root, ok := layout.PruneLeaf(w.Root, id); ok {
				w.Root = root
			}
			rest := layout.AllPanes(w.Root)
			if len(rest) > 0 {
				if w.Focus == id {
					if at >= len(rest) {
						at = len(rest) - 1
					}
					w.Focus = rest[at]
				}
				continue
			}
			w.Root = nil
			emptyWindow = true
			emptied = w
		}
	}
	return found, emptyWindow, emptied
}

// refillWindowFromShelfLocked gives the shelf's active member the window the
// exit emptied, so a session with a live shelf never carries zero windows. It
// reports whether the shelf had a member to give.
func (s *server) refillWindowFromShelfLocked(emptied *session.Window) bool {
	sid := s.shelfActivePaneLocked()
	if sid == "" {
		return false
	}
	emptied.Root = &layout.Node{Pane: sid}
	emptied.Focus = sid
	emptied.Layout = ""
	s.st.DropShelf(sid)
	return true
}

// notePaneExitLocked posts the pane's exit to the box. The entry is logged
// whatever the decision; the renderer pops it unless notify is true.
func (s *server) notePaneExitLocked(id, exitBody string, notify bool) {
	msg := "exited"
	if exitBody != "" {
		msg = "exited: " + exitBody
	}
	// A failed save keeps the entry in memory; the producer has no caller to
	// tell.
	e, _ := s.boxStoreLocked(&box.PostReq{
		Key:   box.NotifyPrefix + id,
		State: box.StateNote,
		Msg:   msg,
	})
	s.notifyBoxEntryLocked(e, notify)
}

// broadcastPaneExit pushes the new layout to every client and replays the
// active window's panes.
func (s *server) broadcastPaneExit(id string) {
	s.syncSizes()
	s.mu.Lock()
	_ = s.st.Save()
	s.broadcastLocked(wire.Msg{Type: "exit", Target: id})
	s.broadcastLocked(wire.Msg{Type: "snapshot", Snap: s.snapshotLocked()})
	ids := layout.AllPanes(s.st.ActiveWindow().Root)
	s.mu.Unlock()

	s.broadcastScreens(ids)
	for _, pid := range ids {
		rp := readPaneReplay(s.st, pid)
		if !rp.ok {
			continue
		}
		s.mu.Lock()
		if pc := s.panes[pid]; pc != nil {
			pc.alt, pc.mouse = rp.alt, rp.mouse
		}
		s.broadcastLocked(wire.Msg{Type: "replay", Target: pid, Data: rp.data, St: &rp.st})
		s.mu.Unlock()
	}
}

// dropEmptyWindows removes windows with no panes and workspaces left with no
// windows, keeping the active window and workspace pointing at something real.
func (s *server) dropEmptyWindows() {
	var activeWin *session.Window
	if ws := s.st.ActiveWorkspace(); ws.Active >= 0 && ws.Active < len(ws.Windows) {
		activeWin = ws.Windows[ws.Active]
	}
	var keep []*session.Workspace
	for _, ws := range s.st.Workspaces {
		var wins []*session.Window
		for _, w := range ws.Windows {
			if w.Root != nil && len(layout.AllPanes(w.Root)) > 0 {
				wins = append(wins, w)
			}
		}
		if len(wins) == 0 {
			continue
		}
		ws.Windows = wins
		ws.Active = 0
		for i, w := range wins {
			if w == activeWin {
				ws.Active = i
			}
		}
		keep = append(keep, ws)
	}
	if len(keep) == 0 {
		s.st.Workspaces = nil
		s.st.Active = 0
		return
	}
	s.st.Workspaces = keep
	if s.st.Active >= len(keep) {
		s.st.Active = len(keep) - 1
	}
}

// countPanes counts every live pane of the session, the shelved ones included:
// a shelved pane still owns a PTY, so a session that kept one is not empty and
// must not tear down.
func (s *server) countPanes() int {
	return s.treePaneCountLocked() + len(s.st.Shelf)
}

// treePaneCountLocked counts the panes in the layout, the shelf excluded. It
// is what a close or an exit can take away. The caller holds s.mu.
func (s *server) treePaneCountLocked() int {
	n := 0
	for _, ws := range s.st.Workspaces {
		for _, w := range ws.Windows {
			n += len(layout.AllPanes(w.Root))
		}
	}
	return n
}
