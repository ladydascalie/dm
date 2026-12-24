package sin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Session is an append-only JSONL log. Every fact the harness knows about a
// conversation lives here; nothing else is state. Replay is the loader.
//
// The turn goroutine appends while the view reads, so the log's own state is
// behind a lock: a write holds it, and every reader takes a snapshot.
type Session struct {
	mu    sync.RWMutex
	id    string
	file  *os.File
	seq   int
	msgs  []Message
	recs  []Record
	notes map[string]string
	// files is the last hash recorded for each path, keyed by the resolved
	// path. The read tool records one, and write and edit compare against it.
	// A replay restores them, so a resumed session keeps the guard.
	files map[string]string
	// loaded is every tool a search declared early. A replay restores it, so a
	// resumed session declares the same tools its first run did.
	loaded map[string]bool
	// waiting is when the model asked for each call the log has not answered,
	// keyed by call id. A replay rebuilds it, so a call that never came back
	// still says how long it has been out. The order of a map is nothing, so
	// the oldest is found by comparing, not by taking the first.
	waiting map[string]time.Time

	// compactAt is how many messages the current summary stands in for.
	compactAt int
	summary   string
	// holders is the trace stack. The id in force is the top entry's, and every
	// record written while one is in force carries it, so a timetable row points
	// at the span tree behind the turn. Empty outside a turn, which is why a
	// record written between turns carries none.
	//
	// A stack rather than one field, because two holders can overlap: an inner
	// hold must not take the outer id away, and an outer release must not clear
	// an id an inner hold is still using. Guarded by mu.
	holders []traceHold
}

// Record is one line of the log, and the unit the timetable reads.
type Record struct {
	Kind  string    `json:"kind"`
	TS    string    `json:"ts"`
	Seq   int       `json:"seq"`
	Msg   *Message  `json:"msg,omitempty"`
	Note  string    `json:"note,omitempty"`
	Body  string    `json:"body,omitempty"`
	Ms    int64     `json:"ms,omitempty"`
	Usage *Usage    `json:"usage,omitempty"`
	Model string    `json:"model,omitempty"`
	Chars *ReqChars `json:"chars,omitempty"`
	// Input is the line the operator typed, when it differs from Msg.Content:
	// a skill sends its expanded instructions as the message.
	Input string `json:"input,omitempty"`
	// Prompt is what the harness asked the operator at a gate. It is not a
	// message: the model reads the answer only as the turn it ends.
	Prompt string `json:"prompt,omitempty"`
	// Trace is the trace id of the turn that wrote the record, empty for a
	// record written outside a turn. A log from before traces replays as a log
	// with none, because the field is omitted when it is empty.
	Trace string `json:"trace,omitempty"`
}

// SessionRoot is where one workspace keeps its logs: a directory under the
// state root, named after the absolute workspace path with its separators
// written as dashes. A session belongs to the directory it was opened in, so
// the same name in two checkouts is two conversations; a `root` file holds the
// exact path so a key that collides is refused rather than shared.
func SessionRoot(state, workspace string) (string, error) {
	abs, err := filepath.Abs(workspace)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(state, "sessions", sessionKey(abs))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "root")
	if b, err := os.ReadFile(path); err == nil {
		if have := strings.TrimSpace(string(b)); have != abs {
			return "", fmt.Errorf("session directory %s belongs to %s, not %s", dir, have, abs)
		}
		return dir, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if err := os.WriteFile(path, []byte(abs+"\n"), 0o644); err != nil {
		return "", err
	}
	return dir, nil
}

// FreshSessionID names a session no log holds yet: the clock second, then a
// count when that second already named one. A run that opens no named session
// starts here, so it never continues another run's conversation. The id is
// valid at once: a date and a dash, which is a file name and nothing else.
func FreshSessionID(dir string) string {
	return freshSessionIDAt(dir, time.Now())
}

// freshSessionIDAt is FreshSessionID with the clock passed in, so a test can
// pin the collision rule without waiting for a second to pass.
func freshSessionIDAt(dir string, now time.Time) string {
	base := now.Format("20060102-150405")
	id := base
	for n := 2; ; n++ {
		if _, err := os.Stat(filepath.Join(dir, id+".jsonl")); os.IsNotExist(err) {
			return id
		}
		id = base + "-" + strconv.Itoa(n)
	}
}

