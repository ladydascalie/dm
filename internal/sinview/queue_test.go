package sinview

// The steering keys: enter while a turn runs puts the line in the turn's queue,
// alt+enter follows up, alt+up takes everything back, and a loop with no queue
// door falls back to the busy notice instead of losing the line.

import (
	"context"
	"strings"
	"testing"

	"dm/internal/sin"
	"dm/internal/tui"
)

// queueChat is a loop with both doors and a queue the test can read: the same
// four methods *sin.Agent has, without a session behind them.
type queueChat struct {
	fakeChat
	steers  []string
	follows []string
	held    []sin.QueuedLine
	taken   int
}

func (q *queueChat) Steer(input string) {
	q.steers = append(q.steers, input)
	q.held = append(q.held, sin.QueuedLine{Kind: "steer", Input: input})
}

func (q *queueChat) FollowUp(input string) {
	q.follows = append(q.follows, input)
	q.held = append(q.held, sin.QueuedLine{Kind: "follow-up", Input: input})
}

func (q *queueChat) Queued() []sin.QueuedLine {
	return append([]sin.QueuedLine(nil), q.held...)
}

func (q *queueChat) Take() []sin.QueuedLine {
	q.taken++
	out := q.held
	q.held = nil
	return out
}

// busyModel is a model with a turn in flight over the loop the test supplies.
func busyModel(t *testing.T, agent chat) *model {
	t.Helper()
	m := newModel("main")
	m.cols, m.rows = 80, 24
	m.agent = agent
	m.busy = true
	m.cancel = func(error) {}
	return m
}

// routePromptChat is the loop the read commands need: a queue, a prompt and a
// router. The three read commands that answer from the frame or the session
// each ask for one of these, and a test proves they run mid-turn.
type routePromptChat struct {
	*queueChat
	prompts sin.Prompts
	table   sin.RouteTable
}

func (r *routePromptChat) Prompts() sin.Prompts { return r.prompts }

func (r *routePromptChat) Route(context.Context) sin.RouteTable { return r.table }

func (r *routePromptChat) Reroute(context.Context) sin.RouteTable { return r.table }

func (r *routePromptChat) SetRouteFloor(int) error { return nil }

func (r *routePromptChat) RouteFloor() int { return r.table.Floor }

// readLoop is the loop the read commands need: a queue, a prompt and a router
// behind one value, so each read command finds what it asks for.
func readLoop(queue *queueChat) *routePromptChat {
	prompts := sin.Prompts{Base: "SIN: a thin chat loop over OpenRouter.", Fold: "summarise"}
	prompts.System = prompts.Base
	return &routePromptChat{
		queueChat: queue,
		prompts:   prompts,
		table:     sin.RouteTable{Model: "test/model", Floor: sin.RouteFloorDefault},
	}
}

// TestEnterSteersWhileBusy proves the steer door: enter while a turn runs hands
// the line to the loop's steer queue, clears the field, and reports it queued.
// It asks for no read, because the turn is already running.
func TestEnterSteersWhileBusy(t *testing.T) {
	fake := &queueChat{}
	m := busyModel(t, fake)
	typeLine(m, "check the tests first")

	cmds := m.key(tui.Key{Name: "enter"})
	if len(cmds) != 0 {
		t.Fatalf("a steer asked for %+v, want no read: the turn is running", cmds)
	}
	if len(fake.steers) != 1 || fake.steers[0] != "check the tests first" {
		t.Fatalf("the steer queue holds %q", fake.steers)
	}
	if len(fake.follows) != 0 {
		t.Fatalf("enter queued a follow-up: %q", fake.follows)
	}
	if string(m.prompt) != "" || m.caret != 0 {
		t.Fatalf("the field still holds %q caret %d", string(m.prompt), m.caret)
	}
	if m.noticeErr || !strings.Contains(m.notice, "queued") {
		t.Fatalf("the notice is %q (err %v), want a queued mark", m.notice, m.noticeErr)
	}
	// The view holds the line so the paint can show it.
	if len(m.queued) != 1 || m.queued[0].Input != "check the tests first" || m.queued[0].Kind != "steer" {
		t.Fatalf("the view holds %+v, want the steer", m.queued)
	}
	if fake.calls != 0 {
		t.Fatalf("a steer started a turn: %d calls", fake.calls)
	}
}

