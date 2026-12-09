package sinview

// The model's tests: the keys, the turn loop and the commands over the session.
// No test here opens a terminal, so the model is the whole subject.

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"dm/internal/cells"
	"dm/internal/sin"
	"dm/internal/tui"
)

// fakeChat is the loop a test sends to: it records the line, and either answers
// at once or blocks until the context is cancelled.
type fakeChat struct {
	input   string
	calls   int
	err     error
	block   bool
	started chan struct{}
}

func (f *fakeChat) Turn(ctx context.Context, input string) error {
	f.calls++
	f.input = input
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

// TestSlashCommands pins the text commands: /new names a session, /session
// moves to one or lists them, and /timeline opens the timetable.
func TestSlashCommands(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("earlier"))
	writeLog(t, dir, "work", userRecord("from work"))
	m := newModel("main")
	m.state = dir
	m.open = func(id string) (*sin.Session, chat, error) {
		log, err := sin.OpenSession(dir, id)
		if err != nil {
			return nil, nil, err
		}
		return log, &fakeChat{}, nil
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

// TestSessionCommandListsSessions pins the no-argument form: it lists the logs
// in the state directory and names the current one.
func TestSessionCommandListsSessions(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("one"))
	writeLog(t, dir, "work", userRecord("two"))
	m := newModel("main")
	m.state = dir
	typeLine(m, "/session")
	m.key(tui.Key{Name: "enter"})
	if len(m.panel) == 0 {
		t.Fatal("/session listed nothing")
	}
	list := strings.Join(m.panel, "\n")
	for _, want := range []string{"main", "work", "current"} {
		if !strings.Contains(list, want) {
			t.Errorf("the session list is missing %q:\n%s", want, list)
		}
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

// TestRunPrintsOneFrame pins the synchronous path: a pipe gets the plain frame
// at the requested size, with no key and no network.
func TestRunPrintsOneFrame(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("OPENROUTER_API_KEY", "test")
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
	if !strings.Contains(view, "sin · work · ") {
		t.Errorf("frame does not name the session:\n%s", view)
	}
}
