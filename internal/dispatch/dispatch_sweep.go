package dispatch

import (
	"context"
	"dm/internal/cells"
	"dm/internal/fleet"
	"dm/internal/pidsig"
	"dm/internal/plan"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// Settle runs the acceptance command. It is the only path to done.
func Settle(ctx context.Context, o DispatchOpts, p plan.Plan, st *plan.State, u plan.Unit, m plan.Minion) string {
	report := ReportPath(o.PlanPath, u.ID)
	// judge records the outcome it was asked for. A write the state refused
	// leaves the unit where it was, so nothing is claimed and the next sweep
	// judges it again.
	judge := func(status, note string) string {
		if !setStatus(o.Out, st.SetUnit, u.ID, status, note) {
			return "held"
		}
		return status
	}
	if _, err := os.Stat(report); err != nil {
		return judge("blocked", "settled with no report at "+report)
	}
	// Dungeon commits the lane's work on the lane branch before the accept runs.
	// A change outside the unit's paths still blocks the unit and names the files.
	blocked, laneNote := plan.BlockedByWorktree(o.PlanPath, p, st, u, m)
	if blocked {
		return "blocked"
	}
	if u.Verdict != "" {
		return SettleVerdict(st, u, report)
	}
	if u.Accept == "" {
		return judge("unproven", "no accept command, so nothing can prove it")
	}
	cmdCtx, cancel := AcceptContext(ctx, o)
	defer cancel()
	out, err := AcceptCommand(cmdCtx, plan.MinionDir(p, m), u.Accept)
	receipt := LastLine(string(out))
	if err != nil {
		if AcceptCutShort(cmdCtx, o) {
			// The sweep was interrupted or ran out of time, not the gate. The
			// unit was not judged, so it stays working and the next sweep
			// settles it.
			return "held"
		}
		if AcceptTimedOut(cmdCtx, o) {
			// The gate ran into its own --accept-timeout. That proves nothing
			// about the unit, so it is blocked, not rejected, and the note
			// names the limit and the command.
			return judge("blocked", fmt.Sprintf("accept timed out after %s: %s", o.AcceptTimeout, u.Accept))
		}
		return judge("rejected", fmt.Sprintf("accept failed: %s (%s)", u.Accept, receipt))
	}
	note := fmt.Sprintf("accept: %s ok (%s)", u.Accept, receipt)
	if laneNote != "" {
		// Work inside the unit's paths is already committed in the tree, so
		// there was nothing for dungeon to commit. Nothing blocks: the work is
		// there and this gate proved it. The note names the files, so the
		// parent can see what carried them.
		note += "; " + laneNote
	}
	return judge("done", note)
}

// withoutLaneVars returns env with the lane markers removed and every other
// variable kept, DM_PANE, DM_SESSION and DM_STATE included: those are dm's own
// plumbing and a gate may read them. Only the markers go, because their presence
// is what a guard test inside the repo reads to refuse as a lane.
func withoutLaneVars(env []string) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		name, _, _ := strings.Cut(e, "=")
		if Contains(LaneVars, name) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// AcceptContext bounds one accept command by its own limit and by the sweep's
// deadline, whichever comes first, so --timeout covers an accept and not just
// the sleep between passes.
func AcceptContext(ctx context.Context, o DispatchOpts) (context.Context, context.CancelFunc) {
	limit := time.Now().Add(o.AcceptTimeout)
	if !o.Deadline.IsZero() && o.Deadline.Before(limit) {
		limit = o.Deadline
	}
	return context.WithDeadline(ctx, limit)
}

// AcceptCommand runs one accept command, bounded by cmdCtx. The command gets its
// own process group, so a gate that forks (go test, make, npm test) is killed
// with everything it started. Killing only sh leaves a grandchild holding the
// output pipe, and the caller then waits for that grandchild instead of for the
// deadline.
//
// The command runs with the lane markers stripped: a gate proves the checkout it
// runs in, not the pane that launched the sweep. Left in place, a guard test
// inside the repo sees a lane marker and refuses as a lane before it exercises
// the CLI, so the unit fails for a reason that names nothing about it.
func AcceptCommand(cmdCtx context.Context, dir, command string) ([]byte, error) {
	cmd := exec.CommandContext(cmdCtx, "sh", "-c", command)
	cmd.Dir = dir
	cmd.Env = withoutLaneVars(os.Environ())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if err := pidsig.SignalGroup(cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		return nil
	}
	// A backstop for anything that left the group: waiting on its pipes must not
	// outlive the deadline by more than this.
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 0 {
		// The gate passed and left a child holding its output. The exit status
		// is the proof; a process it started is not the gate's verdict.
		err = nil
	}
	return out, err
}

// AcceptCutShort reports whether an accept command was stopped by the caller
// rather than by failing on its own. An interrupted sweep cancels the context,
// and a sweep deadline expires it; an accept that runs into its own
// --accept-timeout is a blocked unit, not an unfinished sweep.
func AcceptCutShort(cmdCtx context.Context, o DispatchOpts) bool {
	switch {
	case errors.Is(cmdCtx.Err(), context.Canceled):
		return true
	case errors.Is(cmdCtx.Err(), context.DeadlineExceeded):
		return !o.Deadline.IsZero() && !time.Now().Before(o.Deadline)
	}
	return false
}

// AcceptTimedOut reports whether an accept command was stopped by its own
// --accept-timeout rather than by the sweep's deadline. The gate was not
// disproved, so the unit settles blocked and land prints BLOCKED.
func AcceptTimedOut(cmdCtx context.Context, o DispatchOpts) bool {
	if !errors.Is(cmdCtx.Err(), context.DeadlineExceeded) {
		return false
	}
	deadline, ok := cmdCtx.Deadline()
	if !ok {
		return false
	}
	// AcceptContext keeps the earlier of the accept limit and the sweep's
	// deadline, so an effective deadline before the sweep's is the accept's own.
	return o.Deadline.IsZero() || deadline.Before(o.Deadline)
}

// SettleVerdict proves a reviewer unit by its report, not by a shell command.
// Any report line whose trimmed text equals the wanted verdict proves it. A
// report without that line rejects the unit and names what it saw instead.
func SettleVerdict(st *plan.State, u plan.Unit, report string) string {
	raw, err := os.ReadFile(report)
	if err != nil {
		if !setStatus(nil, st.SetUnit, u.ID, "blocked", "settled with no readable report at "+report) {
			return "held"
		}
		return "blocked"
	}
	seen := "none"
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "Merge verdict:") {
			seen = line
		}
		if line == u.Verdict {
			if !setStatus(nil, st.SetUnit, u.ID, "done", "verdict: "+line) {
				return "held"
			}
			return "done"
		}
	}
	if !setStatus(nil, st.SetUnit, u.ID, "failed",
		fmt.Sprintf("wanted verdict %q, last Merge verdict: %s", u.Verdict, seen)) {
		return "held"
	}
	return "failed"
}

func LastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	line := strings.TrimSpace(lines[len(lines)-1])
	if line == "" {
		line = "no output"
	}
	return cells.Truncate(line, 120)
}

// Reconcile looks at every working unit and settles the ones whose lane has
// stopped. A lane that is still working is left alone: guessing would settle
// work that is still running. A lane the multiplexer cannot classify is held
// until its report exists, then judged by its accept command, because with no
// status protocol the report is the only finish signal there is.
//
// A working unit whose prompt was never confirmed is delivered again instead of
// being settled or left alone: the paste may never have landed, and a lane that
// was never told to work cannot finish. A lane that already wrote its report
// did get the brief, so the marker is cleared and the unit settles as usual.
func Reconcile(ctx context.Context, h fleet.Client, o DispatchOpts, p plan.Plan, st *plan.State, d *Digest) bool {
	// An unreadable fleet settles nothing: calling a working lane blocked
	// because the backend blinked would be a false claim.
	agents, err := h.Agents(ctx)
	if err != nil {
		return false
	}
	progressed := false
	for _, u := range p.Units {
		if st.UnitStatus(u.ID) != "working" {
			continue
		}
		m, ok := plan.FindMinion(p, u.Minion)
		if !ok {
			continue
		}
		job := unitJob{Opts: o, Plan: p, State: st, Unit: u, Minion: m}
		if reconcileUnit(ctx, h, job, agents, d) {
			progressed = true
		}
	}
	if progressed && !o.DryRun {
		if err := plan.SaveState(o.StatePath, *st); err != nil {
			fmt.Fprintf(o.Out, "could not save the state: %v\n", err)
		}
	}
	d.PlanFix = PlanFixes(p, st, *d)
	return progressed && !o.DryRun
}

