package planview

import (
	"context"
	"dm/internal/plan"
	"dm/internal/theme"
	"dm/internal/tui"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The TUI is a renderer over the same Snapshot the plain table uses. It adds no
// truth: every row derives from the snapshot, the state, and the multiplexer.
//
// The styles are the theme's, not a styling library's: a viewStyle is a settable
// set of colours and weights, and it paints one run of text. The rows are
// composed here and written through the runtime's Screen; the box, the centring
// and the padding are rows and cells in viewrender.go.

// viewStyle is one run's emphasis: a foreground, a ground and the theme's
// attribute bits. The zero style paints nothing, so prose stays plain.
type viewStyle struct {
	fg, bg theme.RGB
	attrs  uint8
}

// Render paints text with the style. Every attribute the theme knows is written
// from the reset state, so a run never inherits the weight of the one before it.
func (s viewStyle) Render(text string) string {
	if text == "" || s == (viewStyle{}) {
		return text
	}
	st := theme.Style{Attrs: s.attrs}
	if s.fg != (theme.RGB{}) {
		st.Fg = toColor(s.fg)
	}
	if s.bg != (theme.RGB{}) {
		st.Bg = toColor(s.bg)
	}
	return st.SGR() + text + "\x1b[0m"
}

var (
	titleStyle    = viewStyle{attrs: theme.AttrBold}
	dimStyle      = viewStyle{attrs: theme.AttrFaint}
	boldStyle     = viewStyle{attrs: theme.AttrBold}
	sectionStyle  = viewStyle{attrs: theme.AttrBold | theme.AttrFaint}
	selectedStyle = viewStyle{attrs: theme.AttrBold | theme.AttrReverse}
	ruleStyle     = viewStyle{attrs: theme.AttrFaint}
	// borderStyle paints a box's glyphs; the prefix pane names itself in the
	// same colour its own border used to take.
	borderStyle = viewStyle{fg: theme.PaletteRGB(63)}

	statusStyles = map[string]viewStyle{
		"blocked":  {fg: theme.PaletteRGB(203), attrs: theme.AttrBold},
		"failed":   {fg: theme.PaletteRGB(214), attrs: theme.AttrBold},
		"working":  {fg: theme.PaletteRGB(42), attrs: theme.AttrBold},
		"ready":    {fg: theme.PaletteRGB(220)},
		"waiting":  {attrs: theme.AttrFaint},
		"unproven": {fg: theme.PaletteRGB(213)},
		"rejected": {fg: theme.PaletteRGB(203)},
		"done":     {fg: theme.PaletteRGB(71)},
		"canceled": {attrs: theme.AttrFaint},
	}
)

type refreshedMsg struct {
	plan  plan.Plan
	state plan.State
	snap  plan.Snapshot
	err   error
}

type focusMsg struct{ err error }

// keyAction is what the loop must do after one key. The model never runs a
// command itself: it reports what the loop should do, so a key can be applied by
// a test with no program and no terminal.
type keyAction int

const (
	keyNone keyAction = iota
	// keyQuit leaves the view.
	keyQuit
	// keyReload re-reads the plan, the state and the multiplexer.
	keyReload
	// keyFocus jumps to the selected unit's pane.
	keyFocus
	// keyExec runs the program the key armed: the unit's worktree in $EDITOR.
	keyExec
)

// key applies one decoded key and reports what the loop must do next.
func (m viewModel) key(k tui.Key) (viewModel, keyAction) {
	m.notice = ""
	if m.choiceMode() {
		return m.choose(k.Name)
	}
	if m.prefix {
		m.prefix = false
		return m.prefixKey(k.Name)
	}
	if k.Name == " " {
		m.prefix = true
		return m, keyNone
	}
	if k.Name == "esc" && m.help {
		m.help = false
		return m, keyNone
	}
	if m.overlay != "" && m.handleOverlayKey(k.Name) {
		return m, keyNone
	}
	switch k.Name {
	case "esc":
		return m, keyNone
	case "ctrl+c":
		return m, keyQuit
	case "d", "enter":
		if l := m.snapLoop(m.selectedID()); l != nil {
			m.overlay, m.cardID = "loop", ""
			m.roundIdx = m.currentRoundIndex(*l)
		} else {
			m.overlay, m.cardID, m.artIdx = "detail", "", 0
		}
	case "j", "down":
		m.cursor++
	case "k", "up":
		m.cursor--
	case "g", "home":
		m.cursor = 0
	case "G", "end":
		m.cursor = len(m.order) - 1
	}
	m.clampCursor()
	return m, keyNone
}

// focus jumps the operator to the chosen unit's lane and reports what happened.
// A live agent is exact; with none, the pane hint recorded at spawn is used. The
// loop runs it off the key path: the multiplexer call can take a moment.
func (m viewModel) focus() focusMsg {
	u, ok := m.focusTarget()
	if !ok {
		return focusMsg{}
	}
	// The derived name is what the multiplexer knows the lane by; the plan keeps
	// the id.
	agent, hint, backend := m.state.AgentName(u.Minion), m.state.Minions[u.Minion].Pane, m.backend
	if u.Pane != "" {
		hint = u.Pane
	}
	h, err := m.session.open(backend)
	if err != nil {
		return focusMsg{err: err}
	}
	return focusMsg{err: m.session.focus(context.Background(), h, agent, hint)}
}

// openReport is the focus fallback for a dead lane: a finished unit keeps its
// report after the agent and pane are gone. A missing report says so, so the
// key never looks like it did nothing.
func (m *viewModel) openReport(u plan.UnitRow) {
	path := filepath.Join(filepath.Dir(m.statePath), "reports", u.ID+".md")
	data, err := os.ReadFile(path)
	if err != nil {
		m.notice = "no live lane and no report"
		return
	}
	m.reader = path
	m.readerLines = strings.Split(strings.ReplaceAll(string(data), "\t", "    "), "\n")
	if len(m.readerLines) > 5000 {
		m.readerLines = m.readerLines[:5000]
	}
	m.readerTop = 0
	m.searching, m.query, m.matches, m.matchIdx = false, "", nil, 0
	m.overlay = "reader"
	m.renderReader()
	m.notice = "no live lane, opened the report"
}

// focusTarget is the unit the operator means when they press space f. In the
// loop timeline that is the selected round's live unit; in a card opened from
// one it is that card's unit; on a loop summary row it is the loop's live unit.
func (m viewModel) focusTarget() (plan.UnitRow, bool) {
	if m.overlay == "loop" {
		return m.roundUnit()
	}
	if m.cardID != "" {
		return m.rowByID(m.cardID), true
	}
	u, ok := m.selected()
	if !ok {
		return u, false
	}
	if l := m.snapLoop(u.ID); l != nil {
		if live, ok := m.liveLoopUnit(*l); ok {
			return live, true
		}
	}
	return u, true
}

type viewModel struct {
	planPath  string
	statePath string
	interval  time.Duration

	plan  plan.Plan
	state plan.State
	snap  plan.Snapshot
	err   error

	mode        string // "tree" or "sections"
	hideSettled bool
	help        bool
	prefix      bool             // the prefix is open: the next key names an action
	choosing    []plan.Encounter // a picker is open: choose an encounter before loading
	choice      int

	notice         string    // the last thing that went wrong, shown in the footer until the next key
	exec           *tui.Exec // the program the last key armed, handed to the loop with keyExec
	overlay        string    // "", "detail", "reader" or "loop"
	artIdx         int
	cardID         string // the unit shown in a detail card opened from a loop round
	roundIdx       int    // the selected round in the loop timeline
	reader         string
	readerLines    []string
	readerTop      int
	readerRendered []string // markdown, rendered once per width, never per frame
	readerWidth    int
	backend        string          // the multiplexer --mux forced, or "" for the environment
	session        Session         // the fleet and the focus, handed in by the router
	searching      bool            // the reader's search prompt is open
	query          string          // the live search, kept after enter so n and N work
	searchTop      int             // readerTop when the search opened, restored on esc
	matches        []int           // display line indices holding the query
	matchIdx       int             // the match n and N move from
	folded         map[string]bool // explicit operator folds
	foldExplicit   map[string]bool // the operator set this fold, so auto-fold must not win
	order          []string        // unit and loop ids in display order
	cursor         int

	width  int
	height int
}

func newViewModel(planPath, statePath string, interval time.Duration) viewModel {
	return viewModel{
		planPath:     planPath,
		statePath:    statePath,
		interval:     interval,
		mode:         "tree",
		folded:       map[string]bool{},
		foldExplicit: map[string]bool{},
		width:        100,
		height:       30,
	}
}

// resize takes a new terminal size and re-renders what depends on it.
func (m viewModel) resize(width, height int) viewModel {
	m.width, m.height = width, height
	if m.overlay == "reader" {
		m.renderReader()
		m.reflowSearch()
	}
	return m
}

// loadSnapshot re-reads the plan, the state, and the multiplexer, letting the
// environment name the backend.
func loadSnapshot(planPath, statePath string) refreshedMsg {
	return loadSnapshotFor(Session{}, planPath, statePath, "")
}

// loadSnapshotFor is loadSnapshot with a backend the operator forced.
func loadSnapshotFor(session Session, planPath, statePath, backend string) refreshedMsg {
	p, ok := loadValidPlan(planPath)
	if !ok {
		return refreshedMsg{err: fmt.Errorf("no usable plan at %s: run dm plan init or dm plan check", planPath)}
	}
	st, err := plan.LoadState(statePath)
	if err != nil {
		return refreshedMsg{err: err}
	}
	snap := plan.BuildSnapshot(p, planPath, st, session.agents(context.Background(), backend))
	plan.MarkPlanDrift(&snap, planPath, st)
	return refreshedMsg{plan: p, state: st, snap: snap}
}

// reload re-reads the plan, the state and the multiplexer.
func (m viewModel) reload() refreshedMsg {
	return loadSnapshotFor(m.session, m.planPath, m.statePath, m.backend)
}

// applyRefresh takes a new snapshot and keeps the cursor on the same unit. A
// read that failed leaves the last snapshot on screen and shows the error.
func (m viewModel) applyRefresh(r refreshedMsg) viewModel {
	if r.err != nil {
		m.err = r.err
		return m
	}
	m.err = nil
	keep := m.selectedID()
	m.plan, m.state, m.snap = r.plan, r.state, r.snap
	m.rebuildOrder(keep)
	return m
}

// loadValidPlan reads a plan the view can draw. plan.LoadPlan already decodes,
// validates and expands the loops, so a plan with any finding is one the view
// must refuse rather than draw half of.
func loadValidPlan(path string) (plan.Plan, bool) {
	p, findings, err := plan.LoadPlan(path)
	if err != nil || len(findings) > 0 {
		return plan.Plan{}, false
	}
	return p, true
}

// applyFocus takes the answer to a lane jump. A failed jump is a notice, not an
// error: the view keeps drawing.
func (m viewModel) applyFocus(f focusMsg) viewModel {
	if f.err != nil {
		m.notice = "cannot focus: " + f.err.Error()
	}
	return m
}

// applyExec takes the answer to the editor handoff. The program is done, so the
// armed command is dropped; a failure is a notice and the view keeps drawing.
func (m viewModel) applyExec(n tui.Notice) viewModel {
	m.exec = nil
	if n.Err != nil {
		m.notice = n.Text + ": " + n.Err.Error()
		return m
	}
	m.notice = n.Text
	return m
}
