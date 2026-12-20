package sin

// The stdio transport is tested against a fake server that is this same test
// binary: the parent dials itself with -test.run, and the helper test becomes
// the child's main. The child speaks JSON-RPC over its stdin and stdout and
// writes its own pid when the close contract needs to be proved.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
)

// mcpHelperTracked is every helper pid this process observed. TestMain checks
// the list after m.Run, so -count=3 proves the leak over repetitions and not
// only inside one test.
var mcpHelperTracked struct {
	mu   sync.Mutex
	pids []int
}

// TestMain fails the run when any helper survived it, and when any test dialed
// one of the operator's real MCP servers. Each test's cleanup proves its own
// child is gone; this proves the whole process left none and reached no real
// server.
func TestMain(m *testing.M) {
	// The test binary never inherits the operator's dm session: the pool client
	// would reach the operator's own pool and every MCP test would change
	// meaning under it. A test that wants a pool sets DM_SESSION itself. An
	// unset that failed leaves the operator's session in place, so the whole
	// run is wrong and it ends here rather than testing the wrong thing.
	if err := os.Unsetenv("DM_SESSION"); err != nil {
		fmt.Fprintf(os.Stderr, "sin-test-mcp: %v\n", err)
		os.Exit(1)
	}
	// Neither does it read the operator's MCP definition. A nil Options.MCP
	// reads sin's sin-mcp.json, whose servers are real processes with real
	// credentials: one unpinned helper spawned a hundred and fifty mcp-grafana
	// children and the OOM killer took the operator's terminal. SIN_MCP_CONFIG
	// pointed at an empty file means a helper that forgets its own pin finds no
	// server to dial. A test that wants MCP supplies its own servers, which is
	// how every MCP test already works.
	//
	// XDG_CONFIG_HOME is deliberately left alone. Pinning it here did stop a
	// helper reading sin-mcp.json, but it also moved every other reader of that
	// variable: the mise shim then refuses ~/.config/mise/mise.toml as untrusted
	// and errors before node starts, so every code tool test failed with "mise
	// ERROR error parsing config file". One pin, one file, is the whole job.
	//
	// The live tests are the exception, and they say so themselves: SIN_MCP_LIVE
	// and SIN_CODE_LIVE are opt-in, and a run that sets one is the operator
	// asking for the real servers. That run keeps the operator's own file and
	// turns the guard off, because it is about to dial exactly what the guard
	// looks for. No other run reaches a real file.
	live := os.Getenv("SIN_MCP_LIVE") == "1" || os.Getenv("SIN_CODE_LIVE") == "1"
	var pinDir string
	var guard *dialGuard
	if live {
		fmt.Fprintln(os.Stderr, "mcp-pin: live run, the operator's MCP file is readable and the dial guard is off")
	} else {
		var err error
		pinDir, err = os.MkdirTemp("", "sin-test-mcp-")
		if err != nil {
			fmt.Fprintf(os.Stderr, "sin-test-mcp: %v\n", err)
			os.Exit(1)
		}
		empty := filepath.Join(pinDir, "mcp.json")
		if err := os.WriteFile(empty, []byte(`{"mcpServers":{}}`), 0o600); err != nil {
			fmt.Fprintf(os.Stderr, "sin-test-mcp: %v\n", err)
			os.Exit(1)
		}
		_ = os.Setenv(MCPConfigEnv, empty)
		guard = startDialGuard()
	}
	code := m.Run()
	if guard != nil {
		if dialed := guard.stopWatching(); len(dialed) > 0 {
			fmt.Fprintf(os.Stderr, "mcp-pin: a test dialed a real MCP server:\n  %s\n", strings.Join(dialed, "\n  "))
			if code == 0 {
				code = 1
			}
		}
	}
	if survivors := mcpHelperSurvivors(); len(survivors) > 0 {
		fmt.Fprintf(os.Stderr, "helper-reap: helpers survived the run: %v\n", survivors)
		for _, pid := range survivors {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		if code == 0 {
			code = 1
		}
	}
	if pinDir != "" {
		_ = os.RemoveAll(pinDir)
	}
	os.Exit(code)
}

// trackMCPHelperPID records one child, so the run's leak check covers it.
func trackMCPHelperPID(pid int) {
	mcpHelperTracked.mu.Lock()
	defer mcpHelperTracked.mu.Unlock()
	for _, p := range mcpHelperTracked.pids {
		if p == pid {
			return
		}
	}
	mcpHelperTracked.pids = append(mcpHelperTracked.pids, pid)
}

// mcpHelperSurvivors returns the tracked pids that still answer Signal(0).
// A zombie answers too, which is what a parent that never waited leaves.
func mcpHelperSurvivors() []int {
	mcpHelperTracked.mu.Lock()
	defer mcpHelperTracked.mu.Unlock()
	var out []int
	for _, pid := range mcpHelperTracked.pids {
		if mcpHelperAlive(pid) {
			out = append(out, pid)
		}
	}
	return out
}

// mcpHelperAlive reports whether pid still exists. Only ESRCH settles it, so a
// pid this process may not signal still counts as alive.
func mcpHelperAlive(pid int) bool {
	return !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

// mcpHelperGoneWithin polls Signal(0) until pid is gone or wait runs out.
func mcpHelperGoneWithin(pid int, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		if !mcpHelperAlive(pid) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("pid %d still answers after %s", pid, wait)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestMCPStdioHelper is the fake server. It runs only as a child.
func TestMCPStdioHelper(t *testing.T) {
	if os.Getenv("SIN_MCP_HELPER") != "1" {
		t.Skip("helper process only")
	}
	os.Exit(mcpHelperMain())
}

// mcpHelperMain speaks the server side of the protocol and returns the exit
// code. Nothing here uses t: the parent observes the child's bytes and status.
func mcpHelperMain() int {
	mode := os.Getenv("SIN_MCP_HELPER_MODE")
	// The pid is the parent's evidence that the child is gone: write it before
	// anything that could block.
	if path := os.Getenv("SIN_MCP_HELPER_PID"); path != "" {
		if err := os.WriteFile(path, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, "pid file:", err)
			return 1
		}
	}
	switch mode {
	case "stubborn":
		// A server that ignores the polite close: stdin end and SIGTERM both.
		signal.Ignore(syscall.SIGTERM)
	case "stderr":
		fmt.Fprintln(os.Stderr, "helper: starting")
		fmt.Fprintln(os.Stderr, "helper: ready")
	case "env":
		// The parent proves env, an interpolated value and cwd reach the child
		// through the dial.
		wd, err := os.Getwd()
		if err != nil || wd != os.Getenv("SIN_MCP_HELPER_CWD") {
			fmt.Fprintf(os.Stderr, "cwd is %q, want %q\n", wd, os.Getenv("SIN_MCP_HELPER_CWD"))
			return 1
		}
		if os.Getenv("SIN_MCP_HELPER_SECRET") != "from-env" {
			fmt.Fprintf(os.Stderr, "secret is %q, want the interpolated value\n", os.Getenv("SIN_MCP_HELPER_SECRET"))
			return 1
		}
	}

	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 64*1024), 1<<20)
	out := bufio.NewWriter(os.Stdout)
	initialized := false
	// A browser starts with one page, so a lane that owns nothing must not see
	// it in a filtered list.
	pages := &mcpHelperPageState{next: 1, pages: []int64{1}, selected: 1}
	for in.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(in.Bytes(), &req); err != nil {
			fmt.Fprintln(os.Stderr, "bad line:", err)
			return 1
		}
		switch req.Method {
		case "initialize":
			reply(out, req.ID, map[string]any{
				"protocolVersion": mcpProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "fake", "version": "1"},
			})
		case "notifications/initialized":
			initialized = true
			// One server notification, so the log's notification line has a
			// subject.
			writeMessage(out, map[string]any{
				"jsonrpc": "2.0",
				"method":  "notifications/message",
				"params":  map[string]any{"level": "info", "data": "ready"},
			})
		case "tools/list":
			// The order is the proof: tools/list before initialized is an
			// error, and a server that never paged would return one page.
			if !initialized {
				writeMessage(out, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   map[string]any{"code": -32002, "message": "not initialized"},
				})
				continue
			}
			var params struct {
				Cursor string `json:"cursor"`
			}
			if err := json.Unmarshal(req.Params, &params); err != nil {
				fmt.Fprintln(os.Stderr, "list params:", err)
				return 1
			}
			if mode == "toolsurface" {
				reply(out, req.ID, map[string]any{"tools": mcpHelperTools()})
				continue
			}
			if mode == "pages" {
				reply(out, req.ID, map[string]any{"tools": mcpHelperPageTools()})
				continue
			}
			if mode == "timeout" {
				// The two tools a timeout test calls: one that answers and one
				// that never does.
				reply(out, req.ID, map[string]any{"tools": []map[string]any{
					{"name": "echo", "description": "Echo text.", "inputSchema": map[string]any{"type": "object"}},
					{"name": "slow", "description": "Never answers.", "inputSchema": map[string]any{"type": "object"}},
				}})
				continue
			}
			if params.Cursor == "" {
				reply(out, req.ID, map[string]any{
					"tools": []map[string]any{{
						"name":        "one",
						"description": "the first tool",
						"inputSchema": map[string]any{"type": "object"},
					}},
					"nextCursor": "page2",
				})
				continue
			}
			reply(out, req.ID, map[string]any{
				"tools": []map[string]any{{
					"name":        "two",
					"description": "the second tool",
					"inputSchema": map[string]any{"type": "object"},
				}},
			})
		case "tools/call":
			if mode == "pages" {
				if code, done := mcpHelperPageCall(out, req.ID, req.Params, pages); done {
					return code
				}
				continue
			}
			if code, done := mcpHelperCall(out, req.ID, req.Params, mode); done {
				return code
			}
		default:
			writeMessage(out, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]any{"code": -32601, "message": "no such method"},
			})
		}
	}
	if mode == "stubborn" {
		// Ignoring stdin end is the point of this mode, but not forever: the
		// parent may be gone without a signal, so the wait is bounded and the
		// child cannot outlive its test for long. A bare select would trip the
		// runtime's deadlock detector, so sleep in a loop instead.
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}
	}
	return 0
}

