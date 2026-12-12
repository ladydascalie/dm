package server

import (
	"encoding/json"
	"fmt"
	"net"
	"time"

	"dm/internal/layout"
	"dm/internal/session"
	"dm/internal/vt"
	"dm/internal/wire"
)

func (s *server) serve(c net.Conn) {
	cl := newClient(c)
	cl.srv = s
	s.mu.Lock()
	// A server a test builds may carry no registry: the first conn makes one,
	// so no constructor has to remember it.
	if s.conns == nil {
		s.conns = map[*client]bool{}
	}
	s.conns[cl] = true
	s.mu.Unlock()
	// Every conn gets its writer at birth, not at its first frame, so a restart
	// can drain a conn that never asked for anything without waiting out the
	// window.
	cl.startWriter()
	registered := false
	defer func() { s.dropConn(cl, c, registered) }()

	for {
		m, err := wire.ReadMsg(c)
		if err != nil {
			return
		}
		if s.serveFrame(cl, m) {
			registered = true
		}
	}
}

// serveFrame applies one frame from cl. The handlers gate by effect, not by
// frame type. It reports whether an attach frame registered the client.
func (s *server) serveFrame(cl *client, m wire.Msg) bool {
	switch m.Type {
	case "attach":
		return s.serveAttach(cl, m)
	case "keys":
		s.serveKeys(cl, m)
	case "resize":
		s.serveResize(cl, m)
	case "req":
		// The request path reaches the same effects the frames above do:
		// keys as a req action, the layout through set-rail, the size
		// through a split. A viewer is gated by effect, not by frame type.
		if cl.role == wire.RoleViewer && s.viewerReqRefused(cl, m) {
			return false
		}
		s.handleReq(cl, m)
	}
	return false
}

// dropConn releases the client's conn, its role and its floats. It is the
// deferred teardown of serve.
func (s *server) dropConn(cl *client, c net.Conn, registered bool) {
	s.mu.Lock()
	delete(s.conns, cl)
	s.mu.Unlock()
	// A client that leaves takes the lane with it, and the last one closes
	// every pane conn the lane held.
	s.releaseRecordClient(cl)
	if registered {
		s.mu.Lock()
		delete(s.clients, cl)
		// The sizing client leaving hands the role to the client that
		// attached last among the rest. With none left nothing sizes the
		// panes, so they fall back to their layout rectangles.
		claimsDropped := s.sizer == cl && len(s.claims) > 0
		sizerChanged := s.setSizerLocked(s.newestClientLocked())
		resized := s.fitToClientsLocked()
		s.mu.Unlock()
		if sizerChanged {
			s.pushSizer()
		}
		if resized || claimsDropped {
			s.syncSizes()
			s.pushSnapshot()
		}
	}
	// A client that goes away takes its floating commands with it: the
	// child is not a pane and nothing else would ever end it.
	s.killClientFloats(cl)
	cl.shutdown()
	_ = c.Close()
}

// serveAttach runs an attach frame. It reports whether the client registered.
func (s *server) serveAttach(cl *client, m wire.Msg) bool {
	// The role is fixed at the first attach frame and only the two
	// roles exist. A second frame that moves it is refused, so a
	// sizing client cannot re-attach as a viewer and hold a claim its
	// role no longer allows.
	if s.viewerAttachRefused(cl, m) {
		return false
	}
	cl.attached = true
	// The stats opt-in is sticky: a second attach frame that carries no res body
	// must not clear a request the first one made, because the conn would then
	// be refused for the rest of its life. Only a frame that asks can set it.
	if statsAsked(m.Res) {
		cl.mu.Lock()
		cl.wantsStats = true
		cl.mu.Unlock()
	}
	s.mu.Lock()
	// The role joins the registry in the same step as the client, so
	// a pane byte that lands between the two never reaches a viewer
	// as if it were the sizing client. attach sets the same values
	// again. role is guarded by c.mu as well, because the stats answer
	// reads it under c.mu: the write takes both locks, s.mu first,
	// the order every other path uses, so a reader holding either one
	// sees a whole value.
	cl.mu.Lock()
	cl.role = m.Role
	cl.mu.Unlock()
	cl.input = m.Role != wire.RoleViewer || m.Input
	cl.control = m.Role != wire.RoleViewer || m.Control
	s.clients[cl] = true
	s.mu.Unlock()
	s.attach(cl, m)
	return true
}

