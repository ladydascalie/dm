package sin

// The harness line: what the model reads about the wall clock, the turn's
// elapsed time, the timebox when one is set and the round. One line per model
// call, built fresh, on the wire and never in the log.
//
// The clock is injected, never slept on: a scripted clock hands the turn its
// start and each call's now, so a twenty-nine minute turn is one test call.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// scriptClock is a clock a test scripts: each read takes the next instant, and
// the last one repeats, so a turn reads a start and each model call reads one
// later time without a sleep anywhere.
type scriptClock struct {
	mu    sync.Mutex
	at    []time.Time
	calls int
}

func (c *scriptClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := c.calls
	c.calls++
	if i >= len(c.at) {
		i = len(c.at) - 1
	}
	return c.at[i]
}

// harnessAt is a UTC instant on one fixed day, minutes after midnight, so a
// test reads 10:34 back off the wire and never a zone the machine happens to
// prefer.
func harnessAt(hour, minute int) time.Time {
	return time.Date(2026, 12, 8, hour, minute, 0, 0, time.UTC)
}

// wireMessages decodes one recorded request body's messages. A content part
// list is folded to its text, so a test reads the line either way.
func wireMessages(t *testing.T, body string) []Message {
	t.Helper()
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatalf("request is not json: %v", err)
	}
	out := make([]Message, 0, len(req.Messages))
	for _, m := range req.Messages {
		msg := Message{Role: m.Role}
		if err := json.Unmarshal(m.Content, &msg.Content); err != nil {
			t.Fatalf("message content of role %s is not a string: %s", m.Role, m.Content)
		}
		out = append(out, msg)
	}
	return out
}

// harnessLineOf is the harness line a request carried: it must be the last
// message and there must be exactly one.
func harnessLineOf(t *testing.T, i int, body string) string {
	t.Helper()
	msgs := wireMessages(t, body)
	lines := 0
	line := ""
	for _, m := range msgs {
		if strings.HasPrefix(m.Content, "harness:") {
			lines++
			line = m.Content
		}
	}
	if lines != 1 {
		t.Fatalf("request %d carried %d harness lines, want 1", i, lines)
	}
	last := msgs[len(msgs)-1]
	if last.Role != "user" || last.Content != line {
		t.Fatalf("request %d: the harness line is not the last message, which is %+v", i, last)
	}
	return line
}

// clockAgent wires an agent with a scripted clock, so a turn reads its start
// and every model call's now without a second of wall time.
func clockAgent(t *testing.T, url string, o Options, at ...time.Time) *Agent {
	t.Helper()
	a := gateAgent(t, url, Config{}, o)
	clk := &scriptClock{at: at}
	a.now = clk.now
	return a
}

// TestHarnessLineWithNoTimebox proves every call of a multi-round turn with no
// timebox carries the line, that it names no timebox, and that the round it
// names is the call's own.
func TestHarnessLineWithNoTimebox(t *testing.T) {
	srv := newAnswerServer(t,
		// Distinct arguments per round: this test is about the clock, so its
		// turn must not repeat a call and pick up the repeat clause.
		streamToolCalls(10, 5, toolAsk{name: "bogus", args: `{"n":1}`}),
		streamToolCalls(10, 5, toolAsk{name: "bogus", args: `{"n":2}`}),
		streamText("done: nothing left", 10, 5),
	)
	a := clockAgent(t, srv.URL, Options{},
		harnessAt(10, 5),  // the turn begins
		harnessAt(10, 6),  // call 1
		harnessAt(10, 20), // call 2
		harnessAt(10, 34), // call 3
	)

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if srv.count() != 3 {
		t.Fatalf("requests = %d, want 3", srv.count())
	}

	// One line per call, in the shape the brief names, and no timebox word.
	for i := range srv.count() {
		line := harnessLineOf(t, i, srv.body(t, i))
		if strings.Contains(line, "timebox") {
			t.Fatalf("request %d named a timebox with none set: %s", i, line)
		}
		if want := fmt.Sprintf("round %d", i+1); !strings.HasSuffix(line, ", "+want) {
			t.Fatalf("request %d line = %q, want it to end %q", i, line, want)
		}
	}

	// The times are the call's own, the elapsed minutes grow, and the line is
	// the exact shape the brief writes.
	want := []string{
		"harness: time 10:06 UTC, turn 1m, round 1",
		"harness: time 10:20 UTC, turn 15m, round 2",
		"harness: time 10:34 UTC, turn 29m, round 3",
	}
	for i, w := range want {
		if got := harnessLineOf(t, i, srv.body(t, i)); got != w {
			t.Fatalf("request %d line = %q, want %q", i, got, w)
		}
	}

	// The elapsed time never goes backwards across the turn.
	prev := -1
	for i := range srv.count() {
		line := harnessLineOf(t, i, srv.body(t, i))
		turn := elapsedMinutes(t, line)
		if turn < prev {
			t.Fatalf("request %d: turn elapsed went back from %dm to %dm", i, prev, turn)
		}
		prev = turn
	}
}

