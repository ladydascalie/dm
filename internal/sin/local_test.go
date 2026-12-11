package sin

// The local command door: a line the operator types for the shell. It runs in
// the runner the tools use and lands in the log as a cmd record, so the
// transcript replays it and the model never reads it.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// localAgent wires a loop over a fresh log with no model server, because a
// local command must never reach one.
func localAgent(t *testing.T, root string) (*Agent, *Session) {
	t.Helper()
	log, err := OpenSession(t.TempDir(), "local")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })

	prompts := Prompts{System: "test system prompt", Fold: "test fold prompt"}
	cfg := Config{Key: "k", Model: "test/model", Workspace: root, State: t.TempDir()}
	a := NewAgent(cfg, log, Options{
		Prompts: &prompts,
		Env:     func(string) string { return "" },
		MCP:     &MCPConfig{},
	})
	t.Cleanup(a.Close)
	// No URL is set, so a call that tried to reach the model would fail the
	// test rather than pass quietly.
	return a, log
}

// TestLocalRunsInTheShellAndCostsNoTurn pins the door: the command runs in the
// workspace, its output comes back, and the log holds one cmd record and no
// message. A cmd record is what makes the transcript replay it, and the absence
// of a message is what makes it free.
func TestLocalRunsInTheShellAndCostsNoTurn(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "one"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	a, log := localAgent(t, root)

	out, err := a.Local(context.Background(), "ls")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "one") {
		t.Fatalf("output = %q, want the listing", out)
	}
	if n := len(log.messages()); n != 0 {
		t.Fatalf("the log holds %d messages, want none: a ! line is not a turn", n)
	}
	recs := log.Transcript()
	if len(recs) != 1 || recs[0].Kind != "cmd" {
		t.Fatalf("log = %+v, want one cmd record", recs)
	}
	if recs[0].Note != "ls" || !strings.Contains(recs[0].Body, "one") {
		t.Fatalf("cmd record = %+v, want the line and its output", recs[0])
	}
}

// TestLocalKeepsTheExitCode pins what a failing command says: the exit code is
// appended to the output, so the transcript shows why a line produced nothing.
func TestLocalKeepsTheExitCode(t *testing.T) {
	a, log := localAgent(t, t.TempDir())

	out, err := a.Local(context.Background(), "exit 3")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "exit: 3") {
		t.Fatalf("output = %q, want the exit code named", out)
	}
	recs := log.Transcript()
	if len(recs) != 1 || !strings.Contains(recs[0].Body, "exit: 3") {
		t.Fatalf("log = %+v, want the exit code in the record", recs)
	}
}

// TestLocalLineIsInHistory proves the line comes back on up, beside the sent
// lines: the operator's own shell history is theirs to reuse.
func TestLocalLineIsInHistory(t *testing.T) {
	a, log := localAgent(t, t.TempDir())

	if _, err := a.Local(context.Background(), "true"); err != nil {
		t.Fatal(err)
	}
	hist := log.History()
	if len(hist) != 1 || hist[0] != "!true" {
		t.Fatalf("history = %q, want the line with its !", hist)
	}
}
