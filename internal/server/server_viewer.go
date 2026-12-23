package server

import (
	"errors"

	"dm/internal/layout"
	"dm/internal/wire"
)

// The viewer role is a subscription, not an attachment. This file holds what
// the role forbids: a viewer reads the session and never sizes it, never moves
// its layout and, without input rights, never changes what a program sees. Each
// refusal is one reply line naming the role and the way out, so a renderer's
// operator reads an answer rather than a silence.

// The one line a viewer reads when its role refuses what it asked for.
const (
	refuseViewerSize = "viewer refused the pane size claim: a viewer does not size the session, " +
		"attach as the sizing client"
	// refuseViewerScreen is the bare resize: the client's own screen, which
	// sizes the session for every other role.
	refuseViewerScreen = "viewer refused the resize: a viewer does not size the session, " +
		"attach as the sizing client"
	refuseViewerKeys = "viewer refused the keys: a read-only viewer may not type, " +
		"attach with input rights"
	refuseViewerInput = "viewer refused the request: a read-only viewer may not send input, " +
		"attach with input rights"
	refuseViewerLayout = "viewer refused the request: a viewer does not change the layout, " +
		"it stays with the sizing client and the CLI"
	// refuseRoleUnknown keeps a mistyped role from becoming a sizing client:
	// an unknown role would otherwise size the session as the empty one does.
	refuseRoleUnknown = "role refused: empty is the sizing client, " + wire.RoleViewer + " is a subscription"
	// refuseRoleChange keeps a conn's role fixed, so a sizing client cannot
	// re-attach as a viewer and hold a claim the role no longer allows.
	refuseRoleChange   = "role refused: the role is fixed for the connection, reconnect to change it"
	refuseRightsChange = "rights refused: the input and control rights are fixed for the connection, reconnect to change them"
)

// viewerReads are the request actions a viewer may run: the reads, the pictures
// and the subscriptions. Reading a session is the whole role, so a viewer keeps
// the operator's read surface.
var viewerReads = map[string]bool{
	"ping": true, "list": true, "ls": true, "layout": true, "web-info": true,
	"read": true, "screen": true, "record-sub": true, "history": true, "yank": true,
	"replay": true, "status": true, "plugin-list": true, "stats": true,
	"list-workspaces": true, "list-panes": true, "pane": true,
	"msg-list": true, "msg-wait": true, "msg-sub": true,
	"msg-watchers": true, "msg-schema": true,
	"secret-list": true, "ask-list": true, "ask-await": true,
	"form-list": true, "form-await": true,
}

// viewerInputs are the request actions that change what a program sees: the
// keys, the typed text, the secret typed into a pane, the focus, and the answer
// to a question. A viewer runs them only when its attach frame gave it input
// rights.
var viewerInputs = map[string]bool{
	"keys": true, "write-to": true, "exec": true, "secret-type": true,
	"focus": true, "focus-dir": true, "next-pane": true, "prev-pane": true,
	"ask-answer": true, "form-answer": true,
}

// viewerControls are the request actions that change the session's topology or
// selection: the multiplexer's own gestures. A viewer runs them only with its
// control right. They are not input: they change the tree every client sees,
// and a split resizes the panes from dm's own layout. A size is not among them
// and never can be.
var viewerControls = map[string]bool{
	"split": true, "split-right": true,
	"close-pane": true, "close-window": true,
	"new-window": true, "new-workspace": true,
	"next-window": true, "prev-window": true, "select-window": true,
	"next-workspace": true, "prev-workspace": true,
	"rename-workspace": true, "zoom-pane": true,
}

// refuseViewer answers a frame the viewer role does not allow: one reply line
// naming the role, and nothing else changes. The caller holds no lock.
func (s *server) refuseViewer(cl *client, m wire.Msg, line string) {
	s.reply(cl, m, nil, errors.New(line))
}

// viewerReqRefused answers a request action the viewer role does not allow and
// reports whether it was refused. The default is refusal: an action no list
// names is not run by a viewer, so a new request action cannot quietly hand one
// the layout or the session's size.
func (s *server) viewerReqRefused(cl *client, m wire.Msg) bool {
	if viewerReads[m.Action] {
		return false
	}
	if viewerInputs[m.Action] {
		if cl.input {
			return false
		}
		s.refuseViewer(cl, m, refuseViewerInput)
		return true
	}
	if viewerControls[m.Action] {
		if cl.control {
			return false
		}
		s.refuseViewer(cl, m, refuseViewerLayout)
		return true
	}
	s.refuseViewer(cl, m, refuseViewerLayout)
	return true
}

