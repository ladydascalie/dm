package server

import (
	"encoding/json"
	"fmt"
	"strings"

	"dm/internal/layout"
	"dm/internal/vt"
	"dm/internal/wire"
)

// toggleFold flips a workspace's or window's rail fold state and persists it.
func (s *server) toggleFold(id string) (bool, error) {
	if name, ok := strings.CutPrefix(id, wire.ProjectTargetPrefix); ok {
		return s.toggleProjectFold(name)
	}
	if name, ok := strings.CutPrefix(id, wire.ShelfGroupTargetPrefix); ok {
		return s.toggleShelfGroupFold(name)
	}
	if id == wire.ShelfFoldTarget {
		// The shelf section folds like a window: the flag hides its rows and
		// survives a restart with the rest of the state.
		s.mu.Lock()
		defer s.mu.Unlock()
		s.st.ShelfFolded = !s.st.ShelfFolded
		if err := s.st.Save(); err != nil {
			return false, err
		}
		return !s.st.ShelfFolded, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ws := range s.st.Workspaces {
		if ws.ID == id {
			ws.Unfolded = !ws.Unfolded
			_ = s.st.Save()
			return ws.Unfolded, nil
		}
		for _, w := range ws.Windows {
			if w.ID != id {
				continue
			}
			w.Unfolded = !w.Unfolded
			_ = s.st.Save()
			return w.Unfolded, nil
		}
	}
	return false, fmt.Errorf("no window or workspace %q", id)
}

// toggleShelfGroupFold flips one shelf group's rail fold and persists it. The
// name after the prefix is the group's, and the bare prefix names the default
// group, whose name is the empty string. The fold starts from the wire's
// default, so the first press on a named group unfolds it and the first press
// on the default group folds it. The reply carries the new open state, the same
// answer every other fold gives.
func (s *server) toggleShelfGroupFold(group string) (bool, error) {
	if err := checkGroup(group); err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.ShelfGroupFolded == nil {
		s.st.ShelfGroupFolded = map[string]bool{}
	}
	folded := !wire.ShelfGroupIsFolded(s.st.ShelfGroupFolded, group)
	s.st.ShelfGroupFolded[group] = folded
	if err := s.st.Save(); err != nil {
		return false, err
	}
	return !folded, nil
}

// toggleProjectFold flips a project's rail fold state and persists it. A
// project is a name, so the state is the set of folded names.
func (s *server) toggleProjectFold(name string) (bool, error) {
	if name == "" {
		return false, fmt.Errorf("no project %q", name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.ProjectFold == nil {
		s.st.ProjectFold = map[string]bool{}
	}
	folded := !s.st.ProjectFold[name]
	if folded {
		s.st.ProjectFold[name] = true
	} else {
		delete(s.st.ProjectFold, name)
	}
	if err := s.st.Save(); err != nil {
		return false, err
	}
	return !folded, nil
}

// paneInTreeLocked reports whether id is a pane in this session's layout, in
// any window rather than only the active one. The caller holds s.mu.
func (s *server) paneInTreeLocked(id string) bool {
	for _, ws := range s.st.Workspaces {
		for _, w := range ws.Windows {
			if layout.FindLeaf(w.Root, id) {
				return true
			}
		}
	}
	return false
}

// paneKnownLocked reports whether id names a pane this session carries: one in
// a window's tree, or one a pane left for the shelf. A shelved pane keeps its
// id, its PaneState and its PTY while it sits in no tree, so paneInTreeLocked
// alone cannot see it. The caller holds s.mu.
//
// This is the test for code that reasons about a pane's own identity, such as
// whether a sender may post to the box. An ask, a form or a split has a window
// to draw in and a shelved pane still cannot host one, so those keep
// paneInTreeLocked. Do not unify the two.
//
// s.panes is not the test either: closePane empties it before the pane's exit
// arrives, so it reports a liveness, not an identity. An id never minted fails
// both arms here, which is the forgery this check refuses.
func (s *server) paneKnownLocked(id string) bool {
	return s.paneInTreeLocked(id) || s.st.Shelved(id)
}

func (s *server) statuses() map[string]wire.Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]wire.Status{}
	for id, pc := range s.panes {
		out[id] = pc.status()
	}
	return out
}

// paneLines reads the pane VT through a short-lived socket connection.
func (s *server) paneLines(id string) (paneRead, error) {
	m, err := paneRequest(s.st, id, wire.Msg{Type: "req", Action: "read"})
	if err != nil {
		return paneRead{}, err
	}
	if !m.OK {
		return paneRead{}, fmt.Errorf("%s", m.Error)
	}
	var out paneRead
	if m.St != nil {
		out.Status = *m.St
	}
	out.Lines = m.Lines
	// The pane answers the mode beside its rows: a reader that reflows a grid
	// drawn for another width corrupts a full-screen program's layout.
	var res struct {
		Lines []string `json:"lines"`
		Alt   bool     `json:"alt"`
	}
	if len(m.Res) > 0 {
		_ = json.Unmarshal(m.Res, &res)
	}
	out.Alt = res.Alt
	if out.Lines == nil {
		// A pane started by the short-lived build that moved rows into Res.
		out.Lines = res.Lines
	}
	return out, nil
}

// paneRead is the read action's answer, flattened for a caller that draws a
// pane: the rows it shows, its status, and whether its program holds the
// alternate screen, which says the rows are the grid at the pty's width.
type paneRead struct {
	Lines  []string
	Status wire.Status
	Alt    bool
}

// paneHistory replays the pane's ring into a tall terminal and returns the
// rows immediately above the live screen, oldest first. A pane on the alternate
// screen has no ring to replay, so its scrollback comes from the pictures its
// program painted instead.
func (s *server) paneHistory(id string, n int) ([]string, error) {
	if n <= 0 {
		return nil, fmt.Errorf("history needs lines > 0")
	}
	// The tall replay must use the pane's own PTY size, not its layout rect:
	// a pane in an inactive workspace keeps its 80x24 PTY until it is shown.
	// Copy the size under the lock, because syncSizes writes it there; a
	// pointer kept past the unlock reads a torn Cols and Rows.
	s.mu.Lock()
	ps := s.st.Panes[id]
	width, height := 0, 0
	if ps != nil {
		width, height = ps.Cols, ps.Rows
	}
	s.mu.Unlock()
	if width <= 0 || height <= 0 {
		return nil, fmt.Errorf("no pane %q", id)
	}
	r := layout.Rect{W: width, H: height}
	rp := readPaneReplay(s.st, id)
	if !rp.ok {
		return nil, fmt.Errorf("no pane %q", id)
	}
	if rp.alt {
		// A program on the alternate screen paints over one grid, so the line
		// ring holds nothing to replay. The pane keeps the last pictures it
		// painted instead, and those are this pane's scrollback.
		frames, err := s.paneAltFrames(id)
		if err != nil {
			return nil, fmt.Errorf("pane %q keeps no alternate-screen history: %w", id, err)
		}
		return altScrollback(frames, n), nil
	}
	rows := vt.ReplayRows(rp.data, r.W, r.H, n+r.H)
	if len(rows) == 0 {
		return []string{}, nil
	}
	end := len(rows) - r.H
	if end < 0 {
		end = 0
	}
	// Leading blank rows are not reachable, like the client's scrollStart. A
	// history that holds nothing but blanks keeps them: those rows sit
	// directly above the live screen and are a real window, not padding above
	// the oldest content.
	top := 0
	for top < end && vt.BlankRow(rows[top]) {
		top++
	}
	if top == end {
		top = 0
	}
	start := end - n
	if start < top {
		start = top
	}
	if start > end {
		start = end
	}
	out := make([]string, 0, end-start)
	for y := start; y < end; y++ {
		out = append(out, vt.PlainRow(rows[y]))
	}
	return out, nil
}

// altScrollback renders a scrollback read for a pane on the alternate screen
// from the pictures its program painted, oldest first. The newest rows are taken
// first, so a short read never reaches back past what the program just showed,
// and they are laid out in the order they were shown. A frame taller than the
// room left gives its bottom rows: those sit nearest the picture that followed
// it. The answer never carries more than n rows, and an empty history answers an
// empty list rather than a failure.
func altScrollback(frames [][]string, n int) []string {
	if n <= 0 {
		return []string{}
	}
	var chunks [][]string
	room := n
	for i := len(frames) - 1; i >= 0 && room > 0; i-- {
		f := frames[i]
		if len(f) > room {
			f = f[len(f)-room:]
		}
		if len(f) == 0 {
			continue
		}
		chunks = append(chunks, f)
		room -= len(f)
	}
	out := make([]string, 0, n-room)
	for i := len(chunks) - 1; i >= 0; i-- {
		out = append(out, chunks[i]...)
	}
	return out
}

// paneAltFrames asks a pane for the pictures it painted on the alternate screen,
// oldest first. The pane answers empty when its program never painted one.
func (s *server) paneAltFrames(id string) ([][]string, error) {
	m, err := paneRequest(s.st, id, wire.Msg{Type: "req", Action: wire.ActionAltFrames})
	if err != nil {
		return nil, err
	}
	if !m.OK {
		return nil, fmt.Errorf("%s", m.Error)
	}
	return m.Frames, nil
}

// paneYank asks a pane for the replay rows of its last Enter, up to the prompt
// when the shell marks one. The reply carries every replayed row, the first row
// with content and the total row count: the client cuts lines at start, drops
// trailing blank rows and owns the clipboard. The anchor flag is false when the
// pane has never been sent an Enter.
func (s *server) paneYank(id string) ([]string, int, int, bool, error) {
	m, err := paneRequest(s.st, id, wire.Msg{Type: "req", Action: "yank"})
	if err != nil {
		return nil, 0, 0, false, err
	}
	if !m.OK {
		return nil, 0, 0, false, fmt.Errorf("%s", m.Error)
	}
	var res struct {
		Lines  []string `json:"lines"`
		Start  int      `json:"start"`
		Rows   int      `json:"rows"`
		Anchor bool     `json:"anchor"`
	}
	if len(m.Res) > 0 {
		if err := json.Unmarshal(m.Res, &res); err != nil {
			return nil, 0, 0, false, err
		}
	}
	return res.Lines, res.Start, res.Rows, res.Anchor, nil
}

// writeOpts is the shape of one write: whether an Enter follows the text, and
// whether the text is a pasted block. A paste never enters; the pane frames it
// for a program that asked for bracketed paste.
type writeOpts struct {
	enter bool
	paste bool
}

func (s *server) writeTo(id, text string, o writeOpts) error {
	s.mu.Lock()
	pc := s.panes[id]
	// A shelf pane lives outside every tree but keeps its shell running, so a
	// script may still type into it. Watch, read and wait already accept one.
	known := s.paneKnownLocked(id)
	s.mu.Unlock()
	if !known {
		return fmt.Errorf("no pane %q", id)
	}
	if pc == nil {
		// A pane can exist in the layout but not be adopted yet.
		if err := s.ensurePane(id); err != nil {
			return err
		}
		s.watchPane(id)
		s.mu.Lock()
		pc = s.panes[id]
		s.mu.Unlock()
	}
	if pc == nil {
		return fmt.Errorf("no pane %q", id)
	}
	s.mu.Lock()
	dsts, synced := s.syncDestsLocked(id)
	s.mu.Unlock()
	if !synced {
		err := pc.send(wire.Msg{Action: "write", Msg: text, Enter: o.enter, Paste: o.paste})
		if err != nil {
			s.rearmPaneWatcher(id)
		}
		return err
	}
	for _, p := range dsts {
		if err := p.send(wire.Msg{Action: "write", Msg: text, Enter: o.enter, Paste: o.paste}); err != nil {
			s.rearmPaneWatcher(p.id)
		}
	}
	return nil
}

// syncPaneIDsLocked returns the pane ids a synced write must reach: nil when
// id's window is not synced, otherwise every pane of that window in tree
// order. The caller holds s.mu.
func (s *server) syncPaneIDsLocked(id string) []string {
	for _, ws := range s.st.Workspaces {
		for _, win := range ws.Windows {
			if !layout.FindLeaf(win.Root, id) {
				continue
			}
			if !win.Sync {
				return nil
			}
			return layout.AllPanes(win.Root)
		}
	}
	return nil
}

// syncDestsLocked resolves a synced write's destinations to their live pane
// connections, in tree order, so the caller sends after dropping the lock. A
// window that is not synced returns false; the caller then writes to the
// target alone. The caller holds s.mu.
func (s *server) syncDestsLocked(id string) ([]*paneConn, bool) {
	ids := s.syncPaneIDsLocked(id)
	if ids == nil {
		return nil, false
	}
	dsts := make([]*paneConn, 0, len(ids))
	for _, pid := range ids {
		if pc := s.panes[pid]; pc != nil {
			dsts = append(dsts, pc)
		}
	}
	return dsts, true
}

// sendKeys delivers a keys frame to the pane named by id, or to every live
// pane of its window, in tree order, when that window is synced. The target
// pane must be live, exactly as the single-pane path requires.
func (s *server) sendKeys(id string, keys []byte) error {
	s.mu.Lock()
	pc := s.panes[id]
	dsts, synced := s.syncDestsLocked(id)
	s.mu.Unlock()
	if pc == nil {
		return fmt.Errorf("no pane %q", id)
	}
	if !synced {
		err := pc.send(wire.Msg{Action: "write", Keys: keys})
		if err != nil {
			s.rearmPaneWatcher(id)
		}
		return err
	}
	for _, p := range dsts {
		if err := p.send(wire.Msg{Action: "write", Keys: keys}); err != nil {
			s.rearmPaneWatcher(p.id)
		}
	}
	return nil
}

// synchronizePanes toggles the active window's sync flag, or sets it when on
// names a value. It returns the new value. Sync makes every write to a pane
// of that window reach every live pane of it; other windows are untouched.
func (s *server) synchronizePanes(on *bool) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	win := s.st.ActiveWindow()
	if on == nil {
		win.Sync = !win.Sync
	} else {
		win.Sync = *on
	}
	return win.Sync, nil
}

