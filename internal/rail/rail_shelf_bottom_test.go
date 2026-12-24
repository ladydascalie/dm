package rail

// Shelf placement: one gap row always sits above the shelf header, and in
// bottom mode the list pads with gap rows so the shelf section rests in the
// last rows above the control row while the tree fits.

import (
	"bytes"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"dm/internal/layout"
	"dm/internal/theme"
)

// shelfIndexes returns the item index of every row of the given kind.
func shelfIndexes(items []RailItem, kind RailKind) []int {
	var out []int
	for i, it := range items {
		if it.Kind == kind {
			out = append(out, i)
		}
	}
	return out
}

// TestRailShelfFollowGap is follow mode: exactly one gap between the last tree
// row and the shelf header, and it sits right above the header.
func TestRailShelfFollowGap(t *testing.T) {
	t.Setenv("DM_NERD", "0")
	snap := shelfSnap(layout.DefaultRail)
	items := RailItems(snap)
	header := railRowIndexOf(items, ShelfHeader, "shelf")
	if header < 0 {
		t.Fatalf("the rail has no shelf header: %+v", items)
	}
	if items[header-1].Kind != Gap {
		t.Fatalf("row above the shelf header = %+v, want a gap", items[header-1])
	}
	if items[header-2].Kind == Gap {
		t.Fatalf("a second gap sits above the shelf: %+v", items[header-2])
	}
	// The gap carries no project: the tree's bar stops before the shelf.
	if items[header-1].Project != "" || items[header-1].ProjectAccent != 0 {
		t.Fatalf("the shelf gap carries a project: %+v", items[header-1])
	}
	// A rail with no shelved pane has neither gap nor padding, in either mode:
	// the rows it paints are the ones it always did.
	for _, bottom := range []bool{false, true} {
		bare := railRowSnap(layout.DefaultRail)
		bare.Rows = 60
		bare.ShelfBottom = bottom
		items := RailItems(bare)
		if got, want := len(items), 8; got != want {
			t.Fatalf("bottom=%v: shelf-free rows = %d, want %d: %+v", bottom, got, want, items)
		}
		if last := items[len(items)-1]; last.Kind == Gap {
			t.Fatalf("bottom=%v: a shelf-free rail ends on a gap: %+v", bottom, last)
		}
	}
}

// TestRailShelfBottomTallScreen is bottom mode on a screen tall enough to hold
// the tree and the shelf: the list pads with gap rows so the shelf section
// ends on the last paintable row, Rows-3.
func TestRailShelfBottomTallScreen(t *testing.T) {
	t.Setenv("DM_NERD", "0")
	follow := shelfSnap(layout.DefaultRail)
	follow.ShelfBottom = false
	followItems := RailItems(follow)

	snap := shelfSnap(layout.DefaultRail)
	snap.ShelfBottom = true
	items := RailItems(snap)
	if len(items) != snap.Rows-2 {
		t.Fatalf("padded rows = %d, want the whole sidebar Rows-2 = %d", len(items), snap.Rows-2)
	}
	header := railRowIndexOf(items, ShelfHeader, "shelf")
	if header < 0 {
		t.Fatalf("the padded rail has no shelf header: %+v", items)
	}
	// The section is the header and its two members, and its last member sits
	// on the last paintable row.
	if got, want := items[len(items)-1].Kind, Shelf; got != want {
		t.Fatalf("last padded row kind = %d, want the shelf member", got)
	}
	if got, want := len(items)-1, snap.Rows-3; got != want {
		t.Fatalf("last shelf row = %d, want Rows-3 = %d", got, want)
	}
	if got, want := header+3, len(items); got != want {
		t.Fatalf("shelf section runs %d..%d, want it to end the list at %d", header, len(items)-1, len(items))
	}
	// The tree rows keep their index and their order; the padding is the only
	// thing added between the tree and the shelf gap, which stays right above
	// the header.
	tree := railRowIndexOf(followItems, ShelfHeader, "shelf") - 1 // the shelf gap ends the tree
	for i := 0; i < tree; i++ {
		if !reflect.DeepEqual(followItems[i], items[i]) {
			t.Fatalf("tree row %d moved or changed: %+v, want %+v", i, items[i], followItems[i])
		}
	}
	if items[header-1].Kind != Gap || items[header-1].Pad {
		t.Fatalf("row above the header = %+v, want the plain shelf gap", items[header-1])
	}
	if items[tree].Kind != Gap || !items[tree].Pad {
		t.Fatalf("row %d = %+v, want the first padding gap", tree, items[tree])
	}
	if got := len(items) - len(followItems); got != snap.Rows-2-len(followItems) {
		t.Fatalf("padding added %d rows, want %d", got, snap.Rows-2-len(followItems))
	}
	// The shelf header paints on the screen row its index names.
	rows := railRows(t, snap, theme.GlyphUnicode)
	if !strings.Contains(rows[header], "shelf") {
		t.Fatalf("row %d = %q, want the shelf header there", header, rows[header])
	}
	for i, it := range items {
		if it.Kind != Shelf {
			continue
		}
		if rows[i] == "" || !strings.Contains(rows[i], it.Text) {
			t.Fatalf("shelf member row %d = %q, want %q", i, rows[i], it.Text)
		}
	}
	// Scrolled out, the offset is zero: the padded list ends on the screen.
	if got := ClampOffset(snap, 5); got != 0 {
		t.Fatalf("ClampOffset on the padded list = %d, want 0", got)
	}
	// A folded shelf is shorter, so it pads more and still ends on Rows-3.
	folded := shelfSnap(layout.DefaultRail)
	folded.ShelfBottom = true
	folded.ShelfFolded = true
	foldedItems := RailItems(folded)
	if len(foldedItems) != folded.Rows-2 {
		t.Fatalf("folded padded rows = %d, want %d", len(foldedItems), folded.Rows-2)
	}
	if foldedItems[len(foldedItems)-1].Kind != ShelfHeader {
		t.Fatalf("folded padded last row = %+v, want the header", foldedItems[len(foldedItems)-1])
	}
}

