package transport

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"dm/internal/paths"
	"dm/internal/wire"
)

// TestMain lets the test binary play the dm server and pane daemons: Ensure
// spawns os.Executable() with "__server" as its first argument, and the tests
// use that to exercise the real spawn path.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "__server":
			// DM_TEST_ARGV_DIR names a directory the child writes its own argv
			// into, one file per session name, so a test can prove what the
			// spawn carried without racing another test's child.
			if dir := os.Getenv("DM_TEST_ARGV_DIR"); dir != "" {
				path := filepath.Join(dir, flagValue(os.Args, "-s")+".argv")
				_ = os.WriteFile(path, []byte(strings.Join(os.Args, "\n")), 0o600)
			}
			if hasFlag(os.Args, "--hard") {
				// A server that ignores SIGTERM forces stopServer down its
				// SIGKILL escalation.
				term := make(chan os.Signal, 1)
				signal.Notify(term, syscall.SIGTERM)
				go func() {
					for range term {
					}
				}()
			}
			fakeServer(flagValue(os.Args, "-s"))
		case "__pane":
			// Hold a child of our own so a reaper has a grandchild to take.
			child := exec.Command("sleep", "60")
			if err := child.Start(); err == nil {
				defer func() { _ = child.Process.Kill() }()
			}
			time.Sleep(time.Minute)
		}
	}
	os.Exit(m.Run())
}

// fakeLock holds the session lock the fake server took, for the life of the
// process.
var fakeLock *os.File

// bootDelay is how long a spawned fake server holds the session lock before it
// listens, the window a real server spends warming up. DM_TEST_BOOT_DELAY gates
// it, so the delay reaches the child only.
func bootDelay() time.Duration {
	d, err := time.ParseDuration(os.Getenv("DM_TEST_BOOT_DELAY"))
	if err != nil {
		return 0
	}
	return d
}

// hasFlag reports whether name appears in args as a bare flag.
func hasFlag(args []string, name string) bool {
	for _, a := range args {
		if a == name {
			return true
		}
	}
	return false
}

// flagValue returns the value that follows name in args, or "".
func flagValue(args []string, name string) string {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// fakeServer is the stand-in the spawned test binary runs: it listens on the
// session socket, writes the pid file the real server owns, echoes each
// request as a response, and exits when the socket or the process goes away.
// It runs in a spawned child, so it resolves its state root from the child
// env's DM_STATE, which EnsureAt or the spawning test pins to the root.
func fakeServer(name string) {
	// A real server locks its session before it listens and holds the lock for
	// its whole life. The fake does the same, so reset and purge meet the lock
	// exactly as they meet a real server's. fakeLock keeps the fd open: a flock
	// belongs to the open file description, so closing it would release the
	// lock.
	lf, err := os.OpenFile(filepath.Join(paths.SessionDir(name), "server.lock"),
		os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		os.Exit(1)
	}
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		os.Exit(1)
	}
	fakeLock = lf
	// A real server locks the session, then warms up before it listens. The
	// delay is the boot window in which a second client sees a held lock and
	// no socket to dial, and only the child reads it.
	if d := bootDelay(); d > 0 {
		time.Sleep(d)
	}
	sock := paths.ServerSock(name)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		os.Exit(1)
	}
	_ = os.WriteFile(filepath.Join(paths.SessionDir(name), "server.pid"),
		[]byte(strconv.Itoa(os.Getpid())), 0o600)
	go func() {
		for {
			if _, err := os.Stat(sock); err != nil {
				_ = ln.Close()
				os.Exit(0)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	for {
		c, err := ln.Accept()
		if err != nil {
			os.Exit(0)
		}
		go serve(c)
	}
}

// serve answers one connection: every req gets a status line and then the
// echoed response, so callers can prove a non-resp frame is skipped.
func serve(c net.Conn) {
	defer func() { _ = c.Close() }()
	for {
		got, err := wire.ReadMsg(c)
		if err != nil {
			return
		}
		if got.Type != "req" {
			continue
		}
		if err := wire.WriteMsg(c, wire.Msg{Type: "status"}); err != nil {
			return
		}
		reply := got
		reply.Type = "resp"
		if err := wire.WriteMsg(c, reply); err != nil {
			return
		}
	}
}

// envWithRoot returns the current environment with DM_STATE set to root, so
// a spawned child resolves its paths under the test's state root. This is
// child env only, never t.Setenv, so tests using it stay parallel.
func envWithRoot(root string) []string {
	env := make([]string, 0, len(os.Environ())+1)
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "DM_STATE=") {
			env = append(env, e)
		}
	}
	return append(env, "DM_STATE="+root)
}

