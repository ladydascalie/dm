package client

import (
	"regexp"
	"strings"

	"dm/internal/browser"
	"dm/internal/layout"
	"dm/internal/vt"
	"dm/internal/wire"
)

// liveToTall is the row offset from the live screen to the tall terminal the
// scrollback is drawn from. The tall terminal ends with the live screen's
// rows, so live row r is tall row r+liveToTall.
func (t *tui) liveToTall(p *wire.PaneInfo) int {
	if t.scrollVT == nil {
		return 0
	}
	_, rows := t.scrollVT.Grid().Size()
	return rows - p.Rect.H
}

// selToScroll moves a live selection onto the tall terminal the scrollback is
// drawn from. It does nothing once the selection is already there.
func (t *tui) selToScroll(p *wire.PaneInfo) {
	s := t.selText
	if s == nil || s.pane != p.ID || s.src != selLive || t.scrollVT == nil {
		return
	}
	off := t.liveToTall(p) * p.Rect.W
	s.anchor += off
	s.focus += off
	s.src = selScroll
}

// selScrollBy scrolls the pane's scrollback while a selection drag is held and
// moves the focus with the rows under the pointer. It reports false when the
// ring has not landed yet.
func (t *tui) selScrollBy(p *wire.PaneInfo, n int) bool {
	s := t.selText
	if s == nil || s.pane != p.ID || t.scroll != p.ID || t.scrollVT == nil {
		return false
	}
	t.selToScroll(p)
	moved := t.scrollDrag(n)
	s.focus -= moved * p.Rect.W
	if moved != 0 {
		s.moved = true
	}
	t.dirty = true
	return true
}

// scrollDrag scrolls the scrollback by n rows and keeps it open at offset 0,
// so a selection stays anchored to the tall terminal until the button comes
// up. It returns the rows the view actually moved.
func (t *tui) scrollDrag(n int) int {
	if t.scrollVT == nil {
		return 0
	}
	before := t.offset
	t.offset += n
	if t.offset < 0 {
		t.offset = 0
	}
	if t.offset > t.maxOff {
		t.offset = t.maxOff
	}
	t.dirty = true
	return t.offset - before
}

// wheelSelect scrolls the pane's scrollback while a selection drag is held.
// The focus moves with the rows under the pointer, so a wheel turn past the
// pane's edge keeps selecting older rows. An alternate-screen pane has no
// scrollback: the focus stays clamped and the toast says why.
func (t *tui) wheelSelect(p *wire.PaneInfo, n int) {
	s := t.selText
	if s == nil {
		return
	}
	if p.Alt {
		t.notify(altScrollRefusal)
		return
	}
	if t.scroll != p.ID {
		t.startScroll(p)
	}
	if !t.selScrollBy(p, n) {
		s.pending += n
	}
}

// urlPattern matches an http or https URL on one row. It stops at whitespace
// or a character that commonly delimits a URL in prose.
var urlPattern = regexp.MustCompile(`https?://[^\s"'<>()\[\]{}]+`)

// rowTextCells reads one row of term as text and records the cell each rune
// was written at. A wide cluster is one rune over two cells, so a rune offset
// alone cannot name the cell the operator points at. Trailing blanks go, and
// the mapping is cut to the text it describes.
func rowTextCells(term *vt.Term, w, row int) (string, []int) {
	if term == nil || w < 1 {
		return "", nil
	}
	g := term.Grid()
	cols, rows := g.Size()
	if row < 0 || row >= rows {
		return "", nil
	}
	var b strings.Builder
	cells := make([]int, 0, w)
	for x := 0; x < w && x < cols; {
		c := g.Cell(x, row)
		content := c.Content
		if content == "" {
			content = " "
		}
		for range content {
			cells = append(cells, x)
		}
		b.WriteString(content)
		next := g.Next(x, row)
		if next <= x {
			next = x + 1
		}
		x = next
	}
	text := strings.TrimRight(b.String(), " ")
	return text, cells[:len([]rune(text))]
}

// openableLink reports whether dm opens link. Only http and https, the schemes
// urlPattern accepts: an app names an OSC 8 target, so a file or a handler
// scheme would hand the opener something dm never shows.
func openableLink(link string) bool {
	l := strings.ToLower(link)
	return strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://")
}

