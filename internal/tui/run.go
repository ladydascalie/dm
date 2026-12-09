package tui

// The terminal loop every view runs on: stdin in raw mode, a decoded key
// stream, a full frame per change, the refresh ticker, SIGWINCH, and the one
// operation that hands the terminal to a process. It knows no plan and no dev
// fact: a view is a Live, and it takes keys and answers and paints rows.

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"
)

// Live is the view contract: it takes a size, a key and an answer, asks for
// work on a tick, and paints one frame.
type Live interface {
	Resize(cols, rows int)
	Key(k Key) []Cmd
	// Start is the work the view wants before its first frame. A view that can
	// draw without I/O asks for its load here, so the scan costs a later frame
	// and never the first. A view opened with its answer already read asks for
	// nothing.
	Start() []Cmd
	Tick() []Cmd
	Apply(msg any)
	Paint(w io.Writer) error
}

// Cmd is one thing a key or a tick asks the loop for, besides the repaint.
// Exactly one field is set; the zero value is nothing to do. A read runs off
// the key path and its answer comes back through Apply; a process runs with
// the terminal in its hands; quit ends the loop.
type Cmd struct {
	Read func() any
	Exec *Exec
	Quit bool
}

// Exec is a program the loop runs with the terminal in its hands: the hunk
// session, which no renderer can own. Done is the notice when the program exits
// clean; Fail is the notice's label when it does not.
type Exec struct {
	Args []string
	Dir  string
	Done string
	Fail string
}

// Notice is one program's answer, the message the view shows when the terminal
// is back.
type Notice struct {
	Text string
	Err  error
}