// TestRailShelfBottomShortScreen is bottom mode on a screen too short for the
// tree plus the shelf: nothing is padded and the shelf follows the list.
func TestRailShelfBottomShortScreen(t *testing.T) {
	t.Setenv("DM_NERD", "0")
	follow := shelfSnap(layout.DefaultRail)
	follow.ShelfBottom = false
	want := RailItems(follow)

	snap := shelfSnap(layout.DefaultRail)
	snap.ShelfBottom = true
	snap.Rows = len(want) + 1 // one row short of the list plus the control row
	got := RailItems(snap)
	if len(got) != len(want) {
		t.Fatalf("short screen rows = %d, want the follow list's %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Kind != want[i].Kind {
			t.Fatalf("row %d = %d, want %d", i, got[i].Kind, want[i].Kind)
		}
	}
	header := railRowIndexOf(got, ShelfHeader, "shelf")
	if header < 0 || got[header-1].Kind != Gap {
		t.Fatalf("the short screen lost its shelf gap: %+v", got)
	}
	// The offset still points at the tree: the list overflows and scrolls.
	if max := ClampOffset(snap, len(got)); max != 1 {
		t.Fatalf("ClampOffset on the short screen = %d, want 1", max)
	}
	first := got[ClampOffset(snap, len(got))]
	if first.Kind != Window {
		t.Fatalf("the last scroll page starts at %+v, want a tree row", first)
	}
}

