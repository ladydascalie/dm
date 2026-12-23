package dungeon

// The commands live with the router: they parse flags and print, and they hand
// the work to internal/dispatch.

import (
	"context"
	"dm/internal/fleet"
	"fmt"
	"io"

	"dm/internal/dispatch"
	"dm/internal/plan"
	"os"
	"path/filepath"
	"strings"
)

// nextAllCmd sweeps every encounter. The mux is opened once for the whole
// sweep, not once per
func nextAllCmd(ctx context.Context, o dispatch.DispatchOpts, flags fleetOpts) int {
	if msg := flags.refusal(); msg != "" {
		fmt.Fprintf(flags.stderr, "dungeon: %s\n", msg)
		return 2
	}
	load, code := sweepTargets(o.Force, flags.only, o.Out, flags.stderr)
	if code != 0 {
		return code
	}
	locks := dispatch.LockFleet(&load, "next --all", o.Out)
	defer dispatch.ReleaseAll(locks)
	if o.Force {
		if err := dispatch.RecordPlanHash(load.Targets); err != nil {
			fmt.Fprintf(flags.stderr, "dungeon: %v\n", err)
			return 2
		}
	}
	h, err := fleet.Open(o.Backend)
	if err != nil {
		fmt.Fprintf(flags.stderr, "dungeon: %v\n", err)
		return 2
	}
	d, err := dispatch.NextAll(ctx, h, o, load.Targets)
	if err != nil {
		fmt.Fprintf(flags.stderr, "dungeon: %v\n", err)
		return 2
	}
	fmt.Fprint(o.Out, d)
	skippedSummary(o.Out, load)
	return skippedCode(load.Skipped)
}

// upAllCmd spawns every encounter's minions, one workspace per encounter, then
// runs one next --all round unless the operator said not to or a spawn failed.
func upAllCmd(ctx context.Context, in upAllInput) int {
	if msg := in.flags.refusal(); msg != "" {
		fmt.Fprintf(in.flags.stderr, "dungeon: %s\n", msg)
		return 2
	}
	load, code := sweepTargets(in.opts.Force, in.flags.only, in.opts.Out, in.flags.stderr)
	if code != 0 {
		return code
	}
	locks := dispatch.LockFleet(&load, "up --all", in.opts.Out)
	defer dispatch.ReleaseAll(locks)
	h, err := fleet.Open(in.opts.Backend)
	if err != nil {
		fmt.Fprintf(in.flags.stderr, "dungeon: %v\n", err)
		return 2
	}
	failed := false
	for _, t := range load.Targets {
		if t.Settled() {
			fmt.Fprintf(in.opts.Out, "%s: settled, no lanes spawned\n", t.Encounter())
			continue
		}
		res, err := dispatch.SpawnMinions(ctx, h, dispatch.SpawnInput{
			PlanPath: t.PlanPath, Plan: t.Plan, State: &t.State, Split: in.split, Out: in.opts.Out,
		})
		if err != nil {
			fmt.Fprintf(in.flags.stderr, "dungeon: %s: %v\n", t.Encounter(), err)
			return 2
		}
		// The hash is recorded at spawn, as up does: the lanes were told this
		// plan, so this is what an edit after dispatch is measured against.
		t.State.PlanHash = t.PlanHash
		if err := plan.SaveState(t.StatePath, t.State); err != nil {
			fmt.Fprintf(in.flags.stderr, "dungeon: %v\n", err)
			return 2
		}
		fmt.Fprintf(in.opts.Out, "%s: %s\n", t.Encounter(), res)
		if len(res.Failed) > 0 {
			failed = true
		}
	}
	if !in.noDispatch && !failed {
		d, err := dispatch.NextAll(ctx, h, in.opts, load.Targets)
		if err != nil {
			fmt.Fprintf(in.flags.stderr, "dungeon: %v\n", err)
			return 2
		}
		fmt.Fprint(in.opts.Out, d)
	}
	skippedSummary(in.opts.Out, load)
	return skippedCode(load.Skipped)
}

