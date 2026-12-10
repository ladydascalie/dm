package pane

import (
	"net"
	"strconv"
	"testing"
	"time"

	"dm/internal/vt"
	"dm/internal/wire"
)

// These tests drive the alternate screen's frame history through the pane's own
// socket, with no pty: the pane publishes the way its read loop does, and what a
// test reads back is what a server reads for `dm read --scrollback`.

// feedFrame publishes one chunk the way the read loop does and settles it the
// way the quiet timer does. The parser holds a chunk's last cluster until the
// next sequence or the flush, so a picture taken before the flush is one cluster
// short; the pane takes its frames once the picture is settled.
func feedFrame(p *paneProc, stream []byte) {
	feedPane(p, stream)
	p.mu.Lock()
	p.vt.Flush()
	p.captureFrameLocked()
	p.mu.Unlock()
}

// framePane is a pane with no pty: the frame history needs the VT, the ring and
// the subscriber set.
func framePane(t *testing.T) *paneProc {
	t.Helper()
	return &paneProc{
		id: "w1p1", vt: vt.NewTerm(20, 4), ring: NewRing(ringDefault),
		subs: map[*subConn]bool{}, st: wire.Status{State: "idle"},
	}
}

// altFramesOf asks the pane for the pictures it kept and returns them.
func altFramesOf(t *testing.T, p *paneProc) [][]string {
	t.Helper()
	serve, cli := net.Pipe()
	t.Cleanup(func() { _ = cli.Close() })
	go p.serve(serve)
	msgs := pump(cli)
	if err := wire.WriteMsg(cli, wire.Msg{Type: "req", Action: "alt-frames", ID: 1}); err != nil {
		t.Fatalf("send alt-frames: %v", err)
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m, ok := <-msgs:
			if !ok {
				t.Fatal("the conn closed before the alt-frames reply")
			}
			if m.Type != "resp" || m.ID != 1 {
				continue
			}
			if !m.OK {
				t.Fatalf("alt-frames refused: %s", m.Error)
			}
			return m.Frames
		case <-deadline:
			t.Fatal("no alt-frames reply")
		}
	}
}

// rowsOf returns one frame flattened, for a readable assertion.
func rowsOf(frame []string) string {
	out := ""
	for i, r := range frame {
		if i > 0 {
			out += "|"
		}
		out += r
	}
	return out
}

// TestAltFramesKeepDistinctPictures proves a pane on the alternate screen keeps
// the pictures it showed, in the order it showed them, and that a repaint of the
// same rows adds no second frame.
func TestAltFramesKeepDistinctPictures(t *testing.T) {
	t.Parallel()
	p := framePane(t)

	feedFrame(p, []byte("\x1b[?1049h\x1b[2J\x1b[Htop  up 14:03"))
	feedFrame(p, []byte("\x1b[2J\x1b[Htop  up 14:04"))
	// The same rows painted again are the same picture, not another frame.
	feedFrame(p, []byte("\x1b[2J\x1b[Htop  up 14:04"))

	frames := altFramesOf(t, p)
	if len(frames) != 2 {
		t.Fatalf("the pane kept %d frames (%v), want 2", len(frames), frames)
	}
	if got := rowsOf(frames[0]); got != "top  up 14:03" {
		t.Errorf("the oldest frame is %q, want the first picture", got)
	}
	if got := rowsOf(frames[1]); got != "top  up 14:04" {
		t.Errorf("the newest frame is %q, want the second picture", got)
	}
}

// TestAltFramesBoundedDropsOldest proves the history is bounded: past the
// pane's frame bound the oldest picture goes.
func TestAltFramesBoundedDropsOldest(t *testing.T) {
	t.Parallel()
	p := framePane(t)

	feedFrame(p, []byte("\x1b[?1049h"))
	for i := 0; i < altFramesMax+6; i++ {
		feedFrame(p, []byte("\x1b[2J\x1b[H"+strconv.Itoa(i)))
	}
	frames := altFramesOf(t, p)
	if len(frames) != altFramesMax {
		t.Fatalf("the pane kept %d frames, want the bound of %d", len(frames), altFramesMax)
	}
	if got := rowsOf(frames[0]); got != "6" {
		t.Errorf("the oldest kept frame is %q, want the 7th picture: the oldest go first", got)
	}
	if got := rowsOf(frames[len(frames)-1]); got != strconv.Itoa(altFramesMax+5) {
		t.Errorf("the newest frame is %q, want the last picture painted", got)
	}
}

// TestAltFramesClearedOnExit proves leaving the alternate screen starts the
// history empty: the program's pictures belong to the screen they were painted
// on.
func TestAltFramesClearedOnExit(t *testing.T) {
	t.Parallel()
	p := framePane(t)

	feedFrame(p, []byte("\x1b[?1049h\x1b[2J\x1b[Htop"))
	feedFrame(p, []byte("\x1b[2J\x1b[Htop 2"))
	if n := len(altFramesOf(t, p)); n != 2 {
		t.Fatalf("the pane kept %d frames before the exit, want 2", n)
	}
	feedFrame(p, []byte("\x1b[?1049l"))
	if frames := altFramesOf(t, p); len(frames) != 0 {
		t.Fatalf("leaving the alternate screen kept %v, want the history empty", frames)
	}
	// A later excursion starts empty too, and paints from its own first frame.
	feedFrame(p, []byte("\x1b[?1049h\x1b[2J\x1b[Hagain"))
	frames := altFramesOf(t, p)
	if len(frames) != 1 || rowsOf(frames[0]) != "again" {
		t.Fatalf("the second excursion kept %v, want only its own picture", frames)
	}
}

// TestAltFramesTakenOnQuiet proves the pipeline the pane really runs: a publish
// arms the quiet timer, the timer places the parser's last cluster and takes the
// picture. Nothing here flushes or captures by hand.
func TestAltFramesTakenOnQuiet(t *testing.T) {
	t.Parallel()
	p := framePane(t)

	feedPane(p, []byte("\x1b[?1049h\x1b[2J\x1b[Htop 14:03"))
	waitFor(t, 2*time.Second, func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return len(p.altFrames.frames) == 1
	}, "the quiet timer to take the picture")
	frames := altFramesOf(t, p)
	if len(frames) != 1 || rowsOf(frames[0]) != "top 14:03" {
		t.Fatalf("the pane kept %v, want the settled picture", frames)
	}
}

// TestAltFramesEmptyWhenNothingPainted proves a pane answers empty instead of
// failing, both for a pane that never took the alternate screen and for one that
// took it and painted nothing.
func TestAltFramesEmptyWhenNothingPainted(t *testing.T) {
	t.Parallel()
	p := framePane(t)

	if frames := altFramesOf(t, p); len(frames) != 0 {
		t.Fatalf("a primary-screen pane kept %v, want no frames", frames)
	}
	// Entering clears the grid, so the entry itself is no picture to keep.
	feedFrame(p, []byte("\x1b[?1049h\x1b[2J\x1b[H"))
	frames := altFramesOf(t, p)
	if len(frames) != 0 {
		t.Fatalf("a pane that painted nothing kept %v, want no frames", frames)
	}
}
