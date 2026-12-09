package rail

// Shelf groups: one subheader per group inside the shelf section, each with its
// own fold, and the default group's subheader only when a named group exists.

import (
	"strings"
	"testing"

	"dm/internal/layout"
	"dm/internal/theme"
	"dm/internal/wire"
)

// groupShelfSnap is railRowSnap with five panes set aside: two dev runs in the
// default group and three sin panes in the sin group, which starts folded.
func groupShelfSnap() *wire.Snapshot {
	snap := railRowSnap(layout.DefaultRail)
	snap.Rows = 20
	snap.ShelfActive = 2
	snap.ShelfGroupFolded = map[string]bool{"sin": true}
	snap.Panes = append(snap.Panes,
		wire.PaneInfo{ID: "w2p7", Name: "run server", Status: "working", Shelf: true},
		wire.PaneInfo{ID: "w2p8", Name: "npm dev", Status: "idle", Shelf: true},
		wire.PaneInfo{ID: "w2p9", Name: "bash", Status: "working", Shelf: true, Group: "sin"},
		wire.PaneInfo{ID: "w2p10", Name: "bridge", Status: "idle", Shelf: true, Group: "sin"},
		wire.PaneInfo{ID: "w2p11", Name: "quick", Status: "done", Shelf: true, Group: "sin"},
	)
	return snap
}

// railRowIndexOf finds the first row of a kind whose text is want, or -1.
func railRowIndexOf(items []RailItem, kind RailKind, text string) int {
	for i, it := range items {
		if it.Kind == kind && it.Text == text {
			return i
		}
	}
	return -1
}

// TestRailShelfGroups proves the section draws the default group first then the
// named groups in name order, each subheader carrying its member count, and a
// folded group keeping its subheader while hiding its member rows.
func TestRailShelfGroups(t *testing.T) {
	t.Setenv("DM_NERD", "0")
	snap := groupShelfSnap()
	items := RailItems(snap)
	header := railRowIndexOf(items, ShelfHeader, "shelf")
	if header < 0 {
		t.Fatalf("the rail has no shelf section: %+v", items)
	}
	if items[header].Count != 5 {
		t.Fatalf("section header count = %d, want all five members", items[header].Count)
	}
	// A folded group keeps its subheader and hides three member rows.
	deflt := items[header+1]
	want := RailItem{Kind: ShelfGroupHeader, Text: "default", Group: "", Count: 2}
	if deflt.Kind != want.Kind || deflt.Text != want.Text || deflt.Group != want.Group || deflt.Count != want.Count || deflt.Folded {
		t.Fatalf("default subheader = %+v, want %+v", deflt, want)
	}
	if items[header+2].Pane != "w2p7" || items[header+3].Pane != "w2p8" {
		t.Fatalf("default group rows = %+v, want the two dev panes in shelf order", items[header+2:header+4])
	}
	sin := items[header+4]
	want = RailItem{Kind: ShelfGroupHeader, Text: "sin", Group: "sin", Count: 3, Folded: true}
	if sin.Kind != want.Kind || sin.Text != want.Text || sin.Group != want.Group || sin.Count != want.Count || !sin.Folded {
		t.Fatalf("sin subheader = %+v, want %+v", sin, want)
	}
	if len(items) != header+5 {
		t.Fatalf("a folded sin group painted %d rows past its subheader: %+v", len(items)-(header+5), items[header+5:])
	}

	// Unfolded by hand, sin lists its members in shelf order and the active
	// index marks the third member of the shelf, which is sin's first row.
	snap.ShelfGroupFolded = map[string]bool{"sin": false}
	items = RailItems(snap)
	sin = items[railRowIndexOf(items, ShelfGroupHeader, "sin")]
	if sin.Folded {
		t.Fatalf("sin subheader = %+v, want the explicit false to unfold it", sin)
	}
	var got []string
	for _, it := range items[railRowIndexOf(items, ShelfGroupHeader, "sin")+1:] {
		got = append(got, it.Pane)
	}
	if len(got) != 3 || got[0] != "w2p9" || got[1] != "w2p10" || got[2] != "w2p11" {
		t.Fatalf("sin rows = %v, want its three panes in shelf order", got)
	}
	for _, it := range items {
		if it.Kind == Shelf && it.Pane == "w2p9" && !it.Focus {
			t.Fatalf("the active shelf row is not focused: %+v", it)
		}
		if it.Kind == Shelf && it.Pane != "w2p9" && it.Focus {
			t.Fatalf("a shelf row that is not active is focused: %+v", it)
		}
	}
}

// TestRailShelfWithNoNamedGroup is the shelf as it always was: one group, so no
// subheader, and the member rows straight under the section header.
func TestRailShelfWithNoNamedGroup(t *testing.T) {
	t.Setenv("DM_NERD", "0")
	items := RailItems(shelfSnap(layout.DefaultRail))
	for _, it := range items {
		if it.Kind == ShelfGroupHeader {
			t.Fatalf("an ungrouped shelf painted a subheader: %+v", it)
		}
	}
	last := items[len(items)-2:]
	if last[0].Kind != Shelf || last[1].Kind != Shelf ||
		last[0].Pane != "w2p7" || last[1].Pane != "w2p8" {
		t.Fatalf("ungrouped shelf rows = %+v, want the two members as today", items)
	}
}

