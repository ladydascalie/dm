package server

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"dm/internal/pidsig"
	"dm/internal/session"
	"dm/internal/testutil"
)

// procState reads a pid's state letter from /proc/<pid>/stat. A zombie stays
// there with state Z until its parent waits on it; a reaped child leaves /proc
// altogether, so exists false is the reaped shape.
func procState(pid int) (state byte, exists bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	// The state is the field after the parenthesised command name, which may
	// itself hold spaces and parentheses.
	i := strings.LastIndexByte(string(b), ')')
	if i < 0 || i+2 >= len(b) {
		return 0, false
	}
	return b[i+2], true
}

// TestEnsurePaneReapsItsDaemon is the regression: the server spawns a pane
// daemon and must wait on it, so a daemon that exits leaves no zombie under the
// server's pid. The spawn seam starts a real child so /proc has something to
// read. A server that only Release()d the child left it at state Z for the life
// of the server, which is how the operator's live session server held 55.
func TestEnsurePaneReapsItsDaemon(t *testing.T) {
	st := session.NewStateAt(t.TempDir(), "reappane")
	id := testutil.RootPane(st)
	s := railServer(st)

	sock := st.PaneSock(id)
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	// The pid is captured at Start time, never read from the Process
	// afterwards: os.Process.Release sets Pid to -1, and a kill of -1 is every
	// process this user owns. That is the bug that took the operator's session
	// at 20:29:55.
	var childPID atomic.Int64
	s.spawn = func(c *exec.Cmd) error {
		// Stand in for the daemon: bind the socket it would listen on.
		ln, err := net.Listen("unix", sock)
		if err != nil {
			return err
		}
		go serveFakePane(ln)
		// A real process that harms nothing, so the wait has a child to reap.
		c.Path = "/bin/sleep"
		c.Args = []string{"sleep", "30"}
		if err := c.Start(); err != nil {
			return err
		}
		childPID.Store(int64(c.Process.Pid))
		return nil
	}
	t.Cleanup(func() {
		if pid := int(childPID.Load()); pid > 0 {
			_ = pidsig.SignalGroup(pid, syscall.SIGKILL)
		}
	})

	if err := s.ensurePane(id); err != nil {
		t.Fatalf("ensurePane: %v", err)
	}
	pid := int(childPID.Load())
	if pid <= 0 {
		t.Fatal("the spawn seam started no child, so there is nothing to reap")
	}

	// The daemon exits the way a pane's shell exiting ends it. The server must
	// reap it, so the pid leaves /proc instead of staying at state Z.
	if err := pidsig.Signal(pid, syscall.SIGKILL); err != nil {
		t.Fatalf("kill the daemon: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		state, exists := procState(pid)
		if !exists {
			return // gone from /proc: the server reaped it
		}
		if state == 'Z' {
			// Give the wait goroutine a moment to collect it, then fail.
			if time.Now().After(deadline) {
				t.Fatalf("the pane daemon the server spawned is a zombie (pid %d, state Z): nothing waited on it", pid)
			}
		} else if time.Now().After(deadline) {
			t.Fatalf("pane daemon pid %d is still in /proc in state %q after the kill", pid, state)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
