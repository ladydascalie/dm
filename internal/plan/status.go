package plan

import (
	"dm/internal/cells"
	"sort"
)

// Section is one status band of the table: the status it collects and the
// heading it draws.
type Section struct {
	Status string
	Label  string
}

// Sections is the section order: the top of the screen is the work that needs
// a human.
var Sections = []Section{
	{Status: "blocked", Label: "BLOCKED"},
	{Status: "failed", Label: "FAILED"},
	{Status: "working", Label: "WORKING"},
	{Status: "ready", Label: "READY"},
	{Status: "waiting", Label: "WAITING"},
	{Status: "unproven", Label: "UNPROVEN"},
	{Status: "rejected", Label: "REJECTED"},
	{Status: "done", Label: "DONE"},
	{Status: "canceled", Label: "CANCELED"},
}

type UnitRow struct {
	ID        string   `json:"id"`
	Status    string   `json:"status"`
	Minion    string   `json:"minion"`
	Role      string   `json:"role"`
	Pane      string   `json:"pane,omitempty"`
	Agent     string   `json:"agent,omitempty"`
	DepsDone  int      `json:"deps_done"`
	DepsTotal int      `json:"deps_total"`
	Inputs    []string `json:"inputs,omitempty"`
	WaitsOn   []string `json:"waits_on,omitempty"`
	Goal      string   `json:"goal"`
	Note      string   `json:"note,omitempty"`
	Link      string   `json:"link,omitempty"`
	Landed    string   `json:"landed,omitempty"` // ref@commit of the merge that put this unit on a branch
	// PromptPending marks a unit marked working whose prompt was never
	// confirmed. It is a mark, not a verdict: the row keeps its status.
	PromptPending bool `json:"prompt_pending,omitempty"`
}

type MinionRow struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	Status    string `json:"status"`
	Agent     string `json:"agent,omitempty"`
	Pane      string `json:"pane,omitempty"`
	Worktree  string `json:"worktree,omitempty"`
	Branch    string `json:"branch,omitempty"`
	Head      string `json:"head,omitempty"`
	Subject   string `json:"subject,omitempty"`
	Ahead     int    `json:"ahead,omitempty"`
	Dirty     int    `json:"dirty,omitempty"`
	Resumed   bool   `json:"resumed,omitempty"`
	Recreated bool   `json:"recreated,omitempty"`
	Unit      string `json:"unit,omitempty"`
}

// LoopRow is one loop as one thing: its declaration, its round progress and
// the action it is on. Units are the generated unit ids, in round order.
type LoopRow struct {
	ID       string   `json:"id"`
	Focus    string   `json:"focus"`
	Rounds   int      `json:"rounds"`
	Reviewer string   `json:"reviewer"`
	Fixer    string   `json:"fixer"`
	Pass     string   `json:"pass"`
	Started  bool     `json:"started"`
	Passed   bool     `json:"passed"`
	Round    int      `json:"round"`
	State    string   `json:"state"`
	Units    []string `json:"units"`
}

type Snapshot struct {
	Encounter string         `json:"encounter"`
	PlanPath  string         `json:"plan_path"`
	PlanHash  string         `json:"plan_hash,omitempty"`
	PlanDrift bool           `json:"plan_drift"`
	StateAge  string         `json:"state_age"`
	Counts    map[string]int `json:"counts"`
	Units     []UnitRow      `json:"units"`
	Minions   []MinionRow    `json:"minions"`
	Loops     []LoopRow      `json:"loops"`
}

// snapshotter is what every row of one snapshot reads: the plan, its path, the
// state and the live agents.
type snapshotter struct {
	planPath string
	plan     Plan
	st       State
	agents   map[string]Agent
}

// BuildSnapshot derives readiness from the parsed unit graph and the state.
// "ready" and "waiting" are display statuses: a unit that is planned is one or
// the other, and the difference is whether its deps have landed.
func BuildSnapshot(plan Plan, planPath string, st State, agents map[string]Agent) Snapshot {
	s := snapshotter{planPath: planPath, plan: plan, st: st, agents: agents}
	snap := Snapshot{
		Encounter: plan.Encounter,
		PlanPath:  planPath,
		StateAge:  cells.Age(st.UpdatedAt),
		Counts:    map[string]int{},
	}
	roleOf := s.roles()
	for _, u := range plan.Units {
		row := s.unitRow(roleOf[u.Minion], u)
		snap.Counts[row.Status]++
		snap.Units = append(snap.Units, row)
	}
	sortUnits(snap.Units)
	snap.Minions = s.minionRows(snap.Units)
	snap.Loops = buildLoopRows(planPath, plan, &st)
	return snap
}

