package client

import (
	"testing"

	"dm/internal/configdoc"
	"dm/internal/testutil"
	"dm/internal/wire"
)

// scrollLayoutKey is the key the main keymap binds scroll-layout to. The brief
// fixes the choice in the report; this file reads it off the keymap so a remap
// of the default fails the test here and nowhere else.
func scrollLayoutKey(t *testing.T) string {
	t.Helper()
	key := builtinKeymap().Key("main", "scroll-layout")
	if key == "" {
		t.Fatal("the main keymap binds no key to scroll-layout")
	}
	return key
}

// TestScrollLayoutKeySendsNoOnField: the key sends exactly one scroll-layout
// request with the focused pane as target and no on field, so the server
// toggles. The key disarms after it runs, and the second press sends the same
// request: in scroll mode the flag lives in the session, not the client.
func TestScrollLayoutKeySendsNoOnField(t *testing.T) {
	t.Parallel()
	key := scrollLayoutKey(t)
	tui, got := clientTUI(t, nil)

	tui.arm()
	feed(tui, key)
	m := testutil.NextMsg(t, got)
	if m.Type != "req" || m.Action != "scroll-layout" {
		t.Fatalf("the scroll-layout key sent %+v, want a scroll-layout request", m)
	}
	if m.On != nil {
		t.Fatalf("scroll-layout sent on = %v, want no on field so the server toggles", *m.On)
	}
	if m.Target != "a" || tui.armed {
		t.Fatalf("scroll-layout: target=%q armed=%v, want the focused pane and armed off", m.Target, tui.armed)
	}
	testutil.NoMsg(t, got)

	// The reply's snapshot carries the flag. A second press sends the same
	// request: the client caches nothing and the server decides the new state.
	next := *tui.snap
	next.Scroll = true
	tui.apply(wire.Msg{Type: "snapshot", Snap: &next})
	if !tui.snap.Scroll {
		t.Fatal("the snapshot did not put the client in scroll mode")
	}
	tui.arm()
	feed(tui, key)
	m = testutil.NextMsg(t, got)
	if m.Type != "req" || m.Action != "scroll-layout" || m.On != nil {
		t.Fatalf("the key in scroll mode sent %+v, want the same toggling request", m)
	}
	if m.Target != "a" {
		t.Fatalf("scroll-layout in scroll mode targeted %q, want the focused pane a", m.Target)
	}
	testutil.NoMsg(t, got)
}

// TestCommandPaletteCarriesScrollLayout: the palette row falls out of the
// keymap binding. The row's name is the action, its key the bound key and its
// hint the configdoc description, so no separate palette table row exists to
// drift.
func TestCommandPaletteCarriesScrollLayout(t *testing.T) {
	t.Parallel()
	key := scrollLayoutKey(t)
	tui, _ := switcherTUI(t)
	var found bool
	for _, c := range commandPaletteCommands(tui.km()) {
		if c.Action != "scroll-layout" {
			continue
		}
		found = true
		if c.Name != "scroll-layout" {
			t.Fatalf("row name = %q, want scroll-layout", c.Name)
		}
		if c.Key != key {
			t.Fatalf("row key = %q, want the bound key %q", c.Key, key)
		}
		if c.Hint != configdoc.ActionDesc["scroll-layout"] {
			t.Fatalf("row hint = %q, want the configdoc description %q", c.Hint, configdoc.ActionDesc["scroll-layout"])
		}
	}
	if !found {
		t.Fatal("commandPaletteCommands carries no scroll-layout row")
	}
}

// TestCommandPaletteInvokesScrollLayout: picking the row through the palette's
// invoke path sends the same request the key does, one scroll-layout with no
// on field, and closes the palette first.
func TestCommandPaletteInvokesScrollLayout(t *testing.T) {
	t.Parallel()
	tui, got := switcherTUI(t)
	// The test tui takes the built-in keymap, and the row is bound there, so
	// the filter finds it.
	if tui.km().Key("main", "scroll-layout") == "" {
		t.Fatal("the built-in main keymap binds no scroll-layout key")
	}
	feed(tui, "\x02K")
	if tui.cp == nil {
		t.Fatal("prefix k did not open the palette")
	}
	feed(tui, "scroll-layout")
	rows := tui.cp.pal.Rows()
	if len(rows) == 0 || rows[0].Action != "scroll-layout" {
		t.Fatalf("the query scroll-layout left rows %+v, want that action first", rows)
	}
	feed(tui, "\r")
	if tui.cp != nil {
		t.Fatal("enter left the palette open")
	}
	m := testutil.NextMsg(t, got)
	if m.Type != "req" || m.Action != "scroll-layout" {
		t.Fatalf("the palette row sent %+v, want a scroll-layout request", m)
	}
	if m.On != nil {
		t.Fatalf("the palette row sent on = %v, want no on field", *m.On)
	}
	if m.Target != "w1p1" {
		t.Fatalf("the palette row targeted %q, want the focused pane w1p1", m.Target)
	}
	testutil.NoMsg(t, got)
}
