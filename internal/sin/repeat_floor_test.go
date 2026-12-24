package sin

// The repeat floor: a verbatim repeated tool call inside one turn is noticed and
// told on the harness line the model already reads. It is a note, like the clock
// beside it: no record, no usage, no trace attribute, no gate, no abort.
//
// One line per model call carries the clause, and only a batch that repeated a
// call puts it there. A clean batch leaves the line byte-identical to the
// clock-only line.

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// bashAsk is the one call the brief's own example names: a bash command.
func bashAsk(command string) toolAsk {
	return toolAsk{name: "bash", args: `{"command":"` + command + `"}`}
}

// harnessLineNoRepeat is the harness line of one request, refused if it carries
// a repeat clause: the clean-batch case.
func harnessLineNoRepeat(t *testing.T, i int, body string) string {
	t.Helper()
	line := harnessLineOf(t, i, body)
	if strings.Contains(line, "repeated call") {
		t.Fatalf("request %d line carries a repeat clause it should not: %s", i, line)
	}
	return line
}

// TestCallKeyIgnoresArgumentOrderAndWhitespace proves the key: two argument
// strings that differ only in key order or whitespace are one call, two
// different calls are two keys, and an argument string that is not JSON has no
// key at all.
func TestCallKeyIgnoresArgumentOrderAndWhitespace(t *testing.T) {
	same := []string{
		`{"path":"a.txt","limit":1}`,
		`{ "limit": 1, "path": "a.txt" }`,
		"{\n  \"limit\":1,\n  \"path\":\"a.txt\"\n}",
	}
	for _, args := range same[1:] {
		if got, want := callKey("read", args), callKey("read", same[0]); got != want {
			t.Errorf("callKey(%q) = %q, want %q (same call as %q)", args, got, want, same[0])
		}
	}
	if callKey("read", same[0]) == callKey("read", `{"limit":2,"path":"a.txt"}`) {
		t.Error("two calls with different arguments share a key")
	}
	if callKey("read", same[0]) == callKey("write", same[0]) {
		t.Error("two tools with the same arguments share a key")
	}
	// Not JSON has no key, so it cannot be a repeat of anything and cannot panic.
	if got := callKey("bash", "not json"); got != "" {
		t.Errorf("callKey of invalid JSON = %q, want the empty key", got)
	}
	if got := callKey("bash", ""); got != "" {
		t.Errorf("callKey of an empty argument string = %q, want the empty key", got)
	}
}

// TestRepeatNotesTheSameCallTwiceOnTheHarnessLine proves the finding: a turn
// where the model asks for the same bash call twice carries the clause on the
// call after the repeat and not on the first line.
func TestRepeatNotesTheSameCallTwiceOnTheHarnessLine(t *testing.T) {
	srv := newAnswerServer(t,
		streamToolCalls(10, 5, bashAsk("true")),
		streamToolCalls(10, 5, bashAsk("true")),
		streamText("done: nothing left", 10, 5),
	)
	a := clockAgent(t, srv.URL, Options{},
		harnessAt(10, 5),  // the turn begins
		harnessAt(10, 6),  // call 1: round 1
		harnessAt(10, 20), // call 2: round 2, the repeat lands after it
		harnessAt(10, 34), // call 3: round 3, the line that names the repeat
	)

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if srv.count() != 3 {
		t.Fatalf("requests = %d, want 3", srv.count())
	}

	if got, want := harnessLineNoRepeat(t, 0, srv.body(t, 0)),
		"harness: time 10:06 UTC, turn 1m, round 1"; got != want {
		t.Fatalf("request 0 line = %q, want %q", got, want)
	}
	// The repeat happened in the batch after round 2, so round 2 reads no
	// clause: the note is about a batch that already ran.
	if got, want := harnessLineNoRepeat(t, 1, srv.body(t, 1)),
		"harness: time 10:20 UTC, turn 15m, round 2"; got != want {
		t.Fatalf("request 1 line = %q, want %q", got, want)
	}
	if got, want := harnessLineOf(t, 2, srv.body(t, 2)),
		"harness: time 10:34 UTC, turn 29m, round 3, repeated call: bash same verbatim call as round 1 (2nd time this turn)"; got != want {
		t.Fatalf("request 2 line = %q, want %q", got, want)
	}
}

