package sinview

// The answer map's tests: a painted answer cell names the record and the byte
// it was painted from, and a cell that names nothing says so.

import (
	"strings"
	"testing"
	"unicode/utf8"

	"dm/internal/cells"
)

// rowOf finds the first cached transcript row whose painted text holds want,
// and returns its index and the column the match starts at.
func rowOf(t *testing.T, m *model, want string) (int, int) {
	t.Helper()
	for i, row := range m.cache {
		text := plainRow(row)
		if j := strings.Index(text, want); j >= 0 {
			return i, cells.Cells(text[:j])
		}
	}
	t.Fatalf("no transcript row holds %q in %q", want, cacheTextOf(m))
	return 0, 0
}

// cacheTextOf joins the cached rows so a failure reads as the transcript.
func cacheTextOf(m *model) string {
	var b strings.Builder
	for _, row := range m.cache {
		b.WriteString(plainRow(row))
		b.WriteByte('\n')
	}
	return b.String()
}

// TestOriginAtNamesTheRecordAndByte proves a column in the middle of a word
// names the record's Seq and the byte that word starts at plus the bytes before
// the column.
func TestOriginAtNamesTheRecordAndByte(t *testing.T) {
	const answer = "Here is the answer."
	log := fakeLog(t, "main", assistantRecord(answer))
	m := modelFor(t, log, 60, 20)
	m.transcript(m.layoutOf().width)

	row, col := rowOf(t, m, "answer")
	seq, at, ok := m.originAt(row, col+2)
	if !ok {
		t.Fatalf("the middle of a word named no rune at row %d col %d", row, col+2)
	}
	if seq != 1 {
		t.Errorf("seq = %d, want the record's Seq 1", seq)
	}
	if got := answer[at:]; !strings.HasPrefix(got, "swer.") {
		t.Errorf("col %d of the word named %q, want it to open %q", col+2, got, "swer.")
	}
}

// TestOriginAtFollowsABoldRun proves a bold run after plain text names its own
// source byte, not its painted index: the bold text is the source's offset past
// the stars, and the plain text before it is not counted into it.
func TestOriginAtFollowsABoldRun(t *testing.T) {
	const answer = "Plain words then **bold words** end."
	log := fakeLog(t, "main", assistantRecord(answer))
	m := modelFor(t, log, 80, 20)
	m.transcript(m.layoutOf().width)

	row, col := rowOf(t, m, "bold")
	seq, at, ok := m.originAt(row, col)
	if !ok {
		t.Fatalf("the bold run named no rune at row %d col %d", row, col)
	}
	if seq != 1 {
		t.Errorf("seq = %d, want 1", seq)
	}
	if !strings.HasPrefix(answer[at:], "bold words") {
		t.Errorf("the bold run named src[%d:] = %q, want it to open %q",
			at, answer[at:], "bold words")
	}
	if at == col {
		t.Errorf("the bold run named the painted column %d, not the source byte", col)
	}
}

// TestOriginAtNamesNothingForAMarker proves a list marker names no rune: it is
// paint the renderer laid down, so a click on it answers false.
func TestOriginAtNamesNothingForAMarker(t *testing.T) {
	log := fakeLog(t, "main", assistantRecord("- a bulleted item\n"))
	m := modelFor(t, log, 80, 20)
	m.transcript(m.layoutOf().width)

	row, col := rowOf(t, m, "a bulleted")
	if col < 1 {
		t.Fatalf("the bullet opens the row, so there is no marker column: %q", plainRow(m.cache[row]))
	}
	if _, _, ok := m.originAt(row, 0); ok {
		t.Errorf("the marker column named a rune: %q", plainRow(m.cache[row]))
	}
	// The body beside it still names its own first rune.
	seq, at, ok := m.originAt(row, col)
	if !ok {
		t.Fatalf("the body column named no rune: %q", plainRow(m.cache[row]))
	}
	if seq != 1 {
		t.Errorf("seq = %d, want 1", seq)
	}
	if !strings.HasPrefix("- a bulleted item\n"[at:], "a bulleted") {
		t.Errorf("the body named %q, want it to open %q", "- a bulleted item\n"[at:], "a bulleted")
	}
}