// TestRailShelfPaddingGapsBare holds the padding gaps to nothing: no project,
// no accent, no click, no hover and no drop.
func TestRailShelfPaddingGapsBare(t *testing.T) {
	t.Setenv("DM_NERD", "0")
	th := theme.DefaultTheme()
	snap := shelfSnap(layout.DefaultRail)
	snap.ShelfBottom = true
	items := RailItems(snap)
	header := railRowIndexOf(items, ShelfHeader, "shelf")
	// The shelf gap sits right above the header; the padding is the run of
	// padding gaps above it.
	if items[header-1].Kind != Gap || items[header-1].Pad {
		t.Fatalf("row above the shelf header = %+v, want the plain shelf gap", items[header-1])
	}
	padAt := -1
	for i, it := range items {
		if it.Pad {
			padAt = i
			break
		}
	}
	if padAt < 0 || padAt >= header-1 {
		t.Fatalf("the padded rail has no padding gap: %+v", items)
	}
	for i := padAt; i < header-1; i++ {
		it := items[i]
		if it.Kind != Gap {
			t.Fatalf("padding row %d = %+v, want a gap", i, it)
		}
		if it.Project != "" || it.ProjectAccent != 0 {
			t.Fatalf("padding row %d carries a project: %+v", i, it)
		}
	}
	// No click: every hit test refuses the padding row.
	y := padAt
	if _, ok := RailItemAt(snap, 4, y, 0); ok {
		it, _ := RailItemAt(snap, 4, y, 0)
		if it.Kind != Gap {
			t.Fatalf("RailItemAt on the padding row = %+v, want the gap", it)
		}
	}
	if got := RailPaneAt(snap, 4, y, 0); got != "" {
		t.Fatalf("RailPaneAt on a padding row = %q", got)
	}
	if got := RailShelfAt(snap, 8, y, 0); got != "" {
		t.Fatalf("RailShelfAt on a padding row = %q", got)
	}
	if got := RailWindowAt(snap, 4, y, 0); got != "" {
		t.Fatalf("RailWindowAt on a padding row = %q", got)
	}
	if got := RailWorkspaceAt(snap, 4, y, 0); got != "" {
		t.Fatalf("RailWorkspaceAt on a padding row = %q", got)
	}
	if got := RailFoldAt(snap, 1, y, 0); got != "" {
		t.Fatalf("RailFoldAt on a padding row = %q", got)
	}
	if got := RailGitMarkAt(snap, snap.Rail-4, y, 0); got != "" {
		t.Fatalf("RailGitMarkAt on a padding row = %q", got)
	}
	if RailShelfHeaderAt(snap, 6, y, 0) {
		t.Fatal("RailShelfHeaderAt answered a padding row")
	}
	if _, ok := RailShelfGroupAt(snap, 6, y, 0); ok {
		t.Fatal("RailShelfGroupAt answered a padding row")
	}
	// No hover: the padding row is not on the hover fill and holds no accent.
	var plain bytes.Buffer
	DrawRail(&plain, th, snap, theme.GlyphUnicode, Paint{Hover: -1})
	var hovered bytes.Buffer
	DrawRail(&hovered, th, snap, theme.GlyphUnicode, Paint{Hover: y})
	if hovered.String() != plain.String() {
		t.Fatal("hovering a padding row changed the paint")
	}
	// No drop: a drop boundary on a padding row paints no insertion line.
	var dropped bytes.Buffer
	DrawRail(&dropped, th, snap, theme.GlyphUnicode, Paint{Hover: -1, Drop: &Drop{Row: y, Accent: 2}})
	if dropped.String() != plain.String() {
		t.Fatal("a drop on a padding row changed the paint")
	}
	// The bar column of a padding row stays blank: no project accent. Only
	// the grip glyph, which owns its own column, may paint on a gap row.
	rows := railRows(t, snap, theme.GlyphUnicode)
	grip := string(th.Glyphs.Grip)
	for i := padAt; i < header; i++ {
		if got := strings.TrimRight(rows[i], " "+grip); got != "" {
			t.Fatalf("padding row %d paints %q, want a blank row", i, rows[i])
		}
	}
}

// TestRailShelfPaddingKeepsDropRows holds the tree's item rows fixed when
// padding is added, so a drag's drop index still names the row it did.
func TestRailShelfPaddingKeepsDropRows(t *testing.T) {
	t.Setenv("DM_NERD", "0")
	follow := shelfSnap(layout.DefaultRail)
	want := RailItems(follow)
	snap := shelfSnap(layout.DefaultRail)
	snap.ShelfBottom = true
	got := RailItems(snap)
	// Every tree row keeps its index, so the drag's row arithmetic is the
	// same in both modes. The tree runs up to the shelf gap, and no gap before
	// that point is padding.
	tree := 0
	for tree < len(want) && want[tree].Kind != ShelfHeader {
		tree++
	}
	tree-- // the shelf gap is the last row before the header
	if tree <= 0 || want[tree].Kind != Gap {
		t.Fatalf("the follow list has no shelf gap: %+v", want)
	}
	for i := 0; i < tree; i++ {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Fatalf("row %d = %+v, want the follow row %+v", i, got[i], want[i])
		}
	}
	if len(got) <= tree {
		t.Fatalf("the padded list is shorter than its tree: %d", len(got))
	}
	// A drop boundary names the same tree row in both modes.
	for i := 0; i < tree; i++ {
		if i > 0 && got[i].Kind == Window {
			if got[i].Window != want[i].Window {
				t.Fatalf("drop row %d = %q, want %q", i, got[i].Window, want[i].Window)
			}
		}
	}
}

