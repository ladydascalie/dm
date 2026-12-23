package dispatch

import (
	"bytes"
	"context"
	"dm/internal/fleet"
	"dm/internal/plan"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// A fleet sweep is every encounter discoverPlans finds, driven one after the
// other through the same step a single next runs. The point of this file is
// that there is no second copy of the dispatch rules: a fleet that dispatched
// by its own rules would be a second scheduler, and the two would drift.

// DefaultFleetBranch is the branch land --all combines the plans on. It is a
// branch dm cuts on the operator's behalf and it holds merge commits, so it
// takes the ai/ shape the lane branches take: ~/.gitconfig turns signing off
// only on onbranch:ai/**.
var DefaultFleetBranch = plan.IntegrationBranch("fleet")

// FleetTarget is one encounter in a sweep: its plan, its state, where both live,
// and the hash of the plan as it is now.
type FleetTarget struct {
	PlanPath  string
	StatePath string
	Plan      plan.Plan
	State     plan.State
	PlanHash  string
}

func (t *FleetTarget) Encounter() string { return t.Plan.Encounter }

// Settled reports whether the encounter has nothing left to do: every unit is
// done or canceled, so none is ready, working or blocked. A settled target
// spawns no lanes and has no state to save, so up --all leaves it alone instead
// of waking a fleet of idle agents and rewriting its plan hash.
func (t *FleetTarget) Settled() bool {
	for _, u := range t.Plan.Units {
		switch t.State.UnitStatus(u.ID) {
		case "done", "canceled":
		default:
			return false
		}
	}
	return true
}

// FleetLoad is what loading a fleet found. duplicate stops the whole sweep,
// because two plan files that claim one encounter name would share one worktree,
// one branch and one box key. left holds every encounter the load could not
// take, with the name --only would use to ask for it.
type FleetLoad struct {
	Targets   []*FleetTarget
	Left      []FleetLeft
	Total     int
	Skipped   int
	Duplicate string
}

// FleetLeft is one encounter that did not load: the name the operator can pass
// to --only, and why the load refused it.
type FleetLeft struct {
	Name   string
	Path   string
	Reason string
}

// LoadFleet loads every encounter and applies the same guards the single-plan
// path applies: the plan must parse and validate, the state must hold this
// encounter, and the plan must not have changed since dispatch unless force
// accepts the edit. A plan that fails a guard is printed as skipped and left
// out, because a fleet is never dispatched from a half-loaded state.
//
// Loading arms no edit guard and creates no state file. It does read each plan,
// so a YAML plan converts on the first sweep that sees it, as it would on any
// other read.
func LoadFleet(force bool, out io.Writer) FleetLoad {
	var load FleetLoad
	seen := map[string]string{}
	for _, e := range plan.DiscoverPlans() {
		load.Total++
		t, reason := LoadFleetTarget(e.Path, force)
		if reason != "" {
			fmt.Fprintf(out, "skipped %s: %s\n", plan.ShortPath(e.Path), reason)
			load.Skipped++
			load.Left = append(load.Left, FleetLeft{Name: e.Name, Path: e.Path, Reason: reason})
			continue
		}
		if first, ok := seen[t.Encounter()]; ok {
			load.Duplicate = fmt.Sprintf(
				"two plan files declare encounter %q: %s and %s; an encounter is one worktree, one branch and one box key, so rename one",
				t.Encounter(), plan.ShortPath(first), plan.ShortPath(e.Path))
			return load
		}
		seen[t.Encounter()] = e.Path
		load.Targets = append(load.Targets, t)
	}
	return load
}

// LockFleet takes every target's write lock and drops the encounters another run
// owns. A sweep never waits: an encounter a round holds is left out with the
// holder's line, and the summary counts it as skipped.
func LockFleet(load *FleetLoad, verb string, out io.Writer) []*plan.Lock {
	var locks []*plan.Lock
	kept := load.Targets[:0]
	for _, t := range load.Targets {
		lock, err := plan.Acquire(t.StatePath, verb)
		if err != nil {
			fmt.Fprintf(out, "skipped %s: %v\n", plan.ShortPath(t.PlanPath), err)
			load.Skipped++
			load.Left = append(load.Left, FleetLeft{Name: t.Encounter(), Path: t.PlanPath, Reason: err.Error()})
			continue
		}
		locks = append(locks, lock)
		kept = append(kept, t)
	}
	load.Targets = kept
	return locks
}

// ReleaseAll drops the locks a sweep took.
func ReleaseAll(locks []*plan.Lock) {
	for _, l := range locks {
		_ = l.Release()
	}
}

// LoadFleetTarget loads one encounter. It returns the reason it was left out
// instead of a target, so every guard fails the same way.
func LoadFleetTarget(planPath string, force bool) (*FleetTarget, string) {
	// The read resolves the plan first, so a converted encounter is named by the
	// file the sweep actually holds.
	resolved, _, err := plan.Resolve(planPath)
	if err != nil {
		return nil, err.Error()
	}
	planPath = resolved
	p, findings, err := plan.LoadPlan(planPath)
	if err != nil {
		return nil, err.Error()
	}
	if len(findings) > 0 {
		return nil, findings[0].String()
	}
	statePath := plan.StatePath(planPath)
	st, err := plan.LoadState(statePath)
	if err != nil {
		return nil, err.Error()
	}
	if st.Encounter == "" {
		st.Encounter = p.Encounter
	}
	if st.Encounter != p.Encounter {
		return nil, fmt.Sprintf("state holds encounter %q, the plan is %q", st.Encounter, p.Encounter)
	}
	h, err := plan.PlanHash(planPath)
	if err != nil {
		return nil, err.Error()
	}
	if st.PlanHash != "" && st.PlanHash != h && !force {
		return nil, fmt.Sprintf("plan changed since dispatch (%s, dispatched %s); re-run dm plan up, or pass --force",
			plan.ShortHash(h), plan.ShortHash(st.PlanHash))
	}
	return &FleetTarget{PlanPath: planPath, StatePath: statePath, Plan: p, State: st, PlanHash: h}, ""
}

// RecordPlanHash writes the hash a --force accepted. Only the commands that
// dispatch, or that are told to force, call it: arming the edit guard is a
// decision, not a side effect of describing the fleet.
func RecordPlanHash(targets []*FleetTarget) error {
	for _, t := range targets {
		if t.State.PlanHash == t.PlanHash {
			continue
		}
		t.State.PlanHash = t.PlanHash
		if err := plan.SaveState(t.StatePath, t.State); err != nil {
			return err
		}
	}
	return nil
}

// FleetDigest is one block per plan, in discovery order. Each block carries the
// same lines a single next prints, so a sweep reads like N encounters rather
// than a new kind of report.
type FleetDigest struct {
	Blocks []fleetBlock
}

type fleetBlock struct {
	Encounter string
	Digest    Digest
}

func (f FleetDigest) String() string {
	var b strings.Builder
	for _, blk := range f.Blocks {
		fmt.Fprintf(&b, "%s\n", blk.Encounter)
		for _, line := range resultLines(blk.Digest.String()) {
			fmt.Fprintf(&b, "  %s\n", line)
		}
	}
	return b.String()
}

// resultLines splits a rendered result so each line can carry a header.
func resultLines(s string) []string {
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// NextAll drives every target until no target has a working unit. One mux, one
// deadline and one poll cover the whole sweep: a fleet does not get one timeout
// per plan, and the deadline bounds the accept commands too, not just the sleep
// between passes.
func NextAll(ctx context.Context, h fleet.Client, o DispatchOpts, targets []*FleetTarget) (FleetDigest, error) {
	var fd FleetDigest
	if o.ParentPane == "" {
		o.ParentPane = h.SelfPane(ctx)
	}
	o.Deadline = time.Now().Add(o.Timeout)
	digests := make([]Digest, len(targets))

	for {
		// The budget and the signal are read before every plan, so no plan
		// starts work the sweep cannot finish.
		outOfTime := !o.DryRun && time.Now().After(o.Deadline)
		interrupted := ctx.Err() != nil
		working := 0
		for i, t := range targets {
			if !outOfTime && !interrupted {
				if err := passTarget(ctx, h, o, t, &digests[i]); err != nil {
					if ctx.Err() == nil {
						return fd, err
					}
					interrupted = true
				}
			}
			if WorkingCount(t.Plan, &t.State) > 0 {
				working++
			}
		}
		if o.DryRun || working == 0 {
			break
		}
		if interrupted || outOfTime || time.Now().After(o.Deadline) {
			fmt.Fprintln(o.Out, StopLine(ctx, "dm plan next --all"))
			break
		}
		// The wait watches the context as well as the clock, so an interrupt
		// stops the sweep instead of sleeping out the rest of the interval.
		if !WaitPoll(ctx, o.Poll) {
			fmt.Fprintln(o.Out, StopLine(ctx, "dm plan next --all"))
			break
		}
	}

	for i, t := range targets {
		fd.Blocks = append(fd.Blocks, fleetBlock{Encounter: t.Encounter(), Digest: digests[i]})
	}
	return fd, nil
}

// passTarget runs one sweep pass over one plan and writes its state the moment
// it changed, so a crash mid-sweep loses nothing.
func passTarget(ctx context.Context, h fleet.Client, o DispatchOpts, t *FleetTarget, d *Digest) error {
	to := o
	to.PlanPath, to.StatePath = t.PlanPath, t.StatePath
	before, err := json.Marshal(t.State)
	if err != nil {
		return err
	}
	if _, err := Step(ctx, h, to, t.Plan, &t.State, d); err != nil {
		return err
	}
	after, err := json.Marshal(t.State)
	if err != nil {
		return err
	}
	if bytes.Equal(before, after) {
		return nil
	}
	return plan.SaveState(t.StatePath, t.State)
}

// FleetLand is what one land --all did: one result per plan, and the combined
// branch when two or more plans put work on it.
type FleetLand struct {
	Plans     []FleetLandPlan
	NotLanded []string
	Branch    string
	Worktree  string
	Merged    []string
	Gate      []GateResult
	Conflict  string
	Reason    string
	// Held is set when an interrupt cut a gate short. The sweep stopped there,
	// so nothing is a finding and the fleet branch is withheld.
	Held bool
}

type FleetLandPlan struct {
	Encounter string
	Result    LandResult
}

// Good reports whether the combined branch may be called proven: it exists, no
// conflict stopped it, and every gate passed on it.
func (r FleetLand) Good() bool {
	if r.Branch == "" || r.Conflict != "" || len(r.NotLanded) > 0 {
		return false
	}
	for _, g := range r.Gate {
		if !g.OK {
			return false
		}
	}
	return true
}

// Unproved names the plans land refused because nothing proved their done
// units. Each plan keeps sweeping, so this is a finding, not a stop.
func (r FleetLand) Unproved() []string {
	var out []string
	for _, p := range r.Plans {
		if len(p.Result.Unproved) > 0 {
			out = append(out, p.Encounter)
		}
	}
	return out
}

// FailedGates names the units whose accept failed on the combined tree.
func (r FleetLand) FailedGates() []string {
	var out []string
	for _, g := range r.Gate {
		if !g.OK {
			out = append(out, g.Unit)
		}
	}
	return out
}

func (r FleetLand) String() string {
	var b strings.Builder
	for _, p := range r.Plans {
		for _, line := range resultLines(p.Result.String()) {
			fmt.Fprintf(&b, "%s: %s\n", p.Encounter, line)
		}
	}
	if len(r.NotLanded) > 0 {
		fmt.Fprintf(&b, "did not land: %s\n", strings.Join(r.NotLanded, " "))
	}
	if r.Conflict != "" {
		fmt.Fprintf(&b, "conflict landing %s on %s: %s\n", r.Conflict, r.Branch, r.Reason)
		fmt.Fprintf(&b, "%s is not good: merged before the conflict: %s\n", r.Branch, orNone(r.Merged))
		return b.String()
	}
	if r.Branch == "" {
		return b.String()
	}
	fmt.Fprintf(&b, "fleet branch %s in %s\n", r.Branch, r.Worktree)
	fmt.Fprintf(&b, "  merged: %s\n", orNone(r.Merged))
	for _, g := range r.Gate {
		mark := "ok  "
		switch {
		case g.TimedOut:
			mark = "BLOCKED"
		case !g.OK:
			mark = "FAIL"
		}
		fmt.Fprintf(&b, "  %s %s: %s (%s)\n", mark, g.Unit, g.Command, g.Receipt)
	}
	// A branch whose gate failed is on disk and holds the failing unit. It is
	// never reported the way a proven one is.
	if failed := r.FailedGates(); len(failed) > 0 {
		fmt.Fprintf(&b, "%s is not good: %s failed on the combined tree\n", r.Branch, strings.Join(failed, " "))
	}
	return b.String()
}

// fleetSource is one plan's integration branch on its way into the combined
// branch: the branch, the units that went into it and the plan they came from.
type fleetSource struct {
	Encounter string
	PlanPath  string
	Branch    string
	Units     []string
	Plan      plan.Plan
}

// LandAll lands each plan exactly as land does, then combines the plans that
// merged something on one branch, in sorted plan-path order so the combined
// branch is reproducible, and runs every merged unit's accept against it.
//
// Every plan is landed even when an earlier one fails: each plan's land stands
// on its own. The combined branch is withheld when any plan conflicted or failed
// its own gate, because half a fleet on one branch would be a lie about what the
// fleet proved.
func LandAll(ctx context.Context, o DispatchOpts, targets []*FleetTarget, branch string) (FleetLand, error) {
	res, sources, withheld, err := landTargets(ctx, o, targets)
	if err != nil || res.Held || withheld || len(sources) < 2 {
		// One plan's integration branch is the whole result, so there is
		// nothing to combine and nothing new to prove.
		return res, err
	}
	sort.SliceStable(sources, func(i, j int) bool { return sources[i].PlanPath < sources[j].PlanPath })
	repo, base := sources[0].Plan.Repo, sources[0].Plan.Base
	res.Branch = branch
	res.Worktree = BranchWorktreePath(repo, branch)
	if err := plan.EnsureIntegrationWorktree(repo, base, res.Worktree, res.Branch); err != nil {
		return res, err
	}
	if !mergeSources(o, &res, sources) {
		return res, nil
	}
	gateCombined(ctx, o, &res, sources)
	return res, nil
}

// landTargets lands every plan on its own integration branch and returns the
// plans that produced a source to combine. A held plan stops the sweep, and a
// conflicted plan or a failed gate withholds the combined branch.
func landTargets(ctx context.Context, o DispatchOpts, targets []*FleetTarget) (FleetLand, []fleetSource, bool, error) {
	var res FleetLand
	var sources []fleetSource
	withheld := false
	for _, t := range targets {
		to := o
		to.PlanPath, to.StatePath = t.PlanPath, t.StatePath
		r, err := Land(ctx, to, t.Plan, &t.State)
		if err != nil {
			return res, nil, false, err
		}
		if err := plan.SaveState(t.StatePath, t.State); err != nil {
			return res, nil, false, err
		}
		res.Plans = append(res.Plans, FleetLandPlan{Encounter: t.Encounter(), Result: r})
		if r.Held {
			// The operator stopped the sweep mid-gate. Nothing after this point
			// was judged or landed, so the sweep stops and claims nothing.
			res.Held = true
			return res, nil, false, nil
		}
		switch {
		case len(r.Unproved) > 0:
			// A plan whose done work nothing proved is refused whole: its
			// branch stays out of the combined tree, and the sweep keeps going
			// so a per-plan refusal never stops a fleet.
			withheld = true
			res.NotLanded = append(res.NotLanded, t.Encounter())
		case r.Conflict != "" || !GatesPassed(r):
			withheld = true
			if len(r.Merged) > 0 || r.Conflict != "" {
				res.NotLanded = append(res.NotLanded, t.Encounter())
			}
		case len(r.Merged) > 0:
			sources = append(sources, fleetSource{
				Encounter: t.Encounter(),
				PlanPath:  t.PlanPath,
				Branch:    plan.FindIntegrationBranch(t.Plan.Repo, t.Encounter()),
				Units:     r.Merged,
				Plan:      t.Plan,
			})
		}
	}
	return res, sources, withheld, nil
}

// mergeSources merges each plan's integration branch into the combined tree. It
// reports whether the merge went through: a conflict is recorded in res and
// aborts the merge.
func mergeSources(o DispatchOpts, res *FleetLand, sources []fleetSource) bool {
	for _, src := range sources {
		ids := make([]string, 0, len(src.Units))
		for _, id := range src.Units {
			ids = append(ids, src.Encounter+"/"+id)
		}
		if _, err := plan.GitRun(res.Worktree, "merge", "--no-ff", src.Branch, "-m",
			"fleet: land "+strings.Join(ids, " ")); err != nil {
			res.Conflict, res.Reason = src.Encounter, LastLine(err.Error())
			if _, abortErr := plan.GitRun(res.Worktree, "merge", "--abort"); abortErr != nil {
				fmt.Fprintf(o.Out, "could not abort the merge in %s: %v\n", res.Worktree, abortErr)
			}
			return false
		}
		res.Merged = append(res.Merged, ids...)
	}
	return true
}

// gateCombined runs each unit's own accept command against the combined tree.
// A unit that passed on its plan's integration branch can still fail here,
// which is the point of combining before believing anything.
func gateCombined(ctx context.Context, o DispatchOpts, res *FleetLand, sources []fleetSource) {
	if o.SkipGate {
		return
	}
	for _, src := range sources {
		for _, id := range src.Units {
			u, ok := plan.FindUnit(src.Plan, id)
			if !ok || u.Accept == "" {
				continue
			}
			cmdCtx, cancel := AcceptContext(ctx, o)
			out, err := AcceptCommand(cmdCtx, res.Worktree, u.Accept)
			// The cause must be read before cancel, or every failed gate
			// would look like an interrupted one.
			held := err != nil && AcceptCutShort(cmdCtx, o)
			timedOut := err != nil && AcceptTimedOut(cmdCtx, o)
			cancel()
			if held {
				// The operator interrupted the sweep and this gate was killed
				// with it. It was not judged, so it is not a failed gate, and
				// no further gate runs under a cancelled context.
				res.Held = true
				return
			}
			receipt := LastLine(string(out))
			if timedOut {
				receipt = fmt.Sprintf("timed out after %s", o.AcceptTimeout)
			}
			res.Gate = append(res.Gate, GateResult{
				Unit: src.Encounter + "/" + id, Command: u.Accept, OK: err == nil, Receipt: receipt, TimedOut: timedOut,
			})
		}
	}
}

// GatesPassed reports whether a plan's own land gates all passed. A plan with
// no gate at all passed.
func GatesPassed(r LandResult) bool {
	for _, g := range r.Gate {
		if !g.OK {
			return false
		}
	}
	return true
}

// BranchWorktreePath is where a branch's worktree sits under the project's
// convention, the same place a lane branch goes: the slash is sanitized, never
// nested, so no worktree lives inside another.
func BranchWorktreePath(repo, branch string) string {
	root := filepath.Base(repo) + ".worktrees"
	return filepath.Join(filepath.Dir(repo), root, strings.ReplaceAll(branch, "/", "-"))
}

// WorktreeOnBranch reports whether path is a worktree sitting on branch.
func WorktreeOnBranch(path, branch string) bool {
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return false
	}
	head, err := plan.GitRun(path, "rev-parse", "--abbrev-ref", "HEAD")
	return err == nil && head == branch
}
