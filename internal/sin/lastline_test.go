package sin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeLog writes records as a session log under dir and returns its path. A
// raw string is written verbatim, so a test can hand the reader a torn line.
func writeLog(t *testing.T, dir string, recs ...any) string {
	t.Helper()
	path := filepath.Join(dir, "s.jsonl")
	var b strings.Builder
	for _, r := range recs {
		if s, ok := r.(string); ok {
			b.WriteString(s)
			continue
		}
		line, err := json.Marshal(r)
		if err != nil {
			t.Fatalf("marshal %#v: %v", r, err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatalf("write log: %v", err)
	}
	return path
}

// msgRec is one msg record of a role, with content and optional tool calls.
func msgRec(role, content string, calls ...ToolCall) Record {
	return Record{Kind: "msg", Msg: &Message{Role: role, Content: content, ToolCalls: calls}}
}

// TestLastTranscriptLineAssistantWinsOverAnEarlierTurn pins that the newest
// record that paints wins, and that a later think record does not take the line
// from the answer above it.
func TestLastTranscriptLineAssistantWinsOverAnEarlierTurn(t *testing.T) {
	dir := t.TempDir()
	path := writeLog(t, dir,
		msgRec("user", "run the tests"),
		Record{Kind: "think", Body: "the operator wants a test run"},
		msgRec("assistant", "Ran the suite and it passes."),
		Record{Kind: "usage", Note: "10 in / 5 out / 15 total, $0.00001"},
	)
	if got, want := LastTranscriptLine(path), "Ran the suite and it passes."; got != want {
		t.Fatalf("line = %q, want %q", got, want)
	}
}

// TestLastTranscriptLineToolCall pins the shape of a call row: the tool name
// and its command, the last call when a message asks for several, the name
// alone when the arguments carry no known field, and the name alone when the
// arguments do not parse.
func TestLastTranscriptLineToolCall(t *testing.T) {
	cases := []struct {
		name string
		call ToolCall
		want string
	}{
		{
			name: "command",
			call: ToolCall{ID: "a", Type: "function", Function: FunctionCall{Name: "bash", Arguments: `{"command":"go test ./internal/sin/"}`}},
			want: "bash go test ./internal/sin/",
		},
		{
			name: "path over command order",
			call: ToolCall{ID: "b", Type: "function", Function: FunctionCall{Name: "read", Arguments: `{"path":"internal/sin/session.go"}`}},
			want: "read internal/sin/session.go",
		},
		{
			name: "no known field",
			call: ToolCall{ID: "c", Type: "function", Function: FunctionCall{Name: "tool_search", Arguments: `{"limit":8,"query":"hunk baton"}`}},
			want: "tool_search hunk baton",
		},
		{
			name: "nothing known at all",
			call: ToolCall{ID: "d", Type: "function", Function: FunctionCall{Name: "plan", Arguments: `{"limit":8}`}},
			want: "plan",
		},
		{
			name: "empty arguments",
			call: ToolCall{ID: "e", Type: "function", Function: FunctionCall{Name: "scratch"}},
			want: "scratch",
		},
		{
			name: "arguments that do not parse",
			call: ToolCall{ID: "f", Type: "function", Function: FunctionCall{Name: "bash", Arguments: `{"command":`}},
			want: "bash",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := writeLog(t, t.TempDir(),
				msgRec("user", "do the thing"),
				msgRec("assistant", "", c.call),
			)
			got := LastTranscriptLine(path)
			if got != c.want {
				t.Fatalf("line = %q, want %q", got, c.want)
			}
			if strings.Contains(got, "\n") {
				t.Fatalf("line %q holds a newline", got)
			}
		})
	}

	// The last call of a batch is the one the row names last.
	path := writeLog(t, t.TempDir(), msgRec("assistant", "",
		ToolCall{ID: "1", Type: "function", Function: FunctionCall{Name: "read", Arguments: `{"path":"a.go"}`}},
		ToolCall{ID: "2", Type: "function", Function: FunctionCall{Name: "bash", Arguments: `{"command":"git status"}`}},
	))
	if got, want := LastTranscriptLine(path), "bash git status"; got != want {
		t.Fatalf("batch line = %q, want %q", got, want)
	}
}

// TestLastTranscriptLineUserRecord pins that a user turn shows the line the
// operator typed, and the content when the record carries no separate input.
func TestLastTranscriptLineUserRecord(t *testing.T) {
	dir := t.TempDir()
	typed := writeLog(t, dir, Record{
		Kind:  "msg",
		Msg:   &Message{Role: "user", Content: "expanded skill instructions\nmore of them"},
		Input: "/notes hello there",
	})
	if got, want := LastTranscriptLine(typed), "/notes hello there"; got != want {
		t.Fatalf("typed line = %q, want %q", got, want)
	}

	plain := writeLog(t, dir, msgRec("user", "what does this function do"))
	if got, want := LastTranscriptLine(plain), "what does this function do"; got != want {
		t.Fatalf("plain line = %q, want %q", got, want)
	}
}

// TestLastTranscriptLineDimKinds pins the shape of the five records that paint
// a dim line of their own.
func TestLastTranscriptLineDimKinds(t *testing.T) {
	cases := []struct {
		name string
		rec  Record
		want string
	}{
		{"cmd", Record{Kind: "cmd", Note: "make install", Body: "lots of output\nmore"}, "!make install"},
		{"fail", Record{Kind: "fail", Note: "turn", Body: "provider said no"}, "fail: turn"},
		{"abort note", Record{Kind: "abort", Note: "turn aborted by the operator", Msg: &Message{Role: "user", Content: abortMessage}}, "turn aborted by the operator"},
		{"abort bare", Record{Kind: "abort"}, "turn aborted"},
		{"gate", Record{Kind: "gate", Note: "continue 20"},
			"gate: continue 20"},
		{"sweep", Record{Kind: "sweep", Note: "closed pane w1p2, owner gone"}, "sweep: closed pane w1p2, owner gone"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := writeLog(t, t.TempDir(), msgRec("assistant", "an answer"), c.rec)
			got := LastTranscriptLine(path)
			if got != c.want {
				t.Fatalf("line = %q, want %q", got, c.want)
			}
		})
	}
}