// elapsedMinutes reads the turn field off a harness line.
func elapsedMinutes(t *testing.T, line string) int {
	t.Helper()
	for _, part := range strings.Split(line, ", ") {
		rest, ok := strings.CutPrefix(part, "turn ")
		if !ok {
			continue
		}
		var m int
		if _, err := fmt.Sscanf(rest, "%dm", &m); err != nil {
			t.Fatalf("line %q has no readable elapsed minutes: %v", line, err)
		}
		return m
	}
	t.Fatalf("line %q names no elapsed minutes", line)
	return 0
}

// TestHarnessLineWithTimebox proves a set timebox is named with the minutes
// left before the deadline and the minutes past it after.
func TestHarnessLineWithTimebox(t *testing.T) {
	srv := newAnswerServer(t,
		streamCall("bogus", 10, 5),
		streamText("done: nothing left", 10, 5),
	)
	a := clockAgent(t, srv.URL, Options{Timebox: 20 * time.Minute},
		harnessAt(10, 5),  // the turn begins
		harnessAt(10, 13), // call 1: 8m in, 12m left
		harnessAt(10, 34), // call 2: 29m in, 9m past the timebox
	)

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if srv.count() != 2 {
		t.Fatalf("requests = %d, want 2", srv.count())
	}
	if got, want := harnessLineOf(t, 0, srv.body(t, 0)),
		"harness: time 10:13 UTC, turn 8m, timebox 20m, 12m left, round 1"; got != want {
		t.Fatalf("request 0 line = %q, want %q", got, want)
	}
	if got, want := harnessLineOf(t, 1, srv.body(t, 1)),
		"harness: time 10:34 UTC, turn 29m, timebox 20m, 9m past the timebox, round 2. Stop reading and report: what is done, what is left, and the next step."; got != want {
		t.Fatalf("request 1 line = %q, want %q", got, want)
	}

	// The call inside the box carries no stop instruction: the line only asks the
	// model to stop when the turn is over the box.
	if line := harnessLineOf(t, 0, srv.body(t, 0)); strings.Contains(line, "Stop reading") {
		t.Fatalf("a turn inside its timebox was told to stop: %s", line)
	}
}

// TestHarnessLineIsNotInTheLog proves the line never reaches the log: no record
// of any kind holds it, and neither does the file on disk.
func TestHarnessLineIsNotInTheLog(t *testing.T) {
	srv := newAnswerServer(t,
		streamCall("bogus", 10, 5),
		streamText("done: nothing left", 10, 5),
	)
	a := clockAgent(t, srv.URL, Options{Timebox: 20 * time.Minute},
		harnessAt(10, 5), harnessAt(10, 13), harnessAt(10, 34))

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	for _, r := range a.log.Transcript() {
		if strings.Contains(recordText(r), "harness:") {
			t.Fatalf("log record carries the harness line: %+v", r)
		}
	}
	b, err := os.ReadFile(a.log.Path())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "harness:") {
		t.Fatalf("the log file carries the harness line:\n%s", b)
	}
	// The model still read it: the wire is where it belongs.
	if !strings.Contains(srv.body(t, 0), "harness:") {
		t.Fatalf("the first request carried no harness line: %s", srv.body(t, 0))
	}
}

