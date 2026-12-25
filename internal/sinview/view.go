package sinview

// The sin view's model: the frame's geometry, the conversation read from the
// session log, the line being typed, and the commands that act on the session.
// Nothing here touches a terminal, so a test builds a model at any size and
// reads its rows.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"dm/internal/cells"
	"dm/internal/palette"
	"dm/internal/segment"
	"dm/internal/sin"
	"dm/internal/tui"
)

// chat is the loop the model sends a line to. *sin.Agent is the real one; a
// test supplies its own. The typed line travels beside the content because a
// skill's content is the expanded instructions, and the images are local paths
// the request turns into content parts.
type chat interface {
	TurnTyped(ctx context.Context, input, typed string, images []string) error
}

// providerAwareness lets the frame refuse OpenRouter-only commands before any
// catalog, key or host request is built.
type providerAwareness interface {
	CustomProvider() bool
}

func customCommandRefusal(c chat, command string) (string, bool) {
	p, ok := c.(providerAwareness)
	if ok && p.CustomProvider() {
		return command + " is unavailable with a custom provider in this increment", true
	}
	return "", false
}

// promptter is a loop that can read back what every call sends: the preamble,
// the context files and the skill advertisement as one message.
type promptter interface {
	Prompts() sin.Prompts
}

// skillReloader is a loop that walks the skill directories again and swaps the
// result into the prompt and the skill tool. /reload asks for this alone, so a
// loop without it says it cannot reload skills.
type skillReloader interface {
	ReloadSkills() sin.SkillReload
}

// folder is a loop that can rewrite its conversation into a summary. It is the
// operator's door only: nothing calls it but the /fold command.
type folder interface {
	Fold(ctx context.Context) error
}

// router is a loop that can say where its calls are pinned, read the host list
// again past the cache, and move the floor under both. A loop with no key has no
// router, so /route, /reroute and /route-floor say so rather than pretending.
type router interface {
	Route(ctx context.Context) sin.RouteTable
	Reroute(ctx context.Context) sin.RouteTable
	SetRouteFloor(floor int) error
	RouteFloor() int
}

// closer is a loop that owns resources: the agent's MCP connections. The view
// closes a loop it replaces and the one the screen ends with, so no MCP server
// process outlives its session.
type closer interface {
	Close()
}

// noted is a loop with something to say about its tool surface: a tool that
// failed to declare or a server that would not start.
type noted interface {
	ToolNotes() []string
}

// steerer is a loop that takes a line into the turn in flight, delivered after
// the tool batch it arrives during. The view asks for this alone, so a loop
// without it is a loop that cannot steer.
type steerer interface {
	Steer(input string)
}

// followUpper is a loop that takes a line into the turn in flight, delivered
// when the turn would otherwise end.
type followUpper interface {
	FollowUp(input string)
}

// queuer is a loop that can say what it still holds, so the frame paints the
// queue without taking it.
type queuer interface {
	Queued() []sin.QueuedLine
}

// taker is a loop that hands its queue back and empties it. alt+up needs this
// one and not queuer: restoring the lines to the field while the loop still
// held them would deliver them a second time.
type taker interface {
	Take() []sin.QueuedLine
}

// localer is a loop that runs a line in the shell instead of sending it to the
// model as a turn. A line typed with "!" is the operator's own: its output goes
// to the transcript, and the log's cmd record carries it into the conversation,
// so a later question about it has an answer. It costs no turn: no round runs
// and no call is made for it.
type localer interface {
	Local(ctx context.Context, cmdline string) (string, error)
}

// modeler is a loop that can name the model it calls and switch it mid
// session. The switch lasts as long as the session: nothing here writes a
// config.
type modeler interface {
	Model() string
	SetModel(id string)
}

// keyer is a loop with a provider key. /model reads the catalog with it, and a
// loop with no key cannot fetch one.
type keyer interface {
	Key() string
}

// keyring is a loop with a set of named keys. /key lists the names and switches
// the session to one of them. A loop with no block names nothing, which is the
// refusal the command reports.
type keyring interface {
	KeyName() string
	KeyNames() []string
	SetKey(name string) error
}

// gater is a loop with a per-repository tool gate. /gate reports the toggle and
// the count of allowed calls, and writes the toggle. A loop with no gate
// surface has nothing to report, which is the refusal the command gives.
type gater interface {
	GateOn() bool
	SetGate(on bool) error
	AllowCount() int
}

// timeboxer is a loop that carries a timebox: how long a turn may run before
// the harness line tells the model it is past its deadline. /timebox reports
// it and sets it. A loop with no timebox reports zero, which is off.
type timeboxer interface {
	Timebox() time.Duration
	SetTimebox(d time.Duration) error
}

// reportToolNotes writes the tool surface's complaints once, where a startup
// line belongs. A note nobody prints is a failure nobody sees.
func reportToolNotes(w io.Writer, c chat) {
	n, ok := c.(noted)
	if !ok {
		return
	}
	for _, note := range n.ToolNotes() {
		fmt.Fprintf(w, "sin: tool %s\n", note)
	}
}

// turnDone is what a finished turn hands back to the loop.
type turnDone struct{ err error }

// clipboardRead is what a ctrl+v that read the clipboard hands back: the saved
// image's path, or the reason there is none.
type clipboardRead struct {
	path string
	err  error
}

// rowsKey says what a cached transcript was built from. The log is append-only,
// so its record count plus the render switches name every change a frame needs.
// running is the one thing that changes with no record: how long the call the
// log has not answered has been out, folded to the coarse value it paints.
//
// anSeq, anStart and anEnd are the annotate selection, because the selection is
// a ground painted into the answer rows: moving it repaints them, and a zero
// range with the mode closed is every other frame.
type rowsKey struct {
	width   int
	session string
	recs    int
	think   bool
	expand  bool
	running int
	anSeq   int
	anStart int
	anEnd   int
}

