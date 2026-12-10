package dispatch

import (
	"strings"
	"testing"

	"dm/internal/fleet"
	"dm/internal/plan"
)

// A plan that names a harness this build does not carry is refused before the
// session is read and before a pane exists. The session name below is one dm
// refuses, so a backend call would report that instead of the harness.
func TestSpawnRefusesAnUnknownHarnessBeforeAPane(t *testing.T) {
	t.Setenv("DM_SESSION", "bad/name")
	_, err := SpawnMinions(t.Context(), fleet.New(), SpawnInput{
		Plan: plan.Plan{
			Encounter: "enc",
			Harness:   "gemini",
			Minions:   []plan.Minion{{ID: "w1", Role: plan.RoleWorker, Worktree: "w1"}},
		},
		State: &plan.State{},
	})
	if err == nil || !strings.Contains(err.Error(), "unknown harness") {
		t.Fatalf("spawn = %v, want the harness refusal", err)
	}
}
