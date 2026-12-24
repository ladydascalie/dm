package client

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"dm/internal/pet"
	"dm/internal/testutil"
	"dm/internal/theme"
	"dm/internal/vt"
	"dm/internal/wire"
)

// petTUI is a client over a real net.Pipe whose snapshot lists three live
// panes: one working, one idle and one with no state word at all. The clock is
// pinned, so a tick steps the animation without a sleep.
func petTUI(t *testing.T) (*tui, chan wire.Msg, *panClock) {
	t.Helper()
	tu, got := switcherTUI(t)
	clk := &panClock{now: time.Unix(3000, 0)}
	tu.clock = func() time.Time { return clk.now }
	tu.glyphs = theme.GlyphNerd
	tu.snap.All = append(tu.snap.All, wire.AllPane{
		ID: "w1p3", Name: "gamma", Workspace: "s1", WorkspaceName: "main",
		Window: "w1", WindowName: "one", WindowUnfolded: true, WorkspaceUnfolded: true,
	})
	tu.snap.All[0].Status = "working"
	tu.snap.All[1].Status = "idle"
	return tu, got, clk
}

// petScreen replays a fresh frame and returns the terminal it painted, so a
// test reads the cells the reader sees.
func petTerm(t *testing.T, tu *tui) *vt.Term {
	t.Helper()
	out := tu.out.(*bytes.Buffer)
	out.Reset()
	tu.draw()
	screen := vt.NewTerm(tu.snap.Cols, tu.snap.Rows)
	screen.Write(out.Bytes())
	screen.Flush()
	return screen
}

// petRow reads one screen row as a string.
func petRow(screen *vt.Term, y, cols int) string {
	var b strings.Builder
	for x := 0; x < cols; x++ {
		c := screen.Grid().Cell(x, y).Content
		if c == "" {
			c = " "
		}
		b.WriteString(c)
	}
	return b.String()
}

// petCreature is the pane's entry creature block: the pet.CellsH rows under the
// name row, trimmed to the creature width, one string.
func petCreature(screen *vt.Term, slotX, slotY, cols int) string {
	var rows []string
	for cy := 0; cy < pet.CellsH; cy++ {
		var b strings.Builder
		y := slotY + 1 + cy
		for cx := 0; cx < pet.CellsW; cx++ {
			x := slotX + 1 + cx
			if x >= cols {
				continue
			}
			c := screen.Grid().Cell(x, y).Content
			if c == "" {
				c = " "
			}
			b.WriteString(c)
		}
		rows = append(rows, b.String())
	}
	return strings.Join(rows, "\n")
}

// petSlot is where the pet screen packs an entry: the panel's interior starts
// at (1,1) and each entry is petEntryW wide by petEntryH tall.
func petSlot(i int, cols int) (int, int) {
	inner := cols - 2
	perRow := inner / petEntryW
	return 1 + (i%perRow)*petEntryW, 1 + (i/perRow)*petEntryH
}

// TestPetOpenToggles: opening sets mode "pet", and a second openPet closes the
// screen and clears the mode.
func TestPetOpenToggles(t *testing.T) {
	t.Parallel()
	tu, got, _ := petTUI(t)
	openPet(tu)
	if tu.pet == nil || tu.mode != "pet" {
		t.Fatalf("openPet left pet %v and mode %q, want an open screen in mode pet", tu.pet, tu.mode)
	}
	if !tu.dirty {
		t.Fatal("openPet did not mark the frame dirty")
	}
	openPet(tu)
	if tu.pet != nil {
		t.Fatal("a second openPet left the pet screen open")
	}
	if tu.mode != "" {
		t.Fatalf("a second openPet left mode %q, want the mode cleared", tu.mode)
	}
	testutil.NoMsg(t, got)
}

// TestPetActionToggles: the "pet" action opens the screen and a second press
// closes it, the way the dashboard toggles.
func TestPetActionToggles(t *testing.T) {
	t.Parallel()
	tu, got, _ := petTUI(t)
	tu.runAction("pet")
	if tu.pet == nil || tu.mode != "pet" {
		t.Fatalf("the pet action left pet %v and mode %q, want an open screen", tu.pet, tu.mode)
	}
	tu.runAction("pet")
	if tu.pet != nil || tu.mode != "" {
		t.Fatalf("a second pet action left pet %v and mode %q, want it closed", tu.pet, tu.mode)
	}
	testutil.NoMsg(t, got)
}

