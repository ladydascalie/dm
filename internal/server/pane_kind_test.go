package server

import (
	"testing"

	"dm/internal/wire"
)

// TestPaneKindReachesTheSnapshot proves a pane's kind= word crosses the server:
// the status frame the pane daemon sends carries it, buildPaneInfo copies it
// into the snapshot's PaneInfo and fillPaneFactsLocked copies it into the
// AllPane row the rail reads. A pane that reported no kind leaves both empty.
func TestPaneKindReachesTheSnapshot(t *testing.T) {
	t.Parallel()
	f := newRowsFixture(t, "kind")
	f.send(t, wire.Msg{Type: "status", St: &wire.Status{State: "working", Kind: "gate"}})
	snap := f.waitSnapshot(t, "the kind", func(s wire.Snapshot) bool {
		return len(s.Panes) == 1 && s.Panes[0].Kind == "gate"
	})
	if snap.Panes[0].ID != f.id {
		t.Fatalf("pane row = %q, want %q", snap.Panes[0].ID, f.id)
	}
	if len(snap.All) != 1 || snap.All[0].Kind != "gate" {
		t.Fatalf("all-pane rows = %+v, want the kind gate", snap.All)
	}

	// A report without kind= clears it on both shapes, so a pane the operator
	// unmarks stops painting the amber border.
	f.send(t, wire.Msg{Type: "status", St: &wire.Status{State: "working"}})
	snap = f.waitSnapshot(t, "the cleared kind", func(s wire.Snapshot) bool {
		return len(s.Panes) == 1 && s.Panes[0].Kind == "" && len(s.All) == 1 && s.All[0].Kind == ""
	})
	if snap.Panes[0].Kind != "" || snap.All[0].Kind != "" {
		t.Fatalf("cleared kind = %q / %q, want both empty", snap.Panes[0].Kind, snap.All[0].Kind)
	}
}
