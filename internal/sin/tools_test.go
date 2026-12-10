package sin

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testRegistry builds a registry with no dm, so tools run as children.
func testRegistry(root string) *registry {
	return newRegistry(toolsConfig{root: root, sh: LocalRunner{Root: root}, session: "test"})
}

func TestEditRefusesAmbiguousText(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(path, []byte("x := 1\nx := 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	r := testRegistry(dir)
	args, _ := json.Marshal(map[string]string{"path": "a.txt", "old": "x := 1", "new": "x := 2"})
	got := r.run(context.Background(), "edit", string(args))
	if !strings.Contains(got, "2 times") {
		t.Fatalf("edit said %q", got)
	}
	b, _ := os.ReadFile(path)
	if string(b) != "x := 1\nx := 1\n" {
		t.Fatalf("file changed: %q", b)
	}
}

func TestToolsStayInsideWorkspace(t *testing.T) {
	r := testRegistry(t.TempDir())
	for _, path := range []string{"../x", "/etc/passwd", ""} {
		args, _ := json.Marshal(map[string]string{"path": path})
		if got := r.run(context.Background(), "read", string(args)); !strings.HasPrefix(got, "error:") {
			t.Fatalf("read %q returned %q", path, got)
		}
	}
}

func TestExternalToolDescribesAndRuns(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, toolPrefix+"echo")
	body := `#!/bin/sh
if [ "$1" = "--describe" ]; then
  echo '{"description":"echo the command","parameters":{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}}'
  exit 0
fi
jq -r '.command'
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	r := testRegistry(dir)
	env := func(k string) string {
		switch k {
		case "SIN_TOOLS":
			return dir
		case "PATH":
			return os.Getenv("PATH")
		}
		return ""
	}
	if notes := r.discover(env); len(notes) != 0 {
		t.Fatalf("notes = %v", notes)
	}

	names := strings.Join(r.names(), ",")
	if !strings.Contains(names, "echo") {
		t.Fatalf("tools = %s", names)
	}
	for _, decl := range r.decls() {
		if decl.Function.Name == "echo" && decl.Function.Description != "echo the command" {
			t.Fatalf("decl = %+v", decl.Function)
		}
	}
	if got := r.run(context.Background(), "echo", `{"command":"hello"}`); got != "hello" {
		t.Fatalf("echo returned %q", got)
	}
}

// fakeScreen is a PaneScreen with no terminal: it answers the pane tool with
// the test's screen and wait and records what it was asked.
type fakeScreen struct {
	LocalRunner
	read       string
	wait       PaneWait
	readTarget string
	readLines  int
	readScroll bool
	waitTarget string
	waitFor    time.Duration
}

func (f *fakeScreen) Pane(context.Context) (string, error) { return "p1", nil }

func (f *fakeScreen) Write(context.Context, string) error { return nil }

func (f *fakeScreen) Interrupt(context.Context) error { return nil }

func (f *fakeScreen) ReadPane(_ context.Context, target string, lines int, scrollback bool) (string, error) {
	f.readTarget, f.readLines, f.readScroll = target, lines, scrollback
	return f.read, nil
}

func (f *fakeScreen) WaitPane(_ context.Context, target string, timeout time.Duration) (PaneWait, error) {
	f.waitTarget, f.waitFor = target, timeout
	return f.wait, nil
}

// TestPaneToolReadsTheScreen proves the read action returns the pane's lines
// and passes the target and row count through.
func TestPaneToolReadsTheScreen(t *testing.T) {
	sh := &fakeScreen{LocalRunner: LocalRunner{Root: t.TempDir()}, read: "line one\nline two"}
	r := newRegistry(toolsConfig{root: sh.Root, sh: sh, session: "test"})
	args, _ := json.Marshal(map[string]any{"action": "read", "target": "w2", "lines": 5})
	got := r.run(context.Background(), "pane", string(args))
	if got != "line one\nline two" {
		t.Fatalf("pane read = %q", got)
	}
	if sh.readTarget != "w2" || sh.readLines != 5 {
		t.Fatalf("read asked for %q, %d rows, want w2 and 5", sh.readTarget, sh.readLines)
	}
}

// TestPaneToolWaitsForTheExitCode proves the wait action reports the code and
// the reason, and that it says a timeout rather than inventing a code.
func TestPaneToolWaitsForTheExitCode(t *testing.T) {
	sh := &fakeScreen{
		LocalRunner: LocalRunner{Root: t.TempDir()},
		wait:        PaneWait{Pane: "w2", Exit: 7, Observed: true, Reason: "mark"},
	}
	r := newRegistry(toolsConfig{root: sh.Root, sh: sh, session: "test"})
	args, _ := json.Marshal(map[string]any{"action": "wait", "target": "w2", "timeout": 5})
	got := r.run(context.Background(), "pane", string(args))
	if got != "pane w2: exit 7 (mark)" {
		t.Fatalf("pane wait = %q, want the exit code and reason", got)
	}
	if sh.waitTarget != "w2" || sh.waitFor != 5*time.Second {
		t.Fatalf("wait asked for %q, %s, want w2 and 5s", sh.waitTarget, sh.waitFor)
	}

	sh.wait = PaneWait{Pane: "w2", TimedOut: true, Reason: "timeout"}
	got = r.run(context.Background(), "pane", string(args))
	if got != "pane w2: timed out after 5s" {
		t.Fatalf("timed-out wait = %q", got)
	}
}

// TestPaneToolNeedsAPaneRunner proves the tool exists only where the runner
// owns a pane: a child-process runner has no screen and no command to wait on.
func TestPaneToolNeedsAPaneRunner(t *testing.T) {
	if r := testRegistry(t.TempDir()); r.fns["pane"].run != nil {
		t.Fatal("a runner with no pane registered the pane tool")
	}
}
