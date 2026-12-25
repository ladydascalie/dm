package client

import (
	"time"

	"dm/internal/boxview"
	"dm/internal/layout"
	"dm/internal/rail"
	"dm/internal/vt"
	"dm/internal/wire"
)

func (t *tui) apply(m wire.Msg) {
	// The history cache is filled on demand, and a replay pushed by a layout
	// change can arrive before the first request.
	if t.hist == nil {
		t.hist = map[string][]byte{}
	}
	switch m.Type {
	case "snapshot":
		t.applySnapshotMsg(m)
	case "sizer":
		t.applySizer(m)
	case "screen":
		t.applyScreenFor(m)
		t.dirty = true
	case "replay":
		// The ring is history. It never touches the live VT: the screen above
		// is the picture, and replaying raw bytes would double-apply them.
		applyReplay(t.hist, m.Target, m.Data)
		t.dirty = true
	case "scrub":
		t.applyScrub(m)
	case "bytes":
		t.applyBytes(m)
	case "close":
		// A plain close is a detach by another hand: the client is done. The
		// restart reason says the panes stay and the client is expected back.
		t.quit = true
		t.restart = m.Msg == wire.CloseRestart
	case "exit":
		t.applyExit(m)
	case "resp":
		t.applyResp(m)
	case "box":
		// A post or a clear landed. An open view asks for the log again; a
		// closed one needs nothing.
		if t.box != nil {
			t.boxRequest()
		}
		// Either way the notify branch catches up, so a toast finds the new
		// entries whether or not the log view is open.
		t.notifyCatchUp()
	case "watch":
		// A watch appeared, advanced, unparked or went. An open view asks for
		// the list again, at most once per boxview.WatchInterval.
		if t.box != nil {
			t.boxWatchers(time.Now())
		}
	}
	// A ring that just landed belongs to the scrollback wait it answers, if
	// there is one. The replay case itself only stores the ring.
	if m.Type == "replay" {
		t.noteHist(m.Target)
		t.histArrived(m.Target)
	}
}

// applySnapshotMsg follows a session snapshot: the rail, the terminals and the
// overlays all describe a session that may have moved.
func (t *tui) applySnapshotMsg(m wire.Msg) {
	t.snap = m.Snap
	// The camera runs on the raw rects before anything reads a pane rect: it
	// translates each one by the pan, so the paint, the hit tests and the pane
	// frame keep reading snap.Panes[i].Rect and need no edit.
	t.applyCamera(t.snap)
	// A snapshot may shorten the rail's list or the rail itself, so the scroll
	// offset must not point past the last page.
	t.railOff = rail.ClampOffset(t.snap, t.railOff)
	t.reportState()
	t.snap.WindowLabel = t.km().WindowLabel()
	t.snap.ShelfBottom = t.km().ShelfBottom()
	t.updatePadHover(t.mouseX, t.mouseY)
	t.updateRailHover()
	// The list, the rail and the folds under the open facts box moved.
	t.syncGit()
	// railWant remembers the last expanded width only, so a collapse or a hide
	// does not replace it with the thin width or zero.
	switch {
	case m.Snap.RailWant > layout.CollapsedRail:
		t.railWant = m.Snap.RailWant
	case m.Snap.Rail > layout.CollapsedRail:
		t.railWant = m.Snap.Rail
	case t.railWant <= 0:
		t.railWant = layout.DefaultRail
	}
	t.scrollStillFits()
	t.fitPanes(m.Snap)
	t.dropStaleState(m.Snap)
	t.syncOverlayFloats(m.Snap)
	t.dirty = true
}

// scrollStillFits leaves the scrollback when the pane it shows is gone or has
// changed size.
func (t *tui) scrollStillFits() {
	if t.scroll == "" {
		return
	}
	p := t.paneByID(t.scroll)
	if p == nil {
		t.exitScroll()
		return
	}
	if t.scrollVT == nil {
		return
	}
	if t.scrollAt.W != p.Rect.W || t.scrollAt.H != p.Rect.H {
		t.exitScroll()
	}
}

// fitPanes gives every pane in the snapshot a terminal of its own size and drops
// the terminals of the panes that left.
func (t *tui) fitPanes(snap *wire.Snapshot) {
	for _, p := range snap.Panes {
		if p.Shelf {
			// A shelved pane has no rect, so there is no size to fit here: the
			// shelf float sizes its terminal when it summons it. Its terminal,
			// if it had one before it was shelved, stays as it is and keeps
			// taking the pane's bytes.
			continue
		}
		term := t.vts[p.ID]
		if term != nil {
			c, r := term.Grid().Size()
			if t.sizesPanes() && (c != p.Rect.W || r != p.Rect.H) {
				resizeTerm(term, p.Rect.W, p.Rect.H)
			}
			continue
		}
		t.vts[p.ID] = vt.NewTerm(p.Rect.W, p.Rect.H)
	}
	t.dropGonePanes(snap)
}

