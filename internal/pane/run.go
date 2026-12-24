package pane

import (
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"dm/internal/paths"
	"dm/internal/pidsig"
	"dm/internal/vt"
	"dm/internal/wire"

	"dm/internal/ptyspawn"
)

// Run starts one pane daemon and serves it until its listener fails.
func Run(args []string) error {
	o, err := parsePaneArgs(args)
	if err != nil {
		return err
	}
	shell := resolveShell(o.shell)
	if o.cwd == "" {
		o.cwd, _ = os.Getwd()
	}
	setPaneMemory(o.history)
	p := newPaneProc(o, shell)
	ln, own, err := p.listen()
	if err != nil {
		return err
	}
	go p.reapOrphans(own)
	p.handleSignals()
	// The shell starts only after the server adopts the pane and pushes the
	// value list, so a pane's first bytes are scrubbed by construction. The
	// first connection is the server's, and the wait runs beside the accept
	// loop: a pane nothing dials still starts its shell on the grace.
	errc := p.acceptLoop(ln)
	p.awaitAdopt(adoptDeadline)
	if err := p.startShell(o); err != nil {
		// Nothing can serve this pane. Stop the accept loop and the reaper
		// before the error leaves Run.
		_ = ln.Close()
		p.signalShellReady()
		close(p.done)
		return err
	}
	return <-errc
}

// setPaneMemory bounds the heap a pane may use to its ring plus the headroom.
// The budget's headroom makes the GC return a burst's pages instead of keeping
// them. GOGC stays at its default: lowering it raised the idle figure.
func setPaneMemory(history int) {
	debug.SetMemoryLimit(int64(history) + memHeadroom)
}

// newPaneProc builds a pane's daemon state before it opens a socket or a pty.
func newPaneProc(o *paneOpts, shell string) *paneProc {
	return &paneProc{
		id: o.id, session: o.session, sock: paths.PaneSock(o.session, o.id),
		shell: shell, cwd: o.cwd,
		vt:   vt.NewTerm(o.cols, o.rows),
		ring: NewRing(o.history),
		subs: map[*subConn]bool{},
		st:   wire.Status{State: "unknown"},
		fg:   o.fg, bg: o.bg,

		adopted:  make(chan struct{}),
		conned:   make(chan struct{}),
		connDone: make(chan struct{}),
		done:     make(chan struct{}),
	}
}

// listen binds the pane's socket and reports the listener and the file it
// names, so the reaper can tell a replaced socket from its own.
func (p *paneProc) listen() (net.Listener, os.FileInfo, error) {
	if err := os.MkdirAll(paths.SessionDir(p.session)+"/panes", 0o700); err != nil {
		return nil, nil, err
	}
	_ = os.Remove(p.sock)
	ln, err := net.Listen("unix", p.sock)
	if err != nil {
		return nil, nil, err
	}
	_ = os.Chmod(p.sock, 0o600)
	writePID(p.sock + ".pid")
	own, err := os.Stat(p.sock)
	if err != nil {
		return nil, nil, err
	}
	return ln, own, nil
}

// handleSignals stops the pane on SIGTERM.
func (p *paneProc) handleSignals() {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM)
	go func() {
		<-sig
		p.shutdown()
		os.Exit(0)
	}()
}

// acceptLoop serves every connection the listener takes, and reports the
// listener's failure. The first connection is the one the spawn wait watches: it
// is the server's, and its set is what the shell waits for. A later connection
// is an attach or a wait and has no say.
func (p *paneProc) acceptLoop(ln net.Listener) <-chan error {
	errc := make(chan error, 1)
	go func() {
		first := true
		for {
			c, err := ln.Accept()
			if err != nil {
				errc <- err
				return
			}
			lead := first
			first = false
			if lead {
				close(p.conned)
			}
			go func() {
				p.serve(c)
				if lead {
					close(p.connDone)
				}
			}()
		}
	}()
	return errc
}

