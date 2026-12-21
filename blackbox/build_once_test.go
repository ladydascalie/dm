package blackbox

// The build-once contract: the suite builds dm once, shares it by hard link,
// and a test that replaces its own copy cannot touch the shared inode.

import (
	"os"
	"runtime"
	"testing"
)

// platformSuffix is the "(os/arch)" dm version prints, the same shape
// TestVersion pins.
func platformSuffix() string { return "(" + runtime.GOOS + "/" + runtime.GOARCH + ")" }

// runVersion runs `dm version` against a binary with the suite's clean
// environment and returns what it printed. A non-zero exit fails the test.
func runVersion(t *testing.T, bin string) string {
	t.Helper()
	out, err := capture(bin, testEnv(os.Environ()), "version")
	if err != nil {
		t.Fatalf("%s version: %v\n%s", bin, err, out)
	}
	return out
}

// TestBuildOnce is the regression the shared build answers: a second harness
// adds no build. It is sequential on purpose, so no parallel test can move
// buildCount while this one reads it.
func TestBuildOnce(t *testing.T) {
	h := newHarness(t)
	first := buildCount.Load()

	// The harness path is a link to the shared file: same inode, so 114
	// harnesses share one 40 MB binary instead of copying it.
	shared, err := sharedBuild("")
	if err != nil {
		t.Fatalf("shared build: %v", err)
	}
	if !sameFile(t, h.bin, shared) {
		t.Fatalf("%s is not a link to the shared build %s", h.bin, shared)
	}

	for i := 0; i < 5; i++ {
		newHarness(t)
	}
	if got := buildCount.Load(); got != first {
		t.Fatalf("harness builds moved the count from %d to %d: a second harness must not build", first, got)
	}
}

// TestBuildOnceStampedCaches proves the stamped builder shares one build per
// version, so TestUpgrade's four stamps are four builds, not one per call site.
func TestBuildOnceStampedCaches(t *testing.T) {
	a := buildStamped(t, "1.2.3")
	first := buildCount.Load()
	b := buildStamped(t, "1.2.3")
	if got := buildCount.Load(); got != first {
		t.Fatalf("a second buildStamped for the same version built again: count %d -> %d", first, got)
	}
	if !sameFile(t, a, b) {
		t.Fatalf("two buildStamped calls for one version are not one inode: %s, %s", a, b)
	}
	// A new version is a new build, and it must report that version.
	if out := runVersion(t, b); out != "dm 1.2.3 "+platformSuffix()+"\n" {
		t.Fatalf("stamped binary reports %q", out)
	}
}

// TestBuildOnceRenameKeepsTheSharedInode is the one assumption the link rests
// on: restart_test.go renames a stamped binary over h.bin to install an
// upgrade. The rename swaps that one directory entry, so the shared inode
// stays whole for every other harness.
func TestBuildOnceRenameKeepsTheSharedInode(t *testing.T) {
	shared, err := sharedBuild("")
	if err != nil {
		t.Fatalf("shared build: %v", err)
	}
	before, err := os.Stat(shared)
	if err != nil {
		t.Fatalf("stat %s: %v", shared, err)
	}
	h := newHarness(t)
	sibling := newHarness(t)
	if !sameFile(t, h.bin, shared) || !sameFile(t, sibling.bin, shared) {
		t.Fatal("harness binaries are not links to the shared build")
	}

	stamped := buildStamped(t, "7.7.7")
	if err := os.Rename(stamped, h.bin); err != nil {
		t.Fatalf("install the stamped binary over the harness path: %v", err)
	}

	// The harness now runs the installed file.
	if got := h.run("version"); got != "dm 7.7.7 "+platformSuffix()+"\n" {
		t.Fatalf("the harness reports %q after the replace, want the stamped 7.7.7", got)
	}
	// The shared file is the same inode, unchanged, and still the dev build.
	after, err := os.Stat(shared)
	if err != nil {
		t.Fatalf("stat %s after the rename: %v", shared, err)
	}
	if !os.SameFile(before, after) {
		t.Fatalf("the rename replaced the shared build %s: %v -> %v", shared, before.Mode(), after.Mode())
	}
	if before.Size() != after.Size() {
		t.Fatalf("the shared build changed size: %d -> %d", before.Size(), after.Size())
	}
	if got := runVersion(t, shared); got != "dm dev "+platformSuffix()+"\n" {
		t.Fatalf("the shared build reports %q after a harness replaced its copy", got)
	}
	// A sibling harness sharing the inode still runs the dev build.
	if !sameFile(t, sibling.bin, shared) {
		t.Fatal("a sibling harness lost its link to the shared build")
	}
	if got := sibling.run("version"); got != "dm dev "+platformSuffix()+"\n" {
		t.Fatalf("the sibling harness reports %q after another harness replaced its copy", got)
	}
}
