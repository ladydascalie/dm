package sin

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSessionKeepsTheTypedLine(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenSession(dir, "t")
	if err != nil {
		t.Fatal(err)
	}
	body := "Follow this skill.\n\nexpanded instructions"
	if err := s.appendInput(Message{Role: "user", Content: body}, "/skill:deploy prod"); err != nil {
		t.Fatal(err)
	}
	if err := s.append(Message{Role: "user", Content: "plain turn"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Note("cmd", "tree"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	re, err := OpenSession(dir, "t")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = re.Close() }()

	// The content is the expanded instructions; the history is the typed line.
	if got := re.messages()[0].Content; got != body {
		t.Fatalf("content = %q, want the instructions", got)
	}
	want := []string{"/skill:deploy prod", "plain turn", "!tree"}
	got := re.History()
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("history = %q, want %q", got, want)
	}
}

func TestSessionReplaysMessages(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenSession(dir, "t")
	if err != nil {
		t.Fatal(err)
	}
	turns := []Message{
		{Role: "user", Content: "read a.txt"},
		{Role: "assistant", Content: "reading", ToolCalls: []ToolCall{{ID: "call_1", Type: "function"}}},
		{Role: "tool", ToolCallID: "call_1", Content: "1\thello"},
		{Role: "assistant", Content: "done"},
	}
	for _, m := range turns {
		if err := s.append(m); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Note("usage", "10 in / 2 out"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	re, err := OpenSession(dir, "t")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = re.Close() }()

	got := re.messages()
	if len(got) != len(turns) {
		t.Fatalf("replayed %d messages, want %d", len(got), len(turns))
	}
	for i := range turns {
		if got[i].Role != turns[i].Role || got[i].Content != turns[i].Content {
			t.Fatalf("message %d = %+v, want %+v", i, got[i], turns[i])
		}
	}
	if got[1].ToolCalls[0].ID != "call_1" {
		t.Fatalf("tool call lost: %+v", got[1])
	}
	if want := filepath.Join(dir, "t.jsonl"); re.file.Name() != want {
		t.Fatalf("log path = %s, want %s", re.file.Name(), want)
	}
	if re.seq != 5 {
		t.Fatalf("seq = %d, want 5", re.seq)
	}
}

func TestSessionToleratesTornTail(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenSession(dir, "torn")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.append(Message{Role: "user", Content: "hi"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.file.WriteString(`{"kind":"msg","ts":"x","seq":2,"msg":{"role":"assis`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	re, err := OpenSession(dir, "torn")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = re.Close() }()
	if len(re.messages()) != 1 {
		t.Fatalf("messages = %+v", re.messages())
	}
	if err := re.append(Message{Role: "user", Content: "again"}); err != nil {
		t.Fatal(err)
	}
	again, err := OpenSession(dir, "torn")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = again.Close() }()
	if len(again.messages()) != 2 {
		t.Fatalf("messages after repair = %+v", again.messages())
	}
}

func TestSessionKeepsALocalCommandOutOfMessages(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenSession(dir, "cmd")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.append(Message{Role: "user", Content: "hi"}); err != nil {
		t.Fatal(err)
	}
	if err := s.cmd("tree", "a\nb\n", 12*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	re, err := OpenSession(dir, "cmd")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = re.Close() }()

	if got := len(re.messages()); got != 1 {
		t.Fatalf("messages = %d, want 1: a local command must cost no turn", got)
	}
	recs := re.Transcript()
	if len(recs) != 2 || recs[1].Kind != "cmd" {
		t.Fatalf("transcript = %+v", recs)
	}
	if recs[1].Note != "tree" || recs[1].Body != "a\nb\n" || recs[1].Ms != 12 {
		t.Fatalf("cmd record = %+v", recs[1])
	}
}

func TestCompactionShortensTheContextNotTheLog(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenSession(dir, "fold")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 10 {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		if err := s.append(Message{Role: role, Content: fmt.Sprintf("m%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.compact(6, "the first six messages said m0 to m5"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	re, err := OpenSession(dir, "fold")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = re.Close() }()

	if len(re.messages()) != 10 {
		t.Fatalf("the log lost messages: %d", len(re.messages()))
	}
	ctx := re.contextMessages()
	if len(ctx) != 1+4 {
		t.Fatalf("context = %d messages, want summary + 4", len(ctx))
	}
	if !strings.Contains(ctx[0].Content, "m0 to m5") || ctx[0].Role != "user" {
		t.Fatalf("summary message = %+v", ctx[0])
	}
	if ctx[1].Content != "m6" {
		t.Fatalf("first kept message = %q", ctx[1].Content)
	}
}

// TestSessionReadsWhileWriting pins the log's lock: every reader a view uses
// may run while the turn appends. Under -race this is the snapshot's proof.
func TestSessionReadsWhileWriting(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenSession(dir, "race")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 100; i++ {
			if err := s.Note("tick", fmt.Sprint(i)); err != nil {
				return
			}
		}
	}()
	for {
		select {
		case <-done:
			if got := len(s.Transcript()); got != 100 {
				t.Fatalf("the log holds %d records, want 100", got)
			}
			return
		default:
			_ = s.Transcript()
			_ = s.History()
			_ = s.LastNote("tick")
			_ = s.Records()
		}
	}
}
