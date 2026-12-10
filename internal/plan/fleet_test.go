package plan

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

const fleetPlan = `encounter: alpha
repo: /repo/alpha
base: main
minions:
  - {id: w1, role: worker, worktree: w1}
  - {id: w2, role: worker, worktree: w2}
  - {id: r1, role: reviewer, of: w1}
units:
  - id: model
    minion: w1
    paths: [fleet.go]
    goal: Build the read model.
    accept: go test ./...
  - id: docs
    minion: w2
    paths: [README.md]
    goal: Document it.
    accept: go build ./...
  - id: review
    minion: r1
    deps: [model]
    goal: Review it.
`

// fleetFixture writes one encounter under root/.dungeon/alpha and returns its
// directory and the worktree the state records for w1.
func fleetFixture(t *testing.T, root string) (dir, worktree, report string) {
	t.Helper()
	t.Chdir(root)
	dir = filepath.Join(root, ".dungeon", "alpha")
	if err := os.MkdirAll(filepath.Join(dir, "reports"), 0o755); err != nil {
		t.Fatal(err)
	}
	planPath := filepath.Join(dir, "plan.yaml")
	if err := os.WriteFile(planPath, []byte(fleetPlan), 0o644); err != nil {
		t.Fatal(err)
	}
	worktree = filepath.Join(root, "alpha.worktrees", "w1")
	state := State{
		Encounter: "alpha",
		Units: map[string]UnitState{
			"model": {Status: "working", Note: "brief written", At: "2026-01-01T10:00:00Z"},
		},
		Minions: map[string]MinionState{
			"w1": {
				Status:   "spawned",
				Pane:     "%1",
				Worktree: worktree,
				Branch:   "alpha/w1",
				Ahead:    2,
				Dirty:    1,
				At:       "2026-01-01T10:00:00Z",
			},
			"r1": {Status: "spawned", Pane: "%2", At: "2026-01-01T10:00:00Z"},
			"w2": {
				Status:   "spawned",
				Pane:     "%3",
				Worktree: filepath.Join(root, "alpha.worktrees", "w2"),
				Branch:   "alpha/w2",
				At:       "2026-01-01T10:00:00Z",
			},
		},
	}
	statePath := filepath.Join(dir, "state.json")
	if err := SaveState(statePath, state); err != nil {
		t.Fatal(err)
	}
	report = filepath.Join(dir, "reports", "model.md")
	if err := os.WriteFile(report, []byte("done\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(report, base.Add(3*time.Hour), base.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(planPath, base, base); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(statePath, base.Add(time.Hour), base.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	return dir, worktree, report
}

func TestFleetModelBuildsRowsFromFixtures(t *testing.T) {
	root := t.TempDir()
	_, worktree, _ := fleetFixture(t, root)
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	wt := fmt.Sprintf(`{
  "schema": 2,
  "items": [{
    "branch": "alpha/w1",
    "worktree": {
      "path": %q,
      "changes": {"diff": {"added": 7, "deleted": 3}}
    },
    "pr": {"number": 12, "url": "https://example.test/pr/12", "review": "pending"},
    "checks": {"status": "running", "source": "pr", "stale": true}
  }]
}`, worktree)
	hunk := fmt.Sprintf(`{"sessions": [{"sessionId": "s1", "repoRoot": %q}]}`, worktree)
	runner := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		switch name {
		case "wt":
			return []byte(wt), nil
		case "hunk":
			return []byte(hunk), nil
		}
		return nil, fmt.Errorf("unexpected command %s %v", name, args)
	}

	model := BuildFleetModel(context.Background(), FleetOptions{
		Run:   runner,
		Cache: &FleetCache{},
		Now:   func() time.Time { return base },
	})

	if len(model.Encounters) != 1 || model.Encounters[0].Err != "" {
		t.Fatalf("encounters: %+v", model.Encounters)
	}
	if !model.Encounters[0].LastTouch.Equal(base.Add(time.Hour)) {
		t.Fatalf("last touch %v, want the state's later touch", model.Encounters[0].LastTouch)
	}
	if !model.Sources.Worktrunk.Available || !model.Sources.Hunk.Available {
		t.Fatalf("sources: %+v", model.Sources)
	}
	if len(model.Rows) != 3 {
		t.Fatalf("got %d rows, want 3: %+v", len(model.Rows), model.Rows)
	}

	rows := map[string]FleetRow{}
	for _, row := range model.Rows {
		rows[row.ID] = row
	}
	r := rows["model"]
	if r.Encounter != "alpha" || r.Minion != "w1" || r.Role != "worker" {
		t.Fatalf("identity: %+v", r)
	}
	if r.Status != "working" {
		t.Fatalf("status %q must come from the state file", r.Status)
	}
	if r.Pane != "%1" || r.Worktree != worktree || r.Branch != "alpha/w1" || r.Ahead != 2 || r.Dirty != 1 {
		t.Fatalf("state facts: %+v", r)
	}
	if r.Accept != "go test ./..." {
		t.Fatalf("accept %q", r.Accept)
	}
	if r.LastReport == nil || !r.LastReport.Equal(base.Add(3*time.Hour)) {
		t.Fatalf("last report %v, want the report's mtime", r.LastReport)
	}
	if !r.LastTouch.Equal(base.Add(time.Hour)) {
		t.Fatalf("row last touch %v", r.LastTouch)
	}
	if !r.UnitTouch.Equal(base.Add(3 * time.Hour)) {
		t.Fatalf("unit touch %v, want the newer report time", r.UnitTouch)
	}
	if r.WT == nil || r.WT.Added == nil || *r.WT.Added != 7 || r.WT.Deleted == nil || *r.WT.Deleted != 3 {
		t.Fatalf("worktrunk changed lines: %+v", r.WT)
	}
	if r.WT.PR == nil || r.WT.PR.Number != 12 || r.WT.PR.URL == "" || r.WT.PR.Review != "pending" {
		t.Fatalf("worktrunk PR: %+v", r.WT.PR)
	}
	if r.WT.Checks == nil || r.WT.Checks.Status != "running" || !r.WT.Checks.Stale {
		t.Fatalf("worktrunk checks: %+v", r.WT.Checks)
	}
	if r.Review == nil || r.Review.Session != "s1" {
		t.Fatalf("hunk review: %+v", r.Review)
	}

	// w2 has a worktree worktrunk did not report. That is unknown, not zero.
	if w := rows["docs"]; w.WT != nil {
		t.Fatalf("an unreported worktree must not gain invented facts: %+v", w.WT)
	}
	if review := rows["review"]; review.Role != "reviewer" || review.Worktree != "" || review.WT != nil || review.Review != nil {
		t.Fatalf("reviewer row: %+v", review)
	}
}

func TestFleetModelUnavailableSourcesContributeNothing(t *testing.T) {
	root := t.TempDir()
	_, worktree, _ := fleetFixture(t, root)
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	runner := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return nil, exec.ErrNotFound
	}
	model := BuildFleetModel(context.Background(), FleetOptions{
		Run:   runner,
		Cache: &FleetCache{},
		Now:   func() time.Time { return base },
	})

	if model.Sources.Worktrunk.Available || model.Sources.Hunk.Available {
		t.Fatalf("both sources should be unavailable: %+v", model.Sources)
	}
	if len(model.Sources.Worktrunk.Err) == 0 || len(model.Sources.Hunk.Err) == 0 {
		t.Fatalf("an unavailable source should say why: %+v", model.Sources)
	}
	if len(model.Rows) != 3 {
		t.Fatalf("the view must still render rows: %+v", model.Rows)
	}
	for _, row := range model.Rows {
		if row.WT != nil || row.Review != nil {
			t.Fatalf("a failed source must contribute nothing: %+v", row)
		}
		if row.ID == "model" {
			if row.Status != "working" || row.Worktree != worktree || row.Pane != "%1" {
				t.Fatalf("state facts must survive both sources failing: %+v", row)
			}
		}
	}
}