// model is one sin frame: its size, the session it names, the transcript read
// from that session's log, and the line being typed. The caret is an index into
// prompt, never a screen column.
type model struct {
	cols, rows int
	session    string
	modelID    string
	// window is the model's context window, zero when the catalog names none.
	// The header measures the last prompt against it and warns as it fills.
	window int
	// used is the last prompt as a percentage of that window, and known says
	// whether it could be measured at all.
	used  int
	known bool
	// workspace is the directory this view runs in. The header names it
	// because a view started in the wrong directory is otherwise
	// indistinguishable from one started in the right one.
	workspace string
	// state is where the session logs live, so /session can list them. It is
	// the sessions tree and not the state root beside it, and stateRoot is the
	// root itself: the notes column keeps its notes under that root, beside the
	// sessions tree, which is the one thing a session directory cannot tell.
	state     string
	stateRoot string
	// traced says this run has a collector configured. The /timeline header
	// names the way to turn traces on when it is false, and says nothing when it
	// is true: a run that already traces needs no hint.
	traced bool
	// traceNotice is how the exporter reports itself to the operator. A live view
	// shows the last complaint in the footer instead of writing it under a
	// painting frame: os.Stderr and the frame are the same tty, so a line printed
	// there smears the screen. Nil is a run with no exporter.
	traceNotice func() string
	// shownTrace is the exporter line already on the footer, so a complaint is
	// raised once and not once per frame.
	shownTrace string

	// prompt is the line being typed; caret is an index into it.
	prompt []rune
	caret  int
	// pastes is the store behind the placeholder runes in the line: one block
	// per live placeholder, at the index its rune names. A rune in plane 15 is
	// a placeholder only when it names an entry here.
	pastes []pasteBlock

	// resume is the session picker while it is open, and the row it has
	// selected. The prompt line is its filter, so typing narrows it with keys
	// the operator already knows.
	resume     []sessionPick
	resumeOpen bool
	resumeSel  int
	// resumeQuit says esc leaves sin, because the picker is the startup door.
	resumeQuit bool
	// resumePreview is the selected log's tail, painted beside the list so the
	// operator picks by reading the turns and not by guessing from a first
	// line. resumePreviewKey names the log it was read from, so a repaint that
	// selects the same row reuses it, and it is emptied whenever the list
	// opens, because a preview is a snapshot and not a live view.
	resumePreview     []sin.Record
	resumePreviewKey  string
	resumePreviewRuns [][]segment.Seg
	resumePreviewWide int

	// models is the catalog this session read, and modelOpen is the model
	// picker while it is open with modelSel the row it has selected. The rows
	// outlive the list, so a second /model costs no request. catalogPath and
	// catalog are the read's two seams: the cache file a test points at its own
	// directory, and the fetcher it answers with.
	models      []sin.ModelEntry
	modelOpen   bool
	modelSel    int
	catalogPath string
	catalog     sin.ModelFetcher
	// catalogReads counts reads whose answers have not reached apply. /reload
	// refuses while it is nonzero, so an old answer cannot restore rows or cache.
	catalogReads int
	// modelHeld is the line the field carried when the list opened, put back
	// when it closes. The line here is a search, so a message that was being
	// composed keeps its meaning and comes back.
	modelHeld string

	// keyOpen is the key picker while it is open with keySel the row it has
	// selected. The names are the loop's and are read from it on every open and
	// every paint, so there is no copy here to keep in step.
	keyOpen bool
	keySel  int
	// keyHeld is the line the field carried when the key list opened, put back
	// when it closes, for the reason modelHeld holds one.
	keyHeld string

	// notesOpen is the notes column while it is open: the right-hand side panel
	// over this workspace's note files. notes is the list read when the column
	// opened, notesDir the directory it was read from, and notesSel the row the
	// filter keeps that is selected, with notesQuery the query it was chosen for.
	// notesHeld, notesHeldPastes and notesHeldCaret are the line the field
	// carried when the column opened, put back when it closes, for the reason
	// modelHeld holds one. The runes and the blocks are held together: a
	// placeholder rune is only a rune while the store behind it lives, so holding
	// the text alone would hand back an orphan rune on esc.
	//
	// notePath is the note file an editor owns, beside editPath: the two
	// editors answer the same notice and only one file is theirs at a time.
	// noteFresh says the editor owns a path that did not exist when it opened,
	// so a failed fresh note can be removed without deleting an existing note.
	notesOpen       bool
	notes           []sin.Note
	notesDir        string
	notesSel        int
	notesQuery      string
	notesHeld       []rune
	notesHeldPastes []pasteBlock
	notesHeldCaret  int
	notePath        string
	noteFresh       bool

	// pick is the command picker's selected row, an index into the rows the
	// filter keeps. pickQuery is the query it was chosen for, so a changed
	// query puts the selection back on the best match. The picker has no open
	// flag: the line decides whether it exists.
	pick      int
	pickQuery string

	// files is the workspace's tree, read once and kept, with filesFor naming
	// the workspace it was read under and filesDone saying a read finished, so
	// a mention list reopened costs no second read. filesReading says a read is
	// out, so a second "@" cannot ask for a duplicate. fileList is the read's
	// seam: a test points it at its own directory the way catalogPath does for
	// the model list.
	//
	// filesSel and filesQuery are the mention list's selection and the query it
	// was chosen for, the same pair the command picker keeps. filesCol is the
	// widest path in the tree and fileOpts is the tree as the filter takes it,
	// both built once so a paint costs no pass over five thousand paths, and
	// filesErr is why a read produced nothing. mentionShut and mentionShutAt
	// are the line and caret the operator's esc dismissed the list at: the list
	// has no open flag either, and this is the one thing a derivation of the
	// line cannot say.
	files        []string
	fileOpts     []palette.Command
	filesFor     string
	filesDone    bool
	filesReading bool
	filesErr     error
	filesCol     int
	fileList     func(string) filesListed
	filesSel     int
	filesQuery   string
	// filesDropped is how many candidates the enumeration refused because the
	// @grammar cannot carry them, so the list can say it hid a file rather than
	// lying about the tree.
	filesDropped int
	// filesMatch is the filter's answer for filesMatchQuery, kept so a frame
	// costs no re-rank of the tree. Derived state, so paint may fill it.
	filesMatch      []int
	filesMatchQuery string
	mentionShut     string
	mentionShutAt   int

	// images are the local paths attached to the next turn, in the order they
	// were pasted. editPath is the temp file an editor owns, empty when none
	// does.
	images   []string
	editPath string
	// reading is a clipboard read in flight, so a second ctrl+v cannot queue a
	// duplicate behind the first.
	reading bool

	// offset is how many transcript rows the operator scrolled up from the
	// tail. Zero follows the tail, which is where a conversation lives.
	//
	// held and anchor are the same place said the other way: anchor is the row
	// the window starts on while the operator is reading above the tail. A
	// conversation grows at its tail, so a window placed by its distance from
	// the tail slides one row down for every row that arrives, and the page
	// moves under the operator's eye while they read it. The anchor does not
	// move, so the rows that arrive are the ones the overlay below is for.
	//
	// seen is the row count the conversation had when the window was last at
	// the tail. Whatever the count is now is what arrived while the operator
	// read above it, which is the only thing a bar that reads "new messages"
	// may say.
	//
	// built is the row count the last painted body held. It is read from the
	// rows the paint already built, so the bar costs no second pass over them.
	offset int
	held   bool
	anchor int
	seen   int
	built  int

	// showThink puts the model's reasoning in the transcript. Off by default:
	// the answer is the product, the thinking is the working.
	showThink bool
	// expandTools lifts the line cap on every tool block.
	expandTools bool

	// live and think are the turn streaming now, drained from stream on a tick.
	live, think string
	stream      *streamBuffer
	// liveStyled is the styled part of live: the rows built for the blocks the
	// answer has closed, the width they were built at and where they end. It is
	// kept so a tick that closes no block re-renders nothing.
	liveStyled livePrefix
	// liveParses counts the markdown parses the live answer has cost, so a test
	// can prove a tick that closes nothing parses nothing.
	liveParses int

	// turns joins the turn goroutine on shutdown, so the log is closed after
	// the last write rather than under it.
	turns sync.WaitGroup

	// bill is the measured meter line, rebuilt with the transcript rows from
	// the same snapshot.
	bill string

	// busy is a turn in flight; aborted is the operator's esc having cancelled
	// it, so the error reads as a cancellation and not a failure.
	busy    bool
	aborted bool
	label   string

	// now is the clock a running tool block reads. Zero means the real one, so
	// the live path leaves it alone and a test stops it on a fixed instant
	// rather than racing the wall clock.
	now time.Time

	// queued is every line the turn has not read yet, in arrival order, as the
	// loop reported it on the last key that added one. The view holds a copy so
	// the paint can show the queue and alt+up can restore it; the loop keeps the
	// originals, and alt+up takes them so nothing is delivered twice.
	queued []sin.QueuedLine

	// statusHooks is the screen's status channel, and ready says this view has
	// already reported that sin is up. The report is what a launching harness
	// polls for, so it is sent once, after the first frame.
	//
	// It is not called hooks: the session hooks below already carry that name,
	// and they are main's. Two things are called a hook in this file and they
	// are different things, so the status one is named for what it carries.
	// It holds one value for the screen and is set once, before the first
	// frame, because the ready report has to exist before any session's loop
	// does: a loop owns its own hooks, and the frame is painted before a loop
	// has run.
	statusHooks sin.Hooks
	ready       bool

	// notice is one line for the footer: what the last action did.
	notice    string
	noticeErr bool
	spin      int

	// hist is every line sent, oldest first, rebuilt from the log at open. up
	// walks back through it; down restores the draft the field held.
	hist      []string
	histIdx   int
	recalling bool
	draft     string
	draftPos  int

	// panel is a transient view over the session, such as the timetable or the
	// session list. Any key but a scroll key dismisses it; it never enters the log.
	panel []string
	// panelScroll is how many panel rows the operator scrolled up from the
	// tail. Every command that opens a panel puts it back at the top.
	panelScroll int

	// page is the live browser page the timetable panel armed, or nil. It is
	// written on the tick and nowhere else, so no writer outlives the frame.
	page *livePage
	// panelTimeline says the open panel is the timetable, which is the one panel
	// with a key of its own. Every other panel dismisses on any key.
	panelTimeline bool

	// log is the transcript's source. agent is the loop a plain line reaches.
	// open opens another log and its loop, so /new and /session can move.
	// release ends what the open session started outside this process.
	log     *sin.Session
	agent   chat
	open    func(id string) (opened, error)
	release func()
	// cancel ends the work in flight. It carries the cause, so the loop can
	// tell the operator's esc from a shutdown: only the keyboard passes
	// sin.ErrOperatorAbort, and only that writes the abort record the model
	// reads.
	cancel context.CancelCauseFunc

	// hooks are the behaviour this run attaches to every session's start and
	// end. Every door fires them, so a behaviour has one home: the shelf panes
	// a session made, the pool it dialled, the line it posts to the box.
	hooks sessionHooks

	// cache is the transcript rows built for the last frame. A cache is a frame
	// of thousands of rows, so rebuilding it on every tick would be work the
	// operator cannot see.
	cache    [][]segment.Seg
	cacheKey rowsKey
	// cacheOrigins is one origin per cached row, so a click on a painted answer
	// cell names the record and byte it came from. It is built with the rows and
	// keyed by the same key, so a repaint at the same width costs no second pass.
	cacheOrigins []answerOrigin

	// annotate is the mode: the last settled answer is selected over. anSeq is
	// the target record's Seq, -1 when there is nothing to annotate, and anText
	// is that record's content as it read when the mode opened, so a later record
	// or a fold cannot move the selection under the operator. anStart and anEnd
	// are byte offsets into anText, Start <= End. anEditing says the comment is
	// being written; anList is the comments committed so far.
	annotate  bool
	anSeq     int
	anText    string
	anStart   int
	anEnd     int
	anEditing bool
	anList    []annotation
	// anPressAt and the anPressSeq/Start/End triple remember the last left
	// press while the mode is closed, so entering takes a double press on one
	// word.
	anPressAt    time.Time
	anPressSeq   int
	anPressStart int
	anPressEnd   int
}

// opened is one session the opener built: the log, the loop reading it, and the
// way it ends. A session with nothing outside this process to end leaves
// release nil, which is what a frame run and a local runner leave behind.
type opened struct {
	log     *sin.Session
	agent   chat
	release func()
	// hooks is this session's status channel, the same value the loop writes to.
	// The view keeps a reference for its one startup report and owns nothing:
	// the session owns the value and the close drops it.
	hooks sin.Hooks
}

// sessionHooks is what a run does when a session log opens and when it closes.
// A run registers what it needs and every door fires it, so the next behaviour
// costs a registration and no new call site.
type sessionHooks struct {
	open  []func(*sin.Session)
	close []func(*sin.Session)
}

// onOpen and onClose register one behaviour for each end of a session.
func (m *model) onOpen(fn func(*sin.Session))  { m.hooks.open = append(m.hooks.open, fn) }
func (m *model) onClose(fn func(*sin.Session)) { m.hooks.close = append(m.hooks.close, fn) }

// sessionOpened records the log and its loop, then fires the open behaviours.
// The history comes from the log, so a switch and a first open rebuild it the
// same way.
func (m *model) sessionOpened(o opened) {
	m.log, m.agent, m.release = o.log, o.agent, o.release
	// The ready report follows the session: a run that opens no log paints a
	// frame with nothing to report, and the first paint after a session opens is
	// the one that carries the idle status.
	m.statusHooks = o.hooks
	m.ready = false
	m.hist = o.log.History()
	// The frame names the model the loop actually calls. Every door that opens a
	// session runs this, so a switch or /new can never leave the header printing
	// a model the next turn does not send.
	m.syncModel()
	for _, fn := range m.hooks.open {
		fn(o.log)
	}
}

// sessionClosed ends the open session: the behaviour the run attached, the
// surface the session started, the loop and the file, in that order, so a hook
// still has a log to write to and the pane is gone before the file closes. It
// is safe with no session open, because every close path calls it once.
func (m *model) sessionClosed() {
	// The live page draws this log, so it stops with it. It is stopped here as
	// well as at the switch and at the exit, because the page must never be able
	// to outlive the file it reads.
	m.stopPage()
	log := m.log
	if log == nil {
		m.agent, m.release = nil, nil
		return
	}
	for _, fn := range m.hooks.close {
		fn(log)
	}
	if m.release != nil {
		m.release()
		m.release = nil
	}
	if c, ok := m.agent.(closer); ok {
		c.Close()
	}
	_ = log.Close()
	m.log, m.agent = nil, nil
}

// newModel builds the frame at the default pipe size. A terminal resize, or an
// explicit option, replaces the geometry before the first paint.
func newModel(session string) *model {
	if session == "" {
		session = "main"
	}
	// anSeq is -1 until a mode opens on an answer: no record to annotate.
	return &model{cols: 80, rows: 24, session: session, anSeq: noOrigin, catalogPath: sin.ModelsCachePath()}
}

// shortModel drops the vendor prefix: a header is not a catalogue entry.
func shortModel(id string) string {
	if i := strings.LastIndexByte(id, '/'); i >= 0 && i+1 < len(id) {
		return id[i+1:]
	}
	if id == "" {
		return "-"
	}
	return id
}

