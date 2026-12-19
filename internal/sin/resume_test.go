package sin

// The resume boundary: a log carries the tree it was opened on, a later open
// compares it with the tree now, and the difference reaches the prompt and the
// operator. Every test injects its git, so no repository is needed.

import (
	"fmt"
	"strings"
	"testing"
)

// fakeGit answers the four commands a resume reads, keyed by their arguments.
func fakeGit(root, branch, head string, trees ...string) Git {
	return func(dir string, args ...string) (string, error) {
		switch strings.Join(args, " ") {
		case "rev-parse --show-toplevel":
			return root, nil
		case "rev-parse --abbrev-ref HEAD":
			return branch, nil
		case "rev-parse HEAD":
			return head, nil
		case "worktree list --porcelain":
			var b strings.Builder
			for _, tree := range trees {
				fmt.Fprintf(&b, "worktree %s\nHEAD %s\nbranch refs/heads/main\n\n", tree, head)
			}
			return b.String(), nil
		}
		return "", fmt.Errorf("unexpected git %v", args)
	}
}

// resumeAgent is a loop with pinned prompts and no environment, so a resume
// reads only what the test gives it.
func resumeAgent(t *testing.T, git Git) *Agent {
	t.Helper()
	return resumeAgentOn(t, t.TempDir(), t.TempDir(), git)
}

// resumeAgentOn is the same loop over a log the test named, so a second open
// can read what the first one wrote.
func resumeAgentOn(t *testing.T, dir, workspace string, git Git) *Agent {
	t.Helper()
	log, err := OpenSession(dir, "resume")
	if err != nil {
		t.Fatal(err)
	}
	prompts := Prompts{System: "test system prompt"}
	cfg := Config{Workspace: workspace}
	return NewAgent(cfg, log, Options{Prompts: &prompts, Env: func(string) string { return "" }, Git: git, MCP: testMCP()})
}

// TestFreshSessionRecordsTheNote: a log with no session note records the tree
// and the tools it was opened with, and reports nothing. A replay keeps the
// note, so the next open compares against it, not against nothing.
func TestFreshSessionRecordsTheNote(t *testing.T) {
	git := fakeGit("/repo", "main", "aaaaaaabbbbbbb", "/repo", "/repo.worktrees/w2")
	dir, ws := t.TempDir(), t.TempDir()

	a := resumeAgentOn(t, dir, ws, git)
	r, err := a.BeginResume("/repo")
	if err != nil {
		t.Fatal(err)
	}
	if !r.Empty() {
		t.Fatalf("a fresh log resumed %+v, want nothing to compare", r)
	}
	if a.prompts.System != "test system prompt" {
		t.Fatalf("a fresh log changed the prompt: %q", a.prompts.System)
	}
	if a.log.LastNote("session") == "" {
		t.Fatal("a fresh log recorded no session note")
	}
	got := a.sessionPointFor(t)
	if got.Root != "/repo" || got.Branch != "main" || got.Head != "aaaaaaabbbbbbb" {
		t.Fatalf("session note = %+v, want the tree it was opened on", got)
	}
	if want := a.Surface(); !equalStrings(got.Tools, want) {
		t.Fatalf("session note tools = %v, want the declared %v", got.Tools, want)
	}
	_ = a.log.Close()

	// The same log, opened again, still carries the note.
	b := resumeAgentOn(t, dir, ws, git)
	defer func() { _ = b.log.Close() }()
	if b.log.LastNote("session") == "" {
		t.Fatal("a replay dropped the session note")
	}
	if r, err := b.BeginResume("/repo"); err != nil || !r.Empty() {
		t.Fatalf("a replay of the same tree resumed %+v, err %v", r, err)
	}
}

