package planview

import (
	"context"
	"dm/internal/cells"
	"dm/internal/plan"
	"dm/internal/theme"
	"dm/internal/tui"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func fleetViewFixture(t *testing.T) (plan.FleetModel, fleetViewModel, plan.FleetRow) {
	t.Helper()
	now := time.Now()
	report := now.Add(-2 * time.Hour)
	model := plan.FleetModel{
		Encounters: []plan.FleetEncounter{
			{Name: "alpha", Path: filepath.Join(t.TempDir(), ".dungeon", "alpha", "plan.yaml"), LastTouch: now.Add(-3 * time.Hour)},
			{Name: "beta", Path: filepath.Join(t.TempDir(), ".dungeon", "beta", "plan.yaml"), LastTouch: now.Add(-1 * time.Hour)},
		},
		Rows: []plan.FleetRow{
			{
				Encounter: "alpha", ID: "A", Minion: "w1", Role: "worker",
				Status: "blocked", Pane: "%1", Branch: "fleet/w1",
				Worktree: "/repo/alpha.worktrees/w1", Ahead: 2, Dirty: 1,
				Accept: "go test ./...", LastReport: &report,
				LastTouch: now.Add(-3 * time.Hour),
				WT:        &plan.FleetWT{Added: intp(7), Deleted: intp(3)},
			},
			{
				Encounter: "alpha", ID: "B", Minion: "w2", Role: "worker",
				Status: "working", Pane: "%2", Branch: "fleet/w2",
				LastTouch: now.Add(-3 * time.Hour),
			},
			{
				Encounter: "alpha", ID: "C", Minion: "r1", Role: "reviewer",
				Status: "planned", Branch: "fleet/r1",
				LastTouch: now.Add(-3 * time.Hour),
			},
			{
				Encounter: "alpha", ID: "D", Minion: "w3", Role: "worker",
				Status: "done", Pane: "%4", Branch: "fleet/w3",
				LastTouch: now.Add(-3 * time.Hour),
			},
			{
				Encounter: "beta", ID: "E", Minion: "w4", Role: "worker",
				Status: "done", Branch: "fleet/w4",
				LastTouch: now.Add(-1 * time.Hour),
			},
		},
		Sources: plan.FleetSources{
			Worktrunk: plan.FleetSource{Available: true},
			Hunk:      plan.FleetSource{Available: true},
		},
	}
	m := newFleetViewModel(fleetViewSpec{Interval: time.Second})
	m.width, m.height = 140, 40
	m.model = model
	m.rebuildOrder(fleetRowKey(model.Rows[0]))
	m.preview = "preview line one\npreview line two"
	m.previewFor = fleetRowKey(model.Rows[0])
	m.previewHeader = "lane %1"
	return model, m, model.Rows[0]
}

func intp(n int) *int { return &n }

func TestFleetViewRendersSectionsRowsAndPreview(t *testing.T) {
	_, m, _ := fleetViewFixture(t)
	out := m.View()

	for _, want := range []string{
		"dungeon fleet",
		"BLOCKED 1", "WORKING 1", "READY 1", "SETTLED 2",
		"A", "w1 worker", "%1", "fleet/w1", "+7/-3", "report 2h ago",
		"B", "w2 worker", "%2",
		"1 settled", "1 settled, nothing live",
		"PREVIEW", "preview line one",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}

	order := []string{"WORKING", "BLOCKED", "READY", "SETTLED"}
	last := -1
	for _, label := range order {
		i := strings.Index(out, label)
		if i <= last {
			t.Fatalf("section %s is out of order in:\n%s", label, out)
		}
		last = i
	}
}

func TestFleetPreviewFallsBackToTheReportWhenTheLaneIsGone(t *testing.T) {
	dir := t.TempDir()
	encDir := filepath.Join(dir, ".dungeon", "alpha")
	if err := os.MkdirAll(filepath.Join(encDir, "reports"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(encDir, "reports", "A.md"), []byte("report body\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	model := plan.FleetModel{
		Encounters: []plan.FleetEncounter{{Name: "alpha", Path: filepath.Join(encDir, "plan.yaml")}},
		Rows:       []plan.FleetRow{{Encounter: "alpha", ID: "A", Pane: "%1"}},
	}
	// The router hands the session in; this one answers the way the fleet's own
	// backend table does for a name it does not know.
	session := Session{Open: func(backend string) (Fleet, error) {
		return nil, fmt.Errorf("unknown mux %q, want dm", backend)
	}}
	text, key, header, errText := fleetPreview(t.Context(), session, "no-such-mux", model, fleetRowKey(model.Rows[0]))
	if text != "report body\n" {
		t.Fatalf("preview %q, want the report body", text)
	}
	if key != fleetRowKey(model.Rows[0]) || !strings.Contains(header, "report A") {
		t.Fatalf("preview key %q header %q", key, header)
	}
	if !strings.Contains(errText, "unknown mux") {
		t.Fatalf("the unreadable lane should be named, got %q", errText)
	}
	if !strings.Contains(header, "not live") {
		t.Fatalf("a report standing in for a dead pane must say the lane is not live, got %q", header)
	}

	model.Rows[0].Pane = ""
	text, _, header, errText = fleetPreview(t.Context(), session, "no-such-mux", model, fleetRowKey(model.Rows[0]))
	if text != "report body\n" || !strings.Contains(header, "report A") {
		t.Fatalf("a gone lane should show the report: text %q header %q", text, header)
	}
	if !strings.Contains(header, "not live") || !strings.Contains(errText, "no live lane") {
		t.Fatalf("a gone lane is not a live one: header %q err %q", header, errText)
	}
}

func boolp(b bool) *bool { return &b }

func fleetLine(t *testing.T, out, want string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, want) {
			return line
		}
	}
	t.Fatalf("no line holding %q in:\n%s", want, out)
	return ""
}

// A source that failed must not render as a quiet zero, and the header must
// name it.
func TestFleetViewNamesTheSourceThatFailed(t *testing.T) {
	now := time.Now()
	model := plan.FleetModel{
		Encounters: []plan.FleetEncounter{{
			Name:      "alpha",
			Path:      filepath.Join(t.TempDir(), ".dungeon", "alpha", "plan.yaml"),
			LastTouch: now,
		}},
		Rows: []plan.FleetRow{{
			Encounter: "alpha", ID: "A", Minion: "w1", Role: "worker", Status: "working",
			Pane: "%1", Branch: "fleet/w1", Worktree: "/repo/alpha.worktrees/w1", LastTouch: now,
		}},
		Sources: plan.FleetSources{
			Worktrunk: plan.FleetSource{Err: "wt: exit status 1"},
			Hunk:      plan.FleetSource{Available: true},
		},
	}
	m := newFleetViewModel(fleetViewSpec{Interval: time.Second})
	m.width, m.height = 140, 40
	m.model, m.modelAt = model, now.Add(-3*time.Minute)
	out := m.View()
	for _, want := range []string{
		"wt unavailable: wt: exit status 1",
		"hunk ok",
		"snapshot 3m ago",
		"changed is the uncommitted diff",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	if row := fleetLine(t, out, "w1 worker"); !strings.Contains(row, "?") {
		t.Fatalf("a failed wt must leave the changed cell unknown, not a zero: %q", row)
	}
}

func TestFleetChangedSaysUnknownNotZero(t *testing.T) {
	cases := []struct {
		name string
		row  plan.FleetRow
		want string
	}{
		{"worktree with no wt fact", plan.FleetRow{Worktree: "/repo/w1"}, "?"},
		{"wt fact with no diff", plan.FleetRow{Worktree: "/repo/w1", WT: &plan.FleetWT{}}, "+?/-?"},
		{"a real zero", plan.FleetRow{Worktree: "/repo/w1", WT: &plan.FleetWT{Added: intp(0), Deleted: intp(0)}}, "+0/-0"},
		{"no worktree at all", plan.FleetRow{}, "-"},
	}
	for _, c := range cases {
		if got := fleetChanged(c.row); got != c.want {
			t.Fatalf("%s: changed %q, want %q", c.name, got, c.want)
		}
	}
}

// LoadState answers an empty state for a missing file and UnitStatus answers
// planned. The view must name the missing state, not claim one.
func TestFleetViewNamesAMissingStateFile(t *testing.T) {
	encDir := filepath.Join(t.TempDir(), ".dungeon", "alpha")
	if err := os.MkdirAll(encDir, 0o755); err != nil {
		t.Fatal(err)
	}
	model := plan.FleetModel{
		Encounters: []plan.FleetEncounter{{Name: "alpha", Path: filepath.Join(encDir, "plan.yaml"), LastTouch: time.Now()}},
		Rows:       []plan.FleetRow{{Encounter: "alpha", ID: "A", Status: "planned"}},
		Sources:    plan.FleetSources{Worktrunk: plan.FleetSource{Available: true}, Hunk: plan.FleetSource{Available: true}},
	}
	m := newFleetViewModel(fleetViewSpec{Interval: time.Second})
	m.width, m.height = 120, 30
	m.model = model
	out := m.View()
	for _, want := range []string{"no state.json", "alpha", "read as planned"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}

	if err := os.WriteFile(filepath.Join(encDir, "state.json"), []byte("{\"units\":{}}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out := m.View(); strings.Contains(out, "no state.json") {
		t.Fatalf("a state file is not a missing one:\n%s", out)
	}
}

// A dead lane standing behind a report must keep saying it is dead.
func TestFleetViewKeepsThePreviewReadErrorBesideTheReport(t *testing.T) {
	_, m, _ := fleetViewFixture(t)
	m.previewErr = "lane unreadable, the report stands in for the pane: pane %1 is gone"
	out := m.View()
	if !strings.Contains(out, "pane %1 is gone") {
		t.Fatalf("the read failure must stand beside the report:\n%s", out)
	}
	if m.preview == "" {
		t.Fatal("the fixture should carry a preview")
	}
}

// Hunk that could not be asked is not a worktree with no session.
func TestFleetHunkActionSaysWhenHunkCouldNotBeAsked(t *testing.T) {
	model, m, row := fleetViewFixture(t)
	model.Sources.Hunk = plan.FleetSource{Err: "hunk: exit status 1"}
	m.model = model
	it := fleetItem{row: model.Rows[0], encounter: row.Encounter, label: row.ID}
	msg, ok := m.hunkCmd(it).read().msg.(fleetNoticeMsg)
	if !ok {
		t.Fatal("the hunk action should answer with a notice")
	}
	if !strings.Contains(msg.text, "could not be asked") || !strings.Contains(msg.text, "exit status 1") {
		t.Fatalf("notice %q should say hunk could not be asked", msg.text)
	}
	if strings.Contains(msg.text, "no hunk session") {
		t.Fatalf("notice %q claims something it cannot know", msg.text)
	}

	model.Sources.Hunk = plan.FleetSource{Available: true}
	m.model = model
	msg, _ = m.hunkCmd(it).read().msg.(fleetNoticeMsg)
	if !strings.Contains(msg.text, "no hunk session on this worktree") {
		t.Fatalf("an answered source with no session should say so, got %q", msg.text)
	}
}

// A folded row names an encounter. It never carried a pane, a branch or a diff.
func TestFleetViewFoldedSummaryCarriesNoFieldItNeverHad(t *testing.T) {
	_, m, _ := fleetViewFixture(t)
	out := m.View()
	line := fleetLine(t, out, "1 settled")
	for _, bad := range []string{"?"} {
		if strings.Contains(line, bad) {
			t.Fatalf("folded summary drew %q for a field it never carried: %q", bad, line)
		}
	}
	if strings.Contains(line, "-") {
		t.Fatalf("folded summary drew a pane, a branch or a diff it never carried: %q", line)
	}
}

func TestFleetDetailDoesNotPrintZeroAheadDirty(t *testing.T) {
	model, m, _ := fleetViewFixture(t)
	m.model = model
	m.overlay = "detail"

	m.rebuildOrder(fleetRowKey(model.Rows[2])) // planned, no worktree: nothing was recorded
	out := m.View()
	if strings.Contains(out, "0 / 0") {
		t.Fatalf("a lane that recorded neither must not read 0 / 0:\n%s", out)
	}
	if !strings.Contains(out, "never recorded") {
		t.Fatalf("the detail must say ahead and dirty were never recorded:\n%s", out)
	}

	m.rebuildOrder(fleetRowKey(model.Rows[0])) // spawned: 2 ahead, 1 dirty
	out = m.View()
	if !strings.Contains(out, "2 / 1, recorded at spawn") || !strings.Contains(out, "no timestamp") {
		t.Fatalf("a recorded ahead and dirty must show and say where it came from:\n%s", out)
	}
}

func TestFleetDetailShowsStaleChecksAndMergeable(t *testing.T) {
	model, m, _ := fleetViewFixture(t)
	model.Rows[0].WT = &plan.FleetWT{
		Added:   intp(7),
		Deleted: intp(3),
		Checks:  &plan.FleetChecks{Status: "passing", Stale: true},
		PR:      &plan.FleetPR{Number: 42, Review: "approved", Mergeable: boolp(false)},
	}
	m.model = model
	m.overlay = "detail"
	m.rebuildOrder(fleetRowKey(model.Rows[0]))
	out := m.View()
	for _, want := range []string{"passing (stale", "#42 approved", "not mergeable"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
}

func TestFleetViewNamesABrokenPlanUnderBlocked(t *testing.T) {
	now := time.Now()
	model := plan.FleetModel{
		Encounters: []plan.FleetEncounter{{
			Name:      "broken",
			Path:      "/tmp/broken/plan.yaml",
			LastTouch: now,
			Err:       "plan.yaml: unexpected end of file",
		}},
		Rows: []plan.FleetRow{},
	}
	m := newFleetViewModel(fleetViewSpec{Interval: time.Second})
	m.width, m.height = 120, 24
	m.model = model
	m.rebuildOrder("")
	out := m.View()
	for _, want := range []string{"BLOCKED 1", "unreadable", "broken", "unexpected end of file"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "READY 1") {
		t.Fatalf("a broken plan is blocked, not ready:\n%s", out)
	}
}

// A failed unit is a recorded verdict, not outstanding work. It must not lead
// the screen, and it must fold: the fix that answers a failed review is a later
// unit, so a listed failure reads as work nobody did.
func TestFleetViewLeadsWithWorkingAndFoldsFailures(t *testing.T) {
	now := time.Now()
	model := plan.FleetModel{
		Encounters: []plan.FleetEncounter{{
			Name:      "alpha",
			Path:      filepath.Join(t.TempDir(), ".dungeon", "alpha", "plan.yaml"),
			LastTouch: now,
		}},
		Rows: []plan.FleetRow{
			{Encounter: "alpha", ID: "review-1", Status: "failed", UnitTouch: now, LastTouch: now},
			{Encounter: "alpha", ID: "review-2", Status: "failed", UnitTouch: now.Add(-time.Hour), LastTouch: now},
			{Encounter: "alpha", ID: "fix-1", Status: "working", Pane: "%1", UnitTouch: now.Add(-10 * time.Minute), LastTouch: now},
			{Encounter: "alpha", ID: "plan-1", Status: "planned", UnitTouch: now.Add(-2 * time.Hour), LastTouch: now},
		},
		Sources: plan.FleetSources{Worktrunk: plan.FleetSource{Available: true}, Hunk: plan.FleetSource{Available: true}},
	}
	m := newFleetViewModel(fleetViewSpec{Interval: time.Second})
	m.width, m.height = 140, 40
	m.model = model
	m.rebuildOrder(fleetFirstKey(model, m.expanded))

	it, ok := m.selectedItem()
	if !ok || it.label != "fix-1" {
		t.Fatalf("the cursor must start on the live lane, got %+v", it)
	}

	out := m.View()
	working, ready, failed := strings.Index(out, "WORKING"), strings.Index(out, "READY"), strings.Index(out, "FAILED")
	if working < 0 || ready < 0 || failed < 0 || working >= ready || ready >= failed {
		t.Fatalf("sections must read WORKING, READY, FAILED:\n%s", out)
	}
	if !strings.Contains(out, "FAILED 2") {
		t.Fatalf("the failed section must count the units, not the folded rows:\n%s", out)
	}
	summary := ""
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "alpha") && strings.Contains(line, "2 failed") {
			summary = line
		}
	}
	if summary == "" {
		t.Fatalf("a folded failure row must name its encounter and its count:\n%s", out)
	}
	if strings.Contains(summary, "nothing live") {
		t.Fatalf("an encounter with live units must not read as dead: %q", summary)
	}
	for _, hidden := range []string{"review-1", "review-2"} {
		if strings.Contains(out, hidden) {
			t.Fatalf("a folded failure must not list %s:\n%s", hidden, out)
		}
	}

	m.expanded[fleetFoldKey("alpha", fleetSectionFailed)] = true
	m.rebuildOrder("")
	out = m.View()
	if !strings.Contains(out, "review-1") || !strings.Contains(out, "review-2") {
		t.Fatalf("an expanded failure fold must name its units:\n%s", out)
	}
	if strings.Contains(out, "2 failed,") {
		t.Fatalf("an expanded fold must not keep its summary row:\n%s", out)
	}
}

// The encounter's touch is shared by every unit it holds, so it cannot order
// two lanes. The unit that moved last leads, whatever encounter it is in.
func TestFleetSectionLeadsWithTheUnitThatMovedLast(t *testing.T) {
	now := time.Now()
	model := plan.FleetModel{
		Encounters: []plan.FleetEncounter{
			{Name: "alpha", Path: filepath.Join(t.TempDir(), ".dungeon", "alpha", "plan.yaml"), LastTouch: now},
			{Name: "beta", Path: filepath.Join(t.TempDir(), ".dungeon", "beta", "plan.yaml"), LastTouch: now.Add(-3 * time.Hour)},
		},
		Rows: []plan.FleetRow{
			{Encounter: "alpha", ID: "older-unit", Status: "working", UnitTouch: now.Add(-2 * time.Hour), LastTouch: now},
			{Encounter: "beta", ID: "newer-unit", Status: "working", UnitTouch: now.Add(-5 * time.Minute), LastTouch: now.Add(-3 * time.Hour)},
		},
		Sources: plan.FleetSources{Worktrunk: plan.FleetSource{Available: true}, Hunk: plan.FleetSource{Available: true}},
	}
	m := newFleetViewModel(fleetViewSpec{Interval: time.Second})
	m.width, m.height = 140, 40
	m.model = model
	out := m.View()
	if a, b := strings.Index(out, "newer-unit"), strings.Index(out, "older-unit"); a < 0 || b < 0 || a > b {
		t.Fatalf("the unit that moved last must lead the section:\n%s", out)
	}
}

// FAILED and SETTLED fold separately: opening one must not reveal the other.
func TestFleetFoldsFailedAndSettledIndependently(t *testing.T) {
	now := time.Now()
	model := plan.FleetModel{
		Encounters: []plan.FleetEncounter{{Name: "alpha", Path: "/tmp/alpha/plan.yaml", LastTouch: now}},
		Rows: []plan.FleetRow{
			{Encounter: "alpha", ID: "review-1", Status: "failed", UnitTouch: now},
			{Encounter: "alpha", ID: "build-1", Status: "done", UnitTouch: now},
		},
	}
	items := fleetItems(model, map[string]bool{})
	if len(items) != 2 || !items[0].summary || !items[1].summary {
		t.Fatalf("both sections must fold to one row: %+v", items)
	}
	if items[0].fold == items[1].fold {
		t.Fatalf("two folds of one encounter must not share a key: %q", items[0].fold)
	}

	items = fleetItems(model, map[string]bool{fleetFoldKey("alpha", fleetSectionFailed): true})
	if len(items) != 2 || items[0].label != "review-1" || !items[1].summary {
		t.Fatalf("opening FAILED must leave SETTLED folded: %+v", items)
	}
}

// The actions box is drawn from the theme's glyphs, flush right, over the last
// rows of the body: the port must draw the box the style layer drew.
func TestFleetActionBoxIsDrawnAndFlushRight(t *testing.T) {
	_, m, _ := fleetViewFixture(t)
	m.overlay = "actions"
	out := m.View()
	for _, want := range []string{tui.FleetTheme.Glyphs.BorderTopLeft, "jump to the lane", "esc closes"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "jump to the lane") && !strings.HasSuffix(line, tui.FleetTheme.Glyphs.BorderVertical) {
			t.Fatalf("the box must reach the frame edge: %q", line)
		}
	}
}

// Every row paints to the frame's last column, so the table's ground reaches
// the edge instead of leaving the tail to the terminal.
func TestFleetRowsReachTheFrameEdge(t *testing.T) {
	_, m, _ := fleetViewFixture(t)
	for _, line := range strings.Split(m.View(), "\n") {
		if n := cells.Cells(line); n != m.width {
			t.Fatalf("row is %d cells, want %d: %q", n, m.width, line)
		}
	}
}

// fleetPlanColourFixture opens a real plan under the fleet with one done unit
// the fleet rows do not carry, so the pane has a colour of its own to prove.
func fleetPlanColourFixture(t *testing.T) fleetViewModel {
	t.Helper()
	planPath := writePlan(t, statusPlan)
	if err := plan.SaveState(plan.StatePath(planPath), plan.State{
		Encounter: "st",
		Units: map[string]plan.UnitState{
			"A": {Status: "done", At: plan.Now()},
			"B": {Status: "ready", At: plan.Now()},
		},
		Minions: map[string]plan.MinionState{},
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	model := plan.FleetModel{
		Encounters: []plan.FleetEncounter{{Name: "st", Path: planPath, LastTouch: now}},
		Rows: []plan.FleetRow{
			{Encounter: "st", ID: "A", Minion: "w1", Role: "worker", Status: "done", LastTouch: now},
			{Encounter: "st", ID: "B", Minion: "w1", Role: "worker", Status: "ready", LastTouch: now},
		},
		Sources: plan.FleetSources{Worktrunk: plan.FleetSource{Available: true}, Hunk: plan.FleetSource{Available: true}},
	}
	m := newFleetViewModel(fleetViewSpec{Interval: time.Second, Backend: "no-such-mux"})
	m.width, m.height = 100, 36
	m.model = model
	// The cursor lands on the unit the fleet was on, so A stays unselected in
	// the plan and its done row keeps the status colour.
	m.rebuildOrder(fleetRowKey(model.Rows[1]))
	cmds := fleetPress(&m, "enter")
	if m.plan == nil {
		t.Fatal("enter must open the plan")
	}
	m = fleetRun(t, m, cmds)
	if m.plan == nil || m.planLoading {
		t.Fatal("the drained load must leave the plan open and drawn")
	}
	return m
}

// The plan pane in the fleet split carries the plan's own colours. The pale
// embed painted every plan line in the rail's one colour, so the done status
// lost the green the standalone view gives it.
func TestFleetPlanPaneKeepsThePlansColours(t *testing.T) {
	old := theme.CurrentDepth()
	theme.SetDepth(theme.TrueColor)
	defer theme.SetDepth(old)

	m := fleetPlanColourFixture(t)
	f := tui.NewScreen(m.width, m.height)
	m.fill(f)
	frame := string(f.Bytes())
	rows := rowChunks(frame)

	// The plan pane opens on the plan view's own header: its title and the
	// encounter name, which the fleet header never prints.
	start := -1
	for i, row := range rows {
		if strings.HasPrefix(tui.StripStyles(row), "dungeon  st") {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatalf("the frame has no plan pane:\n%s", tui.StripStyles(frame))
	}
	pane, fleet := strings.Join(rows[start:], ""), strings.Join(rows[:start], "")

	// statusStyles paints a done unit with xterm palette 71 at 24-bit colour.
	const doneGreen = "38;2;95;175;95"
	if !strings.Contains(pane, doneGreen) {
		t.Fatalf("the plan pane lost the done status colour %s:\n%s", doneGreen, tui.StripStyles(pane))
	}
	// One flat colour is what the embed did: one run per row, rail text on rail
	// ground. A pane that keeps the plan's spans paints several.
	if codes := sgrCodes(pane); len(codes) < 2 {
		t.Fatalf("the plan pane is one colour: %v", codes)
	}
	// The fleet's own rows keep the rail's colours.
	rail := theme.Style{
		Fg: toColor(tui.FleetTheme.Palette.RailText),
		Bg: toColor(tui.FleetTheme.Palette.RailBG),
	}.SGR()
	if !strings.Contains(fleet, rail) {
		t.Fatalf("the fleet rows lost the rail colours %q", rail)
	}
}

// sgrCodes is the distinct SGR sequences of s, the final reset left out, so a
// test can say a block paints more than one colour.
func sgrCodes(s string) []string {
	var out []string
	seen := map[string]bool{}
	for i := 0; i < len(s); {
		j := strings.Index(s[i:], "\x1b[")
		if j < 0 {
			break
		}
		k := strings.IndexByte(s[i+j:], 'm')
		if k < 0 {
			break
		}
		code := s[i+j : i+j+k+1]
		if code != "\x1b[0m" && !seen[code] {
			seen[code] = true
			out = append(out, code)
		}
		i += j + k + 1
	}
	return out
}

// A fleet scan that blocks must not hold the first frame. The loop paints the
// frame the model can build with no I/O, names the load in one line, and paints
// the answer when the scan returns.
func TestFleetPaintsBeforeTheScanReturns(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	dir := filepath.Join(root, ".dungeon", "alpha")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const scanPlan = `encounter: alpha
repo: /repo/alpha
minions:
  - {id: w1, role: worker, worktree: w1}
units:
  - {id: model, minion: w1, paths: [a/**], goal: build it}
`
	planPath := filepath.Join(dir, "plan.yaml")
	if err := os.WriteFile(planPath, []byte(scanPlan), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := plan.SaveState(plan.StatePath(planPath), plan.State{
		Encounter: "alpha",
		Units:     map[string]plan.UnitState{"model": {Status: "working", At: plan.Now()}},
		Minions:   map[string]plan.MinionState{"w1": {Status: "spawned", Pane: "%1", At: plan.Now()}},
	}); err != nil {
		t.Fatal(err)
	}

	_, tty := openPTY(t)

	// The scan blocks until the test releases it: the worktrunk list is the
	// expensive call, so that is what a slow repo holds.
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("no %s here", name)
	}

	m := newFleetViewModel(fleetViewSpec{Interval: time.Second})
	m.run = run
	out := &sink{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- tui.Run(ctx, tty, out, io.Discard, time.Hour, &fleetLive{m: m}) }()
	defer func() {
		cancel()
		unblock()
		<-done
	}()

	// Frame one is painted while the scan is still blocked, and it says so.
	out.waitFor(t, "loading the fleet")
	<-started
	if got := len(frames(out.String())); got != 1 {
		t.Fatalf("the loop painted %d frames before the scan returned, want 1", got)
	}
	first := tui.StripStyles(frames(out.String())[0])
	if strings.Contains(first, "no encounters") {
		t.Fatalf("the first frame claims an empty fleet:\n%s", first)
	}
	if strings.Contains(first, "unavailable") {
		t.Fatalf("the first frame calls the sources dead before the scan:\n%s", first)
	}

	// The answer is the next frame, and the loading line goes with it.
	unblock()
	out.waitFrames(t, 2)
	second := tui.StripStyles(frames(out.String())[1])
	if strings.Contains(second, "loading the fleet") {
		t.Fatalf("the scan landed but the view still says it is loading:\n%s", second)
	}
	if !strings.Contains(second, "model") {
		t.Fatalf("the second frame does not carry the scanned fleet:\n%s", second)
	}
}

// fleetWriteEncounter puts one readable plan under root/.dungeon/<name>. It
// names no repo, so it also covers a plan whose repo the aggregate cannot know.
func fleetWriteEncounter(t *testing.T, root, name string) string {
	t.Helper()
	dir := filepath.Join(root, ".dungeon", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := fmt.Sprintf("encounter: %s\nminions:\n  - {id: w1, role: worker, worktree: wt1}\nunits:\n  - {id: A, minion: w1, paths: [a/**], goal: do it}\n", name)
	path := filepath.Join(dir, "plan.yaml")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// A model that spans two repos paints the repo column between the status and the
// unit, and the header names the repo count. The label is the plan's project
// when it set one, else the repo directory's name.
func TestFleetViewPaintsTheRepoColumnAcrossRepos(t *testing.T) {
	now := time.Now()
	model := plan.FleetModel{
		Encounters: []plan.FleetEncounter{
			{Name: "alpha", Path: "/repos/dm/.dungeon/alpha/plan.yaml", Repo: "/repos/dm", LastTouch: now},
			{Name: "beta", Path: "/repos/web/.dungeon/beta/plan.yaml", Repo: "/repos/web", Project: "web-ui", LastTouch: now},
		},
		Rows: []plan.FleetRow{
			{Encounter: "alpha", Repo: "/repos/dm", ID: "A", Minion: "w1", Role: "worker", Status: "working", Pane: "%1", LastTouch: now},
			{Encounter: "beta", Repo: "/repos/web", ID: "B", Minion: "w2", Role: "worker", Status: "working", Pane: "%2", LastTouch: now},
		},
		Summary: plan.FleetSummary{Plans: 2, Repos: 2, Units: 2, Working: 2},
		Sources: plan.FleetSources{
			Worktrunk: plan.FleetSource{Available: true},
			Hunk:      plan.FleetSource{Available: true},
		},
	}
	m := newFleetViewModel(fleetViewSpec{Interval: time.Second})
	m.width, m.height = 120, 30
	m.model = model
	m.rebuildOrder(fleetRowKey(model.Rows[0]))

	out := tui.StripStyles(m.View())
	if !strings.Contains(out, "2 encounters · 2 units · 2 repos") {
		t.Fatalf("the header must name the repo count:\n%s", out)
	}
	// The columns after the status are repo, then the unit.
	cols := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) > 2 && f[0] == "working" {
			cols[f[2]] = f[1]
		}
	}
	if cols["A"] != "dm" || cols["B"] != "web-ui" {
		t.Fatalf("repo column %v, want A dm and B web-ui:\n%s", cols, out)
	}
}

// fleetOneRepoFrame is the frame fleetViewFixture draws at 100x20 on main at
// f043a47, before the repo column existed. The single-repo frame must stay the
// one it was, so this golden is the guard.
const fleetOneRepoFrame = `dungeon fleet                                                                 2 encounters · 5 units
  1 working  1 blocked  1 ready  2 settled
sources  not read yet
state  no state.json for alpha, beta: those units read as planned
────────────────────────────────────────────────────────────────────────────────────────────────────
WORKING 1
working  B      w2 worker    %2    fleet/w2  -       3h ago  status working

BLOCKED 1
blocked  A      w1 worker    %1    fleet/w1  +7/-3   3h ago  report 2h ago

READY 1
planned  C      r1 reviewer  ?     fleet/r1  -       3h ago  status planned

────────────────────────────────────────────────────────────────────────────────────────────────────
PREVIEW lane %1
preview line one
preview line two
────────────────────────────────────────────────────────────────────────────────────────────────────
j/k move · enter plan · d detail · space actions · q quit`

// fleetTrimRight drops the padding each row carries to the frame edge, so a
// golden compares the frame's text without carrying a column of spaces.
func fleetTrimRight(frame string) string {
	lines := strings.Split(frame, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	return strings.Join(lines, "\n")
}

// A single repo paints no column and no repo count: the frame is the one main at
// f043a47 drew, byte for byte, and naming the one repo on the model does not
// change it. The count is what opens the column, not the field being set.
func TestFleetOneRepoFrameIsUnchanged(t *testing.T) {
	model, m, _ := fleetViewFixture(t)
	m.width, m.height = 100, 20

	got := tui.StripStyles(m.View())
	for i, line := range strings.Split(got, "\n") {
		if n := tui.DisplayWidth(line); n != 100 {
			t.Fatalf("row %d ends at %d cells, want 100: %q", i, n, line)
		}
	}
	if want := fleetTrimRight(fleetOneRepoFrame); fleetTrimRight(got) != want {
		t.Fatalf("the one-repo frame changed:\ngot:\n%s\nwant:\n%s", fleetTrimRight(got), want)
	}
	if strings.Contains(got, " repos") {
		t.Fatalf("a single repo must not name a repo count:\n%s", got)
	}

	for i := range model.Encounters {
		model.Encounters[i].Repo = "/repos/dm"
	}
	for i := range model.Rows {
		model.Rows[i].Repo = "/repos/dm"
	}
	model.Summary = plan.FleetSummary{Plans: 2, Repos: 1, Units: 5}
	m.model = model
	if again := tui.StripStyles(m.View()); fleetTrimRight(again) != fleetTrimRight(fleetOneRepoFrame) {
		t.Fatalf("one named repo must draw the same frame:\n%s", again)
	}
}

// A nil roots function is the model's default, the cwd's nearest .dungeon. A
// roots function is read once per refresh, so a repo that starts a plan while
// the view is open appears without a restart, and it replaces the cwd.
func TestFleetViewReadsTheCwdWithNoRoots(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	fleetWriteEncounter(t, cwd, "alpha")
	other := t.TempDir()
	fleetWriteEncounter(t, other, "beta")

	m := newFleetViewModel(fleetViewSpec{Interval: time.Second})
	m.width, m.height = 120, 30
	m.run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return nil, exec.ErrNotFound
	}
	m = fleetRun(t, m, []fleetCmd{m.refresh()})
	if len(m.model.Encounters) != 1 || m.model.Encounters[0].Name != "alpha" {
		t.Fatalf("a nil roots function must read the cwd: %+v", m.model.Encounters)
	}
	if !strings.Contains(tui.StripStyles(m.View()), "alpha") {
		t.Fatalf("the cwd's plan must reach the frame:\n%s", tui.StripStyles(m.View()))
	}

	calls := 0
	m.roots = func() []string { calls++; return []string{other} }
	m = fleetRun(t, m, []fleetCmd{m.refresh()})
	m = fleetRun(t, m, []fleetCmd{m.refresh()})
	if calls != 2 {
		t.Fatalf("the roots function ran %d times, want once per refresh", calls)
	}
	if len(m.model.Encounters) != 1 || m.model.Encounters[0].Name != "beta" {
		t.Fatalf("the roots function must replace the cwd: %+v", m.model.Encounters)
	}
}

// The view hands its filter to the model on every scan: a plan with no unit in
// play is dropped when the view runs in running-only mode.
func TestFleetViewPassesTheRunningFilterToTheModel(t *testing.T) {
	root := t.TempDir()
	fleetWriteEncounter(t, root, "alpha")
	run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return nil, exec.ErrNotFound
	}

	running := newFleetViewModel(fleetViewSpec{
		Interval: time.Second,
		Roots:    func() []string { return []string{root} },
		Running:  true,
	})
	running.run = run
	running = fleetRun(t, running, []fleetCmd{running.refresh()})
	if len(running.model.Encounters) != 0 {
		t.Fatalf("a plan with no state reads as planned, so the filter drops it: %+v", running.model.Encounters)
	}

	all := newFleetViewModel(fleetViewSpec{
		Interval: time.Second,
		Roots:    func() []string { return []string{root} },
	})
	all.run = run
	all = fleetRun(t, all, []fleetCmd{all.refresh()})
	if len(all.model.Encounters) != 1 {
		t.Fatalf("without the filter the plan loads: %+v", all.model.Encounters)
	}
}

// A rejected unit ran its gate and the gate said no, so it is over: the fleet
// must not offer it as work waiting to be dispatched. A status nobody has named
// is still unknown, and unknown work is ready.
func TestRejectedIsNotReady(t *testing.T) {
	now := time.Now()
	model := plan.FleetModel{
		Encounters: []plan.FleetEncounter{{Name: "alpha", Path: "/tmp/alpha/plan.yaml", LastTouch: now}},
		Rows: []plan.FleetRow{
			{Encounter: "alpha", ID: "gate-1", Status: "rejected", UnitTouch: now},
			{Encounter: "alpha", ID: "queued-1", Status: "some-status-nobody-named", UnitTouch: now},
		},
	}
	ready := map[string]bool{}
	settled := map[string]bool{}
	for _, it := range fleetItems(model, map[string]bool{}) {
		switch fleetSectionOf(it.status) {
		case fleetSectionReady:
			ready[it.label] = true
		case fleetSectionSettled:
			settled[it.label] = true
		}
	}
	if ready["gate-1"] {
		t.Fatalf("a rejected unit is not ready work: %v", ready)
	}
	if !settled["alpha"] {
		t.Fatalf("the rejected unit must fold into SETTLED: %v", settled)
	}
	if !ready["queued-1"] {
		t.Fatalf("an unknown status must still be ready: %v", ready)
	}
}
