package server

import (
	"encoding/json"
	"os"
	"testing"

	"dm/internal/layout"
	"dm/internal/session"
	"dm/internal/wire"
)

// scrollReply reads the scroll flag out of a scroll-layout reply.
func scrollReply(t *testing.T, m wire.Msg) bool {
	t.Helper()
	if !m.OK {
		t.Fatalf("scroll-layout: %s", m.Error)
	}
	var rep struct {
		Scroll bool `json:"scroll"`
	}
	if err := json.Unmarshal(m.Res, &rep); err != nil {
		t.Fatalf("decode scroll-layout reply: %v", err)
	}
	return rep.Scroll
}

// TestScrollLayoutToggle pins the action: absent toggles, true and false set,
// the flag lands on the active window only, and the snapshot carries it.
func TestScrollLayoutToggle(t *testing.T) {
	t.Parallel()
	s, cl, conn, _, _ := rpcServer(t, "rpcscrolltoggle")

	// A second window must stay untouched by the toggle.
	s.mu.Lock()
	s.st.Workspaces[0].Windows = append(s.st.Workspaces[0].Windows,
		&session.Window{ID: "w2", Name: "two", Root: &layout.Node{Pane: "w2p1"}, Focus: "w2p1"})
	s.st.Panes["w2p1"] = &session.PaneState{}
	s.mu.Unlock()

	toggle := func(id int) bool {
		t.Helper()
		return scrollReply(t, rpcCall(t, s, cl, conn, wire.Msg{Type: "req", Action: "scroll-layout", ID: id}))
	}
	if !toggle(1) {
		t.Fatal("the first toggle left scroll off")
	}
	if snap := snapshot(s); !snap.Scroll {
		t.Fatal("the snapshot does not carry the active window's scroll")
	}
	if toggle(2) {
		t.Fatal("the second toggle left scroll on")
	}
	if snap := snapshot(s); snap.Scroll {
		t.Fatal("the snapshot still carries scroll after the toggle back off")
	}

	on := true
	if !scrollReply(t, rpcCall(t, s, cl, conn,
		wire.Msg{Type: "req", Action: "scroll-layout", On: &on, ID: 3})) {
		t.Fatal("an explicit true left scroll off")
	}
	// Setting true again is not a toggle: the flag stays on.
	if !scrollReply(t, rpcCall(t, s, cl, conn,
		wire.Msg{Type: "req", Action: "scroll-layout", On: &on, ID: 4})) {
		t.Fatal("a second explicit true turned scroll off")
	}
	s.mu.Lock()
	first := s.st.Workspaces[0].Windows[0].Scroll
	second := s.st.Workspaces[0].Windows[1].Scroll
	s.mu.Unlock()
	windows := snapshot(s).Windows
	if !first {
		t.Fatal("an explicit true left scroll off")
	}
	if second {
		t.Fatal("the toggle hit the non-active window")
	}
	if len(windows) < 2 || !windows[0].Scroll || windows[1].Scroll {
		t.Fatalf("window info scroll flags = %+v, want only the active window on", windows)
	}

	off := false
	if scrollReply(t, rpcCall(t, s, cl, conn,
		wire.Msg{Type: "req", Action: "scroll-layout", On: &off, ID: 5})) {
		t.Fatal("an explicit false left scroll on")
	}
	if snap := snapshot(s); snap.Scroll {
		t.Fatal("an explicit false left scroll on in the snapshot")
	}
}

