package dungeon

import (
	"dm/internal/plan"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// editPlanKDL is written the way an operator writes one: comments above and
// beside a node, blank lines between objects, and fields in the order a plan is
// read. Every edit test asserts the whole file, so a reformatted plan fails the
// test.
const editPlanKDL = `version 1

// Two writers, one door.
encounter "mount-the-door" // beside the encounter
repo "~/src/api"
base "main"

// A writer owns a worktree.
minion "w1" {
    role "worker"
    worktree "w1"
}

minion "r1" {
    role "reviewer"
    of "w1"
}

unit "admin-config" {
    minion "w1"
    paths "admin/**"
    // what it changes
    goal "Hold the admin-side login configuration." // beside the goal
}

unit "mount-login-surface" {
    minion "w1"
    deps "admin-config"
    // the files it owns
    paths "api/**" // beside the paths
    // what it changes
    goal "Mount the login surface."
    accept "go test ./api/..."
}

unit "contract-confirm-403" {
    minion "w1"
    deps "mount-login-surface"
    paths "api/publisherauthhttp/**"
    goal "A disabled login answers 403, and never says whether the account exists."
    accept "go test ./api/publisherauthhttp/..."
}
`

// editFixture writes a KDL plan under a fresh directory and returns its path.
func editFixture(t *testing.T, src string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "plan.kdl")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func runEdit(t *testing.T, src string, args ...string) (file string, code int, stdout, stderr string) {
	t.Helper()
	path := editFixture(t, src)
	code, stdout, stderr = runCLI(append([]string{"edit", "--plan", path}, args...)...)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data), code, stdout, stderr
}

func TestEditAddsAPathToList(t *testing.T) {
	after, code, stdout, stderr := runEdit(t, editPlanKDL, "unit", "contract-confirm-403", "--paths-add", "services/auth/**")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	want := strings.Replace(editPlanKDL,
		`    paths "api/publisherauthhttp/**"`,
		`    paths "api/publisherauthhttp/**" "services/auth/**"`, 1)
	if after != want {
		t.Fatalf("plan changed beyond the edit:\n%s",
			unifiedDiff("plan", planLines([]byte(want)), planLines([]byte(after)), 3))
	}
	if !strings.Contains(stdout, `+    paths "api/publisherauthhttp/**" "services/auth/**"`) {
		t.Fatalf("the diff should show the new path: %s", stdout)
	}
	if !strings.Contains(stdout, "ok: mount-the-door, 2 minions, 3 units") {
		t.Fatalf("the edit should report the plan is clean: %s", stdout)
	}
}

func TestEditAddsAPathBesideAComment(t *testing.T) {
	after, code, _, stderr := runEdit(t, editPlanKDL, "unit", "mount-login-surface", "--paths-add", "config/**")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	want := strings.Replace(editPlanKDL,
		`    paths "api/**" // beside the paths`,
		`    paths "api/**" "config/**" // beside the paths`, 1)
	if after != want {
		t.Fatalf("got:\n%s\nwant:\n%s", after, want)
	}
}

func TestEditInsertsAFieldTheUnitLacks(t *testing.T) {
	after, code, _, stderr := runEdit(t, editPlanKDL, "unit", "admin-config", "--accept", "go test ./admin/...")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	want := strings.Replace(editPlanKDL,
		"    goal \"Hold the admin-side login configuration.\" // beside the goal\n}",
		"    goal \"Hold the admin-side login configuration.\" // beside the goal\n    accept \"go test ./admin/...\"\n}", 1)
	if after != want {
		t.Fatalf("the new field should go last, before the closing brace:\n%s", after)
	}
}

