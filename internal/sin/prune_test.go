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
	// Three things stayed: the young log, the workspace directory holding it,
	// and the young scratch directory.
	if got.Kept != 3 {
		t.Errorf("Kept = %d, want 3: the young log, its workspace directory and the young scratch directory", got.Kept)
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

// TestPruneStateKeepsTheWholeScratchSubtree proves the exemption a kept session
// directory needs: a directory the caller names in KeepWhole stays with
// everything under it, whatever the age of anything inside. The files this run
// is writing are often older than its own directory's stamp, so a recursion that
// judged them would delete a live session's files.
func TestPruneStateKeepsTheWholeScratchSubtree(t *testing.T) {
	root := t.TempDir()
	live := filepath.Join(root, "scratch", "--live--", "sess")
	// One old file directly inside, one old file in a subdirectory, and one old
	// sibling session directory that must still go.
	aged(t, filepath.Join(live, "old.bin"), 90*24*time.Hour)
	aged(t, filepath.Join(live, "sub", "old.bin"), 90*24*time.Hour)
	stamp(t, filepath.Join(live, "sub"), 90*24*time.Hour)
	stamp(t, live, 90*24*time.Hour)
	ws := filepath.Dir(live)
	stamp(t, ws, 90*24*time.Hour)
	sibling := filepath.Join(ws, "old-session")
	aged(t, filepath.Join(sibling, "probe.py"), 90*24*time.Hour)
	stamp(t, sibling, 90*24*time.Hour)

	got, err := PruneState(root, pruneNow, PruneOptions{
		Days:      30,
		Keep:      []string{ws},
		KeepWhole: []string{live},
	})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	for _, kept := range []string{
		filepath.Join(live, "old.bin"),
		filepath.Join(live, "sub", "old.bin"),
		live,
	} {
		if !treeExists(kept) {
			t.Errorf("%s is gone, want the kept session directory kept whole: %v", kept, got.Removed)
		}
	}
	if treeExists(sibling) {
		t.Error("an old sibling session directory is still there, want it pruned")
	}
}

// TestPruneStateKeepsEveryLogOnAPickerDoor proves the exemption the `--resume`
// picker needs: a workspace directory named in KeepWhole keeps every log in it,
// because the picker fills from that directory and a removed log empties a row
// the operator is about to pick.
func TestPruneStateKeepsEveryLogOnAPickerDoor(t *testing.T) {
	root, oldLog, _, _, _ := pruneStateRoot(t)
	ws := filepath.Dir(oldLog)
	second := filepath.Join(ws, "20250101-000000.jsonl")
	aged(t, second, 90*24*time.Hour)

	got, err := PruneState(root, pruneNow, PruneOptions{
		Days:      30,
		KeepWhole: []string{ws},
	})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	for _, kept := range []string{oldLog, second, ws} {
		if !treeExists(kept) {
			t.Errorf("%s is gone, want every log in a kept workspace directory spared: %v", kept, got.Removed)
		}
	}
	if got.Kept < 2 {
		t.Errorf("Kept = %d, want the two logs counted", got.Kept)
	}
}

// TestPruneStateRefusesAWindowThatWraps proves the ceiling: a time.Duration
// holds about 106751 days, so a window past that wraps the negation and lands
// the cutoff in the future, where every log reads as old. The pass refuses the
// whole number rather than deleting the tree, and the settings parser refuses it
// at its own line so no file may carry it.
func TestPruneStateRefusesAWindowThatWraps(t *testing.T) {
	// The exact number the wrap starts at, named so the test that pins the cap
	// cannot drift from the bug it exists for.
	const wrapDays = 106752

	root, oldLog, _, _, _ := pruneStateRoot(t)
	young := filepath.Join(filepath.Dir(oldLog), "20260319-000000.jsonl")
	aged(t, young, 24*time.Hour)

	for _, days := range []int{wrapDays, wrapDays * 2, StateDaysKeptMax + 1} {
		if _, err := PruneState(root, pruneNow, PruneOptions{Days: days}); err == nil {
			t.Errorf("PruneState with %d days was accepted, want a refusal", days)
		}
	}
	if !treeExists(young) || !treeExists(oldLog) {
		t.Error("a refused pass removed a log, want nothing touched")
	}

	// The cap itself is accepted, and it is below the wrap.
	if StateDaysKeptMax >= wrapDays {
		t.Errorf("StateDaysKeptMax = %d, want it below the %d-day wrap", StateDaysKeptMax, wrapDays)
	}
	if _, err := PruneState(root, pruneNow, PruneOptions{Days: StateDaysKeptMax}); err != nil {
		t.Errorf("PruneState at the cap: %v", err)
	}

	// The file refuses the same number at its own line.
	_, err := parseSettings("state-days-kept 106752\n")
	want := `line 1: state-days-kept wants at most 36500 days, got "106752"`
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
}

// TestPruneStateNeverFollowsASymlinkedTreeRoot proves the claim at the top of
// the walk: subdirs filters links among the entries it lists but cannot see the
// directory it was handed, so a sessions or scratch tree that is itself a link
// has to be refused before it is entered.
func TestPruneStateNeverFollowsASymlinkedTreeRoot(t *testing.T) {
	for _, tree := range []string{"sessions", "scratch"} {
		t.Run(tree, func(t *testing.T) {
			state := t.TempDir()
			outside := t.TempDir()
			victim := filepath.Join(outside, "--somews--", "old.jsonl")
			aged(t, victim, 90*24*time.Hour)
			aged(t, filepath.Join(outside, "--somews--", "root"), 90*24*time.Hour)
			aged(t, filepath.Join(outside, "old-session", "probe.py"), 90*24*time.Hour)
			stamp(t, filepath.Join(outside, "--somews--"), 90*24*time.Hour)
			stamp(t, filepath.Join(outside, "old-session"), 90*24*time.Hour)

			if err := os.Symlink(outside, filepath.Join(state, tree)); err != nil {
				t.Fatal(err)
			}

			got, err := PruneState(state, pruneNow, PruneOptions{Days: 30})
			if err != nil {
				t.Fatalf("PruneState: %v", err)
			}
			if !treeExists(victim) {
				t.Errorf("a file outside the state root is gone, want the walk to refuse a linked %s tree: %v", tree, got.Removed)
			}
			if !treeExists(filepath.Join(outside, "old-session", "probe.py")) {
				t.Errorf("a file in a linked %s tree is gone, want the tree skipped", tree)
			}
			if len(got.Removed) != 0 {
				t.Errorf("Removed = %v, want nothing: a linked tree is never entered", got.Removed)
			}
			// The link itself is still there: the tree is skipped, not unlinked.
			if info, err := os.Lstat(filepath.Join(state, tree)); err != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Errorf("the linked %s root is gone or no longer a link", tree)
			}
		})
	}
}

