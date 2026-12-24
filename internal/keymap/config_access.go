// Package keymap holds the keymap config model, the KDL loader and the help
// table.
package keymap

import (
	"sort"

	"dm/internal/theme"
	"dm/internal/wlabel"
)

// Theme returns the resolved theme. It is never the zero Theme: a Config
// without a loaded theme reports the built-in one.
func (c *Config) Theme() theme.Theme {
	if c == nil || c.theme.States == nil {
		return theme.DefaultTheme()
	}
	return c.theme
}

// ThemeName returns the theme name the config file carries. It is empty when
// the file names none, which is the built-in theme.
func (c *Config) ThemeName() string {
	if c == nil {
		return ""
	}
	return c.themeName
}

// DefaultFoldSet reports whether the config carried a default-fold node.
// A false result leaves each restored window's saved fold state alone.
func (c *Config) DefaultFoldSet() bool {
	if c == nil {
		return false
	}
	return c.defaultFoldSet
}

// DefaultFold reports whether a new window's rail starts unfolded. A config
// without the node reports the built-in default, which is unfolded.
func (c *Config) DefaultFold() bool {
	if c != nil && c.defaultFoldSet {
		return c.defaultFold
	}
	return true
}

// TabMinWidth returns the smallest tab width in cells. A config without the
// node reports the built-in default.
func (c *Config) TabMinWidth() int {
	if c == nil || c.tabMin < tabWidthFloor {
		return defaultTabMin
	}
	return c.tabMin
}

// TabMaxWidth returns the largest tab width in cells. A config without the
// node reports the built-in default.
func (c *Config) TabMaxWidth() int {
	if c == nil || c.tabMax < tabWidthFloor {
		return defaultTabMax
	}
	return c.tabMax
}

// Padding returns the blank cells between a pane's border and its content. A
// config without the node reports the built-in default.
func (c *Config) Padding() int {
	if c == nil || !c.paddingSet {
		return defaultPadding
	}
	if c.padding < 0 {
		return 0
	}
	if c.padding > maxPadding {
		return maxPadding
	}
	return c.padding
}

// HistoryLines returns the scrollback window in lines. A config without the
// node reports the built-in default.
func (c *Config) HistoryLines() int {
	if c == nil || c.historyLines < minHistoryLines {
		return defaultHistoryLines
	}
	return c.historyLines
}

// HistoryBytes returns the pane ring budget in bytes: the larger of the default
// 512 KiB ring and the history window at about 256 bytes per line, so a window
// under 2048 lines keeps today's ring and a larger one buys more scrollback.
// The result is clamped to 64 KiB..8 MiB.
func (c *Config) HistoryBytes() int {
	lines := c.HistoryLines() * historyLineBytes
	return max(historyMinBytes, min(historyMaxBytes, max(historyFloorBytes, lines)))
}

// DashboardPreview returns the dashboard's starting preview share of the body,
// in percent. Zero starts with the band hidden and leaves the peek key to show
// it. A config without the node reports the built-in default.
// FloatShadow reports whether the floats paint a drop shadow beside and
// under their box. A config without the node reports false.
func (c *Config) FloatShadow() bool {
	if c == nil || !c.floatShadowSet {
		return false
	}
	return c.floatShadow
}

// PaletteRows returns the command palette's row cap. A config without the
// node reports the built-in default.
func (c *Config) PaletteRows() int {
	if c == nil || !c.paletteRowsSet {
		return defaultPaletteRows
	}
	if c.paletteRows < 1 {
		return 1
	}
	return c.paletteRows
}

// AskRows returns the fewest interior rows the ask float reserves, clamped to
// the range the parser accepts. A config without the node reports the built-in
// default.
func (c *Config) AskRows() int {
	if c == nil || !c.askRowsSet {
		return defaultAskRows
	}
	if c.askRows < minAskRows {
		return minAskRows
	}
	if c.askRows > maxAskRows {
		return maxAskRows
	}
	return c.askRows
}

// AskCols returns the widest the ask float may stand, in columns, clamped to the
// range the parser accepts. A config without the node reports the built-in
// default.
func (c *Config) AskCols() int {
	if c == nil || !c.askColsSet {
		return defaultAskCols
	}
	if c.askCols < minAskCols {
		return minAskCols
	}
	if c.askCols > maxAskCols {
		return maxAskCols
	}
	return c.askCols
}

// AskSplit returns the share of the ask box the detail column takes, in percent,
// clamped to the range the parser accepts. A config without the node reports the
// built-in default.
func (c *Config) AskSplit() int {
	if c == nil || !c.askSplitSet {
		return defaultAskSplit
	}
	if c.askSplit < minAskSplit {
		return minAskSplit
	}
	if c.askSplit > maxAskSplit {
		return maxAskSplit
	}
	return c.askSplit
}

func (c *Config) DashboardPreview() int {
	if c == nil || !c.dashPreviewSet {
		return defaultDashboardPreview
	}
	if c.dashPreview < 0 {
		return 0
	}
	if c.dashPreview > 100 {
		return 100
	}
	return c.dashPreview
}

// ShelfCentered reports whether the shelf float centres over the pane area.
// A config without the node reports true: a summoned shelf reads as a tray
// over the work, so the rail, the tab bar and the status bar stay visible.
func (c *Config) ShelfCentered() bool {
	if c == nil || !c.shelfCenteredSet {
		return defaultShelfCentered
	}
	return c.shelfCentered
}

// ShelfBottom reports whether the rail pins its shelf section to the bottom of
// the sidebar while the tree fits. A config without the node reports false:
// the shelf follows the tree.
func (c *Config) ShelfBottom() bool {
	if c == nil || !c.shelfBottomSet {
		return defaultShelfBottom
	}
	return c.shelfBottom
}