// TestRepeatWithinOneBatchNamesTheTool proves a batch that asks the same call
// twice is a repeat as soon as it runs, so the very next request's line names
// the tool, the round the first call was made in and the count.
func TestRepeatWithinOneBatchNamesTheTool(t *testing.T) {
	srv := newAnswerServer(t,
		streamToolCalls(10, 5, bashAsk("true"), bashAsk("true")),
		streamText("done: nothing left", 10, 5),
	)
	a := clockAgent(t, srv.URL, Options{},
		harnessAt(10, 5), harnessAt(10, 6), harnessAt(10, 20))

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if srv.count() != 2 {
		t.Fatalf("requests = %d, want 2", srv.count())
	}
	if got, want := harnessLineNoRepeat(t, 0, srv.body(t, 0)),
		"harness: time 10:06 UTC, turn 1m, round 1"; got != want {
		t.Fatalf("request 0 line = %q, want %q", got, want)
	}
	if got, want := harnessLineOf(t, 1, srv.body(t, 1)),
		"harness: time 10:20 UTC, turn 15m, round 2, repeated call: bash same verbatim call as round 1 (2nd time this turn)"; got != want {
		t.Fatalf("request 1 line = %q, want %q", got, want)
	}
}

// TestRepeatKeyIgnoresArgumentKeyOrder proves the key on the wire: two calls
// whose arguments differ only in key order count as one call.
func TestRepeatKeyIgnoresArgumentKeyOrder(t *testing.T) {
	srv := newAnswerServer(t,
		streamToolCalls(10, 5, toolAsk{name: "read", args: `{"path":"a.txt","limit":1}`}),
		streamToolCalls(10, 5, toolAsk{name: "read", args: `{ "limit": 1, "path": "a.txt" }`}),
		streamText("done: nothing left", 10, 5),
	)
	a := clockAgent(t, srv.URL, Options{},
		harnessAt(10, 5), harnessAt(10, 6), harnessAt(10, 20), harnessAt(10, 34))

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if srv.count() != 3 {
		t.Fatalf("requests = %d, want 3", srv.count())
	}
	line := harnessLineOf(t, 2, srv.body(t, 2))
	if want := ", repeated call: read same verbatim call as round 1 (2nd time this turn)"; !strings.HasSuffix(line, want) {
		t.Fatalf("request 2 line = %q, want it to end %q", line, want)
	}
}

// TestRepeatDifferentArgumentsAreNotARepeat proves two calls with different
// arguments are two calls, so no line of the turn carries the clause.
func TestRepeatDifferentArgumentsAreNotARepeat(t *testing.T) {
	srv := newAnswerServer(t,
		streamToolCalls(10, 5, toolAsk{name: "read", args: `{"path":"a.txt"}`}),
		streamToolCalls(10, 5, toolAsk{name: "read", args: `{"path":"b.txt"}`}),
		streamText("done: nothing left", 10, 5),
	)
	a := clockAgent(t, srv.URL, Options{},
		harnessAt(10, 5), harnessAt(10, 6), harnessAt(10, 20), harnessAt(10, 34))

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	for i := range srv.count() {
		harnessLineNoRepeat(t, i, srv.body(t, i))
	}
}

// TestRepeatIsPerTurn proves the map is one turn's: the same call made in an
// earlier turn is not a repeat in this one, and the turn that does repeat still
// says so.
func TestRepeatIsPerTurn(t *testing.T) {
	srv := newAnswerServer(t,
		streamToolCalls(10, 5, bashAsk("true")),
		streamToolCalls(10, 5, bashAsk("true")),
		streamText("done: first turn over", 10, 5),
		streamToolCalls(10, 5, bashAsk("true")),
		streamText("done: second turn over", 10, 5),
	)
	a := clockAgent(t, srv.URL, Options{},
		harnessAt(10, 5), harnessAt(10, 6), harnessAt(10, 20), harnessAt(10, 34),
		harnessAt(10, 50), harnessAt(11, 0), harnessAt(11, 5))

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	// The first turn repeated the call, so the clause is on its last request.
	if line := harnessLineOf(t, 2, srv.body(t, 2)); !strings.Contains(line, "repeated call: bash same verbatim call as round 1 (2nd time this turn)") {
		t.Fatalf("turn 1 request 2 line = %q, want the repeat clause", line)
	}
	if err := a.Turn(context.Background(), "again"); err != nil {
		t.Fatal(err)
	}
	if srv.count() != 5 {
		t.Fatalf("requests = %d, want 5", srv.count())
	}
	// The second turn makes the same call, but the memory was that turn's own.
	for _, i := range []int{3, 4} {
		harnessLineNoRepeat(t, i, srv.body(t, i))
	}
}