// TestScrollLayoutPersistsAcrossRestart proves the toggle lands in the state
// file: a fresh load on the same files sees the flag on, and the wire shape
// round trips it.
func TestScrollLayoutPersistsAcrossRestart(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	st := session.NewStateAt(root, "scroll")
	w := st.ActiveWindow()
	a := w.NewPaneID()
	b := w.NewPaneID()
	w.Root = &layout.Node{Dir: "row", Kids: []*layout.Node{{Pane: a}, {Pane: b}}}
	w.Focus = a
	st.Panes[a] = &session.PaneState{}
	st.Panes[b] = &session.PaneState{}
	if err := os.MkdirAll(st.SessionDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	s := railServer(st)
	cl, conn := boxConn(t)

	if !scrollReply(t, rpcCall(t, s, cl, conn,
		wire.Msg{Type: "req", Action: "scroll-layout", ID: 1})) {
		t.Fatal("scroll-layout on: the flag stayed off")
	}

	got, err := session.LoadStateAt(root, "scroll")
	if err != nil {
		t.Fatal(err)
	}
	if !got.ActiveWindow().Scroll {
		t.Fatal("scroll did not survive a restart")
	}
	// An old state file has no scroll key, so the mode opens off.
	raw := []byte(`{"id":"w1","name":"one","root":{"pane":"w1p1"},"focus":"w1p1"}`)
	var old session.Window
	if err := json.Unmarshal(raw, &old); err != nil {
		t.Fatalf("an old window record no longer loads: %v", err)
	}
	if old.Scroll {
		t.Fatal("an old window record loaded with scroll on")
	}
}

// scrollFixture is a server whose active window holds panes in one window,
// with the state saved so a mutation can persist.
func scrollFixture(t *testing.T, name string, panes int, tree *layout.Node) (*server, []string) {
	t.Helper()
	st := session.NewStateAt(t.TempDir(), name)
	w := st.ActiveWindow()
	ids := make([]string, panes)
	for i := range ids {
		ids[i] = w.NewPaneID()
		st.Panes[ids[i]] = &session.PaneState{}
	}
	if tree == nil {
		kids := make([]*layout.Node, panes)
		for i, id := range ids {
			kids[i] = &layout.Node{Pane: id}
		}
		tree = &layout.Node{Dir: "row", Kids: kids}
	}
	w.Root = tree
	w.Focus = ids[0]
	if err := os.MkdirAll(st.SessionDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	s := railServer(st)
	t.Cleanup(s.stopReflow)
	return s, ids
}

// TestScrollModeRects pins the geometry a snapshot carries in scroll mode:
// every pane keeps a rect, the columns advance by width plus gap, and a column
// past the screen edge still has its rect with an X beyond cols.
func TestScrollModeRects(t *testing.T) {
	t.Parallel()
	s, ids := scrollFixture(t, "scrollrects", 5, nil)
	// A 100 column screen with no rail, so the arithmetic is easy to read.
	s.mu.Lock()
	s.cols, s.rows, s.st.Cols, s.st.Rows = 100, 30, 100, 30
	s.st.Rail, s.st.RailSet = 0, true
	s.st.ActiveWindow().Scroll = true
	rects := s.paneRectsLocked()
	area := layout.PaneAreaForWithTabBar(s.cols, s.rows, s.railLocked())
	s.mu.Unlock()

	if len(rects) != len(ids) {
		t.Fatalf("scroll mode dropped panes: %d rects for %d panes", len(rects), len(ids))
	}
	// The view is 100 wide and the default share is the whole view: a 100 cell
	// box, a 98 cell content rect, so one pane is on screen at a time.
	col := layout.ColWidth(area.W, s.cfg.ScrollSize())
	if col != area.W {
		t.Fatalf("ColWidth(%d, %d) = %d, want the whole view", area.W, s.cfg.ScrollSize(), col)
	}
	colX := area.X
	prevX := 0
	for i, id := range ids {
		r, ok := rects[id]
		if !ok {
			t.Fatalf("pane %s has no rect in scroll mode", id)
		}
		box := layout.BoxRect(r, 1)
		if box.X != colX {
			t.Fatalf("pane %d (%s) sits at column X %d, want %d", i, id, box.X, colX)
		}
		if box.W != col {
			t.Fatalf("pane %d (%s) column is %d wide, want %d", i, id, box.W, col)
		}
		if box.Y != area.Y || box.H != area.H {
			t.Fatalf("pane %d (%s) spans Y=%d H=%d, want the area's %d/%d", i, id, box.Y, box.H, area.Y, area.H)
		}
		if i > 0 && box.X != prevX+col+layout.StripGap {
			t.Fatalf("pane %d (%s) box X = %d, want the previous column plus the gap: %d",
				i, id, box.X, prevX+col+layout.StripGap)
		}
		prevX = box.X
		colX += col + layout.StripGap
	}
	// The second column starts past the first column plus the gap: one column
	// width plus the gap, so exactly one pane is on screen.
	if want := rects[ids[0]].X + col + layout.StripGap; rects[ids[1]].X != want {
		t.Fatalf("the second pane rect X = %d, want the first column plus the gap %d",
			rects[ids[1]].X, want)
	}
	// The last column hangs off the right edge of the screen and still has a
	// rect: the server sizes it, the client clips it. Each column is the whole
	// view wide at the default share, so only one is ever on screen.
	last := rects[ids[len(ids)-1]]
	if last.X <= s.cols {
		t.Fatalf("the last pane rect X = %d, want it past the screen edge at %d", last.X, s.cols)
	}
	if last.W <= 0 || last.H <= 0 {
		t.Fatalf("the off screen column has an empty rect %+v", last)
	}
	// The snapshot carries the flag and the same rects.
	snap := snapshot(s)
	if !snap.Scroll {
		t.Fatal("the snapshot does not carry scroll")
	}
	for _, p := range snap.Panes {
		if p.Rect != rects[p.ID] {
			t.Fatalf("snapshot pane %s rect %+v, want %+v", p.ID, p.Rect, rects[p.ID])
		}
	}
}

// TestScrollModeSinglePaneRects pins a one pane window in scroll mode. The pane
// still spans the view height and starts at the area's left edge, and a view
// no wider than the floor gives it the whole width, which is the one size the
// column rule and the tree agree at.
func TestScrollModeSinglePaneRects(t *testing.T) {
	t.Parallel()
	s, ids := scrollFixture(t, "scrollsingle", 1, nil)
	s.mu.Lock()
	s.cols, s.rows, s.st.Cols, s.st.Rows = 24, 30, 24, 30
	s.st.Rail, s.st.RailSet = 0, true
	scrollOn := s.paneRectsLocked()
	s.st.ActiveWindow().Scroll = true
	scroll := s.paneRectsLocked()
	s.st.ActiveWindow().Scroll = false
	tree := s.paneRectsLocked()
	s.mu.Unlock()
	if scrollOn[ids[0]] != tree[ids[0]] {
		t.Fatalf("scroll off gave %+v, want %+v", scrollOn[ids[0]], tree[ids[0]])
	}
	if scroll[ids[0]] != tree[ids[0]] {
		t.Fatalf("a 24 column view gave %+v in scroll mode, want the tree rect %+v",
			scroll[ids[0]], tree[ids[0]])
	}
	// A wider view at the default share: the column is the whole view, so a
	// single pane's rect is the tree rect exactly, every edge and the width.
	s.mu.Lock()
	s.cols, s.st.Cols = 80, 80
	s.st.ActiveWindow().Scroll = true
	wide := s.paneRectsLocked()
	s.st.ActiveWindow().Scroll = false
	wideTree := s.paneRectsLocked()
	area := layout.PaneAreaForWithTabBar(s.cols, s.rows, s.railLocked())
	s.mu.Unlock()
	a, b := wide[ids[0]], wideTree[ids[0]]
	if a != b {
		t.Fatalf("scroll mode at the default share gave %+v, want the tree rect %+v", a, b)
	}
	if a.W != layout.ColWidth(area.W, layout.DefaultColShare)-2 {
		t.Fatalf("the single pane's content width = %d, want its column's %d cells",
			a.W, layout.ColWidth(area.W, layout.DefaultColShare)-2)
	}
}

// TestScrollModeSyncSizesOffscreenColumn proves the sizing half: syncSizes
// reads paneRectsLocked, so a column that hangs off the screen is sized to its
// column width before anybody sees it and nothing reflows on arrival.
func TestScrollModeSyncSizesOffscreenColumn(t *testing.T) {
	t.Parallel()
	s, ids := scrollFixture(t, "scrollsizes", 5, nil)
	s.mu.Lock()
	s.cols, s.rows, s.st.Cols, s.st.Rows = 100, 30, 100, 30
	s.st.Rail, s.st.RailSet = 0, true
	s.st.ActiveWindow().Scroll = true
	rects := s.paneRectsLocked()
	s.mu.Unlock()

	s.syncSizes()

	s.mu.Lock()
	defer s.mu.Unlock()
	for i, id := range ids {
		ps := s.st.Panes[id]
		if ps == nil {
			t.Fatalf("pane %s has no state", id)
		}
		want := rects[id]
		if ps.Cols != want.W || ps.Rows != want.H {
			t.Fatalf("pane %d (%s) pty is %dx%d, want its column content rect %dx%d",
				i, id, ps.Cols, ps.Rows, want.W, want.H)
		}
		if ps.Cols != layout.ColWidth(100, layout.DefaultColShare)-2 {
			t.Fatalf("pane %d (%s) pty width = %d, want the column content width %d",
				i, id, ps.Cols, layout.ColWidth(100, layout.DefaultColShare)-2)
		}
	}
	last := rects[ids[len(ids)-1]]
	if last.X <= s.cols {
		t.Fatalf("the last column is on screen at X %d, so this proves nothing about an off screen column", last.X)
	}
	if ps := s.st.Panes[ids[len(ids)-1]]; ps.Cols <= 0 {
		t.Fatalf("the off screen column has no pty width: %+v", ps)
	}
}

// TestScrollModeFocusDir pins the focus rule over the strip: a stacked window
// has no right neighbour in the tree, but in scroll mode its panes are columns
// side by side, so focus-dir right reaches the next column and left from the
// first names the direction.
func TestScrollModeFocusDir(t *testing.T) {
	t.Parallel()
	s, ids := scrollFixture(t, "scrollfocus", 2, nil)
	a, b := ids[0], ids[1]
	// Stack the two panes: in the tree they sit one above the other.
	s.mu.Lock()
	s.st.ActiveWindow().Root = &layout.Node{Dir: "col", Kids: []*layout.Node{{Pane: a}, {Pane: b}}}
	s.st.ActiveWindow().Focus = a
	s.mu.Unlock()

	// The control: in the tree there is no neighbour to the right.
	if n, err := s.neighborOf(t, "right"); err == nil {
		t.Fatalf("tiled mode found a right neighbour %q, want none", n)
	}
	cl, conn := boxConn(t)
	if !scrollReply(t, rpcCall(t, s, cl, conn,
		wire.Msg{Type: "req", Action: "scroll-layout", ID: 1})) {
		t.Fatal("scroll-layout on: the flag stayed off")
	}
	if m := rpcCall(t, s, cl, conn, wire.Msg{Type: "req", Action: "focus-dir", Dir: "right", ID: 2}); !m.OK {
		t.Fatalf("focus-dir right in scroll mode: %s", m.Error)
	}
	s.mu.Lock()
	focus := s.st.ActiveWindow().Focus
	s.mu.Unlock()
	if focus != b {
		t.Fatalf("focus-dir right landed on %q, want the next column %q", focus, b)
	}
	// Left from the first column names the direction.
	if m := rpcCall(t, s, cl, conn, wire.Msg{Type: "req", Action: "focus", Target: a, ID: 3}); !m.OK {
		t.Fatalf("focus back: %s", m.Error)
	}
	wantErr(t, "focus-dir", "no pane left of", rpcCall(t, s, cl, conn,
		wire.Msg{Type: "req", Action: "focus-dir", Dir: "left", ID: 4}))
	// Up and down have no answer: every column spans the full height.
	for _, dir := range []string{"up", "down"} {
		wantErr(t, "focus-dir", "no pane "+dir+" of", rpcCall(t, s, cl, conn,
			wire.Msg{Type: "req", Action: "focus-dir", Dir: dir, ID: 5}))
	}
}

// neighborOf resolves the active neighbour the way focus-dir does, without a
// request.
func (s *server) neighborOf(t *testing.T, dir string) (string, error) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeNeighbor(dir)
}
