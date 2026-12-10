package cli

// The --rounds door: a whole number of at least one, absent by default. The
// absent flag is how the config decides, and the config's zero is no cap.

import (
	"strings"
	"testing"

	"dm/internal/testutil"
)

// TestRoundsFlagCapsTheTurn proves an explicit --rounds reaches the run and the
// report names it, so the flag is a cap and not a hint.
func TestRoundsFlagCapsTheTurn(t *testing.T) {
	sinWork(t)
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"sin", "--rounds", "3", "--config"}); err != nil {
			t.Fatalf("dm sin --rounds 3 --config: %v", err)
		}
	})
	if !strings.Contains(out, "rounds   3 rounds") {
		t.Fatalf("the report does not name the flag's cap:\n%s", out)
	}
}

// TestRoundsFlagRefusesBelowOne proves the flag and the file agree: zero is a
// second way to say no cap, so it is refused rather than accepted as one.
func TestRoundsFlagRefusesBelowOne(t *testing.T) {
	for _, bad := range []string{"0", "-1"} {
		t.Run(bad, func(t *testing.T) {
			sinWork(t)
			var n int
			err := (roundsValue{&n}).Set(bad)
			if err == nil || !strings.Contains(err.Error(), "at least 1") {
				t.Fatalf("--rounds %s gave %v, want a refusal", bad, err)
			}
		})
	}
}

// TestNoRoundsFlagLeavesTheCapAlone proves an unflagged run reports off, so the
// default is no cap and not a number nobody typed.
func TestNoRoundsFlagLeavesTheCapAlone(t *testing.T) {
	sinWork(t)
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"sin", "--config"}); err != nil {
			t.Fatalf("dm sin --config: %v", err)
		}
	})
	if !strings.Contains(out, "rounds   off") {
		t.Fatalf("an unflagged run does not report off:\n%s", out)
	}
}
