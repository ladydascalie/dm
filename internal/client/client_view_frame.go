package client

import (
	"bytes"

	"dm/internal/layout"
	"dm/internal/panel"
	"dm/internal/rail"
	"dm/internal/switcher"
	"dm/internal/theme"
	"dm/internal/wire"
)

// frame is one picture: every band rendered into its own buffer, plus the
// floats' buffers and the paint each float keeps, in stack order.
type frame struct {
	box, grip, div, railBuf, tabBar, bar, toasts, pal, help, sess, menu, prompt, rename, lsw bytes.Buffer
	// pet is the pet screen's band: a full-screen overlay over the panes.
	pet         bytes.Buffer
	floats      []bytes.Buffer
	floatPaints []*paint
}

// frameBand is one band of the picture and where it writes.
type frameBand struct {
	p       *paint
	buf     *bytes.Buffer
	overlay bool
	force   bool
	write   bool
	// over holds the indices of the earlier bands this one paints over: when one
	// of them rewrites, this band must re-ink the cells it took.
	over []int
}

// frameWrite is the write state of one frame: the rows it must repaint, the rows
// an overlay took or left, the rows each band painted and the rows the body
// holds so far.
type frameWrite struct {
	dirty       map[int]bool
	overlayRows map[int]bool
	painted     [][]int
	written     map[int]bool
}

// renderFrame paints every band of the picture into its own buffer.
func (t *tui) renderFrame(win *wire.Snapshot, th theme.Theme, panes []wire.PaneInfo) *frame {
	f := &frame{}
	for _, p := range panes {
		boxRect := layout.BoxRect(p.Rect, t.pad())
		panel.DrawPaneBoxOnGrid(&f.box, th, boxRect, p.ID == win.Focus, p.Kind, win.Cols, win.Rows)
		panel.DrawPanePaddingOnGrid(&f.box, boxRect, p.Rect, win.Cols, win.Rows)
	}
	drawGrips(&f.grip, th, win)
	// The rail grip paints the same heavy line as a split divider, over the
	// strip its grab zone covers.
	drawDivider(&f.div, th, t.padZone, t.padAxis)
	rail.DrawRail(&f.railBuf, th, win, t.glyphSet(), rail.Paint{
		Off: t.railOff, Hover: t.railHoverRow(), Drop: t.railDrop(),
		Open: t.gitOpen(), OpenPane: t.gitOpenPane(),
	})
	DrawTabBar(&f.tabBar, th, win, tabWidthFor(t.km()))
	badge := t.barBadgeOf(th, t.glyphSet())
	badge.ask = t.barAskOf()
	drawBar(&f.bar, barFrame{snap: win, th: th, set: t.glyphSet(), armed: t.armed, info: t.barInfo(), badge: badge})
	drawToasts(&f.toasts, th, win, t.toasts)
	if t.sw != nil {
		t.swX, t.swY = switcher.DrawSwitcher(switcher.DrawInput{Buf: &f.pal, Theme: th, Sw: t.sw, Snap: win, Terms: t.previewTerms(), Paint: paintPaneFrom, Glyphs: t.glyphSet(), Keys: t.km()})
		t.askPreview()
	}
	if t.cp != nil {
		t.cpX, t.cpY = drawCommandPalette(&f.pal, th, t.cp, win)
	}
	if t.pet != nil {
		drawPet(&f.pet, th, win, t.panNow().Sub(t.pet.openedAt), t.glyphSet(), t.petLines())
	}
	if t.armed {
		drawHelp(&f.help, th, helpModal{
			cols: win.Cols, rows: win.Rows, shadow: t.km().FloatShadow(), hint: helpBoxHint(t.km()),
			keys: t.km().HelpEntries(), notes: t.km().HelpNotes(),
		})
	}
	if t.mode == "sessions" {
		drawSessions(&f.sess, th, sessionsModal{
			cols: win.Cols, rows: win.Rows, sessions: t.sessions, sel: t.sel, current: t.session, km: t.km(),
		})
	}
	if t.mode == "menu" && t.menu != nil {
		drawMenu(&f.menu, th, t.menu)
	}
	if t.mode == "layout" && t.lsw != nil {
		// The palette re-reads the window's panes every frame, so a pane
		// that exits while it is open updates the preview.
		t.lsw.refresh(win)
		drawLayoutSwitcher(&f.lsw, th, win, t.lsw, t.km())
	}
	if t.mode == "rename" {
		drawRename(&f.rename, th, renameModal{
			snap: win, id: t.renameID, draft: t.renameDraft, shadow: t.km().FloatShadow(), km: t.km(),
		}, t.renameKind)
	}
	if t.mode == "search" && t.search != nil {
		drawSearchPrompt(&f.prompt, th, win, t.search.Search.Input)
	}
	t.renderFloats(f, th, win)
	return f
}