// TestOriginAtNamesNothingForAQuotePrefix proves the narrow case the map must
// get right: a row whose first segment is the quote prefix names nothing there,
// and its body beside it names the record's own byte, whatever the prefix holds.
func TestOriginAtNamesNothingForAQuotePrefix(t *testing.T) {
	const answer = "> quoted body text\n"
	log := fakeLog(t, "main", assistantRecord(answer))
	m := modelFor(t, log, 80, 20)
	m.transcript(m.layoutOf().width)

	row, col := rowOf(t, m, "quoted body")
	if col < 2 {
		t.Fatalf("the quote prefix does not open the row: %q", plainRow(m.cache[row]))
	}
	for c := 0; c < col; c++ {
		if _, _, ok := m.originAt(row, c); ok {
			t.Errorf("quote prefix column %d named a rune: %q", c, plainRow(m.cache[row]))
		}
	}
	seq, at, ok := m.originAt(row, col)
	if !ok {
		t.Fatalf("the quoted body named no rune: %q", plainRow(m.cache[row]))
	}
	if seq != 1 {
		t.Errorf("seq = %d, want 1", seq)
	}
	if !strings.HasPrefix(answer[at:], "quoted body") {
		t.Errorf("the quoted body named %q, want it to open %q", answer[at:], "quoted body")
	}
}

// TestOriginAtNamesNothingForAPad proves a column on the ground a row is padded
// out to the content width names no rune.
func TestOriginAtNamesNothingForAPad(t *testing.T) {
	log := fakeLog(t, "main", assistantRecord("short\n"))
	m := modelFor(t, log, 60, 20)
	width := m.layoutOf().width
	m.transcript(width)

	row, _ := rowOf(t, m, "short")
	if _, _, ok := m.originAt(row, width-1); ok {
		t.Errorf("the row's pad column named a rune: %q", plainRow(m.cache[row]))
	}
}

// TestOriginAtMapsAFencedCodeRow proves a code line inside an answer names the
// record's own bytes, so a click on the code names where it was written.
func TestOriginAtMapsAFencedCodeRow(t *testing.T) {
	const answer = "before\n\n```go\nfunc aName() {}\n```\n\nafter\n"
	log := fakeLog(t, "main", assistantRecord(answer))
	m := modelFor(t, log, 80, 24)
	m.transcript(m.layoutOf().width)

	row, col := rowOf(t, m, "aName")
	seq, at, ok := m.originAt(row, col)
	if !ok {
		t.Fatalf("the code row named no rune at row %d col %d", row, col)
	}
	if seq != 1 {
		t.Errorf("seq = %d, want 1", seq)
	}
	if !strings.HasPrefix(answer[at:], "aName()") {
		t.Errorf("the code row named src[%d:] = %q, want it to open %q",
			at, answer[at:], "aName()")
	}
	// The fence's language label is paint, not the record's code.
	labelRow, _ := rowOf(t, m, "go")
	if _, _, ok := m.originAt(labelRow, 0); ok {
		t.Errorf("the fence label named a rune: %q", plainRow(m.cache[labelRow]))
	}
}

// TestOriginAtClampsAtTheEdges proves a column past the row, a row past the
// transcript and a negative index all answer false and never panic.
func TestOriginAtClampsAtTheEdges(t *testing.T) {
	log := fakeLog(t, "main", assistantRecord("Here is the answer.\n"))
	m := modelFor(t, log, 60, 20)
	width := m.layoutOf().width
	m.transcript(width)

	for _, c := range []struct {
		name     string
		row, col int
	}{
		{"negative row", -1, 0},
		{"negative col", 0, -1},
		{"row past the transcript", len(m.cache) + 5, 0},
		{"col past the row", 0, width + 100},
	} {
		if _, _, ok := m.originAt(c.row, c.col); ok {
			t.Errorf("%s (%d,%d) named a rune", c.name, c.row, c.col)
		}
	}
	// A cold cache answers false rather than building.
	cold := modelFor(t, log, 60, 20)
	if _, _, ok := cold.originAt(0, 0); ok {
		t.Error("a cold cache named a rune")
	}
}

// TestOriginsCoverEveryRow proves the origin slice is the same length as the
// rows it describes, and every offset is either -1 or inside Msg.Content.
func TestOriginsCoverEveryRow(t *testing.T) {
	const answer = "Plain **bold** text and `code` and a [link](https://example.com/x).\n\n- a bullet\n\n```go\nfunc aName() {}\n```\n"
	log := fakeLog(t, "main", userRecord("draw the view"), assistantRecord(answer))
	m := modelFor(t, log, 60, 30)
	m.transcript(m.layoutOf().width)

	if len(m.cacheOrigins) != len(m.cache) {
		t.Fatalf("origins = %d, rows = %d", len(m.cacheOrigins), len(m.cache))
	}
	for i, o := range m.cacheOrigins {
		if o.seq == noOrigin {
			continue
		}
		if o.seq != 2 {
			t.Errorf("row %d names seq %d, want the answer's 2: %q", i, o.seq, plainRow(m.cache[i]))
		}
		if len(o.offs) != len(m.cache[i]) {
			t.Errorf("row %d: %d offsets for %d segments: %q", i, len(o.offs), len(m.cache[i]), plainRow(m.cache[i]))
		}
		for j, at := range o.offs {
			if at == noOrigin {
				continue
			}
			if at < 0 || at >= len(answer) {
				t.Errorf("row %d seg %d: offset %d is outside the answer", i, j, at)
			}
			// The segment's first rune is the record's rune at that offset.
			seg := m.cache[i][j]
			if seg.Text == "" {
				continue
			}
			held, _ := utf8.DecodeRuneInString(answer[at:])
			painted, _ := utf8.DecodeRuneInString(seg.Text)
			if held != painted {
				t.Errorf("row %d seg %d: answer[%d:] holds %q, painted %q",
					i, j, at, held, painted)
			}
		}
	}
	// A row that is not answer text names no record and no offsets.
	for i, o := range m.cacheOrigins {
		if o.seq != noOrigin {
			continue
		}
		if len(o.offs) != 0 {
			t.Errorf("row %d names no record but carries %d offsets", i, len(o.offs))
		}
	}
}

