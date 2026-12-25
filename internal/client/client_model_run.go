package client

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"time"

	"dm/internal/keymap"
	"dm/internal/paths"
	"dm/internal/theme"
	"dm/internal/transport"
	"dm/internal/version"
	"golang.org/x/term"
)

// Run owns the terminal. A session switch returns to this loop with a new
// name, so raw mode and the stdin reader survive it.
func Run(name string) error { return RunWithLayout(name, "") }

// RunWithLayout is Run with a layout file for a session that is not running
// yet: the server this start spawns seeds its state from the file and the
// client then attaches the normal way. An empty path is Run. The layout
// applies to the first start only, so a session switch from inside the client
// attaches the next session as it stands.
func RunWithLayout(name, layoutPath string) error { return run(name, layoutPath, false) }

// RunResumed is Run for the client a restart hands the process to. The
// terminal is already in the alternate screen and is already raw, so this
// client clears the screen it inherits and draws on it instead of leaving the
// screen and entering it again. That is what makes a restart invisible: no
// flash of the shell between one client and the next.
func RunResumed(name string) error { return run(name, "", true) }

func run(name, layoutPath string, resumed bool) error {
	// The pacer spans session switches so the stats describe the process.
	var pace pacer
	// DM_STATS asks for the render's cache and pacing tallies when the
	// client exits. It is a diagnostic, off by default, and it writes to
	// stderr so it never lands inside a frame.
	if os.Getenv("DM_STATS") != "" {
		defer func() {
			fmt.Fprintf(os.Stderr, "dm: style cache: %s\n", theme.SGRCache())
			fmt.Fprintf(os.Stderr, "dm: pacing: %s\n", pace.stats())
		}()
	}
	if err := checkInsideSession(name); err != nil {
		return err
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return fmt.Errorf("dm needs a terminal; use dm exec or dm read otherwise")
	}
	notice := announceStartup()
	// The chrome and the pane content both step down to what the outer
	// terminal can show. Set once, before the first frame.
	theme.SetDepth(theme.DetectDepth(os.Getenv))
	old, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	// restore and leaveScreen are the two things a re-exec must do for itself:
	// an exec never runs a defer, so the shell the new binary starts from owns
	// a cooked terminal outside the alternate screen.
	restore := func() { _ = term.Restore(fd, old) }
	defer restore()

	probeTerminal()
	keys := make(chan []byte, 64)
	go stdinReader(keys)
	winch := make(chan os.Signal, 1)
	notifyResize(winch)
	defer signal.Stop(winch)

	_, _ = os.Stdout.WriteString(enterScreen(resumed))
	defer leaveScreen()
	return runSessions(sessionLoop{fd: fd, keys: keys, winch: winch, pace: &pace, restore: restore}, name, layoutPath, notice)
}

// checkInsideSession refuses an attach from inside a pane that would mirror the
// session it already runs, or nest a new session under it.
func checkInsideSession(name string) error {
	// A pane exports its own session name. Attaching that same session from a
	// pane makes a mirror that can also fight over the shared screen size.
	// Any other attach from inside must find a live session: a name with no
	// server would be spawned, nesting a new session inside this pane.
	in := os.Getenv("DM_SESSION")
	if in == "" {
		return nil
	}
	if in == name {
		return fmt.Errorf("already inside session %q; attach to another session with -s", name)
	}
	live := false
	if sessions, err := transport.ListSessions(); err == nil {
		for _, s := range sessions {
			if s.Name == name {
				live = s.Live
				break
			}
		}
	}
	if !live {
		return fmt.Errorf("session %q is not live; attaching it from inside %q would nest it; create it outside dm", name, in)
	}
	return nil
}

// announceStartup prints the update notice and leaves a refresh behind it. The
// notice is one line on stderr, before the alternate screen, so it survives on
// exit. A stale cache leaves a detached refresh behind; the attach never waits
// for it and a failed spawn is not a failure to attach.
func announceStartup() string {
	stateDir := paths.StateDir()
	notice := updateNotice(stateDir, version.Version, time.Now())
	if notice != "" {
		fmt.Fprintln(os.Stderr, notice)
	}
	if shouldCheck(stateDir, time.Now()) {
		spawnUpdateCheck()
	}
	return notice
}

