package client

import (
	"io"
	"sync"
	"time"

	"dm/internal/box"
	"dm/internal/boxview"
	"dm/internal/keymap"
	"dm/internal/keymapview"
	"dm/internal/layout"
	"dm/internal/panel"
	"dm/internal/switcher"
	"dm/internal/theme"
	"dm/internal/transport"
	"dm/internal/ui"
	"dm/internal/vt"
	"dm/internal/wire"
)

const (
	// escTimeout bounds how long a lone escape or a partial escape sequence
	// waits for the rest of its bytes.
	escTimeout = 40 * time.Millisecond

	// pasteTimeout bounds how long a paste start marker that is already more
	// than its escape byte waits for the rest. A paste is written by a program,
	// not typed, and it can arrive in pieces with a long gap on a slow link, so
	// the window is the escape-time a conventional multiplexer allows. A lone
	// escape keeps escTimeout, because that is the dismiss key.
	pasteTimeout = 500 * time.Millisecond

	// termGrace is how long the client waits for the second colour reply
	// before sending the one it has, so the two coalesce into one request.
	termGrace = 300 * time.Millisecond

	// toastMax is how many toasts the stack holds, toastLifetime how long each
	// one lives, toastDedupe how close a repeat must be to join the last toast
	// instead of raising a new one, and toastDrip how long each cell of the
	// drain band stands still.
	toastMax      = 3
	toastLifetime = 3 * time.Second
	toastDedupe   = time.Second
	toastDrip     = 50 * time.Millisecond

	// idleFlush is how long a pane's output must be quiet before its pending
	// grapheme cluster is placed. The parser holds a cluster until the next
	// rune proves it complete, so a program that writes once and waits would
	// otherwise show one character short until it writes again.
	idleFlush = 16 * time.Millisecond
)

