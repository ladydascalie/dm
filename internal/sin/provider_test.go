package sin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestWireMessageTurnsImagesIntoParts(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(path, []byte{0x89, 'P', 'N', 'G'}, 0o644); err != nil {
		t.Fatal(err)
	}

	raw, err := json.Marshal(wireMessage(Message{Role: "user", Content: "what is this", Images: []string{path}}))
	if err != nil {
		t.Fatal(err)
	}
	wire := string(raw)
	if strings.Contains(wire, "images") {
		t.Fatalf("the local path field reached the wire: %s", wire)
	}
	for _, want := range []string{`"type":"text"`, `"type":"image_url"`, "data:image/png;base64,"} {
		if !strings.Contains(wire, want) {
			t.Fatalf("wire missing %q: %s", want, wire)
		}
	}

	missing, err := json.Marshal(wireMessage(Message{Role: "user", Content: "", Images: []string{filepath.Join(dir, "gone.png")}}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(missing), "missing image") {
		t.Fatalf("a missing image left no word on the wire: %s", missing)
	}

	plain := wireMessage(Message{Role: "assistant", Content: "hi"})
	if plain["content"] != "hi" {
		t.Fatalf("a text message stopped being a string: %v", plain["content"])
	}
}

func TestReadStreamAssemblesText(t *testing.T) {
	body := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"Hel"}}]}`,
		`data: {"choices":[{"delta":{"content":"lo"}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`,
		`data: [DONE]`,
	}, "\n")

	var got strings.Builder
	msg, usage, err := readStream(strings.NewReader(body), StreamSink{Text: func(s string) { got.WriteString(s) }})
	if err != nil {
		t.Fatal(err)
	}
	if msg.Content != "Hello" || got.String() != "Hello" {
		t.Fatalf("content = %q, streamed = %q", msg.Content, got.String())
	}
	if usage == nil || usage.TotalTokens != 12 {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestReadStreamAssemblesToolCalls(t *testing.T) {
	body := strings.Join([]string{
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","function":{"name":"read","arguments":"{\"path\":"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"a.txt\"}"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_b","function":{"name":"bash","arguments":"{\"command\":\"ls\"}"}}]}}]}`,
		`data: [DONE]`,
	}, "\n")

	msg, _, err := readStream(strings.NewReader(body), StreamSink{})
	if err != nil {
		t.Fatal(err)
	}
	if len(msg.ToolCalls) != 2 {
		t.Fatalf("calls = %+v", msg.ToolCalls)
	}
	if msg.ToolCalls[0].Function.Name != "read" || msg.ToolCalls[0].Function.Arguments != `{"path":"a.txt"}` {
		t.Fatalf("first call = %+v", msg.ToolCalls[0])
	}
	if msg.ToolCalls[1].ID != "call_b" {
		t.Fatalf("second call = %+v", msg.ToolCalls[1])
	}
}

func TestReadStreamSurfacesProviderError(t *testing.T) {
	body := `data: {"error":{"code":404,"message":"No endpoints found"}}`
	_, _, err := readStream(strings.NewReader(body), StreamSink{})
	if err == nil || !strings.Contains(err.Error(), "No endpoints found") {
		t.Fatalf("err = %v", err)
	}
}

// streamText is a well formed SSE answer, so a test server can behave like the
// provider without a network.
func streamText(text string, prompt, completion int) string {
	return strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"` + text + `"}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"stop"}],"usage":` + usageJSON(prompt, completion) + `}`,
		`data: [DONE]`,
	}, "\n")
}

// streamCall answers with a tool call, which is what keeps the loop going.
func streamCall(name string, prompt, completion int) string {
	return strings.Join([]string{
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"` + name + `","arguments":"{}"}}]}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}],"usage":` + usageJSON(prompt, completion) + `}`,
		`data: [DONE]`,
	}, "\n")
}

func usageJSON(prompt, completion int) string {
	return fmt.Sprintf(`{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d}`, prompt, completion, prompt+completion)
}

// toolAsk is one tool call a scripted answer asks for.
type toolAsk struct {
	name string
	args string
}