// dropGonePanes drops the terminal, the ring and the preview of a pane that is
// no longer in the session.
func (t *tui) dropGonePanes(snap *wire.Snapshot) {
	keep := map[string]bool{}
	for _, p := range snap.Panes {
		keep[p.ID] = true
	}
	for id := range t.vts {
		if !keep[id] {
			delete(t.vts, id)
		}
	}
	// A pane that is gone, or whose id changed, takes its ring with it.
	for id := range t.histMeta {
		if !keep[id] {
			delete(t.hist, id)
			delete(t.histMeta, id)
		}
	}
	t.dropRefitRings(snap)
	// A pane that left the session takes its preview terminal with it.
	if len(t.swVT) == 0 {
		return
	}
	live := make(map[string]bool, len(snap.All))
	for _, p := range snap.All {
		live[p.ID] = true
	}
	for id := range t.swVT {
		if !live[id] {
			delete(t.swVT, id)
		}
	}
}

// dropRefitRings drops the ring of a pane the layout resized, because a ring
// wrapped for the old rect would not line up with the pane.
func (t *tui) dropRefitRings(snap *wire.Snapshot) {
	for _, p := range snap.Panes {
		c, ok := t.histMeta[p.ID]
		if !ok || c.at == p.Rect {
			continue
		}
		delete(t.hist, p.ID)
		delete(t.histMeta, p.ID)
		if t.scroll == p.ID && t.scrollVT == nil {
			t.exitScroll()
		}
	}
}

// dropStaleState clears the selection when the pane it marks has moved or gone.
func (t *tui) dropStaleState(snap *wire.Snapshot) {
	if t.selText == nil {
		return
	}
	p := t.paneByID(t.selText.pane)
	r := t.paneRect(p)
	if p == nil || r.W != t.selText.w || r.H != t.selText.h {
		// The anchor and focus are in the old geometry.
		t.clearSelection()
	}
}

// syncOverlayFloats moves the open overlays and the ask and form floats under a
// snapshot: folds, names and statuses move under them.
func (t *tui) syncOverlayFloats(snap *wire.Snapshot) {
	if t.sw != nil {
		t.sw.Sync(snap)
	}
	if t.float != nil {
		t.syncFloat(snap)
	}
	if t.shelf != nil {
		t.syncShelf(snap)
	}
	if t.box != nil {
		t.box.Sync(snap, t.theme())
		if t.reader != nil {
			t.reader.Sync(boxview.ReaderRect(t.snap, t.box.ListLen()), t.theme())
		}
		t.dirty = true
	}
	if t.keys != nil {
		t.keys.Sync(snap)
		t.dirty = true
	}
	// A question the session lists is session state, so the float follows every
	// snapshot: it opens on the focused pane's ask and closes when the ask is
	// answered or gone.
	t.syncAsk()
	// A form the session lists is session state too, so the float follows the
	// same snapshot. It waits while the ask float owns the keys and opens once
	// that float is gone.
	t.syncForm()
	t.openDeferredFloats()
}

// applySizer follows the server's word on whether this client sizes the panes.
func (t *tui) applySizer(m wire.Msg) {
	// A change to false stops the rect fit; a change to true starts it again,
	// and the next snapshot or screen lands at the rect.
	if m.Sizing == nil {
		return
	}
	t.sizerKnown = true
	t.sizing = *m.Sizing
	t.dirty = true
}

// applyScreenFor paints a pane's screen into its terminal, or into the preview
// terminal when the pane is not in the active window.
func (t *tui) applyScreenFor(m wire.Msg) {
	p := t.paneByID(m.Target)
	if p == nil {
		// A pane outside the active window has no local terminal. The dashboard
		// owns the one its preview paints from.
		t.applyPreviewScreen(m.Target, m.VTSnap)
		return
	}
	if p.Shelf {
		// A shelved pane is drawn by the shelf float at that box's size, not at
		// a rect the snapshot does not carry.
		t.applyShelfScreen(m.Target, m.VTSnap)
		return
	}
	t.applySnapshot(m.Target, p.Rect, m.VTSnap)
}