// TestPruneStateLeavesALinkInAWorkspaceDirectory proves the workspace side
// obeys the same rule the scratch side does: a directory holding a symlink is
// left alone rather than removed, so the link is never taken with the
// directory. The target is untouched either way, because RemoveAll does not
// follow, so what this pins is the link's own survival.
func TestPruneStateLeavesALinkInAWorkspaceDirectory(t *testing.T) {
	state := t.TempDir()
	ws := filepath.Join(state, "sessions", "--ws--")
	aged(t, filepath.Join(ws, "20250101-000000.jsonl"), 90*24*time.Hour)
	aged(t, filepath.Join(ws, "root"), 90*24*time.Hour)
	stamp(t, ws, 90*24*time.Hour)
	outside := t.TempDir()
	aged(t, filepath.Join(outside, "keep.txt"), 90*24*time.Hour)

	link := filepath.Join(ws, "data")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}

	got, err := PruneState(state, pruneNow, PruneOptions{Days: 30})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if !treeExists(filepath.Join(outside, "keep.txt")) {
		t.Error("a file outside the state root is gone, want the link's target never touched")
	}
	if _, err := os.Lstat(link); err != nil {
		t.Errorf("the symlink is gone, want a directory holding a link left alone: %v", got.Removed)
	}
	// The old log still went: the link spares the directory, not the logs.
	if treeExists(filepath.Join(ws, "20250101-000000.jsonl")) {
		t.Error("the old log is still there, want it removed")
	}
}

