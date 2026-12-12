package sinview

// The lsof fd answer, exercised against a real lsof and a real open file on
// every platform, not just darwin. This is what makes the darwin sweep
// verifiable from a linux host: the parsing is the part that decides whether a
// pane is spared or closed, and it is pure string work over lsof's field
// output. What a linux run cannot prove is Apple's own lsof emitting the same
// shape, so the darwin binding is still covered by lsof_darwin.go and the
// cross-build, and a macOS runner closes the gap.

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

// TestLsofAnswersTheFdQuestion proves the lsof answer is a real answer and not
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

	if got, known := holdsFileViaLsof(pid, held); !got || !known {
		t.Fatalf("a file the child holds read as held=%v known=%v, want true true", got, known)
	}
	if got, known := holdsFileViaLsof(pid, other); got || !known {
		t.Fatalf("a file nobody holds read as held=%v known=%v, want false true", got, known)
	}
	if _, known := holdsFileViaLsof(deadPID, held); known {
		t.Fatalf("a pid no process has answered the fd question, want it unanswerable")
	}
}

// TestLsofMissingSaysUnanswerable proves the escape hatch survives: a host with
// no lsof spares the pane rather than reading every owner as dead.
func TestLsofMissingSaysUnanswerable(t *testing.T) {
	old := lsofPath
	lsofPath = filepath.Join(t.TempDir(), "no-such-lsof")
	defer func() { lsofPath = old }()

	if held, known := holdsFileViaLsof(os.Getpid(), "/state/x.jsonl"); known {
		t.Fatalf("a missing lsof answered the fd question: held=%v known=%v", held, known)
	}
}

// TestLsofSeesAHighDescriptor proves the reason -d is not passed: a file held
// above fd 1024 is still found. With `-d 0-1024` the same pid reads as not
// holding it, which would close a live pane.
func TestLsofSeesAHighDescriptor(t *testing.T) {
	if _, err := exec.LookPath(lsofPath); err != nil {
		t.Skipf("no lsof on this host: %v", err)
	}
	name := filepath.Join(t.TempDir(), "high.jsonl")
	// Raise the soft limit and open the file ONLY on fd 1500, so a scan with no
	// fd-range trim is the only one that can see it. Opening it once and dup'ing
	// would leave the low fd open too, which is how an earlier version of this
	// test passed with -d present.
	cmd := exec.Command("/bin/sh", "-c", `ulimit -n 4096; eval "exec 1500<>\"$1\"" || exit 1; sleep 30`, "sh", name)
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start a holder process: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})
	// Wait for the dup to land rather than racing it.
	deadline := filepath.Join(t.TempDir(), "unused")
	_ = deadline
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(name); err == nil {
			break
		}
	}
	held, known := holdsFileViaLsof(cmd.Process.Pid, name)
	if !known {
		t.Skip("lsof could not inspect the holder here")
	}
	if !held {
		t.Fatal("a file held above fd 1024 read as not held; -d must not be passed")
	}
}

// TestLsofMatchesThroughASymlink proves the comparison follows a symlink. macOS
// is where this bites: /var and /tmp are symlinks into /private, t.TempDir()
// hands out the unresolved form, and lsof reports the resolved one. Comparing
// the raw strings there read a held file as not held, so the sweep would close a
// live pane. This repo has a real macOS run in CI that caught exactly that; this
// test pins the same shape on linux, where it can also run.
func TestLsofMatchesThroughASymlink(t *testing.T) {
	if _, err := exec.LookPath(lsofPath); err != nil {
		t.Skipf("no lsof on this host: %v", err)
	}
	real := t.TempDir()
	// A symlink to the directory, so the file is reachable by two names.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	name := filepath.Join(link, "held.jsonl")
	pid := holdOpen(t, name)

	// The symlinked path must match, and so must the resolved one: the code
	// resolves both sides, so either spelling answers.
	for _, want := range []string{name, filepath.Join(real, "held.jsonl")} {
		if held, known := holdsFileViaLsof(pid, want); !held || !known {
			t.Fatalf("a file held through a symlink read as held=%v known=%v for %q", held, known, want)
		}
	}
}
