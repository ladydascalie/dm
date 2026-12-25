package planview

// The frames a command runs, with the flags already parsed by the router. The
// flags, the usage text and the encounter refusal stay in internal/dungeon;
// this is the model.
//
// The loop is the runtime's (internal/tui): stdin in raw mode, a decoded key
// stream, a full frame per change, the refresh ticker and SIGWINCH. A model
// never touches the terminal; it takes keys and answers and paints rows.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"dm/internal/plan"
	"dm/internal/tui"
)

// ViewOptions is one `dungeon view`: what the operator asked for, already
// parsed.
type ViewOptions struct {
	PlanPath    string
	StatePath   string
	Interval    time.Duration
	Backend     string
	Mode        string
	Detail      string
	Once        bool
	HideSettled bool
	Width       int
	Height      int
	// Choosing is every encounter under .dungeon when the operator named none:
	// the view opens a picker instead of guessing.
	Choosing []plan.Encounter
	// Session is the fleet and the focus, handed in by the router.
	Session Session
	Out     io.Writer
	ErrOut  io.Writer
}

// Run draws the plan view, once or live.
func Run(ctx context.Context, o ViewOptions) int {
	if len(o.Choosing) > 1 {
		pick := newViewModel(o.PlanPath, o.StatePath, o.Interval)
		pick.session = o.Session
		pick.backend = o.Backend
		pick.mode, pick.hideSettled = o.Mode, o.HideSettled
		pick.width, pick.height = o.Width, o.Height
		pick.choosing = o.Choosing
		if o.Once || !tui.IsTerminal(o.Out) {
			fmt.Fprint(o.Out, pick.View())
			return 0
		}
		return tui.Run(ctx, os.Stdin, o.Out, o.ErrOut, o.Interval, &planLive{m: pick})
	}

	m := newViewModel(o.PlanPath, o.StatePath, o.Interval)
	m.backend = o.Backend
	m.session = o.Session
	m.mode, m.hideSettled = o.Mode, o.HideSettled
	m.width, m.height = o.Width, o.Height
	m = m.applyRefresh(loadSnapshotFor(o.Session, o.PlanPath, o.StatePath, o.Backend))
	if o.Detail != "" {
		for i, id := range m.order {
			if id != o.Detail {
				continue
			}
			m.cursor, m.artIdx, m.cardID = i, 0, ""
			if l := m.snapLoop(id); l != nil {
				m.overlay, m.roundIdx = "loop", m.currentRoundIndex(*l)
			} else {
				m.overlay = "detail"
			}
		}
		if m.overlay == "" {
			fmt.Fprintf(o.ErrOut, "dungeon: unit %q is not visible\n", o.Detail)
			return 2
		}
	}
	if m.err != nil {
		fmt.Fprintf(o.ErrOut, "dungeon: %v\n", m.err)
		return 1
	}

	if o.Once || !tui.IsTerminal(o.Out) {
		fmt.Fprint(o.Out, m.View())
		return 0
	}
	return tui.Run(ctx, os.Stdin, o.Out, o.ErrOut, o.Interval, &planLive{m: m})
}

// FleetOptionsVM is one `dungeon fleet`, with the flags already parsed.
type FleetOptionsVM struct {
	Interval time.Duration
	Backend  string
	Once     bool
	AsJSON   bool
	Width    int
	Height   int
	// Roots is every repo the aggregate spans, read once per refresh so a repo
	// that starts a plan after the view opens appears without a restart. Nil is
	// the model's default: the working directory's nearest .dungeon.
	Roots func() []string
	// RunningOnly drops every encounter with no unit in play.
	RunningOnly bool
	// Session is the fleet and the focus, handed in by the router.
	Session Session
	Out     io.Writer
	ErrOut  io.Writer
}