func TestFleetModelCachesWorktrunkForAFewSeconds(t *testing.T) {
	root := t.TempDir()
	_, worktree, _ := fleetFixture(t, root)
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now := base
	wtCalls := 0
	wt := fmt.Sprintf(`{"schema": 2, "items": [{"worktree": {"path": %q, "changes": {"diff": {"added": 0, "deleted": 0}}}}]}`, worktree)
	runner := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		switch name {
		case "wt":
			wtCalls++
			return []byte(wt), nil
		case "hunk":
			return []byte(`{"sessions": []}`), nil
		}
		return nil, fmt.Errorf("unexpected command %s", name)
	}
	opts := FleetOptions{
		Run:   runner,
		Cache: &FleetCache{},
		Now:   func() time.Time { return now },
	}

	BuildFleetModel(context.Background(), opts)
	BuildFleetModel(context.Background(), opts)
	if wtCalls != 1 {
		t.Fatalf("wt called %d times inside the cache window, want 1", wtCalls)
	}

	now = base.Add(FleetWTCacheTTL)
	BuildFleetModel(context.Background(), opts)
	if wtCalls != 2 {
		t.Fatalf("wt called %d times after the cache expired, want 2", wtCalls)
	}
}

// A scan slower than the cache TTL must not be stale the moment it lands. The
// entry is stamped when the scan ends, so the next tick still reads it.
func TestFleetCacheStampsAfterTheScan(t *testing.T) {
	base := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return base }
	cache := &FleetCache{}
	calls := 0
	run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		calls++
		base = base.Add(10 * time.Second)
		return []byte(`{"schema":2,"items":[{"worktree":{"path":"/repo/wt"}}]}`), nil
	}
	loadFleetWT(context.Background(), run, cache, clock, []string{"/repo"})
	base = base.Add(2 * time.Second)
	loadFleetWT(context.Background(), run, cache, clock, []string{"/repo"})
	if calls != 1 {
		t.Fatalf("wt called %d times, want 1: a scan that ends after the TTL is not stale on the next tick", calls)
	}
}