// TestAltEnterFollowsUp proves the other door: alt+enter queues the line as a
// follow-up, and the two kinds stay apart.
func TestAltEnterFollowsUp(t *testing.T) {
	fake := &queueChat{}
	m := busyModel(t, fake)
	typeLine(m, "and then the report")

	if cmds := m.key(tui.Key{Name: "alt+enter"}); len(cmds) != 0 {
		t.Fatalf("a follow-up asked for %+v, want no read", cmds)
	}
	if len(fake.follows) != 1 || fake.follows[0] != "and then the report" {
		t.Fatalf("the follow-up queue holds %q", fake.follows)
	}
	if len(fake.steers) != 0 {
		t.Fatalf("alt+enter queued a steer: %q", fake.steers)
	}
	if string(m.prompt) != "" {
		t.Fatalf("the field still holds %q", string(m.prompt))
	}
	if len(m.queued) != 1 || m.queued[0].Kind != "follow-up" {
		t.Fatalf("the view holds %+v, want a follow-up", m.queued)
	}
}

// TestAltUpRestoresEveryQueuedLine proves dequeue: both queues come back to the
// field, oldest first, joined by a newline, with the field's own text kept
// after them, and the loop's queue is emptied so nothing is delivered twice.
func TestAltUpRestoresEveryQueuedLine(t *testing.T) {
	fake := &queueChat{}
	m := busyModel(t, fake)

	typeLine(m, "first")
	m.key(tui.Key{Name: "enter"})
	typeLine(m, "second")
	m.key(tui.Key{Name: "alt+enter"})
	typeLine(m, "half a thought")

	m.key(tui.Key{Name: "alt+up"})

	if got, want := string(m.prompt), "first\nsecond\nhalf a thought"; got != want {
		t.Fatalf("the field holds %q, want %q", got, want)
	}
	if m.caret != len([]rune(m.prompt)) {
		t.Fatalf("the caret is at %d, want the end of %d", m.caret, len(m.prompt))
	}
	if fake.taken != 1 {
		t.Fatalf("alt+up took the queue %d times, want once", fake.taken)
	}
	if held := fake.Queued(); len(held) != 0 {
		t.Fatalf("the loop still holds %+v, want an empty queue", held)
	}
	if len(m.queued) != 0 {
		t.Fatalf("the view still holds %+v", m.queued)
	}
	if m.noticeErr || !strings.Contains(m.notice, "restored 2") {
		t.Fatalf("the notice is %q (err %v), want two restored", m.notice, m.noticeErr)
	}
}

// TestAltUpWithNoQueueSaysSo proves the empty case: no field change and a
// notice that says there was nothing to restore.
func TestAltUpWithNoQueueSaysSo(t *testing.T) {
	fake := &queueChat{}
	m := busyModel(t, fake)
	typeLine(m, "still typing")

	m.key(tui.Key{Name: "alt+up"})

	if got := string(m.prompt); got != "still typing" {
		t.Fatalf("an empty dequeue changed the field to %q", got)
	}
	if !strings.Contains(m.notice, "no queued messages") {
		t.Fatalf("the notice is %q, want it to say the queue was empty", m.notice)
	}
}