// streamToolCalls answers with the given tool calls in one batch, so a test
// scripts an exact name and argument string without hand-rolling the SSE.
func streamToolCalls(prompt, completion int, calls ...toolAsk) string {
	parts := make([]map[string]any, 0, len(calls))
	for i, c := range calls {
		parts = append(parts, map[string]any{
			"index":    i,
			"id":       "call_" + fmt.Sprint(i+1),
			"function": map[string]any{"name": c.name, "arguments": c.args},
		})
	}
	chunk, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": parts}}},
	})
	if err != nil {
		panic(err)
	}
	return strings.Join([]string{
		"data: " + string(chunk),
		`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}],"usage":` + usageJSON(prompt, completion) + `}`,
		`data: [DONE]`,
	}, "\n")
}

// fastRetries removes the backoff, so the retry test proves the attempts
// without waiting a second for them.
func fastRetries(t *testing.T) {
	t.Helper()
	was := retryDelays
	retryDelays = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { retryDelays = was })
}

// testAgent wires the loop to a server that answers at its address, so a test
// runs the real turn.
func testAgent(t *testing.T, url string) *Agent {
	t.Helper()
	root := t.TempDir()
	log, err := OpenSession(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })

	// The prompt set, the environment and the MCP definition are pinned, so the
	// turn reads nothing from the machine it runs on and dials no real server.
	prompts := Prompts{System: "test system prompt", Fold: "test fold prompt"}
	cfg := Config{Key: "k", Model: "test/model", Workspace: root}
	a := NewAgent(cfg, log, Options{Prompts: &prompts, Env: func(string) string { return "" }, MCP: testMCP()})
	a.client.URL = url
	// The stub serves completions only, so the session pins nothing: no host
	// list describes a stub.
	a.client.Router = nil
	return a
}

func TestTurnReportsTheUserLineFirst(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, streamText("ok", 5, 2))
	}))
	defer srv.Close()

	a := testAgent(t, srv.URL)
	var steps []Turn
	a.Steps = func(s Turn) { steps = append(steps, s) }
	if err := a.Turn(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if len(steps) == 0 || steps[0].Kind != "user" {
		t.Fatalf("steps = %+v, want the user line first", steps)
	}
}

func TestChatRetriesBeforeText(t *testing.T) {
	fastRetries(t)
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) < 3 {
			http.Error(w, `{"error":{"message":"upstream is busy"}}`, http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, streamText("hi", 5, 2))
	}))
	defer srv.Close()

	c := NewClient(Config{Key: "k", Model: "test/model"})
	c.URL = srv.URL

	var got strings.Builder
	msg, usage, err := c.Chat(context.Background(),
		[]Message{{Role: "user", Content: "ping"}}, nil,
		StreamSink{Text: func(s string) { got.WriteString(s) }})
	if err != nil {
		t.Fatal(err)
	}
	if n := attempts.Load(); n != 3 {
		t.Fatalf("attempts = %d, want 3", n)
	}
	if msg.Content != "hi" || got.String() != "hi" {
		t.Fatalf("content = %q, streamed = %q", msg.Content, got.String())
	}
	if usage == nil || usage.TotalTokens != 7 {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestChatDoesNotRetryClientError(t *testing.T) {
	fastRetries(t)
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		http.Error(w, `{"error":{"message":"invalid model id"}}`, http.StatusBadRequest)
	}))
	defer srv.Close()

	c := NewClient(Config{Key: "k", Model: "test/model"})
	c.URL = srv.URL

	_, _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "ping"}}, nil, StreamSink{})
	if err == nil {
		t.Fatal("a 400 was accepted")
	}
	if n := attempts.Load(); n != 1 {
		t.Fatalf("attempts = %d, want 1: a 400 is a verdict, not a blip", n)
	}
	var he *httpError
	if !errors.As(err, &he) || he.status != http.StatusBadRequest {
		t.Fatalf("err = %v", err)
	}
}

