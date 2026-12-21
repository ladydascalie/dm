package server

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"dm/internal/pidsig"
	"dm/internal/session"
	"dm/internal/testutil"
	"dm/internal/wire"
)

// TestNamesBoundedAndFiltered proves one request cannot plant a giant or
// control-character name in the state: pane, window, workspace and project
// names all reject them.
func TestNamesBoundedAndFiltered(t *testing.T) {
	s, cl, conn, a, _ := rpcServer(t, "namebounds")
	s.mu.Lock()
	wsID := s.st.ActiveWorkspace().ID
	winID := s.st.ActiveWindow().ID
	s.mu.Unlock()

	huge := make([]byte, 200)
	for i := range huge {
		huge[i] = 'x'
	}
	for _, name := range []string{string(huge), "bad\x01name"} {
		if m := rpcCall(t, s, cl, conn,
			wire.Msg{Type: "req", Action: "set-pane-name", Target: a, Name: name, ID: 1}); m.OK {
			t.Fatalf("set-pane-name %q accepted", name)
		}
		if err := s.renameWindow(winID, name); err == nil {
			t.Fatalf("renameWindow accepted %q", name)
		}
		if err := s.renameWorkspace(wsID, name); err == nil {
			t.Fatalf("renameWorkspace accepted %q", name)
		}
		if err := s.setProject(wsID, name); err == nil {
			t.Fatalf("setProject accepted %q", name)
		}
		if _, _, err := s.newWindow(wsID, name, "", false, nil, nil); err == nil {
			t.Fatalf("newWindow label accepted %q", name)
		}
		if _, _, _, err := s.newWorkspace(name, name, "", "", false, nil); err == nil {
			t.Fatalf("newWorkspace accepted %q", name)
		}
	}
	// A good name still lands.
	if m := rpcCall(t, s, cl, conn,
		wire.Msg{Type: "req", Action: "set-pane-name", Target: a, Name: "builder", ID: 2}); !m.OK {
		t.Fatalf("set-pane-name builder: %s", m.Error)
	}
}

// TestFloatSizeClampsToUint16 proves a size past the pty's uint16 clamps
// instead of wrapping through zero.
func TestFloatSizeClampsToUint16(t *testing.T) {
	dir := t.TempDir()
	s, pane := floatServer(t, "floatclamp", dir, "sleep 5")
	cl, _ := floatClient(t, s)

	s.handleReq(cl, wire.Msg{
		Type: "req", Action: "float-open", ID: 1, Target: pane, Float: "f1",
		Cols: 65536, Rows: 70000,
	})
	f := s.floatFor("f1")
	if f == nil {
		t.Fatal("float f1 did not start")
	}
	t.Cleanup(func() { s.closeFloat("f1") })
	f.mu.Lock()
	cols, rows := f.cols, f.rows
	f.mu.Unlock()
	if cols != 65535 || rows != 65535 {
		t.Fatalf("float size = %dx%d, want 65535x65535 after the clamp", cols, rows)
	}

	s.resizeFloat("f1", 131072, 131073)
	f.mu.Lock()
	cols, rows = f.cols, f.rows
	f.mu.Unlock()
	if cols != 65535 || rows != 65535 {
		t.Fatalf("resized float = %dx%d, want 65535x65535 after the clamp", cols, rows)
	}
}

// TestConcurrentEnsurePaneSpawnsOnce proves callers racing ensurePane on one
// missing pane spawn one daemon and register one socket, not one each.
func TestConcurrentEnsurePaneSpawnsOnce(t *testing.T) {
	st := session.NewStateAt(t.TempDir(), "racepane")
	id := testutil.RootPane(st)
	s := railServer(st)

	sock := st.PaneSock(id)
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	var spawns atomic.Int32
	// The pid is captured at Start time, never read from the Process
	// afterwards: os.Process.Release sets Pid to -1, and a kill of -(-1) is
	// kill(1) while a kill of -1 is every process this user owns. That is the
	// bug that took the operator's session at 20:29:55.
	var sleeperPID atomic.Int64
	s.spawn = func(c *exec.Cmd) error {
		spawns.Add(1)
		// Stand in for the daemon: bind the socket it would listen on.
		ln, err := net.Listen("unix", sock)
		if err != nil {
			return err
		}
		go serveFakePane(ln)
		// ensurePane waits on the started process, so give it a real one that
		// harms nothing and dies with the test.
		c.Path = "/bin/sleep"
		c.Args = []string{"sleep", "30"}
		if err := c.Start(); err != nil {
			return err
		}
		sleeperPID.Store(int64(c.Process.Pid))
		return nil
	}
	t.Cleanup(func() {
		if pid := int(sleeperPID.Load()); pid > 0 {
			// Setsid above makes the sleeper a group leader, so its group is
			// its own pid. The group takes any child it left behind.
			// The server's own wait goroutine reaps it, so the test does not
			// wait here.
			_ = pidsig.SignalGroup(pid, syscall.SIGKILL)
		}
	})

	const n = 8
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = s.ensurePane(id)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("ensurePane %d: %v", i, err)
		}
	}
	if got := spawns.Load(); got != 1 {
		t.Fatalf("spawned %d daemons, want 1", got)
	}
	s.mu.Lock()
	registered := s.panes[id] != nil
	s.mu.Unlock()
	if !registered {
		t.Fatal("no pane conn registered")
	}
}

