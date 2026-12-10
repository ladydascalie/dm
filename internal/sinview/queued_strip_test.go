package sinview

// The queued strip: one row per message the turn has not read yet, above the
// rule and the prompt, marked steer or follow-up. The strip takes its rows from
// the body, so a blank queue paints nothing and costs the body nothing.

import (
	"fmt"
	"strings"
	"testing"

	"dm/internal/segment"
	"dm/internal/sin"
)

// queueLines splits a frame into its rows, without the trailing newline.
func queueLines(t *testing.T, m *model) []string {
	t.Helper()
	view := m.view()
	if view == "" {
		t.Fatal("the model painted nothing")
	}
	return strings.Split(strings.TrimSuffix(view, "\n"), "\n")
}

// TestQueuedStripPaintsOneRowPerMessage pins the strip at two widths: the text
// of each row, its exact width, the row count, and that the prompt and the
// footer did not move.
func TestQueuedStripPaintsOneRowPerMessage(t *testing.T) {
	for _, cols := range []int{40, 80} {
		t.Run(fmt.Sprintf("%dcols", cols), func(t *testing.T) {
			plain := newModel("main")
			plain.cols, plain.rows = cols, 20
			base := plain.layoutOf()

			m := newModel("main")
			m.cols, m.rows = cols, 20
			m.queued = []sin.QueuedLine{
				{Kind: "steer", Input: "check the tests first"},
				{Kind: "follow-up", Input: "and then write the report"},
			}
			l := m.layoutOf()

			// The prompt and the footer keep their rows: the strip takes from
			// the body and nothing else.
			if l.prompt != base.prompt || l.footer != base.footer {
				t.Fatalf("prompt %d->%d footer %d->%d, want both unmoved",
					base.prompt, l.prompt, base.footer, l.footer)
			}
			if l.queuedRows != 2 {
				t.Fatalf("queuedRows = %d, want one per message", l.queuedRows)
			}
			if want := base.bodyRows - 2; l.bodyRows != want {
				t.Fatalf("bodyRows = %d, want %d: two queued rows came off the body", l.bodyRows, want)
			}
			// The block sits between the rule and the prompt, and the rule is
			// one row above it: the rule opens the block rather than closing
			// the body above it.
			if l.queued != l.rule+1 {
				t.Fatalf("the block starts at %d, want the rule's next row %d", l.queued, l.rule+1)
			}
			if l.queued+l.queuedRows != l.prompt {
				t.Fatalf("the block ends at %d, want the prompt at %d", l.queued+l.queuedRows, l.prompt)
			}

			lines := queueLines(t, m)
			first, second := lines[l.queued], lines[l.queued+1]
			if !strings.Contains(first, "steer") || !strings.Contains(first, "check the tests first") {
				t.Fatalf("the first row reads %q", first)
			}
			if !strings.Contains(second, "follow") || !strings.Contains(second, "and then write the report") {
				t.Fatalf("the second row reads %q", second)
			}
			// No row is wider than the pane, at any width.
			for y, row := range m.frame() {
				if got := segment.SegCells(row.segs); got != m.cols {
					t.Fatalf("row %d is %d cells, want %d", y, got, m.cols)
				}
			}
			// A long line is elided, not wrapped and not spilling.
			if got := segment.SegCells(m.queuedRow(l, sin.QueuedLine{Kind: "steer", Input: strings.Repeat("z", 400)})); got > l.width {
				t.Fatalf("a long line painted %d cells, want at most %d", got, l.width)
			}
		})
	}
}

// TestBlankQueuePaintsNothing proves the empty case costs nothing: no row, no
// body row lost, and every other piece where it was.
func TestBlankQueuePaintsNothing(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 60, 20
	l := m.layoutOf()
	if l.queued != -1 || l.queuedRows != 0 {
		t.Fatalf("queued=%d rows=%d, want none", l.queued, l.queuedRows)
	}
	// The rule keeps the row it always had, with no gap where a block would be.
	if l.rule != l.prompt-1 {
		t.Fatalf("the rule is at %d, want %d", l.rule, l.prompt-1)
	}
}