func TestFleetModelKeepsGoodEncountersWhenOnePlanIsBroken(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	broken := filepath.Join(root, ".dungeon", "plan.yaml")
	if err := os.MkdirAll(filepath.Dir(broken), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(broken, []byte(":::"), 0o644); err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(root, ".dungeon", "good", "plan.yaml")
	writeEncounter(t, good, "good")

	runner := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return nil, exec.ErrNotFound
	}
	model := BuildFleetModel(context.Background(), FleetOptions{
		Run: runner,
		Now: func() time.Time { return time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC) },
	})

	if len(model.Encounters) != 2 {
		t.Fatalf("got %d encounters, want the broken and the good one: %+v", len(model.Encounters), model.Encounters)
	}
	brokenSeen := false
	for _, enc := range model.Encounters {
		if enc.Err != "" {
			brokenSeen = true
		}
	}
	if !brokenSeen {
		t.Fatalf("the broken plan must be named: %+v", model.Encounters)
	}
	if len(model.Rows) == 0 {
		t.Fatal("the good encounter must still contribute rows")
	}
	for _, row := range model.Rows {
		if row.Encounter != "good" {
			t.Fatalf("a broken plan must not contribute rows: %+v", row)
		}
	}
}

func TestFleetModelWithoutEncountersDoesNotShellOut(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	called := false
	runner := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		called = true
		return nil, fmt.Errorf("unexpected command %s", name)
	}
	model := BuildFleetModel(context.Background(), FleetOptions{Run: runner})
	if called {
		t.Fatal("no encounter must not reach a source")
	}
	if len(model.Encounters) != 0 || len(model.Rows) != 0 {
		t.Fatalf("empty fleet: %+v", model)
	}
	if model.Sources.Worktrunk.Available || model.Sources.Hunk.Available {
		t.Fatalf("sources without an encounter are not available: %+v", model.Sources)
	}
}

// The encounter's touch is one clock for the whole plan. A unit's own timestamp
// is what orders it against its siblings, and a report proves the lane moved
// later than the state recorded.
func TestFleetUnitTouchReadsTheStateThenTheReport(t *testing.T) {
	at := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	st := State{Units: map[string]UnitState{"A": {At: at.Format(time.RFC3339)}}}

	if got := fleetUnitTouch(st, "A", nil); !got.Equal(at) {
		t.Fatalf("unit touch %v, want the state timestamp", got)
	}
	older := at.Add(-time.Hour)
	if got := fleetUnitTouch(st, "A", &older); !got.Equal(at) {
		t.Fatalf("unit touch %v, want the state timestamp when the report is older", got)
	}
	newer := at.Add(time.Hour)
	if got := fleetUnitTouch(st, "A", &newer); !got.Equal(newer) {
		t.Fatalf("unit touch %v, want the newer report", got)
	}
	if got := fleetUnitTouch(st, "missing", nil); !got.IsZero() {
		t.Fatalf("a unit the state never saw has no touch, got %v", got)
	}
}

