package sinview

// The browser timetable: the page carries the trace column only when the turn
// has one, escapes everything a log can carry, fetches nothing, reloads itself
// and renders the same bytes twice.

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"dm/internal/sin"
)

// htmlFixture is one traced turn that ran a tool and a local command, one
// untraced turn after it, and one failure.
func htmlFixture() []sin.Record {
	at := func(ms int) string {
		return time.Date(2026, 12, 8, 22, 0, 0, ms*1000*1000, time.UTC).Format(time.RFC3339Nano)
	}
	const id = "4bf92f3577b34da6a3ce929d0e0e4736"
	recs := []sin.Record{
		{Kind: "msg", TS: at(0), Trace: id, Msg: &sin.Message{Role: "user", Content: "read a.txt"}},
		{Kind: "msg", TS: at(1000), Trace: id, Msg: &sin.Message{Role: "assistant", ToolCalls: []sin.ToolCall{
			{ID: "c1", Type: "function", Function: sin.FunctionCall{Name: "read", Arguments: `{"path":"a.txt"}`}},
		}}},
		{Kind: "usage", TS: at(1050), Trace: id, Model: "test/model",
			Usage: &sin.Usage{PromptTokens: 100, CompletionTokens: 10, Cost: 0.001},
			Chars: &sin.ReqChars{Sys: 100, Tools: 300, Msgs: 600}},
		{Kind: "msg", TS: at(1450), Trace: id, Msg: &sin.Message{Role: "tool", ToolCallID: "c1", Content: "hello"}},
		{Kind: "msg", TS: at(2500), Trace: id, Msg: &sin.Message{Role: "assistant", Content: "done"}},
		{Kind: "cmd", TS: at(3000), Trace: id, Note: "tree", Body: "a\nb\n", Ms: 250},
		{Kind: "fail", TS: at(3100), Note: "provider", Body: "openrouter 500: upstream is busy"},
		{Kind: "msg", TS: at(4000), Msg: &sin.Message{Role: "user", Content: "second prompt"}},
		{Kind: "msg", TS: at(5000), Msg: &sin.Message{Role: "assistant", Content: "ok"}},
	}
	return recs
}

func renderHTML(t *testing.T, recs []sin.Record) string {
	t.Helper()
	// A record with no readable stamp is dropped by the timetable's fold, so
	// every record here carries one.
	for i := range recs {
		if recs[i].TS == "" {
			recs[i].TS = time.Date(2026, 12, 8, 22, 0, 0, i*int(time.Second), time.UTC).Format(time.RFC3339Nano)
		}
	}
	page, err := timelineHTML(sin.BuildStats(recs).Timeline("sess-1"))
	if err != nil {
		t.Fatalf("timelineHTML: %v", err)
	}
	return string(page)
}

// TestTimelineHTMLShowsATracedTurnsTraceID proves a traced turn names its trace,
// whole, in the page.
func TestTimelineHTMLShowsATracedTurnsTraceID(t *testing.T) {
	const id = "4bf92f3577b34da6a3ce929d0e0e4736"
	out := renderHTML(t, htmlFixture())
	if !strings.Contains(out, id) {
		t.Fatalf("the page misses the trace id:\n%s", out)
	}
	// On the turn's own header, beside the number, the start, the duration and
	// the cost.
	head := turnHead(t, out, 1)
	for _, want := range []string{"turn 1", id, "3.0s", "$0.00100"} {
		if !strings.Contains(head, want) {
			t.Fatalf("turn 1 header misses %q: %s", want, head)
		}
	}
}

// TestTimelineHTMLHasNoTraceColumnWithoutOne proves an untraced turn prints no
// trace column at all, the same rule the TUI panel and the models row follow.
func TestTimelineHTMLHasNoTraceColumnWithoutOne(t *testing.T) {
	out := renderHTML(t, htmlFixture())
	head := turnHead(t, out, 2)
	if strings.Contains(head, "trace") {
		t.Fatalf("an untraced turn printed a trace column: %s", head)
	}
	if !strings.Contains(head, "turn 2") {
		t.Fatalf("the turn 2 header moved: %s", head)
	}
	// The whole session, once, has a trace: the first turn's.
	if n := strings.Count(out, `<span class="tid">`); n != 1 {
		t.Fatalf("the page has %d trace columns, want 1", n)
	}
}

// turnHead is the header line of one turn, as the page drew it.
func turnHead(t *testing.T, out string, n int) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, `class="turn-head"`) && strings.Contains(line, "turn "+string(rune('0'+n))) {
			return line
		}
	}
	t.Fatalf("no header line for turn %d:\n%s", n, out)
	return ""
}

// TestTimelineHTMLEscapesEverythingTheLogCarries proves a prompt, a tool
// argument or a trace id cannot carry markup into the document.
func TestTimelineHTMLEscapesEverythingTheLogCarries(t *testing.T) {
	recs := []sin.Record{
		userRecord(`<script>alert(1)</script>`),
		assistantRecord("ok", call("c1", `evil<img src=x onerror=alert(2)>`, `{"x":"<b>bold</b>"}`)),
		toolResult("c1", "evil", `<i>result</i>`),
	}
	recs[0].Trace = `"><script>alert(3)</script>`
	out := renderHTML(t, recs)

	for _, bad := range []string{
		"<script>alert",
		"<img src=x",
		"<i>result</i>",
		"<b>bold</b>",
	} {
		if strings.Contains(out, bad) {
			t.Fatalf("raw markup %q reached the page:\n%s", bad, out)
		}
	}
	// The words are still there, escaped.
	for _, want := range []string{"&lt;script&gt;alert(1)&lt;/script&gt;", "evil&lt;img src=x onerror=alert(2)&gt;"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the page lost the escaped text %q:\n%s", want, out)
		}
	}
}

