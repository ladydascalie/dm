package server

import (
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"sort"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"dm/internal/box"
	"dm/internal/keymap"
	"dm/internal/paths"
	"dm/internal/proxy"
	"dm/internal/secrets"
	"dm/internal/session"
	"dm/internal/webui"
	"dm/internal/wire"
)

type paneConn struct {
	id string
	c  net.Conn
	mu sync.Mutex
	// stm guards st and the session pair. The pane reader goroutine writes
	// them with no other lock held, so every read goes through status and
	// session and every write through setStatus and setSession; a torn string
	// read would hand a reply a mismatched header.
	stm sync.Mutex
	st  wire.Status
	// sessionFile and sessionID are the OSC 7502 report: the file the pane's
	// agent writes its structured session to, and the session id. They are
	// guarded by stm with st and never persisted: the session belongs to the
	// running pane, so its exit drops it.
	sessionFile string
	sessionID   string
	title       string
	alt         bool
	mouse       bool
	paste       bool

	// sendTimeout bounds one control-socket write; zero means the package
	// default. A test shortens it to prove a stalled pane fails fast.
	sendTimeout time.Duration

	// degraded marks a conn whose framing tore: a send timed out mid-frame,
	// and a stream socket has no boundary to recover to. Guarded by mu.
	// Permanent for this conn: every send refuses at once, the conn is
	// closed, and the watcher replaces it with a fresh dial to the same
	// daemon.
	degraded bool

	// installedAt is when the watcher adopted this conn, so a redial can
	// tell a conn that never stabilised from one that lived.
	installedAt time.Time
}

// paneStableWindow is how long a conn must live for its redial to count as
// recovered. A conn that dies younger failed to stabilise: a daemon that
// wedges or drops every conn keeps the count climbing, a pane that ran fine
// since the last redial resets it.
const paneStableWindow = 2 * time.Second

// paneWedgeLimit is how many consecutive redials that failed to stabilise a
// pane's watcher tolerates before it declares the daemon wedged and stops.
const paneWedgeLimit = 3

// paneWatch is one pane's watcher bookkeeping, guarded by s.mu.
type paneWatch struct {
	// failed counts the consecutive redials that replaced a conn which was
	// poisoned or died younger than the stable window.
	failed int
	// wedged says the watcher gave up: the daemon keeps the socket but
	// every conn dies or poisons. The pane stays registered; a later
	// secret action or write re-arms the watcher.
	wedged bool
	// watching says a watcher loop is running for this pane, so a re-arm
	// never stacks a second one.
	watching bool
}

// errPaneWedged says the watcher gave up on a wedged daemon: the pane stays
// registered and untouched, the wedge is announced, and an explicit later
// action re-arms the watcher.
var errPaneWedged = errors.New("pane daemon wedged: the watcher stands down")

// errPaneDegraded is the failure every push reports for a poisoned conn, one
// whose framing tore on a timed-out send and which the watcher will replace.
// It names no pane and no value; the caller wraps the pane id around it.
var errPaneDegraded = errors.New("conn degraded: the last send tore the framing")

// paneSendTimeout bounds one write to a pane's control socket. A pane that
// stops reading must not hold a push, or every secret action and pane
// adoption serialised behind it, forever.
const paneSendTimeout = 5 * time.Second

// send writes one frame to the pane's control socket under a write deadline.
// A timeout poisons the conn: a stream socket has no message boundary, so a
// frame torn mid-write cannot be recovered to, and a server-side write
// success after the tear would mean nothing. The conn is degraded for good —
// every later send refuses at once, from any pusher — and the conn closes, so
// the watcher re-dials the same daemon and hands the pane a fresh conn and a
// fresh secret set. The pane stays registered and alive: a transient stall, a
// suspended job backpressuring the pty for one, costs a re-adoption, never
// the pane.
func (p *paneConn) send(m wire.Msg) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.degraded {
		return errPaneDegraded
	}
	timeout := p.sendTimeout
	if timeout == 0 {
		timeout = paneSendTimeout
	}
	if err := p.c.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	err := wire.WriteMsg(p.c, m)
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		p.degraded = true
		_ = p.c.Close()
		return err
	}
	return err
}