// reconcileUnit judges one working unit. It reports whether the pass changed
// the unit's state.
func reconcileUnit(ctx context.Context, h fleet.Client, job unitJob, agents map[string]plan.Agent, d *Digest) bool {
	o, st, u, m := job.Opts, job.State, job.Unit, job.Minion
	a, live := agents[st.AgentName(m.ID)]
	if !live {
		if o.DryRun {
			d.WouldBlock = append(d.WouldBlock, u.ID)
			return false
		}
		if !setStatus(o.Out, st.SetUnit, u.ID, "blocked", "minion "+m.ID+" has no live agent") {
			return false
		}
		d.Blocked = append(d.Blocked, u.ID)
		return true
	}
	if st.PromptIsPending(u.ID) {
		if handled, progressed := reconcilePendingPrompt(ctx, h, job, d); handled {
			return progressed
		}
	}
	switch a.Status {
	case plan.AgentBlocked:
		if o.DryRun {
			d.WouldBlock = append(d.WouldBlock, u.ID)
			return false
		}
		if !setStatus(o.Out, st.SetUnit, u.ID, "blocked", "lane is waiting on you in "+a.Pane) {
			return false
		}
		d.Blocked = append(d.Blocked, u.ID)
		return true
	case plan.AgentIdle, plan.AgentDone:
	case plan.AgentUnknown:
		// No status protocol: the report is the only finish signal, so the
		// lane is held until it lands. Settling early would call a working
		// unit blocked on the first poll and never look at it again.
		if _, err := os.Stat(ReportPath(o.PlanPath, u.ID)); err != nil {
			return false
		}
	default:
		// The lane still reads working while its report is already on disk: a
		// lane writes the report and posts done in either order, so its status
		// frame can lag by a pass. Nothing is settled here, because guessing
		// would settle a lane that is still running. The digest line says why
		// this pass moves nothing, so the operator is not told there is
		// nothing to do.
		if _, err := os.Stat(ReportPath(o.PlanPath, u.ID)); err == nil && !Contains(d.ReportReady, u.ID) {
			d.ReportReady = append(d.ReportReady, u.ID)
		}
		return false
	}
	if o.DryRun {
		// Settling runs the accept command, commits the lane and writes the
		// unit. A preview says what it would settle and stops there.
		d.WouldSettle = append(d.WouldSettle, u.ID)
		return false
	}
	return settleUnit(ctx, h, job, d)
}

// reconcilePendingPrompt delivers the brief a lane may never have received. It
// reports whether the prompt branch handled the unit, and whether that
// handling changed the state.
func reconcilePendingPrompt(ctx context.Context, h fleet.Client, job unitJob, d *Digest) (handled, progressed bool) {
	o, st, u, m := job.Opts, job.State, job.Unit, job.Minion
	if _, err := os.Stat(ReportPath(o.PlanPath, u.ID)); err != nil {
		if err := dispatchUnit(ctx, h, job); err != nil {
			// The state still says unconfirmed, so the next pass tries
			// again. Reporting it keeps the failure visible.
			fmt.Fprintf(o.Out, "%s: %v\n", u.ID, err)
		} else if o.DryRun {
			d.Would = append(d.Would, u.ID+" to "+m.ID)
		} else {
			d.Dispatched = append(d.Dispatched, u.ID)
		}
		return true, !o.DryRun
	}
	// A report proves the lane was told its brief, whatever the marker
	// says, so the unit settles below rather than prompt a second time.
	if !o.DryRun {
		st.SetPromptPending(u.ID, false)
	}
	return false, false
}

// settleUnit runs the accept command and records the verdict in the digest.
// Every settlement path counts as progress.
func settleUnit(ctx context.Context, h fleet.Client, job unitJob, d *Digest) bool {
	o, p, st, u, m := job.Opts, job.Plan, job.State, job.Unit, job.Minion
	switch Settle(ctx, o, p, st, u, m) {
	case "done":
		plan.StopLoopAfter(p, st, u.ID)
		plan.PromoteLoopFix(p, st, u.ID)
		d.Done = append(d.Done, u.ID)
		key := LaneBoxKey(p.Encounter, m.ID)
		if err := h.MarkReadyToReap(ctx, key); err != nil {
			fmt.Fprintf(o.Out, "could not mark %s ready to be reaped: %v\n", key, err)
		}
	case "failed":
		d.Failed = append(d.Failed, u.ID)
	case "rejected":
		d.Rejected = append(d.Rejected, u.ID)
	case "unproven":
		d.Unproven = append(d.Unproven, u.ID)
	case "held":
		// The sweep ran out of time inside the accept command, or the state
		// refused the write. Nothing is claimed about the unit: it stays
		// working.
	default:
		d.Blocked = append(d.Blocked, u.ID)
	}
	return true
}

// ReadyUnits returns the planned units whose deps have all landed. A failed
// dep counts: it may be the review that tells the fixer what to do. So does an
// unproven dep when the dep is provisional, because the next review judges it.
func ReadyUnits(planPath string, p plan.Plan, st *plan.State) []plan.Unit {
	var out []plan.Unit
	for _, u := range p.Units {
		if st.UnitStatus(u.ID) != "planned" {
			continue
		}
		ready := true
		for _, d := range u.Deps {
			if !plan.DepSatisfied(planPath, p, st, d) {
				ready = false
				break
			}
		}
		if ready {
			out = append(out, u)
		}
	}
	return out
}

