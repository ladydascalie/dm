package sinview

// The transcript's tests: the conversation rows the model reads from a session
// log, without the loop and without a terminal.

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"dm/internal/cells"
	"dm/internal/segment"
	"dm/internal/sin"
	"dm/internal/tui"
)

// TestTranscriptShowsThePair pins the shape of one turn: the typed line in a
// focus band, the answer as plain text, and the call and result as one block.
func TestTranscriptShowsThePair(t *testing.T) {
	log := fakeLog(t, "main",
		userRecord("draw the view"),
		assistantRecord("Here is the answer.", call("c1", "Read", `{"path":"internal/sinview/paint.go"}`)),
		toolResult("c1", "Read", "package sinview"),
	)
	m := modelFor(t, log, 60, 20)
	view := m.view()
	for _, want := range []string{"draw the view", "Here is the answer.", "Read", "internal/sinview/paint.go", "package sinview"} {
		if !strings.Contains(view, want) {
			t.Errorf("the transcript is missing %q:\n%s", want, view)
		}
	}
}

// TestTranscriptBandCoversTheContentWidth pins the user turn as a filled band:
// the focus ground reaches the last content cell, and the margins stay ground.
func TestTranscriptBandCoversTheContentWidth(t *testing.T) {
	log := fakeLog(t, "main", userRecord("draw the view"))
	m := modelFor(t, log, 60, 20)
	l := m.layoutOf()
	grid := testutilGrid(t, m)

	band := 0
	for y := l.bodyTop; y < l.bodyTop+l.bodyRows; y++ {
		if !sameRGB(grid.Cell(l.margin, y).Style.Bg, th.Palette.RailFocusBG) {
			continue
		}
		band++
		for x := l.margin; x < l.margin+l.width; x++ {
			if !sameRGB(grid.Cell(x, y).Style.Bg, th.Palette.RailFocusBG) {
				t.Fatalf("band row %d: cell %d has ground %+v, want the focus ground", y, x, grid.Cell(x, y).Style.Bg)
			}
		}
		if sameRGB(grid.Cell(0, y).Style.Bg, th.Palette.RailFocusBG) {
			t.Errorf("band row %d paints the left margin", y)
		}
	}
	if band != 3 {
		t.Fatalf("the turn took %d band rows, want the two pads and the text", band)
	}
}

// TestTranscriptGapsTheTurns pins the row shape around a human turn: a blank
// ground row, the three band rows, a second blank, then the answer. The read is
// off the grid, so a paint that drops the gap fails here.
func TestTranscriptGapsTheTurns(t *testing.T) {
	const answer = "Here is the answer."
	cases := []struct {
		name string
		recs []sin.Record
		want []string // body rows, top to bottom: a band row, "blank", or text
	}{
		{
			// A plain answer ends flush, so the gap above the turn is new.
			name: "after an answer",
			recs: []sin.Record{
				assistantRecord("the first answer"),
				userRecord("draw the view"),
				assistantRecord(answer),
			},
			want: []string{"the first answer", "blank", "band", "draw the view", "band", "blank", answer},
		},
		{
			// A command block ends with a blank row already, so the gap above
			// the turn does not double it.
			name: "after a command",
			recs: []sin.Record{
				sin.Record{Kind: "cmd", Note: "git status", Body: "clean\n"},
				userRecord("draw the view"),
				assistantRecord(answer),
			},
			want: []string{"!git status", "clean", "blank", "band", "draw the view", "band", "blank", answer},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// The frame is sized so the body holds the conversation and no
			// ground above it, and every row read is a painted row.
			m := modelFor(t, fakeLog(t, "main", c.recs...), 60, len(c.want)+4)
			l := m.layoutOf()
			grid := testutilGrid(t, m)
			if l.bodyRows != len(c.want) {
				t.Fatalf("body is %d rows, want the %d the case paints", l.bodyRows, len(c.want))
			}
			band := 0
			for i, want := range c.want {
				y := l.bodyTop + i
				var b strings.Builder
				for x := l.margin; x < l.margin+l.width; x++ {
					b.WriteString(grid.Cell(x, y).Content)
				}
				text := strings.TrimSpace(b.String())
				bg := grid.Cell(l.margin, y).Style.Bg
				switch {
				case sameRGB(bg, th.Palette.RailFocusBG):
					band++
					if band > 3 {
						t.Fatalf("row %d is band row %d, want the band's three", i, band)
					}
					if want == "band" {
						if text != "" {
							t.Errorf("row %d: band pad holds %q", i, text)
						}
						continue
					}
					if want == "blank" {
						t.Fatalf("row %d: a blank ground row has the focus ground", i)
					}
				default:
					if !sameRGB(bg, th.Palette.RailBG) {
						t.Fatalf("row %d: ground is %+v, want the rail ground", i, bg)
					}
					if want == "band" {
						t.Fatalf("row %d: a band row has the rail ground", i)
					}
				}
				wantText := want
				if want == "blank" {
					wantText = ""
				}
				if text != wantText {
					t.Errorf("row %d: %q, want %q", i, text, want)
				}
			}
			if band != 3 {
				t.Errorf("the turn took %d band rows, want the two pads and the line", band)
			}
		})
	}
}