// mcpHelperCall answers one tools/call. done reports that the child must exit
// now with the given code.
func mcpHelperCall(out *bufio.Writer, id, raw json.RawMessage, mode string) (code int, done bool) {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		fmt.Fprintln(os.Stderr, "call params:", err)
		return 1, true
	}
	if mode == "stubborn" {
		// The stubborn child never answers a call: it is the timeout and the
		// hard-close path in one.
		return 0, false
	}
	switch params.Name {
	case "echo":
		var args struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(params.Arguments, &args); err != nil {
			reply(out, id, map[string]any{"isError": true, "content": []map[string]any{{"type": "text", "text": err.Error()}}})
			return 0, false
		}
		reply(out, id, map[string]any{"content": []map[string]any{{"type": "text", "text": args.Text}}})
	case "image":
		reply(out, id, map[string]any{"content": []map[string]any{{"type": "image", "mimeType": "image/png", "data": "aGk="}}})
	case "read_thing":
		var args struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(params.Arguments, &args)
		reply(out, id, map[string]any{
			"content": []map[string]any{{"type": "text", "text": "read " + args.ID}},
		})
	case "fail":
		reply(out, id, map[string]any{
			"isError": true,
			"content": []map[string]any{{"type": "text", "text": "the tool refused"}},
		})
	case "slow":
		// The timeout path: no reply at all.
		if mode == "timeout" {
			return 0, false
		}
		reply(out, id, map[string]any{"content": []map[string]any{{"type": "text", "text": "late"}}})
	case "die":
		fmt.Fprintln(os.Stderr, "helper dying mid-request")
		_ = out.Flush()
		// Let the parent's stderr reader take the tail before the pipe closes.
		time.Sleep(100 * time.Millisecond)
		return 3, true
	}
	return 0, false
}

