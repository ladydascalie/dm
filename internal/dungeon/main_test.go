package dungeon

import (
	"bytes"
	"dm/internal/dispatch"
	"dm/internal/fleet"
	"dm/internal/plan"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestMain isolates the suite from the operator's worktrunk config. The
// config keeps dungeon's own worktree convention and adds no hooks: a post-start
// hook would run inside a test repo and race the temp directory cleanup.
func TestMain(m *testing.M) {
	// transport.Dial spawns os.Executable() as a dm server when a session has
	// no socket. This package never hosts one: the tests open a peer instead.
	// A spawn that reached here exits at once, so the dial fails loudly rather
	// than running the suite inside the process that spawned it.
	if len(os.Args) > 1 && os.Args[1] == "__server" {
		fmt.Fprintln(os.Stderr, "dungeon tests never host a dm server")
		os.Exit(1)
	}
	dir, err := os.MkdirTemp("", "dungeon-wt")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	cfg := filepath.Join(dir, "config.toml")
	isolated := `skip-shell-integration-prompt = true
worktree-path = "{{ repo_path }}/../{{ repo }}.worktrees/{{ branch | sanitize }}"
`
	if err := os.WriteFile(cfg, []byte(isolated), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	// No test may reach the operator's live session by accident: an unset
	// DM_STATE would dial the real one. A test that needs the backend opens a
	// peer, which pins its own root.
	state, err := os.MkdirTemp("", "dungeon-state")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	mustSetenv("DM_STATE", state)
	mustSetenv("WORKTRUNK_CONFIG_PATH", cfg)
	mustSetenv("DM_PANE", "w9:p9") // every dispatch has a parent pane
	mustUnsetenv("DM_SESSION")     // never inherit the operator's dm session
	// The suite runs in whatever pane started it, and a lane's pane carries the
	// lane marker. A test in a lane is not the lane: clear it, so the nested
	// guard does not refuse every plan command this package runs. A test that
	// wants the marker sets it with t.Setenv.
	for _, name := range dispatch.LaneVars {
		mustUnsetenv(name)
	}
	// A CI runner has no user.name or user.email, and the land tests make
	// commits through the engine rather than a helper that sets them. The engine
	// command takes the process environment, so the package pins the global git
	// config to the null device here: a signer in the operator's ~/.gitconfig
	// must not stall a merge in a temp repo.
	mustSetenv("GIT_AUTHOR_NAME", "test")
	mustSetenv("GIT_AUTHOR_EMAIL", "test@example.com")
	mustSetenv("GIT_COMMITTER_NAME", "test")
	mustSetenv("GIT_COMMITTER_EMAIL", "test@example.com")
	mustSetenv("GIT_CONFIG_GLOBAL", os.DevNull)
	code := m.Run()
	removeSharedDungeon()
	for _, path := range []string{dir, state} {
		if err := os.RemoveAll(path); err != nil {
			fmt.Fprintln(os.Stderr, err)
			code = 2
		}
	}
	os.Exit(code)
}

// mustSetenv sets an environment variable or ends the suite. An unset DM_STATE
// would make a child dial the operator's live session.
func mustSetenv(name, value string) {
	if err := os.Setenv(name, value); err != nil {
		fmt.Fprintf(os.Stderr, "dungeon tests: %v\n", err)
		os.Exit(2)
	}
}

func mustUnsetenv(name string) {
	if err := os.Unsetenv(name); err != nil {
		fmt.Fprintf(os.Stderr, "dungeon tests: %v\n", err)
		os.Exit(2)
	}
}

// mustSetUnit records a unit status, or ends the test: a status the state
// refuses means the test built the wrong table.
func mustSetUnit(t *testing.T, st *plan.State, id, status, note string) {
	t.Helper()
	if err := st.SetUnit(id, status, note); err != nil {
		t.Fatal(err)
	}
}

func writePlan(t *testing.T, src string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "plan.yaml")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func runCLI(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestCheckClean(t *testing.T) {
	code, stdout, _ := runCLI("check", writePlan(t, goodPlan))
	if code != 0 {
		t.Fatalf("exit %d, want 0", code)
	}
	if !strings.Contains(stdout, "ok: fix-auth-timeouts, 5 minions, 5 units") {
		t.Fatalf("unexpected output: %q", stdout)
	}
}

func TestCheckFindings(t *testing.T) {
	broken := strings.Replace(goodPlan, "    minion: w1\n    paths: [apps/api/**]",
		"    minion: scout\n    paths: [apps/api/**]", 1)
	code, stdout, _ := runCLI("check", writePlan(t, broken))
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !strings.Contains(stdout, "E_DM_PLAYS_MINION") {
		t.Fatalf("output should name the code: %q", stdout)
	}
}

func TestCheckJSON(t *testing.T) {
	code, stdout, _ := runCLI("check", "--json", writePlan(t, goodPlan))
	if code != 0 {
		t.Fatalf("exit %d, want 0", code)
	}
	var got []plan.Finding
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("not JSON: %v in %q", err, stdout)
	}
	if len(got) == 0 {
		t.Fatal("the recon and the unproven reviews are advice, so the JSON carries it")
	}
	for _, f := range got {
		if !f.Advice() {
			t.Fatalf("want advice only, got %v", f)
		}
	}
}

func TestCheckMissingFile(t *testing.T) {
	code, stdout, stderr := runCLI("check", filepath.Join(t.TempDir(), "nope.yaml"))
	if code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if stdout != "" {
		t.Fatalf("nothing should go to stdout: %q", stdout)
	}
	if !strings.Contains(stderr, "nope.yaml") {
		t.Fatalf("stderr should name the file: %q", stderr)
	}
}

func TestCheckPositionalBeatsDefault(t *testing.T) {
	code, _, _ := runCLI("check", writePlan(t, goodPlan))
	if code != 0 {
		t.Fatalf("exit %d, want 0", code)
	}
}

func TestUsage(t *testing.T) {
	if code, _, _ := runCLI(); code != 2 {
		t.Fatalf("no args: exit %d, want 2", code)
	}
	if code, _, _ := runCLI("dance"); code != 2 {
		t.Fatalf("unknown command: exit %d, want 2", code)
	}
	if code, stdout, _ := runCLI("help"); code != 0 || !strings.Contains(stdout, "dm plan check") {
		t.Fatalf("help: exit %d, output %q", code, stdout)
	}
}

func TestSetWritesStateAndStatusReadsIt(t *testing.T) {
	path := writePlan(t, goodPlan)
	state := filepath.Join(t.TempDir(), "state.json")

	code, stdout, stderr := runCLI("set", "unit", "api-timeout", "working",
		"--note", "brief written", "--plan", path, "--state", state)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "api-timeout working (was planned)") {
		t.Fatalf("output %q", stdout)
	}

	code, stdout, _ = runCLI("status", "--plan", path, "--state", state)
	if code != 0 {
		t.Fatalf("status exit %d", code)
	}
	if !strings.Contains(stdout, "WORKING (1)") || !strings.Contains(stdout, "brief written") {
		t.Fatalf("status output:\n%s", stdout)
	}
}

func TestSetRefusesUnknownIDsAndStatuses(t *testing.T) {
	path := writePlan(t, goodPlan)
	state := filepath.Join(t.TempDir(), "state.json")
	if code, _, _ := runCLI("set", "unit", "nope", "working", "--plan", path, "--state", state); code != 2 {
		t.Fatalf("unknown unit: exit %d, want 2", code)
	}
	if code, _, _ := runCLI("set", "unit", "recon", "complete", "--plan", path, "--state", state); code != 2 {
		t.Fatalf("unknown status: exit %d, want 2", code)
	}
	if code, _, _ := runCLI("set", "minion", "nope", "busy", "--plan", path, "--state", state); code != 2 {
		t.Fatalf("unknown minion: exit %d, want 2", code)
	}
	if code, _, _ := runCLI("set", "cat", "recon", "busy", "--plan", path, "--state", state); code != 2 {
		t.Fatalf("unknown kind: exit %d, want 2", code)
	}
}

func TestSetWarnsWhenNoAgentIsInThePane(t *testing.T) {
	path := writePlan(t, goodPlan)
	state := filepath.Join(t.TempDir(), "state.json")
	fakeDM(t, "")

	code, _, stderr := runCLI("set", "unit", "api-timeout", "working", "--plan", path, "--state", state)
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(stderr, "no live agent") {
		t.Fatalf("stderr %q", stderr)
	}
}

func TestStatusJSONShowsPanes(t *testing.T) {
	path := writePlan(t, goodPlan)
	state := filepath.Join(t.TempDir(), "state.json")
	fakeDM(t, "w1:working\n")
	if code, _, stderr := runCLI("set", "unit", "api-timeout", "working", "--plan", path, "--state", state); code != 0 {
		t.Fatalf("set: %s", stderr)
	}

	code, stdout, _ := runCLI("status", "--json", "--plan", path, "--state", state)
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	var snap plan.Snapshot
	if err := json.Unmarshal([]byte(stdout), &snap); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	var found plan.UnitRow
	for _, u := range snap.Units {
		if u.ID == "api-timeout" {
			found = u
		}
	}
	if found.Pane != "w9:p2" || found.Agent != "working" {
		t.Fatalf("row %+v", found)
	}
}

func TestStatusRefusesABrokenPlan(t *testing.T) {
	broken := strings.Replace(goodPlan, "    minion: w1\n    paths: [apps/api/**]",
		"    minion: scout\n    paths: [apps/api/**]", 1)
	code, stdout, stderr := runCLI("status", "--plan", writePlan(t, broken))
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if stdout != "" {
		t.Fatalf("no table for a broken plan: %q", stdout)
	}
	if !strings.Contains(stderr, "E_DM_PLAYS_MINION") {
		t.Fatalf("stderr should name the finding: %q", stderr)
	}
}

func TestStateEncounterMismatch(t *testing.T) {
	path := writePlan(t, goodPlan)
	state := filepath.Join(t.TempDir(), "state.json")
	other := plan.State{Encounter: "something-else", Units: map[string]plan.UnitState{}, Minions: map[string]plan.MinionState{}}
	if err := plan.SaveState(state, other); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runCLI("set", "unit", "recon", "working", "--plan", path, "--state", state)
	if code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if !strings.Contains(stderr, "something-else") {
		t.Fatalf("stderr %q", stderr)
	}
}

// fleet.Open is the one place a backend is chosen. dm is the only backend, so a
// name that quit dungeon is refused in one line and an unknown name says what
// the flag wants.
func TestOpenMuxSelectsTheBackend(t *testing.T) {
	t.Setenv("DM_SESSION", "")

	if _, err := fleet.Open("dm"); err != nil {
		t.Fatalf("--mux dm: %v", err)
	}
	if _, err := fleet.Open(""); err != nil {
		t.Fatalf("no --mux: %v", err)
	}
	for _, retired := range []string{"herdr", "tmux"} {
		_, err := fleet.Open(retired)
		if err == nil || !strings.Contains(err.Error(), "retired") {
			t.Fatalf("--mux %s: %v, want a retirement refusal", retired, err)
		}
	}
	if _, err := fleet.Open("screen"); err == nil || !strings.Contains(err.Error(), "unknown mux") {
		t.Fatalf("unknown backend: %v", err)
	}

	// status is read-only, so it is the command an operator points at the
	// fleet. Its --mux flag must reach the fleet probe.
	path := writePlan(t, goodPlan)
	state := filepath.Join(t.TempDir(), "state.json")
	fakeDM(t, "w1:working\n")

	statusAgent := func(args ...string) string {
		t.Helper()
		code, stdout, stderr := runCLI(append([]string{
			"status", "--json",
			"--plan", path, "--state", state,
		}, args...)...)
		if code != 0 {
			t.Fatalf("status %v exit %d: %s", args, code, stderr)
		}
		var snap plan.Snapshot
		if err := json.Unmarshal([]byte(stdout), &snap); err != nil {
			t.Fatalf("status %v is not JSON: %v", args, err)
		}
		for _, u := range snap.Units {
			if u.ID == "api-timeout" {
				return u.Agent
			}
		}
		t.Fatalf("status %v has no api-timeout row", args)
		return ""
	}

	if got := statusAgent("--mux", "dm"); got != "working" {
		t.Fatalf("status --mux dm agent = %q, want working", got)
	}
	if got := statusAgent(); got != "working" {
		t.Fatalf("status agent = %q, want working", got)
	}
	if code, _, stderr := runCLI("status", "--mux", "tmux", "--plan", path, "--state", state); code != 2 || !strings.Contains(stderr, "retired") {
		t.Fatalf("status --mux tmux: exit %d, %q, want a retirement refusal", code, stderr)
	}
}

// A status word outside the boundary's vocabulary is unknown, never guessed.
func TestParseDMStateRefusesToGuess(t *testing.T) {
	cases := map[string]plan.AgentState{
		"working": plan.AgentWorking,
		"idle":    plan.AgentIdle,
		"blocked": plan.AgentBlocked,
		"done":    plan.AgentDone,
		"busy":    plan.AgentUnknown,
		"":        plan.AgentUnknown,
	}
	for in, want := range cases {
		if got := fleet.ParseState(in); got != want {
			t.Fatalf("parseDMState(%q) = %q, want %q", in, got, want)
		}
	}
}

// PingCommand owns the shell quoting, so a message arrives literally whatever
// it carries.
func TestPingCommandQuotesForTheShell(t *testing.T) {
	message := "cost $5, `id`, a 'quote' and\na newline"
	line := fleet.New().PingCommand("w9:p1", message)
	const prefix = "dm write-to w9:p1 --msg "
	if !strings.HasPrefix(line, prefix) {
		t.Fatalf("PingCommand = %q, want the dm write-to prefix", line)
	}
	// A real shell evaluates the quoting: what it delivers must be the message,
	// byte for byte.
	quoted := strings.TrimSuffix(line[len(prefix):], " --enter")
	out, err := exec.Command("sh", "-c", "printf %s "+quoted).Output()
	if err != nil {
		t.Fatalf("sh: %v", err)
	}
	if string(out) != message {
		t.Fatalf("the shell delivered %q, want %q", out, message)
	}
}

// rewritePlan replaces a plan with new YAML source and converts it, so a test
// can edit a plan after a read has moved it to KDL.
func rewritePlan(t *testing.T, planPath, src string) {
	t.Helper()
	tmp := filepath.Join(t.TempDir(), "plan.yaml")
	if err := os.WriteFile(tmp, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	kdl, err := plan.Convert(tmp)
	if err != nil {
		t.Fatalf("convert the new plan: %v", err)
	}
	data, err := os.ReadFile(kdl)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(planPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
}