// roles maps a minion id to its role.
func (s snapshotter) roles() map[string]string {
	roleOf := map[string]string{}
	for _, m := range s.plan.Minions {
		roleOf[m.ID] = m.Role
	}
	return roleOf
}

// place is the pane and agent a row shows for a minion: the live agent when one
// is up, else the hint the state recorded. live says an agent answered.
func (s snapshotter) place(minion string) (pane, agent string, live bool) {
	if a, ok := s.agents[s.st.AgentName(minion)]; ok {
		return a.Pane, string(a.Status), true
	}
	return s.st.Minions[minion].Pane, "", false
}

// unitRow is one unit's row: its state, its place, its deps and its readiness.
func (s snapshotter) unitRow(role string, u Unit) UnitRow {
	status := s.st.UnitStatus(u.ID)
	row := UnitRow{
		ID:     u.ID,
		Status: status,
		Minion: u.Minion,
		Role:   role,
		Goal:   u.Goal,
	}
	row.PromptPending = s.st.PromptIsPending(u.ID)
	if us, ok := s.st.Units[u.ID]; ok {
		row.Note, row.Link = us.Note, us.Link
		if us.Landed != nil {
			row.Landed = us.Landed.String()
		}
	}
	row.Pane, row.Agent, _ = s.place(u.Minion)
	row.Inputs = DepLabels(u.Deps)
	for _, d := range u.Deps {
		row.DepsTotal++
		if DepSatisfied(s.planPath, s.plan, &s.st, d) {
			row.DepsDone++
		} else {
			row.WaitsOn = append(row.WaitsOn, d.String())
		}
	}
	if status == "planned" {
		if len(row.WaitsOn) == 0 {
			row.Status = "ready"
		} else {
			row.Status = "waiting"
		}
	}
	return row
}

// minionRows is one row per declared minion, naming the unit it is busy on.
func (s snapshotter) minionRows(units []UnitRow) []MinionRow {
	busy := busyMinions(units)
	var rows []MinionRow
	for _, m := range s.plan.Minions {
		rows = append(rows, s.minionRow(m, busy[m.ID]))
	}
	return rows
}

// minionRow is one minion's row: its state, its place and what its worktree
// head says.
func (s snapshotter) minionRow(m Minion, busy string) MinionRow {
	row := MinionRow{ID: m.ID, Role: m.Role, Status: s.st.MinionStatus(m.ID)}
	pane, agent, live := s.place(m.ID)
	row.Pane, row.Agent = pane, agent
	if live && row.Status == "absent" {
		row.Status = "spawned"
	}
	row.Unit = busy
	ms := s.st.Minions[m.ID]
	row.Worktree, row.Branch = ms.Worktree, ms.Branch
	row.Head, row.Subject = ms.Head, ms.Subject
	row.Ahead, row.Dirty = ms.Ahead, ms.Dirty
	row.Resumed, row.Recreated = ms.Resumed, ms.Recreated
	return row
}

// sortUnits orders the rows by section, so the work that needs a human comes
// first. Units with work in flight come first inside a section.
func sortUnits(rows []UnitRow) {
	order := map[string]int{}
	for i, sec := range Sections {
		order[sec.Status] = i
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return order[rows[i].Status] < order[rows[j].Status]
	})
}

// busyMinions is the first unit in flight per minion: working or blocked is the
// unit a minion row names.
func busyMinions(units []UnitRow) map[string]string {
	busy := map[string]string{}
	for _, u := range units {
		if u.Status == "working" || u.Status == "blocked" {
			if _, taken := busy[u.Minion]; !taken {
				busy[u.Minion] = u.ID
			}
		}
	}
	return busy
}

// buildLoopRows reads the expanded plan, so a generated unit is found by its
// Loop tag. A plan that was never expanded has no loop units: the row still
// names the loop and waits.
func buildLoopRows(planPath string, p Plan, st *State) []LoopRow {
	var rows []LoopRow
	for _, l := range p.Loops {
		row := LoopRow{
			ID:       l.ID,
			Focus:    l.Focus,
			Rounds:   l.Rounds,
			Reviewer: l.Reviewer,
			Fixer:    l.Fixer,
			Pass:     l.Pass,
		}
		for _, u := range p.Units {
			if u.Loop != l.ID {
				continue
			}
			row.Units = append(row.Units, u.ID)
			status := st.UnitStatus(u.ID)
			if status != "planned" {
				row.Started = true
			}
			if u.Kind == "review" && status == "done" {
				row.Passed = true
			}
		}
		row.Round = loopRound(p, st, row.Units, l.Rounds)
		row.State = loopState(planPath, p, st, row.Units)
		rows = append(rows, row)
	}
	return rows
}

