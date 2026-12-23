package server

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"dm/internal/keymap"
	"dm/internal/paths"
	"dm/internal/session"
)

func Run(args []string) error {
	name, layoutPath, err := parseRunArgs(args)
	if err != nil {
		return err
	}
	root := paths.StateDir()
	if err := os.MkdirAll(filepath.Join(paths.SessionDirAt(root, name), "panes"), 0o700); err != nil {
		return err
	}
	lock, err := paths.LockSession(root, name)
	if err != nil {
		if errors.Is(err, paths.ErrSessionLocked) {
			return fmt.Errorf("session %q already has a server", name)
		}
		return err
	}
	defer func() { _ = lock.Release() }()

	st, fromDisk, err := loadState(root, name, layoutPath)
	if err != nil {
		return err
	}
	adopt := map[string]bool{}
	if fromDisk {
		for id := range st.Panes {
			adopt[id] = true
		}
	}

	cfg, cfgErr := keymap.LoadDefaultPath(false)
	if cfgErr != nil {
		log.Printf("keymap: %v", cfgErr)
	}
	s := newServer(st, cfg, adopt)
	s.lock = lock
	// A pending settle must not outlive the accept loop. endSession exits the
	// process before this defer runs, so it stops the timer itself.
	defer s.stopReflow()

	// A signal that lands during startup waits for it, so the handler never
	// tears down a half-spawned session.
	started := s.watchSigTerm()
	if s.cols < 20 {
		s.cols = 80
	}
	if s.rows < 5 {
		s.rows = 24
	}

	applyDefaultFold(st, cfg)
	s.seedWindow()
	s.startPanes()
	s.syncSizes()
	// Pin the projects a loaded state already carries before the first save,
	// so a restart hands every client the hues the last run chose.
	s.mu.Lock()
	s.refreshProjectAccentsLocked()
	s.mu.Unlock()
	if err := st.Save(); err != nil {
		return err
	}

	sock := st.ServerSock()
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return err
	}
	_ = os.Chmod(sock, 0o600)
	writePID(filepath.Join(st.SessionDir(), "server.pid"))
	// A session resumed long after it settled drops its stale answers before
	// the first client attaches, then keeps sweeping.
	if _, err := s.reapAsks(time.Now().UTC()); err != nil {
		log.Printf("ask reap: %v", err)
	}
	go s.reapAsksLoop()
	// The web listener starts here, after the socket exists and before any
	// client can ask where it is: a bind failure is remembered for web-info
	// rather than refusing the session its socket.
	s.startWeb(root)
	close(started)

	log.Printf("session %q listening on %s", name, sock)
	return s.serveListener(ln)
}

// parseRunArgs reads the server's own command line.
func parseRunArgs(args []string) (name, layoutPath string, err error) {
	fs := flag.NewFlagSet("__server", flag.ContinueOnError)
	namePtr := fs.String("s", "main", "session name")
	layoutPtr := fs.String("layout", "", "seed a fresh session from this layout file")
	fs.Bool("headless", true, "unused, kept for clarity")
	if err := fs.Parse(args); err != nil {
		return "", "", err
	}
	return *namePtr, *layoutPtr, nil
}

// watchSigTerm closes the returned channel once the server may be torn down.
// SIGTERM ends the server the way a crash would, minus the mess: the listener
// and the clients close, the socket and the pid file go, and the panes keep
// running with intact sockets for the next attach to adopt.
func (s *server) watchSigTerm() chan struct{} {
	started := make(chan struct{})
	sigTerm := make(chan os.Signal, 1)
	signal.Notify(sigTerm, syscall.SIGTERM)
	go func() {
		<-sigTerm
		select {
		case <-started:
		case <-time.After(10 * time.Second):
		}
		s.terminate()
	}()
	return started
}

// startPanes starts or adopts every pane in the state, all workspaces and
// windows.
func (s *server) startPanes() {
	ids := s.treePaneIDs()
	// A shelved pane sits in no tree, so the walk above misses it. Its PTY
	// outlives the server and is the shelf's whole point: adopt it too, or a
	// restart leaves it without a watcher and its exit unnoticed.
	ids = append(ids, s.st.Shelf...)
	for _, id := range ids {
		if err := s.ensurePane(id); err != nil {
			log.Printf("pane %s: %v", id, err)
			continue
		}
		// A pane outlives the server: seed its status and modes from the pane
		// itself, or a restart would show every agent as unknown.
		rp := readPaneReplay(s.st, id)
		if rp.ok {
			s.mu.Lock()
			if pc := s.panes[id]; pc != nil {
				pc.setStatus(rp.st)
				pc.setSession(rp.sessionFile, rp.sessionID)
				pc.title, pc.alt, pc.mouse = rp.title, rp.alt, rp.mouse
			}
			s.mu.Unlock()
		}
		s.watchPane(id)
	}
}

// newServer builds the server over a session's state. Run fills the state from
// the disk; a caller with no disk fills it from memory. Everything the machine
// decides, the lock file, the socket and the signals, stays with the caller.

// applyDefaultFold gives every restored window the config's fold state when the
// config carries an explicit default-fold node. An absent node leaves each
// window's saved fold state alone.
func applyDefaultFold(st *session.State, cfg *keymap.Config) {
	if !cfg.DefaultFoldSet() {
		return
	}
	unfolded := cfg.DefaultFold()
	for _, ws := range st.Workspaces {
		for _, w := range ws.Windows {
			w.Unfolded = unfolded
		}
	}
}
