package webui

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dm/internal/wire"
)

// sinFixture is one file in sin's log shape: a skipped record the harness
// writes for itself, then two turns. The first turn thinks, says what it is
// doing, runs one failing command, pays for the call and answers; the second
// asks for more.
const sinFixture = `{"kind":"tool-load","ts":"2026-11-23T10:00:00.000Z","seq":1,"note":"bash","body":"builtin"}
{"kind":"msg","ts":"2026-11-23T10:00:01.000Z","seq":2,"msg":{"role":"user","content":"read the file"}}
{"kind":"think","ts":"2026-11-23T10:00:02.000Z","seq":3,"body":"the file is under the branch"}
{"kind":"msg","ts":"2026-11-23T10:00:03.000Z","seq":4,"msg":{"role":"assistant","content":"reading it now\n","tool_calls":[{"id":"call1","type":"function","function":{"name":"bash","arguments":"{\"command\":\"cat x\"}"}}]}}
{"kind":"usage","ts":"2026-11-23T10:00:04.000Z","seq":5,"usage":{"prompt_tokens":10,"completion_tokens":2,"cost":0.0001},"model":"test/model","note":"10 in, 2 out"}
{"kind":"msg","ts":"2026-11-23T10:00:05.000Z","seq":6,"msg":{"role":"tool","tool_call_id":"call1","content":"cat: x: no such file\nexit: 1"}}
{"kind":"msg","ts":"2026-11-23T10:00:06.000Z","seq":7,"msg":{"role":"assistant","content":"the file is gone"}}
{"kind":"fail","ts":"2026-11-23T10:00:07.000Z","seq":8,"note":"provider","body":"stream closed"}
{"kind":"msg","ts":"2026-11-23T10:01:00.000Z","seq":9,"msg":{"role":"user","content":"one more"},"input":"/skill:one-more"}
`

// TestParseSinSession proves sin's records become the same turns the page
// already draws from pi: the operator's line, the thought ahead of the words,
// the tool call with its result paired by id, the bill, and the failure that
// stopped the turn.
func TestParseSinSession(t *testing.T) {
	t.Parallel()
	id, turns, err := parseLog([]byte(sinFixture))
	if err != nil {
		t.Fatal(err)
	}
	if id != "" {
		t.Fatalf("id = %q, want none: sin's log names no session", id)
	}
	if len(turns) != 2 {
		t.Fatalf("%d turns, want 2", len(turns))
	}

	first := turns[0]
	if first.Ask != "read the file" || first.At != "2026-11-23T10:00:01.000Z" {
		t.Fatalf("ask = %q at %q", first.Ask, first.At)
	}
	var kinds []string
	for _, s := range first.Steps {
		kinds = append(kinds, s.Kind)
	}
	if got := strings.Join(kinds, " "); got != "thinking text tool text text" {
		t.Fatalf("steps = %q, want the thought, the words, the call and the two lines after it", got)
	}
	if first.Steps[0].Text != "the file is under the branch" {
		t.Fatalf("thought = %q", first.Steps[0].Text)
	}
	tool := first.Steps[2]
	if tool.Tool != "bash" || tool.Summary != "cat x" || !strings.Contains(tool.Args, "cat x") {
		t.Fatalf("tool step = %+v", tool)
	}
	if tool.OK == nil || *tool.OK {
		t.Fatalf("ok = %v, want the failed command painted bad", tool.OK)
	}
	if tool.Exit == nil || *tool.Exit != 1 {
		t.Fatalf("exit = %v, want 1", tool.Exit)
	}
	if !strings.Contains(tool.Output, "no such file") {
		t.Fatalf("output = %q", tool.Output)
	}
	if first.Summary.Calls != 1 || first.Summary.Errors != 1 {
		t.Fatalf("summary = %+v", first.Summary)
	}
	if first.Summary.Cost != 0.0001 || first.Summary.Model != "test/model" {
		t.Fatalf("summary = %+v, want the bill and the model", first.Summary)
	}
	if last := first.Steps[len(first.Steps)-1]; last.Kind != "text" || !strings.Contains(last.Text, "stream closed") {
		t.Fatalf("the fail record did not paint: %+v", last)
	}

	// A skill sends its instructions as the content; the ask is the line the
	// operator typed.
	if got := turns[1].Ask; got != "/skill:one-more" {
		t.Fatalf("ask = %q, want the typed line", got)
	}
	if turns[1].Live != nil {
		t.Fatalf("live = %+v, want none: the turn settled", turns[1].Live)
	}
}

