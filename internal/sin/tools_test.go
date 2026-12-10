package sin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

// scratchRegistry is a registry with a state root, so its session owns a
// scratch directory, and the path that directory has.
func scratchRegistry(t *testing.T) (*registry, string) {
	t.Helper()
	root, state := t.TempDir(), t.TempDir()
	r := newRegistry(toolsConfig{
		root: root, sh: LocalRunner{Root: root}, session: "s1", stateDir: state,
	})
	return r, ScratchDir(state, "s1")
}

// TestScratchIsCreatedAtOpen proves the directory exists before the model asks
// for it, and that a file under it reads and writes.
func TestScratchIsCreatedAtOpen(t *testing.T) {
	r, scratch := scratchRegistry(t)
	if _, err := os.Stat(scratch); err != nil {
		t.Fatalf("scratch directory %q: %v", scratch, err)
	}

	path := filepath.Join(scratch, "probe.txt")
	args, _ := json.Marshal(map[string]string{"path": path, "content": "probe"})
	if got := r.run(context.Background(), "write", string(args)); !strings.HasPrefix(got, "wrote ") {
		t.Fatalf("write under scratch = %q", got)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "probe" {
		t.Fatalf("file = %q, want the written content", b)
	}

	args, _ = json.Marshal(map[string]string{"path": path})
	got := r.run(context.Background(), "read", string(args))
	if !strings.Contains(got, "\tprobe") {
		t.Fatalf("read under scratch = %q, want the line", got)
	}
}

// TestAbsolutePathOutsideScratchIsRefused proves the scratch directory is the
// only absolute path a tool accepts, and that a sibling sharing its name as a
// prefix is outside it.
func TestAbsolutePathOutsideScratchIsRefused(t *testing.T) {
	r, scratch := scratchRegistry(t)
	outside := []string{
		filepath.Join(t.TempDir(), "probe.txt"),
		"/etc/passwd",
		filepath.Join(scratch+"-evil", "probe.txt"),
		filepath.Join(scratch, "..", "sibling", "probe.txt"),
	}
	for _, path := range outside {
		args, _ := json.Marshal(map[string]string{"path": path, "content": "x"})
		got := r.run(context.Background(), "write", string(args))
		if !strings.HasPrefix(got, "error: ") || !strings.Contains(got, "path must be relative to the workspace") {
			t.Fatalf("write %q = %q, want the absolute-path refusal", path, got)
		}
	}
}

// TestRelativePathStillCannotEscape proves a relative path keeps the workspace
// rule even when the session has a scratch directory.
func TestRelativePathStillCannotEscape(t *testing.T) {
	r, _ := scratchRegistry(t)
	args, _ := json.Marshal(map[string]string{"path": "../probe.txt"})
	got := r.run(context.Background(), "read", string(args))
	if !strings.HasPrefix(got, "error: ") || !strings.Contains(got, "escapes the workspace") {
		t.Fatalf("read ../probe.txt = %q, want the escape refusal", got)
	}
}

// TestToolDescriptionsNameScratch proves the model is told where a probe file
// belongs, in both descriptions.
func TestToolDescriptionsNameScratch(t *testing.T) {
	r, scratch := scratchRegistry(t)
	for _, name := range []string{"read", "write"} {
		desc := r.fns[name].decl.Function.Description
		if !strings.Contains(desc, scratch) {
			t.Fatalf("%s description = %q, want the scratch path", name, desc)
		}
	}
}

// guardedRegistry is a registry with a session log, so a read, write or edit
// leaves the file records the guard reads back.
func guardedRegistry(t *testing.T) (*registry, *Session) {
	t.Helper()
	root := t.TempDir()
	log, err := OpenSession(t.TempDir(), "guard")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	r := newRegistry(toolsConfig{
		root: root, sh: LocalRunner{Root: root}, session: "guard", log: log,
	})
	return r, log
}

// hashOf is the digest the guard records for content.
func hashOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// fileRecords returns every file record in the log, oldest first.
func fileRecords(log *Session) []Record {
	var out []Record
	for _, r := range log.Transcript() {
		if r.Kind == "file" {
			out = append(out, r)
		}
	}
	return out
}

// TestEditRefusesAFileChangedSinceRead proves a read arms the guard: a file
// changed under the session is refused, the path is named, and the message
// says to read it again.
func TestEditRefusesAFileChangedSinceRead(t *testing.T) {
	r, log := guardedRegistry(t)
	path := filepath.Join(r.root, "a.txt")
	if err := os.WriteFile(path, []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	read, _ := json.Marshal(map[string]string{"path": "a.txt"})
	if got := r.run(context.Background(), "read", string(read)); !strings.Contains(got, "\tone") {
		t.Fatalf("read = %q, want the line", got)
	}
	recs := fileRecords(log)
	if len(recs) != 1 || recs[0].Note != path || recs[0].Body != hashOf("one\n") {
		t.Fatalf("file records = %+v, want one hash of the read content at %q", recs, path)
	}

	if err := os.WriteFile(path, []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	edit, _ := json.Marshal(map[string]string{"path": "a.txt", "old": "two", "new": "three"})
	got := r.run(context.Background(), "edit", string(edit))
	if !strings.HasPrefix(got, "error: ") ||
		!strings.Contains(got, "a.txt") || !strings.Contains(got, "read it again") {
		t.Fatalf("edit = %q, want the changed-file refusal naming the path", got)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "two\n" {
		t.Fatalf("file = %q, want it unchanged after the refusal", b)
	}
}

// TestEditAfterReadSucceedsAndRecords proves the guard passes on an untouched
// file and the edit records its own result, so the next edit needs no re-read.
func TestEditAfterReadSucceedsAndRecords(t *testing.T) {
	r, log := guardedRegistry(t)
	path := filepath.Join(r.root, "a.txt")
	if err := os.WriteFile(path, []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	read, _ := json.Marshal(map[string]string{"path": "a.txt"})
	r.run(context.Background(), "read", string(read))
	edit, _ := json.Marshal(map[string]string{"path": "a.txt", "old": "one", "new": "two"})
	if got := r.run(context.Background(), "edit", string(edit)); got != "edited a.txt" {
		t.Fatalf("edit = %q, want success", got)
	}
	if h, ok := log.FileHash(path); !ok || h != hashOf("two\n") {
		t.Fatalf("recorded hash = %q, %v, want the edit's result", h, ok)
	}

	again, _ := json.Marshal(map[string]string{"path": "a.txt", "old": "two", "new": "three"})
	if got := r.run(context.Background(), "edit", string(again)); got != "edited a.txt" {
		t.Fatalf("second edit = %q, want the recorded hash to pass", got)
	}
}

// TestWriteWithoutAReadIsNotGuarded proves a file the session never read keeps
// today's behaviour: the write goes through.
func TestWriteWithoutAReadIsNotGuarded(t *testing.T) {
	r, _ := guardedRegistry(t)
	path := filepath.Join(r.root, "a.txt")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]string{"path": "a.txt", "content": "new"})
	if got := r.run(context.Background(), "write", string(args)); !strings.HasPrefix(got, "wrote ") {
		t.Fatalf("write = %q, want no guard without a read", got)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "new" {
		t.Fatalf("file = %q, want the write", b)
	}
}

// TestWriteRecordsItsHash proves a successful write leaves the new hash, so a
// later edit compares against what the write left and passes.
func TestWriteRecordsItsHash(t *testing.T) {
	r, log := guardedRegistry(t)
	args, _ := json.Marshal(map[string]string{"path": "a.txt", "content": "fresh\n"})
	if got := r.run(context.Background(), "write", string(args)); !strings.HasPrefix(got, "wrote ") {
		t.Fatalf("write = %q", got)
	}
	path := filepath.Join(r.root, "a.txt")
	if h, ok := log.FileHash(path); !ok || h != hashOf("fresh\n") {
		t.Fatalf("recorded hash = %q, %v, want the written content", h, ok)
	}

	edit, _ := json.Marshal(map[string]string{"path": "a.txt", "old": "fresh", "new": "stale"})
	if got := r.run(context.Background(), "edit", string(edit)); got != "edited a.txt" {
		t.Fatalf("edit after write = %q, want the write's record to pass", got)
	}
}
