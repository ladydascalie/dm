package sin

// The pruner's rules, driven in a temp state root with os.Chtimes: no sleeping,
// no real state, and a clock passed in, so every age in these tests is exact.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// pruneNow is the clock every prune test runs at, so a file's age is the
// difference between this and the ModTime the test set.
var pruneNow = time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC)

// aged writes one file and stamps it at now minus age.
func aged(t *testing.T, path string, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stamp(t, path, age)
}

// stamp sets a path's ModTime to now minus age.
func stamp(t *testing.T, path string, age time.Duration) {
	t.Helper()
	when := pruneNow.Add(-age)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
}

// treeExists reports whether a path is still on disk.
func treeExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// pruneStateRoot builds a state root holding one old workspace, one young one,
// one old scratch directory and one young one, and returns the root and the
// four paths a test reads.
func pruneStateRoot(t *testing.T) (root string, oldLog, youngLog, oldScratch, youngScratch string) {
	t.Helper()
	root = t.TempDir()
	oldWS := filepath.Join(root, "sessions", "--old--")
	youngWS := filepath.Join(root, "sessions", "--young--")

	oldLog = filepath.Join(oldWS, "20260101-000000.jsonl")
	aged(t, oldLog, 40*24*time.Hour)
	aged(t, filepath.Join(oldWS, "20260101-000000.timeline.html"), 40*24*time.Hour)
	aged(t, filepath.Join(oldWS, "root"), 40*24*time.Hour)

	youngLog = filepath.Join(youngWS, "20260319-000000.jsonl")
	aged(t, youngLog, 2*24*time.Hour)
	aged(t, filepath.Join(youngWS, "root"), 2*24*time.Hour)

	oldScratch = filepath.Join(root, "scratch", "old-session")
	aged(t, filepath.Join(oldScratch, "probe.py"), 40*24*time.Hour)
	stamp(t, oldScratch, 40*24*time.Hour)

	youngScratch = filepath.Join(root, "scratch", "young-session")
	aged(t, filepath.Join(youngScratch, "probe.py"), 2*24*time.Hour)
	stamp(t, youngScratch, 2*24*time.Hour)
	return root, oldLog, youngLog, oldScratch, youngScratch
}

// TestPruneStateRemovesWhatIsOld proves the whole walk: an old log and the page
// beside it go, the workspace directory goes with the last log and the root file
// inside it, and an old scratch directory goes whole. Everything young stays.
func TestPruneStateRemovesWhatIsOld(t *testing.T) {
	root, oldLog, youngLog, oldScratch, youngScratch := pruneStateRoot(t)

	got, err := PruneState(root, pruneNow, PruneOptions{Days: 30})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	oldWS := filepath.Dir(oldLog)
	for _, gone := range []string{
		oldLog,
		filepath.Join(oldWS, "20260101-000000.timeline.html"),
		oldWS,
		oldScratch,
	} {
		if treeExists(gone) {
			t.Errorf("%s is still on disk, want it removed", gone)
		}
	}
	for _, kept := range []string{youngLog, filepath.Join(filepath.Dir(youngLog), "root"), youngScratch} {
		if !treeExists(kept) {
			t.Errorf("%s is gone, want it kept: it is inside the window", kept)
		}
	}
	if got.Kept != 2 {
		t.Errorf("Kept = %d, want 2: the young log and the young scratch directory", got.Kept)
	}
	wantRemoved := map[string]bool{
		filepath.Join("sessions", "--old--", "20260101-000000.jsonl"):         true,
		filepath.Join("sessions", "--old--", "20260101-000000.timeline.html"): true,
		filepath.Join("sessions", "--old--"):                                  true,
		filepath.Join("scratch", "old-session"):                               true,
	}
	if len(got.Removed) != len(wantRemoved) {
		t.Fatalf("Removed = %v, want the four paths %v", got.Removed, wantRemoved)
	}
	for _, r := range got.Removed {
		if !wantRemoved[r] {
			t.Errorf("Removed names %q, want one of %v", r, wantRemoved)
		}
		// A report names a place inside the state tree, never the home it sits in.
		if filepath.IsAbs(r) {
			t.Errorf("Removed names the absolute path %q, want it relative to the state root", r)
		}
	}
}

// TestPruneStateKeepsTheWorkspaceItIsWriting proves the exemption this run's own
// session needs: its workspace directory stays while its old logs there still
// go, so a resumed conversation's directory cannot be deleted under it.
func TestPruneStateKeepsTheWorkspaceItIsWriting(t *testing.T) {
	root, oldLog, _, _, _ := pruneStateRoot(t)
	ws := filepath.Dir(oldLog)

	if _, err := PruneState(root, pruneNow, PruneOptions{Days: 30, Keep: []string{ws}}); err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if treeExists(oldLog) {
		t.Error("the old log is still there, want it removed even under a kept directory")
	}
	if !treeExists(ws) {
		t.Error("the kept workspace directory is gone, want it spared")
	}
}