type tui struct {
	session string
	conn    *transport.Conn
	// keymap is the loaded keybindings. A nil keymap means the built-in
	// defaults, so a test TUI runs without a config file.
	keymap *keymap.Config
	// keymapSeam is true when the harness supplied the keymap, so a reload has
	// no file to re-read and keeps what the harness gave.
	keymapSeam bool
	// th is the loaded theme. A nil theme means the built-in theme, so a test
	// TUI runs without a config file.
	th   *theme.Theme
	cols int
	rows int
	snap *wire.Snapshot
	vts  map[string]*vt.Term
	// sizing and sizerKnown are the server's verdict on this client. The
	// sizing client fits each pane's terminal to the layout rect; every other
	// client keeps the pane's own grid and draws it in a larger rect, which
	// the painter blanks around. A client that never receives a sizer frame
	// keeps fitting to the rect: that is what every plain TUI and the goldens
	// have always done.
	sizing     bool
	sizerKnown bool
	armed      bool
	toasts     []toast // oldest first, newest last
	// lastByte is when each pane last received output, so a quiet pane's
	// pending cluster can be placed without waiting for the next chunk.
	lastByte map[string]time.Time
	// glyphs is the resolved glyph set. The zero value is auto, so a test TUI
	// resolves it on first use.
	glyphs theme.GlyphSet
	// floats are arbitrary floating panes rendered over the main layout.
	floats []*panel.FloatingPane
	// hover is the URL under the pointer while ctrl is held, so the frame can
	// underline it. It is nil when no link is hovered.
	hover *linkHover
	// box is the message-box float, nil when closed.
	box *boxview.BoxView
	// keys is the keymap view float, nil when closed.
	keys *keymapview.KeymapView
	// shelf is the shelf float, nil when closed. It owns mode "shelf": the
	// strip row of shelved pane chips over the active member's screen.
	shelf *shelfView
	// lsw is the open layout palette, nil when closed. It lives in mode
	// "layout" and owns the keyboard while it is up.
	lsw *layoutSwitcher
	// git is the git facts float, nil when closed. It carries no mode: it
	// takes no keys but esc, so the desk keeps typing under it. It follows the
	// rail's git mark and closes when that mark leaves the rail.
	git *gitFloat
	// web is the web URL float, nil when closed. It carries no mode: it takes
	// esc, q and its own action key, and the desk keeps typing under it.
	// webID numbers the web-info request whose reply the box reads.
	web   *webFloat
	webID int
	// ask is the ask float, nil when closed. It owns mode "ask": the focused
	// pane's open question, one question at a time. askDeferred holds an ask
	// that arrived while another overlay had the keyboard, and askAnswerID
	// numbers the answer request whose reply the float reads.
	ask         *askView
	askDeferred bool
	askAnswerID int
	// askClosed is the id of an ask this client put away itself. An answered
	// ask stays listed until its owner closes it, and a float that could only
	// leave on a snapshot would trap the desk when the owner is gone.
	askClosed string
	// askHidden is the id of an ask the reader put out of the way with the
	// toggle key. The float is off the desk and its picks are kept, so the
	// reader can scroll or reread the pane before answering, and the same key
	// brings the form back.
	askHidden string
	// form is the form float, nil when closed. It owns mode "form": the focused
	// pane's open form, drawn as one stacked screen. formDeferred holds a form
	// that arrived while another overlay had the keyboard, formAnswerID numbers
	// the answer request whose reply the float reads and formClosed is the id of
	// a form this client is finished with, so an answered form that stays listed
	// cannot reopen the float.
	form         *formView
	formDeferred bool
	formAnswerID int
	formClosed   string
	// readOnly marks a client that may read the session and not answer the
	// questions in it: the ask float offers no send and no decline.
	readOnly bool
	// prefs is what the operator chose last run and wants back on the next
	// one, and prefsPath is the file it came from. An empty path means there
	// is no filesystem to read or write: a browser page supplies its own
	// keymap, so nothing is loaded and nothing is saved.
	prefs     prefs
	prefsPath string
	dirty     bool

	// out is the frame sink: a counting wrapper over os.Stdout in a session,
	// a buffer in a test.
	out io.Writer

	// onEvent reports what the operator did to a harness, nil in a session.
	onEvent   func(Event)
	lastState stateSummary
	// clipboard is the harness's clipboard, nil when the terminal owns it and
	// a copy rides OSC 52 or an external tool.
	clipboard func(string) bool
	// openLink opens a URL in the operator's browser, nil when the system
	// opener does. A harness that owns the browser supplies its own.
	openLink func(string) error

	mode     string // "" or "sessions" or "scroll" or "menu" or "rename" or "box" or "help" or "ask" or "form"
	sessions []transport.SessionInfo
	sel      int
	menu     *menu
	// menuPress is set when a right press opens a menu. The release of that
	// press belongs to nobody, so the menu swallows it instead of picking the
	// row under the pointer.
	menuPress bool
	// renameDraft is the text the rename prompt holds while mode is "rename".
	renameDraft ui.Input
	// renameID is the id of the workspace, window or pane the prompt renames.
	// The server looks the target up by id, so the request carries this, not
	// the draft.
	renameID string
	// renameKind is "workspace", "window" or "pane" while the prompt is open.
	// It picks the action the prompt sends and the float title it paints.
	renameKind string

	// histRows is the scrollback window in lines: the config's history-lines.
	// It sizes the tall terminal and the replay the client asks for. Zero means
	// the config default, which is what a bare tui in a test carries.
	histRows int
	// hist is each pane's replay ring. It is not filled as output arrives:
	// the first scrollback entry asks the server for one replay and caches it
	// here. histMeta records the rect a ring was asked for and whether it has
	// landed, so a second entry asks for nothing and a ring wrapped for an old
	// layout is never shown.
	hist     map[string][]byte
	histMeta map[string]histCache
	scroll   string // pane id shown from scrollback
	// search is the scrollback search: the query row's draft and the accepted
	// query. It is nil when no query is open and none is accepted, and leaving
	// scrollback drops it.
	search   *scrollSearch
	offset   int
	maxOff   int
	scrollVT *vt.Term
	// scrollAt is the rect the tall terminal was built for. The rows were
	// wrapped for its width and the band is its height, so a snapshot that
	// keeps the pane's size keeps the frozen view and one that changes it ends
	// the view. The grid size is not the test: the tall terminal is only
	// histWindow plus the pane's height once the ring has that many rows.
	scrollAt layout.Rect

	quit bool
	// restart is set when the server left on purpose and asked the client to
	// come back. It is not a detach: the client reconnects to the server that
	// follows, or hands the process over to the binary on disk first when it
	// has one.
	restart  bool
	switchTo string

	escAt   time.Time
	inbuf   []byte
	pending bool

	pasteDeadline time.Time // set while a paste start marker is still arriving
	pasteHeld     int       // buffer length when pasteDeadline was last extended
	pasteOff      bool      // one pass with paste detection off

	// kittyDeadline bounds a kitty keyboard sequence whose head is already
	// more than its escape byte, and kittyHeld is the buffer length when it
	// was last extended. kittyOff is one pass with the translation off, so a
	// sequence that stalled reaches the routes as the plain bytes it always
	// was.
	kittyDeadline time.Time
	kittyHeld     int
	kittyOff      bool

	// termFG and termBG are the colours the outer terminal answered OSC 10
	// and OSC 11 with. termDeadline bounds a partial reply, termGrace the
	// wait for the second reply, and termSent* what the server already has.
	termFG, termBG string
	termDeadline   time.Time
	termGrace      time.Time
	termSentFG     string
	termSentBG     string
	termOff        bool // one pass with colour-reply detection off

	selText        *selection // text selected with the mouse, nil when none
	press          *heldPress // left press waiting for a drag or a click
	swallowRelease bool       // the menu took a click; its release belongs to nobody

	dragging   bool
	dragFirst  string
	dragSecond string
	dragAxis   string
	dragStart  int
	dragSpace  int
	dragAt     time.Time

	// railHover remembers the rail row the pointer last lit, so a motion
	// that moves it marks the frame dirty. The paint derives the row from
	// mouseX/mouseY, so this is a cache, never the source.
	// railOff is the first rail item row painted, the rail's own scroll: a
	// list taller than the sidebar would otherwise clip its tail with no way
	// to reach it. Every read clamps it, so a fold that shortens the list
	// cannot leave a blank rail.
	railOff   int
	railHover int
	// mouseSeen turns false until the first pointer event. A tui that never
	// saw the pointer lights no hover: the zero cell is a rail row, and a
	// highlight before the pointer moved would point at nothing.
	mouseSeen bool

	// padZone is the divider under the pointer and padAxis its orientation.
	// A zero zone draws no hover affordance. mouseX/mouseY remember the last
	// pointer cell, so a snapshot can re-resolve the hover.
	padZone layout.Rect
	padAxis string
	mouseX  int
	mouseY  int

	// railWant is the last non-zero rail width seen, so the toggle can restore
	// it. railPress marks a press that began in the rail, whose events belong
	// to no pane. railDragging marks a drag of the rail grip, with its own
	// clock and its own last width, so the rail never borrows the split drag's
	// state.
	railWant     int
	railPress    bool
	railDragging bool
	railDragAt   time.Time
	railWidth    int
	// railPressAt and railPressRow remember the last left press on a rail row,
	// so a second press on the same row within railDoubleClick opens the pane's
	// rename prompt instead of focusing again.
	railPressAt  time.Time
	railPressRow int

	// winDrag tracks a drag of a window row in the rail: the window under the
	// press, its workspace, the row the press landed on, and where the drop
	// boundary now rests. nil when no drag is in flight; armed turns true at
	// the first row change, and the release sends the move.
	winDrag *winDragState
	// wsDrag tracks a drag of a workspace row, with the same shape and rules
	// as winDrag: the marker snaps to the project run's own boundaries.
	wsDrag *wsDragState

	// lastTabClick and lastTabClickPos track the last left press on a tab bar
	// tab, so a second press in the same cell within the double-click window
	// opens the window rename prompt instead of selecting the window.
	lastTabClick    time.Time
	lastTabClickPos struct{ X, Y int }

	// lastChipClick and lastChipID track the last left press on a shelf strip
	// chip, so a second press on the same chip within the double-click window
	// opens that pane's rename prompt instead of focusing it again.
	lastChipClick time.Time
	lastChipID    string

	// cp is the open command palette, nil when closed. cpX and cpY are the
	// query cursor cell its last paint asked for.
	cp  *commandPalette
	cpX int
	cpY int
	// pet is the open pet screen, nil when closed. It lives in mode "pet" and
	// owns the keyboard while it is up.
	pet *petScreen
	// sw is the floating native switcher, nil when closed. swX and swY are
	// the query cursor cell its last paint asked for, and swAt and swPane are
	// the last preview request.
	sw     *switcher.Switcher
	swX    int
	swY    int
	swAt   time.Time
	swPane string
	// readID numbers every read request the client sends, the dashboard's
	// preview and the pet screen's bubble alike. A read reply carries the id
	// and no pane, so one id space keeps a reply from landing in another
	// consumer's handler.
	readID int
	// float is the floating command, nil when closed. floatID numbers the
	// request, so a reply to an older one opens nothing. floatGone is the id
	// of the float last closed, so its late frames are the child's last words
	// and never pane news.
	float     *floatView
	floatID   int
	floatGone string

	// swVT holds the dashboard's own preview terminals, one per pane it has
	// asked the server about. A pane in the active window has a local terminal
	// in vts; every other pane has no bytes stream, so the dashboard keeps the
	// screen the server sent here. It is memory only and dies with the
	// dashboard. swScreen numbers those requests and swScreenAt is when the
	// last one went out, so the preview refreshes on a cadence.
	swVT       map[string]*vt.Term
	swScreen   int
	swScreenAt time.Time

	// yankID numbers the next copy-output request and yankPane is the pane it
	// names, so a reply writes the clipboard for the pane the operator asked
	// about even if focus moved before it landed.
	yankID   int
	yankPane string

	// toggleID numbers the next toggle-secrets request, so the reply toast
	// reports the pane and state this keypress produced and never one from
	// another window.
	toggleID int

	// reader is the open body reader overlay, nil when closed. The box view
	// owns its window and selection, so the client reads them off the view.
	reader *bodyReader

	// notifyRead is the seq below which every notify/ entry is read: the mark
	// the box view paints its rows from and the bar badge counts from, so the
	// two cannot disagree. notifyID numbers every id'd message request the
	// notify work sends, and notifyRoute remembers which read each outstanding
	// id belongs to, so a reply never lands in another handler.
	notifyRead  int
	notifyID    int
	notifyRoute map[int]string

	// notifyCursor is the highest notify/ seq the client has seen, and
	// notifySeen says it has caught up at least once since attach, so the
	// first catch-up toasts the newest notifyFetch entries instead of the
	// whole backlog. notifyPending says one is in flight, and notifyWant
	// holds a broadcast that landed while it was.
	notifyCursor  int
	notifySeen    bool
	notifyPending bool
	notifyWant    bool

	// notifyRecent is the newest notify/ entries the client knows, newest
	// first, capped at notifyRecentLimit. The catch-up reply feeds it and a
	// clear prunes it, so the bar badge counts the same rows the box view's
	// unread marks carry.
	notifyRecent []box.Entry

	// The camera over a scroll mode strip. pan is the drawn offset, panTo the
	// target resting: one unit eases pan toward panTo, and until then the two
	// are equal. strip holds the rects the server sent before translation, in
	// strip order in stripOrder, with the gap between columns and the whole
	// strip width. stripSnap is the snapshot those rects came from, so a
	// snapshot applied twice keeps its first raw rects instead of translating
	// over the translation. All of it is zero when the window is not in scroll
	// mode: the rects the server sends are the whole story then.
	pan     int
	panTo   int
	panFrom int
	panAt   time.Time
	// panWheelAt is when the last wheel gesture panned. The next notch inside
	// panWindow is dropped, so one gesture over the strip is one column however
	// many notches the terminal reports. Zero until the wheel first pans.
	panWheelAt time.Time
	// clock is the time source the pan ease reads. Nil is time.Now. A test
	// drives the ease with a synthetic clock, so the arithmetic is pinned
	// without a sleep.
	clock      func() time.Time
	strip      map[string]layout.Rect
	stripOrder []string
	stripTotal int
	stripGap   int
	stripSnap  *wire.Snapshot

	// rowsig holds one fingerprint per pane content row, so a steady frame
	// repaints only the rows that moved. laysig is the shape of the picture:
	// when it changes the next frame repaints whole. last is what the previous
	// frame painted, so each band is written only when its bytes change.
	rowsig map[string][]uint64
	laysig string
	last   lastFrame
}