// serveKeys writes one keys frame to its pane, or to the float it names.
func (s *server) serveKeys(cl *client, m wire.Msg) {
	// A read-only viewer may not change what a program sees: keys,
	// mouse reports and pastes all ride this frame, so one refusal
	// covers all three.
	if cl.role == wire.RoleViewer && !cl.input {
		s.refuseViewer(cl, m, refuseViewerKeys)
		return
	}
	// The keys go to the pane the message names: that is the row the
	// dashboard's footer, preview and paste frame describe. An empty
	// target is the pane the active window has focus. A target that
	// names a float takes the keys instead: the client is typing into
	// its own floating command.
	s.mu.Lock()
	id := m.Target
	if id == "" {
		id = s.st.ActiveWindow().Focus
	}
	f := s.floats[id]
	pc := s.panes[id]
	s.mu.Unlock()
	if f != nil {
		_, _ = f.pty.Write(m.Keys)
		return
	}
	if pc == nil {
		s.reply(cl, m, nil, fmt.Errorf("no pane %q", id))
		return
	}
	// A synced window takes the keys in every live pane of it; the
	// off path keeps writing to the one named pane.
	_ = s.sendKeys(id, m.Keys)
}

// serveResize applies one resize frame: a float, a shelved pane, a claimed
// layout pane, or the client's own screen.
func (s *server) serveResize(cl *client, m wire.Msg) {
	// A viewer sizes no pty at all: not the session, not a pane, not
	// a shelved pane and not a float. A named target is a claim, an
	// empty one is the client's own screen.
	if cl.role == wire.RoleViewer {
		if m.Target != "" {
			s.refuseViewer(cl, m, refuseViewerSize)
		} else {
			s.refuseViewer(cl, m, refuseViewerScreen)
		}
		return
	}
	// A float is sized by its own frame and does not change the
	// client's size, so the panes keep the room they had.
	if s.floatFor(m.Target) != nil {
		s.resizeFloat(m.Target, m.Cols, m.Rows)
		return
	}
	// A shelved pane has no rect either: the shelf float names it
	// and this resizes its PTY, leaving the client's own size and the
	// layout alone.
	if s.resizeShelfPane(m.Target, m.Cols, m.Rows) {
		return
	}
	// A target that names a layout pane is that pane's pty size, a
	// claim rather than the client's own screen. A client that is not
	// the sizing client is refused and changes nothing.
	if m.Target != "" {
		s.claimPaneSize(cl, m)
		return
	}
	// A bare resize is the client's own screen, which is how a sizing
	// client sets the session's size. A viewer is refused it, so its
	// screen never moves the session.
	if cl.role == wire.RoleViewer {
		s.refuseViewer(cl, m, refuseViewerScreen)
		return
	}
	s.mu.Lock()
	if m.Cols > 20 && m.Rows > 5 {
		cl.cols, cl.rows = m.Cols, m.Rows
	}
	s.fitToClientsLocked()
	s.mu.Unlock()
	s.syncSizes()
	s.pushSnapshot()
}

func (s *server) attach(cl *client, m wire.Msg) {
	viewer := m.Role == wire.RoleViewer
	s.mu.Lock()
	// The role is fixed for the conn's life, and the input flag is only read
	// for a viewer: a sizing client always has input. role is written under
	// c.mu as well as s.mu, because statsOf reads it under c.mu; see the note
	// in serveAttach.
	cl.mu.Lock()
	cl.role = m.Role
	cl.mu.Unlock()
	cl.input = !viewer || m.Input
	if !viewer && m.Cols > 20 && m.Rows > 5 {
		cl.cols, cl.rows = m.Cols, m.Rows
	}
	s.attachSeq++
	// seq has two readers: the sizing rule under s.mu and the stats answer under
	// c.mu. The write therefore takes both, s.mu first, the order every other
	// path uses, so either reader's lock is a real exclusion against it. The
	// increment stays under s.mu alone, where attachSeq lives and nothing else
	// reads it.
	cl.mu.Lock()
	cl.seq = s.attachSeq
	cl.mu.Unlock()
	// A viewer contributes nothing to the size, so the fit skips it.
	s.fitToClientsLocked()
	// The client that attached last sizes the panes. A new one starts with no
	// claims, so the panes it inherits go back to the layout under it until it
	// claims otherwise. A viewer never wins the role.
	s.setSizerLocked(cl)
	s.mu.Unlock()
	s.pushSizer()
	// A client that overflows later resyncs from a picture instead of a
	// backlog: one snapshot, then one screen per pane.
	cl.setResync(func() { s.resyncClient(cl) })
	cl.pause()
	if !viewer {
		// syncSizes pushes the session's size into every pty. A viewer moves
		// no size, so its attach moves no pty either.
		s.syncSizes()
	}
	s.mu.Lock()
	snap := s.snapshotLocked()
	ids := layout.AllPanes(s.st.ActiveWindow().Root)
	if viewer {
		// A viewer subscribes to the whole session, so its picture covers
		// every pane in every workspace and every window, not the active
		// window's. A quiet pane nobody is looking at still needs one.
		ids = s.sessionPaneIDsLocked()
	}
	s.mu.Unlock()
	cl.deliver(wire.Msg{Type: "snapshot", Snap: snap})
	var changed bool
	if viewer {
		changed = s.subscribeScreens(cl, ids)
	} else {
		changed = s.sendScreens(ids, func(m wire.Msg) { cl.deliver(m) })
	}
	if changed {
		// The pane's alt or mouse mode changed since the snapshot was built.
		// Send a fresh one so the client's pane info is not one event stale.
		s.mu.Lock()
		snap = s.snapshotLocked()
		s.mu.Unlock()
		cl.deliver(wire.Msg{Type: "snapshot", Snap: snap})
	}
	// History is not pushed at attach: the ring is 512 KiB per pane, and a
	// nested client would carry it through the outer pty. The client asks for
	// it with a "replay" request when it wants history. Its alternate-screen
	// and mouse facts came back with sendScreens above, and later mode
	// changes still arrive from the pane.
	cl.resume()
}

