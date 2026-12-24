package pane

import (
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dm/internal/vt"
	"dm/internal/wire"

	"dm/internal/ptyspawn"
)

// paneProc is one pane daemon: it owns the PTY, the VT screen, the status and
// the scroll ring. The session server comes and goes; this process does not.
type paneProc struct {
	id       string
	session  string
	sock     string
	shell    string
	cwd      string // where the shell is now, not where it started; guarded by mu
	title    string // the last scrubbed OSC window title; guarded by mu
	titleRaw string // the last OSC window title a program set; guarded by mu

	// shellMu guards ptmx, cmd and shellReady: the daemon starts the shell only
	// after the server's adopted set arrives, so a serve goroutine can reach the
	// pane before the pty exists. A leaf lock, never held while taking mu.
	// shellReady closes when setShell publishes the pty. It is created lazily
	// because tests build paneProc literals.
	shellMu        sync.Mutex
	ptmx           ptyspawn.Pty
	cmd            *exec.Cmd
	shellReady     chan struct{}
	shellReadyOnce sync.Once

	// adopted closes on the server's first set-secrets push, the signal
	// that the scrub list is in place and the shell may start. adoptOnce
	// closes it once; a later push only updates the values.
	adopted   chan struct{}
	adoptOnce sync.Once

	// conned closes when the first connection is accepted, connDone when
	// that connection ends. The spawn wait reads them: a pane with a live
	// connection waits for the set it carries, a pane nothing dials starts
	// on the grace, and a connection that leaves before its set falls back
	// to the grace.
	conned   chan struct{}
	connDone chan struct{}

	// done stops the background goroutines when Run returns without starting
	// a shell. A pane whose shell never starts has nothing left to serve, and
	// a caller that drives Run in-process must not be left with a reaper that
	// calls os.Exit a socket check later.
	done chan struct{}

	mu   sync.Mutex
	vt   *vt.Term
	ring *scrollRing
	st   wire.Status
	// altFrames is the bounded history of what a program on the alternate
	// screen painted: the line ring holds nothing for it. Guarded by mu.
	altFrames altRing
	// sessionFile and sessionID are the OSC 7502 report: the file the pane's
	// agent writes its structured session to, and the session id. They belong
	// to the running pane and are never persisted, so a restart starts a new
	// one. Guarded by mu.
	sessionFile, sessionID string
	subs                   map[*subConn]bool
	dead                   bool
	// flushTimer places the parser's pending cluster once the pane's output
	// stops, and flushGen makes a timer that a later read superseded a no-op.
	// Both are guarded by mu.
	flushTimer *time.Timer
	flushGen   uint64
	// picTimer holds the pending coalesced screen push for picture
	// subscribers; nil when none is armed. Guarded by mu.
	picTimer *time.Timer
	// rec is the record emitter, nil until a subscriber asks for records, and
	// detached again when the last one goes, so an unwatched pane does no
	// record work at all. recTimer holds the pending coalesced record heartbeat
	// for the cursor and the alternate screen. Both are guarded by mu.
	rec      *Recorder
	recTimer *time.Timer
	mode     vt.Modes
	// fg and bg are the terminal colours this pane answers OSC 10 and OSC 11
	// with. The server sets them from the client's detection; guarded by mu.
	fg, bg string

	// produced counts the bytes the pty has produced, after the pane's filter.
	// anchor is the value of produced when the last Enter was written, so it is
	// a position in the same stream the ring holds. echo is the command text
	// that Enter carried, so a yank can drop the line the shell echoed back.
	// anchorSet is false until an Enter arrives. All are guarded by mu.
	produced  int64
	anchor    int64
	anchorSet bool
	echo      []byte

	// published counts the output frames the pane has forwarded. A bytes frame
	// carries the count after its own forward, and a picture carries the count
	// it was taken at, under mu with the snapshot. The pair is the lane's
	// boundary: a picture carries every frame at or before its count, and no
	// frame after it. Guarded by mu.
	published uint64
	// beforeScreenReply runs after a picture and its count are taken and
	// before the reply is written, the window the marshal leaves open. Tests
	// publish there; nil in production. Set once before the serve loop runs,
	// read-only afterwards.
	beforeScreenReply func()

	// waiter is the pane's one in-flight wait action, nil when none runs. A
	// second wait request is refused until it ends. Guarded by mu.
	waiter *waitReq

	// scrub redacts secret values from the pane's output before it reaches
	// the screen, the ring or a subscriber. The server pushes the values
	// with set-secrets. carry belongs to the pty reader goroutine alone.
	scrub scrubber

	// children samples a pid's foreground children for the wait fallback; nil
	// uses the real /proc read. It is a field, not a package var, so a test's
	// stand-in lives on its own pane and parallel tests share no global.
	// Set once before the serve loop runs; read-only afterwards.
	children func(int) []int

	// Outbound pty writes queue on one dedicated writer goroutine, so a pty
	// nobody reads never blocks the serve loop and the control socket drains
	// at wire speed whatever the foreground job does. queueWrite creates
	// writes the first time it runs. The queue holds at most ptyQueueDepth
	// frames; a write that finds it full is dropped and counted in ptyDropped.
	// The frames a suspended job cannot take are exactly the frames worth
	// dropping: keystrokes pile up behind a job that will never read them,
	// and an unbounded backlog would grow the daemon's heap and delay every
	// later write. ptyDropped is atomic because the writer goroutine and every
	// serve loop touch it without the pane lock.
	writes     chan ptyWrite
	ptyDropped atomic.Int64
	writer     sync.Once

	// subEvicted counts the subscribers evicted for not reading: a queue
	// past its byte bound, or a send that failed or outlived its deadline.
	// Atomic because the subscriber writers and every serve loop touch it
	// without the pane lock.
	subEvicted atomic.Int64
}

