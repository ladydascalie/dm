package plan

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBranchNamesCarryTheAIPrefix(t *testing.T) {
	if got := LaneBranch("enc", "w1"); got != "ai/enc/w1" {
		t.Fatalf("LaneBranch got %q, want ai/enc/w1", got)
	}
	if got := IntegrationBranch("enc"); got != "ai/enc/integration" {
		t.Fatalf("IntegrationBranch got %q, want ai/enc/integration", got)
	}
	if got := LegacyLaneBranch("enc", "w1"); got != "enc/w1" {
		t.Fatalf("LegacyLaneBranch got %q, want enc/w1", got)
	}
	if got := LegacyIntegrationBranch("enc"); got != "enc/integration" {
		t.Fatalf("LegacyIntegrationBranch got %q, want enc/integration", got)
	}
}

// FindLaneBranch answers with the ai/ form when neither branch exists, so a
// fresh cut takes the current shape.
func TestFindLaneBranchDefaultsToTheAIForm(t *testing.T) {
	repo := gitRepo(t)
	if got := FindLaneBranch(repo, "enc", "w1"); got != "ai/enc/w1" {
		t.Fatalf("FindLaneBranch got %q, want ai/enc/w1", got)
	}
	if got := FindIntegrationBranch(repo, "enc"); got != "ai/enc/integration" {
		t.Fatalf("FindIntegrationBranch got %q, want ai/enc/integration", got)
	}
}

// A lane in flight on the old shape must keep its branch: cutting a fresh ai/
// branch would leave its commits behind on a ref nothing reads.
func TestFindLaneBranchFindsTheLegacyShape(t *testing.T) {
	repo := gitRepo(t)
	if _, err := GitRun(repo, "branch", "enc/w1", "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := GitRun(repo, "branch", "enc/integration", "main"); err != nil {
		t.Fatal(err)
	}
	if got := FindLaneBranch(repo, "enc", "w1"); got != "enc/w1" {
		t.Fatalf("FindLaneBranch got %q, want enc/w1", got)
	}
	if got := FindIntegrationBranch(repo, "enc"); got != "enc/integration" {
		t.Fatalf("FindIntegrationBranch got %q, want enc/integration", got)
	}
}

func TestFindLaneBranchPrefersTheAIForm(t *testing.T) {
	repo := gitRepo(t)
	for _, branch := range []string{"enc/w1", "ai/enc/w1"} {
		if _, err := GitRun(repo, "branch", branch, "main"); err != nil {
			t.Fatal(err)
		}
	}
	if got := FindLaneBranch(repo, "enc", "w1"); got != "ai/enc/w1" {
		t.Fatalf("FindLaneBranch got %q, want ai/enc/w1", got)
	}
}

func TestFindIntegrationBranchPrefersTheAIForm(t *testing.T) {
	repo := gitRepo(t)
	for _, branch := range []string{"enc/integration", IntegrationBranch("enc")} {
		if _, err := GitRun(repo, "branch", branch, "main"); err != nil {
			t.Fatal(err)
		}
	}
	if got := FindIntegrationBranch(repo, "enc"); got != "ai/enc/integration" {
		t.Fatalf("FindIntegrationBranch got %q, want ai/enc/integration", got)
	}
}

// A repo with no branch at all: the fresh cut takes the ai/ shape.
func TestEnsureWorktreeCutsTheAIBranch(t *testing.T) {
	repo := gitRepo(t)
	hideWorktrunk(t)
	path := filepath.Join(t.TempDir(), "enc-w1")

	lane, err := EnsureWorktree(repo, "main", "enc", "w1", path)
	if err != nil {
		t.Fatal(err)
	}
	if lane.Branch != "ai/enc/w1" {
		t.Fatalf("branch %q, want ai/enc/w1", lane.Branch)
	}
	got, err := GitRun(path, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if got != "ai/enc/w1" {
		t.Fatalf("worktree is on %q, want ai/enc/w1", got)
	}
}

// The running fleet's case: only the legacy branch exists, with work on it.
// The lane must attach that branch, not cut a fresh one from base.
func TestEnsureWorktreeAttachesALegacyBranchWithWork(t *testing.T) {
	repo := gitRepo(t)
	hideWorktrunk(t)
	work := filepath.Join(t.TempDir(), "work")
	if _, err := GitRun(repo, "worktree", "add", "-b", "enc/w1", work, "main"); err != nil {
		t.Fatal(err)
	}
	commitIn(t, work, "work.txt", "one\n", "w1 work")
	if _, err := GitRun(repo, "worktree", "remove", work); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "enc-w1")
	lane, err := EnsureWorktree(repo, "main", "enc", "w1", path)
	if err != nil {
		t.Fatal(err)
	}
	if lane.Branch != "enc/w1" {
		t.Fatalf("branch %q, want enc/w1", lane.Branch)
	}
	if !lane.Resumed || lane.Recreated {
		t.Fatalf("lane %+v: want resumed, not recreated", lane)
	}
	if lane.Ahead != 1 || lane.Subject != "w1 work" {
		t.Fatalf("lane facts %+v", lane)
	}
	if _, err := os.Stat(filepath.Join(path, "work.txt")); err != nil {
		t.Fatalf("the legacy branch must keep its commit: %v", err)
	}
	if BranchExists(repo, "ai/enc/w1") {
		t.Fatal("a fresh ai/ branch was cut beside the legacy one")
	}
}