// TestLastTranscriptLineSkipsUnpaintedRecords pins that a log ending in a
// record the transcript paints no row for returns the newest line that does
// paint, and that a log holding no painted record at all returns "".
func TestLastTranscriptLineSkipsUnpaintedRecords(t *testing.T) {
	skipped := []Record{
		{Kind: "think", Body: "reasoning the reader never asked for"},
		{Kind: "usage", Note: "10 in / 5 out / 15 total, $0.00001"},
		{Kind: "usage-unknown", Note: "cost not reported"},
		{Kind: "tool-load", Note: "hunk"},
		{Kind: "route", Note: "openrouter auto"},
		{Kind: "file", Note: "internal/sin/session.go", Body: "deadbeef"},
		{Kind: "compact", Note: "40", Body: "a summary"},
		{Kind: "attach", Note: "pane w1p1"},
		{Kind: "result", Note: "done"},
		{Kind: "local", Note: ""},
		{Kind: "handoff", Note: "hunk"},
		{Kind: "session", Note: "id"},
		{Kind: "pane", Note: "w1p1"},
		msgRec("tool", "tool output that belongs to its call block"),
		msgRec("system", "a system line"),
	}
	for _, r := range skipped {
		path := writeLog(t, t.TempDir(), msgRec("assistant", "the answer above"), r)
		if got, want := LastTranscriptLine(path), "the answer above"; got != want {
			t.Fatalf("after %s record: line = %q, want %q", r.Kind, got, want)
		}
	}

	// A log of nothing but skipped records has no transcript line.
	path := writeLog(t, t.TempDir(), skipped)
	if got := LastTranscriptLine(path); got != "" {
		t.Fatalf("log with no painted record gave %q, want empty", got)
	}
}

// TestLastTranscriptLineEmptyAndTorn pins that a blank file, a missing file and
// a torn last line give "" or the line above without panicking.
func TestLastTranscriptLineEmptyAndTorn(t *testing.T) {
	dir := t.TempDir()

	blank := writeLog(t, dir)
	if got := LastTranscriptLine(blank); got != "" {
		t.Fatalf("blank log gave %q, want empty", got)
	}

	missing := filepath.Join(dir, "no-such-session.jsonl")
	if got := LastTranscriptLine(missing); got != "" {
		t.Fatalf("missing log gave %q, want empty", got)
	}

	// A torn last line is half a record: the reader skips it and takes the line
	// above, and the log is small enough that the full read is what finds it.
	torn := writeLog(t, t.TempDir(),
		msgRec("assistant", "the whole answer"),
		`{"kind":"msg","msg":{"role":"assistant","content":"half a rec`,
	)
	if got, want := LastTranscriptLine(torn), "the whole answer"; got != want {
		t.Fatalf("torn log gave %q, want %q", got, want)
	}

	// A log whose only line is torn has no line at all.
	onlyTorn := writeLog(t, t.TempDir(), `{"kind":"msg","msg":{"role":"assis`)
	if got := LastTranscriptLine(onlyTorn); got != "" {
		t.Fatalf("torn only log gave %q, want empty", got)
	}
}

// TestLastTranscriptLineNoNewline pins that no case returns a newline, and that
// a multi-line answer returns its first non-blank line with whitespace
// collapsed.
func TestLastTranscriptLineNoNewline(t *testing.T) {
	path := writeLog(t, t.TempDir(), msgRec("assistant", "\n\n   first   real\tline  \nsecond line\nthird"))
	if got, want := LastTranscriptLine(path), "first real line"; got != want {
		t.Fatalf("line = %q, want %q", got, want)
	}

	path = writeLog(t, t.TempDir(), msgRec("assistant", "one line\nand another\n"))
	if got := LastTranscriptLine(path); strings.Contains(got, "\n") {
		t.Fatalf("line %q holds a newline", got)
	}
}

// TestLastTranscriptLineReadsBeforeTheTail pins the fallback: a log larger than
// the tail window whose only transcript line is at the start is still found,
// because the full read runs when the tail yields no candidate.
func TestLastTranscriptLineReadsBeforeTheTail(t *testing.T) {
	dir := t.TempDir()
	recs := []any{msgRec("assistant", "the only painted line")}
	// One large think record fills the log, then enough small unpainted records
	// that the tail window holds records of its own and no candidate among
	// them. The candidate then sits well before the tail's first record.
	recs = append(recs, Record{Kind: "think", Body: strings.Repeat("reasoning ", 10000)})
	for i := 0; i < 40; i++ {
		recs = append(recs, Record{Kind: "usage", Note: "10 in / 5 out / 15 total, $0.00001"})
	}
	path := writeLog(t, dir, recs...)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat log: %v", err)
	}
	if info.Size() <= lastLineTailBytes {
		t.Fatalf("log is %d bytes, want more than the %d byte tail window", info.Size(), lastLineTailBytes)
	}
	if got := len(ReadSessionTail(path, lastLineTailBytes)); got == 0 {
		t.Fatal("the tail read returned no records, so the test does not prove the fallback")
	}
	if got, want := LastTranscriptLine(path), "the only painted line"; got != want {
		t.Fatalf("line = %q, want %q", got, want)
	}
}