// TestSlashCommandStillRefusesWhileBusy proves the refusal stays where it
// protects something: a command that writes to the session waits for the turn,
// because the turn owns the log and the loop the command would change.
func TestSlashCommandStillRefusesWhileBusy(t *testing.T) {
	for _, line := range []string{"/fold", "/model", "/reroute", "/route-floor 1m", "/new other"} {
		t.Run(line, func(t *testing.T) {
			fake := &queueChat{}
			m := busyModel(t, fake)
			m.state = t.TempDir()
			typeLine(m, line)

			if cmds := m.key(tui.Key{Name: "enter"}); len(cmds) != 0 {
				t.Fatalf("a busy slash command asked for %+v", cmds)
			}
			if len(fake.steers) != 0 || len(fake.follows) != 0 {
				t.Fatalf("a slash command was queued: steers %q follows %q", fake.steers, fake.follows)
			}
			if !m.noticeErr || !strings.Contains(m.notice, "busy") {
				t.Fatalf("the notice is %q (err %v), want the busy refusal", m.notice, m.noticeErr)
			}
			if got := string(m.prompt); got != line {
				t.Fatalf("the refused command left the field holding %q", got)
			}
		})
	}
}

// TestReadCommandRunsWhileBusy proves the read commands reach the frame while a
// turn runs. Each one asks the session for what it already holds, so waiting
// for the turn buys nothing: the operator reads the keys, the timetable or the
// host table mid-turn.
func TestReadCommandRunsWhileBusy(t *testing.T) {
	for _, line := range []string{"/keybindings", "/timeline", "/system-prompt", "/route"} {
		t.Run(line, func(t *testing.T) {
			log := fakeLog(t, "main", userRecord("go"))
			m := modelFor(t, log, 100, 30)
			m.agent = readLoop(&queueChat{})
			m.busy, m.cancel = true, func(error) {}
			typeLine(m, line)

			m.key(tui.Key{Name: "enter"})

			if m.noticeErr {
				t.Fatalf("%s was refused: %q", line, m.notice)
			}
			if !m.busy {
				t.Fatal("the read command ended the turn in flight")
			}
			if got := string(m.prompt); got != "" {
				t.Fatalf("%s left the field holding %q", line, got)
			}
		})
	}
}

// TestReadCommandOpensItsPanelWhileBusy pins the panel itself, not only the
// absence of a refusal: the operator typed the command to read something, so
// something has to be on the screen.
func TestReadCommandOpensItsPanelWhileBusy(t *testing.T) {
	for _, tc := range []struct {
		line   string
		header string
	}{
		{"/keybindings", "keybindings"},
		{"/timeline", "timetable"},
		{"/system-prompt", "system prompt"},
	} {
		t.Run(tc.line, func(t *testing.T) {
			log := fakeLog(t, "main", userRecord("go"))
			m := modelFor(t, log, 100, 30)
			m.agent = readLoop(&queueChat{})
			m.busy, m.cancel = true, func(error) {}
			typeLine(m, tc.line)

			m.key(tui.Key{Name: "enter"})

			if len(m.panel) == 0 {
				t.Fatalf("%s opened no panel", tc.line)
			}
			if !strings.Contains(m.panel[0], tc.header) {
				t.Fatalf("the %s panel header is %q, want it to name %q", tc.line, m.panel[0], tc.header)
			}
		})
	}
}

// TestReadCommandLeavesTheQueueAlone proves the read path is not the steer
// path: a command that opens a panel queues nothing into the turn, so the
// model never reads the operator's slash line as a message.
func TestReadCommandLeavesTheQueueAlone(t *testing.T) {
	fake := &queueChat{}
	m := busyModel(t, fake)
	m.agent = readLoop(fake)
	typeLine(m, "/keybindings")

	m.key(tui.Key{Name: "enter"})

	if len(fake.steers) != 0 || len(fake.follows) != 0 {
		t.Fatalf("a read command was queued: steers %q follows %q", fake.steers, fake.follows)
	}
}