// key applies one key and returns the work it asks the loop for.
func (m *model) key(k tui.Key) []tui.Cmd {
	// ctrl+c is the quit key, and the abort key while a turn runs. q is a rune
	// here: the prompt is a text field, so no letter may end the program.
	if k.Name == "ctrl+c" {
		if m.busy {
			m.abort()
			return nil
		}
		return []tui.Cmd{{Quit: true}}
	}

	// A scroll key moves a long panel instead of dismissing it. The panel is
	// still a glance: nothing but the viewport changes, and the session stays.
	if m.panel != nil {
		switch k.Name {
		case "pgup":
			m.panelScrollBy(m.bodyRows())
			return nil
		case "pgdown":
			m.panelScrollBy(-m.bodyRows())
			return nil
		case "home":
			m.panelScrollBy(m.maxOffset())
			return nil
		case "end":
			m.panelScrollBy(-m.maxOffset())
			return nil
		case "b":
			// The timetable panel's first key: it arms the browser page, or it
			// turns following on and off. The panel stays open, so the header
			// can say which of the two the key would do next.
			if m.panelTimeline {
				m.togglePage()
				return nil
			}
		case "s":
			// The timetable panel's second key: it stops the page from either
			// live state. Stop is not a step in the cycle the first key walks,
			// so an operator holding the page still to read a detail cannot
			// lose it to the key that made it.
			if m.panelTimeline && m.pageArmed() {
				m.stopPage()
				m.notice, m.noticeErr = "page stopped", false
				m.redrawTimeline()
				return nil
			}
		}
	}
	// The panel is a glance, not a place: any other key puts the session back.
	if m.panel != nil {
		m.panel, m.panelTimeline = nil, false
		return nil
	}

	// The notes column owns the keys a list needs while it is open, and it sits
	// first of the lists: it is a side panel beside the conversation, so nothing
	// it holds may start a turn, queue a line or open a second list. The line is
	// its filter.
	if m.notesOpen {
		return m.notesKey(k)
	}

	// The resume picker owns the keys a list needs; everything else edits the
	// line, which is its filter.
	if m.resumeOpen {
		rows := m.resumeMatches()
		sel := selIn(rows, m.resumeSel)
		switch k.Name {
		case "up":
			if sel > 0 {
				m.resumeSel = sel - 1
			}
			return nil
		case "down":
			if sel < len(rows)-1 {
				m.resumeSel = sel + 1
			}
			return nil
		case "enter":
			m.openPicked()
			return nil
		case "esc":
			if m.resumeQuit {
				return []tui.Cmd{{Quit: true}}
			}
			m.closeResume()
			return nil
		case "ctrl+d":
			m.deletePicked()
			return nil
		}
		// The list owns the frame, so no key that would start a turn, queue a
		// line, run a command or open a second list reaches past it. What is
		// left is the line, which is the filter, and ctrl+x, which drops the
		// attachments the strip still shows.
		if k.Name == "ctrl+x" {
			m.clearImages()
			return nil
		}
		if !editsLine(k) {
			return nil
		}
	}

	// The model picker owns the keys a list needs, after the panel and the
	// session picker: one list at a time, and the session's own door first.
	if m.modelOpen {
		rows := m.modelMatches()
		sel := selIn(rows, m.modelSel)
		switch k.Name {
		case "up":
			if sel > 0 {
				m.modelSel = sel - 1
			}
			return nil
		case "down":
			if sel < len(rows)-1 {
				m.modelSel = sel + 1
			}
			return nil
		case "enter":
			m.pickModel()
			return nil
		case "esc":
			m.closeModel()
			return nil
		}
		// The same rule as the session list: the list keys are the list's, the
		// line is the filter, ctrl+x drops the attachments, and every other key
		// does nothing at all. alt+enter used to fall through this block and
		// queue a line, which started a turn under an open list.
		if k.Name == "ctrl+x" {
			m.clearImages()
			return nil
		}
		if !editsLine(k) {
			return nil
		}
	}

	// The key picker owns the keys a list needs, after the model list and the
	// session picker: one list at a time, and the same four keys the other lists
	// answer.
	if m.keyOpen {
		rows := m.keyMatches()
		sel := selIn(rows, m.keySel)
		switch k.Name {
		case "up":
			if sel > 0 {
				m.keySel = sel - 1
			}
			return nil
		case "down":
			if sel < len(rows)-1 {
				m.keySel = sel + 1
			}
			return nil
		case "enter":
			m.pickKey()
			return nil
		case "esc":
			m.closeKey()
			return nil
		}
		// The same rule as the model list: the list keys are the list's, the line
		// is the filter, ctrl+x drops the attachments, and every other key does
		// nothing at all, so a key that would start a turn cannot reach past an
		// open list.
		if k.Name == "ctrl+x" {
			m.clearImages()
			return nil
		}
		if !editsLine(k) {
			return nil
		}
	}

	// The annotate mode owns the keys while it is open, after the panel and the
	// three flag lists: one surface at a time, and a list that owns the frame
	// keeps its own keys first. The hook sits above the mention and command
	// pickers because the comment line is the operator's own text: a "/" or an
	// "@" typed into a comment is a character, not a list. The mode has no line
	// of its own to fall back on, so every key it does not name is swallowed
	// rather than landing in the prompt.
	if m.annotate {
		return m.annotateKey(k)
	}

	// The file list is open while the caret sits in a mention token. It sits
	// after the session and model lists and before the command picker, so one
	// list holds the frame at a time and the rule the other lists keep is the
	// rule here: the list keys are the list's, the line is the filter, ctrl+x
	// drops the attachments, and every other key does nothing at all. A key
	// that would start a turn, queue a line, run a command or open a second list
	// never reaches past this block, which is why enter completes here and a
	// second enter is what sends.
	if m.mentionOpen() {
		rows := m.settleFilePick()
		switch k.Name {
		case "up":
			sel := m.filePickSel(rows)
			if sel > 0 {
				m.filesSel = sel - 1
			}
			return nil
		case "down":
			sel := m.filePickSel(rows)
			if sel < len(rows)-1 {
				m.filesSel = sel + 1
			}
			return nil
		case "tab":
			m.insertFile(rows, false)
			return nil
		case "enter":
			m.insertFile(rows, true)
			return nil
		case "esc":
			m.closeMention()
			return nil
		}
		if k.Name == "ctrl+x" {
			m.clearImages()
			return nil
		}
		if !editsLine(k) {
			return nil
		}
		// The line is the filter, so the edit lands and the list follows it. The
		// key goes to the line alone: typeKey is exactly the set editsLine
		// names, so nothing here can send, queue, run a command or open another
		// list. The tree is asked for after the edit, because the rune that
		// opens a list this frame did not have is the one that typed the "@".
		m.typeKey(k)
		return m.readFiles()
	}

	// The picker is open while the line is a command being typed. It owns the
	// three keys a list needs; everything else is the prompt's, so typing, the
	// backspace that closes it and the esc that clears the line all behave as
	// they do without it. One list at a time: the model picker's line is its
	// filter, so a slash typed there narrows the catalog and opens no commands.
	if m.commandPickerOpen() {
		rows := m.settlePick()
		switch k.Name {
		case "up":
			if m.pick > 0 {
				m.pick--
			}
			return nil
		case "down":
			if m.pick < len(rows)-1 {
				m.pick++
			}
			return nil
		case "tab":
			// Tab completes the highlighted command. It is not text, so it
			// only edits the line here, where the list is open on a match.
			if len(rows) > 0 {
				m.completePick(commandTable[rows[m.pick]])
			}
			return nil
		case "enter":
			if len(rows) > 0 {
				m.runPick(commandTable[rows[m.pick]])
				return m.enter()
			}
		}
	} else {
		m.pick, m.pickQuery = 0, ""
	}

	// A key that edits the line or moves the caret ends the esc that dismissed a
	// mention list: the operator is editing again, and a list that stayed shut
	// through their typing would be a list esc could not re-open. Every other
	// key leaves the dismissal alone, so a ctrl+t or a scroll does not bring the
	// list back.
	if editsLine(k) {
		m.mentionShut, m.mentionShutAt = "", 0
	}
	cmds := m.editFrame(k)
	// The mention list a key opens hands the read off here: the "@" that opened
	// it was typed by this key, and the read is a request, so it travels as a
	// command and never blocks the frame.
	if m.mentionOpen() {
		cmds = append(cmds, m.readFiles()...)
	}
	return cmds
}

// editFrame is the router's tail with no list in front of it: the frame's own
// keys, the history, and then the line. A list never hands a key here, because
// this is where a turn is started and a command is run; it hands one to typeKey,
// which is the line alone.
func (m *model) editFrame(k tui.Key) []tui.Cmd {
	switch k.Name {
	case "esc":
		if m.busy {
			m.abort()
			return nil
		}
		// Cancel drops the line the operator was composing, the way sin
		// cancels a turn, and the blocks behind its placeholders with it.
		m.prompt, m.caret, m.pastes = nil, 0, nil
	case "ctrl+t":
		m.showThink = !m.showThink
		m.notice, m.noticeErr = "thinking hidden", false
		if m.showThink {
			m.notice = "thinking shown"
		}
	case "ctrl+o":
		m.expandTools = !m.expandTools
		m.notice, m.noticeErr = "tool output collapsed", false
		if m.expandTools {
			m.notice = "tool output expanded"
		}
	case "pgup":
		m.scrollBy(max(1, m.bodyRows()/2))
	case "pgdown":
		m.scrollBy(-max(1, m.bodyRows()/2))
	case "home":
		m.scrollBy(m.maxOffset())
	case "end", "ctrl+end":
		m.scrollBy(-m.maxOffset())
	// alt+n toggles the notes column. While the column is open notesKey owns
	// the key, so this case only ever runs with the column closed.
	case "alt+n":
		return m.toggleNotes()
	case "ctrl+g":
		return m.edit()
	case "ctrl+v":
		return m.paste()
	case "ctrl+x":
		m.clearImages()
	case "enter":
		return m.enter()
	case "alt+enter":
		// The other door into the turn in flight: this line is the operator's
		// next, read when the model asks for no tools. With no turn running
		// there is nothing to queue into, so it is an ordinary send. A command
		// line is never a follow-up, so it takes enter's rule instead of the
		// queue: the model must not read the operator's slash line as a message.
		if !m.busy || isCommandLine(m.promptText()) {
			return m.enter()
		}
		return m.queueLine(sin.QueuedLine{Kind: "follow-up"})
	case "alt+up":
		// Take every queued line back, the way pi's dequeue does, so nothing
		// the operator typed is lost to a turn that ends early.
		m.dequeue()
		return nil
	case "up":
		m.recallUp()
	case "down":
		m.recallDown()
	default:
		m.typeKey(k)
	}
	return nil
}

// typeKey applies one key to the line itself: the runes, the backspace, the
// caret moves and the word delete, and nothing else. It is the whole of
// editsLine's set and exactly it, so a list that owns the frame hands a key here
// and can neither start a turn, queue a line, run a command nor open a second
// list with it.
func (m *model) typeKey(k tui.Key) {
	switch k.Name {
	case "shift+enter", "ctrl+j":
		// A newline is content, not a send: the prompt block breaks its row
		// here and the caret moves to the start of the next one.
		m.insert('\n')
	case "left":
		m.caret = max(0, m.caret-1)
	case "right":
		m.caret = min(len(m.prompt), m.caret+1)
	case "ctrl+a":
		m.caret = 0
	case "ctrl+e":
		m.caret = len(m.prompt)
	case "ctrl+u":
		m.prompt, m.caret, m.pastes = nil, 0, nil
	case "paste":
		// A bracketed paste is one insert, never a rune-by-rune walk: a large
		// block becomes one placeholder rune, so the line stays short.
		m.pasteText(k.Text)
	case "ctrl+w":
		m.deleteWord()
	case "backspace":
		if m.caret > 0 {
			m.prompt = append(m.prompt[:m.caret-1], m.prompt[m.caret:]...)
			m.caret--
			// The removed rune may have been a placeholder, so its block is
			// freed here and the store never grows past the line.
			m.compactPastes()
		}
	case "delete":
		if m.caret < len(m.prompt) {
			m.prompt = append(m.prompt[:m.caret], m.prompt[m.caret+1:]...)
			m.compactPastes()
		}
	default:
		r, ok := printable(k.Name)
		if !ok {
			return
		}
		m.insert(r)
	}
}

