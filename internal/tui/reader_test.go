package tui

// The reader's tests and the loop's gone-terminal tests. stdin and stdout can be
// one open file description, when a pty slave is dup'd onto both, so a reader
// that reflags its descriptor also reflags the frame's writer. These tests hold
// that description still, and hold a frame larger than the pty's buffer against
// it: the loop must wait, not end.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// frameEnd is the tail of bigFrameView's frame, so a reader of the master knows
// the whole frame has arrived.
const frameEnd = "FRAME-END"

// flagsOf reads the file status flags of fd.
func flagsOf(t *testing.T, fd int) int {
	t.Helper()
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		t.Fatalf("fcntl F_GETFL: %v", err)
	}
	return flags
}

// rawTTY puts the test's terminal in raw mode, so one key is one read the way
// the loop reads it, and returns the terminal to the way it was. The loop makes
// stdin raw before the reader starts; the reader alone is tested here.
func rawTTY(t *testing.T, tty *os.File) {
	t.Helper()
	state, err := term.MakeRaw(int(tty.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = term.Restore(int(tty.Fd()), state) })
}

// openSlave is a reader's own handle on the test's terminal, the way the reader
// opens /dev/tty: same terminal, separate description, non-blocking.
func openSlave(tty *os.File) func() (*os.File, error) {
	return func() (*os.File, error) {
		return os.OpenFile(tty.Name(), os.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	}
}

// noControllingTTY is the fallback: an open of /dev/tty that fails.
func noControllingTTY() (*os.File, error) {
	return nil, errors.New("no controlling terminal")
}

// noControlling is noControllingTTY as the reader's per-start opener.
func noControlling(*os.File) func() (*os.File, error) { return noControllingTTY }

// TestReaderLeavesTheInheritedTerminalAlone: the reader pumps from a handle it
// opened itself, and never reflags the descriptor it was handed, because that
// descriptor may be stdout's as well. The fallback, with no controlling
// terminal to open, leaves the inherited descriptor alone too, blocking or not.
func TestReaderLeavesTheInheritedTerminalAlone(t *testing.T) {
	cases := []struct {
		name     string
		opener   func(*os.File) func() (*os.File, error)
		blocking bool
		own      bool
	}{
		{"own handle, inherited blocking", openSlave, true, true},
		{"own handle, inherited non-blocking", openSlave, false, true},
		{"fallback, inherited blocking", noControlling, true, false},
		{"fallback, inherited non-blocking", noControlling, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ptmx, tty := openPTY(t)
			rawTTY(t, tty)
			dupFd, err := unix.Dup(int(tty.Fd()))
			if err != nil {
				t.Fatal(err)
			}
			in := os.NewFile(uintptr(dupFd), "stdin-dup")
			t.Cleanup(func() { _ = in.Close() })
			if !c.blocking {
				if err := unix.SetNonblock(dupFd, true); err != nil {
					t.Fatal(err)
				}
			}
			before := flagsOf(t, dupFd)

			old := openReaderTTY
			openReaderTTY = c.opener(tty)
			t.Cleanup(func() { openReaderTTY = old })

			kr := newKeyReader(in)
			if err := kr.start(); err != nil {
				t.Fatalf("start: %v", err)
			}
			if got := flagsOf(t, dupFd); got != before {
				t.Fatalf("start reflagged the inherited terminal: %#x, want %#x", got, before)
			}
			if c.own {
				if kr.own == nil {
					t.Fatal("the reader did not open a handle on the same terminal")
				}
				if kr.fd == dupFd {
					t.Fatal("the pump reads the inherited descriptor")
				}
				if got := flagsOf(t, kr.fd); got&unix.O_NONBLOCK == 0 {
					t.Fatal("the reader's own handle is not non-blocking")
				}
			} else {
				if kr.own != nil {
					t.Fatal("the reader opened a handle with no controlling terminal")
				}
				if kr.fd != dupFd {
					t.Fatal("the pump does not read the inherited descriptor")
				}
			}

			// The pump reads a key either way: the own handle and the inherited
			// one read the same terminal.
			if _, err := ptmx.Write([]byte("j")); err != nil {
				t.Fatal(err)
			}
			select {
			case got := <-kr.keys:
				if string(got) != "j" {
					t.Fatalf("the pump read %q, want j", got)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("the pump did not read the key")
			}

			kr.stop()
			if got := flagsOf(t, dupFd); got != before {
				t.Fatalf("stop reflagged the inherited terminal: %#x, want %#x", got, before)
			}
			if kr.own != nil || kr.cancel != nil {
				t.Fatal("stop left the reader's handle open")
			}
		})
	}
}

// bigFrameView paints one frame larger than a pty's buffer, in one write, and
// keeps its geometry behind a lock so the test can read it while the loop
// paints.
type bigFrameView struct {
	mu         sync.Mutex
	cols, rows int
	frames     int
}

func (v *bigFrameView) Resize(cols, rows int) {
	v.mu.Lock()
	v.cols, v.rows = cols, rows
	v.mu.Unlock()
}

func (v *bigFrameView) Key(Key) []Cmd { return nil }

func (v *bigFrameView) Start() []Cmd { return nil }

func (v *bigFrameView) Tick() []Cmd { return nil }

func (v *bigFrameView) Apply(any) {}

func (v *bigFrameView) Paint(w io.Writer) error {
	v.mu.Lock()
	v.frames++
	v.mu.Unlock()
	_, err := io.WriteString(w, v.frame())
	return err
}

// frame is the frame's bytes: every row painted, then the tail marker.
func (v *bigFrameView) frame() string {
	v.mu.Lock()
	cols, rows := v.cols, v.rows
	v.mu.Unlock()
	var b strings.Builder
	fmt.Fprintf(&b, "frame %dx%d\n", cols, rows)
	for y := 1; y < rows; y++ {
		fmt.Fprintf(&b, "\x1b[%d;1H", y+1)
		b.WriteString(strings.Repeat("─", cols))
	}
	b.WriteString("\x1b[0m" + frameEnd)
	return b.String()
}

// drainText reads from r until done is true of what it has read, and fails when
// the deadline passes first.
func drainText(t *testing.T, r *os.File, done func(string) bool) string {
	t.Helper()
	fd := int(r.Fd())
	deadline := time.Now().Add(5 * time.Second)
	var b strings.Builder
	buf := make([]byte, 4096)
	for !done(b.String()) {
		left := time.Until(deadline)
		if left <= 0 {
			t.Fatalf("%q never arrived; %d bytes read: %q", frameEnd, b.Len(), b.String())
		}
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, int(left.Milliseconds())+1)
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			t.Fatalf("poll: %v", err)
		}
		if n == 0 {
			continue
		}
		nr, err := unix.Read(fd, buf)
		if nr > 0 {
			b.Write(buf[:nr])
		}
		if err != nil && err != unix.EAGAIN && err != unix.EINTR {
			t.Fatalf("read: %v", err)
		}
	}
	return b.String()
}