// TestReadCommandFromThePickerRunsWhileBusy pins the other door: enter on the
// command list takes the same path the typed line does, so a read command
// picked mid-turn reads, and the loop's queue stays empty.
func TestReadCommandFromThePickerRunsWhileBusy(t *testing.T) {
	fake := &queueChat{}
	m := busyModel(t, fake)
	m.agent = readLoop(fake)

	m.setInput("/keybindings", len([]rune("/keybindings")))
	rows := m.settlePick()
	if len(rows) == 0 || commandTable[rows[0]].Name != "/keybindings" {
		t.Fatalf("the list ranks %v first, want /keybindings", rows)
	}
	m.key(tui.Key{Name: "enter"})

	if m.noticeErr {
		t.Fatalf("the picked read command was refused: %q", m.notice)
	}
	if len(m.panel) == 0 {
		t.Fatal("the picked read command opened no panel")
	}
	if len(fake.steers) != 0 || len(fake.follows) != 0 {
		t.Fatalf("the picked read command was queued: steers %q follows %q", fake.steers, fake.follows)
	}
}

// TestUnknownCommandStillRefusesWhileBusy proves the gate does not become a
// hole: a name the table does not hold is not a read command, so it waits for
// the turn rather than reaching command and writing its notice over a live
// frame.
func TestUnknownCommandStillRefusesWhileBusy(t *testing.T) {
	fake := &queueChat{}
	m := busyModel(t, fake)
	typeLine(m, "/notacommand")

	m.key(tui.Key{Name: "enter"})

	if !m.noticeErr || !strings.Contains(m.notice, "busy") {
		t.Fatalf("the notice is %q (err %v), want the busy refusal", m.notice, m.noticeErr)
	}
}

// TestAltEnterOnACommandLineIsNotAFollowUp proves the second door obeys the
// same rule as the first: alt+enter never hands the model a slash line as text,
// so a read command reads and a write command refuses.
func TestAltEnterOnACommandLineIsNotAFollowUp(t *testing.T) {
	t.Run("read", func(t *testing.T) {
		fake := &queueChat{}
		m := busyModel(t, fake)
		m.agent = readLoop(fake)
		typeLine(m, "/keybindings")

		m.key(tui.Key{Name: "alt+enter"})

		if len(fake.follows) != 0 || len(fake.steers) != 0 {
			t.Fatalf("alt+enter queued a command line: follows %q steers %q", fake.follows, fake.steers)
		}
		if len(m.panel) == 0 {
			t.Fatal("alt+enter on a read command opened no panel")
		}
	})
	t.Run("write", func(t *testing.T) {
		fake := &queueChat{}
		m := busyModel(t, fake)
		typeLine(m, "/fold")

		m.key(tui.Key{Name: "alt+enter"})

		if len(fake.follows) != 0 || len(fake.steers) != 0 {
			t.Fatalf("alt+enter queued a command line: follows %q steers %q", fake.follows, fake.steers)
		}
		if !m.noticeErr || !strings.Contains(m.notice, "busy") {
			t.Fatalf("the notice is %q (err %v), want the busy refusal", m.notice, m.noticeErr)
		}
	})
}

// TestCtrlGStillRefusesWhileBusy proves the editor door keeps its refusal: the
// editor acts on the line the turn does not own, but the turn's own state must
// not be disturbed mid-flight.
func TestCtrlGStillRefusesWhileBusy(t *testing.T) {
	fake := &queueChat{}
	m := busyModel(t, fake)
	typeLine(m, "a line")

	if cmds := m.key(tui.Key{Name: "ctrl+g"}); len(cmds) != 0 {
		t.Fatalf("ctrl+g while busy asked for %+v", cmds)
	}
	if !m.noticeErr || !strings.Contains(m.notice, "busy") {
		t.Fatalf("the notice is %q (err %v), want the busy refusal", m.notice, m.noticeErr)
	}
}

// TestNewAndSessionStillRefuseWhileBusy proves the two session commands keep
// their refusal: they replace the log and the loop the turn is writing to.
func TestNewAndSessionStillRefuseWhileBusy(t *testing.T) {
	for _, line := range []string{"/new", "/session other"} {
		t.Run(line, func(t *testing.T) {
			fake := &queueChat{}
			m := busyModel(t, fake)
			m.session = "main"
			wasOpened := false
			m.open = func(string) (opened, error) {
				wasOpened = true
				return opened{}, nil
			}
			m.setInput(line, len([]rune(line)))
			m.command(line)
			if wasOpened {
				t.Fatalf("%s opened a session while a turn was running", line)
			}
			if !m.noticeErr || !strings.Contains(m.notice, "busy") {
				t.Fatalf("the notice is %q (err %v), want the busy refusal", m.notice, m.noticeErr)
			}
		})
	}
}

