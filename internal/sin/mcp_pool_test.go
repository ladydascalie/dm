package sin

// The pool host is tested the way a pane meets it: one unix socket, one JSON
// line each way, and the fake server internal/sin/mcp_stdio_test.go already
// provides. Every test that starts a server reads its pid, so TestMain fails
// the run when the host leaves one behind.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"dm/internal/paths"
	"dm/internal/pidsig"
)

// mcpPoolServers builds the fake server blocks a pool test dials, one pid file
// each, so the test can name the process a server ended up as.
func mcpPoolServers(t *testing.T, modes map[string]string) (map[string]map[string]any, map[string]string) {
	t.Helper()
	dir := t.TempDir()
	servers := make(map[string]map[string]any, len(modes))
	pids := make(map[string]string, len(modes))
	for name, mode := range modes {
		pid := filepath.Join(dir, name+".pid")
		servers[name] = map[string]any{
			"command": os.Args[0],
			"args":    []string{"-test.run=^TestMCPStdioHelper$"},
			"env": map[string]string{
				"SIN_MCP_HELPER":      "1",
				"SIN_MCP_HELPER_MODE": mode,
				"SIN_MCP_HELPER_PID":  pid,
			},
			"timeout": 5,
		}
		pids[name] = pid
	}
	return servers, pids
}

// poolHarness is one host in the test process: the session it serves, the
// socket it listens on, and the one place its stop is awaited.
type poolHarness struct {
	t       *testing.T
	pool    *MCPPool
	root    string
	session string
	sock    string
	lock    *paths.SessionLock
	cancel  context.CancelFunc
	stopped chan error
	once    sync.Once
	err     error
}

// startMCPPool writes the test's MCP file, takes the session lock the dm server
// holds, and serves one host. The test's environment is its own state root and
// config home, so nothing here reads or writes the operator's.
func startMCPPool(t *testing.T, session string, servers map[string]map[string]any) *poolHarness {
	t.Helper()
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cfgDir := t.TempDir()
	cfg, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err != nil {
		t.Fatalf("mcp file: %v", err)
	}
	cfgPath := filepath.Join(cfgDir, "mcp.json")
	if err := os.WriteFile(cfgPath, cfg, 0o600); err != nil {
		t.Fatalf("mcp file: %v", err)
	}
	t.Setenv("SIN_MCP_CONFIG", cfgPath)

	dir := paths.SessionDirAt(root, session)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("session dir: %v", err)
	}
	lock, err := paths.LockSession(root, session)
	if err != nil {
		t.Fatalf("lock: %v", err)
	}
	t.Cleanup(func() { _ = lock.Release() })

	pool, err := NewMCPPool(session)
	if err != nil {
		t.Fatalf("host: %v", err)
	}
	// A test cannot wait a session's poll interval for every answer, and it
	// takes the lock before the host starts, so no grace is needed.
	pool.poll = 20 * time.Millisecond
	pool.grace = 0

	ctx, cancel := context.WithCancel(context.Background())
	h := &poolHarness{
		t:       t,
		pool:    pool,
		root:    root,
		session: session,
		sock:    pool.Socket(),
		lock:    lock,
		cancel:  cancel,
		stopped: make(chan error, 1),
	}
	go func() { h.stopped <- pool.Run(ctx) }()
	t.Cleanup(func() {
		h.cancel()
		if err := h.exited(10 * time.Second); err != nil {
			t.Errorf("pool: %v", err)
		}
	})

	deadline := time.Now().Add(5 * time.Second)
	for {
		_, sockErr := os.Stat(h.sock)
		_, nonceErr := MCPPoolNonceAt(root, session)
		if sockErr == nil && nonceErr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the pool never served %s: sock %v, nonce %v", h.sock, sockErr, nonceErr)
		}
		time.Sleep(5 * time.Millisecond)
	}
	return h
}

// exited returns the host's own stop, and waits up to wait for it.
func (h *poolHarness) exited(wait time.Duration) error {
	h.once.Do(func() {
		select {
		case h.err = <-h.stopped:
		case <-time.After(wait):
			h.err = fmt.Errorf("the pool did not stop within %s", wait)
		}
	})
	return h.err
}

