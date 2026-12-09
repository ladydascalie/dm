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
)

// sinHome points sin at a temp home, config and state, and writes one
// config.kdl body. No key is reachable, so a door that prints cannot be said to
// have printed because a real credential was found.
func sinHome(t *testing.T, body string) (configPath string) {
	t.Helper()
	config, state, home := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("SIN_MODEL", "")
	t.Setenv("SIN_BUDGET", "")
	t.Setenv("SIN_TURN_LIMIT", "")
	t.Setenv("SIN_RUNTIME", "")
	t.Setenv("SIN_PROMPT", "")
	t.Setenv("DM_SESSION", "")
	t.Setenv("DM_PANE", "")

	dir := filepath.Join(config, "sin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath = filepath.Join(dir, "config.kdl")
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
		{"unknown node", "budget 1000\ncolour \"red\"\n", 2, `unknown node "colour"`},
		{"duplicate node", "model \"a/b\"\nbudget 1000\nbudget 2000\n", 3, "budget is set twice"},
		{"non-integer budget", "budget lots\n", 1, "budget wants a non-negative integer"},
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
// the report and the frame print and leave 0.
func TestRunValidFileStillAnswers(t *testing.T) {
	sinHome(t, "model \"someone/else\"\nbudget 1500\n")

	var out, errOut bytes.Buffer
	if code := Run(t.Context(), Options{
		Headless: Headless{Config: true},
		Out:      &out,
		ErrOut:   &errOut,
	}); code != 0 {
		t.Fatalf("--config left %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "model    someone/else") || !strings.Contains(out.String(), "budget   1500 tok") {
		t.Fatalf("--config printed:\n%s", out.String())
	}

	out.Reset()
	if code := Run(t.Context(), Options{Once: true, Width: 40, Height: 8, Session: "work", Out: &out}); code != 0 {
		t.Fatalf("--once left %d", code)
	}
	if !strings.Contains(out.String(), "sin · work") {
		t.Fatalf("--once printed no frame:\n%s", out.String())
	}
}

// TestRunRefusesBeforeTheFrame proves the guard sits above the branch that picks
// the frame: a pipe or a terminal is decided after the refusal, so neither can
// paint a refused file. A real terminal is out of reach here, so this pins the
// shared check on the path both take.
func TestRunRefusesBeforeTheFrame(t *testing.T) {
	path := sinHome(t, "budget lots\n")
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