// TestALoopWithNoSteerDoorKeepsTheLine proves the fallback: a chat seam that has
// no Steer or FollowUp is not a failure. The view says it is busy and leaves the
// line in the field, so nothing the operator typed is lost.
func TestALoopWithNoSteerDoorKeepsTheLine(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  string
	}{
		{"enter", "enter"},
		{"alt+enter", "alt+enter"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// fakeChat implements TurnTyped alone, which is the seam a test and
			// an older loop supply.
			fake := &fakeChat{}
			m := busyModel(t, fake)
			typeLine(m, "a line worth keeping")

			if cmds := m.key(tui.Key{Name: tc.key}); len(cmds) != 0 {
				t.Fatalf("%s asked for %+v, want no read", tc.key, cmds)
			}
			if got := string(m.prompt); got != "a line worth keeping" {
				t.Fatalf("the fallback lost the line: the field holds %q", got)
			}
			if !m.noticeErr || !strings.Contains(m.notice, "busy") {
				t.Fatalf("the notice is %q (err %v), want the busy notice", m.notice, m.noticeErr)
			}
			if fake.calls != 0 {
				t.Fatalf("the fallback started a turn: %d calls", fake.calls)
			}
		})
	}
}

// TestEnterSendsWhenNoTurnRuns proves the change is scoped to the busy case: an
// idle enter still sends, and never reaches a queue.
func TestEnterSendsWhenNoTurnRuns(t *testing.T) {
	fake := &queueChat{}
	m := newModel("main")
	m.agent = fake
	typeLine(m, "hello")

	cmds := m.key(tui.Key{Name: "enter"})
	if len(cmds) != 1 || cmds[0].Read == nil {
		t.Fatalf("an idle enter asked for %+v, want one read", cmds)
	}
	if len(fake.steers) != 0 || len(fake.follows) != 0 {
		t.Fatalf("an idle enter queued a line: steers %q follows %q", fake.steers, fake.follows)
	}
	m.apply(cmds[0].Read())
	if fake.input != "hello" {
		t.Fatalf("the loop saw %q, want the sent line", fake.input)
	}
}

// TestAnEmptyLineIsNotQueued proves a blank line costs nothing: no queue entry,
// no notice, no cleared field.
func TestAnEmptyLineIsNotQueued(t *testing.T) {
	fake := &queueChat{}
	m := busyModel(t, fake)
	m.setInput("   ", 3)

	if cmds := m.key(tui.Key{Name: "enter"}); len(cmds) != 0 {
		t.Fatalf("a blank steer asked for %+v", cmds)
	}
	if len(fake.steers) != 0 || len(fake.follows) != 0 {
		t.Fatalf("a blank line was queued: steers %q follows %q", fake.steers, fake.follows)
	}
	if got := string(m.prompt); got != "   " {
		t.Fatalf("a blank line left the field holding %q", got)
	}
}

// TestAnImageStaysForTheNextTurn proves a queued line does not swallow the
// attachments: a steer carries text alone, so the image stays on the frame.
func TestAnImageStaysForTheNextTurn(t *testing.T) {
	fake := &queueChat{}
	m := busyModel(t, fake)
	m.images = []string{"/tmp/a.png"}
	typeLine(m, "a line")

	m.key(tui.Key{Name: "enter"})

	if len(fake.steers) != 1 {
		t.Fatalf("the steer queue holds %q", fake.steers)
	}
	if len(m.images) != 1 || m.images[0] != "/tmp/a.png" {
		t.Fatalf("the steer consumed the attachments: %+v", m.images)
	}
}