// renderFloats draws every float in stack order and drops the paint of a float
// that left the stack.
func (t *tui) renderFloats(f *frame, th theme.Theme, win *wire.Snapshot) {
	shadow := t.km().FloatShadow()
	f.floatPaints = make([]*paint, 0, len(t.floats))
	f.floats = make([]bytes.Buffer, 0, len(t.floats))
	for _, fl := range t.floats {
		if fl.VT != nil {
			fl.Paint = floatVTPaint(fl.VT, t.hoverFor(fl.ID, fl.Rect.W))
		}
		var fb bytes.Buffer
		if shadow {
			panel.PaintShadow(&fb, th, fl.Rect, win.Cols, win.Rows)
		}
		fl.Draw(&fb, th)
		if t.git != nil && fl.ID == gitFloatID {
			// The panel's box pass owns the corner cell, so the grip is painted
			// over it here, in the float's own bytes, so a moved grip repaints
			// with the frame that moved it.
			t.paintGitGrip(&fb, th, fl.Rect)
		}
		f.floats = append(f.floats, fb)
		f.floatPaints = append(f.floatPaints, t.last.floatPaint(fl.ID))
	}
	// A float that left the stack drops its last bytes, so a float that comes
	// back paints whole instead of matching a frame it never wrote. Prune
	// against the live set every frame: a frame that closes one float and
	// opens another keeps the count equal, and a gate on the count would let
	// the closed float's entry survive forever.
	live := make(map[string]bool, len(t.floats))
	for _, fl := range t.floats {
		live[fl.ID] = true
	}
	for id := range t.last.floats {
		if !live[id] {
			delete(t.last.floats, id)
		}
	}
}

// frameBands lists the bands of a frame in paint order.
func (t *tui) frameBands(f *frame, padFreed bool) []frameBand {
	bands := []frameBand{
		{p: &t.last.box, buf: &f.box, force: padFreed},
		{p: &t.last.grip, buf: &f.grip, force: padFreed, over: []int{0}},
		{p: &t.last.rail, buf: &f.railBuf},
		{p: &t.last.tabbar, buf: &f.tabBar},
		{p: &t.last.div, buf: &f.div, over: []int{0, 1}},
		{p: &t.last.bar, buf: &f.bar},
		{p: &t.last.toasts, buf: &f.toasts, overlay: true},
		{p: &t.last.pal, buf: &f.pal, overlay: true},
		{p: &t.last.help, buf: &f.help, overlay: true},
		{p: &t.last.sess, buf: &f.sess, overlay: true},
		{p: &t.last.menu, buf: &f.menu, overlay: true},
		{p: &t.last.prompt, buf: &f.prompt, overlay: true},
		{p: &t.last.lsw, buf: &f.lsw, overlay: true},
		{p: &t.last.pet, buf: &f.pet, overlay: true},
	}
	for i := range f.floats {
		bands = append(bands, frameBand{p: f.floatPaints[i], buf: &f.floats[i], overlay: true})
	}
	// The prompt paints after the floats, not before them: the ask float owns
	// the desk while a question is open, and a prompt for a note or a typed
	// answer sat under it, taking keys nobody could see.
	bands = append(bands, frameBand{p: &t.last.rename, buf: &f.rename, overlay: true})
	return bands
}

