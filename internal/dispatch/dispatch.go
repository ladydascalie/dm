package dispatch

import (
	"context"
	"dm/internal/fleet"
	"dm/internal/plan"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A dispatch is five steps: write the brief, submit it to the lane, wait for
// the lane to settle, read the report, run the acceptance command. Only the
// last step can make a unit done.

type DispatchOpts struct {
	PlanPath      string
	StatePath     string
	Timeout       time.Duration
	AcceptTimeout time.Duration
	Poll          time.Duration
	DryRun        bool
	SkipGate      bool
	Force         bool
	Out           io.Writer
	ParentPane    string
	Backend       string
	// deadline bounds a whole fleet sweep. An accept command takes what is left
	// of it rather than its own --accept-timeout, so one slow gate cannot run
	// the sweep past the timeout it was given.
	Deadline time.Time
}

// GuardPlan refuses a plan edited after dispatch. The hash records what the
// lanes were told; --force accepts the edit and records the new hash.
func (o DispatchOpts) GuardPlan(st *plan.State, stderr io.Writer) int {
	if st.PlanHash == "" {
		return 0
	}
	h, err := plan.PlanHash(o.PlanPath)
	if err != nil {
		fmt.Fprintf(stderr, "dungeon: %v\n", err)
		return 2
	}
	if h == st.PlanHash {
		return 0
	}
	if !o.Force {
		fmt.Fprintf(stderr, "dungeon: plan changed since dispatch (%s, dispatched %s)\n",
			plan.ShortHash(h), plan.ShortHash(st.PlanHash))
		fmt.Fprintln(stderr, "dungeon: re-run dm plan up, or pass --force to accept the edit")
		return 1
	}
	st.PlanHash = h
	if err := plan.SaveState(o.StatePath, *st); err != nil {
		fmt.Fprintf(stderr, "dungeon: %v\n", err)
		return 2
	}
	return 0
}

type Digest struct {
	Dispatched  []string `json:"dispatched,omitempty"`
	Would       []string `json:"would,omitempty"`       // a dry run: what a real pass would have dispatched
	WouldSettle []string `json:"wouldSettle,omitempty"` // a dry run: what a real pass would have settled
	WouldBlock  []string `json:"wouldBlock,omitempty"`  // a dry run: what a real pass would have blocked
	Done        []string `json:"done,omitempty"`
	Failed      []string `json:"failed,omitempty"`
	Rejected    []string `json:"rejected,omitempty"`
	Unproven    []string `json:"unproven,omitempty"`
	Blocked     []string `json:"blocked,omitempty"`
	NoLane      []string `json:"noLane,omitempty"`
	ReportReady []string `json:"reportReady,omitempty"` // a lane whose report landed before its status frame
	PlanFix     []string `json:"planFix,omitempty"`
}

// PlanFixes names the plan edit a blocked or unproven unit is waiting on, so
// the parent asks for a plan change instead of narrating a stalled watch. A
// loop fix settles unproven on purpose: the review after it is the judge, so it
// never gets a hint. A loop whose review settled on a report line gets one:
// its fixes cannot land until the loop declares an accept.
func PlanFixes(p plan.Plan, st *plan.State, d Digest) []string {
	var out []string
	for _, id := range d.Unproven {
		u, ok := plan.FindUnit(p, id)
		if !ok || u.Provisional || u.Loop != "" {
			continue
		}
		if strings.Contains(st.Units[id].Note, "no accept command") {
			out = append(out, id+": add an accept command to the plan, or accept that this unit stays unproven")
		}
	}
	for _, id := range d.Blocked {
		if strings.Contains(st.Units[id].Note, "changed files outside your paths") {
			out = append(out, id+": widen the unit's paths in the plan to cover the files it touched")
		}
	}
	for _, f := range plan.LoopAdvisories(p, st) {
		out = append(out, f.Path+": "+f.Message)
	}
	return out
}

// reportStateWrite names a state write the store refused. The state is the
// record the fleet is judged by, so the failure is printed rather than dropped:
// a lane reported as settled while its state still says working is a fleet that
// disagrees with itself. A nil out writes to stderr, for a caller with no
// writer of its own.
func reportStateWrite(out io.Writer, id, status string, err error) {
	if out == nil {
		out = os.Stderr
	}
	fmt.Fprintf(out, "could not record %s as %s: %v\n", id, status, err)
}

// setStatus writes one unit or minion status and reports whether the state
// took it. The caller passes the state method that owns that status: SetUnit
// for a unit, SetMinion for a minion. A caller that gets false must not report
// the status it asked for.
func setStatus(out io.Writer, set func(id, status, note string) error, id, status, note string) bool {
	if err := set(id, status, note); err != nil {
		reportStateWrite(out, id, status, err)
		return false
	}
	return true
}

func (d Digest) String() string {
	var b strings.Builder
	line := func(label string, ids []string) {
		if len(ids) > 0 {
			fmt.Fprintf(&b, "%s: %s\n", label, strings.Join(ids, " "))
		}
	}
	line("dispatched", d.Dispatched)
	line("would dispatch", d.Would)
	line("would settle", d.WouldSettle)
	line("would block", d.WouldBlock)
	line("done", d.Done)
	line("failed", d.Failed)
	line("rejected", d.Rejected)
	line("unproven", d.Unproven)
	line("blocked", d.Blocked)
	line("no lane", d.NoLane)
	line("report ready", d.ReportReady)
	line("plan fix", d.PlanFix)
	if b.Len() == 0 {
		return "nothing to do\n"
	}
	return b.String()
}

func BriefPath(planPath, unit string) string {
	return filepath.Join(plan.EncounterDir(planPath), "briefs", unit+".md")
}

func ReportPath(planPath, unit string) string {
	return filepath.Join(plan.EncounterDir(planPath), "reports", unit+".md")
}

// LaneBoxKey is the session box key for one lane. It carries the encounter, so
// two encounters that both declare w1 post to two places and one parent
// watching the lane/ prefix sees both.
func LaneBoxKey(encounter, minion string) string {
	return "lane/" + encounter + "/" + minion
}

// BriefData is everything a brief says. It is grouped so the callers pass one
// value instead of a row of positions.
type BriefData struct {
	Minion     plan.Minion
	Unit       plan.Unit
	Dir        string
	Report     string
	DepReports []plan.DepReport
	Ping       string
	PingNote   string
	Base       string
	Lane       plan.MinionState
}

// BriefText is the whole contract the lane gets. It names what to do, what it
// owns, what it may not touch, where to leave the report, where the deps left
// theirs, and how to ping the parent.
func BriefText(d BriefData) string {
	m, u := d.Minion, d.Unit
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", u.ID)
	if d.Lane.Resumed {
		b.WriteString("## Lane branch reused\n\n")
		fmt.Fprintf(&b, "branch: %s\nhead: %s %s\nahead of %s: %d\n",
			d.Lane.Branch, d.Lane.Head, d.Lane.Subject, d.Base, d.Lane.Ahead)
		if d.Lane.Dirty > 0 {
			fmt.Fprintf(&b, "uncommitted files: %d\n", d.Lane.Dirty)
		} else {
			b.WriteString("uncommitted: none\n")
		}
		b.WriteString("\nRead the existing commits before writing. Do not reset or delete them.\n\n")
	}
	if d.Lane.Recreated {
		b.WriteString("## Lane branch recreated\n\n")
		fmt.Fprintf(&b, "branch: %s\ncreated from: %s\n", d.Lane.Branch, d.Base)
		b.WriteString("The old branch had no unique commits, so dungeon replaced it.\n\n")
	}
	fmt.Fprintf(&b, "%s\n\n", u.Goal)
	fmt.Fprintf(&b, "minion: %s (%s)\nworktree: %s\n", m.ID, m.Role, d.Dir)
	if len(u.Paths) > 0 {
		b.WriteString("paths you own:\n")
		for _, path := range u.Paths {
			fmt.Fprintf(&b, "  - %s\n", path)
		}
	}
	if len(u.Deps) > 0 {
		fmt.Fprintf(&b, "deps that landed: %s\n", strings.Join(plan.DepLabels(u.Deps), " "))
	}
	if len(d.DepReports) > 0 {
		b.WriteString("\n## reports from deps\n\n")
		for _, r := range d.DepReports {
			fmt.Fprintf(&b, "- %s: %s", r.ID, r.Path)
			if r.Note != "" {
				fmt.Fprintf(&b, " (%s)", r.Note)
			}
			b.WriteString("\n")
		}
	}
	b.WriteString("\n## If this dispatch arrives again\n\n")
	b.WriteString("It is the same unit and the same worktree: continue from what is already there, do not restart, and write the report once.\n")
	switch {
	case u.Verdict != "":
		fmt.Fprintf(&b, "verdict: %s\n", u.Verdict)
		b.WriteString("Write that line in your report, exactly, when the unit passes.\n")
	case u.Accept != "":
		fmt.Fprintf(&b, "accept: %s\n", u.Accept)
	default:
		b.WriteString("accept: none. This unit cannot be marked done, so say plainly what you did.\n")
	}
	fmt.Fprintf(&b, "\nreport: %s\n", d.Report)
	if d.Ping != "" {
		fmt.Fprintf(&b, "\n## Notify the parent when you finish\n\n")
		b.WriteString("Write the report first, then notify the parent:\n\n")
		fmt.Fprintf(&b, "    %s\n\n", d.Ping)
		b.WriteString(d.PingNote + "\n")
	}
	b.WriteString(`
## What you may not do

- Touch a file outside the paths above.
- Edit the plan or the state file. They are not yours.
- Claim work you did not do.
- Commit. Leave the work in the worktree. Dungeon commits it on the lane
  branch when the lane stops.
- Start another plan. A lane that is asked to plan reports blocked and stops:
  dm plan init, up, next and land refuse inside a lane.

Write the report to the path above. Keep it short: what changed, what you ran,
what you did not do.

## Before you settle

Verify the work before you Settle. Run the accept command when the brief gives
one. Otherwise run the narrowest command that shows the change does what it
claims. If you cannot verify it, write "unverified" in the report and name
what is missing. A command you ran is evidence; a summary is not.
`)
	return b.String()
}

// BriefInput is one brief to write: which encounter, which lane, which run.
type BriefInput struct {
	Opts   DispatchOpts
	Plan   plan.Plan
	Minion plan.Minion
	Unit   plan.Unit
	State  *plan.State
}

func WriteBrief(h fleet.Client, in BriefInput) (string, error) {
	o, p, m, u, st := in.Opts, in.Plan, in.Minion, in.Unit, in.State
	path := BriefPath(o.PlanPath, u.ID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	// Every path in the brief is absolute: the lane runs in a worktree, where a
	// relative .dungeon/ does not exist.
	absReport, err := filepath.Abs(ReportPath(o.PlanPath, u.ID))
	if err != nil {
		return "", err
	}
	depReports := make([]plan.DepReport, 0, len(u.Deps))
	for _, dep := range u.Deps {
		planPath, note := o.PlanPath, ""
		if !dep.Local() {
			planPath = plan.ResolveDepPlan(o.PlanPath, dep)
			note = LandedNote(planPath, dep.Unit)
		}
		abs, err := filepath.Abs(ReportPath(planPath, dep.Unit))
		if err != nil {
			return "", err
		}
		depReports = append(depReports, plan.DepReport{ID: dep.String(), Path: abs, Note: note})
	}
	lane := plan.MinionState{}
	if st != nil {
		switch {
		case plan.Writes(m.Role):
			lane = st.Minions[m.ID]
		case m.Of != "":
			lane = st.Minions[m.Of]
		}
	}
	ping := ""
	pingNote := ""
	if o.ParentPane != "" {
		msg := fmt.Sprintf("%s: %s finished. Report: %s", u.ID, m.ID, absReport)
		ping = h.BoxPing(LaneBoxKey(p.Encounter, m.ID), msg)
		pingNote = "The parent reads the session box. Do not wait for a reply."
	}
	text := BriefText(BriefData{
		Minion:     m,
		Unit:       u,
		Dir:        plan.MinionDir(p, m),
		Report:     absReport,
		DepReports: depReports,
		Ping:       ping,
		PingNote:   pingNote,
		Base:       p.Base,
		Lane:       lane,
	})
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// unitJob is one unit's place in a sweep: the run's options, the plan, the
// state, the unit and the minion that works it.
type unitJob struct {
	Opts   DispatchOpts
	Plan   plan.Plan
	State  *plan.State
	Unit   plan.Unit
	Minion plan.Minion
}

func dispatchUnit(ctx context.Context, h fleet.Client, job unitJob) error {
	o, p, st, u, m := job.Opts, job.Plan, job.State, job.Unit, job.Minion
	brief, err := WriteBrief(h, BriefInput{Opts: o, Plan: p, Minion: m, Unit: u, State: st})
	if err != nil {
		return err
	}
	absBrief, _ := filepath.Abs(brief)
	absReport, _ := filepath.Abs(ReportPath(o.PlanPath, u.ID))
	if err := os.MkdirAll(filepath.Dir(absReport), 0o755); err != nil {
		return err
	}
	text := fmt.Sprintf("Read %s and do it. Write your report to %s.", absBrief, absReport)
	if o.DryRun {
		// The caller records it in the digest: a line printed here would sit
		// outside the plan's block, naming no encounter.
		return nil
	}
	// The unit is marked working with its prompt unconfirmed before the prompt
	// is sent. A killed process or a crash between the paste and the confirm
	// then leaves the evidence reconcile needs to deliver the brief again,
	// instead of a lane that looks busy and never was. A retry keeps the
	// existing status and its history: only the first dispatch changes it.
	if st.UnitStatus(u.ID) != "working" {
		// Record where the unit's worktree stood before the brief goes out.
		// A writer's tree is its lane, so its first head is kept: work the lane
		// did between two dispatches is still the unit's. A reviewer's tree is
		// the fixer's, and it owns no lane, so it counts from the latest head:
		// a commit the fixer made since the last dispatch is the fixer's work,
		// not the review's. The guard counts a commit made during the review
		// either way.
		st.RecordLaneHead(u.ID, plan.GuardHead(p, m), plan.Writes(m.Role))
		if err := st.SetUnit(u.ID, "working", "brief "+brief); err != nil {
			return err
		}
	}
	st.SetPromptPending(u.ID, true)
	if err := plan.SaveState(o.StatePath, *st); err != nil {
		return err
	}
	if err := h.Prompt(ctx, st.AgentName(m.ID), text); err != nil {
		return err
	}
	st.SetPromptPending(u.ID, false)
	return plan.SaveState(o.StatePath, *st)
}
