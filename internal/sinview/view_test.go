package sinview

// The model's tests: the keys, the turn loop and the commands over the session.
// No test here opens a terminal, so the model is the whole subject.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dm/internal/cells"
	"dm/internal/sin"
	"dm/internal/tui"
)

// fakeChat is the loop a test sends to: it records the line and the images, and
// either answers at once or blocks until the context is cancelled.
type fakeChat struct {
	input   string
	images  []string
	calls   int
	err     error
	block   bool
	started chan struct{}
}

func (f *fakeChat) TurnTyped(ctx context.Context, input, _ string, images []string) error {
	f.calls++
	f.input = input
	f.images = images
	if f.block {
		if f.started != nil {
			close(f.started)
		}
		<-ctx.Done()
		return ctx.Err()
	}
	return f.err
}

// TestEnterSendsAndApplyEndsTheTurn pins the send path: enter clears the line,
// asks the loop for a read, and the turn's answer ends the busy state.
func TestEnterSendsAndApplyEndsTheTurn(t *testing.T) {
	m := newModel("main")
	fake := &fakeChat{}
	m.agent = fake
	typeLine(m, "hello")
	cmds := m.key(tui.Key{Name: "enter"})
	if len(cmds) != 1 || cmds[0].Read == nil {
		t.Fatalf("enter asked for %+v, want one read", cmds)
	}
	if !m.busy {
		t.Fatal("enter did not mark the turn busy")
	}
	if string(m.prompt) != "" || m.caret != 0 {
		t.Fatalf("enter left the line %q caret %d", string(m.prompt), m.caret)
	}
	m.apply(cmds[0].Read())
	if m.busy {
		t.Fatal("the turn is still busy after its answer")
	}
	if fake.input != "hello" || fake.calls != 1 {
		t.Fatalf("the loop saw input %q across %d calls", fake.input, fake.calls)
	}
	if got := m.hist[len(m.hist)-1]; got != "hello" {
		t.Errorf("the sent line is not in history: %q", got)
	}
}

// TestEnterSendsTheWholeLinePastTheRow pins the send path against the row: the
// line may be longer than the prompt row, and enter sends every rune of it, not
// the window the row shows. The trim still decides whether a line is sent.
func TestEnterSendsTheWholeLinePastTheRow(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 40, 12
	fake := &fakeChat{}
	m.agent = fake
	line := strings.Repeat("ab", 40)
	typeLine(m, line)
	if got := string(m.prompt); got != line {
		t.Fatalf("the line holds %d runes, want all %d", len(got), len(line))
	}

	cmds := m.key(tui.Key{Name: "enter"})
	if len(cmds) != 1 || cmds[0].Read == nil {
		t.Fatalf("enter asked for %+v, want one read", cmds)
	}
	m.apply(cmds[0].Read())
	if fake.input != line {
		t.Fatalf("the loop saw %d runes, want the whole line of %d", len(fake.input), len(line))
	}

	// A line of spaces is still nothing to send, and the field keeps it.
	typeLine(m, "   ")
	if cmds := m.key(tui.Key{Name: "enter"}); cmds != nil || fake.calls != 1 {
		t.Fatalf("a blank line asked for %v across %d calls", cmds, fake.calls)
	}
	if got := string(m.prompt); got != "   " {
		t.Fatalf("a blank line left %q, want the field as typed", got)
	}
}

// TestEnterSendsBothLines pins the newline as content: a two-line prompt sends
// both lines to the model, and the trim takes the edges only.
func TestEnterSendsBothLines(t *testing.T) {
	m := newModel("main")
	fake := &fakeChat{}
	m.agent = fake
	line := "one\ntwo\n"
	m.setInput(line, len([]rune(line)))
	cmds := m.key(tui.Key{Name: "enter"})
	if len(cmds) != 1 || cmds[0].Read == nil {
		t.Fatalf("enter asked for %+v, want one read", cmds)
	}
	m.apply(cmds[0].Read())
	if got, want := fake.input, "one\ntwo"; got != want {
		t.Fatalf("the loop saw %q, want %q", got, want)
	}
	if got := m.hist[len(m.hist)-1]; got != "one\ntwo" {
		t.Errorf("the sent line is not in history: %q", got)
	}
}