// LatestSessionID names the log this workspace touched last, and empty when it
// holds none. A door that only reads has no session to mint, so it reports the
// one the tree has instead of guessing a name. Ties break on the id, so two
// logs written in one second still answer the same on every call.
func LatestSessionID(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var newest string
	var newestAt time.Time
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".jsonl")
		switch {
		case newest == "":
		case info.ModTime().After(newestAt):
		case info.ModTime().Equal(newestAt) && id > newest:
		default:
			continue
		}
		newest, newestAt = id, info.ModTime()
	}
	return newest
}

// sessionKey is a workspace path as a directory name. Two paths whose dashes
// spell the same key collide here, which is what the root file settles.
func sessionKey(abs string) string {
	trimmed := strings.Trim(strings.ReplaceAll(abs, string(filepath.Separator), "-"), "-")
	if trimmed == "" {
		trimmed = "root"
	}
	return "--" + trimmed + "--"
}

// OpenSession opens the log for id under dir, creating it, and replays it. dir
// is a workspace's session root, never the whole state root.
//
// Opening touches the log, so its ModTime is the moment its run opened it. That
// is what makes state-days-kept mean "nobody opened this in that many days",
// which is the claim the docs make, instead of "nobody wrote to it": an
// O_APPEND open refreshes nothing, so a log a pane held open for a month was as
// old as its last record and the pruner took it from under a live pane.
//
// What it does not cover: the touch is at open and not a heartbeat, so a pane
// that has been idle longer than the window after it opened still ages out.
// That is the accepted cost of a rule that reads ModTime and nothing else, and
// the docs say so.
func OpenSession(dir, id string) (*Session, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, id+".jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	// The open is the touch. ModTime is the pruner's only judge, and Futimes
	// takes both times, so both are set to now: reading the old access time back
	// would need a Stat_t field that linux and darwin spell differently, and no
	// reader of a log looks at it. A failure here is not a failure to open: the
	// log is ours and the session runs, and the worst case is the older
	// behaviour. The time is set on the descriptor we hold, so no name can steer
	// it.
	now := syscall.NsecToTimeval(time.Now().UnixNano())
	_ = syscall.Futimes(int(f.Fd()), []syscall.Timeval{now, now})
	s := &Session{id: id, file: f, notes: map[string]string{}, files: map[string]string{}, loaded: map[string]bool{}, waiting: map[string]time.Time{}}
	if err := s.load(); err != nil {
		_ = f.Close()
		return nil, err
	}
	return s, nil
}

// ID is the session's name, and its log's file name.
func (s *Session) ID() string { return s.id }

// Path is the log's file on disk. A host reads it to draw the session, so the
// pane reports this path and never the id alone.
func (s *Session) Path() string { return s.file.Name() }

// load replays the log. A record interrupted by a crash is cut off the tail
// before anything new is appended, so the next record cannot fuse with it.
func (s *Session) load() error {
	b, err := os.ReadFile(s.file.Name())
	if err != nil {
		return err
	}
	if len(b) > 0 && b[len(b)-1] != '\n' {
		cut := bytes.LastIndexByte(b, '\n') + 1
		if err := s.file.Truncate(int64(cut)); err != nil {
			return err
		}
		b = b[:cut]
	}

	for _, r := range parseRecords(b) {
		if r.Seq > s.seq {
			s.seq = r.Seq
		}
		if intoMessages(r) {
			s.msgs = append(s.msgs, *r.Msg)
		}
		s.noteWaiting(r)
		if r.Kind == "compact" {
			s.compactAt, _ = strconv.Atoi(r.Note)
			s.summary = r.Body
		}
		if r.Kind == "tool-load" && r.Note != "" {
			s.loaded[r.Note] = true
		}
		if r.Kind == "file" && r.Note != "" {
			s.files[r.Note] = r.Body
		}
		if r.Note != "" {
			s.notes[r.Kind] = r.Note
		}
		s.recs = append(s.recs, r)
	}
	return nil
}

// parseRecords reads a log's lines into records. A line the parser rejects is
// skipped: a torn tail is one line, not a lost conversation. A session's own
// replay and a door that only reads a log share this, so a preview says what
// the resumed session would say.
func parseRecords(b []byte) []Record {
	var out []Record
	for _, line := range bytes.Split(b, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var r Record
		if err := json.Unmarshal(line, &r); err != nil {
			continue
		}
		out = append(out, r)
	}
	return out
}