// TestPruneStateRefusesAStampThatIsASymlink proves the one path that writes
// under the state root cannot be steered by a link. A link planted at
// prune.stamp's name must be neither read nor written: Stat would follow it and
// read the target's age, and O_TRUNC would then truncate the file it names,
// outside the state root.
func TestPruneStateRefusesAStampThatIsASymlink(t *testing.T) {
	root, oldLog, _, _, _ := pruneStateRoot(t)
	outside := t.TempDir()
	precious := filepath.Join(outside, "precious.txt")
	if err := os.WriteFile(precious, []byte("precious\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The target is 400 days old, which is what gets past a Stat-based gate and
	// lets the truncation happen. With a fresh target the pass was skipped and
	// the bug was invisible.
	ancient := pruneNow.Add(-400 * 24 * time.Hour)
	if err := os.Chtimes(precious, ancient, ancient); err != nil {
		t.Fatal(err)
	}
	stamp := filepath.Join(root, pruneStamp)
	if err := os.Symlink(precious, stamp); err != nil {
		t.Fatal(err)
	}

	got, err := PruneState(root, pruneNow, PruneOptions{Days: 30})
	if err == nil {
		t.Fatal("a symlinked stamp was written through, want a refusal")
	}
	b, rerr := os.ReadFile(precious)
	if rerr != nil {
		t.Fatalf("read the target: %v", rerr)
	}
	if string(b) != "precious\n" {
		t.Errorf("the target outside the state root now holds %q, want it untouched", b)
	}
	// The link is still a link: the write refuses, it does not unlink.
	if info, lerr := os.Lstat(stamp); lerr != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the symlinked stamp is gone or no longer a link: %v %v", info, lerr)
	}
	// The walk still ran: the old log went.
	if treeExists(oldLog) {
		t.Error("the old log is still there, want the walk to run and only the write refused")
	}
	_ = got
}

// TestPruneStateNeverRemovesASymlinkedPage proves the page beside an old log
// follows the same rule as the scratch tree and the workspace directory: a
// link is never removed. Lstat alone reports a link as present, so the old
// code unlinked it with the log.
func TestPruneStateNeverRemovesASymlinkedPage(t *testing.T) {
	state := t.TempDir()
	ws := filepath.Join(state, "sessions", "--ws--")
	oldLog := filepath.Join(ws, "20250101-000000.jsonl")
	aged(t, oldLog, 90*24*time.Hour)
	aged(t, filepath.Join(ws, "root"), 90*24*time.Hour)
	stamp(t, ws, 90*24*time.Hour)

	outside := t.TempDir()
	target := filepath.Join(outside, "target.html")
	aged(t, target, 90*24*time.Hour)
	link := filepath.Join(ws, "20250101-000000.timeline.html")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	got, err := PruneState(state, pruneNow, PruneOptions{Days: 30})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if treeExists(oldLog) {
		t.Error("the old log is still there, want it removed")
	}
	if _, err := os.Lstat(link); err != nil {
		t.Errorf("the symlinked page is gone, want a link left alone: %v", got.Removed)
	}
	if !treeExists(target) {
		t.Error("the link's target is gone, want it never touched")
	}
	// The directory goes with its last log: a link inside it reports linked in
	// newest, so the directory is spared as it is for any directory holding one.
	if !treeExists(ws) {
		t.Error("the workspace directory is gone, want it spared: it holds a link")
	}
}

// TestPruneStateRemovesAnOrphan proves the leak the setting exists to stop: a
// workspace directory whose logs went in an earlier pass, and a page whose log
// has already gone, are both judged on their own ModTime and both go once old.
func TestPruneStateRemovesAnOrphan(t *testing.T) {
	state := t.TempDir()
	// A directory holding only an old root file: its last log went in an
	// earlier pass.
	orphan := filepath.Join(state, "sessions", "--orphan--")
	aged(t, filepath.Join(orphan, "root"), 400*24*time.Hour)
	stamp(t, orphan, 400*24*time.Hour)
	// A directory holding an old page with no log beside it, and a young root
	// file, so the directory itself is inside the window and stays: the page has
	// to go on its own stamp and nothing else can take it.
	pageOrphan := filepath.Join(state, "sessions", "--orphan-page--")
	aged(t, filepath.Join(pageOrphan, "20250101-000000.timeline.html"), 400*24*time.Hour)
	aged(t, filepath.Join(pageOrphan, "root"), 2*24*time.Hour)
	stamp(t, pageOrphan, 2*24*time.Hour)
	// A young orphan stays: the window is not up for it.
	youngOrphan := filepath.Join(state, "sessions", "--young-orphan--")
	aged(t, filepath.Join(youngOrphan, "root"), 2*24*time.Hour)
	stamp(t, youngOrphan, 2*24*time.Hour)

	got, err := PruneState(state, pruneNow, PruneOptions{Days: 30})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if treeExists(orphan) {
		t.Errorf("an orphan workspace directory survived with no log in it: %v", got.Removed)
	}
	if treeExists(filepath.Join(pageOrphan, "20250101-000000.timeline.html")) {
		t.Errorf("an orphan page survived with no log beside it: %v", got.Removed)
	}
	if !treeExists(pageOrphan) {
		t.Error("the workspace directory with a young root file is gone, want it kept")
	}
	if !treeExists(youngOrphan) {
		t.Error("a young orphan directory is gone, want it kept: it is inside the window")
	}
	// A young orphan page stays too.
	state2 := t.TempDir()
	ws2 := filepath.Join(state2, "sessions", "--ws--")
	aged(t, filepath.Join(ws2, "old.timeline.html"), 2*24*time.Hour)
	stamp(t, ws2, 2*24*time.Hour)
	if _, err := PruneState(state2, pruneNow, PruneOptions{Days: 30}); err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if !treeExists(filepath.Join(ws2, "old.timeline.html")) {
		t.Error("a young orphan page is gone, want it kept: it is inside the window")
	}
}

// TestPruneStateSparesALogAnotherRunOpened proves the window means what the
// docs say: nobody opened this log inside state-days-kept. Opening a log
// touches it, so a log another pane holds open is never older than that pane's
// open time, and a pass with a keep list that names only its own session leaves
// it alone.
func TestPruneStateSparesALogAnotherRunOpened(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "sessions", "--shared--")
	held := filepath.Join(ws, "20260101-000000.jsonl")
	aged(t, held, 40*24*time.Hour)

	// Pane 1 opens the old log. That open is the touch.
	s, err := OpenSession(ws, "20260101-000000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	// Pane 2 is a different run in a different workspace: its keep list names
	// its own session root only, so nothing about pane 1's log is spared by name.
	other := filepath.Join(root, "sessions", "--other--")
	if _, err := PruneState(root, time.Now(), PruneOptions{
		Days: 30,
		Keep: []string{other},
	}); err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if !treeExists(held) {
		t.Error("the walk removed a log another run holds open, want it spared: its open touched it")
	}
}

// TestPruneStateRemovesADirectoryThisPassEmptied proves the other half of the
// directory rule: a workspace directory whose last log this pass removed goes,
// because nothing is left inside it to be younger than the window. Removing the
// log resets the directory's own stamp to now, so the directory cannot be
// judged on that stamp; the emptiness is what decides it.
func TestPruneStateRemovesADirectoryThisPassEmptied(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "sessions", "--ws--")
	aged(t, filepath.Join(ws, "20250101-000000.jsonl"), 90*24*time.Hour)
	stamp(t, ws, 90*24*time.Hour)

	got, err := PruneState(root, pruneNow, PruneOptions{Days: 30})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if treeExists(ws) {
		t.Errorf("an old directory this pass emptied of its last log survived: %v", got.Removed)
	}
}

