package cli

// The MCP pool verb: status reads the tool counts over the host's socket, stop
// signals the recorded pid, and a session nobody serves is said plainly. The
// fake host here answers the wire internal/sin/mcp_pool.go defines.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"dm/internal/paths"
	"dm/internal/pidsig"
	"dm/internal/testutil"
)

// fakeMCPHost is one session's pool as the verb meets it: a socket that answers
// the wire, a nonce file beside it, and the requests it was asked.
type fakeMCPHost struct {
	t     *testing.T
	root  string
	sock  string
	nonce string
	// counts is the tool count each server answers. A server not in the map is
	// refused, so a test can prove the refusal is printed.
	counts map[string]int

	mu       sync.Mutex
	requests []fakeMCPRequest
	conns    []net.Conn
}

// fakeMCPRequest is one request line the fake host read.
type fakeMCPRequest struct {
	Nonce  string `json:"nonce"`
	Server string `json:"server"`
	Method string `json:"method"`
}

// startFakeMCPHost serves one session's pool socket and keeps it until the
// test ends.
func startFakeMCPHost(t *testing.T, session string, counts map[string]int) *fakeMCPHost {
	t.Helper()
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	dir := paths.SessionDirAt(root, session)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("session dir: %v", err)
	}
	h := &fakeMCPHost{
		t:      t,
		root:   root,
		sock:   paths.MCPSockAt(root, session),
		nonce:  "fedcba9876543210fedcba9876543210",
		counts: counts,
	}
	if err := os.WriteFile(filepath.Join(dir, "mcp.nonce"), []byte(h.nonce), 0o600); err != nil {
		t.Fatalf("nonce: %v", err)
	}
	ln, err := net.Listen("unix", h.sock)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go h.serve(ln)
	return h
}

// serve answers one request line at a time on each connection.
func (h *fakeMCPHost) serve(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		h.mu.Lock()
		h.conns = append(h.conns, conn)
		h.mu.Unlock()
		go h.answer(conn)
	}
}

// answer reads every request on one connection and replies.
func (h *fakeMCPHost) answer(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	in := bufio.NewScanner(conn)
	in.Buffer(make([]byte, 64*1024), 1<<20)
	for in.Scan() {
		var req fakeMCPRequest
		if err := json.Unmarshal(in.Bytes(), &req); err != nil {
			return
		}
		h.mu.Lock()
		h.requests = append(h.requests, req)
		h.mu.Unlock()
		reply := h.reply(req)
		line, err := json.Marshal(reply)
		if err != nil {
			return
		}
		if _, err := conn.Write(append(line, '\n')); err != nil {
			return
		}
	}
}

// reply is the host's answer to one request, shaped the way
// internal/sin/mcp_pool.go answers.
func (h *fakeMCPHost) reply(req fakeMCPRequest) map[string]any {
	switch {
	case req.Nonce != h.nonce:
		return map[string]any{"error": "mcp pool: wrong nonce"}
	case req.Method != "tools/list":
		return map[string]any{"error": fmt.Sprintf("mcp pool: method %q is not served", req.Method)}
	}
	n, ok := h.counts[req.Server]
	if !ok {
		return map[string]any{"error": fmt.Sprintf("mcp pool: no server %q", req.Server)}
	}
	tools := make([]map[string]any, 0, n)
	for i := 0; i < n; i++ {
		tools = append(tools, map[string]any{
			"name":        "t" + strconv.Itoa(i),
			"description": "",
			"inputSchema": map[string]any{"type": "object"},
		})
	}
	return map[string]any{"result": map[string]any{"tools": tools}}
}

// asked returns every request the fake host read.
func (h *fakeMCPHost) asked() []fakeMCPRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]fakeMCPRequest(nil), h.requests...)
}

// writeMCPFile points sin's MCP file at a test document and keeps the operator's
// config home out of the run.
func writeMCPFile(t *testing.T, doc string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatalf("mcp file: %v", err)
	}
	t.Setenv("SIN_MCP_CONFIG", path)
}

// mcpTestFile is two servers and one disabled, so the report proves it lists
// the enabled ones only.
const mcpTestFile = `{"mcpServers":{
	"grafana":{"command":"/bin/true"},
	"fake":{"command":"/bin/true"},
	"off":{"command":"/bin/true","enabled":false}
}}`

