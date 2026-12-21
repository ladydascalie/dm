package testutil

// The machine-wide suite lock: one test suite run at a time per machine.
//
// A per-run cap cannot hold while two runs overlap. Two lanes each running the
// suite at 19:00 put the load at 18 with the operator's game stuttering, so the
// door is a lock, not a cap. scripts/test-lock.sh takes the same lock with
// flock(1) on the same path and writes the same holder line, so the Makefile
// target and a Go test that runs the suite cannot run beside each other.

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dm/internal/paths"
)

// suiteLockWait is the wait when TEST_LOCK_WAIT is unset: ten minutes, so a
// holder that died without releasing cannot wedge the box forever. flock(2)
// drops a dead holder's claim when its descriptor closes, so the wait normally
// ends as soon as that process is gone.
const suiteLockWait = 10 * time.Minute

// SuiteLockPath is the one lock file every suite run takes. It sits in the dm
// state root, which DM_STATE moves, so a test can take a lock of its own
// instead of the operator's.
func SuiteLockPath() string {
	return filepath.Join(paths.StateDir(), "test.lock")
}

// SuiteLock is the exclusive claim on the machine's suite. Release drops it.
type SuiteLock struct {
	f    *os.File
	path string
}

// AcquireSuiteLock takes the suite lock, waiting for another run to finish.
//
// TEST_LOCK_WAIT sets the wait: a count of seconds or a Go duration, unset for
// the ten-minute default, and 0 to refuse instead of waiting. A refusal names
// the holder and says how to wait. notice receives the one line naming the
// holder when this run has to wait, and nil means os.Stderr.
//
// The holder writes its pid, when it took the lock and its command into the
// lock file, so a waiter on either side of the lock, Go here or flock(1) in
// scripts/test-lock.sh, can name it.
func AcquireSuiteLock(notice io.Writer) (*SuiteLock, error) {
	if notice == nil {
		notice = os.Stderr
	}
	wait, err := suiteLockWaitFromEnv()
	if err != nil {
		return nil, err
	}
	path := SuiteLockPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("suite lock: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("suite lock: %w", err)
	}
	taken, err := tryLock(f)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("suite lock: %w", err)
	}
	if taken {
		return claimSuiteLock(f, path)
	}

	if wait <= 0 {
		_ = f.Close()
		return nil, fmt.Errorf("suite lock: %s; unset TEST_LOCK_WAIT to wait for it", readHolder(path))
	}
	fmt.Fprintf(notice, "test-lock: waiting for the suite lock: %s\n", readHolder(path))
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		taken, err := tryLock(f)
		if err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("suite lock: %w", err)
		}
		if taken {
			return claimSuiteLock(f, path)
		}
	}
	_ = f.Close()
	return nil, fmt.Errorf("suite lock: gave up after %s waiting for %s", wait.Round(time.Second), readHolder(path))
}

// Release drops the lock. It never unlinks the lock file: a release that
// removed it would leave another run's flock on a deleted inode.
func (l *SuiteLock) Release() error {
	if l == nil {
		return nil
	}
	return l.f.Close()
}

// suiteLockWaitFromEnv reads TEST_LOCK_WAIT. A bare number is seconds, so a
// script can set 0 or 60 without knowing Go's duration syntax.
func suiteLockWaitFromEnv() (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv("TEST_LOCK_WAIT"))
	if raw == "" {
		return suiteLockWait, nil
	}
	if seconds, err := strconv.ParseFloat(raw, 64); err == nil {
		return time.Duration(seconds * float64(time.Second)), nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("suite lock: TEST_LOCK_WAIT=%q is neither seconds nor a duration: %w", raw, err)
	}
	return d, nil
}

// claimSuiteLock writes this run's holder line into the lock it just took. The
// line carries the pid, when the lock was taken and the command, and
// scripts/test-lock.sh writes the same three fields, so a waiter names the
// holder the same way whichever side of the lock it runs on.
func claimSuiteLock(f *os.File, path string) (*SuiteLock, error) {
	line := fmt.Sprintf("pid=%d at=%d cmd=%s\n", os.Getpid(), time.Now().Unix(), strings.Join(os.Args, " "))
	if err := f.Truncate(0); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("suite lock: %w", err)
	}
	if _, err := f.WriteAt([]byte(line), 0); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("suite lock: %w", err)
	}
	return &SuiteLock{f: f, path: path}, nil
}

// readHolder renders the holder line a waiter sees, with how long the holder
// has held it.
func readHolder(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "a holder that named no command"
	}
	var pid int
	var at int64
	cmd := ""
	for _, field := range strings.Fields(strings.TrimSpace(string(b))) {
		key, value, ok := strings.Cut(field, "=")
		if !ok {
			cmd = strings.TrimSpace(cmd + " " + field)
			continue
		}
		switch key {
		case "pid":
			pid, _ = strconv.Atoi(value)
		case "at":
			at, _ = strconv.ParseInt(value, 10, 64)
		case "cmd":
			cmd = value
		}
	}
	if pid == 0 && cmd == "" {
		return "a holder that named no command"
	}
	if at == 0 {
		return fmt.Sprintf("pid %d: %s", pid, cmd)
	}
	held := time.Since(time.Unix(at, 0)).Round(time.Second)
	return fmt.Sprintf("pid %d held %s: %s", pid, held, cmd)
}