// TestMovedHeadFoldsTheParagraph: an old note and a new HEAD yield the prompt
// paragraph and the operator's line, and the paragraph lands once.
func TestMovedHeadFoldsTheParagraph(t *testing.T) {
	a := resumeAgent(t, fakeGit("/repo", "main", "bbbbbbbccccccc", "/repo", "/repo.worktrees/w2"))
	old := sessionPoint{Root: "/repo", Branch: "main", Head: "aaaaaaabbbbbbb", Tools: a.Surface()}
	if err := a.log.Note("session", encodePoint(old)); err != nil {
		t.Fatal(err)
	}

	r, err := a.BeginResume("/repo")
	if err != nil {
		t.Fatal(err)
	}
	if r.Empty() {
		t.Fatal("a moved HEAD reported nothing")
	}

	para := r.Paragraph()
	for _, want := range []string{"aaaaaaa to bbbbbbb", "2 worktrees", "/repo.worktrees/w2", "Re-read a file before you edit it"} {
		if !strings.Contains(para, want) {
			t.Fatalf("paragraph misses %q:\n%s", want, para)
		}
	}
	if !strings.Contains(a.prompts.System, para) {
		t.Fatalf("the prompt does not carry the paragraph:\n%s", a.prompts.System)
	}

	line := r.Line()
	for _, want := range []string{"resumed:", "HEAD aaaaaaa -> bbbbbbb", "2 worktrees"} {
		if !strings.Contains(line, want) {
			t.Fatalf("line %q misses %q", line, want)
		}
	}
	if strings.Contains(line, "tools") {
		t.Fatalf("line %q names a tool change that did not happen", line)
	}

	// A second check of the same agent must not fold the paragraph twice.
	if _, err := a.BeginResume("/repo"); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(a.prompts.System, "Re-read a file before you edit it"); n != 1 {
		t.Fatalf("the paragraph landed %d times, want once", n)
	}
}

// TestUnchangedTreeYieldsNothing: the same tree, the same branch and the same
// tools say nothing to the model and nothing to the operator.
func TestUnchangedTreeYieldsNothing(t *testing.T) {
	a := resumeAgent(t, fakeGit("/repo", "main", "aaaaaaabbbbbbb", "/repo", "/repo.worktrees/w2"))
	same := sessionPoint{Root: "/repo", Branch: "main", Head: "aaaaaaabbbbbbb", Tools: a.Surface()}
	if err := a.log.Note("session", encodePoint(same)); err != nil {
		t.Fatal(err)
	}

	r, err := a.BeginResume("/repo")
	if err != nil {
		t.Fatal(err)
	}
	if !r.Empty() || r.Paragraph() != "" || r.Line() != "" {
		t.Fatalf("an unchanged tree resumed %+v", r)
	}
	if a.prompts.System != "test system prompt" {
		t.Fatalf("an unchanged tree changed the prompt: %q", a.prompts.System)
	}
}

// TestToolChangeNamesAddedAndRemoved: a declared tool that left and one that
// arrived are named, in the prompt and in the line.
func TestToolChangeNamesAddedAndRemoved(t *testing.T) {
	r := Resume{
		Old: sessionPoint{Root: "/repo", Branch: "main", Head: "aaaaaaa", Tools: []string{"bash", "read"}},
		New: sessionPoint{Root: "/repo", Branch: "main", Head: "aaaaaaa", Tools: []string{"bash", "code"}},
	}
	if r.Empty() {
		t.Fatal("a changed tool list reported nothing")
	}
	if got := r.Added(); !equalStrings(got, []string{"code"}) {
		t.Fatalf("added = %v, want code", got)
	}
	if got := r.Removed(); !equalStrings(got, []string{"read"}) {
		t.Fatalf("removed = %v, want read", got)
	}
	para := r.Paragraph()
	if !strings.Contains(para, "Tools joined: code.") || !strings.Contains(para, "Tools left: read.") {
		t.Fatalf("paragraph does not name the change:\n%s", para)
	}
	line := r.Line()
	if !strings.Contains(line, "tools +code") || !strings.Contains(line, "tools -read") {
		t.Fatalf("line %q does not name the change", line)
	}
}

// TestUnreadableTreeRecordsThePath: no repository and no git is not a failure
// of the session, but the workspace still has a path. The note carries it, so a
// later open in another directory names the move instead of continuing unnamed.
func TestUnreadableTreeRecordsThePath(t *testing.T) {
	norepo := func(string, ...string) (string, error) {
		return "", fmt.Errorf("not a git repository")
	}
	dir := t.TempDir()
	a := resumeAgentOn(t, dir, t.TempDir(), norepo)
	r, err := a.BeginResume("/tmp/somewhere")
	if err != nil {
		t.Fatalf("an unreadable tree failed the session: %v", err)
	}
	if !r.Empty() {
		t.Fatalf("a fresh log resumed %+v", r)
	}
	got := a.sessionPointFor(t)
	if got.Root != "/tmp/somewhere" || got.Branch != "" || got.Head != "" {
		t.Fatalf("session note = %+v, want the path and nothing else", got)
	}

	// A second open in another directory is the boundary this note exists for.
	b := resumeAgentOn(t, dir, t.TempDir(), norepo)
	r, err = b.BeginResume("/tmp/elsewhere")
	if err != nil {
		t.Fatal(err)
	}
	if r.Old.Root != "/tmp/somewhere" || r.New.Root != "/tmp/elsewhere" {
		t.Fatalf("resume = %+v, want the two paths", r)
	}
	if want := "worktree /tmp/somewhere -> /tmp/elsewhere"; !strings.Contains(r.Line(), want) {
		t.Fatalf("line = %q, want %q", r.Line(), want)
	}
	if !strings.Contains(b.prompts.System, "Paths you used before point at the old tree") {
		t.Fatalf("the prompt did not carry the move: %q", b.prompts.System)
	}
}

