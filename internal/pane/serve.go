package pane

import (
	"bytes"
	"net"
	"os"
	"time"

	"dm/internal/wire"
)

// serve reads one connection's frames until the connection ends.
func (p *paneProc) serve(c net.Conn) {
	defer func() { _ = c.Close() }()
	sc := &subConn{p: p, c: c}
	p.mu.Lock()
	p.subs[sc] = true
	p.mu.Unlock()
	defer p.dropSub(sc)
	for {
		m, err := wire.ReadMsg(c)
		if err != nil {
			return
		}
		p.action(sc, m)
	}
}

// dropSub releases a connection that ended. The conn closes here and in
// shutdown, and the writer wakes on either. The waiter going away ends its wait
// and stops its children poll.
func (p *paneProc) dropSub(sc *subConn) {
	sc.shutdown()
	p.mu.Lock()
	delete(p.subs, sc)
	p.releaseRecordsLocked()
	if p.waiter != nil && p.waiter.sc == sc {
		close(p.waiter.done)
		p.waiter = nil
	}
	p.mu.Unlock()
}

// action serves one frame the connection sent. Every action takes the pane lock
// on its own and holds it no longer than the step it guards.
func (p *paneProc) action(sc *subConn, m wire.Msg) {
	switch m.Action {
	case "write":
		p.actionWrite(m)
	case "resize":
		p.actionResize(m)
	case "read":
		p.actionRead(sc, m)
	case wire.ActionAltFrames:
		p.actionAltFrames(sc, m)
	case "screen":
		p.actionScreen(sc)
	case "reflow":
		p.actionReflow(sc, m)
	case "screen-sub":
		p.actionScreenSub(sc, m)
	case "record-sub":
		p.actionRecordSub(sc, m)
	case "yank":
		p.actionYank(sc, m)
	case "replay":
		p.actionReplay(sc, m)
	case "status":
		p.actionStatus(sc, m)
	case "cwd":
		p.actionCwd(sc, m)
	case "term-colours":
		p.actionTermColours(sc, m)
	case "set-history":
		p.actionSetHistory(sc, m)
	case "set-secrets":
		p.actionSetSecrets(sc, m)
	case "toggle-secrets":
		p.actionToggleSecrets(sc, m)
	case "ping":
		_ = sc.send(wire.Msg{Type: "resp", ID: m.ID, OK: true})
	case "wait":
		p.actionWait(sc, m)
	case "kill":
		p.actionKill(sc, m)
	}
}

// actionWrite queues a write on the pty and records the command line it carries,
// so a later yank can drop the echo the shell sends back.
func (p *paneProc) actionWrite(m wire.Msg) {
	p.mu.Lock()
	b := []byte(m.Msg)
	if m.Keys != nil {
		b = m.Keys
	}
	enter := m.Enter
	if m.Paste {
		// A paste is a block, not a command line. A program that asked
		// for bracketed paste gets the markers around it, so its line
		// editor takes the block whole; a program that never asked gets
		// the text alone. A paste never submits, so it never carries an
		// Enter, and it records no anchor and no echo: those belong to
		// the command line a yank copies, and the block was never one.
		if p.vt.Grid().Modes().BracketedPaste {
			b = append(append([]byte(pasteStart), b...), pasteEnd...)
		}
		enter = false
	} else if m.Enter || bytes.ContainsAny(b, "\r\n") {
		// An Enter records the stream position the output after it
		// starts on. The last Enter wins, and the anchor is taken
		// before the write so the output the Enter produces lands
		// after it.
		p.anchor = p.produced
		p.anchorSet = true
		// Keep the text to drop its echo from a later yank, but not a
		// whole pasted block: the pane would hold it until the next
		// Enter, and a bulky echo is not worth a command to match.
		if len(b) <= echoMax {
			p.echo = append(p.echo[:0], b...)
		} else {
			p.echo = p.echo[:0]
		}
	}
	p.mu.Unlock()
	p.queueWrite(b, enter)
}

// actionResize takes a new geometry. A width change re-wraps the screen instead
// of clipping it: the rows join into logical lines and wrap again at the new
// width. Rewrap refuses the alternate screen and an application scroll region,
// and those keep the plain resize. A height change alone has nothing to
// re-wrap, but the grid still takes the new height: the pty takes it, and so
// does the client's terminal.
func (p *paneProc) actionResize(m wire.Msg) {
	if m.Cols < 2 || m.Rows < 2 {
		return
	}
	p.mu.Lock()
	// The anchor is a stream byte offset, so a geometry change only changes how
	// a later yank replays those bytes. It is rebased, not dropped.
	oc, or := p.vt.Grid().Size()
	switch {
	case m.Cols != oc:
		if !p.vt.Grid().Rewrap(m.Cols, m.Rows) {
			p.vt.Grid().Resize(m.Cols, m.Rows)
		}
	case m.Rows != or:
		p.vt.Grid().Resize(m.Cols, m.Rows)
	}
	p.syncRecordsLocked()
	p.mu.Unlock()
	// The grid above took the new size before the shell starts, so a spawn that
	// has not run yet picks it up; the pty only takes a resize once it exists.
	if ptmx, _ := p.shellProc(); ptmx != nil {
		_ = ptmx.Resize(m.Cols, m.Rows)
	}
}