// TestTickSyncsTheQueue proves the strip drops a steer the loop has already
// delivered: delivery happens mid-turn, so the only frame that can notice is a
// tick, and without it the strip would paint a line the model has read.
func TestTickSyncsTheQueue(t *testing.T) {
	fake := &queueChat{}
	m := busyModel(t, fake)

	typeLine(m, "check the tests first")
	m.key(tui.Key{Name: "enter"})
	if len(m.queued) != 1 {
		t.Fatalf("the view holds %+v, want the steer before delivery", m.queued)
	}

	// The loop delivers mid-turn: the line leaves its queue and the turn runs on.
	fake.held = nil
	m.tick()

	if len(m.queued) != 0 {
		t.Fatalf("the strip still paints %+v, want it empty after the loop read the line", m.queued)
	}
	if !m.busy {
		t.Fatal("the tick ended the turn")
	}
	if fake.taken != 0 {
		t.Fatal("the tick took the queue: only alt+up may do that")
	}
}

// TestApplyTurnSyncsTheQueue proves the view re-reads the queue when a turn
// ends, so a cut-short turn's surviving lines are painted and restorable.
func TestApplyTurnSyncsTheQueue(t *testing.T) {
	fake := &queueChat{held: []sin.QueuedLine{{Kind: "steer", Input: "left behind"}}}
	m := busyModel(t, fake)

	m.apply(turnDone{err: context.Canceled})
	if m.busy {
		t.Fatal("the turn is still busy")
	}
	if len(m.queued) != 1 || m.queued[0].Input != "left behind" {
		t.Fatalf("the view holds %+v, want the surviving line", m.queued)
	}
	if fake.taken != 0 {
		t.Fatal("ending a turn took the queue: only alt+up may do that")
	}
}

// TestAltEnterWithNoTurnSends proves an idle alt+enter is an ordinary send: a
// follow-up needs a turn to be read into, so with none running the line starts
// one instead of waiting in a queue nothing drains.
func TestAltEnterWithNoTurnSends(t *testing.T) {
	fake := &queueChat{}
	m := newModel("main")
	m.agent = fake
	typeLine(m, "a follow-up with no turn")

	cmds := m.key(tui.Key{Name: "alt+enter"})
	if len(cmds) != 1 || cmds[0].Read == nil {
		t.Fatalf("an idle alt+enter asked for %+v, want one read", cmds)
	}
	if len(fake.follows) != 0 || len(fake.steers) != 0 {
		t.Fatalf("an idle alt+enter queued a line: follows %q steers %q", fake.follows, fake.steers)
	}
	m.apply(cmds[0].Read())
	if fake.input != "a follow-up with no turn" {
		t.Fatalf("the loop saw %q, want the sent line", fake.input)
	}
}

// TestAltUpWithNoTakeDoorKeepsTheViewCopy proves the fallback on the other
// door: a loop with Queued but no Take restores the view's copy rather than
// failing, so a test fake and an older loop still lose nothing.
func TestAltUpWithNoTakeDoorKeepsTheViewCopy(t *testing.T) {
	fake := &readOnlyQueue{held: []sin.QueuedLine{{Kind: "steer", Input: "from the loop"}}}
	m := busyModel(t, fake)
	m.queued = fake.held

	m.key(tui.Key{Name: "alt+up"})

	if got, want := string(m.prompt), "from the loop"; got != want {
		t.Fatalf("the field holds %q, want %q", got, want)
	}
	if len(m.queued) != 0 {
		t.Fatalf("the view still holds %+v", m.queued)
	}
	if !strings.Contains(m.notice, "restored 1") {
		t.Fatalf("the notice is %q, want one restored", m.notice)
	}
}

// readOnlyQueue is a loop that reports its queue but cannot hand it back.
type readOnlyQueue struct {
	fakeChat
	held []sin.QueuedLine
}

func (r *readOnlyQueue) Queued() []sin.QueuedLine {
	return append([]sin.QueuedLine(nil), r.held...)
}
