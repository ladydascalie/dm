package dispatch

import (
	"context"
	"dm/internal/cells"
	"dm/internal/plan"
	"fmt"
	"strings"
)

// land merges what is done, in declaration order, into one integration branch,
// then runs every merged unit's acceptance command against the result. It never
// touches the base branch: landing produces a branch and a verdict, and the
// operator decides what to do with them.

type LandResult struct {
	Branch   string
	Worktree string
	Merged   []string
	Gate     []GateResult
	Conflict string
	Reason   string
	// Held is set when a gate was cut short by an interrupt rather than failing
	// on its own. Nothing is claimed about that unit, so no gate is recorded.
	Held bool
	// Unproved names the done units nothing proved. A land that sets it refused
	// before it cut a branch: no unit is merged and nothing is recorded.
	Unproved []Unproved
}

type GateResult struct {
	Unit    string
	Command string
	OK      bool
	Receipt string
	// TimedOut is set when the gate ran into its own --accept-timeout. The
	// unit was not disproved, so the line reads BLOCKED, not FAIL.
	TimedOut bool
}

// Unproved is a done unit whose done is a status somebody set. Command is the
// accept its loop declares, empty when the plan declares none: that command
// already ran in the fixer's worktree, so land cannot re-run it on the merged
// tree. A unit carrying its own accept is proved by that accept and never
// appears here.
type Unproved struct {
	Unit    string
	Command string
	Loop    string
}

func (u Unproved) String() string {
	if u.Command != "" {
		return fmt.Sprintf("unproved: %s is done with no accept command; loop %s's accept %q already ran in the fixer's worktree, "+
			"so land cannot re-run it on the merged tree: pass --force to land it unproved", u.Unit, u.Loop, u.Command)
	}
	return fmt.Sprintf("unproved: %s is done with no accept command, so land cannot prove it: "+
		"add accept: <cmd> to the plan, or pass --force to land it unproved", u.Unit)
}

func (r LandResult) String() string {
	var b strings.Builder
	if len(r.Unproved) > 0 {
		for _, u := range r.Unproved {
			fmt.Fprintf(&b, "%s\n", u)
		}
		return b.String()
	}
	if r.Conflict != "" {
		fmt.Fprintf(&b, "conflict landing %s: %s\n", r.Conflict, r.Reason)
		fmt.Fprintf(&b, "merged before the conflict: %s\n", orNone(r.Merged))
		return b.String()
	}
	if len(r.Merged) == 0 {
		b.WriteString("nothing to land\n")
		return b.String()
	}
	fmt.Fprintf(&b, "merged %d units on %s in %s\n", len(r.Merged), r.Branch, r.Worktree)
	fmt.Fprintf(&b, "  %s\n", strings.Join(r.Merged, " "))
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
	return b.String()
}

func orNone(list []string) string {
	if len(list) == 0 {
		return "none"
	}
	return strings.Join(list, " ")
}

// Landable returns the done units that produced code: a staff unit has a
// verdict, not a branch, so there is nothing to merge for it.
func Landable(p plan.Plan, st *plan.State) []plan.Unit {
	var out []plan.Unit
	for _, u := range p.Units {
		if st.UnitStatus(u.ID) != "done" {
			continue
		}
		m, ok := plan.FindMinion(p, u.Minion)
		if !ok || !plan.Writes(m.Role) {
			continue
		}
		out = append(out, u)
	}
	return out
}

// proved reports whether a done unit carries its own proof. An accept is a
// command land re-runs. A promoting review writes "proved by <review>" and only
// promotes when the review carries an accept, so it is proof too. An integrator
// is exempt: the schema forbids its accept, so refusing it would make --force
// mandatory for every plan that has one. Everything else is a status somebody
// set by hand, and u.Accept == "" alone is not the test.
func proved(p plan.Plan, st *plan.State, u plan.Unit) bool {
	if u.Accept != "" || strings.HasPrefix(st.Units[u.ID].Note, "proved by ") {
		return true
	}
	m, ok := plan.FindMinion(p, u.Minion)
	return ok && m.Role == plan.RoleIntegrator
}

// unprovedFor builds the refusal line for one unit: the accept its loop
// declares, else the admission that no command exists.
func unprovedFor(p plan.Plan, u plan.Unit) Unproved {
	out := Unproved{Unit: u.ID}
	if u.Loop == "" {
		return out
	}
	for _, l := range p.Loops {
		if l.ID == u.Loop && l.Accept != "" {
			out.Command, out.Loop = l.Accept, l.ID
			return out
		}
	}
	return out
}

func unprovedUnits(p plan.Plan, st *plan.State, units []plan.Unit) []Unproved {
	var out []Unproved
	for _, u := range units {
		if !proved(p, st, u) {
			out = append(out, unprovedFor(p, u))
		}
	}
	return out
}

