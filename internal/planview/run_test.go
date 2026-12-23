package planview

// The loop's tests. They run on a real pty, because raw mode, the size ioctl
// and the leave sequence are the terminal's, not a buffer's.

import (
	"context"
	"dm/internal/pidsig"
	"dm/internal/tui"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/creack/pty"
)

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

// waitFor blocks until the sink holds want, which is a frame the loop painted.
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

// planFixture is the plan view the loop draws: one plan file, no state.
func planFixture(t *testing.T) viewModel {
	t.Helper()
	p := writePlan(t, statusPlan)
	state := filepath.Join(t.TempDir(), "state.json")
	m := newViewModel(p, state, time.Hour)
	m = m.applyRefresh(loadSnapshot(p, state))
	return m
}

// TestLoopPaintsQuitsAndRestores drives the loop through a pty: it enters the
// alternate screen, paints a frame, repaints when the window changes, and
// restores the terminal when ctrl+c quits.
func TestLoopPaintsQuitsAndRestores(t *testing.T) {
	ptmx, tty := openPTY(t)
	m := planFixture(t)

	out := &sink{}
	done := make(chan int, 1)
	go func() { done <- tui.Run(context.Background(), tty, out, io.Discard, time.Hour, &planLive{m: m}) }()

	// The first frame: the alternate screen, the hidden cursor, the frame.
	out.waitFor(t, "space actions")
	first := out.String()
	for _, want := range []string{"\x1b[?1049h", "\x1b[?25l", "dungeon", "tree ·"} {
		if !strings.Contains(first, want) {
			t.Fatalf("the first frame is missing %q:\n%q", want, first)
		}
	}
	// The rule is the frame's width: 80 cells.
	if !strings.Contains(first, strings.Repeat("─", 80)) {
		t.Fatalf("the first frame is not 80 cells wide:\n%q", first)
	}

	// A resize is a SIGWINCH: the loop re-reads the size and repaints.
	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: 100, Rows: 30}); err != nil {
		t.Fatal(err)
	}
	if err := pidsig.Signal(os.Getpid(), syscall.SIGWINCH); err != nil {
		t.Fatal(err)
	}
	out.waitFor(t, strings.Repeat("─", 100))

	// j moves the cursor, so the next frame paints different rows.
	before := out.String()
	if _, err := ptmx.Write([]byte("j")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for out.String() == before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if out.String() == before {
		t.Fatal("j painted nothing")
	}

	// ctrl+c quits, and the terminal is given back before the loop returns.
	if _, err := ptmx.Write([]byte{0x03}); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("ctrl+c left %d, want 0", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ctrl+c did not quit the loop")
	}
	if !strings.Contains(out.String(), "\x1b[?25h\x1b[?1049l\x1b[0m") {
		t.Fatalf("the loop left the terminal on the alternate screen:\n%q", out.String())
	}
}

// TestLiveCommands: the two models' commands reach the loop in one vocabulary.
func TestLiveCommands(t *testing.T) {
	m := planFixture(t)

	cmds := (&planLive{m: m}).Key(tui.Key{Name: "ctrl+c"})
	if len(cmds) != 1 || !cmds[0].Quit {
		t.Fatalf("ctrl+c asked for %+v, want one quit", cmds)
	}
	if cmds := (&planLive{m: m}).Key(tui.Key{Name: " "}); len(cmds) != 0 {
		t.Fatalf("the prefix key asked the loop for %+v, want nothing", cmds)
	}
	if cmds := (&planLive{m: m}).Tick(); len(cmds) != 1 || cmds[0].Read == nil {
		t.Fatalf("the plan's tick asked for %+v, want one read", cmds)
	}

	f := &fleetLive{m: newFleetViewModel(fleetViewSpec{Interval: time.Second})}
	cmds = f.Key(tui.Key{Name: "ctrl+c"})
	if len(cmds) != 1 || !cmds[0].Quit {
		t.Fatalf("the fleet's ctrl+c asked for %+v, want one quit", cmds)
	}
	if got := fleetCmds([]fleetCmd{{read: func() fleetEvent { return fleetEvent{} }}}); len(got) != 1 || got[0].Read == nil {
		t.Fatalf("a fleet read became %+v", got)
	}
	if got := fleetCmds([]fleetCmd{{exec: &tui.Exec{Args: []string{"true"}}}}); len(got) != 1 || got[0].Exec == nil {
		t.Fatalf("a fleet process became %+v", got)
	}
}

// The loop's frame is the view's frame: what --once prints, painted.
func TestLoopFrameIsTheViewFrame(t *testing.T) {
	m := planFixture(t)
	m.width, m.height = 90, 20

	var out strings.Builder
	if err := WriteFrame(m, &out); err != nil {
		t.Fatal(err)
	}
	first, _, _ := strings.Cut(m.View(), "\n")
	if got := tui.StripStyles(out.String()); !strings.Contains(got, strings.TrimRight(first, " ")) {
		t.Fatalf("the frame does not carry the view's first line:\n got %q", got)
	}
	if n := strings.Count(out.String(), "\x1b[1;1H"); n != 1 {
		t.Fatalf("the frame addresses its first row %d times, want 1", n)
	}
}

