package sin

// The box watch: one builtin that drains dm's session box past a cursor the
// session log keeps, then waits for the next entry. dm's own `msg wait` without
// --after reads the newest entry, so a newer done masks an older blocked; the
// cursor is what makes the read a loop instead of a memory test.

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// boxWatchPrefix is where dungeon lanes post: lane/<encounter>/<minion>. The
// default is that branch, because a lane event is what the watch is for; the
// rest of the box is sin's own news and other tools'.
const boxWatchPrefix = "lane/"

// boxWatchArgs is the tool's arguments. After is a pointer so a cursor of 0
// reads the box from the start, which an omitted field never means.
type boxWatchArgs struct {
	Prefix  string `json:"prefix"`
	State   string `json:"state"`
	Timeout int    `json:"timeout"`
	After   *int   `json:"after"`
}

// boxEntry is the part of a box entry the reply names. dm owns the wire; this
// reads the five fields a parent needs, so a parent never guesses.
type boxEntry struct {
	Seq   int    `json:"seq"`
	Key   string `json:"key"`
	From  string `json:"from"`
	State string `json:"state"`
	Msg   string `json:"msg"`
}

// boxWatchRead is one call's result: what it read and the cursor state it
// leaves behind, so the reply renders from facts.
type boxWatchRead struct {
	Entries []boxEntry
	// Since is the cursor the drain started past.
	Since int
	// Next is the cursor now.
	Next int
	// Ceiling is the box's newest seq.
	Ceiling int
	// Waited is true when the drain found nothing and the call blocked.
	Waited bool
	// Trimmed is true when the cursor fell behind the box's kept rows.
	Trimmed bool
	// Reset is true when the stored cursor sat ahead of the box.
	Reset bool
	// Empty is true when the box held no rows at all.
	Empty bool
	// Seconds is the wait this call allowed.
	Seconds int
}

// addBoxWatch registers the box watch. It is registered only beside the dm
// door, because it is a read loop over dm's box and nothing else.
func (r *registry) addBoxWatch() {
	r.addPoll("box_watch", "Read dm box entries posted by dungeon lanes since the last call, and block when nothing is queued. A parent calls this between rounds. After a done or error event, run `dungeon next`.", object(map[string]any{
		"prefix":  strProp("Box key prefix. Default lane/, where dungeon lanes post."),
		"state":   strProp("Only entries in this state: note, working, blocked, done or error."),
		"timeout": intProp("Seconds to block when nothing is queued. Default 60."),
		"after":   intProp("Start after this sequence number instead of the stored cursor."),
	}), r.boxWatchTool, pollAny)
}

// boxWatchTool drains the box past the cursor and returns what arrived. A wait
// that times out is the answer, not a failure: the box has nothing new.
func (r *registry) boxWatchTool(ctx context.Context, raw json.RawMessage) string {
	var a boxWatchArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return "error: " + err.Error()
	}
	prefix := a.Prefix
	if prefix == "" {
		prefix = boxWatchPrefix
	}
	seconds := min(max(a.Timeout, 0), dmWaitCapSeconds)
	if seconds == 0 {
		seconds = dmWaitDefaultSeconds
	}

	// The newest seq is the box's ceiling. A cursor is a bare seq, so it is
	// only valid against the box that wrote it: a reset box, or a cursor from
	// another session, sits above every entry, and dm's wait then never fires
	// and the parent reads an empty fleet.
	ceiling, err := r.boxNewest(ctx)
	if err != nil {
		return "error: " + strings.TrimSpace(err.Error())
	}

	read := boxWatchRead{Ceiling: ceiling, Seconds: seconds}
	cursor := 0
	switch {
	case a.After != nil:
		cursor = *a.After
	default:
		// The note is the last cursor this session wrote for this prefix. A
		// first call with no note starts at the newest entry, so a new
		// encounter does not replay old events.
		stored, ok := r.boxCursor(prefix)
		if !ok {
			cursor = ceiling
		} else {
			cursor = stored
		}
	}
	// An empty box has no newest seq, so no cursor can be ahead of it: a
	// cleared box keeps the cursor and resumes at the next entry's seq.
	if ceiling > 0 && cursor > ceiling {
		cursor, read.Reset = ceiling, true
	}
	read.Since = cursor
	// The baseline is written before the wait, so a wait that dies does not
	// re-baseline and lose the events it was waiting for.
	r.setBoxCursor(prefix, cursor)

	// Drain what is already queued. One call returns the whole backlog, so a
	// parent that has been away reads every event in order.
	after := cursor
	entries, trimmed, err := r.boxList(ctx, dmToolArgs{Action: "box-list", Prefix: prefix, Seq: &after})
	if err != nil {
		return "error: " + strings.TrimSpace(err.Error())
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Seq < entries[j].Seq })
	read.Next = cursor
	if len(entries) > 0 {
		read.Next = entries[len(entries)-1].Seq
	}
	// The cursor advances over every drained entry, including the states this
	// call filtered out, so the next call does not see them again.
	r.setBoxCursor(prefix, read.Next)
	read.Trimmed = trimmed
	read.Empty = ceiling == 0 && len(entries) == 0
	read.Entries = keepBoxState(entries, a.State)

	if len(read.Entries) == 0 {
		// Nothing matching is queued, so block for the next match. dm filters
		// the state on the server for a wait, so the entry it returns matches.
		read.Waited = true
		next := read.Next
		got, waited, err := r.boxWait(ctx, dmToolArgs{Action: "box-wait", Prefix: prefix, State: a.State, Seq: &next, Timeout: seconds})
		switch {
		case err != nil && boxWaitTimedOut(err):
			return read.timeout()
		case err != nil:
			return "error: " + strings.TrimSpace(err.Error())
		}
		read.Trimmed = read.Trimmed || waited
		if len(got) > 0 {
			read.Entries = got
			read.Next = got[len(got)-1].Seq
			read.Empty = false
			r.setBoxCursor(prefix, read.Next)
		}
	}
	return read.reply()
}

