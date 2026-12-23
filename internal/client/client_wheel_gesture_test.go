package client

// The wheel gesture: one gesture over a scroll mode strip moves one column,
// however many notches the terminal delivers for it. A trackpad swipe or a fast
// wheel arrives as a burst of notches, sometimes all in one read, and the
// camera takes at most one step per gesture window. The pan keys are discrete
// presses and take one column each, with no window at all.

import (
	"bytes"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"dm/internal/testutil"
	"dm/internal/transport"
	"dm/internal/vt"
	"dm/internal/wire"
)

// wheelIDs is the eight column strip the gesture tests walk. Eight columns, so
// five pan keys in a row still land on distinct columns.
var wheelIDs = []string{"w1p1", "w1p2", "w1p3", "w1p4", "w1p5", "w1p6", "w1p7", "w1p8"}

// wheelTUI is a scroll mode client over a pinned clock and a real net.Pipe, so
// a test drives the gesture window by hand and reads the focus requests a pan
// sends. The frames land in a buffer, so a test can draw one.
func wheelTUI(t *testing.T, focus string) (*tui, chan wire.Msg, *panClock, *frameSink, *bytes.Buffer) {
	t.Helper()
	snap := scrollSnap(100, 30, 0, wheelIDs...)
	snap.Focus = focus
	out := &bytes.Buffer{}
	sink := &frameSink{w: out}
	tu := &tui{vts: map[string]*vt.Term{}, out: sink}
	clk := &panClock{now: time.Unix(3000, 0)}
	tu.clock = func() time.Time { return clk.now }
	tu.apply(wire.Msg{Type: "snapshot", Snap: snap})
	for _, p := range snap.Panes {
		tu.vts[p.ID] = vt.NewTerm(p.Rect.W, p.Rect.H)
	}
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
	landPan(tu)
	return tu, got, clk, sink, out
}

// wheelNotch is the SGR sequence for one wheel notch over the pane area: 67 is
// the horizontal wheel right, 66 its left, 81 the vertical wheel with ctrl. The
// cell is read off the view area, not off a pane rect: the rects walk with the
// camera, so a cell read from one leaves the area as soon as the strip pans.
func wheelNotch(btn int, tu *tui) string {
	area := viewArea(tu.snap)
	return fmt.Sprintf("\x1b[<%d;%d;%dM", btn, area.X+2, area.Y+2)
}

// answerWheel is the server's answer to a pan's focus request: a fresh snapshot
// naming the pane the pan focused, applied the way a live client sees it, with
// the ease landed. A pan from a column the focus has not caught up with names no
// column, so a fixture answers before it takes the next gesture.
func answerWheel(tu *tui, id string) {
	snap := scrollSnap(100, 30, 0, wheelIDs...)
	snap.Focus = id
	tu.apply(wire.Msg{Type: "snapshot", Snap: snap})
	landPan(tu)
}

// TestWheelBurstIsOnePanStep: four horizontal notches in one write are one
// gesture, so the camera moves one column and asks the session to focus one
// pane, not four.
func TestWheelBurstIsOnePanStep(t *testing.T) {
	t.Parallel()
	tu, got, _, _, _ := wheelTUI(t, "w1p1")
	step := cameraStep(tu, "w1p1")
	notch := wheelNotch(67, tu)
	feed(tu, notch+notch+notch+notch)
	if tu.panTo != step {
		t.Fatalf("four notches in one write moved the camera to %d, want one step %d", tu.panTo, step)
	}
	oneFocus(t, got, "w1p2")
	// One ease, not four: the camera lands once and stays.
	landPan(tu)
	answerWheel(tu, "w1p2")
	if row := tu.panInfo(); row != "PAN 2/8" {
		t.Fatalf("the PAN row reads %q after four notches, want PAN 2/8", row)
	}
	if tu.pan != step || tu.panEasing() {
		t.Fatalf("the burst came to rest at %d/%d, want %d at rest", tu.pan, tu.panTo, step)
	}
	testutil.NoMsg(t, got)
}

// TestWheelNotchInsideTheWindowIsDropped: a notch that lands inside the gesture
// window of an earlier notch moves nothing and sends nothing.
func TestWheelNotchInsideTheWindowIsDropped(t *testing.T) {
	t.Parallel()
	tu, got, clk, _, _ := wheelTUI(t, "w1p1")
	step := cameraStep(tu, "w1p1")
	feed(tu, wheelNotch(67, tu))
	oneFocus(t, got, "w1p2")
	landPan(tu)
	answerWheel(tu, "w1p2")
	// Half the window later, a second notch.
	clk.now = clk.now.Add(panWindow / 2)
	feed(tu, wheelNotch(67, tu))
	landPan(tu)
	if tu.panTo != step || tu.pan != step {
		t.Fatalf("a notch inside the gesture window moved the camera to %d/%d, want %d",
			tu.pan, tu.panTo, step)
	}
	if row := tu.panInfo(); row != "PAN 2/8" {
		t.Fatalf("the PAN row reads %q after a dropped notch, want PAN 2/8", row)
	}
	testutil.NoMsg(t, got)
}