// TestTurnOverflowsWithoutFolding proves the harness leaves an over-window
// conversation alone: the provider's refusal is reported with the two ways
// forward, and nothing is summarized behind the operator's back.
func TestTurnOverflowsWithoutFolding(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		http.Error(w, `{"error":{"message":"This model's maximum context length is 8192 tokens"}}`, http.StatusBadRequest)
	}))
	defer srv.Close()

	a := testAgent(t, srv.URL)
	for i := range 10 {
		if err := a.log.append(Message{Role: "user", Content: fmt.Sprintf("message %d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	err := a.Turn(context.Background(), "")
	if err == nil {
		t.Fatal("the refused turn was reported as a success")
	}
	if !strings.Contains(err.Error(), "/fold") || !strings.Contains(err.Error(), "new session") {
		t.Fatalf("err = %v, want the two ways forward named", err)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("calls = %d, want one: a refusal on size is not retried", n)
	}
	if note := a.log.LastNote("compact"); note != "" {
		t.Fatalf("the conversation was folded without being asked: %q", note)
	}
}

func TestTurnStopsAtItsCap(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, streamCall("bogus", 900, 200))
	}))
	defer srv.Close()

	a := testAgent(t, srv.URL)
	a.limit = 1000
	err := a.Turn(context.Background(), "go")
	if err == nil {
		t.Fatal("the turn ran past its cap")
	}
	// Past the cap the gate asks. This harness has no asker, so the turn writes
	// its handoff and closes as truncated: one more call, never a silent abort.
	if !strings.Contains(err.Error(), "1000") || !strings.Contains(err.Error(), "no asker") {
		t.Fatalf("err = %v, want the cap and the missing asker named", err)
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("calls = %d, want 2: the refused turn and its handoff", n)
	}
}

func TestLoadConfigReadsTurnLimit(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "test-key")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("SIN_TURN_LIMIT", "4000")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TurnLimit != 4000 {
		t.Fatalf("TurnLimit = %d, want 4000", cfg.TurnLimit)
	}

	// Zero is the switch: a cap of zero means no cap.
	t.Setenv("SIN_TURN_LIMIT", "0")
	if cfg, err = LoadConfig(); err != nil {
		t.Fatal(err)
	}
	if cfg.TurnLimit != 0 {
		t.Fatalf("TurnLimit = %d, want 0", cfg.TurnLimit)
	}
}

// TestLoadConfigTurnLimitIsOptIn proves the cap derives from nothing: neither
// the default nor a set allowance leaves it on, so only the file or
// SIN_TURN_LIMIT turns it on.
func TestLoadConfigTurnLimitIsOptIn(t *testing.T) {
	seamHome(t, "")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TurnLimit != 0 {
		t.Fatalf("TurnLimit = %d, want 0: the defaults derive no cap", cfg.TurnLimit)
	}

	// An allowance moves, and it derives no cap.
	seamHome(t, "rounds 40\n")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Rounds != 40 {
		t.Fatalf("Rounds = %d, want the file's 40", cfg.Rounds)
	}
	if cfg.TurnLimit != 0 {
		t.Fatalf("TurnLimit = %d, want 0 with an allowance set", cfg.TurnLimit)
	}

	t.Setenv("SIN_ROUNDS", "6")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TurnLimit != 0 {
		t.Fatalf("TurnLimit = %d, want 0 after SIN_ROUNDS", cfg.TurnLimit)
	}

	// SIN_TURN_LIMIT is the switch.
	t.Setenv("SIN_TURN_LIMIT", "4000")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TurnLimit != 4000 {
		t.Fatalf("TurnLimit = %d, want the environment's 4000", cfg.TurnLimit)
	}
}

func TestReadStreamKeepsTheReasoning(t *testing.T) {
	body := strings.Join([]string{
		`data: {"choices":[{"delta":{"reasoning":"weigh "}}]}`,
		`data: {"choices":[{"delta":{"reasoning":"the options"}}]}`,
		`data: {"choices":[{"delta":{"content":"answer"}}]}`,
		`data: [DONE]`,
	}, "\n")

	var thought, text strings.Builder
	msg, _, err := readStream(strings.NewReader(body), StreamSink{
		Text:  func(s string) { text.WriteString(s) },
		Think: func(s string) { thought.WriteString(s) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if msg.Reasoning != "weigh the options" || thought.String() != "weigh the options" {
		t.Fatalf("reasoning = %q, sink = %q", msg.Reasoning, thought.String())
	}
	if msg.Content != "answer" || text.String() != "answer" {
		t.Fatalf("content = %q, sink = %q", msg.Content, text.String())
	}
}

// fakeOrder is a HostOrder a test scripts and counts, so the client's asks are
// visible without a second server.
type fakeOrder struct {
	mu     sync.Mutex
	order  []string
	err    error
	calls  int
	models []string
}

func (f *fakeOrder) Order(_ context.Context, model string) ([]string, []RouteHost, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.models = append(f.models, model)
	return f.order, nil, f.err
}

func (f *fakeOrder) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// wireBody is one recorded request body, decoded.
type wireBody struct {
	Provider *struct {
		Order          []string `json:"order"`
		AllowFallbacks *bool    `json:"allow_fallbacks"`
		MinContext     *int     `json:"min_context"`
	} `json:"provider"`
}

// bodyServer answers completions and records every request body, so a test
// reads what the client actually sent.
type bodyServer struct {
	*httptest.Server
	mu     sync.Mutex
	bodies []string
}

func newBodyServer(t *testing.T, answer func(w http.ResponseWriter)) *bodyServer {
	t.Helper()
	b := &bodyServer{}
	b.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		b.mu.Lock()
		b.bodies = append(b.bodies, string(raw))
		b.mu.Unlock()
		answer(w)
	}))
	t.Cleanup(b.Close)
	return b
}

