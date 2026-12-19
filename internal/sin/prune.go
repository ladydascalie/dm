package sin

// The state pruner: sin trims its own state root. Nothing else deletes a
// session log or a scratch directory, so without this the tree only grows, and
// the operator's one lever over both is state-days-kept.
//
// The rule is ModTime and nothing else: a log nobody has written inside the
// window is gone, the timeline page beside it goes with it, and so does a
// scratch directory nobody has filled. The deletion is a real os.Remove or
// os.RemoveAll, never a trash, because a file in a trash is a file still on the
// disk and bounded disk is the point of the setting.
//
// The clock and the root are parameters, so a test drives every rule in a temp
// directory with os.Chtimes: no sleeping, no real state, no second clock.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// pruneStamp is the file under the state root that records the last pass. Its
// ModTime is the time the next pass reads, so a pass runs at most once a day:
// twenty panes starting together walk the tree once, not twenty times.
//
// The stamp is the state root's own file, and the walk only ever enters the
// sessions and scratch trees, so the stamp is outside the set the walk prunes.
const pruneStamp = "prune.stamp"

// pruneInterval is how long one pass keeps the next one away: a day, whatever
// the window is. The window says what may go; the interval says how often sin
// looks.
const pruneInterval = 24 * time.Hour

// StateDaysKeptDefault is the window a config that names no state-days-kept
// runs at. It is a default and not a cap: the file sets any count of a day or
// more, and there is no value that turns the pruner off.
const StateDaysKeptDefault = 30

// StateDaysKeptMax is the largest window a file may name and the largest a pass
// accepts. A time.Duration holds about 106751 days, so a window past that wraps:
// the negation lands the cutoff in the future and every log reads as old, which
// deletes the whole tree. The cap sits at a hundred years, well inside the
// wrap, and no window that long is a window at all.
const StateDaysKeptMax = 36500

// PruneReport is what one pass did: the paths it removed and how much of the
// tree was young enough, or named, to stay.
type PruneReport struct {
	// Removed is every path the pass deleted, relative to the state root, in
	// the order the walk found it. A directory's row stands for the whole
	// subtree it took, the workspace directory's root file included.
	Removed []string
	// Kept is how many things stayed: every log, timeline page and directory
	// that was inside the window, was one this run named, or held something that
	// was, counted once each. A directory that stayed is one of them, so a
	// directory the caller named reads as kept even when every log in it went.
	// What the pass removed is Removed, not a subtraction from this.
	Kept int
	// Skipped reports that the stamp is younger than a day, so the pass walked
	// nothing and the other two fields are empty.
	Skipped bool
}

// PruneOptions is what one pass needs beyond the state root and the clock: the
// window in days, and the paths under the state root that must survive it
// whatever their age.
type PruneOptions struct {
	// Days is state-days-kept: how old a log or a scratch directory must be
	// before the pass removes it. Below one is refused, so there is no off
	// switch and no value that means "keep nothing"; above StateDaysKeptMax it
	// is refused too, because a window that wide wraps a Duration.
	Days int
	// Keep names paths under the state root that are spared themselves while
	// their children are still judged: the log this run holds open, the page
	// beside it, and the workspace scratch directory this run writes into. Use
	// KeepWhole for a path whose whole subtree must survive.
	//
	// A named path also holds the directory that contains it: an os.RemoveAll
	// takes a whole subtree, so a directory is spared while anything inside it
	// is named, the same way it is spared while it holds a symlink. A named path
	// is therefore never deleted, by its own removal or by its parent's.
	Keep []string
	// KeepWhole names paths under the state root that stay with everything
	// under them, whatever the age of anything inside. That is the session's own
	// scratch directory, where this run writes, and the workspace's session
	// directory on a door that has opened no log yet: a `--resume` picker fills
	// from that directory, so removing a log would empty a row the operator is
	// about to pick. A path in Keep alone is spared itself while its children
	// are still judged, which is how a kept workspace scratch directory lets an
	// old session directory under it go.
	//
	// A tree root counts as a path here, which its children alone could not
	// promise: the walk asks before it enters sessions/ and scratch/, so naming
	// either root spares its whole tree. Naming the state root itself spares
	// both trees, which is every path a pass can reach.
	KeepWhole []string
}

