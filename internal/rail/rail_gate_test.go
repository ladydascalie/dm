package rail

// The gate badge: a pane that reported a kind on OSC 7501 carries it, so a pane
// that will ask before every tool call says so from outside its own box.

import (
	"strings"
	"testing"

	"dm/internal/cells"
	"dm/internal/layout"
	"dm/internal/theme"
	"dm/internal/wire"
)

// TestRailGateBadge: RailItems marks the kind-bearing pane and no other, RailRow
// puts the badge on the right edge beside the state, and the drawn rail carries
// it. The glyph is the flag, not the ask badge's question mark.
func TestRailGateBadge(t *testing.T) {
	t.Setenv("DM_NERD", "0")
	snap := railRowSnap(layout.DefaultRail)
	snap.All[0].Kind = "gate"
	items := RailItems(snap)
	marked := railRowFind(t, items, Pane, "pi")
	if !marked.Gate {
		t.Fatal("the pane with a kind carries no gate badge")
	}
	for _, it := range items {
		if it.Kind == Pane && it.Pane != "w1p1" && it.Gate {
			t.Fatalf("pane %q carries a gate badge with no kind on it", it.Pane)
		}
	}
	th := theme.DefaultTheme()
	_, right, _ := RailRow(th, marked, layout.DefaultRail, false, theme.GlyphUnicode)
	if got := strings.Join(railSegTexts(right), ""); !strings.Contains(got, GateMark(theme.GlyphUnicode)) {
		t.Fatalf("the gate badge is not on the row: %+v", right)
	}
	if got := strings.Join(railSegTexts(right), ""); strings.Contains(got, "?") {
		t.Fatalf("the gate badge read as the ask badge: %+v", right)
	}
	state, _ := RailGlyph(th, "working", theme.GlyphUnicode)
	if len(right) == 0 || right[len(right)-1].Text != state {
		t.Fatalf("the state is not at the margin beside the badge: %+v", right)
	}
	row := -1
	for i, it := range items {
		if it.Kind == Pane && it.Pane == "w1p1" {
			row = i
		}
	}
	if row < 0 {
		t.Fatal("the pane row is missing")
	}
	painted := railRows(t, snap, theme.GlyphUnicode)
	if !strings.Contains(painted[row], GateMark(theme.GlyphUnicode)) {
		t.Fatalf("row %d = %q, want the gate badge", row, painted[row])
	}
}

// TestRailGateBadgeNoKind: a snapshot with no kind paints no gate badge, so the
// rail is the picture it always was.
func TestRailGateBadgeNoKind(t *testing.T) {
	t.Setenv("DM_NERD", "0")
	snap := railRowSnap(layout.DefaultRail)
	for _, it := range RailItems(snap) {
		if it.Gate {
			t.Fatalf("pane %q carries a gate badge with no kind reported", it.Pane)
		}
	}
	for _, row := range railRows(t, snap, theme.GlyphUnicode) {
		if strings.Contains(row, GateMark(theme.GlyphUnicode)) {
			t.Fatalf("row %q carries a gate badge with no kind reported", row)
		}
	}
}

// TestRailGateAndAskBadgesCoexist: a pane that both lists an ask and reported a
// kind paints both badges, side by side with the state still at the margin, so
// neither badge hides the other.
func TestRailGateAndAskBadgesCoexist(t *testing.T) {
	t.Setenv("DM_NERD", "0")
	snap := railRowSnap(layout.DefaultRail)
	snap.All[0].Kind = "gate"
	snap.Ask = []wire.Ask{{ID: "ask1", Pane: "w1p1", ToolCallID: "tc1"}}
	th := theme.DefaultTheme()
	item := railRowFind(t, RailItems(snap), Pane, "pi")
	if !item.Gate || !item.Ask {
		t.Fatalf("pane row = %+v, want both a gate and an ask badge", item)
	}
	_, right, _ := RailRow(th, item, layout.DefaultRail, false, theme.GlyphUnicode)
	got := strings.Join(railSegTexts(right), "")
	if !strings.Contains(got, GateMark(theme.GlyphUnicode)) || !strings.Contains(got, "?") {
		t.Fatalf("the row carries only one badge: %+v", right)
	}
	state, _ := RailGlyph(th, "working", theme.GlyphUnicode)
	if right[len(right)-1].Text != state {
		t.Fatalf("the state is not at the margin beside both badges: %+v", right)
	}
}

// TestGateMarkIsOneCell proves the gate badge is one cell in every glyph set, so
// a row that carries it keeps its width, and that it never equals the ask badge.
func TestGateMarkIsOneCell(t *testing.T) {
	for _, set := range []theme.GlyphSet{theme.GlyphASCII, theme.GlyphUnicode, theme.GlyphNerd} {
		g := GateMark(set)
		if n := cells.Cells(g); n != 1 {
			t.Fatalf("GateMark(%v) = %q, %d cells, want 1", set, g, n)
		}
		if g == "?" {
			t.Fatalf("GateMark(%v) is the ask badge", set)
		}
	}
}
