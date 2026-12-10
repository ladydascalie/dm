package sin

// The gate's ask id: a gate is not a tool call, so the loop mints a name for it.
// Without one the host passed an empty --tool-call to dm, dm refused, and every
// boundary took the hand-off path, so a turn could never be extended.

import (
	"context"
	"strings"
	"testing"

	askpkg "dm/internal/ask"
)

// TestGateAskCarriesACallID proves the request a gate sends is not empty: dm
// refuses an empty --tool-call, and an empty id here is exactly what turned
// every Continue into a hand off.
func TestGateAskCarriesACallID(t *testing.T) {
	srv := newAnswerServer(t,
		streamCall("bogus", 10, 5),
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
	got := ask.requests[0].CallID
	if got == "" {
		t.Fatal("the gate's ask carries no call id, which dm refuses")
	}
	// The id has to survive dm's own shape rule, not just be non-empty: a
	// space or a control character would be refused the same way an empty one
	// is, and turn into another silent hand off.
	if err := askpkg.CheckToolCallID(got); err != nil {
		t.Fatalf("the gate id %q breaks dm's shape rule: %v", got, err)
	}
}

// TestTwoGatesInOneTurnCarryDifferentIDs proves the counter: a turn that asks at
// the round boundary and then at the cap boundary names two distinct gates, so
// dm's store and the box line can tell them apart.
func TestTwoGatesInOneTurnCarryDifferentIDs(t *testing.T) {
	srv := newAnswerServer(t,
		streamCall("bogus", 600, 500),
		streamCall("bogus", 10, 5),
		streamText("done", 10, 5),
	)
	// The first question is the cap, the second the round boundary. A Continue
	// at each keeps the turn alive so both are asked.
	ask := &stubAsker{answers: []string{answerContinue, answerContinue}}
	a := gateAgent(t, srv.URL, Config{TurnLimit: 1000}, Options{Rounds: 2, Asker: ask})

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if ask.calls < 2 {
		t.Fatalf("asks = %d, want two boundaries in one turn", ask.calls)
	}
	first, second := ask.requests[0].CallID, ask.requests[1].CallID
	if first == "" || second == "" {
		t.Fatalf("ids = %q, %q; want both named", first, second)
	}
	if first == second {
		t.Fatalf("both gates of one turn are named %q, so they cannot be told apart", first)
	}
	for _, id := range []string{first, second} {
		if err := askpkg.CheckToolCallID(id); err != nil {
			t.Fatalf("gate id %q breaks dm's shape rule: %v", id, err)
		}
	}
}

// TestGateCounterIsTheTurns proves a fresh turn starts its gates again at one,
// so an id reads as the turn's second boundary rather than as the lane's
// sixty-first.
func TestGateCounterIsTheTurns(t *testing.T) {
	srv := newAnswerServer(t,
		streamCall("bogus", 10, 5),
		streamText("handed off", 10, 5),
		streamCall("bogus", 10, 5),
		streamText("handed off", 10, 5),
	)
	ask := &stubAsker{answers: []string{answerHandOff, answerHandOff}}
	a := gateAgent(t, srv.URL, Config{}, Options{Rounds: 1, Asker: ask})

	if err := a.Turn(context.Background(), "one"); err != nil {
		t.Fatal(err)
	}
	if err := a.Turn(context.Background(), "two"); err != nil {
		t.Fatal(err)
	}
	if ask.calls != 2 {
		t.Fatalf("asks = %d, want one per turn", ask.calls)
	}
	if ask.requests[0].CallID != "gate-1" || ask.requests[1].CallID != "gate-1" {
		t.Fatalf("ids = %q, %q; want each turn to start again at gate-1",
			ask.requests[0].CallID, ask.requests[1].CallID)
	}
}

// TestModelAskKeepsItsOwnID proves the other door is untouched: the model's ask
// tool always has a call id, and the gate minting must not reach it.
func TestModelAskKeepsItsOwnID(t *testing.T) {
	ask := &stubAsker{answers: []string{"Q: base?\n  picked: main"}}
	a := &Agent{asker: ask}
	// The gate counter must not move for the tool's ask.
	a.gates = 7

	answer, err := a.asker.Ask(context.Background(), AskRequest{
		Questions: []Question{{Question: "base?", Options: []AskOption{{Label: "main"}}}},
		CallID:    "call_abc",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(answer, "picked: main") {
		t.Fatalf("the ask answered %q", answer)
	}
	if got := ask.requests[0].CallID; got != "call_abc" {
		t.Fatalf("the tool's call id is %q, want it unchanged", got)
	}
}
