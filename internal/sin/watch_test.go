package sin

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// fakeBox is a DM over a box the test owns: it answers msg list and msg wait
// from its script, newest first as dm does, and records every argv.
type fakeBox struct {
	entries []boxEntry
	// wait is what a wait finds. Nil means the wait times out.
	wait *boxEntry
	// fail is a door failure that is not a timeout.
	fail  error
	calls [][]string
}

func (f *fakeBox) Run(_ context.Context, args ...string) (string, error) {
	f.calls = append(f.calls, args)
	if f.fail != nil {
		return "", f.fail
	}
	if len(args) < 2 || args[0] != "msg" {
		return "", errors.New("fakeBox: not a msg verb: " + strings.Join(args, " "))
	}
	switch args[1] {
	case "list":
		if hasArg(args, "--limit") {
			return jsonReply(map[string]any{"entries": f.newest(1), "trimmed": false})
		}
		return jsonReply(map[string]any{"entries": f.past(afterOf(args)), "trimmed": false})
	case "wait":
		if f.wait == nil {
			return "", errors.New("dm msg: exit status 1: box: wait timed out")
		}
		return jsonReply(map[string]any{"entry": *f.wait, "trimmed": false})
	}
	return "", errors.New("fakeBox: unknown verb " + args[1])
}

// newest returns at most n of the box's entries, newest first.
func (f *fakeBox) newest(n int) []boxEntry {
	out := append([]boxEntry(nil), f.entries...)
	sort.Slice(out, func(i, j int) bool { return out[i].Seq > out[j].Seq })
	if len(out) > n {
		out = out[:n]
	}
	return out
}

// past returns every entry after seq, newest first.
func (f *fakeBox) past(seq int) []boxEntry {
	var out []boxEntry
	for _, e := range f.entries {
		if e.Seq > seq {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seq > out[j].Seq })
	return out
}

// jsonReply renders one reply the way dm's --json verbs print it.
func jsonReply(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b) + "\n", err
}

// hasArg reports whether argv carries a flag.
func hasArg(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}

// afterOf is the cursor an argv names, or 0.
func afterOf(args []string) int {
	for i, a := range args {
		if a == "--after" && i+1 < len(args) {
			n, _ := strconv.Atoi(args[i+1])
			return n
		}
	}
	return 0
}

// entryAt is one box entry the tests post.
func entryAt(seq int, key, state, from, msg string) boxEntry {
	return boxEntry{Seq: seq, Key: key, State: state, From: from, Msg: msg}
}

// watchRegistry builds a registry with one session log and the test's box.
func watchRegistry(t *testing.T, dir, id string, door DM) (*registry, *Session) {
	t.Helper()
	log, err := OpenSession(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	r := newRegistry(toolsConfig{root: t.TempDir(), dm: door, session: log.ID(), log: log})
	return r, log
}

// watch runs one box_watch call.
func watch(t *testing.T, r *registry, args string) string {
	t.Helper()
	return r.run(context.Background(), "box_watch", args)
}

// cursorOf is the cursor the session recorded for the default prefix.
func cursorOf(t *testing.T, r *registry) (int, bool) {
	t.Helper()
	return r.boxCursor(boxWatchPrefix)
}

// TestBoxWatchFirstCallStartsAtTheNewest proves a first call with no cursor
// reads the box's newest seq and waits from there, so a new encounter does not
// replay old events.
func TestBoxWatchFirstCallStartsAtTheNewest(t *testing.T) {
	box := &fakeBox{
		entries: []boxEntry{
			entryAt(1, "lane/x/w1", "working", "w1p1", "started"),
			entryAt(3, "lane/x/w1", "done", "w1p1", "finished"),
		},
		wait: &boxEntry{Seq: 4, Key: "lane/x/w2", State: "blocked", From: "w2p1", Msg: "need a decision"},
	}
	r, _ := watchRegistry(t, t.TempDir(), "main", box)

	got := watch(t, r, `{}`)
	for _, want := range []string{
		"1 box entry past seq 3 (waited)",
		"seq 4  key lane/x/w2  state blocked  from w2p1  msg need a decision",
		"cursor now 4.",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("watch = %q, want %q", got, want)
		}
	}
	if len(box.calls) != 3 {
		t.Fatalf("calls = %v, want a ceiling read, a drain and a wait", box.calls)
	}
	if got, want := strings.Join(box.calls[0], " "), "msg list --limit 1 --json"; got != want {
		t.Fatalf("ceiling read = %q, want %q", got, want)
	}
	if got := afterOf(box.calls[1]); got != 3 {
		t.Fatalf("drain read from %d, want the newest seq 3", got)
	}
	if got := afterOf(box.calls[2]); got != 3 {
		t.Fatalf("wait read from %d, want the newest seq 3", got)
	}
	if n, ok := cursorOf(t, r); !ok || n != 4 {
		t.Fatalf("cursor = %d, %v, want 4", n, ok)
	}
}