// isDegraded reports whether the last send timed out.
func (p *paneConn) isDegraded() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.degraded
}

// status returns a copy of the pane's last reported status.
func (p *paneConn) status() wire.Status {
	p.stm.Lock()
	defer p.stm.Unlock()
	return p.st
}

// setStatus records the pane's last reported status.
func (p *paneConn) setStatus(st wire.Status) {
	p.stm.Lock()
	p.st = st
	p.stm.Unlock()
}

// session returns the pane's last reported session, empty when none reported.
func (p *paneConn) session() (file, id string) {
	p.stm.Lock()
	defer p.stm.Unlock()
	return p.sessionFile, p.sessionID
}

// setSession records the pane's last reported session.
func (p *paneConn) setSession(file, id string) {
	p.stm.Lock()
	p.sessionFile, p.sessionID = file, id
	p.stm.Unlock()
}

// termColours is the terminal colour pair a client detected, in xterm form.
type termColours struct {
	fg, bg string
}

// outboundBytes bounds what one client may have queued of the output stream,
// in bytes. A client past the bound is not reading: it gets a fresh picture
// instead of a backlog.
const outboundBytes = 1 << 20

// controlBytes bounds what one client may have queued of pictures: the
// snapshot, a pane screen, the scrub repaint and the replay ring. The stream
// and the pictures are priced apart on purpose. Pane output is cheap and
// constant, and dropping it costs nothing because the next screen rebuilds it;
// a picture is one bounded thing a client needs to paint or a caller asked for,
// and dropping it to keep room for output is what blanked every client. One
// wire frame fits in this bound, so the biggest picture the wire carries can
// always queue.
const controlBytes = wire.MaxFrame

// errPictureTooBig is the refusal a picture over wire.MaxFrame reports. A frame
// the wire cannot carry is an error for its caller, never a silent drop.
var errPictureTooBig = errors.New("picture exceeds the wire frame limit")

// errClientGone is the refusal a frame gets once the client has shut down.
var errClientGone = errors.New("client is gone")

// reflowSettle is the quiet period after the last width change before the
// server asks the affected panes to reflow. It is a var so a test can shorten
// it.
var reflowSettle = 150 * time.Millisecond

