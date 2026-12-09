package server

// Shelf groups on the server: a split's group lands on the pane state and
// reaches every snapshot row, the state's fold map reaches the snapshot, and
// toggle-fold answers one group's target.

import (
	"encoding/json"
	"strings"
	"testing"

	"dm/internal/session"
	"dm/internal/wire"
)

// snapshotPane finds the pane row a snapshot carries, by id.
func snapshotPane(t *testing.T, snap *wire.Snapshot, id string) wire.PaneInfo {
	t.Helper()
	for _, p := range snap.Panes {
		if p.ID == id {
			return p
		}
	}
	t.Fatalf("the snapshot has no pane %q: %+v", id, snap.Panes)
	return wire.PaneInfo{}
}

// snapshotAllPane finds the fleet row a snapshot carries, by id.
func snapshotAllPane(t *testing.T, snap *wire.Snapshot, id string) wire.AllPane {
	t.Helper()
	for _, p := range snap.All {
		if p.ID == id {
			return p
		}
	}
	t.Fatalf("the snapshot's All has no pane %q: %+v", id, snap.All)
	return wire.AllPane{}
}

// TestSplitCarriesTheShelfGroup pins the split's group through the state, both
// snapshot rows, a reload of the state file, and the default group an
// ungrouped split keeps.
func TestSplitCarriesTheShelfGroup(t *testing.T) {
	t.Parallel()
	s, cl, conn, a, _ := rpcServer(t, "rpcgroupsplit")
	screenPane(t, s.st, "w1p3")
	screenPane(t, s.st, "w1p4")

	m := rpcCall(t, s, cl, conn, wire.Msg{
		Type: "req", Action: "split", Target: a, Dir: "right",
		Shelf: true, NoFocus: true, Group: "sin", ID: 1,
	})
	if got := replyPane(t, "split", m); got != "w1p3" {
		t.Fatalf("grouped split reply = %q, want w1p3", got)
	}
	m = rpcCall(t, s, cl, conn, wire.Msg{
		Type: "req", Action: "split", Target: a, Dir: "right",
		Shelf: true, NoFocus: true, ID: 2,
	})
	if got := replyPane(t, "split", m); got != "w1p4" {
		t.Fatalf("ungrouped split reply = %q, want w1p4", got)
	}

	s.mu.Lock()
	grouped := s.st.Panes["w1p3"].Group
	plain := s.st.Panes["w1p4"].Group
	snap := s.snapshotLocked()
	root := s.st.Dir()
	s.mu.Unlock()

	if grouped != "sin" {
		t.Fatalf("pane state group = %q, want sin", grouped)
	}
	if plain != "" {
		t.Fatalf("an ungrouped split's pane state group = %q, want the default group", plain)
	}
	if row := snapshotPane(t, snap, "w1p3"); row.Group != "sin" || !row.Shelf {
		t.Fatalf("snapshot pane row = %+v, want the shelved pane in sin", row)
	}
	if row := snapshotAllPane(t, snap, "w1p3"); row.Group != "sin" || !row.Shelf {
		t.Fatalf("snapshot fleet row = %+v, want the shelved pane in sin", row)
	}
	if row := snapshotPane(t, snap, "w1p4"); row.Group != "" {
		t.Fatalf("ungrouped snapshot row group = %q, want the empty group", row.Group)
	}

	// The group is state, so it survives a restart.
	st, err := session.LoadStateAt(root, "rpcgroupsplit")
	if err != nil {
		t.Fatal(err)
	}
	if ps := st.Panes["w1p3"]; ps == nil || ps.Group != "sin" {
		t.Fatalf("reloaded pane state = %+v, want its group sin", st.Panes["w1p3"])
	}
	if ps := st.Panes["w1p4"]; ps == nil || ps.Group != "" {
		t.Fatalf("reloaded ungrouped pane state = %+v, want the default group", st.Panes["w1p4"])
	}
}

// TestSplitRefusesABadGroup proves a group takes the label rule before the
// lock: a control character creates no pane and leaves the tree as it was.
func TestSplitRefusesABadGroup(t *testing.T) {
	t.Parallel()
	s, cl, conn, a, _ := rpcServer(t, "rpcgroupbad")

	s.mu.Lock()
	before := len(s.st.Panes)
	shelfBefore := len(s.st.Shelf)
	s.mu.Unlock()

	m := rpcCall(t, s, cl, conn, wire.Msg{
		Type: "req", Action: "split", Target: a, Dir: "right",
		Shelf: true, NoFocus: true, Group: "sin\nsin", ID: 1,
	})
	wantErr(t, "split", "control character", m)

	s.mu.Lock()
	after := len(s.st.Panes)
	shelfAfter := len(s.st.Shelf)
	s.mu.Unlock()
	if after != before || shelfAfter != shelfBefore {
		t.Fatalf("a refused group created a pane: %d panes (%d before), %d shelf rows (%d before)",
			after, before, shelfAfter, shelfBefore)
	}
}

