package tui

// The key reader the loop parks on the terminal. A pty read cannot be
// interrupted by a context, so the reader polls the tty and a cancel pipe
// together: the loop can take stdin back for a program without closing it, and
// without leaving a read parked where the program's keys will land.
//
// The fd is non-blocking while the reader owns it, because a blocking read
// cannot be cancelled. stop puts it back to blocking, and leaves it open, so
// the program that takes stdin next reads it the way it expects.

import (
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

// keyReader pumps one terminal's bytes into a channel until it is stopped. A
// reader is one life: start it once, stop it once, then start it again for the
// next life with a fresh channel and cancel pipe.
type keyReader struct {
	fd     int
	keys   chan []byte
	cancel *os.File // the read end of the pipe the poll watches
	wake   *os.File // the write end; closing it unblocks the poll
	done   chan struct{}
	// ended is closed by the pump when the terminal goes, which ends the loop
	// the way a closed stdin ended the program this loop replaced. It is nil
	// between lives, so the loop's select does not fire on a stopped reader.
	ended chan struct{}
	wg    sync.WaitGroup
}

// newKeyReader is a reader for in. It holds the terminal only after start.
func newKeyReader(in *os.File) *keyReader {
	return &keyReader{fd: int(in.Fd())}
}

// start gives the reader the terminal: the fd becomes non-blocking, the cancel
// pipe is made, and the pump takes the fd. A failure leaves the fd blocking and
// the reader unstarted.
func (kr *keyReader) start() error {
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	if err := unix.SetNonblock(kr.fd, true); err != nil {
		_ = r.Close()
		_ = w.Close()
		return err
	}
	kr.cancel, kr.wake = r, w
	kr.keys = make(chan []byte, 64)
	kr.done = make(chan struct{})
	kr.ended = make(chan struct{})
	kr.wg.Add(1)
	go kr.pump()
	return nil
}

// stop ends the pump and leaves the fd blocking again for the program that
// takes stdin next. The fd is not closed: closing stdin would break the
// program. A reader that was never started, or already stopped, is a no-op.
func (kr *keyReader) stop() {
	if kr.cancel == nil {
		return
	}
	_ = kr.wake.Close()
	close(kr.done)
	kr.wg.Wait()
	_ = kr.cancel.Close()
	close(kr.keys)
	kr.cancel, kr.wake, kr.done, kr.ended = nil, nil, nil, nil
	_ = unix.SetNonblock(kr.fd, false)
}

// pump is one life of the reader: it polls the tty and the cancel pipe, and
// sends whatever the tty returns.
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