type server struct {
	mu      sync.Mutex
	st      *session.State
	cfg     *keymap.Config
	panes   map[string]*paneConn
	clients map[*client]bool
	// conns is every open connection, attached or not. An RPC client that never
	// sent an attach frame is not in clients, yet a restart still owes it its
	// reply, so the drain reads this set and the broadcast reads clients.
	conns map[*client]bool
	// recClients are the clients on the record lane and recPanes are the record
	// subscriptions the server holds for them, at most one per pane. Both are
	// guarded by mu. Empty recClients is a lane nobody asked for: no conn, and
	// so no emitter in any pane.
	recClients map[*client]bool
	recPanes   map[string]*recConn
	// lock is the session lock this server took at startup, held for the
	// process's whole life. endSession checks it still owns the path before it
	// removes the directory. It is nil only for a server a test builds without
	// Run, which holds no directory of its own.
	lock *paths.SessionLock
	// root is the state tree this server serves, remembered from startWeb so a
	// web restart rebinds the listener over the same session directory.
	root   string
	cols   int
	rows   int
	ln     net.Listener
	ending bool            // session is shutting down; accept errors are expected
	adopt  map[string]bool // panes loaded from disk: a fresh spawn is a restart

	// paneSpawn serialises ensurePane per pane id, so two clients racing on
	// one missing pane spawn one daemon and adopt one socket. The map itself
	// is guarded by mu; each mutex is held across that pane's dial, spawn and
	// adopt.
	paneSpawn map[string]*sync.Mutex

	// floats are the floating command processes, keyed by the client chosen
	// id. They belong to one client and never reach the layout or the
	// snapshot. Guarded by mu.
	floats map[string]*floatProc

	// Git branch labels for the rail, one entry per working directory. The
	// check runs off s.mu and the result arrives with a later snapshot.
	branchMu sync.Mutex
	branches map[string]*branchEntry

	// boxWaiters holds the msg-wait calls blocked right now. Post and clear
	// wake every one; a waiter re-checks under s.mu, so the wakeup is a hint.
	boxWaiters map[*boxWaiter]bool

	// askWaiters holds the ask-await calls blocked right now. An answer and a
	// close wake every one; a waiter re-checks under s.mu, so the wakeup is a
	// hint. Memory only: a restart drops the waiters and the caller retries.
	askWaiters map[*askWaiter]bool

	// formWaiters holds the form-await calls blocked right now, the same shape
	// as askWaiters and woken by the same two events: an answer and a close. A
	// waiter re-checks under s.mu, so the wakeup is a hint. Memory only: a
	// restart drops the waiters and the caller retries.
	formWaiters map[*formWaiter]bool

	// watches is the presence registry: the live reads, keyed by pane and
	// filter. It is memory only. A restart forgets it and the next reads
	// rebuild it, so it never reaches state.json.
	watches map[boxWatchKey]box.Watch

	// zoom is the zoomed pane id, empty when no pane is zoomed. Memory only:
	// a restart shows the splits, so it never reaches state.json.
	zoom string

	// sizer is the client that sizes the layout panes: the one that attached
	// last. claims holds the per-pane sizes it claimed, and a pane without a
	// claim takes its layout rectangle. Both are memory only: a restart drops
	// the claims and the attached client claims again. Guarded by mu.
	sizer     *client
	attachSeq int64
	claims    map[string]paneSize
	// paneGen counts the daemons the server has installed for each pane id. An
	// adopt installs a new daemon, whose publish count starts over, and bumps
	// the generation, so a picture a fetch read from the old daemon is invalid.
	// A redial keeps the same daemon, whose count continues, and leaves the
	// generation alone, so the picture stays valid. Guarded by mu.
	paneGen map[string]uint64

	// secretPush serialises the redaction pushes: collecting the set and
	// sending it are one step, so a push can never interleave between
	// another push's collection and send and land a stale list on a pane.
	// Sends run off s.mu under it, so a slow pane write delays secret
	// pushes, never the server.
	secretPush sync.Mutex

	// secrets holds the fetched secret values, memory only: the registry
	// never reaches the state file, the logs or a reply. secretActive names
	// the secrets whose values are live, secretPrefixes maps a name to the
	// proxy prefix it serves under, and proxy is the loopback listener the
	// first secret use starts. All four are guarded by mu; nil until the
	// first secret action, so a server that never touches secrets pays
	// nothing. fetch is a field so a test can stub the tool call without
	// putting op on PATH; nil means secrets.Fetch.
	secrets        *secrets.Registry
	secretActive   map[string]bool
	secretPrefixes map[string]string
	proxy          *proxy.Proxy
	fetch          func(*session.Secret) (string, error)

	// secretFiles maps one ingested file's absolute path to the value names
	// its lines donated, in sorted order. A re-run of the same mapping
	// replaces exactly the names it donated before, so a line a mapping
	// dropped stops being redacted. Memory only, guarded by mu, nil until
	// the first sync.
	secretFiles map[string][]string

	// secretForeign holds the live values other sessions' servers asked
	// this one to scrub, by source session name. The source session owns
	// its values: it pushes every change and the withdrawal, and this
	// server folds the set into every push its own panes hear. Memory only,
	// like every secret value; guarded by mu, nil until the first cover.
	secretForeign map[string][]string

	// afterActivate runs inside a secret use, between the activation and
	// the reply, so a test can land a revoke in exactly that window. It is
	// a seam, nil in production.
	afterActivate func()

	// paneWatch holds the per-pane watcher bookkeeping: the consecutive
	// failed redials, the wedge mark and the running-watcher flag. Lazy,
	// guarded by mu.
	paneWatch map[string]*paneWatch

	// termColours is the pair a client detected from its own terminal. It is
	// nil until the first client reports, so a server that never saw one
	// spawns panes with the compiled-in defaults.
	termColours *termColours

	// spawn starts a pane daemon. It is a field so a test can capture the
	// command line without starting a process; nil means exec's Start.
	spawn func(*exec.Cmd) error

	// detect reports git labels for a cwd. It is a field so a test can stub
	// git without touching the package global; nil means detectGit.
	detect func(string) gitInfo

	// reflowSettle overrides the package settle when a test shortens it.
	// Zero keeps the default.
	reflowSettle time.Duration

	// exit ends the process. It is a field so a test can stub the shutdown
	// exit without touching the package global; nil means os.Exit.
	exit func(int)

	// statusChangedAt is when each pane's agent state last moved, in unix
	// seconds. It is memory only: a restart has no baseline, and a stale
	// stamp from disk would claim a change nobody saw.
	statusChangedAt map[string]int64

	// titlePushed, titleTimer and titleDirty cap the snapshot a title change
	// alone may push. An animated title names a frame, not news: one push per
	// titlePushEvery, with one trailing push so the last title lands. All three
	// are guarded by mu.
	titlePushed time.Time
	titleTimer  *time.Timer
	titleDirty  bool

	// reflowTimer and reflowWait hold the pending reflow: the timer that fires
	// once the resize goes quiet, and the panes whose width changed. Both are
	// guarded by mu. A drag sends one resize per pointer step, so the set grows
	// and the timer restarts; one settle asks each pane once at its final size.
	reflowTimer *time.Timer
	reflowWait  map[string]bool

	// web, webURL and webErr are the always-on web listener the config's
	// web-auto node asks for: the bound server, the link that carries its
	// token, and the bind failure. All three are guarded by mu. web is nil
	// when the key is off. terminate closes it.
	web    *webui.Server
	webURL string
	webErr error

	// produced is the bytes the server forwarded per pane since the daemon was
	// installed. It is the number the stats action reports, and it is kept here
	// rather than asked of the pane because a dial under mu is the stall the
	// seam exists to expose. Guarded by mu, nil until the first frame.
	produced map[string]int64
	// boxSaves counts the state.json writes the box made, and boxSaveNanos sums
	// the wall time each one held s.mu for. A box post is one full marshal plus
	// one fsync under the global lock, and no other counter in the stats table
	// moves across it, so these two are what lets a stalled frame name the stage
	// it stalled in. Guarded by mu.
	boxSaves     int64
	boxSaveNanos int64
	// framesOut counts every frame any client's writer put on the socket,
	// including conns that since left. Atomic: the writers add to it and the
	// stats action reads it without holding c.mu.
	framesOut atomic.Int64
	// startedAt is when this server began, so the stats answer can say how long
	// the numbers below have been accumulating. Guarded by mu.
	startedAt time.Time
	// readProc fills the process half of a stats answer. It is a seam so a test
	// can make the read slow and prove the answer takes it off s.mu, where a
	// pane forward would wait for it. It runs with no lock held, and nil means
	// the real /proc read. It is set once by a test and never by production.
	readProc func(processStats) processStats
}

