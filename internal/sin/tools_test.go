package sin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

// shelfFake is a runner that can also start a command in a pane, so a test can
// reach the shelf tool without a host.
type shelfFake struct{ pane string }

func (f shelfFake) Exec(context.Context, string) (string, int, error) { return "ok", 0, nil }
func (f shelfFake) Shelf(context.Context, string) (string, error)     { return f.pane, nil }

// TestBackgroundRunSaysOutputIsNotReturned pins the background flag: it hands
// back a pane, and the model has to be told the output is not in it, or it
// reaches for a file next.
func TestBackgroundRunSaysOutputIsNotReturned(t *testing.T) {
	r := newRegistry(toolsConfig{root: t.TempDir(), sh: shelfFake{pane: "w1p9"}, session: "s1"})
	got := r.run(context.Background(), "bash", `{"command":"sleep 60","background":true}`)
	if !strings.Contains(got, "w1p9") {
		t.Fatalf("background result = %q, want the pane", got)
	}
	if !strings.Contains(got, "no output is returned") {
		t.Fatalf("background result = %q, want it to say the output does not come back", got)
	}
}

// TestBackgroundRunNeedsAPane pins the refusal: a host that cannot own a pane
// runs the command in the foreground or not at all, and says which.
func TestBackgroundRunNeedsAPane(t *testing.T) {
	r := testRegistry(t.TempDir())
	got := r.run(context.Background(), "bash", `{"command":"sleep 60","background":true}`)
	if !strings.HasPrefix(got, "error:") || !strings.Contains(got, "foreground") {
		t.Fatalf("background result = %q, want a refusal naming the foreground", got)
	}
}

