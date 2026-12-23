package client

import (
	"bytes"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"dm/internal/layout"
	"dm/internal/testutil"
	"dm/internal/theme"
	"dm/internal/transport"
	"dm/internal/vt"
	"dm/internal/wire"
)

// panClock is a synthetic clock: the ease reads it, and the test advances it by
// hand, so the arithmetic is pinned with no sleep and no wall clock.
type panClock struct{ now time.Time }

// motionTUI is a scroll mode client whose frames land in a buffer, ready for a
// synthetic clock. The five columns are drawn and flushed, so a frame carries
// the content the pan moves.
func motionTUI(t *testing.T) (*tui, *pacer, *frameSink, *bytes.Buffer, *panClock) {
	t.Helper()
	snap := scrollSnap(100, 20, 0, "w1p1", "w1p2", "w1p3", "w1p4", "w1p5")
	out := &bytes.Buffer{}
	sink := &frameSink{w: out}
	tu := &tui{vts: map[string]*vt.Term{}, out: sink, glyphs: theme.GlyphNerd}
	// The ease reads the client's clock, so the fixture pins one the test
	// advances by hand: no sleep, no wall clock in the arithmetic.
	clk := &panClock{now: time.Unix(2000, 0)}
	tu.clock = func() time.Time { return clk.now }
	tu.apply(wire.Msg{Type: "snapshot", Snap: snap})
	marks := []string{"A", "B", "C", "D", "E"}
	for i, p := range snap.Panes {
		term := vt.NewTerm(p.Rect.W, p.Rect.H)
		term.Write([]byte(fmt.Sprintf("\x1b[?25l\x1b[1;1HCOL%s", marks[i])))
		tu.vts[p.ID] = term
	}
	for _, term := range tu.vts {
		term.Flush()
	}
	return tu, &pacer{}, sink, out, clk
}

// TestEasePanCurve pins the one piece of ease arithmetic: t 0 gives from, t 1
// gives to, out of range clamps, and the curve never steps backwards.
func TestEasePanCurve(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		t    float64
		want int
	}{
		{"start", 0, 100},
		{"half", 0.5, 188},
		{"end", 1, 200},
		{"below zero", -0.5, 100},
		{"past one", 1.5, 200},
	} {
		if got := easePan(100, 200, tc.t); got != tc.want {
			t.Fatalf("%s: easePan(100, 200, %v) = %d, want %d", tc.name, tc.t, got, tc.want)
		}
	}
	// Downwards too, and monotonic both ways.
	prev := easePan(200, 100, 0)
	for i := 1; i <= 100; i++ {
		got := easePan(200, 100, float64(i)/100)
		if got > prev {
			t.Fatalf("the ease stepped backwards at t %v: %d after %d", float64(i)/100, got, prev)
		}
		prev = got
	}
	prev = easePan(0, 300, 0)
	for i := 1; i <= 100; i++ {
		got := easePan(0, 300, float64(i)/100)
		if got < prev {
			t.Fatalf("the ease stepped backwards at t %v: %d after %d", float64(i)/100, got, prev)
		}
		prev = got
	}
	// A zero-length ease is a fixed point.
	for _, tt := range []float64{0, 0.3, 1} {
		if got := easePan(42, 42, tt); got != 42 {
			t.Fatalf("easePan(42, 42, %v) = %d, want 42", tt, got)
		}
	}
}