// TestTimelineHTMLFetchesNothing proves the page is self contained: no
// stylesheet link, no script, no font and no image from anywhere.
func TestTimelineHTMLFetchesNothing(t *testing.T) {
	out := renderHTML(t, htmlFixture())
	for _, bad := range []string{"http://", "https://", "<link", "rel=\"stylesheet\"", "@import", "url(", "@font-face"} {
		if strings.Contains(out, bad) {
			t.Fatalf("the page references %q:\n%s", bad, out)
		}
	}
	// No script element, and none of its event handlers.
	if strings.Contains(out, "<script") || strings.Contains(out, "javascript:") {
		t.Fatalf("the page carries script:\n%s", out)
	}
	for _, attr := range []string{" onload=", " onclick=", " onerror="} {
		if strings.Contains(out, attr) {
			t.Fatalf("the page carries %q:\n%s", strings.TrimSpace(attr), out)
		}
	}
}

// TestTimelineHTMLReloadsItself proves the meta refresh is in the head, which
// is the whole live mode: the TUI rewrites the file, the browser re-reads it.
func TestTimelineHTMLReloadsItself(t *testing.T) {
	out := renderHTML(t, htmlFixture())
	const tag = `<meta http-equiv="refresh" content="1">`
	head, _, ok := strings.Cut(out, "</head>")
	if !ok {
		t.Fatalf("the page has no head:\n%s", out)
	}
	if !strings.Contains(head, tag) {
		t.Fatalf("the head misses %s:\n%s", tag, head)
	}
}

// TestTimelineHTMLIsDeterministic proves two renders of the same transcript are
// byte identical: a refresh must not change anything except what the log says
// changed, so no id, no stamp and no clock call.
func TestTimelineHTMLIsDeterministic(t *testing.T) {
	recs := htmlFixture()
	a := renderHTML(t, recs)
	time.Sleep(2 * time.Millisecond)
	b := renderHTML(t, recs)
	if a != b {
		t.Fatalf("two renders of one transcript differ:\n--- first ---\n%s\n--- second ---\n%s", a, b)
	}
	if bytes.ContainsRune([]byte(a), 0x2014) {
		t.Fatal("the page carries an em dash")
	}
}

// TestTimelineHTMLCarriesThePanelsFacts proves the page names every fact the TUI
// panel does: the header totals and the models, the surface block, the failure,
// the waterfall rows with their offsets, durations and details, the tool table
// and the context fills.
func TestTimelineHTMLCarriesThePanelsFacts(t *testing.T) {
	out := renderHTML(t, htmlFixture())
	for _, want := range []string{
		"session", "sess-1", "test/model",
		"2 turns", "3 model calls", "1 tool call", "1 local",
		"wall ", "in turns", "model ", "tools ",
		"100 in / 10 out", "$0.00100",
		"fixed per call", "~40 tok", "~10 tok", "~30 tok", "~60 tok per call",
		"1 failure", "provider", "openrouter 500: upstream is busy",
		"waterfall", "1.0s", "400ms", "250ms",
		"100 in (40 fixed) → 10 out",
		"5 B out", `{&#34;path&#34;:&#34;a.txt&#34;}`, "4 B out",
		"! tree",
		"tools", "1 call",
		"context", "turn 1",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("the page misses %q:\n%s", want, out)
		}
	}
	// The waterfall is a bar per event, so one row per event.
	if n := strings.Count(out, `<span class="bar"`); n != 5 {
		t.Fatalf("the page has %d bars, want one per event of both turns", n)
	}
	// The longest event in the session sets the scale, so it fills the track.
	if !strings.Contains(out, `style="width:100.0%"`) {
		t.Fatalf("the longest event has no full bar:\n%s", out)
	}
}

// TestTimelineHTMLHandlesAnEmptyLog proves a session with nothing in it still
// renders a page, with no turn, tool, fill or surface block.
func TestTimelineHTMLHandlesAnEmptyLog(t *testing.T) {
	out := renderHTML(t, nil)
	if !strings.Contains(out, "0 turns") {
		t.Fatalf("the page misses the empty totals:\n%s", out)
	}
	for _, bad := range []string{"<h2>surface", "<h2>timetable", "<h2>tools", "<h2>context"} {
		if strings.Contains(out, bad) {
			t.Fatalf("an empty log printed %q:\n%s", bad, out)
		}
	}
}

// TestTimelineHTMLReadsTheLocalClock proves a turn's time is the same instant
// the panel prints: the timeline carries time.Time, so the page decides the
// format, and it is the operator's local one.
func TestTimelineHTMLReadsTheLocalClock(t *testing.T) {
	recs := []sin.Record{
		{Kind: "msg", TS: "2025-01-02T03:04:05Z", Msg: &sin.Message{Role: "user", Content: "hi"}},
		{Kind: "msg", TS: "2025-01-02T03:04:09Z", Msg: &sin.Message{Role: "assistant", Content: "hello"}},
	}
	out := renderHTML(t, recs)
	stamp := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC).Local().Format("2006-01-02 15:04:05")
	if !strings.Contains(out, stamp) {
		t.Fatalf("the page misses the turn's local start %q:\n%s", stamp, out)
	}
}
