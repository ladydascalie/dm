package blackbox

// The MCP pool verb end to end, through the real binary: ensure starts one
// detached host, a second ensure is a no-op, stop signals it and removes the
// socket.

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"dm/internal/paths"
)

// mcpHostPIDs lists the processes serving root's pool as `dm mcp serve`, read
// from /proc. The suite already reads /proc for a zombie check, and only /proc
// can count the hosts the verb started without shelling out to pgrep.
//
// A host is counted only when its argv carries the verb and its environment
// names root. Ensure starts the host with the caller's environment, so the
// host carries DM_STATE and XDG_STATE_HOME for the root it serves. An
// operator's own pool on the same machine serves a different root, so it is
// another session's host and is not counted.
func mcpHostPIDs(t *testing.T, root string) []int {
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
		dir := filepath.Join("/proc", e.Name())
		args, argsErr := mcpProcessArgs(dir)
		if argsErr != nil || !mcpServeArgv(args) {
			continue
		}
		env, envErr := os.ReadFile(filepath.Join(dir, "environ"))
		if envErr != nil {
			continue
		}
		if mcpEnvNamesRoot(env, root) {
			pids = append(pids, pid)
		}
	}
	return pids
}

// mcpProcessArgs reads one process's argv from /proc.
func mcpProcessArgs(dir string) ([]string, error) {
	b, err := os.ReadFile(filepath.Join(dir, "cmdline"))
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimRight(string(b), "\x00"), "\x00"), nil
}

// mcpServeArgv reports whether args carry the pool verb, so a process that
// merely inherited the harness environment is not mistaken for a host. The
// verb's argv is dm mcp serve -s <session>.
func mcpServeArgv(args []string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "mcp" && args[i+1] == "serve" {
			return true
		}
	}
	return false
}

// mcpEnvNamesRoot reports whether a process environment names root. A value
// equal to root or under it is this harness's, never another session's.
func mcpEnvNamesRoot(env []byte, root string) bool {
	for _, entry := range strings.Split(string(env), "\x00") {
		_, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if value == root || strings.HasPrefix(value, root+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

// startForeignMCPHost runs another session's pool: a second harness with its
// own state root, one live session and one real host. That is what an
// operator's own `dm mcp serve` looks like from this test, and the count must
// not name it. It returns that host's pid, so the test can prove the argv-only
// matcher would have counted it.
func startForeignMCPHost(t *testing.T) int {
	t.Helper()
	foreign := newHarness(t)
	foreign.run("new", "-s", "pool")
	env := []string{"XDG_STATE_HOME=" + foreign.stateDir()}
	if _, stderr, err := foreign.tryEnv(env, "mcp", "ensure", "-s", "pool"); err != nil {
		t.Fatalf("start the foreign host: %v\n%s", err, stderr)
	}
	return readPID(t, filepath.Join(foreign.stateDir(), "sessions", "pool", "mcp.pid"))
}

// TestMCPPoolEnsureTwiceThenStop proves the verb's whole life: one host after
// two ensures, the socket printed both times, and no socket after a stop.
func TestMCPPoolEnsureTwiceThenStop(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.run("new", "-s", "pool")

	// Another session's host runs for the whole test, so the count has to
	// ignore a stranger. The argv-only matcher would count this one.
	foreign := startForeignMCPHost(t)
	foreignArgs, err := mcpProcessArgs(filepath.Join("/proc", strconv.Itoa(foreign)))
	if err != nil {
		t.Fatalf("read the foreign host's argv: %v", err)
	}
	if !mcpServeArgv(foreignArgs) {
		t.Fatalf("the foreign host does not look like a pool host: %q", foreignArgs)
	}
	if err := syscall.Kill(foreign, 0); err != nil {
		t.Fatalf("the foreign host is not running: %v", err)
	}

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
	hosts := mcpHostPIDs(t, h.stateDir())
	t.Logf("after two ensures: hosts=%v pid file=%d", hosts, pid)
	if len(hosts) != 1 {
		t.Fatalf("two ensures left %d hosts (%v), want one", len(hosts), hosts)
	}
	if hosts[0] != pid {
		t.Fatalf("the count named pid %d, want the recorded host %d", hosts[0], pid)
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
	if hosts := mcpHostPIDs(t, h.stateDir()); len(hosts) != 0 {
		t.Errorf("hosts survived the stop: %v", hosts)
	}
	// The stranger was never this harness's, so the stop left it running.
	if err := syscall.Kill(foreign, 0); err != nil {
		t.Errorf("the stop took the foreign host: %v", err)
	}

	// A second stop says plainly that there is nothing to stop.
	again := h.run("mcp", "stop", "-s", "pool")
	if !strings.Contains(again, "nothing to stop") {
		t.Errorf("a second stop does not say there was nothing to stop: %q", again)
	}
}