const fleetLoopPlan = `encounter: looped
repo: /repo/looped
base: main
minions:
  - {id: w1, role: worker, worktree: w1}
  - {id: r1, role: reviewer, of: w1}
loops:
  - id: pass
    reviewer: r1
    fixer: w1
    rounds: 2
    focus: the buffer pass
    pass: "Verdict: PASS"
    paths: [fleet.go]
units:
  - id: seed
    minion: w1
    paths: [fleet.go]
    goal: Seed the work.
`

// A loop is one unit list everywhere. The fleet must read the expanded plan,
// not the declaration: an unexpanded read hides every review and fix unit, so a
// loop mid-review renders as settled with nothing live.
func TestFleetModelReadsTheExpandedLoopUnits(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	dir := filepath.Join(root, ".dungeon", "looped")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	planPath := filepath.Join(dir, "plan.yaml")
	if err := os.WriteFile(planPath, []byte(fleetLoopPlan), 0o644); err != nil {
		t.Fatal(err)
	}
	state := State{
		Encounter: "looped",
		Units: map[string]UnitState{
			"seed":          {Status: "done", At: "2026-01-01T10:00:00Z"},
			"pass-review-1": {Status: "failed", At: "2026-01-01T11:00:00Z"},
		},
		Minions: map[string]MinionState{
			"w1": {Status: "spawned", At: "2026-01-01T10:00:00Z"},
			"r1": {Status: "spawned", At: "2026-01-01T10:00:00Z"},
		},
	}
	if err := SaveState(filepath.Join(dir, "state.json"), state); err != nil {
		t.Fatal(err)
	}

	runner := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return nil, exec.ErrNotFound
	}
	model := BuildFleetModel(context.Background(), FleetOptions{
		Run: runner,
		Now: func() time.Time { return time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC) },
	})

	got := map[string]string{}
	for _, row := range model.Rows {
		got[row.ID] = row.Status
	}
	want := []string{"pass-review-1", "pass-fix-1", "pass-review-2", "pass-fix-2", "pass-review-3"}
	for _, id := range want {
		if _, ok := got[id]; !ok {
			t.Fatalf("loop unit %q is missing from the fleet rows: %v", id, got)
		}
	}
	if got["pass-review-1"] != "failed" {
		t.Fatalf("a failed review must keep its status, got %q", got["pass-review-1"])
	}
	// The view asks whether the encounter is still live from its sections; the
	// model answers it directly: a row in play is working, blocked or ready.
	live := false
	for _, row := range model.Rows {
		if row.Encounter != "looped" {
			continue
		}
		// Everything that is not settled or failed is in play.
		switch row.Status {
		case "done", "canceled", "failed":
		default:
			live = true
		}
	}
	if !live {
		t.Fatal("a loop with unjudged rounds is live, not settled")
	}
}

// fleetSpec is one encounter a test writes. statuses names the units and the
// status each holds. With state false only the plan is written, which is how a
// lane worktree's tracked copy looks: the plan is there and the run is not.
type fleetSpec struct {
	root      string
	dir       string
	encounter string
	repo      string
	statuses  map[string]string
	state     bool
}