// A scalar edit replaces the field's bytes only, so the comment above it and
// the comment beside it both survive.
func TestEditKeepsCommentsAroundAReplacedScalar(t *testing.T) {
	after, code, _, stderr := runEdit(t, editPlanKDL, "unit", "mount-login-surface",
		"--goal", "Mount the login surface and gate it on the configuration.")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	want := strings.Replace(editPlanKDL,
		"    // what it changes\n    goal \"Mount the login surface.\"\n",
		"    // what it changes\n    goal \"Mount the login surface and gate it on the configuration.\"\n", 1)
	if after != want {
		t.Fatalf("got:\n%s\nwant:\n%s", after, want)
	}
	for _, keep := range []string{
		"// Two writers, one door.\n",
		`encounter "mount-the-door" // beside the encounter`,
		`    paths "api/**" // beside the paths`,
		`    goal "Hold the admin-side login configuration." // beside the goal`,
	} {
		if !strings.Contains(after, keep) {
			t.Fatalf("%q was lost:\n%s", keep, after)
		}
	}
}

// A long goal is a KDL multi-line string, so it reviews as prose and reads back
// whole. The replaced span covers the block.
func TestEditWritesALongGoalAsABlock(t *testing.T) {
	long := strings.TrimSpace(strings.Repeat("word ", 30) + "end")
	after, code, _, stderr := runEdit(t, editPlanKDL, "unit", "mount-login-surface", "--goal", long)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	p, findings, err := plan.DecodeKDL([]byte(after))
	if err != nil || len(findings) > 0 {
		t.Fatalf("the edited plan does not read: %v %v", err, findings)
	}
	unit, ok := plan.FindUnit(p, "mount-login-surface")
	if !ok {
		t.Fatal("unit is gone")
	}
	if unit.Goal != long {
		t.Fatalf("goal round trip: got %q, want %q", unit.Goal, long)
	}
	want := "    // what it changes\n    goal \"\"\"\n        " + long + "\n    \"\"\"\n    accept"
	if !strings.Contains(after, want) {
		t.Fatalf("the goal should be a block at the field's indent:\n%s", after)
	}
}

// An edit that sets a paragraph goal writes the whole span as one block, and the
// field reads back as the paragraph.
func TestEditSetsAParagraphGoal(t *testing.T) {
	goal := "Mount the login surface.\nGate it on the configuration.\nRead it back whole."
	after, code, _, stderr := runEdit(t, editPlanKDL, "unit", "mount-login-surface", "--goal", goal)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	want := strings.Replace(editPlanKDL,
		"    goal \"Mount the login surface.\"\n",
		"    goal \"\"\"\n"+
			"        Mount the login surface.\n"+
			"        Gate it on the configuration.\n"+
			"        Read it back whole.\n"+
			"    \"\"\"\n", 1)
	if after != want {
		t.Fatalf("got:\n%s\nwant:\n%s", after, want)
	}
	p, findings, err := plan.DecodeKDL([]byte(after))
	if err != nil || len(findings) > 0 {
		t.Fatalf("the edited plan does not read: %v %v", err, findings)
	}
	unit, _ := plan.FindUnit(p, "mount-login-surface")
	if unit.Goal != goal {
		t.Fatalf("goal round trip: got %q, want %q", unit.Goal, goal)
	}
}

// A value with a quote or a backslash is quoted and escaped, and reads back as
// the same string.
func TestEditQuotesAValueThatNeedsIt(t *testing.T) {
	goal := `Say "hello" and pass C:\tmp`
	after, code, _, stderr := runEdit(t, editPlanKDL, "unit", "mount-login-surface", "--goal", goal)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	p, findings, err := plan.DecodeKDL([]byte(after))
	if err != nil || len(findings) > 0 {
		t.Fatalf("the edited plan does not read: %v %v", err, findings)
	}
	unit, _ := plan.FindUnit(p, "mount-login-surface")
	if unit.Goal != goal {
		t.Fatalf("goal round trip: got %q, want %q", unit.Goal, goal)
	}
}