// EnsureIntegrationWorktree takes the branch it is given. Callers resolve it
// with FindIntegrationBranch, so the two shapes are the caller's question here.
func TestEnsureIntegrationWorktreeOverBothShapes(t *testing.T) {
	for _, tc := range []struct {
		name, existing, want string
	}{
		{name: "fresh", existing: "", want: IntegrationBranch("enc")},
		{name: "legacy", existing: LegacyIntegrationBranch("enc"), want: "enc/integration"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := gitRepo(t)
			hideWorktrunk(t)
			if tc.existing != "" {
				if _, err := GitRun(repo, "branch", tc.existing, "main"); err != nil {
					t.Fatal(err)
				}
			}
			branch := tc.want
			if tc.existing != "" && FindIntegrationBranch(repo, "enc") != tc.existing {
				t.Fatalf("FindIntegrationBranch did not pick %q", tc.existing)
			}
			path := filepath.Join(t.TempDir(), "enc-integration")
			if err := EnsureIntegrationWorktree(repo, "main", path, branch); err != nil {
				t.Fatal(err)
			}
			got, err := GitRun(path, "rev-parse", "--abbrev-ref", "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("worktree is on %q, want %q", got, tc.want)
			}
		})
	}
}

// LanePath finds a moved worktree sitting on the legacy branch.
func TestLanePathFindsAMovedLegacyWorktree(t *testing.T) {
	repo := gitRepo(t)
	hideWorktrunk(t)
	old := filepath.Join(t.TempDir(), "enc-w1")
	moved := filepath.Join(t.TempDir(), "moved-enc-w1")
	if _, err := GitRun(repo, "worktree", "add", "-b", LegacyLaneBranch("enc", "w1"), old, "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := GitRun(repo, "worktree", "move", old, moved); err != nil {
		t.Fatal(err)
	}
	if got := LanePath(Plan{Repo: repo, Encounter: "enc"}, "w1"); got != moved {
		t.Fatalf("LanePath got %q, want %q", got, moved)
	}
}

// Both shapes exist as refs at once. The branch the worktree holds wins, or
// the lane's work would never merge and the guard would miss the worktree.
func TestEnsureWorktreeTrustsTheBranchItsWorktreeHolds(t *testing.T) {
	repo := gitRepo(t)
	hideWorktrunk(t)
	path := filepath.Join(t.TempDir(), "enc-w1")
	legacy := LegacyLaneBranch("enc", "w1")
	if _, err := GitRun(repo, "worktree", "add", "-b", legacy, path, "main"); err != nil {
		t.Fatal(err)
	}
	commitIn(t, path, "work.txt", "one\n", "w1 work")
	// The ai/ ref is cut fresh from base beside the legacy one, with no work on
	// it: what an older dm or another tool leaves behind.
	if _, err := GitRun(repo, "branch", LaneBranch("enc", "w1"), "main"); err != nil {
		t.Fatal(err)
	}

	lane, err := EnsureWorktree(repo, "main", "enc", "w1", path)
	if err != nil {
		t.Fatal(err)
	}
	if lane.Branch != legacy {
		t.Fatalf("branch %q, want %q: the worktree holds it", lane.Branch, legacy)
	}
	if lane.Ahead != 1 || lane.Subject != "w1 work" {
		t.Fatalf("lane facts %+v", lane)
	}
}