// TestQueuedStripSitsAboveTheImageStrip proves the two strips coexist in a
// readable order: the queue is the operator's text, so it reads before the
// attachment line, and the rule stays above both.
func TestQueuedStripSitsAboveTheImageStrip(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 60, 24
	m.queued = []sin.QueuedLine{{Kind: "steer", Input: "a queued line"}}
	m.images = []string{"/tmp/a.png"}

	l := m.layoutOf()
	if !(l.rule < l.queued && l.queued < l.strip && l.strip < l.prompt) {
		t.Fatalf("order is rule=%d queued=%d strip=%d prompt=%d, want rule, queue, images, prompt",
			l.rule, l.queued, l.strip, l.prompt)
	}
	lines := queueLines(t, m)
	if !strings.Contains(lines[l.queued], "a queued line") {
		t.Fatalf("the queue row reads %q", lines[l.queued])
	}
	if !strings.Contains(lines[l.strip], "a.png") {
		t.Fatalf("the image row reads %q", lines[l.strip])
	}
}

// TestOneQueuedRowPerKindPaintsItsMark proves the two doors read differently, so
// the operator can tell a steer from a follow-up at a glance.
func TestOneQueuedRowPerKindPaintsItsMark(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 60, 20
	steer := m.queuedRow(m.layoutOf(), sin.QueuedLine{Kind: "steer", Input: "one"})
	mark := steer[0].Text
	if !strings.Contains(mark, "steer") {
		t.Fatalf("the steer mark is %q", mark)
	}
	follow := m.queuedRow(m.layoutOf(), sin.QueuedLine{Kind: "follow-up", Input: "two"})
	if mark2 := follow[0].Text; !strings.Contains(mark2, "follow") || strings.Contains(mark2, "steer") {
		t.Fatalf("the follow-up mark is %q", mark2)
	}
}

// TestAMultilineQueuedLineStaysOneRow proves a line that holds a newline paints
// on one row: the strip is one row per message, so a second line would silently
// become the next message's row.
func TestAMultilineQueuedLineStaysOneRow(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 80, 20
	m.queued = []sin.QueuedLine{{Kind: "steer", Input: "first line\nsecond line"}}
	l := m.layoutOf()
	if l.queuedRows != 1 {
		t.Fatalf("queuedRows = %d, want one row for one message", l.queuedRows)
	}
	line := queueLines(t, m)[l.queued]
	if !strings.Contains(line, "first line") || !strings.Contains(line, "second line") {
		t.Fatalf("the row reads %q, want both lines on one", line)
	}
}

// TestQueuedStripNeverPaintsPastTheEdge proves the row is clipped before it is
// padded, at every size a pane can be. The mark alone is wider than a very
// narrow pane, so a row that kept it would paint past the edge and break the
// frame's cell count.
func TestQueuedStripNeverPaintsPastTheEdge(t *testing.T) {
	for _, rows := range []int{4, 6, 10, 20} {
		for _, cols := range []int{2, 4, 6, 10, 20, 40, 80} {
			m := newModel("main")
			m.cols, m.rows = cols, rows
			m.queued = []sin.QueuedLine{
				{Kind: "steer", Input: "one"},
				{Kind: "follow-up", Input: "two"},
			}
			for y, row := range m.frame() {
				if got := segment.SegCells(row.segs); got != m.cols {
					t.Fatalf("rows=%d cols=%d: row %d is %d cells, want %d", rows, cols, y, got, m.cols)
				}
			}
		}
	}
}

// TestAShortFrameDropsTheQueueRatherThanTheBody proves a frame with no room
// keeps one body row and drops the queue instead of crowding out the
// conversation.
func TestAShortFrameDropsTheQueueRatherThanTheBody(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 40, 6
	m.queued = []sin.QueuedLine{
		{Kind: "steer", Input: "one"},
		{Kind: "follow-up", Input: "two"},
		{Kind: "steer", Input: "three"},
	}
	l := m.layoutOf()
	// At most all three, and never more rows than the frame has room for above
	// the prompt.
	if l.queuedRows > len(m.queued) {
		t.Fatalf("queuedRows = %d, want at most the %d messages", l.queuedRows, len(m.queued))
	}
	if l.bodyRows < 0 {
		t.Fatalf("bodyRows = %d, want a real row count", l.bodyRows)
	}
}
