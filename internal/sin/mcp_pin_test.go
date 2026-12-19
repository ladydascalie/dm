package sin

// Every test in this package pins its MCP definition, so a test run never dials
// the operator's real servers. sin-mcp.json names processes that cost seconds
// and gigabytes: one unpinned helper spawned 150 mcp-grafana and 152
// chrome-devtools-mcp children and 24.5 GB of RSS, and the OOM killer took the
// operator's terminal.
//
// Two things hold that line. TestMain points the config directory at an empty
// temp dir and unsets the MCP override, so a helper that forgets its pin
// reaches no real file. The dialGuard below watches the children of this test
// process for the real servers' names, so a helper that finds a way around the
// first net still fails the run instead of spawning a fleet.

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// testMCP is the pinned MCP definition a test agent carries: a file that is not
// sin's own and no servers. A test that wants MCP tools supplies its own
// servers, as the MCP tests do.
func testMCP() *MCPConfig {
	return &MCPConfig{File: "mcp.json", Servers: nil}
}

// realServerNames are the operator's own servers, matched against a child's
// command line. They are the two that the unpinned run spawned by the hundred,
// and they are names no test helper of this package answers to.
var realServerNames = []string{"mcp-grafana", "mcp_grafana", "chrome-devtools-mcp"}

// dialGuard samples this process's children while the run is in progress and
// records every one whose command line names a real server.
//
// It samples rather than counting at the end because a dial that is closed by
// its own cleanup leaves no trace by the time m.Run returns: the children that
// did the damage were transient. A sample every dialGuardInterval is far finer
// than the seconds a real server takes to start, so a dial cannot slip between
// two looks.
type dialGuard struct {
	stop chan struct{}
	done chan struct{}

	mu    sync.Mutex
	spawn []string
}

// dialGuardInterval is how often the guard looks. A real MCP server takes
// hundreds of milliseconds to start and the handshake after it takes longer,
// so a look every 25ms cannot miss one.
const dialGuardInterval = 25 * time.Millisecond

// startDialGuard begins watching this process's children.
func startDialGuard() *dialGuard {
	g := &dialGuard{stop: make(chan struct{}), done: make(chan struct{})}
	go g.watch()
	return g
}

func (g *dialGuard) watch() {
	defer close(g.done)
	ticker := time.NewTicker(dialGuardInterval)
	defer ticker.Stop()
	for {
		select {
		case <-g.stop:
			return
		case <-ticker.C:
			g.sample()
		}
	}
}

// sample records any descendant of this process whose command line names a real
// server. A process that cannot be read is skipped: the guard must never fail
// the run for a race with one that exited.
//
// It walks the subtree and not only the direct children, because the real dial
// is the grandchild: `npx` and `uvx` are what the definition names, and the
// server they start is their child.
func (g *dialGuard) sample() {
	for _, pid := range descendants(os.Getpid()) {
		cmdline, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
		if err != nil {
			continue
		}
		line := strings.ReplaceAll(string(cmdline), "\x00", " ")
		if !namesRealServer(line) {
			continue
		}
		g.record(fmt.Sprintf("pid %d: %s", pid, strings.TrimSpace(line)))
	}
}

// record keeps one row per distinct child, so a long-lived one is not counted
// once per sample.
func (g *dialGuard) record(row string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, have := range g.spawn {
		if have == row {
			return
		}
	}
	g.spawn = append(g.spawn, row)
}

// namesRealServer reports whether a child's command line names one of the
// operator's real servers. The command line is the whole signal: a dial of a
// real server puts its name there, and no helper of this package does.
func namesRealServer(cmdline string) bool {
	for _, name := range realServerNames {
		if strings.Contains(cmdline, name) {
			return true
		}
	}
	return false
}

// stopWatching ends the sampling and returns every real server child it saw.
func (g *dialGuard) stopWatching() []string {
	close(g.stop)
	<-g.done
	return g.seen()
}

// seen is every real server child recorded so far, while the watch still runs.
func (g *dialGuard) seen() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.spawn...)
}

// descendants is every process below pid, at any depth.
func descendants(pid int) []int {
	var out []int
	queue := []int{pid}
	seen := map[int]bool{pid: true}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		for _, child := range childPIDs(next) {
			if seen[child] {
				continue
			}
			seen[child] = true
			out = append(out, child)
			queue = append(queue, child)
		}
	}
	return out
}

