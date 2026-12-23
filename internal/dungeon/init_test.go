package dungeon

import (
	"dm/internal/plan"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// initPlanPath is the plan a bare init writes: KDL is the format every command
// reads, and a new plan is KDL only.
func initPlanPath(dir string) string {
	return filepath.Join(dir, ".dungeon", "plan.kdl")
}

func TestInitWritesAPlanThatValidates(t *testing.T) {
	dir := t.TempDir()

	code, stdout, stderr := runCLI("init", "--dir", dir)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "dm plan check") {
		t.Fatalf("init should say what to run next: %q", stdout)
	}
	if !strings.Contains(stdout, ".dungeon/plan.kdl") {
		t.Fatalf("init should name the KDL it wrote: %q", stdout)
	}

	planPath := initPlanPath(dir)
	data, err := os.ReadFile(planPath)
	if err != nil {
		t.Fatalf("init must write .dungeon/plan.kdl: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".dungeon", "plan.yaml")); !os.IsNotExist(err) {
		t.Fatalf("init must write no YAML: %v", err)
	}
	if !strings.HasPrefix(string(data), "version 1\n") {
		t.Fatalf("the starter must open with version 1:\n%s", data)
	}
	// The commented examples the YAML starter carried are still there, in KDL.
	for _, want := range []string{`// minion "r1" {`, `// unit "first-change" {`} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("the starter should carry the commented example %q:\n%s", want, data)
		}
	}

	// The file parses through the decoder and validates.
	p, findings, err := plan.DecodeFile(planPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) > 0 {
		t.Fatalf("the starter plan must decode: %v", findings)
	}
	if got := plan.Validate(p); len(got) > 0 {
		t.Fatalf("the starter plan must validate: %v", got)
	}
	if p.Encounter == "" || p.Repo == "" || p.Base == "" {
		t.Fatalf("starter plan is missing identity: %+v", p)
	}
	if len(p.Minions) != 1 || p.Minions[0].Role != "worker" {
		t.Fatalf("starter should hold one worker, got %+v", p.Minions)
	}
}

func TestInitDetectsRepoAndBranch(t *testing.T) {
	repo := gitRepo(t) // initialised on main
	code, _, stderr := runCLI("init", "--dir", repo)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	p, _, err := plan.DecodeFile(initPlanPath(repo))
	if err != nil {
		t.Fatal(err)
	}
	if p.Base != "main" {
		t.Fatalf("base %q, want main", p.Base)
	}
	if p.Repo != repo {
		t.Fatalf("repo %q, want %q", p.Repo, repo)
	}
	if p.Encounter != slug(filepath.Base(repo)) {
		t.Fatalf("encounter %q, want the repo name", p.Encounter)
	}
}

func TestInitRefusesToOverwrite(t *testing.T) {
	dir := t.TempDir()
	if code, _, _ := runCLI("init", "--dir", dir); code != 0 {
		t.Fatalf("first init failed")
	}
	code, _, stderr := runCLI("init", "--dir", dir)
	if code != 2 || !strings.Contains(stderr, "already exists") || !strings.Contains(stderr, "plan.kdl") {
		t.Fatalf("exit %d: %q", code, stderr)
	}
	if code, _, _ := runCLI("init", "--dir", dir, "--force"); code != 0 {
		t.Fatalf("--force should replace the plan")
	}
}

// An existing plan in either format refuses, and --force replaces it: the old
// YAML goes, because two plans in one directory is an ambiguity every read
// refuses.
func TestInitRefusesAnExistingYAMLPlan(t *testing.T) {
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, ".dungeon", "plan.yaml")
	if err := os.MkdirAll(filepath.Dir(yamlPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(yamlPath, []byte("encounter: old\nrepo: /old\nbase: main\nminions: []\nunits: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, _, stderr := runCLI("init", "--dir", dir)
	if code != 2 || !strings.Contains(stderr, "already exists") || !strings.Contains(stderr, "plan.yaml") {
		t.Fatalf("an existing YAML plan must refuse init: exit %d: %q", code, stderr)
	}
	if _, err := os.Stat(initPlanPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("a refused init must write no KDL: %v", err)
	}

	if code, _, stderr := runCLI("init", "--dir", dir, "--force"); code != 0 {
		t.Fatalf("--force should replace the YAML plan: %s", stderr)
	}
	if _, err := os.Stat(yamlPath); !os.IsNotExist(err) {
		t.Fatalf("--force must remove the old YAML: %v", err)
	}
	if _, findings, err := plan.DecodeFile(initPlanPath(dir)); err != nil || len(findings) > 0 {
		t.Fatalf("the replaced plan must read: %v %v", err, findings)
	}
}

func TestInitRefusesAYAMLPath(t *testing.T) {
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, ".dungeon", "plan.yaml")

	code, _, stderr := runCLI("init", "--dir", dir, "--plan", yamlPath)
	if code != 2 {
		t.Fatalf("exit %d, want 2: %s", code, stderr)
	}
	if !strings.Contains(stderr, "a new plan is KDL") {
		t.Fatalf("the refusal must name the rule: %q", stderr)
	}
	if !strings.Contains(stderr, "plan.kdl") {
		t.Fatalf("the refusal must name the path to write: %q", stderr)
	}
	if _, err := os.Stat(yamlPath); !os.IsNotExist(err) {
		t.Fatalf("a refused init must write nothing: %v", err)
	}
	if _, err := os.Stat(initPlanPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("a refused init must write no KDL: %v", err)
	}
}

func TestInitKeepsTheRunOutOfGit(t *testing.T) {
	dir := t.TempDir()
	if code, _, _ := runCLI("init", "--dir", dir); code != 0 {
		t.Fatal("init failed")
	}
	ignore, err := os.ReadFile(filepath.Join(dir, ".dungeon", ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"state.json", "briefs/", "reports/", "sessions/", "export.html"} {
		if !strings.Contains(string(ignore), want) {
			t.Fatalf(".dungeon/.gitignore should ignore %q:\n%s", want, ignore)
		}
	}
	for _, plan := range []string{"plan.kdl", "plan.yaml"} {
		if strings.Contains(string(ignore), plan) {
			t.Fatalf("the plan belongs in git, %q must not be ignored", plan)
		}
	}
}

func TestInitEncounterOverride(t *testing.T) {
	dir := t.TempDir()
	if code, _, stderr := runCLI("init", "--dir", dir, "--encounter", "My Thing"); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	p, _, err := plan.DecodeFile(initPlanPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if p.Encounter != "my-thing" {
		t.Fatalf("encounter %q, want my-thing: it names ai/<encounter>/<minion>", p.Encounter)
	}
}

// A repo path is the one starter value init does not control. It goes through
// the plan reader's own escapes, so a quote or a backslash cannot break the
// plan it writes.
func TestInitQuotesTheRepoForThePlanReader(t *testing.T) {
	for _, repo := range []string{`/plain/path`, `/with "quotes"`, `back\slash`, "line\nbreak"} {
		src := "version 1\nencounter \"e\"\nrepo " + kdlQuote(repo) + "\nbase \"main\"\nminion \"w1\" {\n    role \"worker\"\n    worktree \"w1\"\n}\n"
		p, findings, err := plan.DecodeKDL([]byte(src))
		if err != nil {
			t.Fatalf("repo %q: the starter does not parse: %v", repo, err)
		}
		if len(findings) > 0 {
			t.Fatalf("repo %q: findings: %v", repo, findings)
		}
		if p.Repo != repo {
			t.Fatalf("repo read back as %q, want %q", p.Repo, repo)
		}
	}
}