// PruneState removes what sin left in state older than the window, by ModTime
// and nothing else. state is the state root and now is the clock, so a test
// drives the whole rule in a temp directory and a pass never reads a second
// clock.
//
// A kept workspace directory is spared while its old logs still go, so a
// directory a run is about to write a log into cannot be deleted under it. A
// kept scratch directory is spared whole, so the files this run is writing stay
// whatever their age.
//
// A window below one is refused rather than read as an off switch: there is no
// off switch, and zero would mean every log is old. A window above
// StateDaysKeptMax is refused, because a Duration wraps and the cutoff would
// land in the future. A symlink is never followed, and the target it names is
// never touched, so the walk cannot leave the tree it was given.
func PruneState(state string, now time.Time, o PruneOptions) (PruneReport, error) {
	if state == "" {
		return PruneReport{}, errors.New("prune: no state root")
	}
	if o.Days < 1 {
		return PruneReport{}, fmt.Errorf("prune: state-days-kept %d is below one", o.Days)
	}
	if o.Days > StateDaysKeptMax {
		return PruneReport{}, fmt.Errorf("prune: state-days-kept %d is above %d", o.Days, StateDaysKeptMax)
	}
	stamp := filepath.Join(state, pruneStamp)
	if freshStamp(stamp, now) {
		return PruneReport{Skipped: true}, nil
	}
	p := &pruner{
		root:   state,
		cutoff: now.Add(-time.Duration(o.Days) * pruneInterval),
		keep:   make(map[string]bool, len(o.Keep)),
		whole:  make(map[string]bool, len(o.KeepWhole)),
	}
	for _, k := range o.Keep {
		p.keep[filepath.Clean(k)] = true
	}
	for _, k := range o.KeepWhole {
		p.whole[filepath.Clean(k)] = true
	}
	p.pruneSessions()
	p.pruneScratch()
	// The stamp records the pass, so the next pane to start leaves the tree
	// alone. A stamp that cannot be written is a pass that runs again next
	// time, which costs a walk and loses nothing.
	if err := writeStamp(stamp, now); err != nil {
		p.errs = append(p.errs, err)
	}
	return p.report, errors.Join(p.errs...)
}

