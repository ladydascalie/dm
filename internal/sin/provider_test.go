package sin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

	// The prompt set and the environment are pinned, so the turn reads nothing
	// from the machine it runs on.
	prompts := Prompts{System: "test system prompt", Fold: "test fold prompt"}
	cfg := Config{Key: "k", Model: "test/model", Workspace: root}
	a := NewAgent(cfg, log, Options{Prompts: &prompts, Env: func(string) string { return "" }})
	a.client.URL = url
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
