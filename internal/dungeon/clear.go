package dungeon

import (
	"context"
	"dm/internal/cells"
	"dm/internal/fleet"
	"dm/internal/plan"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// clear retires an encounter whose work is finished. The plan goes first and
// the run stays: a brief and a report are the record of what was done, so
// deleting them is a separate word, --remove, and deleting the lanes another,
// --remove-worktrees.

// runArtifacts is what a run writes beside its plan. The plan is not here:
// deleting the plan is the command, deleting these is --remove.
var runArtifacts = []string{"state.json", "state.json.tmp", "state.lock", "briefs", "reports", "sessions"}

// clearOpts is one sweep: how far to go, the root it reads, the fleet it judged
// against, and where to say what happened.
type clearOpts struct {
	remove    bool
	worktrees bool
	dryRun    bool
	root      string // the encounter root a sweep without --plan reads
	haveRoot  bool
	agents    map[string]plan.Agent // nil when the fleet could not be read
	why       string                // why agents is nil, empty for an empty fleet
	warned    bool                  // the unreadable fleet has been named once
	out       io.Writer
	errOut    io.Writer
}

// clearOutcome is what one encounter did. lanes reports whether the plan owned
// a worktree at all, so the sweep only offers --remove-worktrees when a lane
// was left behind.
type clearOutcome struct {
	cleared bool
	kept    bool
	finding bool
	lanes   bool
}

// clearTally is what a sweep did, in the numbers the summary prints.
type clearTally struct {
	cleared, kept, findings, lanesKept, runs int
}

func clearCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("clear", stderr)
	planPath := fs.String("plan", "", "clear one encounter")
	remove := fs.Bool("remove", false, "delete the state, the briefs, the reports and the sessions too")
	removeWorktrees := fs.Bool("remove-worktrees", false, "remove the lane worktrees and their branches too")
	dryRun := fs.Bool("dry-run", false, "say what would go, and touch nothing")
	backend := muxFlag(fs)
	rest, err := parseMixed(fs, args)
	if err != nil {
		return 2
	}
	if code := muxGuard(*backend, stderr); code != 0 {
		return code
	}
	if len(rest) > 0 {
		*planPath = rest[0]
	}
	explicit := *planPath != ""
	root, haveRoot := plan.EncounterRoot()
	o := &clearOpts{
		remove: *remove, worktrees: *removeWorktrees, dryRun: *dryRun,
		root: root, haveRoot: haveRoot, out: stdout, errOut: stderr,
	}

	// One sweep over every encounter the shell can see, so a finished run of
	// them takes one command. --plan picks one and reports like a single
	// command instead.
	targets, code := o.targets(*planPath, explicit)
	if code != 0 {
		return code
	}
	o.agents, o.why = fleet.Probe(ctx, *backend)

	n, code := o.sweep(targets, explicit)
	if code != 0 {
		return code
	}
	if !explicit && o.remove && o.haveRoot {
		n.runs, n.kept, n.findings = o.sweepRuns(o.root, n.kept, n.findings)
	}
	o.summary(n)
	if n.findings > 0 {
		return 1
	}
	return 0
}

// targets names what this sweep looks at: the one plan --plan names, or every
// encounter the shell can see. Without --plan there has to be something to
// clear: a plan, or, when --remove says so, the run a cleared plan left behind.
func (o *clearOpts) targets(planPath string, explicit bool) ([]string, int) {
	if explicit {
		return []string{planPath}, 0
	}
	var targets []string
	if o.haveRoot {
		for _, e := range plan.DiscoverPlans() {
			targets = append(targets, e.Path)
		}
	}
	if len(targets) > 0 || (o.remove && o.haveRoot) {
		return targets, 0
	}
	where := ".dungeon"
	if o.haveRoot {
		where = plan.ShortPath(o.root)
	}
	fmt.Fprintf(o.errOut, "dungeon: no encounters under %s\n", where)
	return nil, 2
}

// sweep clears every target and counts what it did. The first target that
// cannot be judged stops the sweep, and its exit code is the answer.
func (o *clearOpts) sweep(targets []string, explicit bool) (clearTally, int) {
	var n clearTally
	for _, path := range targets {
		res, code := o.clearPlan(path, explicit)
		if code != 0 {
			return n, code
		}
		if res.cleared {
			n.cleared++
		}
		if res.kept {
			n.kept++
		}
		if res.finding {
			n.findings++
		}
		if res.cleared && res.lanes && !o.worktrees {
			n.lanesKept++
		}
	}
	return n, 0
}

