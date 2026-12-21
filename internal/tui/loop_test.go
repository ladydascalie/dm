package tui

// The loop's tests. They run on a real pty, because raw mode, the size ioctl
// and the leave sequence are the terminal's, not a buffer's. The view is a
// stub: the loop knows no plan and no dev fact, so its tests know none either.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/term"

	"dm/internal/pidsig"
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

// stubView is a view a test can read: it paints its own geometry and counters,
// and its key, tick and program behaviour is set per test.
type stubView struct {
	cols, rows int
	keys       int
	ticks      int
	onKey      func(v *stubView) []Cmd
	// notice is written by the loop goroutine and read by the test's.
	noticeMu sync.Mutex
	notice   any
}

func (v *stubView) Resize(cols, rows int) { v.cols, v.rows = cols, rows }

func (v *stubView) Key(k Key) []Cmd {
	v.keys++
	if v.onKey != nil {
		return v.onKey(v)
	}
	return nil
}

func (v *stubView) Start() []Cmd { return nil }

func (v *stubView) Tick() []Cmd {
	v.ticks++
	return nil
}

func (v *stubView) Apply(msg any) {
	v.noticeMu.Lock()
	defer v.noticeMu.Unlock()
	v.notice = msg
}

// lastNotice is the notice the view holds, for a test reading it.
func (v *stubView) lastNotice() any {
	v.noticeMu.Lock()
	defer v.noticeMu.Unlock()
	return v.notice
}

func (v *stubView) Paint(w io.Writer) error {
	_, err := fmt.Fprintf(w, "frame %dx%d keys=%d ticks=%d\n%s",
		v.cols, v.rows, v.keys, v.ticks, strings.Repeat("─", v.cols))
	return err
}

