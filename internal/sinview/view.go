package sinview

// The sin view's model: the frame's geometry, the line being typed, and the
// hardcoded turn it draws. Nothing here touches a terminal, so a test can build
// a model at any size and read its rows.

import (
	"dm/internal/cells"
	"dm/internal/tui"
)

// The frame's content is hardcoded: this view proves the shape, not a session
// read. The bill and the tool name follow sin's own vocabulary.
const (
	modelName = "claude-sonnet-4-5"
	billText  = "12.4k ctx · $0.42 · 18%"
	humanTurn = "draw the sin view on dm's own engine"

	toolName  = "Read"
	toolArgs  = " internal/sinview/paint.go"
	toolState = "working"
)

// toolLines are the tool block's body rows. A real block wraps a result here;
// the shell draws one fixed result.
var toolLines = []string{
	"184 lines · 6.2 kB",
	"package sinview",
	"… 182 more lines",
}

// action is what a key asks the loop for.
type action int

const (
	// actionNone changes the frame and nothing else.
	actionNone action = iota
	// actionQuit ends the loop and gives the terminal back.
	actionQuit
)

// model is one sin frame: its size, the session it names, and the line being
// typed. The caret is an index into prompt, never a screen column.
type model struct {
	cols, rows int
	session    string
	prompt     []rune
	caret      int
}

// newModel builds the frame at the default pipe size. A terminal resize, or an
// explicit option, replaces the geometry before the first paint.
func newModel(session string) model {
	if session == "" {
		session = "main"
	}
	return model{cols: 80, rows: 24, session: session}
}

// key applies one key and names the action it asks of the loop. Editing moves
// the caret, a printable rune inserts at it, and q and esc leave the line alone.
func (m model) key(k tui.Key) (model, action) {
	switch k.Name {
	case "q", "ctrl+c":
		return m, actionQuit
	case "esc":
		// Cancel drops the line the operator was composing, the way sin
		// cancels a turn.
		m.prompt, m.caret = nil, 0
	case "enter":
		// Send is a no-op on a static frame; it clears the line so the caret
		// row still reads like a prompt.
		m.prompt, m.caret = nil, 0
	case "left":
		m.caret = max(0, m.caret-1)
	case "right":
		m.caret = min(len(m.prompt), m.caret+1)
	case "ctrl+a":
		m.caret = 0
	case "ctrl+e":
		m.caret = len(m.prompt)
	case "backspace":
		if m.caret > 0 {
			m.prompt = append(m.prompt[:m.caret-1], m.prompt[m.caret:]...)
			m.caret--
		}
	default:
		r, ok := printable(k.Name)
		if !ok || cells.Cells(string(m.prompt))+cells.Cells(string(r)) > m.promptLimit() {
			return m, actionNone
		}
		m.prompt = append(m.prompt, 0)
		copy(m.prompt[m.caret+1:], m.prompt[m.caret:])
		m.prompt[m.caret] = r
		m.caret++
	}
	return m, actionNone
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

// promptLimit caps the line at the cells the prompt row can show, so the caret
// never scrolls off a line the operator typed. It counts cells: a wide rune
// takes two of them.
func (m model) promptLimit() int {
	return max(m.cols-4, 1)
}