// recordText is every string a record holds, so a test says "no record carries
// this" without listing the fields.
func recordText(r Record) string {
	var b strings.Builder
	b.WriteString(r.Kind)
	b.WriteString(r.Note)
	b.WriteString(r.Body)
	b.WriteString(r.Prompt)
	b.WriteString(r.Input)
	if r.Msg != nil {
		b.WriteString(r.Msg.Role)
		b.WriteString(r.Msg.Content)
		for _, c := range r.Msg.ToolCalls {
			b.WriteString(c.Function.Name)
			b.WriteString(c.Function.Arguments)
		}
	}
	return b.String()
}

// TestTimeboxSetterAndGetter proves the setter reads back, zero turns the
// timebox off, and a negative value is refused rather than clamped.
func TestTimeboxSetterAndGetter(t *testing.T) {
	a := &Agent{}
	if got := a.Timebox(); got != 0 {
		t.Fatalf("a zero agent reports timebox %v, want 0", got)
	}
	if err := a.SetTimebox(20 * time.Minute); err != nil {
		t.Fatalf("SetTimebox(20m) = %v, want nil", err)
	}
	if got := a.Timebox(); got != 20*time.Minute {
		t.Fatalf("Timebox = %v, want 20m", got)
	}
	if err := a.SetTimebox(0); err != nil {
		t.Fatalf("SetTimebox(0) = %v, want nil", err)
	}
	if got := a.Timebox(); got != 0 {
		t.Fatalf("Timebox after zero = %v, want 0", got)
	}

	was := a.Timebox()
	err := a.SetTimebox(-time.Minute)
	if err == nil {
		t.Fatal("SetTimebox(-1m) = nil, want a refusal")
	}
	if got := a.Timebox(); got != was {
		t.Fatalf("a refused timebox moved the field to %v, want %v", got, was)
	}
	// A zero agent's getter and a nil receiver's getter both answer rather than
	// panic: the key path may ask before any session exists.
	var nilAgent *Agent
	if got := nilAgent.Timebox(); got != 0 {
		t.Fatalf("a nil agent reports timebox %v, want 0", got)
	}
	// The setter refuses a nil receiver rather than panicking on its lock, and
	// the refusal says why.
	if err := nilAgent.SetTimebox(20 * time.Minute); err == nil {
		t.Fatal("a nil agent's setter returned nil, want a refusal")
	}
}

// TestSetTimeboxRefusesUnderASecond proves the shortest box is one second: a
// sub-second value would be spelled 0s by the harness line, so the setter
// refuses it and leaves the field alone. One second itself is accepted.
func TestSetTimeboxRefusesUnderASecond(t *testing.T) {
	a := &Agent{}
	if err := a.SetTimebox(time.Second); err != nil {
		t.Fatalf("SetTimebox(1s) = %v, want it accepted", err)
	}
	if got := a.Timebox(); got != time.Second {
		t.Fatalf("Timebox = %v, want 1s", got)
	}
	for _, d := range []time.Duration{999 * time.Millisecond, 500 * time.Millisecond, time.Millisecond} {
		t.Run(d.String(), func(t *testing.T) {
			b := &Agent{timebox: 20 * time.Minute}
			err := b.SetTimebox(d)
			if err == nil {
				t.Fatalf("SetTimebox(%v) = nil, want a refusal", d)
			}
			if !strings.Contains(err.Error(), "1s") {
				t.Errorf("the refusal does not name the shortest box: %v", err)
			}
			if got := b.Timebox(); got != 20*time.Minute {
				t.Fatalf("a refused box moved the field to %v, want 20m", got)
			}
		})
	}
}