// landAllCmd lands every encounter and, when two or more merged something,
// combines them on one branch.
func landAllCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs, lf := landFlagSet("land", stderr)
	only := onlyFlag(fs)
	rest, err := parseMixed(fs, args)
	if err != nil {
		return 2
	}
	if code := onlyGuard(only, true, stderr); code != 0 {
		return code
	}
	if len(rest) > 0 {
		*lf.planPath = rest[0]
	}
	o := *lf.opts
	o.SkipGate, o.Force, o.Out = *lf.noGate, *lf.force, stdout
	flags := fleetOpts{planPath: *lf.planPath, statePath: lf.statePath, only: only.names, stderr: stderr}
	if msg := flags.refusal(); msg != "" {
		fmt.Fprintf(stderr, "dungeon: %s\n", msg)
		return 2
	}
	load, code := sweepTargets(o.Force, flags.only, stdout, stderr)
	if code != 0 {
		return code
	}
	locks := dispatch.LockFleet(&load, "land --all", stdout)
	defer dispatch.ReleaseAll(locks)
	if o.Force {
		if err := dispatch.RecordPlanHash(load.Targets); err != nil {
			fmt.Fprintf(stderr, "dungeon: %v\n", err)
			return 2
		}
	}
	if code := fleetLandGuard(load.Targets, *lf.branch, stderr); code != 0 {
		return code
	}
	res, err := dispatch.LandAll(ctx, o, load.Targets, *lf.branch)
	if err != nil {
		fmt.Fprintf(stderr, "dungeon: %v\n", err)
		return 2
	}
	fmt.Fprint(stdout, res)
	skippedSummary(stdout, load)
	if res.Held {
		// An interrupted land could not run. It is not a finding: no gate was
		// judged, and the fleet branch is withheld.
		fmt.Fprintln(stdout, dispatch.StopLine(ctx, "dm plan land --all"))
		return 2
	}
	if res.Good() {
		abs, _ := filepath.Abs(res.Worktree)
		fmt.Fprintf(stdout, "\nthe branch is local. nothing was pushed. inspect it at %s\n", abs)
	}
	if !res.Good() && (res.Conflict != "" || len(res.NotLanded) > 0 ||
		len(res.FailedGates()) > 0 || len(res.Unproved()) > 0) {
		return 1
	}
	if !res.Good() {
		// Nothing combined: the plan gates before it decide.
		for _, p := range res.Plans {
			if p.Result.Conflict != "" || len(p.Result.Unproved) > 0 {
				return 1
			}
			if !dispatch.GatesPassed(p.Result) {
				return 1
			}
		}
	}
	return skippedCode(load.Skipped)
}

// fleetLandGuard refuses a sweep land cannot honour: land merges branches in one
// checkout, so every plan must share one repo root and one base, and the
// combined branch must not be a branch a plan already owns, nor land on a
// worktree that holds another branch.
func fleetLandGuard(targets []*dispatch.FleetTarget, branch string, stderr io.Writer) int {
	first := targets[0]
	for _, t := range targets[1:] {
		if plan.AbsPath(first.Plan.Repo) != plan.AbsPath(t.Plan.Repo) {
			fmt.Fprintf(stderr, "dungeon: land merges branches in one checkout, but %s is in %s and %s is in %s\n",
				first.Encounter(), first.Plan.Repo, t.Encounter(), t.Plan.Repo)
			fmt.Fprintln(stderr, "dungeon: --all needs one repo root and one base; land one encounter with --plan instead")
			return 2
		}
		if first.Plan.Base != t.Plan.Base {
			fmt.Fprintf(stderr, "dungeon: %s lands on %s and %s lands on %s\n",
				first.Encounter(), first.Plan.Base, t.Encounter(), t.Plan.Base)
			fmt.Fprintln(stderr, "dungeon: --all needs one repo root and one base; land one encounter with --plan instead")
			return 2
		}
	}
	for _, t := range targets {
		switch {
		case branch == t.Plan.Base:
			fmt.Fprintf(stderr, "dungeon: --branch %s is %s's base branch\n", branch, t.Encounter())
			fmt.Fprintln(stderr, "dungeon: land never moves a base branch; pass --branch <name> to name the combined branch something else")
			return 2
		// The guard names both shapes: a plan already landed on the old shape
		// still has a branch --branch must not move, and one not yet landed
		// will take the ai/ shape.
		case branch == plan.IntegrationBranch(t.Encounter()) || branch == plan.LegacyIntegrationBranch(t.Encounter()):
			fmt.Fprintf(stderr, "dungeon: --branch %s is %s's own integration branch\n", branch, t.Encounter())
			fmt.Fprintln(stderr, "dungeon: pass --branch <name> to name the combined branch something else")
			return 2
		}
		for _, m := range t.Plan.Minions {
			if branch == plan.LaneBranch(t.Encounter(), m.ID) || branch == plan.LegacyLaneBranch(t.Encounter(), m.ID) {
				fmt.Fprintf(stderr, "dungeon: --branch %s is %s's lane branch\n", branch, m.ID)
				fmt.Fprintln(stderr, "dungeon: pass --branch <name> to name the combined branch something else")
				return 2
			}
		}
	}
	// The combined worktree must be empty or already on this branch. Merging
	// into a lane's worktree would put another plan's work on a live branch.
	repo := first.Plan.Repo
	path := dispatch.BranchWorktreePath(repo, branch)
	if info, err := os.Stat(path); err == nil && info.IsDir() && !dispatch.WorktreeOnBranch(path, branch) {
		head, _ := plan.GitRun(path, "rev-parse", "--abbrev-ref", "HEAD")
		fmt.Fprintf(stderr, "dungeon: %s is a worktree of branch %s, so %s cannot go there\n", path, head, branch)
		fmt.Fprintln(stderr, "dungeon: pass --branch <name> to name the combined branch something else")
		return 2
	}
	// A branch that already exists somewhere else is someone's work. Merging the
	// fleet onto it would move it. The only existing branch a land may use is one
	// it cut itself, which the fleet worktree is checked out on.
	if plan.BranchExists(repo, branch) && !dispatch.WorktreeOnBranch(path, branch) {
		fmt.Fprintf(stderr, "dungeon: branch %s already exists, so a land --all would move it\n", branch)
		fmt.Fprintln(stderr, "dungeon: pass --branch <name> to name a new combined branch, or delete that branch first")
		return 2
	}
	return 0
}