// TestRunningBlockNamesItsAge pins the label of a call with no result: the wait
// as the operator asks it, in the coarsest unit that is still honest. A call
// whose stamp is missing still says it is running and invents no age.
func TestRunningBlockNamesItsAge(t *testing.T) {
	cases := []struct {
		name  string
		start time.Time
		want  string
	}{
		{"under a second", time.Date(2025, 1, 2, 3, 4, 47, 400_000_000, time.UTC), "running"},
		{"seconds", time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC), "running for 42s"},
		{"minutes", time.Date(2025, 1, 2, 3, 0, 0, 0, time.UTC), "running for 4m"},
		{"hours carry their minutes", time.Date(2025, 1, 2, 0, 19, 0, 0, time.UTC), "running for 2h45m"},
	}
	now := time.Date(2025, 1, 2, 3, 4, 47, 0, time.UTC)
	for _, c := range cases {
		if got := runningLine(c.start, now); got != c.want {
			t.Errorf("%s: runningLine = %q, want %q", c.name, got, c.want)
		}
	}
	if got := runningLine(time.Time{}, now); got != "running" {
		t.Errorf("a call with no stamp reads %q, want plain \"running\"", got)
	}
}

// TestRunningBlockAgeReachesTheFrame proves the age is in the painted rows and
// that it advances. The bug this pins: a transcript cached on the log's record
// count froze the label at its first render, so a long call said "running for
// 0s" until it finished.
func TestRunningBlockAgeReachesTheFrame(t *testing.T) {
	log := fakeLog(t, "main",
		userRecord("go"),
		assistantRecord("", call("c1", "bash", `{"command":"sleep 90"}`)),
	)
	m := modelFor(t, log, 60, 20)

	m.now = time.Date(2025, 1, 2, 3, 4, 47, 0, time.UTC)
	if view := m.view(); !strings.Contains(view, "running for 42s") {
		t.Fatalf("the block does not name its age:\n%s", view)
	}
	// No record is appended between these two frames: the age alone moves.
	m.now = time.Date(2025, 1, 2, 3, 8, 47, 0, time.UTC)
	if view := m.view(); !strings.Contains(view, "running for 4m") {
		t.Fatalf("the cached block kept its first age:\n%s", view)
	}
}