// TestEscAbortsTheTurn pins the abort path: esc cancels the turn in flight and
// the notice names the cancellation, not a failure.
func TestEscAbortsTheTurn(t *testing.T) {
	m := newModel("main")
	fake := &fakeChat{block: true, started: make(chan struct{})}
	m.agent = fake
	typeLine(m, "long job")
	cmds := m.key(tui.Key{Name: "enter"})
	done := make(chan any, 1)
	go func() { done <- cmds[0].Read() }()
	<-fake.started
	m.key(tui.Key{Name: "esc"})
	if !m.aborted {
		t.Fatal("esc did not mark the turn aborted")
	}
	select {
	case msg := <-done:
		m.apply(msg)
	case <-time.After(time.Second):
		t.Fatal("esc did not cancel the turn")
	}
	if m.busy {
		t.Fatal("the aborted turn is still busy")
	}
	if m.notice != "turn aborted" {
		t.Errorf("the abort notice is %q, want \"turn aborted\"", m.notice)
	}
}

// TestTogglesAndScroll pins the two render switches and the scroll keys.
func TestTogglesAndScroll(t *testing.T) {
	var recs []sin.Record
	for i := 0; i < 40; i++ {
		recs = append(recs, userRecord(fmt.Sprintf("turn %d", i)))
	}
	log := fakeLog(t, "main", recs...)
	m := modelFor(t, log, 40, 12)

	if m.showThink || m.expandTools {
		t.Fatal("a fresh model shows thinking or expands tools")
	}
	m.key(tui.Key{Name: "ctrl+t"})
	if !m.showThink {
		t.Error("ctrl+t did not show thinking")
	}
	m.key(tui.Key{Name: "ctrl+o"})
	if !m.expandTools {
		t.Error("ctrl+o did not expand tools")
	}

	if view := m.view(); !strings.Contains(view, "turn 39") {
		t.Fatalf("the tail does not show the newest turn:\n%s", view)
	}
	m.key(tui.Key{Name: "home"})
	view := m.view()
	if !strings.Contains(view, "turn 0") || strings.Contains(view, "turn 39") {
		t.Fatalf("home did not go to the head of the transcript:\n%s", view)
	}
	m.key(tui.Key{Name: "end"})
	if view := m.view(); !strings.Contains(view, "turn 39") {
		t.Fatalf("end did not return to the tail:\n%s", view)
	}
}

// TestHistoryRecallsAndRestoresTheDraft pins the line history: up walks back,
// and down past the newest line puts the draft back with its caret.
func TestHistoryRecallsAndRestoresTheDraft(t *testing.T) {
	m := newModel("main")
	m.hist = []string{"one", "two"}
	typeLine(m, "draft")
	m.key(tui.Key{Name: "up"})
	if string(m.prompt) != "two" {
		t.Fatalf("up recalled %q, want two", string(m.prompt))
	}
	m.key(tui.Key{Name: "up"})
	if string(m.prompt) != "one" {
		t.Fatalf("the second up recalled %q, want one", string(m.prompt))
	}
	m.key(tui.Key{Name: "down"})
	m.key(tui.Key{Name: "down"})
	if string(m.prompt) != "draft" || m.caret != len([]rune("draft")) {
		t.Fatalf("down restored %q caret %d, want the draft", string(m.prompt), m.caret)
	}
}

// closingChat is a loop that owns resources: it records that the view closed it.
type closingChat struct {
	fakeChat
	closed int
}

// Close records one release.
func (c *closingChat) Close() { c.closed++ }