// probeTerminal asks the outer terminal for its colours and its clipboard once
// per attach, before the alternate screen. The reply arrives on stdin and the
// detector consumes it; a terminal that never answers leaves the pane defaults
// alone.
func probeTerminal() {
	_, _ = os.Stdout.WriteString("\x1b]10;?\x1b\\\x1b]11;?\x1b\\")
	// The clipboard probe rides the same reply machinery: a terminal that
	// honours OSC 52 answers the read, one that drops the sequence stays
	// silent and a write falls to an external carrier instead.
	_, _ = os.Stdout.WriteString(clipQuery())
	clipProbeAt = time.Now()
}

// kittyPush and kittyPop are the kitty keyboard protocol frames. The push asks
// for the disambiguate flag alone, so shift+enter gets a sequence of its own
// and every other key keeps the legacy encoding the input edge translates
// back. One push, one pop, never nested: a resumed client pops before the exec
// that starts the next one.
const (
	kittyPush = "\x1b[>1u"
	kittyPop  = "\x1b[<u"
)

// enterScreen is the sequence that takes the terminal. A resumed client clears
// the screen the client before it was painting: the terminal saved its main
// screen when that client entered it, so clearing in place keeps that save
// intact for the exit that ends the session. The keyboard push rides the same
// write, so a terminal that never gets the screen never gets the push either.
func enterScreen(resumed bool) string {
	if resumed {
		return "\x1b[?25l\x1b[2J\x1b[H\x1b[?1000h\x1b[?1002h\x1b[?1003h\x1b[?1006h\x1b[?2004h" + kittyPush
	}
	return "\x1b[?1049h\x1b[?25l\x1b[2J\x1b[H\x1b[?1000h\x1b[?1002h\x1b[?1003h\x1b[?1006h\x1b[?2004h" + kittyPush
}

// leaveScreenSequence is the sequence that hands the terminal back: the
// keyboard pop, then the mouse and the screen, in the reverse of the order the
// client took them.
func leaveScreenSequence() string {
	return kittyPop + "\x1b[?2004l\x1b[?1003l\x1b[?1006l\x1b[?1002l\x1b[?1000l\x1b[?25h\x1b[?1049l\x1b[0m"
}

// leaveScreen is the sequence that hands the terminal back.
func leaveScreen() {
	_, _ = os.Stdout.WriteString(leaveScreenSequence())
}

// sessionLoop is the state one attach loop carries across session switches.
type sessionLoop struct {
	fd      int
	keys    chan []byte
	winch   chan os.Signal
	pace    *pacer
	restore func()
}

// runSessions attaches one session after another. A session switch returns to
// the loop with the new name.
func runSessions(l sessionLoop, name, layoutPath, notice string) error {
	for {
		next, err := runSession(l.fd, name, layoutPath, notice, l.keys, l.winch, l.pace)
		if errors.Is(err, errServerRestart) {
			// Become the binary on disk. Server and client then run the same
			// build, which is the whole point of a restart: an upgrade lands on
			// both sides without a detach. The alternate screen stays up across
			// the exec, so the handover shows nothing; the terminal goes
			// cooked first so the client that follows owns a restore. The
			// keyboard pop goes here because a defer never runs across an exec:
			// the resumed client pushes once, so this one must have popped.
			_, _ = os.Stdout.WriteString(kittyPop)
			l.restore()
			return reexecSelf(name)
		}
		if err != nil {
			return err
		}
		if next == "" {
			return nil
		}
		name = next
		// The layout already did its work on the first start, and the update
		// notice was announced by the first frame.
		layoutPath, notice = "", ""
		_, _ = os.Stdout.WriteString("\x1b[0m\x1b[2J\x1b[H")
	}
}

func stdinReader(keys chan<- []byte) {
	buf := make([]byte, 4096)
	for {
		n, err := os.Stdin.Read(buf)
		if n > 0 {
			keys <- append([]byte(nil), buf[:n]...)
		}
		if err != nil {
			return
		}
	}
}