// TestPetEscClosesAndOtherKeysSwallowed: esc closes the screen, and a plain key
// neither closes it nor sends a keys frame to the conn.
func TestPetEscClosesAndOtherKeysSwallowed(t *testing.T) {
	t.Parallel()
	tu, got, _ := petTUI(t)
	openPet(tu)
	feed(tu, "x")
	if tu.pet == nil {
		t.Fatal("x closed the pet screen")
	}
	feed(tu, "abc")
	if tu.pet == nil {
		t.Fatal("typed letters closed the pet screen")
	}
	testutil.NoMsg(t, got)
	feed(tu, "\x1b")
	if tu.pet != nil || tu.mode != "" {
		t.Fatalf("esc left pet %v and mode %q, want the screen closed", tu.pet, tu.mode)
	}
	testutil.NoMsg(t, got)
}

// TestPetPrefixCloses: a second prefix press closes the pet screen, as it
// closes the dashboard, so the prefix never arms and no keys frame reaches the
// conn. The first press opens the screen through openPet, because the "pet"
// keymap binding lands in the key-docs unit and is not in this branch.
func TestPetPrefixCloses(t *testing.T) {
	t.Parallel()
	tu, got, _ := petTUI(t)
	openPet(tu)
	if tu.pet == nil || tu.mode != "pet" {
		t.Fatalf("openPet left pet %v and mode %q, want an open screen", tu.pet, tu.mode)
	}
	// The prefix byte plus the bound key, as the dashboard test feeds its own.
	feed(tu, "\x02T")
	if tu.pet != nil || tu.mode != "" {
		t.Fatalf("the prefix press left pet %v and mode %q, want the screen closed", tu.pet, tu.mode)
	}
	testutil.NoMsg(t, got)
}

// TestPetPrefixAloneCloses: the prefix byte alone on the pet screen closes it
// and sends nothing, the way it closes the dashboard.
func TestPetPrefixAloneCloses(t *testing.T) {
	t.Parallel()
	tu, got, _ := petTUI(t)
	openPet(tu)
	feed(tu, "\x02")
	if tu.pet != nil || tu.mode != "" {
		t.Fatalf("a lone prefix byte left pet %v and mode %q, want the screen closed", tu.pet, tu.mode)
	}
	testutil.NoMsg(t, got)
}

// TestPetQCloses: q closes the screen too.
func TestPetQCloses(t *testing.T) {
	t.Parallel()
	tu, got, _ := petTUI(t)
	openPet(tu)
	feed(tu, "q")
	if tu.pet != nil || tu.mode != "" {
		t.Fatalf("q left pet %v and mode %q, want the screen closed", tu.pet, tu.mode)
	}
	testutil.NoMsg(t, got)
}

// TestPetExpireClosesStalledEsc: a lone esc that never finishes arriving closes
// the screen on the expiry, the way the palette's does.
func TestPetExpireClosesStalledEsc(t *testing.T) {
	t.Parallel()
	tu, _, clk := petTUI(t)
	openPet(tu)
	tu.inbuf = append(tu.inbuf, 0x1b)
	tu.pending = true
	tu.escAt = clk.now
	tu.expirePet(clk.now.Add(escTimeout + time.Millisecond))
	if tu.pet != nil {
		t.Fatal("the stalled esc expiry left the pet screen open")
	}
	if len(tu.inbuf) != 0 {
		t.Fatalf("the expiry left %d bytes buffered, want none", len(tu.inbuf))
	}
}

// TestPetCreatureFollowsPaneState: a working pane and an idle pane draw
// different creature cells, and a pane with no status word draws the egg.
func TestPetCreatureFollowsPaneState(t *testing.T) {
	t.Parallel()
	tu, _, _ := petTUI(t)
	openPet(tu)
	screen := petTerm(t, tu)
	cols := tu.snap.Cols

	workingX, workingY := petSlot(0, cols)
	idleX, idleY := petSlot(1, cols)
	noneX, noneY := petSlot(2, cols)

	working := petCreature(screen, workingX, workingY, cols)
	idle := petCreature(screen, idleX, idleY, cols)
	if working == idle {
		t.Fatalf("the working and idle panes drew the same creature:\n%s", working)
	}

	// The third pane reported no status word, so it draws the egg's first
	// frame.
	var want []string
	for cy := 0; cy < pet.CellsH; cy++ {
		var row strings.Builder
		for cx := 0; cx < pet.CellsW; cx++ {
			row.WriteRune(pet.Cell(pet.MoodEgg, 0, cx, cy))
		}
		want = append(want, row.String())
	}
	none := petCreature(screen, noneX, noneY, cols)
	if none != strings.Join(want, "\n") {
		t.Fatalf("a pane with no status drew\n%s\nwant the egg\n%s", none, strings.Join(want, "\n"))
	}

	// The name row names the pane and the state word row carries the word the
	// pane reported.
	if row := petRow(screen, workingY, cols); !strings.Contains(row, "alpha") {
		t.Fatalf("the working entry's name row = %q, want alpha", row)
	}
	if row := petRow(screen, workingY+petEntryH-2, cols); !strings.Contains(row, "working") {
		t.Fatalf("the working entry's state row = %q, want the state word working", row)
	}
	if row := petRow(screen, 0, cols); !strings.Contains(row, " pet ") {
		t.Fatalf("the panel title row = %q, want a pet title", row)
	}
}

