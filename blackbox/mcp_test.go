package blackbox

// The MCP pool verb end to end, through the real binary: ensure starts one
// detached host, a second ensure is a no-op, stop signals it and removes the
// socket.

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"dm/internal/paths"
)

// mcpHostPIDs lists the processes running `dm mcp serve`, read from /proc. The
// suite already reads /proc for a zombie check, and only /proc can count the
// hosts the verb started without shelling out to pgrep.
func mcpHostPIDs(t *testing.T) []int {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatalf("read /proc: %v", err)
	}
	var pids []int
	for _, e := range entries {
		pid, convErr := strconv.Atoi(e.Name())
		if convErr != nil {
			continue
		}
		b, readErr := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if readErr != nil {
			continue
		}
		args := strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
		// The verb's argv is dm mcp serve -s <session>.
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "mcp" && args[i+1] == "serve" {
				pids = append(pids, pid)
				break
			}
		}
	}
	return pids
}

// TestMCPPoolEnsureTwiceThenStop proves the verb's whole life: one host after
// two ensures, the socket printed both times, and no socket after a stop.
func TestMCPPoolEnsureTwiceThenStop(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.run("new", "-s", "pool")

	// sin's state root for its own log, so nothing lands in the operator's home.
	env := []string{"XDG_STATE_HOME=" + h.stateDir()}
	first, stderr, err := h.tryEnv(env, "mcp", "ensure", "-s", "pool")
	if err != nil {
		t.Fatalf("mcp ensure: %v\nstdout: %s\nstderr: %s", err, first, stderr)
	}
	sock := paths.MCPSockAt(h.stateDir(), "pool")
	if got := strings.TrimSpace(first); got != sock {
		t.Fatalf("ensure printed %q, want the socket %q", got, sock)
	}
	pidPath := filepath.Join(h.stateDir(), "sessions", "pool", "mcp.pid")
	pid := readPID(t, pidPath)

	// The second call is a no-op: same socket, same pid, one host process.
	second, stderr, err := h.tryEnv(env, "mcp", "ensure", "-s", "pool")
	if err != nil {
		t.Fatalf("second mcp ensure: %v\nstderr: %s", err, stderr)
	}
	if got := strings.TrimSpace(second); got != sock {
		t.Fatalf("the second ensure printed %q, want the socket", got)
	}
	if again := readPID(t, pidPath); again != pid {
		t.Fatalf("the second ensure recorded pid %d, want the first host %d", again, pid)
	}
	hosts := mcpHostPIDs(t)
	t.Logf("after two ensures: hosts=%v pid file=%d", hosts, pid)
	if len(hosts) != 1 {
		t.Fatalf("two ensures left %d hosts (%v), want one", len(hosts), hosts)
	}

	// Status reads the host, not a fresh dial: the session has no servers, and
	// the socket is still the one ensure printed.
	status, _, err := h.tryEnv(env, "mcp", "status", "-s", "pool")
	if err != nil {
		t.Fatalf("mcp status: %v\n%s", err, status)
	}
	for _, want := range []string{"session", "pool", "served", "yes", sock} {
		if !strings.Contains(status, want) {
			t.Errorf("status misses %q:\n%s", want, status)
		}
	}
	t.Logf("dm mcp status:\n%s", status)

	out := h.run("mcp", "stop", "-s", "pool")
	if !strings.Contains(out, "stopped") || !strings.Contains(out, strconv.Itoa(pid)) {
		t.Errorf("stop does not name the stop and the pid: %q", out)
	}
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Errorf("the socket %s survived the stop: %v", sock, err)
	}
	if _, err := os.Stat(pidPath); !os.IsNotExist(err) {
		t.Errorf("the pid file survived the stop: %v", err)
	}
	if hosts := mcpHostPIDs(t); len(hosts) != 0 {
		t.Errorf("hosts survived the stop: %v", hosts)
	}

	// A second stop says plainly that there is nothing to stop.
	again := h.run("mcp", "stop", "-s", "pool")
	if !strings.Contains(again, "nothing to stop") {
		t.Errorf("a second stop does not say there was nothing to stop: %q", again)
	}
}