// freshStamp reports whether the stamp is younger than a day, which is what
// holds a pass to one a day. A stamp that is absent or unreadable is no answer
// and the pass runs; a stamp ahead of the clock counts as fresh, so a skewed
// clock never turns the gate off.
//
// The stamp is read with Lstat and never through a link. Stat would follow a
// link planted at the stamp's name and answer with the mtime of the file it
// names, so a link to an old file outside the state root would read as a stale
// stamp and start a pass, and the write half would then truncate that file. A
// link is neither read nor written: it is no answer, so the pass is held off
// nowhere and the write below refuses.
func freshStamp(stamp string, now time.Time) bool {
	info, err := os.Lstat(stamp)
	if err != nil {
		return false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	return now.Sub(info.ModTime()) < pruneInterval
}

// writeStamp records the pass at now. The ModTime is set from the clock it was
// given and not from the host's, so a test proves the gate without waiting a
// day and a pass on a skewed clock writes the time it pruned at.
//
// O_NOFOLLOW makes the open itself refuse a symlink, so there is no window
// between a check and the write in which a link could be put in the stamp's
// place. The time is then set on the open descriptor with Futimes and not by
// path: os.Chtimes would follow a link, and the descriptor we hold is the file
// we opened and nothing else. This is the one path that writes under the state
// root, so it is the one path that must not be steerable by a link.
func writeStamp(stamp string, now time.Time) error {
	f, err := os.OpenFile(stamp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		return fmt.Errorf("prune stamp %s: %w", stamp, err)
	}
	tv := []syscall.Timeval{syscall.NsecToTimeval(now.UnixNano()), syscall.NsecToTimeval(now.UnixNano())}
	if err := syscall.Futimes(int(f.Fd()), tv); err != nil {
		_ = f.Close()
		return fmt.Errorf("prune stamp %s: %w", stamp, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("prune stamp %s: %w", stamp, err)
	}
	return nil
}

// pruner is one pass over the state root. The walk is two trees: the sessions
// tree, where a log is the unit, and the scratch tree, where a directory is.
type pruner struct {
	root   string
	cutoff time.Time
	keep   map[string]bool
	whole  map[string]bool
	report PruneReport
	errs   []error
}

// pruneSessions walks sessions/<workspace>/. A log older than the window goes,
// the page beside it goes with it, and the workspace directory goes when its
// last log has.
//
// The tree root is checked for a symlink before it is entered. subdirs leaves a
// link out among the entries it lists, but it cannot see the directory it was
// handed, so a sessions tree that is itself a link must be refused here or the
// walk leaves the state root on the first step.
//
// A tree the caller named in KeepWhole is spared here, at the walk's entry: the
// per-directory whole check cannot help, because nothing under the root is ever
// reached while the root itself is unjudged.
func (p *pruner) pruneSessions() {
	root := filepath.Join(p.root, "sessions")
	if p.linkedRoot(root) {
		return
	}
	if p.wholeTree(root) {
		p.countSessionsWhole(root)
		return
	}
	for _, ws := range p.subdirs(root) {
		p.pruneWorkspace(ws)
	}
}

// wholeTree reports whether a tree under dir was named in KeepWhole, either the
// tree root itself or the state root that holds it. The state root named in
// KeepWhole spares both trees, which is every path a pass can reach.
func (p *pruner) wholeTree(dir string) bool {
	return p.whole[filepath.Clean(dir)] || p.whole[filepath.Clean(p.root)]
}

// countSessionsWhole counts every log, page and workspace directory a plain
// sessions walk would count if the pass removed nothing. The walk is two levels
// deep, sessions/<workspace>/<file>, and pruneWorkspace skips a directory inside
// a workspace directory outright, so this does not recurse: counting a nested
// directory here would make a kept tree read higher than the same tree walked
// plainly.
//
// The tree root it is handed is not counted, only what is under it, because a
// tree root is never a directory the walk judges.
//
// It never enters a link and counts none, the rule the walk keeps everywhere.
func (p *pruner) countSessionsWhole(root string) {
	for _, ws := range p.subdirs(root) {
		p.report.Kept++
		entries, err := os.ReadDir(ws)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
				continue
			}
			name := e.Name()
			if strings.HasSuffix(name, ".jsonl") || strings.HasSuffix(name, ".timeline.html") {
				p.report.Kept++
			}
		}
	}
}

// countScratchWhole counts every directory a plain scratch walk would count if
// the pass removed nothing: every real directory under root, at any depth, and
// no files. That is what the plain scratch walk visits, pruneScratchTree
// recursing through subdirs and counting each directory it keeps, so a tree
// kept whole reads the same Kept as the same tree walked plainly.
//
// No file is counted, whatever it is called: the plain scratch walk counts a
// directory and never looks at the files inside it, so counting one here would
// break that parity.
func (p *pruner) countScratchWhole(root string) {
	for _, sub := range p.subdirs(root) {
		p.report.Kept++
		p.countScratchWhole(sub)
	}
}

// linkedRoot reports whether a tree root is a symlink, which is a tree this
// walk does not enter. A root that is absent is nothing to walk, and a root
// that cannot be read is collected as a failure and left alone.
func (p *pruner) linkedRoot(dir string) bool {
	info, err := os.Lstat(dir)
	if err != nil {
		if !os.IsNotExist(err) {
			p.fail(dir, err)
		}
		return true
	}
	return info.Mode()&os.ModeSymlink != 0
}