// TestMCPStatusReadsTheHost proves the counts come from the pool's socket, one
// request per enabled server, carrying the nonce the host published.
func TestMCPStatusReadsTheHost(t *testing.T) {
	host := startFakeMCPHost(t, "main", map[string]int{"grafana": 3, "fake": 2})
	writeMCPFile(t, mcpTestFile)

	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"mcp", "status"}); err != nil {
			t.Fatalf("dm mcp status: %v", err)
		}
	})
	for _, want := range []string{
		"session", "main", "socket", host.sock, "served", "yes",
		"grafana", "3", "fake", "2",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("status misses %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "off") {
		t.Errorf("status lists a disabled server:\n%s", out)
	}
	t.Logf("dm mcp status:\n%s", out)
	asked := host.asked()
	if len(asked) != 2 {
		t.Fatalf("the host was asked %d times, want one per enabled server: %+v", len(asked), asked)
	}
	for _, req := range asked {
		if req.Nonce != host.nonce {
			t.Errorf("status sent nonce %q, want the published one", req.Nonce)
		}
		if req.Method != "tools/list" {
			t.Errorf("status sent method %q, want tools/list", req.Method)
		}
	}
}

// TestMCPStatusPrintsARefusedServer proves one server the host cannot serve is
// a row with its reason, and the other rows still print.
func TestMCPStatusPrintsARefusedServer(t *testing.T) {
	startFakeMCPHost(t, "main", map[string]int{"fake": 1})
	writeMCPFile(t, mcpTestFile)

	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"mcp", "status"}); err != nil {
			t.Fatalf("dm mcp status: %v", err)
		}
	})
	if !strings.Contains(out, `no server "grafana"`) {
		t.Errorf("status does not carry the host's refusal:\n%s", out)
	}
	if !strings.Contains(out, "fake") || !strings.Contains(out, "1") {
		t.Errorf("status dropped the served server:\n%s", out)
	}
}

// TestMCPStatusWithoutAHost proves a session nobody serves still reports the
// session, the socket and the servers, and answers 0 rather than failing.
func TestMCPStatusWithoutAHost(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	writeMCPFile(t, mcpTestFile)

	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"mcp", "status"}); err != nil {
			t.Fatalf("dm mcp status: %v", err)
		}
	})
	if !strings.Contains(out, "served") || !strings.Contains(out, "no") {
		t.Errorf("status does not say the session is not served:\n%s", out)
	}
	for _, want := range []string{"grafana", "fake", "-"} {
		if !strings.Contains(out, want) {
			t.Errorf("status misses %q:\n%s", want, out)
		}
	}
}

// TestMCPStatusJSON proves --json carries the report a script reads.
func TestMCPStatusJSON(t *testing.T) {
	startFakeMCPHost(t, "main", map[string]int{"grafana": 3, "fake": 2})
	writeMCPFile(t, mcpTestFile)

	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"mcp", "status", "--json"}); err != nil {
			t.Fatalf("dm mcp status --json: %v", err)
		}
	})
	var rep mcpStatusReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("status --json is not JSON: %v\n%s", err, out)
	}
	if !rep.Served || rep.Session != "main" {
		t.Fatalf("report = %+v, want served main", rep)
	}
	counts := map[string]int{}
	for _, s := range rep.Servers {
		counts[s.Name] = s.Tools
	}
	if counts["grafana"] != 3 || counts["fake"] != 2 {
		t.Fatalf("counts = %v, want the host's 3 and 2", counts)
	}
}

// TestMCPStopWithoutAHost proves a stop with nothing to stop says so plainly
// and still clears what a killed host left.
func TestMCPStopWithoutAHost(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	dir := paths.SessionDirAt(root, "main")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sock := paths.MCPSockAt(root, "main")
	if err := os.WriteFile(sock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	pidPath := filepath.Join(dir, mcpPIDName)
	if err := os.WriteFile(pidPath, []byte("999999"), 0o600); err != nil {
		t.Fatal(err)
	}

	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"mcp", "stop"}); err != nil {
			t.Fatalf("dm mcp stop: %v", err)
		}
	})
	if !strings.Contains(out, "nothing to stop") {
		t.Errorf("stop does not say there was nothing to stop: %q", out)
	}
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Errorf("stop left the stale socket: %v", err)
	}
	if _, err := os.Stat(pidPath); !os.IsNotExist(err) {
		t.Errorf("stop left the stale pid file: %v", err)
	}
}