// RunFleet draws every encounter in one pane.
func RunFleet(ctx context.Context, o FleetOptionsVM) int {
	m := newFleetViewModel(fleetViewSpec{
		Interval: o.Interval,
		Backend:  o.Backend,
		Roots:    o.Roots,
		Running:  o.RunningOnly,
	})
	m.session = o.Session
	m.width, m.height = o.Width, o.Height
	if !o.Once && !o.AsJSON && tui.IsTerminal(o.Out) {
		// A live view paints the frame it can build with no I/O and asks the
		// loop for the scan: the worktree list costs the second frame, not the
		// first. A pipe, --json and --once want the finished answer, so they
		// take the synchronous path below.
		return tui.Run(ctx, os.Stdin, o.Out, o.ErrOut, o.Interval, &fleetLive{m: m})
	}
	model := plan.BuildFleetModel(ctx, plan.FleetOptions{
		Roots:       callRoots(m.roots),
		RunningOnly: m.running,
		Cache:       m.cache,
	})
	if o.AsJSON {
		enc := json.NewEncoder(o.Out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(model); err != nil {
			fmt.Fprintf(o.ErrOut, "dungeon: %v\n", err)
			return 2
		}
		return 0
	}
	m.model = model
	m.modelAt = time.Now()
	keep := fleetFirstKey(model, m.expanded)
	m.rebuildOrder(keep)
	m.preview, m.previewHeader, m.previewErr = fleetPreview(ctx, o.Session, o.Backend, model, keep)
	// A frame with no terminal is text: the one-shot frame has always been
	// plain, so the painted runs are read back as text.
	fmt.Fprint(o.Out, tui.StripStyles(m.View()))
	return 0
}

// Frame renders one frame of the plan view at the given size: the table the
// `view --once` verb prints, for a caller that wants the rows without running a
// loop.
func Frame(planPath, statePath string, width, height int) string {
	m := newViewModel(planPath, statePath, time.Second)
	m.width, m.height = width, height
	m = m.applyRefresh(loadSnapshot(planPath, statePath))
	return m.View()
}

// planLive is the plan view as the loop sees it.
type planLive struct{ m viewModel }

func (p *planLive) Resize(cols, rows int) { p.m = p.m.resize(cols, rows) }

func (p *planLive) Key(k tui.Key) []tui.Cmd {
	next, action := p.m.key(k)
	p.m = next
	switch action {
	case keyQuit:
		return []tui.Cmd{{Quit: true}}
	case keyReload:
		return []tui.Cmd{{Read: func() any { return next.reload() }}}
	case keyFocus:
		return []tui.Cmd{{Read: func() any { return next.focus() }}}
	case keyExec:
		// The program is armed by the key, not read here: the loop hands the
		// terminal over and the notice comes back through Apply.
		if next.exec == nil {
			return nil
		}
		return []tui.Cmd{{Exec: next.exec}}
	}
	return nil
}

// Start asks for nothing: the plan view is opened with its snapshot already
// read, so its first frame is already the answer.
func (p *planLive) Start() []tui.Cmd { return nil }

func (p *planLive) Tick() []tui.Cmd {
	run := p.m
	return []tui.Cmd{{Read: func() any { return run.reload() }}}
}

func (p *planLive) Apply(msg any) {
	switch msg := msg.(type) {
	case refreshedMsg:
		p.m = p.m.applyRefresh(msg)
	case focusMsg:
		p.m = p.m.applyFocus(msg)
	case tui.Notice:
		p.m = p.m.applyExec(msg)
	}
}

func (p *planLive) Paint(w io.Writer) error { return WriteFrame(p.m, w) }

// fleetLive is the fleet view as the loop sees it.
type fleetLive struct{ m fleetViewModel }

func (f *fleetLive) Resize(cols, rows int) {
	f.m.width, f.m.height = cols, rows
	f.m.sizePlan()
}

func (f *fleetLive) Key(k tui.Key) []tui.Cmd { return fleetCmds(f.m.key(k)) }

// Start asks for the scan and marks the view loading, so the loop paints the
// empty fleet at once and the answer lands as the next frame.
func (f *fleetLive) Start() []tui.Cmd {
	f.m.loading = true
	return fleetCmds([]fleetCmd{f.m.refresh()})
}

func (f *fleetLive) Tick() []tui.Cmd {
	next, cmds := f.m.onTick()
	f.m = next
	return fleetCmds(cmds)
}

func (f *fleetLive) Apply(msg any) {
	// The loop's answer to a program is a tui.Notice; the fleet has its own
	// notice message, so the model keeps one vocabulary of messages.
	if n, ok := msg.(tui.Notice); ok {
		msg = fleetNoticeMsg{text: n.Text, err: n.Err}
	}
	next, _ := f.m.update(msg)
	f.m = next
}

func (f *fleetLive) Paint(w io.Writer) error {
	s := tui.NewScreen(max(1, f.m.width), max(1, f.m.height))
	f.m.fill(s)
	return s.Paint(w)
}

// fleetCmds turns the fleet's commands into the loop's.
func fleetCmds(cmds []fleetCmd) []tui.Cmd {
	out := make([]tui.Cmd, 0, len(cmds))
	for _, c := range cmds {
		switch {
		case c.quit:
			out = append(out, tui.Cmd{Quit: true})
		case c.exec != nil:
			out = append(out, tui.Cmd{Exec: c.exec})
		case c.read != nil:
			read := c.read
			out = append(out, tui.Cmd{Read: func() any { return read() }})
		}
	}
	return out
}
