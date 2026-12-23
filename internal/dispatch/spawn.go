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
)

// up spawns the encounter's minions. It is idempotent: a minion whose agent is
// already live is left alone, so a second up resumes rather than doubling the
// fleet.
//
// The layout follows the plan's shape: one workspace per encounter, one tab per
// role, one pane per minion. A pinned minion keeps its own pane and is not moved
// into the workspace.

type SpawnResult struct {
	Spawned []string
	Already []string
	Failed  []string
}

func (r SpawnResult) String() string {
	return fmt.Sprintf("%d spawned, %d already live, %d failed",
		len(r.Spawned), len(r.Already), len(r.Failed))
}

// EnsureToken gives the run its own agent names on the first up. The state is
// saved by the caller, so the token survives the spawn and every later command
// reuses it.
func EnsureToken(ctx context.Context, h fleet.Client, st *plan.State, minions []plan.Minion, gen func() string) error {
	if st.Token != "" {
		return nil
	}
	agents, err := h.Agents(ctx)
	if err != nil {
		// Without the live fleet a token could collide with a running
		// encounter, so the run waits for a readable backend.
		return err
	}
	// A tokenless state is an in-flight legacy run only when this state records
	// the pane its bare agent is in. A bare name live anywhere else belongs to
	// another run, so adopting it would put two encounters on one agent.
	if LegacyRunLive(st, agents, minions) {
		return nil
	}
	token, err := plan.PickToken(agents, minions, gen)
	if err != nil {
		return err
	}
	st.Token = token
	return nil
}

// LegacyRunLive reports whether a state with no token still owns the bare
// agents it sees. The pane record is the proof: a live bare agent at the pane
// this state recorded is this run's lane. Any other live bare agent is another
// run's.
func LegacyRunLive(st *plan.State, agents map[string]plan.Agent, minions []plan.Minion) bool {
	for _, m := range minions {
		pane := st.Minions[m.ID].Pane
		if pane == "" {
			continue
		}
		if a, live := agents[m.ID]; live && a.Pane == pane {
			return true
		}
	}
	return false
}

// SpawnInput is one up: which encounter, what it looks like and where to say
// what happened.
type SpawnInput struct {
	PlanPath string
	Plan     plan.Plan
	State    *plan.State
	Split    string
	Out      io.Writer
}

func SpawnMinions(ctx context.Context, h fleet.Client, in SpawnInput) (SpawnResult, error) {
	var res SpawnResult
	planPath, p, st := in.PlanPath, in.Plan, in.State
	// A plan that names no harness runs the plan-harness node the config
	// carries, then the harness this command was started in, and pi when
	// neither names one. The plan field wins.
	harnessName, note := planHarnessForRun(p, planHarnessDefault(), func() string {
		return detectHarness(os.Getpid(), procAt, os.Getenv)
	})
	if note != "" {
		fmt.Fprint(in.Out, note)
	}
	// The harness is resolved before any pane exists, so a plan that names one
	// this build does not carry is refused with the session untouched.
	harness, err := fleet.HarnessFor(harnessName)
	if err != nil {
		return res, err
	}
	if err := EnsureToken(ctx, h, st, p.Minions, plan.NewToken); err != nil {
		return res, err
	}
	agents, err := h.Agents(ctx)
	if err != nil {
		return res, err
	}

	if _, err := os.Stat(p.Repo); err != nil {
		return res, fmt.Errorf("repo %s is not readable", p.Repo)
	}
	dir := plan.EncounterDir(planPath)
	_, counts := CountRoles(p.Minions)
	// Tall and narrow beats short and wide, so panes grow sideways unless the
	// plan says otherwise.
	direction := p.Split
	if direction == "" {
		direction = "right"
	}
	if in.Split != "" {
		direction = in.Split
	}

	run := &spawnRun{
		ctx: ctx, h: h, in: in, plan: p, state: st, agents: agents, res: &res,
		harness: harness, direction: direction, dir: dir,
		tabs: &spawnTabs{ctx: ctx, h: h, plan: p, counts: counts,
			ws: FindWorkspace(ctx, h, p.Encounter), tabs: map[string]*TabFor{}},
	}
	for _, m := range p.Minions {
		if err := run.one(m); err != nil {
			return res, err
		}
	}
	return res, nil
}

// spawnRun carries one up's fixed inputs across the minions it spawns.
type spawnRun struct {
	ctx       context.Context
	h         fleet.Client
	in        SpawnInput
	plan      plan.Plan
	state     *plan.State
	agents    map[string]plan.Agent
	tabs      *spawnTabs
	res       *SpawnResult
	harness   fleet.Harness
	direction string
	dir       string
}