// TestMCPStopSignalsTheRecordedPID proves stop signals the pid beside the
// socket, waits for it to go, and removes the socket and the pid file.
func TestMCPStopSignalsTheRecordedPID(t *testing.T) {
	host := startFakeMCPHost(t, "main", nil)
	pidPath := filepath.Join(paths.SessionDirAt(host.root, "main"), mcpPIDName)
	sleep := exec.Command("sleep", "30")
	if err := sleep.Start(); err != nil {
		t.Fatalf("start the stand-in host: %v", err)
	}
	// The pid is captured at Start time: a later reader of the Process would
	// see -1 after a Release.
	pid := sleep.Process.Pid
	// Reap it, the way init reaps a detached host, so a signalled pid really
	// goes instead of lingering as a zombie.
	exited := make(chan struct{})
	go func() {
		_ = sleep.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		_ = pidsig.Signal(pid, syscall.SIGKILL)
		<-exited
	})
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(pid)), 0o600); err != nil {
		t.Fatal(err)
	}

	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"mcp", "stop"}); err != nil {
			t.Fatalf("dm mcp stop: %v", err)
		}
	})
	if !strings.Contains(out, "stopped") || !strings.Contains(out, strconv.Itoa(pid)) {
		t.Errorf("stop does not name the stop and the pid: %q", out)
	}
	<-exited
	if pidsig.Alive(pid) {
		t.Errorf("pid %d still answers after the stop", pid)
	}
	if _, err := os.Stat(host.sock); !os.IsNotExist(err) {
		t.Errorf("stop left the socket: %v", err)
	}
	if _, err := os.Stat(pidPath); !os.IsNotExist(err) {
		t.Errorf("stop left the pid file: %v", err)
	}
}

// TestMCPEnsureRefusesADeadSession proves ensure will not start a host whose
// session's lock nobody holds: that host would answer once and leave.
func TestMCPEnsureRefusesADeadSession(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	writeMCPFile(t, mcpTestFile)
	err := Run([]string{"mcp", "ensure", "-s", "dead"})
	if err == nil || !strings.Contains(err.Error(), "is not live") {
		t.Fatalf("ensure on a dead session = %v, want a liveness refusal", err)
	}
	if _, statErr := os.Stat(paths.MCPSockAt(root, "dead")); !os.IsNotExist(statErr) {
		t.Errorf("ensure started a host for a dead session: %v", statErr)
	}
}

// TestMCPRefusesAnUnknownVerb proves the group names the word it does not know
// instead of parsing it as a flag.
func TestMCPRefusesAnUnknownVerb(t *testing.T) {
	t.Parallel()
	err := Run([]string{"mcp", "bogus"})
	if err == nil || !strings.Contains(err.Error(), `unknown verb "bogus"`) {
		t.Fatalf("dm mcp bogus = %v, want the unknown-verb refusal", err)
	}
}

// TestMCPBarePrintsTheSubcommands proves dm mcp with no word prints the list.
func TestMCPBarePrintsTheSubcommands(t *testing.T) {
	t.Parallel()
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"mcp"}); err != nil {
			t.Fatalf("dm mcp: %v", err)
		}
	})
	for _, want := range []string{"dm mcp serve", "dm mcp ensure", "dm mcp status", "dm mcp stop"} {
		if !strings.Contains(out, want) {
			t.Errorf("dm mcp does not name %q:\n%s", want, out)
		}
	}
}

// TestMCPHostDialFailsFastOnADeadSocket proves the connect to the host has its
// own short bound: a socket file with no listener refuses the connect at once,
// so a status against a dead socket returns without waiting for an answer that
// cannot come.
func TestMCPHostDialFailsFastOnADeadSocket(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	dir := paths.SessionDirAt(root, "main")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mcp.nonce"), []byte("0123456789abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Bind and close without unlinking, so the path stays and nothing answers.
	ln, err := net.Listen("unix", paths.MCPSockAt(root, "main"))
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	if err := ln.Close(); err != nil {
		t.Fatalf("close the listener: %v", err)
	}

	start := time.Now()
	if _, err := dialMCPHost(root, "main"); err == nil {
		t.Fatal("the dial reached a socket nobody serves")
	}
	if took := time.Since(start); took > mcpDialWait {
		t.Fatalf("the dial to a dead socket took %s, want no more than %s", took, mcpDialWait)
	}
}