// TestPruneStateJudgesAnEmptyDirectoryOnItsOwnStamp proves the caller's side of
// the zero youngest: a directory that was already empty when the pass arrived
// has nothing inside to judge, so its own stamp decides, and a freshly made one
// is spared while an old one goes.
func TestPruneStateJudgesAnEmptyDirectoryOnItsOwnStamp(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "sessions", "--ws--")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}

	if got, err := PruneState(root, pruneNow, PruneOptions{Days: 30}); err != nil {
		t.Fatalf("PruneState: %v", err)
	} else if !treeExists(ws) {
		t.Errorf("a freshly made empty directory was taken: %v", got.Removed)
	}

	stamp(t, ws, 90*24*time.Hour)
	if got, err := PruneState(root, pruneNow.Add(48*time.Hour), PruneOptions{Days: 30}); err != nil {
		t.Fatalf("PruneState: %v", err)
	} else if treeExists(ws) {
		t.Errorf("an old empty directory survived: %v", got.Removed)
	}
}

// TestPruneStateKeepsAYoungPageAndItsDirectory proves the count the report
// keeps is true: a page inside the window is counted kept, so it must not then
// be removed in the same pass with the directory around it.
func TestPruneStateKeepsAYoungPageAndItsDirectory(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "sessions", "--ws--")
	oldLog := filepath.Join(ws, "20250101-000000.jsonl")
	aged(t, oldLog, 90*24*time.Hour)
	// A page with no log beside it, inside the window.
	youngPage := filepath.Join(ws, "20250102-000000.timeline.html")
	aged(t, youngPage, 2*24*time.Hour)
	stamp(t, ws, 2*24*time.Hour)

	got, err := PruneState(root, pruneNow, PruneOptions{Days: 30})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if treeExists(oldLog) {
		t.Error("the old log is still there, want it removed")
	}
	if !treeExists(youngPage) {
		t.Errorf("a page inside the window is gone, want it kept: %v", got.Removed)
	}
	if !treeExists(ws) {
		t.Error("the workspace directory is gone, want it kept: it holds a young page")
	}
	// Two things stayed: the page, counted when the entry loop judged it inside
	// the window, and the directory the pass then refused to remove.
	if got.Kept != 2 {
		t.Errorf("Kept = %d, want 2: the young page and the directory it holds", got.Kept)
	}
}

// TestPruneStateNeverRemovesANamedPage proves the Keep contract at the page
// removal: a page the caller names is spared itself, even when its log goes. The
// door names a log and its page together so it never reaches this, but Keep is
// exported and its doc says a named path is spared.
func TestPruneStateNeverRemovesANamedPage(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "sessions", "--ws--")
	oldLog := filepath.Join(ws, "20250101-000000.jsonl")
	page := filepath.Join(ws, "20250101-000000.timeline.html")
	aged(t, oldLog, 90*24*time.Hour)
	aged(t, page, 90*24*time.Hour)
	stamp(t, ws, 90*24*time.Hour)

	// The log is not named, so it goes; the page beside it is named, so it stays.
	got, err := PruneState(root, pruneNow, PruneOptions{Days: 30, Keep: []string{page}})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if treeExists(oldLog) {
		t.Error("the old log is still there, want it removed")
	}
	if !treeExists(page) {
		t.Errorf("the page named in Keep was deleted with its log: %v", got.Removed)
	}
}

// TestPruneStateNeverRemovesANamedFileInAScratchDir proves the same contract at
// the scratch tree's RemoveAll: an old scratch directory is spared while it
// holds a path the caller named, the way it is spared while it holds a symlink.
func TestPruneStateNeverRemovesANamedFileInAScratchDir(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "scratch", "--ws--", "s1")
	named := filepath.Join(dir, "keep.bin")
	aged(t, named, 90*24*time.Hour)
	aged(t, filepath.Join(dir, "other.bin"), 90*24*time.Hour)
	stamp(t, dir, 90*24*time.Hour)
	ws := filepath.Dir(dir)
	stamp(t, ws, 90*24*time.Hour)

	got, err := PruneState(root, pruneNow, PruneOptions{Days: 30, Keep: []string{named}})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if !treeExists(named) {
		t.Errorf("a named scratch file was removed with its directory: %v", got.Removed)
	}
	if !treeExists(dir) {
		t.Error("the scratch directory holding a named file is gone, want it spared: RemoveAll would take the named file")
	}
	if !treeExists(filepath.Join(dir, "other.bin")) {
		t.Error("a sibling file is gone, want the whole directory spared")
	}
}