// pruneWorkspace prunes one workspace directory: its old logs, the page beside
// each, an old page whose log has already gone, and the directory itself once
// no log is left in it and everything still inside it is older than the window.
//
// One rule decides the directory and it covers both shapes: a directory whose
// last log this pass removed goes once its remaining entries are old, and a
// directory that already held no log when the pass arrived, an orphan whose log
// went in an earlier pass or was deleted by the picker, is judged the same way.
// Without the second shape an orphan stayed for ever, because the walk only
// ever removed a directory whose last log it removed itself. And judging on the
// entries rather than on the directory's own stamp is what keeps a young page
// safe: removing its log moves the directory's stamp to now, so its own stamp
// says nothing about the page still inside it.
func (p *pruner) pruneWorkspace(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		p.fail(dir, err)
		return
	}
	// A workspace directory the caller kept whole is the one a --resume picker
	// fills from: the operator is about to choose one of its logs, so none of
	// them may go while it chooses.
	//
	// Everything the directory holds stayed, so every log and every timeline page
	// inside it is counted, the same two kinds the loop below counts and the Kept
	// doc names. A page was missed here once because this counted only .jsonl.
	// The directory itself is counted too.
	if p.whole[filepath.Clean(dir)] {
		for _, e := range entries {
			if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
				continue
			}
			if strings.HasSuffix(e.Name(), ".jsonl") || strings.HasSuffix(e.Name(), ".timeline.html") {
				p.report.Kept++
			}
		}
		p.report.Kept++
		return
	}
	removed := 0
	for _, e := range entries {
		name := e.Name()
		// A symlink is neither judged nor removed, by the same rule the scratch
		// tree and the directory below follow: taking one would remove a link
		// that is not sin's. That covers a link standing where a page would be,
		// which Lstat alone would have unlinked with the log beside it.
		if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		path := filepath.Join(dir, name)
		switch {
		case strings.HasSuffix(name, ".jsonl"):
			info, err := e.Info()
			if err != nil {
				p.fail(path, err)
				continue
			}
			if !info.ModTime().Before(p.cutoff) || p.named(path) {
				p.report.Kept++
				continue
			}
			if !p.remove(path) {
				continue
			}
			removed++
			// The page beside the log is that log drawn, so it goes with the log
			// and not by an age of its own.
			p.removePage(strings.TrimSuffix(path, ".jsonl") + ".timeline.html")
		case strings.HasSuffix(name, ".timeline.html"):
			// A page with no log beside it is an orphan: no log's age can decide
			// it, so its own ModTime does, the way it does for a directory. A
			// page whose log is still there is left to the log's own rule.
			if _, err := os.Lstat(strings.TrimSuffix(path, ".timeline.html") + ".jsonl"); err == nil {
				// Its log is still there, so the log's own rule decided and the
				// log branch counted that log. The page stayed with it.
				p.report.Kept++
				continue
			}
			info, err := os.Lstat(path)
			if err != nil {
				// The log it belonged to went earlier in this same pass.
				continue
			}
			if !info.ModTime().Before(p.cutoff) || p.named(path) {
				p.report.Kept++
				continue
			}
			p.remove(path)
		}
	}
	// The directory goes when no log is left in it, and the root file inside it
	// goes with it: a workspace directory with no log is a name with nothing
	// behind it, and SessionRoot writes a fresh one on the next open. A
	// directory this run named is spared, because the run is about to write a
	// log into it.
	if p.named(dir) {
		p.report.Kept++
		return
	}
	left, err := os.ReadDir(dir)
	if err != nil {
		p.fail(dir, err)
		return
	}
	for _, e := range left {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
			p.report.Kept++
			return
		}
	}
	// No log is left, so the directory is judged the way a scratch directory is:
	// it goes only once everything inside it is older than the window. A page
	// the loop above counted kept is one of those things, so a page inside the
	// window holds its directory: removing the directory would take the page
	// with it and make PruneReport.Kept a lie.
	//
	// The check does double duty as before: a directory holding a symlink comes
	// back linked and is left alone, because removing it would take the link
	// with it and a link is not sin's to remove.
	youngest, linked, err := p.youngestEntry(dir)
	if err != nil {
		p.fail(dir, err)
		return
	}
	if linked || p.holdsNamed(dir) {
		p.report.Kept++
		return
	}
	if youngest.IsZero() && removed == 0 {
		// Empty when the pass arrived, so there is nothing inside to judge: its
		// own stamp decides, which is young for a directory something just made.
		info, err := os.Lstat(dir)
		if err != nil {
			p.fail(dir, err)
			return
		}
		youngest = info.ModTime()
	}
	// A zero youngest means this pass emptied the directory: nothing inside it
	// is younger than the window, and the removal reset the directory's own
	// stamp to now, so that stamp is no evidence either. It goes.
	if !youngest.Before(p.cutoff) {
		p.report.Kept++
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		p.fail(dir, err)
		return
	}
	p.record(dir)
}

