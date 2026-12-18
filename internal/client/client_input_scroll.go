package client

import (
	"dm/internal/keymap"
	"dm/internal/layout"
	"dm/internal/vt"
	"dm/internal/wire"
	"strings"
	"time"
)

// scrollKey consumes one key in scrollback mode. It returns false when it
// needs more bytes for an escape sequence.
func (t *tui) scrollKey() bool {
	if len(t.inbuf) == 0 {
		return true
	}
	action, n, state := t.km().Match("scroll", t.inbuf)
	switch state {
	case keymap.Partial:
		if !t.pending {
			t.pending = true
			t.escAt = time.Now()
		}
		return false
	case keymap.Match:
		t.inbuf = append([]byte(nil), t.inbuf[n:]...)
		t.pending = false
	default:
		// An unbound key leaves scrollback.
		t.inbuf = t.inbuf[1:]
		t.pending = false
		t.exitScroll()
		return true
	}
	switch action {
	case "up", "up-arrow":
		t.scrollBy(1)
	case "down", "down-arrow":
		t.scrollBy(-1)
	case "page-up":
		t.scrollBy(t.panHeight())
	case "page-down":
		t.scrollBy(-t.panHeight())
	case "top":
		t.scrollBy(t.maxOff)
	case "search":
		t.openSearch()
	case "next-match":
		t.stepSearch(true)
	case "prev-match":
		t.stepSearch(false)
	case "close-esc":
		// An accepted query owns the first esc: it clears the search and keeps
		// scrollback open. A second esc leaves, as it always has.
		if t.search != nil && t.search.model != nil {
			t.clearSearch()
			return true
		}
		t.exitScroll()
	default:
		t.exitScroll()
	}
	return true
}

// openSearch opens the query row over the scrollback. A pane still waiting for
// its ring has no rows to search, so the key does nothing.
func (t *tui) openSearch() {
	if t.scroll == "" || t.scrollVT == nil {
		return
	}
	// The query row takes every key and paints over the desk, so it takes the
	// desk too: the facts box stands down rather than being cut by the row.
	t.takeDesk()
	if t.search == nil {
		t.search = &scrollSearch{}
	}
	t.search.Search.Input.SetValue("")
	t.mode = "search"
	// The bytes after the key that opened the row are the start of the query:
	// `/ROW-01` in one read opens the prompt with the draft already filled.
	t.dirty = true
}

// cancelSearch closes the query row and keeps the accepted query, if any, as it
// was.
func (t *tui) cancelSearch() {
	if t.search != nil {
		t.search.Search.Cancel()
	}
	t.mode = "scroll"
	t.inbuf = nil
	t.dirty = true
}

// clearSearch drops the accepted query with its matches and highlights, and
// keeps scrollback open.
func (t *tui) clearSearch() {
	t.search = nil
	t.dirty = true
}

// acceptSearch builds the search over the tall terminal's rows, live rows
// included, and jumps to the nearest match at or above the top of the band. A
// query with no match raises a toast and leaves the offset alone.
func (t *tui) acceptSearch() {
	q := strings.TrimSpace(t.search.Search.Input.String())
	t.search.Search.Input.SetValue("")
	t.search.model = nil
	t.mode = "scroll"
	t.inbuf = nil
	t.dirty = true
	if q == "" {
		// An empty query is no query: the old one goes with its highlights.
		t.search.Search.Clear()
		return
	}
	model := NewScrollSearch(termRows(t.scrollVT), q)
	if model.Count() == 0 {
		t.notify("no match: " + q)
		return
	}
	// The accepted query is the trimmed one. The draft goes as the prompt
	// closes, so a later prompt starts empty.
	t.search.Search.Input.SetValue(q)
	t.search.Search.Commit()
	t.search.Search.Input.SetValue("")
	t.search.model = model
	row0, _ := t.searchBand()
	t.jumpSearch(model, model.SelectAtOrAbove(row0))
}

