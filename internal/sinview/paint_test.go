package sinview

// The frame's tests read the painted bytes back as a grid, because the band and
// the caret are cell facts: a run's background and a reverse attribute do not
// show up in the plain text.

import (
	"context"
	"io"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"dm/internal/testutil"
	"dm/internal/theme"
	"dm/internal/tui"
	"dm/internal/vt"

	"github.com/creack/pty"
)

// testutilGrid replays the frame's bytes into a terminal, so a test reads the
// same cells a pane would show.
func testutilGrid(t *testing.T, m model) *vt.Grid {
	t.Helper()
	return testutil.TestVT(t, max(m.cols, 1), max(m.rows, 1), string(m.screen().Bytes())).Grid()
}

// sameRGB compares a cell colour with a theme colour.
func sameRGB(c vt.Color, want theme.RGB) bool {
	return c.Kind == vt.ColorRGB &&
		c.R == uint8(want.R) && c.G == uint8(want.G) && c.B == uint8(want.B)
}

// sink is a frame writer a test may read while the loop writes it.
type sink struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *sink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *sink) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// waitFor blocks until the sink holds want.
func (s *sink) waitFor(t *testing.T, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(s.String(), want) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%q never reached the terminal:\n%q", want, s.String())
}

// openPTY is a terminal at 80x24 for one test.
func openPTY(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	t.Cleanup(func() {
		_ = ptmx.Close()
		_ = tty.Close()
	})
	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: 80, Rows: 24}); err != nil {
		t.Fatal(err)
	}
	return ptmx, tty
}

// TestLoopPaintsResizesAndQuits drives the real loop through a pty: it enters
// the alternate screen, paints the frame, repaints on SIGWINCH, and gives the
// terminal back when q quits.
func TestLoopPaintsResizesAndQuits(t *testing.T) {
	ptmx, tty := openPTY(t)
	out := &sink{}
	done := make(chan int, 1)
	go func() {
		done <- tui.Run(context.Background(), tty, out, io.Discard, time.Hour, &live{m: newModel("main")})
	}()

	out.waitFor(t, " · main · "+modelName)
	first := out.String()
	for _, want := range []string{"\x1b[?1049h", "\x1b[?25l", " · main · " + modelName, billText, toolName} {
		if !strings.Contains(first, want) {
			t.Fatalf("the first frame is missing %q:\n%q", want, first)
		}
	}
	// The rule spans the content width: two cells in from the pty's 80.
	if !strings.Contains(first, strings.Repeat(th.Glyphs.BorderHorizontal, 78)) {
		t.Fatalf("the first frame has no 78-cell rule:\n%q", first)
	}

	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: 100, Rows: 30}); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGWINCH); err != nil {
		t.Fatal(err)
	}
	out.waitFor(t, strings.Repeat(th.Glyphs.BorderHorizontal, 98))

	if _, err := ptmx.Write([]byte("q")); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("q left %d, want 0", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("q did not quit the loop")
	}
	if !strings.Contains(out.String(), "\x1b[?25h\x1b[?1049l\x1b[0m") {
		t.Fatalf("the loop left the terminal on the alternate screen:\n%q", out.String())
	}
}

// TestLiveCommands: the loop's vocabulary is one quit and nothing else.
func TestLiveCommands(t *testing.T) {
	l := &live{m: newModel("main")}
	if cmds := l.Key(tui.Key{Name: "q"}); len(cmds) != 1 || !cmds[0].Quit {
		t.Fatalf("q asked for %+v, want one quit", cmds)
	}
	if cmds := l.Key(tui.Key{Name: "a"}); len(cmds) != 0 {
		t.Fatalf("a typed rune asked the loop for %+v", cmds)
	}
	if cmds := l.Start(); len(cmds) != 0 {
		t.Fatalf("Start asked for %+v", cmds)
	}
	if cmds := l.Tick(); len(cmds) != 0 {
		t.Fatalf("Tick asked for %+v", cmds)
	}
}
