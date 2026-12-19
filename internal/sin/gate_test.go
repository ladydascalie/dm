package sin

// The turn gate: the allowance is spent, the harness asks one question, and the
// operator's answer decides whether the loop carries on or the turn hands off.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// stubAsker answers from a script, one answer or error per call, and keeps
// every request so a test can read the question the harness asked.
type stubAsker struct {
	mu       sync.Mutex
	answers  []string
	errs     []error
	requests []AskRequest
	calls    int
}

func (s *stubAsker) Ask(_ context.Context, req AskRequest) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.calls
	s.calls++
	s.requests = append(s.requests, req)
	if i < len(s.errs) && s.errs[i] != nil {
		return "", s.errs[i]
	}
	if i < len(s.answers) {
		return s.answers[i], nil
	}
	return "pending: the operator has not answered.", nil
}

// answerServer serves one prepared answer per request, in order, and records
// each request body. A loop that runs past the script keeps getting the last
// answer, so a test fails on what it asserts, not on a dead server.
type answerServer struct {
	*httptest.Server
	mu      sync.Mutex
	answers []string
	calls   int
	bodies  []string
}

func newAnswerServer(t *testing.T, answers ...string) *answerServer {
	t.Helper()
	s := &answerServer{answers: answers}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.bodies = append(s.bodies, string(b))
		i := s.calls
		s.calls++
		s.mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, s.answers[min(i, len(s.answers)-1)])
	}))
	t.Cleanup(s.Close)
	return s
}

// count is how many requests the loop made.
func (s *answerServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// body is one recorded request, oldest first.
func (s *answerServer) body(t *testing.T, i int) string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if i < 0 || i >= len(s.bodies) {
		t.Fatalf("request %d was never made: %d requests", i, len(s.bodies))
	}
	return s.bodies[i]
}

// gateAgent wires the loop to a stub server, with the allowance the test means
// to prove and an asker under the test's control.
func gateAgent(t *testing.T, url string, cfg Config, o Options) *Agent {
	t.Helper()
	log, err := OpenSession(t.TempDir(), "gate")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })

	cfg.Key, cfg.Model = "k", "test/model"
	if cfg.Workspace == "" {
		cfg.Workspace = t.TempDir()
	}
	prompts := Prompts{System: "test system prompt", Fold: "test fold prompt"}
	o.Prompts = &prompts
	if o.Env == nil {
		o.Env = func(string) string { return "" }
	}
	// A caller that wants MCP tools names its own servers; every other gate
	// test dials nothing.
	if o.MCP == nil {
		o.MCP = testMCP()
	}
	a := NewAgent(cfg, log, o)
	a.client.URL = url
	return a
}

// gates returns every gate record in the log, oldest first.
func gates(log *Session) []Record {
	var out []Record
	for _, r := range log.Transcript() {
		if r.Kind == "gate" {
			out = append(out, r)
		}
	}
	return out
}

// stepsOf collects the Turn events of one kind.
func stepsOf(steps []Turn, kind string) []Turn {
	var out []Turn
	for _, s := range steps {
		if s.Kind == kind {
			out = append(out, s)
		}
	}
	return out
}

const (
	answerContinue = "Q: The turn has run 2 rounds. Continue for 2 more, or hand off?\n  picked: Continue"
	answerHandOff  = "Q: The turn has run 2 rounds. Continue for 2 more, or hand off?\n  picked: Hand off"
)