// builtinKeymap parses the default keymap once. Every TUI without a loaded
// config shares it.
var (
	builtinOnce sync.Once
	builtinCfg  *keymap.Config
)

func builtinKeymap() *keymap.Config {
	builtinOnce.Do(func() { builtinCfg = keymap.LoadDefault() })
	return builtinCfg
}

// km returns the client's keymap, or the built-in defaults when it has none.
func (t *tui) km() *keymap.Config {
	if t.keymap != nil {
		return t.keymap
	}
	return builtinKeymap()
}

// histWindow is the scrollback window in lines. A tui that never loaded a
// config, like a test tui, reports the built-in default, so a zero field and a
// field set from a default config mean the same window.
func (t *tui) histWindow() int {
	if t.histRows > 0 {
		return t.histRows
	}
	return t.km().HistoryLines()
}

// theme is the client's theme. A client with no config file has none, and gets
// the built-in theme.
func (t *tui) theme() theme.Theme {
	if t == nil || t.th == nil {
		return theme.DefaultTheme().For(t.glyphSet())
	}
	return t.th.For(t.glyphSet())
}

// paint is the bytes one band of the screen painted last frame and, for an
// overlay, the screen rows those bytes cover.
type paint struct {
	buf  []byte
	rows []int
}

// lastFrame is what the previous frame painted. The bands are kept apart
// because each one changes on its own: a rail label must not cost a pane
// repaint.
type lastFrame struct {
	box    paint
	grip   paint
	div    paint
	rail   paint
	tabbar paint
	bar    paint
	toasts paint
	pal    paint
	help   paint
	sess   paint
	menu   paint
	rename paint
	prompt paint
	lsw    paint
	pet    paint

	// floats holds each float's last bytes, keyed by float ID. The widget
	// keeps no frame state of its own.
	floats map[string]*paint

	divRect layout.Rect // divider zone the last frame painted
	cur     string      // cursor block the last frame wrote
}