// TestShelfIsNotItsOwnTool pins the merge: one door for a command, so the model
// cannot run a foreground command through the background one and then read a
// file for the output.
func TestShelfIsNotItsOwnTool(t *testing.T) {
	r := newRegistry(toolsConfig{root: t.TempDir(), sh: shelfFake{pane: "w1p9"}, session: "s1"})
	for _, name := range r.names() {
		if name == "shelf" {
			t.Fatal("shelf is registered as a tool; a background command belongs on bash")
		}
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
	return r, ScratchDir(state, root, "s1")
}

// TestScratchDirIsKeyedByWorkspace proves the scratch tree spells a workspace
// the way the sessions tree does, so two checkouts can never share one scratch
// directory. Session ids are minted per workspace and collide in one second, so
// without the workspace key a prune of one checkout could remove files another
// was still writing.
func TestScratchDirIsKeyedByWorkspace(t *testing.T) {
	state, one, two := t.TempDir(), t.TempDir(), t.TempDir()

	// The sessions tree's own rule, read from the function that keeps it, so the
	// two trees are compared against one spelling and not against a retyped one.
	sessionsOne, err := SessionRoot(state, one)
	if err != nil {
		t.Fatal(err)
	}
	sessionsTwo, err := SessionRoot(state, two)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := ScratchDir(state, one, "s1"), filepath.Join(ScratchRoot(state), sessionKey(one), "s1"); got != want {
		t.Fatalf("ScratchDir = %q, want %q", got, want)
	}
	if got := filepath.Base(filepath.Dir(ScratchDir(state, one, "s1"))); got != filepath.Base(sessionsOne) {
		t.Errorf("scratch workspace key = %q, want the sessions key %q", got, filepath.Base(sessionsOne))
	}
	if got := filepath.Base(filepath.Dir(ScratchDir(state, two, "s1"))); got != filepath.Base(sessionsTwo) {
		t.Errorf("scratch workspace key = %q, want the sessions key %q", got, filepath.Base(sessionsTwo))
	}
	// One session id in two workspaces is two directories, which is the point.
	if ScratchDir(state, one, "s1") == ScratchDir(state, two, "s1") {
		t.Fatal("two workspaces with one session id share a scratch directory")
	}
	// A relative workspace still keys: the key is the absolute path's, as
	// SessionRoot's is.
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(wd, one)
	if err != nil {
		t.Skipf("cannot make %s relative to %s: %v", one, wd, err)
	}
	if ScratchDir(state, rel, "s1") != ScratchDir(state, one, "s1") {
		t.Errorf("a relative workspace keys differently from an absolute one")
	}
	// No state root, no workspace or no session is no directory.
	if got := ScratchDir("", one, "s1"); got != "" {
		t.Errorf("ScratchDir with no state root = %q, want empty", got)
	}
	if got := ScratchDir(state, "", "s1"); got != "" {
		t.Errorf("ScratchDir with no workspace = %q, want empty", got)
	}
	if got := ScratchDir(state, one, ""); got != "" {
		t.Errorf("ScratchDir with no session = %q, want empty", got)
	}
}

// TestRegistryScratchIsKeyedByItsWorkspace proves the registry threads its own
// workspace into the scratch path, so the listing a report prints and the turn
// a model runs name one directory, and two registries on two workspaces never
// share one.
func TestRegistryScratchIsKeyedByItsWorkspace(t *testing.T) {
	state, one, two := t.TempDir(), t.TempDir(), t.TempDir()
	build := func(workspace string) *registry {
		return newRegistry(toolsConfig{
			root: workspace, sh: LocalRunner{Root: workspace}, session: "s1", stateDir: state,
		})
	}
	first, second := build(one), build(two)
	if first.scratch != ScratchDir(state, one, "s1") {
		t.Errorf("scratch = %q, want the workspace-keyed path %q", first.scratch, ScratchDir(state, one, "s1"))
	}
	if first.scratch == second.scratch {
		t.Fatalf("two workspaces share scratch %q", first.scratch)
	}
	// The path is under the workspace key, not the bare scratch root.
	if got, want := filepath.Dir(first.scratch), filepath.Join(ScratchRoot(state), sessionKey(one)); got != want {
		t.Errorf("scratch parent = %q, want %q", got, want)
	}
	for _, r := range []*registry{first, second} {
		if _, err := os.Stat(r.scratch); err != nil {
			t.Errorf("scratch directory %q was not made at open: %v", r.scratch, err)
		}
	}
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

// askSchema is one level of a tool's JSON schema, so a test reads the nesting
// the provider sees instead of the map the registry built.
type askSchema struct {
	Type       string               `json:"type"`
	Required   []string             `json:"required"`
	Properties map[string]askSchema `json:"properties"`
	Items      *askSchema           `json:"items"`
	MinItems   int                  `json:"minItems"`
	MaxItems   int                  `json:"maxItems"`
}

// TestAskDeclarationTeachesTheBox pins the ask tool's teaching: the surface the
// question lands on, and the option shape the box draws. A model that cannot
// read that the choices are drawn as rows writes them into the question text,
// and the operator gets a wall of prose with nothing to pick.
func TestAskDeclarationTeachesTheBox(t *testing.T) {
	dir := t.TempDir()
	r := newRegistry(toolsConfig{root: dir, sh: LocalRunner{Root: dir}, session: "test", asker: &stubAsker{}})
	decl := r.fns["ask"].decl
	for _, want := range []string{"block until they answer", "drawn", "numbered choices", "put the decision in question", "2 to 4", "(recommended)", "say why"} {
		if !strings.Contains(strings.ToLower(decl.Function.Description), strings.ToLower(want)) {
			t.Fatalf("the ask description does not say %q:\n%s", want, decl.Function.Description)
		}
	}

	body, err := json.Marshal(decl.Function.Parameters)
	if err != nil {
		t.Fatal(err)
	}
	var schema askSchema
	if err := json.Unmarshal(body, &schema); err != nil {
		t.Fatal(err)
	}
	q := schema.Properties["questions"].Items
	if len(q.Required) != 2 || q.Required[0] != "question" || q.Required[1] != "options" {
		t.Fatalf("question required = %q, want question and options", q.Required)
	}
	opts := q.Properties["options"]
	if opts.MinItems != askMinOptions || opts.MaxItems != askMaxOptions {
		t.Fatalf("option count = %d to %d, want %d to %d", opts.MinItems, opts.MaxItems, askMinOptions, askMaxOptions)
	}
	// A choice is an object, so a label can say what it buys. A bare string
	// leaves the box with nothing to draw beside the label.
	if opts.Items == nil || opts.Items.Type != "object" {
		t.Fatalf("option item = %+v, want an object", opts.Items)
	}
	for _, want := range []string{"label", "description"} {
		if _, ok := opts.Items.Properties[want]; !ok {
			t.Fatalf("an option has no %q field: %+v", want, opts.Items.Properties)
		}
	}
	if len(opts.Items.Required) != 2 {
		t.Fatalf("option required = %q, want label and description", opts.Items.Required)
	}
}

// TestAskDemandsAReasonForARecommendation pins the rule that a recommended
// choice carries its why. A bare "(recommended)" pushes the operator without
// giving them anything to weigh, so the tool refuses it before waking them.
func TestAskDemandsAReasonForARecommendation(t *testing.T) {
	dir := t.TempDir()
	ask := &stubAsker{}
	r := newRegistry(toolsConfig{root: dir, sh: LocalRunner{Root: dir}, session: "test", asker: ask})

	ask1 := func(opts ...map[string]any) string {
		args, _ := json.Marshal(map[string]any{"questions": []any{map[string]any{
			"question": "Which way?", "header": "Way", "options": opts,
		}}})
		return r.run(context.Background(), "ask", string(args))
	}

	got := ask1(
		map[string]any{"label": "squash merge (Recommended)", "description": ""},
		map[string]any{"label": "merge commit", "description": "keeps every commit"},
	)
	if !strings.Contains(got, "recommended") || !strings.Contains(got, "why") {
		t.Fatalf("a recommendation with no reason answered %q, want a refusal naming the missing why", got)
	}
	if ask.calls != 0 {
		t.Fatalf("the asker ran %d times, want none: a bare recommendation must not wake the operator", ask.calls)
	}

	// The same ask with a reason goes through, so the rule costs the model one
	// line rather than the option.
	got = ask1(
		map[string]any{"label": "squash merge (Recommended)", "description": "one commit per concern, and the branch history is noise"},
		map[string]any{"label": "merge commit", "description": "keeps every commit"},
	)
	if ask.calls != 1 {
		t.Fatalf("the asker ran %d times, want 1: a recommendation with a reason must pass (got %q)", ask.calls, got)
	}
}

// TestAskRefusesAQuestionWithoutChoices proves the tool refuses an ask the box
// cannot draw as a decision, and refuses it before the operator is woken.
func TestAskRefusesAQuestionWithoutChoices(t *testing.T) {
	dir := t.TempDir()
	ask := &stubAsker{}
	r := newRegistry(toolsConfig{root: dir, sh: LocalRunner{Root: dir}, session: "test", asker: ask})

	for _, opts := range [][]map[string]any{
		nil,
		{{"label": "only one", "description": "no choice at all"}},
		{{"label": "a", "description": "x"}, {"label": "b"}, {"label": "c"}, {"label": "d"}, {"label": "e"}},
	} {
		q := map[string]any{"question": "Which?"}
		if opts != nil {
			q["options"] = opts
		}
		args, _ := json.Marshal(map[string]any{"questions": []any{q}})
		got := r.run(context.Background(), "ask", string(args))
		if !strings.Contains(got, "2 to 4 options") {
			t.Fatalf("ask with %d options answered %q, want a refusal naming the count", len(opts), got)
		}
	}
	if ask.calls != 0 {
		t.Fatalf("the asker ran %d times, want none: a refused ask must not wake the operator", ask.calls)
	}
}

// TestBashAlwaysAppendsItsStatus pins the fact the transcript's painter depends
// on: a result from bash ends with an exit status line on every path, so the
// painter can read the command's completion from the result and needs to guess
// nothing. A clean run appends "exit: 0", a non-zero run its own status, and an
// exec-layer failure appends a non-zero status after the error line.
func TestBashAlwaysAppendsItsStatus(t *testing.T) {
	r := testRegistry(t.TempDir())

	// A clean run whose own output begins with "error: ": the exit line must
	// still land, so the painter reads a clean run and not a refusal.
	out := r.run(context.Background(), "bash", `{"command":"echo 'error: connection refused'"}`)
	if !strings.HasSuffix(out, "exit: 0") {
		t.Fatalf("a clean run ends %q, want the exit: 0 line", out[strings.LastIndexByte(out, '\n')+1:])
	}
	if got := exitStatusPaintShape(out); got != 0 {
		t.Errorf("the clean run's status reads %d, want 0", got)
	}

	// A command that completes with a non-zero status keeps its own number.
	out = r.run(context.Background(), "bash", `{"command":"sh -c 'echo down; exit 7'"}`)
	if !strings.HasSuffix(out, "exit: 7") {
		t.Fatalf("a failed command ends %q, want its own status", out[strings.LastIndexByte(out, '\n')+1:])
	}
	if got := exitStatusPaintShape(out); got != 7 {
		t.Errorf("the failed command's status reads %d, want 7", got)
	}

	// The exec layer's own failure: the runner returns an error and no
	// output, so the branch returns the error line and a non-zero status. A
	// dead context is the deterministic way in: the command never ran.
	dead, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	time.Sleep(2 * time.Millisecond)
	out = r.run(dead, "bash", `{"command":"echo hi"}`)
	if !strings.HasPrefix(out, "error: ") {
		t.Fatalf("the exec failure said %q, want the error line", out)
	}
	if got := exitStatusPaintShape(out); got == -1 || got == 0 {
		t.Errorf("the exec failure ends with status %d, want a non-zero exit line", got)
	}
}

// exitStatusPaintShape reads the status the way the transcript's painter does:
// the last line only, so a command whose own output says "exit: 0" mid-stream
// is not the status. It mirrors internal/sinview's exitStatus, because the
// painter depends on the shape this test pins.
func exitStatusPaintShape(result string) int {
	text := strings.TrimRight(result, "\n")
	last := text[strings.LastIndexByte(text, '\n')+1:]
	var code int
	if _, err := fmt.Sscanf(last, "exit: %d", &code); err != nil {
		return -1
	}
	return code
}

// TestBashNamesTheOperatorAbort proves the tool result of a command the esc
// killed names who stopped it: a bare "exit: -1" reads to a model as the
// environment killing its work.
func TestBashNamesTheOperatorAbort(t *testing.T) {
	r := testRegistry(t.TempDir())
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(ErrOperatorAbort)

	out := r.run(ctx, "bash", `{"command":"echo hi"}`)
	if !strings.Contains(out, "the operator aborted this command") {
		t.Fatalf("an aborted command said %q, want the operator named", out)
	}
	// The status shape still holds: the painter reads the last line.
	if got := exitStatusPaintShape(out); got == -1 || got == 0 {
		t.Errorf("the aborted command ends with status %d, want a non-zero exit line", got)
	}
}