// TestPanEasesOverSuccessiveTicks: a pan two columns out draws the intermediate
// offsets on successive ticks, lands on the target, and a steady tick after
// that writes nothing.
func TestPanEasesOverSuccessiveTicks(t *testing.T) {
	t.Parallel()
	tu, pace, sink, out, clk := motionTUI(t)
	now := clk.now

	// Draw the opening frame so the pacer is at the floor and the buffer is
	// clean of anything but the next frame.
	tu.dirty = true
	tu.tick(now, pace, sink)
	out.Reset()

	// Two columns to the right.
	col := layout.BoxRect(tu.strip[tu.snap.Focus], 1).W + tu.stripGap
	target := 2 * col
	if hi := layout.StripPan(1<<30, tu.stripTotal, viewArea(tu.snap).W); target >= hi {
		t.Fatalf("the fixture strip clamps at %d, too short to pan two columns (%d)", hi, target)
	}
	tu.setPan(target)
	if tu.panTo != target {
		t.Fatalf("the target is %d, want %d", tu.panTo, target)
	}
	if tu.pan != 0 {
		t.Fatalf("the pan jumped to %d instead of easing from 0", tu.pan)
	}
	var drawn []int
	for i := 0; i < 12; i++ {
		now = now.Add(paceFloor)
		clk.now = now
		out.Reset()
		tu.tick(now, pace, sink)
		if out.Len() > 0 {
			drawn = append(drawn, tu.pan)
		}
		if !tu.panEasing() {
			break
		}
	}
	if len(drawn) < 2 {
		t.Fatalf("the ease drew %d frames (%v), want several intermediate offsets", len(drawn), drawn)
	}
	if tu.pan != tu.panTo {
		t.Fatalf("the ease stopped at %d, want the target %d", tu.pan, tu.panTo)
	}
	if drawn[0] == 0 || drawn[0] == target {
		t.Fatalf("the first frame of the ease was already at an end: %v", drawn)
	}
	for i := 1; i < len(drawn); i++ {
		if drawn[i] < drawn[i-1] {
			t.Fatalf("the drawn pan went backwards: %v", drawn)
		}
	}
	// The ease released the floor and a steady tick writes nothing.
	out.Reset()
	now = now.Add(paceFloor)
	tu.tick(now, pace, sink)
	if out.Len() != 0 {
		t.Fatalf("a steady tick after the ease wrote %d bytes: %q", out.Len(), out.String())
	}
	if tu.panEasing() {
		t.Fatal("the ease is still running after it landed")
	}
}

// TestPanInterruptedStartsFromTheDrawnOffset: a new target mid ease eases from
// where the drawn pan had reached, not from the old start, so a fast double key
// does not jump back.
func TestPanInterruptedStartsFromTheDrawnOffset(t *testing.T) {
	t.Parallel()
	tu, pace, sink, _, clk := motionTUI(t)
	now := clk.now
	tu.dirty = true
	tu.tick(now, pace, sink)

	col := layout.BoxRect(tu.strip[tu.snap.Focus], 1).W + tu.stripGap
	tu.setPan(2 * col)
	if hi := layout.StripPan(1<<30, tu.stripTotal, viewArea(tu.snap).W); 2*col >= hi || 3*col >= hi {
		t.Fatalf("the fixture strip clamps at %d, too short for two and three columns", hi)
	}
	// Half way through the ease.
	now = now.Add(panEase / 2)
	clk.now = now
	tu.tick(now, pace, sink)
	mid := tu.pan
	if mid == 0 || mid == 2*col {
		t.Fatalf("half way through the ease the drawn pan is %d, want an offset in between", mid)
	}
	// A second key arrives: one column past the current target.
	tu.setPan(3 * col)
	if tu.pan != mid {
		t.Fatalf("the new target moved the drawn pan from %d to %d in one step", mid, tu.pan)
	}
	if tu.panFrom != mid {
		t.Fatalf("the new ease started from %d, want the drawn offset %d", tu.panFrom, mid)
	}
	now = now.Add(panEase / 2)
	clk.now = now
	tu.tick(now, pace, sink)
	if tu.pan < mid {
		t.Fatalf("after the interruption the pan jumped back to %d from %d", tu.pan, mid)
	}
	now = now.Add(panEase)
	clk.now = now
	tu.tick(now, pace, sink)
	if tu.pan != tu.panTo {
		t.Fatalf("the interrupted ease stopped at %d, want %d", tu.pan, tu.panTo)
	}
}

// wheelFocus is the focus request a wheel notch sends: a pan focuses the column
// it lands on, and it sends no key frame to any pane.
func wheelFocus(t *testing.T, got chan wire.Msg) string {
	t.Helper()
	select {
	case m := <-got:
		if m.Type != "req" || m.Action != "focus" {
			t.Fatalf("the wheel reached the pane as %+v, want the focus request it panned to", m)
		}
		return m.Target
	case <-time.After(time.Second):
		t.Fatal("the wheel sent the session nothing, want a focus request for the column it landed on")
	}
	return ""
}

// focusedSnap is a fresh scroll mode snapshot naming one pane as the focus, the
// shape the server sends back in answer to a focus request. The strip is the
// same five columns the scroll pointer fixtures use.
func focusedSnap(focus string) *wire.Snapshot {
	snap := scrollSnap(100, 30, 0, "w1p1", "w1p2", "w1p3", "w1p4", "w1p5")
	snap.Focus = focus
	return snap
}