func fleetWrite(t *testing.T, spec fleetSpec) string {
	t.Helper()
	enc := filepath.Join(spec.root, ".dungeon", spec.dir)
	if err := os.MkdirAll(enc, 0o755); err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(spec.statuses))
	for id := range spec.statuses {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	// One worktree, so the units are one chain: two writing units on one
	// minion must be ordered, and a plan that is not refuses. The chain is
	// written in sorted id order, which is arbitrary but stable, and readiness
	// is not what these tests ask about.
	var plan strings.Builder
	fmt.Fprintf(&plan, "encounter: %s\nrepo: %s\nbase: main\nminions:\n  - {id: w1, role: worker, worktree: w1}\nunits:\n", spec.encounter, spec.repo)
	for i, id := range ids {
		deps := ""
		if i > 0 {
			deps = fmt.Sprintf(", deps: [%s]", ids[i-1])
		}
		fmt.Fprintf(&plan, "  - {id: %s, minion: w1, paths: [fleet.go]%s, goal: Do %s.}\n", id, deps, id)
	}
	if err := os.WriteFile(filepath.Join(enc, "plan.yaml"), []byte(plan.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if !spec.state {
		return enc
	}
	state := State{
		Encounter: spec.encounter,
		Units:     map[string]UnitState{},
		Minions: map[string]MinionState{
			"w1": {Status: "spawned", At: "2026-01-01T10:00:00Z"},
		},
	}
	for id, status := range spec.statuses {
		state.Units[id] = UnitState{Status: status, At: "2026-01-01T10:00:00Z"}
	}
	if err := SaveState(filepath.Join(enc, "state.json"), state); err != nil {
		t.Fatal(err)
	}
	return enc
}

func fleetNoSources(ctx context.Context, name string, args ...string) ([]byte, error) {
	return nil, exec.ErrNotFound
}

// A lane worktree carries the tracked plan.yaml, so one encounter is discovered
// under the main checkout and under every lane. It must appear once, and the
// copy that carries the state is the one to keep.
func TestFleetModelDedupesAPlanUnderItsLaneWorktree(t *testing.T) {
	base := t.TempDir()
	mainRepo := filepath.Join(base, "alpha")
	otherRepo := filepath.Join(base, "beta")
	lane := WorktreePath(mainRepo, "alpha", "w1")

	mainEnc := fleetWrite(t, fleetSpec{
		root: mainRepo, dir: "alpha", encounter: "alpha", repo: "/repo/alpha",
		statuses: map[string]string{"model": "working"}, state: true,
	})
	fleetWrite(t, fleetSpec{
		root: otherRepo, dir: "beta", encounter: "beta", repo: "/repo/beta",
		statuses: map[string]string{"docs": "working"}, state: true,
	})
	laneEnc := fleetWrite(t, fleetSpec{
		root: lane, dir: "alpha", encounter: "alpha", repo: "/repo/alpha",
		statuses: map[string]string{"model": "working"},
	})

	// The lane checkout is the fresher copy. Keeping it would lose the run, so
	// the copy with a state file has to win over the newer touch.
	newer := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(laneEnc, "plan.yaml"), newer, newer); err != nil {
		t.Fatal(err)
	}

	model := BuildFleetModel(context.Background(), FleetOptions{
		Roots: []string{mainRepo, otherRepo, lane},
		Run:   fleetNoSources,
	})

	if len(model.Encounters) != 2 {
		t.Fatalf("got %d encounters, want the two plans and not the lane's copy: %+v", len(model.Encounters), model.Encounters)
	}
	got := map[string]FleetEncounter{}
	for _, enc := range model.Encounters {
		if enc.Err != "" {
			t.Fatalf("encounter %q failed to load: %s", enc.Name, enc.Err)
		}
		got[enc.Name] = enc
	}
	if _, ok := got["alpha"]; !ok {
		t.Fatalf("alpha is missing: %+v", model.Encounters)
	}
	if _, ok := got["beta"]; !ok {
		t.Fatalf("beta is missing: %+v", model.Encounters)
	}
	if got["alpha"].Path != filepath.Join(mainEnc, "plan.yaml") {
		t.Fatalf("alpha was kept from %q, want the checkout with the state: %q", got["alpha"].Path, mainEnc)
	}
	if got["alpha"].Repo != "/repo/alpha" || got["beta"].Repo != "/repo/beta" {
		t.Fatalf("an encounter takes its repo from the plan: %+v", model.Encounters)
	}
	if len(model.Rows) != 2 {
		t.Fatalf("got %d rows, want one per unit of the two kept plans: %+v", len(model.Rows), model.Rows)
	}
	for _, row := range model.Rows {
		if row.ID == "model" && row.Status != "working" {
			t.Fatalf("the kept copy must be the one with the state, status %q", row.Status)
		}
		if row.Repo != "/repo/"+row.Encounter {
			t.Fatalf("row %q repo %q", row.ID, row.Repo)
		}
	}
	if model.Summary.Repos != 2 || model.Summary.Plans != 2 {
		t.Fatalf("summary: %+v", model.Summary)
	}
}

// RunningOnly keeps an encounter with a unit in play and drops the ones with
// nothing left: a fully settled plan, and a plan with no state file at all,
// which reads every unit as planned.
func TestFleetModelRunningOnlyDropsSettledPlans(t *testing.T) {
	root := t.TempDir()
	fleetWrite(t, fleetSpec{
		root: root, dir: "settled", encounter: "settled", repo: "/repo/one",
		statuses: map[string]string{"a": "done", "b": "canceled"}, state: true,
	})
	fleetWrite(t, fleetSpec{
		root: root, dir: "nostate", encounter: "nostate", repo: "/repo/one",
		statuses: map[string]string{"c": "working"},
	})
	fleetWrite(t, fleetSpec{
		root: root, dir: "live", encounter: "live", repo: "/repo/two",
		statuses: map[string]string{"d": "working", "e": "done"}, state: true,
	})

	running := BuildFleetModel(context.Background(), FleetOptions{
		Roots:       []string{root},
		RunningOnly: true,
		Run:         fleetNoSources,
	})
	if len(running.Encounters) != 1 || running.Encounters[0].Name != "live" {
		t.Fatalf("running only: %+v", running.Encounters)
	}
	if len(running.Rows) != 2 {
		t.Fatalf("the live plan keeps both its rows: %+v", running.Rows)
	}
	if running.Summary.Plans != 1 || running.Summary.Repos != 1 || running.Summary.Units != 2 {
		t.Fatalf("summary after the filter: %+v", running.Summary)
	}

	all := BuildFleetModel(context.Background(), FleetOptions{
		Roots: []string{root},
		Run:   fleetNoSources,
	})
	if len(all.Encounters) != 3 {
		t.Fatalf("without the filter every plan loads: %+v", all.Encounters)
	}
	if all.Summary.Units != 5 {
		t.Fatalf("summary without the filter: %+v", all.Summary)
	}
}

// Roots nil is the cwd's nearest .dungeon, as it always was. An empty, non-nil
// Roots is no plans at all: a caller whose roots read failed shows nothing
// rather than the cwd's plan.
func TestFleetModelRootsNilReadsTheCwdAndEmptyReadsNothing(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	fleetWrite(t, fleetSpec{
		root: root, dir: "alpha", encounter: "alpha", repo: "/repo/alpha",
		statuses: map[string]string{"model": "working"}, state: true,
	})

	cwd := BuildFleetModel(context.Background(), FleetOptions{Run: fleetNoSources})
	if len(cwd.Encounters) != 1 || cwd.Encounters[0].Name != "alpha" {
		t.Fatalf("roots nil must discover the cwd: %+v", cwd.Encounters)
	}
	if len(cwd.Rows) != 1 {
		t.Fatalf("rows from the cwd: %+v", cwd.Rows)
	}

	called := false
	runner := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		called = true
		return nil, exec.ErrNotFound
	}
	none := BuildFleetModel(context.Background(), FleetOptions{Roots: []string{}, Run: runner})
	if len(none.Encounters) != 0 || len(none.Rows) != 0 {
		t.Fatalf("an empty roots list is no plans, not the cwd's: %+v", none)
	}
	if none.Summary != (FleetSummary{}) {
		t.Fatalf("an empty fleet has an empty summary: %+v", none.Summary)
	}
	if called {
		t.Fatal("no root must not reach a source")
	}
}

