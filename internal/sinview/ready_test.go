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
	m.hooks = hooks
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
	m.hooks = hooks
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
	m.hooks = dm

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
	m.hooks = hooks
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