// mcpHelperPageState is the fake browser's page model: the pages it holds and
// the next id it will hand out. The real server never reuses an id, so neither
// does this one.
type mcpHelperPageState struct {
	next     int64
	pages    []int64
	selected int64
}

// mcpHelperPageTools is the surface a page-bearing server lists: the two tools
// that carry the page id space and one that drives a named page.
func mcpHelperPageTools() []map[string]any {
	pageProp := map[string]any{"type": "integer", "description": "Page id."}
	return []map[string]any{
		{"name": "list_pages", "description": "List the pages this browser holds.", "inputSchema": map[string]any{"type": "object"}},
		{"name": "new_page", "description": "Open a new page.", "inputSchema": map[string]any{"type": "object"}},
		{"name": "select_page", "description": "Select one page.", "inputSchema": map[string]any{
			"type":       "object",
			"properties": map[string]any{"pageId": pageProp},
			"required":   []string{"pageId"},
		}},
	}
}

// mcpHelperPageCall answers one page tool. The ids it prints are its own, so a
// test can prove the host rewrites them into a lane's view.
func mcpHelperPageCall(out *bufio.Writer, id, raw json.RawMessage, state *mcpHelperPageState) (code int, done bool) {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		fmt.Fprintln(os.Stderr, "page call params:", err)
		return 1, true
	}
	switch params.Name {
	case "list_pages":
		reply(out, id, map[string]any{"content": []map[string]any{{"type": "text", "text": state.list()}}})
	case "new_page":
		state.next++
		state.pages = append(state.pages, state.next)
		state.selected = state.next
		// The probed server answers new_page with the page list, the new page
		// selected, so the fake does too.
		reply(out, id, map[string]any{"content": []map[string]any{{"type": "text", "text": state.list()}}})
	case "select_page":
		var args struct {
			PageID int64 `json:"pageId"`
		}
		if err := json.Unmarshal(params.Arguments, &args); err != nil {
			reply(out, id, map[string]any{"isError": true, "content": []map[string]any{{"type": "text", "text": "bad pageId"}}})
			break
		}
		if !state.has(args.PageID) {
			reply(out, id, map[string]any{"isError": true, "content": []map[string]any{{"type": "text", "text": fmt.Sprintf("no page %d", args.PageID)}}})
			break
		}
		// The probed server answers a selector with the page list, the chosen
		// page marked, so the fake does too.
		state.selected = args.PageID
		reply(out, id, map[string]any{"content": []map[string]any{{"type": "text", "text": state.list()}}})
	default:
		writeMessage(out, map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"error":   map[string]any{"code": -32601, "message": "no such tool"},
		})
	}
	return 0, false
}