// TestSwitchClosesTheOldLoop proves a replaced loop's connections are released.
// An MCP server process would otherwise outlive the session it served.
func TestSwitchClosesTheOldLoop(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("earlier"))
	writeLog(t, dir, "work", userRecord("from work"))
	m := newModel("main")
	m.state = dir
	first, second := &closingChat{}, &closingChat{}
	m.open = func(id string) (opened, error) {
		log, err := sin.OpenSession(dir, id)
		if err != nil {
			return opened{}, err
		}
		if id == "work" {
			return opened{log: log, agent: second}, nil
		}
		return opened{log: log, agent: first}, nil
	}
	firstOpen, err := m.open("main")
	if err != nil {
		t.Fatal(err)
	}
	m.sessionOpened(firstOpen)
	m.session = "main"
	// The opened log is closed by the switch, and the new one by the test.
	m.switchSession("work")
	if first.closed != 1 {
		t.Errorf("the old loop closed %d times, want 1", first.closed)
	}
	if second.closed != 0 {
		t.Errorf("the live loop was closed %d times, want 0", second.closed)
	}
	if m.agent != second {
		t.Error("the view did not move to the new loop")
	}
	if m.log != nil {
		_ = m.log.Close()
	}
}

// TestSlashCommands pins the text commands: /new names a session, /session
// moves to one or lists them, and /timeline opens the timetable.
func TestSlashCommands(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("earlier"))
	writeLog(t, dir, "work", userRecord("from work"))
	m := newModel("main")
	m.state = dir
	m.open = func(id string) (opened, error) {
		log, err := sin.OpenSession(dir, id)
		if err != nil {
			return opened{}, err
		}
		return opened{log: log, agent: &fakeChat{}}, nil
	}
	t.Cleanup(func() {
		if m.log != nil {
			_ = m.log.Close()
		}
	})

	typeLine(m, "/session work")
	m.key(tui.Key{Name: "enter"})
	if m.session != "work" {
		t.Fatalf("/session work left the model on %q", m.session)
	}
	if len(m.hist) != 1 || m.hist[0] != "from work" {
		t.Fatalf("/session work recalled %v, want the new log's history", m.hist)
	}

	typeLine(m, "/new fresh")
	m.key(tui.Key{Name: "enter"})
	if m.session != "fresh" {
		t.Fatalf("/new fresh left the model on %q", m.session)
	}

	typeLine(m, "/timeline")
	m.key(tui.Key{Name: "enter"})
	if len(m.panel) == 0 || !strings.Contains(m.panel[0], "timetable") {
		t.Fatalf("/timeline opened %v, want the timetable", m.panel)
	}
	if view := m.view(); !strings.Contains(view, "timetable") {
		t.Fatalf("the timetable is not painted:\n%s", view)
	}
	// Any key dismisses the panel, and the key does nothing else.
	m.key(tui.Key{Name: "x"})
	if m.panel != nil {
		t.Fatal("the next key did not dismiss the timetable")
	}
	if string(m.prompt) != "" {
		t.Fatalf("the dismissing key typed %q", string(m.prompt))
	}
}

// TestRunRefusesAPathLikeSession pins the front door's id rule: the id is a file
// name under the state directory, so a path is refused before it is opened.
func TestRunRefusesAPathLikeSession(t *testing.T) {
	var errOut bytes.Buffer
	code := Run(t.Context(), Options{
		Once:    true,
		Session: "../escape",
		Out:     io.Discard,
		ErrOut:  &errOut,
	})
	if code != 1 {
		t.Fatalf("a path-like session left %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "bad session name") {
		t.Fatalf("the refusal reads %q", errOut.String())
	}
}

// TestSessionCommandListsSessions pins the no-argument form: it opens the
// resume picker on this workspace's logs, names the current one, and shows the
// line that opened each.
func TestSessionCommandListsSessions(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("one"))
	writeLog(t, dir, "work", userRecord("two"))
	m := newModel("main")
	m.state = dir
	typeLine(m, "/session")
	m.key(tui.Key{Name: "enter"})
	if !m.resumeOpen {
		t.Fatal("/session opened no picker")
	}
	if len(m.resume) != 2 {
		t.Fatalf("the picker holds %d rows, want 2", len(m.resume))
	}
	seen := map[string]bool{}
	for _, p := range m.resume {
		seen[p.id] = true
		if p.line == "" {
			t.Errorf("session %q shows no opening line", p.id)
		}
		if p.id == "main" && !p.current {
			t.Errorf("the current log is not marked: %+v", p)
		}
	}
	if !seen["main"] || !seen["work"] {
		t.Fatalf("the picker lists %v, want both logs", seen)
	}
}