// one spawns the minion whose agent is not live, or records that it is already
// live. A worktree failure marks the minion failed and moves on.
func (r *spawnRun) one(m plan.Minion) error {
	name := r.state.AgentName(m.ID)
	if a, live := r.agents[name]; live {
		setStatus(r.in.Out, r.state.SetMinion, m.ID, "spawned", "already live")
		r.state.PinPane(m.ID, a.Pane)
		r.res.Already = append(r.res.Already, m.ID)
		return nil
	}
	cwd, ok := r.laneDir(m)
	if !ok {
		return nil
	}
	pane, err := r.lanePane(m, cwd)
	if err != nil {
		return err
	}
	sessionDir := filepath.Join(r.dir, "sessions", m.ID)
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		return err
	}
	launch := fleet.Launch{
		Name:       name,
		Harness:    r.harness.Name(),
		Pane:       pane,
		Env:        LaneEnv(r.plan, m),
		Role:       m.Role,
		Tools:      m.Tools,
		SessionDir: sessionDir,
	}
	if err := r.h.StartAgent(r.ctx, launch); err != nil {
		r.res.Failed = append(r.res.Failed, m.ID)
		fmt.Fprintf(r.in.Out, "%s: %v\n", m.ID, err)
		return nil
	}
	setStatus(r.in.Out, r.state.SetMinion, m.ID, "spawned", "")
	r.state.PinPane(m.ID, pane)
	r.res.Spawned = append(r.res.Spawned, m.ID)
	return nil
}

// laneDir prepares the lane worktree a minion needs and reports the folder it
// runs in. A worktree that failed reports the minion failed and returns false.
func (r *spawnRun) laneDir(m plan.Minion) (string, bool) {
	// A reviewer reads its writer's worktree, so it starts there, not in
	// the base checkout. The accept command already runs in the same place.
	// The worktree must exist before the pane opens, so a reviewer declared
	// before its writer still gets a real cwd.
	cwd := plan.MinionDir(r.plan, m)
	owner := ""
	switch {
	case plan.Writes(m.Role):
		owner = m.ID
	case m.Of != "":
		owner = m.Of
	}
	if owner != "" {
		lane, err := plan.EnsureWorktree(r.plan.Repo, r.plan.Base, r.plan.Encounter, owner, cwd)
		if err != nil {
			r.res.Failed = append(r.res.Failed, m.ID)
			fmt.Fprintf(r.in.Out, "%s: %v\n", m.ID, err)
			return "", false
		}
		r.state.SetLane(owner, lane)
		if lane.Resumed {
			fmt.Fprintf(r.in.Out, "%s: resumed %s at %s, ahead of %s: %d, uncommitted files: %d, %s\n",
				owner, lane.Branch, lane.Head, r.plan.Base, lane.Ahead, lane.Dirty, lane.Path)
		}
		if lane.Recreated {
			fmt.Fprintf(r.in.Out, "%s: recreated %s from %s, old branch had no unique commits, %s\n",
				owner, lane.Branch, r.plan.Base, lane.Path)
		}
	}
	return cwd, true
}

// lanePane returns the pane the minion runs in: the operator's live pane when
// the plan pins one, else a split under its role's tab.
func (r *spawnRun) lanePane(m plan.Minion, cwd string) (string, error) {
	if m.Pane != "" && PaneExists(r.ctx, r.h, m.Pane) {
		return m.Pane, nil // the operator's pane wins over the layout
	}
	t, err := r.tabs.tab(m, cwd)
	if err != nil {
		return "", err
	}
	pane, err := t.Next(r.ctx, r.h, cwd, r.direction)
	if err != nil {
		return "", err
	}
	if m.Pane != "" && pane != m.Pane {
		fmt.Fprintf(r.in.Out, "%s: pane %s is gone, using %s\n", m.ID, m.Pane, pane)
	}
	return pane, nil
}

// spawnTabs hands out the tab each role runs in, creating the workspace and the
// tab on first use.
type spawnTabs struct {
	ctx    context.Context
	h      fleet.Client
	plan   plan.Plan
	counts map[string]int
	ws     string
	tabs   map[string]*TabFor
}

// tab returns the tab a role runs in, creating the workspace and the tab on
// first use. The root pane takes the first minion's cwd, so a reviewer's tab
// opens where the reviewer must read. A resumed encounter reuses the workspace
// it finds.
func (st *spawnTabs) tab(m plan.Minion, cwd string) (*TabFor, error) {
	if t, ok := st.tabs[m.Role]; ok {
		return t, nil
	}
	label := RoleLabel(m.Role, st.counts[m.Role])
	t := &TabFor{total: st.counts[m.Role]}
	if st.ws == "" {
		id, tabID, root, err := st.h.CreateWorkspace(st.ctx, st.plan.Encounter, label, cwd)
		if err != nil {
			return nil, err
		}
		if err := TagProject(st.ctx, st.h, id, st.plan); err != nil {
			return nil, err
		}
		st.ws, t.tab, t.root = id, tabID, root
	} else {
		tabID, root, err := st.h.CreateTab(st.ctx, st.ws, label, cwd)
		if err != nil {
			return nil, err
		}
		t.tab, t.root = tabID, root
	}
	st.tabs[m.Role] = t
	return t, nil
}