// clearImages drops the attachments. It is the one frame key a list lets
// through besides the line itself: the attachment strip still paints under an
// open list with its own ctrl+x hint, so a dead key would make the frame lie. It
// starts no turn, queues nothing, runs no command and opens no list, which is
// what the list block drops.
func (m *model) clearImages() {
	if len(m.images) > 0 {
		m.images = nil
		m.notice, m.noticeErr = "images cleared", false
	}
}

// editsLine says whether a key edits the prompt line: the text keys and the
// caret keys, and nothing else. A list uses it to hold the frame: the line is
// its filter, so typing narrows it, while every key that would start a turn,
// queue a line, run a command or open another list is dropped. clearImages is
// the one exception, and each list block names it above this call.
func editsLine(k tui.Key) bool {
	switch k.Name {
	case "backspace", "delete", "left", "right", "ctrl+a", "ctrl+e", "ctrl+u",
		"ctrl+w", "shift+enter", "ctrl+j", "paste":
		return true
	}
	_, ok := printable(k.Name)
	return ok
}

// insert puts one rune at the caret and moves the caret past it.
func (m *model) insert(r rune) {
	m.prompt = append(m.prompt, 0)
	copy(m.prompt[m.caret+1:], m.prompt[m.caret:])
	m.prompt[m.caret] = r
	m.caret++
}

// printable reads a decoded key name as the rune it inserts. The decoder names
// a printable key by the rune itself, so exactly one rune is printable; every
// named key is a word.
func printable(name string) (rune, bool) {
	r := []rune(name)
	if len(r) != 1 {
		return 0, false
	}
	return r[0], true
}

// bodyRows is how many rows the transcript gets at this size. It is the same
// arithmetic layoutOf does, kept here so scrolling needs no frame.
func (m *model) bodyRows() int {
	l := m.layoutOf()
	return l.bodyRows
}

// wheelRows is one wheel notch: three rows, which is what a notch means in every
// program the operator already scrolls.
const wheelRows = 3

// mouse applies one report. A wheel notch scrolls, because a long panel is a
// document the operator reads with the same wheel. A left press selects the word
// under the pointer while the annotate mode is open; with the mode closed, a
// double press on one word opens it there.
func (m *model) mouse(ev tui.Mouse) {
	if m.panel != nil {
		m.panelScrollBy(wheelRows * ev.Wheel)
		return
	}
	if ev.Wheel == 0 {
		m.click(ev)
		return
	}
	m.scrollBy(wheelRows * ev.Wheel)
}

// click handles a report that names a button. Only a left press does anything:
// a right or middle press and a release leave the frame as it was. A list or a
// picker that owns the frame swallows the click whole, because the rows it
// paints are not the conversation's.
func (m *model) click(ev tui.Mouse) {
	if ev.Button != 0 || ev.Release || m.blockOpen() {
		return
	}
	// The report carries a 1-based cell, because that is what the terminal
	// sends; the frame counts its cells from zero.
	col, row := ev.Col-1, ev.Row-1
	seq, at, ok := m.clickOrigin(col, row)
	if !ok {
		return
	}
	// The mode covers the last settled answer alone, so a click on any other
	// record changes nothing: a selection there could not be quoted from the
	// one answer the mode holds.
	if !m.annotate {
		last, text, ok := m.lastAnswer()
		if !ok || last != seq {
			return
		}
		// A single press is what focusing this pane sends, so only a double
		// press on one word opens the mode. A press that does not pair still
		// arms the next one.
		start, end := wordAt(text, at)
		if !m.isAnnotateDoubleClick(last, start, end) {
			return
		}
		m.beginAnnotate(last, text)
	}
	if seq != m.anSeq {
		return
	}
	m.anStart, m.anEnd = wordAt(m.anText, at)
	m.anEditing = false
	m.notice, m.noticeErr = "", false
}

// clickOrigin turns one painted cell into the record and byte it names: a click
// names the cell, the map names its record, and this is the arithmetic between
// them.
//
// The row is read the way the paint reads it: the body's first row is the header
// plus one, the transcript's own first row is the tail of the conversation less
// the window's offset, so a scrolled view names the row the operator is looking
// at and not the row at that index from the top.
func (m *model) clickOrigin(col, row int) (seq, at int, ok bool) {
	if col < 0 || row < 0 || m.cols <= 0 || m.rows <= 0 {
		return 0, 0, false
	}
	l := m.layoutOf()
	if l.margin > 0 {
		col -= l.margin
	}
	if col < 0 || col >= l.width {
		return 0, 0, false
	}
	// A click outside the body is on the header, the strip, the prompt or the
	// footer, none of which is answer text.
	if row < l.bodyTop || row >= l.bodyTop+l.bodyRows {
		return 0, 0, false
	}
	// The row count is the one the last paint settled on, never a fresh pass:
	// a click is a read of the frame the operator is looking at, and the frame
	// already counted its rows.
	total := m.built
	if total <= 0 {
		return 0, 0, false
	}
	start, pad := windowRows(total, l.bodyRows, m.offset)
	y := row - l.bodyTop - pad
	if y < 0 {
		return 0, 0, false
	}
	return m.originAt(start+y, col)
}

// scrollBy moves the transcript up by n rows. A negative n walks back toward
// the tail, and either end clamps: the window is the tail or a real row above
// it, never a number past the head, because the footer reports it.
func (m *model) scrollBy(n int) {
	was := m.offset
	m.offset = min(max(0, m.offset+n), m.maxOffset())
	// The rows are counted once per key, never per frame: a key is a gesture the
	// operator made, and the paint settles from the rows it builds itself.
	rows := m.rowCount()
	top := max(rows-m.bodyRows(), 0)
	switch {
	case m.offset == 0:
		m.held = false
		m.seen = rows
	case was == 0:
		// Leaving the tail: the rows there now are the ones the operator has
		// seen, and anything that arrives after this is news.
		m.seen = rows
	}
	if m.offset > 0 {
		m.anchor = top - m.offset
		m.held = true
	}
}

// rowCount is how many transcript rows the body scrolls over, measured the way
// the paint measures them. The transcript rows come from the frame's cache, so
// the cost is the live tail's, which is one build. A key path calls this once;
// the paint settles from the rows it built and calls it not at all.
func (m *model) rowCount() int {
	l := m.layoutOf()
	return len(m.transcript(l.width)) + len(m.liveRows(l.width))
}

// settleWindow keeps the window on the row the operator was reading while the
// conversation grows past it. A held window is placed by anchor, so the rows
// that arrive land below it and cannot slide the page; placing it by its
// distance from the tail would move it one row per row the turn writes.
//
// rows is the row count the frame just built and height is the rows it has, so
// the caller that already holds both does not count them again. The paint calls
// this from the rows it built, so a rewrap or a record written by something else
// moves the window with no key and no tick, and the reading position survives
// both.
func (m *model) settleWindow(rows, height int) {
	m.built = rows
	if !m.held {
		return
	}
	top := max(rows-height, 0)
	m.offset = top - min(m.anchor, top)
	if m.offset <= 0 {
		m.held = false
		m.seen = rows
	}
}

// newerCount is how many rows sit below the window that the operator has not
// seen: the rows the conversation has grown by since they were last at the
// tail. A window at the tail has nothing below it, so the bar has nothing to
// say, and a window above the tail with no arrival behind it has nothing new to
// name either.
//
// It reads the count the last body built, never the conversation: the bar is
// painted from the same frame as the rows it describes, and a second pass over
// them would be work the operator cannot see.
func (m *model) newerCount() int {
	if !m.held && m.offset == 0 {
		return 0
	}
	return max(m.built-m.seen, 0)
}

// panelBeyond is how many panel rows sit above the viewport: the whole panel,
// wrapped at this width, less the rows the body shows.
func (m *model) panelBeyond(l layout) int {
	n := 0
	for _, line := range m.panel {
		n += len(wrapLine(line, l.width))
	}
	return max(0, n-l.bodyRows)
}

// panelScrollBy moves the open panel by n rows. The clamp is the panel's own,
// so a scroll at either end stops instead of scrolling the session behind it.
func (m *model) panelScrollBy(n int) {
	m.panelScroll = min(max(0, m.panelScroll+n), m.maxOffset())
}

// maxOffset is the furthest the window can scroll from the tail: the rows beyond
// the body. It reads the same rows the frame does, so the clamp and the footer
// agree with the paint.
func (m *model) maxOffset() int {
	l := m.layoutOf()
	if m.panel != nil {
		return m.panelBeyond(l)
	}
	return max(0, m.rowCount()-l.bodyRows)
}

// enter sends the line, or runs the command it names. The trim takes the
// leading and trailing whitespace only, so a newline inside the line stays in
// the content the model receives.
//
// While a turn runs, plain enter steers instead of refusing: the line joins the
// turn after its current tool batch. A "!" command still refuses, because it
// runs in the same shell the turn's tools use. A slash command refuses too,
// unless it only reads: a command that asks the frame or the log for what it
// already holds needs nothing the turn owns, so it runs at once.
func (m *model) enter() []tui.Cmd {
	// Every placeholder is spliced back to its block before the text leaves the
	// view, so the model, the log and the history see real text. The trim takes
	// whitespace off the line's own runes only: a block keeps its leading and
	// trailing bytes exactly as pasted.
	text := m.sendText()
	// A read command reaches its panel while a turn runs. Everything else that
	// acts on the session waits, and a plain line steers.
	if m.busy && !readsCommand(text) {
		if strings.HasPrefix(text, "/") || strings.HasPrefix(text, "!") {
			m.notice, m.noticeErr = "busy: finish or esc first", true
			return nil
		}
		return m.queueLine(sin.QueuedLine{Kind: "steer"})
	}
	if text == "" && len(m.images) == 0 {
		return nil
	}
	// A bare "!" is not a command: there is nothing to run, so the line stays
	// where it is rather than vanishing into an empty shell.
	if text == "!" {
		m.notice, m.noticeErr = "! wants a command after it", true
		return nil
	}
	m.prompt, m.caret, m.pastes = nil, 0, nil
	if text != "" {
		m.remember(text)
	}
	if strings.HasPrefix(text, "/") {
		return m.command(text)
	}
	if strings.HasPrefix(text, "!") {
		return m.local(text[1:])
	}
	return m.send(text)
}