// TestQuitAndEscape pins the two exits: ctrl+c is the quit key, and q is a rune
// the prompt takes.
func TestQuitAndEscape(t *testing.T) {
	m := newModel("main")
	if cmds := m.key(tui.Key{Name: "ctrl+c"}); len(cmds) != 1 || !cmds[0].Quit {
		t.Fatalf("ctrl+c asked for %+v, want one quit", cmds)
	}
	typeLine(m, "q")
	if string(m.prompt) != "q" {
		t.Fatalf("q was not typed: %q", string(m.prompt))
	}
	m.key(tui.Key{Name: "esc"})
	if len(m.prompt) != 0 || m.caret != 0 {
		t.Fatalf("esc left %q caret %d, want an empty line", string(m.prompt), m.caret)
	}
}

// TestCtrlWDeletesTheWordBeforeTheCaret pins the readline rule: the run of
// space before the caret goes, then the run of non-space before that, and the
// caret stops where the deleted text began.
func TestCtrlWDeletesTheWordBeforeTheCaret(t *testing.T) {
	cases := []struct {
		name      string
		line      string
		caret     int
		want      string
		wantCaret int
	}{
		{"end of the line", "one two three", 13, "one two ", 8},
		{"inside a word", "a bcd", 4, "a d", 2},
		{"the head of the line", "abc", 0, "abc", 0},
		{"a trailing space", "one two   ", 10, "one ", 4},
		{"a line of only spaces", "   ", 3, "", 0},
		{"a wide rune before the caret", "ab \u540d\u524d", 5, "ab ", 3},
		{"an ideographic space", "ab\u3000cd", 4, "ab\u3000d", 3},
		{"across a newline", "one\ntwo", 4, "two", 0},
		{"stops at a newline", "one\ntwo", 7, "one\n", 4},
	}
	for _, c := range cases {
		m := newModel("main")
		m.setInput(c.line, c.caret)
		m.key(tui.Key{Name: "ctrl+w"})
		if got := string(m.prompt); got != c.want {
			t.Errorf("%s: the line is %q, want %q", c.name, got, c.want)
		}
		if m.caret != c.wantCaret {
			t.Errorf("%s: the caret is at %d, want %d", c.name, m.caret, c.wantCaret)
		}
	}
	// A delete at the head touches nothing, and the line keeps its rows.
	m := newModel("main")
	m.cols, m.rows = 40, 12
	m.setInput(strings.Repeat("x", 8), 0)
	m.key(tui.Key{Name: "ctrl+w"})
	if got := string(m.prompt); got != strings.Repeat("x", 8) {
		t.Fatalf("a delete at the head changed the line to %q", got)
	}
	if m.caret != 0 {
		t.Fatalf("a delete at the head moved the caret to %d", m.caret)
	}
}

