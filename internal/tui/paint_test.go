package tui

import (
	"bytes"
	"dm/internal/segment"
	"dm/internal/theme"
	"strings"
	"testing"
)

// Raw writes a row of text the caller already painted: it clips the text by its
// visible cells and writes it as it is, forcing no foreground and no ground.
// The pane that hands the screen rows another renderer painted stands on it.
func TestRawWritesPaintedTextAsItIs(t *testing.T) {
	const painted = "\x1b[0;38;2;95;175;95mdone\x1b[0m"

	f := NewScreen(6, 1)
	f.Raw(0, 0, painted)

	got := string(f.Bytes())
	if !strings.Contains(got, painted) {
		t.Fatalf("the raw run did not go out as it came: %q", got)
	}
	// The row opens with the caller's text: a painted run in front of it would
	// repaint what the caller already set, and segment.Write always writes a
	// foreground and a ground.
	if !strings.HasPrefix(got, "\x1b[1;1H"+painted) {
		t.Fatalf("the screen put its own bytes before the raw run: %q", got)
	}
	// The row is still padded to the frame's last column, as every row is.
	if n := DisplayWidth(StripStyles(got)); n != 6 {
		t.Fatalf("the raw row ends at %d cells, want 6: %q", n, StripStyles(got))
	}
}

// Raw clips by visible cells, never by bytes: an escape costs no cell, and the
// escapes before the cut stay, so a clipped line keeps its colour.
func TestRawClipsByVisibleCells(t *testing.T) {
	const painted = "\x1b[0;38;2;95;175;95mdone and more\x1b[0m"

	f := NewScreen(4, 1)
	f.Raw(0, 0, painted)

	got := string(f.Bytes())
	if text := StripStyles(got); text != "done" {
		t.Fatalf("the clipped row reads %q, want the first four cells", text)
	}
	if !strings.HasPrefix(got, "\x1b[1;1H\x1b[0;38;2;95;175;95m") {
		t.Fatalf("the clipped row lost the colour it was painted with: %q", got)
	}
}

// A row may carry both kinds of run: the screen paints the table's segments and
// writes the painted text beside them, each in its own place.
func TestRowAndRawShareARow(t *testing.T) {
	old := theme.CurrentDepth()
	theme.SetDepth(theme.TrueColor)
	defer theme.SetDepth(old)

	f := NewScreen(20, 1)
	f.Row(0, 0, []segment.Seg{{Text: "rail"}})
	f.Raw(4, 0, "\x1b[0;38;2;95;175;95mdone\x1b[0m")

	got := string(f.Bytes())
	var rail bytes.Buffer
	segment.Write(&rail, segment.Seg{Text: "rail"})
	for _, want := range []string{rail.String(), "\x1b[0;38;2;95;175;95mdone\x1b[0m"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the row is missing %q: %q", want, got)
		}
	}
	if text := StripStyles(got); !strings.HasPrefix(text, "raildone") {
		t.Fatalf("the runs are not side by side: %q", text)
	}
}
