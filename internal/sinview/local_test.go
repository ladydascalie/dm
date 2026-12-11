package sinview

// The "!" door: a line the operator types for the shell. These tests pin the
// split at enter, the field it leaves behind, and what a finished command
// settles. What the model reads from the line is sin's own test, because the
// record it reads is sin's.

import (
	"context"
	"errors"
	"strings"
	"testing"

	"dm/internal/tui"
)

// localChat is a loop that records the line a "!" sent and answers with the
// output it was given. The turn it would otherwise run never happens, which is
// the whole claim: a local command costs no round.
type localChat struct {
	fakeChat
	cmdline string
	locals  int
	out     string
	err     error
}

func (l *localChat) Local(_ context.Context, cmdline string) (string, error) {
	l.locals++
	l.cmdline = cmdline
	return l.out, l.err
}

// TestBangRunsInTheShellAndNotTheModel pins the door: a line starting with "!"
// reaches the loop's shell, the model is never asked, and the line is cleared
// and remembered the way a sent line is.
func TestBangRunsInTheShellAndNotTheModel(t *testing.T) {
	m := newModel("main")
	fake := &localChat{out: "a\nb\n"}
	m.agent = fake

	typeLine(m, "!ls -a")
	cmds := m.key(tui.Key{Name: "enter"})
	if len(cmds) != 1 || cmds[0].Read == nil {
		t.Fatalf("enter asked for %+v, want one read", cmds)
	}
	if !m.busy || m.label != "running" {
		t.Fatalf("busy, label = %v, %q, want the command in flight", m.busy, m.label)
	}
	if got := string(m.prompt); got != "" {
		t.Fatalf("the field holds %q, want it cleared", got)
	}

	m.apply(cmds[0].Read())
	if fake.locals != 1 || fake.cmdline != "ls -a" {
		t.Fatalf("the shell saw %q across %d runs, want the line without the !",
			fake.cmdline, fake.locals)
	}
	if fake.calls != 0 {
		t.Fatalf("the model ran %d turns, want none: a ! line is not a question", fake.calls)
	}
	if m.busy || m.label != "" {
		t.Fatalf("busy, label = %v, %q, want the command settled", m.busy, m.label)
	}
	if got := m.hist[len(m.hist)-1]; got != "!ls -a" {
		t.Errorf("history holds %q, want the line as typed", got)
	}
}

// TestBangFailureIsTheFooter pins the failure path: a command that cannot run
// says so in the footer and leaves the session ready for the next line.
func TestBangFailureIsTheFooter(t *testing.T) {
	m := newModel("main")
	fake := &localChat{err: errors.New("no session open")}
	m.agent = fake

	typeLine(m, "!ls")
	cmds := m.key(tui.Key{Name: "enter"})
	m.apply(cmds[0].Read())
	if !m.noticeErr || !strings.Contains(m.notice, "no session open") {
		t.Fatalf("notice = %q (%v), want the command's failure", m.notice, m.noticeErr)
	}
	if m.busy {
		t.Fatal("the failed command left the session busy")
	}
}

// TestBangAloneStaysInTheField proves "!" with nothing after it is not a
// command: the field keeps what the operator typed, so a half-typed line is not
// lost to an empty shell.
func TestBangAloneStaysInTheField(t *testing.T) {
	m := newModel("main")
	fake := &localChat{}
	m.agent = fake

	typeLine(m, "!")
	if cmds := m.key(tui.Key{Name: "enter"}); cmds != nil {
		t.Fatalf("a bare ! asked for %v, want nothing", cmds)
	}
	if fake.locals != 0 || fake.calls != 0 {
		t.Fatalf("a bare ! ran: %d local, %d turns", fake.locals, fake.calls)
	}
	if got := string(m.prompt); got != "!" {
		t.Fatalf("the field holds %q, want the line kept", got)
	}
	if !m.noticeErr {
		t.Error("a bare ! said nothing in the footer")
	}
}

// TestBangWaitsForTheTurn pins the busy rule: a local command runs in the shell
// the turn's own tools use, so it cannot run beside a turn. The line stays in
// the field instead of becoming a steer.
func TestBangWaitsForTheTurn(t *testing.T) {
	m := newModel("main")
	fake := &localChat{}
	m.agent = fake
	m.busy = true

	typeLine(m, "!ls")
	if cmds := m.key(tui.Key{Name: "enter"}); cmds != nil {
		t.Fatalf("a ! line during a turn asked for %v, want nothing", cmds)
	}
	if fake.locals != 0 {
		t.Fatal("a ! line ran while a turn was in flight")
	}
	if got := string(m.prompt); got != "!ls" {
		t.Fatalf("the field holds %q, want the line kept", got)
	}
	if !m.noticeErr || !strings.Contains(m.notice, "busy") {
		t.Fatalf("notice = %q (%v), want the busy refusal", m.notice, m.noticeErr)
	}
}

// TestBangWithoutAShellSaysSo proves the interface seam: a loop that cannot run
// a command refuses in the footer rather than dropping the line.
func TestBangWithoutAShellSaysSo(t *testing.T) {
	m := newModel("main")
	fake := &fakeChat{}
	m.agent = fake

	typeLine(m, "!ls")
	if cmds := m.key(tui.Key{Name: "enter"}); cmds != nil {
		t.Fatalf("a ! line on a loop with no shell asked for %v, want nothing", cmds)
	}
	if fake.calls != 0 {
		t.Fatal("a ! line reached the model")
	}
	if !m.noticeErr || !strings.Contains(m.notice, "cannot run commands") {
		t.Fatalf("notice = %q (%v), want the seam named", m.notice, m.noticeErr)
	}
}