// actionRead answers with the visible screen as text. The alternate screen tells
// a reader that these rows are the grid at the pty's width, not lines it may
// reflow.
func (p *paneProc) actionRead(sc *subConn, m wire.Msg) {
	p.mu.Lock()
	text := screenText(p.vt)
	st := p.st
	title := p.scrub.redactText(p.vt.Title())
	dead := p.dead
	alt, _, _ := modeInfo(p.vt.Grid().Modes())
	p.mu.Unlock()
	lines := splitLines(text)
	_ = sc.send(wire.Msg{
		Type: "resp", ID: m.ID, OK: true, St: &st, Lines: lines,
		Res: jsonRaw(map[string]any{"title": title, "dead": dead, "alt": alt}),
	})
}

// actionScreen answers with the visible grid and the count of frames it covers.
func (p *paneProc) actionScreen(sc *subConn) {
	p.mu.Lock()
	// A cluster the parser still holds was forwarded already, so it
	// belongs on the picture: a receiver may drop every frame the
	// picture's count covers, and a pending cluster would be lost.
	p.vt.Flush()
	snap := p.vt.Snapshot()
	seq := p.published
	alt, mouse, paste := modeInfo(p.vt.Grid().Modes())
	p.mu.Unlock()
	p.screenReplyWindow()
	_ = sc.send(wire.Msg{Type: "screen", Seq: seq, VTSnap: snap, Res: modeRes(alt, mouse, paste)})
}

// actionReflow is the picture handshake after a drag: the rewrap already
// happened in the resize action, so this answers the screen the app painted and
// replays no output.
func (p *paneProc) actionReflow(sc *subConn, m wire.Msg) {
	if m.Cols < 2 || m.Rows < 2 {
		return
	}
	p.mu.Lock()
	// The server asks once per drag gesture, after the last width change, and
	// broadcasts the answer to the clients.
	p.vt.Flush()
	snap := p.vt.Snapshot()
	seq := p.published
	alt, mouse, paste := modeInfo(p.vt.Grid().Modes())
	// A reflow takes the in-flight wait's mark path away: the fallback
	// poll takes over, and there an empty child sample alone ends the
	// wait. Both goroutines hold p.mu around this field. A marked wait
	// started no poll, so the demotion starts one now.
	var demoted *waitReq
	if w := p.waiter; w != nil && !w.looseStart {
		w.looseStart = true
		demoted = w
	}
	p.mu.Unlock()
	if demoted != nil {
		go p.pollWaitChildren(demoted)
	}
	p.screenReplyWindow()
	_ = sc.send(wire.Msg{Type: "screen", Seq: seq, VTSnap: snap, Res: modeRes(alt, mouse, paste)})
}

// actionScreenSub switches a subscriber to pictures: it takes the pane's
// visible screen now, and a coalesced one after every burst of output, so it
// never polls and never meets a backlog. The frames are queued under the lock,
// the way every broadcast is, so the first picture cannot land after a newer
// one.
func (p *paneProc) actionScreenSub(sc *subConn, m wire.Msg) {
	p.mu.Lock()
	// One content mode per subscriber: bytes, pictures or records.
	sc.pics, sc.recs = true, false
	// A cluster the parser still holds belongs on the first picture,
	// so flush it the way the quiet timer would.
	p.vt.Flush()
	snap := p.vt.Snapshot()
	seq := p.published
	alt, mouse, paste := modeInfo(p.vt.Grid().Modes())
	_ = sc.send(wire.Msg{Type: "screen", Seq: seq, VTSnap: snap, Res: modeRes(alt, mouse, paste)})
	_ = sc.send(wire.Msg{Type: "resp", ID: m.ID, OK: true})
	p.mu.Unlock()
}