// linkAtRow returns the OSC 8 hyperlink the cell at x carries, and the cell
// range of the run that shares it. An app that prints a link as a label, a
// markdown link for one, leaves the URL only in the hyperlink, so the row text
// never holds it.
func linkAtRow(term *vt.Term, w, row, x int) (string, *selRange) {
	if term == nil || w < 1 || x < 0 || x >= w {
		return "", nil
	}
	g := term.Grid()
	cols, rows := g.Size()
	if row < 0 || row >= rows || x >= cols {
		return "", nil
	}
	link := g.Cell(x, row).Link
	if !openableLink(link) {
		return "", nil
	}
	lo, hi := x, x
	for lo > 0 && g.Cell(lo-1, row).Link == link {
		lo--
	}
	for hi+1 < w && hi+1 < cols && g.Cell(hi+1, row).Link == link {
		hi++
	}
	return link, &selRange{lo: lo, hi: hi}
}

// urlMatchAtRow returns the URL in row of vt whose cell range covers x and the
// cell range itself. The row is read as text and matched against urlPattern. A
// cell that carries no URL in its text falls back to the OSC 8 hyperlink the
// cell names, with the run of cells that shares it. Trailing punctuation the
// pattern allows is not part of the URL, so the click and the underline cover
// the same cells.
func urlMatchAtRow(term *vt.Term, w, row, x int) (string, *selRange) {
	text, cells := rowTextCells(term, w, row)
	for _, loc := range urlPattern.FindAllStringIndex(text, -1) {
		url := strings.TrimRight(text[loc[0]:loc[1]], ".,;:!?")
		if url == "" {
			continue
		}
		runeLo := len([]rune(text[:loc[0]]))
		runeHi := runeLo + len([]rune(url)) - 1
		lo, hi := cells[runeLo], cells[runeHi]
		if x >= lo && x <= hi {
			return url, &selRange{lo: lo, hi: hi}
		}
	}
	return linkAtRow(term, w, row, x)
}

// urlAtRow returns the URL in row of vt whose cell range covers x, or "" when
// none. A click and a hover resolve the same run.
func urlAtRow(term *vt.Term, w, row, x int) string {
	url, span := urlMatchAtRow(term, w, row, x)
	if span == nil {
		// No URL covers the cell, which is the common answer, not a failure.
		return ""
	}
	return url
}

// paneHoverAt resolves the point in pane p to the URL range under it, or nil.
// The range is row-major in the pane's screen-local cells. The live VT is read,
// or the scrollback view when the pane is scrolled.
func (t *tui) paneHoverAt(p *wire.PaneInfo, x, y int) *linkHover {
	if p == nil {
		return nil
	}
	c, ok := cellAt(p, x, y)
	if !ok {
		return nil
	}
	term := t.vts[p.ID]
	row := c.y
	if t.scroll == p.ID && t.scrollVT != nil {
		term = t.scrollVT
		row0, _ := scrollStart(t.scrollVT, p.Rect.H, t.offset)
		row = row0 + c.y
	}
	if term == nil {
		return nil
	}
	_, rng := urlMatchAtRow(term, p.Rect.W, row, c.x)
	if rng == nil {
		return nil
	}
	return &linkHover{
		pane: p.ID, w: p.Rect.W,
		region: selRange{lo: c.y*p.Rect.W + rng.lo, hi: c.y*p.Rect.W + rng.hi},
	}
}

// cellInFloat resolves a screen point to a cell of a float's own screen. The
// float's rect is the screen its terminal answers for, so the point is local to
// it, the way paneMouseIn maps a point into a pane.
func cellInFloat(r layout.Rect, x, y int) (int, int, bool) {
	if x < r.X || x >= r.X+r.W || y < r.Y || y >= r.Y+r.H {
		return 0, 0, false
	}
	return x - r.X, y - r.Y, true
}

// floatHover builds the hover range for the URL under one cell of a float's own
// screen, or nil when no URL is there. The range is row-major over the float's
// width, which is the width its paint underlines in.
func floatHover(term *vt.Term, id string, w, cx, cy int) *linkHover {
	_, rng := urlMatchAtRow(term, w, cy, cx)
	if rng == nil {
		return nil
	}
	return &linkHover{
		pane: id, w: w,
		region: selRange{lo: cy*w + rng.lo, hi: cy*w + rng.hi},
	}
}

// boxHoverAt resolves the point to the URL range under it in the message box
// float, or nil.
func (t *tui) boxHoverAt(x, y int) *linkHover {
	b := t.box
	if b == nil || b.Float == nil || b.Float.VT == nil {
		return nil
	}
	cx, cy, ok := cellInFloat(b.Float.Rect, x, y)
	if !ok {
		return nil
	}
	return floatHover(b.Float.VT, "box", b.Float.Rect.W, cx, cy)
}

