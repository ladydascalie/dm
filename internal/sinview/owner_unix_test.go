//go:build darwin

package sinview

// The lsof seam, exercised against a real open file. This file builds only on
// darwin, so a linux checkout cannot run it: the tests here were compiled for
// darwin and not executed.

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// holdOpen starts a child that opens name for writing and keeps it open until
// the test ends, then returns the child's pid. Opening the file is the child's
// own act, so the open descriptor is real rather than this process's.
func holdOpen(t *testing.T, name string) int {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", `exec 9>>"$1" || exit 1; sleep 30`, "sh", name)
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start a holder process: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})
	return cmd.Process.Pid
}

// TestLsofAnswersTheFdQuestion proves darwin's answer is a real answer and not
// the unanswerable default: a live pid holding a file reads as held, the same
// pid not holding another reads as not held, and a pid no process has reads as
// unanswerable.
func TestLsofAnswersTheFdQuestion(t *testing.T) {
	if _, err := exec.LookPath(lsofPath); err != nil {
		t.Skipf("no lsof on this host: %v", err)
	}
	held := filepath.Join(t.TempDir(), "held.jsonl")
	other := filepath.Join(t.TempDir(), "other.jsonl")
	if err := os.WriteFile(other, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	pid := holdOpen(t, held)

	if got, known := holdsFile(pid, held); !got || !known {
		t.Fatalf("a file the child holds read as held=%v known=%v, want true true", got, known)
	}
	if got, known := holdsFile(pid, other); got || !known {
		t.Fatalf("a file nobody holds read as held=%v known=%v, want false true", got, known)
	}
	if _, known := holdsFile(deadPID, held); known {
		t.Fatalf("a pid no process has answered the fd question, want it unanswerable")
	}
}

// TestLsofMissingSaysUnanswerable proves the escape hatch survives: a host with
// no lsof spares the pane rather than reading every owner as dead.
func TestLsofMissingSaysUnanswerable(t *testing.T) {
	old := lsofPath
	lsofPath = filepath.Join(t.TempDir(), "no-such-lsof")
	defer func() { lsofPath = old }()

	o := owner{pid: os.Getpid(), log: "/state/x.jsonl"}
	if held, known := holdsFile(o.pid, o.log); known {
		t.Fatalf("a missing lsof answered the fd question: held=%v known=%v", held, known)
	}
	if !ownerAlive(o) {
		t.Fatal("a live pid on a host with no lsof read as dead; the sweep would close a live pane")
	}
}
