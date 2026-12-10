package sinview

// The sin view's front door: one frame, or the loop. A run on a terminal opens
// the runtime's loop, and the model above it implements the runtime's Live
// interface. A pipe or --once wants the finished frame instead.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"dm/internal/sin"
	"dm/internal/tui"
)

// Options is what the command hands the view. A zero width or height keeps the
// default frame; --once and a pipe take the synchronous path. A headless switch
// answers instead of drawing.
type Options struct {
	Once    bool
	Width   int
	Height  int
	Session string
	// Resume starts with the session picker open, so a run chooses which of
	// this workspace's sessions to continue instead of always taking main.
	Resume bool
	// Rounds is this run's turn cap: how many rounds the gate lets the turn
	// run before it asks. Zero leaves the config to decide, and the config's
	// own zero is no cap, so an unflagged run runs until the model stops.
	Rounds   int
	Interval time.Duration
	Out      io.Writer
	ErrOut   io.Writer
	Headless Headless
}

// streamBuffer is what a turn writes between ticks: the answer and the
// reasoning, buffered so the loop owns the only writer to the model.
type streamBuffer struct {
	mu      sync.Mutex
	text    strings.Builder
	think   strings.Builder
	stepped bool
	active  bool
}

// start arms the buffer for one turn and drops whatever the last one left.
func (b *streamBuffer) start() {
	b.mu.Lock()
	b.text.Reset()
	b.think.Reset()
	b.stepped = false
	b.active = true
	b.mu.Unlock()
}

// settle stops the buffer and discards its tail. A chunk that arrives after the
// turn has settled is stale: the log holds the answer, and draining the tail
// would paint it twice.
func (b *streamBuffer) settle() {
	b.mu.Lock()
	b.text.Reset()
	b.think.Reset()
	b.stepped = false
	b.active = false
	b.mu.Unlock()
}

func (b *streamBuffer) pushText(s string) {
	b.mu.Lock()
	if b.active {
		b.text.WriteString(s)
	}
	b.mu.Unlock()
}

func (b *streamBuffer) pushThink(s string) {
	b.mu.Lock()
	if b.active {
		b.think.WriteString(s)
	}
	b.mu.Unlock()
}

// drain hands the loop everything buffered since the last tick.
func (b *streamBuffer) drain() (text, think string, stepped bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	text, think, stepped = b.text.String(), b.think.String(), b.stepped
	b.text.Reset()
	b.think.Reset()
	b.stepped = false
	return text, think, stepped
}

// step drops the streamed tail once the loop has written it to the log: the
// transcript renders the finished text from there, and a second copy would
// show the answer twice.
func (b *streamBuffer) step(sin.Turn) {
	b.mu.Lock()
	if b.active {
		b.text.Reset()
		b.think.Reset()
		b.stepped = true
	}
	b.mu.Unlock()
}

