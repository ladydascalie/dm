package client

import (
	"bytes"
	"time"

	"dm/internal/keymap"
	"dm/internal/rail"
	"dm/internal/wire"
)

// defaultPrefixName is the prefix key the shipped config binds. A keymap
// binding that names it means "the prefix key", and it goes stale when the
// config moves the prefix elsewhere.
const defaultPrefixName = "ctrl+b"

// switcherScrollStep is how many preview rows one preview key moves.
const switcherScrollStep = 3

// switcherPreviewStep is how much one preview size key changes the band, in
// percent of the body.
const switcherPreviewStep = 5

// switcherKey consumes one key while the dashboard is open. Its own bindings
// are the switcher mode's; a printable key that matches none of them is text
// for the query. It returns false when it needs more bytes for an escape
// sequence.
func (t *tui) switcherKey() bool {
	if len(t.inbuf) == 0 {
		return true
	}
	if p := t.km().PrefixBytes(); len(p) > 0 && bytes.HasPrefix(t.inbuf, p) {
		// The prefix key pressed again closes the dashboard.
		t.inbuf = append([]byte(nil), t.inbuf[len(p):]...)
		t.pending = false
		closeSwitcher(t)
		return true
	}
	action, n, state := t.km().Match("switcher", t.inbuf)
	if state == keymap.Match && escapeRun(t.inbuf) > n {
		// The match covered only the head of an escape sequence. The sequence
		// as a whole is unbound, and an unbound escape is not text.
		state = keymap.NoMatch
	}
	switch state {
	case keymap.Partial:
		return t.switcherWait()
	case keymap.Match:
		return t.switcherMatch(action, n)
	default:
		return t.switcherText()
	}
}

// switcherWait starts the pending-escape wait and reports that the dashboard
// needs more bytes.
func (t *tui) switcherWait() bool {
	if !t.pending {
		t.pending = true
		t.escAt = time.Now()
	}
	return false
}

// switcherMatch runs a bound switcher key. Filter mode takes every printable key
// as text, including the letters and digits that are keys on the table: a query
// has to be able to hold d, s, i, p and the digits without an action firing mid
// word.
func (t *tui) switcherMatch(action string, n int) bool {
	if b := t.inbuf[0]; t.sw.Filtering() && n == 1 && b >= 0x20 && b < 0x7f {
		t.inbuf = append([]byte(nil), t.inbuf[n:]...)
		t.pending = false
		t.sw.AppendText(rune(b))
		t.dirty = true
		return true
	}
	t.inbuf = append([]byte(nil), t.inbuf[n:]...)
	t.pending = false
	t.switcherAction(action)
	return true
}

// switcherText handles a key the mode does not bind. An escape sequence with no
// binding is dropped, and text reaches the query in filter mode only.
func (t *tui) switcherText() bool {
	if n := escapeRun(t.inbuf); n > 1 {
		// An escape sequence with no binding is not text: left, right and
		// shift-tab have no meaning in a list, and neither does F1.
		t.inbuf = append([]byte(nil), t.inbuf[n:]...)
		t.pending = false
		return true
	}
	r, size, ok, wait := textRune(t.inbuf)
	if wait {
		return t.switcherWait()
	}
	t.inbuf = append([]byte(nil), t.inbuf[size:]...)
	t.pending = false
	// Text only reaches the query in filter mode, where the letters are not
	// keys; elsewhere an unbound key is dropped.
	if ok && t.sw.Filtering() {
		t.sw.AppendText(r)
		t.dirty = true
	}
	return true
}

// switcherAction runs one action the switcher keymap binds.
func (t *tui) switcherAction(action string) {
	switch action {
	case "close-ctrl-c":
		closeSwitcher(t)
	case "close":
		// The shipped keymap binds close to the prefix key itself. Under the
		// default config the head-of-buffer check above closes first, so the
		// binding never fires. After a prefix remap the literal goes stale:
		// a key that is no longer the prefix must not close the dashboard
		// too, or the config carries two live close keys. A close key the
		// config chose on purpose still closes.
		if name := t.km().Key("switcher", "close"); name != defaultPrefixName || t.km().PrefixName() == defaultPrefixName {
			closeSwitcher(t)
		}
	case "close-esc":
		t.switcherEsc()
	case "filter":
		t.sw.StartFilter()
		t.dirty = true
	case "pick":
		t.pickSwitcher()
	case "clear-query":
		t.sw.ClearQuery()
		t.dirty = true
	case "backspace":
		t.sw.Backspace()
		t.dirty = true
	case "delete-word":
		t.sw.DeleteWord()
		t.dirty = true
	case "sort":
		// The cycle repaints the table in the new ordering; the mode it landed
		// on is written to the prefs file best effort, so the next run opens in
		// it.
		t.saveDashboardSort(t.sw.CycleSort())
		t.dirty = true
	case "peek":
		t.sw.TogglePreview()
		t.dirty = true
	case "preview-up":
		t.sw.ScrollPreview(switcherScrollStep)
		t.dirty = true
	case "preview-down":
		t.sw.ScrollPreview(-switcherScrollStep)
		t.dirty = true
	case "preview-bigger":
		t.sw.ResizePreview(switcherPreviewStep)
		t.dirty = true
	case "preview-smaller":
		t.sw.ResizePreview(-switcherPreviewStep)
		t.dirty = true
	case "copy-pane-id":
		t.copySelectedPaneID()
	case "diff":
		t.openFloatCommand()
	case "diff-split":
		t.openDiffSplit()
	case "down", "down-arrow", "down-ctrl-n":
		t.sw.Move(1)
		t.dirty = true
	case "up", "up-arrow", "up-ctrl-p":
		t.sw.Move(-1)
		t.dirty = true
	default:
		if n, ok := pickIndex(action); ok && t.sw.Jump(n+1) {
			t.pickSwitcher()
		}
	}
}