// TestLoopPaintsQuitsAndRestores drives the loop through a pty: it enters the
// alternate screen, paints a frame, repaints when the window changes, and
// restores the terminal when ctrl+c quits.
func TestLoopPaintsQuitsAndRestores(t *testing.T) {
	ptmx, tty := openPTY(t)
	v := &stubView{cols: 80, rows: 24}
	v.onKey = func(v *stubView) []Cmd {
		if v.keys == 1 {
			return nil
		}
		return []Cmd{{Quit: true}}
	}

	out := &sink{}
	done := make(chan int, 1)
	go func() { done <- Run(context.Background(), tty, out, io.Discard, time.Hour, v) }()

	// The first frame: the alternate screen, the hidden cursor, the frame.
	out.waitFor(t, "frame 80x24")
	first := out.String()
	for _, want := range []string{"\x1b[?1049h", "\x1b[?25l", "frame 80x24 keys=0"} {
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
	out.waitFor(t, "frame 100x30")

	// j is one key, so the next frame paints a different counter.
	before := out.String()
	if _, err := ptmx.Write([]byte("j")); err != nil {
		t.Fatal(err)
	}
	out.waitFor(t, "keys=1")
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
	if v.keys != 2 {
		t.Fatalf("the loop decoded %d keys, want j and ctrl+c", v.keys)
	}
	if !strings.Contains(out.String(), "\x1b[?25h\x1b[?1049l\x1b[0m") {
		t.Fatalf("the loop left the terminal on the alternate screen:\n%q", out.String())
	}
}

// TestLoopTakesTheScreenBackAfterAProgram drives the branch where a key asks
// for a program: the loop leaves the screen, runs it, enters the screen again,
// and paints the frame the answer belongs to. A loop that kept the closed
// terminal, or that never re-entered, paints nothing after the program.
func TestLoopTakesTheScreenBackAfterAProgram(t *testing.T) {
	ptmx, tty := openPTY(t)
	v := &stubView{cols: 80, rows: 24}
	v.onKey = func(v *stubView) []Cmd {
		if v.keys == 1 {
			return []Cmd{{Exec: &Exec{Args: []string{"true"}, Done: "program done"}}}
		}
		return nil
	}

	out := &sink{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- Run(ctx, tty, out, io.Discard, time.Hour, v) }()

	out.waitFor(t, "frame 80x24")
	if _, err := ptmx.Write([]byte("j")); err != nil {
		t.Fatal(err)
	}
	// The program ran when the loop left the screen and entered it again.
	deadline := time.Now().Add(3 * time.Second)
	for strings.Count(out.String(), enterScreen) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := strings.Count(out.String(), enterScreen); n != 2 {
		t.Fatalf("the loop entered the screen %d times, want 2: %q", n, out.String())
	}
	if n := strings.Count(out.String(), leaveScreen); n != 1 {
		t.Fatalf("the loop left the screen %d times, want 1 before it closes: %q", n, out.String())
	}
	// The program's answer is the notice the view shows next.
	notice, ok := v.lastNotice().(Notice)
	if !ok || notice.Text != "program done" || notice.Err != nil {
		t.Fatalf("the view got %+v, want the program's notice", v.lastNotice())
	}
	// The last frame after the program is a whole frame, not a stray escape.
	after := out.String()[strings.LastIndex(out.String(), enterScreen):]
	if !strings.Contains(after, "frame 80x24") {
		t.Fatalf("no frame after the program: %q", after)
	}

	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("the loop left %d, want 0", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a cancelled context did not end the loop")
	}
	// The terminal the loop held last is the one it gives back.
	if n := strings.Count(out.String(), leaveScreen); n != 2 {
		t.Fatalf("the loop left the screen %d times, want the program's and the exit's: %q", n, out.String())
	}
}

// TestLoopStopsWhenTheContextIsCancelled: a cancelled context ends the loop and
// leaves the screen the same way a quit does.
func TestLoopStopsWhenTheContextIsCancelled(t *testing.T) {
	_, tty := openPTY(t)
	v := &stubView{cols: 80, rows: 24}

	out := &sink{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- Run(ctx, tty, out, io.Discard, time.Hour, v) }()

	out.waitFor(t, "frame 80x24")
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("cancel left %d, want 0", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a cancelled context did not end the loop")
	}
	if !strings.Contains(out.String(), "\x1b[?1049l") {
		t.Fatal("the loop did not leave the alternate screen")
	}
}

// TestLoopTickRepaints: the ticker paints a frame on its own, with no key.
func TestLoopTickRepaints(t *testing.T) {
	_, tty := openPTY(t)
	v := &stubView{cols: 80, rows: 24}

	out := &sink{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- Run(ctx, tty, out, io.Discard, 20*time.Millisecond, v) }()

	out.waitFor(t, "frame 80x24")
	out.waitFor(t, "ticks=1")
	cancel()
	<-done
}

// A pty that reports no size is not a terminal size: the loop keeps the view's
// own geometry instead of drawing a frame one cell wide.
func TestLoopKeepsItsGeometryOnAZeroSizeTerminal(t *testing.T) {
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	defer func() { _ = ptmx.Close() }()
	defer func() { _ = tty.Close() }()
	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: 0, Rows: 0}); err != nil {
		t.Fatal(err)
	}
	v := &stubView{cols: 100, rows: 24}

	out := &sink{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- Run(ctx, tty, out, io.Discard, time.Hour, v) }()

	out.waitFor(t, "frame 100x24")
	if !strings.Contains(out.String(), strings.Repeat("─", 100)) {
		t.Fatalf("the frame did not keep the view's width:\n%q", out.String())
	}
	cancel()
	<-done
}

// TestRunErrorsSayDm: the loop is no longer one verb's, so its errors name the
// program, not the encounter verb.
func TestRunErrorsSayDm(t *testing.T) {
	defer swapTerm(t,
		func(int) (*term.State, error) { return nil, errors.New("not a terminal") },
		func(int) (int, int, error) { return 80, 24, nil },
		func(int, *term.State) error { return nil },
		func(chan<- os.Signal, ...os.Signal) {},
		func(chan<- os.Signal) {},
	)()

	var errOut strings.Builder
	if code := Run(context.Background(), os.Stdin, io.Discard, &errOut, time.Second, &stubView{}); code != 2 {
		t.Fatalf("Run with no terminal returned %d, want 2", code)
	}
	if got := errOut.String(); !strings.HasPrefix(got, "dm: ") {
		t.Fatalf("the loop's error reads %q, want a dm: line", got)
	}
}

