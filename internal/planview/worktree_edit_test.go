package planview

import (
	"dm/internal/plan"
	"dm/internal/tui"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// space w arms the editor on the selected unit's worktree and hands the loop
// one program. The path comes from the run's state, so no subprocess runs on
// the key path for a lane that has one.
func TestPrefixWOpensTheUnitsWorktreeInTheEditor(t *testing.T) {
	t.Setenv("EDITOR", "nvim -f")
	t.Setenv("VISUAL", "")
	p := writePlan(t, statusPlan)
	state := filepath.Join(t.TempDir(), "state.json")
	st := emptyLoopState()
	st.SetLane("w1", plan.LaneCut{Path: "/wt/st-w1", Branch: "ai/st/w1"})
	if err := plan.SaveState(state, st); err != nil {
		t.Fatal(err)
	}
	m := newTestView(t, p, state)
	selectID(t, &m, "A")

	next, action := m.key(tui.Key{Name: " "})
	if action != keyNone {
		t.Fatalf("space asked the loop for %v", action)
	}
	armed, action := next.key(tui.Key{Name: "w"})
	if action != keyExec {
		t.Fatalf("space w asked the loop for %v, want keyExec", action)
	}
	if armed.exec == nil {
		t.Fatal("space w armed no program")
	}
	if got := strings.Join(armed.exec.Args, " "); got != "nvim -f /wt/st-w1" {
		t.Fatalf("editor argv = %q", got)
	}
	if armed.exec.Dir != "/wt/st-w1" {
		t.Fatalf("editor dir = %q, want the worktree", armed.exec.Dir)
	}

	// The live view turns the armed program into one exec command and no read.
	live := &planLive{m: next}
	cmds := live.Key(tui.Key{Name: "w"})
	if len(cmds) != 1 || cmds[0].Exec == nil {
		t.Fatalf("the live view asked for %+v, want one exec", cmds)
	}

	// The answer is a notice, and the armed program is dropped.
	done := armed.applyExec(tui.Notice{Text: "closed the editor"})
	if done.exec != nil {
		t.Fatal("the finished program should be dropped")
	}
	if done.notice != "closed the editor" {
		t.Fatalf("notice = %q", done.notice)
	}
	failed := armed.applyExec(tui.Notice{Text: "editor failed", Err: fmt.Errorf("exit status 1")})
	if !strings.Contains(failed.notice, "editor failed") || !strings.Contains(failed.notice, "exit status 1") {
		t.Fatalf("a failed editor should be a notice naming both: %q", failed.notice)
	}
}

// A minion that never spawned has no lane in the state, so the path is the one
// the plan derives: its own lane for a writer, its pair's lane for a reviewer.
func TestPrefixWFallsBackToTheDerivedLane(t *testing.T) {
	t.Setenv("EDITOR", "vi")
	p := writePlan(t, statusPlan)
	state := filepath.Join(t.TempDir(), "state.json")
	if err := plan.SaveState(state, emptyLoopState()); err != nil {
		t.Fatal(err)
	}
	m := newTestView(t, p, state)

	selectID(t, &m, "A") // worker on w1
	armed, action := pressAction(t, m, " ", "w")
	if action != keyExec || armed.exec == nil {
		t.Fatalf("space w on a writer asked for %v", action)
	}
	if want := plan.WorktreePath(m.plan.Repo, m.plan.Encounter, "w1"); armed.exec.Dir != want {
		t.Fatalf("writer worktree = %q, want %q", armed.exec.Dir, want)
	}

	selectID(t, &m, "C") // reviewer of w1
	armed, action = pressAction(t, m, " ", "w")
	if action != keyExec || armed.exec == nil {
		t.Fatalf("space w on a reviewer asked for %v", action)
	}
	if want := plan.LanePath(m.plan, "w1"); armed.exec.Dir != want {
		t.Fatalf("reviewer worktree = %q, want its pair's lane %q", armed.exec.Dir, want)
	}
}

// A unit with no minion has no lane to open, so the key says so and asks the
// loop for nothing.
func TestPrefixWOnAUnitWithNoLaneSaysSo(t *testing.T) {
	p := writePlan(t, statusPlan)
	state := filepath.Join(t.TempDir(), "state.json")
	if err := plan.SaveState(state, emptyLoopState()); err != nil {
		t.Fatal(err)
	}
	m := newTestView(t, p, state)
	selectID(t, &m, "A")
	m.snap.Units[0].Minion = "ghost"

	next, action := pressAction(t, m, " ", "w")
	if action != keyNone {
		t.Fatalf("space w with no minion asked the loop for %v", action)
	}
	if next.exec != nil {
		t.Fatal("space w with no minion should arm nothing")
	}
	if !strings.Contains(next.View(), "no worktree on A") {
		t.Fatalf("the notice should name the unit:\n%s", next.View())
	}
}

// The prefix pane and the legend both name the key, so the operator can find
// it without reading the code.
func TestPrefixWListsTheEditorAction(t *testing.T) {
	p := writePlan(t, statusPlan)
	state := filepath.Join(t.TempDir(), "state.json")
	if err := plan.SaveState(state, emptyLoopState()); err != nil {
		t.Fatal(err)
	}
	m := newTestView(t, p, state)
	m = press(t, m, " ", "?")
	if !strings.Contains(m.View(), "w        open the unit's worktree in $EDITOR") {
		t.Fatalf("the legend should name the editor action:\n%s", m.View())
	}
	m = press(t, m, "esc", " ")
	if !strings.Contains(m.View(), "open worktree in $EDITOR") {
		t.Fatalf("the prefix pane should name the editor action:\n%s", m.View())
	}
}

// pressAction feeds decoded keys and returns the model with the last key's
// action, so a test can assert what the loop was asked for.
func pressAction(t *testing.T, m viewModel, keys ...string) (viewModel, keyAction) {
	t.Helper()
	var action keyAction
	for _, k := range keys {
		next, a := m.key(tui.Key{Name: k})
		if a == keyQuit {
			t.Fatalf("key %q quit the view", k)
		}
		m, action = next, a
	}
	return m, action
}