// frameSink counts the bytes of the frames written through it, so the pacer
// can tell a frame that said something from one that said nothing.
type frameSink struct {
	w io.Writer
	n int
}

// Write passes the frame through and counts what it wrote.
func (s *frameSink) Write(b []byte) (int, error) {
	n, err := s.w.Write(b)
	s.n += n
	return n, err
}

// reset forgets the bytes of the previous frame.
func (s *frameSink) reset() { s.n = 0 }

// wrote reports whether the last frame wrote any bytes.
func (s *frameSink) wrote() bool { return s.n > 0 }

// tick runs the per-tick work: the expiry timers, then at most one frame. A
// dirty frame inside the floor leaves the interval alone and waits for the next
// tick, so a burst of changes still coalesces into one frame; a clean tick is
// the idle tick and decays the interval.
func (t *tui) tick(now time.Time, pace *pacer, sink *frameSink) {
	// The pan ease runs on the clock, the way a toast drains: a tick that
	// moved the drawn pan marks the frame dirty, and one inside the same step
	// costs nothing because the eased offset did not move.
	if t.stepPan(now) {
		t.dirty = true
	}
	t.expireToasts(now)
	t.expirePaste(now)
	t.expireKitty(now)
	t.expireOSCReply(now)
	t.expireSwitcher(now)
	t.expireCommandPalette(now)
	t.expirePet(now)
	if t.stepPet(now) {
		t.dirty = true
	}
	if t.petBubbleTick(now) {
		t.dirty = true
	}
	t.previewTick(now)
	t.flushBoxWatchers(now)
	t.expireArmed(now)
	t.expirePrefix(now)
	t.expireMode(now)
	// An ask the overlay held back opens once the overlay is gone.
	t.openDeferredFloats()
	if t.flushIdle(now) {
		t.dirty = true
		pace.reset()
	}
	if t.dirty {
		if pace.shouldDraw(now, true) {
			t.frame(now, pace, sink)
		}
	} else if len(t.toasts) == 0 {
		pace.decay(now)
	}
	if len(t.toasts) > 0 || t.panEasing() || t.pet != nil {
		// A live toast drains on its own clock and a pan ease walks on one, so
		// the ticker stays at the floor while either is up: a frame that
		// carried no band or pan change, or one still owed, must not slow it.
		// The pet screen animates on the same floor for the same reason.
		pace.floor()
	}
}

// wake runs after input, a message, a resize or a session switch: it floors the
// pacer and draws the frame now when the floor allows. Waiting for the next
// tick would put the first keystroke after a pause behind a ticker the idle
// decay had armed out at the ceiling.
func (t *tui) wake(now time.Time, pace *pacer, sink *frameSink) {
	pace.reset()
	if t.dirty && pace.shouldDraw(now, true) {
		t.frame(now, pace, sink)
	}
}

// frame draws one frame and tells the pacer whether it said anything.
func (t *tui) frame(now time.Time, pace *pacer, sink *frameSink) {
	sink.reset()
	t.draw()
	t.dirty = false
	if sink.wrote() {
		pace.drew(now)
	} else {
		pace.decay(now)
	}
}

// runSession dials the session and hands it to attachConn over the connection
// it owns. A layout path rides the dial, so the server it spawns seeds from the
// file; an already-running session ignores it.
func runSession(fd int, name, layoutPath, notice string, keys <-chan []byte, winch <-chan os.Signal, pace *pacer) (string, error) {
	c, err := transport.DialWithLayout(name, layoutPath)
	if err != nil {
		return "", err
	}
	defer func() { _ = c.Close() }()
	size := func() (int, int) {
		cols, rows, _ := term.GetSize(fd)
		return cols, rows
	}
	return attachConn(c, Harness{Out: os.Stdout, Keys: keys, Winch: winch, Size: size, Session: name, Notice: notice}, pace)
}