// ptyWrite is one queued pty write: the payload bytes and, for a pane write
// action, whether the Enter key follows them as a carriage return.
type ptyWrite struct {
	b     []byte
	enter bool
}

// ptyQueueDepth bounds the pty writer's queue. Keystrokes arrive a frame at
// a time, so a queue this deep never drops on a live terminal; only a pty
// whose reader is gone or suspended can fill it, and there the drops are
// the honest answer.
const ptyQueueDepth = 256

// resolveShell picks the shell a pane runs: the caller's explicit value when
// it gave one, else $SHELL, else /bin/sh. The explicit argument keeps tests
// off $SHELL, which t.Setenv would force serial.
func resolveShell(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if s := os.Getenv("SHELL"); s != "" {
		return s
	}
	return "/bin/sh"
}

// waitReq is one wait action: the connection the frames stream to, the
// request id, the stream position the wait's output starts at and whether the
// shell has integration marks, which decides between the mark and the
// foreground-children completion. done closes when the wait ends or the
// waiter disconnects, which stops the children poll. childSeen and looseStart
// belong to the poll goroutine: the spawner sets them before it starts, and
// childSeen then records that a sample found a foreground child. looseStart
// marks a wait whose mark path a reflow took away, where an empty child
// sample alone ends the wait.
type waitReq struct {
	sc         *subConn
	id         int
	anchor     int64
	mark       bool
	childSeen  bool
	looseStart bool
	done       chan struct{}
}

// echoMax is the longest command text a pane keeps to drop its echo from a
// yank. A longer write is a pasted block, not a command line.
const echoMax = 4096

