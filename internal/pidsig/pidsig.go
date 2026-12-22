// Package pidsig is the one door every signal goes through.
//
// A pid that is not a positive number is refused before any syscall runs, and
// so is a process group id of 1 or less. kill(-1, sig) signals every process
// the caller may signal, which for a desktop user is the whole session, and
// kill(0, sig) signals every process in the caller's own process group. Neither
// therefore reaches the syscall.
//
// A pid above math.MaxInt32 is refused too. The kernel reads the argument of
// kill as a 32-bit signed int, so 4294967295 wraps to pid_t -1 and 4294967296
// to pid_t 0. A signal number above the kernel's range wraps the same way:
// 1<<32+9 is SIGKILL.
//
// SignalGroup exists so a caller sends to a group without forming the negative
// pid itself: kill(-pid) written by hand is one sign flip from kill(-1). It
// refuses a group id of 1 or less for the same reason, since pgid 1 negates to
// -1.
package pidsig

import (
	"errors"
	"fmt"
	"math"
	"syscall"
)

// ErrUnsupported reports that this build has no signal syscall. The js build
// returns it from every entry point, so cmd/dm-wasm keeps compiling.
var ErrUnsupported = errors.New("pidsig: signals are not supported on this build")

// maxPid is the largest pid a pid_t can name. The kernel reads the argument of
// kill as a 32-bit signed int, so a value above math.MaxInt32 wraps: 4294967295
// becomes pid_t -1 and sends kill(-1, sig), and 4294967296 becomes pid_t 0 and
// sends kill(0, sig). Both are the calls this door exists to stop.
const maxPid = math.MaxInt32

// maxSignal is the highest signal number on this platform. Linux numbers its
// signals 1 to 64, where 64 is SIGRTMAX. Go does not export SIGRTMAX, so the
// bound is the literal the kernel's kill -l reports. A signal above this range
// truncates the same way a pid does: 1<<32+9 is read as 9, which is SIGKILL.
const maxSignal = 64

// checkPid refuses a pid that is not positive, and a pid above maxPid that the
// kernel would wrap. -1 names the danger because kill(-1, sig) is the call that
// took the operator's session.
func checkPid(pid int) error {
	switch {
	case pid == -1:
		return fmt.Errorf("pidsig: refusing to signal pid %d: that would signal every process this user owns", pid)
	case pid == 0:
		return fmt.Errorf("pidsig: refusing to signal pid %d: that would signal every process in this process group", pid)
	case pid < 0:
		return fmt.Errorf("pidsig: refusing to signal pid %d: a pid is a positive number", pid)
	case pid > maxPid:
		return fmt.Errorf("pidsig: refusing to signal pid %d: it is above %d, so the kernel would wrap it to a negative pid and signal every process this user owns", pid, maxPid)
	}
	return nil
}

// checkGroup refuses a process group id that is not greater than 1, or above
// maxPid. SignalGroup negates its argument, so a negative pgid would become a
// positive pid and signal a process the caller never named. A pgid of 1
// negates to -1, and kill(-1, sig) signals every process this user owns: that
// is the danger this door exists to stop, so 1 is refused too. A pgid above
// maxPid wraps the same way: 4294967297 negates to -4294967297, whose low 32
// bits are -1, so the kernel sends kill(-1, sig).
func checkGroup(pgid int) error {
	switch {
	case pgid == 1:
		return fmt.Errorf("pidsig: refusing to signal process group %d: its negation is pid -1, which would signal every process this user owns", pgid)
	case pgid == -1:
		return fmt.Errorf("pidsig: refusing to signal process group %d: that would signal pid 1, the init process", pgid)
	case pgid == 0:
		return fmt.Errorf("pidsig: refusing to signal process group %d: that would signal every process in this process group", pgid)
	case pgid < 0:
		return fmt.Errorf("pidsig: refusing to signal process group %d: a group id is a positive number and this door negates it", pgid)
	case pgid > maxPid:
		return fmt.Errorf("pidsig: refusing to signal process group %d: it is above %d, so its negation wraps to a negative pid and signals every process this user owns", pgid, maxPid)
	}
	return nil
}

// checkSignal refuses a signal number below 1 and one above maxSignal. Signal 0
// is an existence test, and Alive does that; a negative number is not a signal
// at all. A number above maxSignal wraps the way a pid does: 1<<32+9 is read by
// the kernel as 9, which is SIGKILL, so the door would deliver a signal nobody
// meant. Each case gets its own message, so a caller reading a wrapped error is
// told the truth.
func checkSignal(id int, sig syscall.Signal, group bool) error {
	target := fmt.Sprintf("pid %d", id)
	if group {
		target = fmt.Sprintf("process group %d", id)
	}
	switch {
	case sig >= 1 && sig <= maxSignal:
		return nil
	case sig == 0:
		return fmt.Errorf("pidsig: refusing signal 0 to %s: signal 0 only tests for existence, use Alive", target)
	case sig < 0:
		return fmt.Errorf("pidsig: refusing signal %d to %s: a signal number is a positive integer", sig, target)
	default:
		return fmt.Errorf("pidsig: refusing signal %d to %s: it is above %d, so the kernel would wrap it to a signal nobody meant", sig, target, maxSignal)
	}
}
