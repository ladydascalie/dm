package client

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dm/internal/cells"
	"dm/internal/pet"
	"dm/internal/sin"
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

// petLog writes a sin session log under dir from records the bubble reads, and
// returns its path. Each record is one JSON line, the shape internal/sin writes.
func petLog(t *testing.T, dir string, recs ...sin.Record) string {
	t.Helper()
	path := filepath.Join(dir, "s.jsonl")
	var b strings.Builder
	for _, r := range recs {
		line, err := json.Marshal(r)
		if err != nil {
			t.Fatalf("marshal %#v: %v", r, err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatalf("write session log: %v", err)
	}
	return path
}

// petAnswer is one assistant message record, the row a turn's answer paints.
func petAnswer(text string) sin.Record {
	return sin.Record{Kind: "msg", Msg: &sin.Message{Role: "assistant", Content: text}}
}

// petSinPane makes one fixture pane a sin pane reading the session log at path.
func petSinPane(tu *tui, i int, path string) {
	tu.snap.All[i].App = "sin"
	tu.snap.All[i].SessionFile = path
}

// TestPetBubbleFromSinLog: a sin pane whose log's newest transcript line is an
// assistant message draws that line on its bubble row, and a record the
// transcript paints no row for does not take the line from it.
func TestPetBubbleFromSinLog(t *testing.T) {
	t.Parallel()
	tu, _, clk := petTUI(t)
	path := petLog(t, t.TempDir(),
		sin.Record{Kind: "msg", Msg: &sin.Message{Role: "user", Content: "run the suite"}},
		petAnswer("the suite passes"),
		sin.Record{Kind: "usage", Note: "10 in / 5 out / 15 total, $0.00001"},
	)
	petSinPane(tu, 0, path)
	openPet(tu)
	tu.petBubbleTick(clk.now)
	screen := petTerm(t, tu)
	cols := tu.snap.Cols

	x, y := petSlot(0, cols)
	if got, want := petBubble(screen, x, y, cols), "the suite passes"; got != want {
		t.Fatalf("the sin entry's bubble = %q, want %q", got, want)
	}
	// The other two fixture panes are not sin panes, so their rows stay blank
	// and the tick cached nothing for them.
	for _, i := range []int{1, 2} {
		bx, by := petSlot(i, cols)
		if got := petBubble(screen, bx, by, cols); got != "" {
			t.Fatalf("entry %d bubble = %q, want blank", i, got)
		}
		if line, ok := tu.pet.lines[tu.snap.All[i].ID]; ok {
			t.Fatalf("the tick cached %q for the non-sin pane %q", line, tu.snap.All[i].ID)
		}
	}
}

// TestPetBubbleNonSinPaneNeverReadsLog: a pane whose app is not sin draws a
// blank bubble row even when its SessionFile names a log that holds a line, and
// the tick never opens that log.
func TestPetBubbleNonSinPaneNeverReadsLog(t *testing.T) {
	t.Parallel()
	tu, _, clk := petTUI(t)
	path := petLog(t, t.TempDir(), petAnswer("a line a sin pane would show"))
	tu.snap.All[0].App = "shell"
	tu.snap.All[0].SessionFile = path
	openPet(tu)
	tu.petBubbleTick(clk.now)
	screen := petTerm(t, tu)
	cols := tu.snap.Cols

	x, y := petSlot(0, cols)
	if got := petBubble(screen, x, y, cols); got != "" {
		t.Fatalf("the non-sin entry's bubble = %q, want blank", got)
	}
	// The screen's own cache is the proof the read never ran: a read stores a
	// line for the pane, even the empty string, and stamps readAt.
	if line, ok := tu.pet.lines[tu.snap.All[0].ID]; ok {
		t.Fatalf("the tick read the non-sin pane's log and cached %q", line)
	}
	if at, ok := tu.pet.readAt[tu.snap.All[0].ID]; ok {
		t.Fatalf("the tick stamped a read at %v for the non-sin pane", at)
	}
}

// TestPetBubbleSinPaneNoSessionFile: a sin pane whose SessionFile is empty
// draws a blank bubble row and is never read.
func TestPetBubbleSinPaneNoSessionFile(t *testing.T) {
	t.Parallel()
	tu, _, clk := petTUI(t)
	tu.snap.All[0].App = "sin"
	openPet(tu)
	if tu.petBubbleTick(clk.now) {
		t.Fatal("the tick reported a change for a sin pane with no session file")
	}
	screen := petTerm(t, tu)
	cols := tu.snap.Cols

	x, y := petSlot(0, cols)
	if got := petBubble(screen, x, y, cols); got != "" {
		t.Fatalf("the sin entry with no session file drew %q, want blank", got)
	}
	if _, ok := tu.pet.lines["w1p1"]; ok {
		t.Fatal("the tick cached a line for a sin pane with no session file")
	}
}

// TestPetBubbleElidesLongLine: a line longer than petBubbleText draws elided to
// the budget with the ellipsis rune as its last non-blank cell, the row is no
// wider than petEntryW, and the ASCII glyph set still draws pet.Face beside it.
func TestPetBubbleElidesLongLine(t *testing.T) {
	t.Parallel()
	tu, _, clk := petTUI(t)
	long := "this line is far longer than twenty cells of bubble"
	petSinPane(tu, 0, petLog(t, t.TempDir(), petAnswer(long)))
	openPet(tu)
	tu.petBubbleTick(clk.now)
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

	// The ASCII glyph set draws the face on the creature row with the bubble
	// line still on its own row below it.
	tu.glyphs = theme.GlyphASCII
	screen = petTerm(t, tu)
	var face strings.Builder
	for cx := 0; cx < pet.CellsW; cx++ {
		c := screen.Grid().Cell(x+1+cx, y+1).Content
		if c == "" {
			c = " "
		}
		face.WriteString(c)
	}
	if want := pet.Face(pet.Mood("working")); strings.TrimRight(face.String(), " ") != want {
		t.Fatalf("the ASCII creature row = %q, want the face %q", strings.TrimRight(face.String(), " "), want)
	}
	if again := petBubble(screen, x, y, cols); again != got {
		t.Fatalf("the ASCII bubble = %q, want the same line %q", again, got)
	}
}

// TestPetBubbleReadCadence: two ticks inside petBubbleEvery read a pane's log
// once, a tick past it reads again, and a changed line marks the frame dirty.
func TestPetBubbleReadCadence(t *testing.T) {
	t.Parallel()
	tu, _, clk := petTUI(t)
	dir := t.TempDir()
	petSinPane(tu, 0, petLog(t, dir, petAnswer("first line")))
	openPet(tu)

	now := clk.now
	if !tu.petBubbleTick(now) {
		t.Fatal("the first read reported no change, want a dirty frame for an unread pane")
	}
	if got := tu.pet.lines["w1p1"]; got != "first line" {
		t.Fatalf("the first read cached %q, want %q", got, "first line")
	}
	first := tu.pet.readAt["w1p1"]

	// The log moves on. Inside the interval the tick reads nothing, so the
	// cached line holds and the frame stays clean.
	petSinPane(tu, 0, petLog(t, dir, petAnswer("second line")))
	if tu.petBubbleTick(now.Add(petBubbleEvery / 2)) {
		t.Fatal("a tick inside the interval reported a change")
	}
	if got := tu.pet.lines["w1p1"]; got != "first line" {
		t.Fatalf("a tick inside the interval cached %q, want the line it already held", got)
	}
	if at := tu.pet.readAt["w1p1"]; !at.Equal(first) {
		t.Fatalf("a tick inside the interval moved readAt from %v to %v, want one read", first, at)
	}

	// Past the interval the tick reads again, sees the new line and reports it.
	later := now.Add(petBubbleEvery)
	if !tu.petBubbleTick(later) {
		t.Fatal("the tick past the interval reported no change, want the new line")
	}
	if got := tu.pet.lines["w1p1"]; got != "second line" {
		t.Fatalf("the tick past the interval cached %q, want %q", got, "second line")
	}
	if at := tu.pet.readAt["w1p1"]; !at.Equal(later) {
		t.Fatalf("the tick past the interval left readAt at %v, want %v", at, later)
	}

	// The screen's tick marks the frame dirty on that same signal, so it draws
	// the new line. The clock is pinned and openedAt is moved to it, so the
	// creature has not moved and nothing else can have made the frame due.
	petSinPane(tu, 0, petLog(t, dir, petAnswer("third line")))
	clk.now = later.Add(petBubbleEvery)
	tu.pet.openedAt = clk.now
	tu.dirty = false
	out := tu.out.(*bytes.Buffer)
	out.Reset()
	tu.tick(clk.now, &pacer{}, &frameSink{w: out})
	if out.Len() == 0 {
		t.Fatal("a tick that read a changed line drew nothing, want the new bubble")
	}
	if got := tu.pet.lines["w1p1"]; got != "third line" {
		t.Fatalf("the tick cached %q, want %q", got, "third line")
	}
	screen := vt.NewTerm(tu.snap.Cols, tu.snap.Rows)
	screen.Write(out.Bytes())
	screen.Flush()
	x, y := petSlot(0, tu.snap.Cols)
	if got := petBubble(screen, x, y, tu.snap.Cols); got != "third line" {
		t.Fatalf("the frame the tick drew shows %q, want %q", got, "third line")
	}

	// A tick inside the interval, with the log unchanged, draws nothing at all.
	clk.now = clk.now.Add(petBubbleEvery / 2)
	tu.pet.openedAt = clk.now
	out.Reset()
	tu.tick(clk.now, &pacer{}, &frameSink{w: out})
	if out.Len() != 0 {
		t.Fatalf("a tick inside the interval wrote %d bytes, want none", out.Len())
	}
}

// TestPetBubbleCachesEmptyLine: a sin pane whose log paints no transcript row
// caches the empty line on its first read, and no later tick reports a change.
// This pins the bug where the empty line was never stored: the lookup on a
// missing key gave the empty string too, so the pane counted as unread on every
// tick and the frame stayed dirty for as long as the screen was open.
func TestPetBubbleCachesEmptyLine(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		recs []sin.Record
	}{
		{"an empty log", nil},
		{"a log whose records paint no row", []sin.Record{
			{Kind: "think", Body: "reasoning the transcript never paints"},
			{Kind: "usage", Note: "10 in / 5 out / 15 total, $0.00001"},
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tu, _, clk := petTUI(t)
			petSinPane(tu, 0, petLog(t, t.TempDir(), c.recs...))
			openPet(tu)
			out := tu.out.(*bytes.Buffer)
			sink := &frameSink{w: out}
			cols := tu.snap.Cols
			x, y := petSlot(0, cols)

			// The first read finds the pane unread, so the tick reports a change,
			// and the empty line is cached under the pane's key all the same.
			if !tu.petBubbleTick(clk.now) {
				t.Fatal("the first read reported no change, want a dirty frame for an unread pane")
			}
			line, ok := tu.pet.lines["w1p1"]
			if !ok {
				t.Fatal("the first read cached no entry, want the pane holding the empty line")
			}
			if line != "" {
				t.Fatalf("the first read cached %q, want the empty line", line)
			}
			if got := petBubble(petTerm(t, tu), x, y, cols); got != "" {
				t.Fatalf("the bubble = %q, want a blank row", got)
			}

			// Four more ticks, five seconds apart, through the screen's own tick.
			// The log has not moved and the pane was read long ago, so no tick
			// reports a change and the frame stays clean.
			now := clk.now
			for i := 0; i < 4; i++ {
				now = now.Add(5 * time.Second)
				clk.now = now
				// The creature's clock starts at the tick, so nothing but the
				// bubble read can mark the frame dirty.
				tu.pet.openedAt = now
				if tu.petBubbleTick(now) {
					t.Fatalf("tick %d reported a change, want none for an unchanged empty line", i+1)
				}
				tu.dirty = false
				out.Reset()
				// The pacer is stamped at this instant, so a dirty frame waits one
				// floor and is not drawn: tu.dirty is then the tick's own verdict
				// rather than a flag the draw cleared again.
				pace := &pacer{}
				pace.drew(now)
				tu.tick(now, pace, sink)
				if tu.dirty {
					t.Fatalf("tick %d left the frame dirty", i+1)
				}
				if out.Len() != 0 {
					t.Fatalf("tick %d wrote %d bytes, want none", i+1, out.Len())
				}
				if got, stored := tu.pet.lines["w1p1"]; !stored || got != "" {
					t.Fatalf("tick %d left the cache at %q (stored %v), want the empty line stored", i+1, got, stored)
				}
			}
		})
	}
}

// TestPetBubblePrunesDepartedPane: a pane that leaves the snapshot takes its
// cached line and its read stamp with it.
func TestPetBubblePrunesDepartedPane(t *testing.T) {
	t.Parallel()
	tu, _, clk := petTUI(t)
	petSinPane(tu, 0, petLog(t, t.TempDir(), petAnswer("still here")))
	openPet(tu)
	tu.petBubbleTick(clk.now)
	if got := tu.pet.lines["w1p1"]; got != "still here" {
		t.Fatalf("the first read cached %q, want %q", got, "still here")
	}

	// The pane leaves the snapshot: the screen keeps no line for it.
	kept := tu.snap.All[:0]
	for _, p := range tu.snap.All {
		if p.ID != "w1p1" {
			kept = append(kept, p)
		}
	}
	tu.snap.All = kept
	if !tu.petBubbleTick(clk.now) {
		t.Fatal("the tick after a pane left reported no change, want a dirty frame")
	}
	if line, ok := tu.pet.lines["w1p1"]; ok {
		t.Fatalf("the departed pane kept its cached line %q", line)
	}
	if _, ok := tu.pet.readAt["w1p1"]; ok {
		t.Fatal("the departed pane kept its read stamp")
	}
	if lines := tu.petLines(); len(lines) != 0 {
		t.Fatalf("petLines = %v, want no entry for the departed pane", lines)
	}
}

// TestPetClickLandsOnSinEntry: a sin pane carrying a bubble line is still hit
// by a click on its own entry, so the click focuses the pane it names.
func TestPetClickLandsOnSinEntry(t *testing.T) {
	t.Parallel()
	tu, got, clk := petTUI(t)
	petSinPane(tu, 1, petLog(t, t.TempDir(), petAnswer("a bubble line")))
	openPet(tu)
	tu.petBubbleTick(clk.now)
	petTerm(t, tu)

	const pick = 1
	x, y := petSpan(pick, tu.snap.Cols)
	petMouseFeed(tu, 0, x+1, y+1, false)
	if tu.pet != nil || tu.mode != "" {
		t.Fatalf("a left press on the sin entry left pet %v and mode %q, want the screen closed", tu.pet, tu.mode)
	}
	m := testutil.NextMsg(t, got)
	if m.Type != "req" || m.Action != "focus" || m.Target != tu.snap.All[pick].ID {
		t.Fatalf("the click sent %+v, want a focus request for %q", m, tu.snap.All[pick].ID)
	}
	testutil.NoMsg(t, got)
}