// TestToolRunningNoOutputAndCap pins the three states of a block, and ctrl+o
// lifting the cap.
func TestToolRunningNoOutputAndCap(t *testing.T) {
	var many strings.Builder
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&many, "line %d\n", i)
	}
	log := fakeLog(t, "main",
		userRecord("go"),
		assistantRecord("", call("c1", "Read", `{"path":"a.go"}`)),
		assistantRecord("", call("c2", "bash", `{"command":"true"}`)),
		toolResult("c2", "bash", ""),
		assistantRecord("", call("c3", "bash", `{"command":"seq 30"}`)),
		toolResult("c3", "bash", many.String()),
	)
	m := modelFor(t, log, 60, 30)
	view := m.view()
	for _, want := range []string{"running", "(no output)", "… 18 more lines"} {
		if !strings.Contains(view, want) {
			t.Errorf("the transcript is missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "line 29") {
		t.Errorf("the capped block shows the last line:\n%s", view)
	}

	m.key(tui.Key{Name: "ctrl+o"})
	view = m.view()
	if !strings.Contains(view, "line 29") {
		t.Errorf("ctrl+o did not lift the cap:\n%s", view)
	}
	if strings.Contains(view, "more lines") {
		t.Errorf("the expanded block still carries the cap line:\n%s", view)
	}
}

// TestThinkingIsBehindCtrlT pins the reasoning: hidden by default, shown on
// ctrl+t, and hidden again on the second press.
func TestThinkingIsBehindCtrlT(t *testing.T) {
	log := fakeLog(t, "main",
		userRecord("go"),
		sin.Record{Kind: "think", Body: "weighing the two options"},
		assistantRecord("the answer"),
	)
	m := modelFor(t, log, 60, 20)
	if view := m.view(); strings.Contains(view, "weighing the two options") {
		t.Fatalf("thinking showed by default:\n%s", view)
	}
	m.key(tui.Key{Name: "ctrl+t"})
	if view := m.view(); !strings.Contains(view, "weighing the two options") || !strings.Contains(view, "⋯ thinking") {
		t.Fatalf("ctrl+t did not show the thinking:\n%s", view)
	}
	m.key(tui.Key{Name: "ctrl+t"})
	if view := m.view(); strings.Contains(view, "weighing the two options") {
		t.Fatalf("the second ctrl+t did not hide the thinking:\n%s", view)
	}
}

// TestCmdFoldAndImageLabel pins the other records the log holds: a local
// command, a fold, and a turn's image label.
func TestCmdFoldAndImageLabel(t *testing.T) {
	log := fakeLog(t, "main",
		userRecord("look", "/tmp/shot.png"),
		sin.Record{Kind: "cmd", Note: "git status", Body: "clean\n"},
		sin.Record{Kind: "compact", Note: "4", Body: strings.Repeat("x", 100)},
	)
	m := modelFor(t, log, 60, 20)
	view := m.view()
	for _, want := range []string{"1 image", "shot.png", "!git status", "clean", "⟲ folded 4 messages"} {
		if !strings.Contains(view, want) {
			t.Errorf("the transcript is missing %q:\n%s", want, view)
		}
	}
}

// TestTranscriptRowsFillTheContentWidth pins every body row to the content
// width, so the renderer never leaves a hole beside a row.
func TestTranscriptRowsFillTheContentWidth(t *testing.T) {
	log := fakeLog(t, "main",
		userRecord("draw the view"),
		assistantRecord("a long answer that wraps across the content column because it is longer than sixty cells", call("c1", "Read", `{"path":"a.go"}`)),
		toolResult("c1", "Read", "package sinview\nfunc x() {}\n"),
	)
	for _, size := range [][2]int{{60, 20}, {40, 12}, {20, 8}, {8, 6}} {
		m := modelFor(t, log, size[0], size[1])
		l := m.layoutOf()
		for y, row := range m.frame() {
			if got := segment.SegCells(row.segs); got != size[0] {
				t.Errorf("%dx%d row %d: %d cells, want %d", size[0], size[1], y, got, size[0])
			}
		}
		rows := m.body(l)
		if len(rows) != l.bodyRows {
			t.Errorf("%dx%d: body is %d rows, want %d", size[0], size[1], len(rows), l.bodyRows)
		}
	}
}

// TestLiveStreamDrainsOnATick pins the streaming path: the turn's chunks reach
// the view through the buffer on a tick, not through the model's own key path.
func TestLiveStreamDrainsOnATick(t *testing.T) {
	log := fakeLog(t, "main", userRecord("go"))
	m := modelFor(t, log, 60, 20)
	buf := &streamBuffer{}
	m.stream = buf
	m.busy = true
	buf.start()
	buf.pushText("streamed ")
	buf.pushThink("reasoning")
	m.tick()
	if m.live != "streamed " || m.think != "reasoning" {
		t.Fatalf("tick left live %q think %q", m.live, m.think)
	}
	if view := m.view(); !strings.Contains(view, "streamed") {
		t.Fatalf("the streamed text is not in the frame:\n%s", view)
	}
	// The model's own answer is in the log now, so the step drops the tail and
	// the frame shows it once.
	buf.step(sin.Turn{Kind: "tool", Name: "bash"})
	m.tick()
	if m.live != "" {
		t.Fatalf("step left the streamed tail %q", m.live)
	}
}

// TestSettledTurnDropsTheStaleTail pins the end of a turn: a chunk the last tick
// did not drain is dropped when the turn settles, so the next tick cannot paint
// the answer a second time beside the copy the log now holds.
func TestSettledTurnDropsTheStaleTail(t *testing.T) {
	log := fakeLog(t, "main", userRecord("go"))
	m := modelFor(t, log, 60, 20)
	buf := &streamBuffer{}
	m.stream = buf
	m.busy = true
	buf.start()
	buf.pushText("the answer, already written to the log")
	// No tick between the chunk and the turn settling.
	m.apply(turnDone{})
	m.tick()
	if m.live != "" {
		t.Fatalf("the settled turn drained its stale tail: %q", m.live)
	}
	if view := m.view(); strings.Count(view, "already written to the log") > 0 {
		t.Fatalf("the stale tail is still painted:\n%s", view)
	}
}

// TestGatePaintsAsOneDimLine pins the gate record's row: one line in the rail
// dim, naming the answer and the block a Continue bought, and inside the
// content width like every other row.
func TestGatePaintsAsOneDimLine(t *testing.T) {
	const question = "The turn has run 24 rounds. Continue for 24 more, or hand off?"
	m := modelFor(t, fakeLog(t, "main",
		userRecord("go"),
		assistantRecord("", call("c1", "Read", `{}`)),
		toolResult("c1", "Read", "ok"),
		sin.Record{Kind: "gate", Note: "continue", Prompt: question, Body: "picked: Continue"},
		sin.Record{Kind: "gate", Note: "hand off", Prompt: "The turn has run 48 rounds. Continue for 48 more, or hand off?", Body: "picked: Hand off"},
	), 72, 30)

	view := m.view()
	for _, want := range []string{"⤷ gate: continue, 24 more rounds", "⤷ gate: hand off"} {
		if !strings.Contains(view, want) {
			t.Fatalf("the transcript is missing %q:\n%s", want, view)
		}
	}

	grid := testutilGrid(t, m)
	if c := cellOfText(t, grid, "⤷"); !sameRGB(c.Style.Fg, th.Palette.RailDim) {
		t.Fatalf("the gate line = %+v, want the rail dim", c)
	}
	// The line is one row, and its ink ends inside the content columns.
	l := m.layoutOf()
	y := rowFor(t, grid, "⤷ gate: continue")
	if col := len([]rune(grid.Text(y)[:strings.Index(grid.Text(y), "⤷")])); col != l.margin {
		t.Fatalf("the glyph starts at %d, want the margin %d", col, l.margin)
	}
	if ink := cells.Cells(strings.TrimRight(grid.Text(y), " ")); ink > l.margin+l.width {
		t.Fatalf("the row inks %d cells, past the content width (%d + %d)", ink, l.margin, l.width)
	}
}

// TestGateLineWrapsInsideTheContentWidth proves a narrow frame wraps the gate
// line rather than overflowing: every row it renders is the content width.
func TestGateLineWrapsInsideTheContentWidth(t *testing.T) {
	const question = "The turn has run 24 rounds. Continue for 24 more, or hand off?"
	line := gateLine(sin.Record{Kind: "gate", Note: "continue", Prompt: question})
	if line != "⤷ gate: continue, 24 more rounds" {
		t.Fatalf("gateLine = %q", line)
	}

	m := modelFor(t, fakeLog(t, "main", userRecord("go"),
		sin.Record{Kind: "gate", Note: "continue", Prompt: question, Body: "picked: Continue"},
	), 72, 30)
	rows := m.textRows(line, 24, th.Palette.RailDim)
	if len(rows) < 2 {
		t.Fatalf("the line took %d rows at 24 columns, want a wrap", len(rows))
	}
	for i, row := range rows {
		if got := cells.Cells(plainRow(row)); got != 24 {
			t.Fatalf("row %d = %d cells, want the content width", i, got)
		}
	}
}

// TestGateBlockReadsTheBlockFromTheQuestion pins the two units a Continue buys:
// rounds at the boundary, and tokens at the cap.
func TestGateBlockReadsTheBlockFromTheQuestion(t *testing.T) {
	cases := []struct {
		question, want string
		ok             bool
	}{
		{"The turn has run 24 rounds. Continue for 24 more, or hand off?", "24 more rounds", true},
		{"The turn has spent 1100 tokens of its 1000. Continue for 1000 more, or hand off?", "1000 more tokens", true},
		{"hand off?", "", false},
	}
	for _, tc := range cases {
		got, ok := gateBlock(tc.question)
		if got != tc.want || ok != tc.ok {
			t.Errorf("gateBlock(%q) = %q, %v, want %q, %v", tc.question, got, ok, tc.want, tc.ok)
		}
	}
}

// failRecord is one failed turn: the source that raised it and the full error
// text the log keeps for --stats.
func failRecord(source, text string) sin.Record {
	return sin.Record{Kind: "fail", Note: source, Body: text}
}

// TestTranscriptPaintsAFailedTurn pins the abort line: a fail record after a
// user band paints one row in the error ink, naming the source that stopped the
// turn, and the provider's own error text stays out of the transcript.
func TestTranscriptPaintsAFailedTurn(t *testing.T) {
	log := fakeLog(t, "main",
		userRecord("run the long job"),
		failRecord("provider", "context canceled: the operator pressed esc"),
	)
	m := modelFor(t, log, 72, 30)

	view := m.view()
	if !strings.Contains(view, "✕ provider") {
		t.Fatalf("the transcript is missing the failed-turn line:\n%s", view)
	}
	// The Body is the log's, not the row's.
	if strings.Contains(view, "context canceled") {
		t.Fatalf("the transcript paints the raw error text:\n%s", view)
	}

	grid := testutilGrid(t, m)
	mark := cellOfText(t, grid, "✕")
	if !sameRGB(mark.Style.Fg, th.States["error"].Colour) {
		t.Fatalf("the fail mark paints %v, want the error ink %v", mark.Style.Fg, th.States["error"].Colour)
	}
	if !sameRGB(mark.Style.Bg, th.Palette.RailBG) {
		t.Errorf("the fail line's ground is %v, want the rail ground", mark.Style.Bg)
	}
	// The source reads in the same ink: one line, one meaning.
	src := cellOfText(t, grid, "provider")
	if !sameRGB(src.Style.Fg, th.States["error"].Colour) {
		t.Errorf("the source paints %v, want the error ink", src.Style.Fg)
	}
	// The mark starts at the content margin, so the row is a turn row and not a
	// stray at the pane's edge.
	l := m.layoutOf()
	y := rowFor(t, grid, "✕ provider")
	if col := len([]rune(grid.Text(y)[:strings.Index(grid.Text(y), "✕")])); col != l.margin {
		t.Fatalf("the mark starts at %d, want the margin %d", col, l.margin)
	}
}

// TestTranscriptFailedTurnWithNoSource pins the empty Note: the record still
// paints its mark, so a failure never renders as nothing, and the row invents no
// words of its own. The check is exact, because a bare "contains the mark" would
// pass on a row carrying anything after it.
func TestTranscriptFailedTurnWithNoSource(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main",
		userRecord("go"),
		failRecord("", "some provider text"),
	), 72, 30)

	l := m.layoutOf()
	grid := testutilGrid(t, m)
	y := rowFor(t, grid, "✕")
	// From the content margin, so the check is the row's text and not the
	// pane's margin cell.
	row := strings.TrimRight(grid.Text(y)[l.margin:], " ")
	if want := "✕"; row != want {
		t.Fatalf("the failed row reads %q, want exactly %q", row, want)
	}
	if strings.Contains(m.view(), "some provider text") {
		t.Fatalf("the transcript paints the raw error text:\n%s", m.view())
	}
}

