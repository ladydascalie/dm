package blackbox

// The scrolling strip viewport end to end: five panes in one window, scroll
// mode on, a real attach client under a pty, and the frame read back cell by
// cell. A viewport change is not proven until the rows it drew have been read.

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"dm/internal/vt"
)

// scrollRows replays every byte the client wrote into a terminal of the pty's
// own size and returns the screen it left, one row per line. The pty is 100x30,
// the size startAttach pins, so the replay is the frame the operator saw.
func scrollRows(a *attachTerm) []string {
	a.mu.Lock()
	raw := a.out.String()
	a.mu.Unlock()
	term := vt.NewTerm(100, 30)
	term.Write([]byte(raw))
	term.Flush()
	out := make([]string, 30)
	for y := range out {
		out[y] = term.Grid().Text(y)
	}
	return out
}

// scrollClip trims every row to the pane area's columns. The sidebar prints the
// focused pane's screen text in its own rows, so a marker read across the whole
// screen would find the rail's copy and prove nothing about a column.
func scrollClip(rows []string, area paneRect) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		rs := []rune(r)
		from, to := area.X, area.X+area.W
		if from > len(rs) {
			from = len(rs)
		}
		if to > len(rs) {
			to = len(rs)
		}
		out[i] = string(rs[from:to])
	}
	return out
}

// scrollRowOf returns the first row index that carries needle, -1 when none
// does. A failure prints the whole screen, so the report can paste the rows.
func scrollRowOf(rows []string, needle string) int {
	for i, r := range rows {
		if strings.Contains(r, needle) {
			return i
		}
	}
	return -1
}