// actionRecordSub switches a subscriber to the pane's content as records, not
// cells at the pty's width. It mirrors actionScreenSub: this subscriber switches
// to records alone, takes the current content, and the stream follows. The reply
// lands after the content, the way screen-sub's does, so a client that reads the
// reply has the screen.
func (p *paneProc) actionRecordSub(sc *subConn, m wire.Msg) {
	p.mu.Lock()
	// A cluster the parser still holds belongs on the first lines
	// record, so flush it the way the quiet timer would. The flush is
	// settled before this conn counts as a record subscriber, so what
	// it builds reaches the subscribers that already hold a style
	// table and never this one ahead of its own.
	p.vt.Flush()
	sc.pics = false
	p.syncRecordsLocked()
	sc.recs = true
	p.recorderLocked().Subscribe()
	// The subscribe's records are this subscriber's: sending them to
	// the record subscribers already connected would repeat a lines
	// record they hold.
	for _, frame := range p.takeRecordsLocked() {
		_ = sc.send(frame)
	}
	if p.dead {
		_ = sc.send(exitRecord(p.id))
	}
	_ = sc.send(wire.Msg{Type: "resp", ID: m.ID, OK: true})
	p.scheduleRecsLocked()
	p.mu.Unlock()
}

// actionYank answers with the last command's output, replayed outside the lock:
// the pane's pty reader must not wait on a copy of every row in the command's
// output.
func (p *paneProc) actionYank(sc *subConn, m wire.Msg) {
	p.mu.Lock()
	tail, cols, h, ok := p.yankTailLocked()
	p.mu.Unlock()
	var lines []string
	start, rows := 0, 0
	if ok {
		lines, start, rows = yankRows(tail, cols, h)
	}
	_ = sc.send(wire.Msg{Type: "resp", ID: m.ID, OK: true, Res: jsonRaw(map[string]any{
		"lines": lines, "start": start, "rows": rows, "anchor": ok,
	})})
}

// actionReplay answers a ring range with the bytes, the status and the pane's
// metadata. One line names the range the ring holds when the request is outside
// it, and the server forwards it as the action's failure.
func (p *paneProc) actionReplay(sc *subConn, m wire.Msg) {
	p.mu.Lock()
	data, rng, refuse := p.replayLocked(m.Offset)
	st := p.st
	dead := p.dead
	title := p.scrub.redactText(p.vt.Title())
	sessionFile, sessionID := p.sessionFile, p.sessionID
	alt, mouse, paste := modeInfo(p.vt.Grid().Modes())
	p.mu.Unlock()
	if refuse != "" {
		_ = sc.send(wire.Msg{Type: "resp", ID: m.ID, Error: refuse})
		return
	}
	_ = sc.send(wire.Msg{
		Type: "replay", Data: data, St: &st, Range: rng,
		Res: jsonRaw(map[string]any{
			"title": title, "dead": dead, "alt": alt, "mouse": mouse, "paste": paste,
			"sessionFile": sessionFile, "sessionID": sessionID,
		}),
	})
}

// actionStatus answers with the status the pane displays.
func (p *paneProc) actionStatus(sc *subConn, m wire.Msg) {
	p.mu.Lock()
	st := p.st
	p.mu.Unlock()
	_ = sc.send(wire.Msg{Type: "resp", ID: m.ID, OK: true, St: &st})
}

// actionCwd answers with where the shell stands.
func (p *paneProc) actionCwd(sc *subConn, m wire.Msg) {
	p.mu.Lock()
	dir := p.cwd
	p.mu.Unlock()
	_ = sc.send(wire.Msg{Type: "resp", ID: m.ID, OK: true, Cwd: dir})
}

// actionTermColours records the terminal colours the pane answers OSC 10 and
// OSC 11 with. An empty value is a no-op: the server may fan out before it has a
// pair, and a pane keeps the compiled-in default until then.
func (p *paneProc) actionTermColours(sc *subConn, m wire.Msg) {
	p.mu.Lock()
	if m.FG != "" {
		p.fg = m.FG
	}
	if m.BG != "" {
		p.bg = m.BG
	}
	p.mu.Unlock()
	_ = sc.send(wire.Msg{Type: "resp", ID: m.ID, OK: true})
}

// actionSetHistory takes the config's ring budget after a reload. A budget the
// config could not have asked for is refused, so a bad frame cannot grow the
// pane past its limit.
func (p *paneProc) actionSetHistory(sc *subConn, m wire.Msg) {
	if err := historyBudget(m.History); err != nil {
		_ = sc.send(wire.Msg{Type: "resp", ID: m.ID, OK: false, Error: err.Error()})
		return
	}
	p.mu.Lock()
	p.ring.Resize(m.History)
	p.mu.Unlock()
	setPaneMemory(m.History)
	_ = sc.send(wire.Msg{Type: "resp", ID: m.ID, OK: true})
}

