//go:build unix

package pidsig

// The real door on unix: every entry point runs the guards in pidsig.go before
// syscall.Kill sees a value. It is its own file so the js build can drop the
// syscall and keep the shared callers compiling.

import (
	"errors"
	"fmt"
	"syscall"
)

// Signal sends sig to one process. A pid that is not a positive number is
// refused: -1 would signal every process this user owns, and 0 every process
// in this process group. A signal number below 1 is refused too, so a caller
// that only wants to know whether pid exists calls Alive.
func Signal(pid int, sig syscall.Signal) error {
	if err := checkPid(pid); err != nil {
		return err
	}
	if err := checkSignal(pid, sig, false); err != nil {
		return err
	}
	if err := syscall.Kill(pid, sig); err != nil {
		return fmt.Errorf("pidsig: signal %d to pid %d: %w", sig, pid, err)
	}
	return nil
}

// SignalGroup sends sig to the process group pgid. It refuses a pgid of 1 or
// less, so no argument becomes kill(-1) or kill(0), and it forms the negative
// pid itself so a caller never writes one.
func SignalGroup(pgid int, sig syscall.Signal) error {
	if err := checkGroup(pgid); err != nil {
		return err
	}
	if err := checkSignal(pgid, sig, true); err != nil {
		return err
	}
	if err := syscall.Kill(-pgid, sig); err != nil {
		return fmt.Errorf("pidsig: signal %d to process group %d: %w", sig, pgid, err)
	}
	return nil
}

// Alive reports whether pid names a live process. Only ESRCH means gone, so a
// pid this user may not signal still counts as alive. A pid the kernel cannot
// name answers false without a syscall: pid <= 0 is not a pid, and a value
// above maxPid would wrap to another process's pid.
func Alive(pid int) bool {
	if pid <= 0 || pid > maxPid {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
