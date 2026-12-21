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

// sessionRecord is the session note every run writes at open, the one record a
// log holds when no turn has happened yet.
func sessionRecord() sin.Record {
	return sin.Record{Kind: "session", Note: `{"root":"/tmp","tools":[]}`}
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

// pinPruneStamp plants a freshly written prune stamp in this test's state root,
// so the background prune sinview.Run starts skips its walk and writes nothing.
//
// The prune goroutine outlives Run: it is started at the door and nobody joins
// it, because in production the process exits and nothing is waiting. A test
// that then removes its temp state directory races the goroutine's stamp write,
// and t.TempDir fails with "directory not empty" about one run in three under
// -count=3. A stamp younger than a day is a state the pruner already defines
// (PruneState returns Skipped on it), so the test says "this machine pruned
// today" and the goroutine returns without touching the tree.
func pinPruneStamp(t *testing.T) {
	t.Helper()
	root := filepath.Join(os.Getenv("XDG_STATE_HOME"), "sin")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "prune.stamp"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
}