// sessionPointFor is the agent's own reading of its note, so a test can compare
// the record with the tree it names.
func (a *Agent) sessionPointFor(t *testing.T) sessionPoint {
	t.Helper()
	p, ok := a.sessionPoint()
	if !ok {
		t.Fatal("the log carries no readable session note")
	}
	return p
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// movableGit answers like a repository whose HEAD the test moves.
func movableGit(root, branch string, head *string, trees ...string) Git {
	return func(dir string, args ...string) (string, error) {
		return fakeGit(root, branch, *head, trees...)(dir, args...)
	}
}

// openAgain opens the same log again, as a later run would, and resumes it.
func openAgain(t *testing.T, dir, workspace string, git Git) (Resume, *Agent) {
	t.Helper()
	a := resumeAgentOn(t, dir, workspace, git)
	t.Cleanup(func() { _ = a.log.Close() })
	r, err := a.BeginResume(workspace)
	if err != nil {
		t.Fatal(err)
	}
	return r, a
}

// TestResumeRefreshesTheNote proves the boundary is "since you last ran": each
// open records where it stood, so the next one names only the move since then.
func TestResumeRefreshesTheNote(t *testing.T) {
	head := "1111111111111111"
	git := movableGit("/repo", "main", &head, "/repo")
	dir, ws := t.TempDir(), t.TempDir()

	// The first run records the tree and compares against nothing.
	first := resumeAgentOn(t, dir, ws, git)
	_ = first.log.Close()
	if r, a := openAgain(t, dir, ws, git); !r.Empty() || a.sessionPointFor(t).Head != head {
		t.Fatalf("the first move = %+v, want nothing", r)
	}

	// A move since the first run: one paragraph naming it, and the note now
	// holds the new HEAD.
	head = "2222222222222222"
	r, a := openAgain(t, dir, ws, git)
	if !strings.Contains(r.Paragraph(), "1111111 to 2222222") {
		t.Fatalf("paragraph does not name the first move:\n%s", r.Paragraph())
	}
	if got := a.sessionPointFor(t).Head; got != head {
		t.Fatalf("note holds %q, want the HEAD just opened", got)
	}

	// A second move: the paragraph names it alone. The first move is spent,
	// because the run between the two wrote the note.
	head = "3333333333333333"
	r2, a2 := openAgain(t, dir, ws, git)
	para := r2.Paragraph()
	if !strings.Contains(para, "2222222 to 3333333") {
		t.Fatalf("paragraph does not name the second move:\n%s", para)
	}
	if strings.Contains(para, "1111111") {
		t.Fatalf("paragraph repeated the spent move:\n%s", para)
	}
	if got := a2.sessionPointFor(t).Head; got != head {
		t.Fatalf("note holds %q, want the HEAD just opened", got)
	}
}

// TestSecondOpenWithNoMoveStillWritesTheNote: an unchanged tree says nothing but
// still moves the boundary forward, so a later move is measured from this run.
func TestSecondOpenWithNoMoveStillWritesTheNote(t *testing.T) {
	head := "1111111111111111"
	git := movableGit("/repo", "main", &head, "/repo")
	dir, ws := t.TempDir(), t.TempDir()

	// The first open records the tree and reports nothing.
	first := resumeAgentOn(t, dir, ws, git)
	if r, err := first.BeginResume("/repo"); err != nil || !r.Empty() {
		t.Fatalf("the first open resumed %+v, err %v", r, err)
	}
	_ = first.log.Close()

	// The second open moved nothing, reports nothing, and still writes the note.
	r, a := openAgain(t, dir, ws, git)
	if !r.Empty() {
		t.Fatalf("an unchanged tree resumed %+v", r)
	}
	if n := sessionNotes(a.log); n != 2 {
		t.Fatalf("session notes = %d, want one per open", n)
	}
}

// sessionNotes counts the session note records in a log.
func sessionNotes(log *Session) int {
	n := 0
	for _, r := range log.Transcript() {
		if r.Kind == "session" {
			n++
		}
	}
	return n
}
