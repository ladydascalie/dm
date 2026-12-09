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
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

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
	switch mode {
	case "stubborn":
		// A server that ignores the polite close: stdin end and SIGTERM both.
		signal.Ignore(syscall.SIGTERM)
		pid := strconv.Itoa(os.Getpid())
		if err := os.WriteFile(os.Getenv("SIN_MCP_HELPER_PID"), []byte(pid), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, "pid file:", err)
			return 1
		}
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
		// Stay alive until SIGKILL. A bare select would trip the runtime's
		// deadlock detector, so sleep in a loop instead.
		for {
			time.Sleep(time.Hour)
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

// dialMCPHelper opens a fake connection and closes it at the test's end.
func dialMCPHelper(t *testing.T, mode string) (context.Context, MCPClient) {
	t.Helper()
	mcpStdioHome(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	client, err := DialMCPStdio(ctx, mcpHelperServer(t, mode))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return ctx, client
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
	mcpStdioHome(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := mcpHelperServer(t, "timeout")
	s.Timeout = 200 * time.Millisecond
	client, err := DialMCPStdio(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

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
	mcpStdioHome(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := mcpHelperServer(t, "timeout")
	s.Timeout = 10 * time.Second
	client, err := DialMCPStdio(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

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
	mcpStdioHome(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := mcpHelperServer(t, "stubborn")
	s.Env["SIN_MCP_HELPER_PID"] = pidFile
	client, err := DialMCPStdio(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	pid := readMCPHelperPID(t, pidFile)

	start := time.Now()
	if err := client.Close(); err != nil {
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
	mcpStdioHome(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	ctx, cancel := context.WithCancel(context.Background())
	s := mcpHelperServer(t, "stubborn")
	s.Env["SIN_MCP_HELPER_PID"] = pidFile
	client, err := DialMCPStdio(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	pid := readMCPHelperPID(t, pidFile)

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
	mcpStdioHome(t)
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t.Setenv("SIN_MCP_TEST_SECRET", "from-env")
	s := mcpHelperServer(t, "env")
	s.Cwd = dir
	s.Env["SIN_MCP_HELPER_CWD"] = dir
	// A ${VAR} value is interpolated by the dial, not by the test.
	s.Env["SIN_MCP_HELPER_SECRET"] = "${SIN_MCP_TEST_SECRET}"
	client, err := DialMCPStdio(ctx, s)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = client.Close() }()
	if _, err := client.ListTools(ctx); err != nil {
		t.Fatal(err)
	}
}

// readMCPHelperPID waits for the fake's pid file.
func readMCPHelperPID(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		b, err := os.ReadFile(path)
		if err == nil {
			pid, convErr := strconv.Atoi(strings.TrimSpace(string(b)))
			if convErr != nil {
				t.Fatalf("pid file %q: %v", b, convErr)
			}
			return pid
		}
		if time.Now().After(deadline) {
			t.Fatalf("no pid file at %s", path)
		}
		time.Sleep(20 * time.Millisecond)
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
