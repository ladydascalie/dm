package sin

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func statsFixture() []Record {
	at := func(ms int) string {
		return time.Date(2026, 12, 8, 22, 0, 0, ms*1000*1000, time.UTC).Format(time.RFC3339Nano)
	}
	return []Record{
		{Kind: "msg", TS: at(0), Msg: &Message{Role: "user", Content: "read a.txt"}},
		{Kind: "msg", TS: at(1000), Msg: &Message{Role: "assistant", ToolCalls: []ToolCall{
			{ID: "c1", Type: "function", Function: FunctionCall{Name: "read", Arguments: `{"path":"a.txt"}`}},
		}}},
		{Kind: "usage", TS: at(1050), Model: "test/model", Usage: &Usage{PromptTokens: 100, CompletionTokens: 10, Cost: 0.001},
			Chars: &ReqChars{Sys: 100, Tools: 300, Msgs: 600}},
		{Kind: "msg", TS: at(1450), Msg: &Message{Role: "tool", ToolCallID: "c1", Content: "hello"}},
		{Kind: "msg", TS: at(2500), Msg: &Message{Role: "assistant", Content: "done"}},
		{Kind: "cmd", TS: at(3000), Note: "tree", Body: "a\nb\n", Ms: 250},
	}
}

func TestStatsTimetable(t *testing.T) {
	st := BuildStats(statsFixture())

	if len(st.turns) != 1 {
		t.Fatalf("turns = %d, want 1", len(st.turns))
	}
	if st.modelCalls != 2 {
		t.Fatalf("model calls = %d, want 2", st.modelCalls)
	}
	if st.in != 100 || st.out != 10 {
		t.Fatalf("tokens = %d/%d", st.in, st.out)
	}
	if st.cost != 0.001 {
		t.Fatalf("cost = %v", st.cost)
	}
	if st.locals != 1 {
		t.Fatalf("locals = %d, want 1", st.locals)
	}
	// 400 of 1000 characters were the harness, so 40 of 100 prompt tokens.
	if st.surface.fixed != 40 || st.surface.msg != 60 {
		t.Fatalf("surface = %+v", st.surface)
	}
	if st.surface.sys != 10 || st.surface.tools != 30 {
		t.Fatalf("surface split = %+v", st.surface)
	}

	read := st.tools["read"]
	if read == nil || read.calls != 1 || read.size != 5 {
		t.Fatalf("read tool = %+v", read)
	}

	ev := st.turns[0].events
	if len(ev) != 4 {
		t.Fatalf("events = %d, want model, tool, model, local", len(ev))
	}
	if ev[1].kind != "tool" || ev[1].name != "read" || ev[1].dur != 400*time.Millisecond {
		t.Fatalf("tool event = %+v", ev[1])
	}
	if ev[3].kind != "local" || ev[3].dur != 250*time.Millisecond {
		t.Fatalf("local event = %+v", ev[3])
	}
	if got := ev[1].args; got != `{"path":"a.txt"}` {
		t.Fatalf("tool args = %q", got)
	}
}

func TestStatsRender(t *testing.T) {
	var b bytes.Buffer
	BuildStats(statsFixture()).Render(&b, "t")

	out := b.String()
	for _, want := range []string{
		"session t",
		"test/model",
		"1 turn · 2 model calls · 1 tool call · 1 local",
		"timetable",
		"fixed per call  ~40 tok",
		"~10 tok",
		"~30 tok",
		"in turns",
		"turn 1 ·",
		"read",
		"$0.00100",
		"\ncontext",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("render misses %q:\n%s", want, out)
		}
	}
}

// tracedFixture is statsFixture with a trace id on the records the turn wrote,
// which is what a session with an endpoint configured writes.
func tracedFixture(id string) []Record {
	recs := statsFixture()
	for i := range recs {
		recs[i].Trace = id
	}
	return recs
}

// TestStatsPrintsTheTraceID proves a traced turn names its trace on the header
// line, whole, so a row pastes into a backend's search.
func TestStatsPrintsTheTraceID(t *testing.T) {
	const id = "4bf92f3577b34da6a3ce929d0e0e4736"
	st := BuildStats(tracedFixture(id))
	if len(st.turns) != 1 {
		t.Fatalf("turns = %d, want 1", len(st.turns))
	}
	if st.turns[0].trace != id {
		t.Fatalf("turn trace = %q, want %q", st.turns[0].trace, id)
	}

	var b bytes.Buffer
	st.Render(&b, "t")
	out := b.String()
	if !strings.Contains(out, "turn 1 · ") {
		t.Fatalf("the header line moved:\n%s", out)
	}
	if !strings.Contains(out, "trace "+id) {
		t.Fatalf("render misses the trace id:\n%s", out)
	}
	// All 32 characters, on the header line, not a shortened form.
	header := ""
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "turn 1 · ") {
			header = line
			break
		}
	}
	if header == "" || !strings.Contains(header, id) {
		t.Fatalf("the trace id is not on the turn's header:\n%s", out)
	}
}