// TestPruneStateNeverRemovesANamedRootFile proves the contract at the workspace
// directory's RemoveAll: a workspace directory with no log left is spared while
// it holds a path the caller named, the way it is spared while it holds a
// symlink.
func TestPruneStateNeverRemovesANamedRootFile(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "sessions", "--ws--")
	oldLog := filepath.Join(ws, "20250101-000000.jsonl")
	rootFile := filepath.Join(ws, "root")
	aged(t, oldLog, 90*24*time.Hour)
	aged(t, rootFile, 90*24*time.Hour)
	stamp(t, ws, 90*24*time.Hour)

	got, err := PruneState(root, pruneNow, PruneOptions{Days: 30, Keep: []string{rootFile}})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if treeExists(oldLog) {
		t.Error("the old log is still there, want it removed")
	}
	if !treeExists(rootFile) {
		t.Errorf("a named root file was removed with its workspace directory: %v", got.Removed)
	}
	if !treeExists(ws) {
		t.Error("the workspace directory holding a named file is gone, want it spared: RemoveAll would take the named file")
	}
}

// TestPruneStateCountsANamedPageOnce proves the report is honest about a named
// page: one page survives its old log, counted once and not twice. The page was
// counted once when removePage spared it and again when the entry loop reached
// it through the orphan branch, which is one survivor counted twice. The
// directory it sits in stays too, so Kept reads 2: the page and the directory.
func TestPruneStateCountsANamedPageOnce(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "sessions", "--ws--")
	oldLog := filepath.Join(ws, "20250101-000000.jsonl")
	page := filepath.Join(ws, "20250101-000000.timeline.html")
	aged(t, oldLog, 90*24*time.Hour)
	aged(t, page, 90*24*time.Hour)
	stamp(t, ws, 90*24*time.Hour)

	got, err := PruneState(root, pruneNow, PruneOptions{Days: 30, Keep: []string{page}})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if !treeExists(page) {
		t.Fatalf("the named page is gone, want it kept: %v", got.Removed)
	}
	if got.Kept != 2 {
		t.Errorf("Kept = %d, want 2: the page once, and the directory it holds", got.Kept)
	}
}

// TestPruneStateCountsANamedPageThatNeverExisted proves the other half: a page
// named in Keep that was never on disk spares nothing, so it must not be counted
// as kept. The old code counted it when removePage spared the name and the entry
// loop never saw it.
func TestPruneStateCountsANamedPageThatNeverExisted(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "sessions", "--ws--")
	oldLog := filepath.Join(ws, "20250101-000000.jsonl")
	aged(t, oldLog, 90*24*time.Hour)
	stamp(t, ws, 90*24*time.Hour)
	// The page is named in Keep but is not on disk.
	missing := filepath.Join(ws, "20250101-000000.timeline.html")

	got, err := PruneState(root, pruneNow, PruneOptions{Days: 30, Keep: []string{missing}})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if treeExists(missing) {
		t.Fatal("the page that never existed is somehow on disk")
	}
	if got.Kept != 0 {
		t.Errorf("Kept = %d, want 0: nothing stayed", got.Kept)
	}
}

// TestPruneStateCountsADirectoryKeptWhole proves the count for the first of the
// four workspace returns: a directory the caller named stayed, and Kept counts
// directories as well as logs and pages.
func TestPruneStateCountsADirectoryKeptWhole(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "sessions", "--ws--")
	aged(t, filepath.Join(ws, "root"), 90*24*time.Hour)
	stamp(t, ws, 90*24*time.Hour)

	got, err := PruneState(root, pruneNow, PruneOptions{Days: 30, KeepWhole: []string{ws}})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if !treeExists(ws) {
		t.Fatalf("the kept directory is gone: %v", got.Removed)
	}
	if got.Kept != 1 {
		t.Errorf("Kept = %d, want 1: the directory that stayed", got.Kept)
	}
}

// TestPruneStateCountsADirectoryHoldingAKeptLog proves the second: a directory
// whose log was inside the window stays with it, and Kept counts both.
func TestPruneStateCountsADirectoryHoldingAKeptLog(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "sessions", "--ws--")
	aged(t, filepath.Join(ws, "20260319-000000.jsonl"), 2*24*time.Hour)
	aged(t, filepath.Join(ws, "root"), 2*24*time.Hour)
	stamp(t, ws, 2*24*time.Hour)

	got, err := PruneState(root, pruneNow, PruneOptions{Days: 30})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if !treeExists(ws) {
		t.Fatalf("the directory holding a young log is gone: %v", got.Removed)
	}
	if got.Kept != 2 {
		t.Errorf("Kept = %d, want 2: the young log and the directory holding it", got.Kept)
	}
}

