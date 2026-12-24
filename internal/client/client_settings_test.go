package client

// The settings surface: a form the client builds for itself, opens on the
// running config and answers with a patch of config.kdl.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dm/internal/form"
	"dm/internal/keymap"
	"dm/internal/testutil"
	"dm/internal/wire"
)

// settingsConfigPath writes text to <xdg>/dm/config.kdl and points the client's
// config path at it.
func settingsConfigPath(t *testing.T, text string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	path := filepath.Join(dir, "dm", "config.kdl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// settingsTUI is a client whose keymap comes from the config file at path and
// whose snapshot carries pad, with the settings float open. A file the loader
// refuses still yields the running config it fell back to, so the refusal tests
// read that one.
func settingsTUI(t *testing.T, path string, pad int) (*tui, chan wire.Msg) {
	t.Helper()
	cfg, _ := keymap.LoadPath(path)
	tu, got := switcherTUI(t)
	tu.keymap = cfg
	tu.snap.Pad = pad
	tu.openSettings()
	return tu, got
}

// settingsFieldLabels is the field names in declaration order.
func settingsFieldLabels(v *formView) []string {
	names := make([]string, len(v.form.Fields))
	for i, f := range v.form.Fields {
		names[i] = f.Name
	}
	return names
}

// TestSettingsFieldListAndOpeningValues proves the surface declares the
// eighteen settings in order across its three tabs, that each opens on the value
// the running config holds, and that the theme list is built-in then the theme
// files beside the config, sorted.
func TestSettingsFieldListAndOpeningValues(t *testing.T) {
	path := settingsConfigPath(t, `prefix "ctrl+b"
dashboard-layout "full"
dashboard-peek "right"
glyphs "nerd"
default-fold "fold"
float-shadow "on"
padding 3
tab-min-width 4
tab-max-width 30
window-label "{{.ID}}"
dashboard-preview 70
history-lines 2000
palette-rows 12
shelf-layout "pane"
shelf-rail "bottom"
shelf-size 55
ask-rows 40
ask-cols 120
ask-split 50
`)
	themes := filepath.Join(filepath.Dir(path), "themes")
	if err := os.MkdirAll(themes, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"zen.kdl", "aurora.kdl", "not a theme.kdl"} {
		if err := os.WriteFile(filepath.Join(themes, name), []byte(""), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, _ := keymap.LoadPath(path)
	tu, _ := switcherTUI(t)
	tu.keymap = cfg
	// The server laid the panes out with pad 2 and gives a new window the
	// unfold fold, while the file says padding 3 and fold.
	tu.snap.Pad = 2
	tu.snap.FoldKnown, tu.snap.Fold = true, true
	// Display carries ten rows, so the screen is tall enough for the whole tab
	// and the paint assertion reads every one of them.
	tu.snap.Rows = 50
	tu.openSettings()
	v := tu.form
	if v == nil || !v.local {
		t.Fatal("the settings float did not open as a local form")
	}
	want := []string{
		"theme", "glyphs", "float-shadow", "padding", "tab-min-width",
		"tab-max-width", "dashboard-layout", "dashboard-peek", "dashboard-preview",
		"window-label", "default-fold", "history-lines", "palette-rows",
		"shelf-layout", "shelf-rail", "shelf-size", "ask-rows", "ask-cols", "ask-split",
	}
	if got := settingsFieldLabels(v); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("fields = %v, want %v", got, want)
	}
	if v.form.ID != settingsID || v.form.Title != "Settings" || v.form.AskedBy != "dm" || v.form.Pane != "w1p1" {
		t.Fatalf("form = %+v, want the settings document on the focused pane", v.form)
	}
	if v.pick[settingsTheme] != 0 {
		t.Errorf("theme opens on pick %d, want the first option built-in", v.pick[settingsTheme])
	}
	if got := v.form.Fields[settingsTheme].Options; len(got) != 3 ||
		string(got[0]) != "built-in" || string(got[1]) != "aurora" || string(got[2]) != "zen" {
		t.Errorf("theme options = %v, want built-in then the two theme names", got)
	}
	if got := settingsChoice(v, settingsLayout, ""); got != "full" {
		t.Errorf("dashboard-layout opens on %q, want full", got)
	}
	if got := settingsChoice(v, settingsPeek, ""); got != "right" {
		t.Errorf("dashboard-peek opens on %q, want right", got)
	}
	if got := settingsChoice(v, settingsGlyphs, ""); got != "nerd" {
		t.Errorf("glyphs opens on %q, want nerd", got)
	}
	if got := settingsChoice(v, settingsShelfLayout, ""); got != "pane" {
		t.Errorf("shelf-layout opens on %q, want pane", got)
	}
	if got := settingsChoice(v, settingsShelfRail, ""); got != "bottom" {
		t.Errorf("shelf-rail opens on %q, want bottom", got)
	}
	if got := v.form.Fields[settingsShelfRail].Options; len(got) != 2 ||
		string(got[0]) != "follow" || string(got[1]) != "bottom" {
		t.Errorf("shelf-rail options = %v, want follow and bottom", got)
	}
	// The file says fold; the server published unfold for new windows.
	if got := settingsChoice(v, settingsFold, ""); got != "unfold" {
		t.Errorf("default-fold opens on %q, want the server's unfold", got)
	}
	if !v.on[settingsShadow] {
		t.Error("float-shadow opens off, want on")
	}
	// The server owns the layout padding. The file says 3; the snapshot the
	// panes are drawn from says 2, and 2 is the value on screen.
	if got := v.nums[settingsPadding]; got != 2 {
		t.Errorf("padding opens on %d, want the snapshot's 2", got)
	}
	// The client owns the rest, so each opens on its own config value.
	numbers := []struct {
		name string
		got  int
		want int
	}{
		{"tab-min-width", v.nums[settingsTabMin], 4},
		{"tab-max-width", v.nums[settingsTabMax], 30},
		{"dashboard-preview", v.nums[settingsPreview], 70},
		{"history-lines", v.nums[settingsHistory], 2000},
		{"palette-rows", v.nums[settingsPaletteRows], 12},
		{"shelf-size", v.nums[settingsShelfSize], 55},
		{"ask-rows", v.nums[settingsAskRows], 40},
		{"ask-cols", v.nums[settingsAskCols], 120},
		{"ask-split", v.nums[settingsAskSplit], 50},
	}
	for _, n := range numbers {
		if n.got != n.want {
			t.Errorf("%s opens on %d, want the config's %d", n.name, n.got, n.want)
		}
	}
	if got := v.texts[settingsWindowLabel].String(); got != "{{.ID}}" {
		t.Errorf("window-label opens on %q, want the config's template", got)
	}
	if len(v.form.Fields) != 19 {
		t.Errorf("the form carries %d fields, want 19 and no save note", len(v.form.Fields))
	}
	// The surface splits into three tabs, opens on Display, and every field
	// names one.
	if !v.hasStrip() || len(v.secNames) != 3 {
		t.Fatalf("sections = %v, want the Display, Behaviour and Ask tabs", v.secNames)
	}
	if got := v.secNames; got[0] != "Display" || got[1] != "Behaviour" || got[2] != "Ask" {
		t.Errorf("sections = %v, want Display, Behaviour then Ask", got)
	}
	if v.sec != 0 || v.secNames[v.sec] != "Display" {
		t.Fatalf("the surface opens on section %d, want Display", v.sec)
	}
	for i, f := range v.form.Fields {
		if f.Section == "" {
			t.Errorf("field %q names no section", f.Name)
		}
		if v.fieldSec[i] < 0 || v.fieldSec[i] > 2 {
			t.Errorf("field %q landed in section %d", f.Name, v.fieldSec[i])
		}
	}
	for _, want := range []string{"Settings", "dm"} {
		if !strings.Contains(v.float.Title, want) {
			t.Errorf("border = %q, want %q in it", v.float.Title, want)
		}
	}
	// The float paints the tab on screen and no other, so Display's fields
	// stand alone until the reader moves the strip.
	screen := formScreenText(t, tu)
	for _, want := range []string{"Display", "Behaviour", "Ask", "theme", "tab-min-width", "window-label"} {
		if !strings.Contains(screen, want) {
			t.Errorf("the painted float does not name %q:\n%s", want, screen)
		}
	}
	for _, unwanted := range []string{"history-lines", "ask-rows"} {
		if strings.Contains(screen, unwanted) {
			t.Errorf("the Display tab paints the field %q:\n%s", unwanted, screen)
		}
	}
	v.goSection(1)
	behaviour := formScreenText(t, tu)
	for _, want := range []string{"Behaviour", "default-fold", "history-lines", "shelf-size"} {
		if !strings.Contains(behaviour, want) {
			t.Errorf("the Behaviour tab does not name %q:\n%s", want, behaviour)
		}
	}
	if strings.Contains(behaviour, "window-label") || strings.Contains(behaviour, "ask-rows") {
		t.Errorf("the Behaviour tab paints another tab's field:\n%s", behaviour)
	}
	v.goSection(2)
	ask := formScreenText(t, tu)
	for _, want := range []string{"Ask", "ask-rows", "ask-cols", "ask-split"} {
		if !strings.Contains(ask, want) {
			t.Errorf("the Ask tab does not name %q:\n%s", want, ask)
		}
	}
	if strings.Contains(ask, "history-lines") {
		t.Errorf("the Ask tab paints the Behaviour field history-lines:\n%s", ask)
	}
}

// TestSettingsPaletteRowsKeepsTheValueInForce proves the field carries no upper
// bound of its own: the config node has none, so a config of 60 opens on 60 and
// a submit that moved nothing leaves the file alone instead of writing a cap.
func TestSettingsPaletteRowsKeepsTheValueInForce(t *testing.T) {
	src := "prefix \"ctrl+b\"\npalette-rows 60\n"
	path := settingsConfigPath(t, src)
	tu, got := settingsTUI(t, path, 0)
	v := tu.form
	if got := v.nums[settingsPaletteRows]; got != 60 {
		t.Fatalf("palette-rows opens on %d, want the config's 60", got)
	}
	v.focusAt(v.lastFocusable())
	feed(tu, "\r")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != src {
		t.Fatalf("an untouched submit rewrote config.kdl:\n%s", body)
	}
	testutil.NoMsg(t, got)
}

// TestSettingsSubmitWritesAndReloads proves enter on the last field patches
// config.kdl with the changed nodes alone, keeps the other lines and their
// comments, closes the float, reloads and toasts.
func TestSettingsSubmitWritesAndReloads(t *testing.T) {
	src := `// dm config.
prefix "ctrl+b"
dashboard-layout "float"
// padding keeps content off the border.
padding 0
`
	path := settingsConfigPath(t, src)
	tu, got := settingsTUI(t, path, 0)
	v := tu.form
	v.pick[settingsLayout] = 1 // full
	v.nums[settingsPadding] = 2
	v.focusAt(v.lastFocusable())
	feed(tu, "\r")

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `// dm config.
prefix "ctrl+b"
dashboard-layout "full"
// padding keeps content off the border.
padding 2
`
	if string(body) != want {
		t.Fatalf("config.kdl =\n%s\nwant\n%s", body, want)
	}
	if tu.form != nil || tu.mode != "" {
		t.Fatalf("the float stayed up: %v mode %q", tu.form, tu.mode)
	}
	if got := tu.km().Padding(); got != 2 {
		t.Fatalf("the reload left padding at %d, want 2", got)
	}
	if !tu.km().DashboardFullScreen() {
		t.Fatal("the reload left the dashboard floating, want full")
	}
	var toasted bool
	for _, ts := range tu.toasts {
		if ts.text == "settings saved" {
			toasted = true
		}
	}
	if !toasted {
		t.Fatalf("toasts = %v, want settings saved", tu.toasts)
	}
	if m := testutil.NextMsg(t, got); m.Type != "req" || m.Action != "reload" {
		t.Fatalf("request = %+v, want reload", m)
	}
}

// TestSettingsRefusalKeepsTheFloat proves a value the patch refuses writes
// nothing and leaves the message on the float.
func TestSettingsRefusalKeepsTheFloat(t *testing.T) {
	src := "prefix \"ctrl+b\"\npadding 0\npadding 1\n"
	path := settingsConfigPath(t, src)
	tu, _ := settingsTUI(t, path, 0)
	v := tu.form
	v.nums[settingsPadding] = 2
	v.focusAt(v.lastFocusable())
	feed(tu, "\r")

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != src {
		t.Fatalf("a refused value rewrote config.kdl:\n%s", body)
	}
	if tu.form == nil {
		t.Fatal("the float closed on a refusal")
	}
	if !strings.Contains(tu.form.note, "padding") {
		t.Fatalf("note = %q, want it to name the duplicate padding node", tu.form.note)
	}
}

// TestSettingsCancelWritesNothing proves esc takes the float down and leaves
// config.kdl alone.
func TestSettingsCancelWritesNothing(t *testing.T) {
	src := "prefix \"ctrl+b\"\npadding 0\n"
	path := settingsConfigPath(t, src)
	tu, got := settingsTUI(t, path, 0)
	tu.form.nums[settingsPadding] = 3
	feed(tu, "\x1b")

	if tu.form != nil {
		t.Fatal("esc did not close the float")
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != src {
		t.Fatalf("cancel rewrote config.kdl:\n%s", body)
	}
	testutil.NoMsg(t, got)
}

// TestSettingsSnapshotDoesNotCloseTheFloat proves a snapshot never closes the
// client's own form, and that a daemon form behind it waits for the close.
func TestSettingsSnapshotDoesNotCloseTheFloat(t *testing.T) {
	path := settingsConfigPath(t, "prefix \"ctrl+b\"\n")
	tu, _ := settingsTUI(t, path, 0)
	tu.apply(wire.Msg{Type: "snapshot", Snap: tu.snap})
	if tu.form == nil || !tu.form.local {
		t.Fatal("a snapshot closed the settings float")
	}
	tu.snap.Form = []wire.Form{{
		ID: "f1", Pane: "w1p1", AskedBy: "pi",
		Fields: []wire.FormField{{Name: "project", Kind: form.KindText}},
	}}
	tu.apply(wire.Msg{Type: "snapshot", Snap: tu.snap})
	if tu.form == nil || !tu.form.local {
		t.Fatal("a daemon form replaced the settings float")
	}
	if !tu.formDeferred {
		t.Fatal("the daemon form did not wait behind the settings float")
	}
	feed(tu, "\x1b")
	if tu.form == nil || tu.form.local || tu.form.id != "f1" {
		t.Fatalf("the deferred form did not open on close: %+v", tu.form)
	}
}

// TestSettingsReadOnlyOffersNoSubmit proves a read-only client opens the form
// with the reason on the status row and the moving keys alone.
func TestSettingsReadOnlyOffersNoSubmit(t *testing.T) {
	path := settingsConfigPath(t, "prefix \"ctrl+b\"\n")
	cfg, err := keymap.LoadPath(path)
	if err != nil {
		t.Fatalf("LoadPath: %v", err)
	}
	tu, _ := switcherTUI(t)
	tu.keymap = cfg
	tu.readOnly = true
	tu.openSettings()
	if tu.form == nil {
		t.Fatal("the read-only client opened no settings float")
	}
	for _, h := range tu.form.hint().Hints {
		if h.Label == "submit" {
			t.Fatal("a read-only client offers a submit")
		}
	}
	if !strings.Contains(tu.form.note, "read-only") {
		t.Fatalf("status = %q, want the reason it cannot save", tu.form.note)
	}
}

// TestSettingsKeyOpensTheFloat proves the default binding opens the surface and
// that nothing is sent to the session for it.
func TestSettingsKeyOpensTheFloat(t *testing.T) {
	settingsConfigPath(t, "prefix \"ctrl+b\"\n")
	tu, got := switcherTUI(t)
	feed(tu, "\x02,")
	if tu.form == nil || tu.form.form.ID != settingsID {
		t.Fatalf("prefix , opened %+v, want the settings float", tu.form)
	}
	testutil.NoMsg(t, got)
}

// TestSettingsCannotSaveSaysWhy proves each client that cannot write config.kdl
// opens the surface with no submit and the reason on the status row, so the tab
// that opens first paints it.
func TestSettingsCannotSaveSaysWhy(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(t *testing.T, tu *tui)
		reason string
	}{
		{
			name:   "read-only",
			setup:  func(t *testing.T, tu *tui) { tu.readOnly = true },
			reason: "read-only",
		},
		{
			name:   "harness keymap",
			setup:  func(t *testing.T, tu *tui) { tu.keymapSeam = true },
			reason: "keymap given",
		},
		{
			name: "no config path",
			setup: func(t *testing.T, tu *tui) {
				t.Setenv("XDG_CONFIG_HOME", "")
				t.Setenv("HOME", "")
			},
			reason: "no config path",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			settingsConfigPath(t, "prefix \"ctrl+b\"\n")
			tu, _ := switcherTUI(t)
			c.setup(t, tu)
			tu.openSettings()
			v := tu.form
			if v == nil {
				t.Fatal("no settings float")
			}
			if !v.noSubmit {
				t.Fatal("the float offers a submit it cannot honour")
			}
			var submit, cancel bool
			for _, h := range v.hint().Hints {
				switch h.Label {
				case "submit":
					submit = true
				case "cancel":
					cancel = true
				}
			}
			if submit {
				t.Fatal("the hint bar offers a submit")
			}
			if !cancel {
				t.Fatal("the hint bar hides the esc that closes the form")
			}
			if !strings.Contains(v.note, c.reason) {
				t.Fatalf("status = %q, want it to say %q", v.note, c.reason)
			}
			// The reason is on the screen the form opens on, before any tab.
			if screen := formScreenText(t, tu); !strings.Contains(screen, c.reason) {
				t.Fatalf("the opening screen does not say why it cannot save:\n%s", screen)
			}
		})
	}
}

// TestSettingsSaveKeepsASymlinkedConfig proves a save writes through a
// symlinked config.kdl. The link stays a link and the file it names carries the
// new text, so a dotfiles checkout is not silently bypassed.
func TestSettingsSaveKeepsASymlinkedConfig(t *testing.T) {
	dir := t.TempDir()
	dm := filepath.Join(dir, "dm")
	if err := os.MkdirAll(dm, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "dotfiles-config.kdl")
	if err := os.WriteFile(target, []byte("padding 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dm, "config.kdl")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := writeConfigFile(link, "padding 2\n"); err != nil {
		t.Fatalf("writeConfigFile: %v", err)
	}
	fi, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the save replaced the symlink with a regular file")
	}
	body, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if want := "padding 2\n"; string(body) != want {
		t.Fatalf("the link target = %q, want %q", body, want)
	}
}

// TestSettingsRefusesABrokenTheme proves the surface loads the theme a save
// names before writing it: a broken theme file keeps the float open, writes
// nothing, and never reports a save the next load will refuse.
func TestSettingsRefusesABrokenTheme(t *testing.T) {
	src := "prefix \"ctrl+b\"\npadding 0\n"
	path := settingsConfigPath(t, src)
	themes := filepath.Join(filepath.Dir(path), "themes")
	if err := os.MkdirAll(themes, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(themes, "broken.kdl"), []byte("this is not kdl {{{\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tu, _ := settingsTUI(t, path, 0)
	v := tu.form
	v.pick[settingsTheme] = 1 // broken
	v.nums[settingsPadding] = 2
	v.focusAt(v.lastFocusable())
	feed(tu, "\r")

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != src {
		t.Fatalf("a broken theme rewrote config.kdl:\n%s", body)
	}
	if tu.form == nil {
		t.Fatal("the float closed on a broken theme")
	}
	if !strings.Contains(tu.form.note, "broken.kdl") {
		t.Fatalf("note = %q, want it to name the theme file", tu.form.note)
	}
	for _, ts := range tu.toasts {
		if ts.text == "settings saved" {
			t.Fatal("the surface reported a save it refused")
		}
	}
}

// TestSettingsFoldFallsBackToTheConfig proves a client whose server published
// no fold default shows the fold its own config names.
func TestSettingsFoldFallsBackToTheConfig(t *testing.T) {
	path := settingsConfigPath(t, "prefix \"ctrl+b\"\ndefault-fold \"fold\"\n")
	tu, _ := settingsTUI(t, path, 0)
	if got := settingsChoice(tu.form, settingsFold, ""); got != "fold" {
		t.Fatalf("default-fold opens on %q, want the config's fold", got)
	}
}

// TestSettingsUntouchedSubmitWritesNothing proves an enter that moved no field
// writes nothing and reloads nothing. A save another client made while the form
// was up stays, because the form compares against the values it opened on.
func TestSettingsUntouchedSubmitWritesNothing(t *testing.T) {
	src := "prefix \"ctrl+b\"\npadding 2\ndefault-fold \"unfold\"\n"
	path := settingsConfigPath(t, src)
	tu, got := settingsTUI(t, path, 2)
	// A second client saves padding 4 and fold: the file and the snapshot move
	// under the form, and the form keeps what it opened on.
	saved := "prefix \"ctrl+b\"\npadding 4\ndefault-fold \"fold\"\n"
	if err := os.WriteFile(path, []byte(saved), 0o600); err != nil {
		t.Fatal(err)
	}
	tu.snap.Pad = 4
	tu.snap.FoldKnown, tu.snap.Fold = true, false
	tu.form.focusAt(tu.form.lastFocusable())
	feed(tu, "\r")

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != saved {
		t.Fatalf("an untouched submit rewrote config.kdl:\n%s", body)
	}
	if tu.form != nil {
		t.Fatal("the float stayed up")
	}
	testutil.NoMsg(t, got)
	var toasted bool
	for _, ts := range tu.toasts {
		if ts.text == "settings saved" {
			toasted = true
		}
	}
	if !toasted {
		t.Fatalf("toasts = %v, want settings saved", tu.toasts)
	}
}

// TestSettingsSubmitWritesOnlyMovedFields proves a save under a form that
// outlived another client's write keeps that write and adds only the field the
// reader moved.
func TestSettingsSubmitWritesOnlyMovedFields(t *testing.T) {
	path := settingsConfigPath(t, "prefix \"ctrl+b\"\npadding 2\ndefault-fold \"unfold\"\n")
	tu, got := settingsTUI(t, path, 2)
	saved := "prefix \"ctrl+b\"\npadding 4\ndefault-fold \"fold\"\n"
	if err := os.WriteFile(path, []byte(saved), 0o600); err != nil {
		t.Fatal(err)
	}
	tu.snap.Pad = 4
	tu.snap.FoldKnown, tu.snap.Fold = true, false
	// The reader moves glyphs, nothing else.
	tu.form.pick[settingsGlyphs] = 2 // unicode
	tu.form.focusAt(tu.form.lastFocusable())
	feed(tu, "\r")

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := saved + "glyphs \"unicode\"\n"; string(body) != want {
		t.Fatalf("config.kdl =\n%s\nwant\n%s", body, want)
	}
	if m := testutil.NextMsg(t, got); m.Type != "req" || m.Action != "reload" {
		t.Fatalf("request = %+v, want the one reload", m)
	}
}

// TestSettingsFloatRefitsOnASnapshot proves a resize reaches the local form: a
// snapshot refits its rectangle into the new screen and leaves the draft alone.
func TestSettingsFloatRefitsOnASnapshot(t *testing.T) {
	path := settingsConfigPath(t, "prefix \"ctrl+b\"\n")
	tu, _ := settingsTUI(t, path, 0)
	before := tu.form.float.Rect
	tu.form.pick[settingsGlyphs] = 3 // nerd, a draft to keep
	tu.snap.Cols, tu.snap.Rows = 60, 20
	tu.apply(wire.Msg{Type: "snapshot", Snap: tu.snap})
	after := tu.form.float.Rect
	if after == before {
		t.Fatalf("the local form kept its rect %+v on a 60x20 screen", before)
	}
	if after.X+after.W > tu.snap.Cols || after.Y+after.H > tu.snap.Rows {
		t.Fatalf("the float %+v is not inside %dx%d", after, tu.snap.Cols, tu.snap.Rows)
	}
	if got := settingsChoice(tu.form, settingsGlyphs, ""); got != "nerd" {
		t.Fatalf("the draft moved to %q after a snapshot, want the reader's nerd", got)
	}
}

// TestSettingsWritesAFieldFromTheSectionTheReaderLeft proves the submit reads
// the whole form and not the tab on screen: a field moved on Display still
// writes after the reader moves to Behaviour, and ctrl+s saves from any row.
func TestSettingsWritesAFieldFromTheSectionTheReaderLeft(t *testing.T) {
	path := settingsConfigPath(t, "prefix \"ctrl+b\"\npadding 0\npalette-rows 10\n")
	tu, _ := settingsTUI(t, path, 0)
	v := tu.form
	v.nums[settingsPadding] = 3 // Display
	feed(tu, "\t")
	if v.sec != 1 {
		t.Fatalf("section = %d, want the Behaviour tab", v.sec)
	}
	v.nums[settingsPaletteRows] = 20
	// ctrl+s saves from any row, so a field moved on Display writes from here.
	feed(tu, "\x13")

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "prefix \"ctrl+b\"\npadding 3\npalette-rows 20\n"
	if string(body) != want {
		t.Fatalf("config.kdl =\n%s\nwant\n%s", body, want)
	}
}

// TestSettingsEveryFieldWritesItsOwnNode proves each added row writes its node
// and nothing else: the file gains the one line the reader moved and every other
// line keeps its bytes.
func TestSettingsEveryFieldWritesItsOwnNode(t *testing.T) {
	const base = "prefix \"ctrl+b\"\npadding 0\n"
	cases := []struct {
		node string
		set  func(v *formView)
		line string
	}{
		{"tab-min-width", func(v *formView) { v.nums[settingsTabMin] = 5 }, "tab-min-width 5\n"},
		{"tab-max-width", func(v *formView) { v.nums[settingsTabMax] = 30 }, "tab-max-width 30\n"},
		{"dashboard-layout", func(v *formView) { v.pick[settingsLayout] = 1 }, "dashboard-layout \"full\"\n"},
		{"dashboard-peek", func(v *formView) { v.pick[settingsPeek] = 1 }, "dashboard-peek \"right\"\n"},
		{"dashboard-preview", func(v *formView) { v.nums[settingsPreview] = 70 }, "dashboard-preview 70\n"},
		{"window-label", func(v *formView) { v.texts[settingsWindowLabel].SetValue("{{.ID}}") }, "window-label \"{{.ID}}\"\n"},
		{"default-fold", func(v *formView) { v.pick[settingsFold] = 1 }, "default-fold \"fold\"\n"},
		{"history-lines", func(v *formView) { v.nums[settingsHistory] = 2000 }, "history-lines 2000\n"},
		{"palette-rows", func(v *formView) { v.nums[settingsPaletteRows] = 20 }, "palette-rows 20\n"},
		{"shelf-layout", func(v *formView) { v.pick[settingsShelfLayout] = 1 }, "shelf-layout \"pane\"\n"},
		{"shelf-rail", func(v *formView) { v.pick[settingsShelfRail] = 1 }, "shelf-rail \"bottom\"\n"},
		{"shelf-size", func(v *formView) { v.nums[settingsShelfSize] = 60 }, "shelf-size 60\n"},
		{"ask-rows", func(v *formView) { v.nums[settingsAskRows] = 40 }, "ask-rows 40\n"},
		{"ask-cols", func(v *formView) { v.nums[settingsAskCols] = 120 }, "ask-cols 120\n"},
		{"ask-split", func(v *formView) { v.nums[settingsAskSplit] = 50 }, "ask-split 50\n"},
	}
	for _, c := range cases {
		t.Run(c.node, func(t *testing.T) {
			path := settingsConfigPath(t, base)
			tu, _ := settingsTUI(t, path, 0)
			v := tu.form
			c.set(v)
			v.focusAt(v.lastFocusable())
			feed(tu, "\r")
			body, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if want := base + c.line; string(body) != want {
				t.Fatalf("config.kdl =\n%s\nwant\n%s", body, want)
			}
			if tu.form != nil {
				t.Fatal("the float stayed up on a save")
			}
		})
	}
}

// TestSettingsRefusesAnInvertedTabWidth proves the pair the flat form cannot
// express: a tab width left above its partner keeps the float open, names the
// reason and writes nothing.
func TestSettingsRefusesAnInvertedTabWidth(t *testing.T) {
	cases := []struct {
		name string
		text string
		set  func(v *formView)
		want string
	}{
		{
			name: "min raised above max",
			text: "prefix \"ctrl+b\"\ntab-min-width 8\ntab-max-width 20\n",
			set:  func(v *formView) { v.nums[settingsTabMin] = 30 },
			want: "tab-min-width 30 is above tab-max-width 20",
		},
		{
			name: "max lowered below min",
			text: "prefix \"ctrl+b\"\ntab-min-width 30\ntab-max-width 40\n",
			set:  func(v *formView) { v.nums[settingsTabMax] = 10 },
			want: "tab-min-width 30 is above tab-max-width 10",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := settingsConfigPath(t, c.text)
			tu, got := settingsTUI(t, path, 0)
			v := tu.form
			c.set(v)
			v.focusAt(v.lastFocusable())
			feed(tu, "\r")
			body, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(body) != c.text {
				t.Fatalf("a refused tab width pair rewrote config.kdl:\n%s", body)
			}
			if tu.form == nil {
				t.Fatal("the float closed on a refusal")
			}
			if !strings.Contains(tu.form.note, c.want) {
				t.Fatalf("note = %q, want it to say %q", tu.form.note, c.want)
			}
			testutil.NoMsg(t, got)
		})
	}
}

// TestSettingsRefusesABrokenLabelTemplate proves a template that does not load
// keeps the float open, names the node and writes nothing.
func TestSettingsRefusesABrokenLabelTemplate(t *testing.T) {
	src := "prefix \"ctrl+b\"\nwindow-label \"{{.ID}}\"\n"
	path := settingsConfigPath(t, src)
	tu, got := settingsTUI(t, path, 0)
	v := tu.form
	v.texts[settingsWindowLabel].SetValue("{{.Nope}}")
	v.focusAt(v.lastFocusable())
	feed(tu, "\r")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != src {
		t.Fatalf("a broken template rewrote config.kdl:\n%s", body)
	}
	if tu.form == nil {
		t.Fatal("the float closed on a broken template")
	}
	if !strings.Contains(tu.form.note, "window-label") {
		t.Fatalf("note = %q, want it to name the window-label node", tu.form.note)
	}
	testutil.NoMsg(t, got)
}

// TestSettingsBlankingTheLabelTemplateWritesAnEmptyString proves a cleared text
// row writes an empty node: the config runs it as the built-in template, and the
// raw text the reader left is what the file keeps.
func TestSettingsBlankingTheLabelTemplateWritesAnEmptyString(t *testing.T) {
	path := settingsConfigPath(t, "prefix \"ctrl+b\"\nwindow-label \"{{.ID}}\"\n")
	tu, _ := settingsTUI(t, path, 0)
	v := tu.form
	v.texts[settingsWindowLabel].SetValue("")
	v.focusAt(v.lastFocusable())
	feed(tu, "\r")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := "prefix \"ctrl+b\"\nwindow-label \"\"\n"; string(body) != want {
		t.Fatalf("config.kdl =\n%s\nwant\n%s", body, want)
	}
	if got := tu.km().WindowLabel(); got != keymap.LoadDefault().WindowLabel() {
		t.Fatalf("the reload runs template %q, want the built-in template", got)
	}
}

// TestSettingsWhitespaceLabelTemplateIsAValue proves a node the answer map would
// drop stays a value: it opens on the space, and an untouched ctrl+s leaves the
// file byte identical instead of carrying a delete nobody asked for.
func TestSettingsWhitespaceLabelTemplateIsAValue(t *testing.T) {
	const src = "prefix \"ctrl+b\"\nwindow-label \" \"\n"
	path := settingsConfigPath(t, src)
	tu, got := settingsTUI(t, path, 0)
	v := tu.form
	if row := v.texts[settingsWindowLabel].String(); row != " " {
		t.Fatalf("window-label opens on %q, want the node's space", row)
	}
	// ctrl+s is the save key, and the reader moves nothing.
	feed(tu, "\x13")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != src {
		t.Fatalf("an untouched save rewrote config.kdl:\n%s", body)
	}
	if tu.form != nil {
		t.Fatal("the float stayed up on an untouched save")
	}
	testutil.NoMsg(t, got)
}

// TestSettingsWhitespaceLabelTemplateBlanksToAnEmptyString proves the space is a
// value the reader can move: blanking the row writes an empty string, not a
// delete, and the built-in template runs.
func TestSettingsWhitespaceLabelTemplateBlanksToAnEmptyString(t *testing.T) {
	path := settingsConfigPath(t, "prefix \"ctrl+b\"\nwindow-label \" \"\n")
	tu, _ := settingsTUI(t, path, 0)
	v := tu.form
	v.texts[settingsWindowLabel].SetValue("")
	v.focusAt(v.lastFocusable())
	feed(tu, "\r")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := "prefix \"ctrl+b\"\nwindow-label \"\"\n"; string(body) != want {
		t.Fatalf("config.kdl =\n%s\nwant\n%s", body, want)
	}
}

// TestSettingsLabelTemplateOpensOnTheBuiltIn proves a config without the node
// opens the field on the template in force, so the row shows the text the label
// runs rather than a blank.
func TestSettingsLabelTemplateOpensOnTheBuiltIn(t *testing.T) {
	path := settingsConfigPath(t, "prefix \"ctrl+b\"\n")
	tu, got := settingsTUI(t, path, 0)
	v := tu.form
	if row := v.texts[settingsWindowLabel].String(); row != keymap.LoadDefault().WindowLabel() {
		t.Fatalf("window-label opens on %q, want the built-in template", row)
	}
	// The reader moves nothing, so the node the file never carried stays absent.
	v.focusAt(v.lastFocusable())
	feed(tu, "\r")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := "prefix \"ctrl+b\"\n"; string(body) != want {
		t.Fatalf("an untouched save wrote a node:\n%s", body)
	}
	testutil.NoMsg(t, got)
}
