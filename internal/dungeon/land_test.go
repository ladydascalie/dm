package dungeon

import (
	"bytes"
	"dm/internal/dispatch"
	"dm/internal/fleet"
	"dm/internal/pidsig"
	"dm/internal/plan"
	"dm/internal/testutil"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// commitIn writes a file in a worktree and commits it, the way a lane would.
func commitIn(t *testing.T, dir, file, content, msg string) {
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

const twoWorkerPlan = `encounter: enc
repo: %REPO%
base: main
harness: pi
concurrency: 2
minions:
  - {id: w1, role: worker, worktree: w1}
  - {id: w2, role: worker, worktree: w2}
units:
  - id: A
    minion: w1
    paths: [a.txt]
    goal: First change.
    accept: test -f a.txt
  - id: B
    minion: w2
    paths: [b.txt]
    goal: Second change.
    accept: test -f b.txt
`

func landSetup(t *testing.T) (planPath, statePath, repo string) {
	t.Helper()
	repo = gitRepo(t)
	fakeDM(t, "")
	planPath, statePath, _ = encounter(t, repo, strings.Replace(twoWorkerPlan, "%REPO%", repo, 1))
	if code, _, stderr := runCLI("up", "--no-dispatch", "--plan", planPath); code != 0 {
		t.Fatalf("up: %s", stderr)
	}
	return planPath, statePath, repo
}

func TestLandMergesInDeclarationOrderAndGates(t *testing.T) {
	planPath, _, repo := landSetup(t)
	commitIn(t, plan.WorktreePath(repo, "enc", "w1"), "a.txt", "one\n", "A")
	commitIn(t, plan.WorktreePath(repo, "enc", "w2"), "b.txt", "two\n", "B")
	for _, u := range []string{"A", "B"} {
		if code, _, stderr := runCLI("set", "unit", u, "done", "--plan", planPath); code != 0 {
			t.Fatalf("set %s: %s", u, stderr)
		}
	}

	code, stdout, stderr := runCLI("land", "--plan", planPath)
	if code != 0 {
		t.Fatalf("exit %d: %s\n%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "merged 2 units on ai/enc/integration") {
		t.Fatalf("output:\n%s", stdout)
	}
	if !strings.Contains(stdout, "ok   A") || !strings.Contains(stdout, "ok   B") {
		t.Fatalf("both gates should run against the merged result:\n%s", stdout)
	}
	if !strings.Contains(stdout, "nothing was pushed") {
		t.Fatalf("land must say it did not push:\n%s", stdout)
	}
	integration := plan.WorktreePath(repo, "enc", "integration")
	for _, f := range []string{"a.txt", "b.txt"} {
		if _, err := os.Stat(filepath.Join(integration, f)); err != nil {
			t.Fatalf("%s should be in the integration worktree: %v", f, err)
		}
	}
}

func TestLandStopsOnAConflict(t *testing.T) {
	planPath, _, repo := landSetup(t)
	commitIn(t, plan.WorktreePath(repo, "enc", "w1"), "shared.txt", "one\n", "A")
	commitIn(t, plan.WorktreePath(repo, "enc", "w2"), "shared.txt", "two\n", "B")
	for _, u := range []string{"A", "B"} {
		if code, _, stderr := runCLI("set", "unit", u, "done", "--plan", planPath); code != 0 {
			t.Fatalf("set %s: %s", u, stderr)
		}
	}

	code, stdout, _ := runCLI("land", "--force", "--plan", planPath)
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !strings.Contains(stdout, "conflict landing B") {
		t.Fatalf("output:\n%s", stdout)
	}
	if !strings.Contains(stdout, "merged before the conflict: A") {
		t.Fatalf("output:\n%s", stdout)
	}
}

func TestLandWithNothingDone(t *testing.T) {
	planPath, _, _ := landSetup(t)
	code, stdout, stderr := runCLI("land", "--plan", planPath)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "nothing to land") {
		t.Fatalf("output: %q", stdout)
	}
}

func TestLandReportsAFailedGate(t *testing.T) {
	planPath, _, repo := landSetup(t)
	commitIn(t, plan.WorktreePath(repo, "enc", "w1"), "a.txt", "one\n", "A")
	if code, _, stderr := runCLI("set", "unit", "A", "done", "--plan", planPath); code != 0 {
		t.Fatalf("set: %s", stderr)
	}
	// B never lands, so only A's gate runs, and it fails.
	p := strings.Replace(twoWorkerPlan, "accept: test -f a.txt", "accept: false", 1)
	p = strings.Replace(p, "%REPO%", repo, 1)
	rewritePlan(t, planPath, p)

	code, stdout, _ := runCLI("land", "--force", "--plan", planPath)
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s", code, stdout)
	}
	if !strings.Contains(stdout, "FAIL A") {
		t.Fatalf("output:\n%s", stdout)
	}
}

func TestAChangeOutsideTheDeclaredPathsBlocks(t *testing.T) {
	repo := gitRepo(t)
	fakeDM(t, "")
	t.Setenv("FAKE_REPORT", "1")
	planPath, statePath, _ := encounter(t, repo, planFor(repo))

	if code, _, stderr := runCLI("up", "--no-dispatch", "--plan", planPath); code != 0 {
		t.Fatalf("up: %s", stderr)
	}
	wt := plan.WorktreePath(repo, "enc", "w1")
	if err := os.MkdirAll(filepath.Join(wt, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	commitIn(t, wt, "src/ok.go", "package x\n", "in scope")
	if err := os.WriteFile(filepath.Join(wt, "elsewhere.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := strings.Replace(planFor(repo), "paths: [src/**]", "paths: [src/**]", 1)
	rewritePlan(t, planPath, p)

	code, stdout, stderr := runCLI("next", "--poll", "10ms", "--timeout", "5s", "--force", "--plan", planPath)
	if code != 0 {
		t.Fatalf("next exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "blocked: A") {
		t.Fatalf("output:\n%s", stdout)
	}
	st, _ := plan.LoadState(statePath)
	if got := st.Units["A"].Note; !strings.Contains(got, "outside your paths: elsewhere.txt") {
		t.Fatalf("note %q", got)
	}
}

// logGit puts a git on PATH that records each command and then runs the real
// one, so a test can count merges without mocking git.
func logGit(t *testing.T) string {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "git.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$GIT_LOG\"\nexec \"" + real + "\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_LOG", log)
	return log
}

func mergeLines(t *testing.T, log string) []string {
	t.Helper()
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, " merge --no-ff ") {
			out = append(out, line)
		}
	}
	return out
}

const oneWorkerTwoUnits = `encounter: enc
repo: %REPO%
base: main
harness: pi
minions:
  - {id: w1, role: worker, worktree: w1}
units:
  - id: A
    minion: w1
    paths: [a.txt]
    goal: First change.
    accept: test -f a.txt
  - id: C
    minion: w1
    deps: [A]
    paths: [c.txt]
    goal: Second change.
    accept: test -f c.txt
`

// Two done units on one minion are one branch: merge it once, gate both.
func TestLandMergesOneBranchOncePerMinion(t *testing.T) {
	repo := gitRepo(t)
	fakeDM(t, "")
	planPath, _, _ := encounter(t, repo, strings.Replace(oneWorkerTwoUnits, "%REPO%", repo, 1))
	if code, _, stderr := runCLI("up", "--no-dispatch", "--plan", planPath); code != 0 {
		t.Fatalf("up: %s", stderr)
	}
	wt := plan.WorktreePath(repo, "enc", "w1")
	commitIn(t, wt, "a.txt", "one\n", "A")
	commitIn(t, wt, "c.txt", "two\n", "C")
	for _, u := range []string{"A", "C"} {
		if code, _, stderr := runCLI("set", "unit", u, "done", "--plan", planPath); code != 0 {
			t.Fatalf("set %s: %s", u, stderr)
		}
	}

	log := logGit(t)
	code, stdout, stderr := runCLI("land", "--plan", planPath)
	if code != 0 {
		t.Fatalf("exit %d: %s\n%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "merged 2 units on ai/enc/integration") {
		t.Fatalf("output:\n%s", stdout)
	}
	if !strings.Contains(stdout, "ok   A") || !strings.Contains(stdout, "ok   C") {
		t.Fatalf("every merged unit's accept should run:\n%s", stdout)
	}
	if merges := mergeLines(t, log); len(merges) != 1 {
		t.Fatalf("one branch should merge once, got %d:\n%s", len(merges), strings.Join(merges, "\n"))
	}
}

// The merge order follows the declaration order of each minion's first done
// unit, not the order of later units.
const orderPlan = `encounter: enc
repo: %REPO%
base: main
harness: pi
minions:
  - {id: w1, role: worker, worktree: w1}
  - {id: w2, role: worker, worktree: w2}
units:
  - id: A
    minion: w1
    paths: [a.txt]
    goal: First change.
    accept: test -f a.txt
  - id: B
    minion: w2
    paths: [b.txt]
    goal: Second change.
    accept: test -f b.txt
  - id: C
    minion: w1
    deps: [A]
    paths: [c.txt]
    goal: Third change.
    accept: test -f c.txt
`

func TestLandGroupsByFirstDoneUnit(t *testing.T) {
	repo := gitRepo(t)
	fakeDM(t, "")
	planPath, _, _ := encounter(t, repo, strings.Replace(orderPlan, "%REPO%", repo, 1))
	if code, _, stderr := runCLI("up", "--no-dispatch", "--plan", planPath); code != 0 {
		t.Fatalf("up: %s", stderr)
	}
	commitIn(t, plan.WorktreePath(repo, "enc", "w1"), "a.txt", "one\n", "A")
	commitIn(t, plan.WorktreePath(repo, "enc", "w1"), "c.txt", "three\n", "C")
	commitIn(t, plan.WorktreePath(repo, "enc", "w2"), "b.txt", "two\n", "B")
	for _, u := range []string{"A", "B", "C"} {
		if code, _, stderr := runCLI("set", "unit", u, "done", "--plan", planPath); code != 0 {
			t.Fatalf("set %s: %s", u, stderr)
		}
	}

	log := logGit(t)
	if code, stdout, stderr := runCLI("land", "--plan", planPath); code != 0 {
		t.Fatalf("exit %d: %s\n%s", code, stderr, stdout)
	}
	merges := mergeLines(t, log)
	if len(merges) != 2 {
		t.Fatalf("want one merge per minion, got %d:\n%s", len(merges), strings.Join(merges, "\n"))
	}
	if !strings.Contains(merges[0], plan.LaneBranch("enc", "w1")) || !strings.Contains(merges[1], plan.LaneBranch("enc", "w2")) {
		t.Fatalf("w1 is first done, so it merges first:\n%s", strings.Join(merges, "\n"))
	}
}

// The live fleet: the lanes were cut before the ai/ prefix, so their branches
// hold the legacy shape. Land must merge them onto the ai/ integration branch,
// not fail trying a ref that is not there.
func TestLandMergesALegacyLaneBranchOntoTheIntegrationBranch(t *testing.T) {
	repo := gitRepo(t)
	fakeDM(t, "")
	planPath, _, _ := encounter(t, repo, strings.Replace(oneWorkerTwoUnits, "%REPO%", repo, 1))
	work := filepath.Join(t.TempDir(), "work")
	legacy := plan.LegacyLaneBranch("enc", "w1")
	if _, err := plan.GitRun(repo, "worktree", "add", "-b", legacy, work, "main"); err != nil {
		t.Fatal(err)
	}
	commitIn(t, work, "a.txt", "one\n", "A")
	commitIn(t, work, "c.txt", "two\n", "C")
	if _, err := plan.GitRun(repo, "worktree", "remove", work); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runCLI("up", "--no-dispatch", "--plan", planPath); code != 0 {
		t.Fatalf("up: %s", stderr)
	}
	for _, u := range []string{"A", "C"} {
		if code, _, stderr := runCLI("set", "unit", u, "done", "--plan", planPath); code != 0 {
			t.Fatalf("set %s: %s", u, stderr)
		}
	}

	code, stdout, stderr := runCLI("land", "--plan", planPath)
	if code != 0 {
		t.Fatalf("exit %d: %s\n%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "merged 2 units on "+plan.IntegrationBranch("enc")) {
		t.Fatalf("output:\n%s", stdout)
	}
	integration := plan.WorktreePath(repo, "enc", "integration")
	for _, f := range []string{"a.txt", "c.txt"} {
		if _, err := os.Stat(filepath.Join(integration, f)); err != nil {
			t.Fatalf("%s should be in the integration worktree: %v", f, err)
		}
	}
}

// Both lane shapes exist as refs at once, and the worktree holds the legacy
// one. Land must merge the branch the lane is on, not the empty ref beside it.
func TestLandMergesTheBranchTheWorktreeHolds(t *testing.T) {
	repo := gitRepo(t)
	fakeDM(t, "")
	planPath, _, _ := encounter(t, repo, strings.Replace(oneWorkerTwoUnits, "%REPO%", repo, 1))
	lane := plan.WorktreePath(repo, "enc", "w1")
	legacy := plan.LegacyLaneBranch("enc", "w1")
	if _, err := plan.GitRun(repo, "worktree", "add", "-b", legacy, lane, "main"); err != nil {
		t.Fatal(err)
	}
	commitIn(t, lane, "a.txt", "one\n", "A")
	commitIn(t, lane, "c.txt", "two\n", "C")
	if _, err := plan.GitRun(repo, "branch", plan.LaneBranch("enc", "w1"), "main"); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runCLI("up", "--no-dispatch", "--plan", planPath); code != 0 {
		t.Fatalf("up: %s", stderr)
	}
	for _, u := range []string{"A", "C"} {
		if code, _, stderr := runCLI("set", "unit", u, "done", "--plan", planPath); code != 0 {
			t.Fatalf("set %s: %s", u, stderr)
		}
	}

	code, stdout, stderr := runCLI("land", "--plan", planPath)
	if code != 0 {
		t.Fatalf("exit %d: %s\n%s", code, stderr, stdout)
	}
	integration := plan.WorktreePath(repo, "enc", "integration")
	for _, f := range []string{"a.txt", "c.txt"} {
		if _, err := os.Stat(filepath.Join(integration, f)); err != nil {
			t.Fatalf("%s should be in the integration worktree: %v", f, err)
		}
	}
}

// F9: the state records a branch the worktree is not on. land must merge the
// branch the worktree holds, not the empty ref the state names.
func TestLandMergesTheWorktreeBranchOverAStaleRecordedOne(t *testing.T) {
	repo := gitRepo(t)
	fakeDM(t, "")
	planPath, statePath, _ := encounter(t, repo, strings.Replace(oneWorkerTwoUnits, "%REPO%", repo, 1))
	lane := plan.WorktreePath(repo, "enc", "w1")
	ai := plan.LaneBranch("enc", "w1")
	if _, err := plan.GitRun(repo, "worktree", "add", "-b", ai, lane, "main"); err != nil {
		t.Fatal(err)
	}
	commitIn(t, lane, "a.txt", "one\n", "A")
	commitIn(t, lane, "c.txt", "two\n", "C")
	// The empty legacy ref the stale state names.
	if _, err := plan.GitRun(repo, "branch", plan.LegacyLaneBranch("enc", "w1"), "main"); err != nil {
		t.Fatal(err)
	}
	st, err := plan.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	st.Minions["w1"] = plan.MinionState{
		Status: "spawned", Branch: plan.LegacyLaneBranch("enc", "w1"),
		Worktree: lane, Head: "0000000", At: "now",
	}
	if err := plan.SaveState(statePath, st); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"A", "C"} {
		if code, _, stderr := runCLI("set", "unit", u, "done", "--plan", planPath); code != 0 {
			t.Fatalf("set %s: %s", u, stderr)
		}
	}

	code, stdout, stderr := runCLI("land", "--plan", planPath)
	if code != 0 {
		t.Fatalf("exit %d: %s\n%s", code, stderr, stdout)
	}
	integration := plan.WorktreePath(repo, "enc", "integration")
	for _, f := range []string{"a.txt", "c.txt"} {
		if _, err := os.Stat(filepath.Join(integration, f)); err != nil {
			t.Fatalf("%s should be in the integration worktree: %v", f, err)
		}
	}
}

// A passing review proves its fix. The fix was unproven, so land would skip it;
// the promotion makes it done so land merges the branch and lists it.
//
// A passing review is one that settled by running its own accept command and is
// done in the state. A verdict line is a sentence, not a command, so a
// verdict-only review promotes nothing, and a failing accept promotes nothing
// either.
func TestPassingReviewPromotesItsFixForLand(t *testing.T) {
	cases := []struct {
		name     string
		report   string
		accept   string // the review's accept; empty leaves the verdict to settle it
		promoted bool
	}{
		{name: "a passing accept promotes the fix", report: "Merge verdict: PASS\n", accept: "true", promoted: true},
		{name: "a failing accept promotes nothing", report: "Merge verdict: FAIL\n", accept: "false", promoted: false},
		{name: "a verdict-only review promotes nothing", report: "Merge verdict: PASS\n", promoted: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fakeDM(t, "r1:idle\n")
			dir := t.TempDir()
			planPath := filepath.Join(dir, ".dungeon", "plan.yaml")
			p := expanded(t)
			p.Repo = dir
			// The new rule: a review promotes only when it settled by running its
			// own accept, so a promoting fixture carries an accept command and no
			// verdict. A unit cannot set both.
			if tc.accept != "" {
				for i, u := range p.Units {
					if u.ID != "polish-review-2" {
						continue
					}
					p.Units[i].Verdict = ""
					p.Units[i].Accept = tc.accept
				}
				// The accept runs in the reviewer's lane, which reads in the
				// fixer's worktree.
				if err := os.MkdirAll(plan.WorktreePath(p.Repo, p.Encounter, "w1"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			report := dispatch.ReportPath(planPath, "polish-review-2")
			if err := os.MkdirAll(filepath.Dir(report), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(report, []byte(tc.report), 0o644); err != nil {
				t.Fatal(err)
			}
			st := &plan.State{Units: map[string]plan.UnitState{}, Minions: map[string]plan.MinionState{}}
			for _, u := range p.Units {
				if err := st.SetUnit(u.ID, "planned", ""); err != nil {
					t.Fatal(err)
				}
			}
			if err := st.SetUnit("polish-fix-1", "unproven", ""); err != nil {
				t.Fatal(err)
			}
			if err := st.SetUnit("polish-review-2", "working", ""); err != nil {
				t.Fatal(err)
			}

			o := dispatch.DispatchOpts{PlanPath: planPath, StatePath: filepath.Join(dir, "state.json"), AcceptTimeout: time.Minute}
			dispatch.Reconcile(t.Context(), fleet.New(), o, p, st, &dispatch.Digest{})

			landed := map[string]bool{}
			for _, u := range dispatch.Landable(p, st) {
				landed[u.ID] = true
			}
			if tc.promoted {
				if got := st.UnitStatus("polish-fix-1"); got != "done" {
					t.Fatalf("fix-1 is %q, want done after a passing review", got)
				}
				if note := st.Units["polish-fix-1"].Note; note != "proved by polish-review-2" {
					t.Fatalf("fix-1 note %q, want it to name the review", note)
				}
				if !landed["polish-fix-1"] {
					t.Fatalf("a promoted fix must be landable: %v", landed)
				}
			} else {
				if got := st.UnitStatus("polish-fix-1"); got != "unproven" {
					t.Fatalf("fix-1 is %q, a review that did not pass an accept must not promote it", got)
				}
				if landed["polish-fix-1"] {
					t.Fatalf("an unproven fix must not be landable: %v", landed)
				}
			}
		})
	}
}

// F18: a plan's own gate is bounded by --accept-timeout, and a gate that forks
// dies with its children instead of holding the land open past the limit.
func TestLandGateIsBoundedAndKillsItsChildren(t *testing.T) {
	planPath, _, repo := landSetup(t)
	commitIn(t, plan.WorktreePath(repo, "enc", "w1"), "a.txt", "one\n", "A")
	p := strings.Replace(twoWorkerPlan, "accept: test -f a.txt", "accept: sleep 4; true", 1)
	p = strings.Replace(p, "%REPO%", repo, 1)
	rewritePlan(t, planPath, p)
	if code, _, stderr := runCLI("set", "unit", "A", "done", "--plan", planPath); code != 0 {
		t.Fatalf("set: %s", stderr)
	}

	start := time.Now()
	code, stdout, stderr := runCLI("land", "--force", "--plan", planPath, "--accept-timeout", "1s")
	elapsed := time.Since(start)
	if code != 1 {
		t.Fatalf("exit %d, want 1: %s\n%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "BLOCKED A: sleep 4; true (timed out after 1s)") {
		t.Fatalf("a gate over its own limit must read BLOCKED:\n%s", stdout)
	}
	if strings.Contains(stdout, "FAIL A") {
		t.Fatalf("a timed out gate is not a failed one:\n%s", stdout)
	}
	if elapsed >= 2500*time.Millisecond {
		t.Fatalf("the gate ran for %v under a 1s --accept-timeout: its children must die with it", elapsed)
	}
}

// A land cut short by an interrupt is neither a pass nor a failure. The gate
// was never judged, so land says it was interrupted, exits 2, withholds the
// success line and records no landing.
func TestAnInterruptedLandSaysSoAndExitsNotZero(t *testing.T) {
	bin := buildDungeon(t)
	repo := gitRepo(t)
	fakeDM(t, "")

	gateDir := t.TempDir()
	gate := filepath.Join(gateDir, "gate.sh")
	pidFile := filepath.Join(gateDir, "gate.pid")
	script := "#!/bin/sh\necho $$ > '" + pidFile + "'\nsleep 8\ntrue\n"
	if err := os.WriteFile(gate, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	p := "encounter: enc\nrepo: " + repo + "\nbase: main\nharness: pi\nminions:\n  - {id: w1, role: worker, worktree: w1}\nunits:\n" +
		"  - id: A\n    minion: w1\n    paths: [a.txt]\n    goal: First change.\n    accept: " + gate + "\n"
	planPath, statePath, root := encounter(t, repo, p)
	t.Chdir(root)
	if code, _, stderr := runCLI("up", "--no-dispatch", "--plan", planPath); code != 0 {
		t.Fatalf("up: %s", stderr)
	}
	commitIn(t, plan.WorktreePath(repo, "enc", "w1"), "a.txt", "one\n", "A")
	if code, _, stderr := runCLI("set", "unit", "A", "done", "--plan", planPath); code != 0 {
		t.Fatalf("set: %s", stderr)
	}

	cmd := exec.Command(bin, "land", "--plan", planPath)
	cmd.Dir = root
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitForPid(t, pidFile) // the gate is running now
	if err := pidsig.SignalGroup(cmd.Process.Pid, syscall.SIGTERM); err != nil {
		t.Fatalf("signal the land: %v", err)
	}
	stopped := make(chan error, 1)
	go func() { stopped <- cmd.Wait() }()
	select {
	case err := <-stopped:
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 {
			t.Fatalf("land exit %v, want 2:\n%s", err, out.String())
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("the land did not stop after SIGTERM:\n%s", out.String())
	}

	text := out.String()
	if !strings.Contains(text, "interrupted: lanes still working, run dm plan land again") {
		t.Fatalf("the land must say it was interrupted:\n%s", text)
	}
	if strings.Contains(text, "FAIL") {
		t.Fatalf("a gate cut by the interrupt is not a failed gate:\n%s", text)
	}
	if strings.Contains(text, "nothing was pushed") {
		t.Fatalf("an interrupted land must not report the branch as ready:\n%s", text)
	}
	st, err := plan.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if u := st.Units["A"]; u.Landed != nil {
		t.Fatalf("A recorded a landing for a gate that was never judged: %+v", u.Landed)
	}
}

// --branch belongs to land --all. Passing it to one land must be refused, not
// silently ignored, so nobody believes it renamed anything.
func TestLandRefusesBranchWithoutAll(t *testing.T) {
	planPath, _, repo := landSetup(t)
	commitIn(t, plan.WorktreePath(repo, "enc", "w1"), "a.txt", "one\n", "A")
	if code, _, stderr := runCLI("set", "unit", "A", "done", "--plan", planPath); code != 0 {
		t.Fatalf("set: %s", stderr)
	}

	code, stdout, stderr := runCLI("land", "--branch", "enc/renamed", "--plan", planPath)
	if code != 2 {
		t.Fatalf("exit %d, want 2: %s\n%s", code, stderr, stdout)
	}
	if !strings.Contains(stderr, "land --all") {
		t.Fatalf("the refusal must say where --branch belongs:\n%s", stderr)
	}
	if !strings.Contains(stderr, "ai/<encounter>/integration") {
		t.Fatalf("the refusal must name the branch shape a single land merges onto:\n%s", stderr)
	}
	if strings.Contains(stdout, "merged") {
		t.Fatalf("a refused land must merge nothing:\n%s", stdout)
	}
	if _, err := plan.GitRun(repo, "rev-parse", "--verify", "refs/heads/enc/renamed"); err == nil {
		t.Fatalf("the refused branch must not exist")
	}
}

// unprovedPlan holds three done units with three different kinds of proof: A
// has none, B carries its own accept, and C belongs to an integrator, whose
// accept the schema forbids.
const unprovedPlan = `encounter: enc
repo: %REPO%
base: main
harness: pi
minions:
  - {id: w1, role: worker, worktree: w1}
  - {id: w2, role: worker, worktree: w2}
  - {id: merger, role: integrator, worktree: int}
units:
  - id: A
    minion: w1
    paths: [a.txt]
    goal: First change.
  - id: B
    minion: w2
    paths: [b.txt]
    goal: Second change.
    accept: test -f b.txt
  - id: C
    minion: merger
    goal: Merge the writers' branches.
`

// unprovedSetup cuts the lanes for unprovedPlan and gives each worker a commit,
// so land has something real to merge and a real accept to run.
func unprovedSetup(t *testing.T, src string) (planPath, statePath, repo string) {
	t.Helper()
	repo = gitRepo(t)
	fakeDM(t, "")
	planPath, statePath, _ = encounter(t, repo, strings.Replace(src, "%REPO%", repo, 1))
	if code, _, stderr := runCLI("up", "--no-dispatch", "--plan", planPath); code != 0 {
		t.Fatalf("up: %s", stderr)
	}
	commitIn(t, plan.WorktreePath(repo, "enc", "w1"), "a.txt", "one\n", "A")
	commitIn(t, plan.WorktreePath(repo, "enc", "w2"), "b.txt", "two\n", "B")
	return planPath, statePath, repo
}

// A unit whose done is a status somebody set has nothing behind it but that
// status. Land refuses it before it cuts a branch, names the unit and --force,
// and leaves no branch, no worktree and no landed record. --force lands it
// anyway, and the units that do carry proof are never refused.
func TestLandRefusesAUnitNothingProved(t *testing.T) {
	t.Run("refuses a unit nothing proved", func(t *testing.T) {
		planPath, statePath, repo := unprovedSetup(t, unprovedPlan)
		for _, u := range []string{"A", "B", "C"} {
			if code, _, stderr := runCLI("set", "unit", u, "done", "--plan", planPath); code != 0 {
				t.Fatalf("set %s: %s", u, stderr)
			}
		}

		code, stdout, stderr := runCLI("land", "--plan", planPath)
		if code != 1 {
			t.Fatalf("exit %d, want 1: %s\n%s", code, stderr, stdout)
		}
		if !strings.Contains(stdout, "unproved: A is done with no accept command") {
			t.Fatalf("the refusal must name the unit:\n%s", stdout)
		}
		if !strings.Contains(stdout, "--force") {
			t.Fatalf("the refusal must name the escape:\n%s", stdout)
		}
		if strings.Contains(stdout, "unproved: B") || strings.Contains(stdout, "unproved: C") {
			t.Fatalf("a unit with an accept and an integrator are proved, never refused:\n%s", stdout)
		}
		if strings.Contains(stdout, "merged") || strings.Contains(stdout, "nothing was pushed") {
			t.Fatalf("a refused land must claim no merge:\n%s", stdout)
		}
		if _, err := os.Stat(plan.WorktreePath(repo, "enc", "integration")); !os.IsNotExist(err) {
			t.Fatalf("a refused land must cut no integration worktree: %v", err)
		}
		if _, err := plan.GitRun(repo, "rev-parse", "--verify", "refs/heads/"+plan.IntegrationBranch("enc")); err == nil {
			t.Fatalf("a refused land must create no integration branch")
		}
		st, err := plan.LoadState(statePath)
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range []string{"A", "B", "C"} {
			if st.Units[u].Landed != nil {
				t.Fatalf("%s recorded a landing for a refused land: %+v", u, st.Units[u].Landed)
			}
		}
	})

	t.Run("--force lands it anyway", func(t *testing.T) {
		planPath, statePath, _ := unprovedSetup(t, unprovedPlan)
		for _, u := range []string{"A", "B", "C"} {
			if code, _, stderr := runCLI("set", "unit", u, "done", "--plan", planPath); code != 0 {
				t.Fatalf("set %s: %s", u, stderr)
			}
		}

		// --force skips the refusal only: every accept the plan declares is
		// still gated on the merged tree.
		code, stdout, stderr := runCLI("land", "--force", "--plan", planPath)
		if code != 0 {
			t.Fatalf("exit %d, want 0: %s\n%s", code, stderr, stdout)
		}
		if !strings.Contains(stdout, "merged 3 units on ai/enc/integration") {
			t.Fatalf("--force lands the refused unit:\n%s", stdout)
		}
		if !strings.Contains(stdout, "ok   B: test -f b.txt") {
			t.Fatalf("--force must still gate the accept:\n%s", stdout)
		}
		st, err := plan.LoadState(statePath)
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range []string{"A", "B", "C"} {
			if st.Units[u].Landed == nil {
				t.Fatalf("%s should be landed after --force", u)
			}
		}
	})

	t.Run("an accept is proof", func(t *testing.T) {
		withAccept := strings.Replace(unprovedPlan, "    goal: First change.\n",
			"    goal: First change.\n    accept: test -f a.txt\n", 1)
		planPath, statePath, _ := unprovedSetup(t, withAccept)
		for _, u := range []string{"A", "B"} {
			if code, _, stderr := runCLI("set", "unit", u, "done", "--plan", planPath); code != 0 {
				t.Fatalf("set %s: %s", u, stderr)
			}
		}

		code, stdout, stderr := runCLI("land", "--plan", planPath)
		if code != 0 {
			t.Fatalf("exit %d, want 0: %s\n%s", code, stderr, stdout)
		}
		if strings.Contains(stdout, "unproved") {
			t.Fatalf("a unit with its own accept is proved:\n%s", stdout)
		}
		if !strings.Contains(stdout, "ok   A: test -f a.txt") {
			t.Fatalf("its accept must be gated on the merged tree:\n%s", stdout)
		}
		st, err := plan.LoadState(statePath)
		if err != nil {
			t.Fatal(err)
		}
		if st.Units["A"].Landed == nil {
			t.Fatalf("A should be landed")
		}
	})

	t.Run("an integrator is exempt", func(t *testing.T) {
		planPath, statePath, _ := unprovedSetup(t, unprovedPlan)
		for _, u := range []string{"B", "C"} {
			if code, _, stderr := runCLI("set", "unit", u, "done", "--plan", planPath); code != 0 {
				t.Fatalf("set %s: %s", u, stderr)
			}
		}

		// C is done with no accept, which the schema forbids it to have.
		code, stdout, stderr := runCLI("land", "--plan", planPath)
		if code != 0 {
			t.Fatalf("exit %d, want 0: %s\n%s", code, stderr, stdout)
		}
		if strings.Contains(stdout, "unproved") {
			t.Fatalf("an integrator is exempt from the refusal:\n%s", stdout)
		}
		st, err := plan.LoadState(statePath)
		if err != nil {
			t.Fatal(err)
		}
		if st.Units["C"].Landed == nil {
			t.Fatalf("C should be landed")
		}
	})

	t.Run("names the loop's accept", func(t *testing.T) {
		// A loop fix carries no accept by design: its review judges it. One
		// marked done by hand is unproved, and the honest command is the one
		// its loop declares, which already ran in the fixer's worktree.
		src := `encounter: enc
repo: %REPO%
base: main
harness: pi
minions:
  - {id: w1, role: worker, worktree: w1}
  - {id: r1, role: reviewer, of: w1}
units:
  - id: A
    minion: w1
    paths: [a.txt]
    goal: First change.
    accept: test -f a.txt
loops:
  - {id: polish, reviewer: r1, fixer: w1, rounds: 1, focus: errors, accept: "true", paths: [a.txt]}
`
		repo := gitRepo(t)
		fakeDM(t, "")
		planPath, _, _ := encounter(t, repo, strings.Replace(src, "%REPO%", repo, 1))
		if code, _, stderr := runCLI("up", "--no-dispatch", "--plan", planPath); code != 0 {
			t.Fatalf("up: %s", stderr)
		}
		if code, _, stderr := runCLI("set", "unit", "polish-fix-1", "done", "--plan", planPath); code != 0 {
			t.Fatalf("set: %s", stderr)
		}

		code, stdout, stderr := runCLI("land", "--plan", planPath)
		if code != 1 {
			t.Fatalf("exit %d, want 1: %s\n%s", code, stderr, stdout)
		}
		if !strings.Contains(stdout, `loop polish's accept "true"`) {
			t.Fatalf("the refusal must name the loop's accept:\n%s", stdout)
		}
		if !strings.Contains(stdout, "--force") {
			t.Fatalf("the refusal must name the escape:\n%s", stdout)
		}
	})

	t.Run("a proved by note is proof", func(t *testing.T) {
		planPath, _, _ := unprovedSetup(t, unprovedPlan)
		if code, _, stderr := runCLI("set", "unit", "A", "done",
			"--note", "proved by polish-review-2", "--plan", planPath); code != 0 {
			t.Fatalf("set A: %s", stderr)
		}
		for _, u := range []string{"B", "C"} {
			if code, _, stderr := runCLI("set", "unit", u, "done", "--plan", planPath); code != 0 {
				t.Fatalf("set %s: %s", u, stderr)
			}
		}

		// PromoteLoopFix writes this note, and it only promotes on a review
		// that carries an accept, so the note is proof.
		code, stdout, stderr := runCLI("land", "--plan", planPath)
		if code != 0 {
			t.Fatalf("exit %d, want 0: %s\n%s", code, stderr, stdout)
		}
		if strings.Contains(stdout, "unproved") {
			t.Fatalf("a promoted loop fix is proved:\n%s", stdout)
		}
	})
}