// TestRailShelfGroupHits proves the hit tests tell the two headers apart: a
// press on a subheader body names its group, a press on its caret names the
// group's fold, and neither answers the shelf's own header or a member row.
func TestRailShelfGroupHits(t *testing.T) {
	t.Setenv("DM_NERD", "0")
	snap := groupShelfSnap()
	items := RailItems(snap)
	sinRow := railRowIndexOf(items, ShelfGroupHeader, "sin")
	defRow := railRowIndexOf(items, ShelfGroupHeader, "default")
	if sinRow < 0 || defRow < 0 {
		t.Fatalf("the rail has no group subheaders: %+v", items)
	}
	// The subheader indents two cells, so its caret is column 3 and its body
	// starts at column 4.
	if g, ok := RailShelfGroupAt(snap, 4, sinRow, 0); !ok || g != "sin" {
		t.Fatalf("RailShelfGroupAt over sin = %q, %v, want sin", g, ok)
	}
	if _, ok := RailShelfGroupAt(snap, 3, sinRow, 0); ok {
		t.Fatal("RailShelfGroupAt answered the sin caret")
	}
	if g, ok := RailShelfGroupAt(snap, 4, defRow, 0); !ok || g != "" {
		t.Fatalf("RailShelfGroupAt over the default group = %q, %v, want the empty group", g, ok)
	}
	if id := RailFoldAt(snap, 3, sinRow, 0); id != wire.ShelfGroupTarget("sin") {
		t.Fatalf("fold at the sin caret = %q, want shelfgroup:sin", id)
	}
	if id := RailFoldAt(snap, 3, defRow, 0); id != wire.ShelfGroupTargetPrefix {
		t.Fatalf("fold at the default caret = %q, want the bare group prefix", id)
	}
	// The section header keeps its own fold and its own float summon.
	section := railRowIndexOf(items, ShelfHeader, "shelf")
	if id := RailFoldAt(snap, 1, section, 0); id != wire.ShelfFoldTarget {
		t.Fatalf("fold at the section caret = %q, want %q", id, wire.ShelfFoldTarget)
	}
	if RailShelfHeaderAt(snap, 6, sinRow, 0) {
		t.Fatal("RailShelfHeaderAt answered a group subheader")
	}
	if _, ok := RailShelfGroupAt(snap, 6, section, 0); ok {
		t.Fatal("RailShelfGroupAt answered the section header")
	}
	if id := RailShelfAt(snap, 6, sinRow, 0); id != "" {
		t.Fatalf("RailShelfAt answered a group subheader with %q", id)
	}
}

// TestRailShelfGroupPaintsTheCount proves the subheader paints the name and the
// count the brief spells: `sin (3)`.
func TestRailShelfGroupPaintsTheCount(t *testing.T) {
	t.Setenv("DM_NERD", "0")
	snap := groupShelfSnap()
	items := RailItems(snap)
	sin := items[railRowIndexOf(items, ShelfGroupHeader, "sin")]
	left, right, tail := RailRow(theme.DefaultTheme(), sin, layout.DefaultRail, false, theme.GlyphUnicode)
	text := railSegTextsJoined(left) + railSegTextsJoined(tail)
	if right != nil {
		t.Fatalf("the subheader pinned a right run: %+v", right)
	}
	if text != "  \u25b8 sin (3)" {
		t.Fatalf("subheader row = %q, want the closed caret and sin (3)", text)
	}
	// Unfolded, the caret opens and the count stays.
	snap.ShelfGroupFolded = map[string]bool{"sin": false}
	items = RailItems(snap)
	sin = items[railRowIndexOf(items, ShelfGroupHeader, "sin")]
	left, _, _ = RailRow(theme.DefaultTheme(), sin, layout.DefaultRail, false, theme.GlyphUnicode)
	if text := railSegTextsJoined(left); text != "  \u25be sin (3)" {
		t.Fatalf("open subheader row = %q, want the open caret and sin (3)", text)
	}
}

// TestRailShelfGroupFrame draws a frame at the default width and reads every
// row back, so the dev rows sit above a folded `sin (3)` subheader.
func TestRailShelfGroupFrame(t *testing.T) {
	t.Setenv("DM_NERD", "0")
	snap := groupShelfSnap()
	snap.Cols = 100
	rows := railRows(t, snap, theme.GlyphUnicode)
	// The grip strip owns the rail's last column, so the frame drops it: the
	// cell says nothing about the row it lands on.
	for i, row := range rows {
		if r := []rune(row); len(r) >= snap.Rail {
			rows[i] = strings.TrimRight(string(r[:snap.Rail-1]), " ")
		}
	}
	frame := strings.Join(rows, "\n")
	for _, want := range []string{"run server", "npm dev", "sin (3)"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("frame misses %q:\n%s", want, frame)
		}
	}
	for _, hidden := range []string{"bridge", "quick"} {
		if strings.Contains(frame, hidden) {
			t.Fatalf("the folded sin group painted %q:\n%s", hidden, frame)
		}
	}
	t.Logf("rail frame:\n%s", frame)
}