// The bracketed paste markers. A program that turned bracketed paste on gets
// its pasted block between them and reads it whole. A program that never asked
// would read the markers as keys, so it never sees them.
const (
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

// modeInfo reports the modes the client must respect: alternate screen (no
// terminal scrollback), mouse reporting (the wheel belongs to the app) and
// bracketed paste (a paste arrives framed by the 200~ and 201~ markers).
func modeInfo(m vt.Modes) (alt, mouse, paste bool) {
	return m.AltScreen, m.Mouse != vt.MouseOff, m.BracketedPaste
}

// screenText returns the visible rows joined by a newline, the shape the read
// action has always sent. Trailing blank rows are kept; splitLines trims them.
func screenText(t *vt.Term) string {
	g := t.Grid()
	_, rows := g.Size()
	lines := make([]string, rows)
	for y := 0; y < rows; y++ {
		lines[y] = g.Text(y)
	}
	return strings.Join(lines, "\n")
}

func modeRes(alt, mouse, paste bool) json.RawMessage {
	return jsonRaw(map[string]any{"alt": alt, "mouse": mouse, "paste": paste})
}

// subSendTimeout bounds one write to a subscriber. A subscriber that stops
// reading must not hold a frame, or the broadcasts behind it, forever; the
// bound matches the server's own paneSendTimeout, its client-side twin.
const subSendTimeout = 5 * time.Second

// subQueueBytes bounds what one subscriber may have queued, in bytes. A
// subscriber past the bound is not reading: it is evicted instead of handed a
// backlog, the same bound and answer the server gives its own clients.
const subQueueBytes = 1 << 20

// subConn is one connection the pane streams to. Frames queue on a bounded
// per-connection queue and one writer goroutine owns the socket, so a
// subscriber that stops reading never blocks the serve loop or the pane lock:
// the queue takes the frames until its byte bound, and past the bound, or on
// a write that outlives its deadline, the subscriber is evicted and its conn
// closes. It may reconnect and starts fresh.
type subConn struct {
	p *paneProc
	c net.Conn

	mu     sync.Mutex
	cond   *sync.Cond // wakes the writer; guards the queue with mu
	q      []wire.Msg
	qbytes int
	closed bool
	writer sync.Once

	// pics is true when the client asked for screens instead of bytes: a
	// renderer that paints its own way has no use for the raw stream, so the
	// pane drops the one and coalesces the other. Guarded by the pane's mu.
	pics bool

	// recs is true when the client asked for the record stream instead of
	// bytes: content as ordered lines, not cells at the pty's width. A
	// subscriber has one content mode, so asking for records clears pics and
	// the other way round. Guarded by the pane's mu.
	recs bool

	// sendTimeout bounds one write to the socket; zero uses subSendTimeout.
	// A field, not a package var, so a test's stand-in lives on its own conn.
	sendTimeout time.Duration

	// stamps is true when this subscriber asked for the stage stamp on its
	// bytes frames: it opted in to the measurement. A subscriber that never
	// asked gets the frame it always got, with no stamp key and no clock read
	// on the publish path. Guarded by the pane's mu, like pics and recs.
	stamps bool
}

// send queues one frame and reports whether it went into the queue. A frame
// for a closed or evicted conn returns false. A frame that would push a
// non-empty queue past its byte bound evicts the subscriber instead: the conn
// closes, the writer stops and the caller moves on. A single frame bigger
// than the whole bound still ships on an empty queue, so a full ring replay
// reaches a fresh subscriber under the write deadline.
func (s *subConn) send(m wire.Msg) bool {
	n := msgBytes(m)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	if s.qbytes+n > subQueueBytes && len(s.q) > 0 {
		s.mu.Unlock()
		s.evict()
		return false
	}
	if s.cond == nil {
		s.cond = sync.NewCond(&s.mu)
	}
	s.q = append(s.q, m)
	s.qbytes += n
	s.writer.Do(func() { go s.writeLoop() })
	s.cond.Broadcast()
	s.mu.Unlock()
	return true
}

// popLocked removes the head frame and clears its slot, so a lagging
// subscriber does not pin the buffers of frames it already sent. The caller
// holds s.mu.
func (s *subConn) popLocked() wire.Msg {
	m := s.q[0]
	s.q[0] = wire.Msg{}
	s.q = s.q[1:]
	s.qbytes -= msgBytes(m)
	return m
}

// sendPic queues one screen frame for a picture subscriber and reports whether
// it took it. A picture subscriber is served a snapshot, not a backlog: a
// screen frame still waiting for the socket gives way to the newer one, and a
// frame with anything else queued ahead of it is dropped. A renderer that
// cannot keep up therefore skips screens instead of growing a queue or being
// evicted for them; the next window paints what the pane shows then.
func (s *subConn) sendPic(m wire.Msg) bool {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	if len(s.q) > 0 {
		if len(s.q) != 1 || s.q[0].Type != "screen" {
			s.mu.Unlock()
			return false
		}
		s.qbytes -= msgBytes(s.q[0])
	} else {
		s.q = append(s.q, wire.Msg{})
	}
	s.q[len(s.q)-1] = m
	s.qbytes += msgBytes(m)
	if s.cond == nil {
		s.cond = sync.NewCond(&s.mu)
	}
	s.writer.Do(func() { go s.writeLoop() })
	s.cond.Broadcast()
	s.mu.Unlock()
	return true
}

// writeLoop is the one goroutine that owns a subscriber's socket. It takes
// queued frames in order and writes each under a deadline; a write that fails
// or outlives the deadline evicts the subscriber.
func (s *subConn) writeLoop() {
	for {
		s.mu.Lock()
		for len(s.q) == 0 && !s.closed {
			if s.cond == nil {
				s.cond = sync.NewCond(&s.mu)
			}
			s.cond.Wait()
		}
		closed := s.closed
		var m wire.Msg
		if !closed {
			m = s.popLocked()
		}
		s.mu.Unlock()
		if closed {
			return
		}
		timeout := s.sendTimeout
		if timeout == 0 {
			timeout = subSendTimeout
		}
		_ = s.c.SetWriteDeadline(time.Now().Add(timeout))
		if err := wire.WriteMsg(s.c, m); err != nil {
			s.mu.Lock()
			closed = s.closed
			s.mu.Unlock()
			// The conn closing is also how a shutdown or an eviction from
			// another path ends this write; only a failure on a live conn
			// is an eviction.
			if !closed {
				s.evict()
			}
			return
		}
	}
}

// evict closes the conn and drops the subscriber from the pane. Idempotent:
// the first caller wins. The pane bookkeeping runs off the caller's locks, so
// a broadcast that evicts under the pane lock does not take it again.
func (s *subConn) evict() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	if s.cond != nil {
		s.cond.Broadcast()
	}
	s.q = nil
	s.qbytes = 0
	s.mu.Unlock()
	_ = s.c.Close()
	if s.p == nil {
		return
	}
	go s.p.evictSub(s)
}

