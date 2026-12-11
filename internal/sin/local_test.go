package sin

// The local command door: a line the operator types for the shell. It runs in
// the runner the tools use and lands in the log as one cmd record, which is the
// transcript's block and the model's message at once. It costs no turn: the
// record is not a round of the loop and no call is made for it, so a listing the
// operator wanted is read by the next turn rather than paid for now.

import (
	"context"
	"encoding/json"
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
// workspace, its output comes back, and the log holds one cmd record. The record
// carries the line and the output twice over: the note and body the transcript
// paints, and the message the next turn reads.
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
	recs := log.Transcript()
	if len(recs) != 1 || recs[0].Kind != "cmd" {
		t.Fatalf("log = %+v, want one cmd record", recs)
	}
	if recs[0].Note != "ls" || !strings.Contains(recs[0].Body, "one") {
		t.Fatalf("cmd record = %+v, want the line and its output", recs[0])
	}
	// The model reads it, and reads it as the operator's shell, not as a
	// question: a line with output and no label would read as a prompt.
	msgs := log.contextMessages()
	if len(msgs) != 1 {
		t.Fatalf("context = %d messages, want the command", len(msgs))
	}
	if msgs[0].Role != "user" {
		t.Fatalf("the command reads as %q, want a user message", msgs[0].Role)
	}
	for _, want := range []string{"$ ls", "one"} {
		if !strings.Contains(msgs[0].Content, want) {
			t.Errorf("the model reads %q, want %q in it", msgs[0].Content, want)
		}
	}
}

// TestLocalReadsAsAShellLineAndNotATurn pins the meter's side of it: a cmd
// record carries a message, but it opens no turn, so the row's turn segment is
// still empty while the operator's own shell is what ran.
func TestLocalReadsAsAShellLineAndNotATurn(t *testing.T) {
	a, log := localAgent(t, t.TempDir())

	if _, err := a.Local(context.Background(), "true"); err != nil {
		t.Fatal(err)
	}
	if n := lastOperatorLine(log.Transcript()); n != -1 {
		t.Fatalf("the log opens a turn at %d, want none: a ! line is not a turn", n)
	}
	if got := len(log.History()); got != 1 {
		t.Fatalf("history = %d lines, want the command", got)
	}
}

// TestLocalReachesTheNextRequestBody is the claim the operator asked for: a
// question about "the above" finds the command and its output on the wire.
func TestLocalReachesTheNextRequestBody(t *testing.T) {
	srv := newBodyServer(t, streamOK)
	defer srv.Close()

	a, _ := localAgent(t, t.TempDir())
	a.client.URL = srv.URL
	a.client.Router = nil

	if _, err := a.Local(context.Background(), "echo one"); err != nil {
		t.Fatal(err)
	}
	if err := a.Turn(context.Background(), "can you see the above?"); err != nil {
		t.Fatal(err)
	}

	_, raw := srv.sent(t, 0)
	var body struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatal(err)
	}
	var seen bool
	for _, m := range body.Messages {
		if m.Role == "user" && strings.Contains(m.Content, "$ echo one") && strings.Contains(m.Content, "one") {
			seen = true
		}
	}
	if !seen {
		t.Fatalf("the request does not carry the command: %s", raw)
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
	if msgs := log.contextMessages(); len(msgs) != 1 || !strings.Contains(msgs[0].Content, "exit: 3") {
		t.Fatalf("context = %+v, want the exit code read by the model too", msgs)
	}
}

// TestLocalMessageClipsTheOutput pins the cap: the transcript keeps the whole
// output because the operator asked for it, and the model reads a clipped copy
// so one loud command cannot fill the window.
func TestLocalMessageClipsTheOutput(t *testing.T) {
	big := strings.Repeat("x", localOutputCap*2)
	got := localMessage("cat big", big)
	if len(got) > localOutputCap+128 {
		t.Fatalf("the model reads %d bytes, want a clip near %d", len(got), localOutputCap)
	}
	if !strings.Contains(got, "clipped") {
		t.Fatalf("the clipped message does not say so: %q", got)
	}
	if got := localMessage("true", ""); !strings.Contains(got, "(no output)") {
		t.Fatalf("an empty output reads as %q, want it named", got)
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