// youngestEntry is the youngest ModTime among the entries directly inside dir,
// and whether any of them is a symlink. Both are reported from the entries, and
// dir's own stamp is deliberately not one of them: removing an entry moves its
// parent directory's ModTime to now, so counting the directory itself would
// make a directory this pass just shrank read as young and stay for ever.
//
// The zero time means the directory holds no entries at all: the caller decides
// what an empty directory means, because this pass emptying one and finding one
// already empty are different facts.
func (p *pruner) youngestEntry(dir string) (youngest time.Time, linked bool, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return time.Time{}, false, err
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if e.Type()&os.ModeSymlink != 0 {
			linked = true
			continue
		}
		if e.IsDir() {
			sub, subLink, err := p.newest(path)
			if err != nil {
				return youngest, linked, err
			}
			linked = linked || subLink
			if sub.After(youngest) {
				youngest = sub
			}
			continue
		}
		fi, err := e.Info()
		if err != nil {
			return youngest, linked, err
		}
		if fi.ModTime().After(youngest) {
			youngest = fi.ModTime()
		}
	}
	return youngest, linked, nil
}

// removePage removes the timeline page beside a log this pass just removed. The
// page is that log drawn, so it goes with the log and not by an age of its own.
//
// Two things spare it. A name the caller put in Keep is spared itself, which is
// the contract every removal path keeps. And a link standing at the page's name
// is left alone: the walk never removes a symlink, and Lstat alone would report
// a link as present and unlink it. That is the same rule the workspace
// directory and the scratch tree follow, and it also keeps the directory above
// from being taken, because a link left in place reports linked there.
//
// It counts nothing. The entry loop reaches the same page through its orphan
// branch a moment later and counts it there, once, whether it is named or young,
// and only if it is really on disk. Counting here as well made one surviving
// page read as two, and a name that was never on disk read as one kept page.
//
// The door never reaches the named case today, because pruneOptions names a
// log and its page together and a named log is spared before this runs. It is
// kept because Keep is exported and its doc says a named path is spared.
func (p *pruner) removePage(page string) {
	if p.named(page) {
		return
	}
	info, err := os.Lstat(page)
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		return
	}
	p.remove(page)
}

// pruneScratch walks scratch/ and removes a directory older than the window
// with everything under it. Its tree root is checked for a symlink for the same
// reason the sessions tree is, and named in KeepWhole for the same reason too.
func (p *pruner) pruneScratch() {
	root := filepath.Join(p.root, "scratch")
	if p.linkedRoot(root) {
		return
	}
	if p.wholeTree(root) {
		p.countScratchWhole(root)
		return
	}
	for _, sub := range p.subdirs(root) {
		p.pruneScratchTree(sub)
	}
}