// spawnGrace bounds the wait for the server's adopted set when no connection
// has ever been accepted. It is the pane-without-a-server case: a daemon that
// nothing dials still starts its shell, so dm's pane works when the server is
// gone and a bare `__pane` run works at all.
const spawnGrace = 250 * time.Millisecond

// adoptDeadline bounds the wait for a live connection's set. It is not a
// schedule, it is a backstop: a connection that is up, says nothing and never
// closes cannot hold the shell for ever. The server's adopt push is held across
// a sibling cover, and each cover request is bounded by coverRoundtripTimeout
// (2s) in the server, so the backstop sits well past a slow adopt and never on
// the path of one.
const adoptDeadline = 30 * time.Second

// awaitAdopt waits for the adopted set. The two waits are different cases: a
// pane nothing dials gets the grace, and a pane with a connection gets the set
// that connection carries. The daemon cannot tell a slow adopter from an
// absent one by time alone, which is why the grace is not applied while a
// connection is up: the server pushes the set on every adopt, empty list
// included, so a live server always resolves the wait. The deadline only
// bounds a connection that never sends and never closes.
func (p *paneProc) awaitAdopt(deadline time.Duration) {
	grace := time.NewTimer(spawnGrace)
	defer grace.Stop()
	select {
	case <-p.adopted:
		return
	case <-grace.C:
		return
	case <-p.conned:
		grace.Stop()
	}
	// A connection exists: the server's set is on its way, and the shell waits
	// for it, however long the push is held.
	backstop := time.NewTimer(deadline)
	defer backstop.Stop()
	select {
	case <-p.adopted:
		return
	case <-backstop.C:
		return
	case <-p.connDone:
	}
	// The connection left before its set, so nothing is adopting this pane:
	// the case is the no-connection one, and the grace applies.
	grace.Reset(spawnGrace)
	select {
	case <-p.adopted:
	case <-grace.C:
	case <-backstop.C:
	}
}

// startShell starts the pane's shell and the goroutines that serve it. It
// runs once, after the adopted set is in place, so the first chunk the pty
// produces is already scrubbed: a command that prints a value the instant it
// runs never reaches the screen or the ring unredacted.
func (p *paneProc) startShell(o *paneOpts) error {
	cmd := paneCmd(o)
	cols, rows := p.vt.Grid().Size()
	ptmx, err := ptyspawn.Start(cmd, cols, rows)
	if err != nil {
		return fmt.Errorf("start shell: %w", err)
	}
	p.setShell(ptmx, cmd)
	go p.readLoop()
	go p.watchShell()
	go func() {
		_ = cmd.Wait()
		p.shutdown()
		time.Sleep(2 * time.Second) // let attached clients read the exit
		_ = os.Remove(p.sock)
		os.Exit(0)
	}()
	return nil
}

// sockEvery is how often a pane checks that its socket still names this
// listener. The server removes a pane's socket when it drops the pane; a
// daemon that outlives that is unreachable and its shell would leak.
const sockEvery = 5 * time.Second

// reapOrphans stops the daemon when its socket path is gone or names another
// file. A stat error other than ENOENT is transient and only retried: an
// intact path with no client attached is the normal state while the server
// restarts, and the pane must survive it.
func (p *paneProc) reapOrphans(own os.FileInfo) {
	for {
		select {
		case <-time.After(sockEvery):
		case <-p.done:
			return
		}
		info, err := os.Stat(p.sock)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				p.reap("socket removed")
			}
			continue
		}
		if !os.SameFile(own, info) {
			p.reap("socket replaced")
		}
	}
}

// reap kills the shell's process group and exits. The shell is a session
// leader, so its process group id is its pid, and the group takes any child
// with it.
func (p *paneProc) reap(reason string) {
	log.Printf("pane %s: %s, stopping", p.id, reason)
	if _, cmd := p.shellProc(); cmd != nil && cmd.Process != nil {
		_ = pidsig.SignalGroup(cmd.Process.Pid, syscall.SIGKILL)
	}
	os.Exit(0)
}
