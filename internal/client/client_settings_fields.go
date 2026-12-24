package client

// The settings document: the field list the surface builds for the running
// config, and the labels each field opens on.

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"dm/internal/form"
	"dm/internal/keymap"
	"dm/internal/theme"
	"dm/internal/wire"
)

// settingsFields is the form document: the eighteen nodes the surface writes,
// in order across three sections, each opening on the value the running config
// holds. The save reason is not a field: it rides the float's status row, so it
// paints on whichever tab opens first.
func (t *tui) settingsFields(cfg *keymap.Config) []wire.FormField {
	fields := t.settingsDisplayFields(cfg)
	fields = append(fields, t.settingsBehaviourFields(cfg)...)
	return append(fields, t.settingsAskFields(cfg)...)
}

// settingsDisplayFields is the Display section: the theme, the glyphs, the float
// shadow, the padding, the tab widths and the dashboard's shape.
func (t *tui) settingsDisplayFields(cfg *keymap.Config) []wire.FormField {
	padLo, padHi := settingsPadFloor, settingsPadCeiling
	tabLo := settingsTabWidthFloor
	previewLo, previewHi := settingsPreviewFloor, settingsPreviewCeil
	return []wire.FormField{
		{
			Name: "theme", Kind: form.KindChoice, Label: "theme", Section: settingsDisplaySection,
			Options: settingsOptions(settingsThemeOptions(cfg)),
			Value:   settingsThemeLabel(cfg),
		},
		{
			Name: "glyphs", Kind: form.KindChoice, Label: "glyphs", Section: settingsDisplaySection,
			Options: []wire.FormOption{"auto", "ascii", "unicode", "nerd"},
			Value:   settingsGlyphLabel(cfg.GlyphSet()),
		},
		{
			Name: "float-shadow", Kind: form.KindToggle, Label: "float-shadow", Section: settingsDisplaySection,
			Value: cfg.FloatShadow(),
		},
		{
			// The server owns the layout padding, so the opening value is the
			// one it laid the panes out with, not the client's file copy.
			Name: "padding", Kind: form.KindNumber, Label: "padding", Section: settingsDisplaySection,
			Value: t.pad(), Min: &padLo, Max: &padHi,
		},
		{
			Name: "tab-min-width", Kind: form.KindNumber, Label: "tab-min-width",
			Section: settingsDisplaySection, Value: cfg.TabMinWidth(), Min: &tabLo,
		},
		{
			Name: "tab-max-width", Kind: form.KindNumber, Label: "tab-max-width",
			Section: settingsDisplaySection, Value: cfg.TabMaxWidth(), Min: &tabLo,
		},
		{
			Name: "dashboard-layout", Kind: form.KindChoice, Label: "dashboard-layout",
			Section: settingsDisplaySection,
			Options: []wire.FormOption{"float", "full"},
			Value:   settingsLayoutLabel(cfg),
		},
		{
			Name: "dashboard-peek", Kind: form.KindChoice, Label: "dashboard-peek",
			Section: settingsDisplaySection,
			Options: []wire.FormOption{"down", "right"},
			Value:   settingsPeekLabel(cfg),
		},
		{
			Name: "dashboard-preview", Kind: form.KindNumber, Label: "dashboard-preview",
			Section: settingsDisplaySection,
			Value:   cfg.DashboardPreview(), Min: &previewLo, Max: &previewHi,
		},
		{
			// The field carries the template in force. An empty field means the
			// absent node, which is the built-in template, so clearing it
			// deletes the node instead of writing an empty one.
			Name: "window-label", Kind: form.KindText, Label: "window-label",
			Section: settingsDisplaySection, Value: cfg.WindowLabel(),
		},
	}
}

// settingsBehaviourFields is the Behaviour section: the fold default, the history
// depth, the palette rows and the shelf's shape and size.
func (t *tui) settingsBehaviourFields(cfg *keymap.Config) []wire.FormField {
	// palette-rows has no upper bound in the config, so the field carries none:
	// a capped field would open on the cap, not the value in force, and one
	// arrow would write a value the reader never asked for.
	rowsLo := settingsPaletteFloor
	historyLo, historyHi := settingsHistoryFloor, settingsHistoryCeil
	shelfLo, shelfHi := settingsShelfFloor, settingsShelfCeil
	return []wire.FormField{
		{
			Name: "default-fold", Kind: form.KindChoice, Label: "default-fold",
			Section: settingsBehaviourSection,
			Options: []wire.FormOption{"unfold", "fold"},
			Value:   settingsFoldLabel(t.foldDefault(cfg)),
		},
		{
			Name: "history-lines", Kind: form.KindNumber, Label: "history-lines",
			Section: settingsBehaviourSection,
			Value:   cfg.HistoryLines(), Min: &historyLo, Max: &historyHi,
		},
		{
			Name: "palette-rows", Kind: form.KindNumber, Label: "palette-rows",
			Section: settingsBehaviourSection,
			Value:   cfg.PaletteRows(), Min: &rowsLo,
		},
		{
			Name: "shelf-layout", Kind: form.KindChoice, Label: "shelf-layout",
			Section: settingsBehaviourSection,
			Options: []wire.FormOption{"centered", "pane"},
			Value:   settingsShelfLabel(cfg),
		},
		{
			Name: "shelf-rail", Kind: form.KindChoice, Label: "shelf-rail",
			Section: settingsBehaviourSection,
			Options: []wire.FormOption{"follow", "bottom"},
			Value:   settingsShelfRailLabel(cfg),
		},
		{
			Name: "shelf-size", Kind: form.KindNumber, Label: "shelf-size",
			Section: settingsBehaviourSection,
			Value:   cfg.ShelfSize(), Min: &shelfLo, Max: &shelfHi,
		},
	}
}