// LandedNote names the ref and commit a cross-plan dep landed on, so the brief
// points at a report that is really on a branch. A missing state says nothing.
func LandedNote(planPath, unit string) string {
	other, err := plan.LoadState(plan.StatePath(planPath))
	if err != nil {
		return ""
	}
	if l := other.Units[unit].Landed; l != nil {
		return "landed on " + l.String()
	}
	return ""
}

func WorkingCount(p plan.Plan, st *plan.State) int {
	n := 0
	for _, u := range p.Units {
		if st.UnitStatus(u.ID) == "working" {
			n++
		}
	}
	return n
}

// Step is one pass over one encounter: settle the lanes that stopped, then
// dispatch every ready unit into the slots the plan has left. It is the whole
// of one next round, and next and next --all both loop over it, so the dispatch
// rules have exactly one home.
//
// It reports whether the pass changed something. An unreadable fleet is an
// error: a caller must not guess which lanes are alive.
func Step(ctx context.Context, h fleet.Client, o DispatchOpts, p plan.Plan, st *plan.State, d *Digest) (bool, error) {
	progressed := Reconcile(ctx, h, o, p, st, d)

	// Every plan keeps its own cap: a fleet has no shared slot pool.
	slots := len(p.Minions)
	if p.Concurrency > 0 {
		slots = p.Concurrency - WorkingCount(p, st)
	}
	agents, err := h.Agents(ctx)
	if err != nil {
		return progressed, fmt.Errorf("could not read the fleet: %w", err)
	}
	busy := map[string]bool{}
	for _, u := range p.Units {
		if st.UnitStatus(u.ID) == "working" {
			busy[u.Minion] = true
		}
	}

	for _, u := range ReadyUnits(o.PlanPath, p, st) {
		if slots <= 0 {
			break
		}
		m, ok := plan.FindMinion(p, u.Minion)
		if !ok || busy[m.ID] {
			continue
		}
		if _, live := agents[st.AgentName(m.ID)]; !live {
			if !Contains(d.NoLane, u.ID) {
				d.NoLane = append(d.NoLane, u.ID)
			}
			continue
		}
		if err := dispatchUnit(ctx, h, unitJob{Opts: o, Plan: p, State: st, Unit: u, Minion: m}); err != nil {
			d.Blocked = append(d.Blocked, u.ID)
			fmt.Fprintf(o.Out, "%s: %v\n", u.ID, err)
			continue
		}
		if o.DryRun {
			// One pass dispatches one unit per minion and stops at the cap, so
			// the preview takes the same slots a real pass would.
			d.Would = append(d.Would, u.ID+" to "+m.ID)
			busy[m.ID] = true
			slots--
			continue
		}
		busy[m.ID] = true
		slots--
		d.Dispatched = append(d.Dispatched, u.ID)
		progressed = true
	}
	d.PlanFix = PlanFixes(p, st, *d)
	return progressed, nil
}

// Next drives the encounter until nothing can move: settle what landed,
// dispatch what is ready, wait, repeat.
func Next(ctx context.Context, h fleet.Client, o DispatchOpts, p plan.Plan, st *plan.State) (Digest, error) {
	var d Digest
	if o.ParentPane == "" {
		o.ParentPane = h.SelfPane(ctx)
	}
	deadline := time.Now().Add(o.Timeout)

	for {
		if _, err := Step(ctx, h, o, p, st, &d); err != nil {
			if ctx.Err() != nil {
				fmt.Fprintln(o.Out, StopLine(ctx, "dm plan next"))
				break
			}
			return d, err
		}
		if o.DryRun {
			return d, nil
		}
		if WorkingCount(p, st) == 0 {
			break
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			fmt.Fprintln(o.Out, StopLine(ctx, "dm plan next"))
			break
		}
		// The wait watches the context as well as the clock, so an interrupt
		// stops the loop instead of sleeping out the rest of the interval.
		if !WaitPoll(ctx, o.Poll) {
			fmt.Fprintln(o.Out, StopLine(ctx, "dm plan next"))
			break
		}
	}
	return d, nil
}

// WaitPoll waits one poll interval and reports whether it ran out. It returns
// false as soon as the context is done, so an interrupt during a poll sleep
// returns at once instead of waiting the interval out. It starts no goroutine,
// so nothing outlives the call.
func WaitPoll(ctx context.Context, poll time.Duration) bool {
	t := time.NewTimer(poll)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// StopLine says why a loop stopped while lanes are still working: the operator
// interrupted it, or the sweep ran out of time.
func StopLine(ctx context.Context, again string) string {
	if ctx.Err() != nil {
		return "interrupted: lanes still working, run " + again + " again"
	}
	return "timeout: lanes still working, run " + again + " again"
}

func Contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
