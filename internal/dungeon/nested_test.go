package dungeon

import (
	"dm/internal/plan"
	"dm/internal/testutil"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runGitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = testutil.GitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// laneWorktreeInRepo cuts a lane worktree on the branch the plan package names
// for the lane and records it in the main checkout's state, the shape up leaves
// behind. The branch comes from plan.LaneBranch so the fixture follows the name
// rather than restating it.
func laneWorktreeInRepo(t *testing.T, repo, encounter, minion string) string {
	t.Helper()
	lane := filepath.Join(t.TempDir(), "lane")
	runGitIn(t, repo, "worktree", "add", "-q", "-b", plan.LaneBranch(encounter, minion), lane, "main")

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
	st.Minions[minion] = plan.MinionState{Status: "spawned", Branch: plan.LaneBranch(encounter, minion)}
	if err := plan.SaveState(statePath, st); err != nil {
		t.Fatal(err)
	}
	return lane
}

// TestMain clears the lane marker, so this suite is free to run its own plan
// commands. The tests below set it back with t.Setenv.

func TestNestedGuardRefusesALaneEnvironment(t *testing.T) {
	t.Setenv("DM_ENCOUNTER", "enc")
	t.Setenv("DM_MINION", "w1")
	t.Setenv("DM_UNIT", "u1")
	dir := t.TempDir()

	code, _, stderr := runCLI("init", "--dir", dir)
	if code != 2 {
		t.Fatalf("exit %d, want 2: %s", code, stderr)
	}
	if !strings.Contains(stderr, "DM_ENCOUNTER=enc") || !strings.Contains(stderr, "report blocked") {
		t.Fatalf("the refusal must name the marker and the way out:\n%s", stderr)
	}
	for _, name := range []string{"plan.kdl", "plan.yaml", "plan.yml"} {
		if _, err := os.Stat(filepath.Join(dir, ".dungeon", name)); err == nil {
			t.Fatalf("a refused init must write no plan, found %s", name)
		}
	}
}

// Every command that would start a plan refuses, before it parses a flag or
// reads a plan. One bare verb each is enough: the guard runs first.
func TestNestedGuardRefusesEveryPlanVerb(t *testing.T) {
	t.Setenv("DM_MINION", "w1")
	for _, verb := range []string{"init", "up", "next", "land"} {
		code, _, stderr := runCLI(verb)
		if code != 2 {
			t.Fatalf("%s: exit %d, want 2: %s", verb, code, stderr)
		}
		if !strings.Contains(stderr, "report blocked") {
			t.Fatalf("%s: stderr must say what to do instead:\n%s", verb, stderr)
		}
	}
}

func TestNestedGuardLeavesOtherVerbsAlone(t *testing.T) {
	t.Setenv("DM_ENCOUNTER", "enc")
	// status writes nothing and starts nothing: a lane may read the graph.
	if code, _, stderr := runCLI("help"); code != 0 {
		t.Fatalf("help: exit %d: %s", code, stderr)
	}
}

func TestNestedGuardRefusesARecordedLaneWorktree(t *testing.T) {
	repo := gitRepo(t)
	lane := laneWorktreeInRepo(t, repo, "enc", "w1")
	t.Chdir(lane)

	code, _, stderr := runCLI("init", "--dir", ".")
	if code != 2 {
		t.Fatalf("exit %d, want 2: %s", code, stderr)
	}
	if !strings.Contains(stderr, plan.LaneBranch("enc", "w1")) || !strings.Contains(stderr, "state.json") {
		t.Fatalf("the refusal must name the lane and its state:\n%s", stderr)
	}
	for _, name := range []string{"plan.kdl", "plan.yaml", "plan.yml"} {
		if _, err := os.Stat(filepath.Join(lane, ".dungeon", name)); err == nil {
			t.Fatalf("a refused init must write no plan, found %s", name)
		}
	}
}

// The main checkout owns the plan, so it stays free even while its state
// records the lane worktrees it cut.
func TestNestedGuardAllowsTheMainCheckout(t *testing.T) {
	repo := gitRepo(t)
	laneWorktreeInRepo(t, repo, "enc", "w1")
	t.Chdir(repo)

	dir := t.TempDir()
	if code, _, stderr := runCLI("init", "--dir", dir); code != 0 {
		t.Fatalf("exit %d, want 0: %s", code, stderr)
	}
}

// A lane in flight across the name change still sits on the legacy branch. The
// guard follows the state, so it refuses that shape too.
func TestNestedGuardRefusesARecordedLegacyLaneWorktree(t *testing.T) {
	repo := gitRepo(t)
	lane := filepath.Join(t.TempDir(), "lane")
	legacy := plan.LegacyLaneBranch("enc", "w1")
	runGitIn(t, repo, "worktree", "add", "-q", "-b", legacy, lane, "main")
	planPath := filepath.Join(repo, ".dungeon", "enc", "plan.yaml")
	if err := os.MkdirAll(filepath.Dir(planPath), 0o755); err != nil {
		t.Fatal(err)
	}
	text := "encounter: enc\nrepo: " + repo + "\nbase: main\nunits: []\n"
	if err := os.WriteFile(planPath, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	statePath := plan.StatePath(planPath)
	st, err := plan.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	st.Minions["w1"] = plan.MinionState{Status: "spawned", Branch: legacy}
	if err := plan.SaveState(statePath, st); err != nil {
		t.Fatal(err)
	}
	t.Chdir(lane)

	code, _, stderr := runCLI("init", "--dir", ".")
	if code != 2 {
		t.Fatalf("exit %d, want 2: %s", code, stderr)
	}
	if !strings.Contains(stderr, legacy) || !strings.Contains(stderr, "state.json") {
		t.Fatalf("the refusal must name the legacy branch and its state:\n%s", stderr)
	}
}