// LaneVars are the variables a spawned lane carries in its pane environment.
// Their presence is the proof that a command runs inside a lane, not in the
// checkout that owns the plan.
var LaneVars = []string{"DM_ENCOUNTER", "DM_MINION", "DM_UNIT"}

// LaneEnv is what a lane's pane needs in its environment: which encounter,
// which minion, and which unit the plan gave that minion. A minion that works
// several units keeps the first: the marker is read for presence, and the
// refusal names the lane, not the unit.
func LaneEnv(p plan.Plan, m plan.Minion) []string {
	unit := ""
	for _, u := range p.Units {
		if u.Minion == m.ID {
			unit = u.ID
			break
		}
	}
	return []string{
		"DM_ENCOUNTER=" + p.Encounter,
		"DM_MINION=" + m.ID,
		"DM_UNIT=" + unit,
	}
}

// NestedLane reports why dir must not start a plan, or "" when it may. It has
// two proofs: the environment a spawned pane carries, and a working directory
// that is a lane worktree the main checkout's state records.
func NestedLane(dir string) string {
	return nestedLane(dir, os.Getenv)
}

// nestedLane takes the environment lookup, so the refusal is decided from
// values a test can hand it instead of the process it runs in.
func nestedLane(dir string, getenv func(string) string) string {
	if reason := laneEnvReason(getenv); reason != "" {
		return reason
	}
	return laneWorktreeReason(dir)
}

// laneEnvReason names the lane a pane environment belongs to. A pane that
// carries only part of the marker still carries it: a half-written lane is a
// lane.
func laneEnvReason(getenv func(string) string) string {
	var set []string
	for _, name := range LaneVars {
		if v := getenv(name); v != "" {
			set = append(set, name+"="+v)
		}
	}
	if len(set) == 0 {
		return ""
	}
	return "this pane carries " + strings.Join(set, " ") + ", so it is a lane"
}

// laneWorktreeReason names the lane a working directory belongs to. Only the
// worktree root counts: a subdirectory is a lane's own source tree, and a lane
// that runs from one is caught by its environment. The branch names the lane,
// and the main checkout's state proves it: a branch that merely looks like a
// lane branch is somebody else's.
func laneWorktreeReason(dir string) string {
	top, err := plan.GitRun(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return ""
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	if filepath.Clean(abs) != filepath.Clean(top) {
		return ""
	}
	branch, err := plan.GitRun(dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return ""
	}
	if _, _, ok := cutLaneBranch(branch); !ok {
		return ""
	}
	common, err := plan.GitRun(dir, "rev-parse", "--git-common-dir")
	if err != nil {
		return ""
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(dir, common)
	}
	main := filepath.Dir(filepath.Clean(common))
	if filepath.Clean(main) == filepath.Clean(top) {
		return "" // the main checkout is never a lane
	}
	state := recordedLane(main, branch)
	if state == "" {
		return ""
	}
	return "this working directory is lane " + branch + ", recorded in " + state
}

// cutLaneBranch splits a lane branch name into encounter and minion. Both
// shapes read the same way: ai/enc/w1 and enc/w1 name the same lane. The ai/
// prefix is stripped only when a further slash follows it, so the legacy branch
// of an encounter named ai (ai/w1) still reads as encounter ai, minion w1
// rather than as a prefix with nothing behind it.
func cutLaneBranch(branch string) (encounter, minion string, ok bool) {
	rest := branch
	if after, found := strings.CutPrefix(rest, "ai/"); found && strings.Contains(after, "/") {
		rest = after
	}
	encounter, minion, ok = strings.Cut(rest, "/")
	if !ok || encounter == "" || minion == "" {
		return "", "", false
	}
	return encounter, minion, true
}

// recordedLane finds the state file under main that records branch as a lane,
// or "". The plan path is only how the state beside it is found: the state is
// the proof that the lane is this checkout's.
func recordedLane(main, branch string) string {
	plans := []string{filepath.Join(main, ".dungeon", "plan.kdl"), filepath.Join(main, ".dungeon", "plan.yaml")}
	for _, pattern := range []string{
		filepath.Join(main, ".dungeon", "*", "plan.kdl"),
		filepath.Join(main, ".dungeon", "*", "plan.yaml"),
		filepath.Join(main, ".dungeon", "*", "plan.yml"),
	} {
		if extra, err := filepath.Glob(pattern); err == nil {
			plans = append(plans, extra...)
		}
	}
	for _, planPath := range plans {
		st, err := plan.LoadState(plan.StatePath(planPath))
		if err != nil {
			continue
		}
		for _, lane := range st.Minions {
			if lane.Branch == branch {
				return plan.StatePath(planPath)
			}
		}
	}
	return ""
}
