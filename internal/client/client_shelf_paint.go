package client

// The shelf's paint: the chip strip and the member's screen under it, and the
// hit tests that read the same strip layout.

import (
	"bytes"
	"fmt"
	"strings"
	"time"

	"dm/internal/cells"
	"dm/internal/layout"
	"dm/internal/rail"
	"dm/internal/segment"
	"dm/internal/theme"
	"dm/internal/wire"
)

// shelfPaint is the shelf float's content painter: the chip strip on its first
// row and the active member's screen under it. The strip is composed from the
// same helpers the dashboard paints with: segment runs over cells, one chip per
// member, and the rail's own group order so the two read alike.
func (t *tui) shelfPaint() func(*bytes.Buffer, layout.Rect) {
	return func(buf *bytes.Buffer, inner layout.Rect) {
		sv := t.shelf
		if sv == nil || t.snap == nil || inner.H < 1 {
			return
		}
		t.paintShelfStrip(buf, inner)
		body := layout.Rect{X: inner.X, Y: inner.Y + 1, W: inner.W, H: inner.H - 1}
		if body.H > 0 {
			var sel *selRange
			if t.selText != nil && t.selText.pane == sv.active && t.selText.src == selLive {
				sel = t.selText.rangeIn()
			}
			drawPaneFrom(buf, t.vts[sv.active], body, 0, sel, nil)
		}
	}
}

// paintShelfStrip paints the chip row: the shelf mark, then the groups in the
// rail's order with a dim bar between them. The active chip carries the focus
// ground and the bold weight, so the member whose screen fills the box below is
// the one that reads as selected. The strip arrives elided to the box's width as
// one run set.
func (t *tui) paintShelfStrip(buf *bytes.Buffer, inner layout.Rect) {
	th := t.theme()
	p := th.Palette
	segs, _ := t.shelfStrip(inner.W)
	fmt.Fprintf(buf, "\x1b[%d;%dH", inner.Y+1, inner.X+1)
	buf.WriteString("\x1b[0m")
	buf.WriteString(groundSGR(p.RailBG))
	for _, s := range segs {
		segment.Write(buf, s)
	}
	if n := inner.W - segment.SegCells(segs); n > 0 {
		buf.WriteString(strings.Repeat(" ", n))
	}
	buf.WriteString("\x1b[0m")
}

// shelfBlock is one chip on the strip: the runs it paints, the runs painted
// before it as its separator, and what a press there names. The shelf mark opens
// the strip as a block that answers no press. A folded group is one block that
// answers the group's fold; every other chip names a member.
type shelfBlock struct {
	segs    []segment.Seg
	sep     []segment.Seg
	id      string
	group   string
	isGroup bool
	active  bool
	chip    bool
}

// blockCells is the width a block takes, separator included.
func blockCells(b shelfBlock) int {
	return segment.SegCells(b.sep) + segment.SegCells(b.segs)
}