// stop ends the host and returns its own error.
func (h *poolHarness) stop() error {
	h.cancel()
	return h.exited(10 * time.Second)
}

// dials reports how many clients the host opened onto one server.
func (h *poolHarness) dials(name string) int {
	s := h.pool.servers[name]
	if s == nil {
		h.t.Fatalf("no server %q in the host", name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dials
}

// poolConn is one socket client: one connection, one request line out, one
// reply line in.
type poolConn struct {
	t      *testing.T
	conn   net.Conn
	reader *bufio.Reader
	nonce  string
}

// dial opens one client connection, reading the nonce the host published.
func (h *poolHarness) dial() *poolConn {
	h.t.Helper()
	nonce, err := MCPPoolNonceAt(h.root, h.session)
	if err != nil {
		h.t.Fatalf("nonce: %v", err)
	}
	conn, err := net.Dial("unix", h.sock)
	if err != nil {
		h.t.Fatalf("dial %s: %v", h.sock, err)
	}
	h.t.Cleanup(func() { _ = conn.Close() })
	return &poolConn{t: h.t, conn: conn, reader: bufio.NewReader(conn), nonce: nonce}
}

// request sends one request line and returns the reply's result or its error.
func (c *poolConn) request(server, method string, params any) (json.RawMessage, string) {
	c.t.Helper()
	var raw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			c.t.Fatalf("params: %v", err)
		}
		raw = b
	}
	line, err := json.Marshal(mcpPoolRequest{Nonce: c.nonce, Server: server, Method: method, Params: raw})
	if err != nil {
		c.t.Fatalf("request: %v", err)
	}
	if _, err := c.conn.Write(append(line, '\n')); err != nil {
		c.t.Fatalf("write: %v", err)
	}
	replyLine, err := readBoundedLine(c.reader, mcpPoolFrameCap)
	if err != nil {
		c.t.Fatalf("read: %v", err)
	}
	var reply mcpPoolReply
	if err := json.Unmarshal(replyLine, &reply); err != nil {
		c.t.Fatalf("reply %q: %v", replyLine, err)
	}
	return reply.Result, reply.Error
}

// listTools asks one server for its tools and decodes the result with the same
// page shape the transports decode, which is the wire's own proof.
func (c *poolConn) listTools(server string) ([]MCPTool, error) {
	raw, msg := c.request(server, mcpPoolListTools, nil)
	if msg != "" {
		return nil, errors.New(msg)
	}
	var page mcpToolsPage
	if err := json.Unmarshal(raw, &page); err != nil {
		return nil, fmt.Errorf("tools result %s: %w", raw, err)
	}
	return page.tools(), nil
}

// callTool asks one server for one tool call and decodes the result with the
// same call shape the transports decode.
func (c *poolConn) callTool(server, tool, args string) (MCPResult, error) {
	params := map[string]any{"name": tool, "arguments": json.RawMessage(args)}
	raw, msg := c.request(server, mcpPoolCallTool, params)
	if msg != "" {
		return MCPResult{}, errors.New(msg)
	}
	var res mcpCallShape
	if err := json.Unmarshal(raw, &res); err != nil {
		return MCPResult{}, fmt.Errorf("call result %s: %w", raw, err)
	}
	return res.result(), nil
}

