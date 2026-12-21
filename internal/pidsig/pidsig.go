// Package pidsig is the one door every signal goes through.
//
// A pid that is not a positive number is refused before any syscall runs.
// kill(-1, sig) signals every process the caller may signal, which for a
// desktop user is the whole session, and kill(0, sig) signals every process in
// the caller's own process group. Both therefore never reach the syscall.
//
// SignalGroup exists so a caller sends to a group without forming the negative
// pid itself: kill(-pid) written by hand is one sign flip from kill(-1).
package pidsig

import (
	"errors"
	"fmt"
	"syscall"
)

// ErrUnsupported reports that this build has no signal syscall. The js build
// returns it from every entry point, so cmd/dm-wasm keeps compiling.
var ErrUnsupported = errors.New("pidsig: signals are not supported on this build")

// checkPid refuses a pid that is not positive. -1 names the danger because
// kill(-1, sig) is the call that took the operator's session.
func checkPid(pid int) error {
	switch {
	case pid == -1:
		return fmt.Errorf("pidsig: refusing to signal pid %d: that would signal every process this user owns", pid)
	case pid == 0:
		return fmt.Errorf("pidsig: refusing to signal pid %d: that would signal every process in this process group", pid)
	case pid < 0:
		return fmt.Errorf("pidsig: refusing to signal pid %d: a pid is a positive number", pid)
	}
	return nil
}

// checkGroup refuses a process group id that is not positive. SignalGroup
// negates its argument, so a negative pgid would become a positive pid and
// signal a process the caller never named.
func checkGroup(pgid int) error {
	switch {
	case pgid == -1:
		return fmt.Errorf("pidsig: refusing to signal process group %d: that would signal pid 1, the init process", pgid)
	case pgid == 0:
		return fmt.Errorf("pidsig: refusing to signal process group %d: that would signal every process in this process group", pgid)
	case pgid < 0:
		return fmt.Errorf("pidsig: refusing to signal process group %d: a group id is a positive number and this door negates it", pgid)
	}
	return nil
}

// checkSignal refuses a signal number below 1, so nobody sends signal 0 through
// this door: 0 tests a process, and Alive does that without a syscall.
func checkSignal(id int, sig syscall.Signal, group bool) error {
	if sig >= 1 {
		return nil
	}
	target := fmt.Sprintf("pid %d", id)
	if group {
		target = fmt.Sprintf("process group %d", id)
	}
	return fmt.Errorf("pidsig: refusing signal %d to %s: signal 0 only tests for existence, use Alive", sig, target)
}