// TestRepeatNoteIsNotInTheLog proves the note adds nothing to the log: no
// record of any kind holds the phrase, and neither does the file on disk. The
// harness line itself gives none of the arguments away, because a bash command
// can hold a secret.
//
// The assistant message a tool call arrived in already carries its arguments,
// as it did before this note existed, and its result carries what the command
// printed. Neither is this note's doing.
func TestRepeatNoteIsNotInTheLog(t *testing.T) {
	srv := newAnswerServer(t,
		streamToolCalls(10, 5, bashAsk("printf SECRET-9f3a")),
		streamToolCalls(10, 5, bashAsk("printf SECRET-9f3a")),
		streamText("done: nothing left", 10, 5),
	)
	a := clockAgent(t, srv.URL, Options{},
		harnessAt(10, 5), harnessAt(10, 6), harnessAt(10, 20), harnessAt(10, 34))

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	for _, r := range a.log.Transcript() {
		text := recordText(r)
		if strings.Contains(text, "repeated call") || strings.Contains(text, "verbatim call") {
			t.Fatalf("log record carries the repeated note: %+v", r)
		}
	}
	b, err := os.ReadFile(a.log.Path())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "repeated call") || strings.Contains(string(b), "verbatim call") {
		t.Fatalf("the log file carries the repeated note:\n%s", b)
	}
	// The model read the clause, and the clause names no argument.
	line := harnessLineOf(t, 2, srv.body(t, 2))
	if !strings.Contains(line, "repeated call: bash") {
		t.Fatalf("request 2 line = %q, want the repeat clause", line)
	}
	if strings.Contains(line, "SECRET-9f3a") || strings.Contains(line, "printf") {
		t.Fatalf("the harness line echoed the arguments: %q", line)
	}
}

// TestRepeatAbsentLeavesTheLineClockOnly proves a turn with no repeat builds
// exactly the clock-only line, byte for byte.
func TestRepeatAbsentLeavesTheLineClockOnly(t *testing.T) {
	srv := newAnswerServer(t,
		streamToolCalls(10, 5, bashAsk("true")),
		streamText("done: nothing left", 10, 5),
	)
	a := clockAgent(t, srv.URL, Options{}, harnessAt(10, 5), harnessAt(10, 6), harnessAt(10, 20))

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if got, want := harnessLineOf(t, 0, srv.body(t, 0)),
		"harness: time 10:06 UTC, turn 1m, round 1"; got != want {
		t.Fatalf("request 0 line = %q, want %q", got, want)
	}
	if got, want := harnessLineOf(t, 1, srv.body(t, 1)),
		"harness: time 10:20 UTC, turn 15m, round 2"; got != want {
		t.Fatalf("request 1 line = %q, want %q", got, want)
	}
}

// TestRepeatWithInvalidJSONArgumentsDoesNotPanic proves an argument string that
// is not JSON does not panic and simply does not count as a repeat.
func TestRepeatWithInvalidJSONArgumentsDoesNotPanic(t *testing.T) {
	srv := newAnswerServer(t,
		streamToolCalls(10, 5, toolAsk{name: "bash", args: "not json"}),
		streamToolCalls(10, 5, toolAsk{name: "bash", args: "not json"}),
		streamText("done: nothing left", 10, 5),
	)
	a := clockAgent(t, srv.URL, Options{},
		harnessAt(10, 5), harnessAt(10, 6), harnessAt(10, 20), harnessAt(10, 34))

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if srv.count() != 3 {
		t.Fatalf("requests = %d, want 3", srv.count())
	}
	for i := range srv.count() {
		harnessLineNoRepeat(t, i, srv.body(t, i))
	}
}

