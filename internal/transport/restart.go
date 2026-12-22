package transport

import (
	"dm/internal/paths"
	"dm/internal/pidsig"
	"dm/internal/wire"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// RestartSession stops a session's server in order and starts the one that
// follows. The panes never move, so the successor adopts them with their
// screens and their scrollback: a restart is where a new binary takes over a
// live session.
func RestartSession(name string) error { return RestartSessionAt(paths.StateDir(), name) }

// RestartSessionAt is RestartSession with an explicit state root instead of
// paths.StateDir(). A session with no server is restarted by the dial at the
// end: Ensure spawns it, and the first start of a dead session is a restart.
func RestartSessionAt(root, name string) error {
	if !paths.ValidSessionName(name) {
		return fmt.Errorf("invalid session name %q", name)
	}
	if !requestRestart(root, name) {
		// A server older than the restart action, or one that will not answer,
		// takes the hard path: stop it the way dm kill does and let the start
		// below be the restart. The panes survive either way, and a session
		// with no server has nothing to signal.
		_ = KillSessionAt(root, name)
	}
	// Hold the caller until the successor answers, so a script that restarts
	// and then asks the session a question never races the server it asked for.
	nc, err := EnsureAt(root, name)
	if err != nil {
		return fmt.Errorf("restart %q: %w", name, err)
	}
	return nc.Close()
}

// restartProbe bounds how long requestRestart waits for the server's answer. It
// is a question about the running code, not work of its own: a server that has
// the action answers at once, and one that does not must not cost the caller the
// ten seconds a silent RPC would.
const restartProbe = 2 * time.Second

// requestRestart asks the live server to leave in order, and reports whether it
// took the request. A session with no server answers nothing and a server from
// before the action answers with an error, so both come back false and take the
// hard path. The reply is the whole signal: a server that leaves mid-answer
// leaves anyway, and the start that follows copes with that.
func requestRestart(root, name string) bool {
	c, err := net.DialTimeout("unix", paths.ServerSockAt(root, name), 300*time.Millisecond)
	if err != nil {
		return false
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(restartProbe))
	if err := wire.WriteMsg(c, wire.Msg{Type: "req", ID: 1, Action: "restart"}); err != nil {
		return false
	}
	for {
		got, err := wire.ReadMsg(c)
		if err != nil {
			return false
		}
		if got.Type == "resp" {
			return got.OK
		}
	}
}

// lockWait bounds how long reset waits for a session lock to come free after it
// has stopped the server. The wait exists for the kernel, not the server: a
// SIGKILLed multithreaded process can read as dead in procfs while one of its
// threads still holds the lock's open file description, and the lock is what
// decides.
const lockWait = 500 * time.Millisecond

// lockSession takes the session lock, polling up to d so a process that has
// just been killed has time to drop its last reference to the lock. A single
// non-blocking attempt would refuse a session reset has already ended.
func lockSession(root, name string, d time.Duration) (*paths.SessionLock, error) {
	deadline := time.Now().Add(d)
	for {
		lock, err := paths.LockSession(root, name)
		if err == nil || !errors.Is(err, paths.ErrSessionLocked) || time.Now().After(deadline) {
			return lock, err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// stopLockHolders SIGKILLs every dm server that holds this session's lock. It
// reaches the server the pid file cannot name: one that has not written its pid
// file yet, or whose file was removed. A holder that is not this session's dm
// server is left alone, so a foreign flock still stops reset cold at the lock.
func stopLockHolders(dir, name string) {
	for _, pid := range lockHolderPIDs(dir) {
		if !isDMProcess(pid, "__server") || !serverForSession(pid, name) {
			continue
		}
		_ = pidsig.Signal(pid, syscall.SIGKILL)
		waitGone(pid, time.Second)
	}
}

// RemoveSessionAt removes a dead session's directory under the session lock. A
// purge that cannot prove no server is live removes nothing: it returns
// paths.ErrSessionLocked and leaves the directory untouched.
func RemoveSessionAt(root, name string) error {
	if !paths.ValidSessionName(name) {
		return fmt.Errorf("invalid session name %q", name)
	}
	lock, err := paths.LockSession(root, name)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	return os.RemoveAll(paths.SessionDirAt(root, name))
}

// stopServer ends the server the pid file names and waits for the process to go.
// A missing or foreign pid file is not proof that no server is live: a server
// that has not written its pid file yet, or whose file was removed, is invisible
// here and this returns without signalling. Callers decide liveness from the
// session lock, not from this.
func stopServer(dir string) {
	pid, ok := readPID(filepath.Join(dir, "server.pid"))
	if !ok {
		return
	}
	if !isDMProcess(pid, "__server") {
		return
	}
	_ = pidsig.Signal(pid, syscall.SIGTERM)
	if waitGone(pid, 2*time.Second) {
		return
	}
	_ = pidsig.Signal(pid, syscall.SIGKILL)
	waitGone(pid, time.Second)
}
