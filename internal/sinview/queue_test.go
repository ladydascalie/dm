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
	steers   []string
	follows  []string
	held     []sin.QueuedLine
	taken    int
	steerErr bool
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
	m.cancel = func() {}
	return m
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
// protects something: a command acts on the session the turn owns, so it waits
// rather than being queued into the turn.
func TestSlashCommandStillRefusesWhileBusy(t *testing.T) {
	fake := &queueChat{}
	m := busyModel(t, fake)
	typeLine(m, "/fold")

	if cmds := m.key(tui.Key{Name: "enter"}); len(cmds) != 0 {
		t.Fatalf("a busy slash command asked for %+v", cmds)
	}
	if len(fake.steers) != 0 || len(fake.follows) != 0 {
		t.Fatalf("a slash command was queued: steers %q follows %q", fake.steers, fake.follows)
	}
	if !m.noticeErr || !strings.Contains(m.notice, "busy") {
		t.Fatalf("the notice is %q (err %v), want the busy refusal", m.notice, m.noticeErr)
	}
	if got := string(m.prompt); got != "/fold" {
		t.Fatalf("the refused command left the field holding %q", got)
	}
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
			opened := false
			m.open = func(string) (*sin.Session, chat, error) {
				opened = true
				return nil, nil, nil
			}
			m.setInput(line, len([]rune(line)))
			m.command(line)
			if opened {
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