// pruneScratchTree prunes one scratch directory.
//
// A directory is judged by the newest thing in it, not by its own stamp alone:
// a directory's own ModTime moves when an entry is added or removed and not
// when a file inside one is rewritten, so a session's directory created a month
// ago and written a minute ago is old by its own stamp and young by what is in
// it. Removing on the directory's stamp alone would therefore delete a live
// session's files, which is the one thing this walk must never do. The youngest
// ModTime anywhere in the subtree is the answer, so nothing inside the window
// goes and no directory holding it goes either.
//
// The children are judged first, so an old session directory under a young
// workspace directory still goes. A directory holding a symlink is left alone,
// because deleting it would take the link with it and a link is not sin's to
// remove.
//
// A directory the caller named in KeepWhole is spared whole and never judged:
// that is this run's own session directory, and the brief says it stays
// whatever its age. A directory merely in Keep is spared itself while its
// children are still judged, so a kept workspace directory lets an old session
// directory under it go.
func (p *pruner) pruneScratchTree(dir string) {
	if p.whole[filepath.Clean(dir)] {
		// The directory stays with everything under it, so the subtree is
		// counted the way a plain walk would have counted it: every directory
		// below, and no files. Counting only the directory itself left the
		// nested ones it spared uncounted.
		p.report.Kept++
		p.countScratchWhole(dir)
		return
	}
	if p.keep[filepath.Clean(dir)] {
		p.report.Kept++
		for _, sub := range p.subdirs(dir) {
			p.pruneScratchTree(sub)
		}
		return
	}
	for _, sub := range p.subdirs(dir) {
		p.pruneScratchTree(sub)
	}
	newest, linked, err := p.newest(dir)
	if err != nil {
		p.fail(dir, err)
		return
	}
	// A directory holding a path the caller named is spared, for the same reason
	// a directory holding a symlink is: RemoveAll takes the whole subtree, so a
	// named file inside it would go with the directory.
	if linked || p.holdsNamed(dir) || !newest.Before(p.cutoff) {
		p.report.Kept++
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		p.fail(dir, err)
		return
	}
	p.record(dir)
}

// newest is the youngest ModTime in the subtree at dir, dir's own stamp
// included, and whether the subtree holds a symlink. It never follows a link:
// a link's own Lstat is where its walk stops.
func (p *pruner) newest(dir string) (newest time.Time, linked bool, err error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return time.Time{}, false, err
	}
	newest = info.ModTime()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return newest, false, err
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if e.Type()&os.ModeSymlink != 0 {
			// A link is not judged and not followed: it only stops its directory
			// from being removed.
			linked = true
			continue
		}
		if e.IsDir() {
			sub, subLink, err := p.newest(path)
			if err != nil {
				return newest, linked, err
			}
			linked = linked || subLink
			if sub.After(newest) {
				newest = sub
			}
			continue
		}
		fi, err := e.Info()
		if err != nil {
			return newest, linked, err
		}
		if fi.ModTime().After(newest) {
			newest = fi.ModTime()
		}
	}
	return newest, linked, nil
}

// subdirs is the real directories directly under dir, in name order, with every
// symlink left out: the walk never leaves the tree it was given. A directory
// that cannot be read is no directories, which is the same answer as an absent
// one.
func (p *pruner) subdirs(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !os.IsNotExist(err) {
			p.fail(dir, err)
		}
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		out = append(out, filepath.Join(dir, e.Name()))
	}
	return out
}

// holdsNamed reports whether anything in the subtree at dir is a path the
// caller named. It is the check both RemoveAll sites make: an os.RemoveAll takes
// the whole subtree, so a named entry inside the directory would go with it,
// which is the one thing the Keep contract forbids.
//
// It walks the real entries only and never follows a link: a link is not a named
// path's parent, and the linked check beside it already spares a directory
// holding one.
func (p *pruner) holdsNamed(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if p.named(path) {
			return true
		}
		if e.IsDir() && e.Type()&os.ModeSymlink == 0 && p.holdsNamed(path) {
			return true
		}
	}
	return false
}

// named reports whether a path is one the caller named, either spared on its
// own or spared with everything under it.
func (p *pruner) named(path string) bool {
	c := filepath.Clean(path)
	return p.keep[c] || p.whole[c]
}

// remove deletes one file and records it. A path that cannot be removed is
// collected and the pass goes on: one stubborn file must not stop the rest.
func (p *pruner) remove(path string) bool {
	if err := os.Remove(path); err != nil {
		p.fail(path, err)
		return false
	}
	p.record(path)
	return true
}

// record puts one removed path in the report, relative to the state root, so a
// report names a place inside the state tree and carries no home directory.
func (p *pruner) record(path string) {
	if rel, err := filepath.Rel(p.root, path); err == nil {
		path = rel
	}
	p.report.Removed = append(p.report.Removed, path)
}

// fail collects one path's error. The pass never stops on a path, and the
// caller is free to drop the whole report: a janitor that fails is nobody's.
func (p *pruner) fail(path string, err error) {
	p.errs = append(p.errs, fmt.Errorf("prune %s: %w", path, err))
}
