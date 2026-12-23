package dispatch

import (
	"context"
	"dm/internal/plan"
	"dm/internal/testutil"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// landRepo builds a repository with a root commit on main.
func landRepo(t *testing.T) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "init", "-q", "-b", "main")
	runGit(t, repo, "config", "core.fileMode", "true")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-q", "-m", "root")
	return repo
}

// landCommit writes a file and commits it in dir, as a lane would.
func landCommit(t *testing.T, dir, file, content, msg string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", file}, {"commit", "-q", "-m", msg}} {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = testutil.GitEnv()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// landPlan is one worker with one done unit, and a state that records branch
// as the lane's branch with no worktree on disk.
func landPlan(t *testing.T, repo, branch string) (plan.Plan, *plan.State, DispatchOpts) {
	t.Helper()
	p := plan.Plan{
		Encounter: "enc",
		Repo:      repo,
		Base:      "main",
		Minions:   []plan.Minion{{ID: "w1", Role: plan.RoleWorker}},
		Units: []plan.Unit{{
			ID: "A", Minion: "w1", Paths: []string{"a.txt"},
			Goal: "First change.", Accept: "test -f a.txt",
		}},
	}
	st := &plan.State{
		Encounter: "enc",
		Units:     map[string]plan.UnitState{"A": {Status: "done", At: "now"}},
		Minions:   map[string]plan.MinionState{"w1": {Status: "spawned", Branch: branch, At: "now"}},
	}
	o := DispatchOpts{AcceptTimeout: time.Minute, Out: io.Discard}
	return p, st, o
}

// N1 Repro A: the state records a foreign branch and the lane worktree is gone.
// A branch that is not one of the lane's two shapes must never be merged.
func TestLandNeverMergesAForeignRecordedBranch(t *testing.T) {
	repo := landRepo(t)
	foreign := filepath.Join(t.TempDir(), "foreign")
	runGit(t, repo, "worktree", "add", "-q", "-b", "other/feature", foreign, "main")
	landCommit(t, foreign, "foreign.txt", "one\n", "foreign work")
	runGit(t, repo, "worktree", "remove", foreign)
	// The lane's own ref, with its own work, exists beside the foreign one.
	own := filepath.Join(t.TempDir(), "own")
	runGit(t, repo, "worktree", "add", "-q", "-b", plan.LaneBranch("enc", "w1"), own, "main")
	landCommit(t, own, "a.txt", "one\n", "A")
	runGit(t, repo, "worktree", "remove", own)

	p, st, o := landPlan(t, repo, "other/feature")
	res, err := Land(context.Background(), o, p, st)
	if err != nil {
		t.Fatal(err)
	}
	integration := plan.WorktreePath(repo, "enc", "integration")
	if _, err := os.Stat(filepath.Join(integration, "foreign.txt")); err == nil {
		t.Fatalf("another branch's work reached the integration worktree: %s", res)
	}
	if strings.Contains(res.String(), "other/feature") {
		t.Fatalf("the foreign branch must not be merged: %s", res)
	}
	if len(res.Merged) != 1 {
		t.Fatalf("result %+v: the lane's own ref must still merge", res)
	}
}

// N1 Repro B: the state records the legacy shape whose ref is empty, while the
// ai/ ref holds the lane's commit. The worktree is gone. Land must merge the
// ref with the work, not the stale record.
func TestLandMergesTheRefWithWorkOverAStaleRecord(t *testing.T) {
	repo := landRepo(t)
	work := filepath.Join(t.TempDir(), "work")
	ai := plan.LaneBranch("enc", "w1")
	runGit(t, repo, "worktree", "add", "-q", "-b", ai, work, "main")
	landCommit(t, work, "a.txt", "one\n", "A")
	runGit(t, repo, "worktree", "remove", work)
	// The empty legacy ref the stale state names.
	runGit(t, repo, "branch", plan.LegacyLaneBranch("enc", "w1"), "main")

	p, st, o := landPlan(t, repo, plan.LegacyLaneBranch("enc", "w1"))
	res, err := Land(context.Background(), o, p, st)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Merged) != 1 || res.Conflict != "" {
		t.Fatalf("result %+v: the lane's work must merge", res)
	}
	integration := plan.WorktreePath(repo, "enc", "integration")
	if _, err := os.Stat(filepath.Join(integration, "a.txt")); err != nil {
		t.Fatalf("a.txt should be in the integration worktree: %v", err)
	}
}

// The simple legacy path: only the legacy ref exists and it holds the work. The
// state records it and the worktree is gone. Land must merge it.
func TestLandMergesALegacyRefWithWorkAndNoAIRef(t *testing.T) {
	repo := landRepo(t)
	work := filepath.Join(t.TempDir(), "work")
	legacy := plan.LegacyLaneBranch("enc", "w1")
	runGit(t, repo, "worktree", "add", "-q", "-b", legacy, work, "main")
	landCommit(t, work, "a.txt", "one\n", "A")
	runGit(t, repo, "worktree", "remove", work)

	p, st, o := landPlan(t, repo, legacy)
	res, err := Land(context.Background(), o, p, st)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Merged) != 1 || res.Conflict != "" {
		t.Fatalf("result %+v: the legacy branch must merge", res)
	}
	integration := plan.WorktreePath(repo, "enc", "integration")
	if _, err := os.Stat(filepath.Join(integration, "a.txt")); err != nil {
		t.Fatalf("a.txt should be in the integration worktree: %v", err)
	}
}