// The summary is counted from the rows that survived the filter, so the header
// and the list cannot disagree.
func TestFleetModelSummaryCountsTheRows(t *testing.T) {
	root := t.TempDir()
	fleetWrite(t, fleetSpec{
		root: root, dir: "one", encounter: "one", repo: "/repo/one",
		statuses: map[string]string{"a": "working", "b": "blocked", "c": "done"}, state: true,
	})
	fleetWrite(t, fleetSpec{
		root: root, dir: "two", encounter: "two", repo: "/repo/two",
		statuses: map[string]string{"d": "failed", "e": "planned", "f": "canceled", "g": "rejected"}, state: true,
	})

	model := BuildFleetModel(context.Background(), FleetOptions{
		Roots: []string{root},
		Run:   fleetNoSources,
	})

	want := FleetSummary{Plans: 2, Repos: 2, Units: 7, Working: 1, Blocked: 1, Ready: 2, Failed: 1, Settled: 2}
	if model.Summary != want {
		t.Fatalf("summary %+v, want %+v", model.Summary, want)
	}
	if model.Summary.Units != len(model.Rows) {
		t.Fatalf("summary units %d, rows %d", model.Summary.Units, len(model.Rows))
	}

	// Fold the rows the way the view paints them and compare.
	var bands FleetSummary
	for _, row := range model.Rows {
		bands.count(row.Status)
	}
	if bands.Units != model.Summary.Units || bands.Working != model.Summary.Working ||
		bands.Blocked != model.Summary.Blocked || bands.Ready != model.Summary.Ready ||
		bands.Failed != model.Summary.Failed || bands.Settled != model.Summary.Settled {
		t.Fatalf("summary %+v does not match its rows %+v", model.Summary, bands)
	}
	if model.Summary.Plans != len(model.Encounters) {
		t.Fatalf("summary plans %d, encounters %d", model.Summary.Plans, len(model.Encounters))
	}
}