// TestBoxWatchSecondCallDrainsPastTheStoredCursor proves the stored cursor is
// what makes the read a loop: a backlog comes back in order, without a wait.
func TestBoxWatchSecondCallDrainsPastTheStoredCursor(t *testing.T) {
	box := &fakeBox{entries: []boxEntry{entryAt(4, "lane/x/w1", "done", "w1p1", "finished")}}
	r, log := watchRegistry(t, t.TempDir(), "main", box)
	if err := log.Note(boxCursorKind("main", boxWatchPrefix), "4"); err != nil {
		t.Fatal(err)
	}
	box.entries = append(box.entries,
		entryAt(5, "lane/x/w2", "working", "w2p1", "started"),
		entryAt(6, "lane/x/w1", "error", "w1p1", "failed"),
	)

	got := watch(t, r, `{}`)
	if strings.Contains(got, "(waited)") {
		t.Fatalf("watch = %q, want the backlog without a wait", got)
	}
	first := strings.Index(got, "seq 5")
	second := strings.Index(got, "seq 6")
	if first < 0 || second < 0 || first > second {
		t.Fatalf("watch = %q, want seq 5 before seq 6", got)
	}
	if strings.Contains(got, "seq 4 ") {
		t.Fatalf("watch = %q, want no replay of seq 4", got)
	}
	if got := afterOf(box.calls[1]); got != 4 {
		t.Fatalf("drain read from %d, want the stored cursor 4", got)
	}
	if len(box.calls) != 2 {
		t.Fatalf("calls = %v, want the ceiling read and the drain", box.calls)
	}
	if n, ok := cursorOf(t, r); !ok || n != 6 {
		t.Fatalf("cursor = %d, %v, want 6", n, ok)
	}
}

// TestBoxWatchResetsACursorAheadOfTheBox proves a cursor above the newest seq,
// which a reset box or another session leaves behind, is reset rather than
// leaving the parent waiting forever.
func TestBoxWatchResetsACursorAheadOfTheBox(t *testing.T) {
	box := &fakeBox{entries: []boxEntry{entryAt(5, "lane/x/w1", "done", "w1p1", "finished")}}
	r, log := watchRegistry(t, t.TempDir(), "main", box)
	if err := log.Note(boxCursorKind("main", boxWatchPrefix), "99"); err != nil {
		t.Fatal(err)
	}

	got := watch(t, r, `{}`)
	if !strings.Contains(got, "ahead of the box (newest seq 5)") || !strings.Contains(got, "reset") {
		t.Fatalf("watch = %q, want the reset to be named", got)
	}
	if n, ok := cursorOf(t, r); !ok || n != 5 {
		t.Fatalf("cursor = %d, %v, want the ceiling 5", n, ok)
	}
	if got := afterOf(box.calls[1]); got != 5 {
		t.Fatalf("drain read from %d, want the ceiling 5", got)
	}
}

// TestBoxWatchHonoursTheStateFilter proves the state is applied to what the
// reply names while the cursor still advances over every drained entry, so a
// filtered-out entry does not come back.
func TestBoxWatchHonoursTheStateFilter(t *testing.T) {
	box := &fakeBox{entries: []boxEntry{
		entryAt(3, "lane/x/w1", "working", "w1p1", "started"),
		entryAt(4, "lane/x/w1", "done", "w1p1", "finished"),
		entryAt(5, "lane/x/w2", "blocked", "w2p1", "need a decision"),
	}}
	r, log := watchRegistry(t, t.TempDir(), "main", box)
	if err := log.Note(boxCursorKind("main", boxWatchPrefix), "3"); err != nil {
		t.Fatal(err)
	}

	got := watch(t, r, `{"state":"blocked"}`)
	if !strings.Contains(got, "state blocked") || !strings.Contains(got, "need a decision") {
		t.Fatalf("watch = %q, want the blocked entry", got)
	}
	if strings.Contains(got, "state done") {
		t.Fatalf("watch = %q, want the done entry filtered out", got)
	}
	if n, ok := cursorOf(t, r); !ok || n != 5 {
		t.Fatalf("cursor = %d, %v, want 5, past the filtered-out entry", n, ok)
	}
}

