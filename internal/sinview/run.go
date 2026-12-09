package sinview

// The sin view's front door: one frame, or the loop. A run on a terminal opens
// the runtime's loop, and the model above it implements the runtime's Live
// interface. A pipe or --once wants the finished frame instead.

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"dm/internal/tui"
)

// Options is what the command hands the view. A zero width or height keeps the
// default frame; --once and a pipe take the synchronous path.
type Options struct {
	Once     bool
	Width    int
	Height   int
	Session  string
	Interval time.Duration
	Out      io.Writer
	ErrOut   io.Writer
}

// Run draws the sin frame, once or live. The view reads nothing, so the first
// frame is already the whole answer.
func Run(ctx context.Context, o Options) int {
	m := newModel(o.Session)
	if o.Width > 0 {
		m.cols = o.Width
	}
	if o.Height > 0 {
		m.rows = o.Height
	}
	if !o.Once && tui.IsTerminal(o.Out) {
		return tui.Run(ctx, os.Stdin, o.Out, o.ErrOut, o.Interval, &live{m: m})
	}
	fmt.Fprint(o.Out, m.view())
	return 0
}

// live is the model as the loop sees it.
type live struct{ m model }

func (l *live) Resize(cols, rows int) { l.m.cols, l.m.rows = cols, rows }

// Key applies one key. Quit is the only command the shell asks the loop for:
// it reads nothing and ticks nothing.
func (l *live) Key(k tui.Key) []tui.Cmd {
	next, action := l.m.key(k)
	l.m = next
	if action == actionQuit {
		return []tui.Cmd{{Quit: true}}
	}
	return nil
}

// Start asks for nothing: the frame is hardcoded, so the first frame is the
// answer.
func (l *live) Start() []tui.Cmd { return nil }

// Tick asks for nothing: a static frame has no state behind it to refresh.
func (l *live) Tick() []tui.Cmd { return nil }

// Apply takes no answers: the view never asks a question.
func (l *live) Apply(any) {}

func (l *live) Paint(w io.Writer) error { return l.m.paint(w) }