// TestMCPStatusReportsAnUnansweringHost keeps the probe honest: a socket that
// answers nothing is a row with its reason and a verb that returns, not a hung
// verb.
func TestMCPStatusReportsAnUnansweringHost(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	writeMCPFile(t, `{"mcpServers":{"fake":{"command":"/bin/true"}}}`)
	dir := paths.SessionDirAt(root, "main")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mcp.nonce"), []byte("0123456789abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", paths.MCPSockAt(root, "main"))
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			// A pool that answers nothing: every connection is dropped.
			_ = conn.Close()
		}
	}()
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"mcp", "status"}); err != nil {
			t.Fatalf("dm mcp status: %v", err)
		}
	})
	if !strings.Contains(out, "served") || !strings.Contains(out, "yes") {
		t.Errorf("status does not report the session as served:\n%s", out)
	}
	if !strings.Contains(out, "fake") || !strings.Contains(out, "-") {
		t.Errorf("status does not report the failed server:\n%s", out)
	}
}

// writeMCPConfig writes one sin-mcp.json under a temp home, so a login or a
// logout verb reads only the file the test wrote.
func writeMCPConfig(t *testing.T, body string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("SIN_MCP_CONFIG", "")
	path := filepath.Join(home, ".config", "dm", "sin-mcp.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestMCPLoginRefusesBadServers proves the login verb refuses an unknown name,
// a stdio server and a server with no oauth block, each by name.
func TestMCPLoginRefusesBadServers(t *testing.T) {
	writeMCPConfig(t, `{
  "mcpServers": {
    "stdio": {"command": "npx"},
    "plain": {"url": "https://e.test/mcp"},
    "oauth": {"url": "https://e.test/mcp", "oauth": {"clientId": "ci_1"}}
  }
}`)
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no server named", []string{"mcp", "login"}, "a server name is required"},
		{"unknown server", []string{"mcp", "login", "nope"}, `no server "nope"`},
		{"stdio server", []string{"mcp", "login", "stdio"}, "oauth is HTTP only"},
		{"no oauth block", []string{"mcp", "login", "plain"}, "no oauth block"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := Run(tc.args)
			if err == nil {
				t.Fatalf("dm %v = nil, want a refusal", tc.args)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("refusal %q does not name %q", err, tc.want)
			}
		})
	}
}

// TestMCPLogoutRefusesBadServers proves the logout verb refuses the same two
// servers and an unknown name.
func TestMCPLogoutRefusesBadServers(t *testing.T) {
	writeMCPConfig(t, `{
  "mcpServers": {
    "stdio": {"command": "npx"},
    "plain": {"url": "https://e.test/mcp"}
  }
}`)
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"no server named", []string{"mcp", "logout"}, "a server name is required"},
		{"unknown server", []string{"mcp", "logout", "nope"}, `no server "nope"`},
		{"stdio server", []string{"mcp", "logout", "stdio"}, "oauth is HTTP only"},
		{"no oauth block", []string{"mcp", "logout", "plain"}, "no oauth block"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := Run(tc.args)
			if err == nil {
				t.Fatalf("dm %v = nil, want a refusal", tc.args)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("refusal %q does not name %q", err, tc.want)
			}
		})
	}
}

// TestMCPLogoutWithNothingToRemove proves a logout of a server with no stored
// credential succeeds and says so.
func TestMCPLogoutWithNothingToRemove(t *testing.T) {
	writeMCPConfig(t, `{
  "mcpServers": {
    "stripe": {"url": "https://e.test/mcp", "oauth": {"clientId": "ci_1"}}
  }
}`)
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"mcp", "logout", "stripe"}); err != nil {
			t.Fatalf("dm mcp logout: %v", err)
		}
	})
	if !strings.Contains(out, "nothing to remove") {
		t.Errorf("a logout with no credential did not say so:\n%s", out)
	}
	if !strings.Contains(out, "stripe") {
		t.Errorf("the message does not name the server:\n%s", out)
	}
}

// TestMCPBareListsTheOAuthVerbs proves the bare mcp verb names login and logout
// beside serve, ensure, status and stop.
func TestMCPBareListsTheOAuthVerbs(t *testing.T) {
	t.Parallel()
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"mcp"}); err != nil {
			t.Fatalf("dm mcp: %v", err)
		}
	})
	for _, want := range []string{"dm mcp login", "dm mcp logout"} {
		if !strings.Contains(out, want) {
			t.Errorf("dm mcp does not name %q:\n%s", want, out)
		}
	}
}