// TestCtrlWheelPansAndSendsThePaneNothing: ctrl plus the vertical wheel over a
// pane in scroll mode pans the strip, focuses the column it lands on, and
// reaches no pane, even one that claims the mouse.
func TestCtrlWheelPansAndSendsThePaneNothing(t *testing.T) {
	t.Parallel()
	tu, got := scrollPointerTUI(t)
	r := tu.snap.Panes[0].Rect
	// 81 is 64 (wheel) + 16 (ctrl) + 1 (down): the vertical wheel down with ctrl.
	feed(tu, fmt.Sprintf("\x1b[<81;%d;%dM", r.X+2, r.Y+2))
	if tu.panTo == 0 {
		t.Fatal("ctrl wheel down panned nothing")
	}
	// The one request is the focus of the column the wheel landed on, and once
	// the wheel lands, it names the column the PAN row reads.
	focused := wheelFocus(t, got)
	landPan(tu)
	if id := focused; id != tu.stripOrder[tu.panColumnIndex()] {
		t.Fatalf("the ctrl wheel focused %q, want the column the PAN row reads %q",
			id, tu.stripOrder[tu.panColumnIndex()])
	}
	testutil.NoMsg(t, got)
	// The vertical wheel with no ctrl is the pane's scrollback, not the mux's.
	before := tu.panTo
	feed(tu, fmt.Sprintf("\x1b[<65;%d;%dM", r.X+2, r.Y+2))
	if tu.panTo != before {
		t.Fatalf("the unmodified vertical wheel moved the camera to %d", tu.panTo)
	}
}

// TestHorizontalWheelPansWithNoModifier: codes 66 and 67 pan the strip with no
// modifier, one column each way.
func TestHorizontalWheelPansWithNoModifier(t *testing.T) {
	t.Parallel()
	tu, got := scrollPointerTUI(t)
	r := tu.snap.Panes[0].Rect
	// 67 is the horizontal wheel right.
	feed(tu, fmt.Sprintf("\x1b[<67;%d;%dM", r.X+2, r.Y+2))
	if tu.panTo == 0 {
		t.Fatal("the horizontal wheel right panned nothing")
	}
	right := tu.panTo
	focused := wheelFocus(t, got)
	landPan(tu)
	if id := focused; id != tu.stripOrder[tu.panColumnIndex()] {
		t.Fatalf("the horizontal wheel focused %q, want the column the PAN row reads %q",
			id, tu.stripOrder[tu.panColumnIndex()])
	}
	// The server answers the focus with a snapshot naming that column, the way
	// a live client sees it.
	tu.apply(wire.Msg{Type: "snapshot", Snap: focusedSnap(focused)})
	if tu.panTo != right || tu.pan != right || tu.panEasing() {
		t.Fatalf("the answering snapshot moved the camera to %d/%d, want %d at rest",
			tu.pan, tu.panTo, right)
	}
	// 66 is the horizontal wheel left, back to the first column. A gesture
	// window has to pass first: the wheel pans one column per gesture, so a
	// notch inside the window the right notch opened is dropped.
	passWheelWindow(tu)
	feed(tu, fmt.Sprintf("\x1b[<66;%d;%dM", r.X+2, r.Y+2))
	if tu.panTo >= right {
		t.Fatalf("the horizontal wheel left left the pan at %d, want it under %d", tu.panTo, right)
	}
	focused = wheelFocus(t, got)
	landPan(tu)
	if id := focused; id != tu.stripOrder[tu.panColumnIndex()] {
		t.Fatalf("the horizontal wheel left focused %q, want the column the PAN row reads %q",
			id, tu.stripOrder[tu.panColumnIndex()])
	}
	testutil.NoMsg(t, got)
}

// TestTiledWheelStillScrollsThePane: in tiled mode the same wheel is the pane's
// scrollback and moves no camera.
func TestTiledWheelStillScrollsThePane(t *testing.T) {
	t.Parallel()
	tu, got := pointerTUI(t)
	r := tu.snap.Panes[0].Rect
	// The first pane holds the focus. The wheel opens its scrollback, the way
	// it always did: the mux claims the wheel and asks the pane for history.
	feed(tu, fmt.Sprintf("\x1b[<65;%d;%dM", r.X+2, r.Y+2))
	if tu.scroll != "w1p1" {
		t.Fatalf("the tiled wheel did not open the pane's scrollback: %q", tu.scroll)
	}
	if tu.pan != 0 || tu.panTo != 0 {
		t.Fatalf("a tiled wheel moved the camera to %d/%d", tu.pan, tu.panTo)
	}
	// No wheel key frame reached the pane: the mux owns the wheel.
	for done := false; !done; {
		select {
		case m := <-got:
			if m.Type == "keys" {
				t.Fatalf("the tiled wheel reached the pane as %+v, want the scrollback", m)
			}
		default:
			done = true
		}
	}
	// Neither does the horizontal wheel in tiled mode.
	feed(tu, fmt.Sprintf("\x1b[<67;%d;%dM", r.X+2, r.Y+2))
	if tu.pan != 0 || tu.panTo != 0 {
		t.Fatalf("a tiled horizontal wheel moved the camera to %d/%d", tu.pan, tu.panTo)
	}
}