// sweepTargets loads the fleet and turns a refusal into the exit code the
// operator gets. Every fleet command starts here.
func sweepTargets(force bool, only []string, out, stderr io.Writer) (dispatch.FleetLoad, int) {
	load := dispatch.LoadFleet(force, out)
	if load.Duplicate != "" {
		fmt.Fprintf(stderr, "dungeon: %s\n", load.Duplicate)
		return load, 2
	}
	load, code := filterFleet(load, only, stderr)
	if code != 0 {
		return load, code
	}
	if len(load.Targets) == 0 {
		return load, noTargets(stderr)
	}
	return load, 0
}

// filterFleet keeps the encounters an operator named and nothing else. A name
// is the plan's encounter: field, else the directory holding the plan file, which is
// the name the view, the digest and duplicate already use.
//
// It runs after loadFleet and never before: an encounter the operator did not
// name must not change whether the sweep runs. Only the encounters in scope are
// counted afterwards, so an out-of-scope plan that failed to load neither fails
// the run nor inflates its skipped summary.
func filterFleet(load dispatch.FleetLoad, only []string, stderr io.Writer) (dispatch.FleetLoad, int) {
	if len(only) == 0 {
		return load, 0
	}
	wanted := make(map[string]bool, len(only))
	var order []string
	for _, name := range only {
		if !wanted[name] {
			wanted[name] = true
			order = append(order, name)
		}
	}
	left := make(map[string]dispatch.FleetLeft, len(load.Left))
	for _, l := range load.Left {
		left[l.Name] = l
	}

	var out dispatch.FleetLoad
	out.Duplicate = load.Duplicate
	matched := map[string]bool{}
	for _, t := range load.Targets {
		if name := t.Encounter(); wanted[name] {
			out.Targets = append(out.Targets, t)
			matched[name] = true
		}
	}
	var unknown []string
	for _, name := range order {
		if matched[name] {
			continue
		}
		if l, ok := left[name]; ok {
			// The operator asked for this encounter, so its finding is the
			// answer, not an unknown name.
			fmt.Fprintf(stderr, "dungeon: --only %s: %s does not load: %s\n", name, plan.ShortPath(l.Path), l.Reason)
			return load, 2
		}
		unknown = append(unknown, name)
	}
	if len(unknown) > 0 {
		fmt.Fprintf(stderr, "dungeon: --only matched no encounter: %s\n", strings.Join(unknown, ", "))
		return load, 2
	}
	out.Total = len(out.Targets)
	return out, 0
}

// noTargets refuses an empty sweep: a sweep of nothing could not run.
func noTargets(stderr io.Writer) int {
	fmt.Fprintln(stderr, "dungeon: no encounter to sweep: nothing under .dungeon parses and validates")
	return 2
}

// skippedSummary says how much of the fleet the sweep left out, so a scripted
// fleet dispatch does not silently lose an encounter.
func skippedSummary(out io.Writer, load dispatch.FleetLoad) {
	if load.Skipped > 0 {
		fmt.Fprintf(out, "%d of %d encounters skipped\n", load.Skipped, load.Total)
	}
}

// skippedCode is 1 when plans were left out of a sweep that otherwise ran.
func skippedCode(skipped int) int {
	if skipped > 0 {
		return 1
	}
	return 0
}

// upAllInput is one up --all: the dispatch options, the flags it refuses, and
// what the operator asked for.
type upAllInput struct {
	opts       dispatch.DispatchOpts
	flags      fleetOpts
	split      string
	noDispatch bool
}