// paneScreen is the pane's visible screen as the VT snapshot. It is the
// picture; the ring below is history.
type paneScreen struct {
	snap *vt.Snapshot
	// seq is the pane's publish count when it took the picture, so the server
	// can tell which frames the picture carries.
	seq   uint64
	alt   bool
	mouse bool
	paste bool
	ok    bool
}

// paneScreenRequest dials the pane, sends one request and reads the screen
// reply. A fresh connection is a subscriber, so a busy pane can deliver bytes,
// status or cwd before the screen. Take the screen, not the first frame.
func paneScreenRequest(st *session.State, id string, m wire.Msg) paneScreen {
	var ps paneScreen
	c, err := net.DialTimeout("unix", st.PaneSock(id), time.Second)
	if err != nil {
		return ps
	}
	defer func() { _ = c.Close() }()
	m.ID = 1
	if err := wire.WriteMsg(c, m); err != nil {
		return ps
	}
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		m, err := wire.ReadMsg(c)
		if err != nil {
			return ps
		}
		if m.Type != "screen" {
			continue
		}
		if m.VTSnap == nil {
			return ps
		}
		var extra struct {
			Alt   bool `json:"alt"`
			Mouse bool `json:"mouse"`
			Paste bool `json:"paste"`
		}
		_ = json.Unmarshal(m.Res, &extra)
		ps.snap, ps.seq = m.VTSnap, m.Seq
		ps.alt, ps.mouse, ps.paste = extra.Alt, extra.Mouse, extra.Paste
		ps.ok = true
		return ps
	}
}

// readPaneScreen asks a pane for its visible screen.
func readPaneScreen(st *session.State, id string) paneScreen {
	return paneScreenRequest(st, id, wire.Msg{Type: "req", Action: "screen"})
}

// sendScreens asks each pane for its visible screen and hands it to send. It
// runs after a resize so the pane serialises at its new size.
func (s *server) sendScreens(ids []string, send func(wire.Msg)) (changed bool) {
	for _, id := range ids {
		ps := readPaneScreen(s.st, id)
		if !ps.ok {
			continue
		}
		s.mu.Lock()
		if s.notePaneModesLocked(id, ps) {
			changed = true
		}
		s.mu.Unlock()
		send(wire.Msg{Type: "screen", Target: id, Seq: ps.seq, VTSnap: ps.snap})
	}
	return changed
}

// notePaneModesLocked records the modes a screen carried and reports whether
// they moved, so the caller can send a fresh snapshot. The caller holds s.mu.
func (s *server) notePaneModesLocked(id string, ps paneScreen) (changed bool) {
	pc := s.panes[id]
	if pc == nil {
		return false
	}
	if pc.alt != ps.alt || pc.mouse != ps.mouse || pc.paste != ps.paste {
		changed = true
	}
	pc.alt, pc.mouse, pc.paste = ps.alt, ps.mouse, ps.paste
	return changed
}

func (s *server) broadcastScreens(ids []string) {
	s.sendScreens(ids, func(m wire.Msg) {
		s.mu.Lock()
		s.broadcastPictureLocked(m)
		s.mu.Unlock()
	})
}