// TestCtrlWShrinksThePromptBlock pins the wrapped block's follow: a delete that
// drops a wrap takes the block down a row, and the caret stays inside it.
func TestCtrlWShrinksThePromptBlock(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 40, 12
	room := m.promptRoom(m.layoutOf().width)
	// One cell past the last full row, so the word's delete drops the wrap.
	line := strings.Repeat("x", room-4) + " word"
	typeLine(m, line)
	if got := m.layoutOf().promptRows; got != 2 {
		t.Fatalf("the block is %d rows before the delete, want two", got)
	}
	caretInBlock(t, m)

	m.key(tui.Key{Name: "ctrl+w"})
	want := strings.Repeat("x", room-4) + " "
	if got := string(m.prompt); got != want {
		t.Fatalf("the delete left %q, want %q", got, want)
	}
	// The delete began after the space that separated the word from the line,
	// so the space stays and the caret sits behind it.
	wantCaret := room - 3
	if m.caret != wantCaret {
		t.Fatalf("the caret is at %d, want %d", m.caret, wantCaret)
	}
	l := m.layoutOf()
	if l.promptRows != 1 {
		t.Fatalf("the block is %d rows after the delete, want one", l.promptRows)
	}
	row, col := caretInBlock(t, m)
	if row != l.prompt || col != l.margin+wantCaret {
		t.Fatalf("the caret is at (%d,%d), want the block's only row at column %d", row, col, l.margin+wantCaret)
	}
	frameIsWholeRows(t, m)
}

// TestRunPrintsOneFrame pins the synchronous path: a pipe gets the plain frame
// at the requested size, with no key and no network.
func TestRunPrintsOneFrame(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("OPENROUTER_API_KEY", "test")
	pinPruneStamp(t)
	var buf bytes.Buffer
	code := Run(t.Context(), Options{Once: true, Width: 60, Height: 20, Session: "work", Out: &buf})
	if code != 0 {
		t.Fatalf("Run returned %d", code)
	}
	view := buf.String()
	lines := strings.Split(strings.TrimSuffix(view, "\n"), "\n")
	if len(lines) != 20 {
		t.Fatalf("%d rows, want 20", len(lines))
	}
	for i, line := range lines {
		if got := cells.Cells(line); got != 60 {
			t.Errorf("row %d is %d cells, want 60", i, got)
		}
	}
	// The header names the workspace and the model, never the session. The
	// check is on the session's own run, not a substring of the row: a checkout
	// called sin-* or work legitimately paints that word.
	if headerNamesSession(view, "work") {
		t.Errorf("frame names the session:\n%s", view)
	}
}

// headerNamesSession reports whether a painted frame's header names id as the
// session. The header carries the workspace's base name and the model, so a
// substring search for the id or for "sin" trips on a checkout legitimately
// named sin-* or a model whose vendor is main.
//
// The header's shape is the whole check: the row is `<workspace> · <model>`,
// with the model's short name last. A session id is not painted at all, so the
// absence is read off the row's own shape rather than by looking for a word that
// may legally be a directory or a vendor. Anything between the name and the
// model would be the session this checks for.
func headerNamesSession(frame, id string) bool {
	if id == "" {
		return false
	}
	header := ""
	for _, line := range strings.Split(frame, "\n") {
		if row := strings.TrimSpace(line); row != "" {
			header = row
			break
		}
	}
	if header == "" {
		return false
	}
	runs := strings.Split(header, "·")
	if len(runs) <= 2 {
		// The shape is `<name> · <model>`, or the model alone. No room for a
		// session, so none is painted.
		return false
	}
	for _, run := range runs[1 : len(runs)-1] {
		if strings.TrimSpace(run) == id {
			return true
		}
	}
	return false
}

// TestHeaderNamesSessionSeesOnlyASession pins the helper the absence checks use.
// The header is `<workspace> · <model>`, so a checkout named sin-* or a model
// whose vendor is main must not read as a session, and a row that really does
// carry one must be caught. Without this, the three absence checks could pass by
// the helper returning false for everything.
func TestHeaderNamesSessionSeesOnlyASession(t *testing.T) {
	for _, tc := range []struct {
		frame string
		want  bool
	}{
		{" dm · model\n", false},
		{" sin · main\n", false},
		{" work · main\n", false},
		{" model\n", false},
		{"\n\n dm · model\n", false},
		{" dm · work · model\n", true},
		{" sin · work · model\n", true},
	} {
		if got := headerNamesSession(tc.frame, "work"); got != tc.want {
			t.Errorf("headerNamesSession(%q) = %v, want %v", tc.frame, got, tc.want)
		}
	}
	// And a real frame from a real model names no session.
	m := modelFor(t, fakeLog(t, "work", userRecord("go")), 80, 20)
	m.workspace = "/home/b/Code/sin"
	if headerNamesSession(m.view(), "work") {
		t.Fatalf("a checkout named sin trips the check:\n%s", m.view())
	}
}