func newServer(st *session.State, cfg *keymap.Config, adopt map[string]bool) *server {
	return &server{
		st: st, cfg: cfg, panes: map[string]*paneConn{}, paneSpawn: map[string]*sync.Mutex{}, clients: map[*client]bool{},
		conns:  map[*client]bool{},
		floats: map[string]*floatProc{},
		cols:   st.Cols, rows: st.Rows, adopt: adopt,
		branches: map[string]*branchEntry{}, watches: map[boxWatchKey]box.Watch{},
		statusChangedAt: map[string]int64{}, produced: map[string]int64{},
		startedAt: time.Now(),
	}
}

// serveListener accepts clients until the listener fails. The listener comes
// from the caller, so a machine binds the session's socket and a build with no
// sockets hands over one that lives in memory.
func (s *server) serveListener(ln net.Listener) error {
	// ln joins the struct under s.mu, the mutex every reader of it takes, so a
	// stats answer and a shutdown both see a whole value. It is set once, before
	// the first accept, so the lock costs one uncontended pair here and nothing
	// afterwards.
	s.setListener(ln)
	for {
		c, err := ln.Accept()
		if err != nil {
			s.mu.Lock()
			ending := s.ending
			s.mu.Unlock()
			if ending {
				os.Exit(0)
			}
			return err
		}
		go s.serve(c)
	}
}