// settingsAskFields is the Ask section: the rows, the columns and the split the
// ask float reserves.
func (t *tui) settingsAskFields(cfg *keymap.Config) []wire.FormField {
	askRowsLo, askRowsHi := settingsAskRowsFloor, settingsAskRowsCeil
	askColsLo, askColsHi := settingsAskColsFloor, settingsAskColsCeil
	askSplitLo, askSplitHi := settingsAskSplitFloor, settingsAskSplitCeil
	return []wire.FormField{
		{
			Name: "ask-rows", Kind: form.KindNumber, Label: "ask-rows",
			Section: settingsAskSection,
			Value:   cfg.AskRows(), Min: &askRowsLo, Max: &askRowsHi,
		},
		{
			Name: "ask-cols", Kind: form.KindNumber, Label: "ask-cols",
			Section: settingsAskSection,
			Value:   cfg.AskCols(), Min: &askColsLo, Max: &askColsHi,
		},
		{
			Name: "ask-split", Kind: form.KindNumber, Label: "ask-split",
			Section: settingsAskSection,
			Value:   cfg.AskSplit(), Min: &askSplitLo, Max: &askSplitHi,
		},
	}
}

// settingsOptions lifts a label list into the wire shape.
func settingsOptions(labels []string) []wire.FormOption {
	out := make([]wire.FormOption, len(labels))
	for i, l := range labels {
		out[i] = wire.FormOption(l)
	}
	return out
}

// settingsThemeOptions is built-in, then every theme file beside the config
// whose name a theme accepts, sorted. A running theme the folder no longer holds
// keeps its place in the list, so the field still shows what the config says.
func settingsThemeOptions(cfg *keymap.Config) []string {
	dir := ""
	if path, err := keymap.DefaultPath(); err == nil {
		dir = filepath.Join(filepath.Dir(path), "themes")
	}
	var names []string
	entries, err := os.ReadDir(dir)
	if err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".kdl") {
				continue
			}
			name := strings.TrimSuffix(e.Name(), ".kdl")
			if theme.CheckThemeName(name) != nil {
				continue
			}
			names = append(names, name)
		}
	}
	if cur := cfg.ThemeName(); cur != "" && !containsString(names, cur) {
		names = append(names, cur)
	}
	sort.Strings(names)
	return append([]string{settingsBuiltinTheme}, names...)
}

// containsString reports whether ss holds s.
func containsString(ss []string, s string) bool {
	for _, e := range ss {
		if e == s {
			return true
		}
	}
	return false
}

// settingsThemeLabel is the label that names the theme the config runs.
func settingsThemeLabel(cfg *keymap.Config) string {
	if name := cfg.ThemeName(); name != "" {
		return name
	}
	return settingsBuiltinTheme
}

// settingsLayoutLabel is the dashboard's shape.
func settingsLayoutLabel(cfg *keymap.Config) string {
	if cfg.DashboardFullScreen() {
		return "full"
	}
	return "float"
}

// settingsPeekLabel is the side of the dashboard preview band.
func settingsPeekLabel(cfg *keymap.Config) string {
	if cfg.DashboardPeekDown() {
		return "down"
	}
	return "right"
}

// settingsShelfRailLabel is where the rail's shelf section sits.
func settingsShelfRailLabel(cfg *keymap.Config) string {
	if cfg.ShelfBottom() {
		return "bottom"
	}
	return "follow"
}

// settingsShelfLabel is where the shelved pane tray lands.
func settingsShelfLabel(cfg *keymap.Config) string {
	if cfg.ShelfCentered() {
		return "centered"
	}
	return "pane"
}

// settingsGlyphLabel is the glyph vocabulary the config names.
func settingsGlyphLabel(set theme.GlyphSet) string {
	switch set {
	case theme.GlyphASCII:
		return "ascii"
	case theme.GlyphUnicode:
		return "unicode"
	case theme.GlyphNerd:
		return "nerd"
	}
	return "auto"
}

// foldDefault is the fold a new window gets: the server's published value, or
// the client's config when the server did not publish one. The server owns the
// value it applies, so its word wins.
func (t *tui) foldDefault(cfg *keymap.Config) bool {
	if t.snap != nil && t.snap.FoldKnown {
		return t.snap.Fold
	}
	return cfg.DefaultFold()
}

// settingsFoldLabel names one fold default.
func settingsFoldLabel(unfold bool) string {
	if unfold {
		return "unfold"
	}
	return "fold"
}

// settingsChoice reads the picked label of a choice field, falling back to the
// running value when the field somehow picked nothing.
func settingsChoice(v *formView, i int, cur string) string {
	if j := v.pick[i]; j >= 0 && j < len(v.form.Fields[i].Options) {
		return string(v.form.Fields[i].Options[j])
	}
	return cur
}