// serveFakePane answers the cwd probes an adopt sends and holds the conn.
func serveFakePane(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer func() { _ = c.Close() }()
			for {
				m, err := wire.ReadMsg(c)
				if err != nil {
					return
				}
				if m.Type == "req" {
					_ = wire.WriteMsg(c, wire.Msg{Type: "resp", ID: m.ID, OK: true, Cwd: "/tmp"})
				}
			}
		}()
	}
}

// TestClosePaneRemovesPidFile proves the close path does not leave the pane's
// pid file in the session dir: the daemon's own cleanup removes only the
// socket, so the exit handler must remove both even on the path where the
// layout already forgot the pane.
func TestClosePaneRemovesPidFile(t *testing.T) {
	s := boxServer(t)
	a, gone := twoPaneSession(t, s)
	_ = a
	// A live-looking pane conn whose reads are drained, so closePane's kill
	// write does not block on the pipe.
	pa, pb := net.Pipe()
	t.Cleanup(func() { _ = pa.Close(); _ = pb.Close() })
	drainDone := make(chan struct{})
	go func() {
		defer close(drainDone)
		for {
			_ = pa.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
			if _, err := wire.ReadMsg(pa); err != nil {
				return
			}
		}
	}()
	s.panes[gone] = &paneConn{id: gone, c: pb, st: wire.Status{State: "working"}}

	sock := s.st.PaneSock(gone)
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{sock, sock + ".pid"} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// close-pane forgets the pane in the layout and the maps, then kills the
	// daemon. The daemon's exit reaches paneExited with the pane already gone.
	if err := s.closePane(gone); err != nil {
		t.Fatalf("closePane: %v", err)
	}
	s.paneExited(gone)
	waitPaneFilesGone(t, "the close", []string{sock + ".pid"})
}

// paneFileSet plants the three files a pane owns in the session dir and returns
// their paths, so a test can assert every one of them is gone after a close.
// The precedent is the pid file test above: real files under the temp state
// root, because the leak is a filesystem fact and not a map entry.
func paneFileSet(t *testing.T, s *server, id string) []string {
	t.Helper()
	sock := s.st.PaneSock(id)
	dir := filepath.Dir(sock)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(s.st.SessionDir(), "panes", id+".log")
	paths := []string{sock, sock + ".pid", logPath}
	for _, p := range paths {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return paths
}

// paneFilesGone asserts every path is absent.
func paneFilesGone(t *testing.T, why string, paths []string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: %s still exists (%v)", why, p, err)
		}
	}
}

// drainPaneConn registers a pane conn whose reads are drained, so a kill write
// does not block on the pipe.
func drainPaneConn(t *testing.T, s *server, id string) {
	t.Helper()
	pa, pb := net.Pipe()
	t.Cleanup(func() { _ = pa.Close(); _ = pb.Close() })
	go func() {
		for {
			_ = pa.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
			if _, err := wire.ReadMsg(pa); err != nil {
				return
			}
		}
	}()
	s.mu.Lock()
	s.panes[id] = &paneConn{id: id, c: pb, st: wire.Status{State: "working"}}
	s.mu.Unlock()
}