// TestPruneStateCountsADirectorySparedByALink proves the third: a directory
// holding a symlink is left alone, and Kept counts the directory.
func TestPruneStateCountsADirectorySparedByALink(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "sessions", "--ws--")
	aged(t, filepath.Join(ws, "20250101-000000.jsonl"), 90*24*time.Hour)
	stamp(t, ws, 90*24*time.Hour)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(ws, "data")); err != nil {
		t.Fatal(err)
	}

	got, err := PruneState(root, pruneNow, PruneOptions{Days: 30})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if !treeExists(ws) {
		t.Fatalf("the directory holding a symlink is gone: %v", got.Removed)
	}
	if got.Kept != 1 {
		t.Errorf("Kept = %d, want 1: the directory spared by its link", got.Kept)
	}
}

// TestPruneStateCountsAPageBesideALiveLog proves the fourth: a page whose log is
// still there is skipped by the page branch, and Kept counts the page, the log
// and the directory.
func TestPruneStateCountsAPageBesideALiveLog(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "sessions", "--ws--")
	aged(t, filepath.Join(ws, "20260319-000000.jsonl"), 2*24*time.Hour)
	aged(t, filepath.Join(ws, "20260319-000000.timeline.html"), 2*24*time.Hour)
	aged(t, filepath.Join(ws, "root"), 2*24*time.Hour)
	stamp(t, ws, 2*24*time.Hour)

	got, err := PruneState(root, pruneNow, PruneOptions{Days: 30})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if !treeExists(ws) {
		t.Fatalf("the directory is gone: %v", got.Removed)
	}
	if got.Kept != 3 {
		t.Errorf("Kept = %d, want 3: the young log, the page beside it and the directory", got.Kept)
	}
}

// TestPruneStateCountsTheDoorsOwnDirectory pins the shape the door actually
// sends: the workspace sessions directory goes in Keep, its old log goes, the
// directory stays, and Kept counts that directory. Before this unit the count
// read 0 here, which is the review's last repro.
func TestPruneStateCountsTheDoorsOwnDirectory(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "sessions", "--ws--")
	aged(t, filepath.Join(ws, "20250101-000000.jsonl"), 90*24*time.Hour)
	stamp(t, ws, 90*24*time.Hour)

	got, err := PruneState(root, pruneNow, PruneOptions{Days: 30, Keep: []string{ws}})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if !treeExists(ws) {
		t.Fatalf("the kept directory is gone: %v", got.Removed)
	}
	if got.Kept != 1 {
		t.Errorf("Kept = %d, want 1: the directory that stayed", got.Kept)
	}
}

// TestPruneStateCountsPagesInAKeptWholeDirectory proves the count inside a
// KeepWhole directory covers its pages, not only its logs. Two logs and their
// two pages stay, and the directory with them, so Kept reads 5.
func TestPruneStateCountsPagesInAKeptWholeDirectory(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "sessions", "--ws--")
	for _, name := range []string{
		"20250101-000000.jsonl", "20250101-000001.jsonl",
		"20250101-000000.timeline.html", "20250101-000001.timeline.html",
	} {
		aged(t, filepath.Join(ws, name), 90*24*time.Hour)
	}
	stamp(t, ws, 90*24*time.Hour)

	got, err := PruneState(root, pruneNow, PruneOptions{Days: 30, KeepWhole: []string{ws}})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if len(got.Removed) != 0 {
		t.Fatalf("Removed = %v, want nothing: a whole directory stays", got.Removed)
	}
	if got.Kept != 5 {
		t.Errorf("Kept = %d, want 5: two logs, their two pages and the directory", got.Kept)
	}
}

// TestPruneStateCountsAYoungPageInAKeptWholeDirectory proves the same for a page
// the doc's first clause names outright: a page inside the window, in a
// KeepWhole directory. Log, page and directory stay, so Kept reads 3.
func TestPruneStateCountsAYoungPageInAKeptWholeDirectory(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "sessions", "--ws--")
	aged(t, filepath.Join(ws, "20260319-000000.jsonl"), 2*24*time.Hour)
	aged(t, filepath.Join(ws, "20260319-000000.timeline.html"), 2*24*time.Hour)
	stamp(t, ws, 2*24*time.Hour)

	got, err := PruneState(root, pruneNow, PruneOptions{Days: 30, KeepWhole: []string{ws}})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if len(got.Removed) != 0 {
		t.Fatalf("Removed = %v, want nothing", got.Removed)
	}
	if got.Kept != 3 {
		t.Errorf("Kept = %d, want 3: the log, the young page beside it and the directory", got.Kept)
	}
}

// TestPruneStateKeptWholeDoesNotCountAStrayFile pins the boundary the Kept doc
// draws: it names logs, pages and directories. A file that is none of those is
// not counted in the KeepWhole branch either, which is the same answer the
// general loop gives.
func TestPruneStateKeptWholeDoesNotCountAStrayFile(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "sessions", "--ws--")
	aged(t, filepath.Join(ws, "20260319-000000.jsonl"), 2*24*time.Hour)
	aged(t, filepath.Join(ws, "20260319-000000.timeline.html"), 2*24*time.Hour)
	aged(t, filepath.Join(ws, "notes.txt"), 2*24*time.Hour)
	stamp(t, ws, 2*24*time.Hour)

	got, err := PruneState(root, pruneNow, PruneOptions{Days: 30, KeepWhole: []string{ws}})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if got.Kept != 3 {
		t.Errorf("Kept = %d, want 3: the log, the page and the directory, not the stray file", got.Kept)
	}
}