// TestPaneThatClaimsTheMouseLosesTheGesture: a pane in scroll mode that claims
// the mouse still loses the horizontal wheel to the mux.
func TestPaneThatClaimsTheMouseLosesTheGesture(t *testing.T) {
	t.Parallel()
	tu, got := scrollPointerTUI(t)
	// The first pane claims the mouse.
	tu.snap.Panes[0].Mouse = true
	r := tu.snap.Panes[0].Rect
	feed(tu, fmt.Sprintf("\x1b[<67;%d;%dM", r.X+2, r.Y+2))
	if tu.panTo == 0 {
		t.Fatal("a pane that claims the mouse swallowed the horizontal wheel")
	}
	focused := wheelFocus(t, got)
	landPan(tu)
	if id := focused; id != tu.stripOrder[tu.panColumnIndex()] {
		t.Fatalf("the wheel focused %q, want the column the PAN row reads %q",
			id, tu.stripOrder[tu.panColumnIndex()])
	}
	testutil.NoMsg(t, got)
}

// TestStatusBarCarriesThePanRow: the bar says which column the camera is on
// while scroll mode is on, and says nothing about a pan when it is off.
func TestStatusBarCarriesThePanRow(t *testing.T) {
	t.Parallel()
	tu, _ := scrollPointerTUI(t)
	if got := tu.barInfo(); !strings.Contains(got, "PAN 1/5") {
		t.Fatalf("bar info in scroll mode = %q, want a PAN 1/5 row", got)
	}
	tu.panColumn(1)
	landPan(tu)
	if got := tu.barInfo(); !strings.Contains(got, "PAN 2/5") {
		t.Fatalf("bar info after one pan right = %q, want PAN 2/5", got)
	}
	// A press starts an ease, so the drawn pan steps off the target and the
	// row reads the column the camera has reached, not the one it aims at.
	tu.panColumn(1)
	if tu.panTo == tu.pan {
		t.Fatalf("the pan did not start an ease: %d/%d", tu.pan, tu.panTo)
	}
	if got := tu.barInfo(); strings.Contains(got, "PAN 3/5") {
		t.Fatalf("the bar read the target column before the ease landed: %q", got)
	}
	landPan(tu)
	if got := tu.barInfo(); !strings.Contains(got, "PAN 3/5") {
		t.Fatalf("bar info after two pans right = %q, want PAN 3/5", got)
	}
	// Leaving scroll mode takes the row away.
	tu.apply(wire.Msg{Type: "snapshot", Snap: &wire.Snapshot{Cols: 100, Rows: 20, Rail: 0, Focus: "w1p1"}})
	if got := tu.barInfo(); strings.Contains(got, "PAN") {
		t.Fatalf("bar info in tiled mode = %q, want no PAN row", got)
	}
}

// scrollPointerTUI is a scroll mode three column client over a real net.Pipe,
// so a test can name the pane a pointer event reached.
func scrollPointerTUI(t *testing.T) (*tui, chan wire.Msg) {
	t.Helper()
	snap := scrollSnap(100, 30, 0, "w1p1", "w1p2", "w1p3", "w1p4", "w1p5")
	tu := &tui{vts: map[string]*vt.Term{}, out: &bytes.Buffer{}}
	tu.apply(wire.Msg{Type: "snapshot", Snap: snap})
	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	tu.conn = &transport.Conn{Conn: a}
	got := make(chan wire.Msg, 32)
	go func() {
		defer close(got)
		for {
			m, err := wire.ReadMsg(b)
			if err != nil {
				return
			}
			got <- m
		}
	}()
	return tu, got
}