// floatHoverAt resolves the point to the URL range under it in the command
// float, or nil.
func (t *tui) floatHoverAt(x, y int) *linkHover {
	f := t.float
	if f == nil || f.float == nil || f.vt == nil {
		return nil
	}
	cx, cy, ok := cellInFloat(f.float.Rect, x, y)
	if !ok {
		return nil
	}
	return floatHover(f.vt, f.id, f.float.Rect.W, cx, cy)
}

// boxURLAt returns the URL under the point in the message box, or "".
func (t *tui) boxURLAt(x, y int) string {
	b := t.box
	if b == nil || b.Float == nil || b.Float.VT == nil {
		return ""
	}
	cx, cy, ok := cellInFloat(b.Float.Rect, x, y)
	if !ok {
		return ""
	}
	return urlAtRow(b.Float.VT, b.Float.Rect.W, cy, cx)
}

// floatURLAt returns the URL under the point in the command float, or "".
func (t *tui) floatURLAt(x, y int) string {
	f := t.float
	if f == nil || f.float == nil || f.vt == nil {
		return ""
	}
	cx, cy, ok := cellInFloat(f.float.Rect, x, y)
	if !ok {
		return ""
	}
	return urlAtRow(f.vt, f.float.Rect.W, cy, cx)
}

// updateLinkHover tracks the URL under the pointer while ctrl is held, so the
// frame can underline it. A pointer off every URL, or a released ctrl, clears
// it. The terminal reports modifiers with mouse events only, so a stationary
// pointer keeps its underline until the next event moves it.
func (t *tui) updateLinkHover(x, y int, ctrl bool) {
	var h *linkHover
	if ctrl {
		switch t.mode {
		case "float":
			h = t.floatHoverAt(x, y)
		case "box":
			h = t.boxHoverAt(x, y)
		case "":
			if p := t.paneAtBox(x, y); p != nil {
				h = t.paneHoverAt(p, x, y)
			}
		}
	}
	if h == nil && t.hover == nil {
		return
	}
	if h != nil && t.hover != nil && *h == *t.hover {
		return
	}
	t.hover = h
	t.dirty = true
}

// hoverFor returns the hover range for the pane or float of id and width w, or
// nil when the hover belongs elsewhere or was measured against another width.
func (t *tui) hoverFor(id string, w int) *selRange {
	h := t.hover
	if h == nil || h.pane != id || h.w != w {
		return nil
	}
	r := h.region
	return &r
}

// urlAt returns the URL under the point in pane p, or "" when none. The live VT
// is read, or the scrollback view when the pane is scrolled.
func (t *tui) urlAt(p *wire.PaneInfo, x, y int) string {
	if p == nil {
		return ""
	}
	c, ok := cellAt(p, x, y)
	if !ok {
		return ""
	}
	term := t.vts[p.ID]
	row := c.y
	if t.scroll == p.ID && t.scrollVT != nil {
		term = t.scrollVT
		row0, _ := scrollStart(t.scrollVT, p.Rect.H, t.offset)
		row = row0 + c.y
	}
	if term == nil {
		return ""
	}
	return urlAtRow(term, p.Rect.W, row, c.x)
}

// linkPress reports whether the event is the ctrl+click gesture every surface
// answers: a ctrl-held left press, never motion, a wheel or a release.
func linkPress(ev mouseEvent) bool {
	return ev.btn&16 != 0 && ev.btn&3 == 0 && ev.btn&32 == 0 && ev.btn&64 == 0 && !ev.release
}

// linkURL returns the URL a ctrl+click at the point takes, or "" when the event
// is not that gesture or no URL stands under it. The mode names the surface
// that owns the pointer, the way updateLinkHover resolves it: the command
// float, the message box, or the panes.
func (t *tui) linkURL(ev mouseEvent, x, y int) string {
	if !linkPress(ev) {
		return ""
	}
	switch t.mode {
	case "float":
		return t.floatURLAt(x, y)
	case "box":
		return t.boxURLAt(x, y)
	}
	p := t.paneAtBox(x, y)
	if p == nil {
		return ""
	}
	if _, ok := cellAt(p, x, y); !ok {
		return ""
	}
	return t.urlAt(p, x, y)
}

// openURL hands one URL to the opener and says what happened. It is the one
// place a link leaves dm: the surfaces only decide which URL a click takes.
func (t *tui) openURL(u string) {
	open := t.openLink
	if open == nil {
		open = browser.Open
	}
	if err := open(u); err != nil {
		t.notify("open: " + err.Error())
		return
	}
	t.notify("opened " + u)
}
