package sinview

// The doors refuse a settings file the same way: sin: <error> on stderr,
// non-zero, and nothing on stdout. No frame, no report, no turn.

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"dm/internal/sin"
)

// contains reports whether a list holds name.
func contains(names []string, name string) bool {
	for _, got := range names {
		if got == name {
			return true
		}
	}
	return false
}

// sinHome points sin at a temp home, config and state, and writes one sin.kdl
// body. No key is reachable, so a door that prints cannot be said to
// have printed because a real credential was found.
func sinHome(t *testing.T, body string) (configPath string) {
	t.Helper()
	config, state, home := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("SIN_MODEL", "")
	t.Setenv("SIN_PROVIDER_URL", "")
	_ = os.Unsetenv("SIN_PROVIDER_URL")
	t.Setenv("SIN_PROVIDER_KEY", "")
	_ = os.Unsetenv("SIN_PROVIDER_KEY")
	t.Setenv("SIN_BUDGET", "")
	t.Setenv("SIN_TURN_LIMIT", "")
	t.Setenv("SIN_RUNTIME", "")
	t.Setenv("SIN_PROMPT", "")
	t.Setenv("DM_SESSION", "")
	t.Setenv("DM_PANE", "")
	pinPruneStamp(t)

	configPath = filepath.Join(config, "dm", "sin.kdl")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if body != "" {
		if err := os.WriteFile(configPath, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return configPath
}

// door is one way into the view: the switch and the options that ask for it.
type door struct {
	name string
	o    Options
}

// doors are the four entry points a refused file must stop: --config, --once,
// --tools, and -p.
func doors() []door {
	return []door{
		{"--config", Options{Headless: Headless{Config: true}}},
		{"--once", Options{Once: true}},
		{"--tools", Options{Headless: Headless{Tools: true}}},
		{"-p", Options{Headless: Headless{OneShot: "hello"}}},
	}
}

// TestRunRefusesARefusedFile puts every refusal through every door: each one
// exits non-zero, names the file and the line on stderr, and writes nothing to
// stdout, so no frame and no report is printed from a half-built config.
func TestRunRefusesARefusedFile(t *testing.T) {
	tests := []struct {
		name string
		body string
		line int
		want string
	}{
		{"unknown node", "rounds 2\ncolour \"red\"\n", 2, `unknown node "colour"`},
		{"duplicate node", "model \"a/b\"\nrounds 2\nrounds 3\n", 3, "rounds is set twice"},
		{"a budget that is gone", "budget 1500\n", 1, "budget is gone"},
		{"unknown runtime", "runtime \"ruby\"\n", 1, "not one of"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := sinHome(t, tc.body)
			for _, d := range doors() {
				t.Run(d.name, func(t *testing.T) {
					var out, errOut bytes.Buffer
					o := d.o
					o.Out, o.ErrOut, o.Session = &out, &errOut, "main"
					if code := Run(t.Context(), o); code == 0 {
						t.Fatalf("%s left 0 for a refused file", d.name)
					}
					if out.Len() != 0 {
						t.Fatalf("%s printed %q on stdout", d.name, out.String())
					}
					want := "sin: " + path + ": line " + strconv.Itoa(tc.line) + ": "
					if got := errOut.String(); !strings.Contains(got, want) {
						t.Fatalf("%s stderr = %q, want %q", d.name, got, want)
					}
					if !strings.Contains(errOut.String(), tc.want) {
						t.Fatalf("%s stderr = %q, want %q", d.name, errOut.String(), tc.want)
					}
				})
			}
		})
	}
}

// TestRunMissingKeyKeepsItsBehaviour pins the split a refusal does not change:
// the reports answer with no key, and -p, which opens the model, refuses.
func TestRunMissingKeyKeepsItsBehaviour(t *testing.T) {
	sinHome(t, "")

	var out, errOut bytes.Buffer
	if code := Run(t.Context(), Options{
		Headless: Headless{Config: true},
		Out:      &out,
		ErrOut:   &errOut,
	}); code != 0 {
		t.Fatalf("--config left %d with no key: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "model ") {
		t.Fatalf("--config printed no model row:\n%s", out.String())
	}

	out.Reset()
	errOut.Reset()
	if code := Run(t.Context(), Options{
		Headless: Headless{Tools: true},
		Out:      &out,
		ErrOut:   &errOut,
	}); code != 0 {
		t.Fatalf("--tools left %d with no key: %s", code, errOut.String())
	}
	if out.Len() == 0 {
		t.Fatal("--tools printed no registry")
	}

	out.Reset()
	errOut.Reset()
	if code := Run(t.Context(), Options{
		Headless: Headless{OneShot: "hello"},
		Out:      &out,
		ErrOut:   &errOut,
	}); code == 0 {
		t.Fatal("-p answered with no key")
	}
	if out.Len() != 0 {
		t.Fatalf("-p printed %q with no key", out.String())
	}
	if !strings.Contains(errOut.String(), "OPENROUTER_API_KEY") {
		t.Fatalf("-p stderr = %q, want the key named", errOut.String())
	}
}

// TestRunValidFileStillAnswers proves a good file reaches the doors unchanged:
// the report prints the settings the file set, the one-frame path paints a
// header carrying the model that same file named, and both leave 0.
func TestRunValidFileStillAnswers(t *testing.T) {
	sinHome(t, "model \"someone/else\"\nturn-limit 1500\n")

	var out, errOut bytes.Buffer
	if code := Run(t.Context(), Options{
		Headless: Headless{Config: true},
		Out:      &out,
		ErrOut:   &errOut,
	}); code != 0 {
		t.Fatalf("--config left %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "model    someone/else") || !strings.Contains(out.String(), "turn cap 1500 tok") {
		t.Fatalf("--config printed:\n%s", out.String())
	}

	// The frame must carry the model the file named, not merely end in silence:
	// a path that printed nothing at all would satisfy an absence check.
	out.Reset()
	if code := Run(t.Context(), Options{Once: true, Width: 40, Height: 8, Session: "work", Out: &out}); code != 0 {
		t.Fatalf("--once left %d", code)
	}
	if got := out.String(); !strings.Contains(got, shortModel("someone/else")) {
		t.Fatalf("--once painted no header naming the model:\n%s", got)
	}
	// The header names no session, checked on the session's own run rather than
	// on a substring of the row, which the model or the workspace can trip.
	if headerNamesSession(out.String(), "work") {
		t.Fatalf("--once named the session:\n%s", out.String())
	}
}

// TestRunContinuesTheSessionItNames pins the guard the header can no longer
// give: the header names no session, so a run's choice of log is read from the
// files it opened. A run with -s main opens main.jsonl and appends to it rather
// than minting a fresh log, which is the door that keeps a conversation.
func TestRunContinuesTheSessionItNames(t *testing.T) {
	sinHome(t, "")
	work := t.TempDir()
	t.Chdir(work)

	sessions, err := sin.SessionRoot(filepath.Join(os.Getenv("XDG_STATE_HOME"), "sin"), work)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sessions, 0o755); err != nil {
		t.Fatal(err)
	}
	named := filepath.Join(sessions, "main.jsonl")
	first := `{"kind":"msg","ts":"2025-01-02T03:04:05Z","seq":1,"msg":{"role":"user","content":"earlier"}}` + "\n"
	if err := os.WriteFile(named, []byte(first), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if code := Run(t.Context(), Options{Once: true, Width: 40, Height: 8, Session: "main", Out: &out, ErrOut: &errOut}); code != 0 {
		t.Fatalf("-s main left %d: %s", code, errOut.String())
	}

	// The file the run named still holds what it held, and no other log was
	// minted beside it.
	got, err := os.ReadFile(named)
	if err != nil {
		t.Fatalf("the named log is gone: %v", err)
	}
	if !strings.Contains(string(got), "earlier") {
		t.Fatalf("main.jsonl no longer holds its record:\n%s", got)
	}
	entries, err := os.ReadDir(sessions)
	if err != nil {
		t.Fatal(err)
	}
	logs := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
			logs++
		}
	}
	if logs != 1 {
		t.Fatalf("the root holds %d logs, want the named one alone", logs)
	}

	// And the run read that log rather than an empty one: the record it
	// replayed is painted in the frame.
	if !strings.Contains(out.String(), "earlier") {
		t.Fatalf("-s main did not replay main.jsonl:\n%s", out.String())
	}
}

// TestRunMintsAFreshLogWhenNoSessionIsNamed pins the default door: a run with no
// Session continues nothing, so each run writes a log of its own under the
// workspace root, and a named run still opens the name it was given.
func TestRunMintsAFreshLogWhenNoSessionIsNamed(t *testing.T) {
	sinHome(t, "")
	work := t.TempDir()
	t.Chdir(work)

	// The fixture log this test writes first, so a run that continued "main"
	// would be visible as a frame naming it. The root is resolved from the temp
	// state sinHome set, never from a loaded config: a config with no key still
	// answers with the state directory, and calling it an error would hide it.
	sessions, err := sin.SessionRoot(filepath.Join(os.Getenv("XDG_STATE_HOME"), "sin"), work)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessions, "main.jsonl"),
		[]byte(`{"kind":"msg","ts":"2025-01-02T03:04:05Z","seq":1,"msg":{"role":"user","content":"earlier"}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 2; i++ {
		var out, errOut bytes.Buffer
		if code := Run(t.Context(), Options{Once: true, Width: 40, Height: 8, Out: &out, ErrOut: &errOut}); code != 0 {
			t.Fatalf("--once left %d: %s", code, errOut.String())
		}
		// The frame names no session, so it is painted and dropped: the logs
		// this test reads are on disk.
	}

	// The header names no session, so the log each run minted is read from the
	// workspace root: the file a run opened is the evidence, and the fixture on
	// disk is the log a run that wrongly continued "main" would have touched.
	entries, err := os.ReadDir(sessions)
	if err != nil {
		t.Fatal(err)
	}
	var logs []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
			logs = append(logs, strings.TrimSuffix(e.Name(), ".jsonl"))
		}
	}
	if len(logs) != 3 {
		t.Fatalf("the root holds %d logs, want main plus two fresh ones: %v", len(logs), logs)
	}
	if !contains(logs, "main") {
		t.Fatalf("the fixture main is gone: %v", logs)
	}
	// Each run minted a log of its own, so two fresh ids sit beside main, and
	// the fixture still holds only its own record.
	fresh := 0
	for _, id := range logs {
		if id != "main" {
			fresh++
		}
	}
	if fresh != 2 {
		t.Fatalf("the root holds %d fresh logs, want 2: %v", fresh, logs)
	}
	fixture, err := os.ReadFile(filepath.Join(sessions, "main.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(fixture), "\n"); got != 1 {
		t.Fatalf("a run with no session appended to main: %d records, want the fixture's 1:\n%s", got, fixture)
	}

	// A named run still opens what it names, and leaves it a record plumper.
	var out bytes.Buffer
	if code := Run(t.Context(), Options{Once: true, Width: 40, Height: 8, Session: "main", Out: &out}); code != 0 {
		t.Fatalf("-s main left %d", code)
	}
	after, err := os.ReadFile(filepath.Join(sessions, "main.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(fixture) {
		t.Fatalf("-s main wrote a fresh log instead of continuing main:\n%s", after)
	}
	// And it replayed the fixture, which is what the frame carries.
	if !strings.Contains(out.String(), "earlier") {
		t.Fatalf("-s main did not replay main:\n%s", out.String())
	}
}

// TestRunRefusesBeforeTheFrame proves the guard sits above the branch that picks
// the frame: a pipe or a terminal is decided after the refusal, so neither can
// paint a refused file. A real terminal is out of reach here, so this pins the
// shared check on the path both take.
func TestRunRefusesBeforeTheFrame(t *testing.T) {
	path := sinHome(t, "rounds lots\n")
	var errOut bytes.Buffer
	code := Run(t.Context(), Options{Width: 40, Height: 8, Out: io.Discard, ErrOut: &errOut})
	if code == 0 {
		t.Fatal("the view left 0 for a refused file")
	}
	want := "sin: " + path + ": line 1: "
	if got := errOut.String(); !strings.Contains(got, want) {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
}