// waitPaneFilesGone polls until every path is gone, because the exit a close
// drives arrives on its own goroutine.
func waitPaneFilesGone(t *testing.T, why string, paths []string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		gone := true
		for _, p := range paths {
			if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
				gone = false
			}
		}
		if gone {
			return
		}
		if time.Now().After(deadline) {
			paneFilesGone(t, why, paths)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestClosePaneRemovesLog proves a close leaves no file of the pane behind: the
// socket, the daemon's pid file and the log all go. The log is the file the
// daemon never removes itself, so a close that skips it leaks one per pane.
func TestClosePaneRemovesLog(t *testing.T) {
	s := boxServer(t)
	gone, keep := twoPaneSession(t, s)
	drainPaneConn(t, s, gone)
	paths := paneFileSet(t, s, gone)

	if err := s.closePane(gone); err != nil {
		t.Fatalf("closePane: %v", err)
	}
	// closePane forgets the pane, then the daemon's exit retires its files. The
	// exit is driven here directly, the way the watcher drives it.
	s.paneExited(gone)
	paneFilesGone(t, "the close", paths)

	// The pane that stayed keeps its own files.
	kept := paneFileSet(t, s, keep)
	if _, err := os.Stat(kept[2]); err != nil {
		t.Fatalf("the close removed the log of the pane that stayed: %v", err)
	}
}

// TestCloseShelvedPaneRemovesLog proves the shelved close leaves no file either.
// A shelved pane is in no tree, so the exit's `found` is false and the early
// branch is the one that has to remove them.
func TestCloseShelvedPaneRemovesLog(t *testing.T) {
	s, a, shelf := shelfExitSession(t, "shelfcloselog")
	_ = a
	gone := shelf[0]
	drainPaneConn(t, s, gone)
	paths := paneFileSet(t, s, gone)

	if err := s.closePane(gone); err != nil {
		t.Fatalf("closePane %s: %v", gone, err)
	}
	s.paneExited(gone)
	paneFilesGone(t, "the shelved close", paths)

	s.mu.Lock()
	stillShelf := s.st.Shelved(gone)
	s.mu.Unlock()
	if stillShelf {
		t.Fatalf("%s is still on the shelf after its close", gone)
	}
}

// TestCloseLastPaneRemovesLog proves the session-ending close leaves no file
// either. That path returns through endSession instead of the normal tail, so a
// test that only checks the ordinary close misses it.
//
// Ordinariness matters here. endSession removes the whole session directory, so
// a test that lets it run passes whether or not the close removes anything: the
// directory sweep hides the leak. This one marks the directory as a successor's
// (the lock's inode changed), so endSession leaves it in place, and then only
// the close's own removals can take the files away. That is the check a probe
// would miss.
func TestCloseLastPaneRemovesLog(t *testing.T) {
	s, dir := lockServer(t, "closelastlog")
	id := testutil.RootPane(s.st)
	paths := paneFileSet(t, s, id)
	drainPaneConn(t, s, id)

	// A successor owns the path now, so endSession must not sweep it.
	if err := os.Remove(filepath.Join(dir, "server.lock")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "server.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := s.closePane(id); err != nil {
		t.Fatalf("closePane %s: %v", id, err)
	}
	s.paneExited(id)
	paneFilesGone(t, "the session-ending close", paths)
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("the test's own guard failed: endSession swept the directory: %v", err)
	}
	s.mu.Lock()
	ending := s.ending
	s.mu.Unlock()
	if !ending {
		t.Fatal("the last-pane exit did not end the session, so this test proves nothing")
	}
}

// TestCloseUnknownPaneLeavesPlantedFile proves the helper cannot be turned into
// a way to delete an arbitrary path: an id the session does not carry never
// reaches removePaneFiles, so a file with that name stays put.
func TestCloseUnknownPaneLeavesPlantedFile(t *testing.T) {
	s := boxServer(t)
	_, keep := twoPaneSession(t, s)
	drainPaneConn(t, s, keep)
	// A planted file named like a pane id, in the shape the helper would remove.
	planted := paneFileSet(t, s, "w9p9")

	// The live tree pane beside it, not the focus, is the target that fails: the
	// tree still holds a pane, so the close refuses because it names no leaf.
	err := s.closePane("w9p9")
	if err == nil {
		t.Fatal("closePane accepted an id outside the session")
	}
	if !strings.Contains(err.Error(), "w9p9") {
		t.Fatalf("closePane error = %q, want it to name the id", err)
	}
	// Nothing ran the exit for that id, so nothing had a chance to remove it.
	for _, p := range planted {
		if _, statErr := os.Stat(p); statErr != nil {
			t.Fatalf("a close of an unknown id removed %s: %v", p, statErr)
		}
	}
}

// TestClosePaneRetiresFilesWithoutTheExitPath proves the close retires a pane's
// files even when paneExited never runs. That is the live shape: closePane
// deletes the pane from s.panes before the kill, and the watcher's redialPane
// stands down without pruning when the pane has left that map, so the exit
// handler is skipped. Every test that calls paneExited by hand exercises the
// path that already worked; this one exercises the one that leaked.
func TestClosePaneRetiresFilesWithoutTheExitPath(t *testing.T) {
	s := boxServer(t)
	// A tree pane beside the target, so the close takes the ordinary branch and
	// not the last-pane one.
	_, target := twoPaneSession(t, s)
	drainPaneConn(t, s, target)
	planted := paneFileSet(t, s, target)

	if err := s.closePane(target); err != nil {
		t.Fatalf("closePane: %v", err)
	}
	// Deliberately no s.paneExited(target) call: that is the bug this pins.
	paneFilesGone(t, "a close that never reached the exit path", planted)
}

// TestClosePaneRetiresFilesForTheLastPane proves the session-ending close
// retires the files too. That branch returns before the ordinary tail, so a fix
// that only touched the tail would leave this leaking.
func TestClosePaneRetiresFilesForTheLastPane(t *testing.T) {
	s := boxServer(t)
	win := s.st.ActiveWindow()
	last := win.Focus
	drainPaneConn(t, s, last)
	planted := paneFileSet(t, s, last)

	if err := s.closePane(last); err != nil {
		t.Fatalf("closePane last pane: %v", err)
	}
	paneFilesGone(t, "a close of the session's last pane", planted)
}
