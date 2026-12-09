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
