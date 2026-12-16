package cli

// The sin headless doors: each switch answers its section on stdout and leaves
// 0, with no key and no terminal anywhere. One case proves the split by need:
// -p opens the model, so it is the one switch that demands a key.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dm/internal/sin"
	"dm/internal/testutil"
)

// sinWork is one temporary workspace, home, config and state for a headless
// run, so a report reads the test's files and never the operator's.
func sinWork(t *testing.T) (work, state string) {
	t.Helper()
	work = t.TempDir()
	state = t.TempDir()
	config := t.TempDir()
	home := t.TempDir()
	t.Chdir(work)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("XDG_STATE_HOME", state)
	// No key anywhere: the fallback to pi's auth store would read the real one.
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("SIN_PROMPT", "")
	t.Setenv("SIN_ROUNDS", "")
	t.Setenv("SIN_BOX", "0")
	// A pane exports its session; a headless report must not be retargeted by
	// whatever ran the test.
	t.Setenv("DM_SESSION", "")

	if err := os.WriteFile(filepath.Join(work, "AGENTS.md"), []byte("Test house rule.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	skill(t, work, "demo", "A demo skill.", false)
	skill(t, work, "quiet", "An operator-only skill.", true)

	// One session log, so --stats has a timetable to read. It lives under the
	// workspace's own session root, which is where the headless doors look. The
	// --stats case runs before the --once case, because a fresh run leaves a
	// newer log and the report answers with the newest one.
	sinDir := filepath.Join(state, "sin")
	sessions, err := sin.SessionRoot(sinDir, work)
	if err != nil {
		t.Fatal(err)
	}
	line := `{"kind":"msg","ts":"2025-01-02T03:04:05Z","seq":1,"msg":{"role":"user","content":"hello"}}`
	if err := os.WriteFile(filepath.Join(sessions, "main.jsonl"), []byte(line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return work, sinDir
}

// skill writes one discoverable skill under the workspace.
func skill(t *testing.T, work, name, desc string, hidden bool) {
	t.Helper()
	dir := filepath.Join(work, ".agents", "skills", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "---\nname: " + name + "\ndescription: " + desc + "\n"
	if hidden {
		body += "disable-model-invocation: true\n"
	}
	body += "---\n\nDo the thing.\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestSinHeadlessFlags proves each report switch leaves 0 and prints its
// section, so a pipe or a script can read one without the screen.
func TestSinHeadlessFlags(t *testing.T) {
	work, sinDir := sinWork(t)
	// shippedRow is how a presence row reads: label, path, verdict.
	shipped := filepath.Join(sinDir, "tools")
	shippedRow := func(state string) string {
		return fmt.Sprintf("%-8s %-40s %s", "shipped", shipped, state)
	}

	tests := []struct {
		name string
		args []string
		want []string
		// wantErr is the line the door writes to stderr, for the switches that
		// say which session they answered for.
		wantErr string
	}{
		{
			name: "config prints the settings and the paths",
			args: []string{"sin", "--config"},
			want: []string{
				"model    ", "window   ", "dir      ", "config   ", "state    ", "absent",
				// The shipped set is named on its own row, under state, and it
				// reads absent until a registry build installs the kit.
				shippedRow("absent"),
			},
		},
		{
			name: "prompt prints the parts and both prompts",
			args: []string{"sin", "--prompt"},
			// demo plus the three built-in kit skills; quiet is hidden.
			want: []string{"preamble  ", "context   ", "Test house rule.", "skills    4 advertised", "total     ", "--- fold  prompts/fold.md"},
		},
		{
			// No -s: the report names the log this workspace wrote last, which
			// is the fixture's main here.
			name: "stats prints the timetable of the last log",
			args: []string{"sin", "--stats"},
			want: []string{"session main", "1 turn"},
			// The report says which log it answered for, so a script never
			// mistakes a guess for the session it meant.
			wantErr: "last one this workspace wrote: main",
		},
		{
			name: "tools prints the registry",
			args: []string{"sin", "--tools"},
			want: []string{
				fmt.Sprintf("%-34s %-9s %s", "bash", "direct", "builtin"),
				fmt.Sprintf("%-34s %-9s %s", "read", "direct", "builtin"),
				fmt.Sprintf("%-34s %-9s %s", "skill", "direct", "builtin"),
				fmt.Sprintf("%-34s %-9s %s", "ask", "direct", "builtin"),
				// The dm door's two builtins: one tool over dm's verbs, and
				// the box watch that reads lane events past a cursor.
				fmt.Sprintf("%-34s %-9s %s", "dm", "direct", "builtin"),
				fmt.Sprintf("%-34s %-9s %s", "box_watch", "direct", "builtin"),
				// The five embedded wrappers were installed into state before
				// discovery, so the report lists them by their shipped name.
				fmt.Sprintf("%-34s %-9s %s", "ved-edit", "direct", "sin-tool-ved-edit"),
			},
		},
		{
			name: "skills print the discovery",
			args: []string{"sin", "--skills"},
			want: []string{
				"advertised  demo",
				"hidden      quiet",
				filepath.Join(work, ".agents", "skills", "demo", "SKILL.md"),
				// The kit ships inside the binary, and the row names its
				// checkout path rather than a directory discovery walked.
				"advertised  dm-fleet",
				"advertised  dungeon",
				"advertised  sin-docs",
				filepath.Join("internal", "provision", "kit", "dm-fleet", "SKILL.md"),
				filepath.Join("internal", "provision", "kit", "dungeon", "SKILL.md"),
				filepath.Join("internal", "provision", "kit", "sin-docs", "SKILL.md"),
			},
		},
		{
			// A named session is opened as named, so --once still paints one
			// frame and the header says which log it read.
			name: "once still prints one frame",
			args: []string{"sin", "--once", "--s", "main"},
			want: []string{"· deepseek-v4.1-flash-1017"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			var errOut string
			out := testutil.CaptureStdout(t, func() {
				errOut = captureStderr(t, func() { err = Run(tc.args) })
			})
			if err != nil {
				t.Fatalf("dm %s: %v", strings.Join(tc.args, " "), err)
			}
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q:\n%s", want, out)
				}
			}
			if tc.wantErr != "" && !strings.Contains(errOut, tc.wantErr) {
				t.Errorf("stderr %q misses %q", errOut, tc.wantErr)
			}
		})
	}
}

// TestSinMCPCallShape pins the debug door's parse: three positionals, and a
// refusal that names the shape when fewer arrive. The call itself is proved in
// internal/sin, which owns the transport.
func TestSinMCPCallShape(t *testing.T) {
	sinWork(t)
	if err := Run([]string{"sin", "--mcp-call", "grafana"}); err == nil {
		t.Fatal("dm sin --mcp-call with one word = nil, want a refusal")
	} else if !strings.Contains(err.Error(), "wants a server, a tool and a JSON object") {
		t.Fatalf("short shape = %v", err)
	}
	out := testutil.CaptureStdout(t, func() {
		err := Run([]string{"sin", "--mcp-call", "nosuch", "tool", "{}"})
		if err == nil {
			t.Fatal("dm sin --mcp-call for an unknown server = nil, want an exit")
		}
		if !strings.Contains(err.Error(), "exited 1") {
			t.Fatalf("unknown server = %v, want the door's exit", err)
		}
	})
	if out != "" {
		t.Fatalf("stdout = %q, want nothing", out)
	}
}

// TestSinOneShotNeedsAKey pins the split by need: the reports answer with no
// key, and -p, which opens the model, refuses without one.
func TestSinOneShotNeedsAKey(t *testing.T) {
	sinWork(t)
	out := testutil.CaptureStdout(t, func() {
		err := Run([]string{"sin", "-p", "hello"})
		if err == nil {
			t.Fatal("dm sin -p answered with no key")
		}
		if !strings.Contains(err.Error(), "exited 1") {
			t.Fatalf("dm sin -p failed as %v, want the session to refuse", err)
		}
	})
	if out != "" {
		t.Fatalf("dm sin -p printed %q with no key, want nothing", out)
	}
}

// TestSinConfigAfterInstall pins the other half of the shipped row: once a
// registry build has materialized the kit under state, --config says present.
// The two runs share one temp state, so nothing here reads the real one.
func TestSinConfigAfterInstall(t *testing.T) {
	_, sinDir := sinWork(t)
	shipped := filepath.Join(sinDir, "tools")
	shippedRow := fmt.Sprintf("%-8s %-40s %s", "shipped", shipped, "present")

	testutil.CaptureStdout(t, func() {
		if err := Run([]string{"sin", "--tools"}); err != nil {
			t.Fatalf("dm sin --tools: %v", err)
		}
	})
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"sin", "--config"}); err != nil {
			t.Fatalf("dm sin --config: %v", err)
		}
	})
	if want := shippedRow; !strings.Contains(out, want) {
		t.Errorf("missing %q:\n%s", want, out)
	}
}