// summary is the one block a sweep ends with: what it did, then what it left
// for the operator to decide.
func (o *clearOpts) summary(n clearTally) {
	if n.cleared == 0 && n.kept == 0 && n.findings == 0 && n.runs == 0 {
		fmt.Fprintln(o.out, "nothing to clear")
	}
	if n.findings > 0 {
		fmt.Fprintf(o.out, "cleared %d, kept %d, %d to look at\n", n.cleared, n.kept, n.findings)
	}
	if n.runs > 0 {
		word := "runs"
		if n.runs == 1 {
			word = "run"
		}
		fmt.Fprintf(o.out, "removed %d %s left by cleared plans\n", n.runs, word)
	}
	if o.dryRun && (n.cleared > 0 || n.runs > 0) {
		fmt.Fprintln(o.out, "dry run: nothing was deleted")
	}
	if n.cleared > 0 && !o.remove && !o.dryRun {
		fmt.Fprintln(o.out, "the state, the briefs, the reports and the sessions stay; --remove deletes them with the plan")
	}
	if n.lanesKept > 0 && !o.dryRun {
		fmt.Fprintln(o.out, "the lane worktrees and their branches stay; --remove-worktrees deletes them")
	}
}

// clearPlan clears one encounter: the lanes, then the plan, then the run. An
// explicit --plan turns a plan that cannot be judged into an exit code rather
// than a skipped line.
func (o *clearOpts) clearPlan(path string, explicit bool) (clearOutcome, int) {
	// The read converts a YAML plan, so every line below and the remove itself
	// name the file that is actually there.
	resolved, _, rerr := plan.Resolve(path)
	if rerr != nil {
		if explicit {
			fmt.Fprintf(o.errOut, "dungeon: %v\n", rerr)
			return clearOutcome{}, 2
		}
		fmt.Fprintf(o.out, "skipped %s: %v\n", plan.ShortPath(path), rerr)
		return clearOutcome{finding: true}, 0
	}
	path = resolved
	p, planFindings, err := plan.LoadPlan(path)
	if err != nil {
		if explicit {
			fmt.Fprintf(o.errOut, "dungeon: %v\n", err)
			return clearOutcome{}, 2
		}
		fmt.Fprintf(o.out, "skipped %s: %v\n", plan.ShortPath(path), err)
		return clearOutcome{finding: true}, 0
	}
	if len(planFindings) > 0 {
		if explicit {
			for _, f := range planFindings {
				fmt.Fprintln(o.errOut, f)
			}
			fmt.Fprintf(o.errOut, "dungeon: %d findings in %s\n", len(planFindings), path)
			return clearOutcome{}, 1
		}
		fmt.Fprintf(o.out, "skipped %s: %s\n", plan.ShortPath(path), planFindings[0])
		return clearOutcome{finding: true}, 0
	}
	// A clear deletes the plan and may delete the run, so it takes the write
	// lock: it must not judge an encounter a round is in the middle of.
	statePath := plan.StatePath(path)
	lock, err := plan.Acquire(statePath, "clear")
	if err != nil {
		fmt.Fprintf(o.out, "kept %s: %v\n", plan.ShortPath(path), err)
		return clearOutcome{finding: true}, 0
	}
	defer func() { _ = lock.Release() }()
	st, err := plan.LoadState(statePath)
	if err != nil {
		fmt.Fprintf(o.out, "skipped %s: %v\n", plan.ShortPath(path), err)
		return clearOutcome{finding: true}, 0
	}
	lanes := planLanes(p)
	if ok, live, reason := finishedPlan(p, st, o.agents); !ok {
		fmt.Fprintf(o.out, "kept %s: %s\n", plan.ShortPath(path), reason)
		return clearOutcome{kept: true, finding: live, lanes: len(lanes) > 0}, 0
	}
	// An unreadable fleet cannot prove a lane is gone, so say once that the
	// units alone decided, rather than let silence look like proof.
	if o.agents == nil && !o.warned {
		fmt.Fprintf(o.errOut, "dungeon: the fleet could not be read (%s), so clear judged on the units alone\n", o.why)
		o.warned = true
	}
	res := clearOutcome{lanes: len(lanes) > 0}
	// The lanes go first: once the plan is gone nothing names the worktrees, and
	// a lane that cannot be removed keeps its plan, so a second clear can try
	// again.
	if o.worktrees && !o.removeLanes(p, lanes) {
		fmt.Fprintf(o.out, "kept %s: a lane could not be removed\n", plan.ShortPath(path))
		res.kept, res.finding = true, true
		return res, 0
	}
	if o.dryRun {
		fmt.Fprintf(o.out, "would clear %s (%s)\n", plan.ShortPath(path), p.Encounter)
		if o.remove {
			fmt.Fprintf(o.out, "would remove the run in %s\n", plan.ShortPath(plan.EncounterDir(path)))
		}
		res.cleared = true
		return res, 0
	}
	if err := os.Remove(path); err != nil {
		fmt.Fprintf(o.out, "could not clear %s: %v\n", plan.ShortPath(path), err)
		res.finding = true
		return res, 0
	}
	fmt.Fprintf(o.out, "cleared %s (%s)\n", plan.ShortPath(path), p.Encounter)
	res.cleared = true
	if o.remove {
		if err := removeRun(plan.EncounterDir(path)); err != nil {
			fmt.Fprintf(o.out, "could not remove the run in %s: %v\n", plan.ShortPath(plan.EncounterDir(path)), err)
			res.finding = true
		}
	}
	return res, 0
}

