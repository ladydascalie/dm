package sinview

// The sin view's front door: one frame, or the loop. A run on a terminal opens
// the runtime's loop, and the model above it implements the runtime's Live
// interface. A pipe or --once wants the finished frame instead.

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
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
	Rounds int
	// Timebox is this run's timebox: how long a turn may run before the
	// harness line tells the model it is past its deadline. Zero is no
	// timebox, which is the absent flag.
	Timebox  time.Duration
	Interval time.Duration
	Out      io.Writer
	ErrOut   io.Writer
	Headless Headless
	// trace is the process's span exporter. Run builds it once the config is
	// read, because the endpoint lives there, and hands the same value to every
	// door that starts a turn: the live view and a one-shot. Nil is a run with
	// no exporter, which is every door that prints a report.
	trace *tracing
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
	// One lock over the error stream, taken here before anything can write to it.
	// The host writes it from several goroutines and the exporter writes it from
	// its own, so every path below shares this one writer.
	serializeErr(&o)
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
	m := newFrameModel(id)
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
	// One exporter per process, built on the first turn and flushed on the way
	// out. It is built here, once the endpoint is known, and the same value
	// reaches the live view and a one-shot.
	o.trace = newTracing(cfg, o.ErrOut)
	defer o.trace.close()
	interactive := !o.Once && tui.IsTerminal(o.Out)
	// A live view paints the frame on the same terminal the error stream names,
	// so the exporter's text goes to the footer notice and nowhere else. The
	// other paths, a pipe or a file, still write it through.
	o.trace.setQuiet(interactive)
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
	// The catalog path follows the provider: a custom provider keeps its catalog
	// in its own file keyed by its URL, so /model and /reload never touch the
	// OpenRouter models.json.
	m.catalogPath = sin.CatalogPath(cfg.ProviderURL)
	m.workspace = cfg.Workspace
	// A run with a collector can point a timetable row at its span tree; the one
	// without says how to get there. The holder answers for all three endpoint
	// doors, so the frame knows before the first turn runs.
	m.traced = o.trace.configured()
	// The exporter's own complaints come to the footer. Written to the error
	// stream they would land on the same tty the frame paints.
	m.traceNotice = o.trace.notice

	// A session belongs to the workspace it was opened in, so the same name in
	// two checkouts is two logs.
	sessions, err := sin.SessionRoot(cfg.State, cfg.Workspace)
	if err != nil {
		fmt.Fprintf(o.ErrOut, "sin: session: %v\n", err)
		return 1
	}
	m.state = sessions
	// The notes column keeps its notes under the state root itself, beside the
	// sessions tree and never inside it, so the pruner's walk cannot reach them.
	m.stateRoot = cfg.State

	// A run that named no session starts a fresh log, on both the live and the
	// one-frame path. The id is resolved here, once, so the picker above the
	// file and the header below it cannot name two different sessions. The
	// picker is the one door that opens no log at all, and it only exists on a
	// terminal.
	if id == "" && (!interactive || !o.Resume) {
		id = sin.FreshSessionID(sessions)
		m.session = id
	}

	// The janitor trims the state tree behind the frame, so the operator is
	// typing before it finishes. It is best effort and it is silent: a prune
	// that fails must not take the frame down and must not write to the
	// terminal, so there is no error path out of here at all. The join below
	// runs on the way out of Run, not on the way in, so nothing waits for the
	// walk while the session is live.
	joinPrune := pruneState(cfg, sessions, id, interactive && o.Resume)
	defer joinPrune()

	if !interactive {
		log, err := sin.OpenSession(sessions, id)
		if err != nil {
			fmt.Fprintf(o.ErrOut, "sin: session: %v\n", err)
			return 1
		}
		// A frame run opens and closes a session like any other door, so the
		// hooks fire here too. It builds no loop: nothing to release.
		m.sessionOpened(opened{log: log})
		fmt.Fprint(o.Out, m.view())
		m.sessionClosed()
		return 0
	}

	// The turn goroutine writes the status sequence to the same terminal the
	// loop paints, so the two share the one lock: an OSC between two frame
	// writes must not land inside a frame.
	buf := &streamBuffer{}
	m.stream = buf
	open := func(id string) (opened, error) {
		return openFor(cfg, sessions, o, id, agentWiring{buf: buf, mu: mu})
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
		first, err := open(id)
		if err != nil {
			fmt.Fprintf(o.ErrOut, "sin: session: %v\n", err)
			return 1
		}
		m.sessionOpened(first)
		// One startup line per tool-surface complaint, before the screen paints.
		reportToolNotes(o.ErrOut, first.agent)
	}

	code := tui.Run(ctx, os.Stdin, o.Out, o.ErrOut, tickRate(o.Interval), &live{m: m, mu: mu})

	// A turn still in flight is nobody's once the screen is gone. Join it before
	// the log is closed, so no write lands in a closed file. The live page stops
	// first: it draws the log, and a tick after the close would render a closed
	// file.
	m.stopPage()
	m.shutdown()
	m.sessionClosed()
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