// TestOriginsSurviveAWidthChange proves a rewrap rebuilds the map and a column
// on the same word still names the same byte of the record.
func TestOriginsSurviveAWidthChange(t *testing.T) {
	const answer = "A sentence long enough to wrap over several rows in a narrow pane.\n"
	log := fakeLog(t, "main", assistantRecord(answer))

	at := map[int]int{}
	for _, cols := range []int{80, 40, 20, 80} {
		m := modelFor(t, log, cols, 20)
		width := m.layoutOf().width
		m.transcript(width)
		row, col := rowOf(t, m, "several")
		seq, byteAt, ok := m.originAt(row, col)
		if !ok {
			t.Fatalf("%d cols: the word named no rune", cols)
		}
		if seq != 1 {
			t.Errorf("%d cols: seq = %d, want 1", cols, seq)
		}
		if !strings.HasPrefix(answer[byteAt:], "several") {
			t.Errorf("%d cols: the word named %q", cols, answer[byteAt:])
		}
		if prev, seen := at[1]; seen && prev != byteAt {
			t.Errorf("%d cols: the word named byte %d, want the %d it named before", cols, byteAt, prev)
		}
		at[1] = byteAt
	}
}

// TestOriginAtCountsCellsNotBytes proves the walk measures painted cells, so a
// row with a wide rune before the click still names the right byte: two cells of
// a CJK glyph cost three bytes in the record.
func TestOriginAtCountsCellsNotBytes(t *testing.T) {
	const answer = "Box: │x│ and 漢字 here\n"
	log := fakeLog(t, "main", assistantRecord(answer))
	m := modelFor(t, log, 80, 20)
	m.transcript(m.layoutOf().width)

	row, col := rowOf(t, m, "here")
	seq, at, ok := m.originAt(row, col)
	if !ok {
		t.Fatalf("the word after a wide rune named no rune: %q", plainRow(m.cache[row]))
	}
	if seq != 1 {
		t.Errorf("seq = %d, want 1", seq)
	}
	if !strings.HasPrefix(answer[at:], "here") {
		t.Errorf("the word named src[%d:] = %q, want it to open %q", at, answer[at:], "here")
	}
	// A wide glyph owns both its cells, so either one names its first byte.
	atWide := strings.Index(answer, "漢")
	wideCol := cells.Cells(answer[:atWide])
	for _, c := range []int{wideCol, wideCol + 1} {
		if _, got, ok := m.originAt(row, c); !ok || got != atWide {
			t.Errorf("cell %d of the wide glyph named %d,%v, want byte %d", c, got, ok, atWide)
		}
	}
}

// TestOriginAtStaysWithTheCache proves a repaint at the same width costs no
// second pass: the rows and the origins are the same slices.
func TestOriginAtStaysWithTheCache(t *testing.T) {
	log := fakeLog(t, "main", assistantRecord("Here is the answer.\n"))
	m := modelFor(t, log, 60, 20)
	width := m.layoutOf().width
	m.transcript(width)
	row, col := rowOf(t, m, "answer")

	seq, at, ok := m.originAt(row, col)
	if !ok {
		t.Fatal("the first read named no rune")
	}
	rows, origins := m.cache, m.cacheOrigins
	m.transcript(width)
	if &m.cache[0][0] != &rows[0][0] || &m.cacheOrigins[0] != &origins[0] {
		t.Error("a repaint at the same width rebuilt the cache")
	}
	seq2, at2, ok := m.originAt(row, col)
	if !ok || seq2 != seq || at2 != at {
		t.Errorf("the second read named %d,%d; the first named %d,%d", seq2, at2, seq, at)
	}
}
