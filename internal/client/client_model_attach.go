package client

import (
	"fmt"
	"time"

	"dm/internal/keymap"
	"dm/internal/layout"
	"dm/internal/paths"
	"dm/internal/rail"
	"dm/internal/theme"
	"dm/internal/transport"
	"dm/internal/vt"
	"dm/internal/wire"
)

// attachConn is one attached session over a connection already in hand.
func attachConn(c *transport.Conn, h Harness, pace *pacer) (string, error) {
	sink := &frameSink{w: h.Out}
	t := attachTUI(c, h, sink)
	defer closeSwitcher(t)

	done := make(chan struct{})
	defer close(done)
	msgs := readMsgs(c, done)

	if err := t.conn.Send(wire.Msg{Type: "attach", Cols: t.cols, Rows: t.rows}); err != nil {
		return "", err
	}

	ticker := time.NewTicker(pace.interval())
	defer ticker.Stop()
	tickEvery := pace.interval()

	for {
		select {
		case b, ok := <-h.Keys:
			if !ok {
				return "", nil
			}
			t.inbuf = append(t.inbuf, b...)
			t.processInput()
			t.wake(time.Now(), pace, sink)
		case m, ok := <-msgs:
			if !ok {
				return "", nil
			}
			if err := t.applyStream(m); err != nil {
				return "", err
			}
			t.wake(time.Now(), pace, sink)
		case <-h.Winch:
			t.followSize(h, sink, pace)
		case <-ticker.C:
			t.tick(time.Now(), pace, sink)
		}
		// Re-arm the ticker whenever the pacer's interval moved: the idle
		// decay lengthens it, a wake floors it. One re-arm per change, so a
		// message stream does not keep pushing the tick out.
		if every, ok := pace.rearm(tickEvery); ok {
			ticker.Reset(every)
			tickEvery = every
		}
		if t.quit {
			if t.restart {
				return "", errServerRestart
			}
			return "", nil
		}
		if t.switchTo != "" {
			return t.switchTo, nil
		}
	}
}

// attachTUI builds the client for one attached session.
func attachTUI(c *transport.Conn, h Harness, sink *frameSink) *tui {
	t := &tui{
		session: h.Session, conn: c, vts: map[string]*vt.Term{},
		hist: map[string][]byte{}, onEvent: h.OnEvent, clipboard: h.Clipboard,
	}
	// The sink counts a frame's bytes so the pacer can tell whether the frame
	// said anything.
	t.out = sink
	// The keymap is loaded once for the whole session. A harness that supplies
	// one owns it: a page has no filesystem, so there is no path to read and no
	// load error to toast. Otherwise a missing file is written with the defaults
	// first; a load error is toasted and the built-in defaults carry the
	// session.
	cfg := h.Keymap
	if cfg == nil {
		var err error
		cfg, err = keymap.LoadDefaultPath(true)
		if err != nil {
			t.configFailed()
		}
		// A client that reads the config also has the state tree, so the
		// choices the operator saved last run are read once, here, for the
		// whole session. A harness that supplies the keymap has no files to
		// read, so a page reads and writes nothing.
		t.prefsPath = paths.PrefsPath()
		t.prefs = loadPrefs(t.prefsPath)
	} else {
		// Nothing on disk owns the keymap, so a reload has nothing to re-read.
		t.keymapSeam = true
	}
	t.keymap = cfg
	t.announceUpdate(h.Notice)
	t.readOnly = h.ReadOnly
	t.histRows = cfg.HistoryLines()
	t.glyphs = rail.ResolveGlyphs(cfg.GlyphSet())
	th := cfg.Theme()
	t.th = &th
	t.cols, t.rows = h.Size()
	return t
}

// readMsgs reads the wire stream into a channel until the connection ends or
// the session is done.
func readMsgs(c *transport.Conn, done chan struct{}) <-chan wire.Msg {
	msgs := make(chan wire.Msg, 256)
	go func() {
		for {
			m, err := wire.ReadMsg(c)
			if err != nil {
				close(msgs)
				return
			}
			select {
			case msgs <- m:
			case <-done:
				return
			}
		}
	}()
	return msgs
}

// applyStream applies one message from the wire. The stream carries a version,
// and a client refuses one it does not know instead of painting a shape it
// cannot read. Zero is version 1: a snapshot built before the field existed.
func (t *tui) applyStream(m wire.Msg) error {
	if m.Type == "snapshot" && m.Snap != nil && !wire.StreamVersionOK(m.Snap.Version) {
		return fmt.Errorf("stream version %d: this client speaks %d", m.Snap.Version, wire.StreamVersion)
	}
	t.apply(m)
	return nil
}

