package planview

import (
	"dm/internal/plan"
	"dm/internal/tui"
)

// worktreeOpen is what space w needs: the directory the unit's lane is in, and
// the unit it belongs to, for the notice.
type worktreeOpen struct {
	dir  string
	unit string
}

// worktreeOf is the directory a unit's lane reads and writes. A live row's
// state carries the resolved path, so the common case costs no subprocess. A
// minion that never spawned falls back to what the plan declares: its own lane
// for a writer, its pair's lane for a paired staff minion, the base checkout
// otherwise.
func (m viewModel) worktreeOf(u plan.UnitRow) (string, bool) {
	if u.Minion == "" {
		return "", false
	}
	for _, r := range m.snap.Minions {
		if r.ID == u.Minion && r.Worktree != "" {
			return r.Worktree, true
		}
	}
	minion, ok := m.minionByID(u.Minion)
	if !ok {
		return "", false
	}
	dir := plan.MinionDir(m.plan, minion)
	return dir, dir != ""
}

func (m viewModel) minionByID(id string) (plan.Minion, bool) {
	for _, minion := range m.plan.Minions {
		if minion.ID == id {
			return minion, true
		}
	}
	return plan.Minion{}, false
}

// editWorktree arms the editor on the selected unit's worktree. The loop runs
// the program with the terminal in its hands, so the operator reads the code
// the unit owns and comes back to the graph. A unit with no lane says so, so
// the key never looks like it did nothing.
func (m viewModel) editWorktree() (viewModel, keyAction) {
	u, ok := m.focusTarget()
	if !ok {
		m.notice = "no unit selected"
		return m, keyNone
	}
	dir, found := m.worktreeOf(u)
	if !found {
		m.notice = "no worktree on " + u.ID
		return m, keyNone
	}
	m.exec = &tui.Exec{
		Args: tui.EditorArgs(dir),
		Dir:  dir,
		Done: "closed the editor",
		Fail: "editor failed",
	}
	return m, keyExec
}