// TestPetTickStepsTheAnimation: a tick one pet.Interval on steps a busy pane to
// its next frame and redraws, and a tick inside the interval does not.
func TestPetTickStepsTheAnimation(t *testing.T) {
	t.Parallel()
	tu, _, clk := petTUI(t)
	openPet(tu)
	out := tu.out.(*bytes.Buffer)
	sink := &frameSink{w: out}
	pace := &pacer{}

	// The opening tick draws the first frame.
	now := clk.now
	tu.tick(now, pace, sink)
	opening := append([]byte(nil), out.Bytes()...)
	if len(opening) == 0 {
		t.Fatal("the opening tick drew nothing")
	}

	// Half an interval on: no pane moved to a new frame, so the step marks
	// nothing dirty and the tick writes no bytes.
	inside := now.Add(pet.Interval / 2)
	clk.now = inside
	out.Reset()
	tu.tick(inside, pace, sink)
	if tu.dirty {
		t.Fatal("a tick inside the interval marked the frame dirty")
	}
	if out.Len() != 0 {
		t.Fatalf("a tick inside the interval wrote %d bytes, want none", out.Len())
	}

	// One interval on: the busy pane moves to its next frame, the step marks
	// the frame dirty and the tick draws the new creature.
	after := now.Add(pet.Interval)
	clk.now = after
	out.Reset()
	tu.tick(after, pace, sink)
	if out.Len() == 0 {
		t.Fatal("the tick after one interval drew nothing, want the next creature frame")
	}
	if bytes.Equal(out.Bytes(), opening) {
		t.Fatal("the tick after one interval drew the opening frame again")
	}
	if got := pace.interval(); got != paceFloor {
		t.Fatalf("the pacer interval with the pet screen open = %v, want the floor %v", got, paceFloor)
	}
}

// TestPetASCIIFaceRow: on the ASCII glyph set the creature rows are one row of
// pet.Face on the first creature row and blanks below.
func TestPetASCIIFaceRow(t *testing.T) {
	t.Parallel()
	tu, _, _ := petTUI(t)
	tu.glyphs = theme.GlyphASCII
	openPet(tu)
	screen := petTerm(t, tu)
	cols := tu.snap.Cols

	x, y := petSlot(0, cols)
	var face strings.Builder
	for cx := 0; cx < pet.CellsW; cx++ {
		c := screen.Grid().Cell(x+1+cx, y+1).Content
		if c == "" {
			c = " "
		}
		face.WriteString(c)
	}
	want := pet.Face(pet.Mood("working"))
	if got := strings.TrimRight(face.String(), " "); got != want {
		t.Fatalf("the ASCII creature row = %q, want the face %q", got, want)
	}
	for cy := 1; cy < pet.CellsH; cy++ {
		row := strings.TrimSpace(petCreatureRow(screen, x, y+1+cy, cols))
		if row != "" {
			t.Fatalf("the ASCII creature row %d = %q, want blank", cy, row)
		}
	}
	if strings.ContainsRune(petCreature(screen, x, y, cols), '█') {
		t.Fatal("the ASCII glyph set drew a half block")
	}
}

// petCreatureRow reads one creature row of one entry.
func petCreatureRow(screen *vt.Term, slotX, y, cols int) string {
	var b strings.Builder
	for cx := 0; cx < pet.CellsW; cx++ {
		x := slotX + 1 + cx
		if x >= cols {
			continue
		}
		c := screen.Grid().Cell(x, y).Content
		if c == "" {
			c = " "
		}
		b.WriteString(c)
	}
	return b.String()
}

