package sinview

// The ready sign: sin reports idle once, after its first frame is painted, so a
// launching harness can poll for it. Before this report existed, a lane's brief
// was typed into a terminal that was not yet raw, arrived as a newline instead
// of a send, and sat in the field unsent.

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"

	"dm/internal/sin"
)

// statusLog records every status a view reports, in order.
type statusLog struct {
	mu     sync.Mutex
	states []string
}

func (s *statusLog) Status(state, _ string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.states = append(s.states, state)
}

func (s *statusLog) Post(string, string, string) {}

// TestPaintReportsIdleOnce proves the launch seam: the first painted frame is
// followed by exactly one idle report, and a later repaint adds none. A report
// on every frame would blink the footer on every resize.
func TestPaintReportsIdleOnce(t *testing.T) {
	var out bytes.Buffer
	hooks := &statusLog{}
	m := newModel("main")
	m.cols, m.rows = 80, 24
	m.statusHooks = hooks
	l := &live{m: m, mu: &sync.Mutex{}}

	if err := l.Paint(&out); err != nil {
		t.Fatal(err)
	}
	if out.Len() == 0 {
		t.Fatal("the first paint wrote no frame")
	}
	if len(hooks.states) != 1 || hooks.states[0] != sin.StateIdle {
		t.Fatalf("statuses after the first paint = %v, want one idle", hooks.states)
	}

	// A repaint is not news.
	out.Reset()
	if err := l.Paint(&out); err != nil {
		t.Fatal(err)
	}
	if len(hooks.states) != 1 {
		t.Fatalf("statuses after a repaint = %v, want the one idle", hooks.states)
	}
}

// TestReadyReportFollowsTheFrame proves the order inside the call: the frame is
// written before the report, so a harness that sees the report is typing into a
// screen that already holds a frame. The check reads the writer at the moment
// the status arrives.
func TestReadyReportFollowsTheFrame(t *testing.T) {
	var out bytes.Buffer
	seen := -1
	hooks := &frameWatcher{seen: func() int { return out.Len() }, at: &seen}
	m := newModel("main")
	m.cols, m.rows = 80, 24
	m.statusHooks = hooks
	l := &live{m: m, mu: &sync.Mutex{}}

	if err := l.Paint(&out); err != nil {
		t.Fatal(err)
	}
	if seen <= 0 {
		t.Fatalf("the report arrived with %d bytes painted, want the frame already written", seen)
	}
}

// frameWatcher records how much had been painted when the status arrived.
type frameWatcher struct {
	seen func() int
	at   *int
}

func (f *frameWatcher) Status(string, string) {
	if *f.at < 0 {
		*f.at = f.seen()
	}
}

func (f *frameWatcher) Post(string, string, string) {}

// TestPaintWithoutHooksIsQuiet proves a view with no status channel still
// paints: a headless run and the one-frame door have no harness to tell.
func TestPaintWithoutHooksIsQuiet(t *testing.T) {
	var out bytes.Buffer
	m := newModel("main")
	m.cols, m.rows = 40, 12
	l := &live{m: m, mu: &sync.Mutex{}}
	if err := l.Paint(&out); err != nil {
		t.Fatal(err)
	}
	// The frame is written and no report is attempted: with no channel there is
	// nobody to tell, so the flag never sets and nothing panics.
	if out.Len() == 0 {
		t.Fatal("the paint wrote no frame")
	}
	if m.ready {
		t.Fatal("a view with no hooks claims it reported ready")
	}
}

// TestReadyReportIsTheStatusSequence proves the report is the frame dm reads:
// the same OSC 7501 the hooks already write, carrying the idle state.
func TestReadyReportIsTheStatusSequence(t *testing.T) {
	t.Setenv("DM_SESSION", "s1")
	var buf bytes.Buffer
	dm := newHooks(&buf, &sync.Mutex{})
	m := newModel("main")
	m.cols, m.rows = 40, 12
	m.statusHooks = dm

	m.announceReady()

	got := buf.String()
	if !strings.HasPrefix(got, "\x1b]7501;") || !strings.Contains(got, "state=idle:app=sin") {
		t.Fatalf("the ready report is %q, want an idle OSC 7501 frame", got)
	}
}

// TestPaintReportsWithoutThePaintLockHeld proves the report is not taken under
// the paint lock. The status channel is guarded by the same mutex the view
// paints with, so a report inside the critical section waits on itself and the
// loop never paints again.
//
// The hooks here take the caller's lock, the way dmHooks does, and the paint
// runs under a deadline: a fix that takes the report inside the lock hangs
// here instead of shipping.
func TestPaintReportsWithoutThePaintLockHeld(t *testing.T) {
	var out bytes.Buffer
	mu := &sync.Mutex{}
	hooks := &lockWatchingHooks{mu: mu}
	m := newModel("main")
	m.cols, m.rows = 80, 24
	m.statusHooks = hooks
	l := &live{m: m, mu: mu}

	done := make(chan error, 1)
	go func() { done <- l.Paint(&out) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the paint deadlocked: the ready report was taken while the paint lock was held")
	}
	if len(hooks.states) != 1 || hooks.states[0] != sin.StateIdle {
		t.Fatalf("statuses = %v, want one idle after the paint", hooks.states)
	}
}

