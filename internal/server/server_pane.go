package server

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"dm/internal/layout"
	"dm/internal/session"
	"dm/internal/wire"
)

func (s *server) addPaneState(id string) {
	s.addPaneStateAt(id, "", nil, nil)
}

func (s *server) addPaneStateAt(id, cwd string, argv, pluginEnv []string) {
	if s.st.Panes[id] != nil {
		return
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	ps := &session.PaneState{Cwd: cwd, Argv: argv, PluginEnv: pluginEnv}
	paneDefaults(ps)
	s.st.Panes[id] = ps
}

// paneCommand builds the __pane command for a fresh daemon. A known colour
// rides as --fg or --bg, so the pane answers OSC 10 and OSC 11 with the
// client's terminal instead of the compiled-in default. A half-known pair
// passes only the half it has and leaves the other at its default.
func paneCommand(exe, sess, id string, ps *session.PaneState, tc *termColours, history int) *exec.Cmd {
	args := []string{
		"__pane", "--id", id, "--session", sess,
		"--cwd", ps.Cwd, "--shell", ps.Shell,
		"--cols", strconv.Itoa(ps.Cols), "--rows", strconv.Itoa(ps.Rows),
		"--history", strconv.Itoa(history),
	}
	if len(ps.Argv) > 0 {
		// The pane flag is comma separated, the shape the state file holds.
		// The server validated every element before it stored it, so the join
		// is the exact program the restart must run.
		args = append(args, "--argv", strings.Join(ps.Argv, ","))
	}
	if len(ps.PluginEnv) > 0 {
		// The pairs are a JSON array, so one flag carries every name without
		// a separator the values could contain. The daemon appends them after
		// the allowlist.
		raw, _ := json.Marshal(ps.PluginEnv)
		args = append(args, "--plugin-env", string(raw))
	}
	if tc != nil {
		if tc.fg != "" {
			args = append(args, "--fg", tc.fg)
		}
		if tc.bg != "" {
			args = append(args, "--bg", tc.bg)
		}
	}
	return exec.Command(exe, args...)
}

// seedWindow gives a session that has a workspace and no pane in it one pane to
// attach to, the pane a fresh state starts with. It refuses a session with no
// workspace, or a workspace with no window: ActiveWorkspace and ActiveWindow
// hand back a throwaway in those cases, so a pane minted from it would be
// stored with no window, no socket and no way to reach it. Such a session keeps
// only its shelf, and pop-pane builds it a workspace.
func (s *server) seedWindow() {
	if len(s.st.Workspaces) == 0 {
		return
	}
	ws := s.st.ActiveWorkspace()
	if len(ws.Windows) == 0 {
		return
	}
	if ws.Active < 0 || ws.Active >= len(ws.Windows) {
		ws.Active = 0
	}
	win := ws.Windows[ws.Active]
	if win.Root != nil {
		return
	}
	id := win.NewPaneID()
	win.Root = &layout.Node{Pane: id}
	win.Focus = id
	s.addPaneState(id)
}

// ensurePane dials the pane's socket and adopts it, or spawns a fresh daemon.
// Callers racing on the same missing pane serialise on the pane's mutex, so
// one daemon comes up and one socket is adopted; the loser's dial then finds
// the winner's registration and closes its own extra connection.
func (s *server) ensurePane(id string) error {
	s.mu.Lock()
	if s.paneSpawn == nil {
		s.paneSpawn = map[string]*sync.Mutex{}
	}
	pm := s.paneSpawn[id]
	if pm == nil {
		pm = &sync.Mutex{}
		s.paneSpawn[id] = pm
	}
	s.mu.Unlock()

	pm.Lock()
	defer pm.Unlock()

	sock := s.st.PaneSock(id)
	if c, err := net.DialTimeout("unix", sock, 300*time.Millisecond); err == nil {
		return s.adoptPane(id, c)
	}
	s.mu.Lock()
	ps := s.st.Panes[id]
	if ps == nil {
		s.addPaneState(id)
		ps = s.st.Panes[id]
	}
	if s.adopt[id] {
		ps.Restarted = true
		delete(s.adopt, id)
	}
	tc := s.termColours
	history := s.cfg.HistoryBytes()
	spawn := s.spawn
	s.mu.Unlock()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := paneCommand(exe, s.st.Name, id, ps, tc, history)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	logPath := filepath.Join(s.st.SessionDir(), "panes", id+".log")
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = lf.Close() }()
	cmd.Stdout, cmd.Stderr = lf, lf
	if spawn == nil {
		spawn = func(c *exec.Cmd) error { return c.Start() }
	}
	if err := spawn(cmd); err != nil {
		// A spawn that started a child and then reported an error must not
		// leave it unreaped either. Start's own failure leaves no process, so
		// the wait only runs when one exists.
		if cmd.Process != nil {
			go func() { _ = cmd.Wait() }()
		}
		return err
	}
	// Reap the daemon. Nothing else waits on it, so without this every daemon
	// that exits stays a zombie under the server until the server does: the
	// operator's live session server held 55 of them.
	//
	// This replaces the Process.Release that used to sit here. Release exists
	// to tell the runtime "do not track this child, nobody will wait for it",
	// which is the zombie itself, and on unix it sets Pid to -1: a later
	// reader of cmd.Process.Pid then sends kill(-1, SIGKILL), which signals
	// every process this user owns. That is one line of os/exec.go:
	//   if runtime.GOOS != "windows" { p.Pid = -1 }
	// The goroutine is what internal/pane/run.go already does for the pane's
	// shell. Nothing else depends on Release being called: Setsid above is
	// what detaches the pane from the server's session and process group, and
	// the pane already outlives the server by design.
	//
	// Started after spawn returns, so the wait never runs while ensurePane
	// holds the caller's pane mutex: Wait blocks for the daemon's whole life.
	go func() { _ = cmd.Wait() }()

	for i := 0; i < 100; i++ {
		c, err := net.DialTimeout("unix", sock, 100*time.Millisecond)
		if err == nil {
			return s.adoptPane(id, c)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("pane %s did not come up", id)
}

// adoptPane registers a live dial to the pane's daemon and hands it the
// session's colours and cwd. It never displaces a registered conn: a racing
// caller's fresh dial closes instead, so the one daemon keeps the one socket.
func (s *server) adoptPane(id string, c net.Conn) error {
	s.mu.Lock()
	if s.panes[id] != nil {
		s.mu.Unlock()
		_ = c.Close()
		return nil
	}
	pc := &paneConn{id: id, c: c, st: wire.Status{State: "unknown"}, sendTimeout: paneSendTimeout, installedAt: time.Now()}
	s.panes[id] = pc
	delete(s.paneWatch, id)
	// A new daemon for this id is a new record stream: the conn the lane held
	// points at the daemon that is gone, so it goes and the lane opens one for
	// this daemon if a client still wants records.
	staleRec := s.forgetRecordLocked(id)
	if len(s.recClients) > 0 {
		s.ensureRecordLocked(id)
	}
	// A daemon just installed for this id is a new stream: its forward count
	// starts over, so every picture fetched from the old one is invalid and a
	// fetch still in flight must be dropped. The generation says so.
	if s.paneGen == nil {
		s.paneGen = map[string]uint64{}
	}
	s.paneGen[id]++
	// Every viewer's counts are cleared and its picture re-fetched, so a quiet
	// new pane is still drawn: a byte may never come to trigger the retry.
	s.resetPaneSeqLocked(id)
	tc := s.termColours
	s.mu.Unlock()
	if staleRec != nil {
		_ = staleRec.Close()
	}
	// A daemon that outlived a server keeps the colours it was born with,
	// so hand it the pair a client reported since.
	if tc != nil {
		if err := pc.send(wire.Msg{Action: "term-colours", FG: tc.fg, BG: tc.bg}); err != nil {
			log.Printf("pane %s: term-colours: %v", id, err)
		}
	}
	// A pane that outlived a server, or one born while values were live,
	// starts with an empty redaction list. Hand it the live set now, so its
	// first published chunk is already scrubbed. The push runs after the
	// registration and under the same ordering lock as every other push, so
	// it can never regress the pane to a stale set.
	s.adoptSecretScrub(id)
	// A daemon that outlived a server has gone wherever its shell went, so
	// ask it where that is instead of trusting the state file.
	s.setPaneCwd(id, s.liveCwd(id))
	// A stamped session arms the daemon it adopts, the same way the attach
	// that asked arms the panes it already holds. Without this a pane split
	// into a measured session would arrive unstamped and its frames would read
	// as an unmeasured stage.
	if s.stampWanted() {
		s.armStampSub(id)
	}
	return nil
}

// stampWanted reports whether any client of this session asked for the stage
// stamp, so an adopt in an unmeasured session pays no request.
func (s *server) stampWanted() bool {
	s.mu.Lock()
	clients := make([]*client, 0, len(s.clients))
	for cl := range s.clients {
		clients = append(clients, cl)
	}
	s.mu.Unlock()
	for _, cl := range clients {
		if cl.stamped() {
			return true
		}
	}
	return false
}