// floatPaint returns the last bytes of the float with this ID, creating the
// entry on first sight.
func (l *lastFrame) floatPaint(id string) *paint {
	if l.floats == nil {
		l.floats = make(map[string]*paint)
	}
	p := l.floats[id]
	if p == nil {
		p = &paint{}
		l.floats[id] = p
	}
	return p
}

// histCache is one pane's replay bookkeeping: the rect the ring was asked for
// and whether the reply has landed. The ring itself lives in tui.hist, which
// applyReplay owns.
type histCache struct {
	at  layout.Rect
	got bool
}

// linkHover is the URL under a ctrl-held pointer: the pane or float that owns
// it and its cell range in that pane's screen-local cells. w is the width the
// range was measured against, so a resized pane drops the range rather than
// underlining the wrong cells. A nil hover draws nothing.
type linkHover struct {
	pane   string
	w      int
	region selRange
}

// panePaint is one pane's content for one frame: the terminal to read, the
// first row to show from it, the selection to mark, the hover to underline and
// the search highlight over its rows.
type panePaint struct {
	id    string
	rect  layout.Rect
	vt    *vt.Term
	row0  int
	sel   *selRange
	hover *selRange
	mark  *searchMark
}

// band is the part of the paint that the pane renderer marks.
func (pp panePaint) band() paneBand {
	return paneBand{row0: pp.row0, sel: pp.sel, hover: pp.hover, mark: pp.mark}
}
