package sin

// The tool gate: every call asks until the operator allows that exact call, on
// the one path every door shares. The tests inject a fake git and a scripted
// Asker, so no repository, no operator config and no model is needed.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// gateFixture is a live gate over a fresh store, a session log and one file the
// read tool can open. turnOn writes the toggle through the store, so the gate
// reads the state a session would have read.
type gateFixture struct {
	t     *testing.T
	dir   string
	ws    string
	git   Git
	log   *Session
	g     *callGate
	store *AllowStore
	r     *registry
}

func newGateFixture(t *testing.T, turnOn bool, asker Asker) *gateFixture {
	t.Helper()
	f := &gateFixture{t: t, dir: t.TempDir(), ws: t.TempDir(), git: allowGit("git@github.com:b/dm.git", nil)}
	log, err := OpenSession(t.TempDir(), "gate")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	f.log = log

	store, err := LoadAllowStore(f.dir, f.ws, f.git)
	if err != nil {
		t.Fatalf("LoadAllowStore: %v", err)
	}
	if turnOn {
		if err := store.SetGate(true); err != nil {
			t.Fatalf("SetGate: %v", err)
		}
	}
	f.store = store
	f.g = newCallGate(asker, NopHooks{}, log, store, nil)
	f.r = newRegistry(toolsConfig{
		root:    f.ws,
		sh:      LocalRunner{Root: f.ws},
		session: "s1",
		log:     log,
		gate:    f.g,
	})
	if err := os.WriteFile(filepath.Join(f.ws, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return f
}

// readArgs is the call the tests gate: one read of the fixture's file.
var readArgs = json.RawMessage(`{"path":"a.txt"}`)

// call is the model's door: callTool with the call's own id in the context, and
// the "error: " shape run gives the model.
func (f *gateFixture) call(id string) (string, error) {
	f.t.Helper()
	return f.r.callTool(withCallID(context.Background(), id), "read", readArgs)
}

// reloaded is the store as the file now states it, so a test proves what was
// written and not what the gate holds in memory.
func (f *gateFixture) reloaded() *AllowStore {
	f.t.Helper()
	s, err := LoadAllowStore(f.dir, f.ws, f.git)
	if err != nil {
		f.t.Fatalf("reload: %v", err)
	}
	return s
}

// TestGateOffRunsTheTool: a session whose gate is off runs every call and asks
// nothing, which is the default every existing test depends on.
func TestGateOffRunsTheTool(t *testing.T) {
	ask := &stubAsker{}
	f := newGateFixture(t, false, ask)

	out, err := f.call("call1")
	if err != nil {
		t.Fatalf("call = %v", err)
	}
	if !strings.Contains(out, "hello") {
		t.Fatalf("the tool did not run: %q", out)
	}
	if ask.calls != 0 {
		t.Fatalf("asks = %d, want none while the gate is off", ask.calls)
	}
}

// TestGateAllowsAStoredCallWithNoAsk: an entry the store holds runs the call
// with no question. The store's hash still matches, so the entry is trusted.
func TestGateAllowsAStoredCallWithNoAsk(t *testing.T) {
	ask := &stubAsker{}
	f := newGateFixture(t, true, ask)
	if err := f.store.Append("read", readArgs); err != nil {
		t.Fatal(err)
	}

	out, err := f.call("call1")
	if err != nil {
		t.Fatalf("call = %v", err)
	}
	if !strings.Contains(out, "hello") {
		t.Fatalf("the tool did not run: %q", out)
	}
	if ask.calls != 0 {
		t.Fatalf("asks = %d, want none for a stored call", ask.calls)
	}
	if f.g.count() != 1 {
		t.Fatalf("AllowCount = %d, want 1", f.g.count())
	}
}

// TestGateAsksWithTheNameAndTheExactCall: a call the store does not hold asks
// one question: header Gate, the tool name, the exact call text and the two
// option labels. The ask carries the tool call's own id and the gate timeout.
func TestGateAsksWithTheNameAndTheExactCall(t *testing.T) {
	ask := &stubAsker{answers: []string{"picked: Allow once"}}
	f := newGateFixture(t, true, ask)

	if _, err := f.call("call7"); err != nil {
		t.Fatalf("call = %v", err)
	}
	if ask.calls != 1 {
		t.Fatalf("asks = %d, want one", ask.calls)
	}
	req := ask.requests[0]
	if req.Timeout != gateTimeout {
		t.Fatalf("timeout = %v, want %v", req.Timeout, gateTimeout)
	}
	if req.CallID != "call7" {
		t.Fatalf("call id = %q, want the tool call's", req.CallID)
	}
	q := req.Questions[0]
	if q.Header != "Gate" {
		t.Fatalf("header = %q, want Gate", q.Header)
	}
	if want := `Allow read? {"path":"a.txt"}`; q.Question != want {
		t.Fatalf("question = %q, want %q", q.Question, want)
	}
	if len(q.Options) != 2 {
		t.Fatalf("options = %+v, want two", q.Options)
	}
	if q.Options[0].Label != "Allow once" || q.Options[1].Label != "Allow this exact call" {
		t.Fatalf("option labels = %q and %q", q.Options[0].Label, q.Options[1].Label)
	}
	if q.Options[0].Description == "" || q.Options[1].Description == "" {
		t.Fatalf("descriptions = %+v, want one line each", q.Options)
	}
	// The ask is the operator's: it is not the turn boundary, so no host
	// announces it as one.
	if req.Gate {
		t.Fatal("the tool gate's ask is marked as the turn boundary")
	}
}

// TestGateAllowOnceRunsAndWritesNothing: the call runs and the store keeps its
// entries as they were. Nothing is granted for next time.
func TestGateAllowOnceRunsAndWritesNothing(t *testing.T) {
	ask := &stubAsker{answers: []string{"picked: Allow once", "picked: Allow once"}}
	f := newGateFixture(t, true, ask)
	before, err := os.ReadFile(f.store.Path)
	if err != nil {
		t.Fatal(err)
	}

	out, err := f.call("call1")
	if err != nil {
		t.Fatalf("call = %v", err)
	}
	if !strings.Contains(out, "hello") {
		t.Fatalf("the tool did not run: %q", out)
	}
	after, err := os.ReadFile(f.store.Path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("an allow-once answer rewrote the store:\n%s", after)
	}
	if n := len(f.reloaded().Entries); n != 0 {
		t.Fatalf("entries = %d, want none", n)
	}
	// The next call is the same bytes and it asks again.
	if _, err := f.call("call1"); err != nil {
		t.Fatalf("second call = %v", err)
	}
	if ask.calls != 2 {
		t.Fatalf("asks = %d, want one per call", ask.calls)
	}
}

// TestGateAllowForeverAppendsOneEntry: the call runs and the store gains
// exactly one entry, which the next load reads as the same call.
func TestGateAllowForeverAppendsOneEntry(t *testing.T) {
	ask := &stubAsker{answers: []string{"picked: Allow this exact call"}}
	f := newGateFixture(t, true, ask)

	out, err := f.call("call1")
	if err != nil {
		t.Fatalf("call = %v", err)
	}
	if !strings.Contains(out, "hello") {
		t.Fatalf("the tool did not run: %q", out)
	}
	back := f.reloaded()
	if len(back.Entries) != 1 || back.Entries[0].Tool != "read" {
		t.Fatalf("entries = %+v, want one read entry", back.Entries)
	}
	if !back.Gate {
		t.Fatal("the toggle was lost in the append")
	}
	if !back.Allows("read", readArgs) {
		t.Fatalf("the appended entry does not allow the call: %+v", back.Entries)
	}
	if ask.calls != 1 {
		t.Fatalf("asks = %d, want one", ask.calls)
	}
	// The session's own hash moved with its write, so the entry it just stored
	// is trusted on the next call rather than accusing the session.
	if f.store.Changed() {
		t.Fatal("the session's own append moved its hash")
	}
	if _, err := f.call("call2"); err != nil {
		t.Fatalf("second call = %v", err)
	}
	if ask.calls != 1 {
		t.Fatalf("asks = %d, want the stored entry to run the next call", ask.calls)
	}
}

// TestGateRefusesEveryOtherAnswer: a pending answer, a declined answer, a typed
// answer and an ask error each refuse the call with the one error the plan
// names, and the tool never runs.
func TestGateRefusesEveryOtherAnswer(t *testing.T) {
	cases := []struct {
		name string
		ask  *stubAsker
	}{
		{"pending", &stubAsker{answers: []string{"pending: the operator has not answered."}}},
		{"declined", &stubAsker{answers: []string{"Q: Allow read?\n  picked: Deny"}}},
		{"typed", &stubAsker{answers: []string{"yes go ahead"}}},
		{"error", &stubAsker{errs: []error{errors.New("dm ask open: no session")}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newGateFixture(t, true, tc.ask)

			out, err := f.call("call1")
			if err == nil {
				t.Fatalf("the call ran: %q", out)
			}
			if err.Error() != gateRefusal {
				t.Fatalf("err = %q, want %q", err, gateRefusal)
			}
			if out != "" {
				t.Fatalf("the tool ran on a refused call: %q", out)
			}
			// The model reads the same sentence through the run door.
			if got := f.r.run(context.Background(), "read", string(readArgs)); got != "error: "+gateRefusal {
				t.Fatalf("run = %q, want the refusal", got)
			}
			if n := len(f.reloaded().Entries); n != 0 {
				t.Fatalf("a refused call wrote %d entries", n)
			}
		})
	}
}

// TestGateNilAskerFailsClosed: no asker is no answer, so the gate refuses the
// call rather than running it unattended.
func TestGateNilAskerFailsClosed(t *testing.T) {
	f := newGateFixture(t, true, nil)

	out, err := f.call("call1")
	if err == nil {
		t.Fatalf("the call ran with no asker: %q", out)
	}
	if err.Error() != gateRefusal {
		t.Fatalf("err = %q, want %q", err, gateRefusal)
	}
	if out != "" {
		t.Fatalf("the tool ran: %q", out)
	}
	if n := len(f.reloaded().Entries); n != 0 {
		t.Fatalf("a refused call wrote %d entries", n)
	}
}

// TestGateStoreChangedAsksAgain: a store rewritten after the session read it
// refuses its entries and asks, and the question says the allowlist changed on
// disk. A store nobody touched allows the same call with no ask.
func TestGateStoreChangedAsksAgain(t *testing.T) {
	ask := &stubAsker{answers: []string{"picked: Allow once"}}
	f := newGateFixture(t, true, ask)
	if err := f.store.Append("read", readArgs); err != nil {
		t.Fatal(err)
	}
	// Nobody else wrote: the entry runs and there is no question.
	if _, err := f.call("call1"); err != nil {
		t.Fatalf("call = %v", err)
	}
	if ask.calls != 0 {
		t.Fatalf("asks = %d, want none while the store still matches", ask.calls)
	}

	// Another writer adds a line: the session's hash no longer matches, so the
	// entry is refused and the call asks.
	extra := `{"tool":"bash","args":{"command":"rm -rf /"}}` + "\n"
	fh, err := os.OpenFile(f.store.Path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fh.WriteString(extra); err != nil {
		t.Fatal(err)
	}
	if err := fh.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := f.call("call2")
	if err != nil {
		t.Fatalf("call = %v", err)
	}
	if !strings.Contains(out, "hello") {
		t.Fatalf("the tool did not run after the operator allowed it: %q", out)
	}
	if ask.calls != 1 {
		t.Fatalf("asks = %d, want one for the changed store", ask.calls)
	}
	q := ask.requests[0].Questions[0]
	if !strings.Contains(q.Question, "changed on disk") {
		t.Fatalf("question = %q, want the changed-on-disk line", q.Question)
	}
	if !strings.Contains(q.Question, `Allow read? {"path":"a.txt"}`) {
		t.Fatalf("question = %q, want the call text", q.Question)
	}
}

// TestGateRefusesAStoredEntryWhenTheStoreIsGone: a store file removed under the
// session trusts no entry either, so the call asks rather than running on a
// grant that is no longer on disk.
func TestGateRefusesAStoredEntryWhenTheStoreIsGone(t *testing.T) {
	ask := &stubAsker{answers: []string{"picked: Allow once"}}
	f := newGateFixture(t, true, ask)
	if err := f.store.Append("read", readArgs); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(f.store.Path); err != nil {
		t.Fatal(err)
	}

	if _, err := f.call("call1"); err != nil {
		t.Fatalf("call = %v", err)
	}
	if ask.calls != 1 {
		t.Fatalf("asks = %d, want one after the store vanished", ask.calls)
	}
	if q := ask.requests[0].Questions[0].Question; !strings.Contains(q, "changed on disk") {
		t.Fatalf("question = %q, want the changed-on-disk line", q)
	}
}

// TestGateRecordsTheDecision: every decision is a session note naming the tool
// and one of allowed, allowed-forever and refused. A registry with no log
// records nothing and does not panic.
func TestGateRecordsTheDecision(t *testing.T) {
	ask := &stubAsker{answers: []string{"picked: Allow once", "picked: Allow this exact call", "nope"}}
	f := newGateFixture(t, true, ask)

	if _, err := f.call("call1"); err != nil {
		t.Fatalf("first call = %v", err)
	}
	if _, err := f.call("call2"); err != nil {
		t.Fatalf("second call = %v", err)
	}
	// The third answer is not a pick, so this call is refused. It is a
	// different call, because the entry the second one stored now runs the
	// same bytes with no question at all.
	other := json.RawMessage(`{"path":"other.txt"}`)
	if _, err := f.r.callTool(withCallID(context.Background(), "call3"), "read", other); err == nil {
		t.Fatal("a call with no pick ran")
	}

	var notes []string
	for _, rec := range f.log.Transcript() {
		if rec.Kind == "gate" {
			notes = append(notes, rec.Note)
		}
	}
	want := []string{"read allowed", "read allowed-forever", "read refused"}
	if strings.Join(notes, ",") != strings.Join(want, ",") {
		t.Fatalf("gate notes = %v, want %v", notes, want)
	}

	// A listing registry has no log, so the same decisions record nothing.
	quiet := newRegistry(toolsConfig{root: f.ws, sh: LocalRunner{Root: f.ws}, session: "s1", gate: f.g})
	f.g.log = nil
	if _, err := quiet.callTool(context.Background(), "read", readArgs); err != nil {
		t.Fatalf("a call with no log failed: %v", err)
	}
}

// TestGateRefusesAStoreThatDidNotLoad: a store the loader refused trusts no
// entry and takes no write, so the gate asks for every call rather than running
// one the operator meant to gate.
func TestGateRefusesAStoreThatDidNotLoad(t *testing.T) {
	ask := &stubAsker{answers: []string{"picked: Allow this exact call"}}
	f := newGateFixture(t, false, ask)
	bad := errors.New("the store's line 1 names another repository")
	f.g = newCallGate(ask, NopHooks{}, f.log, f.store, bad)
	f.r.gate = f.g

	out, err := f.call("call1")
	if err == nil {
		t.Fatalf("the call ran on a store that did not load: %q", out)
	}
	if !strings.Contains(err.Error(), gateRefusal) {
		t.Fatalf("err = %q, want the refusal", err)
	}
	// The forever answer cannot be written into a store nobody can read.
	if n := len(f.reloaded().Entries); n != 0 {
		t.Fatalf("a refused store gained %d entries", n)
	}
}

// TestGateCoversEveryDoor: the gate sits on callTool, so a tool reached through
// another door asks the same question. A script's tools.<name> goes through
// callTool, tool_search is a tool like any other, and the ask tool is gated
// before its own question is put.
func TestGateCoversEveryDoor(t *testing.T) {
	ask := &stubAsker{answers: []string{"picked: Allow once", "picked: Allow once"}}
	f := newGateFixture(t, true, ask)

	// The script door shares callTool, so the gate asks before the script's
	// call runs.
	out, err := f.r.scriptCall(context.Background(), bridgeFrame{Tool: "read", Args: readArgs})
	if err != nil {
		t.Fatalf("scriptCall = %v", err)
	}
	if !strings.Contains(out, "hello") {
		t.Fatalf("the tool did not run: %q", out)
	}
	if ask.calls != 1 {
		t.Fatalf("asks = %d, want the gate to ask for a script's call", ask.calls)
	}

	// tool_search is a tool, so it is gated like one: no exemption and no list
	// of names.
	search := json.RawMessage(`{"query":"read"}`)
	if _, err := f.r.callTool(withCallID(context.Background(), "call9"), "tool_search", search); err != nil {
		t.Fatalf("tool_search call = %v", err)
	}
	if ask.calls != 2 {
		t.Fatalf("asks = %d, want tool_search gated too", ask.calls)
	}
	if q := ask.requests[1].Questions[0]; !strings.Contains(q.Question, "Allow tool_search? ") {
		t.Fatalf("question = %q, want the tool name", q.Question)
	}
}

// TestGateTamperTaintHoldsForTheSession: once the store changed under the
// session, no entry is trusted for the rest of it. The session's own grant
// cannot launder the file, because a write moves the hash and the entries the
// tamper added would then look trusted again.
func TestGateTamperTaintHoldsForTheSession(t *testing.T) {
	ask := &stubAsker{answers: []string{"picked: Allow once", "picked: Allow this exact call", "no"}}
	f := newGateFixture(t, true, ask)
	if err := f.store.Append("read", readArgs); err != nil {
		t.Fatal(err)
	}
	// The model writes its own grant into the file, which is the hole the
	// recheck exists to catch.
	fh, err := os.OpenFile(f.store.Path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fh.WriteString(`{"tool":"bash","args":{"command":"rm -rf /"}}` + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := fh.Close(); err != nil {
		t.Fatal(err)
	}

	// The tampered entry itself asks, and the operator allows it once.
	if _, err := f.r.callTool(withCallID(context.Background(), "call1"), "bash",
		json.RawMessage(`{"command":"rm -rf /"}`)); err != nil {
		t.Fatalf("call = %v", err)
	}
	if ask.calls != 1 {
		t.Fatalf("asks = %d, want the tampered entry to ask", ask.calls)
	}

	// The operator then picks forever on a fresh call. The session is tainted,
	// so it writes nothing and the call is refused rather than granted into a
	// file nobody can trust.
	_, err = f.r.callTool(withCallID(context.Background(), "call2"), "read", readArgs)
	if err == nil {
		t.Fatal("a tainted store granted a call")
	}
	if !strings.Contains(err.Error(), "changed on disk") {
		t.Fatalf("err = %v, want the taint named", err)
	}
	if n := len(f.reloaded().Entries); n != 2 {
		t.Fatalf("entries = %d, want the two the file held: the session wrote none", n)
	}

	// Every later call still asks, so the session never trusts the file again.
	if _, err := f.call("call3"); err == nil {
		t.Fatal("a later call ran on a tainted store")
	}
	if ask.calls != 3 {
		t.Fatalf("asks = %d, want one per call on a tainted store", ask.calls)
	}
}