// Run draws the sin view, once or live. The live path loads sin's config and
// prompts, opens the session log, and builds the agent with dm's adapters.
func Run(ctx context.Context, o Options) int {
	if o.Out == nil {
		o.Out = os.Stdout
	}
	if o.ErrOut == nil {
		o.ErrOut = os.Stderr
	}
	// A run that names no session continues nothing. The id stays empty here and
	// is resolved once the session root is known: a door that writes mints a
	// fresh log, and a door that only reads reports the one this workspace
	// touched last.
	id := o.Session
	// The id names a file under the state directory, so a path-like one must be
	// refused before it is opened, not joined and opened.
	if id != "" && !validSessionID(id) {
		fmt.Fprintf(o.ErrOut, "sin: bad session name %q\n", id)
		return 1
	}
	// The frame and the pool's note share one lock: a line between two frame
	// writes must not land inside a frame.
	mu := &sync.Mutex{}
	// A pane starts its session's pool before it opens anything, so the first
	// build dials a host that is already coming up. One attempt, in the
	// background: the screen never waits for it.
	poolAuto.start(o.ErrOut, mu, os.Getenv("DM_SESSION"))

	// A headless run never paints, so it skips the model and the frame.
	if o.Headless.Active() {
		return runHeadless(ctx, o, id)
	}
	m := newModel(id)
	if o.Width > 0 {
		m.cols = o.Width
	}
	if o.Height > 0 {
		m.rows = o.Height
	}

	// A key is what a turn needs, not what a frame needs. A snapshot prints
	// from the log with no key at all.
	cfg, cfgErr := sin.LoadConfig()
	// A refused file is refused before the frame, the report and the turn: it
	// leaves nothing to print, because the loader drops the half-built config.
	if refuseConfig(o.ErrOut, cfgErr) {
		return 1
	}
	interactive := !o.Once && tui.IsTerminal(o.Out)
	if cfg.State == "" {
		fmt.Fprintf(o.ErrOut, "sin: no session directory: %v\n", cfgErr)
		return 1
	}
	if interactive && cfgErr != nil {
		fmt.Fprintf(o.ErrOut, "sin: %v\n", cfgErr)
		return 1
	}
	m.modelID = cfg.Model
	m.window = cfg.Window
	m.workspace = cfg.Workspace

	// A session belongs to the workspace it was opened in, so the same name in
	// two checkouts is two logs.
	sessions, err := sin.SessionRoot(cfg.State, cfg.Workspace)
	if err != nil {
		fmt.Fprintf(o.ErrOut, "sin: session: %v\n", err)
		return 1
	}
	m.state = sessions

	// A run that named no session starts a fresh log, on both the live and the
	// one-frame path. The id is resolved here, once, so the picker above the
	// file and the header below it cannot name two different sessions. The
	// picker is the one door that opens no log at all, and it only exists on a
	// terminal.
	if id == "" && !(interactive && o.Resume) {
		id = sin.FreshSessionID(sessions)
		m.session = id
	}

	if !interactive {
		log, err := sin.OpenSession(sessions, id)
		if err != nil {
			fmt.Fprintf(o.ErrOut, "sin: session: %v\n", err)
			return 1
		}
		m.log = log
		m.hist = log.History()
		fmt.Fprint(o.Out, m.view())
		_ = log.Close()
		return 0
	}

	// The turn goroutine writes the status sequence to the same terminal the
	// loop paints, so the two share the one lock: an OSC between two frame
	// writes must not land inside a frame.
	buf := &streamBuffer{}
	m.stream = buf
	// One status channel for the screen: every loop on it writes here, and the
	// view writes its own ready report here too.
	hooks := newHooks(o.Out, mu)
	m.hooks = hooks
	open := func(id string) (*sin.Session, chat, error) {
		return openFor(cfg, sessions, o, id, agentWiring{buf: buf, mu: mu, hooks: hooks})
	}
	m.open = open

	// --resume is a door before the frame: the picker is the first screen and
	// no log is opened until the operator chooses, so the list is never painted
	// over a conversation that was already resumed. Any other run names its own
	// session or starts a fresh one, so it always continues a log it chose.
	if o.Resume {
		m.session = ""
		m.openResume(true)
	} else {
		log, agent, err := open(id)
		if err != nil {
			fmt.Fprintf(o.ErrOut, "sin: session: %v\n", err)
			return 1
		}
		m.log, m.agent = log, agent
		m.hist = log.History()
		// One startup line per tool-surface complaint, before the screen paints.
		reportToolNotes(o.ErrOut, agent)
	}

	code := tui.Run(ctx, os.Stdin, o.Out, o.ErrOut, tickRate(o.Interval), &live{m: m, mu: mu})

	// A turn still in flight is nobody's once the screen is gone. Join it before
	// the log is closed, so no write lands in a closed file.
	m.shutdown()
	if c, ok := m.agent.(closer); ok {
		c.Close()
	}
	if m.log != nil {
		_ = m.log.Close()
	}
	return code
}

// refuseConfig prints a refused settings file and reports whether it did. Every
// door checks it before it paints, prints or calls, so one refusal reads the
// same on every path: sin: <error> on stderr, non-zero, nothing on stdout.
func refuseConfig(errOut io.Writer, err error) bool {
	var ce *sin.ConfigError
	if !errors.As(err, &ce) {
		return false
	}
	fmt.Fprintf(errOut, "sin: %v\n", err)
	return true
}

// agentWiring groups what the live view adds to a command's options: the stream
// buffer its ticks drain, and the lock the painter shares with status frames.
type agentWiring struct {
	buf *streamBuffer
	mu  *sync.Mutex
	// hooks is the one status channel every loop on this screen writes to. The
	// view holds it too, so it can report that sin is up without a loop.
	hooks sin.Hooks
}

// agentOptions is the loop's half of the view's switches: the asker and prompts
// every door shares, and the round flag. A door adds its own runner and hooks,
// so the one value the command sets about the loop travels here and nowhere
// else.
func agentOptions(cfg sin.Config, o Options, prompts *sin.Prompts) sin.Options {
	return sin.Options{
		Asker:   newAsker(cfg),
		DM:      newDoor(cfg),
		Prompts: prompts,
		Rounds:  o.Rounds,
	}
}