func (b *bodyServer) sent(t *testing.T, i int) (wireBody, string) {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	if i < 0 || i >= len(b.bodies) {
		t.Fatalf("request %d was never made: %d requests", i, len(b.bodies))
	}
	var w wireBody
	if err := json.Unmarshal([]byte(b.bodies[i]), &w); err != nil {
		t.Fatalf("body %d is not json: %v", i, err)
	}
	return w, b.bodies[i]
}

// stubTransport answers an OpenRouter URL without the network, so a test can
// keep the client's real endpoint and still read the body it sent.
type stubTransport struct {
	mu     sync.Mutex
	bodies []string
	answer string
}

func (s *stubTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	raw, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.bodies = append(s.bodies, string(raw))
	answer := s.answer
	s.mu.Unlock()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(answer)),
		Request:    r,
	}, nil
}

// newStubTransport is a client that never leaves the process, recording the
// bodies it carried.
func newStubTransport(t *testing.T, answer string) *stubTransport {
	t.Helper()
	return &stubTransport{answer: answer}
}

func (s *stubTransport) client() *http.Client { return &http.Client{Transport: s} }

func (s *stubTransport) sent(t *testing.T, i int) (wireBody, string) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if i < 0 || i >= len(s.bodies) {
		t.Fatalf("request %d was never made: %d requests", i, len(s.bodies))
	}
	var w wireBody
	if err := json.Unmarshal([]byte(s.bodies[i]), &w); err != nil {
		t.Fatalf("body %d is not json: %v", i, err)
	}
	return w, s.bodies[i]
}

func streamOK(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprint(w, streamText("hi", 5, 2))
}

// TestChatPinsTheOrder proves the request carries the ranked hosts and no
// context field of its own: OpenRouter refuses min_context as an unknown key.
func TestChatPinsTheOrder(t *testing.T) {
	srv := newBodyServer(t, streamOK)
	c := NewClient(Config{Key: "k", Model: "test/model"})
	c.URL = srv.URL
	c.Router = &fakeOrder{order: []string{"deepinfra", "creek"}}

	var got strings.Builder
	msg, _, err := c.Chat(context.Background(),
		[]Message{{Role: "user", Content: "ping"}}, nil,
		StreamSink{Text: func(s string) { got.WriteString(s) }})
	if err != nil {
		t.Fatal(err)
	}
	if msg.Content != "hi" || got.String() != "hi" {
		t.Fatalf("content = %q, streamed = %q", msg.Content, got.String())
	}

	wire, raw := srv.sent(t, 0)
	if wire.Provider == nil {
		t.Fatalf("the request carried no provider key: %s", raw)
	}
	if strings.Join(wire.Provider.Order, ",") != "deepinfra,creek" {
		t.Fatalf("order = %v, want the router's slugs", wire.Provider.Order)
	}
	if wire.Provider.AllowFallbacks == nil || *wire.Provider.AllowFallbacks {
		t.Fatalf("allow_fallbacks = %v, want false", wire.Provider.AllowFallbacks)
	}
	if wire.Provider.MinContext != nil || strings.Contains(raw, "min_context") {
		t.Fatalf("min_context reached the wire: %s", raw)
	}
}