// local runs the line in the shell the session's tools use, with the same
// runner and the same workspace. The output goes to the transcript through the
// log's cmd record, so it replays and the meter counts no turn for it. The model
// reads the line and its output from that same record, so a question about what
// the operator just ran finds it; what it does not do is cost a round.
func (m *model) local(cmdline string) []tui.Cmd {
	cmdline = strings.TrimSpace(cmdline)
	if cmdline == "" {
		m.notice, m.noticeErr = "! wants a command after it", true
		return nil
	}
	if m.agent == nil {
		m.notice, m.noticeErr = "no session open", true
		return nil
	}
	loop, ok := m.agent.(localer)
	if !ok {
		m.notice, m.noticeErr = "this session cannot run commands", true
		return nil
	}
	m.busy = true
	m.label = "running"
	m.notice, m.noticeErr = "", false
	ctx, cancel := context.WithCancelCause(context.Background())
	m.cancel = cancel
	m.turns.Add(1)
	return []tui.Cmd{{Read: func() any {
		defer m.turns.Done()
		defer cancel(nil)
		_, err := loop.Local(ctx, cmdline)
		return localDone{err: err}
	}}}
}

// localDone is what a finished local command hands back. The output is already
// in the log, so the view only needs the outcome: the transcript paints the
// rows from the record.
type localDone struct{ err error }

// queueLine hands the line to the turn in flight and clears the field. An
// attached image is not part of the queue: a steer carries text alone, so an
// image stays on the frame for the next turn rather than being dropped here.
//
// A loop that cannot steer is not a failure: the view says it is busy and keeps
// the line in the field, so the operator can send it when the turn ends. Losing
// it would be the one outcome a queue exists to prevent.
func (m *model) queueLine(want sin.QueuedLine) []tui.Cmd {
	// The queued strip and the loop both see real text, never a placeholder,
	// and a block keeps every byte it was pasted with.
	text := m.sendText()
	if text == "" {
		return nil
	}
	if m.agent == nil {
		m.notice, m.noticeErr = "no session open", true
		return nil
	}
	switch want.Kind {
	case "steer":
		s, ok := m.agent.(steerer)
		if !ok {
			m.notice, m.noticeErr = "busy: this session cannot steer, so the line is still yours", true
			return nil
		}
		s.Steer(text)
	default:
		f, ok := m.agent.(followUpper)
		if !ok {
			m.notice, m.noticeErr = "busy: this session cannot queue a follow-up, so the line is still yours", true
			return nil
		}
		f.FollowUp(text)
	}
	// The line is the loop's now, so the field lets it go, blocks and all.
	m.prompt, m.caret, m.pastes = nil, 0, nil
	m.queued = append(m.queued, sin.QueuedLine{Kind: want.Kind, Input: text})
	if want.Kind == "steer" {
		m.notice, m.noticeErr = "queued: steer", false
	} else {
		m.notice, m.noticeErr = "queued: follow-up", false
	}
	return nil
}

// dequeue takes every queued line back into the field, oldest first, joined by
// a newline, with the field's own text kept after them. It empties both queues:
// the view's copy and the loop's, because a line left in the loop would also be
// delivered, and the operator would read their own words twice.
func (m *model) dequeue() {
	held := m.queued
	if t, ok := m.agent.(taker); ok {
		held = t.Take()
	}
	m.queued = nil
	if len(held) == 0 {
		m.notice, m.noticeErr = "no queued messages to restore", false
		return
	}
	parts := make([]string, 0, len(held))
	for _, line := range held {
		parts = append(parts, line.Input)
	}
	// The field's own text keeps its fold: the placeholders in it are spliced
	// as runes and the store behind them stays, so a restored line that carries
	// a block is one rune and not a wall of text. A queued line is plain text,
	// because it was expanded before it left the view.
	own := m.prompt
	if strings.TrimSpace(m.sendText()) == "" {
		own = nil
	}
	head := []rune(strings.Join(parts, "\n"))
	if len(parts) > 0 && len(own) > 0 {
		head = append(head, '\n')
	}
	m.prompt = append(head, own...)
	m.caret = len(m.prompt)
	m.compactPastes()
	m.notice, m.noticeErr = fmt.Sprintf("restored %d queued message", len(held)), false
	if len(held) > 1 {
		m.notice += "s"
	}
}

// send starts one turn off the key path. The turn streams into the model's
// buffer and its answer comes back through Apply, so the loop stays the only
// place that starts a goroutine.
func (m *model) send(text string) []tui.Cmd {
	if m.agent == nil {
		m.notice, m.noticeErr = "no session open", true
		return nil
	}
	m.busy = true
	m.label = "thinking"
	m.notice, m.noticeErr = "", false
	m.clearStream()
	if m.stream != nil {
		m.stream.start()
	}
	// The attachments belong to this turn alone, so they are taken off the frame
	// and into the turn before it starts.
	images := m.images
	m.images = nil
	ctx, cancel := context.WithCancelCause(context.Background())
	m.cancel = cancel
	agent := m.agent
	m.turns.Add(1)
	return []tui.Cmd{{Read: func() any {
		defer m.turns.Done()
		defer cancel(nil)
		return turnDone{err: agent.TurnTyped(ctx, text, text, images)}
	}}}
}

// abort cancels the turn in flight. The result arrives through Apply, so the
// line is cleared and the notice is written in one place.
//
// The cause is the operator's, so the loop can tell this esc from a cancel
// nobody asked for: the turn then writes the record that tells the model the
// stop was a person at the keyboard, and not the environment failing.
func (m *model) abort() {
	if !m.busy || m.cancel == nil {
		return
	}
	m.cancel(sin.ErrOperatorAbort)
	m.aborted = true
}

// apply takes the loop's answer to a turn, an editor, or a clipboard read.
func (m *model) apply(msg any) {
	switch v := msg.(type) {
	case turnDone:
		m.applyTurn(v)
	case localDone:
		m.applyLocal(v)
	case tui.Notice:
		m.applyNotice(v)
	case clipboardRead:
		m.applyClipboard(v)
	case routeTable:
		if v.rerouted {
			m.applyReroute(v)
		} else {
			m.applyRoute(v)
		}
	case modelCatalog:
		if m.catalogReads > 0 {
			m.catalogReads--
		}
		m.applyCatalog(v)
	case filesListed:
		m.applyFiles(v)
	}
}

// applyTurn takes the loop's answer to a turn.
func (m *model) applyTurn(done turnDone) {
	m.busy = false
	m.cancel = nil
	m.label = ""
	// Settle the stream before the tail is cleared: a chunk the last tick did
	// not drain is stale now that the log holds the answer, and a later tick
	// would show it twice.
	if m.stream != nil {
		m.stream.settle()
	}
	m.clearStream()
	aborted := m.aborted
	m.aborted = false
	switch {
	case done.err != nil && aborted && errors.Is(done.err, context.Canceled):
		m.notice, m.noticeErr = "turn aborted", false
	case done.err != nil:
		m.notice, m.noticeErr = "error: "+done.err.Error(), true
	}
	// The turn drained what it read, so the view's copy is stale: read it back
	// from the loop. A cut-short turn kept its lines, and this is what makes
	// them visible and restorable again.
	m.syncQueued()
	// A turn writes to the tail, and a window with the tail in view follows it,
	// so the operator sees what they just did. A window held above the tail stays
	// where it is: the rows that turn wrote land below it, and the bar says so.
	if !m.held {
		m.offset = 0
	}
}

// applyLocal takes the loop's answer to a local command. The transcript draws
// the rows from the cmd record the loop already wrote, so this only settles the
// frame: a failure is the footer's, and the tail stays where the operator left
// it. A local command never touches the queue, because it never started a turn.
func (m *model) applyLocal(done localDone) {
	m.busy = false
	m.cancel = nil
	m.label = ""
	aborted := m.aborted
	m.aborted = false
	switch {
	case done.err != nil && aborted && errors.Is(done.err, context.Canceled):
		m.notice, m.noticeErr = "command aborted", false
	case done.err != nil:
		m.notice, m.noticeErr = "! "+done.err.Error(), true
	}
	// The rows the command wrote land at the tail. A window held above them stays
	// where the operator left it, and the bar names what is below it.
	if !m.held {
		m.offset = 0
	}
}

// announceReady reports sin idle, once, after the first frame is painted. It is
// the launch seam: a harness polls the pane's status to know the program is up,
// and until this report arrives there is no honest sign. sin used to send
// nothing at startup, so fleet's poll settled on its first pass and a brief
// typed into a terminal that was not yet raw arrived as a newline instead of a
// send.
//
// The flag makes it once per view: a repaint is not news, and a status the
// operator can see should not blink on every resize.
func (m *model) announceReady() {
	if m.ready || m.statusHooks == nil {
		return
	}
	m.ready = true
	m.statusHooks.Status(sin.StateIdle, "")
}

// syncQueued re-reads the queue the loop still holds. It never takes: the lines
// belong to the turn until the operator asks for them back.
func (m *model) syncQueued() {
	q, ok := m.agent.(queuer)
	if !ok {
		return
	}
	m.queued = q.Queued()
}

// edit opens the line in $EDITOR. The loop hands the terminal to the program and
// the notice back; the file is what the line becomes.
func (m *model) edit() []tui.Cmd {
	if m.busy {
		m.notice, m.noticeErr = "busy: finish or esc first", true
		return nil
	}
	if m.editPath != "" {
		return nil
	}
	// The editor opens the real text: every placeholder is spliced back before
	// the file is written, so ctrl+g shows the block the operator pasted.
	path, err := writePromptFile(m.promptText())
	if err != nil {
		m.notice, m.noticeErr = "editor: "+err.Error(), true
		return nil
	}
	m.editPath = path
	return []tui.Cmd{{Exec: &tui.Exec{Args: editorArgs(path), Done: "edited", Fail: "editor failed"}}}
}

// applyNotice is the editor's return: its file becomes the line, newlines and
// all, the caret at the end. A failure is a notice, and the line stays as it
// was.
func (m *model) applyNotice(n tui.Notice) {
	// A note edit is the column's own round trip: the file is the note and not
	// a temp copy of the line, so it is read, kept when it holds text and
	// removed when it does not, and the line is left alone.
	if path := m.notePath; path != "" {
		m.notePath = ""
		m.applyNoteEdited(path, n)
		m.noteFresh = false
		return
	}
	m.noteFresh = false
	path := m.editPath
	m.editPath = ""
	if path == "" {
		m.notice, m.noticeErr = n.Text, n.Err != nil
		return
	}
	b, rerr := os.ReadFile(path)
	_ = os.Remove(path)
	if n.Err == nil {
		n.Err = rerr
	}
	if n.Err != nil {
		m.notice, m.noticeErr = "editor: "+n.Err.Error(), true
		return
	}
	// The editor rewrote the line, so the old store is dropped whole and a
	// returned block over the threshold becomes one fresh placeholder.
	m.applyEdited(editorText(string(b)))
	m.notice, m.noticeErr = "", false
}

// paste reads the clipboard's image off the key path and saves it under the
// session's temp directory. The answer attaches it to the next turn.
func (m *model) paste() []tui.Cmd {
	if m.reading {
		return nil
	}
	m.reading = true
	session := m.session
	return []tui.Cmd{{Read: func() any {
		img, err := readClipboardImage()
		if err != nil {
			return clipboardRead{err: err}
		}
		path, err := saveClipboardImage(imageDir(session), img)
		return clipboardRead{path: path, err: err}
	}}}
}