// pruneOptions is the whole of what this door tells the janitor, split out so a
// test drives the exact keep lists the door builds rather than a copy of them.
// id is empty on a run that has opened no log yet. picker is true on the
// `--resume` door, which shows the picker over every log in the workspace before
// it opens one: a named -s on that door still leaves the operator choosing.
//
// Four rules live here and none is obvious:
//
//   - The workspace directory goes in Keep, so it is spared while its old logs
//     still go: the run is about to write a log into it.
//   - On the picker door the workspace directory goes in KeepWhole instead: the
//     picker fills from that same directory, so removing one of its logs empties
//     a row the operator is about to pick.
//   - The run's own scratch directory goes in KeepWhole, because it stays
//     whatever its age, and Keep alone would still judge its children.
//   - The workspace's scratch directory goes in Keep beside it, to spare that
//     parent itself. The child no longer needs the help: a named path holds the
//     directory around it, so `holdsNamed` already spares the parent while the
//     session directory is inside it. What the entry still buys is the window
//     before the registry makes the session directory, which is built after
//     `pruneState` starts the walk and is the only place `MkdirAll` makes it. In
//     that window the parent is empty and old, nothing inside it is named, and
//     without the entry the walk removes it. It comes back, so this is tidiness
//     and not a loss, but a directory the operator's run owns is not the walk's
//     to take on its way in.
func pruneOptions(cfg sin.Config, sessions, id string, picker bool) sin.PruneOptions {
	o := sin.PruneOptions{Days: cfg.StateDaysKept}
	if sessions != "" {
		if picker || id == "" {
			o.KeepWhole = append(o.KeepWhole, sessions)
		} else {
			o.Keep = append(o.Keep, sessions)
		}
	}
	if id == "" {
		return o
	}
	o.Keep = append(o.Keep,
		filepath.Join(sessions, id+".jsonl"),
		filepath.Join(sessions, id+".timeline.html"),
	)
	if dir := sin.ScratchDir(cfg.State, cfg.Workspace, id); dir != "" {
		o.Keep = append(o.Keep, filepath.Dir(dir))
		o.KeepWhole = append(o.KeepWhole, dir)
	}
	return o
}

// pruneState starts the walk in one goroutine and returns the function that
// joins it. It writes nothing anywhere: a janitor that fails is not a failed
// sin start, and a line on the terminal would land on the frame the loop is
// painting. The walk keeps this run's own workspace directory, its log, the
// page beside the log and its scratch directory, so a resumed conversation
// cannot be deleted under the session that resumed it.
//
// The walk is off the frame path but not off the door's: Run defers the join,
// so the state root is quiescent by the time Run returns. Both halves matter.
// Off the frame path is what lets the operator type while a big tree is walked.
// The join is what stops a caller that removes the state root right after Run
// returns, a test's TempDir cleanup or a script, from racing the walk: without
// it the stamp lands mid-delete and t.TempDir fails with "directory not empty",
// and the walk can remove files the caller has just made.
//
// The join is safe for the live view because the live view never calls it. The
// frame and the turn run inside tui.Run, which returns only when the operator
// quits or the context ends; the join is a deferred call in Run, so it runs
// after the screen is gone and nothing is painting.
func pruneState(cfg sin.Config, sessions, id string, picker bool) func() {
	o := pruneOptions(cfg, sessions, id, picker)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = sin.PruneState(cfg.State, time.Now(), o)
	}()
	return func() { <-done }
}