// TestBoxWatchTimeoutIsNotAnError proves an empty wait is a plain answer: the
// call says nothing new arrived and where the cursor stayed.
func TestBoxWatchTimeoutIsNotAnError(t *testing.T) {
	box := &fakeBox{entries: []boxEntry{entryAt(2, "lane/x/w1", "done", "w1p1", "finished")}}
	r, log := watchRegistry(t, t.TempDir(), "main", box)
	if err := log.Note(boxCursorKind("main", boxWatchPrefix), "2"); err != nil {
		t.Fatal(err)
	}

	got := watch(t, r, `{"timeout":5}`)
	if strings.HasPrefix(got, "error:") {
		t.Fatalf("a timeout came back as an error: %q", got)
	}
	for _, want := range []string{"no box entries past seq 2 within 5s", "cursor stays at 2"} {
		if !strings.Contains(got, want) {
			t.Fatalf("watch = %q, want %q", got, want)
		}
	}
	if got := argAfter(box.calls[2], "--timeout"); got != "5s" {
		t.Fatalf("wait argv = %v, want the 5s timeout", box.calls[2])
	}
	if n, ok := cursorOf(t, r); !ok || n != 2 {
		t.Fatalf("cursor = %d, %v, want it to stay at 2", n, ok)
	}
}

