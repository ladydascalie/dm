package dispatch

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dm/internal/fleet"
	"dm/internal/plan"
)

// workingWithReport is one working unit beside a live lane that still reports
// working, with a report on disk when reported is set. The lane is never
// prompted and no accept command runs: these cases only walk the reconcile
// branch that reads the lane's status.
func workingWithReport(t *testing.T, reported bool) (unitJob, map[string]plan.Agent) {
	t.Helper()
	// No dm session in reach: a fleet call fails at once instead of waiting on
	// a socket this test does not run.
	t.Setenv("DM_SESSION", "bad/name")
	planPath := filepath.Join(t.TempDir(), ".dungeon", "plan.yaml")
	if err := os.MkdirAll(filepath.Dir(planPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(planPath, []byte("encounter: enc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := plan.Plan{
		Encounter: "enc",
		Repo:      filepath.Join(filepath.Dir(planPath), "repo"),
		Base:      "main",
		Minions:   []plan.Minion{{ID: "w1", Role: plan.RoleWorker}},
		Units: []plan.Unit{{
			ID: "A", Minion: "w1", Paths: []string{"a/**"},
			Goal: "Do the thing.", Verdict: "Merge verdict: pass",
		}},
	}
	st := &plan.State{Encounter: "enc", Units: map[string]plan.UnitState{}, Minions: map[string]plan.MinionState{}}
	if err := st.SetUnit("A", "working", "brief "+BriefPath(planPath, "A")); err != nil {
		t.Fatal(err)
	}
	if reported {
		writeReport(t, planPath, "A", "Merge verdict: pass\n")
	}
	m, ok := plan.FindMinion(p, "w1")
	if !ok {
		t.Fatal("the fixture has no w1")
	}
	name := st.AgentName("w1")
	agents := map[string]plan.Agent{name: {Name: name, Pane: "w9p2", Status: plan.AgentWorking}}
	o := DispatchOpts{
		PlanPath: planPath, StatePath: plan.StatePath(planPath),
		AcceptTimeout: time.Second, Out: io.Discard,
	}
	return unitJob{Opts: o, Plan: p, State: st, Unit: p.Units[0], Minion: m}, agents
}

func writeReport(t *testing.T, planPath, unit, text string) string {
	t.Helper()
	path := ReportPath(planPath, unit)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// A lane that wrote its report while its status frame still reads working gets
// a line of its own, so the pass stops claiming there is nothing to do. The
// line is information: the unit stays working and the pass settles nothing.
func TestAWorkingUnitWithAReportSaysItsReportIsReady(t *testing.T) {
	job, agents := workingWithReport(t, true)

	d := &Digest{}
	if reconcileUnit(t.Context(), fleet.New(), job, agents, d) {
		t.Fatal("a report on disk is not progress")
	}
	if got := job.State.UnitStatus("A"); got != "working" {
		t.Fatalf("unit %q, want working: the line settles nothing", got)
	}
	if len(d.ReportReady) != 1 || d.ReportReady[0] != "A" {
		t.Fatalf("report ready %v, want [A]", d.ReportReady)
	}
	got := d.String()
	if !strings.Contains(got, "report ready: A\n") {
		t.Fatalf("digest %q, want the report ready line", got)
	}
	if strings.Contains(got, "nothing to do") {
		t.Fatalf("digest %q, want no nothing to do", got)
	}
}

// A working lane with no report is untouched: the pass still has nothing to
// say, and the unit is left alone.
func TestAWorkingUnitWithNoReportIsUnchanged(t *testing.T) {
	job, agents := workingWithReport(t, false)

	d := &Digest{}
	if reconcileUnit(t.Context(), fleet.New(), job, agents, d) {
		t.Fatal("a running lane is not progress")
	}
	if len(d.ReportReady) != 0 {
		t.Fatalf("report ready %v, want none", d.ReportReady)
	}
	if got := d.String(); got != "nothing to do\n" {
		t.Fatalf("digest %q, want nothing to do", got)
	}
}

// An idle lane with a report still settles: the line names a lagging status
// frame, not a finished lane.
func TestAnIdleLaneWithAReportStillSettles(t *testing.T) {
	job, _ := workingWithReport(t, true)
	name := job.State.AgentName("w1")
	agents := map[string]plan.Agent{name: {Name: name, Pane: "w9p2", Status: plan.AgentIdle}}

	d := &Digest{}
	if !reconcileUnit(t.Context(), fleet.New(), job, agents, d) {
		t.Fatal("a settled lane is progress")
	}
	if got := job.State.UnitStatus("A"); got != "done" {
		t.Fatalf("unit %q, want done: %s", got, job.State.Units["A"].Note)
	}
	if len(d.Done) != 1 || d.Done[0] != "A" {
		t.Fatalf("digest done %v, want [A]", d.Done)
	}
	if len(d.ReportReady) != 0 {
		t.Fatalf("report ready %v, want none: the unit settled", d.ReportReady)
	}
}

// The line joins the round's real work and displaces nothing. Two passes over
// the same lagging lane name it once.
func TestTheReadyLineJoinsTheRoundAndNamesEachUnitOnce(t *testing.T) {
	job, agents := workingWithReport(t, true)

	d := &Digest{Done: []string{"B"}}
	reconcileUnit(t.Context(), fleet.New(), job, agents, d)
	reconcileUnit(t.Context(), fleet.New(), job, agents, d)
	if len(d.ReportReady) != 1 {
		t.Fatalf("report ready %v, want one entry", d.ReportReady)
	}
	got := d.String()
	for _, want := range []string{"done: B\n", "report ready: A\n"} {
		if !strings.Contains(got, want) {
			t.Fatalf("digest %q, want %q", got, want)
		}
	}
}
