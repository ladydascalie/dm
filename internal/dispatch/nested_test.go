package dispatch

import (
	"dm/internal/plan"
	"dm/internal/testutil"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// noEnv is a pane with no lane marker: the second net is all that is left.
func noEnv(string) string { return "" }

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = testutil.GitEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// laneWorktree builds a repo and a lane worktree on the branch plan.LaneBranch
// names for the lane, the shape up cuts without worktrunk in the way.
func laneWorktree(t *testing.T, encounter, minion string) (repo, lane string) {
	t.Helper()
	repo = t.TempDir()
	runGit(t, repo, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-q", "-m", "root")
	lane = filepath.Join(t.TempDir(), "lane")
	runGit(t, repo, "worktree", "add", "-q", "-b", plan.LaneBranch(encounter, minion), lane, "main")
	return repo, lane
}

// recordLane writes the main checkout's state so it names branch as a lane.
func recordLane(t *testing.T, repo, encounter, branch string) string {
	t.Helper()
	planPath := filepath.Join(repo, ".dungeon", encounter, "plan.yaml")
	if err := os.MkdirAll(filepath.Dir(planPath), 0o755); err != nil {
		t.Fatal(err)
	}
	text := "encounter: " + encounter + "\nrepo: " + repo + "\nbase: main\nunits: []\n"
	if err := os.WriteFile(planPath, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	statePath := plan.StatePath(planPath)
	st, err := plan.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	st.Minions["w1"] = plan.MinionState{Status: "spawned", Branch: branch}
	if err := plan.SaveState(statePath, st); err != nil {
		t.Fatal(err)
	}
	return statePath
}

func TestLaneEnvNamesEncounterMinionAndUnit(t *testing.T) {
	p := plan.Plan{
		Encounter: "enc",
		Units:     []plan.Unit{{ID: "u1", Minion: "w1"}, {ID: "u2", Minion: "w1"}},
	}
	got := LaneEnv(p, plan.Minion{ID: "w1"})
	want := []string{"DM_ENCOUNTER=enc", "DM_MINION=w1", "DM_UNIT=u1"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("LaneEnv = %v, want %v", got, want)
	}
	// A minion with no unit still carries a marker: the guard reads presence.
	got = LaneEnv(p, plan.Minion{ID: "w9"})
	if len(got) != 3 || got[2] != "DM_UNIT=" {
		t.Fatalf("LaneEnv for a unitless minion = %v", got)
	}
}

func TestNestedLaneRefusesALaneEnvironment(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	full := env(map[string]string{"DM_ENCOUNTER": "enc", "DM_MINION": "w1", "DM_UNIT": "u1"})
	reason := nestedLane(t.TempDir(), full)
	if !strings.Contains(reason, "DM_ENCOUNTER=enc") || !strings.Contains(reason, "lane") {
		t.Fatalf("a lane pane must be refused: %q", reason)
	}
	// Half a marker is still a lane.
	part := env(map[string]string{"DM_MINION": "w1"})
	if reason := nestedLane(t.TempDir(), part); reason == "" {
		t.Fatal("a pane carrying DM_MINION must be refused")
	}
}

func TestNestedLaneAllowsAPaneWithNoMarker(t *testing.T) {
	if reason := nestedLane(t.TempDir(), noEnv); reason != "" {
		t.Fatalf("a plain directory must be free: %q", reason)
	}
}

func TestNestedLaneRefusesARecordedLaneWorktree(t *testing.T) {
	repo, lane := laneWorktree(t, "enc", "w1")
	statePath := recordLane(t, repo, "enc", plan.LaneBranch("enc", "w1"))

	reason := nestedLane(lane, noEnv)
	if !strings.Contains(reason, plan.LaneBranch("enc", "w1")) {
		t.Fatalf("the reason must name the lane: %q", reason)
	}
	if !strings.Contains(reason, statePath) {
		t.Fatalf("the reason must name the state that records it: %q", reason)
	}
}

// A lane in flight across the name change still sits on the legacy branch, and
// the guard must still refuse it.
func TestNestedLaneRefusesARecordedLegacyLaneWorktree(t *testing.T) {
	repo := t.TempDir()
	runGit(t, repo, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-q", "-m", "root")
	lane := filepath.Join(t.TempDir(), "lane")
	legacy := plan.LegacyLaneBranch("enc", "w1")
	runGit(t, repo, "worktree", "add", "-q", "-b", legacy, lane, "main")
	recordLane(t, repo, "enc", legacy)

	reason := nestedLane(lane, noEnv)
	if !strings.Contains(reason, legacy) {
		t.Fatalf("the reason must name the legacy branch: %q", reason)
	}
}

func TestNestedLaneAllowsAWorktreeTheStateDoesNotRecord(t *testing.T) {
	repo, lane := laneWorktree(t, "enc", "w1")
	recordLane(t, repo, "enc", plan.LaneBranch("enc", "w2"))
	if reason := nestedLane(lane, noEnv); reason != "" {
		t.Fatalf("a worktree no state records is not a lane: %q", reason)
	}
}

// The worktree root is the proof. A subdirectory is the lane's own source tree,
// and a lane that runs a plan from one is caught by its environment.
func TestNestedLaneAllowsASubdirectoryOfTheLane(t *testing.T) {
	repo, lane := laneWorktree(t, "enc", "w1")
	recordLane(t, repo, "enc", plan.LaneBranch("enc", "w1"))
	sub := filepath.Join(lane, "internal")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if reason := nestedLane(sub, noEnv); reason != "" {
		t.Fatalf("a subdirectory is not the lane root: %q", reason)
	}
}

func TestNestedLaneAllowsTheMainCheckout(t *testing.T) {
	repo, _ := laneWorktree(t, "enc", "w1")
	recordLane(t, repo, "enc", plan.LaneBranch("enc", "w1"))
	if reason := nestedLane(repo, noEnv); reason != "" {
		t.Fatalf("the main checkout must stay free: %q", reason)
	}
}

// An encounter named ai has the new lane branch ai/ai/w1 and the legacy one
// ai/w1. The legacy shape must not read as an ai/ prefix with nothing behind
// it, or the guard would miss a recorded lane worktree.
func TestNestedLaneRefusesARecordedLaneWorktreeNamedAIInTheLegacyShape(t *testing.T) {
	repo := t.TempDir()
	runGit(t, repo, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-q", "-m", "root")
	lane := filepath.Join(t.TempDir(), "lane")
	legacy := plan.LegacyLaneBranch("ai", "w1")
	runGit(t, repo, "worktree", "add", "-q", "-b", legacy, lane, "main")
	recordLane(t, repo, "ai", legacy)

	reason := nestedLane(lane, noEnv)
	if !strings.Contains(reason, legacy) {
		t.Fatalf("the reason must name the legacy branch: %q", reason)
	}
}

// The new shape of an encounter named ai still reads as ai / w1.
func TestCutLaneBranchReadsBothShapes(t *testing.T) {
	for _, tc := range []struct{ branch, encounter, minion string }{
		{"ai/enc/w1", "enc", "w1"},
		{"enc/w1", "enc", "w1"},
		{"ai/ai/w1", "ai", "w1"},
		{"ai/w1", "ai", "w1"},
	} {
		encounter, minion, ok := cutLaneBranch(tc.branch)
		if !ok || encounter != tc.encounter || minion != tc.minion {
			t.Fatalf("cutLaneBranch(%q) = %q, %q, %v; want %q, %q, true",
				tc.branch, encounter, minion, ok, tc.encounter, tc.minion)
		}
	}
	for _, branch := range []string{"main", "ai/", "ai", ""} {
		if _, _, ok := cutLaneBranch(branch); ok {
			t.Fatalf("cutLaneBranch(%q) must not read as a lane branch", branch)
		}
	}
}