// setListener records the listener this server serves on, under s.mu. It is one
// function so production and a test reach the field by the same door, and no
// caller has to remember which mutex guards it.
func (s *server) setListener(ln net.Listener) {
	s.mu.Lock()
	s.ln = ln
	s.mu.Unlock()
}

// reloadConfig re-reads the operator's config file and swaps it in when the
// read succeeds. The server reads the file because it owns the layout padding
// and the fold a new window gets. A failed read keeps the old config, so a bad
// file never changes the picture.
func (s *server) reloadConfig() error {
	cfg, err := keymap.LoadDefaultPath(false)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.cfg = cfg
	ids := make([]string, 0, len(s.st.Panes))
	for id := range s.st.Panes {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	sort.Strings(ids)

	// Hand every pane the new ring budget. A pane that does not answer keeps
	// the budget it was born with and is logged: a dead or wedged pane never
	// fails the reload, so the rest of the config still takes effect.
	budget := cfg.HistoryBytes()
	for _, id := range ids {
		if _, err := paneRequest(s.st, id, wire.Msg{Type: "req", Action: "set-history", History: budget}); err != nil {
			log.Printf("pane %s: set-history: %v", id, err)
		}
	}
	return nil
}

// applyDefaultFold gives every restored window the config's fold state when the
// config carries an explicit default-fold node. An absent node leaves each
// window's saved fold state alone.

// saveBoxLocked writes state.json and records what the write cost. The caller
// holds s.mu. A save is a marshal of the whole session, a temp file write, an
// fsync and a rename, so it is the one operation in this server whose cost grows
// with the session and is paid under the global lock. The two counters turn that
// into a number the stats answer can name, and they cost one pair of clock reads:
// no file, no marshal, nothing but arithmetic under a lock the caller already
// holds. Only the box path calls this, so boxSaves means the box.
func (s *server) saveBoxLocked() error {
	start := time.Now()
	err := s.st.Save()
	s.boxSaves++
	s.boxSaveNanos += time.Since(start).Nanoseconds()
	return err
}

func (s *server) broadcastLocked(m wire.Msg) {
	for c := range s.clients {
		c.deliver(m)
	}
}

// connGone reports whether the peer has closed its side of a unix socket. The
// peek leaves the frame stream untouched: a frame waiting to be read is not a
// close, and a socket that is not a unix socket never reports gone.
func connGone(c net.Conn) bool {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return false
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return true
	}
	gone := false
	err = raw.Control(func(fd uintptr) {
		var b [1]byte
		n, _, rerr := syscall.Recvfrom(int(fd), b[:], syscall.MSG_PEEK|syscall.MSG_DONTWAIT)
		switch {
		case rerr == syscall.EAGAIN || rerr == syscall.EWOULDBLOCK || rerr == syscall.EINTR:
			// Nothing to read and no hangup: keep waiting.
		case rerr != nil:
			gone = true
		default:
			gone = n == 0
		}
	})
	return gone || err != nil
}

func writePID(path string) {
	_ = os.WriteFile(path, fmt.Appendf(nil, "%d\n", os.Getpid()), 0o600)
}