// commitBands keeps the bands that changed and collects the rows an overlay
// takes or leaves, so the bands under it re-ink.
func (t *tui) commitBands(bands []frameBand, full bool) *frameWrite {
	w := &frameWrite{
		dirty:       map[int]bool{},
		overlayRows: map[int]bool{},
		painted:     make([][]int, len(bands)),
	}
	for i := range bands {
		b := &bands[i]
		b.write = full || b.force || !bytes.Equal(b.p.buf, b.buf.Bytes())
		if !b.write {
			continue
		}
		old := b.p.rows
		b.p.buf = append(b.p.buf[:0], b.buf.Bytes()...)
		// Every band's rows matter, not only an overlay's: the rows it writes
		// go under a standing overlay, and the rows an overlay takes and leaves
		// belong to the panes again.
		b.p.rows = bandRows(b.p.buf)
		if !b.overlay {
			continue
		}
		if !full {
			for _, y := range old {
				w.dirty[y] = true
				w.overlayRows[y] = true
			}
			for _, y := range b.p.rows {
				w.dirty[y] = true
				w.overlayRows[y] = true
			}
		}
	}
	return w
}

// markDirtyRows fingerprints each pane's content rows and marks the rows that
// moved. The fingerprint covers the cells, the selection on them and the
// scrollback row they come from.
func (t *tui) markDirtyRows(paints []panePaint, full bool, dirty map[int]bool) {
	sigs := make(map[string][]uint64, len(paints))
	for _, pp := range paints {
		sigs[pp.id] = paneRowSigs(pp)
	}
	if !full {
		for _, pp := range paints {
			old := t.rowsig[pp.id]
			for row, s := range sigs[pp.id] {
				if row >= len(old) || old[row] != s {
					dirty[pp.rect.Y+row] = true
				}
			}
		}
	}
	t.rowsig = sigs
}

// inkPaneRows writes one row of every pane that covers a dirty row.
func inkPaneRows(body *bytes.Buffer, win *wire.Snapshot, paints []panePaint, full bool, dirty map[int]bool) {
	for y := 0; y < win.Rows; y++ {
		if !full && !dirty[y] {
			continue
		}
		for _, pp := range paints {
			if y < pp.rect.Y || y >= pp.rect.Y+pp.rect.H {
				continue
			}
			drawPaneRow(body, pp.vt, pp.rect, y-pp.rect.Y, pp.band(), win.Cols)
		}
	}
}

// inkBands writes the changed bands, then puts every overlay back on top of
// every row that another layer wrote this frame.
func inkBands(body *bytes.Buffer, bands []frameBand, w *frameWrite, blank []byte) {
	// The rows already written this frame, by any layer. An overlay is painted
	// last, so one that is older in the paint order goes back on top of every
	// row that a pane row, a freed divider or a band wrote this frame.
	w.written = map[int]bool{}
	for y := range w.dirty {
		w.written[y] = true
	}
	for _, y := range bandRows(blank) {
		w.written[y] = true
	}
	for i := range bands {
		b := &bands[i]
		// An overlay goes back on top of every row another layer wrote this
		// frame. A plain band comes back where an overlay took or left rows
		// under it, or where a band it paints over rewrote: the pane rows and
		// the freed divider re-ink their own cells, so a content change under
		// a band needs no band rewrite.
		if !b.write {
			if b.overlay {
				b.write = rowsHit(b.p.rows, w.written)
			} else {
				b.write = rowsHit(b.p.rows, w.overlayRows)
			}
			if !b.write {
				for _, j := range b.over {
					if rowsOverlap(b.p.rows, w.painted[j]) {
						b.write = true
						break
					}
				}
			}
		}
		if !b.write {
			continue
		}
		body.Write(b.p.buf)
		w.painted[i] = b.p.rows
		for _, y := range b.p.rows {
			w.written[y] = true
		}
	}
}

// frameBytes wraps one frame's body and cursor in the bracket a terminal swaps
// whole. A frame with no stable picture may clear first.
func wrapFrame(body, cur []byte, full bool) []byte {
	var out bytes.Buffer
	out.WriteString(frameOpen)
	out.WriteString("\x1b[?7l")
	if full {
		out.WriteString("\x1b[0m\x1b[2J\x1b[H")
	}
	out.Write(body)
	out.WriteString(string(cur))
	out.WriteString("\x1b[?7h")
	out.WriteString(frameClose)
	return out.Bytes()
}