// list renders the fake browser's pages the way the probed server does: a
// header, then one row per page with the selected one marked.
func (s *mcpHelperPageState) list() string {
	var b strings.Builder
	b.WriteString("## Pages\n")
	for _, page := range s.pages {
		selected := ""
		if page == s.selected {
			selected = " [selected]"
		}
		context := ""
		if page != 1 {
			context = " isolatedContext=lane"
		}
		fmt.Fprintf(&b, "%d: about:blank%s%s\n", page, selected, context)
	}
	return b.String()
}

// has reports whether the fake browser holds one page.
func (s *mcpHelperPageState) has(id int64) bool {
	for _, page := range s.pages {
		if page == id {
			return true
		}
	}
	return false
}

// mcpHelperTools is the tool surface a registry build registers: a plain tool,
// a name that needs sanitising, an image and a refusal.
func mcpHelperTools() []map[string]any {
	return []map[string]any{
		{
			"name":        "read_thing",
			"description": "Read a thing.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"id": map[string]any{"type": "string", "description": "Thing id."}},
				"required":   []string{"id"},
			},
		},
		{"name": "weird/name.v2", "description": "A name that needs sanitising.", "inputSchema": map[string]any{"type": "object"}},
		{"name": "image", "description": "Return an image.", "inputSchema": map[string]any{"type": "object"}},
		{"name": "fail", "description": "Always fails.", "inputSchema": map[string]any{"type": "object"}},
	}
}