// Run draws one view on the terminal until it quits. The terminal is restored
// on every path out, including the ones the operator did not choose.
func Run(ctx context.Context, in *os.File, out, errOut io.Writer, interval time.Duration, view Live) int {
	if interval <= 0 {
		interval = time.Second
	}
	term, err := OpenTerminal(in)
	if err != nil {
		fmt.Fprintf(errOut, "dm: %v\n", err)
		return 2
	}
	r := &liveRun{
		ctx: ctx, in: in, out: out, errOut: errOut,
		view: view, answers: make(chan any, 16), term: term,
	}
	// Close the terminal the loop is holding when it leaves, which is not always
	// the one it opened: a program that took the terminal gives it back.
	defer func() { _ = r.term.Close() }()

	if cols, rows := r.term.Size(); cols > 0 && rows > 0 {
		view.Resize(cols, rows)
	}
	if err := Enter(out); err != nil {
		fmt.Fprintf(errOut, "dm: %v\n", err)
		return 2
	}
	defer func() { _ = Leave(out) }()
	// The mouse is the view's, not the loop's: only a view that implements
	// MouseView gets the terminal's button reports, and they are stopped before
	// the screen goes back. A view that does not ask sees the same bytes it
	// always saw.
	if _, ok := view.(MouseView); ok {
		r.mouse = true
		_ = EnterMouse(out)
		defer func() { _ = LeaveMouse(out) }()
	}

	reader := newKeyReader(in)
	if err := reader.start(); err != nil {
		fmt.Fprintf(errOut, "dm: %v\n", err)
		return 2
	}
	r.reader = reader
	// The reader is stopped before the terminal goes to a program, because a
	// read left parked on the tty would steal the program's keys. It is started
	// again, on the same open fd, when the program gives the terminal back.
	defer reader.stop()
	// SIGWINCH re-reads the size; a stop signal ends the loop with the terminal
	// restored, which an unhandled signal would not.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(stop)

	// The view's own start work, then the first frame: a slow read is one frame
	// behind the operator instead of one frame in front of them.
	r.exec(view.Start())
	if r.quit {
		return liveExit(r.failed, errOut)
	}
	if !r.paint() {
		return 0
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	return r.loop(stop, ticker)
}

// liveRun is the state one live loop carries between frames: the terminal it
// holds, the view it drives, and the first key or tick that asked to quit.
type liveRun struct {
	ctx     context.Context
	in      *os.File
	out     io.Writer
	errOut  io.Writer
	view    Live
	answers chan any
	term    *Terminal
	reader  *keyReader
	// mouse says the view asked for the terminal's button reports, so the loop
	// must stop them before a program takes the screen and start them again
	// after it gives the screen back.
	mouse  bool
	quit   bool
	failed error
}

// paint draws one frame. A frame that cannot be written means the terminal is
// gone: there is nothing left to draw on, so the loop ends.
func (r *liveRun) paint() bool { return r.view.Paint(r.out) == nil }

// loop reads keys, answers and ticks until the view quits or the terminal goes.
func (r *liveRun) loop(stop <-chan os.Signal, ticker *time.Ticker) int {
	var pending []byte
	for {
		select {
		case <-r.ctx.Done():
			return 0

		case <-stop:
			return 0

		case chunk, ok := <-r.reader.keys:
			if !ok {
				return 0
			}
			pending = append(pending, chunk...)
			var decoded []Key
			decoded, pending = DecodeAll(pending)
			for _, k := range decoded {
				if k.Mouse != nil {
					// A view that did not ask for the mouse never enabled it, so
					// a report it somehow received is dropped here.
					if mv, ok := r.view.(MouseView); ok {
						r.exec(mv.Mouse(*k.Mouse))
					}
				} else {
					r.exec(r.view.Key(k))
				}
				if r.quit {
					return liveExit(r.failed, r.errOut)
				}
			}
			if !r.paint() {
				return 0
			}

		case <-r.reader.ended:
			// The terminal went away under the reader, which ends the loop the
			// way a closed stdin ended the program this loop replaced.
			return 0

		case msg := <-r.answers:
			r.view.Apply(msg)
			if !r.paint() {
				return 0
			}

		case <-ticker.C:
			r.exec(r.view.Tick())
			if r.quit {
				return liveExit(r.failed, r.errOut)
			}
			if !r.paint() {
				return 0
			}

		case <-r.term.Resized():
			r.resize()
			if !r.paint() {
				return 0
			}
		}
	}
}

// resize fits the view to the terminal. A pty that reports no size is not a
// terminal size: the model keeps the geometry it was built with rather than
// drawing a frame one cell wide.
func (r *liveRun) resize() {
	if cols, rows := r.term.Size(); cols > 0 && rows > 0 {
		r.view.Resize(cols, rows)
	}
}

// exec does the work one key or tick asked for. quit ends the loop; a failure
// to take the terminal back after a program is fatal to it.
func (r *liveRun) exec(cmds []Cmd) {
	for _, cmd := range cmds {
		switch {
		case cmd.Quit:
			r.quit = true
		case cmd.Read != nil:
			read := cmd.Read
			go func() { r.answers <- read() }()
		case cmd.Exec != nil:
			// The program needs the terminal: give it back, run it, and take
			// the screen again. Its notice is the next thing the model sees, so
			// a failure is reported where the keys are.
			// The program gets a plain terminal: a mouse report addressed to the
			// view would land in its input.
			if r.mouse {
				_ = LeaveMouse(r.out)
			}
			_ = Leave(r.out)
			// Stop the reader before the program runs: a read parked on the tty
			// would take the keys the program is waiting for. The fd stays open
			// and blocking, so the program's stdin is the terminal.
			r.reader.stop()
			_ = r.term.Close()
			msg := runProcess(cmd.Exec, r.in, r.out, r.errOut)
			term, err := OpenTerminal(r.in)
			if err == nil {
				// The loop holds the terminal the program just gave back, so
				// the close on the way out restores that one.
				r.term = term
				if err = Enter(r.out); err == nil && r.mouse {
					_ = EnterMouse(r.out)
				}
			}
			if err != nil {
				r.failed = err
				r.quit = true
				return
			}
			r.resize()
			// A fresh reader on the same fd: the stopped one closed its channel.
			if err := r.reader.start(); err != nil {
				r.failed = err
				r.quit = true
				return
			}
			r.view.Apply(msg)
		}
		if r.quit {
			return
		}
	}
}

// liveExit is the loop's answer once it stopped for a reason it did not choose.
func liveExit(failed error, errOut io.Writer) int {
	if failed == nil {
		return 0
	}
	fmt.Fprintf(errOut, "dm: %v\n", failed)
	return 2
}

// runProcess runs one program with the terminal in its hands: cooked, on the
// main screen, drawing whatever it likes. The answer is the notice the view
// shows when it comes back.
func runProcess(p *Exec, in *os.File, out, errOut io.Writer) any {
	cmd := exec.Command(p.Args[0], p.Args[1:]...)
	cmd.Dir = p.Dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, errOut
	if err := cmd.Run(); err != nil {
		return Notice{Text: p.Fail, Err: err}
	}
	return Notice{Text: p.Done}
}
