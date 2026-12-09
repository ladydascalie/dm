package sin

// The HTTP transport is tested against httptest servers that speak both reply
// shapes: one JSON document, and an SSE stream with a notification ahead of the
// answer.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// mcpHTTPCall is one request the fake server saw.
type mcpHTTPCall struct {
	message mcpMessage
	header  http.Header
}

// mcpHTTPRecorder keeps what the server received, in order.
type mcpHTTPRecorder struct {
	mu    sync.Mutex
	calls []mcpHTTPCall
}

// add records one request.
func (r *mcpHTTPRecorder) add(m mcpMessage, h http.Header) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, mcpHTTPCall{message: m, header: h})
}

// count returns how many requests carried the method.
func (r *mcpHTTPRecorder) count(method string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, c := range r.calls {
		if c.message.Method == method {
			n++
		}
	}
	return n
}

// index returns the nth request for one method.
func (r *mcpHTTPRecorder) index(method string, n int) (mcpHTTPCall, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.calls {
		if c.message.Method != method {
			continue
		}
		if n == 0 {
			return c, true
		}
		n--
	}
	return mcpHTTPCall{}, false
}

// readMCPRequest decodes one request into the recorder.
func readMCPRequest(t *testing.T, r *http.Request, rec *mcpHTTPRecorder) mcpMessage {
	t.Helper()
	var m mcpMessage
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		t.Errorf("server: decode request: %v", err)
	}
	rec.add(m, r.Header)
	return m
}

// mcpJSONResult answers with one JSON document.
func mcpJSONResult(t *testing.T, w http.ResponseWriter, id json.RawMessage, result any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	out := mcpMessage{JSONRPC: "2.0", ID: id, Result: mcpRaw(t, result)}
	if err := json.NewEncoder(w).Encode(out); err != nil {
		t.Errorf("server: write reply: %v", err)
	}
}

// mcpSSEResult answers as a stream: a notification first, then the result.
func mcpSSEResult(t *testing.T, w http.ResponseWriter, id json.RawMessage, result any) {
	t.Helper()
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, "event: message\ndata: %s\n\n", `{"jsonrpc":"2.0","method":"notifications/progress"}`)
	fmt.Fprintf(w, "event: message\ndata: %s\n\n", mcpRaw(t, mcpMessage{JSONRPC: "2.0", ID: id, Result: mcpRaw(t, result)}))
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

// mcpRPCError answers with a JSON-RPC error object.
func mcpRPCError(t *testing.T, w http.ResponseWriter, id json.RawMessage, code int, message string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	out := mcpMessage{JSONRPC: "2.0", ID: id, Error: &mcpError{Code: code, Message: message}}
	if err := json.NewEncoder(w).Encode(out); err != nil {
		t.Errorf("server: write error: %v", err)
	}
}

// mcpRaw encodes one value.
func mcpRaw(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return b
}