// TestFailedTurnRowFillsTheContentWidth pins the fail row to the same width rule
// every other body row follows: the renderer never leaves a hole beside it, and
// a long source wraps rather than running past the content columns.
func TestFailedTurnRowFillsTheContentWidth(t *testing.T) {
	long := strings.Repeat("source-", 20)
	for _, size := range [][2]int{{72, 30}, {40, 12}, {20, 8}, {8, 6}} {
		m := modelFor(t, fakeLog(t, "main",
			userRecord("go"),
			failRecord(long, "text"),
		), size[0], size[1])
		l := m.layoutOf()
		for y, row := range m.frame() {
			if got := segment.SegCells(row.segs); got != size[0] {
				t.Errorf("%dx%d row %d: %d cells, want %d", size[0], size[1], y, got, size[0])
			}
		}
		rows := m.body(l)
		if len(rows) != l.bodyRows {
			t.Errorf("%dx%d: body is %d rows, want %d", size[0], size[1], len(rows), l.bodyRows)
		}
		// A wrapped source keeps the error ink on every row, not only the one
		// the mark lands on: the line is one statement even where it wraps.
		grid := testutilGrid(t, m)
		_, gridRows := grid.Size()
		for y := 0; y < gridRows; y++ {
			if !strings.Contains(grid.Text(y), "source") {
				continue
			}
			if got := grid.Cell(l.margin, y).Style.Fg; !sameRGB(got, th.States["error"].Colour) {
				t.Errorf("%dx%d row %d: a wrapped source paints %v, want the error ink", size[0], size[1], y, got)
			}
		}
	}
}