// TestSinRoundsFlag proves the flag parses into the field the view reads, and
// that a count below one is refused at parse time: zero cannot mean "the config
// decides", so the absent flag says that.
func TestSinRoundsFlag(t *testing.T) {
	c := newFlagsAt(t.TempDir(), "sin")
	if err := c.parse([]string{"--rounds", "3"}); err != nil {
		t.Fatalf("parse = %v", err)
	}
	if c.rounds != 3 {
		t.Fatalf("rounds = %d, want 3", c.rounds)
	}

	for _, bad := range []string{"0", "-2", "lots"} {
		var n int
		err := (roundsValue{&n}).Set(bad)
		if err == nil {
			t.Fatalf("--rounds %s was accepted", bad)
		}
		if n != 0 {
			t.Fatalf("--rounds %s set %d, want the flag left absent", bad, n)
		}
	}
}

// TestSinStatsRefusesAnEmptyWorkspace pins the reading door's floor: the report
// answers with the last log this workspace wrote, and a workspace that wrote
// none has no timetable to print. The refusal names -s, because naming a
// session is how an operator asks for the one they meant.
func TestSinStatsRefusesAnEmptyWorkspace(t *testing.T) {
	sinWork(t)
	work := t.TempDir()
	t.Chdir(work)

	var err error
	errOut := captureStderr(t, func() { err = Run([]string{"sin", "--stats"}) })
	if err == nil {
		t.Fatal("--stats answered for a workspace with no log")
	}
	if !strings.Contains(errOut, "name one with -s") {
		t.Fatalf("stderr %q misses the way out", errOut)
	}

	// Naming one still refuses, because a named log that does not exist is a
	// different mistake: the operator asked for a session and it is not there.
	captureStderr(t, func() { err = Run([]string{"sin", "--stats", "-s", "main"}) })
	if err == nil {
		t.Fatal("--stats answered for a log that is not there")
	}
}