// TestSinSessionDropsAPartialTail proves a poll that lands in the middle of
// sin's append drops the unfinished record instead of refusing the file.
func TestSinSessionDropsAPartialTail(t *testing.T) {
	t.Parallel()
	partial := sinFixture + `{"kind":"msg","ts":"2026-11-23T10:02:00.000Z","seq":10,"msg":{"role":"us`
	if _, turns, err := parseLog([]byte(partial)); err != nil {
		t.Fatal(err)
	} else if len(turns) != 2 {
		t.Fatalf("%d turns, want the two finished ones", len(turns))
	}
}

// TestSinSessionRefusesABrokenMiddleLine proves one line that is not JSON away
// from the tail is corruption, not a race.
func TestSinSessionRefusesABrokenMiddleLine(t *testing.T) {
	t.Parallel()
	lines := strings.Split(sinFixture, "\n")
	lines[3] = "not json"
	_, _, err := parseLog([]byte(strings.Join(lines, "\n")))
	if !errors.Is(err, errBadSession) {
		t.Fatalf("err = %v, want the JSONL refusal", err)
	}
}

// TestLogFormatSniff proves the reader picks the format from the first record,
// so the two trees are not two endpoints.
func TestLogFormatSniff(t *testing.T) {
	t.Parallel()
	if !sinLog([]byte(sinFixture)) {
		t.Fatal("sin's log was not read as sin's")
	}
	if sinLog(readFixture(t)) {
		t.Fatal("pi's fixture was read as sin's")
	}
	if sinLog([]byte("")) {
		t.Fatal("an empty file was claimed by one format")
	}
}

// TestSessionReadsSinPanes proves a sin pane, whose file sits in sin's own
// tree, answers with its turns instead of a refusal: the two roots are the
// trees the endpoint may read.
func TestSessionReadsSinPanes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "20261123-100000.jsonl")
	if err := os.WriteFile(file, []byte(sinFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	state := root(t, "main")
	fakeSession(t, state, "main", wire.Snapshot{Session: "main", All: []wire.AllPane{
		{ID: "w1p1", App: "sin", SessionFile: file},
	}}, nil)
	cfg := Config{Session: "main", Root: state, Token: "t",
		SessionsDir: t.TempDir(), SinSessionsDir: dir}
	srv := httptest.NewServer(handler(cfg))
	defer srv.Close()

	got := sessionPoll(t, srv, "/api/session?pane=w1p1&t=t")
	if !got.Changed || len(got.Turns) != 2 {
		t.Fatalf("reply = %+v, want sin's two turns", got)
	}
	if got.Turns[0].Ask != "read the file" {
		t.Fatalf("ask = %q", got.Turns[0].Ask)
	}
}

// TestSinSessionOutsideTheTreeRefused proves the second root widens what may be
// read and not what a pane may name: a file that sits in neither tree is still
// refused.
func TestSinSessionOutsideTheTreeRefused(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.jsonl")
	if err := os.WriteFile(outside, []byte(sinFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	state := root(t, "main")
	fakeSession(t, state, "main", wire.Snapshot{Session: "main", All: []wire.AllPane{
		{ID: "w1p1", SessionFile: outside},
	}}, nil)
	cfg := Config{Session: "main", Root: state, Token: "t",
		SessionsDir: t.TempDir(), SinSessionsDir: dir}
	srv := httptest.NewServer(handler(cfg))
	defer srv.Close()

	res := get(t, srv.URL, "/api/session?pane=w1p1&t=t")
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("status %d, want 403", res.StatusCode)
	}
	if got := errorBody(t, res); got != "session file refused" {
		t.Fatalf("error = %q", got)
	}
}

// TestSinSessionFleetRow proves the row a phone taps carries the session flag,
// so a sin pane opens on the transcript and never on the screen.
func TestSinSessionFleetRow(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "20261123-100000.jsonl")
	if err := os.WriteFile(file, []byte(sinFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	state := root(t, "main")
	fakeSession(t, state, "main", wire.Snapshot{Session: "main", All: []wire.AllPane{
		{ID: "w1p1", App: "sin", SessionFile: file},
	}}, nil)
	cfg := Config{Session: "main", Root: state, Token: "t",
		SessionsDir: t.TempDir(), SinSessionsDir: dir}
	srv := httptest.NewServer(handler(cfg))
	defer srv.Close()

	res := get(t, srv.URL, "/api/fleet?t=t")
	defer func() { _ = res.Body.Close() }()
	var got fleetReply
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if len(got.Panes) != 1 || !got.Panes[0].HasSession || got.Panes[0].App != "sin" {
		t.Fatalf("panes = %+v, want one sin pane with a session", got.Panes)
	}
}