// loopTerminal reports whether a unit's outcome for its loop is in: the round
// has had its say, so the loop does not wait on it. A rejected review is here
// with a failed one, because both refuse the round. unproven is not: a
// provisional fix hands the verdict to the review after it.
func loopTerminal(status string) bool {
	switch status {
	case "done", "canceled", "failed", "rejected":
		return true
	}
	return false
}

// loopFailed reports whether a terminal unit refused its round. A rejected
// review ran its gate and the gate said no, which is the same news as a failed
// verdict, so the loop reads both as failed.
func loopFailed(status string) bool {
	return status == "failed" || status == "rejected"
}

// loopRound is the round the loop is on now. The first unsettled unit names
// it. A finished loop falls back to its last live round, clamped to the cap,
// because the final review judges the last fix without adding a round.
func loopRound(p Plan, st *State, units []string, cap int) int {
	round := 0
	for _, id := range units {
		status := st.UnitStatus(id)
		// A terminal unit has had its say, and an unproven fix waits for the
		// next review. Both mean the loop has moved on to its round.
		if loopTerminal(status) || status == "unproven" {
			continue
		}
		if u, ok := FindUnit(p, id); ok {
			round = u.Round
			break
		}
	}
	if round == 0 {
		for _, id := range units {
			if st.UnitStatus(id) == "canceled" {
				continue
			}
			if u, ok := FindUnit(p, id); ok && u.Round > round {
				round = u.Round
			}
		}
	}
	if round < 1 {
		round = 1
	}
	if cap > 0 && round > cap {
		round = cap
	}
	return round
}

// loopState is the loop's current action, in precedence order: working,
// final review done, final review failed or rejected, last live unit failed or
// rejected, ready, waiting, done. A failed round that a later round superseded
// must not dominate the summary.
func loopState(planPath string, p Plan, st *State, units []string) string {
	if len(units) == 0 {
		return "waiting"
	}
	ready, waiting := false, false
	for _, id := range units {
		status := st.UnitStatus(id)
		if status == "working" {
			return "working"
		}
		switch {
		case loopTerminal(status):
		case status == "planned":
			if u, ok := FindUnit(p, id); ok && unitReady(planPath, p, st, u) {
				ready = true
			} else {
				waiting = true
			}
		default:
			// blocked and unproven are live but unsettled.
			waiting = true
		}
	}
	switch finalReviewStatus(p, st, units) {
	case "done":
		return "done"
	case "failed", "rejected":
		return "failed"
	}
	if lastLiveFailed(st, units) {
		return "failed"
	}
	if ready {
		return "ready"
	}
	if waiting {
		return "waiting"
	}
	return "done"
}

// finalReviewStatus is the status of the newest review unit. A planned or
// canceled final review had no verdict, so it decides nothing here.
func finalReviewStatus(p Plan, st *State, units []string) string {
	for i := len(units) - 1; i >= 0; i-- {
		u, ok := FindUnit(p, units[i])
		if !ok || u.Kind != "review" {
			continue
		}
		return st.UnitStatus(u.ID)
	}
	return ""
}

// lastLiveFailed reports whether the newest unit with an outcome failed. A
// planned or canceled unit says nothing. Stopping at the first live unit is
// what lets a later done round supersede an earlier failed review.
func lastLiveFailed(st *State, units []string) bool {
	for i := len(units) - 1; i >= 0; i-- {
		status := st.UnitStatus(units[i])
		if status == "planned" || status == "canceled" {
			continue
		}
		return loopFailed(status)
	}
	return false
}

func unitReady(planPath string, p Plan, st *State, u Unit) bool {
	for _, d := range u.Deps {
		if !DepSatisfied(planPath, p, st, d) {
			return false
		}
	}
	return true
}

// MarkPlanDrift compares the plan on disk with the hash recorded at dispatch.
// A state written before the guard carries no hash, so it cannot drift.
func MarkPlanDrift(s *Snapshot, planPath string, st State) {
	if st.PlanHash == "" {
		return
	}
	h, err := PlanHash(planPath)
	if err != nil {
		return
	}
	s.PlanHash = h
	s.PlanDrift = h != st.PlanHash
}