// TestSinFreshByDefault pins the door that named this change: dm sin with no -s
// starts a log of its own instead of continuing the last one. Two runs in a row
// leave two logs under the workspace root, neither of them named main. The
// frame names no session any more, so the logs on disk are the evidence.
func TestSinFreshByDefault(t *testing.T) {
	work, sinDir := sinWork(t)
	sessions, err := sin.SessionRoot(sinDir, work)
	if err != nil {
		t.Fatal(err)
	}
	// The fixture's main is older than the two runs below, so it is not the
	// log the frames name, and it is not the log --stats answers with.
	before := logsIn(t, sessions)

	// The frames name no session, so they are painted and dropped: the logs on
	// disk are what this test reads.
	for i := 0; i < 2; i++ {
		testutil.CaptureStdout(t, func() {
			if err := Run([]string{"sin", "--once"}); err != nil {
				t.Fatalf("dm sin --once: %v", err)
			}
		})
	}

	after := logsIn(t, sessions)
	if len(after) != len(before)+2 {
		t.Fatalf("two runs left %d new logs, want 2: %v", len(after)-len(before), after)
	}

	// A named session is still continued, so the fresh default does not take
	// the addressed door away. The header names no session, so the log on disk
	// is the evidence: main is still the one log it was, and still the newest
	// read --stats answers with.
	work2 := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"sin", "--once", "-s", "main"}); err != nil {
			t.Fatalf("dm sin --once -s main: %v", err)
		}
	})
	if got := logsIn(t, sessions); len(got) != len(after) {
		t.Fatalf("-s main minted a log of its own: %v, want no new log", got)
	}
	if !contains(after, "main") {
		t.Fatalf("the workspace root lost main: %v", after)
	}
	if headerNamesSession(work2, "main") {
		t.Fatalf("-s main named its session in the header:\n%s", work2)
	}
}

