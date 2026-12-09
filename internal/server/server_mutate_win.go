package server

import (
	"fmt"
	"os"
	"strconv"

	"dm/internal/box"
	"dm/internal/layout"
	"dm/internal/paths"
	"dm/internal/session"
)

type paneListInfo struct {
	ID            string `json:"id"`
	Name          string `json:"name,omitempty"`
	App           string `json:"app,omitempty"`
	Status        string `json:"status,omitempty"`
	Message       string `json:"message,omitempty"`
	Workspace     string `json:"workspace"`
	WorkspaceName string `json:"workspaceName"`
	Window        string `json:"window"`
}

// paneList reports every pane in the session, including inactive workspaces
// and windows. Agents must see the whole fleet, not just the visible window.
func (s *server) paneList() []paneListInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []paneListInfo
	for _, ws := range s.st.Workspaces {
		for _, w := range ws.Windows {
			for _, id := range layout.AllPanes(w.Root) {
				info := paneListInfo{ID: id, Workspace: ws.ID, WorkspaceName: ws.Name, Window: w.ID}
				if ps := s.st.Panes[id]; ps != nil {
					info.Name = ps.Name
					info.App = ps.App
				}
				if pc := s.panes[id]; pc != nil {
					st := pc.status()
					info.Status = st.State
					info.Message = st.Message
				}
				out = append(out, info)
			}
		}
	}
	return out
}

type winInfo struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Active bool   `json:"active"`
}

type wsInfo struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Project string    `json:"project,omitempty"`
	Active  bool      `json:"active"`
	Windows []winInfo `json:"windows"`
}

func (s *server) workspaceList() []wsInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]wsInfo, 0, len(s.st.Workspaces))
	for i, ws := range s.st.Workspaces {
		info := wsInfo{ID: ws.ID, Name: ws.Name, Project: ws.Project, Active: i == s.st.Active}
		for j, w := range ws.Windows {
			info.Windows = append(info.Windows, winInfo{
				ID: w.ID, Name: w.Name,
				Active: i == s.st.Active && j == ws.Active,
			})
		}
		out = append(out, info)
	}
	return out
}

// panePlace is the locked copy of where a pane sits in the session: the
// workspace and window ids and names, and the pane's saved name and cwd. It
// is a value, not a pointer into the state, so a caller can build a reply
// from it after the lock is gone without racing a later mutation. Saved is
// false when the pane has no PaneState yet, and the reply then omits the
// name and cwd as it always has.
type panePlace struct {
	WorkspaceID   string
	WorkspaceName string
	WindowID      string
	WindowName    string
	Name          string
	Cwd           string
	Saved         bool
}

// findPane locates a pane anywhere in the session and copies what a caller
// needs under one lock section. Panes outside the active window are still
// addressable, which is what a background layout needs.
func (s *server) findPane(id string) (panePlace, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ws := range s.st.Workspaces {
		for _, w := range ws.Windows {
			if !layout.FindLeaf(w.Root, id) {
				continue
			}
			p := panePlace{
				WorkspaceID:   ws.ID,
				WorkspaceName: ws.Name,
				WindowID:      w.ID,
				WindowName:    w.Name,
			}
			if ps := s.st.Panes[id]; ps != nil {
				p.Name, p.Cwd, p.Saved = ps.Name, ps.Cwd, true
			}
			return p, true
		}
	}
	return panePlace{}, false
}

func (s *server) focusWindow(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, ws := range s.st.Workspaces {
		for j, w := range ws.Windows {
			if w.ID != id {
				continue
			}
			s.st.Active = i
			ws.Active = j
			if !layout.FindLeaf(w.Root, w.Focus) {
				if ids := layout.AllPanes(w.Root); len(ids) > 0 {
					w.Focus = ids[0]
				}
			}
			return nil
		}
	}
	return fmt.Errorf("no window %q", id)
}

func (s *server) focusWorkspace(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, ws := range s.st.Workspaces {
		if ws.ID == id {
			s.st.Active = i
			return nil
		}
	}
	return fmt.Errorf("no workspace %q", id)
}

// maxName caps every client-supplied pane, window, workspace and project
// name. A name reaches state.json and every snapshot, so one request cannot
// plant a giant or binary string there.
const maxName = 128