// TestMCPPoolTwoClientsShareOneServer is the unit's claim: two socket clients
// over one server cost one dial and one process, and a client that disconnects
// leaves the server held.
func TestMCPPoolTwoClientsShareOneServer(t *testing.T) {
	servers, pids := mcpPoolServers(t, map[string]string{"fake": ""})
	h := startMCPPool(t, "pool-two-clients", servers)

	first := h.dial()
	tools, err := first.listTools("fake")
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 2 {
		t.Fatalf("tools = %d, want the helper's two pages of one", len(tools))
	}
	firstPID := readMCPHelperPID(t, pids["fake"])

	second := h.dial()
	res, err := second.callTool("fake", "echo", `{"text":"hello"}`)
	if err != nil {
		t.Fatalf("second client's call: %v", err)
	}
	if len(res.Content) != 1 || res.Content[0].Text != "hello" {
		t.Fatalf("content = %+v", res.Content)
	}
	if got := h.dials("fake"); got != 1 {
		t.Errorf("dials = %d over two clients, want 1", got)
	}
	if now := readMCPHelperPID(t, pids["fake"]); now != firstPID {
		t.Errorf("server pid %d became %d: two clients started two servers", firstPID, now)
	}

	// A client that goes away costs the server nothing.
	if err := first.conn.Close(); err != nil {
		t.Fatalf("close the first client: %v", err)
	}
	if _, err := second.listTools("fake"); err != nil {
		t.Fatalf("the second client after the first went: %v", err)
	}
	if got := h.dials("fake"); got != 1 {
		t.Errorf("dials = %d after a disconnect, want the held server", got)
	}
}

// TestMCPPoolCallReachesNamedServer proves a request reaches only the server it
// names, and that a refusal names the server and leaves the connection alive.
func TestMCPPoolCallReachesNamedServer(t *testing.T) {
	servers, pids := mcpPoolServers(t, map[string]string{"fake": "", "surface": "toolsurface"})
	h := startMCPPool(t, "pool-named", servers)
	c := h.dial()

	tools, err := c.listTools("fake")
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 2 {
		t.Fatalf("fake tools = %d, want 2", len(tools))
	}
	if _, err := os.Stat(pids["surface"]); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the surface server started for a request that named fake: %v", err)
	}
	if got := h.dials("surface"); got != 0 {
		t.Errorf("dials onto surface = %d, want 0", got)
	}

	// The other server answers with its own four tools, so the answer came from
	// it and not from the server already held.
	more, err := c.listTools("surface")
	if err != nil {
		t.Fatal(err)
	}
	if len(more) != 4 {
		t.Fatalf("surface tools = %d, want 4", len(more))
	}
	if got := h.dials("surface"); got != 1 {
		t.Errorf("dials onto surface = %d, want 1", got)
	}
	readMCPHelperPID(t, pids["surface"])

	// A name the file does not define is a refusal, not a wedge.
	if _, msg := c.request("nobody", mcpPoolListTools, nil); !strings.Contains(msg, `no server "nobody"`) {
		t.Fatalf("error = %q, want a refusal that names the server", msg)
	}
	if _, err := c.listTools("fake"); err != nil {
		t.Fatalf("the connection after a refusal: %v", err)
	}

	// The nonce is the proof that a request is the session's own.
	bad := h.dial()
	bad.nonce = "not-the-nonce"
	if _, msg := bad.request("fake", mcpPoolListTools, nil); !strings.Contains(msg, "wrong nonce") {
		t.Fatalf("error = %q, want a nonce refusal", msg)
	}
}