// childPIDs is every process whose parent is pid.
//
// The kernel's own children file answers in one read where a /proc sweep costs
// a readdir and a stat per process on the machine. The sweep is the fallback
// for a kernel built without it, so the guard works either way and the cheap
// path is the one that runs here.
func childPIDs(pid int) []int {
	if out, ok := childrenFile(pid); ok {
		return out
	}
	return childrenSweep(pid)
}

// childrenFile reads /proc/<pid>/task/<tid>/children, a space separated list of
// this process's children. ok is false when the kernel does not offer it.
func childrenFile(pid int) ([]int, bool) {
	// The children file is per task, so every thread is read: a dial started by
	// a non-main thread still names this process as its parent.
	tasks, err := os.ReadDir("/proc/" + strconv.Itoa(pid) + "/task")
	if err != nil {
		return nil, false
	}
	var out []int
	for _, t := range tasks {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/task/" + t.Name() + "/children")
		if err != nil {
			return nil, false
		}
		for _, field := range strings.Fields(string(b)) {
			if n, err := strconv.Atoi(field); err == nil {
				out = append(out, n)
			}
		}
	}
	return out, true
}

// childrenSweep is every process whose parent is pid, read from a /proc walk.
// It is the fallback for a kernel with no children file.
func childrenSweep(pid int) []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var out []int
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		n, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		// The stat line is "pid (comm) state ppid ...", and comm may hold
		// spaces and parentheses, so the ppid is read after the last ")".
		text := string(stat)
		cut := strings.LastIndex(text, ")")
		if cut < 0 {
			continue
		}
		fields := strings.Fields(text[cut+1:])
		if len(fields) < 2 {
			continue
		}
		ppid, err := strconv.Atoi(fields[1])
		if err != nil || ppid != pid {
			continue
		}
		out = append(out, n)
	}
	return out
}

// TestDialGuardSeesAChild proves the sampling half of the guard: it finds a
// child of this process and reads that child's own command line. Without this a
// clean run would prove only that the watch never looked.
//
// The child is a plain sleep, so this test names no real server and the run's
// own guard stays quiet.
func TestDialGuardSeesAChild(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "sleep 5")
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start a child: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	var found bool
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !found {
		for _, pid := range childPIDs(os.Getpid()) {
			if pid != cmd.Process.Pid {
				continue
			}
			cmdline, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
			if err != nil {
				continue
			}
			if strings.Contains(strings.ReplaceAll(string(cmdline), "\x00", " "), "sleep 5") {
				found = true
			}
		}
		if !found {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if !found {
		t.Errorf("childPIDs did not find the child this test started (pid %d)", cmd.Process.Pid)
	}
}

// TestNamesRealServer proves the matching half of the guard: it catches the
// command lines the unpinned run actually produced, and it passes over a
// test's own children.
func TestNamesRealServer(t *testing.T) {
	dialed := []string{
		// The two the incident spawned, as the process list showed them.
		"npm exec chrome-devtools-mcp@1.10.1 --isolated --executablePath=/usr/bin/chromium",
		"chrome-devtools-mcp",
		"/home/b/.local/share/mise/installs/uv/0.13.15/uv-x86_64-unknown-linux-gnu/uv tool uvx mcp-grafana --disable-write",
		"/home/b/.cache/uv/archive-v0/0ujT1ecgaxQI-h_6/lib/python3.12/site-packages/mcp_grafana/bin/mcp-grafana --disable-write",
	}
	for _, line := range dialed {
		if !namesRealServer(line) {
			t.Errorf("namesRealServer(%q) = false, want true: that is a real server dial", line)
		}
	}
	quiet := []string{
		// A test's own children: the helper process of this very package, and a
		// shell standing in for nothing.
		"/tmp/go-build1234/b001/sin.test -test.run TestMCPHelperProcess -test.v=true",
		"/bin/sh -c sleep 5",
		"sleep 5",
		"",
	}
	for _, line := range quiet {
		if namesRealServer(line) {
			t.Errorf("namesRealServer(%q) = true, want false: that is no real server", line)
		}
	}
}