// listenSessionAt creates a live session socket under root and returns the
// listener.
func listenSessionAt(t *testing.T, root, name string) net.Listener {
	t.Helper()
	sock := paths.ServerSockAt(root, name)
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

// awaitSubcommand waits until pid's cmdline names the subcommand: a freshly
// started process may still be coming up when the test looks at it.
func awaitSubcommand(t *testing.T, pid int, subcommand string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !isDMProcess(pid, subcommand) {
		if !processAlive(pid) {
			t.Fatalf("pid %d exited before running %s", pid, subcommand)
		}
		if time.Now().After(deadline) {
			t.Fatalf("pid %d never ran %s", pid, subcommand)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// dropSessionAt removes a session's directory at cleanup, which is how the
// fake server notices it should exit: no socket, no daemon.
func dropSessionAt(t *testing.T, root, name string) {
	t.Cleanup(func() { _ = os.RemoveAll(paths.SessionDirAt(root, name)) })
}

func TestSendReadsBackWhatThePeerFramed(t *testing.T) {
	t.Parallel()
	ln := listenSessionAt(t, t.TempDir(), "x")
	c, err := net.Dial("unix", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	conn := &Conn{Conn: c}
	server, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]wire.Msg{
		"empty":       {},
		"keys":        {Type: "keys", Keys: []byte{0x1b, 0x5b, 0x41}},
		"two-meg":     {Type: "bytes", Data: make([]byte, 2<<20)},
		"vtsnap-utf8": {Type: "bytes", Data: []byte("héllo → 世界"), Cols: 80, Rows: 24},
	}
	// The peer reads in its own goroutine: a payload larger than the socket
	// buffer blocks Send until someone drains the other end.
	type received struct {
		msg wire.Msg
		err error
	}
	frames := make(chan received, len(cases))
	go func() {
		for range cases {
			m, err := wire.ReadMsg(server)
			frames <- received{m, err}
		}
	}()
	for name, msg := range cases {
		t.Run(name, func(t *testing.T) {
			if err := conn.Send(msg); err != nil {
				t.Fatalf("Send: %v", err)
			}
			r := <-frames
			got, err := r.msg, r.err
			if err != nil {
				t.Fatalf("ReadMsg: %v", err)
			}
			if string(got.Data) != string(msg.Data) || got.Type != msg.Type ||
				got.Cols != msg.Cols || got.Rows != msg.Rows ||
				string(got.Keys) != string(msg.Keys) {
				t.Fatalf("round trip changed the message: got %+v want %+v", got, msg)
			}
		})
	}
}

// TestSendSerialisesWriters proves the mutex keeps concurrent Send calls from
// interleaving their frames: every frame the peer reads must still parse.
func TestSendSerialisesWriters(t *testing.T) {
	t.Parallel()
	ln := listenSessionAt(t, t.TempDir(), "x")
	c, err := net.Dial("unix", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	conn := &Conn{Conn: c}
	server, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	const writers, each = 8, 25
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < each; i++ {
				if err := conn.Send(wire.Msg{Type: "keys", Msg: strconv.Itoa(w)}); err != nil {
					t.Errorf("Send: %v", err)
					return
				}
			}
		}(w)
	}
	got := 0
	for got < writers*each {
		m, err := wire.ReadMsg(server)
		if err != nil {
			t.Fatalf("frame %d: %v", got, err)
		}
		if _, err := strconv.Atoi(m.Msg); err != nil {
			t.Fatalf("frame %d arrived interleaved: %q", got, m.Msg)
		}
		got++
	}
	wg.Wait()
}

// TestSendOnClosedConn reports the write instead of swallowing it.
func TestSendOnClosedConn(t *testing.T) {
	t.Parallel()
	a, b := net.Pipe()
	defer func() { _ = b.Close() }()
	conn := &Conn{Conn: a}
	_ = b.Close()
	if err := conn.Send(wire.Msg{Type: "keys"}); err == nil {
		t.Fatal("Send on a closed conn returned nil")
	}
}

func TestDialConnectsToALiveSocket(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	listenSessionAt(t, root, "live")
	conn, err := DialAt(root, "live")
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.Send(wire.Msg{Type: "keys", Msg: "hi"}); err != nil {
		t.Fatalf("Send over the dialed conn: %v", err)
	}
}

// TestEnsureSpawnsAndReuses covers the full cold start: no socket, so Ensure
// spawns the executable, and the second call reuses the socket it created.
func TestEnsureSpawnsAndReuses(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dropSessionAt(t, root, "cold")
	c1, err := EnsureAt(root, "cold")
	if err != nil {
		t.Fatalf("Ensure cold start: %v", err)
	}
	defer func() { _ = c1.Close() }()
	if _, err := os.Stat(paths.ServerSockAt(root, "cold")); err != nil {
		t.Fatalf("spawn did not create the socket: %v", err)
	}
	c2, err := EnsureAt(root, "cold")
	if err != nil {
		t.Fatalf("Ensure warm: %v", err)
	}
	defer func() { _ = c2.Close() }()
}

// TestEnsureAttachesToAServerThatFinishesBooting is the operator's report as a
// unit: the lock is held and the socket appears a moment later, the shape of a
// successor server while it warms up. Ensure must attach to that server instead
// of paying the whole spawnWait and reporting a locked session.
func TestEnsureAttachesToAServerThatFinishesBooting(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := paths.SessionDirAt(root, "booting")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// The lock is held for the boot's whole life, exactly as a server holds it.
	holdLockAt(t, dir)
	ln := make(chan net.Listener, 1)
	go func() {
		time.Sleep(150 * time.Millisecond)
		l, err := net.Listen("unix", paths.ServerSockAt(root, "booting"))
		if err != nil {
			ln <- nil
			return
		}
		ln <- l
	}()
	c, err := EnsureAt(root, "booting")
	if l := <-ln; l != nil {
		defer func() { _ = l.Close() }()
	}
	if err != nil {
		t.Fatalf("EnsureAt against a server that finished booting: %v", err)
	}
	defer func() { _ = c.Close() }()
}

// TestEnsureWaitsOutALockThatComesFree proves a lock held by a server that is
// leaving is waited out, not reported: the holder lets go 150 ms after Ensure
// starts waiting, and the spawn that follows is a clean start.
func TestEnsureWaitsOutALockThatComesFree(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dropSessionAt(t, root, "leaving")
	dir := paths.SessionDirAt(root, "leaving")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	holder := holdLockAt(t, dir)
	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = holder.Close()
	}()
	c, err := EnsureAt(root, "leaving")
	if err != nil {
		t.Fatalf("EnsureAt after the lock came free: %v", err)
	}
	defer func() { _ = c.Close() }()
	if _, err := os.Stat(paths.ServerSockAt(root, "leaving")); err != nil {
		t.Fatalf("the spawn after the wait left no socket: %v", err)
	}
}

// TestLockTimeoutNamesTheHolder pins what a lock held past spawnWait reports: the
// pid server.pid carries, whether that process is alive, and the tail of
// server.log. A reader must not have to guess which process is stopping.
func TestLockTimeoutNamesTheHolder(t *testing.T) {
	// The bound is shortened so the proof costs a moment, not ten seconds. No
	// parallel test reads it meanwhile: the package's parallel tests resume
	// after this sequential one has restored it.
	old := spawnWait
	spawnWait = 150 * time.Millisecond
	t.Cleanup(func() { spawnWait = old })

	dead := exec.Command("sleep", "0")
	if err := dead.Run(); err != nil {
		t.Fatalf("run the process that has exited: %v", err)
	}
	alive := strconv.Itoa(os.Getpid())
	gone := strconv.Itoa(dead.Process.Pid)

	cases := []struct {
		name string
		pid  string // empty writes no pid file at all
		want []string
	}{
		{name: "holder alive", pid: alive, want: []string{"server.pid names " + alive + ", which is alive"}},
		{name: "holder exited", pid: gone, want: []string{"server.pid names " + gone + ", which has exited"}},
		{name: "no pid file", want: []string{"server.pid names no process"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := paths.SessionDirAt(root, "stuck")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if tc.pid != "" {
				if err := os.WriteFile(filepath.Join(dir, "server.pid"), []byte(tc.pid+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			logPath := filepath.Join(dir, "server.log")
			if err := os.WriteFile(logPath, []byte("booting\nreason: successor is warming up\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			holdLockAt(t, dir)

			_, err := EnsureAt(root, "stuck")
			if err == nil {
				t.Fatal("EnsureAt against a lock that never came free: want a timeout")
			}
			want := append([]string{"is locked", "reason: successor is warming up"}, tc.want...)
			for _, w := range want {
				if !strings.Contains(err.Error(), w) {
					t.Fatalf("error = %q, want it to carry %q", err, w)
				}
			}
		})
	}
}

// TestKillThenRestartComesUpClean is the operator's sequence against a scratch
// state tree: kill the server, restart at once, five rounds. A real server locks
// the session and listens only when it is warm, so a restart that lands in that
// window used to wait out spawnWait and report a locked session while a healthy
// successor answered on the socket. Two clients restart together, the shape of a
// TUI reconnecting while the operator's restart runs.
func TestKillThenRestartComesUpClean(t *testing.T) {
	t.Setenv("DM_TEST_BOOT_DELAY", "250ms")
	root := t.TempDir()
	dropSessionAt(t, root, "scratch")
	for round := 0; round < 5; round++ {
		c, err := EnsureAt(root, "scratch")
		if err != nil {
			t.Fatalf("round %d: cold start: %v", round, err)
		}
		_ = c.Close()
		if err := KillSessionAt(root, "scratch"); err != nil {
			t.Fatalf("round %d: kill: %v", round, err)
		}
		// The restart: at once, from two clients. One spawns the successor and
		// the other arrives inside its boot window.
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i := range errs {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				c, err := EnsureAt(root, "scratch")
				if err == nil {
					_ = c.Close()
				}
				errs[i] = err
			}(i)
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d: client %d: %v", round, i, err)
			}
		}
	}
}

// TestEnsureCarriesLayoutOnlyWhenAsked proves the spawned server gets
// -layout <abs path> when the caller names a layout, and no layout flag when
// it does not.
func TestEnsureCarriesLayoutOnlyWhenAsked(t *testing.T) {
	root := t.TempDir()
	argDir := t.TempDir()
	layout := filepath.Join(t.TempDir(), "go-backend.json")
	if err := os.WriteFile(layout, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DM_TEST_ARGV_DIR", argDir)

	c, err := EnsureAtWithLayout(root, "seeded", layout)
	if err != nil {
		t.Fatalf("EnsureAtWithLayout: %v", err)
	}
	defer func() { _ = c.Close() }()
	args := childArgs(t, filepath.Join(argDir, "seeded.argv"))
	if !hasFlagValue(args, "-layout", layout) {
		t.Fatalf("spawned argv = %v, want -layout %s", args, layout)
	}

	c2, err := EnsureAt(root, "plain")
	if err != nil {
		t.Fatalf("EnsureAt: %v", err)
	}
	defer func() { _ = c2.Close() }()
	args = childArgs(t, filepath.Join(argDir, "plain.argv"))
	if hasFlag(args, "-layout") {
		t.Fatalf("spawned argv = %v, want no -layout", args)
	}
}

// childArgs reads the argv the spawned test child recorded under its session
// name, waiting for the child to write it.
func childArgs(t *testing.T, path string) []string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		b, err := os.ReadFile(path)
		if err == nil {
			return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
		}
		if time.Now().After(deadline) {
			t.Fatalf("the spawned child never wrote %s: %v", path, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// hasFlagValue reports whether args carries name immediately followed by
// value.
func hasFlagValue(args []string, name, value string) bool {
	for i, a := range args {
		if a == name && i+1 < len(args) && args[i+1] == value {
			return true
		}
	}
	return false
}

func TestRPCSkipsInterleavedFrames(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dropSessionAt(t, root, "rpc")
	got, err := RPCAt(root, "rpc", wire.Msg{Action: "ping"})
	if err != nil {
		t.Fatalf("RPC: %v", err)
	}
	if got.Type != "resp" || got.Action != "ping" {
		t.Fatalf("RPC returned %+v, want the echoed resp", got)
	}
}

// TestRPCFailsWhenThePeerNeverReads pins the write-failure return: a server
// that accepts and then closes without reading makes the 4 MiB request block
// in the socket buffer until the close turns it into EPIPE.
func TestRPCFailsWhenThePeerNeverReads(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	ln := listenSessionAt(t, root, "stalled")
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				time.Sleep(100 * time.Millisecond)
				_ = c.Close()
			}()
		}
	}()
	if _, err := RPCAt(root, "stalled", wire.Msg{Data: make([]byte, 4<<20)}); err == nil {
		t.Fatal("RPC returned a response from a server that never read")
	}
}

// TestEnsureSurfacesSetupErrors pins the two early exits before the spawn:
// a session path that cannot be created, and a log file that cannot be
// opened.
func TestEnsureSurfacesSetupErrors(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cases := map[string]func(t *testing.T, root string) string{
		"session path is a file": func(t *testing.T, root string) string {
			if err := os.MkdirAll(filepath.Dir(paths.SessionDirAt(root, "busy")), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(paths.SessionDirAt(root, "busy"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			return "busy"
		},
		"server log is a directory": func(t *testing.T, root string) string {
			if err := os.MkdirAll(filepath.Join(paths.SessionDirAt(root, "badlog"), "server.log"), 0o700); err != nil {
				t.Fatal(err)
			}
			return "badlog"
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			session := setup(t, root)
			if _, err := EnsureAt(root, session); err == nil {
				t.Fatal("Ensure succeeded where setup made it impossible")
			}
			if _, err := DialAt(root, session); err == nil {
				t.Fatal("Dial succeeded where setup made it impossible")
			}
			if _, err := RPCAt(root, session, wire.Msg{Action: "ping"}); err == nil {
				t.Fatal("RPC succeeded where setup made it impossible")
			}
			if err := KillSessionAt(root, session); err == nil {
				t.Fatal("KillSession succeeded where setup made it impossible")
			}
		})
	}
}

func TestListSessions(t *testing.T) {
	cases := []struct {
		name string
		live []string
		want []SessionInfo
	}{
		{"no state dir", nil, nil},
		{"sorted with a live and a dead session", []string{"a"}, []SessionInfo{
			{Name: "a", Live: true}, {Name: "b", Live: false},
		}},
	}
	t.Parallel()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			if tc.want != nil {
				for _, n := range append(tc.live, "b") {
					if err := os.MkdirAll(paths.SessionDirAt(root, n), 0o700); err != nil {
						t.Fatal(err)
					}
				}
				for _, n := range tc.live {
					listenSessionAt(t, root, n)
				}
				if err := os.WriteFile(filepath.Join(root, "sessions", "z"),
					[]byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := ListSessionsAt(root)
			if err != nil {
				t.Fatalf("ListSessions: %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("ListSessions = %+v, want %+v", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("ListSessions[%d] = %+v, want %+v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestKillSessionStopsTheServer(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if _, err := EnsureAt(root, "k"); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	pid, ok := readPID(filepath.Join(paths.SessionDirAt(root, "k"), "server.pid"))
	if !ok {
		t.Fatal("spawned server left no pid file")
	}
	dropSessionAt(t, root, "k")
	if err := KillSessionAt(root, "k"); err != nil {
		t.Fatalf("KillSession: %v", err)
	}
	if _, err := os.Stat(paths.ServerSockAt(root, "k")); !os.IsNotExist(err) {
		t.Fatalf("socket survived the kill: %v", err)
	}
	if !waitGone(pid, 2*time.Second) {
		t.Fatal("server survived SIGTERM")
	}
}

// TestKillSessionDoesNotSpawn covers dm kill on a stopped session: the kill
// must fail without booting a server, so no pane or shell comes up behind it.
func TestKillSessionDoesNotSpawn(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.MkdirAll(paths.SessionDirAt(root, "dead"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := KillSessionAt(root, "dead"); err == nil {
		t.Fatal("KillSession killed a session with no server")
	}
	if _, err := os.Stat(paths.ServerSockAt(root, "dead")); !os.IsNotExist(err) {
		t.Fatalf("kill spawned a server socket: %v", err)
	}
	if pid, ok := readPID(filepath.Join(paths.SessionDirAt(root, "dead"), "server.pid")); ok && processAlive(pid) {
		t.Fatalf("kill spawned a server, pid %d", pid)
	}
}

// TestKillSessionWithoutPidFile covers a live socket whose server never
// wrote its pid: the kill must fail loudly, not silently do nothing.
func TestKillSessionWithoutPidFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	listenSessionAt(t, root, "npid")
	if err := KillSessionAt(root, "npid"); err == nil || !strings.Contains(err.Error(), "no server pid") {
		t.Fatalf("KillSession = %v, want a no-server-pid error", err)
	}
}

func TestResetSessionStopsEverythingAndRemovesTheDir(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dropSessionAt(t, root, "reset")
	if _, err := EnsureAt(root, "reset"); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pane := exec.Command(exe, "__pane")
	pane.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := pane.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pane.Process.Kill() })
	awaitSubcommand(t, pane.Process.Pid, "__pane")
	panes := filepath.Join(paths.SessionDirAt(root, "reset"), "panes")
	if err := os.MkdirAll(panes, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(panes, "w1p1.sock.pid"),
		[]byte(strconv.Itoa(pane.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	var grandchildren []int
	deadline := time.Now().Add(2 * time.Second)
	for len(grandchildren) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the pane spawned no child to reap")
		}
		grandchildren = childPIDs(pane.Process.Pid)
		time.Sleep(10 * time.Millisecond)
	}
	if err := ResetSessionAt(root, "reset"); err != nil {
		t.Fatalf("ResetSession: %v", err)
	}
	if _, err := os.Stat(paths.SessionDirAt(root, "reset")); !os.IsNotExist(err) {
		t.Fatalf("session directory survived the reset: %v", err)
	}
	if pid, ok := readPID(filepath.Join(paths.SessionDirAt(root, "reset"), "server.pid")); ok && processAlive(pid) {
		t.Fatal("the server survived the reset")
	}
	if !waitGone(pane.Process.Pid, time.Second) {
		t.Fatal("the pane survived the reset")
	}
	for _, grand := range grandchildren {
		if !waitGone(grand, time.Second) {
			t.Fatalf("the pane's child %d survived the reset", grand)
		}
	}
	if err := ResetSessionAt(root, "nosuch"); err == nil || !strings.Contains(err.Error(), "no session") {
		t.Fatalf("ResetSession on a missing session = %v, want a no-session error", err)
	}
}

// holdLockAt takes an exclusive flock on a session's server.lock and returns
// the open file that holds it. flock belongs to the open file description, so
// a lock this process takes blocks another attempt in the same process: the
// code under test meets the holder exactly as it meets another process's.
func holdLockAt(t *testing.T, dir string) *os.File {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(dir, "server.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		t.Fatalf("take the session lock: %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// TestResetRefusesAHeldLockWithNoPidFile is the review's trigger without the
// SIGSTOP: a live holder owns server.lock while server.pid is missing, so the
// pid file says "no server" and only the lock tells the truth. Reset must
// refuse and leave every byte of the directory alone.
func TestResetRefusesAHeldLockWithNoPidFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := paths.SessionDirAt(root, "held")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dir, "state.json")
	if err := os.WriteFile(state, []byte(`{"session":"held"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	holdLockAt(t, dir)
	err := ResetSessionAt(root, "held")
	if err == nil {
		t.Fatal("reset removed a session whose lock another process holds")
	}
	if !strings.Contains(err.Error(), "locked") {
		t.Fatalf("reset on a held lock = %v, want a locked-session refusal", err)
	}
	if _, err := os.Stat(state); err != nil {
		t.Fatalf("reset removed the state file under a held lock: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "server.lock")); err != nil {
		t.Fatalf("reset removed the held lock file: %v", err)
	}
}

// TestResetRemovesOnceTheLockHolderExits proves the refusal is not permanent:
// once the holder lets go, one reset removes the directory, and a second reset
// finds nothing to remove.
func TestResetRemovesOnceTheLockHolderExits(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := paths.SessionDirAt(root, "held")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	holder := holdLockAt(t, dir)
	if err := ResetSessionAt(root, "held"); err == nil {
		t.Fatal("reset removed a session whose lock another process holds")
	}
	if err := holder.Close(); err != nil {
		t.Fatalf("release the lock: %v", err)
	}
	if err := ResetSessionAt(root, "held"); err != nil {
		t.Fatalf("reset after the holder exited: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("reset left the session directory behind: %v", err)
	}
	if err := ResetSessionAt(root, "held"); err == nil || !strings.Contains(err.Error(), "no session") {
		t.Fatalf("second reset = %v, want a no-session error", err)
	}
}

// TestResetKillsALiveServerWithNoPidFile is the review's trigger as a unit: a
// live dm server owns the lock while its pid file is gone, so the pid file says
// "no server". Reset must find the server by the lock it holds, kill it and
// remove the directory once.
func TestResetKillsALiveServerWithNoPidFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dropSessionAt(t, root, "nopid")
	dir := paths.SessionDirAt(root, "nopid")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	srv := exec.Command(exe, "__server", "-s", "nopid")
	// The child fakeServer resolves its paths from DM_STATE; pin the child's
	// copy to root. Child env, not t.Setenv, so this test stays parallel.
	srv.Env = envWithRoot(root)
	srv.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Process.Kill() })
	awaitSubcommand(t, srv.Process.Pid, "__server")
	// The lock is the only evidence left once the pid file goes, so wait for it.
	deadline := time.Now().Add(2 * time.Second)
	for {
		held, err := paths.SessionLockHeld(root, "nopid")
		if err != nil {
			t.Fatal(err)
		}
		if held {
			break
		}
		if !processAlive(srv.Process.Pid) {
			t.Fatal("the fake server exited before it took the lock")
		}
		if time.Now().After(deadline) {
			t.Fatal("the fake server never took the lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := os.Remove(filepath.Join(dir, "server.pid")); err != nil {
		t.Fatal(err)
	}
	if err := ResetSessionAt(root, "nopid"); err != nil {
		t.Fatalf("ResetSession: %v", err)
	}
	_ = srv.Wait()
	if processAlive(srv.Process.Pid) {
		t.Fatal("reset left the server the pid file could not name")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("reset left the session directory behind: %v", err)
	}
}

// TestResetSIGKILLsAServerThatHoldsTheLock pins the escalation reset's docs
// promise: a server that ignores SIGTERM keeps the lock, so reset's second stop
// attempt SIGKILLs it, then takes the lock and removes the directory.
func TestResetSIGKILLsAServerThatHoldsTheLock(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dropSessionAt(t, root, "hard")
	dir := paths.SessionDirAt(root, "hard")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	hard := exec.Command(exe, "__server", "-s", "hard", "--hard")
	hard.Env = envWithRoot(root)
	hard.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := hard.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hard.Process.Kill() })
	// The pid file appears after Listen, and the child registers its SIGTERM
	// handler before it listens, so a pid file means SIGTERM will be ignored.
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, ok := readPID(filepath.Join(dir, "server.pid")); ok {
			break
		}
		if !processAlive(hard.Process.Pid) {
			t.Fatal("the hard server exited before it could listen")
		}
		if time.Now().After(deadline) {
			t.Fatal("the hard server never wrote its pid file")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := ResetSessionAt(root, "hard"); err != nil {
		t.Fatalf("ResetSession: %v", err)
	}
	_ = hard.Wait()
	if processAlive(hard.Process.Pid) {
		t.Fatal("reset left a server that ignored SIGTERM")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("reset left the session directory behind: %v", err)
	}
}

func TestStopServerKillsItsOwnAndSparesForeignPids(t *testing.T) {
	t.Parallel()
	sleep := exec.Command("sleep", "30")
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sleep.Process.Kill() })

	dir := filepath.Join(t.TempDir(), "s")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A stale or reused pid must never be signalled.
	if err := os.WriteFile(filepath.Join(dir, "server.pid"),
		[]byte(strconv.Itoa(sleep.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	stopServer(dir)
	if !processAlive(sleep.Process.Pid) {
		t.Fatal("stopServer killed a process that is not a dm server")
	}

	// The real thing: a pid whose cmdline runs the server subcommand.
	root := t.TempDir()
	if _, err := EnsureAt(root, "stop"); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	dropSessionAt(t, root, "stop")
	stopServer(paths.SessionDirAt(root, "stop"))
	pid, ok := readPID(filepath.Join(paths.SessionDirAt(root, "stop"), "server.pid"))
	if !ok {
		t.Fatal("no pid file to check")
	}
	if processAlive(pid) {
		t.Fatal("stopServer left the dm server running")
	}
}

// TestStopServerEscalatesToSigkill pins the hard path: a server that
// ignores SIGTERM is killed with SIGKILL within the escalation window.
func TestStopServerEscalatesToSigkill(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dropSessionAt(t, root, "hard")
	if err := os.MkdirAll(paths.SessionDirAt(root, "hard"), 0o700); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	hard := exec.Command(exe, "__server", "-s", "hard", "--hard")
	// The child fakeServer resolves its paths from DM_STATE; pin the child's
	// copy to root. Child env, not t.Setenv, so this test stays parallel.
	hard.Env = envWithRoot(root)
	hard.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := hard.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hard.Process.Kill() })
	// The pid file appears after Listen, and the child registers its SIGTERM
	// handler before Listen, so a pid file means SIGTERM will be ignored.
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, ok := readPID(filepath.Join(paths.SessionDirAt(root, "hard"), "server.pid")); ok {
			break
		}
		if !processAlive(hard.Process.Pid) {
			t.Fatal("the hard server exited before it could listen")
		}
		if time.Now().After(deadline) {
			t.Fatal("the hard server never wrote its pid file")
		}
		time.Sleep(10 * time.Millisecond)
	}
	stopServer(paths.SessionDirAt(root, "hard"))
	_ = hard.Wait()
	if processAlive(hard.Process.Pid) {
		t.Fatal("stopServer left a server that ignored SIGTERM")
	}
}

func TestReapPanesSparesForeignProcesses(t *testing.T) {
	t.Parallel()
	sleep := exec.Command("sleep", "30")
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sleep.Process.Kill() })

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pane := exec.Command(exe, "__pane")
	pane.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := pane.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pane.Process.Kill() })
	awaitSubcommand(t, pane.Process.Pid, "__pane")

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "panes"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, pid := range map[string]int{
		"p1.sock.pid": sleep.Process.Pid,
		"p2.sock.pid": pane.Process.Pid,
	} {
		content := strconv.Itoa(pid)
		if pid == 0 {
			content = "not-a-pid"
		}
		if err := os.WriteFile(filepath.Join(dir, "panes", name),
			[]byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A file without the .sock.pid suffix is not a pane record, even when it
	// carries a dm pane's pid.
	if err := os.WriteFile(filepath.Join(dir, "panes", "p4.sock"),
		[]byte(strconv.Itoa(pane.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	reapPanes(t.TempDir())
	reapPanes(dir)
	if !waitGone(pane.Process.Pid, time.Second) {
		t.Fatal("reapPanes left the dm pane running")
	}
	// The pane was SIGKILLed; reap it so the pid cannot be reused under us.
	_ = pane.Wait()
	if !processAlive(sleep.Process.Pid) {
		t.Fatal("reapPanes killed a process that is not a dm pane")
	}
}

// TestReadMsgRejectsBrokenFrames pins what a client sees when the peer sends
// a truncated or malformed frame. wire owns ReadMsg; these are the errors a
// transport caller meets on the session socket. If internal/wire grows its
// own frame tests, move this table there.
func TestReadMsgRejectsBrokenFrames(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		write func(w net.Conn)
		want  string
	}{
		"truncated header": {func(w net.Conn) {
			_, _ = w.Write([]byte{0, 0})
		}, "unexpected EOF"},
		"zero length": {func(w net.Conn) {
			_, _ = w.Write([]byte{0, 0, 0, 0})
		}, "bad frame length 0"},
		"over max frame": {func(w net.Conn) {
			_, _ = w.Write([]byte{0xff, 0xff, 0xff, 0xff})
		}, "bad frame length 4294967295"},
		"truncated payload": {func(w net.Conn) {
			_, _ = w.Write([]byte{0, 0, 0, 8, 'x'})
		}, "unexpected EOF"},
		"not json": {func(w net.Conn) {
			_, _ = w.Write([]byte{0, 0, 0, 4, 'n', 'o', 'p', 'e'})
		}, "bad json"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			client, server := net.Pipe()
			go func() {
				tc.write(server)
				_ = server.Close()
			}()
			_, err := wire.ReadMsg(client)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ReadMsg error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestReadPID(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cases := map[string]struct {
		content string
		pid     int
		ok      bool
	}{
		"missing file":  {content: "", pid: 0, ok: false},
		"plain number":  {content: "4242", pid: 4242, ok: true},
		"padded number": {content: " 4242\n", pid: 4242, ok: true},
		"not a number":  {content: "abc", pid: 0, ok: false},
		"zero pid":      {content: "0", pid: 0, ok: false},
		"negative pid":  {content: "-7", pid: 0, ok: false},
		// A pid above math.MaxInt32 wraps at the syscall: 4294967295 is
		// pid_t -1, which signals every process this user owns.
		"pid above maxint32": {content: "4294967295", pid: 0, ok: false},
		"pid 2^32":           {content: "4294967296", pid: 0, ok: false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, name)
			if tc.content != "" {
				if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			pid, ok := readPID(path)
			if pid != tc.pid || ok != tc.ok {
				t.Fatalf("readPID(%q) = %d, %v, want %d, %v", tc.content, pid, ok, tc.pid, tc.ok)
			}
		})
	}
}

func TestProcessAliveAndWaitGone(t *testing.T) {
	t.Parallel()
	if !processAlive(os.Getpid()) {
		t.Fatal("the test process reads as dead")
	}
	dead := exec.Command("true")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	if processAlive(dead.Process.Pid) {
		t.Fatal("a reaped pid reads as alive")
	}
	// A killed but unreaped child is a zombie: it answers kill(0) and its
	// stat says Z, so it is not alive.
	zombie := exec.Command("sleep", "30")
	if err := zombie.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = zombie.Process.Kill() })
	if err := zombie.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if !waitGone(zombie.Process.Pid, time.Second) {
		t.Fatal("the child never became a zombie")
	}
	if processAlive(zombie.Process.Pid) {
		t.Fatal("a zombie reads as alive")
	}
	_ = zombie.Wait()
	if !waitGone(dead.Process.Pid, time.Second) {
		t.Fatal("waitGone could not confirm an already dead pid")
	}
	if waitGone(os.Getpid(), 30*time.Millisecond) {
		t.Fatal("waitGone reported the live test process as gone")
	}
}

func TestIsDMProcess(t *testing.T) {
	t.Parallel()
	if isDMProcess(0, "__pane") {
		t.Fatal("a pid with no procfs entry matched")
	}
	if isDMProcess(os.Getpid(), "__pane") {
		t.Fatal("the plain test binary matched the pane subcommand")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// A live dm process: the test binary spawned as its own pane stand-in,
	// subcommand at argv[1], binary itself at argv[0].
	pane := exec.Command(exe, "__pane")
	pane.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := pane.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pane.Process.Kill() })
	awaitSubcommand(t, pane.Process.Pid, "__pane")
	if !isDMProcess(pane.Process.Pid, "__pane") {
		t.Fatal("the spawned pane stand-in was not recognised")
	}
	if isDMProcess(pane.Process.Pid, "__server") {
		t.Fatal("the pane stand-in matched the server subcommand")
	}
	// A foreign process whose argv[1] names the subcommand: argv[0] is not
	// the dm binary, so the identity check must refuse it. This is the
	// grep __pane shape a substring match used to kill.
	foreign := exec.Command(exe)
	foreign.Args = []string{"grep", "__pane"}
	foreign.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := foreign.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = foreign.Process.Kill() })
	deadline := time.Now().Add(2 * time.Second)
	for {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(foreign.Process.Pid) + "/cmdline")
		if err == nil && strings.Contains(string(b), "__pane") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the foreign stand-in never showed its argv")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if isDMProcess(foreign.Process.Pid, "__pane") {
		t.Fatal("a foreign argv[0] passed the identity check")
	}
}

func TestEnsureRejectsInvalidSessionNames(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, name := range []string{"", "a/b", "..", ".", "a b", "a/b/c"} {
		if _, err := EnsureAt(root, name); err == nil {
			t.Fatalf("EnsureAt %q: want an error", name)
		}
		if err := KillSessionAt(root, name); err == nil {
			t.Fatalf("KillSessionAt %q: want an error", name)
		}
		if err := ResetSessionAt(root, name); err == nil {
			t.Fatalf("ResetSessionAt %q: want an error", name)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "sessions")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a rejected name still created the sessions dir: %v", err)
	}
}

func TestEnsureSurfacesTheSpawnedServerExit(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	// A session whose socket path is a directory: the spawned server cannot
	// listen, exits at once, and EnsureAt must fail fast naming the exit
	// instead of burning the retry budget on a generic message.
	if err := os.MkdirAll(paths.ServerSockAt(root, "doomed"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := EnsureAt(root, "doomed")
	if err == nil {
		t.Fatal("EnsureAt succeeded against a server that exits at startup")
	}
	if !strings.Contains(err.Error(), "exited") {
		t.Fatalf("EnsureAt = %v, want the child's exit", err)
	}
}

func TestLogTail(t *testing.T) {
	t.Parallel()
	if logTail(filepath.Join(t.TempDir(), "missing.log")) != "" {
		t.Fatal("a missing log added nothing, want an empty tail")
	}
	path := filepath.Join(t.TempDir(), "server.log")
	if err := os.WriteFile(path, []byte("old line\nreason: session \"x\" already has a server\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tail := logTail(path)
	if !strings.Contains(tail, "already has a server") {
		t.Fatalf("logTail = %q, want the last line", tail)
	}
}

// TestRequestRestartAsksTheLiveServer proves the restart request reads the
// answer rather than the connection: only a server that replies OK is asked to
// leave in order. An older server replies with an error instead, and a session
// with no server has nobody to ask, so both hand the CLI the hard path.
func TestRequestRestartAsksTheLiveServer(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		// reply is what the fake server answers, nil for no server at all.
		reply  func(net.Conn) bool
		accept bool
	}{
		{name: "ok", reply: func(c net.Conn) bool {
			_, _ = wire.ReadMsg(c)
			_ = wire.WriteMsg(c, wire.Msg{Type: "resp", Action: "restart", OK: true})
			return true
		}, accept: true},
		{name: "unknown action", reply: func(c net.Conn) bool {
			_, _ = wire.ReadMsg(c)
			_ = wire.WriteMsg(c, wire.Msg{Type: "resp", Action: "restart", Error: `unknown action "restart"`})
			return true
		}},
		{name: "no server"},
		{name: "server gone", reply: func(c net.Conn) bool { _ = c.Close(); return false }},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			if tc.reply != nil {
				ln := listenSessionAt(t, root, "rs")
				go func() {
					for {
						c, err := ln.Accept()
						if err != nil {
							return
						}
						if tc.reply(c) {
							_ = c.Close()
							return
						}
						_ = c.Close()
					}
				}()
			}
			if got := requestRestart(root, "rs"); got != tc.accept {
				t.Fatalf("requestRestart = %v, want %v", got, tc.accept)
			}
		})
	}
}