// TestPanEaseHoldsTheTickFloor: while the ease runs, a tick that drew nothing
// still keeps the ticker at the floor, so the next pan step is not stretched by
// the idle decay. Once the ease lands, the decay resumes.
func TestPanEaseHoldsTheTickFloor(t *testing.T) {
	t.Parallel()
	tu, pace, sink, _, clk := motionTUI(t)
	now := clk.now
	tu.dirty = true
	tu.tick(now, pace, sink)

	tu.setPan(2 * 52)
	// One tick inside the ease keeps the interval at the floor.
	now = now.Add(paceFloor)
	clk.now = now
	tu.tick(now, pace, sink)
	if got := pace.interval(); got != paceFloor {
		t.Fatalf("the interval during the ease = %v, want the floor %v", got, paceFloor)
	}
	// Run the ease out.
	for i := 0; i < 30 && tu.panEasing(); i++ {
		now = now.Add(paceFloor)
		clk.now = now
		tu.tick(now, pace, sink)
	}
	if tu.panEasing() {
		t.Fatal("the ease never landed")
	}
	// Three clean ticks afterwards let the interval decay again.
	for i := 0; i < 3; i++ {
		now = now.Add(pace.interval())
		clk.now = now
		tu.tick(now, pace, sink)
	}
	if got := pace.interval(); got <= paceFloor {
		t.Fatalf("the interval after the ease = %v, want the idle decay to resume past the floor", got)
	}
}

// TestWheelOnChromeDoesNotPan: a wheel over the rail or the status bar is the
// chrome's, so the camera stays where it is.
func TestWheelOnChromeDoesNotPan(t *testing.T) {
	t.Parallel()
	snap := scrollSnap(100, 30, 20, "w1p1", "w1p2", "w1p3")
	tu := &tui{vts: map[string]*vt.Term{}, out: &bytes.Buffer{}}
	tu.apply(wire.Msg{Type: "snapshot", Snap: snap})
	// Over the rail.
	feed(tu, "\x1b[<67;4;4M")
	if tu.panTo != 0 {
		t.Fatalf("a wheel on the rail panned the strip to %d", tu.panTo)
	}
	// Over the status bar.
	feed(tu, fmt.Sprintf("\x1b[<67;50;%dM", snap.Rows))
	if tu.panTo != 0 {
		t.Fatalf("a wheel on the status bar panned the strip to %d", tu.panTo)
	}
	// Over the tab bar row, above the pane area.
	feed(tu, "\x1b[<67;50;1M")
	if tu.panTo != 0 {
		t.Fatalf("a wheel on the tab bar panned the strip to %d", tu.panTo)
	}
}

// TestSnapshotMidEaseDoesNotRestartIt: a snapshot that lands while the ease is
// half way and names the same focus leaves the ease running from where it
// started, so a resync never snaps the drawn pan back to the old offset.
func TestSnapshotMidEaseDoesNotRestartIt(t *testing.T) {
	t.Parallel()
	tu, pace, sink, _, clk := motionTUI(t)
	now := clk.now
	tu.dirty = true
	tu.tick(now, pace, sink)

	// Focus on the third column starts an ease from 0 to two steps.
	step := layout.BoxRect(tu.strip["w1p3"], 1).W + tu.stripGap
	apply := func() {
		next := scrollSnap(100, 20, 0, "w1p1", "w1p2", "w1p3", "w1p4", "w1p5")
		next.Focus = "w1p3"
		tu.apply(wire.Msg{Type: "snapshot", Snap: next})
	}
	apply()
	want := 2 * step
	if tu.panTo != want {
		t.Fatalf("focus on the third column set the target to %d, want %d", tu.panTo, want)
	}
	// Half way through the ease the drawn pan is in between.
	now = now.Add(panEase / 2)
	clk.now = now
	tu.tick(now, pace, sink)
	mid := tu.pan
	if mid == 0 || mid == want {
		t.Fatalf("half way through the ease the drawn pan is %d, want an offset in between", mid)
	}
	from, at := tu.panFrom, tu.panAt
	// The same focus arrives again mid flight: the target does not change, so
	// the ease keeps its origin and its clock.
	apply()
	if tu.panTo != want {
		t.Fatalf("a mid ease resync moved the target to %d, want %d", tu.panTo, want)
	}
	if tu.panFrom != from || !tu.panAt.Equal(at) {
		t.Fatalf("a mid ease resync restarted the ease at %d/%v, want %d/%v",
			tu.panFrom, tu.panAt, from, at)
	}
	if tu.pan != mid {
		t.Fatalf("a mid ease resync moved the drawn pan from %d to %d", mid, tu.pan)
	}
	// The ease still lands on its own clock without a further restart.
	now = now.Add(panEase)
	clk.now = now
	tu.tick(now, pace, sink)
	if tu.pan != want || tu.panEasing() {
		t.Fatalf("the ease stopped at %d/%d, want %d at rest", tu.pan, tu.panTo, want)
	}
}

// passWheelWindow ends the wheel gesture window on a fixture with no pinned
// clock, so a second notch is a gesture of its own. A test that drives the
// window proper advances the clock instead.
func passWheelWindow(tu *tui) { tu.panWheelAt = time.Time{} }