// reply writes one JSON-RPC result.
func reply(out *bufio.Writer, id json.RawMessage, result any) {
	writeMessage(out, map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

// writeMessage writes one message as one line and flushes it.
func writeMessage(out *bufio.Writer, m map[string]any) {
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	_, _ = out.Write(append(b, '\n'))
	_ = out.Flush()
}

// mcpStdioHome keeps the transport's log in the test's own state dir.
func mcpStdioHome(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
}

// mcpHelperServer is the definition that dials this test binary as a fake
// server in the given mode.
func mcpHelperServer(t *testing.T, mode string) MCPServer {
	t.Helper()
	return MCPServer{
		Name:    "fake",
		Enabled: true,
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestMCPStdioHelper$"},
		Env: map[string]string{
			"SIN_MCP_HELPER":      "1",
			"SIN_MCP_HELPER_MODE": mode,
		},
		Timeout: 2 * time.Second,
	}
}

// mcpHelperConn is one running fake server: the connection, and the pid the
// test needs to prove the child is gone.
type mcpHelperConn struct {
	ctx    context.Context
	client MCPClient
	pid    int
}

// dialMCPHelper dials the fake server in the given mode and registers the
// cleanup that reaps its child. The caller's context ends the connection.
func dialMCPHelper(t *testing.T, mode string) (context.Context, MCPClient) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c := startMCPHelper(t, ctx, mcpHelperServer(t, mode))
	return c.ctx, c.client
}

// startMCPHelper dials the fake server on ctx and hands back its connection and
// pid. t.Cleanup kills and waits for the child whether the test passed, failed
// or never closed the connection, so no helper outlives its test: the
// transport's Close ends stdin, sends SIGTERM to the process group, waits out
// the grace and SIGKILLs, and reapMCPHelper proves the pid is gone afterwards.
func startMCPHelper(t *testing.T, ctx context.Context, s MCPServer) mcpHelperConn {
	t.Helper()
	mcpStdioHome(t)
	if s.Env == nil {
		s.Env = map[string]string{}
	}
	pidFile := filepath.Join(t.TempDir(), "pid")
	s.Env["SIN_MCP_HELPER_PID"] = pidFile
	client, err := DialMCPStdio(ctx, s)
	// The child writes its pid as its first act, so even a failed handshake
	// leaves a pid to reap. The cleanup is registered whatever the outcome: a
	// dial that failed after the process started must still reap its child.
	pid, pidErr := awaitMCPHelperPID(pidFile, 3*time.Second)
	if pidErr == nil {
		trackMCPHelperPID(pid)
	}
	t.Cleanup(func() { reapMCPHelper(t, client, pid) })
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if pidErr != nil {
		t.Fatalf("dial: %v", pidErr)
	}
	return mcpHelperConn{ctx: ctx, client: client, pid: pid}
}

// reapMCPHelper kills and waits for one child, then asserts its pid is gone.
func reapMCPHelper(t *testing.T, client MCPClient, pid int) {
	t.Helper()
	if client != nil {
		// Close is the transport's close contract and it waits: stdin, SIGTERM
		// on the group, the grace, SIGKILL.
		_ = client.Close()
	} else if pid != 0 {
		// No connection to close: end the group the same way Close would.
		_ = syscall.Kill(-pid, syscall.SIGTERM)
	}
	if pid == 0 {
		// No pid was ever written, so there is nothing to poll: Close already
		// waited, and TestMain still fails the run over a tracked survivor.
		return
	}
	err := mcpHelperGoneWithin(pid, 5*time.Second)
	if err != nil {
		// The polite path is spent: kill the group outright and prove it died.
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = syscall.Kill(pid, syscall.SIGKILL)
		err = mcpHelperGoneWithin(pid, 5*time.Second)
	}
	if err != nil {
		// A zombie answers Signal(0) too, so an unreaped child fails here as well.
		t.Errorf("helper pid %d outlived its test: %v", pid, err)
	}
}

// TestMCPStdioHandshakeAndPaging proves initialize, initialized and the paging
// loop: the fake refuses tools/list before initialized and splits the list in
// two pages.
func TestMCPStdioHandshakeAndPaging(t *testing.T) {
	ctx, client := dialMCPHelper(t, "")
	tools, err := client.ListTools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 2 {
		t.Fatalf("tools = %d, want 2 pages of one", len(tools))
	}
	if tools[0].Name != "one" || tools[1].Name != "two" {
		t.Fatalf("tools = %q, %q", tools[0].Name, tools[1].Name)
	}
	if tools[0].Description != "the first tool" {
		t.Errorf("description = %q", tools[0].Description)
	}
	if string(tools[0].Schema) != `{"type":"object"}` {
		t.Errorf("schema = %s", tools[0].Schema)
	}
}

// TestMCPStdioCall proves the arguments object goes as given, the text items
// come back joined by the caller, and an isError result is not an error.
func TestMCPStdioCall(t *testing.T) {
	ctx, client := dialMCPHelper(t, "")
	res, err := client.CallTool(ctx, "echo", json.RawMessage(`{"text":"hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Error("echo answered isError")
	}
	if len(res.Content) != 1 || res.Content[0].Text != "hello" {
		t.Fatalf("content = %+v", res.Content)
	}

	res, err = client.CallTool(ctx, "fail", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Error("fail answered a success")
	}
	if res.Content[0].Text != "the tool refused" {
		t.Errorf("text = %q", res.Content[0].Text)
	}

	res, err = client.CallTool(ctx, "image", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Content[0].Type != "image" || res.Content[0].MIME != "image/png" {
		t.Errorf("image item = %+v", res.Content[0])
	}
}

// TestMCPStdioTimeoutKeepsTheConnection proves a per-request timeout fails one
// call and leaves the connection answering.
func TestMCPStdioTimeoutKeepsTheConnection(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := mcpHelperServer(t, "timeout")
	s.Timeout = 200 * time.Millisecond
	client := startMCPHelper(t, ctx, s).client

	start := time.Now()
	if _, err := client.CallTool(ctx, "slow", nil); err == nil {
		t.Fatal("slow call = nil, want a timeout")
	} else if !strings.Contains(err.Error(), "timed out") {
		t.Errorf("error = %v, want a timeout", err)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("timeout took %s, want the server's 200ms", took)
	}
	// The connection survived: the next call answers.
	res, err := client.CallTool(ctx, "echo", json.RawMessage(`{"text":"alive"}`))
	if err != nil {
		t.Fatalf("call after timeout: %v", err)
	}
	if res.Content[0].Text != "alive" {
		t.Errorf("text = %q", res.Content[0].Text)
	}
}

// TestMCPStdioServerExitFailsPending proves a dying server fails the pending
// call with its stderr tail, and a later call gets the short form: the tail is
// reported once.
func TestMCPStdioServerExitFailsPending(t *testing.T) {
	ctx, client := dialMCPHelper(t, "")
	_, err := client.CallTool(ctx, "die", nil)
	if err == nil {
		t.Fatal("die call = nil, want the death")
	}
	if !strings.Contains(err.Error(), `server "fake" exited`) {
		t.Errorf("error = %v, want the server and the exit", err)
	}
	if !strings.Contains(err.Error(), "helper dying mid-request") {
		t.Errorf("error = %v, want the stderr tail", err)
	}
	_, err = client.ListTools(ctx)
	if err == nil {
		t.Fatal("list after death = nil, want an error")
	}
	if !strings.Contains(err.Error(), "connection closed") {
		t.Errorf("error = %v, want the short closed form", err)
	}
	if strings.Contains(err.Error(), "helper dying") {
		t.Errorf("error = %v repeats the stderr tail", err)
	}
}

// TestMCPStdioEveryPendingRequestFails proves a death reaches more than the
// call that caused it: a second request, still waiting, fails with the same
// death and the same stderr tail.
func TestMCPStdioEveryPendingRequestFails(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := mcpHelperServer(t, "timeout")
	s.Timeout = 10 * time.Second
	client := startMCPHelper(t, ctx, s).client

	slowErr := make(chan error, 1)
	go func() {
		_, err := client.CallTool(ctx, "slow", nil)
		slowErr <- err
	}()
	// Let the fake read the slow call before requesting the death.
	time.Sleep(100 * time.Millisecond)
	if _, err := client.CallTool(ctx, "die", nil); err == nil {
		t.Fatal("die call = nil, want the death")
	}
	select {
	case err := <-slowErr:
		if err == nil {
			t.Fatal("the pending call = nil, want the death")
		}
		if !strings.Contains(err.Error(), "helper dying mid-request") {
			t.Errorf("pending error = %v, want the stderr tail", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pending call never failed")
	}
}

// TestMCPStdioCloseLeavesNoProcess proves the hard close: the fake ignores
// stdin end and SIGTERM, and Close still reaps it.
func TestMCPStdioCloseLeavesNoProcess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := startMCPHelper(t, ctx, mcpHelperServer(t, "stubborn"))
	pid := c.pid

	start := time.Now()
	if err := c.client.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if took := time.Since(start); took < time.Second {
		t.Errorf("close returned in %s, before the SIGTERM grace", took)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("pid %d still answers: %v", pid, err)
	}
}

// TestMCPStdioContextCancelLeavesNoProcess proves an aborted turn closes the
// group even though Close was never called.
func TestMCPStdioContextCancelLeavesNoProcess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c := startMCPHelper(t, ctx, mcpHelperServer(t, "stubborn"))
	pid := c.pid

	cancel()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("pid %d survived the context cancellation", pid)
}

// TestMCPStdioStderrGoesToTheLog proves the child's stderr and its
// notifications land in sin's MCP log, one line each, and not on the UI.
func TestMCPStdioStderrGoesToTheLog(t *testing.T) {
	ctx, client := dialMCPHelper(t, "stderr")
	// A call keeps the parent reading until both pipes have spoken.
	if _, err := client.CallTool(ctx, "echo", json.RawMessage(`{"text":"x"}`)); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(os.Getenv("XDG_STATE_HOME"), "sin", "mcp.log")
	deadline := time.Now().Add(2 * time.Second)
	for {
		b, err := os.ReadFile(logPath)
		text := string(b)
		if err == nil &&
			strings.Contains(text, "[fake] helper: ready") &&
			strings.Contains(text, "[fake] notification notifications/message") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("log %s does not carry the stderr and the notification:\n%s", logPath, text)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestMCPStdioEnvAndCwd proves the definition's env and cwd reach the child:
// the fake exits unless both match.
func TestMCPStdioEnvAndCwd(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t.Setenv("SIN_MCP_TEST_SECRET", "from-env")
	s := mcpHelperServer(t, "env")
	s.Cwd = dir
	s.Env["SIN_MCP_HELPER_CWD"] = dir
	// A ${VAR} value is interpolated by the dial, not by the test.
	s.Env["SIN_MCP_HELPER_SECRET"] = "${SIN_MCP_TEST_SECRET}"
	client := startMCPHelper(t, ctx, s).client
	if _, err := client.ListTools(ctx); err != nil {
		t.Fatal(err)
	}
}

// awaitMCPHelperPID waits for one child's pid file.
func awaitMCPHelperPID(path string, wait time.Duration) (int, error) {
	deadline := time.Now().Add(wait)
	for {
		b, err := os.ReadFile(path)
		if err == nil {
			pid, convErr := strconv.Atoi(strings.TrimSpace(string(b)))
			if convErr != nil {
				return 0, fmt.Errorf("pid file %q: %w", b, convErr)
			}
			return pid, nil
		}
		if time.Now().After(deadline) {
			return 0, fmt.Errorf("no pid file at %s: %w", path, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// readMCPHelperPID waits for the fake's pid file and tracks the child, so the
// run's leak check covers a helper another test file started.
func readMCPHelperPID(t *testing.T, path string) int {
	t.Helper()
	pid, err := awaitMCPHelperPID(path, 3*time.Second)
	if err != nil {
		t.Fatalf("%v", err)
	}
	trackMCPHelperPID(pid)
	return pid
}

// TestMCPStdioHelperExitsWhenStdinCloses is the child's own contract: when its
// stdin ends it leaves, with no signal from anyone. This is what saves a helper
// whose parent test binary died without running a cleanup.
func TestMCPStdioHelperExitsWhenStdinCloses(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	cmd := exec.Command(os.Args[0], "-test.run=^TestMCPStdioHelper$")
	cmd.Env = append(os.Environ(), "SIN_MCP_HELPER=1", "SIN_MCP_HELPER_PID="+pidFile)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	pid := readMCPHelperPID(t, pidFile)
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	if err := stdin.Close(); err != nil {
		t.Fatalf("close stdin: %v", err)
	}
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("helper exit: %v, want a clean exit", err)
		}
	case <-time.After(5 * time.Second):
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		t.Fatal("the helper did not exit when its stdin closed")
	}
	if err := mcpHelperGoneWithin(pid, time.Second); err != nil {
		t.Errorf("pid %d survives its exit: %v", pid, err)
	}
}

// TestMCPStdioLive proves the real grafana command through the client and
// prints the handshake time. It is opt-in: it needs uvx, the network and the
// token in pi's secrets directory.
func TestMCPStdioLive(t *testing.T) {
	if os.Getenv("SIN_MCP_LIVE") != "1" {
		t.Skip("set SIN_MCP_LIVE=1 to prove a real stdio server")
	}
	m, err := LoadMCP()
	if err != nil {
		t.Fatal(err)
	}
	s, ok := findMCPServer(m.Servers, "grafana")
	if !ok {
		t.Fatal("the file defines no grafana server")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	start := time.Now()
	client, err := DialMCPStdio(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	handshake := time.Since(start)
	tools, err := client.ListTools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	t.Logf("grafana handshake %s, %d tools", handshake.Round(time.Millisecond), len(tools))
	if len(tools) == 0 {
		t.Fatal("grafana listed no tools")
	}
}
