package client

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"dm/internal/cells"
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
	if row := petRow(screen, workingY+1+pet.CellsH, cols); !strings.Contains(row, "working") {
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

// petBubble reads one entry's bubble row as drawn: the petEntryW cells that
// start at the slot's left column on the row under the state word, right
// trimmed.
func petBubble(screen *vt.Term, slotX, slotY, cols int) string {
	y := slotY + 2 + pet.CellsH
	var b strings.Builder
	for cx := 0; cx < petEntryW; cx++ {
		x := slotX + cx
		if x >= cols {
			break
		}
		c := screen.Grid().Cell(x, y).Content
		if c == "" {
			c = " "
		}
		b.WriteString(c)
	}
	return strings.TrimRight(b.String(), " ")
}

// TestPetBubbleGeometry: the entry is wide enough for the bubble budget and one
// row taller for the bubble row, and the too-small threshold follows the entry.
func TestPetBubbleGeometry(t *testing.T) {
	t.Parallel()
	if petEntryW != 24 {
		t.Fatalf("petEntryW = %d, want 24", petEntryW)
	}
	if petEntryH != pet.CellsH+4 {
		t.Fatalf("petEntryH = %d, want pet.CellsH+4 = %d", petEntryH, pet.CellsH+4)
	}
	if petBubbleText != 20 {
		t.Fatalf("petBubbleText = %d, want 20", petBubbleText)
	}
	if petEntryW < petBubbleText {
		t.Fatalf("petEntryW = %d cannot hold petBubbleText = %d cells", petEntryW, petBubbleText)
	}
}

// TestPetBubbleFromLocalTerminal: a pane with a local terminal draws that
// terminal's bottom-most non-blank row on the bubble row, and a terminal with
// no non-blank row draws the bubble row blank. It never asks the server.
func TestPetBubbleFromLocalTerminal(t *testing.T) {
	t.Parallel()
	tu, got, _ := petTUI(t)
	tu.vts["w1p1"] = testutil.TestVT(t, 40, 6, "first line\r\nsecond line\r\n")
	openPet(tu)
	screen := petTerm(t, tu)
	cols := tu.snap.Cols

	x, y := petSlot(0, cols)
	if got, want := petBubble(screen, x, y, cols), "second line"; got != want {
		t.Fatalf("the local entry's bubble = %q, want %q", got, want)
	}
	// A pane with a local terminal is never asked for a read.
	tu.petBubbleTick(tu.panNow())
	ids := petReadRequests(t, got, 2)
	if _, ok := ids["w1p1"]; ok {
		t.Fatal("the tick asked for w1p1, which has a local terminal")
	}

	// A terminal with no non-blank row draws a blank bubble row.
	tu.vts["w1p1"] = testutil.TestVT(t, 40, 6, "   \r\n\r\n")
	screen = petTerm(t, tu)
	if got := petBubble(screen, x, y, cols); got != "" {
		t.Fatalf("the blank terminal's bubble = %q, want a blank row", got)
	}
}

// TestPetBubbleElidesLongLine: a line longer than petBubbleText draws elided to
// the budget with the ellipsis rune as its last non-blank cell, and the row is
// no wider than petEntryW.
func TestPetBubbleElidesLongLine(t *testing.T) {
	t.Parallel()
	tu, _, _ := petTUI(t)
	long := "this line is far longer than twenty cells of bubble"
	tu.vts["w1p1"] = testutil.TestVT(t, 80, 4, long+"\r\n")
	openPet(tu)
	screen := petTerm(t, tu)
	cols := tu.snap.Cols
	x, y := petSlot(0, cols)

	got := petBubble(screen, x, y, cols)
	if n := len([]rune(got)); n > petBubbleText || n > petEntryW {
		t.Fatalf("the bubble = %q, %d cells, want at most %d and %d", got, n, petBubbleText, petEntryW)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("the elided bubble = %q, want it to end with the ellipsis rune", got)
	}
	if want := strings.TrimRight(cells.Pad(cells.Elide(long, petBubbleText), petEntryW), " "); got != want {
		t.Fatalf("the bubble = %q, want %q", got, want)
	}
}

// petReadRequests drains the read requests the pet screen sent and returns them
// by pane id, failing on any other message.
func petReadRequests(t *testing.T, got chan wire.Msg, want int) map[string]int {
	t.Helper()
	out := map[string]int{}
	for i := 0; i < want; i++ {
		m := testutil.NextMsg(t, got)
		if m.Type != "req" || m.Action != "read" {
			t.Fatalf("the pet screen sent %+v, want a read request", m)
		}
		out[m.Target] = m.ID
	}
	return out
}

// TestPetBubbleFromReadReply: a pane with no local terminal draws a blank
// bubble until a read reply lands, then draws the reply's last line. The reply
// goes through the tui's apply path, so the routing is covered.
func TestPetBubbleFromReadReply(t *testing.T) {
	t.Parallel()
	tu, got, _ := petTUI(t)
	openPet(tu)
	cols := tu.snap.Cols
	x, y := petSlot(0, cols)

	if b := petBubble(petTerm(t, tu), x, y, cols); b != "" {
		t.Fatalf("the remote entry's bubble before any reply = %q, want blank", b)
	}
	// A tick asks every remote pane once, so the three fixture panes all get a
	// read request.
	tu.petBubbleTick(tu.panNow())
	ids := petReadRequests(t, got, 3)
	id, ok := ids["w1p1"]
	if !ok {
		t.Fatalf("the tick asked %v, want a read request for w1p1", ids)
	}
	tu.apply(wire.Msg{Type: "resp", Action: "read", ID: id, OK: true,
		Res: json.RawMessage(`{"lines":["older","the newest line"]}`)})
	if b := petBubble(petTerm(t, tu), x, y, cols); b != "the newest line" {
		t.Fatalf("the remote entry's bubble after the reply = %q, want the last line", b)
	}
}

// TestPetReadReplyNotPendingIgnored: a read reply whose id the pet screen never
// asked for changes nothing and raises no toast, and one that arrives after the
// screen closed is dropped without a panic.
func TestPetReadReplyNotPendingIgnored(t *testing.T) {
	t.Parallel()
	tu, got, _ := petTUI(t)
	openPet(tu)
	cols := tu.snap.Cols
	x, y := petSlot(0, cols)

	tu.apply(wire.Msg{Type: "resp", Action: "read", ID: 9999, OK: true,
		Res: json.RawMessage(`{"lines":["stray"]}`)})
	if len(tu.toasts) != 0 {
		t.Fatalf("a stray read reply raised a toast: %+v", tu.toasts)
	}
	if b := petBubble(petTerm(t, tu), x, y, cols); b != "" {
		t.Fatalf("a stray read reply filled the bubble with %q", b)
	}
	tu.apply(wire.Msg{Type: "resp", Action: "read", ID: 9998, OK: false, Error: "no pane"})
	if len(tu.toasts) != 0 {
		t.Fatalf("a failed stray read reply raised a toast: %+v", tu.toasts)
	}
	testutil.NoMsg(t, got)

	// A pending reply that arrives after the screen closed is dropped.
	tu.petBubbleTick(tu.panNow())
	ids := petReadRequests(t, got, 3)
	closePet(tu)
	tu.apply(wire.Msg{Type: "resp", Action: "read", ID: ids["w1p1"], OK: true,
		Res: json.RawMessage(`{"lines":["late"]}`)})
	if tu.pet != nil {
		t.Fatal("a late read reply reopened the pet screen")
	}
	if len(tu.toasts) != 0 {
		t.Fatalf("a late read reply raised a toast: %+v", tu.toasts)
	}
}

// TestPetBubbleAskCadence: two ticks inside petBubbleEvery send one read request
// per remote pane, and one tick past it sends another. A pane with a local
// terminal is never asked for.
func TestPetBubbleAskCadence(t *testing.T) {
	t.Parallel()
	tu, got, clk := petTUI(t)
	tu.vts["w1p1"] = testutil.TestVT(t, 40, 6, "local line\r\n")
	openPet(tu)

	now := clk.now
	tu.petBubbleTick(now)
	ids := petReadRequests(t, got, 2)
	if _, ok := ids["w1p1"]; ok {
		t.Fatal("the tick asked for w1p1, which has a local terminal")
	}
	for _, want := range []string{"w1p2", "w1p3"} {
		if _, ok := ids[want]; !ok {
			t.Fatalf("the tick asked %v, want a request for %s", ids, want)
		}
	}
	// Inside the interval: nothing more is asked.
	tu.petBubbleTick(now.Add(petBubbleEvery / 2))
	testutil.NoMsg(t, got)
	// Past it: one more request per remote pane.
	tu.petBubbleTick(now.Add(petBubbleEvery))
	again := petReadRequests(t, got, 2)
	if again["w1p2"] == ids["w1p2"] || again["w1p3"] == ids["w1p3"] {
		t.Fatalf("the second round reused an id: %v then %v", ids, again)
	}
	// A closed screen asks nothing.
	closePet(tu)
	tu.petBubbleTick(now.Add(time.Hour))
	testutil.NoMsg(t, got)
}

// TestPetReadIDSharedWithDashboard proves the pet screen and the dashboard
// preview draw their read ids from one space, so a reply can never land in the
// other consumer's handler. A reply whose id belongs to no pet request leaves
// the pending one pending and stores no line; and a pet read takes an id no
// dashboard request ever used.
func TestPetReadIDSharedWithDashboard(t *testing.T) {
	t.Parallel()

	// Part one: with one pet read pending, a reply for another id is ignored.
	tu, got, _ := petTUI(t)
	// Two panes hold a local terminal, so only w1p2 is asked for.
	tu.vts["w1p1"] = testutil.TestVT(t, 40, 4, "local one\r\n")
	tu.vts["w1p3"] = testutil.TestVT(t, 40, 4, "local three\r\n")
	openPet(tu)
	tu.petBubbleTick(tu.panNow())
	ids := petReadRequests(t, got, 1)
	id, ok := ids["w1p2"]
	if !ok {
		t.Fatalf("the tick asked %v, want one read request for w1p2", ids)
	}
	if len(tu.pet.pending) != 1 || tu.pet.pending[id] != "w1p2" {
		t.Fatalf("pending = %v, want only %d for w1p2", tu.pet.pending, id)
	}
	// An id that is no pet request: the reply must not fill the bubble and the
	// pending request must stay pending.
	stray := id + 1000
	tu.apply(wire.Msg{Type: "resp", Action: "read", ID: stray, OK: true,
		Res: json.RawMessage(`{"lines":["wrong pane"]}`)})
	if line, stored := tu.pet.lines["w1p2"]; stored {
		t.Fatalf("a stray read reply stored %q for w1p2", line)
	}
	if len(tu.pet.pending) != 1 || tu.pet.pending[id] != "w1p2" {
		t.Fatalf("pending after the stray reply = %v, want only %d for w1p2", tu.pet.pending, id)
	}
	if len(tu.toasts) != 0 {
		t.Fatalf("a stray read reply raised a toast: %+v", tu.toasts)
	}
	cols := tu.snap.Cols
	x, y := petSlot(1, cols)
	if b := petBubble(petTerm(t, tu), x, y, cols); b != "" {
		t.Fatalf("a stray read reply filled the bubble with %q", b)
	}

	// Part two: a pet read takes an id that no dashboard request ever used.
	tu2, got2, _ := petTUI(t)
	feed(tu2, "\x02a")
	tu2.draw()
	dash := petReadRequests(t, got2, 1)
	closeSwitcher(tu2)
	openPet(tu2)
	tu2.petBubbleTick(tu2.panNow())
	pet := petReadRequests(t, got2, 3)
	for _, id := range pet {
		for _, d := range dash {
			if id == d {
				t.Fatalf("the pet read reused the dashboard id %d: dashboard %v, pet %v", d, dash, pet)
			}
			if id <= d {
				t.Fatalf("the pet read id %d is not past the dashboard id %d", id, d)
			}
		}
	}
}