// applyClipboard takes the image the clipboard served: attached to the next
// turn, or the reason there is none as a notice.
func (m *model) applyClipboard(v clipboardRead) {
	m.reading = false
	if v.err != nil {
		m.notice, m.noticeErr = "image: "+v.err.Error(), true
		return
	}
	m.images = append(m.images, v.path)
	m.notice, m.noticeErr = "image attached: "+filepath.Base(v.path), false
}

// tick drains the stream the turn is writing. It is the only reader, so the
// view's own state stays on the loop goroutine.
func (m *model) tick() {
	if m.stream != nil {
		text, think, stepped := m.stream.drain()
		if stepped {
			m.clearStream()
		}
		m.live += text
		m.think += think
	}
	if m.busy {
		m.spin++
		// A steer leaves the queue when the loop delivers it, which is mid-turn
		// and not an apply: without this read the strip would keep painting a
		// line the model has already read.
		m.syncQueued()
	}
	m.pollTrace()
	// The live page is rewritten here, on the loop's own goroutine, so no
	// writer can outlive the frame it belongs to.
	m.refreshPage()
}

// pollTrace raises the exporter's last complaint on the footer, once. The line
// is the only place the SDK's text reaches a live view: written to os.Stderr it
// would land between two frame writes on the same terminal and smear the screen.
func (m *model) pollTrace() {
	if m.traceNotice == nil {
		return
	}
	line := m.traceNotice()
	if line == "" || line == m.shownTrace {
		return
	}
	m.shownTrace = line
	if m.notice == "" || m.noticeErr {
		m.notice, m.noticeErr = line, true
	}
}

// clearStream drops the streamed tail and the rows styled for it. Every place
// that starts or ends a tail calls it, so no row built for one tail can be
// painted under another.
func (m *model) clearStream() {
	m.live, m.think = "", ""
	m.liveStyled = livePrefix{}
}

// shutdown stops a turn in flight and joins it, so the log is not closed under
// a write and the loop is not left waiting on an answer nobody will read.
func (m *model) shutdown() {
	if m.cancel != nil {
		// No cause: the screen closing is not the operator stopping this turn
		// on purpose, so the loop ends it as it always did.
		m.cancel(nil)
	}
	m.turns.Wait()
	if m.stream != nil {
		m.stream.settle()
	}
}

// commandEntry is one command the prompt understands: the name it is typed and
// dispatched by, the hint the picker shows, whether it takes an argument, and
// whether it only reads the session.
type commandEntry struct {
	Name string
	Hint string
	Arg  bool
	// Reads says the command changes nothing the turn in flight owns: it asks
	// the frame or the log for what they already hold. Such a command runs
	// while a turn runs, because waiting for it buys nothing.
	Reads bool
}

// commandTable is the one place a command is named. The picker lists it and
// command dispatches it, so a command cannot exist for one and not the other.
var commandTable = []commandEntry{
	{Name: "/new", Hint: "start a session, or open the named one", Arg: true},
	{Name: "/session", Hint: "switch to a session, or list them", Arg: true},
	{Name: "/system-prompt", Hint: "show the prompt every call sends", Reads: true},
	{Name: "/timeline", Hint: "show the session's timetable", Reads: true},
	{Name: "/keybindings", Hint: "show the keys the frame answers", Reads: true},
	{Name: "/fold", Hint: "fold the conversation into a summary"},
	{Name: "/reload", Hint: "reload skills; refetch custom catalog, else next /model"},
	{Name: "/model", Hint: "switch the session's model"},
	{Name: "/route", Hint: "show the hosts this model could route to", Reads: true},
	{Name: "/reroute", Hint: "read the host list again and pin what it ranks"},
	{Name: "/route-floor", Hint: "set the context floor: 500k, 1m, 250000 or off", Arg: true},
	{Name: "/timebox", Hint: "set the timebox the model reads: 20m, 1h30m or off", Arg: true},
	{Name: "/key", Hint: "switch the session's key", Arg: true},
	{Name: "/gate", Hint: "show or set the tool gate for this repository", Arg: true},
	{Name: "/annotate", Hint: "annotate the last answer", Reads: true},
	{Name: "/notes", Hint: "open or close the notes column", Reads: true},
}

// commandAliases are the names that dispatch a table entry without listing it.
// /sessions is the plural the operator's fingers already know, and /comment is
// the name the mode goes by once the operator has used it.
var commandAliases = map[string]string{"/sessions": "/session", "/comment": "/annotate"}

// lookupCommand finds the table entry a typed name dispatches, following an
// alias when the name is one.
func lookupCommand(name string) (commandEntry, bool) {
	if canon, ok := commandAliases[name]; ok {
		name = canon
	}
	for _, c := range commandTable {
		if c.Name == name {
			return c, true
		}
	}
	return commandEntry{}, false
}

// isCommandLine says the line is one of the two commands the frame understands:
// a slash name or a "!" shell line. Neither is ever a message for the model, so
// every door that would queue a line sends it through enter's gate instead.
func isCommandLine(text string) bool {
	text = strings.TrimSpace(text)
	return strings.HasPrefix(text, "/") || strings.HasPrefix(text, "!")
}

// readsCommand says whether a command line asks the session for something it
// already holds. A name the table does not hold, or a command that writes,
// reads as false, so the busy gate keeps refusing them and nothing lands on a
// frame a turn is still drawing.
func readsCommand(text string) bool {
	name := text
	if i := strings.IndexByte(text, ' '); i >= 0 {
		name = text[:i]
	}
	entry, ok := lookupCommand(name)
	return ok && entry.Reads
}

// pickerOptions is the table as the palette's filter takes it: the name it
// matches on and the hint it shows.
func pickerOptions() []palette.Command {
	out := make([]palette.Command, len(commandTable))
	for i, c := range commandTable {
		out[i] = palette.Command{Name: c.Name, Hint: c.Hint, Action: c.Name}
	}
	return out
}

// command turns one line into the command it names. The first word is the
// command and the rest its argument; the table is the list of names that
// exist, so the picker and the line share one vocabulary.
func (m *model) command(text string) []tui.Cmd {
	name, arg := text, ""
	if i := strings.IndexByte(text, ' '); i >= 0 {
		name, arg = text[:i], strings.TrimSpace(text[i+1:])
	}
	entry, ok := lookupCommand(name)
	if !ok || (arg != "" && !entry.Arg) {
		m.notice, m.noticeErr = "unknown command: "+text, true
		return nil
	}
	switch entry.Name {
	case "/new":
		m.newSession(arg)
	case "/session":
		if arg == "" {
			m.openResume(false)
		} else {
			m.switchSession(arg)
		}
	case "/system-prompt":
		m.showSystemPrompt()
	case "/reload":
		return m.reloadSkills()
	case "/timeline":
		m.showTimeline()
	case "/keybindings":
		m.showKeybindings()
	case "/fold":
		return m.fold()
	case "/model":
		return m.openModel()
	case "/key":
		return m.openKey(arg)
	case "/gate":
		m.openGate(arg)
	case "/route":
		return m.showRoute()
	case "/reroute":
		return m.showReroute()
	case "/route-floor":
		m.setRouteFloor(arg)
	case "/timebox":
		m.setTimebox(arg)
	case "/annotate":
		m.openAnnotate()
	case "/notes":
		return m.toggleNotes()
	}
	return nil
}

// showRoute puts the host table over the transcript: every host, the pick
// first, marked when it clears the floors, with context, in, cache, out,
// blended, tok/s and latency. The fetch runs on its own goroutine, so a slow
// endpoint list never freezes the frame; the answer opens the panel, and a
// failure opens the same panel with its one notice line instead of an empty
// table.
func (m *model) showRoute() []tui.Cmd {
	if m.agent == nil {
		m.notice, m.noticeErr = "no session open", true
		return nil
	}
	if why, custom := customCommandRefusal(m.agent, "/route"); custom {
		m.notice, m.noticeErr = why, true
		return nil
	}
	r, ok := m.agent.(router)
	if !ok {
		m.notice, m.noticeErr = "this session has no router: it runs without a key", true
		return nil
	}
	m.notice, m.noticeErr = "route: reading the host list", false
	return []tui.Cmd{{Read: func() any {
		return routeTable{model: m.modelID, table: r.Route(context.Background())}
	}}}
}

// applyRoute opens the panel the fetch answered with. A failure is one notice
// line inside the header, so the panel still opens and the operator reads what
// went wrong rather than an empty table.
func (m *model) applyRoute(t routeTable) {
	var b strings.Builder
	t.table.Render(&b)
	lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	header := "route  pgup/pgdown scroll  any key closes"
	if t.table.Err != nil {
		header = "route  a failed lookup  any key closes"
	}
	m.openPanel(append([]string{header}, lines...))
	m.notice, m.noticeErr = "", false
}

// showReroute reads the host list past the router's cache and pins the pick it
// ranks now. A host can change its price, its limits or its uptime under a
// running session, and the cache would keep the old reading for a quarter of an
// hour; this is the operator's door to ask the API again on the spot, which is
// what saves a session that is dying on a host's changed limits.
//
// The read runs on its own goroutine for the same reason showRoute's does, and
// the notice says what it is doing, because a fetch the operator cannot see is a
// key that looks ignored.
func (m *model) showReroute() []tui.Cmd {
	if m.agent == nil {
		m.notice, m.noticeErr = "no session open", true
		return nil
	}
	if why, custom := customCommandRefusal(m.agent, "/reroute"); custom {
		m.notice, m.noticeErr = why, true
		return nil
	}
	r, ok := m.agent.(router)
	if !ok {
		m.notice, m.noticeErr = "this session has no router: it runs without a key", true
		return nil
	}
	m.notice, m.noticeErr = "reroute: reading the host list again", false
	return []tui.Cmd{{Read: func() any {
		return routeTable{model: m.modelID, table: r.Reroute(context.Background()), rerouted: true}
	}}}
}

// applyReroute opens the panel a reroute answered with and says what the pick
// became. The panel is the same table /route shows, under its own header, so the
// operator compares the new pick against the numbers rather than taking one line
// on trust. A failed read records nothing and says so in the notice line: the
// session keeps the pin it had.
func (m *model) applyReroute(t routeTable) {
	var b strings.Builder
	t.table.Render(&b)
	lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	header := "reroute  pinned  any key closes"
	switch {
	case t.table.Err != nil:
		header = "reroute  a failed lookup  any key closes"
		m.notice, m.noticeErr = "reroute: "+t.table.Err.Error(), true
	default:
		m.notice, m.noticeErr = rerouteNotice(t.table), false
	}
	m.openPanel(append([]string{header}, lines...))
}

// rerouteNotice is one line about what the reroute decided: the new pick and
// its blended cost, or that nothing cleared the floors and the request goes out
// unpinned. It is the sentence the operator reads without opening the panel.
func rerouteNotice(t sin.RouteTable) string {
	if !t.Pinned() {
		return "reroute: no host clears the floors, so the request goes unpinned"
	}
	pick := t.Rows[0]
	return "reroute: pinned to " + pick.Name + ", " + sin.PricePerMillion(pick.Blended) + "/M blended"
}

