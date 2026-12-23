package dungeon

// The commands live with the router: they parse flags and print, and they hand
// the work to internal/dispatch.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"dm/internal/dispatch"
	"dm/internal/plan"
)

func landCmd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs, lf := landFlagSet("land", stderr)
	rest, err := parseMixed(fs, args)
	if err != nil {
		return 2
	}
	if code := muxGuard(lf.opts.Backend, stderr); code != 0 {
		return code
	}
	if len(rest) > 0 {
		*lf.planPath = rest[0]
	}
	if *lf.all {
		// The router sends a sweep to landAllCmd. Reaching here with --all means
		// something routed wrong: hand it back rather than ignore the flag and
		// land one plan as if that was what was asked.
		return landAllCmd(ctx, args, stdout, stderr)
	}
	if branchSet(fs) {
		// The flag set is shared with land --all, so this path parses --branch
		// whether or not it can use it. Say so instead of dropping it: an
		// operator who named a branch must not believe it was honoured.
		fmt.Fprintf(stderr, "dungeon: --branch %s belongs to land --all\n", *lf.branch)
		fmt.Fprintln(stderr, "dungeon: one land merges onto ai/<encounter>/integration; pass --all to name the combined branch")
		return 2
	}
	p, code := loadPlanFor(fs, lf.planPath, stderr)
	if code != 0 {
		return code
	}
	statePath := lf.statePath
	if statePath == "" {
		statePath = plan.StatePath(*lf.planPath)
	}
	lock, code := lockState(statePath, "land", stderr)
	if code != 0 {
		return code
	}
	defer func() { _ = lock.Release() }()
	st, err := plan.LoadState(statePath)
	if err != nil {
		fmt.Fprintf(stderr, "dungeon: %v\n", err)
		return 2
	}
	o := *lf.opts
	o.PlanPath, o.StatePath, o.Out, o.SkipGate, o.Force = *lf.planPath, statePath, stdout, *lf.noGate, *lf.force
	if code := o.GuardPlan(&st, stderr); code != 0 {
		return code
	}

	res, err := dispatch.Land(ctx, o, p, &st)
	if err != nil {
		fmt.Fprintf(stderr, "dungeon: %v\n", err)
		return 2
	}
	// land records what landed, so the state must be written even when a
	// conflict or a failed gate stopped it early.
	if err := plan.SaveState(statePath, st); err != nil {
		fmt.Fprintf(stderr, "dungeon: %v\n", err)
		return 2
	}
	fmt.Fprint(stdout, res)
	if res.Held {
		// The operator interrupted a gate. Nothing was judged, so this is not a
		// pass and not a failure: say it was interrupted and claim no landing.
		fmt.Fprintln(stdout, dispatch.StopLine(ctx, "dm plan land"))
		return 2
	}
	if res.Conflict != "" || len(res.Unproved) > 0 {
		return 1
	}
	for _, g := range res.Gate {
		if !g.OK {
			return 1
		}
	}
	if len(res.Merged) > 0 {
		abs, _ := filepath.Abs(res.Worktree)
		fmt.Fprintf(stdout, "\nthe branch is local. nothing was pushed. inspect it at %s\n", abs)
	}
	return 0
}

func landFlagSet(name string, stderr io.Writer) (*flag.FlagSet, *landFlags) {
	fs := newFlagSet(name, stderr)
	lf := &landFlags{}
	lf.opts, lf.planPath = dispatchFlags(fs, &lf.statePath)
	lf.noGate = fs.Bool("no-gate", false, "merge only, do not run the acceptance commands")
	lf.force = fs.Bool("force", false, "accept a plan edited after dispatch, or land a done unit nothing proved")
	lf.all = fs.Bool("all", false, "land every encounter")
	lf.branch = fs.String("branch", dispatch.DefaultFleetBranch, "the branch that combines the plans, with --all")
	return fs, lf
}

// branchSet reports whether --branch was passed. The flag set is shared with
// land --all, so the single-plan path must ask rather than compare a default.
func branchSet(fs *flag.FlagSet) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "branch" {
			set = true
		}
	})
	return set
}

// landFlags is every flag land takes. One builder feeds the router, landCmd and
// landAllCmd: a router that keeps its own, narrower copy silently drops --all
// as soon as any flag it does not know is present, which is the drift this
// builder exists to remove.
type landFlags struct {
	opts      *dispatch.DispatchOpts
	planPath  *string
	statePath string
	noGate    *bool
	force     *bool
	all       *bool
	branch    *string
}

// landOrFleet keeps land.go in charge of the single-plan path: land --all goes
// to the fleet engine, and a bare land over many encounters names --all before
// land.go refuses without knowing about it.
func landOrFleet(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	// The router parses with the same flag set the commands use, so a flag it
	// does not route on cannot make it miss --all.
	fs, lf := landFlagSet("land", io.Discard)
	only := onlyFlag(fs)
	rest, err := parseMixed(fs, args)
	if err != nil {
		// Let landCmd report the flag error the operator actually made.
		return landCmd(ctx, args, stdout, stderr)
	}
	if code := onlyGuard(only, *lf.all, stderr); code != 0 {
		return code
	}
	if *lf.all {
		return landAllCmd(ctx, args, stdout, stderr)
	}
	if !planFlagSet(fs) && *lf.planPath == "" && len(rest) == 0 {
		if found := plan.DiscoverPlans(); len(found) > 1 {
			return refuseAmbiguous(found, stderr)
		}
	}
	return landCmd(ctx, args, stdout, stderr)
}