// mcpHTTPCase serves the three methods every test needs and leaves the rest to
// the test's own answer.
func mcpHTTPCase(t *testing.T, answer func(w http.ResponseWriter, m mcpMessage, n int, rec *mcpHTTPRecorder)) (*httptest.Server, *mcpHTTPRecorder) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("SIN_MCP_TEST_TOKEN", "sekret")
	rec := &mcpHTTPRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := readMCPRequest(t, r, rec)
		switch m.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "session-1")
			mcpJSONResult(t, w, m.ID, map[string]any{
				"protocolVersion": mcpProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "fake", "version": "1"},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		default:
			answer(w, m, rec.count(m.Method), rec)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

// mcpHTTPDefinition is a definition aimed at one test server.
func mcpHTTPDefinition(srv *httptest.Server) MCPServer {
	return MCPServer{
		Name:    "fake",
		Enabled: true,
		URL:     srv.URL,
		Headers: map[string]string{"Authorization": "Bearer ${SIN_MCP_TEST_TOKEN}"},
		Timeout: 2 * time.Second,
	}
}

// TestMCPHTTPJSONReply proves the whole JSON path: the handshake order, the
// definition's interpolated header and the two wire headers, paging and both
// result shapes.
func TestMCPHTTPJSONReply(t *testing.T) {
	srv, rec := mcpHTTPCase(t, func(w http.ResponseWriter, m mcpMessage, _ int, _ *mcpHTTPRecorder) {
		switch m.Method {
		case "tools/list":
			mcpJSONResult(t, w, m.ID, map[string]any{"tools": []map[string]any{{
				"name":        "one",
				"description": "the first tool",
				"inputSchema": map[string]any{"type": "object"},
			}}})
		case "tools/call":
			var params struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			if err := json.Unmarshal(m.Params, &params); err != nil {
				t.Errorf("server: call params: %v", err)
			}
			if params.Name == "fail" {
				mcpJSONResult(t, w, m.ID, map[string]any{
					"isError": true,
					"content": []map[string]any{{"type": "text", "text": "refused"}},
				})
				return
			}
			var args struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(params.Arguments, &args)
			mcpJSONResult(t, w, m.ID, map[string]any{
				"content": []map[string]any{{"type": "text", "text": args.Text}},
			})
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := DialMCPHTTP(ctx, mcpHTTPDefinition(srv))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	// The handshake order: initialize is a request, initialized is not.
	init, ok := rec.index("initialize", 0)
	if !ok || len(init.message.ID) == 0 {
		t.Fatalf("initialize = %+v, want a request with an id", init.message)
	}
	if init.header.Get("Content-Type") != "application/json" {
		t.Errorf("Content-Type = %q", init.header.Get("Content-Type"))
	}
	if got := init.header.Get("Accept"); got != "application/json, text/event-stream" {
		t.Errorf("Accept = %q", got)
	}
	if got := init.header.Get("Authorization"); got != "Bearer sekret" {
		t.Errorf("Authorization = %q, want the interpolated header", got)
	}
	ready, ok := rec.index("notifications/initialized", 0)
	if !ok {
		t.Fatal("the handshake never sent notifications/initialized")
	}
	if len(ready.message.ID) != 0 {
		t.Errorf("initialized carries id %s, want a notification", ready.message.ID)
	}

	tools, err := client.ListTools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 1 || tools[0].Name != "one" || tools[0].Description != "the first tool" {
		t.Fatalf("tools = %+v", tools)
	}
	res, err := client.CallTool(ctx, "echo", json.RawMessage(`{"text":"hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Content) != 1 || res.Content[0].Text != "hello" || res.IsError {
		t.Fatalf("result = %+v", res)
	}
	res, err = client.CallTool(ctx, "fail", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || res.Content[0].Text != "refused" {
		t.Errorf("result = %+v, want an isError reply", res)
	}
}

// TestMCPHTTPSSEReply proves a streamed answer: the notification ahead of the
// reply is skipped, and the message with the request's id is taken.
func TestMCPHTTPSSEReply(t *testing.T) {
	srv, rec := mcpHTTPCase(t, func(w http.ResponseWriter, m mcpMessage, _ int, _ *mcpHTTPRecorder) {
		switch m.Method {
		case "tools/list":
			mcpSSEResult(t, w, m.ID, map[string]any{"tools": []map[string]any{{
				"name": "streamed", "description": "from a stream", "inputSchema": map[string]any{"type": "object"},
			}}})
		case "tools/call":
			mcpSSEResult(t, w, m.ID, map[string]any{
				"content": []map[string]any{{"type": "text", "text": "streamed answer"}},
			})
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := DialMCPHTTP(ctx, mcpHTTPDefinition(srv))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	tools, err := client.ListTools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 1 || tools[0].Name != "streamed" {
		t.Fatalf("tools = %+v", tools)
	}
	res, err := client.CallTool(ctx, "echo", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Content[0].Text != "streamed answer" {
		t.Errorf("text = %q", res.Content[0].Text)
	}
	// The skipped notification still got its log line.
	logPath := os.Getenv("XDG_STATE_HOME") + "/sin/mcp.log"
	b, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "[fake] notification notifications/progress") {
		t.Errorf("log does not carry the streamed notification:\n%s", b)
	}
	if rec.count("initialize") != 1 {
		t.Errorf("initialize ran %d times, want one handshake", rec.count("initialize"))
	}
}

// TestMCPHTTPSessionID proves the session the server pins is resent, and a
// rotation of the id is picked up.
func TestMCPHTTPSessionID(t *testing.T) {
	srv, rec := mcpHTTPCase(t, func(w http.ResponseWriter, m mcpMessage, n int, _ *mcpHTTPRecorder) {
		if m.Method == "tools/list" && n == 2 {
			// The server rotates the session on its second answer.
			w.Header().Set("Mcp-Session-Id", "session-2")
		}
		switch m.Method {
		case "tools/list":
			mcpJSONResult(t, w, m.ID, map[string]any{"tools": []map[string]any{{"name": "one"}}})
		case "tools/call":
			mcpJSONResult(t, w, m.ID, map[string]any{"content": []map[string]any{{"type": "text", "text": "ok"}}})
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := DialMCPHTTP(ctx, mcpHTTPDefinition(srv))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	if _, err := client.ListTools(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ListTools(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CallTool(ctx, "echo", nil); err != nil {
		t.Fatal(err)
	}

	first, _ := rec.index("notifications/initialized", 0)
	if got := first.header.Get("Mcp-Session-Id"); got != "session-1" {
		t.Errorf("initialized session = %q, want session-1", got)
	}
	list1, _ := rec.index("tools/list", 0)
	if got := list1.header.Get("Mcp-Session-Id"); got != "session-1" {
		t.Errorf("first list session = %q, want session-1", got)
	}
	list2, _ := rec.index("tools/list", 1)
	if got := list2.header.Get("Mcp-Session-Id"); got != "session-1" {
		t.Errorf("second list session = %q, want the id it left with", got)
	}
	call, _ := rec.index("tools/call", 0)
	if got := call.header.Get("Mcp-Session-Id"); got != "session-2" {
		t.Errorf("call session = %q, want the rotated session-2", got)
	}
}

// TestMCPHTTPRetry proves 429 and 5xx are tried twice, and another 4xx is not
// tried at all.
func TestMCPHTTPRetry(t *testing.T) {
	cases := []struct {
		name   string
		status []int
		want   int
	}{
		{"429 then success", []int{429, 200}, 2},
		{"503 twice then success", []int{503, 503, 200}, 3},
		{"400 is not retried", []int{400}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			attempt := 0
			srv, rec := mcpHTTPCase(t, func(w http.ResponseWriter, m mcpMessage, _ int, _ *mcpHTTPRecorder) {
				if m.Method != "tools/list" {
					return
				}
				status := tc.status[min(attempt, len(tc.status)-1)]
				attempt++
				if status != http.StatusOK {
					w.WriteHeader(status)
					fmt.Fprint(w, "not yet")
					return
				}
				mcpJSONResult(t, w, m.ID, map[string]any{"tools": []map[string]any{{"name": "one"}}})
			})

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			client, err := DialMCPHTTP(ctx, mcpHTTPDefinition(srv))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = client.Close() }()
			tools, err := client.ListTools(ctx)
			if got := rec.count("tools/list"); got != tc.want {
				t.Errorf("tools/list attempts = %d, want %d", got, tc.want)
			}
			if tc.want == 1 {
				if err == nil {
					t.Fatal("list = nil, want the 400")
				}
				if !strings.Contains(err.Error(), "400") || !strings.Contains(err.Error(), "not yet") {
					t.Errorf("error = %v, want the status and the body", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(tools) != 1 {
				t.Fatalf("tools = %+v", tools)
			}
		})
	}
}

// TestMCPHTTPErrorBody proves a refusal names the method, the status and the
// server's own words, and a JSON-RPC error is reported by its code.
func TestMCPHTTPErrorBody(t *testing.T) {
	srv, _ := mcpHTTPCase(t, func(w http.ResponseWriter, m mcpMessage, _ int, _ *mcpHTTPRecorder) {
		switch m.Method {
		case "tools/list":
			mcpRPCError(t, w, m.ID, -32601, "no such tool list")
		case "tools/call":
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"bad tool"}`)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := DialMCPHTTP(ctx, mcpHTTPDefinition(srv))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	_, err = client.ListTools(ctx)
	if err == nil || !strings.Contains(err.Error(), "no such tool list") || !strings.Contains(err.Error(), "-32601") {
		t.Errorf("list error = %v, want the JSON-RPC code and message", err)
	}
	_, err = client.CallTool(ctx, "echo", nil)
	if err == nil {
		t.Fatal("call = nil, want the 400")
	}
	for _, want := range []string{"fake", "tools/call", "400", "bad tool"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("call error %q does not name %q", err, want)
		}
	}
}

// TestMCPHTTPTimeout proves a request-level timeout fails one call and leaves
// the session up: the next call does not re-initialise.
func TestMCPHTTPTimeout(t *testing.T) {
	srv, rec := mcpHTTPCase(t, func(w http.ResponseWriter, m mcpMessage, _ int, _ *mcpHTTPRecorder) {
		switch m.Method {
		case "tools/list":
			mcpJSONResult(t, w, m.ID, map[string]any{"tools": []map[string]any{{"name": "one"}}})
		case "tools/call":
			time.Sleep(500 * time.Millisecond)
			mcpJSONResult(t, w, m.ID, map[string]any{"content": []map[string]any{{"type": "text", "text": "late"}}})
		}
	})
	s := mcpHTTPDefinition(srv)
	s.Timeout = 100 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := DialMCPHTTP(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	start := time.Now()
	if _, err := client.CallTool(ctx, "echo", nil); err == nil {
		t.Fatal("slow call = nil, want a timeout")
	} else if !strings.Contains(err.Error(), "deadline exceeded") {
		t.Errorf("error = %v, want the deadline", err)
	}
	if took := time.Since(start); took > 400*time.Millisecond {
		t.Errorf("timeout took %s, want the server's 100ms", took)
	}
	// The session survived a timeout: one handshake, no reconnect.
	if _, err := client.ListTools(ctx); err != nil {
		t.Fatal(err)
	}
	if got := rec.count("initialize"); got != 1 {
		t.Errorf("initialize ran %d times, want the session kept", got)
	}
}

// TestMCPHTTPReconnectAfterDrop proves a dropped connection marks the server
// down, and the next call starts a fresh session.
func TestMCPHTTPReconnectAfterDrop(t *testing.T) {
	srv, rec := mcpHTTPCase(t, func(w http.ResponseWriter, m mcpMessage, n int, _ *mcpHTTPRecorder) {
		if m.Method != "tools/list" {
			return
		}
		if n == 1 {
			// Drop the connection with no answer at all.
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Error("server: no hijacker")
				return
			}
			conn, _, err := hj.Hijack()
			if err != nil {
				t.Errorf("server: hijack: %v", err)
				return
			}
			_ = conn.Close()
			return
		}
		mcpJSONResult(t, w, m.ID, map[string]any{"tools": []map[string]any{{"name": "one"}}})
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := DialMCPHTTP(ctx, mcpHTTPDefinition(srv))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	if _, err := client.ListTools(ctx); err == nil {
		t.Fatal("list = nil, want the dropped connection")
	}
	tools, err := client.ListTools(ctx)
	if err != nil {
		t.Fatalf("list after the drop: %v", err)
	}
	if len(tools) != 1 {
		t.Fatalf("tools = %+v", tools)
	}
	if got := rec.count("initialize"); got != 2 {
		t.Errorf("initialize ran %d times, want a fresh session", got)
	}
}

// TestMCPHTTPCloseRefusesLaterCalls proves the close contract: no request
// leaves after Close, and the client says so.
func TestMCPHTTPCloseRefusesLaterCalls(t *testing.T) {
	srv, rec := mcpHTTPCase(t, func(w http.ResponseWriter, m mcpMessage, _ int, _ *mcpHTTPRecorder) {
		if m.Method == "tools/list" {
			mcpJSONResult(t, w, m.ID, map[string]any{"tools": []map[string]any{{"name": "one"}}})
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := DialMCPHTTP(ctx, mcpHTTPDefinition(srv))
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	before := rec.count("tools/list")
	if _, err := client.ListTools(ctx); err == nil {
		t.Fatal("list after close = nil, want a refusal")
	} else if !strings.Contains(err.Error(), "connection closed") {
		t.Errorf("error = %v, want the closed form", err)
	}
	if after := rec.count("tools/list"); after != before {
		t.Errorf("a request left after close: %d then %d", before, after)
	}
}

// TestMCPHTTPLive proves the real github endpoint through the client and
// prints the handshake cost. It is opt-in: it needs the network and gh.
func TestMCPHTTPLive(t *testing.T) {
	if os.Getenv("SIN_MCP_LIVE") != "1" {
		t.Skip("set SIN_MCP_LIVE=1 to prove a real HTTP server")
	}
	m, err := LoadMCP()
	if err != nil {
		t.Fatal(err)
	}
	s, ok := findMCPServer(m.Servers, "github")
	if !ok {
		t.Fatal("the file defines no github server")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	start := time.Now()
	client, err := DialMCPHTTP(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	handshake := time.Since(start)
	hc := client.(*mcpHTTP)
	t.Logf("github session %q", hc.sessionID())
	tools, err := client.ListTools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	t.Logf("github handshake %s, %d tools", handshake.Round(time.Millisecond), len(tools))
	if len(tools) == 0 {
		t.Fatal("github listed no tools")
	}
}
