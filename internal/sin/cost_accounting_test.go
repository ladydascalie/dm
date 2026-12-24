package sin

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// noUsageAnswer is a complete SSE answer carrying no usage object at all: the
// shape a llama-server sends when it does not measure tokens.
func noUsageAnswer(text string) string {
	return strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"` + text + `"}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		`data: [DONE]`,
	}, "\n")
}

// hasUsageUnknown reports whether the log holds a usage-unknown marker.
func hasUsageUnknown(recs []Record) bool {
	for _, r := range recs {
		if r.Kind == "usage-unknown" {
			return true
		}
	}
	return false
}

// TestCustomNoUsageTurnRendersCostNotReported proves defect 1: a custom turn
// whose stream carries no usage at all renders "cost not reported" on the
// session, turn and model rows instead of $0.00000.
func TestCustomNoUsageTurnRendersCostNotReported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, noUsageAnswer("ok"))
	}))
	defer srv.Close()

	log, err := OpenSession(t.TempDir(), "nousage-render")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	prompts := Prompts{System: "s", Fold: "f"}
	a := NewAgent(Config{Model: "m", ProviderURL: srv.URL, Workspace: t.TempDir()}, log, Options{
		Prompts: &prompts, Env: func(string) string { return "" }, MCP: testMCP(),
	})
	if err := a.Turn(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}

	recs := log.Transcript()
	if !hasUsageUnknown(recs) {
		t.Fatalf("a no-usage custom call wrote no marker record: %+v", recs)
	}

	var b bytes.Buffer
	BuildStats(recs).Render(&b, "nousage-render")
	out := b.String()
	if strings.Contains(out, "$0.00000") {
		t.Fatalf("a no-usage custom turn billed $0.00000:\n%s", out)
	}
	if n := strings.Count(out, "cost not reported"); n < 3 {
		t.Fatalf("want cost not reported on session, turn and model rows, got %d:\n%s", n, out)
	}
}

// mixedAnswerServer answers call 0 with a tool call and an explicit zero cost,
// then every later call with an answer carrying no usage at all.
type mixedAnswerServer struct {
	*httptest.Server
	mu    sync.Mutex
	calls int
}

func newMixedAnswerServer(t *testing.T) *mixedAnswerServer {
	t.Helper()
	s := &mixedAnswerServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		n := s.calls
		s.calls++
		s.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 0 {
			fmt.Fprint(w, strings.Join([]string{
				`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"bash","arguments":"{\"command\":\"true\"}"}}]}}]}`,
				`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"cost":0}}`,
				`data: [DONE]`,
			}, "\n"))
			return
		}
		fmt.Fprint(w, noUsageAnswer("done"))
	}))
	t.Cleanup(s.Close)
	return s
}

// TestMixedZeroAndNoUsageTurnCostUnknown proves defect 2: a turn with one call
// that reported an explicit zero and one call that reported no usage is unknown
// in the span, the meters and stats. A turn whose only call reported an explicit
// zero stays a known zero everywhere.
func TestMixedZeroAndNoUsageTurnCostUnknown(t *testing.T) {
	srv := newMixedAnswerServer(t)

	f := newFakeTracer()
	log, err := OpenSession(t.TempDir(), "mixed")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	prompts := Prompts{System: "s", Fold: "f"}
	a := NewAgent(Config{Model: "m", ProviderURL: srv.URL, Workspace: t.TempDir()}, log, Options{
		Prompts: &prompts, Env: func(string) string { return "" }, MCP: testMCP(), Trace: f,
	})
	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	recs := log.Transcript()
	if !hasUsageUnknown(recs) {
		t.Fatalf("the no-usage call wrote no marker record: %+v", recs)
	}

	// Span: the turn's aggregate cost is unknown, so sin.cost is omitted.
	if _, ok := f.root(t).attrs[attrCost]; ok {
		t.Fatal("a mixed turn span carried sin.cost")
	}

	// Meter: both the session and the turn say cost not reported.
	meter := MeterLine(recs, 0)
	if !strings.Contains(meter, "cost not reported") {
		t.Fatalf("MeterLine = %q, want cost not reported", meter)
	}
	if strings.Contains(meter, "$0.00000") {
		t.Fatalf("MeterLine = %q, billed a false zero", meter)
	}
	if turn := TurnMeter(recs, 0, 0); !strings.Contains(turn, "cost not reported") {
		t.Fatalf("TurnMeter = %q, want the turn's cost not reported", turn)
	}

	// Stats: the session and turn rows say cost not reported. The one model row
	// whose call reported an explicit zero keeps its genuine $0.00000.
	var b bytes.Buffer
	BuildStats(recs).Render(&b, "mixed")
	out := b.String()
	if !strings.Contains(out, "10 in / 5 out · cost not reported") {
		t.Fatalf("session row lost the unknown cost:\n%s", out)
	}
	if !strings.Contains(out, "turn 1 · ") || !strings.Contains(out, "· cost not reported") {
		t.Fatalf("turn row lost the unknown cost:\n%s", out)
	}
	if n := strings.Count(out, "cost not reported"); n < 3 {
		t.Fatalf("want cost not reported on session, turn and no-usage model row, got %d:\n%s", n, out)
	}

	// Control: an explicit zero with no unknown call stays a known zero.
	zeroOnly := []Record{
		{Kind: "msg", TS: "2026-12-24T00:00:00Z", Msg: &Message{Role: "user", Content: "go"}},
		{Kind: "msg", TS: "2026-12-24T00:00:01Z", Msg: &Message{Role: "assistant", Content: "ok"}},
		{Kind: "usage", TS: "2026-12-24T00:00:01Z", Usage: &Usage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15, Cost: 0}},
	}
	if got := MeterLine(zeroOnly, 0); !strings.Contains(got, "$0.00000") || strings.Contains(got, "cost not reported") {
		t.Fatalf("explicit zero MeterLine = %q, want a known zero", got)
	}
	if got := TurnMeter(zeroOnly, 0, 0); !strings.Contains(got, "$0.00000") {
		t.Fatalf("explicit zero TurnMeter = %q, want a known zero", got)
	}
	var zb bytes.Buffer
	BuildStats(zeroOnly).Render(&zb, "zero")
	if !strings.Contains(zb.String(), "$0.00000") || strings.Contains(zb.String(), "cost not reported") {
		t.Fatalf("explicit zero stats:\n%s", zb.String())
	}
}