// scrollLayout toggles the active window's scroll flag, or sets it when on
// names a value. It returns the new value. Scroll draws the window as one
// horizontal strip of columns, one pane per column; other windows are
// untouched.
func (s *server) scrollLayout(on *bool) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	win := s.st.ActiveWindow()
	if on == nil {
		win.Scroll = !win.Scroll
	} else {
		win.Scroll = *on
	}
	return win.Scroll, nil
}

// mutation runs fn and saves state. fn takes the lock itself, because it may
// need to spawn a process, which must not happen under the lock.
func (s *server) mutation(fn func() error) error {
	if err := fn(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.Save()
}

// afterMutation clears the zoom, then resizes panes, broadcasts the new layout
// and re-sends replays. A focus, split, close, window or workspace change is a
// new layout, so the zoom ends here once for all of them.
func (s *server) afterMutation() {
	s.clearZoom()
	s.resync()
}

// resync resizes panes, broadcasts the new layout and re-sends the screens and
// replays. A client rebuilds its VT when the layout changes.
func (s *server) resync() {
	s.syncSizes()
	s.mu.Lock()
	snap := s.snapshotLocked()
	s.broadcastLocked(wire.Msg{Type: "snapshot", Snap: snap})
	s.mu.Unlock()
	// Clients rebuild their VT after a layout change; send the screen, then
	// replay the rings as history.
	s.mu.Lock()
	ids := layout.AllPanes(s.st.ActiveWindow().Root)
	all := s.sessionPaneIDsLocked()
	s.mu.Unlock()
	s.broadcastScreens(ids)
	// A viewer subscribes to the whole session. A quiet pane in another window
	// gets no byte to trigger a fetch, so the resync pictures it too, while the
	// sizing client keeps the active window's burst.
	s.broadcastViewerScreens(panesOutside(all, ids))
	for _, id := range ids {
		rp := readPaneReplay(s.st, id)
		if !rp.ok {
			continue
		}
		s.mu.Lock()
		if pc := s.panes[id]; pc != nil {
			pc.alt, pc.mouse = rp.alt, rp.mouse
		}
		s.broadcastLocked(wire.Msg{Type: "replay", Target: id, Data: rp.data, St: &rp.st})
		s.mu.Unlock()
	}
}

// setPaneCwd records where a pane's shell stands and redraws when it moved. A
// move is the rail's folder, its git labels and the folder the next pane opens
// in, all at once.
func (s *server) setPaneCwd(id, cwd string) {
	if cwd == "" {
		return
	}
	s.mu.Lock()
	ps := s.st.Panes[id]
	if ps == nil || ps.Cwd == cwd {
		s.mu.Unlock()
		return
	}
	ps.Cwd = cwd
	_ = s.st.Save()
	s.mu.Unlock()
	s.pushSnapshot()
}

// setPaneTitle records a pane's OSC window title. A title is the shell's
// name, so it repaints the rail at most once a titlePushEvery.
func (s *server) setPaneTitle(id, title string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pc := s.panes[id]
	if pc == nil || pc.title == title {
		return
	}
	pc.title = title
	s.pushTitleLocked()
}

// liveCwd is where a pane's shell stands now. It asks the pane, because the
// recorded cwd is the folder the pane was born in and a cd never rewrites it.
// The recorded cwd answers when the pane daemon cannot: a dead daemon, or one
// spawned by an older binary.
func (s *server) liveCwd(id string) string {
	if id != "" {
		if m, err := paneRequest(s.st, id, wire.Msg{Type: "req", Action: "cwd"}); err == nil && m.Cwd != "" {
			return m.Cwd
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ps := s.st.Panes[id]; ps != nil {
		return ps.Cwd
	}
	return ""
}

// inheritPaneLocked is the pane a new pane takes its folder from: target names
// a pane, or a workspace whose active pane answers, or nothing at all for the
// active workspace. The caller holds s.mu.
func (s *server) inheritPaneLocked(target string) string {
	if target != "" && s.st.Panes[target] != nil {
		return target
	}
	ws := s.st.ActiveWorkspace()
	for _, cand := range s.st.Workspaces {
		if target != "" && cand.ID != target {
			continue
		}
		ws = cand
		break
	}
	if ws == nil || len(ws.Windows) == 0 {
		return ""
	}
	return ws.Windows[ws.Active].Focus
}

// inheritedCwd is where the pane a new pane inherits from stands now, or empty
// when there is nothing to ask. It runs before the caller takes s.mu, because
// asking a pane is a socket round trip.
func (s *server) inheritedCwd(target string) string {
	s.mu.Lock()
	id := s.inheritPaneLocked(target)
	s.mu.Unlock()
	return s.liveCwd(id)
}