func TestEditClearsAScalar(t *testing.T) {
	after, code, _, stderr := runEdit(t, editPlanKDL, "unit", "contract-confirm-403", "--goal", "")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if strings.Contains(after, "A disabled login answers 403") {
		t.Fatalf("the goal survived:\n%s", after)
	}
	want := strings.Replace(editPlanKDL,
		"    goal \"A disabled login answers 403, and never says whether the account exists.\"\n", "", 1)
	if after != want {
		t.Fatalf("the field after the removed one moved:\n%s", after)
	}
}

func TestEditInsertsAFieldOnAMinion(t *testing.T) {
	after, code, _, stderr := runEdit(t, editPlanKDL, "minion", "r1", "--tools", "read,bash,grep")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	want := strings.Replace(editPlanKDL,
		"minion \"r1\" {\n    role \"reviewer\"\n    of \"w1\"\n}",
		"minion \"r1\" {\n    role \"reviewer\"\n    of \"w1\"\n    tools \"read,bash,grep\"\n}", 1)
	if after != want {
		t.Fatalf("got:\n%s\nwant:\n%s", after, want)
	}
}

func TestEditRefusesAVerdictOnAWorker(t *testing.T) {
	after, code, stdout, stderr := runEdit(t, editPlanKDL, "unit", "admin-config", "--verdict", "Verdict: PASS")
	if code != 1 {
		t.Fatalf("exit %d, want 1 (a refused edit)", code)
	}
	if !strings.Contains(stderr, "E_VERDICT_ROLE") || !strings.Contains(stderr, "unchanged") {
		t.Fatalf("the refusal should name the finding: %q", stderr)
	}
	if after != editPlanKDL || stdout != "" {
		t.Fatal("a refused edit writes nothing and prints no diff")
	}
}

func TestEditRefusesAnEditThatAddsAFinding(t *testing.T) {
	after, code, _, stderr := runEdit(t, editPlanKDL, "unit", "mount-login-surface", "--deps-add", "ghost")
	if code != 1 {
		t.Fatalf("exit %d, want 1 (a refused edit)", code)
	}
	if !strings.Contains(stderr, "E_MISSING_DEP") {
		t.Fatalf("the refusal should name the finding: %q", stderr)
	}
	if after != editPlanKDL {
		t.Fatalf("a refused edit must not touch the plan:\n%s", after)
	}
}

func TestEditNamesAnUnknownUnit(t *testing.T) {
	after, code, _, stderr := runEdit(t, editPlanKDL, "unit", "ghost", "--paths-add", "x/**")
	if code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if !strings.Contains(stderr, "unit ghost is not in the plan") {
		t.Fatalf("stderr %q", stderr)
	}
	if after != editPlanKDL {
		t.Fatal("the plan changed")
	}
}

// Two nodes with the one id leave the editor no single span to change, so it
// refuses rather than editing the first.
func TestEditRefusesAnObjectFoundTwice(t *testing.T) {
	src := strings.Replace(editPlanKDL,
		`unit "contract-confirm-403"`,
		"unit \"mount-login-surface\"", 1)
	after, code, _, stderr := runEdit(t, src, "unit", "mount-login-surface", "--paths-add", "x/**")
	if code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if !strings.Contains(stderr, "mount-login-surface is in the plan twice") {
		t.Fatalf("stderr %q", stderr)
	}
	if after != src {
		t.Fatal("the plan changed")
	}
}

func TestEditRefusesToRemoveAnEntryTheUnitLacks(t *testing.T) {
	after, code, _, stderr := runEdit(t, editPlanKDL, "unit", "mount-login-surface", "--paths-rm", "db/**")
	if code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if !strings.Contains(stderr, `paths does not list "db/**"`) {
		t.Fatalf("stderr %q", stderr)
	}
	if after != editPlanKDL {
		t.Fatal("the plan changed")
	}
}

func TestEditRefusesAFlagForTheOtherKind(t *testing.T) {
	for _, c := range [][]string{
		{"unit", "mount-login-surface", "--role", "worker"},
		{"minion", "w1", "--paths-add", "api/**"},
	} {
		_, code, _, stderr := runEdit(t, editPlanKDL, c...)
		if code != 2 || !strings.Contains(stderr, "not a ") {
			t.Fatalf("%v: exit %d, stderr %q", c, code, stderr)
		}
	}
}