// checkName applies the box text rule to a name: the byte cap, valid UTF-8
// and no control characters.
func checkName(name string) error { return box.CheckText("name", name, maxName) }

// checkGroup applies the same label rule to a shelf group name, so a control
// character cannot reach the rail row that paints it.
func checkGroup(group string) error { return box.CheckText("group", group, maxName) }

// renameWorkspace sets the workspace name and nothing else: the id, the active
// index, the windows and the panes stay. A background workspace is fair game.
func (s *server) renameWorkspace(id, name string) error {
	if name == "" {
		return fmt.Errorf("name required")
	}
	if err := checkName(name); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ws := range s.st.Workspaces {
		if ws.ID == id {
			ws.Name = name
			return nil
		}
	}
	return fmt.Errorf("no workspace %q", id)
}

// setProject tags the workspace with a project name and moves it to the end of
// that project's block. An empty name clears the project. The id, the windows
// and the panes stay; the active workspace stays the same workspace.
func (s *server) setProject(id, project string) error {
	if project != "" {
		if err := checkName(project); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	for i, ws := range s.st.Workspaces {
		if ws.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("no workspace %q", id)
	}
	activeID := ""
	if aws := s.st.ActiveWorkspace(); aws != nil {
		activeID = aws.ID
	}
	ws := s.st.Workspaces[idx]
	ws.Project = project
	s.st.Workspaces = append(s.st.Workspaces[:idx], s.st.Workspaces[idx+1:]...)
	s.insertWorkspaceLocked(ws)
	for i, w := range s.st.Workspaces {
		if w.ID == activeID {
			s.st.Active = i
			break
		}
	}
	// The tag may name a project the server never met, or orphan the one it
	// leaves, so the slot map follows before the caller saves.
	s.refreshProjectAccentsLocked()
	return nil
}

// insertWorkspaceLocked puts ws at the end of its project's block and regroups
// the slice. An untagged workspace goes to the end of the slice, which is where
// GroupWorkspaces keeps it. The caller holds s.mu.
func (s *server) insertWorkspaceLocked(ws *session.Workspace) {
	at := len(s.st.Workspaces)
	if ws.Project != "" {
		for i, w := range s.st.Workspaces {
			if w.Project == ws.Project {
				at = i + 1
			}
		}
	}
	s.st.Workspaces = append(s.st.Workspaces, nil)
	copy(s.st.Workspaces[at+1:], s.st.Workspaces[at:])
	s.st.Workspaces[at] = ws
	s.st.GroupWorkspaces()
}

// renameWindow sets the named window's name and nothing else: the id, the
// active window, the focus and the panes stay. A background window is fair
// game.
func (s *server) renameWindow(id, name string) error {
	if name == "" {
		return fmt.Errorf("name required")
	}
	if err := checkName(name); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ws := range s.st.Workspaces {
		for _, w := range ws.Windows {
			if w.ID == id {
				w.Name = name
				w.Named = true
				return nil
			}
		}
	}
	return fmt.Errorf("no window %q", id)
}

// moveWindow swaps the named window with its neighbour in its workspace's
// Windows slice, which is the order the rail, the tab bar and the window
// cycle read. dir is up or down; a request at the block's edge is a no-op,
// and everything but the order stays: ids, focus and panes.
func (s *server) moveWindow(id, dir string) error {
	if dir != "up" && dir != "down" {
		return fmt.Errorf("dir must be up or down")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ws := range s.st.Workspaces {
		for i, w := range ws.Windows {
			if w.ID != id {
				continue
			}
			if (dir == "up" && i == 0) || (dir == "down" && i == len(ws.Windows)-1) {
				return nil
			}
			j := i + 1
			if dir == "up" {
				j = i - 1
			}
			// Active indexes the slice, so it follows the window it named
			// through the swap; a reorder never changes the active window.
			switch ws.Active {
			case i:
				ws.Active = j
			case j:
				ws.Active = i
			}
			ws.Windows[i], ws.Windows[j] = ws.Windows[j], ws.Windows[i]
			return nil
		}
	}
	return fmt.Errorf("no window %q", id)
}

// moveWorkspace swaps the named workspace with its neighbour in the
// Workspaces slice, which is the order the rail and the workspace cycle
// read. dir is up or down. Two workspaces only swap when they share a
// project, so a move never interleaves two groups; GroupWorkspaces would
// pull an interleaved group apart on the next load, so the edge refuses the
// same silence a block edge does. Active indexes the slice and follows the
// workspace it named.
func (s *server) moveWorkspace(id, dir string) error {
	if dir != "up" && dir != "down" {
		return fmt.Errorf("dir must be up or down")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, ws := range s.st.Workspaces {
		if ws.ID != id {
			continue
		}
		if (dir == "up" && i == 0) || (dir == "down" && i == len(s.st.Workspaces)-1) {
			return nil
		}
		j := i + 1
		if dir == "up" {
			j = i - 1
		}
		if s.st.Workspaces[j].Project != ws.Project {
			return nil
		}
		s.st.Workspaces[i], s.st.Workspaces[j] = s.st.Workspaces[j], s.st.Workspaces[i]
		switch s.st.Active {
		case i:
			s.st.Active = j
		case j:
			s.st.Active = i
		}
		return nil
	}
	return fmt.Errorf("no workspace %q", id)
}

// windowCwdLocked is the starting directory of a workspace's active pane, or
// the server's own directory when the workspace has none. The caller holds
// s.mu.
func (s *server) windowCwdLocked(ws *session.Workspace) string {
	if ws != nil && len(ws.Windows) > 0 {
		if ps := s.st.Panes[ws.Windows[ws.Active].Focus]; ps != nil {
			return ps.Cwd
		}
	}
	cwd, _ := os.Getwd()
	return cwd
}

func (s *server) newWindow(wsID, label, cwd string, noFocus bool, argv, pluginEnv []string) (string, string, error) {
	// The new pane opens where its source pane stands now, so the window's
	// folder name and its shell agree. Ask before taking the lock.
	if cwd == "" {
		cwd = s.inheritedCwd(wsID)
	}
	if err := validateArgv(argv); err != nil {
		return "", "", err
	}
	if label != "" {
		if err := checkName(label); err != nil {
			return "", "", err
		}
	}
	s.mu.Lock()
	ws, src, err := s.windowTargetLocked(wsID)
	if err != nil {
		s.mu.Unlock()
		return "", "", err
	}
	// The new pane opens where the source pane is, or where the active pane of
	// the target workspace is, so the window's folder name and its shell agree.
	if cwd == "" {
		cwd = s.windowCwdForLocked(ws, src)
	}
	wid, id := s.appendWindowLocked(ws, label, cwd, argv, pluginEnv)
	if !noFocus {
		for i, cand := range s.st.Workspaces {
			if cand == ws {
				s.st.Active = i
			}
		}
		ws.Active = len(ws.Windows) - 1
	}
	s.mu.Unlock()
	if err := s.ensurePane(id); err != nil {
		return wid, id, err
	}
	s.watchPane(id)
	return wid, id, nil
}

// windowTargetLocked resolves the workspace a new window joins. A wsID names
// a workspace, or a pane inside one; an empty wsID means the active
// workspace. A session with no workspaces gets a real one, because
// ActiveWorkspace hands back a throwaway.
func (s *server) windowTargetLocked(wsID string) (*session.Workspace, string, error) {
	ws := s.st.ActiveWorkspace()
	src := ""
	if wsID != "" {
		ws = nil
		for _, cand := range s.st.Workspaces {
			if cand.ID == wsID {
				ws = cand
				break
			}
			for _, w := range cand.Windows {
				if layout.FindLeaf(w.Root, wsID) {
					ws, src = cand, wsID
					break
				}
			}
			if ws != nil {
				break
			}
		}
		if ws == nil {
			return nil, "", fmt.Errorf("no workspace or pane %q", wsID)
		}
	} else if len(s.st.Workspaces) == 0 {
		// ActiveWorkspace hands back a throwaway when the session has none, so
		// a window appended to it would answer with an id that no state holds:
		// the PTY would run with no window and the shell would stay unreachable.
		// A session can reach zero workspaces with a live shelf, so build the
		// real one here. It is built after the target resolved, so a refused
		// call leaves no empty workspace behind.
		ws = &session.Workspace{ID: s.st.NewWorkspaceID(), Name: s.st.Name, Unfolded: true}
		s.st.Workspaces = append(s.st.Workspaces, ws)
		s.st.Active = 0
	}
	return ws, src, nil
}

// windowCwdForLocked is the folder a new window opens in: the source pane's
// cwd when the target named a pane, else the target workspace's active pane.
func (s *server) windowCwdForLocked(ws *session.Workspace, src string) string {
	if ps := s.st.Panes[src]; src != "" && ps != nil && ps.Cwd != "" {
		return ps.Cwd
	}
	return s.windowCwdLocked(ws)
}

// appendWindowLocked builds the window and its first pane and appends it to
// ws. It returns the window and pane ids.
func (s *server) appendWindowLocked(ws *session.Workspace, label, cwd string, argv, pluginEnv []string) (string, string) {
	wid := s.st.NewWindowID()
	w := &session.Window{ID: wid, Name: label}
	w.Unfolded = s.cfg.DefaultFold()
	id := w.NewPaneID()
	w.Root = &layout.Node{Pane: id}
	w.Focus = id
	if label == "" {
		label = paths.FolderName(cwd)
		if label == "" {
			label = strconv.Itoa(len(ws.Windows) + 1)
		}
		w.Name = label
	}
	ws.Windows = append(ws.Windows, w)
	s.addPaneStateAt(id, cwd, argv, pluginEnv)
	return wid, id
}

func (s *server) cycleWindow(step int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ws := s.st.ActiveWorkspace()
	n := len(ws.Windows)
	if n == 0 {
		return fmt.Errorf("no windows")
	}
	ws.Active = (ws.Active + step + n) % n
	return nil
}

func (s *server) selectWindow(i int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ws := s.st.ActiveWorkspace()
	if i < 0 {
		i = 0
	}
	if i >= len(ws.Windows) {
		return fmt.Errorf("window %d does not exist", i)
	}
	ws.Active = i
	return nil
}

func (s *server) newWorkspace(name, tabLabel, cwd, project string, noFocus bool, argv []string) (string, string, string, error) {
	// Ask the pane before taking the lock: the folder is where the user is now,
	// and asking is a socket round trip.
	if cwd == "" {
		cwd = s.inheritedCwd("")
	}
	if err := validateArgv(argv); err != nil {
		return "", "", "", err
	}
	if name != "" {
		if err := checkName(name); err != nil {
			return "", "", "", err
		}
	}
	if tabLabel != "" {
		if err := checkName(tabLabel); err != nil {
			return "", "", "", err
		}
	}
	if project != "" {
		if err := checkName(project); err != nil {
			return "", "", "", err
		}
	}
	s.mu.Lock()
	activeID := ""
	if aws := s.st.ActiveWorkspace(); aws != nil {
		activeID = aws.ID
		if project == "" {
			project = aws.Project
		}
	}
	if name == "" {
		name = "ws" + strconv.Itoa(len(s.st.Workspaces)+1)
	}
	if cwd == "" {
		cwd = s.windowCwdLocked(s.st.ActiveWorkspace())
	}
	if tabLabel == "" {
		tabLabel = paths.FolderName(cwd)
		if tabLabel == "" {
			tabLabel = "1"
		}
	}
	wsid := s.st.NewWorkspaceID()
	wid := s.st.NewWindowID()
	win := &session.Window{ID: wid, Name: tabLabel}
	id := win.NewPaneID()
	win.Root = &layout.Node{Pane: id}
	win.Focus = id
	ws := &session.Workspace{ID: wsid, Name: name, Project: project, Unfolded: true, Windows: []*session.Window{win}}
	s.insertWorkspaceLocked(ws)
	// The insert can land before the active workspace, so follow the active
	// workspace by id. A focused new workspace becomes the active one.
	if noFocus {
		for i, w := range s.st.Workspaces {
			if w.ID == activeID {
				s.st.Active = i
				break
			}
		}
	} else {
		for i, w := range s.st.Workspaces {
			if w.ID == wsid {
				s.st.Active = i
				break
			}
		}
	}
	s.addPaneStateAt(id, cwd, argv, nil)
	// The new workspace may be the first sighting of a project, so it gets
	// its slot before the caller saves.
	s.refreshProjectAccentsLocked()
	s.mu.Unlock()
	if err := s.ensurePane(id); err != nil {
		return wsid, wid, id, err
	}
	s.watchPane(id)
	return wsid, wid, id, nil
}

func (s *server) cycleWorkspace(step int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.st.Workspaces)
	if n == 0 {
		return fmt.Errorf("no workspaces")
	}
	s.st.Active = (s.st.Active + step + n) % n
	return nil
}
