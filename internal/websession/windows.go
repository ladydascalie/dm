package websession

import (
	"dm/internal/layout"
	"dm/internal/wire"
	"errors"
	"fmt"
	"strconv"
)

// newWindow adds a window to the workspace holding target, or to the active
// one, and makes it active. The client sends a focused pane from a key and a
// workspace id from the rail's workspace menu, as the server accepts both.
func (s *Session) newWindow(m wire.Msg) answer {
	ws := s.activeWorkspace()
	if m.Target != "" {
		if tws, _, ok := s.locatePane(m.Target); ok {
			ws = tws
		} else if tws, _ := s.findWorkspace(m.Target); tws != nil {
			ws = tws
		} else {
			return answer{err: fmt.Errorf("no workspace or pane %q", m.Target)}
		}
	}
	if ws == nil {
		return answer{err: errors.New("no active workspace")}
	}
	w := s.addWindow(ws, "")
	s.active = s.indexOfWorkspace(ws)
	ws.Active = s.indexOfWindow(ws, w)
	s.zoom = ""
	return answer{changed: true, res: map[string]any{"window": w.ID, "pane": w.Focus}}
}

// newWorkspace adds a workspace with one window and one pane, and makes it
// active.
func (s *Session) newWorkspace(m wire.Msg) answer {
	n := s.nextWorkspace
	s.nextWorkspace++
	ws := &workspace{ID: "s" + strconv.Itoa(n), Name: "ws" + strconv.Itoa(n), Unfolded: true}
	w := s.addWindow(ws, "")
	ws.Active = 0
	s.workspaces = append(s.workspaces, ws)
	s.active = len(s.workspaces) - 1
	s.zoom = ""
	return answer{changed: true, res: map[string]any{
		"workspace": ws.ID, "window": w.ID, "pane": w.Focus,
	}}
}

// addWindow appends a window with one pane. The window and pane ids move
// forward from the session counters, as on a machine.
func (s *Session) addWindow(ws *workspace, name string) *window {
	wid := "w" + strconv.Itoa(s.nextWindow)
	s.nextWindow++
	if name == "" {
		name = wid
	}
	w := &window{
		ID: wid, Name: name,
		Root: &layout.Node{Pane: wid + "p1"}, Focus: wid + "p1",
		NextPane: 1, Unfolded: true,
	}
	ws.Windows = append(ws.Windows, w)
	return w
}

// selectWindow makes window index active in the active workspace. The index is
// zero-based, as the window-N keys and the tab bar send it.
func (s *Session) selectWindow(m wire.Msg) answer {
	ws := s.activeWorkspace()
	if ws == nil {
		return answer{err: errors.New("no active workspace")}
	}
	i := m.Index
	if i < 0 {
		i = 0
	}
	if i >= len(ws.Windows) {
		return answer{err: fmt.Errorf("window %d does not exist", m.Index)}
	}
	ws.Active = i
	s.zoom = ""
	return answer{changed: true}
}

// cycleWindow walks the active workspace's windows, wrapping at both ends.
func (s *Session) cycleWindow(m wire.Msg) answer {
	ws := s.activeWorkspace()
	if ws == nil || len(ws.Windows) == 0 {
		return answer{err: errors.New("no windows")}
	}
	ws.Active = cycle(ws.Active, len(ws.Windows), m.Action == "prev-window")
	s.zoom = ""
	return answer{changed: true}
}

// cycleWorkspace walks the session's workspaces, wrapping at both ends.
func (s *Session) cycleWorkspace(m wire.Msg) answer {
	n := len(s.workspaces)
	if n == 0 {
		return answer{err: errors.New("no workspaces")}
	}
	s.active = cycle(s.active, n, m.Action == "prev-workspace")
	s.zoom = ""
	return answer{changed: true}
}

// cycle is the next index after cur over n items, backwards when prev, wrapping
// at both ends. The caller has already refused an empty list.
func cycle(cur, n int, prev bool) int {
	if prev {
		return (cur - 1 + n) % n
	}
	return (cur + 1) % n
}