// landGroup is every done unit a minion produced. One minion is one branch, so
// it merges once however many units it finished.
type landGroup struct {
	Minion string
	Units  []plan.Unit
}

// groupByMinion keeps the declaration order of each minion's first done unit,
// so the merge order matches the plan rather than the map.
func groupByMinion(units []plan.Unit) []landGroup {
	var groups []landGroup
	at := map[string]int{}
	for _, u := range units {
		i, ok := at[u.Minion]
		if !ok {
			i = len(groups)
			at[u.Minion] = i
			groups = append(groups, landGroup{Minion: u.Minion})
		}
		groups[i].Units = append(groups[i].Units, u)
	}
	return groups
}

func Land(ctx context.Context, o DispatchOpts, p plan.Plan, st *plan.State) (LandResult, error) {
	var res LandResult
	units := Landable(p, st)
	if len(units) == 0 {
		return res, nil
	}
	// A done unit nothing proved is a status, not a result. Refuse before the
	// branch is cut, so a refusal leaves no branch, no worktree and no
	// `landed` record, and the next land repeats the same judgment. --force is
	// the same escape that accepts a plan edited after dispatch.
	if !o.Force {
		if res.Unproved = unprovedUnits(p, st, units); len(res.Unproved) > 0 {
			return res, nil
		}
	}
	res.Branch = plan.FindIntegrationBranch(p.Repo, p.Encounter)
	res.Worktree = plan.LanePath(p, "integration")
	if err := plan.EnsureIntegrationWorktree(p.Repo, p.Base, res.Worktree, res.Branch); err != nil {
		return res, err
	}

	commit := map[string]string{} // the merge each unit landed at
	for _, g := range groupByMinion(units) {
		// LaneBranchNow is the whole answer, worktree present or gone: it
		// prefers the worktree's own branch, then the ref with commits ahead of
		// base, and never names a ref that is not one of the lane's two shapes.
		// The state's recorded branch is not proof of anything here: a stale
		// record would beat the ref that holds the work, and a foreign record
		// would merge another branch as this lane's.
		branch := plan.LaneBranchNow(p.Repo, p.Base, p.Encounter, g.Minion, plan.LanePath(p, g.Minion))
		ids := make([]string, 0, len(g.Units))
		for _, u := range g.Units {
			ids = append(ids, u.ID)
		}
		if _, err := plan.GitRun(res.Worktree, "merge", "--no-ff", branch, "-m",
			fmt.Sprintf("land %s: %s", strings.Join(ids, " "), FirstLine(g.Units[0].Goal))); err != nil {
			res.Conflict, res.Reason = g.Units[0].ID, LastLine(err.Error())
			if _, abortErr := plan.GitRun(res.Worktree, "merge", "--abort"); abortErr != nil {
				fmt.Fprintf(o.Out, "could not abort the merge in %s: %v\n", res.Worktree, abortErr)
			}
			return res, nil
		}
		head, _ := plan.GitRun(res.Worktree, "rev-parse", "--short", "HEAD")
		for _, u := range g.Units {
			res.Merged = append(res.Merged, u.ID)
			commit[u.ID] = head
		}
	}

	// The gate is each unit's own acceptance command, run against the merged
	// result. A unit that passed alone can still fail here, which is the point.
	for _, u := range units {
		if o.SkipGate || u.Accept == "" {
			continue
		}
		cmdCtx, cancel := AcceptContext(ctx, o)
		out, err := AcceptCommand(cmdCtx, res.Worktree, u.Accept)
		// The cause must be read before cancel, or every failed gate would look
		// like an interrupted one.
		held := err != nil && AcceptCutShort(cmdCtx, o)
		timedOut := err != nil && AcceptTimedOut(cmdCtx, o)
		cancel()
		if held {
			// The operator interrupted the sweep and the gate was killed with
			// it. That is not a failed gate: nothing is judged and the sweep
			// stops where it is.
			res.Held = true
			break
		}
		receipt := LastLine(string(out))
		if timedOut {
			receipt = fmt.Sprintf("timed out after %s", o.AcceptTimeout)
		}
		res.Gate = append(res.Gate, GateResult{
			Unit: u.ID, Command: u.Accept, OK: err == nil, Receipt: receipt, TimedOut: timedOut,
		})
		if err != nil {
			break
		}
	}

	// A unit is landed when its gate passed, it has no gate, or the gate was
	// skipped. A failed gate leaves that unit and every unit after it unlanded,
	// so land exits 1 and claims nothing about them.
	passed := map[string]bool{}
	for _, g := range res.Gate {
		passed[g.Unit] = g.OK
	}
	for _, u := range units {
		switch {
		case o.SkipGate || u.Accept == "":
		case passed[u.ID]:
		default:
			return res, nil
		}
		st.SetLanded(u.ID, res.Branch, commit[u.ID])
	}
	return res, nil
}

func FirstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return cells.Truncate(strings.TrimSpace(s), 80)
}
