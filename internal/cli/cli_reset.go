package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"dm/internal/paths"
	"dm/internal/transport"
	"dm/internal/wire"
)

// runReset discards sessions for a full restart: it stops each server, reaps
// every pane and its shell, and removes the session directory. Without
// --force it prints the plan and refuses, because the discard is final.
func runReset(c *cmdFlags) error {
	names := []string{c.session}
	if c.all {
		sessions, err := transport.ListSessions()
		if err != nil {
			return err
		}
		names = names[:0]
		for _, s := range sessions {
			names = append(names, s.Name)
		}
	}
	if len(names) == 0 {
		fmt.Println("nothing to reset")
		return nil
	}
	if !c.force {
		for _, name := range names {
			fmt.Printf("would reset %s\n", name)
		}
		return fmt.Errorf("reset discards the session and its panes; pass --force")
	}
	failed := 0
	for _, name := range names {
		if err := transport.ResetSession(name); err != nil {
			fmt.Printf("error resetting %s: %v\n", name, err)
			failed++
			continue
		}
		fmt.Printf("reset %s\n", name)
	}
	if failed > 0 {
		return fmt.Errorf("%d session(s) not reset", failed)
	}
	return nil
}

// runPurge removes dead sessions whose server and panes are gone. A session
// that still answers on its socket, holds its session lock, or whose server or
// a pane process is alive, is left alone and reported. Every removal takes the
// lock first, so a purge can never delete a live session's directory.
func runPurge(c *cmdFlags) error {
	sessions, err := transport.ListSessions()
	if err != nil {
		return err
	}
	purged := 0
	for _, s := range sessions {
		if s.Live {
			continue
		}
		dir := paths.SessionDirAt(c.root, s.Name)
		if c.dry {
			// A held lock is the one truth a dry run can read without changing
			// the tree: the probe never creates the lock file.
			held, err := paths.SessionLockHeld(c.root, s.Name)
			if err != nil {
				fmt.Printf("error purging %s: %v\n", s.Name, err)
				continue
			}
			if held {
				fmt.Printf("skip %s: session lock held\n", s.Name)
				continue
			}
		}
		// Pid files are a hint. The lock is the decision: a held lock means a
		// live server owns the directory, whatever the pid files say.
		if pidAlive(filepath.Join(dir, "server.pid")) {
			fmt.Printf("skip %s: server pid alive\n", s.Name)
			continue
		}
		if pidAliveAny(filepath.Join(dir, "panes")) {
			fmt.Printf("skip %s: live panes\n", s.Name)
			continue
		}
		if c.dry {
			fmt.Printf("would purge %s\n", s.Name)
			purged++
			continue
		}
		if err := transport.RemoveSessionAt(c.root, s.Name); err != nil {
			if errors.Is(err, paths.ErrSessionLocked) {
				fmt.Printf("skip %s: session lock held\n", s.Name)
				continue
			}
			fmt.Printf("error purging %s: %v\n", s.Name, err)
			continue
		}
		fmt.Printf("purged %s\n", s.Name)
		purged++
	}
	if purged == 0 {
		fmt.Println("nothing to purge")
	}
	return nil
}

// readPID reads one pid file. A missing or malformed file is an error, and so
// is a value above math.MaxInt32: the kernel reads a pid as a 32-bit signed
// int, so 4294967295 would wrap to -1 and define every process this user owns.
func readPID(path string) (int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 || pid > math.MaxInt32 {
		return 0, fmt.Errorf("%s: %q is not a pid", path, strings.TrimSpace(string(b)))
	}
	return pid, nil
}

// pidAlive reports whether a pid file names a running process. A missing or
// malformed file is not alive.
func pidAlive(path string) bool {
	pid, err := readPID(path)
	if err != nil {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return p.Signal(syscall.Signal(0)) == nil
}

// pidAliveAny reports whether any pane pid file under dir names a running
// process.
func pidAliveAny(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sock.pid") && pidAlive(filepath.Join(dir, e.Name())) {
			return true
		}
	}
	return false
}

// snapshotOf asks a live session for its pane tree.
func snapshotOf(session string) (*wire.Snapshot, error) {
	m, err := transport.RPC(session, wire.Msg{Action: "list"})
	if err != nil {
		return nil, err
	}
	if !m.OK {
		return nil, fmt.Errorf("%s", m.Error)
	}
	var res struct {
		Snapshot *wire.Snapshot `json:"snapshot"`
	}
	if err := json.Unmarshal(m.Res, &res); err != nil {
		return nil, err
	}
	if res.Snapshot == nil {
		return nil, fmt.Errorf("no snapshot")
	}
	return res.Snapshot, nil
}
