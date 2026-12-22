//go:build unix

package dev

import (
	"errors"
	"fmt"
	"syscall"
	"time"

	"dm/internal/pidsig"
)

// stopSignals maps a signal name in its SIG form to the signal a tree gets. The
// declaration normalises the name, so a name outside this table is a mistake
// the caller reads back, never a signal dm sends.
var stopSignals = map[string]syscall.Signal{
	"SIGTERM": syscall.SIGTERM,
	"SIGINT":  syscall.SIGINT,
	"SIGHUP":  syscall.SIGHUP,
	"SIGQUIT": syscall.SIGQUIT,
	"SIGKILL": syscall.SIGKILL,
}

// stopPoll is how often Stop looks for a tree that is gone.
const stopPoll = 50 * time.Millisecond

// Stop ends the process tree rooted at pid: it sends the named signal to every
// pid in the tree, waits grace, then kills what still answers. A pid that is
// already gone is skipped, so a tree that died on its own is stopped without an
// error.
//
// Only the tree of the recorded pid is signalled: the run's own descendants,
// never a pid the registry did not name.
func Stop(pid int, signal string, grace time.Duration) error {
	sig, ok := stopSignals[signal]
	if !ok {
		return fmt.Errorf("dev: %q is not a signal dm sends", signal)
	}
	if pid <= 0 {
		return fmt.Errorf("dev: no pid to stop")
	}
	signalTree(pid, sig)
	deadline := time.Now().Add(grace)
	for time.Now().Before(deadline) {
		if !alivePids(treePids(procRoot, pid)) {
			return nil
		}
		time.Sleep(stopPoll)
	}
	for _, p := range treePids(procRoot, pid) {
		_ = pidsig.Signal(p, syscall.SIGKILL)
	}
	return nil
}

// signalTree sends sig to pid and each of its descendants, and returns the pids
// it reached. A vanished pid is skipped, not an error: the tree was already
// ending.
func signalTree(pid int, sig syscall.Signal) []int {
	var reached []int
	for _, p := range treePids(procRoot, pid) {
		if err := pidsig.Signal(p, sig); err == nil || !errors.Is(err, syscall.ESRCH) {
			reached = append(reached, p)
		}
	}
	return reached
}

// alivePids reports whether any of pids still answers a null signal.
func alivePids(pids []int) bool {
	for _, p := range pids {
		if pidsig.Alive(p) {
			return true
		}
	}
	return false
}
