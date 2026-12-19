package sin

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fails returns every fail record in the log, oldest first.
func fails(log *Session) []Record {
	var out []Record
	for _, r := range log.Transcript() {
		if r.Kind == "fail" {
			out = append(out, r)
		}
	}
	return out
}

// TestSessionRootBindsTheWorkspace pins the layout: a session belongs to the
// directory it was opened in, so the same name in two checkouts is two logs,
// and two paths that spell one key are refused rather than sharing it.
func TestSessionRootBindsTheWorkspace(t *testing.T) {
	state := t.TempDir()
	one, err := SessionRoot(state, "/home/b/Code/one")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(state, "sessions", "--home-b-Code-one--"); one != want {
		t.Fatalf("root = %q, want %q", one, want)
	}
	b, err := os.ReadFile(filepath.Join(one, "root"))
	if err != nil {
		t.Fatalf("root file: %v", err)
	}
	if got := strings.TrimSpace(string(b)); got != "/home/b/Code/one" {
		t.Fatalf("root file = %q, want the workspace path", got)
	}

	two, err := SessionRoot(state, "/home/b/Code/two")
	if err != nil {
		t.Fatal(err)
	}
	if two == one {
		t.Fatal("two workspaces share one session directory")
	}

	// The same name under two roots is two logs, which is the point.
	for _, dir := range []string{one, two} {
		log, err := OpenSession(dir, "main")
		if err != nil {
			t.Fatal(err)
		}
		if err := log.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if filepath.Dir(filepath.Join(one, "main.jsonl")) == filepath.Dir(filepath.Join(two, "main.jsonl")) {
		t.Fatal("main landed in one directory for both workspaces")
	}

	// A key collision is refused: two paths whose dashes spell it alike.
	if _, err := SessionRoot(state, "/home-b-Code-one"); err == nil || !strings.Contains(err.Error(), "belongs to") {
		t.Fatalf("collision = %v, want a refusal naming the owner", err)
	}
}

// TestFreshSessionIDNeverReusesALog pins the naming rule: two runs in one
// second get two ids, an id already on disk is stepped past, and every id the
// door mints names no file that a session holds.
func TestFreshSessionIDNeverReusesALog(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 10, 17, 2, 10, 0, time.UTC)
	one := freshSessionIDAt(dir, now)
	if one != "20261210-170210" {
		t.Fatalf("first id = %q, want the clock second", one)
	}
	// The log the first id named exists now, so the next call steps past it.
	if err := os.WriteFile(filepath.Join(dir, one+".jsonl"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	two := freshSessionIDAt(dir, now)
	if two == one {
		t.Fatalf("a second run in the same second reused %q", one)
	}
	if two != "20261210-170210-2" {
		t.Fatalf("second id = %q, want the counted suffix", two)
	}
	if err := os.WriteFile(filepath.Join(dir, two+".jsonl"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if three := freshSessionIDAt(dir, now); three != "20261210-170210-3" {
		t.Fatalf("third id = %q, want the next count", three)
	}
}

// TestFreshSessionIDIsAFileName proves the minted id passes the view's rule, so
// a fresh run never writes outside the session root and never needs a second
// validation.
func TestFreshSessionIDIsAFileName(t *testing.T) {
	id := FreshSessionID(t.TempDir())
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\") {
		t.Fatalf("minted id %q is not a file name", id)
	}
	if _, err := time.Parse("20060102-150405", id); err != nil {
		t.Fatalf("minted id %q does not read as a clock second: %v", id, err)
	}
}

// TestLatestSessionIDNamesTheNewestLog pins the reading door's fallback: the
// log this workspace touched last, a tie broken on the id, and empty when the
// directory holds no log yet.
func TestLatestSessionIDNamesTheNewestLog(t *testing.T) {
	dir := t.TempDir()
	if got := LatestSessionID(dir); got != "" {
		t.Fatalf("an empty directory named %q", got)
	}
	if got := LatestSessionID(filepath.Join(dir, "missing")); got != "" {
		t.Fatalf("a missing directory named %q", got)
	}

	write := func(id string, at time.Time) {
		t.Helper()
		path := filepath.Join(dir, id+".jsonl")
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	early := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	late := time.Date(2026, 12, 10, 17, 0, 0, 0, time.UTC)
	write("main", early)
	write("work", late)
	if got := LatestSessionID(dir); got != "work" {
		t.Fatalf("latest = %q, want the newest log", got)
	}
	// A tie is settled on the id, so the answer does not depend on readdir.
	write("aaa", late)
	if got := LatestSessionID(dir); got != "work" {
		t.Fatalf("tie = %q, want the id order to decide", got)
	}
	write("zzz", late)
	if got := LatestSessionID(dir); got != "zzz" {
		t.Fatalf("tie = %q, want the higher id", got)
	}

	// A directory is not a log, so it never answers for one.
	if err := os.Mkdir(filepath.Join(dir, "spent.jsonl"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := LatestSessionID(dir); got != "zzz" {
		t.Fatalf("latest = %q, a directory answered for a log", got)
	}
}

// TestSessionFailRecordReplays keeps a failure in the log across a restart: the
// source and the full text, and no cost to the model.
func TestSessionFailRecordReplays(t *testing.T) {
	const text = "openrouter 500: upstream is busy\nafter a retry"
	dir := t.TempDir()
	s, err := OpenSession(dir, "fail")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.append(Message{Role: "user", Content: "hi"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Fail("provider", text); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	re, err := OpenSession(dir, "fail")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = re.Close() }()

	recs := re.Transcript()
	if len(recs) != 2 {
		t.Fatalf("transcript = %+v, want the message and the failure", recs)
	}
	got := recs[1]
	if got.Kind != "fail" || got.Note != "provider" || got.Body != text {
		t.Fatalf("fail record = %+v, want the source and the exact text", got)
	}
	// A failure is not a turn: neither the model nor the context reads it.
	if n := len(re.messages()); n != 1 {
		t.Fatalf("messages = %d, want 1", n)
	}
	if n := len(re.contextMessages()); n != 1 {
		t.Fatalf("context = %d, want 1", n)
	}
}

// TestTurnErrorWritesOneFailRecord pins the turn that ends in a provider's
// refusal: one record, the provider as its source, and the whole error.
func TestTurnErrorWritesOneFailRecord(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"invalid model id"}}`, http.StatusBadRequest)
	}))
	defer srv.Close()

	a := testAgent(t, srv.URL)
	err := a.Turn(context.Background(), "go")
	if err == nil {
		t.Fatal("a refused request ended the turn as done")
	}
	recs := fails(a.log)
	if len(recs) != 1 {
		t.Fatalf("fail records = %d, want exactly one: %+v", len(recs), recs)
	}
	if recs[0].Note != "provider" || recs[0].Body != err.Error() {
		t.Fatalf("fail record = %+v, want provider and the full text %q", recs[0], err.Error())
	}
}

// TestFoldErrorWritesOneFailRecord pins the fold's own failure: the fold that
// was asked for is the only thing that fails, and the log carries one failure
// for it.
func TestFoldErrorWritesOneFailRecord(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		// The fold is the call whose system prompt is the fold prompt; the
		// turn's own calls answer.
		if strings.Contains(string(body), "test fold prompt") {
			http.Error(w, `{"error":{"message":"no summary model"}}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, streamText("ok", 5, 2))
	}))
	defer srv.Close()

	a := testAgent(t, srv.URL)
	for i := range 10 {
		if err := a.log.append(Message{Role: "user", Content: fmt.Sprintf("m%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	err := a.Fold(context.Background())
	if err == nil || !strings.Contains(err.Error(), "no summary model") {
		t.Fatalf("Fold() = %v, want the provider's refusal", err)
	}
	recs := fails(a.log)
	if len(recs) != 1 {
		t.Fatalf("fail records = %d, want exactly one: %+v", len(recs), recs)
	}
	if recs[0].Note != "fold" || !strings.Contains(recs[0].Body, "no summary model") {
		t.Fatalf("fail record = %+v, want the fold and the provider's word", recs[0])
	}
}

// TestSuccessfulTurnWritesNoFailRecord keeps a healthy turn's log clean.
func TestSuccessfulTurnWritesNoFailRecord(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, streamText("ok", 5, 2))
	}))
	defer srv.Close()

	a := testAgent(t, srv.URL)
	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if recs := fails(a.log); len(recs) != 0 {
		t.Fatalf("a successful turn wrote %+v", recs)
	}
}

// TestGatedTurnWritesOneFailure proves the gate's record is not the failure the
// turn ends on: the log holds exactly one record for that failure, under turn,
// beside the gate record that says no asker.
func TestGatedTurnWritesOneFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, streamCall("bogus", 900, 200))
	}))
	defer srv.Close()

	a := testAgent(t, srv.URL)
	a.limit = 1000 // past the cap the gate asks; with no asker the turn truncates
	err := a.Turn(context.Background(), "go")
	if err == nil {
		t.Fatal("the turn ran past its cap")
	}
	recs := fails(a.log)
	if len(recs) != 1 || recs[0].Note != "turn" || recs[0].Body != err.Error() {
		t.Fatalf("fail records = %+v, want one turn record with %q", recs, err.Error())
	}
	if got := gates(a.log); len(got) != 1 || got[0].Note != "no asker" {
		t.Fatalf("gate records = %+v, want the one no asker record", got)
	}
}