// The stop-signal tests run Run in a child process. signal.Notify delivers to
// every channel in the process that asked for that signal, so a HUP sent to the
// test binary would race the other runners on the pool: two loops would end and
// the test could not tell which one it saw. A child is one process with one
// loop, so the signal reaches exactly the loop under test.
const runHelperEnv = "DM_TUI_RUN_HELPER"

// TestRunHelperProcess is the child half of the stop-signal tests. It is not a
// test: the parent starts it with -test.run pointed at this name and the
// signal it wants in the environment, and it exits with the loop's code.
func TestRunHelperProcess(t *testing.T) {
	sig := os.Getenv(runHelperEnv)
	if sig == "" {
		t.Skip("not the helper: the parent starts this name in a child process")
	}
	// The parent gave this process a pty on stdin, stdout and stderr, so the
	// loop's own descriptors are the terminal it is being tested on.
	v := &stubView{cols: 80, rows: 24}
	code := Run(context.Background(), os.Stdin, os.Stdout, os.Stderr, time.Hour, v)
	os.Exit(code)
}

// startRunHelper starts the child loop on the pty's slave side and returns the
// process, its master, and the slave the parent keeps open.
func startRunHelper(t *testing.T, sig syscall.Signal) (*exec.Cmd, *os.File) {
	t.Helper()
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: 80, Rows: 24}); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestRunHelperProcess$")
	// The child's own stdin and stdout are the slave: the loop reads keys from
	// it and writes its frames to it, so the parent reads both on the master.
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	cmd.Env = append(os.Environ(), runHelperEnv+"="+sig.String())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the loop helper: %v", err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
		_ = tty.Close()
		_ = ptmx.Close()
	})
	return cmd, ptmx
}

// readFrame reads the pty's output until it holds want, and returns everything
// read so far.
func readFrame(t *testing.T, ptmx *os.File, want string) string {
	t.Helper()
	var b strings.Builder
	deadline := time.Now().Add(5 * time.Second)
	buf := make([]byte, 4096)
	for time.Now().Before(deadline) {
		if strings.Contains(b.String(), want) {
			return b.String()
		}
		_ = ptmx.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
		n, err := ptmx.Read(buf)
		if n > 0 {
			b.Write(buf[:n])
		}
		if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			break
		}
	}
	t.Fatalf("%q never reached the terminal:\n%q", want, b.String())
	return b.String()
}

// stopSignalTest is the pair the brief asks for: one signal, the loop ends, the
// terminal is given back, and the exit code is 0.
func stopSignalTest(t *testing.T, sig syscall.Signal) {
	t.Helper()
	cmd, ptmx := startRunHelper(t, sig)
	// The child is a pty client, so its first frame is the frame the loop
	// painted after entering the alternate screen.
	seen := readFrame(t, ptmx, "frame 80x24")
	if !strings.Contains(seen, "\x1b[?1049h") {
		t.Fatalf("the child never entered the alternate screen:\n%q", seen)
	}
	if err := cmd.Process.Signal(sig); err != nil {
		t.Fatalf("send %v: %v", sig, err)
	}
	state, err := cmd.Process.Wait()
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	code := state.ExitCode()
	if code != 0 {
		t.Fatalf("%v left %d, want 0", sig, code)
	}
	// The terminal is given back: the leave sequence is the one the ctrl+c test
	// asserts, read from the pty after the loop returned.
	rest := readFrame(t, ptmx, "\x1b[?1049l")
	if !strings.Contains(rest, "\x1b[?25h\x1b[?1049l") {
		t.Fatalf("%v left the terminal on the alternate screen:\n%q", sig, rest)
	}
}

// TestLoopStopsOnSIGHUP: a hangup is the terminal going away, so it ends the
// loop the way a stop signal does, with the terminal restored and exit 0.
func TestLoopStopsOnSIGHUP(t *testing.T) {
	stopSignalTest(t, syscall.SIGHUP)
}

// TestLoopStopsOnSIGINT: the pair's other half, so a hangup that quietly
// stopped working is visible against the signal it must match.
func TestLoopStopsOnSIGINT(t *testing.T) {
	stopSignalTest(t, syscall.SIGINT)
}