// TestMCPPoolRedialsDeadServer proves a server whose process died is re-dialed
// on the next request, so a death costs a call and never the session.
func TestMCPPoolRedialsDeadServer(t *testing.T) {
	servers, pids := mcpPoolServers(t, map[string]string{"fake": ""})
	h := startMCPPool(t, "pool-redial", servers)
	c := h.dial()

	if _, err := c.callTool("fake", "echo", `{"text":"before"}`); err != nil {
		t.Fatal(err)
	}
	firstPID := readMCPHelperPID(t, pids["fake"])

	// A crash, with no notice to the host: the process goes, the socket stays.
	if err := pidsig.SignalGroup(firstPID, syscall.SIGKILL); err != nil {
		t.Fatalf("kill: %v", err)
	}
	if err := mcpHelperGoneWithin(firstPID, 5*time.Second); err != nil {
		t.Fatalf("the server did not die: %v", err)
	}

	// A request that finds the death still reports it; the host dials again on
	// the request that follows, so this asks until it gets its answer.
	deadline := time.Now().Add(5 * time.Second)
	var res MCPResult
	for {
		var err error
		res, err = c.callTool("fake", "echo", `{"text":"after"}`)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("call after a death: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(res.Content) != 1 || res.Content[0].Text != "after" {
		t.Fatalf("content = %+v", res.Content)
	}
	secondPID := readMCPHelperPID(t, pids["fake"])
	if secondPID == firstPID {
		t.Fatalf("server pid is still %d, want a new process", firstPID)
	}
	if got := h.dials("fake"); got != 2 {
		t.Errorf("dials = %d after one death, want 2", got)
	}
}

// TestMCPPoolRemovesSocketOnExit proves the host's own stop leaves no socket,
// no nonce and no server process.
func TestMCPPoolRemovesSocketOnExit(t *testing.T) {
	servers, pids := mcpPoolServers(t, map[string]string{"fake": ""})
	h := startMCPPool(t, "pool-exit", servers)
	c := h.dial()
	if _, err := c.listTools("fake"); err != nil {
		t.Fatal(err)
	}
	pid := readMCPHelperPID(t, pids["fake"])

	if err := h.stop(); err != nil {
		t.Fatalf("run: %v", err)
	}
	if _, err := os.Stat(h.sock); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the socket %s survived the exit: %v", h.sock, err)
	}
	if _, err := MCPPoolNonceAt(h.root, h.session); err == nil {
		t.Error("the nonce survived the exit")
	}
	if err := mcpHelperGoneWithin(pid, 5*time.Second); err != nil {
		t.Errorf("the server outlived the host: %v", err)
	}
}

// TestMCPPoolStopsOnSIGTERM proves a stop signal is a clean stop: the socket,
// the nonce and the server all go. The test takes the signal here first, so the
// disposition is never the default one when the host is told to stop.
func TestMCPPoolStopsOnSIGTERM(t *testing.T) {
	servers, pids := mcpPoolServers(t, map[string]string{"fake": ""})
	guard := make(chan os.Signal, 1)
	signal.Notify(guard, syscall.SIGTERM)
	t.Cleanup(func() { signal.Stop(guard) })

	h := startMCPPool(t, "pool-sigterm", servers)
	c := h.dial()
	if _, err := c.listTools("fake"); err != nil {
		t.Fatal(err)
	}
	pid := readMCPHelperPID(t, pids["fake"])

	if err := pidsig.Signal(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatalf("signal: %v", err)
	}
	select {
	case <-guard:
	case <-time.After(5 * time.Second):
		t.Fatal("the signal never reached the test process")
	}
	if err := h.exited(10 * time.Second); err != nil {
		t.Fatalf("the pool did not stop on SIGTERM: %v", err)
	}
	if _, err := os.Stat(h.sock); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the socket %s survived the signal: %v", h.sock, err)
	}
	if err := mcpHelperGoneWithin(pid, 5*time.Second); err != nil {
		t.Errorf("the server outlived the signal: %v", err)
	}
}

// TestMCPPoolStopsWhenSessionLockGoes proves the session's lock is the host's
// life: when the dm session releases it, the host stops and takes the socket
// and the servers with it.
func TestMCPPoolStopsWhenSessionLockGoes(t *testing.T) {
	servers, pids := mcpPoolServers(t, map[string]string{"fake": ""})
	h := startMCPPool(t, "pool-lock", servers)
	c := h.dial()
	if _, err := c.listTools("fake"); err != nil {
		t.Fatal(err)
	}
	pid := readMCPHelperPID(t, pids["fake"])

	if err := h.lock.Release(); err != nil {
		t.Fatalf("release the session lock: %v", err)
	}
	if err := h.exited(10 * time.Second); err != nil {
		t.Fatalf("the pool did not exit with its session: %v", err)
	}
	if _, err := os.Stat(h.sock); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the socket %s survived the session: %v", h.sock, err)
	}
	if err := mcpHelperGoneWithin(pid, 5*time.Second); err != nil {
		t.Errorf("the server outlived its session: %v", err)
	}
}