// TestTimeboxLabel pins the spelling: whole minutes as typed, hours and minutes
// as typed, and a remainder under a minute in seconds, so a sub-minute box or a
// sub-minute distance never reads as "0m".
func TestTimeboxLabel(t *testing.T) {
	tests := []struct {
		d    time.Duration
		want string
	}{
		{0, ""},
		{-time.Minute, ""},
		{time.Second, "1s"},
		{30 * time.Second, "30s"},
		{59 * time.Second, "59s"},
		{time.Minute, "1m"},
		{20 * time.Minute, "20m"},
		{90 * time.Second, "1m30s"},
		{time.Hour, "1h"},
		{90 * time.Minute, "1h30m"},
		{90*time.Minute + 15*time.Second, "1h30m15s"},
		{time.Hour + 30*time.Second, "1h30s"},
		// A duration under a second is not a timebox any door arms, and the
		// label still refuses to call it zero.
		{500 * time.Millisecond, "under 1s"},
		{1 * time.Millisecond, "under 1s"},
	}
	for _, tc := range tests {
		if got := TimeboxLabel(tc.d); got != tc.want {
			t.Errorf("TimeboxLabel(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
}

// harnessLineAt is one built harness line for a stated turn start and now, so
// a test reads the sub-minute and boundary shapes without a whole turn.
func harnessLineAt(box time.Duration, started, now time.Time, round int) string {
	a := &Agent{timebox: box}
	a.now = func() time.Time { return now }
	return a.harnessLine(&turnSpan{started: started}, round)
}

// TestHarnessLineShapesNearTheDeadline proves the finding's repro: a 30s box
// reads as 30s and not 0m, and the minute either side of the deadline names a
// real distance instead of "0m".
func TestHarnessLineShapesNearTheDeadline(t *testing.T) {
	at := harnessAt(13, 0)
	tests := []struct {
		name  string
		box   time.Duration
		now   time.Time
		round int
		want  string
	}{
		{
			"a sub-minute box reads in seconds",
			30 * time.Second, at.Add(0), 1,
			"harness: time 13:00 UTC, turn 0m, timebox 30s, 30s left, round 1",
		},
		{
			"a sub-minute box past its deadline reads in seconds",
			30 * time.Second, at.Add(40 * time.Second), 1,
			"harness: time 13:00 UTC, turn 0m, timebox 30s, 10s past the timebox, round 1. Stop reading and report: what is done, what is left, and the next step.",
		},
		{
			"a second before the deadline names a second",
			20 * time.Minute, at.Add(19*time.Minute + 59*time.Second), 4,
			"harness: time 13:19 UTC, turn 19m, timebox 20m, 1s left, round 4",
		},
		{
			"exactly on the deadline names the box alone",
			20 * time.Minute, at.Add(20 * time.Minute), 4,
			"harness: time 13:20 UTC, turn 20m, timebox 20m, round 4",
		},
		{
			"a second past the deadline names a second",
			20 * time.Minute, at.Add(20*time.Minute + time.Second), 4,
			"harness: time 13:20 UTC, turn 20m, timebox 20m, 1s past the timebox, round 4. Stop reading and report: what is done, what is left, and the next step.",
		},
		{
			"whole minutes still read as minutes",
			20 * time.Minute, at.Add(8 * time.Minute), 1,
			"harness: time 13:08 UTC, turn 8m, timebox 20m, 12m left, round 1",
		},
		{
			"a distance under a second before the deadline is not 0s",
			20 * time.Minute, at.Add(20*time.Minute - 999*time.Millisecond), 4,
			"harness: time 13:19 UTC, turn 19m, timebox 20m, under 1s left, round 4",
		},
		{
			"a distance under a second past the deadline is not 0s",
			20 * time.Minute, at.Add(20*time.Minute + 999*time.Millisecond), 4,
			"harness: time 13:20 UTC, turn 20m, timebox 20m, under 1s past the timebox, round 4. Stop reading and report: what is done, what is left, and the next step.",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := harnessLineAt(tc.box, at, tc.now, tc.round); got != tc.want {
				t.Fatalf("line = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestHarnessLineOnAZeroSpan proves a turnSpan whose start was never stamped
// reads the elapsed time as zero rather than the years since the zero time.
func TestHarnessLineOnAZeroSpan(t *testing.T) {
	a := &Agent{}
	a.now = func() time.Time { return harnessAt(13, 52) }
	got := a.harnessLine(&turnSpan{}, 1)
	if want := "harness: time 13:52 UTC, turn 0m, round 1"; got != want {
		t.Fatalf("line on a zero span = %q, want %q", got, want)
	}
	if strings.Contains(got, "153722867") {
		t.Fatalf("a zero span printed the years since the zero time: %s", got)
	}
}