// searchKey consumes one key while the query row is open. No byte leaves the
// client: every key edits or ends the draft. Esc cancels the prompt at once, so
// the prompt never waits for the rest of an escape sequence. It returns false
// while a multi-byte rune is still arriving.
func (t *tui) searchKey() bool {
	if len(t.inbuf) == 0 {
		return true
	}
	if t.inbuf[0] == 0x1b {
		// A lone esc cancels. An arrow key or another escape sequence cancels
		// too: its remaining bytes are dropped rather than typed into the
		// draft.
		t.inbuf = t.inbuf[1:]
		t.cancelSearch()
		return true
	}
	r, size, ok, wait := textRune(t.inbuf)
	if wait {
		// A multi-byte rune is still arriving. The expiry cancels on a
		// stall, as it does for a pending escape.
		if !t.pending {
			t.pending = true
			t.escAt = time.Now()
		}
		return false
	}
	t.inbuf = t.inbuf[size:]
	t.pending = false
	switch r {
	case '\r', '\n':
		t.acceptSearch()
	case 0x7f, 0x08:
		t.search.Search.Input.Backspace()
		t.dirty = true
	case 0x15: // ctrl+u
		// ctrl+u clears the whole line, not the tail the caret sits before.
		t.search.Search.Input.SetValue("")
		t.dirty = true
	case 0x17: // ctrl+w
		// ctrl+w deletes the word before the caret, the spaces in front of it
		// included.
		t.search.Search.Input.DeleteWord()
		t.dirty = true
	default:
		if ok {
			t.search.Search.Input.InsertRune(r)
			t.dirty = true
		}
	}
	return true
}

// searchPaste appends a bracketed paste to the query row. The markers are
// framing, not query text, and a block is one query: its line breaks go.
func (t *tui) searchPaste(seq []byte) {
	if t.search == nil {
		return
	}
	text := pasteBody(seq)
	t.search.Search.Input.InsertString(strings.NewReplacer("\r\n", "", "\n", "", "\r", "").Replace(string(text)))
	t.dirty = true
}

// searchBand returns the tall row the band starts at and the band's height.
func (t *tui) searchBand() (row0, h int) {
	p := t.paneByID(t.scroll)
	if p == nil || t.scrollVT == nil {
		return 0, 0
	}
	row0, _ = scrollStart(t.scrollVT, p.Rect.H, t.offset)
	return row0, p.Rect.H
}

// jumpSearch scrolls the band so row sits at its top.
func (t *tui) jumpSearch(model *ScrollSearch, row int) {
	if row < 0 || t.scrollVT == nil {
		return
	}
	_, h := t.searchBand()
	t.offset = model.OffsetFor(row, h, t.maxOff)
	t.dirty = true
}

// stepSearch moves the current match one row older or one newer and scrolls to
// it, wrapping at both ends. With no accepted query it does nothing.
func (t *tui) stepSearch(older bool) {
	if t.search == nil || t.search.model == nil {
		return
	}
	if older {
		t.search.model.Prev()
	} else {
		t.search.model.Next()
	}
	t.jumpSearch(t.search.model, t.search.model.CurrentRow())
}

// searchBG is the background a matching row takes: the rail's hover ground, so
// the highlight marks the row without hiding its text.
func (t *tui) searchBG() vt.Color {
	c := t.theme().Palette.RailHoverBG
	return vt.RGBColor(uint8(c.R), uint8(c.G), uint8(c.B))
}
func (t *tui) panHeight() int {
	if p := t.paneByID(t.scroll); p != nil {
		return p.Rect.H
	}
	return 10
}
func (t *tui) scrollBy(n int) {
	if t.scroll == "" {
		t.exitScroll()
		return
	}
	if t.scrollVT == nil {
		// The ring is still on its way; the wheel waits for it.
		return
	}
	t.offset += n
	if t.offset <= 0 {
		t.exitScroll()
		return
	}
	if t.offset > t.maxOff {
		t.offset = t.maxOff
	}
	t.dirty = true
}
func (t *tui) exitScroll() {
	// A selection anchored in this pane's scrollback has no terminal to point
	// at once the pane shows its live screen again. A selection that belongs
	// to another pane is kept: its own scroll view is not the one closing.
	if t.selText != nil && t.selText.src == selScroll && t.selText.pane == t.scroll {
		t.selText = nil
		t.press = nil
	}
	t.scroll = ""
	t.scrollVT = nil
	t.scrollAt = layout.Rect{}
	// Leaving scrollback drops the query, its matches and its highlights.
	t.search = nil
	t.offset = 0
	t.maxOff = 0
	t.mode = ""
	t.inbuf = nil
	t.dirty = true
	t.openDeferredFloats()
}

// altScrollRefusal is what an alternate-screen pane answers when the operator
// asks for scrollback, by key, wheel or menu. The program owns the screen and
// dm keeps no history of it, so the line names that reason and the action that
// works. It fits the toast interior: newToastBox elides a longer line, and a cut
// tail would drop exactly the instruction the operator needs.
const altScrollRefusal = "program owns the screen: scroll in it"