// ReadSessionTail reads the last size bytes of a log and returns their records.
// A door that previews a log must not read a 50 MB conversation on every
// keystroke, and the tail is what a preview shows: the recent turns. The record
// the cut lands in is dropped, because half a record is no record.
//
// It never opens the log for writing. A log the operator has not chosen is not
// one this run may append to, so OpenSession is wrong for a preview.
func ReadSessionTail(path string, size int64) []Record {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil
	}
	off := max(info.Size()-size, 0)
	b, err := io.ReadAll(io.NewSectionReader(f, off, info.Size()-off))
	if err != nil {
		return nil
	}
	if off > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			return nil
		}
		b = b[i+1:]
	}
	return parseRecords(b)
}

func (s *Session) append(msg Message) error {
	return s.write(Record{Kind: "msg", Msg: &msg})
}

// appendInput records a user turn with the line that produced it. A plain turn
// stores the content once; only a skill needs both.
func (s *Session) appendInput(msg Message, typed string) error {
	if typed == "" || typed == msg.Content {
		return s.append(msg)
	}
	return s.write(Record{Kind: "msg", Msg: &msg, Input: typed})
}

// gate records one turn-gate exchange as its own kind: the question, the answer
// and what the harness made of it. A replay then shows where the turn's
// allowance grew and why it closed.
func (s *Session) gate(question, note, answer string) error {
	return s.write(Record{Kind: "gate", Note: note, Body: answer, Prompt: question})
}

// loadTool records one tool a search declared early: its declared name and the
// origin it came from. The replay reads these back, so a resumed session keeps
// the same tool surface.
func (s *Session) loadTool(name, origin string) error {
	return s.write(Record{Kind: "tool-load", Note: name, Body: origin})
}