// viewerAttachRefused answers an attach frame whose role the server cannot take
// and reports whether it was refused. Only two roles exist, the empty one and
// RoleViewer, and a conn keeps the role its first attach frame gave it.
func (s *server) viewerAttachRefused(cl *client, m wire.Msg) bool {
	if m.Role != "" && m.Role != wire.RoleViewer {
		s.refuseViewer(cl, m, refuseRoleUnknown)
		return true
	}
	if cl.attached && m.Role != cl.role {
		s.refuseViewer(cl, m, refuseRoleChange)
		return true
	}
	if cl.attached && m.Role == wire.RoleViewer && (m.Input != cl.input || m.Control != cl.control) {
		s.refuseViewer(cl, m, refuseRightsChange)
		return true
	}
	return false
}

// Pane coverage

// A viewer's pane lane is per pane and in order: the screen first, then the
// bytes. This section keeps that promise for every pane the session holds, not
// only the active window's, and for a pane created after the subscription
// started. A picture fetch dials the pane, so it never runs under s.mu: a
// wedged pane stalls neither the session nor a broadcast, and a failed fetch
// costs nothing but the next byte's retry.

// screenFetch is one picture fetch in flight for a viewer and a pane. done
// closes once the fetch has queued the screen and the bytes that waited on it.
type screenFetch struct {
	done chan struct{}
	// pc is the pane conn this fetch started under, and gen the daemon
	// generation at that moment. A redial installs a new conn for the same
	// daemon and keeps the generation, so the picture stays valid; an adopt
	// installs a new daemon and bumps it, so the picture is dropped.
	pc  *paneConn
	gen uint64
	// changed reports that the picture moved a pane's alt, mouse or paste
	// mode, so the attach sends a fresh snapshot. It is written under s.mu
	// before done closes.
	changed bool
}

// treePaneIDs walks every workspace and window and lists the panes in layout
// order. The caller holds s.mu, or runs before the server serves.
func (s *server) treePaneIDs() []string {
	var ids []string
	for _, ws := range s.st.Workspaces {
		for _, w := range ws.Windows {
			ids = append(ids, layout.AllPanes(w.Root)...)
		}
	}
	return ids
}

// sessionPaneIDsLocked lists every pane in the session, every workspace and
// every window, in layout order. The shelf is not here: a shelved pane has no
// rect and no window to draw it in. The caller holds s.mu.
func (s *server) sessionPaneIDsLocked() []string {
	return s.treePaneIDs()
}

// subscribeScreens gives a viewer its picture for every id it does not hold
// one for, and waits for the fetches it started, so the burst ends with the
// whole session drawn. The fetches run concurrently and off s.mu. It reports
// whether a picture moved a pane's modes.
func (s *server) subscribeScreens(cl *client, ids []string) (changed bool) {
	s.mu.Lock()
	if cl.recs {
		// This client draws from records, and the picture is the same content
		// in the pane's own width: it wants neither the picture nor the fetch.
		s.mu.Unlock()
		return false
	}
	fetches := make([]*screenFetch, 0, len(ids))
	for _, id := range ids {
		if _, pictured := cl.covered[id]; pictured {
			continue
		}
		fetches = append(fetches, s.ensureScreenLocked(cl, id))
	}
	s.mu.Unlock()
	for _, f := range fetches {
		<-f.done
		s.mu.Lock()
		if f.changed {
			changed = true
		}
		s.mu.Unlock()
	}
	return changed
}

// ensureScreenLocked starts one picture fetch for a viewer and a pane, or
// returns the one already in flight, so every byte that arrives during the
// dial waits on the same picture and costs no extra fetch. The caller holds
// s.mu.
func (s *server) ensureScreenLocked(cl *client, id string) *screenFetch {
	if cl.covered == nil {
		cl.covered = map[string]uint64{}
	}
	if cl.fetching == nil {
		cl.fetching = map[string]*screenFetch{}
	}
	if f := cl.fetching[id]; f != nil {
		return f
	}
	f := &screenFetch{done: make(chan struct{}), pc: s.panes[id], gen: s.paneGen[id]}
	cl.fetching[id] = f
	go s.fetchScreen(cl, id, f)
	return f
}

