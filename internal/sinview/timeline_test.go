package sinview

// The timeline panel's two halves: the header naming the keys, and the one hint
// that says how to turn traces on when this run has no collector.

import (
	"strings"
	"testing"

	"dm/internal/sin"
)

// TestTimelineNamesTheTraceHint proves an untraced run says how to get trace
// ids, in one line, and names the variable rather than a URL that may rot.
func TestTimelineNamesTheTraceHint(t *testing.T) {
	m := modelFor(t, fakeLog(t, "tl", tracedTurnRecords("4bf92f3577b34da6a3ce929d0e0e4736")...), 100, 40)
	m.traced = false
	m.showTimeline()

	if len(m.panel) < 2 {
		t.Fatalf("the panel has %d rows, want a header and the report", len(m.panel))
	}
	header := m.panel[0]
	if !strings.Contains(header, "timetable") || !strings.Contains(header, "any key closes") {
		t.Fatalf("the panel's first row is %q, want the keys", header)
	}
	hint := m.panel[1]
	if !strings.Contains(hint, "SIN_OTEL_ENDPOINT") {
		t.Fatalf("the hint is %q, want it to name SIN_OTEL_ENDPOINT", hint)
	}
	if strings.Contains(hint, "://") {
		t.Fatalf("the hint prints a URL that may rot: %q", hint)
	}
	if strings.Count(hint, "\n") != 0 {
		t.Fatalf("the hint is more than one line: %q", hint)
	}
}

// TestTimelineSaysNothingWhenTraced proves a run with a collector gets no hint:
// the header line and the report, nothing between them.
func TestTimelineSaysNothingWhenTraced(t *testing.T) {
	m := modelFor(t, fakeLog(t, "tl", tracedTurnRecords("4bf92f3577b34da6a3ce929d0e0e4736")...), 100, 40)
	m.traced = true
	m.showTimeline()

	if len(m.panel) < 2 {
		t.Fatalf("the panel has %d rows", len(m.panel))
	}
	if strings.Contains(strings.Join(m.panel, "\n"), "SIN_OTEL_ENDPOINT") {
		t.Fatalf("a traced run printed the hint:\n%s", strings.Join(m.panel, "\n"))
	}
	// The traced run's report carries the id the untraced hint talks about.
	if !strings.Contains(strings.Join(m.panel, "\n"), "4bf92f3577b34da6a3ce929d0e0e4736") {
		t.Fatalf("the report lost the trace id:\n%s", strings.Join(m.panel, "\n"))
	}
}

// TestTimelineWithNoSessionIsANotice proves /timeline still refuses an empty
// frame rather than opening a panel over nothing.
func TestTimelineWithNoSessionIsANotice(t *testing.T) {
	m := newModel("tl")
	m.showTimeline()
	if m.panel != nil {
		t.Fatal("a panel opened with no session")
	}
	if !m.noticeErr || m.notice == "" {
		t.Fatalf("notice = %q (err %v), want a refusal", m.notice, m.noticeErr)
	}
}

// tracedTurnRecords is one turn whose records carry a trace id, which is what a
// session with an endpoint configured writes.
func tracedTurnRecords(id string) []sin.Record {
	recs := []sin.Record{
		userRecord("read a.txt"),
		assistantRecord("done"),
	}
	for i := range recs {
		recs[i].Trace = id
	}
	return recs
}
