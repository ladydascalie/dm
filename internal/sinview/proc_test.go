//go:build !darwin

package sinview

// The /proc premise, which only a non-darwin build has. It lives behind the same
// tag as holdsFileOnHost so a darwin build compiles without that function.

import (
	"os"
	"testing"
)

// TestHoldsFileSparesWhatItCannotProve pins the unanswerable answer at the source
// rather than at the seam: the /proc read cannot ask when there is no /proc, and
// the sweep must then spare the pane. This is linux's premise alone, so it skips
// on darwin, which asks lsof and leaves procRoot alone.
func TestHoldsFileSparesWhatItCannotProve(t *testing.T) {
	// This test is the /proc premise, which only a non-darwin build has. The
	// function itself is behind that build tag, so the runtime skip below can
	// never be reached on darwin; holdsFileViaLsof's tests cover that side.
	old := procRoot
	procRoot = t.TempDir()
	defer func() { procRoot = old }()

	o := owner{pid: os.Getpid(), log: "/state/x.jsonl"}
	if held, known := holdsFileOnHost(o.pid, o.log); known {
		t.Fatalf("the fd question answered with no /proc: held=%v known=%v", held, known)
	}
	if !ownerAlive(o) {
		t.Fatal("a live pid whose fd question cannot be answered read as dead; the sweep would close a live pane")
	}
}
