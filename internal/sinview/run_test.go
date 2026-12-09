package sinview

// The command's switches as the loop reads them.

import (
	"testing"

	"dm/internal/sin"
)

// TestRoundFlagReachesTheLoop proves the command's allowance travels into the
// loop's options, and that an absent flag leaves the config to decide: zero is
// the absent mark, never a second meaning for a turn of no rounds.
func TestRoundFlagReachesTheLoop(t *testing.T) {
	cfg := sin.Config{Workspace: t.TempDir(), Rounds: 9}
	if got := agentOptions(cfg, Options{Rounds: 3}, nil).Rounds; got != 3 {
		t.Fatalf("Rounds = %d, want the flag's 3", got)
	}
	if got := agentOptions(cfg, Options{}, nil).Rounds; got != 0 {
		t.Fatalf("Rounds = %d, want zero so the config decides", got)
	}
}