// fetchScreen asks the pane for its screen without holding s.mu, then hands the
// picture to the viewer in one locked step, so no byte of that pane can pass
// its picture. A fetch that fails leaves the pane unpictured, so the next byte
// for that pane retries it. The caller's frames for a closed viewer go
// nowhere; its writer has already stopped.
func (s *server) fetchScreen(cl *client, id string, f *screenFetch) {
	ps := readPaneScreen(s.st, id)
	s.mu.Lock()
	if cl.fetching[id] == f {
		delete(cl.fetching, id)
	}
	if f.gen != s.paneGen[id] || (f.pc != nil && s.panes[id] == nil) {
		// An adopt installed a new daemon, whose count orders a stream the
		// old picture cannot sort, or the pane has gone. A redial keeps the
		// generation, so a picture read from the same daemon survives it.
		close(f.done)
		s.mu.Unlock()
		return
	}
	f.changed = s.notePaneModesLocked(id, ps)
	if ps.ok {
		s.deliverPictureLocked(cl, wire.Msg{Type: "screen", Target: id, Seq: ps.seq, VTSnap: ps.snap})
	}
	close(f.done)
	s.mu.Unlock()
}

// broadcastBytes hands one pane's output to every client. A sizing client
// takes it as it always has. A viewer takes it only behind a picture that
// provably covers it, and the pane's publish count says which picture that is:
// the pane writes a frame to its VT, then forwards it, and a picture carries
// the count it was taken at under the same lock (internal/pane
// publishLocked, and the screen reply's Seq). So a frame at or before the
// viewer's picture count was written before that picture and is spent; a
// frame after it is live and must be kept, even while the fetch is in flight.
// A frame with no count is unprovable and is kept. The fetch dials off s.mu,
// so a wedged pane stalls neither the session nor the broadcast.
func (s *server) broadcastBytes(m wire.Msg) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Every forwarded byte is counted here, before any client is considered, so
	// the per-pane number is what the pane produced and not what a client took.
	// A frame with nobody attached still counts.
	s.noteProducedLocked(m)
	for cl := range s.clients {
		if cl.recs {
			// A client that asked for records reads its content as records.
			continue
		}
		if cl.role != wire.RoleViewer {
			cl.deliver(m)
			continue
		}
		s.byteToViewerLocked(cl, m)
	}
}

// byteToViewerLocked hands one frame to a viewer, or holds it until the picture
// that sorts it lands. The caller holds s.mu.
func (s *server) byteToViewerLocked(cl *client, m wire.Msg) {
	cover, pictured := cl.covered[m.Target]
	if pictured {
		if m.Seq > 0 && m.Seq <= cover {
			// The picture was taken after the pane wrote this frame, so it
			// already carries it. Delivering it would draw its effect twice.
			return
		}
		cl.noteDeliveredLocked(m.Target, m.Seq)
		cl.deliver(m)
		return
	}
	// No picture yet: hold the frame, whole and in order, and fetch the one
	// picture that will sort it. The frame may be in that picture or after it,
	// and only the picture's count can say which.
	s.bufferByteLocked(cl, m)
	s.ensureScreenLocked(cl, m.Target)
}

// noteDeliveredLocked records the newest byte count the client has been handed,
// so a picture older than its drawn state is refused. The caller holds s.mu.
func (cl *client) noteDeliveredLocked(id string, seq uint64) {
	if seq <= cl.delivered[id] {
		return
	}
	if cl.delivered == nil {
		cl.delivered = map[string]uint64{}
	}
	cl.delivered[id] = seq
}

// bufferByteLocked holds a frame that arrived before its pane's picture,
// within the stream's bound. Past that bound the waited frames go and the
// client owes itself a repair: a viewer is dropped or resynced, never waited
// for, so none of this queues without bound. The repair's pictures carry the
// pane's state at the later moment, so the service continues whole. The caller
// holds s.mu.
func (s *server) bufferByteLocked(cl *client, m wire.Msg) {
	if cl.buffered == nil {
		cl.buffered = map[string][]wire.Msg{}
	}
	cl.buffered[m.Target] = append(cl.buffered[m.Target], m)
	cl.bufferedBytes += len(m.Data)
	if cl.bufferedBytes <= outboundBytes {
		return
	}
	for id, frames := range cl.buffered {
		for _, f := range frames {
			cl.bufferedBytes -= len(f.Data)
		}
		delete(cl.buffered, id)
	}
	cl.mu.Lock()
	cl.armResyncLocked()
	cl.mu.Unlock()
}

// panesOutside returns the ids in all that are not in active, in the order all
// gives them.
func panesOutside(all, active []string) []string {
	seen := make(map[string]bool, len(active))
	for _, id := range active {
		seen[id] = true
	}
	var out []string
	for _, id := range all {
		if !seen[id] {
			out = append(out, id)
		}
	}
	return out
}

