package client

// The rail's shelf placement follows the shelf-rail node: a fresh snapshot and
// a reload both carry the client's choice into snap.ShelfBottom.

import (
	"os"
	"path/filepath"
	"testing"

	"dm/internal/keymap"
	"dm/internal/layout"
	"dm/internal/testutil"
	"dm/internal/vt"
	"dm/internal/wire"
)

// writeShelfRailConfig writes a config.kdl naming shelf-rail under dir, and
// returns the dir to set as XDG_CONFIG_HOME.
func writeShelfRailConfig(t *testing.T, word string) string {
	t.Helper()
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, "dm")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	src := `shelf-rail "` + word + `"
keymap "main" {
    "reload" "ctrl+r"
}
`
	if err := os.WriteFile(filepath.Join(cfgDir, "config.kdl"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestReloadSetsShelfBottomOnTheSnapshot proves a reload re-reads the node and
// lands it on the snapshot the rail draws from.
func TestReloadSetsShelfBottomOnTheSnapshot(t *testing.T) {
	dir := writeShelfRailConfig(t, "bottom")
	t.Setenv("XDG_CONFIG_HOME", dir)
	tui := &tui{keymap: keymap.LoadDefault(), vts: map[string]*vt.Term{}}
	snap := testutil.TestSnapshot(&layout.Node{Pane: "a"}, 100, 30, nil)
	tui.snap = snap
	feed(tui, "\x02\x12")
	if !tui.snap.ShelfBottom {
		t.Fatalf("ShelfBottom after reload = %v, want true", tui.snap.ShelfBottom)
	}

	// The follow word turns it back off, the way the default does.
	dir = writeShelfRailConfig(t, "follow")
	t.Setenv("XDG_CONFIG_HOME", dir)
	feed(tui, "\x02\x12")
	if tui.snap.ShelfBottom {
		t.Fatal("ShelfBottom after a follow reload = true, want false")
	}
}

// TestApplySnapshotSetsShelfBottom proves every fresh snapshot carries the
// client's placement into the rail, the way WindowLabel does.
func TestApplySnapshotSetsShelfBottom(t *testing.T) {
	cfg, err := keymap.ParseConfig(`shelf-rail "bottom"`)
	if err != nil {
		t.Fatal(err)
	}
	tui := &tui{keymap: cfg, vts: map[string]*vt.Term{}}
	snap := testutil.TestSnapshot(&layout.Node{Pane: "a"}, 100, 30, nil)
	tui.apply(wire.Msg{Type: "snapshot", Snap: snap})
	if tui.snap == nil || !tui.snap.ShelfBottom {
		t.Fatalf("ShelfBottom after a snapshot = %v, want true", tui.snap != nil && tui.snap.ShelfBottom)
	}
	// A snapshot that arrives carrying the field from outside is overwritten
	// by the client's own config, so the server cannot pin the shelf.
	other := testutil.TestSnapshot(&layout.Node{Pane: "a"}, 100, 30, nil)
	other.ShelfBottom = true
	tui.keymap = keymap.LoadDefault()
	tui.apply(wire.Msg{Type: "snapshot", Snap: other})
	if tui.snap.ShelfBottom {
		t.Fatal("a snapshot kept a ShelfBottom the config never asked for")
	}
}