// applyScrub follows a pane that rewrote its ring and its screen after a
// redaction toggle came back on: what a switch-off reveal drew is gone from the
// pane, and the picture has to follow.
func (t *tui) applyScrub(m wire.Msg) {
	// The snapshot is the repaired screen; the cached ring is dropped, so the
	// next scrollback asks the pane for the scrubbed copy instead of serving
	// the revealed one. A scrollback already open is rebuilt from that fresh
	// ring.
	delete(t.hist, m.Target)
	delete(t.histMeta, m.Target)
	if t.scroll == m.Target {
		if p := t.paneByID(m.Target); p != nil {
			t.scrollVT = nil
			t.requestHistory(p)
		}
	}
	t.applyScreenFor(m)
	t.dirty = true
}

// applyBytes writes a pane's output into its terminal.
func (t *tui) applyBytes(m wire.Msg) {
	// A float's bytes belong to its own terminal, never to a pane's.
	if t.applyFloatBytes(m) {
		return
	}
	if term := t.vts[m.Target]; term != nil {
		before := term.Grid().Scrolls()
		term.Write(m.Data)
		if term.Grid().Scrolls() != before {
			t.dropLiveSelection(m.Target)
		}
		t.noteBytes(m.Target, time.Now())
		t.dirty = true
	}
	// New output moves the ring. A cached replay would be stale, so drop it:
	// the next scrollback entry asks for a fresh snapshot.
	delete(t.hist, m.Target)
	delete(t.histMeta, m.Target)
}

// applyExit handles a float's exit. It never toasts: the live float keeps its
// last screen and says so, and a closed float is already off the screen.
func (t *tui) applyExit(m wire.Msg) {
	if t.float != nil && m.Target == t.float.id {
		t.floatExited()
	}
}

// applyResp routes a reply to the handler that asked for it.
func (t *tui) applyResp(m wire.Msg) {
	switch {
	case m.Action == "yank" && m.ID == t.yankID:
		t.takeYank(m)
	// The toggle reply toasts the state the pane landed on, so an unprotected
	// pane never reads as protected.
	case m.Action == "toggle-secrets" && m.ID == t.toggleID:
		t.takeToggle(m)
	// The float-open reply shows the floating command. A failure toasts and
	// opens nothing.
	case m.Action == "float-open" && m.ID > 0 && m.ID == t.floatID:
		t.takeFloatOpen(m)
	// The web URL box reads the daemon's own answer about its listener. It
	// outranks the plain error toast: a refusal is painted on the box, beside
	// the link it would have shown.
	case m.Action == "web-info" && m.ID > 0 && t.web != nil && m.ID == t.web.id:
		t.takeWebInfo(m)
	// The answer's reply is the daemon's verdict on the float's send. A refusal
	// keeps the float open with the code on it.
	case m.Action == "ask-answer" && m.ID > 0 && m.ID == t.askAnswerID:
		t.takeAskAnswer(m)
	// The form answer's reply is the same verdict for the form float: a refusal
	// keeps it open with the daemon's message on the status row.
	case m.Action == "form-answer" && m.ID > 0 && m.ID == t.formAnswerID:
		t.takeFormAnswer(m)
	case m.ID > 0:
		t.applyReply(m)
	case m.Action == "msg-list":
		t.takeBoxList(m)
	case m.Action == "msg-watchers":
		t.takeBoxWatchers(m)
	case !m.OK:
		if t.floatErrorSwallowed(m.Error) {
			return
		}
		t.notify(m.Error)
	}
}

// applyReply routes a reply whose request named an id.
func (t *tui) applyReply(m wire.Msg) {
	// A read reply the pet screen asked for fills that pane's bubble. The pet
	// screen and the dashboard share one read id space, so a pending pet id is
	// the pet screen's alone and one that is not pending is ignored. A reply
	// after the screen closed is dropped.
	if m.Action == "read" && t.takePetRead(m) {
		return
	}
	// A read reply carries the id its request named. Only the newest read id
	// fills the band: an older one is dropped and a failure stays silent. A
	// screen reply numbers its request in its own space, so it never reaches
	// the band even when the ids collide.
	if m.Action == "read" && t.sw != nil && t.sw.AcceptPreview(m.ID, previewLines(m)) {
		t.dirty = true
	}
	// A notify catch-up asks for the notify/ entries past the cursor. The route
	// map says which read the id belongs to, so a reply never lands in another
	// handler.
	if m.Action == "msg-list" && t.notifyRoute[m.ID] == notifyRouteCatchUp {
		t.takeNotifyList(m)
		delete(t.notifyRoute, m.ID)
	}
	// A clear from the view refetches the log, whatever the count was; the
	// reply itself carries only the number that went.
	if m.Action == "msg-clear" && t.notifyRoute[m.ID] == notifyRouteClear {
		delete(t.notifyRoute, m.ID)
		if t.box != nil {
			t.boxRequest()
		}
	}
}