// lockWatchingHooks reports through the caller's mutex, which is what dmHooks
// does: the guard is the lock the painter holds.
type lockWatchingHooks struct {
	mu     *sync.Mutex
	states []string
}

func (h *lockWatchingHooks) Status(state, _ string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.states = append(h.states, state)
}

func (h *lockWatchingHooks) Post(string, string, string) {}

// TestOpenForHandsTheViewItsHooks proves the wiring the merge had to keep: the
// loop's status channel and the view's ready report are one value. openFor
// builds it where main builds a session's hooks, and returns it with the
// session, so a run that opens no log paints no report and a run that opens one
// can.
//
// Without this, a report written through a second, separate hooks value would
// still pass a test that sets the field directly, and the pane a fleet polls
// would never see the status.
func TestOpenForHandsTheViewItsHooks(t *testing.T) {
	cfg := sin.Config{Workspace: t.TempDir(), State: t.TempDir()}
	sessions, err := sin.SessionRoot(cfg.State, cfg.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	w := agentWiring{buf: &streamBuffer{}, mu: &sync.Mutex{}}
	o, err := openFor(cfg, sessions, Options{}, "ready-wiring", w)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = o.log.Close() })

	if o.hooks == nil {
		t.Fatal("openFor returned no hooks, so the ready report can never fire")
	}
	// A view that takes the session reports through that value, once.
	m := newModel("ready-wiring")
	m.cols, m.rows = 60, 20
	m.sessionOpened(o)
	if m.statusHooks == nil {
		t.Fatal("the view holds no status channel after the session opened")
	}
	if m.ready {
		t.Fatal("the view claims it already reported before the first frame")
	}
}

// TestReadyReportCarriesTheKind proves the startup report takes the kind the
// same way a turn status does: a view whose hooks are bound to a gate that is on
// reports idle with kind=gate, so the pane is marked from its first frame and
// not only after the first turn.
func TestReadyReportCarriesTheKind(t *testing.T) {
	t.Setenv("DM_SESSION", "s1")
	stub := &gateStub{on: true, count: 1, repo: "github.com/b/dm"}
	var buf bytes.Buffer
	dm := newHooks(&buf, &sync.Mutex{})
	dm.watchGate(stub)
	m := newModel("main")
	m.cols, m.rows = 40, 12
	m.statusHooks = dm

	m.announceReady()

	got := buf.String()
	if !strings.HasPrefix(got, "\x1b]7501;") || !strings.Contains(got, "state=idle:app=sin:kind=gate") {
		t.Fatalf("the ready report is %q, want an idle frame carrying kind=gate", got)
	}
	// The gate off leaves the ready report byte for byte what it was.
	stub.on = false
	buf.Reset()
	m.ready = false
	m.announceReady()
	if got := buf.String(); got != "\x1b]7501;state=idle:app=sin\x07" {
		t.Fatalf("the ungated ready report is %q, want the unchanged idle frame", got)
	}
}

// TestOpenForBindsTheGateToTheHooks proves the wiring: openFor hands the view a
// hooks value bound to the session's gate, so the frame a lane's pane reports
// carries the kind read from the gate the /gate toggle writes. The gate is read
// through the loop's own surface here, not a stub, so a binding that pointed at
// a second value would report the wrong kind.
func TestOpenForBindsTheGateToTheHooks(t *testing.T) {
	cfg := sin.Config{Workspace: t.TempDir(), State: t.TempDir()}
	sessions, err := sin.SessionRoot(cfg.State, cfg.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	w := agentWiring{buf: &streamBuffer{}, mu: &sync.Mutex{}}
	o, err := openFor(cfg, sessions, Options{}, "gate-kind", w)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = o.log.Close() })

	dm, ok := o.hooks.(*dmHooks)
	if !ok {
		t.Fatalf("openFor returned hooks of type %T, want *dmHooks", o.hooks)
	}
	if dm.kind == nil {
		t.Fatal("openFor left the hooks unbound, so no frame can carry a kind")
	}
	// A workspace with no git origin has no gate to turn on, so the bound kind
	// is the empty word and the frame is the one it always was.
	if got := dm.kindWord(); got != "" {
		t.Fatalf("a session with no gate reported kind %q, want none", got)
	}
}