// keepBoxState returns the entries in one state, or every entry when no state
// is named. dm's list carries no state filter, so the tool applies it here.
func keepBoxState(entries []boxEntry, state string) []boxEntry {
	if state == "" {
		return entries
	}
	var out []boxEntry
	for _, e := range entries {
		if e.State == state {
			out = append(out, e)
		}
	}
	return out
}

// boxNewest reads the box's newest seq through the door. The ceiling is the
// whole box's, not the prefix's: seq is per box, and a prefix with no entries
// would otherwise read as a ceiling of zero and reset every cursor.
func (r *registry) boxNewest(ctx context.Context) (int, error) {
	entries, _, err := r.boxList(ctx, dmToolArgs{Action: "box-list", Limit: 1})
	if err != nil || len(entries) == 0 {
		return 0, err
	}
	return entries[0].Seq, nil
}

// boxList runs one msg list through the door and reads its reply. The argv
// comes from the dm tool's own action builder, so there is one grammar.
func (r *registry) boxList(ctx context.Context, a dmToolArgs) ([]boxEntry, bool, error) {
	argv, err := a.argv()
	if err != nil {
		return nil, false, err
	}
	out, err := r.dm.Run(ctx, argv...)
	if err != nil {
		return nil, false, err
	}
	var rep struct {
		Entries []boxEntry `json:"entries"`
		Trimmed bool       `json:"trimmed"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		return nil, false, fmt.Errorf("dm msg list: %w", err)
	}
	return rep.Entries, rep.Trimmed, nil
}

// boxWait runs one msg wait through the door and reads its reply. One entry
// comes back, because the server returns the oldest match past the cursor.
func (r *registry) boxWait(ctx context.Context, a dmToolArgs) ([]boxEntry, bool, error) {
	argv, err := a.argv()
	if err != nil {
		return nil, false, err
	}
	out, err := r.dm.Run(ctx, argv...)
	if err != nil {
		return nil, false, err
	}
	var rep struct {
		Entry   *boxEntry `json:"entry"`
		Trimmed bool      `json:"trimmed"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		return nil, false, fmt.Errorf("dm msg wait: %w", err)
	}
	if rep.Entry == nil || rep.Entry.Seq == 0 {
		return nil, rep.Trimmed, nil
	}
	return []boxEntry{*rep.Entry}, rep.Trimmed, nil
}

// boxWaitTimedOut reports dm's timeout, which is the box having nothing new
// rather than a failed call.
func boxWaitTimedOut(err error) bool {
	return err != nil && strings.Contains(err.Error(), "wait timed out")
}

// boxCursorKind is the note kind one prefix's cursor lives under. The log is
// already one session's, so the kind names the session too and a state
// directory copied between sessions cannot resume another sin's watch.
func boxCursorKind(session, prefix string) string {
	return "box/" + session + "/" + prefix
}

// boxCursor is the cursor this session last wrote for the prefix, and whether
// it has one.
func (r *registry) boxCursor(prefix string) (int, bool) {
	if r.log == nil {
		return 0, false
	}
	note := r.log.LastNote(boxCursorKind(r.session, prefix))
	if note == "" {
		return 0, false
	}
	n, err := strconv.Atoi(note)
	if err != nil {
		return 0, false
	}
	return n, true
}

// setBoxCursor records the cursor under the prefix's note. A write that would
// record the same seq again is skipped, so the log holds one note per advance.
func (r *registry) setBoxCursor(prefix string, seq int) {
	if r.log == nil {
		return
	}
	if have, ok := r.boxCursor(prefix); ok && have == seq {
		return
	}
	_ = r.log.Note(boxCursorKind(r.session, prefix), strconv.Itoa(seq))
}

// reply is the tool's answer: every entry with its five fields, then the cursor
// it leaves behind and the two facts that would otherwise be guessed at.
func (read boxWatchRead) reply() string {
	var b strings.Builder
	word := "entries"
	if len(read.Entries) == 1 {
		word = "entry"
	}
	fmt.Fprintf(&b, "%d box %s past seq %d", len(read.Entries), word, read.Since)
	if read.Waited {
		b.WriteString(" (waited)")
	}
	b.WriteString(":\n\n")
	for _, e := range read.Entries {
		fmt.Fprintf(&b, "seq %d  key %s  state %s  from %s  msg %s\n", e.Seq, e.Key, e.State, orDash(e.From), e.Msg)
	}
	fmt.Fprintf(&b, "\ncursor now %d.", read.Next)
	return read.notes(b.String())
}

// timeout is the answer to a wait that found nothing: the time was up, and the
// caller is told so without an error.
func (read boxWatchRead) timeout() string {
	head := fmt.Sprintf("no box entries past seq %d within %ds. cursor stays at %d; call again when you expect news",
		read.Next, read.Seconds, read.Next)
	return read.notes(head)
}

// notes appends what a cursor alone does not say: a box that dropped rows, and
// a cursor that was ahead of it.
func (read boxWatchRead) notes(out string) string {
	if read.Trimmed {
		out += "\nThe cursor fell behind the box's kept rows, so older events were dropped. Read the lane's report instead."
	}
	if read.Reset {
		out += fmt.Sprintf("\nThe cursor was ahead of the box (newest seq %d), so it was reset: the box was reset or the cursor came from another session.", read.Ceiling)
	}
	if read.Empty {
		out += "\nThe box is empty: it holds no entries, so the cursor was kept."
	}
	return clip(out, 32*1024)
}

// orDash renders an empty field as a dash, so a reply's columns always line up.
func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