// finishedPlan reports whether an encounter has nothing left to do: every unit
// the plan declares reached an end state, and no lane of it is still live. live
// means the operator has something to close, not that the work is unfinished.
func finishedPlan(p plan.Plan, st plan.State, agents map[string]plan.Agent) (ok, live bool, why string) {
	if len(p.Units) == 0 {
		return false, false, "no units, so nothing was done"
	}
	var open []string
	for _, u := range p.Units {
		if s := st.UnitStatus(u.ID); s != "done" && s != "canceled" {
			open = append(open, u.ID+" "+s)
		}
	}
	if len(open) > 0 {
		word := "units"
		if len(open) == 1 {
			word = "unit"
		}
		return false, false, fmt.Sprintf("%d %s not settled: %s",
			len(open), word, cells.Truncate(strings.Join(open, ", "), 80))
	}
	for _, m := range p.Minions {
		if a, found := agents[st.AgentName(m.ID)]; found {
			return false, true, fmt.Sprintf("lane %s is still live in %s; run dm plan down first", m.ID, a.Pane)
		}
	}
	return true, false, ""
}

// planLanes names the worktrees a plan owns: one per writer, and the writer's
// lane for a reviewer that reads it. A scout owns none.
func planLanes(p plan.Plan) []string {
	seen := map[string]bool{}
	var ids []string
	for _, m := range p.Minions {
		id := m.ID
		if !plan.Writes(m.Role) {
			id = m.Of
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// removeLanes deletes the lane worktrees and their branches. Only an explicit
// --remove-worktrees does this: a lane branch can hold work that never landed,
// so deleting one is never implied by deleting the plan.
func (o *clearOpts) removeLanes(p plan.Plan, lanes []string) bool {
	ok := true
	for _, id := range lanes {
		path := plan.LanePath(p, id)
		branch := plan.LaneBranchNow(p.Repo, p.Base, p.Encounter, id, path)
		// Both shapes can exist as refs at once, so the lane is every one of
		// them. Deleting only the resolved one would leave the other behind
		// with the work on it.
		branches := []string{branch}
		for _, other := range []string{plan.LaneBranch(p.Encounter, id), plan.LegacyLaneBranch(p.Encounter, id)} {
			if other != branch {
				branches = append(branches, other)
			}
		}
		label := branch + " at " + plan.ShortPath(path)
		_, statErr := os.Stat(path)
		hasPath := statErr == nil
		var live []string
		for _, b := range branches {
			if plan.BranchExists(p.Repo, b) {
				live = append(live, b)
			}
		}
		switch {
		case !hasPath && len(live) == 0:
			continue // the lane was never cut, or it is already gone
		case o.dryRun:
			fmt.Fprintf(o.out, "would remove lane %s\n", label)
			for _, b := range live {
				if b != branch {
					fmt.Fprintf(o.out, "would remove lane branch %s\n", b)
				}
			}
			continue
		}
		if hasPath {
			if _, err := plan.GitRun(p.Repo, "worktree", "remove", "--force", path); err != nil {
				fmt.Fprintf(o.out, "could not remove lane %s: %v\n", label, err)
				ok = false
				continue
			}
		}
		failed := false
		for _, b := range live {
			if _, err := plan.GitRun(p.Repo, "branch", "-D", b); err != nil {
				fmt.Fprintf(o.out, "could not delete branch %s: %v\n", b, err)
				ok = false
				failed = true
			}
		}
		if failed {
			continue
		}
		fmt.Fprintf(o.out, "removed lane %s\n", label)
	}
	if ok && !o.dryRun {
		// A lane whose directory is already gone still holds a worktree entry.
		_, _ = plan.GitRun(p.Repo, "worktree", "prune")
	}
	return ok
}

// sweepRuns removes the runs that cleared plans left behind: a directory under
// the encounter root that holds a run and no plan.
func (o *clearOpts) sweepRuns(root string, kept, findings int) (removed, keptOut, findingsOut int) {
	for _, dir := range orphanRuns(root) {
		ok, live, why := settledRun(dir, o.agents)
		if !ok {
			fmt.Fprintf(o.out, "kept the run in %s: %s\n", plan.ShortPath(dir), why)
			kept++
			if live {
				findings++
			}
			continue
		}
		if o.dryRun {
			fmt.Fprintf(o.out, "would remove the run in %s\n", plan.ShortPath(dir))
			removed++
			continue
		}
		if err := removeRun(dir); err != nil {
			fmt.Fprintf(o.out, "could not remove the run in %s: %v\n", plan.ShortPath(dir), err)
			findings++
			continue
		}
		fmt.Fprintf(o.out, "removed the run in %s\n", plan.ShortPath(dir))
		removed++
	}
	return removed, kept, findings
}

// orphanRuns lists the run directories no plan claims: the encounter root
// itself when its plan is gone, and every subdirectory without a plan that
// still holds what a run wrote.
func orphanRuns(root string) []string {
	var out []string
	add := func(dir string) {
		for _, name := range []string{"plan.kdl", "plan.yaml", "plan.yml"} {
			if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
				return // a plan claims this directory
			}
		}
		if hasRun(dir) {
			out = append(out, dir)
		}
	}
	add(root)
	entries, err := os.ReadDir(root)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() {
			add(filepath.Join(root, e.Name()))
		}
	}
	return out
}

// hasRun reports whether a directory holds anything a run wrote.
func hasRun(dir string) bool {
	for _, name := range runArtifacts {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

// settledRun judges a run whose plan is gone, from its state alone. A run that
// cannot prove it settled stays: the briefs and the reports are the only
// account of what was done.
func settledRun(dir string, agents map[string]plan.Agent) (ok, live bool, why string) {
	statePath := filepath.Join(dir, "state.json")
	if _, err := os.Stat(statePath); err != nil {
		return false, false, "no state.json, so clear cannot tell what happened"
	}
	st, err := plan.LoadState(statePath)
	if err != nil {
		return false, false, "state.json does not read"
	}
	var open []string
	for id := range st.Units {
		if s := st.UnitStatus(id); s != "done" && s != "canceled" {
			open = append(open, id+" "+s)
		}
	}
	if len(open) > 0 {
		sort.Strings(open)
		word := "units"
		if len(open) == 1 {
			word = "unit"
		}
		return false, false, fmt.Sprintf("%d %s not settled: %s",
			len(open), word, cells.Truncate(strings.Join(open, ", "), 80))
	}
	for id := range st.Minions {
		if a, found := agents[st.AgentName(id)]; found {
			return false, true, fmt.Sprintf("lane %s is still live in %s", id, a.Pane)
		}
	}
	return true, false, ""
}

// removeRun deletes what a run wrote in dir. The directory goes only when it is
// empty: the default plan shares .dungeon with every named encounter, so a
// blind RemoveAll would take the neighbours with it.
func removeRun(dir string) error {
	for _, name := range runArtifacts {
		if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) == 0 {
		return os.Remove(dir)
	}
	return nil
}