// agentWiring groups what the live view adds to a command's options: the stream
// buffer its ticks drain, and the lock the painter shares with status frames.
type agentWiring struct {
	buf *streamBuffer
	mu  *sync.Mutex
}

// agentOptions is the loop's half of the view's switches: the asker and prompts
// every door shares, and the round flag. A door adds its own runner and hooks,
// so the one value the command sets about the loop travels here and nowhere
// else.
func agentOptions(cfg sin.Config, o Options, prompts *sin.Prompts) sin.Options {
	opt := sin.Options{
		Asker:   newAsker(cfg),
		DM:      newDoor(cfg),
		Prompts: prompts,
		Rounds:  o.Rounds,
		Timebox: o.Timebox,
	}
	// The tracer is the process's, not the session's, so a switch to another log
	// keeps writing to the same exporter and the same trace id space. An absent
	// exporter leaves the field nil, which the loop reads as no spans.
	o.trace.enable(&opt)
	return opt
}

// openFor opens one session's log and loop, and resumes it before anything is
// sent. Every open goes through here, including a switch to another log: the
// tree may have moved while that session was away.
func openFor(cfg sin.Config, sessions string, o Options, id string, w agentWiring) (opened, error) {
	log, err := sin.OpenSession(sessions, id)
	if err != nil {
		return opened{}, err
	}
	reportSession(o, w, log)
	// The shelf sweep runs once per process, on the first log this run opens.
	// It sits here, not in Run, because this is the first point that holds both
	// the config and a log to record a close against, and because Run reaches
	// this through every door: the live view, a switch and a one-shot. A /new
	// opens another log but does not sweep again: sweepShelfOnce is one pass.
	sweepShelfOnce(cfg, log)
	runner := newRunner(cfg, log)
	// One status channel per session, built here and passed to both the loop
	// and the view. The loop writes its own progress to it; the view writes the
	// one startup idle report, because that report has to exist before any
	// loop's turn runs and only the view knows when the first frame is painted.
	// One value, one owner, two writers, and no second pair.
	hooks := newHooks(o.Out, w.mu)
	a := openAgent(cfg, log, o, w, runner, hooks)
	// The pane's kind follows the tool gate: while the gate is on, every status
	// frame this session writes carries kind=gate, so dm paints the border and
	// the rail badge. The binding sits here, before the first frame and before
	// any turn, because both the loop and the view write through this one value.
	hooks.watchGate(a)
	beginResume(o.ErrOut, a, cfg.Workspace)
	// The loop the view drives re-reads the settings a turn reads before each
	// turn, so a raised allowance reaches a running lane without a respawn.
	caps := sin.NewCapsReloader(a, o.Rounds, o.ErrOut)
	return opened{log: log, agent: &reloadingChat{Agent: a, caps: caps}, release: releaseFunc(runner), hooks: hooks}, nil
}

// reloadingChat is one session's loop as the view drives it. The view sends
// every line through TurnTyped, so that is the one seam a reload needs: the
// file is read there, and the caps it names are what the turn runs with. Model,
// provider, key, skills-hide and runtime are not re-read, because changing the
// model under a live transcript is a different decision and not this seam's.
//
// The embedded loop supplies every other door the view asks for, so a steer, a
// follow-up, a fold, a prompt read, a tool note and a close all still find it.
type reloadingChat struct {
	*sin.Agent
	caps *sin.CapsReloader
}

// TurnTyped re-reads the caps, then runs the turn the operator typed. A broken
// file never fails the turn: the reloader keeps the last good values and warns
// once.
func (r *reloadingChat) TurnTyped(ctx context.Context, input, typed string, images []string) error {
	r.caps.Reload()
	return r.Agent.TurnTyped(ctx, input, typed, images)
}