func TestEditNamesNoField(t *testing.T) {
	_, code, _, stderr := runEdit(t, editPlanKDL, "unit", "mount-login-surface")
	if code != 2 || !strings.Contains(stderr, "names no field to change") {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
}

func TestEditDryRunWritesNothing(t *testing.T) {
	after, code, stdout, stderr := runEdit(t, editPlanKDL, "unit", "mount-login-surface", "--paths-add", "db/**", "--dry-run")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if after != editPlanKDL {
		t.Fatalf("--dry-run wrote the plan:\n%s", after)
	}
	if !strings.Contains(stdout, `+    paths "api/**" "db/**"`) || !strings.Contains(stdout, "dry run: nothing written") {
		t.Fatalf("stdout %q", stdout)
	}
}

func TestEditIsIdempotent(t *testing.T) {
	after, code, stdout, stderr := runEdit(t, editPlanKDL, "unit", "mount-login-surface", "--paths-add", "api/**")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if after != editPlanKDL {
		t.Fatalf("an add that changes nothing must write nothing:\n%s", after)
	}
	if !strings.Contains(stdout, "nothing to change") {
		t.Fatalf("stdout %q", stdout)
	}
}

func TestEditKeepsCommentsAndBlankLines(t *testing.T) {
	after, code, _, stderr := runEdit(t, editPlanKDL, "unit", "contract-confirm-403", "--paths-add", "db/**")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, keep := range []string{
		"// Two writers, one door.\n",
		"// A writer owns a worktree.\n",
		"\n\nunit \"mount-login-surface\" {\n",
		"    // the files it owns\n",
	} {
		if !strings.Contains(after, keep) {
			t.Fatalf("%q was lost:\n%s", keep, after)
		}
	}
}

func TestEditWarnsWhenThePlanWasDispatched(t *testing.T) {
	path := editFixture(t, editPlanKDL)
	state := plan.State{
		Encounter: "mount-the-door",
		PlanHash:  strings.Repeat("ab", 32),
		Units:     map[string]plan.UnitState{},
		Minions:   map[string]plan.MinionState{},
	}
	if err := plan.SaveState(plan.StatePath(path), state); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runCLI("edit", "--plan", path, "unit", "mount-login-surface", "--paths-add", "db/**")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "so next and land need --force") {
		t.Fatalf("the drift warning is missing: %q", stdout)
	}
}

// A YAML plan is converted before the edit, so the operator edits one file and
// the plan moves to KDL.
func TestEditConvertsAYAMLPlanFirst(t *testing.T) {
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, ".dungeon", "mount-the-door", "plan.yaml")
	if err := os.MkdirAll(filepath.Dir(yamlPath), 0o755); err != nil {
		t.Fatal(err)
	}
	src := `encounter: mount-the-door
repo: ~/src/api
base: main
minions:
  - {id: w1, role: worker, worktree: w1}
units:
  - id: mount-login-surface
    minion: w1
    paths: [api/**]
    goal: Mount the login surface.
`
	if err := os.WriteFile(yamlPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)

	code, _, stderr := runCLI("edit", "unit", "mount-login-surface", "--paths-add", "db/**")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	kdlPath := filepath.Join(dir, ".dungeon", "mount-the-door", "plan.kdl")
	data, err := os.ReadFile(kdlPath)
	if err != nil {
		t.Fatalf("the YAML should have converted to KDL: %v", err)
	}
	if _, err := os.Stat(yamlPath); !os.IsNotExist(err) {
		t.Fatalf("the YAML should be gone: %v", err)
	}
	if !strings.Contains(string(data), `paths "api/**" "db/**"`) {
		t.Fatalf("the edit did not land in the KDL:\n%s", data)
	}
	p, findings, err := plan.DecodeKDL(data)
	if err != nil || len(findings) > 0 {
		t.Fatalf("the edited KDL does not read: %v %v", err, findings)
	}
	unit, _ := plan.FindUnit(p, "mount-login-surface")
	if len(unit.Paths) != 2 || unit.Paths[1] != "db/**" {
		t.Fatalf("paths %q", unit.Paths)
	}
}