// TestRailShelfBottomDrawnRows draws the bottom-mode rail and reads the shelf
// section back from the cells.
func TestRailShelfBottomDrawnRows(t *testing.T) {
	t.Setenv("DM_NERD", "0")
	snap := shelfSnap(layout.DefaultRail)
	snap.ShelfBottom = true
	items := RailItems(snap)
	th := theme.DefaultTheme()
	rows := railRows(t, snap, theme.GlyphUnicode)
	header := railRowIndexOf(items, ShelfHeader, "shelf")
	if strings.TrimSpace(rows[header]) == "" {
		t.Fatalf("the shelf header paints no ink at row %d", header)
	}
	// The control row stays clear of the padded list.
	if strings.Contains(rows[snap.Rows-2], "shelf") {
		t.Fatalf("the shelf painted on the control row: %q", rows[snap.Rows-2])
	}
	// A gap row paints nothing but the grip glyph, which owns its own column.
	grip := string(th.Glyphs.Grip)
	for y, it := range items {
		if it.Kind != Gap {
			continue
		}
		if got := strings.TrimRight(rows[y], " "+grip); got != "" {
			t.Fatalf("gap row %d paints %q", y, rows[y])
		}
	}
	// The whole frame reads as rows for the report.
	for y, row := range rows {
		_ = fmt.Sprintf("%d|%s", y, row)
	}
}

// TestRailShelfBottomClicks proves the hit tests in bottom mode: a shelf member
// row answers RailShelfAt with its pane, a workspace row answers
// RailWorkspaceAt with its workspace, and a padding gap refuses every row test.
func TestRailShelfBottomClicks(t *testing.T) {
	t.Setenv("DM_NERD", "0")
	snap := shelfSnap(layout.DefaultRail)
	snap.ShelfBottom = true
	items := RailItems(snap)

	// The shelf member row answers its own pane, and no live pane row takes it.
	shelfAt := -1
	for i, it := range items {
		if it.Kind == Shelf {
			shelfAt = i
			break
		}
	}
	if shelfAt < 0 {
		t.Fatalf("the padded rail has no shelf member row: %+v", items)
	}
	wantPane := items[shelfAt].Pane
	if got := RailShelfAt(snap, 10, shelfAt, 0); got != wantPane {
		t.Fatalf("RailShelfAt on the member row = %q, want %q", got, wantPane)
	}
	if got := RailPaneAt(snap, 10, shelfAt, 0); got != "" {
		t.Fatalf("RailPaneAt answered a shelf member row with %q", got)
	}

	// The workspace row answers its own workspace.
	wsAt := -1
	for i, it := range items {
		if it.Kind == Workspace {
			wsAt = i
			break
		}
	}
	if wsAt < 0 {
		t.Fatalf("the padded rail has no workspace row: %+v", items)
	}
	wantWS := items[wsAt].Workspace
	if got := RailWorkspaceAt(snap, 4, wsAt, 0); got != wantWS {
		t.Fatalf("RailWorkspaceAt on the workspace row = %q, want %q", got, wantWS)
	}
	if got := RailWindowAt(snap, 4, wsAt, 0); got != "" {
		t.Fatalf("RailWindowAt answered a workspace row with %q", got)
	}

	// A padding gap answers nothing at any column, and its item is the gap.
	padAt := -1
	for i, it := range items {
		if it.Pad {
			padAt = i
			break
		}
	}
	if padAt < 0 {
		t.Fatalf("the padded rail has no padding gap: %+v", items)
	}
	for _, x := range []int{0, 1, 4, 10, snap.Rail - 1} {
		if got := RailPaneAt(snap, x, padAt, 0); got != "" {
			t.Fatalf("RailPaneAt(%d,%d) = %q on a padding row", x, padAt, got)
		}
		if got := RailShelfAt(snap, x, padAt, 0); got != "" {
			t.Fatalf("RailShelfAt(%d,%d) = %q on a padding row", x, padAt, got)
		}
		if got := RailWorkspaceAt(snap, x, padAt, 0); got != "" {
			t.Fatalf("RailWorkspaceAt(%d,%d) = %q on a padding row", x, padAt, got)
		}
		if got := RailWindowAt(snap, x, padAt, 0); got != "" {
			t.Fatalf("RailWindowAt(%d,%d) = %q on a padding row", x, padAt, got)
		}
		if got := RailFoldAt(snap, x, padAt, 0); got != "" {
			t.Fatalf("RailFoldAt(%d,%d) = %q on a padding row", x, padAt, got)
		}
	}
	// The row itself still resolves as a gap item, and the hover rule in the
	// client skips it because the kind is Gap.
	if it, ok := RailItemAt(snap, 10, padAt, 0); !ok || it.Kind != Gap || !it.Pad {
		t.Fatalf("RailItemAt on the padding row = %+v, %v, want the padding gap", it, ok)
	}
}