// shelfBlocks builds the strip's blocks in paint order. The shelf mark leads,
// then the groups in the rail's order: the default group first, the named ones
// in name order, each member in shelf order. A gap joins the members of one
// group, and one dim bar opens every group, the shelf mark standing to the left
// of the first: the bar answers no press and keeps the row's own ground. A
// folded group is one chip painted the way the rail's subheader is, and it
// carries the active mark when the member the body shows is inside it. A shelf
// with no named group is one flat group and no bar: the strip it drew before
// groups existed.
func (t *tui) shelfBlocks() []shelfBlock {
	if t.snap == nil {
		return nil
	}
	th, set := t.theme(), t.glyphSet()
	pal := th.Palette
	members := rail.ShelfPanes(t.snap)
	active := ""
	if t.shelf != nil {
		active = t.shelf.active
	}
	gap := []segment.Seg{{Text: " ", FG: pal.RailDim, BG: pal.RailBG}}
	bar := []segment.Seg{{Text: " " + th.Glyphs.For(set).DividerCol + " ", FG: pal.RailDim, BG: pal.RailBG}}
	blocks := []shelfBlock{{
		segs: []segment.Seg{{Text: rail.ShelfMark(set), FG: pal.BarAccent, BG: pal.RailBG}},
	}}
	memberBlock := func(p wire.PaneInfo, sep []segment.Seg) shelfBlock {
		status := p.Status
		if status == "" {
			status = "unknown"
		}
		glyph, colour := rail.RailGlyph(th, status, set)
		name := p.Name
		if name == "" {
			name = p.ID
		}
		b := shelfBlock{
			sep:  sep,
			chip: true,
			id:   p.ID,
			segs: []segment.Seg{
				{Text: glyph, FG: colour, BG: pal.RailBG},
				{Text: " " + name, FG: pal.RailDim, BG: pal.RailBG},
			},
		}
		if p.ID == active {
			b.active = true
			b.segs = []segment.Seg{
				{Text: glyph, FG: colour, BG: pal.RailFocusBG},
				{Text: " " + name, FG: pal.RailText, BG: pal.RailFocusBG, Bold: true},
			}
		}
		return b
	}

	groups := rail.ShelfGroups(members)
	if !rail.ShelfGroupNamed(groups) {
		sep := gap
		for _, p := range members {
			blocks = append(blocks, memberBlock(p, sep))
			sep = gap
		}
		return blocks
	}
	for _, gr := range groups {
		// One dim bar opens every group, so the shelf mark and each group
		// after it are divided from what follows.
		sep := bar
		if !wire.ShelfGroupIsFolded(t.snap.ShelfGroupFolded, gr.Name) {
			for j, p := range gr.Panes {
				s := sep
				if j > 0 {
					s = gap
				}
				blocks = append(blocks, memberBlock(p, s))
			}
			continue
		}
		inGroup := false
		for _, p := range gr.Panes {
			if p.ID == active {
				inGroup = true
			}
		}
		blocks = append(blocks, shelfBlock{
			sep:     sep,
			chip:    true,
			isGroup: true,
			group:   gr.Name,
			active:  inGroup,
			segs:    rail.ShelfGroupHeaderSegs(th, rail.ShelfGroupLabel(gr.Name), len(gr.Panes), true, inGroup),
		})
	}
	return blocks
}

// shelfStrip builds the strip row's runs and the cell span of each painted
// chip, elided to w cells. The paint and the hit tests read this one layout at
// the box's own width, so a press on a chip names what the operator sees under
// the pointer.
func (t *tui) shelfStrip(w int) ([]segment.Seg, []shelfChip) {
	if t.snap == nil {
		return nil, nil
	}
	return shelfStripFit(t.theme(), t.shelfBlocks(), w)
}

// shelfStripFit lays the blocks out to w cells. A row that fits is painted
// whole. A row too wide keeps a prefix of whole chips and ends it with the set's
// elision mark, so no chip is ever cut in half. When that prefix holds no active
// chip, the row paints the shelf mark, the elision mark and the active chip
// instead, because the strip exists to name the member the body shows.
func shelfStripFit(th theme.Theme, blocks []shelfBlock, w int) ([]segment.Seg, []shelfChip) {
	if w < 1 || len(blocks) == 0 {
		return nil, nil
	}
	total := 0
	for _, b := range blocks {
		total += blockCells(b)
	}
	if total <= w {
		return paintShelfBlocks(blocks)
	}
	elide := segment.Seg{Text: th.Glyphs.ElideMark(), FG: th.Palette.RailDim, BG: th.Palette.RailBG}
	budget := w - cells.Cells(elide.Text)
	var kept []shelfBlock
	used := 0
	for _, b := range blocks {
		if used+blockCells(b) > budget {
			break
		}
		kept = append(kept, b)
		used += blockCells(b)
	}
	active, keptActive := activeBlockIndex(blocks), activeBlockIndex(kept)
	if active > 0 && keptActive < 0 {
		// The prefix skips the active chip. Paint the shelf mark, the elision
		// mark and the active chip alone, when the three of them fit.
		b := blocks[active]
		head := append(append([]segment.Seg{}, blocks[0].segs...), elide)
		if segment.SegCells(head)+blockCells(b) <= w {
			out := append(head, b.sep...)
			lo := segment.SegCells(out)
			out = append(out, b.segs...)
			return out, []shelfChip{{
				id: b.id, group: b.group, isGroup: b.isGroup, active: b.active,
				lo: lo, hi: lo + segment.SegCells(b.segs),
			}}
		}
	}
	segs, chips := paintShelfBlocks(kept)
	return append(segs, elide), chips
}