// startScroll puts a pane in scrollback. The client keeps no history until the
// operator asks for it, so the first entry requests one replay and shows the
// pane's live screen until the ring lands. A second entry asks for nothing.
func (t *tui) startScroll(p *wire.PaneInfo) {
	if p.Alt {
		t.notify(altScrollRefusal)
		return
	}
	// The search belongs to the previous pane's rows: drop it.
	if t.scroll != p.ID {
		t.search = nil
	}
	t.mode = "scroll"
	t.scroll = p.ID
	t.scrollVT = nil
	t.scrollAt = layout.Rect{}
	t.offset = 0
	t.maxOff = 0
	t.armed = false
	t.dirty = true
	if m, ok := t.histMeta[p.ID]; ok {
		if m.got && m.at == p.Rect {
			t.buildScroll(p)
		}
		return
	}
	t.requestHistory(p)
}

// requestHistory asks the server for one pane's replay ring. histMeta is the
// cache key: it goes in before the request, so nothing asks twice.
func (t *tui) requestHistory(p *wire.PaneInfo) {
	if t.hist == nil {
		t.hist = map[string][]byte{}
	}
	if t.histMeta == nil {
		t.histMeta = map[string]histCache{}
	}
	t.histMeta[p.ID] = histCache{at: p.Rect}
	if t.conn != nil {
		_ = t.conn.Send(wire.Msg{Type: "req", Action: "replay", Target: p.ID})
	}
}

// buildScroll builds the tall terminal a scrollback pane is shown from, over
// the ring the server sent for the pane's current rect. The live screen keeps
// updating behind it; the tall one is a frozen snapshot.
func (t *tui) buildScroll(p *wire.PaneInfo) {
	rows := vt.ReplayRows(t.hist[p.ID], p.Rect.W, p.Rect.H, t.histWindow()+p.Rect.H)
	t.scrollVT = vt.BuildTall(rows, p.Rect.W)
	t.scrollAt = p.Rect
	_, t.maxOff = scrollStart(t.scrollVT, p.Rect.H, 0)
	// A selection held on the live screen moves to the tall terminal now that
	// the pane shows scrollback.
	t.selToScroll(p)
}

// noteHist records a ring that just landed. A ring wrapped for a rect the pane
// no longer has is dropped, and so is one for a pane that is gone.
func (t *tui) noteHist(id string) {
	if t.histMeta == nil {
		t.histMeta = map[string]histCache{}
	}
	p := t.paneByID(id)
	if p == nil {
		delete(t.hist, id)
		delete(t.histMeta, id)
		return
	}
	if m, ok := t.histMeta[id]; ok && m.at != p.Rect {
		delete(t.hist, id)
		delete(t.histMeta, id)
		return
	}
	t.histMeta[id] = histCache{at: p.Rect, got: true}
}

// histArrived fills the scrollback of a pane that was waiting for its ring.
func (t *tui) histArrived(id string) {
	if t.scroll != id || t.scrollVT != nil {
		return
	}
	if m, ok := t.histMeta[id]; !ok || !m.got {
		return
	}
	p := t.paneByID(id)
	// A net wheel-down before the ring lands asked to scroll below the live
	// row. There is nothing there, so leave scrollback and keep the live
	// selection instead of sitting in scroll mode on the live row.
	if s := t.selText; s != nil && s.pane == id && p != nil && s.pending < 0 {
		s.pending = 0
		t.exitScroll()
		return
	}
	if p != nil {
		t.buildScroll(p)
	}
	// A wheel turn during a drag asked for this ring. Apply the turns that
	// arrived before it instead of the one-row entry scrollback normally takes.
	if s := t.selText; s != nil && s.pane == id && p != nil && s.pending != 0 {
		n := s.pending
		s.pending = 0
		t.selScrollBy(p, n)
		t.dirty = true
		return
	}
	t.scrollTop()
}

// scrollTop puts scrollback one row above the live screen. A pane whose ring
// is still on its way waits: histArrived calls this again when it lands.
func (t *tui) scrollTop() {
	if t.scroll == "" {
		return
	}
	if t.scrollVT == nil {
		t.dirty = true
		return
	}
	if t.maxOff == 0 {
		t.exitScroll()
		t.notify("no scrollback yet")
		return
	}
	t.offset = 1
	t.dirty = true
}
func (t *tui) startScrollOnFocus() {
	if t.snap == nil {
		return
	}
	p := t.paneByID(t.snap.Focus)
	if p == nil {
		return
	}
	if p.Alt {
		t.disarm()
		t.notify(altScrollRefusal)
		return
	}
	t.startScroll(p)
	if t.scroll != p.ID {
		return
	}
	t.scrollTop()
}