// TestGateAsksAtTheBoundaryAndExtendsTheAllowance proves the loop's gate: it
// asks when the allowance is spent, a Continue buys the same block again, and
// the second boundary hands off. Options.Rounds wins over the config, so a
// caller that dispatches its own agents sets its own allowance.
func TestGateAsksAtTheBoundaryAndExtendsTheAllowance(t *testing.T) {
	srv := newAnswerServer(t,
		streamCall("bogus", 10, 5),
		streamCall("bogus", 10, 5),
		streamCall("bogus", 10, 5),
		streamCall("bogus", 10, 5),
		streamText("done: read the files; tests remain; run go test", 10, 5),
	)
	ask := &stubAsker{answers: []string{answerContinue, answerHandOff}}
	a := gateAgent(t, srv.URL, Config{Rounds: 5}, Options{Rounds: 2, Asker: ask})
	var steps []Turn
	a.Steps = func(s Turn) { steps = append(steps, s) }

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}

	// Two tool rounds, then the gate; Continue buys two more; the second
	// boundary hands off.
	if srv.count() != 5 {
		t.Fatalf("requests = %d, want 4 tool rounds and one handoff", srv.count())
	}
	if ask.calls != 2 {
		t.Fatalf("asks = %d, want one per boundary", ask.calls)
	}

	first := ask.requests[0].Questions[0]
	if first.Header != "turn gate" {
		t.Fatalf("header = %q, want turn gate", first.Header)
	}
	if want := "The turn has run 2 rounds. Continue for 2 more, or hand off?"; first.Question != want {
		t.Fatalf("question = %q, want %q", first.Question, want)
	}
	if len(first.Options) != 2 || first.Options[0].Label != "Continue" || first.Options[1].Label != "Hand off" {
		t.Fatalf("options = %+v", first.Options)
	}
	if first.Options[0].Description == "" || first.Options[1].Description == "" {
		t.Fatalf("descriptions = %+v, want one line each", first.Options)
	}
	if ask.requests[0].Timeout != gateTimeout {
		t.Fatalf("timeout = %v, want %v", ask.requests[0].Timeout, gateTimeout)
	}
	if want := "The turn has run 4 rounds. Continue for 4 more, or hand off?"; ask.requests[1].Questions[0].Question != want {
		t.Fatalf("second question = %q, want %q", ask.requests[1].Questions[0].Question, want)
	}

	// The question is the operator's, never the model's: no request carries it.
	for i := range srv.count() {
		if body := srv.body(t, i); strings.Contains(body, "turn gate") || strings.Contains(body, "Continue for") {
			t.Fatalf("request %d carried the gate question: %s", i, body)
		}
	}
	// The last call is the handoff: no tools, and the instruction on the wire.
	last := srv.body(t, srv.count()-1)
	if !strings.Contains(last, handoffPrompt) {
		t.Fatalf("the handoff request lacks its instruction: %s", last)
	}
	if strings.Contains(last, `"tools"`) {
		t.Fatalf("the handoff request declared tools: %s", last)
	}

	// The gate is its own record kind, with the answer it got.
	recs := gates(a.log)
	if len(recs) != 2 {
		t.Fatalf("gate records = %d, want 2", len(recs))
	}
	if recs[0].Note != "continue" || !strings.Contains(recs[0].Body, "picked: Continue") {
		t.Fatalf("first gate record = %+v, want continue and the answer", recs[0])
	}
	if recs[0].Prompt == "" {
		t.Fatal("the gate record names no question")
	}
	if recs[1].Note != "hand off" {
		t.Fatalf("second gate record = %+v, want hand off", recs[1])
	}

	// The screen saw both boundaries, and the notice closed the turn.
	if got := stepsOf(steps, "gate"); len(got) != 2 || got[0].Text != "continue" || got[1].Text != "hand off" {
		t.Fatalf("gate steps = %+v", got)
	}
	closed := false
	for _, s := range steps {
		if s.Text == "turn closed at round 4" {
			closed = true
		}
	}
	if !closed {
		t.Fatalf("steps = %+v, want the round 4 notice", steps)
	}

	// The handoff is the turn's last assistant message, and the instruction is
	// not in the log as something the operator said.
	msgs := a.log.messages()
	lastMsg := msgs[len(msgs)-1]
	if lastMsg.Role != "assistant" || !strings.Contains(lastMsg.Content, "run go test") {
		t.Fatalf("last message = %+v, want the handoff answer", lastMsg)
	}
	for _, m := range msgs {
		if strings.Contains(m.Content, handoffPrompt) {
			t.Fatalf("the handoff instruction entered the log: %+v", m)
		}
	}
}

