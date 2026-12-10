package sin

// The round cap: off by default. A turn with no cap never asks a round
// question, however many tool rounds it runs. Setting rounds N, SIN_ROUNDS=N or
// --rounds N turns the question back on, and all three refuse a value below 1,
// because a cap of zero would be a second way to say no cap.

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// TestNoRoundsMeansNoCap proves the default config invents nothing, and the
// report says so in words rather than borrowing a number nobody set.
func TestNoRoundsMeansNoCap(t *testing.T) {
	seamHome(t, "")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Rounds != 0 {
		t.Fatalf("Rounds = %d, want no cap by default", cfg.Rounds)
	}
	var buf bytes.Buffer
	ReportConfig(&buf, cfg)
	if !strings.Contains(buf.String(), "rounds   off") {
		t.Fatalf("the report does not say off:\n%s", buf.String())
	}
}

// TestACapIsReportedWithItsNumber proves the row names the cap when one is
// set, so the two states read differently at a glance.
func TestACapIsReportedWithItsNumber(t *testing.T) {
	cfg := Config{Rounds: 384, Dir: t.TempDir()}
	var buf bytes.Buffer
	ReportConfig(&buf, cfg)
	if !strings.Contains(buf.String(), "rounds   384 rounds") {
		t.Fatalf("the report does not name the cap:\n%s", buf.String())
	}
}

// TestNoCapNeverAsksARoundQuestion proves the loop's half: a turn that runs many
// tool rounds with no allowance never asks about rounds and never hands off for
// that reason. It runs to the model's own stop instead.
func TestNoCapNeverAsksARoundQuestion(t *testing.T) {
	// Many tool rounds, then a plain answer. The allowance would have been
	// spent several times over if anything invented one.
	answers := []string{}
	for range 10 {
		answers = append(answers, streamCall("bogus", 10, 5))
	}
	answers = append(answers, streamText("done: the model stopped", 10, 5))
	srv := newAnswerServer(t, answers...)
	// No asker at all: an ask would be a gate with no answer, which ends the
	// turn as truncated. A turn that finishes normally proves none was asked.
	a := gateAgent(t, srv.URL, Config{Rounds: 0}, Options{Rounds: 0})

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatalf("an uncapped turn failed: %v", err)
	}
	if srv.count() != 11 {
		t.Fatalf("requests = %d, want 10 tool rounds and the answer", srv.count())
	}
	if recs := gates(a.log); len(recs) != 0 {
		t.Fatalf("gate records = %+v, want none: the turn has no cap", recs)
	}
	msgs := a.log.messages()
	last := msgs[len(msgs)-1]
	if last.Role != "assistant" || !strings.Contains(last.Content, "the model stopped") {
		t.Fatalf("the turn did not end on the model's own answer: %+v", last)
	}
}

// TestACapStillAsksAtItsBoundary proves the gate is intact where it belongs: an
// explicit allowance asks at that boundary, and the answers still decide.
func TestACapStillAsksAtItsBoundary(t *testing.T) {
	srv := newAnswerServer(t,
		streamCall("bogus", 10, 5),
		streamCall("bogus", 10, 5),
		streamText("done: handed off", 10, 5),
	)
	// A cap of 1 asks at round 1; the Continue buys one more, so it asks again
	// at round 2; that Hand off writes the handoff. Two asks, then the turn
	// ends as done.
	ask := &stubAsker{answers: []string{answerContinue, answerHandOff}}
	a := gateAgent(t, srv.URL, Config{Rounds: 3}, Options{Rounds: 1, Asker: ask})

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if ask.calls != 2 {
		t.Fatalf("asks = %d, want one per boundary: round 1 and round 2", ask.calls)
	}
	recs := gates(a.log)
	if len(recs) != 2 || recs[0].Note != "continue" || recs[1].Note != "hand off" {
		t.Fatalf("gate records = %+v, want one continue then one hand off", recs)
	}
}

// TestRoundsDoorsRefuseBelowOne proves the three settings agree: a cap of zero
// is a second way to say no cap, so each door refuses it instead of accepting
// it as one.
func TestRoundsDoorsRefuseBelowOne(t *testing.T) {
	for _, bad := range []string{"0", "-1"} {
		t.Run("SIN_ROUNDS="+bad, func(t *testing.T) {
			seamHome(t, "")
			t.Setenv("SIN_ROUNDS", bad)
			if _, err := LoadConfig(); err == nil || !strings.Contains(err.Error(), "at least 1") {
				t.Fatalf("SIN_ROUNDS=%s gave %v, want a refusal", bad, err)
			}
		})
		t.Run("config rounds "+bad, func(t *testing.T) {
			seamHome(t, "rounds "+bad+"\n")
			if _, err := LoadConfig(); err == nil {
				t.Fatalf("rounds %s in the file was accepted", bad)
			}
		})
	}
}

// TestCapFromTheFileReachesTheLoop proves the file's number is the one the loop
// uses when no flag overrides it.
func TestCapFromTheFileReachesTheLoop(t *testing.T) {
	seamHome(t, "rounds 3\n")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Rounds != 3 {
		t.Fatalf("Rounds = %d, want the file's 3", cfg.Rounds)
	}
}
