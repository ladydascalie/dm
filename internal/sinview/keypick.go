package sinview

// The key picker: the key names sin.kdl holds, filtered through the line, one
// row per name with the current one marked. Picking a row switches the
// session's key. The switch is session-only on purpose: nothing here writes the
// config and nothing survives a restart, so the file stays the operator's.
//
// The names are the loop's, read from it on every open and every paint: the
// view holds no second copy, so a switch made anywhere else cannot leave a stale
// row behind.

import (
	"dm/internal/palette"
	"dm/internal/tui"
)

// openKey is /key. With no argument it opens the picker over the names the
// block holds; with one it switches straight and reports in the notice. Both
// doors ask the one gate, so a turn in flight refuses both with the same
// sentence.
func (m *model) openKey(arg string) []tui.Cmd {
	if why, ok := m.canPickKey(); !ok {
		m.notice, m.noticeErr = why, true
		return nil
	}
	if arg != "" {
		m.switchKey(arg)
		return nil
	}
	m.showKeys()
	return nil
}

// canPickKey is the one gate both doors into the key switch ask: the typed /key
// and the picker's own enter. One function, so the two cannot drift apart.
//
// The key belongs to the session and not to the turn, so a running turn refuses
// the switch the way every other session-changing command does. A loop with no
// key surface has nothing to switch. A session with no keys block has no name
// to offer, so it is refused here and not after the rows are read: the list
// would open empty, and the direct form would call SetKey with a name the loop
// cannot know.
func (m *model) canPickKey() (string, bool) {
	if m.agent == nil {
		return "no session open", false
	}
	if why, custom := customCommandRefusal(m.agent, "/key"); custom {
		return why, false
	}
	ring, ok := m.agent.(keyring)
	if !ok {
		return "this session cannot switch keys", false
	}
	if len(ring.KeyNames()) == 0 {
		return "no keys block in sin.kdl", false
	}
	if m.busy {
		return "busy: finish or esc first", false
	}
	if why := m.frameBusy(); why != "" {
		return why, false
	}
	if m.resumeOpen {
		return "the session list is open: esc first", false
	}
	return "", true
}

// showKeys opens the list on the names the loop holds, with an empty filter.
//
// A line already in the field is held aside and put back when the list closes,
// because the field is where a message to the model lives and the line here is
// a search. Letting the line filter the names would turn a message typed
// before the open into a search that matches nothing, and the operator would
// have lost their words to a keypress they meant as a switch.
func (m *model) showKeys() {
	// A second /key can land on a list that is already open. It keeps the hold
	// the first open took and whatever the operator has typed since, because
	// that is the filter now and not their message.
	if m.keyOpen {
		m.notice, m.noticeErr = "", false
		return
	}
	if len(m.prompt) > 0 {
		// Held as raw runes, not painted: close restores it through setInput,
		// and a placeholder rune still names its entry in the store, which the
		// empty search never clears.
		m.keyHeld = string(m.prompt)
	}
	m.keyOpen = true
	m.keySel = 0
	m.setInput("", 0)
	m.notice, m.noticeErr = "", false
}

// closeKey puts the frame back. A held line returns to the field, so nothing
// the operator typed before the list opened is lost to the search it was not.
// The names stay the loop's: there is nothing here to drop.
func (m *model) closeKey() {
	m.keyOpen = false
	m.keySel = 0
	held := m.keyHeld
	m.keyHeld = ""
	m.setInput(held, len([]rune(held)))
}

// switchKey hands one name to the loop and puts the answer in the notice. The
// loop's error text is the notice: it names both the unknown key and the names
// that exist, which is more than any sentence this side could write.
func (m *model) switchKey(name string) {
	ring, ok := m.agent.(keyring)
	if !ok {
		m.notice, m.noticeErr = "this session cannot switch keys", true
		return
	}
	if err := ring.SetKey(name); err != nil {
		m.notice, m.noticeErr = err.Error(), true
		return
	}
	m.notice, m.noticeErr = "key "+name, false
}

// keyNames is the names the block holds, in file order. An empty answer is the
// gate's business, so this reads and changes nothing.
func (m *model) keyNames() []string {
	ring, ok := m.agent.(keyring)
	if !ok {
		return nil
	}
	return ring.KeyNames()
}

// keyCurrent is the name the session is on, or empty when the key came from the
// environment, sin-key or pi rather than the block.
func (m *model) keyCurrent() string {
	ring, ok := m.agent.(keyring)
	if !ok {
		return ""
	}
	return ring.KeyName()
}

// keyHint is the mark beside a name: "current" on the one the session is on and
// nothing on the rest, so a row says what it already is.
func (m *model) keyHint(name string) string {
	if name == m.keyCurrent() {
		return "current"
	}
	return ""
}

// keyOptions is the list as the palette's fuzzy filter takes it: the name it
// matches on alone. The current mark is a paint fact and not a search term, so
// a query of "curr" matches no key.
func (m *model) keyOptions() []palette.Command {
	names := m.keyNames()
	out := make([]palette.Command, 0, len(names))
	for _, name := range names {
		out = append(out, palette.Command{Name: name})
	}
	return out
}

// keyMatches is the rows the filter keeps, as indexes into the loop's names,
// best match first and the file order for an empty query.
func (m *model) keyMatches() []int {
	return palette.Filter(m.keyOptions(), m.paintedText())
}

// pickKey switches the session to the highlighted key. The gate is the one the
// typed command asks, so enter cannot switch under a turn the typed line would
// have refused.
func (m *model) pickKey() {
	if why, ok := m.canPickKey(); !ok {
		m.notice, m.noticeErr = why, true
		return
	}
	rows := m.keyMatches()
	if len(rows) == 0 {
		m.notice, m.noticeErr = "no key matches: esc closes the list", true
		return
	}
	name := m.keyNames()[rows[selIn(rows, m.keySel)]]
	m.closeKey()
	m.switchKey(name)
}
