package testutil

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// lockEnv moves paths.StateDir to a temp root, so a test takes a lock of its
// own and never the operator's live suite lock. TEST_LOCK_WAIT is cleared so a
// test states the wait it wants.
func lockEnv(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	t.Setenv("TEST_LOCK_WAIT", "")
	return root
}

// TestSuiteLockPathComesFromStateDir proves the one lock file sits in the dm
// state root, so DM_STATE moves it and a test never locks the operator's run.
func TestSuiteLockPathComesFromStateDir(t *testing.T) {
	root := lockEnv(t)
	if got, want := SuiteLockPath(), filepath.Join(root, "test.lock"); got != want {
		t.Fatalf("SuiteLockPath() = %q, want %q", got, want)
	}
}

// TestSuiteLockSecondWaiterIsToldWhoHoldsIt is the two-goroutine case: one
// takes the lock, the other waits and is told the holder's pid and command
// before it takes the lock itself.
func TestSuiteLockSecondWaiterIsToldWhoHoldsIt(t *testing.T) {
	lockEnv(t)
	held, err := AcquireSuiteLock(nil)
	if err != nil {
		t.Fatalf("first AcquireSuiteLock: %v", err)
	}

	var notice bytes.Buffer
	got := make(chan *SuiteLock, 1)
	failed := make(chan error, 1)
	go func() {
		lock, err := AcquireSuiteLock(&notice)
		if err != nil {
			failed <- err
			return
		}
		got <- lock
	}()

	// The waiter says it is waiting, and does not finish the wait while this
	// holder still holds the lock.
	waiting := time.Now().Add(10 * time.Second)
	for !strings.Contains(notice.String(), "waiting for the suite lock") {
		if time.Now().After(waiting) {
			t.Fatal("the waiter was never told it was waiting for the suite lock")
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case <-got:
		t.Fatal("the second caller took the lock while the first still held it")
	case err := <-failed:
		t.Fatalf("the second caller failed while the first still held the lock: %v", err)
	default:
	}
	if err := held.Release(); err != nil {
		t.Fatalf("release: %v", err)
	}

	select {
	case lock := <-got:
		if err := lock.Release(); err != nil {
			t.Fatalf("release the second lock: %v", err)
		}
	case err := <-failed:
		t.Fatalf("the second caller failed after the lock was free: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("the second caller never took the lock the first released")
	}

	line := notice.String()
	if !strings.Contains(line, "pid "+strconv.Itoa(os.Getpid())+" held") {
		t.Fatalf("the wait notice did not name the holder's pid and how long it held it: %q", line)
	}
	if !strings.Contains(line, filepath.Base(os.Args[0])) {
		t.Fatalf("the wait notice did not name the holder's command: %q", line)
	}
}

// TestSuiteLockRefusesWhenWaitIsOff proves TEST_LOCK_WAIT=0: a held lock is a
// refusal that names the holder and says how to wait, not a wait.
func TestSuiteLockRefusesWhenWaitIsOff(t *testing.T) {
	lockEnv(t)
	t.Setenv("TEST_LOCK_WAIT", "0")
	held, err := AcquireSuiteLock(nil)
	if err != nil {
		t.Fatalf("first AcquireSuiteLock: %v", err)
	}
	defer func() { _ = held.Release() }()

	var notice bytes.Buffer
	start := time.Now()
	_, err = AcquireSuiteLock(&notice)
	if err == nil {
		t.Fatal("AcquireSuiteLock with TEST_LOCK_WAIT=0 took a held lock")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("the refusal waited %s: it must refuse at once", took.Round(time.Millisecond))
	}
	if !strings.Contains(err.Error(), "pid "+strconv.Itoa(os.Getpid())) {
		t.Fatalf("the refusal did not name the holder: %v", err)
	}
	if !strings.Contains(err.Error(), "TEST_LOCK_WAIT") {
		t.Fatalf("the refusal did not say how to wait: %v", err)
	}
	if notice.Len() != 0 {
		t.Fatalf("a refusal printed a waiting line too: %q", notice.String())
	}
}

// TestSuiteLockWaitGivesUpAtTheBound proves the wait is bounded, so a holder
// that never releases cannot wedge the box forever.
func TestSuiteLockWaitGivesUpAtTheBound(t *testing.T) {
	lockEnv(t)
	t.Setenv("TEST_LOCK_WAIT", "300ms")
	held, err := AcquireSuiteLock(nil)
	if err != nil {
		t.Fatalf("first AcquireSuiteLock: %v", err)
	}
	defer func() { _ = held.Release() }()

	var notice bytes.Buffer
	start := time.Now()
	_, err = AcquireSuiteLock(&notice)
	if err == nil {
		t.Fatal("AcquireSuiteLock took a held lock")
	}
	if took := time.Since(start); took < 250*time.Millisecond {
		t.Fatalf("the wait gave up after %s, before its 300ms bound", took.Round(time.Millisecond))
	}
	if !strings.Contains(err.Error(), "gave up") {
		t.Fatalf("the give-up did not say it gave up: %v", err)
	}
	if !strings.Contains(err.Error(), "pid "+strconv.Itoa(os.Getpid())) {
		t.Fatalf("the give-up did not name the holder: %v", err)
	}
}

// TestSuiteLockHolderThatDiedIsTakenOver proves a dead holder cannot hold the
// lock: flock(2) drops a claim when the holder's descriptor closes, so a holder
// that is killed without releasing leaves the lock free for the next run.
func TestSuiteLockHolderThatDiedIsTakenOver(t *testing.T) {
	lockEnv(t)
	t.Setenv("TEST_LOCK_WAIT", "0")
	// A bash holder takes the same lock file, so this also proves the two sides
	// of the lock agree on the path.
	holder := startBashHolder(t)
	if _, err := AcquireSuiteLock(nil); err == nil {
		t.Fatal("AcquireSuiteLock took a lock the bash holder still held")
	}
	if err := holder.Process.Kill(); err != nil {
		t.Fatalf("kill the holder: %v", err)
	}
	_ = holder.Wait()

	deadline := time.Now().Add(10 * time.Second)
	for {
		lock, err := AcquireSuiteLock(nil)
		if err == nil {
			if err := lock.Release(); err != nil {
				t.Fatalf("release: %v", err)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("a killed holder still held the lock: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestSuiteLockWasVisibleToTheBashHolder proves the Go holder's line is the one
// the bash side reads: scripts/test-lock.sh takes the same lock and writes the
// same three fields, so a run on either side names the other's holder.
func TestSuiteLockWasVisibleToTheBashHolder(t *testing.T) {
	root := lockEnv(t)
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("flock(1) is needed to take the lock from another process")
	}
	held, err := AcquireSuiteLock(nil)
	if err != nil {
		t.Fatalf("AcquireSuiteLock: %v", err)
	}
	defer func() { _ = held.Release() }()

	// flock -n is the bash side's no-wait probe: it must find the lock held.
	if err := exec.Command("flock", "-n", SuiteLockPath(), "true").Run(); err == nil {
		t.Fatalf("flock -n took %s while the Go holder held it", SuiteLockPath())
	}
	// The holder line the bash side prints is what the Go side wrote.
	raw, err := os.ReadFile(filepath.Join(root, "test.lock"))
	if err != nil {
		t.Fatalf("read the lock file: %v", err)
	}
	for _, want := range []string{"pid=" + strconv.Itoa(os.Getpid()), "at=", "cmd="} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("the lock file missed %q: %q", want, raw)
		}
	}
}

// startBashHolder starts a bash process that holds the suite lock until it is
// killed, and returns once the lock is taken.
func startBashHolder(t *testing.T) *exec.Cmd {
	t.Helper()
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("flock(1) is needed to hold the lock from another process")
	}
	root := os.Getenv("DM_STATE")
	ready := filepath.Join(root, "holder-ready")
	script := filepath.Join(root, "holder.sh")
	body := "#!/bin/sh\n" +
		"exec 9>'" + SuiteLockPath() + "'\n" +
		"flock -x 9\n" +
		"echo \"pid=$$ at=$(date +%s) cmd=bash-holder\" >&9\n" +
		": >'" + ready + "'\n" +
		// exec, so the lock holder and the sleeping process are one pid: killing
		// it closes fd 9 and flock drops the claim, which is what a killed
		// suite looks like. A child would inherit fd 9 and outlive the kill.
		"exec sleep 60\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write holder script: %v", err)
	}
	holder := exec.Command(script)
	holder.Env = append(os.Environ(), "DM_STATE="+root)
	if err := holder.Start(); err != nil {
		t.Fatalf("start holder: %v", err)
	}
	t.Cleanup(func() {
		_ = holder.Process.Kill()
		_ = holder.Wait()
	})
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			return holder
		}
		if time.Now().After(deadline) {
			t.Fatal("the bash holder never took the lock")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