// headerNamesSession reports whether a painted frame's header names id as the
// session. The header carries the workspace's base name and the model, so a
// substring search for the id trips on a checkout legitimately named sin-* or a
// model whose vendor is main. The row's shape is `<workspace> · <model>`, so a
// session id would be an extra run between them.
func headerNamesSession(frame, id string) bool {
	if id == "" {
		return false
	}
	for _, line := range strings.Split(frame, "\n") {
		row := strings.TrimSpace(line)
		if row == "" {
			continue
		}
		runs := strings.Split(row, "·")
		if len(runs) <= 2 {
			return false
		}
		for _, run := range runs[1 : len(runs)-1] {
			if strings.TrimSpace(run) == id {
				return true
			}
		}
		// The header is the first row with text on it, so one pass is enough.
		return false
	}
	return false
}

// contains reports whether a list holds name.
func contains(names []string, name string) bool {
	for _, got := range names {
		if got == name {
			return true
		}
	}
	return false
}

// logsIn is every session log a workspace root holds, by id.
func logsIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".jsonl"); ok && !e.IsDir() {
			out = append(out, name)
		}
	}
	return out
}

// TestSinConfigNamesTheAllowance proves --config carries the rounds row after
// the turn cap, and that the flag makes the row this run's number. The row is
// the run's allowance, so the report and the loop cannot disagree.
func TestSinConfigNamesTheAllowance(t *testing.T) {
	sinWork(t)
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"sin", "--config"}); err != nil {
			t.Fatalf("dm sin --config: %v", err)
		}
	})
	// No cap is the default, so the row says off rather than borrowing a
	// number the operator never set.
	if want := "rounds   off"; !strings.Contains(out, want) {
		t.Errorf("missing %q:\n%s", want, out)
	}
	capAt, roundsAt := strings.Index(out, "turn cap "), strings.Index(out, "rounds   ")
	if capAt < 0 || roundsAt < 0 || roundsAt < capAt {
		t.Errorf("the rounds row is not after the turn cap:\n%s", out)
	}

	out = testutil.CaptureStdout(t, func() {
		if err := Run([]string{"sin", "--config", "--rounds", "5"}); err != nil {
			t.Fatalf("dm sin --config --rounds 5: %v", err)
		}
	})
	if want := "rounds   5"; !strings.Contains(out, want) {
		t.Errorf("--rounds 5 printed no such row, missing %q:\n%s", want, out)
	}
}

// TestSinRoutesNeedsTheKey pins the one line --routes fails with when the run
// has no key: the table carries throughput and only the key reads it.
func TestSinRoutesNeedsTheKey(t *testing.T) {
	sinWork(t)
	var errOut string
	testutil.CaptureStdout(t, func() {
		errOut = captureStderr(t, func() {
			err := Run([]string{"sin", "--routes"})
			if err == nil {
				t.Fatal("dm sin --routes with no key = nil, want an exit")
			}
			if !strings.Contains(err.Error(), "exited 1") {
				t.Errorf("err = %v, want the exit code named", err)
			}
		})
	})
	if !strings.Contains(errOut, "--routes needs the key") {
		t.Fatalf("stderr = %q, want the key named", errOut)
	}
	if !strings.Contains(errOut, "the host table carries throughput") {
		t.Fatalf("stderr = %q, want the reason", errOut)
	}
}
