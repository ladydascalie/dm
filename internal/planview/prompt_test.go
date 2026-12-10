package planview

import (
	"path/filepath"
	"strings"
	"testing"

	"dm/internal/plan"
)

// promptView is the status fixture with unit A working and its prompt pending
// or confirmed.
func promptView(t *testing.T, pending bool) viewModel {
	t.Helper()
	p := writePlan(t, statusPlan)
	state := filepath.Join(t.TempDir(), "state.json")
	st, _ := plan.LoadState(state)
	if err := st.SetUnit("A", "working", ""); err != nil {
		t.Fatal(err)
	}
	st.SetPromptPending("A", pending)
	if err := plan.SaveState(state, st); err != nil {
		t.Fatal(err)
	}
	return newTestView(t, p, state)
}

// The view row carries the mark beside its status, and a confirmed row does
// not. Neither row changes its status word.
func TestViewRowPromptPendingMark(t *testing.T) {
	pending := promptView(t, true)
	u := pending.rowByID("A")
	if u.Status != "working" || !u.PromptPending {
		t.Fatalf("row %+v: want a working unit with a pending prompt", u)
	}
	c := pending.rowParts(unitRow(u), "", "", "")
	if !strings.Contains(c.right, plan.PromptPendingMark) {
		t.Fatalf("the view row lost the mark: %q", c.right)
	}
	if !strings.Contains(c.right, "working") {
		t.Fatalf("the mark replaced the status word: %q", c.right)
	}
	if out := pending.View(); !strings.Contains(out, plan.PromptPendingMark) {
		t.Fatalf("the frame does not draw the mark:\n%s", out)
	}

	confirmed := promptView(t, false)
	if c := confirmed.rowParts(unitRow(confirmed.rowByID("A")), "", "", ""); strings.Contains(c.right, plan.PromptPendingMark) {
		t.Fatalf("a confirmed prompt carries the mark: %q", c.right)
	}
}