// LoadedTools is every tool a search declared, sorted, so a rebuild of the
// registry declares the same names in the same order.
func (s *Session) LoadedTools() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.loaded))
	for name := range s.loaded {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Note records one detail under its kind. The pane id lives here, so a
// restarted session finds the shell it left behind.
func (s *Session) Note(kind, detail string) error {
	return s.write(Record{Kind: kind, Note: detail})
}

// noteUsage keeps the numbers structured, because the timetable reads them. The
// note stays for a human grepping the log. The cached clause appears only when
// the provider served part of the prompt from its cache, so a bill can show the
// hit rate without every line carrying a zero.
func (s *Session) noteUsage(u *Usage, model string, chars ReqChars) error {
	note := fmt.Sprintf("%d in / %d out / %d total, $%.5f", u.PromptTokens, u.CompletionTokens, u.TotalTokens, u.Cost)
	if u.CostUnknown {
		note = fmt.Sprintf("%d in / %d out / %d total, cost not reported", u.PromptTokens, u.CompletionTokens, u.TotalTokens)
	}
	if cached := u.CachedOf(); cached > 0 {
		note = fmt.Sprintf("%s (%d cached)", note, cached)
	}
	return s.write(Record{Kind: "usage", Note: note, Usage: u, Model: model, Chars: &chars})
}

// noteUsageUnknown records a custom-provider call that returned no usage at all.
// Without a record the log would hold nothing for that call, and every
// aggregate would read the turn's cost as a known $0.
func (s *Session) noteUsageUnknown(model string) error {
	return s.write(Record{Kind: "usage-unknown", Note: "cost not reported", Model: model})
}

// route records one routing decision: the host the request was pinned to, the
// whole order beside it, and the host's own numbers. It is written when a host
// is first decided for a model and floor, and again when that pick changes, so
// the transcript carries one line per decision and never one per turn. A failed
// lookup writes nothing: a failure is not a decision.
func (s *Session) route(t RouteTable) error {
	if t.Err != nil || !t.Pinned() {
		return nil
	}
	body, err := json.Marshal(t)
	if err != nil {
		return err
	}
	// The note is what a reader keys on: the pick and the floor it was picked
	// under. It is also what the transcript line is built from, so the record
	// and the line cannot disagree.
	note := fmt.Sprintf("%s %s", t.Rows[0].Name, RouteFloorLabel(t.Floor))
	return s.write(Record{Kind: "route", Note: note, Body: string(body), Model: t.Model})
}

// LastRoute reads the last route decision a log holds, so a fresh frame and a
// replayed one agree about the pick. ok is false when the log has none.
func (s *Session) LastRoute() (RouteTable, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for i := len(s.recs) - 1; i >= 0; i-- {
		r := s.recs[i]
		if r.Kind != "route" || r.Body == "" {
			continue
		}
		var t RouteTable
		if err := json.Unmarshal([]byte(r.Body), &t); err != nil {
			return RouteTable{}, false
		}
		return t, true
	}
	return RouteTable{}, false
}

// think records the model's reasoning for a turn. It is not a wire message: the
// model does not read it back, and the transcript shows it only on request.
func (s *Session) think(body string) error {
	return s.write(Record{Kind: "think", Body: body})
}

// cmd records a local command the operator ran with the "!" prefix. It is the
// transcript's block and the model's message at once: the line, its output and
// the time it took to draw, plus the message built from them, so a later
// question about "the above" has an answer. The record is one line of the log,
// so the transcript and the context cannot disagree about what ran.
func (s *Session) cmd(cmdline, out string, took time.Duration) error {
	return s.write(Record{
		Kind: "cmd",
		Note: cmdline,
		Body: out,
		Ms:   took.Milliseconds(),
		Msg:  &Message{Role: "user", Content: localMessage(cmdline, out)},
	})
}

// localOutputCap is what one "!" line may put in the model's context. The
// transcript keeps the whole output, because the operator asked for it; the
// model reads a clipped copy, for the same reason a run call clips its own.
const localOutputCap = 8 * 1024

// localMessage is what the model reads for a "!" line: the line the operator
// ran and its output, labelled so a model never mistakes it for a question. The
// trimming matches the tool door, so a command with no output says so instead of
// reading as a blank message.
func localMessage(cmdline, out string) string {
	body := strings.TrimRight(out, "\n")
	if strings.TrimSpace(body) == "" {
		body = "(no output)"
	}
	return "The operator ran this in their shell:\n$ " + cmdline + "\n\n" + clip(body, localOutputCap)
}

// intoMessages reports whether a record joins the model's conversation. A
// message record always does, and a local command does because the model reads
// what the operator ran: it is their shell, and a line they ran is part of what
// they are talking about. An abort record does too, because the operator's stop
// is part of the conversation: a model that read only the missing tool result
// would take the stop for the environment failing under it.
func intoMessages(r Record) bool {
	if r.Msg == nil {
		return false
	}
	return r.Kind == "msg" || r.Kind == "cmd" || r.Kind == "abort"
}

// Fail records one failure: the source that produced it and the full error
// text. It is the one place a failure reaches the log, so a replay and the
// timetable both name it without reading a console.
func (s *Session) Fail(source, text string) error {
	return s.write(Record{Kind: "fail", Note: source, Body: text})
}

// Sweep records one shelf pane the sweep closed because its owner is gone. It
// is not a failure: the pane was an orphan and closing it is the harness doing
// its job, so the record carries its own kind and never lands in the failure
// count a reader trusts.
func (s *Session) Sweep(text string) error {
	return s.write(Record{Kind: "sweep", Note: text})
}

// Abort records the operator cutting the turn short at the keyboard. It is not
// a failure, so it writes no fail record, and the message it carries joins the
// conversation: the model reads its own stop as the operator's decision rather
// than as the environment taking the work away from it.
func (s *Session) Abort() error {
	return s.write(Record{
		Kind: "abort",
		Note: "turn aborted by the operator",
		Msg:  &Message{Role: "user", Content: abortMessage},
	})
}

// abortMessage is what the model reads after the operator stopped a turn. It
// names the actor and the reason, and says what the unfinished work is worth,
// because a turn cut off mid-batch otherwise reads to a model as a crash.
const abortMessage = "The operator aborted the previous turn at their keyboard. Nothing failed: no tool raised an error the operator did not cause, no process died, and the harness did not end the turn on its own. Whatever the turn left unfinished is unfinished, not broken. Wait for the operator's next line before you continue."

// RecordFile records one file's hash under its resolved path. A read records
// what it saw, and a successful write or edit records what it left, so the
// next write or edit can tell whether the file changed under the session.
func (s *Session) RecordFile(path, hash string) error {
	return s.write(Record{Kind: "file", Note: path, Body: hash})
}

// FileHash is the hash the session last recorded for path, and whether it has
// one. The last record for a path wins, so a read after an edit compares
// against what the model then saw.
func (s *Session) FileHash(path string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	hash, ok := s.files[path]
	return hash, ok
}

func (s *Session) write(r Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	r.Seq = s.seq
	r.TS = time.Now().UTC().Format(time.RFC3339Nano)
	if r.Trace == "" {
		r.Trace = s.topTrace()
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if _, err := s.file.Write(append(b, '\n')); err != nil {
		return err
	}
	if intoMessages(r) {
		s.msgs = append(s.msgs, *r.Msg)
	}
	s.noteWaiting(r)
	if r.Kind == "compact" {
		s.compactAt, _ = strconv.Atoi(r.Note)
		s.summary = r.Body
	}
	if r.Kind == "tool-load" && r.Note != "" {
		s.loaded[r.Note] = true
	}
	if r.Kind == "file" && r.Note != "" {
		s.files[r.Note] = r.Body
	}
	if r.Note != "" {
		s.notes[r.Kind] = r.Note
	}
	s.recs = append(s.recs, r)
	return s.file.Sync()
}

// noteWaiting keeps waiting current for one record: an assistant message arms an
// entry for every call it asks for, and a tool message clears the entry it
// answers. A call with no result therefore stays in the map, and its start is
// the stamp of the assistant message that asked.
//
// The stamp is parsed once as the record lands, so a view never walks the log to
// find out how long a command has been out.
func (s *Session) noteWaiting(r Record) {
	if r.Kind != "msg" || r.Msg == nil {
		return
	}
	switch r.Msg.Role {
	case "assistant":
		if len(r.Msg.ToolCalls) == 0 {
			return
		}
		at, err := time.Parse(time.RFC3339Nano, r.TS)
		if err != nil {
			return
		}
		for _, call := range r.Msg.ToolCalls {
			s.waiting[call.ID] = at
		}
	case "tool":
		delete(s.waiting, r.Msg.ToolCallID)
	}
}

// Waiting is the call the log has not answered, and when the model asked for
// it. The oldest wins: a batch runs in order, so the oldest call is the one the
// reader is waiting on. A log with every call answered answers false.
func (s *Session) Waiting() (start time.Time, ok bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, at := range s.waiting {
		if !ok || at.Before(start) {
			start, ok = at, true
		}
	}
	return start, ok
}

func (s *Session) messages() []Message {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]Message(nil), s.msgs...)
}

