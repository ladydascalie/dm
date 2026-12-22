package bench

import (
	"os"
	"testing"
)

// TestBuildOnce is the regression the shared build answers: a second caller
// builds nothing. It is sequential on purpose, so no other test moves
// buildCount while this one reads it.
func TestBuildOnce(t *testing.T) {
	a := buildDM(t)
	first := buildCount.Load()
	if first < 1 {
		t.Fatal("buildDM did not build: the count is 0")
	}
	b := buildDM(t)
	if got := buildCount.Load(); got != first {
		t.Fatalf("a second buildDM moved the count from %d to %d: it must build once per test binary", first, got)
	}

	// The caller's path is a link to the shared file: same inode, so ten call
	// sites cost one 40 MB binary on tmpfs, not ten copies.
	shared, err := sharedDM()
	if err != nil {
		t.Fatalf("shared build: %v", err)
	}
	fa, err := os.Stat(a)
	if err != nil {
		t.Fatalf("stat %s: %v", a, err)
	}
	fb, err := os.Stat(b)
	if err != nil {
		t.Fatalf("stat %s: %v", b, err)
	}
	fs, err := os.Stat(shared)
	if err != nil {
		t.Fatalf("stat %s: %v", shared, err)
	}
	if !os.SameFile(fa, fs) || !os.SameFile(fb, fs) {
		t.Fatal("the caller's binary is not a link to the shared build")
	}
	// Two callers get two paths, so one caller's cleanup cannot remove the
	// other's.
	if a == b {
		t.Fatalf("two callers share one path %s", a)
	}
}