// setRouteFloor moves the session's floor and drops the ranking cache, so the
// next call ranks against the new floor. A bad value is refused in the notice
// line with the accepted spellings, the same grammar the config file parses.
func (m *model) setRouteFloor(arg string) {
	if m.agent == nil {
		m.notice, m.noticeErr = "no session open", true
		return
	}
	if why, custom := customCommandRefusal(m.agent, "/route-floor"); custom {
		m.notice, m.noticeErr = why, true
		return
	}
	r, ok := m.agent.(router)
	if !ok {
		m.notice, m.noticeErr = "this session has no router: it runs without a key", true
		return
	}
	floor, ok := sin.ParseRouteFloor(arg)
	if !ok {
		m.notice, m.noticeErr = "route floor wants 500k, 1m, 250000 or off, got "+strconv.Quote(arg), true
		return
	}
	if err := r.SetRouteFloor(floor); err != nil {
		m.notice, m.noticeErr = "route floor: "+err.Error(), true
		return
	}
	m.notice, m.noticeErr = "route floor "+sin.RouteFloorLabel(floor)+", cache cleared", false
}

// timeboxNotice is the one line /timebox answers with, for both the report and
// a set: the value in force, or "timebox off" when there is none. The label is
// sin.TimeboxLabel, the spelling the harness line uses, so the notice and the
// line the model reads cannot name the same box two ways.
func timeboxNotice(d time.Duration) string {
	if d <= 0 {
		return "timebox off"
	}
	return "timebox " + sin.TimeboxLabel(d)
}

// timeboxWants is the one refusal /timebox gives for a value it cannot arm:
// the accepted spellings, then what the operator typed.
func timeboxWants(arg string) string {
	return "timebox wants 20m, 1h30m, 1s or off, got " + strconv.Quote(arg)
}

// setTimebox reports or moves the session's timebox. With no argument it
// reports the value in force; "off" clears it; anything else is parsed as a Go
// duration and set. Zero is a second way to say off, so "/timebox 0" clears the
// box and says so rather than reporting a value nobody typed. A bad value is
// refused in the notice line with the accepted spellings, the same grammar
// /route-floor uses. The timebox is a report and not a gate: nothing is
// interrupted when it passes.
func (m *model) setTimebox(arg string) {
	if m.agent == nil {
		m.notice, m.noticeErr = "no session open", true
		return
	}
	tb, ok := m.agent.(timeboxer)
	if !ok {
		m.notice, m.noticeErr = "this session cannot set a timebox", true
		return
	}
	if arg == "" {
		m.notice, m.noticeErr = timeboxNotice(tb.Timebox()), false
		return
	}
	if arg == "off" {
		if err := tb.SetTimebox(0); err != nil {
			m.notice, m.noticeErr = "timebox: "+err.Error(), true
			return
		}
		m.notice, m.noticeErr = "timebox off", false
		return
	}
	d, err := time.ParseDuration(arg)
	if err != nil {
		m.notice, m.noticeErr = timeboxWants(arg), true
		return
	}
	if err := sin.CheckTimebox(d); err != nil {
		// A negative box and a box under a second are refused by the same rule
		// the setter applies, and said in the same refusal the other bad values
		// get, so the operator sees the spellings they meant to pick from.
		m.notice, m.noticeErr = timeboxWants(arg), true
		return
	}
	if err := tb.SetTimebox(d); err != nil {
		m.notice, m.noticeErr = "timebox: "+err.Error(), true
		return
	}
	m.notice, m.noticeErr = timeboxNotice(d), false
}

// routeTable is what the fetch hands back to the loop: the model it was read
// for, the table itself, and which command asked. A reroute reads past the cache
// and records its pick, so it opens its own panel and says what it pinned; a
// plain /route only shows what the cache holds.
type routeTable struct {
	model    string
	table    sin.RouteTable
	rerouted bool
}

// fold rewrites the conversation into a summary at the operator's word. It is
// the only fold sin has: the harness never folds on its own, so a header that
// turns amber is a request for this, not a promise that it happens anyway.
func (m *model) fold() []tui.Cmd {
	if m.agent == nil {
		m.notice, m.noticeErr = "no session open", true
		return nil
	}
	loop, ok := m.agent.(folder)
	if !ok {
		m.notice, m.noticeErr = "this session cannot fold", true
		return nil
	}
	m.busy = true
	m.label = "folding"
	m.notice, m.noticeErr = "", false
	ctx, cancel := context.WithCancelCause(context.Background())
	m.cancel = cancel
	m.turns.Add(1)
	return []tui.Cmd{{Read: func() any {
		defer m.turns.Done()
		defer cancel(nil)
		return turnDone{err: loop.Fold(ctx)}
	}}}
}

// pickerOpen says the picker exists. It is derived, never a flag: the line is
// non-empty, starts with the slash and holds no whitespace, because whitespace
// starts the argument and the line is not a command name any more. A newline
// counts, so a command line that breaks a row is an argument line.
//
// The annotate mode's comment line is the operator's own text, so a slash in it
// is a character: no picker opens behind the mode.
func (m *model) pickerOpen() bool {
	if m.annotate {
		return false
	}
	line := m.paintedText()
	return len(line) > 0 && strings.HasPrefix(line, "/") && !strings.ContainsFunc(line, unicode.IsSpace)
}

// commandPickerOpen says the command picker owns the frame: the line is a
// command being typed, and no other list stands behind it. A list's filter may
// itself start with a slash, so the line alone is not enough, and that is why
// the two flag lists are named here.
//
// The file list needs no name: open on the line requires a mention token, whose
// first rune is "@", and open on the slash requires the line to begin with "/"
// and hold no space. Both cannot be true of one line, so naming the file list
// here would be a condition that never decides anything.
//
// The key router reads this to decide who owns the keys, and the painter reads
// it to decide whether the slash wears the picker's accent, so the two cannot
// drift.
func (m *model) commandPickerOpen() bool {
	return !m.resumeOpen && !m.modelOpen && !m.keyOpen && m.pickerOpen()
}

// blockOpen reports whether something other than the conversation owns the
// body: a panel, a session picker, the model list, the file list, or the command
// picker. The transcript's window is held only while none of them is open,
// because each measures its own scroll against the block it paints.
func (m *model) blockOpen() bool {
	return m.panel != nil || m.resumeOpen || m.modelOpen || m.keyOpen || m.mentionOpen() || m.pickerOpen()
}

// pickerQuery is the line after the slash, which is what the filter ranks.
func (m *model) pickerQuery() string {
	return strings.TrimPrefix(m.paintedText(), "/")
}

// pickerMatches is the table filtered against the query: indexes into
// commandTable, best match first and the table order for an empty query.
func (m *model) pickerMatches() []int {
	return palette.Filter(pickerOptions(), m.pickerQuery())
}

// settlePick records the selection for the query the line holds now, so a
// changed query starts again on the best match and a shorter list keeps the
// cursor inside it. The rows come back for the caller to use.
func (m *model) settlePick() []int {
	rows := m.pickerMatches()
	q := m.pickerQuery()
	if q != m.pickQuery {
		m.pick, m.pickQuery = 0, q
	}
	if len(rows) == 0 {
		m.pick = 0
	} else {
		m.pick = min(max(m.pick, 0), len(rows)-1)
	}
	return rows
}

// runPick puts the highlighted command on the line, so enter takes the same
// path a typed command takes: one dispatch, one history entry, one notice.
func (m *model) runPick(entry commandEntry) {
	m.setInput(entry.Name, len([]rune(entry.Name)))
}

// completePick fills the line with the highlighted command and puts the caret
// at its end. A command that takes an argument gets one trailing space, so the
// line becomes an argument line and the picker closes by its own open rule; a
// command with no argument leaves the list open on the one match it names.
func (m *model) completePick(entry commandEntry) {
	line := entry.Name
	if entry.Arg {
		line += " "
	}
	m.setInput(line, len([]rune(line)))
}

// openPanel puts a view over the transcript at its top. A panel longer than the
// body scrolls from where its title is, so opening one shows its first line.
func (m *model) openPanel(lines []string) {
	m.panel, m.panelTimeline = lines, false
	m.panelScroll = m.panelBeyond(m.layoutOf())
}

// openTimelinePanel opens the timetable. It is the one panel with a key of its
// own, so it says so here rather than making every other panel carry a flag.
func (m *model) openTimelinePanel(lines []string) {
	m.openPanel(lines)
	m.panelTimeline = true
}

// showSystemPrompt puts the message every call sends over the transcript. It is
// the same report `dm sin --prompt` prints, so the command and the flag cannot
// disagree about what the model reads.
func (m *model) showSystemPrompt() {
	if m.agent == nil {
		m.notice, m.noticeErr = "no session open", true
		return
	}
	p, ok := m.agent.(promptter)
	if !ok {
		m.notice, m.noticeErr = "this session cannot show its prompt", true
		return
	}
	prompts := p.Prompts()
	var b strings.Builder
	sin.ReportPrompt(&b, prompts)
	header := fmt.Sprintf("system prompt  %d chars  pgup/pgdown scroll  any other key closes", len(prompts.System))
	m.openPanel(append([]string{header}, strings.Split(strings.TrimRight(b.String(), "\n"), "\n")...))
}

// reloadSkills walks the skill directories again mid session, so a skill
// installed while the frame was open is advertised on the next call. It also
// drops the catalog rows and cache, so the next /model reads the provider again.
// A catalog read still out keeps both: its old answer must not undo the clear.
//
// A custom provider refetches its local catalog on the spot: the cleared file
// and rows are read again off the key path, so one /reload leaves the custom
// catalog current without a second /model. OpenRouter keeps the clear-only
// contract, because its catalog is a weekly fetch and not a local server.
func (m *model) reloadSkills() []tui.Cmd {
	if m.agent == nil {
		m.notice, m.noticeErr = "no session open", true
		return nil
	}
	loop, ok := m.agent.(skillReloader)
	if !ok {
		m.notice, m.noticeErr = "this session cannot reload skills", true
		return nil
	}
	changed := loop.ReloadSkills()
	msg := fmt.Sprintf("skills %d", changed.Total)
	if len(changed.Added) > 0 {
		msg += "  added " + strings.Join(changed.Added, " ")
	}
	if len(changed.Removed) > 0 {
		msg += "  removed " + strings.Join(changed.Removed, " ")
	}
	if len(changed.Added) == 0 && len(changed.Removed) == 0 {
		msg += "  unchanged"
	}
	if m.customProvider() {
		catalogMsg, catalogErr := m.clearCatalog()
		if catalogErr {
			m.notice, m.noticeErr = msg+"; "+catalogMsg, true
			return nil
		}
		fetch, path := m.catalogFetch(), m.catalogPath
		if fetch == nil {
			m.notice, m.noticeErr = msg+"; "+catalogMsg, false
			return nil
		}
		m.catalogReads++
		m.notice, m.noticeErr = msg+", reading the catalog", false
		return []tui.Cmd{{Read: func() any {
			models, err := sin.LoadModels(context.Background(), path, time.Now(), fetch)
			return modelCatalog{models: models, err: err, quiet: true, prefix: msg}
		}}}
	}
	catalogMsg, catalogErr := m.clearCatalog()
	m.notice, m.noticeErr = msg+"; "+catalogMsg, catalogErr
	return nil
}