// TestBoxWatchCursorSurvivesAReopenedLog proves the cursor is a session note:
// a reopened log resumes where the last call stopped.
func TestBoxWatchCursorSurvivesAReopenedLog(t *testing.T) {
	dir := t.TempDir()
	box := &fakeBox{
		entries: []boxEntry{entryAt(6, "lane/x/w1", "working", "w1p1", "started")},
		wait:    &boxEntry{Seq: 7, Key: "lane/x/w1", State: "done", From: "w1p1", Msg: "finished"},
	}
	r, log := watchRegistry(t, dir, "main", box)
	watch(t, r, `{}`)
	if n, _ := cursorOf(t, r); n != 7 {
		t.Fatalf("cursor after the first call = %d, want 7", n)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenSession(dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	r2 := newRegistry(toolsConfig{root: t.TempDir(), dm: box, session: reopened.ID(), log: reopened})
	box.entries = append(box.entries, entryAt(8, "lane/x/w2", "done", "w2p1", "also finished"))

	got := watch(t, r2, `{}`)
	if !strings.Contains(got, "seq 8  key") || strings.Contains(got, "seq 7  key") {
		t.Fatalf("watch after the reopen = %q, want the one new entry past 7", got)
	}
	if got := afterOf(box.calls[len(box.calls)-1]); got != 7 {
		t.Fatalf("drain read from %d, want the stored cursor 7", got)
	}
}

// TestBoxWatchCarriesAnExplicitAfter proves a caller's cursor wins over the
// stored one, and that a zero means the start of the box.
func TestBoxWatchCarriesAnExplicitAfter(t *testing.T) {
	box := &fakeBox{entries: []boxEntry{
		entryAt(1, "lane/x/w1", "note", "w1p1", "one"),
		entryAt(2, "lane/x/w1", "done", "w1p1", "two"),
	}}
	r, log := watchRegistry(t, t.TempDir(), "main", box)
	if err := log.Note(boxCursorKind("main", boxWatchPrefix), "2"); err != nil {
		t.Fatal(err)
	}

	got := watch(t, r, `{"after":0}`)
	if !strings.Contains(got, "seq 1") || !strings.Contains(got, "seq 2") {
		t.Fatalf("watch = %q, want the whole box from seq 0", got)
	}
	if after := afterOf(box.calls[1]); after != 0 {
		t.Fatalf("drain read from %d, want the explicit 0", after)
	}
}

// TestBoxWatchReturnsADoorFailureAsText proves a failure that is not a timeout
// is an error result and not a timeout sentence.
func TestBoxWatchReturnsADoorFailureAsText(t *testing.T) {
	box := &fakeBox{fail: errors.New("dm msg: exit status 1: session not found")}
	r, _ := watchRegistry(t, t.TempDir(), "main", box)
	got := watch(t, r, `{}`)
	if !strings.HasPrefix(got, "error: ") || !strings.Contains(got, "session not found") {
		t.Fatalf("watch = %q, want the door's failure as text", got)
	}
}

// TestBoxWatchNeedsADoor proves the watch exists only beside the dm door, and
// that it is listed as a direct builtin once the door is set.
func TestBoxWatchNeedsADoor(t *testing.T) {
	r := testRegistry(t.TempDir())
	if spec, ok := r.fns["box_watch"]; ok && spec.run != nil {
		t.Fatal("a registry with no door registered the box watch")
	}

	with, _ := watchRegistry(t, t.TempDir(), "main", &fakeBox{})
	spec, ok := with.fns["box_watch"]
	if !ok || spec.run == nil {
		t.Fatal("a registry with a door registered no box watch")
	}
	if spec.exposure != ExposureDirect || spec.origin != "builtin" {
		t.Fatalf("box_watch is %q from %q, want a direct builtin", spec.exposure, spec.origin)
	}
}

// TestBoxWatchDefaultsThePrefix proves the watch reads the lane branch unless
// the caller names another.
func TestBoxWatchDefaultsThePrefix(t *testing.T) {
	box := &fakeBox{}
	r, _ := watchRegistry(t, t.TempDir(), "main", box)
	watch(t, r, `{}`)
	for _, args := range box.calls[1:] {
		if got := argAfter(args, "--prefix"); got != boxWatchPrefix {
			t.Fatalf("argv = %v, want the lane/ prefix", args)
		}
	}
}

// argAfter is the value a flag carries, or empty.
func argAfter(args []string, flag string) string {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// TestBoxWatchKeysTheCursorBySessionAndPrefix proves two prefixes keep their own
// cursors, and that the note kind names the session and the prefix: a kind that
// dropped either would share one cursor between two watches.
func TestBoxWatchKeysTheCursorBySessionAndPrefix(t *testing.T) {
	dir := t.TempDir()
	box := &fakeBox{entries: []boxEntry{entryAt(4, "lane/x/w1", "done", "w1p1", "finished")}}
	main, mainLog := watchRegistry(t, dir, "main", box)

	watch(t, main, `{}`)
	if n, ok := main.boxCursor(boxWatchPrefix); !ok || n != 4 {
		t.Fatalf("lane/ cursor = %d, %v, want 4", n, ok)
	}

	// A second prefix has no note yet, so it starts at the newest entry and
	// waits from there without moving the first prefix's cursor.
	box.entries = append(box.entries, entryAt(5, "gate/x", "blocked", "w1p1", "need a decision"))
	watch(t, main, `{"prefix":"gate/"}`)
	if n, _ := main.boxCursor(boxWatchPrefix); n != 4 {
		t.Fatalf("lane/ cursor = %d, want it untouched by the gate/ watch", n)
	}
	if n, ok := main.boxCursor("gate/"); !ok || n != 5 {
		t.Fatalf("gate/ cursor = %d, %v, want 5", n, ok)
	}

	// A second session over the same state directory keeps its own notes, and
	// its own kind: the session is in the note's kind, not only in the file name.
	other, otherLog := watchRegistry(t, dir, "other", box)
	watch(t, other, `{}`)
	if n, ok := other.boxCursor(boxWatchPrefix); !ok || n != 5 {
		t.Fatalf("other session's lane/ cursor = %d, %v, want the newest seq 5", n, ok)
	}

	for _, want := range []string{
		"box/main/" + boxWatchPrefix,
		"box/main/gate/",
		"box/other/" + boxWatchPrefix,
	} {
		log := mainLog
		if want == "box/other/"+boxWatchPrefix {
			log = otherLog
		}
		if !hasKind(log, want) {
			t.Fatalf("no %q note in the session log; kinds are %v", want, kindsOf(log))
		}
	}
	if hasKind(mainLog, "box/other/"+boxWatchPrefix) {
		t.Fatalf("session main holds session other's cursor kind: %v", kindsOf(mainLog))
	}
	if hasKind(mainLog, "box/"+boxWatchPrefix) {
		t.Fatalf("a note kind drops the session: %v", kindsOf(mainLog))
	}
}

// hasKind reports whether the log carries a record of that kind.
func hasKind(log *Session, kind string) bool {
	for _, r := range log.Transcript() {
		if r.Kind == kind {
			return true
		}
	}
	return false
}

// kindsOf is every box note kind in the log, for a failure message.
func kindsOf(log *Session) []string {
	var out []string
	for _, r := range log.Transcript() {
		if strings.HasPrefix(r.Kind, "box/") {
			out = append(out, r.Kind)
		}
	}
	return out
}

// TestBoxWatchAnEmptyBoxKeepsTheCursor proves a box with no rows is not a reset:
// the newest seq is 0, so a stored cursor cannot be ahead of it, and the reply
// says the box is empty instead of blaming a reset.
func TestBoxWatchAnEmptyBoxKeepsTheCursor(t *testing.T) {
	box := &fakeBox{}
	r, log := watchRegistry(t, t.TempDir(), "main", box)
	if err := log.Note(boxCursorKind("main", boxWatchPrefix), "5"); err != nil {
		t.Fatal(err)
	}

	got := watch(t, r, `{"timeout":2}`)
	if strings.Contains(got, "ahead of the box") || strings.Contains(got, "reset") {
		t.Fatalf("watch = %q, want no reset claimed for an empty box", got)
	}
	if !strings.Contains(got, "The box is empty") {
		t.Fatalf("watch = %q, want the empty box named", got)
	}
	if !strings.Contains(got, "cursor stays at 5") {
		t.Fatalf("watch = %q, want the cursor kept at 5", got)
	}
	if n, ok := r.boxCursor(boxWatchPrefix); !ok || n != 5 {
		t.Fatalf("cursor = %d, %v, want the kept 5", n, ok)
	}
	if got := afterOf(box.calls[len(box.calls)-1]); got != 5 {
		t.Fatalf("wait read from %d, want the kept cursor 5", got)
	}
}