// TestAbortedTurnKeepsTheFooterNotice pins the two surfaces apart: the abort
// paints its line in the transcript and the footer still says "turn aborted",
// because the footer is the freshness channel and the line is the record.
func TestAbortedTurnKeepsTheFooterNotice(t *testing.T) {
	m := newModel("main")
	fake := &fakeChat{block: true, started: make(chan struct{})}
	m.agent = fake
	typeLine(m, "long job")
	cmds := m.key(tui.Key{Name: "enter"})
	done := make(chan any, 1)
	go func() { done <- cmds[0].Read() }()
	<-fake.started
	m.key(tui.Key{Name: "esc"})
	select {
	case msg := <-done:
		m.apply(msg)
	case <-time.After(time.Second):
		t.Fatal("esc did not cancel the turn")
	}

	l := m.layoutOf()
	if l.footer < 0 {
		t.Fatalf("%dx%d: the frame has no footer", m.cols, m.rows)
	}
	footer := strings.Split(m.view(), "\n")[l.footer]
	if !strings.Contains(footer, "turn aborted") {
		t.Fatalf("footer = %q, want the abort notice", footer)
	}
}

// TestTranscriptPaintsAnAbortedTurn pins the abort row: the operator's stop is
// its own line in the quiet ink, never the error mark, so a replay does not
// read as a failure the harness raised.
func TestTranscriptPaintsAnAbortedTurn(t *testing.T) {
	log := fakeLog(t, "main",
		userRecord("run the long job"),
		sin.Record{Kind: "abort", Note: "turn aborted by the operator",
			Msg: &sin.Message{Role: "user", Content: "the message the model reads"}},
	)
	m := modelFor(t, log, 72, 30)

	view := m.view()
	if !strings.Contains(view, "⤷ turn aborted by the operator") {
		t.Fatalf("the transcript is missing the abort line:\n%s", view)
	}
	// The message the model reads stays out of the row.
	if strings.Contains(view, "the message the model reads") {
		t.Fatalf("the transcript paints the model's abort message:\n%s", view)
	}
	grid := testutilGrid(t, m)
	mark := cellOfText(t, grid, "⤷")
	if !sameRGB(mark.Style.Fg, th.Palette.RailDim) {
		t.Fatalf("the abort row paints %v, want the rail dim %v", mark.Style.Fg, th.Palette.RailDim)
	}
	if strings.Contains(view, th.States["error"].Glyph+" ") {
		t.Fatalf("the abort row paints the error mark:\n%s", view)
	}
}