// TestGateHandsOffAtTheFirstBoundary proves a Hand off answer: one tool-less
// request and a turn that ends as done, with the notice.
func TestGateHandsOffAtTheFirstBoundary(t *testing.T) {
	srv := newAnswerServer(t,
		streamCall("bogus", 10, 5),
		streamText("done: nothing left; next step is the report", 10, 5),
	)
	ask := &stubAsker{answers: []string{answerHandOff}}
	a := gateAgent(t, srv.URL, Config{}, Options{Rounds: 1, Asker: ask})
	var steps []Turn
	a.Steps = func(s Turn) { steps = append(steps, s) }

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if srv.count() != 2 {
		t.Fatalf("requests = %d, want the tool round and the handoff", srv.count())
	}
	if ask.calls != 1 {
		t.Fatalf("asks = %d, want one", ask.calls)
	}
	if want := "The turn has run 1 rounds. Continue for 1 more, or hand off?"; ask.requests[0].Questions[0].Question != want {
		t.Fatalf("question = %q, want %q", ask.requests[0].Questions[0].Question, want)
	}
	last := srv.body(t, 1)
	if strings.Contains(last, `"tools"`) || !strings.Contains(last, handoffPrompt) {
		t.Fatalf("the handoff call is wrong: %s", last)
	}

	recs := gates(a.log)
	if len(recs) != 1 || recs[0].Note != "hand off" {
		t.Fatalf("gate records = %+v, want one hand off", recs)
	}
	if got := stepsOf(steps, "gate"); len(got) != 1 || got[0].Text != "hand off" {
		t.Fatalf("gate steps = %+v", got)
	}
	if len(stepsOf(steps, "result")) == 0 {
		t.Fatal("the turn ended with no closing step")
	}
	if !hasStep(steps, "turn closed at round 1") {
		t.Fatalf("steps = %+v, want the round 1 notice", steps)
	}
	// A normal hand-off is a finished turn, so the log carries no failure.
	if recs := fails(a.log); len(recs) != 0 {
		t.Fatalf("fail records = %+v, want none", recs)
	}
}

// TestGateAskFailuresTakeTheDeclinePath proves an ask error and an ask timeout
// both hand off rather than run on: the turn is done, not an error.
func TestGateAskFailuresTakeTheDeclinePath(t *testing.T) {
	tests := []struct {
		name string
		ask  *stubAsker
	}{
		{"error", &stubAsker{errs: []error{errors.New("dm ask open: no session")}}},
		{"timeout", &stubAsker{answers: []string{"pending: the operator has not answered."}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := newAnswerServer(t,
				streamCall("bogus", 10, 5),
				streamText("done: handed off", 10, 5),
			)
			a := gateAgent(t, srv.URL, Config{}, Options{Rounds: 1, Asker: tc.ask})
			var steps []Turn
			a.Steps = func(s Turn) { steps = append(steps, s) }

			if err := a.Turn(context.Background(), "go"); err != nil {
				t.Fatalf("err = %v, want a done turn", err)
			}
			if srv.count() != 2 {
				t.Fatalf("requests = %d, want the handoff", srv.count())
			}
			if recs := gates(a.log); len(recs) != 1 || recs[0].Note == "" {
				t.Fatalf("gate records = %+v, want the outcome", recs)
			}
			if !hasStep(steps, "turn closed at round 1") {
				t.Fatalf("steps = %+v, want the round 1 notice", steps)
			}
		})
	}
}

// TestGateWithoutAnAskerTruncatesTheTurn proves the script's answer: no asker
// means a handoff, so the turn returns an error naming that the answer is not a
// finished turn.
func TestGateWithoutAnAskerTruncatesTheTurn(t *testing.T) {
	srv := newAnswerServer(t,
		streamCall("bogus", 10, 5),
		streamText("done: handed off", 10, 5),
	)
	a := gateAgent(t, srv.URL, Config{}, Options{Rounds: 1})

	err := a.Turn(context.Background(), "go")
	if err == nil {
		t.Fatal("a gated turn with no asker ended as if it were finished")
	}
	for _, want := range []string{"round 1", "no asker", "handoff"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want %q", err, want)
		}
	}
	if srv.count() != 2 {
		t.Fatalf("requests = %d, want the handoff call", srv.count())
	}
	last := srv.body(t, 1)
	if !strings.Contains(last, handoffPrompt) || strings.Contains(last, `"tools"`) {
		t.Fatalf("the handoff call is wrong: %s", last)
	}
	if recs := gates(a.log); len(recs) != 1 || recs[0].Note != "no asker" {
		t.Fatalf("gate records = %+v, want no asker", recs)
	}
	// The gate record says what the harness saw; the fail record says the turn
	// is not finished. One each, and the fail record carries the whole error.
	recs := fails(a.log)
	if len(recs) != 1 {
		t.Fatalf("fail records = %d, want exactly one: %+v", len(recs), recs)
	}
	if recs[0].Note != "turn" || recs[0].Body != err.Error() {
		t.Fatalf("fail record = %+v, want turn and the full text %q", recs[0], err.Error())
	}
	msgs := a.log.messages()
	if got := msgs[len(msgs)-1]; got.Role != "assistant" || !strings.Contains(got.Content, "handed off") {
		t.Fatalf("last message = %+v, want the handoff answer", got)
	}
}