// copySelectedPaneID writes the dashboard's selected pane id to the
// clipboard. The dashboard stays open, so the id can be pasted into the pane
// the operator is about to address.
func (t *tui) copySelectedPaneID() {
	if t.sw == nil {
		return
	}
	id := t.sw.Target()
	if id == "" {
		t.notify("no pane selected")
		return
	}
	t.writeClipboard(id)
	t.notify("copied " + id)
}

// pickSwitcher closes the dashboard, then goes to its row: the selected pane.
// An empty selection closes silently.
func (t *tui) pickSwitcher() {
	target := ""
	if it, ok := t.sw.Selected(); ok && it.Kind != rail.Gap {
		target = t.sw.Target()
	}
	closeSwitcher(t)
	if target != "" {
		t.dispatchPick(target)
	}
}

// expireSwitcher closes a float whose lone esc never finished arriving. A bare
// esc is the close key, so a stalled one means close, the way a pending escape
// in the other modes resolves to dismiss.
func (t *tui) expireSwitcher(now time.Time) {
	if t.sw == nil || !t.pending {
		return
	}
	if now.Sub(t.escAt) <= escTimeout {
		return
	}
	t.pending = false
	t.inbuf = t.inbuf[:0]
	t.switcherEsc()
}

// switcherEsc is what one esc means to the dashboard. In filter mode it unwinds
// the query first: it clears it, then it leaves the mode, and only then does the
// next esc close. A search is therefore never one keystroke from closing.
func (t *tui) switcherEsc() {
	if !t.sw.Filtering() {
		closeSwitcher(t)
		return
	}
	if t.sw.Query() != "" {
		t.sw.ClearQuery()
	} else {
		t.sw.StopFilter()
	}
	t.dirty = true
}

// key runs one single-byte key through the main keymap. Tests call it directly;
// processInput goes through armedKey, which also handles longer sequences.
func (t *tui) key(b byte) {
	t.inbuf = append(t.inbuf, b)
	t.pending = false
	t.armedKey()
}

// reload re-reads the default config file and its named theme. On a read, parse
// or theme error it returns the error and leaves the running keymap and theme
// untouched. On success it swaps both in place, marks the frame dirty and
// toasts.
func (t *tui) reload() error {
	// The server owns the layout padding and the fold a new window gets, so it
	// re-reads the same file. The reply lands on the message loop, not here: a
	// server error is toasted there and never stops the client's own read.
	if t.conn != nil {
		_ = t.conn.Send(wire.Msg{Type: "req", Action: "reload"})
	}
	// A harness that supplied the keymap has no file to re-read, so a reload
	// keeps it: the server is asked above and nothing else changes, which is
	// what a page with no filesystem can honestly do.
	if t.keymapSeam {
		return nil
	}
	cfg, err := keymap.LoadDefaultPath(false)
	if err != nil {
		return err
	}
	t.keymap = cfg
	// A new scrollback window is a new replay height, so a cached ring and the
	// tall terminal built from it no longer match the pane. Drop both; the next
	// scroll enters scrollback and asks for a fresh replay at the new height.
	// A reload that keeps the value keeps the ring.
	lines := cfg.HistoryLines()
	if lines != t.histWindow() {
		t.hist = nil
		t.histMeta = nil
		if t.scroll != "" {
			t.exitScroll()
		}
	}
	t.histRows = lines
	// The glyph set is resolved once at attach and cached, so a reload has to
	// resolve it again or a change from auto to ascii would only take effect on
	// the next attach.
	t.glyphs = rail.ResolveGlyphs(cfg.GlyphSet())
	// A new placement or share moves the shelf, so fit it now rather than
	// waiting for a snapshot that may never come.
	if t.shelf != nil && t.snap != nil {
		t.syncShelf(t.snap)
	}
	if t.snap != nil {
		t.snap.WindowLabel = cfg.WindowLabel()
		t.snap.ShelfBottom = cfg.ShelfBottom()
	}
	th := cfg.Theme()
	t.th = &th
	// Every hint names its key from the config, and the border is painted from
	// the float's hint rather than from a stored terminal. Rename the hints of
	// the floats that are up now, so a rebind shows without reopening one.
	t.refreshHints(cfg)
	t.dirty = true
	t.notify("config reloaded")
	return nil
}

// refreshHints renames the border hint of every float that keeps a config of
// its own. The overlays that draw from the live keymap need nothing here: they
// rename their keys on the next paint.
func (t *tui) refreshHints(cfg *keymap.Config) {
	if t.box != nil {
		t.box.SetKeymap(cfg)
	}
	if t.keys != nil {
		t.keys.SetKeymap(cfg)
	}
	if t.reader != nil {
		t.reader.SetKeymap(cfg)
	}
}
