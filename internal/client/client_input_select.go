package client

import (
	"dm/internal/vt"
	"dm/internal/wire"
	"encoding/json"
	"fmt"
	"strings"
)

// selFocus moves the selection's focus to the point, clamped to the content
// rect of the pane the drag started in. The row is counted in the terminal the
// selection is anchored in, so a scrolled pane moves the focus with the rows
// under the pointer.
func (t *tui) selFocus(x, y int) {
	s := t.selText
	if s == nil {
		return
	}
	if s.src == selScroll && t.scroll != s.pane {
		return
	}
	p := t.paneByID(s.pane)
	r := t.paneRect(p)
	if p == nil || r.W < 1 || r.H < 1 {
		return
	}
	cx := x - r.X
	cy := y - r.Y
	if cx < 0 {
		cx = 0
	}
	if cy < 0 {
		cy = 0
	}
	if cx >= r.W {
		cx = r.W - 1
	}
	if cy >= r.H {
		cy = r.H - 1
	}
	row0 := t.selRow0(s, p)
	off := (row0+cy)*r.W + cx
	if !s.moved {
		ax, ay := s.anchor%r.W, s.anchor/r.W
		dx, dy := cx-ax, (row0+cy)-ay
		if dx < 0 {
			dx = -dx
		}
		if dy < 0 {
			dy = -dy
		}
		if dx < 2 && dy < 2 {
			return // a one-cell jitter is still a click
		}
		s.moved = true
	}
	if off != s.focus {
		s.focus = off
		t.dirty = true
	}
}

// rangeIn returns the selection as a row-major range in the terminal it is
// anchored in.
func (s *selection) rangeIn() *selRange {
	if s == nil {
		return nil
	}
	lo, hi := s.anchor, s.focus
	if lo > hi {
		lo, hi = hi, lo
	}
	return &selRange{lo: lo, hi: hi}
}

// dropLiveSelection drops a selection on the live screen when new output
// scrolls that screen: the cells it named have moved, so it cannot hold its
// text. A selection in the frozen scrollback is not touched.
func (t *tui) dropLiveSelection(id string) {
	if t.selText != nil && t.selText.pane == id && t.selText.src == selLive {
		t.selText = nil
		t.press = nil
		t.dirty = true
	}
}

// clearSelection drops the selection and the press held for it. A press that
// outlives its selection would forward a phantom click to the app on release.
func (t *tui) clearSelection() {
	if t.selText != nil || t.press != nil {
		t.selText = nil
		t.press = nil
		t.dirty = true
	}
}

// finishPress ends a held left press. A release in another cell copies the
// selection; the same cell is a click, forwarded to an app that claims the
// mouse.
func (t *tui) finishPress(x, y int, ev mouseEvent) {
	pr := t.press
	t.press = nil
	if pr == nil {
		return
	}
	t.selFocus(x, y)
	if t.selText != nil && t.selText.pane == pr.pane && t.selText.focus != t.selText.anchor {
		pane := t.selText.pane
		t.copySelection()
		// A drag that wheeled back to the live screen leaves scrollback at
		// offset 0; close it so the next key reaches the app.
		if t.scroll == pane && t.offset == 0 {
			t.exitScroll()
		}
		return
	}
	t.selText = nil
	t.dirty = true
	p := t.paneByID(pr.pane)
	if !pr.mouse || t.conn == nil || p == nil {
		return
	}
	var keys []byte
	for _, e := range append(pr.evs, ev) {
		keys = append(keys, paneMouseIn(t.paneRect(p), e)...)
	}
	if len(keys) > 0 {
		_ = t.conn.Send(wire.Msg{Type: "keys", Target: pr.pane, Keys: keys})
	}
}

// copySelection reads the selected text out of the pane's VT and sends it to
// the terminal's clipboard.
func (t *tui) copySelection() {
	s := t.selText
	t.selText = nil
	t.dirty = true
	if s == nil {
		return
	}
	p := t.paneByID(s.pane)
	if p == nil {
		return
	}
	term := t.vts[s.pane]
	if s.src == selScroll {
		if t.scroll != s.pane {
			return
		}
		term = t.scrollVT
	}
	if term == nil {
		return
	}
	text := extractSelection(term, t.paneRect(p).W, s.anchor, s.focus)
	if t.writeClipboard(text) {
		t.notify(fmt.Sprintf("copied %d chars", len(text)))
	}
}

