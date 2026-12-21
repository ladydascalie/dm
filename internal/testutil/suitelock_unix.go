//go:build unix

package testutil

import (
	"errors"
	"os"
	"syscall"
)

// tryLock takes the lock without waiting, and reports false when another open
// file description holds it. flock(2) is per open file description, so a second
// open in this same process conflicts too, which is what makes the lock a
// process-level claim and not a goroutine-level one. A holder that dies has its
// descriptor closed by the kernel, so its claim goes with it.
func tryLock(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, syscall.EWOULDBLOCK):
		return false, nil
	default:
		return false, err
	}
}