// TestPruneStateKeepsAYoungFileInAnOldScratchDir proves the one rule that keeps
// a live session's files safe: a scratch directory is judged by the newest
// thing in it, not by its own stamp. A directory's own ModTime moves when an
// entry is added and not when a file inside is rewritten, so judging the stamp
// alone would delete files written a minute ago.
func TestPruneStateKeepsAYoungFileInAnOldScratchDir(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "scratch", "ws", "sess")
	aged(t, filepath.Join(dir, "fresh.py"), time.Minute)
	aged(t, filepath.Join(dir, "stale.py"), 60*24*time.Hour)
	// The directory is stamped old, as one created long ago and rewritten
	// today is.
	stamp(t, dir, 60*24*time.Hour)
	ws := filepath.Dir(dir)
	stamp(t, ws, 60*24*time.Hour)

	got, err := PruneState(root, pruneNow, PruneOptions{Days: 30})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if !treeExists(filepath.Join(dir, "fresh.py")) {
		t.Error("a file written a minute ago is gone, want it kept")
	}
	if !treeExists(filepath.Join(dir, "stale.py")) {
		t.Error("a file an old directory holds is gone, want the directory kept whole")
	}
	if len(got.Removed) != 0 {
		t.Errorf("Removed = %v, want nothing: the subtree holds a young file", got.Removed)
	}
	if !treeExists(dir) || !treeExists(ws) {
		t.Error("a directory holding a young file is gone, want both kept")
	}
}

// TestPruneStateKeepsTheNamedLog proves the older exemption: a log the caller
// names survives past its age, which is what holds this run's session open
// across a prune that starts a second later.
func TestPruneStateKeepsTheNamedLog(t *testing.T) {
	root, oldLog, _, _, _ := pruneStateRoot(t)
	page := filepath.Join(filepath.Dir(oldLog), "20260101-000000.timeline.html")

	if _, err := PruneState(root, pruneNow, PruneOptions{Days: 30, Keep: []string{oldLog, page}}); err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if !treeExists(oldLog) || !treeExists(page) {
		t.Error("a named log or its page is gone, want both kept whatever their age")
	}
}

// TestPruneStateRunsOnceADay proves the stamp: the first pass walks the tree and
// writes the stamp, and a pass a minute later walks nothing. The stamp is the
// state root's own file, outside the two trees the walk prunes, so it cannot
// age out from under the gate.
func TestPruneStateRunsOnceADay(t *testing.T) {
	root, oldLog, _, oldScratch, _ := pruneStateRoot(t)

	first, err := PruneState(root, pruneNow, PruneOptions{Days: 30})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if first.Skipped {
		t.Fatal("the first pass was skipped, want a walk")
	}
	if len(first.Removed) == 0 {
		t.Fatal("the first pass removed nothing, want the old paths")
	}
	if treeExists(oldLog) || treeExists(oldScratch) {
		t.Error("the first pass left an old path behind")
	}
	stampPath := filepath.Join(root, pruneStamp)
	if !treeExists(stampPath) {
		t.Fatal("no stamp after a pass, want one so the next pass is held")
	}

	// An old log planted after the first pass is untouched by the second: the
	// stamp is the gate, so nothing runs inside the day.
	planted := filepath.Join(root, "sessions", "--old--", "20260101-000001.jsonl")
	aged(t, planted, 40*24*time.Hour)
	plantedScratch := filepath.Join(root, "scratch", "planted")
	aged(t, filepath.Join(plantedScratch, "probe.py"), 40*24*time.Hour)
	stamp(t, plantedScratch, 40*24*time.Hour)

	second, err := PruneState(root, pruneNow.Add(time.Hour), PruneOptions{Days: 30})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if !second.Skipped || len(second.Removed) != 0 {
		t.Fatalf("second pass = %+v, want it skipped by the stamp", second)
	}
	if !treeExists(planted) || !treeExists(plantedScratch) {
		t.Error("the second pass removed an old path inside the day, want it skipped whole")
	}

	// A pass once the day is up walks again, and the stamp survives it: the
	// walk enters only the sessions and scratch trees, so the stamp is outside
	// the set it prunes.
	third, err := PruneState(root, pruneNow.Add(25*time.Hour), PruneOptions{Days: 30})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if third.Skipped {
		t.Fatal("a pass past the day was skipped, want a walk")
	}
	if treeExists(planted) || treeExists(plantedScratch) {
		t.Error("the pass past the day left an old path behind")
	}
	if !treeExists(stampPath) {
		t.Error("the stamp was pruned, want it kept: it is the gate")
	}
}