// focusedPane is the pane the main keymap acts on, nil when the picture has
// none.
func (t *tui) focusedPane() *wire.PaneInfo {
	if t.snap == nil {
		return nil
	}
	return t.paneByID(t.snap.Focus)
}

// copyOutput asks the server for the focused pane's output since the last
// Enter. The reply lands on the message loop, which writes the clipboard.
func (t *tui) copyOutput() {
	p := t.focusedPane()
	if p == nil {
		t.notify("no pane")
		t.disarm()
		return
	}
	t.yankID++
	t.yankPane = p.ID
	_ = t.conn.Send(wire.Msg{Type: "req", Action: "yank", Target: p.ID, ID: t.yankID})
	t.disarm()
}

// copyPaneID writes the focused pane's id to the clipboard. The id is the
// handle the shell, dm exec and every other dm surface names a pane by.
func (t *tui) copyPaneID() {
	p := t.focusedPane()
	if p == nil {
		t.notify("no pane")
		t.disarm()
		return
	}
	if t.writeClipboard(p.ID) {
		t.notify("copied " + p.ID)
	}
	t.disarm()
}

// copyScreen copies the focused pane's visible screen to the clipboard.
func (t *tui) copyScreen() {
	p := t.focusedPane()
	if p == nil {
		t.notify("no pane")
		t.disarm()
		return
	}
	term := t.vts[p.ID]
	if term == nil {
		t.notify("no screen for " + p.ID)
		t.disarm()
		return
	}
	text := screenText(term)
	if t.writeClipboard(text) {
		t.notify(fmt.Sprintf("copied %d chars", len(text)))
	}
	t.disarm()
}

// takeToggle toasts the toggle-secrets reply: the pane and the state it
// landed on, so an unprotected pane never reads as protected. A failure
// toasts the error and the pane keeps the state it had.
func (t *tui) takeToggle(m wire.Msg) {
	if !m.OK {
		t.notify(m.Error)
		return
	}
	var res struct {
		Pane    string `json:"pane"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.Unmarshal(m.Res, &res); err != nil {
		t.notify("toggle-secrets: " + err.Error())
		return
	}
	if res.Enabled {
		t.notify("redaction on: " + res.Pane)
		return
	}
	t.notify("redaction off: " + res.Pane)
}

// takeYank writes the clipboard for a yank reply. A pane with no Enter has no
// anchor, so the copy falls back to the visible screen and the toast says so.
func (t *tui) takeYank(m wire.Msg) {
	if !m.OK {
		t.notify(m.Error)
		return
	}
	var res struct {
		Lines  []string `json:"lines"`
		Start  int      `json:"start"`
		Rows   int      `json:"rows"`
		Anchor bool     `json:"anchor"`
	}
	if len(m.Res) > 0 {
		if err := json.Unmarshal(m.Res, &res); err != nil {
			t.notify("yank: " + err.Error())
			return
		}
	}
	if !res.Anchor {
		term := t.vts[t.yankPane]
		if term == nil {
			t.notify("no screen for " + t.yankPane)
			return
		}
		text := screenText(term)
		if t.writeClipboard(text) {
			t.notify(fmt.Sprintf("no Enter yet; copied %d chars from screen", len(text)))
		}
		return
	}
	if res.Start < 0 || res.Start > res.Rows || res.Rows > len(res.Lines) {
		t.notify("yank: reply out of range")
		return
	}
	lines := res.Lines[res.Start:res.Rows]
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	text := strings.Join(lines, "\n")
	t.writeClipboard(text)
	t.notify(fmt.Sprintf("copied %d chars", len(text)))
}

// screenText returns the visible rows joined by a newline, trailing blanks
// trimmed and trailing blank rows dropped.
func screenText(term *vt.Term) string {
	if term == nil {
		return ""
	}
	g := term.Grid()
	_, rows := g.Size()
	lines := make([]string, 0, rows)
	for y := 0; y < rows; y++ {
		lines = append(lines, g.Text(y))
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n")
}