// TestLoopKeepsAFrameBiggerThanThePTYBuffer is the failing pane: a pty whose
// slave is dup'd onto stdin and stdout, a frame larger than the pty's buffer,
// and nobody draining the master. The loop must still be there, the shared
// description must still be blocking, and the whole frame must arrive once the
// master drains.
func TestLoopKeepsAFrameBiggerThanThePTYBuffer(t *testing.T) {
	ptmx, tty := openPTY(t)
	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: 300, Rows: 40}); err != nil {
		t.Fatal(err)
	}
	dupFd, err := unix.Dup(int(tty.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	out := os.NewFile(uintptr(dupFd), "stdout-dup")
	t.Cleanup(func() { _ = out.Close() })

	// The fallback is the reader this pane runs on: the pty is not the test
	// process's controlling terminal, so there is nothing else to open.
	old := openReaderTTY
	openReaderTTY = noControllingTTY
	t.Cleanup(func() { openReaderTTY = old })

	v := &bigFrameView{}
	errOut := &sink{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- Run(ctx, tty, out, errOut, time.Hour, v) }()

	// Nothing drains the master, so the frame cannot fit: the loop must be
	// waiting, not ended, and the description stdin and stdout share must still
	// be blocking.
	select {
	case code := <-done:
		t.Fatalf("the loop ended with %d while the frame was still buffered: %q", code, errOut.String())
	case <-time.After(300 * time.Millisecond):
	}
	if got := flagsOf(t, dupFd); got&unix.O_NONBLOCK != 0 {
		t.Fatalf("the reader made the shared description non-blocking: %#x", got)
	}

	// Drain the master: the whole frame arrives and the loop lives.
	want := v.frame()
	got := drainText(t, ptmx, func(s string) bool { return strings.Contains(s, frameEnd) })
	if !strings.Contains(got, want) {
		t.Fatalf("the frame did not arrive whole: %d bytes read for a frame of %d:\n%q",
			len(got), len(want), got)
	}
	select {
	case code := <-done:
		t.Fatalf("the loop ended with %d after the frame arrived: %q", code, errOut.String())
	default:
	}
	if v.frames != 1 {
		t.Fatalf("the view painted %d frames, want the one", v.frames)
	}

	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("a cancelled context left %d, want 0", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a cancelled context did not end the loop")
	}
	if got := errOut.String(); got != "" {
		t.Fatalf("the loop reported %q, want no terminal-gone line", got)
	}
	if got := flagsOf(t, dupFd); got&unix.O_NONBLOCK != 0 {
		t.Fatalf("the loop left the shared description non-blocking: %#x", got)
	}
}

// TestFrameWriterWaitsOutAFullTerminal: a paint that hits EAGAIN waits for the
// terminal to take the frame and finishes it. Only a real error ends it, and a
// gone terminal is that error.
func TestFrameWriterWaitsOutAFullTerminal(t *testing.T) {
	ptmx, tty := openPTY(t)
	dupFd, err := unix.Dup(int(tty.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	out := os.NewFile(uintptr(dupFd), "stdout-dup")
	defer func() { _ = out.Close() }()
	if err := unix.SetNonblock(dupFd, true); err != nil {
		t.Fatal(err)
	}

	// Fill the pty's output buffer until it refuses another byte.
	filler := []byte(strings.Repeat("0123456789", 4096))
	for {
		_, werr := out.Write(filler)
		if errors.Is(werr, unix.EAGAIN) {
			break
		}
		if werr != nil {
			t.Fatalf("filling the pty: %v", werr)
		}
	}

	// The frame cannot fit either. It must wait, not fail.
	frame := []byte(strings.Repeat("ABCDEFGHIJ", 1024) + frameEnd)
	fw := newFrameWriter(out)
	type answer struct {
		n   int
		err error
	}
	wrote := make(chan answer, 1)
	go func() {
		n, err := fw.Write(frame)
		wrote <- answer{n, err}
	}()
	select {
	case a := <-wrote:
		t.Fatalf("a frame on a full terminal returned %d, %v; want it to wait", a.n, a.err)
	case <-time.After(200 * time.Millisecond):
	}

	// Draining the master lets the frame finish, whole and in order.
	got := drainText(t, ptmx, func(s string) bool { return strings.Contains(s, frameEnd) })
	if !strings.HasSuffix(got, string(frame)) {
		t.Fatalf("the frame ended %q, want the whole frame", tail(got, 64))
	}
	select {
	case a := <-wrote:
		if a.err != nil || a.n != len(frame) {
			t.Fatalf("the frame returned %d, %v; want %d, nil", a.n, a.err, len(frame))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the frame never finished")
	}

	// A master closed under the slave is a real error, not a wait.
	if err := ptmx.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte("last")); err == nil {
		t.Fatal("a write to a terminal that has gone returned nil")
	}
}

// tail is the last n bytes of s, for a failure message.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// TestLoopSaysWhenTheTerminalGoes: a loop that ends because the terminal went
// says so on stderr, so an exit 0 cannot hide it.
func TestLoopSaysWhenTheTerminalGoes(t *testing.T) {
	ptmx, tty := openPTY(t)
	v := &stubView{cols: 80, rows: 24}
	out := &sink{}
	errOut := &sink{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- Run(ctx, tty, out, errOut, time.Hour, v) }()

	out.waitFor(t, "frame 80x24")
	if err := ptmx.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("a gone terminal left %d, want 0", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("closing the terminal did not end the loop")
	}
	if got := errOut.String(); !strings.Contains(got, "the terminal went away") {
		t.Fatalf("the loop exited silently: stderr is %q", got)
	}
	if n := strings.Count(errOut.String(), "the terminal went away"); n != 1 {
		t.Fatalf("the loop said the terminal went %d times, want once: %q", n, errOut.String())
	}
}