// TestPruneStateKeepsASessionsTreeNamedWhole proves the exported contract at
// its widest: a tree root named in KeepWhole spares its whole tree. The
// per-directory whole check cannot reach this, because nothing under the root
// is entered while the root itself is unjudged.
func TestPruneStateKeepsASessionsTreeNamedWhole(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "sessions", "--ws--")
	oldLog := filepath.Join(ws, "20250101-000000.jsonl")
	aged(t, oldLog, 90*24*time.Hour)
	stamp(t, ws, 90*24*time.Hour)
	treeRoot := filepath.Join(root, "sessions")

	got, err := PruneState(root, pruneNow, PruneOptions{Days: 30, KeepWhole: []string{treeRoot}})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if len(got.Removed) != 0 {
		t.Fatalf("Removed = %v, want nothing: the tree root was named whole", got.Removed)
	}
	if !treeExists(oldLog) {
		t.Error("the old log is gone, want the tree named in KeepWhole spared whole")
	}
	// The count matches what the same all-young tree reads on a plain walk:
	// the log, its directory reachable through it, and the workspace directory.
	if got.Kept == 0 {
		t.Error("Kept = 0, want what stayed counted")
	}
}

// TestPruneStateKeepsAScratchTreeNamedWhole proves the same for the scratch
// tree root.
func TestPruneStateKeepsAScratchTreeNamedWhole(t *testing.T) {
	root := t.TempDir()
	session := filepath.Join(root, "scratch", "--ws--", "s1")
	aged(t, filepath.Join(session, "probe.py"), 90*24*time.Hour)
	stamp(t, session, 90*24*time.Hour)
	stamp(t, filepath.Dir(session), 90*24*time.Hour)
	treeRoot := filepath.Join(root, "scratch")

	got, err := PruneState(root, pruneNow, PruneOptions{Days: 30, KeepWhole: []string{treeRoot}})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if len(got.Removed) != 0 {
		t.Fatalf("Removed = %v, want nothing: the scratch tree root was named whole", got.Removed)
	}
	if !treeExists(session) {
		t.Error("the old scratch directory is gone, want the tree named in KeepWhole spared whole")
	}
}

// TestPruneStateKeepsBothTreesWhenTheStateRootIsNamedWhole proves the explicit
// answer for the state root: naming it in KeepWhole spares both trees, which is
// every path a pass can reach.
func TestPruneStateKeepsBothTreesWhenTheStateRootIsNamedWhole(t *testing.T) {
	root := t.TempDir()
	oldLog := filepath.Join(root, "sessions", "--ws--", "20250101-000000.jsonl")
	aged(t, oldLog, 90*24*time.Hour)
	stamp(t, filepath.Dir(oldLog), 90*24*time.Hour)
	session := filepath.Join(root, "scratch", "--ws--", "s1")
	aged(t, filepath.Join(session, "probe.py"), 90*24*time.Hour)
	stamp(t, session, 90*24*time.Hour)

	got, err := PruneState(root, pruneNow, PruneOptions{
		Days:      30,
		Keep:      []string{root},
		KeepWhole: []string{root},
	})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if len(got.Removed) != 0 {
		t.Fatalf("Removed = %v, want nothing: the state root was named whole", got.Removed)
	}
	for _, kept := range []string{oldLog, session} {
		if !treeExists(kept) {
			t.Errorf("%s is gone, want both trees spared when the state root is named whole", kept)
		}
	}
}

// TestPruneStateCountsASparedTreeLikeAPlainWalk proves the count agrees with
// the general walk: the same all-young tree reads the same Kept whether the
// tree root is named whole or the walk runs freely. The tree root itself is
// counted in neither, because the walk never judges it.
//
// Both cases carry a nested directory, because a flat tree cannot see the
// disagreement: the plain sessions walk skips a directory inside a workspace
// directory, so a counter that recursed into one would read higher under
// KeepWhole than on a plain walk.
func TestPruneStateCountsASparedTreeLikeAPlainWalk(t *testing.T) {
	sessionsTree := func() string {
		root := t.TempDir()
		ws := filepath.Join(root, "sessions", "--ws--")
		aged(t, filepath.Join(ws, "20260319-000000.jsonl"), 2*24*time.Hour)
		aged(t, filepath.Join(ws, "20260319-000000.timeline.html"), 2*24*time.Hour)
		aged(t, filepath.Join(ws, "sub", "nested.jsonl"), 2*24*time.Hour)
		stamp(t, filepath.Join(ws, "sub"), 2*24*time.Hour)
		stamp(t, ws, 2*24*time.Hour)
		return root
	}
	scratchTree := func() string {
		root := t.TempDir()
		ws := filepath.Join(root, "scratch", "--ws--")
		session := filepath.Join(ws, "s1")
		sub := filepath.Join(session, "sub")
		aged(t, filepath.Join(sub, "probe.py"), 2*24*time.Hour)
		aged(t, filepath.Join(session, "notes.jsonl"), 2*24*time.Hour)
		stamp(t, sub, 2*24*time.Hour)
		stamp(t, session, 2*24*time.Hour)
		stamp(t, ws, 2*24*time.Hour)
		return root
	}
	for _, tc := range []struct {
		name string
		tree string
		root func() string
	}{
		{"sessions with a nested directory", "sessions", sessionsTree},
		{"scratch with a nested directory and a .jsonl-named file", "scratch", scratchTree},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plain, err := PruneState(tc.root(), pruneNow, PruneOptions{Days: 30})
			if err != nil {
				t.Fatalf("PruneState: %v", err)
			}
			kept := tc.root()
			whole, err := PruneState(kept, pruneNow, PruneOptions{
				Days:      30,
				KeepWhole: []string{filepath.Join(kept, tc.tree)},
			})
			if err != nil {
				t.Fatalf("PruneState: %v", err)
			}
			if whole.Kept != plain.Kept {
				t.Errorf("Kept = %d under KeepWhole on the tree root, want %d as a plain walk reads", whole.Kept, plain.Kept)
			}
		})
	}
}

