package client

import (
	"bytes"
	"strings"
	"testing"

	"dm/internal/layout"
	"dm/internal/theme"
	"dm/internal/vt"
	"dm/internal/wire"
)

// scrollViewportSnap is the five pane window TestScrollViewport drives, built
// the way the server sends it: two columns of stacked panes, one strip column
// per leaf when the scroll flag is on, the split tree when it is off.
func scrollViewportSnap(cols, rows, rail int, scroll bool, share int) *wire.Snapshot {
	ids := []string{"w1p1", "w1p2", "w1p3", "w1p4", "w1p5"}
	root := &layout.Node{Dir: "row", Sizes: []float64{0.5, 0.5}, Kids: []*layout.Node{
		{Dir: "col", Sizes: []float64{1, 1, 1}, Kids: []*layout.Node{{Pane: ids[0]}, {Pane: ids[2]}, {Pane: ids[4]}}},
		{Dir: "col", Sizes: []float64{1, 1}, Kids: []*layout.Node{{Pane: ids[1]}, {Pane: ids[3]}}},
	}}
	area := layout.PaneAreaForWithTabBar(cols, rows, rail)
	snap := &wire.Snapshot{
		Session: "x", Workspace: "main",
		Windows: []wire.WindowInfo{{ID: "w1", Name: "one", Scroll: scroll}},
		Cols:    cols, Rows: rows, Rail: rail, Root: root, Focus: ids[0], Scroll: scroll,
	}
	rects := map[string]layout.Rect{}
	if scroll {
		s := layout.NewStrip(ids, area.W, share)
		layout.StripRects(s, area, s.Gap, 0, rects)
	} else {
		layout.Layout(root, area, 0, rects)
	}
	for _, id := range ids {
		snap.Panes = append(snap.Panes, wire.PaneInfo{ID: id, Rect: rects[id]})
	}
	snap.All = []wire.AllPane{{ID: ids[0], Name: "alpha", Workspace: "s1", WorkspaceName: "main",
		Window: "w1", WindowName: "one", Focus: true, WorkspaceActive: true, WindowActive: true,
		WindowUnfolded: true, WorkspaceUnfolded: true}}
	return snap
}