// broadcastViewerScreens sends one pane picture to every viewer and to no
// sizing client. A viewer subscribes to the whole session, so a resync pictures
// every pane it holds; the TUI's burst stays the active window's.
//
// Nothing is dialled unless a viewer is attached. A resync runs on every focus,
// split, close, window switch and zoom, and the extra pictures are for a
// subscription: on a TUI-only session every dial and reply would be thrown
// away, at a socket dial per pane outside the active window, per mutation. The
// client set is read under s.mu before the first dial.
func (s *server) broadcastViewerScreens(ids []string) {
	if len(ids) == 0 {
		return
	}
	s.mu.Lock()
	attached := false
	for cl := range s.clients {
		if cl.role == wire.RoleViewer {
			attached = true
			break
		}
	}
	s.mu.Unlock()
	if !attached {
		return
	}
	s.sendScreens(ids, func(m wire.Msg) {
		s.mu.Lock()
		for cl := range s.clients {
			if cl.role == wire.RoleViewer {
				s.deliverPictureLocked(cl, m)
			}
		}
		s.mu.Unlock()
	})
}

// broadcastPictureLocked hands one pane picture to every client. A viewer takes
// it through deliverPictureLocked, so the picture spends the frames it carries
// and a picture older than what the client already drew is refused. The caller
// holds s.mu.
func (s *server) broadcastPictureLocked(m wire.Msg) {
	for cl := range s.clients {
		if cl.role == wire.RoleViewer {
			s.deliverPictureLocked(cl, m)
			continue
		}
		cl.deliver(m)
	}
}

// deliverPictureLocked queues one pane picture to a viewer and settles the
// frames that waited on it: the ones its count covers are spent, the rest
// follow it in order. A picture older than the counts the client already drew
// is refused, because it would repaint an older screen under newer output.
//
// A refusal does not refetch. A picture is not the only carrier of a pane's
// grid: the state lane carries the grid size on every snapshot, so a picture
// that a live frame made stale costs the viewer only the repaint it would have
// duplicated, never its size. A refetch would be refused again by the next
// frame that lands in its reply window, so on a pane under sustained output it
// would dial without bound and the resize would never land.
//
// A zero count is a pane that predates the field, or one that has not forwarded
// a frame yet. Once the client has drawn a counted frame the pane provably
// reports counts, so a zero picture is a real zero and the stale test applies
// to it too. The caller holds s.mu.
func (s *server) deliverPictureLocked(cl *client, m wire.Msg) {
	id := m.Target
	cover, pictured := cl.covered[id]
	counted := m.Seq > 0 || cl.delivered[id] > 0
	if counted && pictured {
		if m.Seq < cover || m.Seq < cl.delivered[id] {
			return
		}
	}
	if !cl.deliver(m) {
		return
	}
	if !pictured || m.Seq > cover {
		if cl.covered == nil {
			cl.covered = map[string]uint64{}
		}
		cl.covered[id] = m.Seq
	}
	s.flushBufferedLocked(cl, id)
}

// flushBufferedLocked hands over the frames that waited on a picture, in order,
// and spends a frame only when the picture's count covers it. The caller holds
// s.mu.
func (s *server) flushBufferedLocked(cl *client, id string) {
	frames := cl.buffered[id]
	if len(frames) == 0 {
		return
	}
	delete(cl.buffered, id)
	cover := cl.covered[id]
	for _, f := range frames {
		cl.bufferedBytes -= len(f.Data)
		if f.Seq > 0 && f.Seq <= cover {
			continue
		}
		cl.noteDeliveredLocked(id, f.Seq)
		cl.deliver(f)
	}
}

// resetPaneSeqLocked forgets every viewer's picture of a pane after the server
// installs a daemon for that id: a fresh process counts its forwards from zero,
// so the counts a viewer holds from the old one no longer order its frames. A
// fetch still in flight is dropped by its generation, and every viewer starts
// one for the new daemon, so a quiet pane is drawn with no byte to trigger it.
// The caller holds s.mu.
func (s *server) resetPaneSeqLocked(id string) {
	for cl := range s.clients {
		if cl.role != wire.RoleViewer {
			continue
		}
		for _, f := range cl.buffered[id] {
			cl.bufferedBytes -= len(f.Data)
		}
		delete(cl.covered, id)
		delete(cl.buffered, id)
		delete(cl.delivered, id)
		delete(cl.fetching, id)
		// The new daemon is quiet until it prints. Fetch its picture now, so
		// the viewer is pictured even when no byte ever comes to trigger it.
		s.ensureScreenLocked(cl, id)
	}
}

// resetScreensLocked drops a viewer's picture set, so a repair re-fetches
// every pane and no byte arrives against a picture the overflow made stale. A
// fetch already in flight still lands: its picture is newer than the reset.
// The caller holds s.mu.
func (cl *client) resetScreensLocked() {
	cl.covered = nil
	cl.buffered = nil
	cl.delivered = nil
	cl.bufferedBytes = 0
}