// resyncClient rebuilds one client from a picture: a fresh snapshot, then one
// screen per pane through readPaneScreen. The client's writer calls it after an
// overflow drains, so a lagging client never replays a backlog.
func (s *server) resyncClient(cl *client) {
	s.mu.Lock()
	snap := s.snapshotLocked()
	ids := layout.AllPanes(s.st.ActiveWindow().Root)
	viewer := cl.role == wire.RoleViewer
	if viewer {
		ids = s.sessionPaneIDsLocked()
		cl.resetScreensLocked()
	}
	s.mu.Unlock()
	cl.deliver(wire.Msg{Type: "snapshot", Snap: snap})
	if viewer {
		s.subscribeScreens(cl, ids)
		return
	}
	s.sendScreens(ids, func(m wire.Msg) { cl.deliver(m) })
}

type paneReplay struct {
	data []byte
	st   wire.Status
	// rng is the slice of the ring the pane returned, nil for a whole-ring
	// request. err is the pane's refusal, one line naming the range it holds.
	rng   *wire.ReplayRange
	err   string
	title string
	// sessionFile and sessionID are the pane's OSC 7502 report, so a server
	// that adopts a running pane learns the session its agent is writing.
	sessionFile string
	sessionID   string
	alt         bool
	mouse       bool
	paste       bool
	ok          bool
}

func readPaneReplay(st *session.State, id string) paneReplay {
	return readPaneReplayAt(st, id, nil)
}

// readPaneReplayAt asks a pane for its ring from a byte offset. A nil offset
// asks for the whole ring, the reply readPaneReplay has always made.
func readPaneReplayAt(st *session.State, id string, offset *int) paneReplay {
	var rp paneReplay
	c, err := net.DialTimeout("unix", st.PaneSock(id), time.Second)
	if err != nil {
		return rp
	}
	defer func() { _ = c.Close() }()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	req := wire.Msg{Type: "req", Action: "replay", ID: 1, Offset: offset}
	if err := wire.WriteMsg(c, req); err != nil {
		return rp
	}
	// A pane broadcasts bytes, status and cwd while the request is in flight.
	// The replay reply is the only frame this call wants: taking the first
	// frame made a busy pane's ring a fragment.
	for {
		m, err := wire.ReadMsg(c)
		if err != nil {
			return rp
		}
		if m.Type == "resp" {
			// The pane refused the offset. Its line is the answer to the
			// request, and the server forwards it as the action's failure.
			rp.err = m.Error
			return rp
		}
		if m.Type != "replay" {
			continue
		}
		if m.St != nil {
			rp.st = *m.St
		}
		var extra struct {
			Title       string `json:"title"`
			Alt         bool   `json:"alt"`
			Mouse       bool   `json:"mouse"`
			Paste       bool   `json:"paste"`
			SessionFile string `json:"sessionFile"`
			SessionID   string `json:"sessionID"`
		}
		_ = json.Unmarshal(m.Res, &extra)
		rp.data, rp.alt, rp.mouse, rp.paste, rp.ok = m.Data, extra.Alt, extra.Mouse, extra.Paste, true
		rp.rng = m.Range
		rp.title = extra.Title
		rp.sessionFile, rp.sessionID = extra.SessionFile, extra.SessionID
		return rp
	}
}

func paneRequest(st *session.State, id string, m wire.Msg) (wire.Msg, error) {
	var out wire.Msg
	c, err := net.DialTimeout("unix", st.PaneSock(id), time.Second)
	if err != nil {
		return out, err
	}
	defer func() { _ = c.Close() }()
	m.ID = 1
	if err := wire.WriteMsg(c, m); err != nil {
		return out, err
	}
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		got, err := wire.ReadMsg(c)
		if err != nil {
			return out, err
		}
		if got.Type == "resp" || got.Type == "replay" || got.Type == "screen" {
			return got, nil
		}
	}
}

func (s *server) reply(cl *client, m wire.Msg, res any, err error) {
	// The action rides back, so a client can tell the replies it asked for
	// apart from each other. ID stays the request tag it already was.
	out := wire.Msg{Type: "resp", Action: m.Action, ID: m.ID, Res: jsonRaw(res)}
	if err != nil {
		out.Error = err.Error()
	} else {
		out.OK = true
	}
	cl.deliver(out)
}

// sendPicture hands the client one picture and answers the request. A picture
// this client cannot take is the request's failure: a frame over the wire limit
// or a client that is gone answers an error, never a false OK.
func (s *server) sendPicture(cl *client, picture wire.Msg, req wire.Msg, res any) {
	if err := cl.deliverErr(picture); err != nil {
		s.reply(cl, req, nil, fmt.Errorf("%s %s: %w", picture.Type, picture.Target, err))
		return
	}
	s.reply(cl, req, res, nil)
}

func jsonRaw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
