//go:build unix

package sin

// The store's lock on unix: an exclusive flock on the lock file beside
// mcp-auth.json. It is its own file so the wasm build can drop the flock and
// keep the shared callers compiling.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// mcpAuthLockWait bounds how long one holder waits for another. A refresh runs
// under the lock for one token POST, so a wait longer than a few seconds means
// the holder is stuck or gone, and the caller is better told than left hanging.
// It is a variable so a test can shorten the wait it proves, the way push makes
// syncDir one.
var mcpAuthLockWait = 5 * time.Second

// mcpAuthLockPoll is how often a held lock is tried again.
const mcpAuthLockPoll = 25 * time.Millisecond

// mcpAuthLock is the exclusive claim on the credential store, held through its
// lock file. The file is created on first use and never removed: a release that
// unlinked it would let a later holder lock a fresh inode while an earlier one
// still owns the old.
type mcpAuthLock struct{ f *os.File }

// lockMCPAuth takes the store's lock, waiting a bounded time for any other
// holder. A holder that never releases is an error naming the lock file, so the
// caller can say the store is busy rather than hang a pane.
func lockMCPAuth() (*mcpAuthLock, error) {
	name := mcpAuthLockPath()
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return nil, fmt.Errorf("mcp auth: create %s: %w", filepath.Dir(name), err)
	}
	f, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("mcp auth: open lock %s: %w", name, err)
	}
	deadline := time.Now().Add(mcpAuthLockWait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return &mcpAuthLock{f: f}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			_ = f.Close()
			return nil, fmt.Errorf("mcp auth: lock %s: %w", name, err)
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("mcp auth: %s is held by another process after %s", name, mcpAuthLockWait)
		}
		time.Sleep(mcpAuthLockPoll)
	}
}

// release drops the lock. Closing the file is the release, and the file stays
// in place for the next holder. A close that fails has already dropped the
// lock, so its error cannot change what the caller does next.
func (l *mcpAuthLock) release() {
	if l == nil || l.f == nil {
		return
	}
	_ = l.f.Close()
}