// openFor opens one session's log and loop, and resumes it before anything is
// sent. Every open goes through here, including a switch to another log: the
// tree may have moved while that session was away.
func openFor(cfg sin.Config, sessions string, o Options, id string, w agentWiring) (*sin.Session, chat, error) {
	log, err := sin.OpenSession(sessions, id)
	if err != nil {
		return nil, nil, err
	}
	a := openAgent(cfg, log, o, w)
	beginResume(o.ErrOut, a, cfg.Workspace)
	return log, a, nil
}

// openAgent builds one session's loop: sin's prompts and tools, dm's runner,
// hooks and asker, and the stream buffer the view drains.
func openAgent(cfg sin.Config, log *sin.Session, o Options, w agentWiring) *sin.Agent {
	prompts := sin.LoadPrompts(sin.DefaultPromptPaths(cfg))
	opt := agentOptions(cfg, o, &prompts)
	opt.Runner = newRunner(cfg, log)
	opt.Hooks = w.hooks
	a := sin.NewAgent(cfg, log, opt)
	a.Stream = w.buf.pushText
	a.Think = w.buf.pushThink
	a.Steps = w.buf.step
	return a
}

// resumable is a loop that can compare its log with the tree it stands on.
type resumable interface {
	BeginResume(workspace string) (sin.Resume, error)
}

// beginResume compares the log with the tree now and prints one line when they
// differ. The paragraph it folds into the prompt is the model's copy; this line
// is the operator's. A tree nobody can read prints nothing.
func beginResume(errOut io.Writer, c chat, workspace string) {
	a, ok := c.(resumable)
	if !ok {
		return
	}
	r, err := a.BeginResume(workspace)
	if err != nil {
		fmt.Fprintf(errOut, "sin: resume: %v\n", err)
		return
	}
	if r.Empty() {
		return
	}
	fmt.Fprintf(errOut, "sin: %s\n", r.Line())
}

// tickRate is how often the loop drains a stream. A turn writes between ticks,
// so the rate is the stream's smoothness; it never changes the result.
func tickRate(d time.Duration) time.Duration {
	if d <= 0 {
		return 50 * time.Millisecond
	}
	return d
}

// live is the model as the loop sees it. The mutex is the paint's alone: the
// harness writes status to the same terminal from its own goroutine.
type live struct {
	m  *model
	mu *sync.Mutex
}

func (l *live) Resize(cols, rows int) { l.m.cols, l.m.rows = cols, rows }

// Key applies one key and returns the work it asks the loop for.
func (l *live) Key(k tui.Key) []tui.Cmd { return l.m.key(k) }

// Mouse applies one wheel report out of the loop's mouse contract: three rows a
// notch, clamped, and the tail when the operator scrolls back to it.
func (l *live) Mouse(ev tui.Mouse) []tui.Cmd {
	l.m.mouse(ev)
	return nil
}

// Start asks for nothing: the log is already open.
func (l *live) Start() []tui.Cmd { return nil }

// Tick drains the stream the turn is writing and asks for the repaint.
func (l *live) Tick() []tui.Cmd {
	l.m.tick()
	return nil
}

// Apply takes the loop's answer to a turn.
func (l *live) Apply(msg any) { l.m.apply(msg) }

// Paint draws one frame and, on the first one, reports sin idle.
//
// The report is the readiness sign a launching harness polls for. It has to be
// here and nowhere earlier: until OpenTerminal made stdin raw, a CR the harness
// typed became an LF under the line discipline, sin read that as ctrl+j, and
// the brief landed in the field as a newline instead of being sent. Raw mode
// happens inside tui.Run, and the first frame is this call, so the earliest
// honest moment is after this write.
//
// The order inside the call is the point: the frame goes out first, so a report
// that arrives means a frame the operator can see is already on screen. A
// report before the paint would let a harness type into a terminal that is raw
// but still blank, which is a different race, not a fix.
func (l *live) Paint(w io.Writer) error {
	l.mu.Lock()
	err := l.m.paint(w)
	l.mu.Unlock()
	if err != nil {
		return err
	}
	// After the lock, not inside it. The status channel is guarded by this same
	// mutex, so a report taken under it would wait on itself and the loop would
	// never paint another frame.
	l.m.announceReady()
	return nil
}