// shutdown marks a subscriber gone after its serve loop ended: the writer
// wakes, drops its queue and returns. A disconnect is not an eviction, so it
// counts nothing.
func (s *subConn) shutdown() {
	s.mu.Lock()
	s.closed = true
	if s.cond != nil {
		s.cond.Broadcast()
	}
	s.q = nil
	s.qbytes = 0
	s.mu.Unlock()
	_ = s.c.Close()
}

// msgBytes counts what a frame costs on the wire, near enough to bound it. A
// screen frame carries its payload in VTSnap, so it is marshalled here to
// price it: an unpriced snapshot would queue at 64 bytes against the bound no
// matter how big it sends as.
func msgBytes(m wire.Msg) int {
	n := 64 + len(m.Data) + len(m.Keys) + len(m.Msg) + len(m.Res) + len(m.Rec)
	for _, l := range m.Lines {
		n += len(l) + 1
	}
	if m.VTSnap != nil {
		if b, err := json.Marshal(m.VTSnap); err == nil {
			n += len(b)
		}
	}
	return n
}

// shellProc returns the pty and the shell command, nil before the spawn.
func (p *paneProc) shellProc() (ptyspawn.Pty, *exec.Cmd) {
	p.shellMu.Lock()
	defer p.shellMu.Unlock()
	return p.ptmx, p.cmd
}

// shellReadyLocked returns the startup signal, creating it for tests that build
// a paneProc literal. The caller holds shellMu.
func (p *paneProc) shellReadyLocked() chan struct{} {
	if p.shellReady == nil {
		p.shellReady = make(chan struct{})
	}
	return p.shellReady
}

// signalShellReady wakes a writer waiting for a shell that started or a daemon
// that stopped before one did.
func (p *paneProc) signalShellReady() {
	p.shellMu.Lock()
	defer p.shellMu.Unlock()
	p.shellReadyOnce.Do(func() { close(p.shellReadyLocked()) })
}

// setShell publishes the spawned pty and command to the serve goroutines.
func (p *paneProc) setShell(ptmx ptyspawn.Pty, cmd *exec.Cmd) {
	p.shellMu.Lock()
	defer p.shellMu.Unlock()
	p.ptmx, p.cmd = ptmx, cmd
	p.shellReadyOnce.Do(func() { close(p.shellReadyLocked()) })
}