// actionSetSecrets installs the values this pane's output must never echo. The
// stage redacts from the next chunk on, and the set is what lets the shell start,
// so the pane's first byte is scrubbed by construction. A later push only
// updates the values.
func (p *paneProc) actionSetSecrets(sc *subConn, m wire.Msg) {
	values, err := secretValues(m.Res)
	if err != nil {
		_ = sc.send(wire.Msg{Type: "resp", ID: m.ID, OK: false, Error: err.Error()})
		return
	}
	// The list lands and the stored status is rescrubbed under one
	// lock: a status reported before this set (the shell can start on
	// the grace with an empty list, or report before its first
	// connection carried one) is stored as it arrived, and the set is
	// what makes that text safe.
	p.setSecrets(values)
	p.adoptOnce.Do(func() { close(p.adopted) })
	_ = sc.send(wire.Msg{Type: "resp", ID: m.ID, OK: true})
}

// actionToggleSecrets flips the operator's redaction switch, a convenience for
// human editing, served from any conn like every other control action: the pane
// socket is not a boundary. An agent attacking the dm socket can flip it, as it
// can already type keys and read panes; the real boundary is the sandboxing work.
//
// Turning it on repaints. The stage redacts bytes as they are published, so the
// output the reveal produced is in the ring and the grid with no bytes left to
// re-run; the pane rewrites both from the same value list and hands the clients
// the repaired screen. The reply carries the resulting state, so the server can
// show it.
func (p *paneProc) actionToggleSecrets(sc *subConn, m wire.Msg) {
	enabled := p.scrub.toggle()
	if enabled {
		p.scrubPaintedLocked()
	}
	res := jsonRaw(map[string]any{"enabled": enabled})
	_ = sc.send(wire.Msg{Type: "resp", ID: m.ID, OK: true, Res: res})
}

// actionWait starts the pane's one in-flight wait. The children sample runs
// before the lock: a /proc read must not stall publishes, and it must be settled
// before the tail reply goes out so the start decision lands with the
// registration it belongs to. A marked pane never uses it.
func (p *paneProc) actionWait(sc *subConn, m wire.Msg) {
	kids := p.childrenAt(p.shellPID())
	p.mu.Lock()
	if p.dead {
		p.mu.Unlock()
		_ = sc.send(waitReply(m.ID, nil, "dead"))
		return
	}
	if p.waiter != nil {
		p.mu.Unlock()
		_ = sc.send(wire.Msg{
			Type: "resp", ID: m.ID, OK: false,
			Error: "a wait is already running",
		})
		return
	}
	// A pane at a prompt has no command to report: its wait belongs to
	// the next command, so it streams from now and answers that
	// command's end. With no mark to read, an empty child sample says
	// the same.
	atPrompt := p.vt.AtPrompt()
	_, marked := p.vt.CommandEnd()
	idle := atPrompt || (!marked && len(kids) == 0)
	// A prompt mark proves shell integration, so the next command's
	// end mark can end the wait even before any D mark arrived.
	marked = marked || atPrompt
	// Otherwise the wait streams from the last command's start: the
	// Enter's anchor, or the stream's current end when none was
	// recorded.
	anchor := p.produced
	if p.anchorSet && !idle {
		anchor = p.anchor
	}
	w := &waitReq{
		sc: sc, id: m.ID, anchor: anchor, mark: marked,
		done: make(chan struct{}),
	}
	p.waiter = w
	tail, cols, h, tailOK := p.yankTailLocked()
	if idle {
		// The bytes between the last Enter and the prompt belong to the
		// command that already returned, not to this wait.
		tail, tailOK = nil, false
	}
	// The tail is rendered and sent under the pane lock, the way
	// broadcasts are: every bytes frame and the final reply on this
	// connection must land after it. Frames the waiter received
	// before it repeat what the tail renders, so a client treats the
	// tail as authoritative and discards those.
	var lines []string
	start, rows := 0, 0
	if tailOK {
		lines, start, rows = yankRows(tail, cols, h)
	}
	_ = sc.send(wire.Msg{
		Type: "resp", ID: m.ID, OK: true,
		Res: jsonRaw(map[string]any{
			"lines": lines, "start": start, "rows": rows, "anchor": tailOK,
		}),
	})
	// A command that already returned has its D mark behind the
	// request and no further publish may come: run the same check
	// every publish runs, right here.
	if s, reply, ok := p.waitEndLocked(); ok {
		p.mu.Unlock()
		_ = s.send(reply)
		return
	}
	p.mu.Unlock()
	if !marked {
		// A markless pane sees a command only through the shell's
		// foreground children, so the poll runs either way: with a
		// child already there it ends when that child leaves, and
		// with none it waits for the command it was asked about to
		// start and then return. The waiter's quiet-idle timeout
		// bounds a pane where nothing ever starts.
		w.childSeen = len(kids) > 0
		go p.pollWaitChildren(w)
	}
}

// actionKill stops the pane and its socket.
func (p *paneProc) actionKill(sc *subConn, m wire.Msg) {
	_ = sc.send(wire.Msg{Type: "resp", ID: m.ID, OK: true})
	p.shutdown()
	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = os.Remove(p.sock)
		os.Exit(0)
	}()
}