// closeWindow removes a window and its panes. A window that is its workspace's
// only one takes the workspace with it. The last window of the last workspace
// is refused, so a close never empties the session a tour is teaching.
func (s *Session) closeWindow(m wire.Msg) answer {
	id := m.Target
	if id == "" {
		w := s.activeWindow()
		if w == nil {
			return answer{err: errNoWindow}
		}
		id = w.ID
	}
	ws, w, ok := s.locateWindow(id)
	if !ok {
		return answer{err: fmt.Errorf("no window %q", id)}
	}
	if len(ws.Windows) == 1 {
		if len(s.workspaces) == 1 {
			return answer{err: errors.New("cannot close the last window")}
		}
		s.removeWorkspace(s.indexOfWorkspace(ws))
		return answer{changed: true}
	}
	idx := s.indexOfWindow(ws, w)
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
	s.zoom = ""
	return answer{changed: true}
}

// closeWorkspace removes a workspace. The last workspace is refused, so a close
// never leaves the session with nothing to show.
func (s *Session) closeWorkspace(m wire.Msg) answer {
	id := m.Target
	if id == "" {
		ws := s.activeWorkspace()
		if ws == nil {
			return answer{err: errors.New("no active workspace")}
		}
		id = ws.ID
	}
	ws, idx := s.findWorkspace(id)
	if ws == nil {
		return answer{err: fmt.Errorf("no workspace %q", id)}
	}
	if len(s.workspaces) == 1 {
		return answer{err: errors.New("cannot close the last workspace")}
	}
	s.removeWorkspace(idx)
	return answer{changed: true}
}

// presetOrder is the cycle a "next" layout request walks, in the order the
// server walks it.
var presetOrder = []string{"even-horizontal", "even-vertical", "main-horizontal", "main-vertical", "tiled"}

// removeWorkspace drops workspace index idx and keeps the active index on a
// real workspace.
func (s *Session) removeWorkspace(idx int) {
	s.workspaces = append(s.workspaces[:idx], s.workspaces[idx+1:]...)
	switch {
	case idx < s.active:
		s.active--
	case idx == s.active:
		if s.active >= len(s.workspaces) {
			s.active = len(s.workspaces) - 1
		}
	}
	if s.active < 0 {
		s.active = 0
	}
	s.zoom = ""
}

// activate makes ws and w the active pair.
func (s *Session) activate(ws *workspace, w *window) {
	if ws == nil || w == nil {
		return
	}
	s.active = s.indexOfWorkspace(ws)
	ws.Active = s.indexOfWindow(ws, w)
}

// activeWorkspace is the workspace in front.
func (s *Session) activeWorkspace() *workspace {
	if len(s.workspaces) == 0 {
		return nil
	}
	if s.active < 0 || s.active >= len(s.workspaces) {
		s.active = 0
	}
	return s.workspaces[s.active]
}

// activeWindow is the window in front.
func (s *Session) activeWindow() *window {
	ws := s.activeWorkspace()
	if ws == nil || len(ws.Windows) == 0 {
		return nil
	}
	if ws.Active < 0 || ws.Active >= len(ws.Windows) {
		ws.Active = 0
	}
	return ws.Windows[ws.Active]
}

// findWorkspace finds a workspace by id.
func (s *Session) findWorkspace(id string) (*workspace, int) {
	for i, ws := range s.workspaces {
		if ws.ID == id {
			return ws, i
		}
	}
	return nil, -1
}

// locateWindow finds a window by id anywhere in the session.
func (s *Session) locateWindow(id string) (*workspace, *window, bool) {
	for _, ws := range s.workspaces {
		for _, w := range ws.Windows {
			if w.ID == id {
				return ws, w, true
			}
		}
	}
	return nil, nil, false
}

// locatePane finds the workspace and window holding a pane anywhere in the
// session.
func (s *Session) locatePane(id string) (*workspace, *window, bool) {
	for _, ws := range s.workspaces {
		for _, w := range ws.Windows {
			if layout.FindLeaf(w.Root, id) {
				return ws, w, true
			}
		}
	}
	return nil, nil, false
}

// indexOfWorkspace is ws's index, or -1.
func (s *Session) indexOfWorkspace(ws *workspace) int {
	for i, cand := range s.workspaces {
		if cand == ws {
			return i
		}
	}
	return -1
}

// indexOfWindow is w's index in ws, or -1.
func (s *Session) indexOfWindow(ws *workspace, w *window) int {
	for i, cand := range ws.Windows {
		if cand == w {
			return i
		}
	}
	return -1
}