// Event is one thing the operator did, reported to a harness that wants to
// check a step against it. The client is the only place that knows which
// action a key ran, so the report comes from here and not from the session.
type Event struct {
	// Type is "action" or "state".
	Type string
	// Name is the keybinding action, such as "split-right".
	Name string
	// Panes, Focus, Rail, Zoom and Sync describe the session on a "state"
	// event, which comes once per change and only when something changed.
	Panes int
	Focus string
	Rail  int
	Zoom  bool
	Sync  bool
}

// Harness is what a caller with no terminal supplies. Run owns a terminal: raw
// mode, the key reader, the colour probe, the resize signal, os.Stdout. A
// harness owns none of that, so it hands over the connection, where frames go,
// where keys and resizes come from, and where to report what happened.
type Harness struct {
	Conn    net.Conn
	Out     io.Writer
	Keys    <-chan []byte
	Winch   <-chan os.Signal
	Size    func() (int, int)
	Session string
	// OnEvent receives one Event per action the operator ran. Nil ignores them.
	OnEvent func(Event)
	// Clipboard receives text the operator copied, for a harness with no
	// terminal to write OSC 52 to. It reports whether the text landed; a
	// harness that returns false gets no "copied" toast. Nil writes through the
	// terminal, the way Run always has.
	Clipboard func(text string) bool
	// Depth is the colour depth the client emits. Nil detects it from the
	// environment, the way Run does. A harness with no environment to detect,
	// such as a browser page, names the depth its renderer supports instead.
	Depth *theme.Depth
	// Keymap is the keybindings the session runs. Nil loads the default config
	// file, the way Run does. A harness with no filesystem, such as a browser
	// page, passes the built-in defaults instead, so no path is read and no load
	// error is toasted.
	Keymap *keymap.Config
	// ReadOnly mounts the client on a session it may read and not answer. The
	// ask float offers no send and no decline there, so a viewer cannot answer
	// a question put to the operator. No shipped harness sets it yet.
	ReadOnly bool
	// Notice is one line the first frame announces as a toast, such as a newer
	// release. The caller owns the decision and its once-a-day gate; the client
	// only makes it visible where the operator is already looking. Empty says
	// nothing.
	Notice string
}

// errServerRestart ends one attach because the server left on purpose and asked
// the client back. It is not a failure: Run hands the process to the binary on
// disk, and a harness with no binary to exec treats it as a detach.
var errServerRestart = errors.New("server restarted")

// Attach runs one attached session over a connection the caller made. It
// returns the session to switch to, empty when the client is done.
func Attach(h Harness) (string, error) {
	// A harness that knows its renderer names the depth. One that does not gets
	// the environment's answer, exactly as Run does.
	if h.Depth != nil {
		theme.SetDepth(*h.Depth)
	} else {
		theme.SetDepth(theme.DetectDepth(os.Getenv))
	}
	next, err := attachConn(&transport.Conn{Conn: h.Conn}, h, &pacer{})
	if errors.Is(err, errServerRestart) {
		// A harness has no process to replace: its host reconnects or reloads
		// on its own terms, so one restart ends the attach like a detach.
		return next, nil
	}
	return next, err
}

// lastState is what the harness heard last, so a snapshot that changes nothing
// it can see does not wake it.
type stateSummary struct {
	panes int
	focus string
	rail  int
	zoom  bool
	sync  bool
}

// reportState tells the harness what the session looks like now, when it is not
// what the last report said.
func (t *tui) reportState() {
	if t.snap == nil || t.onEvent == nil {
		return
	}
	now := stateSummary{
		panes: len(t.snap.Panes),
		focus: t.snap.Focus,
		rail:  t.snap.Rail,
		zoom:  t.snap.Zoom != "",
		sync:  t.snap.Sync,
	}
	if now == t.lastState {
		return
	}
	t.lastState = now
	t.emit(Event{
		Type: "state", Panes: now.panes, Focus: now.focus,
		Rail: now.rail, Zoom: now.zoom, Sync: now.sync,
	})
}

// emit reports one event to the harness, if it asked for any.
func (t *tui) emit(e Event) {
	if t.onEvent != nil {
		t.onEvent(e)
	}
}