// ShelfSize returns the centred shelf's share of the pane area, in percent,
// clamped to the range the parser accepts. A config without the node reports
// the built-in default.
func (c *Config) ShelfSize() int {
	if c == nil || !c.shelfSizeSet {
		return defaultShelfSize
	}
	if c.shelfSize < minShelfSize {
		return minShelfSize
	}
	if c.shelfSize > 100 {
		return 100
	}
	return c.shelfSize
}

// ScrollSize returns a scroll mode column's share of the view width, in
// percent, clamped to the range the parser accepts. A config without the node
// reports the built-in default, the whole view, so one pane fills the pane
// area.
func (c *Config) ScrollSize() int {
	if c == nil || !c.scrollSizeSet {
		return defaultScrollSize
	}
	if c.scrollSize < minScrollSize {
		return minScrollSize
	}
	if c.scrollSize > 100 {
		return 100
	}
	return c.scrollSize
}

// DiffCommand returns the shell command the dashboard diff key runs in a
// floating pane. It runs through sh -c in the selected pane's folder. A config
// without the node reports the built-in default.
func (c *Config) DiffCommand() string {
	if c == nil || c.diffCommand == "" {
		return defaultDiffCommand
	}
	return c.diffCommand
}

// WebAddr returns the host:port dm web listens on when --addr is not passed.
// A config without the node, or one that names an empty value, reports the
// built-in default.
func (c *Config) WebAddr() string {
	if c == nil || c.webAddr == "" {
		return DefaultWebAddr
	}
	return c.webAddr
}

// WebAddrSet reports whether the config named a non-empty web-addr, so a
// caller can say where the listen address came from. An empty value keeps the
// built-in default and reports false.
func (c *Config) WebAddrSet() bool {
	return c != nil && c.webAddrSet && c.webAddr != ""
}

// WebToken returns the access token dm web serves when --token is not passed.
// A named token never rotates, so the URL a phone paired with keeps working
// even when the session directory is new. An empty value means the config
// never named the node, and the session's web.token decides instead.
func (c *Config) WebToken() string {
	if c == nil {
		return ""
	}
	return c.webToken
}

// WebTokenSet reports whether the config named a non-empty web-token, so a
// caller can say where the token came from.
func (c *Config) WebTokenSet() bool {
	return c != nil && c.webTokenSet && c.webToken != ""
}

// WebAuto reports whether the session daemon starts the web listener on its
// own. A config without the node reports false: the listener is a choice, not
// a default.
func (c *Config) WebAuto() bool {
	return c != nil && c.webAuto
}

// PlanHarness returns the harness dm plan up spawns a plan's lanes under when
// the plan names none. An absent node, or a nil config, reports "", which
// leaves the harness to detection. The parser accepts only the two harness
// names, so the value needs no check here.
func (c *Config) PlanHarness() string {
	if c == nil {
		return ""
	}
	return c.planHarness
}

// Commands returns every command the config defines, sorted by name.
func (c *Config) Commands() []Command {
	if c == nil {
		return nil
	}
	out := make([]Command, 0, len(c.commands))
	for name, run := range c.commands {
		out = append(out, Command{Name: name, Run: run})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}

// Plugins returns every plugin the config declares, sorted by name.
func (c *Config) Plugins() []Plugin {
	if c == nil {
		return nil
	}
	out := make([]Plugin, 0, len(c.plugins))
	for _, p := range c.plugins {
		p.Exec = append([]string(nil), p.Exec...)
		p.Env = append([]string(nil), p.Env...)
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}

// Plugin returns the declaration named name.
func (c *Config) Plugin(name string) (Plugin, bool) {
	if c == nil {
		return Plugin{}, false
	}
	p, ok := c.plugins[name]
	return p, ok
}

// DashboardPeekDown reports whether the dashboard's preview band sits under the
// table rather than beside it on the right. A config without the node reports
// the built-in default, which is the down band.
func (c *Config) DashboardPeekDown() bool {
	if c == nil || !c.dashPeekSet {
		return defaultDashboardPeekDown
	}
	return !c.dashPeekRight
}

// DashboardFullScreen reports whether the dashboard takes the whole screen. A
// false result draws it as a centred palette over the panes. A config without
// the node reports the built-in default, which is the float.
func (c *Config) DashboardFullScreen() bool {
	if c != nil && c.dashFullSet {
		return c.dashFull
	}
	return false
}

// GlyphSet returns the glyph vocabulary the chrome draws with. A config
// without the node reports auto, which picks Nerd Font glyphs when the font is
// present and Unicode otherwise.
func (c *Config) GlyphSet() theme.GlyphSet {
	if c == nil || !c.glyphSetSet {
		return theme.GlyphAuto
	}
	return c.glyphSet
}

// WindowLabel returns the template the tab bar and the sidebar window row
// render a window label with. A config without the node reports the built-in
// default.
func (c *Config) WindowLabel() string {
	if c == nil || c.windowLabel == "" {
		return wlabel.Default
	}
	return c.windowLabel
}

// PrefixBytes returns the bytes the prefix key sends. A nil Config sends none.
func (c *Config) PrefixBytes() []byte {
	if c == nil {
		return nil
	}
	return c.prefixBytes
}

// PrefixName returns the display name of the prefix key. A nil Config names
// none.
func (c *Config) PrefixName() string {
	if c == nil {
		return ""
	}
	return c.prefixName
}

// Prefix returns the prefix bytes and display name. A nil Config answers with
// none.
func (c *Config) Prefix() ([]byte, string) {
	if c == nil {
		return nil, ""
	}
	return c.prefixBytes, c.prefixName
}