// TestWheelNotchAfterTheWindowMovesAgain: the gesture window is a window, not a
// permanent throttle. A notch after it pans the next column.
func TestWheelNotchAfterTheWindowMovesAgain(t *testing.T) {
	t.Parallel()
	tu, got, clk, _, _ := wheelTUI(t, "w1p1")
	step := cameraStep(tu, "w1p1")
	feed(tu, wheelNotch(67, tu))
	oneFocus(t, got, "w1p2")
	landPan(tu)
	answerWheel(tu, "w1p2")
	// Still inside the window: dropped, so the camera has not moved yet.
	clk.now = clk.now.Add(panWindow / 2)
	feed(tu, wheelNotch(67, tu))
	if tu.panTo != step {
		t.Fatalf("a notch inside the gesture window moved the camera to %d, want %d", tu.panTo, step)
	}
	// Now past the window: a gesture of its own, and the next column.
	clk.now = clk.now.Add(panWindow)
	feed(tu, wheelNotch(67, tu))
	if tu.panTo != 2*step {
		t.Fatalf("a notch after the gesture window moved the camera to %d, want %d", tu.panTo, 2*step)
	}
	oneFocus(t, got, "w1p3")
	landPan(tu)
	answerWheel(tu, "w1p3")
	if row := tu.panInfo(); row != "PAN 3/8" {
		t.Fatalf("the PAN row reads %q after two gestures, want PAN 3/8", row)
	}
}

// TestWheelReverseNotchInsideTheWindowIsDropped: the first notch of a window
// decides the move. A left notch inside a right window is dropped, so a jittery
// trackpad cannot cancel itself out and end still.
func TestWheelReverseNotchInsideTheWindowIsDropped(t *testing.T) {
	t.Parallel()
	tu, got, clk, _, _ := wheelTUI(t, "w1p1")
	step := cameraStep(tu, "w1p1")
	feed(tu, wheelNotch(67, tu))
	oneFocus(t, got, "w1p2")
	landPan(tu)
	answerWheel(tu, "w1p2")
	// A left notch a tenth of a window later, inside the window the right notch
	// opened.
	clk.now = clk.now.Add(panWindow / 10)
	feed(tu, wheelNotch(66, tu))
	landPan(tu)
	if tu.panTo != step || tu.pan != step {
		t.Fatalf("a left notch inside the right window moved the camera to %d/%d, want %d",
			tu.pan, tu.panTo, step)
	}
	if row := tu.panInfo(); row != "PAN 2/8" {
		t.Fatalf("the PAN row reads %q after a reversed notch, want PAN 2/8", row)
	}
	testutil.NoMsg(t, got)
	// Once the window has passed, a left notch is a gesture of its own and walks
	// back to the first column.
	clk.now = clk.now.Add(panWindow)
	feed(tu, wheelNotch(66, tu))
	if tu.panTo != 0 {
		t.Fatalf("a left notch after the window left the camera at %d, want 0", tu.panTo)
	}
	oneFocus(t, got, "w1p1")
}

// TestPanKeysAreNotThrottled: the pan keys are discrete presses. Five in a row
// on one clock reading walk five columns and send five focus requests, because
// the gesture window belongs to the wheel and panColumn throttles nothing.
func TestPanKeysAreNotThrottled(t *testing.T) {
	t.Parallel()
	tu, got, _, _, _ := wheelTUI(t, "w1p1")
	// The session answers each focus request with the snapshot naming the pane,
	// the way a live client sees it, so the focus the pan lands on is the one the
	// next pan starts from.
	answer := func(id string) {
		snap := scrollSnap(100, 30, 0, wheelIDs...)
		snap.Focus = id
		tu.apply(wire.Msg{Type: "snapshot", Snap: snap})
		landPan(tu)
	}
	for i := 2; i <= 6; i++ {
		id := fmt.Sprintf("w1p%d", i)
		tu.runAction("pan-right")
		oneFocus(t, got, id)
		landPan(tu)
		answer(id)
	}
	if row := tu.panInfo(); row != "PAN 6/8" {
		t.Fatalf("the PAN row reads %q after five pan keys, want PAN 6/8", row)
	}
	if id := tu.stripOrder[tu.panColumnIndex()]; id != "w1p6" {
		t.Fatalf("the camera rests on %s after five pan keys, want w1p6", id)
	}
	// Back the other way, just as unthrottled.
	for i := 5; i >= 1; i-- {
		id := fmt.Sprintf("w1p%d", i)
		tu.runAction("pan-left")
		oneFocus(t, got, id)
		landPan(tu)
		answer(id)
	}
	if row := tu.panInfo(); row != "PAN 1/8" {
		t.Fatalf("the PAN row reads %q after five pan-lefts, want PAN 1/8", row)
	}
}