// TestSessionListSortsByModTime pins the order: newest file first, even when
// the rendered rows would sort the other way across a year boundary.
func TestSessionListSortsByModTime(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "older", userRecord("x"))
	writeLog(t, dir, "newer", userRecord("y"))
	older := time.Date(2025, 12, 31, 23, 0, 0, 0, time.UTC)
	newer := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(dir, "older.jsonl"), older, older); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(dir, "newer.jsonl"), newer, newer); err != nil {
		t.Fatal(err)
	}
	picks := sessionPicks(dir, "older")
	if len(picks) != 2 {
		t.Fatalf("the list holds %d rows, want 2", len(picks))
	}
	if picks[0].id != "newer" {
		t.Fatalf("the list starts with %q, want the newer file", picks[0].id)
	}
	if !picks[1].current {
		t.Fatalf("the current log is not marked: %+v", picks[1])
	}
}

// loggingChat is the turn a race test drives: it appends to the session log the
// way a real turn does, while the view paints.
type loggingChat struct {
	log     *sin.Session
	chunks  int
	started chan struct{}
}

func (f *loggingChat) TurnTyped(ctx context.Context, _, _ string, _ []string) error {
	if f.started != nil {
		close(f.started)
	}
	for i := 0; i < f.chunks; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := f.log.Note("tick", fmt.Sprintf("chunk %d", i)); err != nil {
			return err
		}
		time.Sleep(300 * time.Microsecond)
	}
	return nil
}

// TestTurnAndPaintShareTheLog drives a turn and paints at the same time. Under
// -race this is the view's read against the turn's write, through the log's
// snapshot.
func TestTurnAndPaintShareTheLog(t *testing.T) {
	log := fakeLog(t, "main", userRecord("go"))
	m := modelFor(t, log, 80, 24)
	m.stream = &streamBuffer{}
	fake := &loggingChat{log: log, chunks: 40, started: make(chan struct{})}
	m.agent = fake
	typeLine(m, "go")
	cmds := m.key(tui.Key{Name: "enter"})
	done := make(chan any, 1)
	go func() { done <- cmds[0].Read() }()
	<-fake.started
	for i := 0; i < 40; i++ {
		if err := m.paint(io.Discard); err != nil {
			t.Fatal(err)
		}
		m.tick()
		time.Sleep(100 * time.Microsecond)
	}
	m.apply(<-done)
	if got := log.Records(); got != 41 {
		t.Fatalf("the log holds %d records, want the turn's 40 and the user line", got)
	}
}

// TestShutdownJoinsTheTurn pins the end of the program: shutdown cancels the
// turn and waits for its goroutine, so the log is closed after the last write.
func TestShutdownJoinsTheTurn(t *testing.T) {
	m := newModel("main")
	fake := &fakeChat{block: true, started: make(chan struct{})}
	m.agent = fake
	typeLine(m, "long job")
	cmds := m.key(tui.Key{Name: "enter"})
	go func() { _ = cmds[0].Read() }()
	<-fake.started

	joined := make(chan struct{})
	go func() {
		m.shutdown()
		close(joined)
	}()
	select {
	case <-joined:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown returned before the turn goroutine")
	}
}

// foldChat is a loop that only records a fold, so a test can prove the command
// reached it.
type foldChat struct {
	fakeChat
	folded int
	err    error
}

func (f *foldChat) Fold(context.Context) error {
	f.folded++
	return f.err
}