// followSize sends the terminal's new size and repaints when the winch reports
// one.
func (t *tui) followSize(h Harness, sink *frameSink, pace *pacer) {
	cols, rows := h.Size()
	if cols == t.cols && rows == t.rows {
		return
	}
	t.cols, t.rows = cols, rows
	_ = t.conn.Send(wire.Msg{Type: "resize", Cols: cols, Rows: rows})
	t.dirty = true
	t.wake(time.Now(), pace, sink)
}

// applySnapshot restores a pane's visible state from the pane daemon's
// snapshot. The snapshot carries its own size, and it can be the size the pane
// had before the layout's resize reached it: syncSizes sends the resize and
// asks for the screen without waiting, so the two race. Restore at the
// snapshot's size and, for the sizing client, reflow to the rect, which is what
// the old ANSI replay did. Refusing a mismatch leaves the pane blank until the
// program redraws.
//
// A client that is not sizing the panes keeps the snapshot's own size: the
// sizing client claimed it, and a rect that is larger is just a larger box to
// paint the pane's grid into.
func (t *tui) applySnapshot(id string, r layout.Rect, snap *vt.Snapshot) bool {
	if r.W < 1 || r.H < 1 || snap == nil {
		return false
	}
	term := t.vts[id]
	if term == nil {
		term = vt.NewTerm(snap.Cols, snap.Rows)
	}
	if err := term.Restore(snap); err != nil {
		return false
	}
	if c, rows := term.Grid().Size(); t.sizesPanes() && (c != r.W || rows != r.H) {
		resizeTerm(term, r.W, r.H)
	}
	t.vts[id] = term
	return true
}

// sizesPanes reports whether this client fits each pane's terminal to its
// layout rect. It is true until the server says otherwise, so a wire peer that
// predates the sizer frame, and the golden scenes, keep the cell fit.
func (t *tui) sizesPanes() bool {
	return !t.sizerKnown || t.sizing
}

// glyphSet is the glyph vocabulary the chrome draws with, resolved once. Auto
// picks Nerd Font glyphs when the font is present and Unicode otherwise.
func (t *tui) glyphSet() theme.GlyphSet {
	if t.glyphs == theme.GlyphAuto {
		t.glyphs = rail.ResolveGlyphs(theme.GlyphAuto)
	}
	return t.glyphs
}

// noteBytes records when a pane last received output, so flushIdle can tell a
// quiet pane from a busy one.
func (t *tui) noteBytes(id string, now time.Time) {
	if t.lastByte == nil {
		t.lastByte = map[string]time.Time{}
	}
	t.lastByte[id] = now
}

// flushIdle places each quiet terminal's pending grapheme cluster and reports
// whether it placed any. A terminal is quiet when a full tick has passed with
// no bytes, so a stream never flushes mid-cluster. A float's terminal is one of
// them: it is not in vts, so it is matched by its own id.
func (t *tui) flushIdle(now time.Time) bool {
	placed := false
	for id, at := range t.lastByte {
		if now.Sub(at) < idleFlush {
			continue
		}
		delete(t.lastByte, id)
		if t.float != nil && t.float.id == id {
			t.float.vt.Flush()
			placed = true
			continue
		}
		term := t.vts[id]
		if term == nil {
			continue
		}
		term.Flush()
		placed = true
	}
	return placed
}

// applyReplay replaces a pane's history ring only.
func applyReplay(hist map[string][]byte, id string, data []byte) {
	hist[id] = append([]byte(nil), data...)
}

func (t *tui) paneByID(id string) *wire.PaneInfo {
	if t.snap == nil {
		return nil
	}
	for i := range t.snap.Panes {
		if t.snap.Panes[i].ID == id {
			return &t.snap.Panes[i]
		}
	}
	return nil
}

// resizeTerm resizes a pane terminal the way the pane daemon does, so the
// client's grid keeps the picture the pane has: a width change rewraps the
// primary screen, and anything Rewrap refuses (the alternate screen, a grid
// with a set scroll margin) falls back to Resize. A rows-only change is a
// Resize. A full-screen scroll region moves with the grid: the VT's Resize
// clamps it to the old edge, which would leave a resized pane wrapping at its
// previous width.
func resizeTerm(term *vt.Term, cols, rows int) {
	g := term.Grid()
	oc, or := g.Size()
	r := g.ScrollRegion()
	if cols != oc && g.Rewrap(cols, rows) {
		return
	}
	g.Resize(cols, rows)
	if r.Top == 0 && r.Bottom == or-1 && r.Left == 0 && r.Right == oc-1 {
		g.SetScrollRegion(vt.ScrollRegion{Top: 0, Bottom: rows - 1, Left: 0, Right: cols - 1})
	}
}