// TestGateAtTheTokenCap proves the cap is opt-in and asks once: a turn with no
// cap never asks a token question however much it spends, and a turn with a
// small explicit cap asks exactly one, whose Continue doubles it for the rest
// of the turn.
func TestGateAtTheTokenCap(t *testing.T) {
	tests := []struct {
		name    string
		limit   int
		wantAsk int
	}{
		// 1100 tokens, past nothing: no cap is set, so no question.
		{"no cap", 0, 0},
		// 1100 tokens, past a 1000 cap: one question, then 1100 + 700 of 2000.
		{"small cap", 1000, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := newAnswerServer(t,
				streamCall("bogus", 600, 500),
				streamText("all done", 400, 300),
			)
			ask := &stubAsker{answers: []string{answerContinue}}
			a := gateAgent(t, srv.URL, Config{TurnLimit: tc.limit}, Options{Rounds: 24, Asker: ask})
			var steps []Turn
			a.Steps = func(s Turn) { steps = append(steps, s) }

			if err := a.Turn(context.Background(), "go"); err != nil {
				t.Fatal(err)
			}
			if ask.calls != tc.wantAsk {
				t.Fatalf("asks = %d, want %d", ask.calls, tc.wantAsk)
			}
			if srv.count() != 2 {
				t.Fatalf("requests = %d, want the tool call and the answer", srv.count())
			}
			recs := gates(a.log)
			if tc.wantAsk == 0 {
				if len(recs) != 0 {
					t.Fatalf("gate records = %+v, want none: no cap, no question", recs)
				}
				return
			}

			first := ask.requests[0].Questions[0]
			if first.Header != "turn gate" || len(first.Options) != 2 || first.Options[0].Label != "Continue" {
				t.Fatalf("cap question = %+v", first)
			}
			if !strings.Contains(first.Question, "1000") || !strings.Contains(first.Question, "1100") {
				t.Fatalf("question = %q, want the spend and the cap", first.Question)
			}
			if !strings.Contains(first.Options[0].Description, "2000") {
				t.Fatalf("description = %q, want the doubled cap", first.Options[0].Description)
			}
			if len(recs) != 1 || recs[0].Note != "continue" {
				t.Fatalf("gate records = %+v", recs)
			}
			if !hasStep(steps, "continue") {
				t.Fatalf("steps = %+v, want the gate step", steps)
			}
		})
	}
}

// TestAgentInheritsTheConfigAllowance proves NewAgent takes the allowance from
// the config when the caller does not set one.
func TestAgentInheritsTheConfigAllowance(t *testing.T) {
	srv := newAnswerServer(t,
		streamCall("bogus", 10, 5),
		streamCall("bogus", 10, 5),
		streamText("done", 10, 5),
	)
	ask := &stubAsker{answers: []string{answerContinue, answerHandOff}}
	a := gateAgent(t, srv.URL, Config{Rounds: 2}, Options{Asker: ask})

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if want := "The turn has run 2 rounds. Continue for 2 more, or hand off?"; ask.requests[0].Questions[0].Question != want {
		t.Fatalf("question = %q, want the config's two rounds", ask.requests[0].Questions[0].Question)
	}
}

// hasStep says whether one step carried the text.
func hasStep(steps []Turn, text string) bool {
	for _, s := range steps {
		if s.Text == text {
			return true
		}
	}
	return false
}

// streamCallCost is streamCall with a bill, which is what the gate's spend
// sentence reads.
func streamCallCost(name string, prompt, completion int, cost float64) string {
	return strings.Replace(streamCall(name, prompt, completion),
		usageJSON(prompt, completion), usageCostJSON(prompt, completion, cost), 1)
}

// usageCostJSON is the provider's usage with a price on it.
func usageCostJSON(prompt, completion int, cost float64) string {
	return fmt.Sprintf(`{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d,"cost":%g}`,
		prompt, completion, prompt+completion, cost)
}