// TestPruneStateNeverFollowsASymlink proves the walk stays inside the tree it
// was given: a symlink to an old directory outside it is neither followed nor
// removed, in either of the two trees it walks.
func TestPruneStateNeverFollowsASymlink(t *testing.T) {
	root, _, _, _, _ := pruneStateRoot(t)
	outside := t.TempDir()
	victim := filepath.Join(outside, "keep.jsonl")
	aged(t, victim, 90*24*time.Hour)
	ourside := filepath.Join(outside, "deep", "probe.py")
	aged(t, ourside, 90*24*time.Hour)
	stamp(t, filepath.Join(outside, "deep"), 90*24*time.Hour)

	// One symlink in the sessions tree and one in the scratch tree, both naming
	// a directory older than any window.
	if err := os.Symlink(outside, filepath.Join(root, "sessions", "--link--")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "scratch", "link")); err != nil {
		t.Fatal(err)
	}

	if _, err := PruneState(root, pruneNow, PruneOptions{Days: 30}); err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if !treeExists(victim) || !treeExists(ourside) {
		t.Error("a file outside the state root is gone, want the walk to leave it alone")
	}
	if !treeExists(filepath.Join(root, "sessions", "--link--")) {
		t.Error("the symlink in the sessions tree was removed, want it left alone")
	}
	if !treeExists(filepath.Join(root, "scratch", "link")) {
		t.Error("the symlink in the scratch tree was removed, want it left alone")
	}
}

// TestPruneStateRefusesADayBelowOne proves there is no off switch: zero and a
// negative both refuse, and nothing is touched.
func TestPruneStateRefusesADayBelowOne(t *testing.T) {
	root, oldLog, _, _, _ := pruneStateRoot(t)
	for _, days := range []int{0, -1} {
		if _, err := PruneState(root, pruneNow, PruneOptions{Days: days}); err == nil {
			t.Fatalf("PruneState with %d days was accepted, want a refusal", days)
		}
		if _, err := PruneState("", pruneNow, PruneOptions{Days: 30}); err == nil {
			t.Fatal("PruneState with no state root was accepted, want a refusal")
		}
	}
	if !treeExists(oldLog) {
		t.Error("a refused pass removed an old log, want nothing touched")
	}
}

// TestPruneStateEmptyRoot proves a state root with neither tree is a pass that
// removes nothing and fails nothing: the first run on a fresh machine finds no
// sessions directory and no scratch directory.
func TestPruneStateEmptyRoot(t *testing.T) {
	got, err := PruneState(t.TempDir(), pruneNow, PruneOptions{Days: 30})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if len(got.Removed) != 0 || got.Kept != 0 || got.Skipped {
		t.Fatalf("report = %+v, want a walk that found nothing", got)
	}
}

// TestParseSettingsStateDaysKept proves the node's shape and its floor: a whole
// number of days, bare or quoted, and 0, a negative and a word all refused at
// the line the operator wrote.
func TestParseSettingsStateDaysKept(t *testing.T) {
	for _, ok := range []string{"state-days-kept 14\n", "state-days-kept \"14\"\n"} {
		fs, err := parseSettings(ok)
		if err != nil {
			t.Fatalf("parseSettings(%q): %v", ok, err)
		}
		if fs.StateDaysKept == nil || *fs.StateDaysKept != 14 {
			t.Errorf("parseSettings(%q) = %v, want 14", ok, fs.StateDaysKept)
		}
	}
	bad := []struct{ name, src, want string }{
		{"zero", "state-days-kept 0\n", `line 1: state-days-kept wants a whole number of days, at least 1, got "0"`},
		{"negative", "state-days-kept -5\n", `line 1: state-days-kept wants a whole number of days, at least 1, got "-5"`},
		{"word", "state-days-kept soon\n", `line 1: state-days-kept wants a whole number of days, at least 1, got "soon"`},
		{"twice", "state-days-kept 2\nstate-days-kept 3\n", "line 2: state-days-kept is set twice"},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			_, err := parseSettings(c.src)
			if err == nil || err.Error() != c.want {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}

// TestLoadConfigStateDaysKept proves the default and the file's override: a
// file that names none runs at thirty days, and a file that names one runs at
// that number.
func TestLoadConfigStateDaysKept(t *testing.T) {
	seamHome(t, "")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StateDaysKept != StateDaysKeptDefault {
		t.Fatalf("StateDaysKept = %d, want the default %d", cfg.StateDaysKept, StateDaysKeptDefault)
	}

	seamHome(t, "state-days-kept 7\n")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StateDaysKept != 7 {
		t.Fatalf("StateDaysKept = %d, want the file's 7", cfg.StateDaysKept)
	}

	// A file that says zero is refused at its line, not read as an off switch.
	seamHome(t, "state-days-kept 0\n")
	if _, err := LoadConfig(); err == nil || !strings.Contains(err.Error(), "line 1: state-days-kept") {
		t.Fatalf("err = %v, want the node refused at line 1", err)
	}
}
