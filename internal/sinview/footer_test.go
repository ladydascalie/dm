package sinview

// The footer is the status row and nothing else: the bill, what the last
// action said, and the turn in flight. The keys live behind /keybindings, so
// the frame spends no cell teaching one.

import (
	"strings"
	"testing"

	"dm/internal/cells"
	"dm/internal/sin"
	"dm/internal/tui"
)

func billedLog(t *testing.T, prompt, completion int, cost float64) *sin.Session {
	t.Helper()
	return fakeLog(t, "main",
		userRecord("go"),
		sin.Record{
			Kind:  "usage",
			Model: "test/model",
			Usage: &sin.Usage{PromptTokens: prompt, CompletionTokens: completion, Cost: cost},
			Chars: &sin.ReqChars{},
		},
	)
}

// TestHeaderCarriesTheIdentityAndTheBill pins the split: the header names where
// and what, and carries the bill. The footer still paints the bill until the
// next unit rewrites it, so this test reads the header and leaves the footer's
// own content where it is.
func TestHeaderCarriesTheIdentityAndTheBill(t *testing.T) {
	m := modelFor(t, billedLog(t, 12000, 10, 0.42), 100, 30)
	m.window = 1048576
	m.workspace = "/home/b/Code/Personal/dm"
	l := m.layoutOf()
	view := strings.Split(m.view(), "\n")
	header := view[l.header]
	if !strings.Contains(header, "dm · model") {
		t.Errorf("header is %q, want the base name then the model", header)
	}
	if !strings.Contains(header, "12k ctx") {
		t.Errorf("header is %q, want the bill", header)
	}
	footer := view[l.footer]
	for _, want := range []string{"12k ctx", "$0.42", "1% of 1M"} {
		if !strings.Contains(footer, want) {
			t.Errorf("footer is %q, missing %q", footer, want)
		}
	}
	// No key is taught on the frame: /keybindings is the one door to them.
	for _, key := range []string{"enter", "esc", "ctrl", "send", "quit", "scroll"} {
		if strings.Contains(footer, key) {
			t.Errorf("footer names the %q key: %q", key, footer)
		}
	}
}

// TestFooterBillReadsTheOpenTurn proves the footer bill is the turn meter: a
// wide pane names the open turn's cost, and a narrow one folds that segment
// away instead of pushing the row past the pane.
func TestFooterBillReadsTheOpenTurn(t *testing.T) {
	log := billedLog(t, 13440, 200, 0.0041)
	m := modelFor(t, log, 100, 30)
	m.window = 1048576
	l := m.layoutOf()
	footer := strings.Split(m.view(), "\n")[l.footer]
	for _, want := range []string{"13k ctx", "$0.00410", "1% of 1M", "turn $"} {
		if !strings.Contains(footer, want) {
			t.Fatalf("footer = %q, missing %q", footer, want)
		}
	}

	// At 40 columns the turn's cost is the segment that goes, so the bill still
	// fits the pane.
	narrow := modelFor(t, log, 40, 30)
	narrow.window = 1048576
	nl := narrow.layoutOf()
	row := strings.Split(narrow.view(), "\n")[nl.footer]
	if strings.Contains(row, "turn $") {
		t.Fatalf("footer at 40 = %q, want the turn segment folded away", row)
	}
	if !strings.Contains(row, "ctx") {
		t.Fatalf("footer at 40 = %q, want the bill", row)
	}
	if got := cells.Cells(strings.TrimRight(row, " ")); got > narrow.cols {
		t.Fatalf("footer at 40 is %d cells, wider than the pane %d", got, narrow.cols)
	}
}

// TestKeybindingsListsTheFrameKeys pins the panel /keybindings opens: every key
// the table names is on screen, reached by typing the command like any other.
func TestKeybindingsListsTheFrameKeys(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main", userRecord("go")), 100, 30)
	typeLine(m, "/keybindings")
	if cmds := m.key(tui.Key{Name: "enter"}); len(cmds) != 0 {
		t.Fatalf("enter returned %d commands, want the panel and no work", len(cmds))
	}
	if len(m.panel) == 0 {
		t.Fatal("enter opened no panel")
	}
	text := strings.Join(m.panel, "\n")
	for _, want := range []string{"keybindings", "the frame", "the session picker", "ctrl+g"} {
		if !strings.Contains(text, want) {
			t.Errorf("the panel is %q, missing %q", text, want)
		}
	}
	for _, section := range keySections {
		for _, k := range section.keys {
			if !strings.Contains(text, k.keys) {
				t.Errorf("the panel does not name %q", k.keys)
			}
			if !strings.Contains(text, k.label) {
				t.Errorf("the panel does not say what %q does", k.keys)
			}
		}
	}
	// A glance, not a place: any other key puts the session back.
	m.key(tui.Key{Name: "x"})
	if m.panel != nil {
		t.Fatal("a key left the panel open")
	}
}