// A YAML plan the model refuses cannot convert, so the editor names the reason
// instead of reading YAML as KDL.
func TestEditNamesAYAMLPlanThatDoesNotConvert(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plan.yaml")
	src := `encounter: broken
repo: ~/src/api
base: main
minions:
  - {id: w1, role: worker, worktree: w1}
units:
  - id: u
    minion: ghost
    goal: Nothing owns this.
`
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runCLI("edit", "--plan", path, "unit", "u", "--goal", "x")
	if code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if !strings.Contains(stderr, "must convert to KDL") || !strings.Contains(stderr, "ghost") {
		t.Fatalf("stderr %q", stderr)
	}
}

func TestUnifiedDiffGroupsHunks(t *testing.T) {
	before := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"}
	after := []string{"a", "B", "c", "d", "e", "f", "g", "h", "I", "j"}
	got := unifiedDiff("plan.yaml", before, after, 1)
	want := `--- a/plan.yaml
+++ b/plan.yaml
@@ -1,3 +1,3 @@
 a
-b
+B
 c
@@ -8,3 +8,3 @@
 h
-i
+I
 j
`
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

// depEditPlan takes deps in both KDL forms. The plan it names is written beside
// it, so a cross-plan dep resolves.
//
// The three units write one worktree, so they hold an order: local-one, then
// block-unit, then flow-unit. Without it the plan names two unordered writers
// on w1 and no loader accepts it.
const depEditPlan = `version 1

encounter "cross"
repo "~/src/api"
base "main"

minion "w1" {
    role "worker"
    worktree "w1"
}

unit "block-unit" {
    minion "w1"
    // the deps it waits on
    deps "local-one"
    paths "a/**"
    goal "Block deps."
}

unit "flow-unit" {
    minion "w1"
    deps "local-one"
    deps "block-unit"
    paths "b/**"
    goal "Flow deps."
}

unit "local-one" {
    minion "w1"
    paths "c/**"
    goal "Local."
}
`

const depEditOtherPlan = `encounter: other
repo: ~/src/other
base: main
minions:
  - {id: w1, role: worker, worktree: w1}
units:
  - id: rates
    minion: w1
    paths: [rates/**]
    goal: Rates.
`

// depPlanFile writes the dep plan and the plan it names into one directory, so
// a cross-plan dep has a file to resolve.
func depPlanFile(t *testing.T, src string) string {
	t.Helper()
	dir := t.TempDir()
	other := filepath.Join(dir, "other", "plan.yaml")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte(depEditOtherPlan), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "plan.kdl")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func editDepFile(t *testing.T, path string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	return runCLI(append([]string{"edit", "--plan", path}, args...)...)
}

func readPlan(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// withDep is depEditPlan with one unit's deps block replaced, so a test states
// the file it starts from.
func withDep(old, next string) string {
	return strings.Replace(depEditPlan, old, next, 1)
}

const crossDepFlag = "other/plan.yaml#rates"

// crossDepBlock is the two nodes a cross-plan dep writes: the local dep keeps
// its line and the cross dep is its own block.
const crossDepBlock = `    deps "local-one"
    deps {
        plan "other/plan.yaml"
        unit "rates"
    }`

func TestEditAddsACrossPlanDep(t *testing.T) {
	path := depPlanFile(t, depEditPlan)
	code, stdout, stderr := editDepFile(t, path, "unit", "block-unit", "--deps-add", crossDepFlag)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	want := withDep(`    deps "local-one"`, crossDepBlock)
	if got := readPlan(t, path); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if !strings.Contains(stdout, "+    deps {") || !strings.Contains(stdout, `+        unit "rates"`) {
		t.Fatalf("the diff should show the new dep: %s", stdout)
	}
	// The comment above the deps block stays above it.
	if !strings.Contains(readPlan(t, path), "    // the deps it waits on\n    deps \"local-one\"") {
		t.Fatalf("the comment above deps was lost:\n%s", readPlan(t, path))
	}
}

func TestEditRemovesACrossPlanDep(t *testing.T) {
	src := withDep(`    deps "local-one"`, crossDepBlock)
	path := depPlanFile(t, src)
	code, _, stderr := editDepFile(t, path, "unit", "block-unit", "--deps-rm", crossDepFlag)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if got := readPlan(t, path); got != depEditPlan {
		t.Fatalf("removing the dep should restore the plan:\n%s", got)
	}
}

// An add that changes nothing writes nothing: the flag value and the block
// entry must compare equal.
func TestEditAddIsIdempotentForADep(t *testing.T) {
	src := withDep(`    deps "local-one"`, crossDepBlock)
	path := depPlanFile(t, src)
	code, stdout, stderr := editDepFile(t, path, "unit", "block-unit", "--deps-add", crossDepFlag)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "nothing to change") {
		t.Fatalf("stdout %q", stdout)
	}
	if got := readPlan(t, path); got != src {
		t.Fatalf("an add that changes nothing must not write:\n%s", got)
	}
}

// A dep list that holds a block entry survives a set.
func TestEditSetsADepListThatHoldsAMapping(t *testing.T) {
	src := withDep(`    deps "local-one"`, crossDepBlock+`
    deps "extra"`)
	path := depPlanFile(t, src)
	code, _, stderr := editDepFile(t, path, "unit", "block-unit", "--deps-set", "local-one")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if got := readPlan(t, path); got != depEditPlan {
		t.Fatalf("got:\n%s\nwant:\n%s", got, depEditPlan)
	}
}

// A comment inside the deps block sits inside the span, so rewriting the block
// loses it. That is the one comment a list edit cannot keep, and the operator
// keeps it by putting it above the block.
func TestEditLosesACommentInsideARewrittenBlock(t *testing.T) {
	src := strings.Replace(depEditPlan, `    deps "local-one"
    paths "a/**"`, `    deps {
        // the rates table comes from here
        plan "other/plan.yaml"
        unit "rates"
    }
    paths "a/**"`, 1)
	path := depPlanFile(t, src)
	code, _, stderr := editDepFile(t, path, "unit", "block-unit", "--deps-set", "local-one")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	got := readPlan(t, path)
	if strings.Contains(got, "the rates table comes from here") {
		t.Fatalf("a comment inside the rewritten block must be documented as lost:\n%s", got)
	}
	if !strings.Contains(got, "    // the deps it waits on\n    deps \"local-one\"") {
		t.Fatalf("the comment above the block must survive:\n%s", got)
	}
	if _, findings, err := plan.DecodeKDL([]byte(got)); err != nil || len(findings) > 0 {
		t.Fatalf("the edited plan does not read: %v %v", err, findings)
	}
}

func TestEditRefusesToRemoveADepTheUnitLacks(t *testing.T) {
	path := depPlanFile(t, depEditPlan)
	code, _, stderr := editDepFile(t, path, "unit", "block-unit", "--deps-rm", crossDepFlag)
	if code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if !strings.Contains(stderr, `deps does not list "other/plan.yaml#rates"`) {
		t.Fatalf("stderr %q", stderr)
	}
	if got := readPlan(t, path); got != depEditPlan {
		t.Fatal("the plan changed")
	}
}

func TestEditRefusesACrossPlanDepOnAMissingPlan(t *testing.T) {
	path := depPlanFile(t, depEditPlan)
	code, _, stderr := editDepFile(t, path, "unit", "block-unit", "--deps-add", "nope/plan.yaml#rates")
	if code != 1 {
		t.Fatalf("exit %d, want 1 (a refused edit)", code)
	}
	if !strings.Contains(stderr, "E_DEP_PLAN") || !strings.Contains(stderr, "unchanged") {
		t.Fatalf("the refusal should name the finding: %q", stderr)
	}
	if got := readPlan(t, path); got != depEditPlan {
		t.Fatal("a refused edit must not touch the plan")
	}
}

func TestEditRefusesACrossPlanDepOnAMissingUnit(t *testing.T) {
	path := depPlanFile(t, depEditPlan)
	code, _, stderr := editDepFile(t, path, "unit", "block-unit", "--deps-add", "other/plan.yaml#nope")
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !strings.Contains(stderr, "E_DEP_UNIT") {
		t.Fatalf("the refusal should name the finding: %q", stderr)
	}
}

func TestEditRefusesADepWithAnEmptySide(t *testing.T) {
	for _, v := range []string{"other/plan.yaml#", "#rates"} {
		path := depPlanFile(t, depEditPlan)
		code, _, stderr := editDepFile(t, path, "unit", "block-unit", "--deps-add", v)
		if code != 2 {
			t.Fatalf("%q: exit %d, want 2", v, code)
		}
		if !strings.Contains(stderr, "both sides") {
			t.Fatalf("%q: stderr %q", v, stderr)
		}
		if got := readPlan(t, path); got != depEditPlan {
			t.Fatalf("%q: the plan changed", v)
		}
	}
}

// --verdict ” removes the node: the empty value is the delete a scalar flag
// carries.
func TestEditRemovesAVerdictNode(t *testing.T) {
	src := `version 1

encounter "enc"
repo "~/src/api"
base "main"

minion "w1" {
    role "worker"
    worktree "w1"
}

minion "r1" {
    role "reviewer"
    of "w1"
}

unit "u" {
    minion "w1"
    paths "a/**"
    goal "Do it."
}

unit "review" {
    minion "r1"
    deps "u"
    // the line the review must print
    verdict "Verdict: PASS" // beside the verdict
}
`
	after, code, _, stderr := runEdit(t, src, "unit", "review", "--verdict", "")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	// The node's line goes with its beside comment. The comment above it is
	// outside the span, so it stays, as it did in the YAML editor.
	want := strings.Replace(src,
		"    verdict \"Verdict: PASS\" // beside the verdict\n", "", 1)
	if after != want {
		t.Fatalf("the verdict line should be gone, its head comment kept:\n%s", after)
	}
}

func TestEditSetsAPathList(t *testing.T) {
	after, code, _, stderr := runEdit(t, editPlanKDL, "unit", "contract-confirm-403", "--paths-set", "api/**")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	want := strings.Replace(editPlanKDL,
		`    paths "api/publisherauthhttp/**"`,
		`    paths "api/**"`, 1)
	if after != want {
		t.Fatalf("got:\n%s\nwant:\n%s", after, want)
	}
}

// A block's span is the whole block, so the next edit replaces all of it and
// leaves no closing delimiter behind.
func TestEditReplacesAWholeBlock(t *testing.T) {
	first, code, _, stderr := runEdit(t, editPlanKDL, "unit", "mount-login-surface", "--goal", "one\ntwo\nthree")
	if code != 0 {
		t.Fatalf("first edit: exit %d: %s", code, stderr)
	}
	second, code, _, stderr := runEdit(t, first, "unit", "mount-login-surface", "--goal", "Back to one line.")
	if code != 0 {
		t.Fatalf("second edit: exit %d: %s", code, stderr)
	}
	if strings.Contains(second, `"""`) {
		t.Fatalf("the block left a delimiter behind:\n%s", second)
	}
	p, findings, err := plan.DecodeKDL([]byte(second))
	if err != nil || len(findings) > 0 {
		t.Fatalf("the edited plan does not read: %v %v", err, findings)
	}
	unit, _ := plan.FindUnit(p, "mount-login-surface")
	if unit.Goal != "Back to one line." {
		t.Fatalf("goal round trip: got %q", unit.Goal)
	}
}