// contextMessages is what the model sees: the summary standing in for the older
// part of the conversation, then the messages after the fold. The log itself is
// never shortened, so the transcript and the timetable keep every turn.
func (s *Session) contextMessages() []Message {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.summary == "" || s.compactAt <= 0 {
		return append([]Message(nil), s.msgs...)
	}
	at := min(s.compactAt, len(s.msgs))
	out := make([]Message, 0, 1+len(s.msgs)-at)
	out = append(out, Message{
		Role:    "user",
		Content: "Earlier conversation, summarised:\n" + s.summary,
	})
	return append(out, s.msgs[at:]...)
}

// compact folds the first n messages into a summary. A later compaction
// replaces the earlier one, because the summary it wrote is folded in too.
func (s *Session) compact(n int, summary string) error {
	s.mu.RLock()
	have := len(s.msgs)
	s.mu.RUnlock()
	if n <= 0 || n > have {
		return fmt.Errorf("compaction covers %d of %d messages", n, have)
	}
	// write updates compactAt and summary under the lock.
	return s.write(Record{Kind: "compact", Note: strconv.Itoa(n), Body: summary})
}

// Records is how many records the transcript holds. It is the change marker a
// view reads when it wants to know whether its cache is stale: the log is
// append-only, so the count names every change.
func (s *Session) Records() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.recs)
}

// Transcript is every record, oldest first, as a snapshot: a caller may read it
// while a turn appends, and no later write reaches the copy.
func (s *Session) Transcript() []Record {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]Record(nil), s.recs...)
}

// LastNote returns the most recent note of a kind.
func (s *Session) LastNote(kind string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.notes[kind]
}

// History rebuilds the sent lines from the log, oldest first, so an attached
// session recalls what was typed before it started. A skill stores the typed
// line beside the expanded instructions, and a local command is a cmd record.
func (s *Session) History() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var hist []string
	for _, r := range s.recs {
		switch {
		case r.Kind == "msg" && r.Msg != nil && r.Msg.Role == "user":
			line := r.Input
			if line == "" {
				line = r.Msg.Content
			}
			hist = append(hist, line)
		case r.Kind == "cmd":
			hist = append(hist, "!"+r.Note)
		}
	}
	return hist
}

// Close releases the log file. It waits for a write in flight, so a turn that
// is still running cannot write into a closed file.
func (s *Session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.file.Close()
}
