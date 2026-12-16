package sinview

// The browser timetable: the page carries the trace column only when the turn
// has one, escapes everything a log can carry, fetches nothing, reloads itself
// and renders the same bytes twice.

import (
	"bytes"
	"html"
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

// TestTimelineHTMLClipsALongDetailToALine proves the waterfall stays a
// waterfall: a tool call whose argument runs to twelve kilobytes shows one short
// row, and the whole argument is still on the page, one click away and on the
// row's title for a hover. No script, so the expander is a <details>.
func TestTimelineHTMLClipsALongDetailToALine(t *testing.T) {
	arg := `{"path":"a.txt","pad":"` + strings.Repeat("x", 12*1024) + `"}`
	recs := []sin.Record{
		{Kind: "msg", TS: "2026-12-08T22:00:00Z", Msg: &sin.Message{Role: "user", Content: "read the big one"}},
		{Kind: "msg", TS: "2026-12-08T22:00:01Z", Msg: &sin.Message{Role: "assistant", ToolCalls: []sin.ToolCall{
			{ID: "c1", Type: "function", Function: sin.FunctionCall{Name: "read", Arguments: arg}},
		}}},
		{Kind: "msg", TS: "2026-12-08T22:00:02Z", Msg: &sin.Message{Role: "tool", ToolCallID: "c1", Content: "ok"}},
	}
	out := renderHTML(t, recs)

	cell := detailCellWith(t, out, "2 B out")

	// The visible head is one short line: the size and the start of the argument.
	summary := headOf(t, cell)
	if n := len([]rune(summary)); n > timelineDetailHead+2 {
		t.Fatalf("the visible head is %d characters, want about %d", n, timelineDetailHead)
	}
	if !strings.HasPrefix(summary, "2 B out") {
		t.Fatalf("the head lost the size it always shows: %q", summary)
	}
	if !strings.Contains(summary, `{"path":"a.txt"`) {
		t.Fatalf("the head lost the start of the argument: %q", summary)
	}

	// The whole argument is in the details body, byte for byte.
	body := preOf(t, cell)
	if !strings.Contains(body, strings.Repeat("x", 12*1024)) {
		t.Fatal("the details body lost the full argument")
	}
	if !strings.Contains(body, `{"path":"a.txt"`) {
		t.Fatal("the details body is not the whole argument")
	}
	if len(body) < 12*1024 {
		t.Fatalf("the details body is %d bytes, want the whole %d-byte argument", len(body), 12*1024)
	}

	// The hover shows the whole thing too, so a reader who never clicks still
	// has it.
	// The summary's title carries the whole value for a hover, so a reader who
	// never clicks still has it. html/template escapes the JSON quotes.
	full := html.EscapeString("2 B out   " + arg)
	if !strings.Contains(cell, `title="`+full+`"`) {
		t.Fatalf("the head carries no title with the full text:\n%s", cell)
	}
	// Still script free and self contained.
	if strings.Contains(out, "<script") || strings.Contains(out, "http://") || strings.Contains(out, "https://") {
		t.Fatal("the page gained a script or an external asset")
	}
}

// detailCell is the first waterfall row's detail cell, as the page drew it.
func detailCell(t *testing.T, out string) string {
	t.Helper()
	return detailCellWith(t, out, "")
}

// detailCellWith is the first detail cell whose body holds want, or the first
// cell when want is empty. A transcript puts a model row first, so a test about a
// tool's row has to name it.
func detailCellWith(t *testing.T, out, want string) string {
	t.Helper()
	for {
		_, rest, ok := strings.Cut(out, `<td class="detail">`)
		if !ok {
			t.Fatalf("the page has no detail cell holding %q", want)
		}
		cell, _, ok := strings.Cut(rest, "</td>")
		if !ok {
			t.Fatalf("the detail cell is not closed:\n%s", out)
		}
		if want == "" || strings.Contains(html.UnescapeString(cell), want) {
			return cell
		}
		out = rest
	}
}

// headOf is the visible one-line head inside a detail cell.
func headOf(t *testing.T, cell string) string {
	t.Helper()
	_, rest, ok := strings.Cut(cell, "<summary")
	if !ok {
		t.Fatalf("the cell has no summary, so nothing is clipped:\n%s", cell)
	}
	_, rest, ok = strings.Cut(rest, ">")
	if !ok {
		t.Fatalf("the summary tag is not closed:\n%s", cell)
	}
	text, _, _ := strings.Cut(rest, "</summary>")
	return html.UnescapeString(text)
}

// preOf is the details body inside a detail cell.
func preOf(t *testing.T, cell string) string {
	t.Helper()
	_, rest, ok := strings.Cut(cell, "<pre")
	if !ok {
		t.Fatalf("the cell has no pre, so the full text is unreachable:\n%s", cell)
	}
	_, rest, ok = strings.Cut(rest, ">")
	if !ok {
		t.Fatalf("the pre tag is not closed:\n%s", cell)
	}
	text, _, _ := strings.Cut(rest, "</pre>")
	return html.UnescapeString(text)
}

// TestTimelineHTMLKeepsAShortDetailWhole proves the clip is not a change of
// content: a detail that fits stays exactly what it was, with no expander to
// open nothing.
func TestTimelineHTMLKeepsAShortDetailWhole(t *testing.T) {
	out := renderHTML(t, htmlFixture())
	cell := detailCell(t, out)
	if strings.Contains(cell, "<details") {
		t.Fatalf("a short detail grew an expander:\n%s", cell)
	}
	if !strings.Contains(cell, "100 in (40 fixed) → 10 out") {
		t.Fatalf("the short detail lost its text:\n%s", cell)
	}
	if !strings.Contains(cell, `title="`) {
		t.Fatal("the short detail carries no title")
	}
}

// TestTimelineHTMLIsDeterministicAfterTheClip proves the clip kept the page
// deterministic: same transcript, byte-identical output, and no timestamp or id
// of rendering anywhere in the markup the clip added.
func TestTimelineHTMLIsDeterministicAfterTheClip(t *testing.T) {
	a := renderHTML(t, htmlFixture())
	b := renderHTML(t, htmlFixture())
	if a != b {
		t.Fatal("two renders of one transcript differ")
	}
	if strings.Contains(a, "<script") || bytes.ContainsRune([]byte(a), 0x2014) {
		t.Fatal("the page carries a script or an em dash")
	}
}

// TestTimelineHTMLClipsALongPromptAndFailure proves the same treatment reaches
// the other two places a value can run long: the prompt line and a failure note.
func TestTimelineHTMLClipsALongPromptAndFailure(t *testing.T) {
	long := strings.Repeat("a very long prompt that runs on ", 60)
	recs := []sin.Record{
		{Kind: "msg", TS: "2026-12-08T22:00:00Z", Msg: &sin.Message{Role: "user", Content: long}},
		{Kind: "msg", TS: "2026-12-08T22:00:01Z", Msg: &sin.Message{Role: "assistant", Content: "ok"}},
		{Kind: "fail", TS: "2026-12-08T22:00:02Z", Note: "provider", Body: long},
	}
	out := renderHTML(t, recs)

	_, prompt, ok := strings.Cut(out, `<p class="prompt">`)
	if !ok {
		t.Fatalf("the page has no prompt line:\n%s", out)
	}
	prompt, _, _ = strings.Cut(prompt, "</p>")
	if !strings.Contains(prompt, "<details") {
		t.Fatalf("a long prompt is not clipped:\n%s", prompt)
	}
	if !strings.Contains(prompt, strings.Repeat("a very long prompt that runs on ", 60)) {
		t.Fatal("the prompt lost its full text")
	}

	_, fail, ok := strings.Cut(out, `<td class="clip">`)
	if !ok {
		t.Fatalf("the failure row is not clipped:\n%s", out)
	}
	fail, _, _ = strings.Cut(fail, "</td>")
	if !strings.Contains(fail, "<details") {
		t.Fatalf("a long failure is not clipped:\n%s", fail)
	}
	if !strings.Contains(fail, long) {
		t.Fatal("the failure lost its full text")
	}
}