// TestWheelBurstDoesNotLeaveAnEaseQueued: the frame after the burst is at rest,
// not mid ease. The dropped notches asked for nothing and fire later for
// nothing, so once the one ease is out the camera sits on the landed column and
// the frame's PAN row reads it.
func TestWheelBurstDoesNotLeaveAnEaseQueued(t *testing.T) {
	t.Parallel()
	tu, got, clk, sink, out := wheelTUI(t, "w1p1")
	pace := &pacer{}
	step := cameraStep(tu, "w1p1")
	notch := wheelNotch(67, tu)
	feed(tu, notch+notch+notch+notch)
	oneFocus(t, got, "w1p2")
	// Draw the opening frame, then run the one ease out on ticks.
	tu.dirty = true
	tu.tick(clk.now, pace, sink)
	for i := 0; i < 30 && tu.panEasing(); i++ {
		clk.now = clk.now.Add(paceFloor)
		tu.tick(clk.now, pace, sink)
	}
	if tu.panEasing() {
		t.Fatalf("the burst's ease never landed: %d/%d", tu.pan, tu.panTo)
	}
	if tu.pan != step {
		t.Fatalf("the burst landed at %d, want one step %d", tu.pan, step)
	}
	// Past the window: nothing is queued, so the camera stays where the first
	// notch put it and the next frame says so.
	clk.now = clk.now.Add(panWindow)
	answerWheel(tu, "w1p2")
	out.Reset()
	tu.dirty = true
	tu.tick(clk.now, pace, sink)
	rows := burstFrameRows(t, out)
	if !containsRow(rows, "PAN 2/8") {
		t.Fatalf("the frame after the burst does not read PAN 2/8:\n%s", strings.Join(rows, "\n"))
	}
	if tu.pan != step || tu.panEasing() {
		t.Fatalf("the camera after the burst rests at %d/%d, want %d at rest", tu.pan, tu.panTo, step)
	}
	testutil.NoMsg(t, got)
}

// burstFrameRows replays the bytes a frame wrote into a terminal of the client's own
// size and returns the screen, one row per line.
func burstFrameRows(t *testing.T, out *bytes.Buffer) []string {
	t.Helper()
	term := vt.NewTerm(100, 30)
	term.Write(out.Bytes())
	term.Flush()
	rows := make([]string, 30)
	for y := range rows {
		rows[y] = term.Grid().Text(y)
	}
	return rows
}

// containsRow reports whether any row of a screen carries needle.
func containsRow(rows []string, needle string) bool {
	for _, r := range rows {
		if bytes.Contains([]byte(r), []byte(needle)) {
			return true
		}
	}
	return false
}

// TestCtrlWheelBurstIsOnePanStep: ctrl plus the vertical wheel is the same
// gesture, so a burst of it is one column too.
func TestCtrlWheelBurstIsOnePanStep(t *testing.T) {
	t.Parallel()
	tu, got, _, _, _ := wheelTUI(t, "w1p1")
	step := cameraStep(tu, "w1p1")
	notch := wheelNotch(81, tu)
	feed(tu, notch+notch+notch)
	if tu.panTo != step {
		t.Fatalf("three ctrl wheel notches moved the camera to %d, want one step %d", tu.panTo, step)
	}
	oneFocus(t, got, "w1p2")
	testutil.NoMsg(t, got)
}

// TestRailWheelInScrollModeStillMovesThreeRows: the rail keeps its own wheel,
// with no gesture window. The rail is a list, not a camera, so every notch
// moves it three rows even in scroll mode and next to the wheel that pans.
func TestRailWheelInScrollModeStillMovesThreeRows(t *testing.T) {
	t.Parallel()
	tui, _ := railScrollTUI(t)
	// Scroll mode is on: the strip is not built in this fixture, so the pan
	// wheel claims nothing and the rail's own wheel owns every notch over it.
	tui.snap.Scroll = true
	for i := 0; i < 2; i++ {
		tui.railOff = 0
		feed(tui, "\x1b[<65;4;4M")
		if tui.railOff != railWheelStep {
			t.Fatalf("notch %d left the rail offset at %d, want %d", i+1, tui.railOff, railWheelStep)
		}
	}
	if tui.panTo != 0 || tui.pan != 0 {
		t.Fatalf("a wheel over the rail moved the camera to %d/%d", tui.pan, tui.panTo)
	}
}