// TestStatsOmitsTheTraceColumnWithoutOne proves an untraced turn prints no
// column, exactly as the models row prints nothing for a log that names no
// model: an empty label would be a word the log never said.
func TestStatsOmitsTheTraceColumnWithoutOne(t *testing.T) {
	var b bytes.Buffer
	BuildStats(statsFixture()).Render(&b, "t")
	out := b.String()
	if strings.Contains(out, "trace ") {
		t.Fatalf("an untraced turn printed a trace column:\n%s", out)
	}
	if !strings.Contains(out, "turn 1 · ") {
		t.Fatalf("the header line moved:\n%s", out)
	}
}

// TestStatsTakesTheTraceFromTheTurnsOwnRecords proves the id comes from the
// records the turn wrote, so a second turn's id does not leak onto the first.
func TestStatsTakesTheTraceFromTheTurnsOwnRecords(t *testing.T) {
	recs := statsFixture()
	first := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	for i := range recs {
		recs[i].Trace = first
	}
	// A second turn, with its own id.
	at := func(ms int) string {
		return time.Date(2026, 12, 8, 22, 0, 0, ms*1000*1000, time.UTC).Format(time.RFC3339Nano)
	}
	second := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	recs = append(recs,
		Record{Kind: "msg", TS: at(4000), Trace: second, Msg: &Message{Role: "user", Content: "next"}},
		Record{Kind: "msg", TS: at(5000), Trace: second, Msg: &Message{Role: "assistant", Content: "ok"}},
	)
	st := BuildStats(recs)
	if len(st.turns) != 2 {
		t.Fatalf("turns = %d, want 2", len(st.turns))
	}
	if st.turns[0].trace != first || st.turns[1].trace != second {
		t.Fatalf("traces = %q, %q", st.turns[0].trace, st.turns[1].trace)
	}
}

// failFixture is one session that hit the provider once and its own fold once.
func failFixture(bodies ...string) []Record {
	at := func(ms int) string {
		return time.Date(2026, 12, 8, 22, 0, 0, ms*1000*1000, time.UTC).Format(time.RFC3339Nano)
	}
	recs := []Record{{Kind: "msg", TS: at(0), Msg: &Message{Role: "user", Content: "go"}}}
	for i, body := range bodies {
		source := "provider"
		if strings.HasPrefix(body, "fold") {
			source = "fold"
		}
		recs = append(recs, Record{Kind: "fail", TS: at(500 + i), Note: source, Body: body})
	}
	return recs
}

// TestStatsNamesFailures proves --stats names a failure without jq: the count,
// the source and the text, on one line each.
func TestStatsNamesFailures(t *testing.T) {
	recs := failFixture(
		"openrouter 500: upstream is busy\nafter a retry",
		"fold: the model returned no summary",
	)
	st := BuildStats(recs)
	if len(st.fails) != 2 {
		t.Fatalf("fails = %+v, want the two records", st.fails)
	}

	var b bytes.Buffer
	st.Render(&b, "t")
	out := b.String()
	for _, want := range []string{
		"2 failures",
		"provider",
		"openrouter 500: upstream is busy after a retry",
		"fold",
		"fold: the model returned no summary",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("render misses %q:\n%s", want, out)
		}
	}
	// The failure block is above the timetable, where the totals are.
	if i, j := strings.Index(out, "2 failures"), strings.Index(out, "\ntimetable"); i < 0 || j < 0 || i > j {
		t.Fatalf("the failure block is not above the timetable:\n%s", out)
	}
}

// TestStatsKeepsTheLastThreeFailures bounds the block: a long session names the
// count and the three most recent failures, never the whole history.
func TestStatsKeepsTheLastThreeFailures(t *testing.T) {
	var b bytes.Buffer
	BuildStats(failFixture("boom 0", "boom 1", "boom 2", "boom 3", "boom 4")).Render(&b, "t")
	out := b.String()

	if !strings.Contains(out, "5 failures") {
		t.Fatalf("render misses the count:\n%s", out)
	}
	for _, want := range []string{"boom 2", "boom 3", "boom 4"} {
		if !strings.Contains(out, want) {
			t.Fatalf("render misses the recent %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"boom 0", "boom 1"} {
		if strings.Contains(out, not) {
			t.Fatalf("render kept the old %q:\n%s", not, out)
		}
	}
}

func TestStatsHandlesAnEmptyLog(t *testing.T) {
	st := BuildStats(nil)
	var b bytes.Buffer
	st.Render(&b, "empty")
	if !strings.Contains(b.String(), "0 turns") {
		t.Fatalf("render = %s", b.String())
	}
}

func TestStatsAttachesUsageToAPlainAnswer(t *testing.T) {
	at := func(ms int) string {
		return time.Date(2026, 12, 8, 22, 0, 0, ms*1000*1000, time.UTC).Format(time.RFC3339Nano)
	}
	recs := []Record{
		{Kind: "msg", TS: at(0), Msg: &Message{Role: "user", Content: "hi"}},
		{Kind: "msg", TS: at(500), Msg: &Message{Role: "assistant", Content: "hello"}},
		{Kind: "usage", TS: at(520), Model: "m", Usage: &Usage{PromptTokens: 900, CompletionTokens: 7, Cost: 0.00001}},
	}
	st := BuildStats(recs)
	ev := st.turns[0].events[0]
	if ev.in != 900 || ev.out != 7 {
		t.Fatalf("a plain answer carried no tokens: %+v", ev)
	}
}