// TestChatAsksTheRoutePerAttempt proves the order is not resolved once at build
// time: every attempt asks again, so a retry pins the same list a fresh lookup
// names.
func TestChatAsksTheRoutePerAttempt(t *testing.T) {
	fastRetries(t)
	var attempts atomic.Int32
	srv := newBodyServer(t, func(w http.ResponseWriter) {
		if attempts.Add(1) < 3 {
			http.Error(w, `{"error":{"message":"upstream is busy"}}`, http.StatusServiceUnavailable)
			return
		}
		streamOK(w)
	})
	c := NewClient(Config{Key: "k", Model: "test/model"})
	c.URL = srv.URL
	router := &fakeOrder{order: []string{"deepinfra"}}
	c.Router = router

	if _, _, err := c.Chat(context.Background(),
		[]Message{{Role: "user", Content: "ping"}}, nil, StreamSink{}); err != nil {
		t.Fatal(err)
	}
	if n := router.count(); n != 3 {
		t.Fatalf("the router was asked %d times, want once per attempt: 3", n)
	}
	for i := 0; i < 3; i++ {
		wire, raw := srv.sent(t, i)
		if wire.Provider == nil || strings.Join(wire.Provider.Order, ",") != "deepinfra" {
			t.Fatalf("attempt %d carried no pin: %s", i, raw)
		}
	}
	if models := router.models; len(models) != 3 || models[0] != "test/model" {
		t.Fatalf("the router was asked for %v, want the client's model", models)
	}
}

// TestChatFailsOpenNoOrder pins the three ways a request goes out unpinned: no
// router, an empty order, and a lookup that failed. Each still streams.
func TestChatFailsOpenNoOrder(t *testing.T) {
	cases := []struct {
		name   string
		router HostOrder
	}{
		{"no router", nil},
		{"an empty order", &fakeOrder{}},
		{"a failed lookup", &fakeOrder{order: []string{"deepinfra"}, err: errors.New("the host list is unreachable")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newBodyServer(t, streamOK)
			c := NewClient(Config{Key: "k", Model: "test/model"})
			c.URL = srv.URL
			c.Router = tc.router

			var got strings.Builder
			msg, _, err := c.Chat(context.Background(),
				[]Message{{Role: "user", Content: "ping"}}, nil,
				StreamSink{Text: func(s string) { got.WriteString(s) }})
			if err != nil {
				t.Fatalf("the turn did not survive: %v", err)
			}
			if msg.Content != "hi" || got.String() != "hi" {
				t.Fatalf("content = %q, streamed = %q", msg.Content, got.String())
			}
			wire, raw := srv.sent(t, 0)
			if wire.Provider != nil || strings.Contains(raw, "provider") {
				t.Fatalf("a provider key reached the wire: %s", raw)
			}
			if strings.Contains(raw, "min_context") {
				t.Fatalf("min_context reached the wire: %s", raw)
			}
		})
	}
}

// TestChatPinsTheShippedRouterOrder proves the whole path: the shipped Router
// reads an endpoint list, ranks it, and the order it ranks is the one the
// request pins. The client keeps OpenRouter's URL, so the shipped router is the
// one asked, and a transport answers instead of the network.
func TestChatPinsTheShippedRouterOrder(t *testing.T) {
	router, _, _ := newRouteServer(t, routeBody(hostCreek, hostDeepInfra))
	slugs, _, err := router.Order(context.Background(), routeTestModel)
	if err != nil {
		t.Fatal(err)
	}
	if len(slugs) == 0 || slugs[0] != "deepinfra" {
		t.Fatalf("order = %v, want the blend's DeepInfra first", slugs)
	}

	srv := newStubTransport(t, streamText("hi", 5, 2))
	c := NewClient(Config{Key: "k", Model: routeTestModel})
	c.HTTP = srv.client()
	c.Router = router

	if _, _, err := c.Chat(context.Background(),
		[]Message{{Role: "user", Content: "ping"}}, nil, StreamSink{}); err != nil {
		t.Fatal(err)
	}
	wire, raw := srv.sent(t, 0)
	if wire.Provider == nil {
		t.Fatalf("the request carried no provider key: %s", raw)
	}
	if got := strings.Join(wire.Provider.Order, ","); got != strings.Join(slugs, ",") {
		t.Fatalf("pinned %q, want the ranked order %q", got, strings.Join(slugs, ","))
	}
	if wire.Provider.Order[0] != "deepinfra" {
		t.Fatalf("first pinned slug = %q, want deepinfra", wire.Provider.Order[0])
	}
	if wire.Provider.AllowFallbacks == nil || *wire.Provider.AllowFallbacks {
		t.Fatalf("allow_fallbacks = %v, want false", wire.Provider.AllowFallbacks)
	}
	if strings.Contains(raw, "min_context") {
		t.Fatalf("min_context reached the wire: %s", raw)
	}
}