// The view asserts each of these on its loop, so a wrapper that hid one would
// drop that door in silence. The assertions make that a build failure instead.
var (
	_ chat          = (*reloadingChat)(nil)
	_ steerer       = (*reloadingChat)(nil)
	_ followUpper   = (*reloadingChat)(nil)
	_ taker         = (*reloadingChat)(nil)
	_ queuer        = (*reloadingChat)(nil)
	_ localer       = (*reloadingChat)(nil)
	_ folder        = (*reloadingChat)(nil)
	_ promptter     = (*reloadingChat)(nil)
	_ closer        = (*reloadingChat)(nil)
	_ noted         = (*reloadingChat)(nil)
	_ modeler       = (*reloadingChat)(nil)
	_ keyer         = (*reloadingChat)(nil)
	_ router        = (*reloadingChat)(nil)
	_ skillReloader = (*reloadingChat)(nil)
	_ timeboxer     = (*reloadingChat)(nil)
)

// releaser is the runner that ends the pane its session ran commands in. A
// local runner owns no pane, so it releases nothing and the close has no
// surface to take.
type releaser interface{ Release() }

// releaseFunc names a runner's release, or nil when it owns nothing. The model
// calls it once per close, whatever door closed the session.
func releaseFunc(r sin.Runner) func() {
	if rr, ok := r.(releaser); ok {
		return rr.Release
	}
	return nil
}

// reportSession tells the pane's host which log this run writes. dm consumes the
// frame and the web page reads the file, so a phone draws the session instead of
// the screen. A run outside a pane reports nothing: there is no host to draw it.
func reportSession(o Options, w agentWiring, log *sin.Session) {
	if os.Getenv("DM_SESSION") == "" || o.Out == nil {
		return
	}
	if w.mu != nil {
		w.mu.Lock()
		defer w.mu.Unlock()
	}
	fmt.Fprint(o.Out, sessionSequence(log.Path(), log.ID()))
}

// sessionSequence is the OSC 7502 frame: the log's path, base64 so the frame
// cannot be forged, and the id the session holds.
func sessionSequence(path, id string) string {
	return "\x1b]7502;session=" + base64.StdEncoding.EncodeToString([]byte(path)) + ";id=" + id + "\x07"
}

// openAgent builds one session's loop: sin's prompts and tools, dm's runner,
// hooks and asker, and the stream buffer the view drains.
func openAgent(cfg sin.Config, log *sin.Session, o Options, w agentWiring, runner sin.Runner, hooks sin.Hooks) *sin.Agent {
	prompts := sin.LoadPrompts(sin.DefaultPromptPaths(cfg))
	opt := agentOptions(cfg, o, &prompts)
	// Main's ownership: the runner arrives already built by openFor, so the
	// session's shelf pane is released when the session ends. The hooks are
	// main's too: openFor builds one per open, because a loop's status channel
	// dies with the loop. They are passed in rather than built here so the same
	// value reaches the view, which needs it for its startup report.
	opt.Runner = runner
	opt.Hooks = hooks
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

// newFrameModel builds the frame Run drives. It is a variable so a test can
// reach the view Run built and read the wiring Run set on it, which no printed
// frame shows: the catalog path a custom provider reads is one such setting.
var newFrameModel = newModel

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

// Mouse applies one mouse report out of the loop's mouse contract: a wheel
// notch scrolls three rows, clamped, with the tail when the operator scrolls
// back to it, and a left press selects the word it names.
func (l *live) Mouse(ev tui.Mouse) []tui.Cmd {
	l.m.mouse(ev)
	return nil
}

// PasteMode is the runtime's PasteView marker. The loop, not this view, is what
// asks the terminal for bracketed paste: with the method present the loop writes
// the ?2004 on bytes before the first frame and off again before the screen goes
// back. Without it the terminal never frames a paste, and every block arrives as
// plain typing.
func (l *live) PasteMode() {}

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