// TestLeavingScrollModeAgreesOnEveryWidth pins the brief's check: after scroll
// mode turns off, every pane's drawn rect, its VT grid and the size the pane
// state carries must agree, so no pane is painted at a width other than the
// one its grid was wrapped at. Both share shapes are covered: the default full
// view, where a column is wider than a tree leaf, and the 50 percent two column
// shape the recorded failure came from.
func TestLeavingScrollModeAgreesOnEveryWidth(t *testing.T) {
	for _, share := range []int{100, 50} {
		ids := []string{"w1p1", "w1p2", "w1p3", "w1p4", "w1p5"}
		scroll := scrollViewportSnap(100, 30, 33, true, share)
		out := &bytes.Buffer{}
		tu := &tui{vts: map[string]*vt.Term{}, out: out, glyphs: theme.GlyphNerd}
		tu.apply(wire.Msg{Type: "snapshot", Snap: scroll})
		// Each pane holds its marker wrapped at the width it is drawn at in
		// scroll mode, the way the pane daemon wrapped it.
		for i, p := range scroll.Panes {
			term := vt.NewTerm(p.Rect.W, p.Rect.H)
			term.Write([]byte("\x1b[?25l\x1b[1;1Hecho COL-" + string(rune('1'+i)) +
				"\r\n==> zconf has uncommitted changes\r\nCOL-" + string(rune('1'+i))))
			term.Flush()
			tu.vts[p.ID] = term
		}
		tu.draw()

		// Leave scroll mode: the server sends the tree rects.
		tiled := scrollViewportSnap(100, 30, 33, false, share)
		tu.apply(wire.Msg{Type: "snapshot", Snap: tiled})
		tu.draw()

		for _, p := range tu.snap.Panes {
			term := tu.vts[p.ID]
			if term == nil {
				t.Fatalf("share %d: pane %s has no VT", share, p.ID)
			}
			gc, gr := term.Grid().Size()
			if gc != p.Rect.W || gr != p.Rect.H {
				t.Errorf("share %d: pane %s drawn rect %dx%d, VT grid %dx%d: the grid disagrees with the rect",
					share, p.ID, p.Rect.W, p.Rect.H, gc, gr)
			}
		}
		// The picture the client paints must match a client that only ever saw
		// the tiled snapshot: a rewrap leaves the same rows behind as a fresh
		// join, so no marker loses a glyph.
		screen := vt.NewTerm(100, 30)
		screen.Write(out.Bytes())
		screen.Flush()
		fresh := &bytes.Buffer{}
		freshTUI := &tui{vts: map[string]*vt.Term{}, out: fresh, glyphs: theme.GlyphNerd}
		freshTUI.apply(wire.Msg{Type: "snapshot", Snap: scrollViewportSnap(100, 30, 33, false, share)})
		for i, p := range freshTUI.snap.Panes {
			term := vt.NewTerm(p.Rect.W, p.Rect.H)
			term.Write([]byte("\x1b[?25l\x1b[1;1Hecho COL-" + string(rune('1'+i)) +
				"\r\n==> zconf has uncommitted changes\r\nCOL-" + string(rune('1'+i))))
			term.Flush()
			freshTUI.vts[p.ID] = term
		}
		freshTUI.draw()
		ref := vt.NewTerm(100, 30)
		ref.Write(fresh.Bytes())
		ref.Flush()
		for y := 1; y <= 27; y++ {
			if got, want := screen.Grid().Text(y), ref.Grid().Text(y); got != want {
				t.Errorf("share %d: row %02d after leaving scroll mode\n got |%s|\nwant |%s|", share, y, got, want)
				break
			}
		}
		for n := 1; n <= len(ids); n++ {
			mark := "COL-" + string(rune('0'+n))
			found := false
			for y := 1; y <= 27; y++ {
				row := screen.Grid().Text(y)
				if strings.Contains(row, mark) {
					found = true
				}
				bad := "OL-" + string(rune('0'+n))
				if i := strings.Index(row, bad); i >= 0 && (i == 0 || row[i-1] != 'C') {
					t.Errorf("share %d: row %02d reads %s for %s", share, y, bad, mark)
				}
			}
			if !found {
				t.Errorf("share %d: %s is not on screen after leaving scroll mode", share, mark)
			}
		}
	}
}

// TestResizeTermMatchesThePaneDaemon pins the one rule resizeTerm now follows:
// a width change rewraps the primary screen the way the pane daemon's resize
// does, so the client's grid and the pane's grid keep the same rows. Before
// this, the client chopped at the new width while the pane rewrapped, and the
// two disagree about every wrapped row.
func TestResizeTermMatchesThePaneDaemon(t *testing.T) {
	body := []byte("\x1b[?25l\x1b[1;1H==> zconf has uncommitted changes\r\n\r\nCOL-2")
	for _, tc := range []struct {
		name      string
		from, to  int
		wantEqual bool
	}{
		{"a scroll column to a wider tree leaf", 31, 32, true},
		{"a tree leaf back to a scroll column", 32, 31, true},
		{"the full view column to a tree leaf", 65, 32, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			daemon := vt.NewTerm(tc.from, 12)
			daemon.Write(body)
			daemon.Flush()
			if !daemon.Grid().Rewrap(tc.to, 12) {
				t.Skip("the fixture's grid cannot rewrap")
			}
			clientTerm := vt.NewTerm(tc.from, 12)
			clientTerm.Write(body)
			clientTerm.Flush()
			resizeTerm(clientTerm, tc.to, 12)
			for y := 0; y < 6; y++ {
				d, c := daemon.Grid().Text(y), clientTerm.Grid().Text(y)
				if (d == c) != tc.wantEqual {
					t.Errorf("row %02d: pane daemon |%q|, client |%q|", y, d, c)
				}
			}
		})
	}
	// A rows-only change is still a plain resize, and a full screen scroll
	// region still moves with the grid.
	term := vt.NewTerm(31, 12)
	term.Write(body)
	term.Flush()
	resizeTerm(term, 31, 8)
	if c, r := term.Grid().Size(); c != 31 || r != 8 {
		t.Fatalf("a rows-only resize gave %dx%d, want 31x8", c, r)
	}
	if reg := term.Grid().ScrollRegion(); reg.Bottom != 7 {
		t.Fatalf("scroll region bottom = %d, want the new height 7", reg.Bottom)
	}
}