// TestChatFailsOpenBelowEveryHost pins the reviewer's case: every host is short
// of the floor, so the order is empty, the body carries no pin, and the turn
// still streams. A floor nothing clears costs speed, never the turn.
func TestChatFailsOpenBelowEveryHost(t *testing.T) {
	router, _, _ := newRouteServer(t, routeBody(hostCreek, hostDeepInfra))
	router.Floor = 2_000_000
	slugs, rows, err := router.Order(context.Background(), routeTestModel)
	if err != nil {
		t.Fatal(err)
	}
	if len(slugs) != 0 {
		t.Fatalf("order = %v, want nothing over a floor no host holds", slugs)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want both hosts read and none eligible", len(rows))
	}

	srv := newStubTransport(t, streamText("hi", 5, 2))
	c := NewClient(Config{Key: "k", Model: routeTestModel})
	c.HTTP = srv.client()
	c.Router = router

	var got strings.Builder
	msg, _, err := c.Chat(context.Background(),
		[]Message{{Role: "user", Content: "ping"}}, nil,
		StreamSink{Text: func(s string) { got.WriteString(s) }})
	if err != nil {
		t.Fatalf("the turn did not survive a floor nothing clears: %v", err)
	}
	if msg.Content != "hi" || got.String() != "hi" {
		t.Fatalf("content = %q, streamed = %q", msg.Content, got.String())
	}
	if wire, raw := srv.sent(t, 0); wire.Provider != nil {
		t.Fatalf("a pin reached the wire under an empty order: %s", raw)
	}
}

// TestChatLeavesTheOrderToItsOwnEndpoint proves the shipped router is not asked
// for a request sent to another base: its slugs name OpenRouter's hosts and mean
// nothing at a stub or a gateway.
func TestChatLeavesTheOrderToItsOwnEndpoint(t *testing.T) {
	var asks atomic.Int32
	hosts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asks.Add(1)
		fmt.Fprint(w, `{"data":{"endpoints":[]}}`)
	}))
	defer hosts.Close()

	srv := newBodyServer(t, streamOK)
	c := NewClient(Config{Key: "k", Model: "test/model"})
	c.URL = srv.URL
	c.Router = &Router{Key: "k", URL: hosts.URL, Floor: RouteFloorDefault}

	if _, _, err := c.Chat(context.Background(),
		[]Message{{Role: "user", Content: "ping"}}, nil, StreamSink{}); err != nil {
		t.Fatal(err)
	}
	if n := asks.Load(); n != 0 {
		t.Fatalf("the shipped router was asked %d times for a request to another base, want 0", n)
	}
	if wire, raw := srv.sent(t, 0); wire.Provider != nil {
		t.Fatalf("a pin reached a request to another base: %s", raw)
	}
}

// TestNewAgentBuildsOneRouterPerSession proves the loop owns the router and
// shares it, and that a keyless session has none to ask with.
func TestNewAgentBuildsOneRouterPerSession(t *testing.T) {
	newAgent := func(t *testing.T, cfg Config) *Agent {
		t.Helper()
		log, err := OpenSession(t.TempDir(), "route")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = log.Close() })
		cfg.Workspace = t.TempDir()
		prompts := Prompts{System: "system", Fold: "fold"}
		return NewAgent(cfg, log, Options{Prompts: &prompts, Env: func(string) string { return "" }, MCP: testMCP()})
	}

	a := newAgent(t, Config{Key: "k", Model: "test/model", RouteFloor: 250_000})
	r, ok := a.client.Router.(*Router)
	if !ok {
		t.Fatalf("Router = %T, want the shipped one", a.client.Router)
	}
	if r.Key != "k" || r.Floor != 250_000 {
		t.Fatalf("router = %+v, want the session's key and floor", r)
	}

	keyless := newAgent(t, Config{Model: "test/model", RouteFloor: 250_000})
	if keyless.client.Router != nil {
		t.Fatalf("a keyless session built a router: %+v", keyless.client.Router)
	}
}
