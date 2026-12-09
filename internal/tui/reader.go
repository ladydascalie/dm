package tui

// The key reader the loop parks on the terminal. A pty read cannot be
// interrupted by a context, so the reader polls the tty and a cancel pipe
// together: the loop can take stdin back for a program without closing it, and
// without leaving a read parked where the program's keys will land.
//
// The reader never changes the flags of a descriptor it did not open. stdin and
// stdout can be one open file description, when a launcher dup'd a pty slave
// onto both, so SetNonblock on stdin also makes stdout non-blocking: a frame
// that fills the pty's buffer then fails with EAGAIN, and the loop ends as if
// the terminal had gone. So the reader opens its own handle on the same
// terminal (a non-blocking /dev/tty) for the pump, and the inherited stdin keeps
// the blocking mode the program ctrl+g hands the terminal to expects.
//
// When no controlling terminal can be opened, or /dev/tty names a different
// terminal than the one handed in, the fallback reads the inherited fd as it was
// found. Polling it first makes that safe: a blocking read after poll says the
// tty is readable returns, because the reader is the only reader. The handle the
// reader opened is closed on stop; the inherited fd is never closed.

import (
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

// openReaderTTY opens the process's controlling terminal as the reader's own
// handle: read-only, non-blocking, and closed on exec. A test replaces it to
// stand one in for /dev/tty, or to make the open fail so the fallback is
// covered.
var openReaderTTY = func() (*os.File, error) {
	return os.OpenFile("/dev/tty", os.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
}

// keyReader pumps one terminal's bytes into a channel until it is stopped. A
// reader is one life: start it once, stop it once, then start it again for the
// next life with a fresh channel and cancel pipe.
type keyReader struct {
	in   *os.File // the inherited terminal; its flags are never touched
	fd   int      // the descriptor the pump polls and reads
	own  *os.File // the reader's own handle on the terminal, when it has one
	keys chan []byte
	// cancel is the read end of the pipe the poll watches; wake is the write
	// end, and closing it unblocks the poll.
	cancel *os.File
	wake   *os.File
	done   chan struct{}
	// ended is closed by the pump when the terminal goes, which ends the loop
	// the way a closed stdin ended the program this loop replaced. It is nil
	// between lives, so the loop's select does not fire on a stopped reader.
	ended chan struct{}
	wg    sync.WaitGroup
}

// newKeyReader is a reader for in. It holds the terminal only after start.
func newKeyReader(in *os.File) *keyReader {
	return &keyReader{in: in, fd: int(in.Fd())}
}

// start gives the reader the terminal: the cancel pipe is made, the reader's own
// handle is opened when the process has a controlling terminal, and the pump
// takes that handle. No descriptor the reader did not open is reflagged, so a
// failed start leaves every terminal fd as it was found.
func (kr *keyReader) start() error {
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	kr.own = ownTTY(kr.in)
	kr.fd = int(kr.in.Fd())
	if kr.own != nil {
		kr.fd = int(kr.own.Fd())
	}
	kr.cancel, kr.wake = r, w
	kr.keys = make(chan []byte, 64)
	kr.done = make(chan struct{})
	kr.ended = make(chan struct{})
	kr.wg.Add(1)
	go kr.pump()
	return nil
}

// ownTTY opens the reader's own handle on the same terminal as in, or nil when
// the process has none: the open failed, or /dev/tty names a different terminal
// than the one handed in, which a reader must not read instead.
func ownTTY(in *os.File) *os.File {
	f, err := openReaderTTY()
	if err != nil {
		return nil
	}
	if !sameTerminal(f, in) {
		_ = f.Close()
		return nil
	}
	return f
}

// sameTerminal reports whether a and b are two handles on one terminal.
func sameTerminal(a, b *os.File) bool {
	ai, err := a.Stat()
	if err != nil {
		return false
	}
	bi, err := b.Stat()
	if err != nil {
		return false
	}
	return os.SameFile(ai, bi)
}

// stop ends the pump and closes the handle the reader opened. The inherited fd
// is not closed and not reflagged: the program that takes stdin next reads the
// terminal the way it found it. A reader that was never started, or already
// stopped, is a no-op.
func (kr *keyReader) stop() {
	if kr.cancel == nil {
		return
	}
	_ = kr.wake.Close()
	close(kr.done)
	kr.wg.Wait()
	_ = kr.cancel.Close()
	if kr.own != nil {
		_ = kr.own.Close()
		kr.own = nil
	}
	kr.fd = int(kr.in.Fd())
	close(kr.keys)
	kr.cancel, kr.wake, kr.done, kr.ended = nil, nil, nil, nil
}

// pump is one life of the reader: it polls the tty and the cancel pipe, and
// sends whatever the tty returns. A read that reports EAGAIN is retried on the
// next poll, whether the descriptor it reads is the reader's own non-blocking
// handle or an inherited one found non-blocking.
func (kr *keyReader) pump() {
	defer kr.wg.Done()
	ended, keys, done := kr.ended, kr.keys, kr.done
	defer close(ended)

	fds := []unix.PollFd{
		{Fd: int32(kr.fd), Events: unix.POLLIN},
		{Fd: int32(kr.cancel.Fd()), Events: unix.POLLIN},
	}
	buf := make([]byte, 4096)
	for {
		if _, err := unix.Poll(fds, -1); err != nil {
			if err == unix.EINTR {
				continue
			}
			return
		}
		// The cancel pipe is read first: a stop must not queue a key the loop
		// is about to hand to a program.
		if fds[1].Revents != 0 {
			return
		}
		if fds[0].Revents&(unix.POLLIN|unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) == 0 {
			continue
		}
		// A blocking read is safe here, even on the inherited fd: poll said the
		// terminal has bytes, and this reader is the only reader it has.
		n, err := unix.Read(kr.fd, buf)
		if n > 0 {
			select {
			case keys <- append([]byte(nil), buf[:n]...):
			case <-done:
				return
			}
		}
		if err != nil {
			if err == unix.EAGAIN || err == unix.EINTR {
				continue
			}
			return
		}
		if n == 0 {
			// A tty that answers zero bytes is gone.
			return
		}
	}
}