// keyEntry is one key the frame answers and what it does, as the panel prints
// it. The panel is the one place the keys are listed, so a binding and its
// sentence cannot drift apart.
type keyEntry struct {
	keys  string
	label string
}

// keySections groups the bindings by where they are live: the frame itself, the
// command picker the line opens, and the session picker. The frame's footer
// carries none of them: /keybindings is how the operator reads them.
var keySections = []struct {
	title string
	keys  []keyEntry
}{
	{"the frame", []keyEntry{
		{"enter", "send the line, or run the command it names"},
		{"!", "the shell runs the rest of the line; the model reads it and its output, and it costs no turn"},
		{"esc", "cancel: drop the line, or abort the turn in flight"},
		{"ctrl+c", "quit, or abort the turn in flight"},
		{"shift+enter", "break the line"},
		{"up / down", "recall a sent line, newest first"},
		{"left / right", "move the caret"},
		{"ctrl+a / ctrl+e", "caret to the start / end of the line"},
		{"ctrl+w", "delete the word before the caret"},
		{"ctrl+u", "clear the line"},
		{"pgup / pgdown", "scroll the conversation half a screen"},
		{"home / end", "jump to the top / tail"},
		{"ctrl+end", "jump to the tail without losing your place first"},
		{"ctrl+g", "edit the line in $EDITOR"},
		{"alt+n", "open or close the notes column"},
		{"ctrl+v", "attach a clipboard image"},
		{"ctrl+x", "drop the attachments"},
		{"ctrl+t", "show or hide thinking"},
		{"ctrl+o", "expand or collapse tool output"},
		{"b", "in the timetable panel: open its browser page, or turn following on and off"},
		{"s", "in the timetable panel: stop the page"},
		{"/", "list the commands"},
		{"@", "list the workspace's files"},
	}},
	{"the commands, while the line starts with /", []keyEntry{
		{"up / down", "move the selection"},
		{"tab", "complete the highlighted command"},
		{"enter", "run the highlighted command"},
	}},
	{"the files, while the caret is in an @word", []keyEntry{
		{"up / down", "move the selection"},
		{"tab", "complete the highlighted path"},
		{"enter", "complete the highlighted path, then a space"},
		{"esc", "close the list and leave the line as it is"},
	}},
	{"the session picker, at /session or -r", []keyEntry{
		{"enter", "open the session"},
		{"ctrl+d", "delete its log"},
		{"esc", "close the list, or quit the start-up picker"},
	}},
	{"the notes column, at alt+n or /notes", []keyEntry{
		{"up / down", "move the selection"},
		{"enter", "insert the selected note into the line"},
		{"ctrl+n", "open a fresh note in $EDITOR"},
		{"ctrl+d", "delete the selected note's file"},
		{"ctrl+e", "open the selected note in $EDITOR"},
		{"esc", "close the column and restore the line"},
	}},
	{"the annotate mode, at /annotate", []keyEntry{
		{"w / b", "next word, or the whole selection to the previous word"},
		{"h / l", "one rune left or right, moving the selection's far edge"},
		{"e", "to the end of the word the selection ends in"},
		{"enter", "comment the selection, or keep the comment"},
		{"ctrl+d", "drop the comment over the selection, or the last one"},
		{"ctrl+s", "send the comments and leave the mode"},
		{"esc", "drop a half-written comment, or leave the mode"},
	}},
}

// showKeybindings puts the keys over the transcript until the next key. The
// panel is reached by typing the command, so the frame teaches no key it does
// not have to and the list can grow without spending a row of every frame.
func (m *model) showKeybindings() {
	col := 0
	for _, s := range keySections {
		for _, k := range s.keys {
			col = max(col, cells.Cells(k.keys))
		}
	}
	lines := []string{"keybindings  pgup/pgdown scroll  any other key closes"}
	for _, s := range keySections {
		lines = append(lines, "", "  "+s.title)
		for _, k := range s.keys {
			lines = append(lines, "  "+padTo(k.keys, col)+"   "+k.label)
		}
	}
	m.openPanel(lines)
}

// showTimeline puts the timetable over the transcript until the next key.
//
// The header carries one hint beyond the keys: a run with no collector cannot
// produce the trace ids a row pastes into a backend, so it names the one
// variable that turns them on. A run that already traces says nothing.
func (m *model) showTimeline() {
	if m.log == nil {
		m.notice, m.noticeErr = "no session open", true
		return
	}
	var b strings.Builder
	sin.BuildStats(m.log.Transcript()).Render(&b, m.session)
	lines := []string{m.timelineHeader()}
	lines = append(lines, traceHint(m.traced)...)
	lines = append(lines, strings.Split(strings.TrimRight(b.String(), "\n"), "\n")...)
	m.openTimelinePanel(lines)
}

// timelineHeader is the panel's first row. It teaches the keys this panel answers
// beyond the scroll keys, and says what each would do next. The page has three
// states and two keys: b arms it, pauses it, or resumes it, and s stops it from
// either live state.
func (m *model) timelineHeader() string {
	switch {
	case m.pageFollowing():
		return "timetable  pgup/pgdown scroll  b hold the page  s stop it  any key closes"
	case m.pageArmed():
		return "timetable  pgup/pgdown scroll  b follow the turn  s stop it  any key closes"
	}
	return "timetable  pgup/pgdown scroll  b open the page  any key closes"
}

// traceHint is what the timeline header adds when this run has no endpoint, and
// nothing at all when it has one.
func traceHint(traced bool) []string {
	if traced {
		return nil
	}
	return []string{"no trace endpoint: set SIN_OTEL_ENDPOINT to a collector to record spans"}
}

// newSession opens a fresh log under a new id, or the named one if the operator
// typed it. The default comes from the package that owns log naming, so /new
// and a bare `dm sin` mint the same shape of id.
func (m *model) newSession(name string) {
	if name == "" {
		name = sin.FreshSessionID(m.state)
	}
	m.switchSession(name)
}

// switchSession moves the loop, the runner and the screen to another log. The
// next session opens before the old one closes, so a log that will not open
// leaves the operator where they were.
func (m *model) switchSession(id string) {
	if m.busy {
		m.notice, m.noticeErr = "busy: finish or esc first", true
		return
	}
	if !validSessionID(id) {
		m.notice, m.noticeErr = "bad session name", true
		return
	}
	if m.open == nil {
		m.notice, m.noticeErr = "no session opener", true
		return
	}
	if id == m.session && m.log != nil {
		m.notice, m.noticeErr = "session "+id, false
		return
	}
	next, err := m.open(id)
	if err != nil {
		m.notice, m.noticeErr = "session: "+err.Error(), true
		return
	}
	// The close hooks, the release and the loop all run here, so a switch
	// leaves nothing of the session it left behind.
	m.sessionClosed()
	m.sessionOpened(next)
	m.session = id
	m.histIdx, m.recalling, m.draft, m.draftPos = 0, false, "", 0
	// A held window belongs to the log it was read from, so a switch lets it go,
	// and the new log's rows are all unseen until the operator scrolls.
	m.offset, m.held, m.anchor, m.seen = 0, false, 0, 0
	m.live, m.think = "", ""
	m.panel, m.panelTimeline = nil, false
	// The page belongs to the log it was made from, so a switch stops it. The
	// file stays on disk: it is that session's record.
	m.stopPage()
	m.prompt, m.caret = nil, 0
	m.images = nil
	// The annotate mode names one record's answer, and that record belongs to
	// the log being left, so the mode goes with it.
	m.closeAnnotate()
	// A new loop holds a new queue, and the old one's lines belong to the old
	// log's turn.
	m.queued = nil
	m.cache, m.cacheOrigins, m.cacheKey = nil, nil, rowsKey{}
	m.bill, m.used, m.known = "", 0, false
	if m.stream != nil {
		m.stream.settle()
	}
	m.notice, m.noticeErr = "session "+id, false
}

// validSessionID keeps a session a file name under the state directory.
func validSessionID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, "/\\")
}

// remember appends a sent line, newest last, and puts the field back in draft
// mode.
func (m *model) remember(text string) {
	m.hist = append(m.hist, text)
	m.recalling = false
	m.histIdx = 0
	m.draft = ""
}

// recallUp walks back through sent lines, newest first. The first press saves
// the field as the draft; the oldest line is the end of the walk.
func (m *model) recallUp() {
	if len(m.hist) == 0 {
		return
	}
	if !m.recalling {
		// The draft is saved as real text: a raw placeholder rune saved here
		// would come back naming a store entry that a ctrl+u has already
		// dropped, so the recalled draft would hold a dead rune.
		// Untrimmed, so draftPos still indexes the same line it was taken from.
		m.draft = expandRunes(m.pastes, m.prompt)
		m.draftPos = m.caret
		m.recalling = true
		m.histIdx = 0
	} else if m.histIdx < len(m.hist)-1 {
		m.histIdx++
	}
	m.setInput(m.hist[len(m.hist)-1-m.histIdx], len([]rune(m.hist[len(m.hist)-1-m.histIdx])))
}

// recallDown walks forward. Past the newest line it puts the draft back exactly
// as it was, caret included; a further press puts the caret at the end.
func (m *model) recallDown() {
	if !m.recalling {
		m.caret = len(m.prompt)
		return
	}
	if m.histIdx > 0 {
		m.histIdx--
		line := m.hist[len(m.hist)-1-m.histIdx]
		m.setInput(line, len([]rune(line)))
		return
	}
	m.recalling = false
	m.setInput(m.draft, m.draftPos)
	m.draft = ""
}

// deleteWord drops the word before the caret: the run of space, then the run of
// non-space before that, which is the rule every other prompt in the stack
// keeps. At the head of the line there is nothing to drop. The caret stops where
// the deleted text began, so it never moves past a rune the delete kept.
func (m *model) deleteWord() {
	at := min(max(m.caret, 0), len(m.prompt))
	start := at
	for start > 0 && unicode.IsSpace(m.prompt[start-1]) {
		start--
	}
	for start > 0 && !unicode.IsSpace(m.prompt[start-1]) {
		start--
		// A placeholder is one word of its own: the run stops after it, so
		// ctrl+w removes the block without taking the text beside it.
		if _, ok := placeholderBlock(m.pastes, m.prompt[start]); ok {
			break
		}
	}
	if start == at {
		return
	}
	m.prompt = append(m.prompt[:start], m.prompt[at:]...)
	m.caret = start
	m.compactPastes()
}

// setInput replaces the line and puts the caret where the caller says. A
// placeholder rune the text already holds still names its store entry, so it
// survives; an entry the new line does not name is freed here, because a block
// nothing points at must not stay reachable.
func (m *model) setInput(text string, caret int) {
	m.prompt = []rune(text)
	m.caret = min(max(caret, 0), len(m.prompt))
	m.compactPastes()
}