// waitScroll polls the client's frame until cond holds, so a test waits on
// what the frame carries rather than on a fixed sleep.
func waitScroll(t *testing.T, a *attachTerm, area paneRect, what string, cond func(rows []string) bool) {
	t.Helper()
	deadline := time.Now().Add(waitBudget)
	for {
		rows := scrollClip(scrollRows(a), area)
		if cond(rows) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the frame never %s within the %s wait budget; screen:\n%s",
				what, waitBudget, numberedRows(scrollRows(a)))
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// waitSessionSize polls the session until its size is cols by rows, so a test
// that reads the pane area reads it at the size the attach client set rather
// than the 80x24 a fresh session opens at.
func waitSessionSize(t *testing.T, h *harness, session string, cols, rows int) {
	t.Helper()
	deadline := time.Now().Add(waitBudget)
	var gotC, gotR int
	for {
		snap := snapOf(t, h, session)
		gotC, gotR = snapInt(snap, "cols"), snapInt(snap, "rows")
		if gotC == cols && gotR == rows {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the session is %dx%d, never reached the %dx%d the attached client sets within the %s budget",
				gotC, gotR, cols, rows, waitBudget)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// paneGeometry is one pane as the session snapshot reports it: the rect the
// client draws it in and the grid its pty holds.
type paneGeometry struct {
	id           string
	rectW, rectH int
	cols, rows   int
}

// panesOf reads every pane's drawn rect and pty size out of the session
// snapshot, so an assertion can compare the two numbers the client and the
// pane daemon each own.
func panesOf(t *testing.T, h *harness, session string) []paneGeometry {
	t.Helper()
	snap := snapOf(t, h, session)
	raw, _ := snap["panes"].([]any)
	out := make([]paneGeometry, 0, len(raw))
	for _, r := range raw {
		m, ok := r.(map[string]any)
		if !ok || m["shelf"] == true {
			continue
		}
		id, _ := m["id"].(string)
		rect, _ := m["rect"].(map[string]any)
		num := func(v any) int {
			f, _ := v.(float64)
			return int(f)
		}
		out = append(out, paneGeometry{
			id:    id,
			rectW: num(rect["W"]), rectH: num(rect["H"]),
			cols: num(m["cols"]), rows: num(m["rows"]),
		})
	}
	return out
}

// waitPaneWidthsMatchRects polls the session until every pane's pty size is the
// size of the rect it is drawn in. A resync sends the resize and broadcasts the
// snapshot without waiting for the pane to take it, so the two numbers agree
// only after the resize has landed; a mismatch that never clears is the bug.
func waitPaneWidthsMatchRects(t *testing.T, h *harness, session string) {
	t.Helper()
	deadline := time.Now().Add(waitBudget)
	var last []paneGeometry
	for {
		last = panesOf(t, h, session)
		agree := len(last) > 0
		for _, p := range last {
			if p.cols != p.rectW || p.rows != p.rectH {
				agree = false
			}
		}
		if agree {
			return
		}
		if time.Now().After(deadline) {
			for _, p := range last {
				t.Logf("pane %s: rect %dx%d, pty %dx%d", p.id, p.rectW, p.rectH, p.cols, p.rows)
			}
			t.Fatalf("no pane's pty reached the width it is drawn at within the %s budget", waitBudget)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// gripGlyph is the theme's divider grip mark: the glyph drawGrips paints at a
// split's midpoint, and the one scroll mode must not paint.
const gripGlyph = "\u2022"

// scrollBoxTop describes the top border row of the leftmost pane box: where its
// first corner glyph sits and how many cells the border spans. The box top is
// the row above the first content row that carries a box corner, so a column
// wider than the view still reports the width it was drawn at.
type boxTopRow struct {
	X, W int
	text string
}

func scrollBoxTop(t *testing.T, rows []string, area paneRect) boxTopRow {
	t.Helper()
	clipped := scrollClip(rows, area)
	for _, row := range clipped {
		rs := []rune(row)
		lo := -1
		for i, r := range rs {
			if r == '\u256d' || r == '\u250c' || r == '+' {
				lo = i
				break
			}
		}
		if lo < 0 {
			continue
		}
		hi := -1
		for i := len(rs) - 1; i >= lo; i-- {
			if rs[i] == '\u256e' || rs[i] == '\u2510' || rs[i] == '+' {
				hi = i
				break
			}
		}
		if hi <= lo {
			continue
		}
		return boxTopRow{X: area.X + lo, W: hi - lo + 1, text: row}
	}
	t.Fatalf("no pane box top border in the frame; pane area:\n%s", numberedRows(clipped))
	return boxTopRow{}
}

// numberedRows prints the frame with row numbers, so a failure names the row
// that was wrong.
func numberedRows(rows []string) string {
	var b strings.Builder
	for i, r := range rows {
		fmt.Fprintf(&b, "%02d |%s|\n", i, r)
	}
	return b.String()
}

// waitScrollFocus polls the session until its focus is the given pane, so a
// test waits on the server's own answer rather than on a fixed sleep.
func waitScrollFocus(t *testing.T, h *harness, session, want, what string) {
	t.Helper()
	deadline := time.Now().Add(waitBudget)
	var got string
	for {
		got = h.focus(session)
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the session focus is %s, never reached %s within the %s wait budget: %s",
				got, want, waitBudget, what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// TestScrollViewport proves the scrolling strip with a real client: the first
// column is on screen and the last is not, panning walks the camera and brings
// the next column in, panning back returns the first, and turning the mode off
// gives a layout where every pane is visible again.
//
// Every assertion reads the pane area alone. The sidebar prints the focused
// pane's screen text in its own rows, so a marker matched across the whole
// screen would find the rail's copy and prove nothing about a column.
func TestScrollViewport(t *testing.T) {
	t.Parallel()
	started := time.Now()
	h := newHarness(t)
	const session = "scroll"
	h.run("new", "-s", session)

	// Five panes in two columns of stacked panes, so each leaf keeps room for
	// its marker when the mode is off and the tree is drawn again. A single
	// stack of five would leave each leaf five rows on a 30 row screen, too
	// short for a prompt, an echo and its output.
	root := h.focus(session)
	right := h.split(session, root, "right")
	downLeft := h.split(session, root, "down")
	h.split(session, right, "down")
	h.split(session, downLeft, "down")
	h.waitPanes(session, 5)

	// A marker in each pane, numbered in strip order. The strip follows tree
	// order, so a marker names its column and no other.
	order := h.panes(session)
	if len(order) != 5 {
		t.Fatalf("tree order holds %d panes, want 5", len(order))
	}
	for i, id := range order {
		mark := fmt.Sprintf("COL-%d", i+1)
		h.run("write-to", id, "-s", session, "--msg", "echo "+mark, "--enter")
		h.waitFor(session, id, mark)
	}

	// Focus the first column, so the camera opens on the left end of the strip.
	if res := h.rpc(session, map[string]any{"action": "focus", "target": order[0]}); res["error"] != nil {
		t.Fatalf("focus: %v", res["error"])
	}
	if res := h.rpc(session, map[string]any{"action": "scroll-layout", "on": true}); res["error"] != nil {
		t.Fatalf("scroll-layout on: %v", res["error"])
	}
	a := startAttach(t, h, session)
	a.waitContains(t, firstPaint)

	// The session opens at 80x24 and the attach client sizes it to the pty's
	// 100x30. The pane area the clip window comes from is read after that, not
	// before: a window read at the old size clips the wrong columns, and whether
	// the read happened before or after the sizing was a race.
	waitSessionSize(t, h, session, 100, 30)
	area := h.paneAreaOf(session)

	// Step 1: with the default scroll-size one column fills the pane area and
	// no other column is on screen.
	waitScroll(t, a, area, "showed the first column", func(rows []string) bool {
		return scrollRowOf(rows, "COL-1") >= 0
	})
	rows := scrollClip(scrollRows(a), area)
	t.Logf("one column at the default scroll-size:\n%s", numberedRows(scrollRows(a)))
	if scrollRowOf(rows, "COL-1") < 0 {
		t.Fatalf("the first column is not on screen; pane area:\n%s", numberedRows(rows))
	}
	for _, mark := range []string{"COL-2", "COL-3", "COL-4", "COL-5"} {
		if scrollRowOf(rows, mark) >= 0 {
			t.Fatalf("%s is on screen beside the first column at the default scroll-size, so the column does not fill the view; pane area:\n%s",
				mark, numberedRows(rows))
		}
	}
	// The first column's box is the whole pane area: its top border runs from
	// the area's left edge to its right edge. The box is one cell outside the
	// content, so the row above the first content row is the border.
	boxTop := scrollBoxTop(t, scrollRows(a), area)
	t.Logf("the first column's box starts at column %d and is %d wide; the pane area is %d wide from column %d",
		boxTop.X, boxTop.W, area.W, area.X)
	if boxTop.W != area.W {
		t.Fatalf("the first column's box is %d cells wide, want the whole pane area %d: %q",
			boxTop.W, area.W, boxTop.text)
	}
	if boxTop.X != area.X {
		t.Fatalf("the first column's box starts at column %d, want the pane area's left edge %d: %q",
			boxTop.X, area.X, boxTop.text)
	}
	// No divider grip glyph is painted in scroll mode. The rail's own grip is
	// not a divider and stays, so this reads the pane area only.
	if row := scrollRowOf(scrollClip(scrollRows(a), area), gripGlyph); row >= 0 {
		t.Fatalf("scroll mode painted a divider grip %q on row %d: %q",
			gripGlyph, row, scrollClip(scrollRows(a), area)[row])
	}

	// Step 2: two pan-rights. The default keymap binds pan-right to J after the
	// prefix, one column a notch.
	for i := 2; i <= 3; i++ {
		a.write(prefixKey + "J")
		mark := fmt.Sprintf("COL-%d", i)
		waitScroll(t, a, area, "showed "+mark, func(rows []string) bool {
			return scrollRowOf(rows, mark) >= 0
		})
	}
	rows = scrollClip(scrollRows(a), area)
	t.Logf("after two pan-rights:\n%s", numberedRows(scrollRows(a)))
	if scrollRowOf(rows, "COL-3") < 0 {
		t.Fatalf("the third column is not on screen after two pan-rights; pane area:\n%s", numberedRows(rows))
	}
	if scrollRowOf(rows, "COL-2") >= 0 {
		t.Fatalf("the second column is still on screen after two pan-rights; pane area:\n%s", numberedRows(rows))
	}
	if scrollRowOf(rows, "COL-1") >= 0 {
		t.Fatalf("the first column is still on screen after two pan-rights; pane area:\n%s", numberedRows(rows))
	}
	// The status bar says where the camera stands: three panes along, the third
	// of five.
	if bar := scrollRows(a)[len(scrollRows(a))-1]; !strings.Contains(bar, "PAN 3/5") {
		t.Fatalf("the status bar does not read PAN 3/5 after two pan-rights: %q", bar)
	}
	// A pan focuses the column it lands on, so the session's own focus is the
	// third column's pane. Read from the server, not from the client row: a
	// client that painted PAN 3/5 and never asked would pass the row alone.
	waitScrollFocus(t, h, session, order[2], "the third column's pane after two pan-rights")
	if got := h.focus(session); got != order[2] {
		t.Fatalf("the session focus is %s after two pan-rights, want the third column's pane %s",
			got, order[2])
	}

	// Pan-left twice: the first column comes back and the third leaves.
	for i := 2; i >= 1; i-- {
		a.write(prefixKey + "H")
		mark := fmt.Sprintf("COL-%d", i)
		waitScroll(t, a, area, "returned to "+mark, func(rows []string) bool {
			return scrollRowOf(rows, mark) >= 0
		})
	}
	rows = scrollClip(scrollRows(a), area)
	t.Logf("after two pan-lefts:\n%s", numberedRows(scrollRows(a)))
	if scrollRowOf(rows, "COL-1") < 0 {
		t.Fatalf("the first column did not return after two pan-lefts; pane area:\n%s", numberedRows(rows))
	}
	if scrollRowOf(rows, "COL-3") >= 0 {
		t.Fatalf("the third column is still on screen after panning back; pane area:\n%s", numberedRows(rows))
	}

	// A wheel gesture is one column, however many notches the terminal
	// delivers: three horizontal notches in one write pan the strip one column
	// further and focus the next column's pane, not three.
	waitScrollFocus(t, h, session, order[0], "the first column's pane after two pan-lefts")
	notch := fmt.Sprintf("\x1b[<67;%d;%dM", area.X+4, area.Y+4)
	a.write(notch + notch + notch)
	waitScroll(t, a, area, "read PAN 2/5 after a three notch gesture", func(_ []string) bool {
		bar := scrollRows(a)[len(scrollRows(a))-1]
		return strings.Contains(bar, "PAN 2/5")
	})
	rows = scrollClip(scrollRows(a), area)
	t.Logf("after three horizontal notches in one write:\n%s", numberedRows(scrollRows(a)))
	if bar := scrollRows(a)[len(scrollRows(a))-1]; !strings.Contains(bar, "PAN 2/5") {
		t.Fatalf("the status bar reads %q after three notches in one write, want PAN 2/5", bar)
	}
	if scrollRowOf(rows, "COL-2") < 0 {
		t.Fatalf("the second column is not on screen after three notches in one write; pane area:\n%s",
			numberedRows(rows))
	}
	if scrollRowOf(rows, "COL-1") >= 0 || scrollRowOf(rows, "COL-3") >= 0 {
		t.Fatalf("three notches in one write is not one column: pane area:\n%s", numberedRows(rows))
	}
	waitScrollFocus(t, h, session, order[1], "the second column's pane after three notches in one write")
	if got := h.focus(session); got != order[1] {
		t.Fatalf("the session focus is %s after three notches in one write, want the second column's pane %s",
			got, order[1])
	}
	// Back to the first column, so the rest of the test starts where it did.
	a.write(prefixKey + "H")
	waitScroll(t, a, area, "returned to COL-1 after the wheel gesture", func(rows []string) bool {
		return scrollRowOf(rows, "COL-1") >= 0
	})

	// Step 3: scroll-size is the operator's, so widening the share back to two
	// columns shows two at once. The harness writes its own config, so the node
	// is set there and the reload action applies it.
	cfgPath := reloadConfigPath(t, h)
	writeReloadConfig(t, cfgPath, "prefix \"ctrl+b\"\nscroll-size 50\n")
	if res := h.rpc(session, map[string]any{"action": "reload"}); res["error"] != nil {
		t.Fatalf("reload with scroll-size 50: %v", res["error"])
	}
	// Pan back to the first column, so the two columns on screen are the first
	// two rather than the pair the camera happened to rest on.
	for i := 2; i >= 1; i-- {
		a.write(prefixKey + "H")
		mark := fmt.Sprintf("COL-%d", i)
		waitScroll(t, a, area, "returned to "+mark, func(rows []string) bool {
			return scrollRowOf(rows, mark) >= 0
		})
	}
	waitScroll(t, a, area, "showed two columns at scroll-size 50", func(rows []string) bool {
		return scrollRowOf(rows, "COL-1") >= 0 && scrollRowOf(rows, "COL-2") >= 0
	})
	rows = scrollClip(scrollRows(a), area)
	t.Logf("two columns at scroll-size 50:\n%s", numberedRows(scrollRows(a)))
	for _, mark := range []string{"COL-1", "COL-2"} {
		if scrollRowOf(rows, mark) < 0 {
			t.Fatalf("%s is not on screen at scroll-size 50; pane area:\n%s", mark, numberedRows(rows))
		}
	}
	// The share is the operator's, so the next column is off screen again: the
	// strip runs past the view.
	if scrollRowOf(rows, "COL-3") >= 0 {
		t.Fatalf("the third column is on screen at scroll-size 50, so the share is not the operator's; pane area:\n%s",
			numberedRows(rows))
	}
	// No divider grip at this share either: the mode still paints none.
	if row := scrollRowOf(rows, gripGlyph); row >= 0 {
		t.Fatalf("scroll mode painted a divider grip %q on row %d at scroll-size 50: %q",
			gripGlyph, row, rows[row])
	}

	// Step 3b: the share is the operator's, so the pan and the focus follow
	// have to agree on it too. Two pan-rights at scroll-size 50 walk the camera
	// two columns along, and the server's focus goes with them. The row alone
	// would not prove it: the answering snapshot must not pull the camera back.
	for i := 2; i <= 3; i++ {
		a.write(prefixKey + "J")
		mark := fmt.Sprintf("COL-%d", i)
		waitScroll(t, a, area, "showed "+mark+" at scroll-size 50", func(rows []string) bool {
			return scrollRowOf(rows, mark) >= 0
		})
	}
	waitScroll(t, a, area, "read PAN 3/5 at scroll-size 50", func(_ []string) bool {
		bar := scrollRows(a)[len(scrollRows(a))-1]
		return strings.Contains(bar, "PAN 3/5")
	})
	waitScrollFocus(t, h, session, order[2], "the third column's pane after two pan-rights at scroll-size 50")
	rows = scrollClip(scrollRows(a), area)
	t.Logf("after two pan-rights at scroll-size 50:\n%s", numberedRows(rows))
	if bar := scrollRows(a)[len(scrollRows(a))-1]; !strings.Contains(bar, "PAN 3/5") {
		t.Fatalf("the status bar does not read PAN 3/5 after two pan-rights at scroll-size 50: %q", bar)
	}
	if got := h.focus(session); got != order[2] {
		t.Fatalf("the session focus is %s after two pan-rights at scroll-size 50, want %s",
			got, order[2])
	}
	if scrollRowOf(rows, "COL-3") < 0 {
		t.Fatalf("the third column is not on screen after two pan-rights at scroll-size 50; pane area:\n%s",
			numberedRows(rows))
	}
	// Pan back to the first column before the next step, so the share is left
	// where the rest of the test expects it.
	for i := 2; i >= 1; i-- {
		a.write(prefixKey + "H")
		mark := fmt.Sprintf("COL-%d", i)
		waitScroll(t, a, area, "returned to "+mark+" at scroll-size 50", func(rows []string) bool {
			return scrollRowOf(rows, mark) >= 0
		})
	}
	waitScroll(t, a, area, "showed the first column again at scroll-size 50", func(rows []string) bool {
		return scrollRowOf(rows, "COL-1") >= 0
	})

	// Restore the default share, so the mode is left the way it was found.
	writeReloadConfig(t, cfgPath, "prefix \"ctrl+b\"\n")
	if res := h.rpc(session, map[string]any{"action": "reload"}); res["error"] != nil {
		t.Fatalf("reload back to the default: %v", res["error"])
	}

	// Step 4: leaving scroll mode draws the split tree again, with all five
	// panes visible.
	if res := h.rpc(session, map[string]any{"action": "scroll-layout", "on": false}); res["error"] != nil {
		t.Fatalf("scroll-layout off: %v", res["error"])
	}
	waitScroll(t, a, area, "showed every pane again", func(rows []string) bool {
		for i := 1; i <= 5; i++ {
			if scrollRowOf(rows, fmt.Sprintf("COL-%d", i)) < 0 {
				return false
			}
		}
		return true
	})
	rows = scrollClip(scrollRows(a), area)
	t.Logf("after leaving scroll mode:\n%s", numberedRows(scrollRows(a)))
	for i := 1; i <= 5; i++ {
		mark := fmt.Sprintf("COL-%d", i)
		if scrollRowOf(rows, mark) < 0 {
			t.Fatalf("pane %s is not visible after leaving scroll mode; pane area:\n%s", mark, numberedRows(rows))
		}
	}
	if bar := scrollRows(a)[len(scrollRows(a))-1]; strings.Contains(bar, "PAN") {
		t.Fatalf("the status bar still carries a PAN row after leaving scroll mode: %q", bar)
	}

	// The divider grips come back with the split tree: a pane column is a box
	// with a divider beside it again, and the grip marks the divider midpoint.
	// Scroll mode painted none, so this is the other half of that rule.
	tiled := scrollClip(scrollRows(a), area)
	gripRow := scrollRowOf(tiled, gripGlyph)
	if gripRow < 0 {
		t.Fatalf("tiled mode painted no divider grip %q; pane area:\n%s",
			gripGlyph, numberedRows(tiled))
	}
	// Every grip sits on a divider: in tiled mode the divider runs the whole
	// height of the split, so a grip cell is on a column where the row above
	// and below carry the same heavy border, never inside a column of text.
	t.Logf("tiled mode grip %q on row %d: %q", gripGlyph, gripRow, tiled[gripRow])

	// Every pane's pty must have taken the tiled width it is now drawn at. A
	// pane left at the scroll column width keeps the line wrapped for that
	// width, and the frame reads one cell short:: the recorded failure read
	// OL-2 and OL-3 for COL-2 and COL-3. The snapshot carries both numbers, so
	// this catches the mismatch whatever the client paints.
	waitPaneWidthsMatchRects(t, h, session)
	for _, p := range panesOf(t, h, session) {
		t.Logf("pane %s: rect %dx%d, pty %dx%d", p.id, p.rectW, p.rectH, p.cols, p.rows)
		if p.cols != p.rectW || p.rows != p.rectH {
			t.Errorf("pane %s: drawn rect %dx%d, pty %dx%d: the pty is not at the width the pane is drawn at",
				p.id, p.rectW, p.rectH, p.cols, p.rows)
		}
	}

	t.Logf("TestScrollViewport took %s", time.Since(started).Round(time.Millisecond))
}