// TestTranscriptPaintsASweepInQuietInk pins the sweep row: a pane the sweep
// closed at start is the harness doing its job, so the line takes the quiet ink
// and never the error mark, and no reader can take a normal start for a fault.
func TestTranscriptPaintsASweepInQuietInk(t *testing.T) {
	log := fakeLog(t, "main",
		sin.Record{Kind: "sweep", Note: "pane w1p4: closed, the owner is dead: 20260101-111111 (pid 42, /state/x.jsonl)"},
		userRecord("hi"),
	)
	m := modelFor(t, log, 72, 30)

	view := m.view()
	if !strings.Contains(view, "⤷ sweep: pane w1p4: closed") {
		t.Fatalf("the transcript is missing the sweep line:\n%s", view)
	}
	if strings.Contains(view, th.States["error"].Glyph+" ") {
		t.Fatalf("the sweep row paints the error mark:\n%s", view)
	}
	grid := testutilGrid(t, m)
	mark := cellOfText(t, grid, "⤷")
	if !sameRGB(mark.Style.Fg, th.Palette.RailDim) {
		t.Fatalf("the sweep row paints %v, want the rail dim %v", mark.Style.Fg, th.Palette.RailDim)
	}
	// A sweep record is not a failure, so the failure count must not see it.
	if got := sin.BuildStats(log.Transcript()).Timeline("main").Failures; len(got) != 0 {
		t.Fatalf("the sweep record counted as %d failures: %+v", len(got), got)
	}
}