// TestFoldRunsOnlyWhenAsked pins the one door a conversation is rewritten by:
// the /fold command runs the loop's fold, and nothing else in the view does.
func TestFoldRunsOnlyWhenAsked(t *testing.T) {
	m := newModel("main")
	loop := &foldChat{}
	m.agent = loop

	typeLine(m, "/fold")
	cmds := m.enter()
	if len(cmds) != 1 {
		t.Fatalf("enter returned %d commands, want the one fold", len(cmds))
	}
	if !m.busy || m.label != "folding" {
		t.Fatalf("busy, label = %v, %q, want the fold in flight", m.busy, m.label)
	}
	m.apply(cmds[0].Read())
	if loop.folded != 1 {
		t.Fatalf("the loop folded %d times, want once", loop.folded)
	}
	if m.busy || m.label != "" {
		t.Fatalf("busy, label = %v, %q, want the fold settled", m.busy, m.label)
	}
}

// TestFoldFailureIsANotice proves a fold that fails says so in the footer and
// leaves the session usable.
func TestFoldFailureIsANotice(t *testing.T) {
	m := newModel("main")
	m.agent = &foldChat{err: errors.New("no summary model")}

	typeLine(m, "/fold")
	cmds := m.enter()
	m.apply(cmds[0].Read())
	if !m.noticeErr || !strings.Contains(m.notice, "no summary model") {
		t.Fatalf("notice = %q (%v), want the fold's failure", m.notice, m.noticeErr)
	}
	if m.busy {
		t.Fatal("the failed fold left the session busy")
	}
}

// TestSessionHooksFireOnEveryDoor proves the seam: a run registers behaviour for
// a session's start and end, and every door fires it. The first open and the
// switch both fire, and the release runs once per close, so a behaviour needs no
// call site of its own.
func TestSessionHooksFireOnEveryDoor(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("earlier"))
	writeLog(t, dir, "work", userRecord("from work"))
	m := newModel("main")
	m.state = dir

	releases := 0
	var openedSessions, closedSessions []string
	m.onOpen(func(s *sin.Session) { openedSessions = append(openedSessions, s.ID()) })
	m.onClose(func(s *sin.Session) { closedSessions = append(closedSessions, s.ID()) })
	m.open = func(id string) (opened, error) {
		log, err := sin.OpenSession(dir, id)
		if err != nil {
			return opened{}, err
		}
		return opened{log: log, agent: &fakeChat{}, release: func() { releases++ }}, nil
	}

	first, err := m.open("main")
	if err != nil {
		t.Fatal(err)
	}
	m.sessionOpened(first)
	m.session = "main"
	m.switchSession("work")
	t.Cleanup(func() { m.sessionClosed() })

	if got := strings.Join(openedSessions, ","); got != "main,work" {
		t.Fatalf("opened %q, want main then work", got)
	}
	if got := strings.Join(closedSessions, ","); got != "main" {
		t.Fatalf("closed %q, want only the session the switch left", got)
	}
	if releases != 1 {
		t.Fatalf("releases = %d, want one for the session the switch left", releases)
	}
	if m.log == nil || m.log.ID() != "work" || m.session != "work" {
		t.Fatalf("the view stands on %q of session %q, want work", m.session, m.log.ID())
	}
}

// TestClosingTwiceIsSafe proves every close path calls the seam once and a
// second call does nothing: the exit after a switch must not release twice.
func TestClosingTwiceIsSafe(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("one"))
	m := newModel("main")
	m.state = dir
	releases := 0
	m.open = func(id string) (opened, error) {
		log, err := sin.OpenSession(dir, id)
		if err != nil {
			return opened{}, err
		}
		return opened{log: log, agent: &fakeChat{}, release: func() { releases++ }}, nil
	}
	first, err := m.open("main")
	if err != nil {
		t.Fatal(err)
	}
	m.sessionOpened(first)
	m.sessionClosed()
	m.sessionClosed()
	if releases != 1 {
		t.Fatalf("releases = %d, want one", releases)
	}
	if m.log != nil || m.agent != nil {
		t.Fatal("a closed model still holds a session")
	}
}
