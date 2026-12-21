//go:build js

package pidsig

// The door on wasm: the guards still run, so a refusal reads the same in every
// build, and a valid call returns ErrUnsupported. A browser tab has no signal
// syscall. The stubs keep the shared callers compiling.

import "syscall"

// Signal refuses a bad pid the way the unix build does and otherwise reports
// ErrUnsupported: wasm has no kill.
func Signal(pid int, sig syscall.Signal) error {
	if err := checkPid(pid); err != nil {
		return err
	}
	if err := checkSignal(pid, sig, false); err != nil {
		return err
	}
	return ErrUnsupported
}

// SignalGroup refuses a bad group the way the unix build does and otherwise
// reports ErrUnsupported: wasm has no kill.
func SignalGroup(pgid int, sig syscall.Signal) error {
	if err := checkGroup(pgid); err != nil {
		return err
	}
	if err := checkSignal(pgid, sig, true); err != nil {
		return err
	}
	return ErrUnsupported
}

// Alive is false on wasm: a tab cannot see another process.
func Alive(pid int) bool { return false }