// TestPetTooSmallScreen: a snapshot smaller than one entry draws the too-small
// line and no half block.
func TestPetTooSmallScreen(t *testing.T) {
	t.Parallel()
	tu, _, _ := petTUI(t)
	tu.snap.Cols, tu.snap.Rows = petEntryW+1, petEntryH+1
	openPet(tu)
	screen := petTerm(t, tu)

	var all strings.Builder
	for y := 0; y < tu.snap.Rows; y++ {
		all.WriteString(petRow(screen, y, tu.snap.Cols))
		all.WriteString("\n")
	}
	if !strings.Contains(all.String(), "too small") {
		t.Fatalf("the small screen = %q, want a too-small line", all.String())
	}
	// One line and nothing else: every other row is blank, so no pane and no
	// border shows through around it.
	for y := 0; y < tu.snap.Rows; y++ {
		row := petRow(screen, y, tu.snap.Cols)
		if y == 0 {
			continue
		}
		if strings.TrimSpace(row) != "" {
			t.Fatalf("row %d of the small screen = %q, want blank", y, row)
		}
	}
	for _, half := range []rune{'█', '▀', '▄'} {
		if strings.ContainsRune(all.String(), half) {
			t.Fatalf("the small screen drew the half block %q:\n%s", half, all.String())
		}
	}
}

// petSpan is the cell a pet entry's slot is clicked on, one cell off the slot's
// corner and inside it, in the 1-based coordinates SGR reports. It is computed
// from petSlot and the entry size, so the click follows the drawn slot.
func petSpan(i, cols int) (int, int) {
	x, y := petSlot(i, cols)
	return x + petEntryW - 2, y + petEntryH - 2
}

// petMouseFeed feeds one SGR mouse event. The button is the SGR button number,
// the release flag picks the trailing 'm'.
func petMouseFeed(tu *tui, btn, col, row int, release bool) {
	end := "M"
	if release {
		end = "m"
	}
	feed(tu, fmt.Sprintf("\x1b[<%d;%d;%d%s", btn, col, row, end))
}

// TestPetMouseSwallowed: a left press on an entry closes the pet screen and
// focuses that pane, the way picking a dashboard row does. On a fresh screen, a
// press outside every slot, a release, a wheel and a right press leave the
// screen open and send nothing.
func TestPetMouseSwallowed(t *testing.T) {
	t.Parallel()
	tu, got, _ := petTUI(t)
	openPet(tu)

	// The third entry, so the click lands on a slot the grid packs rather than
	// the first one at the origin.
	const pick = 2
	x, y := petSpan(pick, tu.snap.Cols)
	petMouseFeed(tu, 0, x+1, y+1, false)
	if tu.pet != nil || tu.mode != "" {
		t.Fatalf("a left press on an entry left pet %v and mode %q, want the screen closed", tu.pet, tu.mode)
	}
	m := testutil.NextMsg(t, got)
	if m.Type != "req" || m.Action != "focus" || m.Target != tu.snap.All[pick].ID {
		t.Fatalf("the click sent %+v, want a focus request for %q", m, tu.snap.All[pick].ID)
	}
	testutil.NoMsg(t, got)

	// A fresh screen: every other pointer event is swallowed and the screen
	// stays open.
	tu, got, _ = petTUI(t)
	openPet(tu)
	g := petLayout(tu.snap)
	// One column in from the interior's left edge, on the first row the grid
	// leaves unclaimed: inside the panel, outside every slot.
	outsideX, outsideY := g.rect.X+1, g.rect.Y+g.rows*petEntryH+1
	if _, ok := tu.petAt(outsideX, outsideY); ok {
		t.Fatalf("the cell (%d,%d) hit an entry, want a cell outside every slot", outsideX, outsideY)
	}
	centre := func() (int, int) {
		sx, sy := petSlot(0, tu.snap.Cols)
		return sx + petEntryW/2 + 1, sy + petEntryH/2 + 1
	}
	cx, cy := centre()
	for _, tc := range []struct {
		name    string
		btn     int
		col     int
		row     int
		release bool
	}{
		{"a press outside every slot", 0, outsideX + 1, outsideY + 1, false},
		{"a release on an entry", 0, cx, cy, true},
		{"the wheel over an entry", 64, cx, cy, false},
		{"a right press on an entry", 2, cx, cy, false},
		{"a middle press on an entry", 1, cx, cy, false},
	} {
		petMouseFeed(tu, tc.btn, tc.col, tc.row, tc.release)
		if tu.pet == nil || tu.mode != "pet" {
			t.Fatalf("%s closed the pet screen", tc.name)
		}
		testutil.NoMsg(t, got)
	}
}