// paintShelfBlocks writes blocks left to right and reports the span of every
// chip, counted from the row's first cell.
func paintShelfBlocks(blocks []shelfBlock) ([]segment.Seg, []shelfChip) {
	var out []segment.Seg
	var chips []shelfChip
	col := 0
	for _, b := range blocks {
		out = append(out, b.sep...)
		col += segment.SegCells(b.sep)
		lo := col
		col += segment.SegCells(b.segs)
		out = append(out, b.segs...)
		if b.chip {
			chips = append(chips, shelfChip{
				id: b.id, group: b.group, isGroup: b.isGroup, active: b.active,
				lo: lo, hi: col,
			})
		}
	}
	return out, chips
}

// activeBlockIndex is the index of the block carrying the active mark, or -1.
func activeBlockIndex(blocks []shelfBlock) int {
	for i, b := range blocks {
		if b.chip && b.active {
			return i
		}
	}
	return -1
}

// shelfChipUnder is the chip holding the zero-based point, and false when the
// point rests elsewhere: the strip's own ground, a group's bar, an elided cell
// or another row.
func (t *tui) shelfChipUnder(x, y int) (shelfChip, bool) {
	sv := t.shelf
	if sv == nil || y != sv.float.Rect.Y {
		return shelfChip{}, false
	}
	col := x - sv.float.Rect.X
	if col < 0 || col >= sv.float.Rect.W {
		return shelfChip{}, false
	}
	segs, chips := t.shelfStrip(sv.float.Rect.W)
	if col >= segment.SegCells(segs) {
		return shelfChip{}, false
	}
	for _, c := range chips {
		if col >= c.lo && col < c.hi {
			return c, true
		}
	}
	return shelfChip{}, false
}

// shelfChipHit is the member whose chip holds the zero-based point, "" when the
// point rests on the strip's own ground, on a group's chip, on an elided chip or
// on another row.
func (t *tui) shelfChipHit(x, y int) string {
	c, ok := t.shelfChipUnder(x, y)
	if !ok || c.isGroup {
		return ""
	}
	return c.id
}

// shelfFoldChipHit is the folded group whose chip holds the zero-based point. A
// press there folds the group the way a press on the rail's subheader does.
func (t *tui) shelfFoldChipHit(x, y int) (string, bool) {
	c, ok := t.shelfChipUnder(x, y)
	if !ok || !c.isGroup {
		return "", false
	}
	return c.group, true
}

// shelfChipDoubleClick reports whether a left press on chip id is the second
// one inside the double-click window. The strip is the shelf's tab bar, so a
// chip answers a double click the way a tab bar tab does: the first press
// selects the member and the second opens its rename prompt.
func (t *tui) shelfChipDoubleClick(id string) bool {
	now := time.Now()
	double := id != "" && t.lastChipID == id && now.Sub(t.lastChipClick) <= railDoubleClick
	if double {
		t.lastChipClick = time.Time{}
		t.lastChipID = ""
	} else {
		t.lastChipClick, t.lastChipID = now, id
	}
	return double
}

// shelfChipUnarm clears the double-click window, so a press that is not a chip
// selection cannot pair with the chip press before it.
func (t *tui) shelfChipUnarm() {
	t.lastChipClick, t.lastChipID = time.Time{}, ""
}

// shelfChipSpan is the cell span of the status bar's shelf chip, counted from
// the bar's left block. A bar too narrow to paint the chip answers an empty
// span, so a click never runs a chip the operator cannot see.
func (t *tui) shelfChipSpan() (int, int) {
	if t.snap == nil || t.snap.Cols < 1 || t.snap.Rows < 1 {
		return 0, 0
	}
	th, set := t.theme(), t.glyphSet()
	budget := barLeftBudget(th, t.snap, set, t.armed, t.barInfo(), t.barBadgeOf(th, set))
	l := barLeftFor(th, t.snap, set)
	segs := l.fit(th, budget)
	return l.shelfSpan(segment.SegCells(segs))
}

// shelfChipAt reports whether x is inside the status bar's shelf chip.
func (t *tui) shelfChipAt(x int) bool {
	lo, hi := t.shelfChipSpan()
	return hi > lo && x >= lo && x < hi
}