func TestSessionKeepsTheTypedLine(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenSession(dir, "t")
	if err != nil {
		t.Fatal(err)
	}
	body := "Follow this skill.\n\nexpanded instructions"
	if err := s.appendInput(Message{Role: "user", Content: body}, "/skill:deploy prod"); err != nil {
		t.Fatal(err)
	}
	if err := s.append(Message{Role: "user", Content: "plain turn"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Note("cmd", "tree"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	re, err := OpenSession(dir, "t")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = re.Close() }()

	// The content is the expanded instructions; the history is the typed line.
	if got := re.messages()[0].Content; got != body {
		t.Fatalf("content = %q, want the instructions", got)
	}
	want := []string{"/skill:deploy prod", "plain turn", "!tree"}
	got := re.History()
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("history = %q, want %q", got, want)
	}
}

func TestSessionReplaysMessages(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenSession(dir, "t")
	if err != nil {
		t.Fatal(err)
	}
	turns := []Message{
		{Role: "user", Content: "read a.txt"},
		{Role: "assistant", Content: "reading", ToolCalls: []ToolCall{{ID: "call_1", Type: "function"}}},
		{Role: "tool", ToolCallID: "call_1", Content: "1\thello"},
		{Role: "assistant", Content: "done"},
	}
	for _, m := range turns {
		if err := s.append(m); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Note("usage", "10 in / 2 out"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	re, err := OpenSession(dir, "t")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = re.Close() }()

	got := re.messages()
	if len(got) != len(turns) {
		t.Fatalf("replayed %d messages, want %d", len(got), len(turns))
	}
	for i := range turns {
		if got[i].Role != turns[i].Role || got[i].Content != turns[i].Content {
			t.Fatalf("message %d = %+v, want %+v", i, got[i], turns[i])
		}
	}
	if got[1].ToolCalls[0].ID != "call_1" {
		t.Fatalf("tool call lost: %+v", got[1])
	}
	if want := filepath.Join(dir, "t.jsonl"); re.file.Name() != want {
		t.Fatalf("log path = %s, want %s", re.file.Name(), want)
	}
	if re.seq != 5 {
		t.Fatalf("seq = %d, want 5", re.seq)
	}
}

func TestSessionToleratesTornTail(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenSession(dir, "torn")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.append(Message{Role: "user", Content: "hi"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.file.WriteString(`{"kind":"msg","ts":"x","seq":2,"msg":{"role":"assis`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	re, err := OpenSession(dir, "torn")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = re.Close() }()
	if len(re.messages()) != 1 {
		t.Fatalf("messages = %+v", re.messages())
	}
	if err := re.append(Message{Role: "user", Content: "again"}); err != nil {
		t.Fatal(err)
	}
	again, err := OpenSession(dir, "torn")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = again.Close() }()
	if len(again.messages()) != 2 {
		t.Fatalf("messages after repair = %+v", again.messages())
	}
}

// TestSessionReadsALocalCommandWithoutOpeningATurn pins the record: one cmd
// record carries the transcript's line and output, and the model's message, so a
// replay and a later question find the same thing. The command adds no turn,
// which is the meter's rule and the loop's.
func TestSessionReadsALocalCommandWithoutOpeningATurn(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenSession(dir, "cmd")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.append(Message{Role: "user", Content: "hi"}); err != nil {
		t.Fatal(err)
	}
	if err := s.cmd("tree", "a\nb\n", 12*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	re, err := OpenSession(dir, "cmd")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = re.Close() }()

	// The turn and the command are both in the conversation, in the order they
	// happened.
	msgs := re.contextMessages()
	if len(msgs) != 2 {
		t.Fatalf("context = %d messages, want the turn and the command", len(msgs))
	}
	if !strings.Contains(msgs[1].Content, "$ tree") || !strings.Contains(msgs[1].Content, "a\nb") {
		t.Fatalf("the command reads as %q, want the line and its output", msgs[1].Content)
	}
	recs := re.Transcript()
	if len(recs) != 2 || recs[1].Kind != "cmd" {
		t.Fatalf("transcript = %+v", recs)
	}
	if recs[1].Note != "tree" || recs[1].Body != "a\nb\n" || recs[1].Ms != 12 {
		t.Fatalf("cmd record = %+v", recs[1])
	}
	// A replay rebuilds the message from the record, so the replayed context
	// and the live one cannot disagree.
	if len(re.messages()) != 2 {
		t.Fatalf("messages = %d, want the same 2 the context holds", len(re.messages()))
	}
}

func TestCompactionShortensTheContextNotTheLog(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenSession(dir, "fold")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 10 {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		if err := s.append(Message{Role: role, Content: fmt.Sprintf("m%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.compact(6, "the first six messages said m0 to m5"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	re, err := OpenSession(dir, "fold")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = re.Close() }()

	if len(re.messages()) != 10 {
		t.Fatalf("the log lost messages: %d", len(re.messages()))
	}
	ctx := re.contextMessages()
	if len(ctx) != 1+4 {
		t.Fatalf("context = %d messages, want summary + 4", len(ctx))
	}
	if !strings.Contains(ctx[0].Content, "m0 to m5") || ctx[0].Role != "user" {
		t.Fatalf("summary message = %+v", ctx[0])
	}
	if ctx[1].Content != "m6" {
		t.Fatalf("first kept message = %q", ctx[1].Content)
	}
}

// TestSessionReadsWhileWriting pins the log's lock: every reader a view uses
// may run while the turn appends. Under -race this is the snapshot's proof.
func TestSessionReadsWhileWriting(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenSession(dir, "race")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 100; i++ {
			if err := s.Note("tick", fmt.Sprint(i)); err != nil {
				return
			}
		}
	}()
	for {
		select {
		case <-done:
			if got := len(s.Transcript()); got != 100 {
				t.Fatalf("the log holds %d records, want 100", got)
			}
			return
		default:
			_ = s.Transcript()
			_ = s.History()
			_ = s.LastNote("tick")
			_ = s.Records()
		}
	}
}

// TestSessionFileRecordReplays proves the read records survive a restart: the
// last hash for a path is restored, other paths have none, and the record
// carries the path and the hash.
func TestSessionFileRecordReplays(t *testing.T) {
	dir := t.TempDir()
	path := "/work/a.txt"
	first, second := strings.Repeat("a", 64), strings.Repeat("b", 64)

	s, err := OpenSession(dir, "files")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFile(path, first); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFile(path, second); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	re, err := OpenSession(dir, "files")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = re.Close() }()

	got, ok := re.FileHash(path)
	if !ok || got != second {
		t.Fatalf("restored hash = %q, %v, want the last record", got, ok)
	}
	if _, ok := re.FileHash("/work/other.txt"); ok {
		t.Fatal("a path never recorded came back with a hash")
	}
	recs := re.Transcript()
	if len(recs) != 2 {
		t.Fatalf("transcript = %+v, want the two file records", recs)
	}
	if recs[1].Kind != "file" || recs[1].Note != path || recs[1].Body != second {
		t.Fatalf("file record = %+v, want the path and hash", recs[1])
	}
}

// TestReadSessionTailCutsAtARecordBoundary proves the tail reader keeps whole
// records: the record the byte cut lands inside is dropped, so a preview never
// paints half a line. It also proves the reader writes nothing: a log the
// operator has not chosen is not one this run may append to.
func TestReadSessionTailCutsAtARecordBoundary(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "log.jsonl")
	var b strings.Builder
	for i := 1; i <= 50; i++ {
		fmt.Fprintf(&b, "{\"kind\":\"msg\",\"seq\":%d,\"msg\":{\"role\":\"user\",\"content\":\"line %d\"}}\n", i, i)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	// A size that lands in the middle of a record, not on its newline.
	recs := ReadSessionTail(path, before.Size()/2+7)
	if len(recs) == 0 {
		t.Fatal("the tail read no record")
	}
	for _, r := range recs {
		if r.Msg == nil || r.Msg.Content == "" {
			t.Fatalf("the tail holds a cut record: %+v", r)
		}
	}
	if last := recs[len(recs)-1].Msg.Content; last != "line 50" {
		t.Fatalf("the tail ends at %q, want the newest record", last)
	}
	if len(recs) >= 50 {
		t.Fatalf("the tail read all %d records, so the size did not bound it", len(recs))
	}

	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.Size() != before.Size() {
		t.Fatalf("the reader changed the log: %d bytes became %d", before.Size(), after.Size())
	}
}

// TestReadSessionTailToleratesAMissingLog proves the reader answers a missing
// path with nothing: a list whose selected row has no file yet still paints.
func TestReadSessionTailToleratesAMissingLog(t *testing.T) {
	if recs := ReadSessionTail(filepath.Join(t.TempDir(), "gone.jsonl"), 1024); len(recs) != 0 {
		t.Fatalf("a missing log answered %d records", len(recs))
	}
}

// TestOpenSessionTouchesTheLog proves the open is the touch: an old log opened
// through OpenSession comes back young. That is what the prune window counts
// from, so a log another pane holds open cannot age out from under it.
func TestOpenSessionTouchesTheLog(t *testing.T) {
	dir := t.TempDir()
	log, err := OpenSession(dir, "old")
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "old.jsonl")
	old := time.Now().Add(-40 * 24 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}

	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if age := time.Since(before.ModTime()); age < 39*24*time.Hour {
		t.Fatalf("the log was not aged: %s old", age)
	}

	again, err := OpenSession(dir, "old")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = again.Close() })

	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if age := time.Since(after.ModTime()); age > time.Minute {
		t.Errorf("the opened log is %s old, want its open to have touched it", age)
	}
}