// TestToggleShelfGroupFold pins one group's fold: the first press on a named
// group unfolds it from the wire's default, the second folds it, the bare
// target folds the default group, another group never moves, the section keeps
// its own fold, and the map survives a reload.
func TestToggleShelfGroupFold(t *testing.T) {
	t.Parallel()
	s, cl, conn, _, _, _ := shelfServer(t, "rpcgroupfold")

	sinTarget := wire.ShelfGroupTarget("sin")
	m := rpcCall(t, s, cl, conn, wire.Msg{Type: "req", Action: "toggle-fold", Target: sinTarget, ID: 1})
	if !unfoldedReply(t, m) {
		t.Fatalf("the first press on sin did not unfold it: %+v", m)
	}
	s.mu.Lock()
	sinFolded := s.st.ShelfGroupFolded["sin"]
	_, hasDefault := s.st.ShelfGroupFolded[""]
	snap := s.snapshotLocked()
	root := s.st.Dir()
	s.mu.Unlock()
	if sinFolded {
		t.Fatal("sin is folded after a press that unfolded it")
	}
	if hasDefault {
		t.Fatal("a press on sin wrote the default group's fold")
	}
	if folded, ok := snap.ShelfGroupFolded["sin"]; !ok || folded {
		t.Fatalf("snapshot folds = %v, want sin explicitly unfolded", snap.ShelfGroupFolded)
	}

	// The second press folds it again.
	m = rpcCall(t, s, cl, conn, wire.Msg{Type: "req", Action: "toggle-fold", Target: sinTarget, ID: 2})
	if unfoldedReply(t, m) {
		t.Fatalf("the second press on sin did not fold it: %+v", m)
	}
	s.mu.Lock()
	sinFolded = s.st.ShelfGroupFolded["sin"]
	s.mu.Unlock()
	if !sinFolded {
		t.Fatal("sin is unfolded after a press that folded it")
	}

	// The bare prefix names the default group, which starts unfolded.
	m = rpcCall(t, s, cl, conn, wire.Msg{Type: "req", Action: "toggle-fold", Target: wire.ShelfGroupTargetPrefix, ID: 3})
	if unfoldedReply(t, m) {
		t.Fatalf("the first press on the default group did not fold it: %+v", m)
	}
	s.mu.Lock()
	defFolded, hasDefault := s.st.ShelfGroupFolded[""]
	sinFolded = s.st.ShelfGroupFolded["sin"]
	s.mu.Unlock()
	if !defFolded || !hasDefault {
		t.Fatal("the default group is not folded in the state")
	}
	if !sinFolded {
		t.Fatal("folding the default group moved sin's fold")
	}

	// The section's own target folds the whole section, not a group.
	m = rpcCall(t, s, cl, conn, wire.Msg{Type: "req", Action: "toggle-fold", Target: wire.ShelfFoldTarget, ID: 4})
	if !m.OK {
		t.Fatalf("toggle-fold shelf: %s", m.Error)
	}
	s.mu.Lock()
	sectionFolded := s.st.ShelfFolded
	defFolded = s.st.ShelfGroupFolded[""]
	s.mu.Unlock()
	if !sectionFolded {
		t.Fatal("the shelf section did not fold")
	}
	if !defFolded {
		t.Fatal("the section's fold moved the default group's fold")
	}

	st, err := session.LoadStateAt(root, "rpcgroupfold")
	if err != nil {
		t.Fatal(err)
	}
	if !st.ShelfGroupFolded["sin"] || !st.ShelfGroupFolded[""] {
		t.Fatalf("reloaded folds = %v, want sin and the default group folded", st.ShelfGroupFolded)
	}
}

// TestSnapshotOmitsAnUntouchedFoldMap proves a state that never folded a group
// writes no key for one, in the state file and in the snapshot.
func TestSnapshotOmitsAnUntouchedFoldMap(t *testing.T) {
	t.Parallel()
	s, _, _, _, _, _ := shelfServer(t, "rpcgroupnone")
	s.mu.Lock()
	snap := s.snapshotLocked()
	root := s.st.Dir()
	s.mu.Unlock()
	b, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "shelfGroupFolded") {
		t.Fatalf("an untouched snapshot carries the fold key: %s", b)
	}
	if err := s.st.Save(); err != nil {
		t.Fatal(err)
	}
	st, err := session.LoadStateAt(root, "rpcgroupnone")
	if err != nil {
		t.Fatal(err)
	}
	if st.ShelfGroupFolded != nil {
		t.Fatalf("an untouched state reloaded folds %v, want nil", st.ShelfGroupFolded)
	}
}

// unfoldedReply is the new open state a toggle-fold reply carries, the same
// key every other fold answers with.
func unfoldedReply(t *testing.T, m wire.Msg) bool {
	t.Helper()
	if !m.OK {
		t.Fatalf("toggle-fold: %s", m.Error)
	}
	var rep struct {
		Target   string `json:"target"`
		Unfolded bool   `json:"unfolded"`
	}
	if err := json.Unmarshal(m.Res, &rep); err != nil {
		t.Fatalf("decode toggle-fold reply: %v", err)
	}
	return rep.Unfolded
}
