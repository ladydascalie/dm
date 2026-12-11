package client

import (
	"bytes"
	"fmt"
	"net"
	"testing"

	"dm/internal/layout"
	"dm/internal/testutil"
	"dm/internal/transport"
	"dm/internal/vt"
	"dm/internal/wire"
)

// pointerTUI is a two-pane window over a real net.Pipe. The left pane holds the
// focus and never asked for the mouse; the right pane claims it. Every frame the
// client sends lands on the returned channel, so a test can name the pane a
// pointer event reached.
func pointerTUI(t *testing.T) (*tui, chan wire.Msg) {
	t.Helper()
	root := &layout.Node{Dir: "row", Kids: []*layout.Node{{Pane: "w1p1"}, {Pane: "w1p2"}}}
	snap := &wire.Snapshot{Cols: 100, Rows: 30, Rail: 34, Root: root, Focus: "w1p1"}
	rects := map[string]layout.Rect{}
	layout.Layout(root, layout.PaneAreaFor(100, 30, 34), testutil.Pad(), rects)
	snap.Panes = []wire.PaneInfo{
		{ID: "w1p1", Rect: rects["w1p1"]},
		{ID: "w1p2", Rect: rects["w1p2"], Mouse: true},
	}
	tui := &tui{snap: snap, vts: map[string]*vt.Term{}, out: &bytes.Buffer{}}
	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	tui.conn = &transport.Conn{Conn: a}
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
	return tui, got
}

// TestPaneWheelNamesThePaneUnderPointer: a wheel turn over a pane that claims
// the mouse names that pane. An unnamed frame reaches the focused pane instead,
// whose program may never have asked for the mouse: a shell then echoes the
// report as text.
func TestPaneWheelNamesThePaneUnderPointer(t *testing.T) {
	t.Parallel()
	tui, got := pointerTUI(t)
	r := tui.snap.Panes[1].Rect
	feed(tui, fmt.Sprintf("\x1b[<64;%d;%dM", r.X+2, r.Y+2))
	m := <-got
	if m.Type != "keys" || m.Target != "w1p2" || string(m.Keys) != "\x1b[<64;2;2M" {
		t.Fatalf("wheel sent %+v, want the wheel to w1p2 at its own cell", m)
	}
	testutil.NoMsg(t, got)
}

// TestPaneClickNamesThePaneUnderPointer: the click dm forwards belongs to the
// pane whose cell the pointer sat on, press and release alike.
func TestPaneClickNamesThePaneUnderPointer(t *testing.T) {
	t.Parallel()
	tui, got := pointerTUI(t)
	r := tui.snap.Panes[1].Rect
	at := fmt.Sprintf("%d;%d", r.X+2, r.Y+2)
	feed(tui, "\x1b[<0;"+at+"M")
	feed(tui, "\x1b[<0;"+at+"m")
	f := <-got
	if f.Type != "req" || f.Action != "focus" || f.Target != "w1p2" {
		t.Fatalf("press sent %+v, want the focus request for w1p2", f)
	}
	m := <-got
	if m.Type != "keys" || m.Target != "w1p2" || string(m.Keys) != "\x1b[<0;2;2M\x1b[<0;2;2m" {
		t.Fatalf("click sent %+v, want the press and release to w1p2", m)
	}
	testutil.NoMsg(t, got)
}

// TestPaneFramePressNamesThePane: a press on the frame starts no selection, so
// it goes to the app that claims the mouse, named, never to the focused pane.
func TestPaneFramePressNamesThePane(t *testing.T) {
	t.Parallel()
	tui, got := pointerTUI(t)
	r := tui.snap.Panes[1].Rect
	// The row under the last content row is the pane's bottom border.
	feed(tui, fmt.Sprintf("\x1b[<0;%d;%dM", r.X+2, r.Y+r.H+1))
	f := <-got
	if f.Type != "req" || f.Action != "focus" || f.Target != "w1p2" {
		t.Fatalf("frame press sent %+v, want the focus request for w1p2", f)
	}
	m := <-got
	if m.Type != "keys" || m.Target != "w1p2" || string(m.Keys) != "\x1b[<0;2;27M" {
		t.Fatalf("frame press sent %+v, want the press to w1p2", m)
	}
	testutil.NoMsg(t, got)
}

// TestShelfWheelNamesTheMember: a wheel turn over the shelf names the member
// whose box it was mapped into, so it turns that member, not the focused pane
// behind the float.
func TestShelfWheelNamesTheMember(t *testing.T) {
	t.Parallel()
	tui, got := shelfTUI(t)
	tui.snap.Panes[1].Mouse = true
	feed(tui, "\x02F")
	drainSummon(t, tui, got)
	body := tui.shelfBody()
	feed(tui, fmt.Sprintf("\x1b[<64;%d;%dM", body.X+2, body.Y+1))
	m := nextMsg(t, got)
	if m.Type != "keys" || m.Target != "w1p7" || string(m.Keys) != "\x1b[<64;2;1M" {
		t.Fatalf("shelf wheel sent %+v, want the wheel to w1p7 at its own cell", m)
	}
	testutil.NoMsg(t, got)
}

// TestShelfFramePressNamesTheMember: a press on the shelf's bottom border starts
// no selection, so it goes to the member that claims the mouse, named.
func TestShelfFramePressNamesTheMember(t *testing.T) {
	t.Parallel()
	tui, got := shelfTUI(t)
	tui.snap.Panes[1].Mouse = true
	feed(tui, "\x02F")
	drainSummon(t, tui, got)
	body := tui.shelfBody()
	feed(tui, fmt.Sprintf("\x1b[<0;%d;%dM", body.X+2, body.Y+body.H+1))
	m := nextMsg(t, got)
	if want := fmt.Sprintf("\x1b[<0;2;%dM", body.H); m.Type != "keys" || m.Target != "w1p7" || string(m.Keys) != want {
		t.Fatalf("shelf frame press sent %+v, want %q to w1p7", m, want)
	}
	testutil.NoMsg(t, got)
}
