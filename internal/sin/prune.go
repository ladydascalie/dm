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

// PruneReport is what one pass did: the paths it removed and how much of the
// tree was young enough, or named, to stay.
type PruneReport struct {
	// Removed is every path the pass deleted, relative to the state root, in
	// the order the walk found it. A directory's row stands for the whole
	// subtree it took, the workspace directory's root file included.
	Removed []string
	// Kept is how many logs and directories stayed: they were inside the
	// window, or they are ones this run named.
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
	// switch and no value that means "keep nothing".
	Days int
	// Keep names paths under the state root that stay whatever their age: the
	// log this run holds open, the page beside it, and the workspace and
	// scratch directories this run writes into.
	Keep []string
}

// PruneState removes what sin left in state older than the window, by ModTime
// and nothing else. state is the state root and now is the clock, so a test
// drives the whole rule in a temp directory and a pass never reads a second
// clock.
//
// A kept workspace directory is spared while its old logs still go, so a
// directory a run is about to write a log into cannot be deleted under it.
//
// A window below one is refused rather than read as an off switch: there is no
// off switch, and zero would mean every log is old. A symlink is never followed
// and never removed, so the walk cannot leave the tree it was given.
func PruneState(state string, now time.Time, o PruneOptions) (PruneReport, error) {
	if state == "" {
		return PruneReport{}, errors.New("prune: no state root")
	}
	if o.Days < 1 {
		return PruneReport{}, fmt.Errorf("prune: state-days-kept %d is below one", o.Days)
	}
	stamp := filepath.Join(state, pruneStamp)
	if freshStamp(stamp, now) {
		return PruneReport{Skipped: true}, nil
	}
	p := &pruner{
		root:   state,
		cutoff: now.Add(-time.Duration(o.Days) * pruneInterval),
		keep:   make(map[string]bool, len(o.Keep)),
	}
	for _, k := range o.Keep {
		p.keep[filepath.Clean(k)] = true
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
func freshStamp(stamp string, now time.Time) bool {
	info, err := os.Stat(stamp)
	if err != nil {
		return false
	}
	return now.Sub(info.ModTime()) < pruneInterval
}

// writeStamp records the pass at now. The ModTime is set from the clock it was
// given and not from the host's, so a test proves the gate without waiting a
// day and a pass on a skewed clock writes the time it pruned at.
func writeStamp(stamp string, now time.Time) error {
	f, err := os.OpenFile(stamp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("prune stamp %s: %w", stamp, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("prune stamp %s: %w", stamp, err)
	}
	if err := os.Chtimes(stamp, now, now); err != nil {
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
	report PruneReport
	errs   []error
}

// pruneSessions walks sessions/<workspace>/. A log older than the window goes,
// the page beside it goes with it, and the workspace directory goes when its
// last log has.
func (p *pruner) pruneSessions() {
	for _, ws := range p.subdirs(filepath.Join(p.root, "sessions")) {
		p.pruneWorkspace(ws)
	}
}

// pruneWorkspace prunes one workspace directory: its old logs, the page beside
// each, and then the directory itself once no log is left in it.
func (p *pruner) pruneWorkspace(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		p.fail(dir, err)
		return
	}
	removed := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || e.Type()&os.ModeSymlink != 0 || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		path := filepath.Join(dir, name)
		info, err := e.Info()
		if err != nil {
			p.fail(path, err)
			continue
		}
		if !info.ModTime().Before(p.cutoff) || p.keep[filepath.Clean(path)] {
			p.report.Kept++
			continue
		}
		if !p.remove(path) {
			continue
		}
		removed++
		// The page beside the log is that log drawn, so it goes with the log and
		// not by an age of its own. A page with no log to draw is nothing, and
		// the workspace directory below takes it anyway.
		page := filepath.Join(dir, strings.TrimSuffix(name, ".jsonl")+".timeline.html")
		if _, err := os.Lstat(page); err == nil {
			p.remove(page)
		}
	}
	if removed == 0 {
		return
	}
	// The directory goes when its last log goes, and the root file inside it
	// goes with it: a workspace directory with no log is a name with nothing
	// behind it, and SessionRoot writes a fresh one on the next open. A
	// directory this run named is spared, because the run is about to write a
	// log into it.
	if p.keep[filepath.Clean(dir)] {
		return
	}
	left, err := os.ReadDir(dir)
	if err != nil {
		p.fail(dir, err)
		return
	}
	for _, e := range left {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
			return
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		p.fail(dir, err)
		return
	}
	p.record(dir)
}

// pruneScratch walks scratch/ and removes a directory older than the window
// with everything under it.
func (p *pruner) pruneScratch() {
	for _, sub := range p.subdirs(filepath.Join(p.root, "scratch")) {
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
func (p *pruner) pruneScratchTree(dir string) {
	// A directory this run named stays, and its children are still judged, so a
	// kept workspace directory does not hold an old session directory hostage.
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
	if linked || !newest.Before(p.cutoff) {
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