// frames splits a terminal stream into the frames the loop wrote: every frame
// starts by addressing the first row.
func frames(stream string) []string {
	parts := strings.Split(stream, "\x1b[1;1H")
	if len(parts) < 2 {
		return nil
	}
	return parts[1:]
}

// waitFrames blocks until the stream holds n frames. A frame that paints
// nothing would not appear, so this also proves each key painted.
func (s *sink) waitFrames(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(frames(s.String())) >= n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%d frames never reached the terminal (%d did):\n%q", n, len(frames(s.String())), s.String())
}

// counter is a write sink that counts bytes and calls.
type counter struct {
	n      int
	writes int
}

func (c *counter) Write(p []byte) (int, error) {
	c.n += len(p)
	c.writes++
	return len(p), nil
}

// rowAddr is a row address, the loop's cursor move to the first column.
var rowAddr = regexp.MustCompile(`\x1b\[\d+;1H`)

// rowChunks splits painted frame bytes into the rows they address.
func rowChunks(frame string) []string {
	parts := rowAddr.Split(frame, -1)
	if len(parts) == 0 {
		return nil
	}
	return parts[1:]
}

// frameRows splits one frame into its rows, in the order they were addressed.
func frameRows(frame string) []string {
	parts := rowAddr.Split(frame, -1)
	if len(parts) == 0 {
		return nil
	}
	return parts[1:]
}

// replay paints a stream into a screen the way a terminal would: a row address
// moves the cursor, an erase clears the row's tail, text overwrites the cells it
// covers, and a colour sequence changes nothing. It is the test's terminal: a
// row the loop did not overwrite keeps its old cells.
func replay(stream string, rows, cols int) []string {
	grid := make([][]rune, rows)
	for i := range grid {
		grid[i] = []rune(strings.Repeat(" ", cols))
	}
	row, col := 0, 0
	for i := 0; i < len(stream); {
		if n := tui.EscapeLen(stream[i:]); n > 0 {
			seq := stream[i : i+n]
			i += n
			switch {
			case strings.HasPrefix(seq, "\x1b[") && strings.HasSuffix(seq, "H"):
				_, _ = fmt.Sscanf(seq, "\x1b[%d;", &row)
				row--
				col = 0
			case seq == "\x1b[2K":
				if row >= 0 && row < rows {
					grid[row] = []rune(strings.Repeat(" ", cols))
				}
			}
			continue
		}
		r, size := utf8.DecodeRuneInString(stream[i:])
		i += size
		if r == '\n' || r == '\r' {
			continue
		}
		if row >= 0 && row < rows && col >= 0 && col < cols {
			grid[row][col] = r
		}
		col++
	}
	out := make([]string, rows)
	for i := range grid {
		out[i] = string(grid[i])
	}
	return out
}

// TestLoopCollapseAllLeavesNoGhosts: a frame that shrinks must overwrite every
// row, or the units the frame no longer draws stay on the terminal. space c
// collapses the tree from three rows to one.
func TestLoopCollapseAllLeavesNoGhosts(t *testing.T) {
	ptmx, tty := openPTY(t)
	m := planFixture(t)
	m.width, m.height = 80, 24
	m = m.applyRefresh(loadSnapshot(m.planPath, m.statePath))

	out := &sink{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- tui.Run(ctx, tty, out, io.Discard, time.Hour, &planLive{m: m}) }()
	defer func() {
		cancel()
		<-done
	}()

	// Frame 1: the whole tree, children and all.
	out.waitFrames(t, 1)
	first := frames(out.String())[0]
	for _, want := range []string{"└─", "second", "third"} {
		if !strings.Contains(tui.StripStyles(first), want) {
			t.Fatalf("the first frame is missing %q:\n%q", want, tui.StripStyles(first))
		}
	}

	// space c collapses the tree. Both keys arrive in one read, so the loop
	// paints one frame for the pair, not one per key.
	if _, err := ptmx.Write([]byte(" c")); err != nil {
		t.Fatal(err)
	}
	out.waitFrames(t, 2)

	// Every row of the frame painted after the shrink is exactly as wide as the
	// terminal, so no row can keep a tail from the frame before it.
	all := frames(out.String())
	for _, row := range frameRows(all[len(all)-1]) {
		if got := tui.DisplayWidth(tui.StripStyles(row)); got != 80 {
			t.Fatalf("a row ends at %d cells, want 80: %q", got, tui.StripStyles(row))
		}
	}

	// Replayed the way a terminal would, the screen holds the collapsed tree and
	// no trace of the units the earlier frames drew.
	screen := replay(out.String(), 24, 80)
	joined := strings.Join(screen, "\n")
	for _, ghost := range []string{"└─", "second", "third"} {
		if strings.Contains(joined, ghost) {
			t.Fatalf("%q is still on screen after collapse all:\n%s", ghost, joined)
		}
	}
	if !strings.Contains(joined, "first") {
		t.Fatalf("the collapsed root row is gone too:\n%s", joined)
	}
}