// TestRepeatSkipsAPollCall proves the exemption on the wire: a dm pane read
// asked twice with the same arguments is not named on the harness line, while
// a repeated pane close still is. One tool, two actions: only the reading one
// is a poll.
func TestRepeatSkipsAPollCall(t *testing.T) {
	srv := newAnswerServer(t,
		streamToolCalls(10, 5, toolAsk{name: "dm", args: `{"action":"pane-read","target":"w1p1","lines":20}`}),
		streamToolCalls(10, 5, toolAsk{name: "dm", args: `{"action":"pane-read","target":"w1p1","lines":20}`}),
		streamText("done: nothing left", 10, 5),
	)
	a := clockAgent(t, srv.URL, Options{DM: &fakeDoor{reply: "ok"}},
		harnessAt(10, 5), harnessAt(10, 6), harnessAt(10, 20), harnessAt(10, 34))

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if srv.count() != 3 {
		t.Fatalf("requests = %d, want 3", srv.count())
	}
	for i := range srv.count() {
		harnessLineNoRepeat(t, i, srv.body(t, i))
	}
}

// TestRepeatStillNamesAWriteAction proves the other half of the dm rule: an
// action that changes something is not a poll, so asking for it twice is
// named.
func TestRepeatStillNamesAWriteAction(t *testing.T) {
	srv := newAnswerServer(t,
		streamToolCalls(10, 5, toolAsk{name: "dm", args: `{"action":"pane-close","target":"w9p9"}`}),
		streamToolCalls(10, 5, toolAsk{name: "dm", args: `{"action":"pane-close","target":"w9p9"}`}),
		streamText("done: nothing left", 10, 5),
	)
	a := clockAgent(t, srv.URL, Options{DM: &fakeDoor{reply: "ok"}},
		harnessAt(10, 5), harnessAt(10, 6), harnessAt(10, 20), harnessAt(10, 34))

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	line := harnessLineOf(t, 2, srv.body(t, 2))
	if !strings.Contains(line, "repeated call: dm") {
		t.Fatalf("request 2 line = %q, want the repeat clause for a write action", line)
	}
}

// TestDMPollActions pins which dm verbs are polls: the ones that ask a
// question. A verb missing from the list, and an argument object that does not
// parse, are both not polls.
func TestDMPollActions(t *testing.T) {
	polls := map[string]bool{
		"pane-read": true, "pane-status": true, "pane-list": true,
		"pane-wait": true, "box-list": true, "box-wait": true,
		"pane-close": false, "pane-write": false, "split": false, "box-post": false,
	}
	for action, want := range polls {
		got := dmPolls(json.RawMessage(`{"action":"` + action + `"}`))
		if got != want {
			t.Errorf("dmPolls(%s) = %v, want %v", action, got, want)
		}
	}
	if dmPolls(json.RawMessage("not json")) {
		t.Error("an unreadable argument object earned the poll exemption")
	}
	if dmPolls(json.RawMessage(`{}`)) {
		t.Error("a call with no action earned the poll exemption")
	}
}

// TestPollFirstArgReadsTheWrapperVerb proves the wrapper-side mark: the plan
// wrapper declares status, next and check as polls, so a repeated plan status
// is exempt and a repeated plan set is not.
func TestPollFirstArgReadsTheWrapperVerb(t *testing.T) {
	poll := pollFirstArg([]string{"status", "next", "check"})
	cases := map[string]bool{
		`{"args":["status"]}`:                true,
		`{"args":["next","--plan","p.kdl"]}`: true,
		`{"args":["check"]}`:                 true,
		`{"args":["set","unit-1","done"]}`:   false,
		`{"args":["land"]}`:                  false,
		`{"args":[]}`:                        false,
		`{"other":"status"}`:                 false,
		"not json":                           false,
	}
	for args, want := range cases {
		if got := poll(json.RawMessage(args)); got != want {
			t.Errorf("poll(%s) = %v, want %v", args, got, want)
		}
	}
}

// TestOrdinal pins the count's spelling, including the teens the n%10 rule
// alone gets wrong.
func TestOrdinal(t *testing.T) {
	for n, want := range map[int]string{
		1: "1st", 2: "2nd", 3: "3rd", 4: "4th", 11: "11th", 12: "12th",
		13: "13th", 21: "21st", 22: "22nd", 23: "23rd", 101: "101st", 111: "111th",
	} {
		if got := ordinal(n); got != want {
			t.Errorf("ordinal(%d) = %q, want %q", n, got, want)
		}
	}
}