// TestPruneStateCountsANestedScratchSubtreeKeptWhole proves the scratch whole
// branch counts the subtree it spares, not only the directory it was handed.
// The write tool makes nested directories under the session's scratch directory
// through os.MkdirAll, so this is the shape the door actually sends.
func TestPruneStateCountsANestedScratchSubtreeKeptWhole(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "scratch", "--ws--")
	session := filepath.Join(ws, "s1")
	sub := filepath.Join(session, "sub")
	aged(t, filepath.Join(sub, "probe.py"), 90*24*time.Hour)
	stamp(t, sub, 90*24*time.Hour)
	stamp(t, session, 90*24*time.Hour)
	stamp(t, ws, 90*24*time.Hour)

	got, err := PruneState(root, pruneNow, PruneOptions{
		Days:      30,
		Keep:      []string{ws},
		KeepWhole: []string{session},
	})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if len(got.Removed) != 0 {
		t.Fatalf("Removed = %v, want nothing", got.Removed)
	}
	// The three directories the plain walk would count: the workspace dir, the
	// session dir and the sub directory. The plain scratch walk counts no file.
	if got.Kept != 3 {
		t.Errorf("Kept = %d, want 3: the workspace, session and sub directories", got.Kept)
	}
}

// TestPruneStateCountsANestedScratchDirLikeAPlainWalk proves the parity at the
// directory the door puts in KeepWhole: the same nested scratch tree reads the
// same Kept whether that session directory is named whole or the walk runs
// freely. Before this unit the whole branch read one lower.
func TestPruneStateCountsANestedScratchDirLikeAPlainWalk(t *testing.T) {
	build := func() string {
		root := t.TempDir()
		ws := filepath.Join(root, "scratch", "--ws--")
		session := filepath.Join(ws, "s1")
		sub := filepath.Join(session, "sub")
		aged(t, filepath.Join(sub, "probe.py"), 2*24*time.Hour)
		stamp(t, sub, 2*24*time.Hour)
		stamp(t, session, 2*24*time.Hour)
		stamp(t, ws, 2*24*time.Hour)
		return root
	}
	plain, err := PruneState(build(), pruneNow, PruneOptions{Days: 30})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	root := build()
	whole, err := PruneState(root, pruneNow, PruneOptions{
		Days:      30,
		KeepWhole: []string{filepath.Join(root, "scratch", "--ws--", "s1")},
	})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if whole.Kept != plain.Kept {
		t.Errorf("Kept = %d under KeepWhole on the session dir, want %d as a plain walk reads", whole.Kept, plain.Kept)
	}
}

// TestPruneStateLeavesNotesAlone proves a note is not state. The walk is two
// trees, sessions/ and scratch/, and notes/ is neither, so a full pass that
// removes an old log and an old scratch directory still leaves a notes
// directory older than the window with every note in it.
func TestPruneStateLeavesNotesAlone(t *testing.T) {
	root, oldLog, _, oldScratch, _ := pruneStateRoot(t)
	notes := filepath.Join(root, "notes", "--old--")
	note := filepath.Join(notes, "20260101-000000.md")
	aged(t, note, 40*24*time.Hour)
	stamp(t, notes, 40*24*time.Hour)
	stamp(t, filepath.Join(root, "notes"), 40*24*time.Hour)

	got, err := PruneState(root, pruneNow, PruneOptions{Days: 30})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	// The pass really walked: the old trees it owns are gone.
	if treeExists(oldLog) || treeExists(oldScratch) {
		t.Fatalf("pass removed nothing: log=%v scratch=%v", treeExists(oldLog), treeExists(oldScratch))
	}
	if !treeExists(note) || !treeExists(notes) {
		t.Fatalf("the notes tree went: note=%v dir=%v, removed=%v", treeExists(note), treeExists(notes), got.Removed)
	}
	b, err := os.ReadFile(note)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "x\n" {
		t.Fatalf("note body = %q, want it untouched", b)
	}
	for _, r := range got.Removed {
		if strings.HasPrefix(r, "notes") {
			t.Fatalf("Removed names %q, want no notes path", r)
		}
	}
}
