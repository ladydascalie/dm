package sinview

// The helpers a view test shares: a session log built from records, a model
// over it, and the keys that type a line.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dm/internal/sin"
	"dm/internal/tui"
)

// writeLog writes one session log under dir. The records are the caller's, so a
// test states the conversation it wants and nothing else.
func writeLog(t testing.TB, dir, id string, recs ...sin.Record) {
	t.Helper()
	var b strings.Builder
	for i := range recs {
		if recs[i].Seq == 0 {
			recs[i].Seq = i + 1
		}
		if recs[i].TS == "" {
			recs[i].TS = "2025-01-02T03:04:05Z"
		}
		line, err := json.Marshal(recs[i])
		if err != nil {
			t.Fatalf("record %d: %v", i, err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeLog is one open session log under a temporary directory.
func fakeLog(t testing.TB, id string, recs ...sin.Record) *sin.Session {
	t.Helper()
	dir := t.TempDir()
	writeLog(t, dir, id, recs...)
	log, err := sin.OpenSession(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	return log
}

// modelFor builds a model over one log at one size.
func modelFor(t *testing.T, log *sin.Session, cols, rows int) *model {
	t.Helper()
	m := newModel(log.ID())
	m.cols, m.rows = cols, rows
	m.modelID = "test/model"
	m.log = log
	m.hist = log.History()
	return m
}

// typeLine types s one rune at a time, the way the decoder names a printable
// key.
func typeLine(m *model, s string) {
	for _, r := range s {
		m.key(tui.Key{Name: string(r)})
	}
}

// userRecord is one turn the operator sent.
func userRecord(text string, images ...string) sin.Record {
	return sin.Record{Kind: "msg", Msg: &sin.Message{Role: "user", Content: text, Images: images}}
}

// assistantRecord is one answer, with the tool calls it asked for.
func assistantRecord(text string, calls ...sin.ToolCall) sin.Record {
	return sin.Record{Kind: "msg", Msg: &sin.Message{Role: "assistant", Content: text, ToolCalls: calls}}
}

// toolResult is one tool's result.
func toolResult(id, name, content string) sin.Record {
	return sin.Record{Kind: "msg", Msg: &sin.Message{Role: "tool", ToolCallID: id, Content: content}}
}

// call is one tool call.
func call(id, name, args string) sin.ToolCall {
	return sin.ToolCall{ID: id, Function: sin.FunctionCall{Name: name, Arguments: args}}
}