// TestGateQuestionNamesTheBill proves the round gate says what the turn has
// spent when the provider named a cost, and that the announcement carries the
// same numbers. A spend below a cent still reads as itself, never $0.00.
func TestGateQuestionNamesTheBill(t *testing.T) {
	tests := []struct {
		name     string
		cost     float64
		question string
		line     string
		bill     string
	}{
		{
			name:     "cents",
			cost:     0.05,
			question: "The turn has run 1 rounds and spent $0.05. Continue for 1 more, or hand off?",
			line:     "continue after 1 rounds, $0.05 this turn",
			bill:     "$0.05",
		},
		{
			name:     "below a cent",
			cost:     0.001,
			question: "The turn has run 1 rounds and spent $0.001. Continue for 1 more, or hand off?",
			line:     "continue after 1 rounds, $0.001 this turn",
			bill:     "$0.001",
		},
		{
			name:     "no cost",
			cost:     0,
			question: "The turn has run 1 rounds. Continue for 1 more, or hand off?",
			line:     "continue after 1 rounds",
			bill:     "",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := newAnswerServer(t,
				streamCallCost("bogus", 10, 5, tc.cost),
				streamText("done: handed off", 10, 5),
			)
			ask := &stubAsker{answers: []string{answerHandOff}}
			a := gateAgent(t, srv.URL, Config{}, Options{Rounds: 1, Asker: ask})

			if err := a.Turn(context.Background(), "go"); err != nil {
				t.Fatal(err)
			}
			if ask.calls != 1 {
				t.Fatalf("asks = %d, want one", ask.calls)
			}
			req := ask.requests[0]
			if !req.Gate {
				t.Fatal("the boundary ask is not marked as a gate")
			}
			if got := req.Questions[0].Question; got != tc.question {
				t.Fatalf("question = %q, want %q", got, tc.question)
			}
			want := Boundary{Line: tc.line, Rounds: 1, Allowance: 1, Cost: tc.bill}
			if req.Boundary != want {
				t.Fatalf("boundary = %+v, want %+v", req.Boundary, want)
			}
		})
	}
}

// TestCapQuestionNamesTheBill proves the token cap says the bill too, and that
// its announcement names tokens rather than rounds.
func TestCapQuestionNamesTheBill(t *testing.T) {
	srv := newAnswerServer(t,
		streamCallCost("bogus", 600, 500, 0.05),
		streamText("all done", 400, 300),
	)
	ask := &stubAsker{answers: []string{answerContinue}}
	a := gateAgent(t, srv.URL, Config{TurnLimit: 1000}, Options{Rounds: 24, Asker: ask})

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if ask.calls != 1 {
		t.Fatalf("asks = %d, want one cap question", ask.calls)
	}
	req := ask.requests[0]
	if want := "The turn has spent 1100 tokens of its 1000 and $0.05. Continue for 1000 more, or hand off?"; req.Questions[0].Question != want {
		t.Fatalf("question = %q, want %q", req.Questions[0].Question, want)
	}
	want := Boundary{Line: "continue after 1100 tokens of 1000, $0.05 this turn", Rounds: 1, Allowance: 24, Cost: "$0.05"}
	if req.Boundary != want {
		t.Fatalf("boundary = %+v, want %+v", req.Boundary, want)
	}
}

// TestAskToolIsNotAGate proves the model's door posts and blocks as it does
// now: its request carries no gate mark, so a host announces no boundary for it.
func TestAskToolIsNotAGate(t *testing.T) {
	ask := &stubAsker{answers: []string{"Q: base?\n  picked: main"}}
	dir := t.TempDir()
	r := newRegistry(toolsConfig{root: dir, sh: LocalRunner{Root: dir}, session: "test", asker: ask})
	args, _ := json.Marshal(map[string]any{
		"questions": []map[string]any{{
			"question": "base?",
			"options":  []map[string]any{{"label": "main", "description": "the trunk"}, {"label": "old"}},
		}},
	})

	got := r.run(withCallID(context.Background(), "call7"), "ask", string(args))
	if !strings.Contains(got, "picked: main") {
		t.Fatalf("the ask answered %q", got)
	}
	if len(ask.requests) != 1 {
		t.Fatalf("requests = %d, want one", len(ask.requests))
	}
	if ask.requests[0].Gate || ask.requests[0].Boundary != (Boundary{}) {
		t.Fatalf("the ask tool's request is marked as a gate: %+v", ask.requests[0])
	}
	if ask.requests[0].CallID != "call7" {
		t.Fatalf("call id = %q, want the tool call", ask.requests[0].CallID)
	}
}
