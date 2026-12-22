package keymap

import (
	"fmt"
	"strconv"
	"strings"

	"dm/internal/kdl"
	"dm/internal/theme"
	"dm/internal/wlabel"
)

// parsePrefixNode checks a prefix node's shape. findPrefix read its value, so
// the parser only walks past it here.
func parsePrefixNode(toks []kdl.Token, i int) (int, error) {
	if i+1 >= len(toks) || toks[i+1].Kind != kdl.String {
		return i, fmt.Errorf("line %d: malformed prefix node", toks[i].Line)
	}
	return i + 2, nil
}

// parseDefaultFold reads the default-fold node: whether a new window's rail
// starts unfolded.
func parseDefaultFold(toks []kdl.Token, i int, cfg *Config) (int, error) {
	t := toks[i]
	if cfg.defaultFoldSet {
		return i, fmt.Errorf("line %d: duplicate default-fold node", t.Line)
	}
	if i+1 >= len(toks) || toks[i+1].Kind != kdl.String {
		return i, fmt.Errorf("line %d: expected quoted value after default-fold", t.Line)
	}
	value := toks[i+1].Value
	switch value {
	case "fold":
		cfg.defaultFold = false
	case "unfold":
		cfg.defaultFold = true
	default:
		return i, fmt.Errorf("line %d: default-fold must be \"fold\" or \"unfold\", got %q", toks[i+1].Line, value)
	}
	cfg.defaultFoldSet = true
	return i + 2, nil
}

// parseTabWidthNode reads one tab width bound into field.
func parseTabWidthNode(toks []kdl.Token, i int, cfg *Config, name string, field *int) (int, error) {
	if *field != 0 {
		return i, fmt.Errorf("line %d: duplicate %s node", toks[i].Line, name)
	}
	n, next, err := parseTabWidth(toks, i, name)
	if err != nil {
		return i, err
	}
	*field = n
	return next, nil
}

// parsePadding reads the blank cells between a pane's border and its content.
func parsePadding(toks []kdl.Token, i int, cfg *Config) (int, error) {
	t := toks[i]
	if cfg.paddingSet {
		return i, fmt.Errorf("line %d: duplicate padding node", t.Line)
	}
	if i+1 >= len(toks) || (toks[i+1].Kind != kdl.Ident && toks[i+1].Kind != kdl.String) {
		return i, fmt.Errorf("line %d: expected a number after padding", t.Line)
	}
	v := toks[i+1]
	n, err := strconv.Atoi(v.Value)
	if err != nil {
		return i, fmt.Errorf("line %d: padding must be a number, got %q", v.Line, v.Value)
	}
	if n < 0 || n > maxPadding {
		return i, fmt.Errorf("line %d: padding must be 0 to %d, got %d", v.Line, maxPadding, n)
	}
	cfg.padding = n
	cfg.paddingSet = true
	return i + 2, nil
}

// parseHistoryLines reads the scrollback window in lines.
func parseHistoryLines(toks []kdl.Token, i int, cfg *Config) (int, error) {
	t := toks[i]
	if cfg.historyLines != 0 {
		return i, fmt.Errorf("line %d: duplicate history-lines node", t.Line)
	}
	if i+1 >= len(toks) || (toks[i+1].Kind != kdl.Ident && toks[i+1].Kind != kdl.String) {
		return i, fmt.Errorf("line %d: expected a number after history-lines", t.Line)
	}
	v := toks[i+1]
	n, err := strconv.Atoi(v.Value)
	if err != nil {
		return i, fmt.Errorf("line %d: history-lines must be a number, got %q", v.Line, v.Value)
	}
	if n < minHistoryLines || n > maxHistoryLines {
		return i, fmt.Errorf("line %d: history-lines must be %d to %d, got %d", v.Line, minHistoryLines, maxHistoryLines, n)
	}
	cfg.historyLines = n
	return i + 2, nil
}

// parseGlyphs reads the glyph vocabulary the chrome draws with.
func parseGlyphs(toks []kdl.Token, i int, cfg *Config) (int, error) {
	t := toks[i]
	if cfg.glyphSetSet {
		return i, fmt.Errorf("line %d: duplicate glyphs node", t.Line)
	}
	if i+1 >= len(toks) || toks[i+1].Kind != kdl.String {
		return i, fmt.Errorf("line %d: expected a quoted set after glyphs", t.Line)
	}
	v := toks[i+1]
	switch v.Value {
	case "auto":
		cfg.glyphSet = theme.GlyphAuto
	case "ascii":
		cfg.glyphSet = theme.GlyphASCII
	case "unicode":
		cfg.glyphSet = theme.GlyphUnicode
	case "nerd":
		cfg.glyphSet = theme.GlyphNerd
	default:
		return i, fmt.Errorf("line %d: glyphs must be \"auto\", \"ascii\", \"unicode\" or \"nerd\", got %q", v.Line, v.Value)
	}
	cfg.glyphSetSet = true
	return i + 2, nil
}

// parseWindowLabel reads the label template the tab bar renders a window with.
func parseWindowLabel(toks []kdl.Token, i int, cfg *Config) (int, error) {
	t := toks[i]
	if cfg.windowLabelSet {
		return i, fmt.Errorf("line %d: duplicate window-label node", t.Line)
	}
	if i+1 >= len(toks) || toks[i+1].Kind != kdl.String {
		return i, fmt.Errorf("line %d: expected a quoted template after window-label", t.Line)
	}
	if err := wlabel.Check(toks[i+1].Value); err != nil {
		return i, fmt.Errorf("line %d: %w", toks[i+1].Line, err)
	}
	cfg.windowLabel = toks[i+1].Value
	cfg.windowLabelSet = true
	return i + 2, nil
}

// parseDashboardPreview reads the dashboard's starting preview share.
func parseDashboardPreview(toks []kdl.Token, i int, cfg *Config) (int, error) {
	t := toks[i]
	if cfg.dashPreviewSet {
		return i, fmt.Errorf("line %d: duplicate dashboard-preview node", t.Line)
	}
	if i+1 >= len(toks) || (toks[i+1].Kind != kdl.Ident && toks[i+1].Kind != kdl.String) {
		return i, fmt.Errorf("line %d: expected a number after dashboard-preview", t.Line)
	}
	v := toks[i+1]
	n, err := strconv.Atoi(v.Value)
	if err != nil {
		return i, fmt.Errorf("line %d: dashboard-preview must be a number, got %q", v.Line, v.Value)
	}
	if n < 0 || n > 100 {
		return i, fmt.Errorf("line %d: dashboard-preview must be 0 to 100, got %d", v.Line, n)
	}
	cfg.dashPreview = n
	cfg.dashPreviewSet = true
	return i + 2, nil
}

// parsePaletteRows reads the command palette's row cap.
func parsePaletteRows(toks []kdl.Token, i int, cfg *Config) (int, error) {
	t := toks[i]
	if cfg.paletteRowsSet {
		return i, fmt.Errorf("line %d: duplicate palette-rows node", t.Line)
	}
	if i+1 >= len(toks) || (toks[i+1].Kind != kdl.Ident && toks[i+1].Kind != kdl.String) {
		return i, fmt.Errorf("line %d: expected a number after palette-rows", t.Line)
	}
	v := toks[i+1]
	n, err := strconv.Atoi(v.Value)
	if err != nil {
		return i, fmt.Errorf("line %d: palette-rows must be a number, got %q", v.Line, v.Value)
	}
	if n < 1 {
		return i, fmt.Errorf("line %d: palette-rows must be at least 1, got %d", v.Line, n)
	}
	cfg.paletteRows = n
	cfg.paletteRowsSet = true
	return i + 2, nil
}

// parseAskRows reads the fewest interior rows the ask float reserves.
func parseAskRows(toks []kdl.Token, i int, cfg *Config) (int, error) {
	t := toks[i]
	if cfg.askRowsSet {
		return i, fmt.Errorf("line %d: duplicate ask-rows node", t.Line)
	}
	if i+1 >= len(toks) || (toks[i+1].Kind != kdl.Ident && toks[i+1].Kind != kdl.String) {
		return i, fmt.Errorf("line %d: expected a number after ask-rows", t.Line)
	}
	v := toks[i+1]
	n, err := strconv.Atoi(v.Value)
	if err != nil {
		return i, fmt.Errorf("line %d: ask-rows must be a number, got %q", v.Line, v.Value)
	}
	if n < minAskRows || n > maxAskRows {
		return i, fmt.Errorf("line %d: ask-rows must be %d to %d, got %d", v.Line, minAskRows, maxAskRows, n)
	}
	cfg.askRows = n
	cfg.askRowsSet = true
	return i + 2, nil
}

// parseAskCols reads the widest the ask float may stand, in columns.
func parseAskCols(toks []kdl.Token, i int, cfg *Config) (int, error) {
	t := toks[i]
	if cfg.askColsSet {
		return i, fmt.Errorf("line %d: duplicate ask-cols node", t.Line)
	}
	if i+1 >= len(toks) || (toks[i+1].Kind != kdl.Ident && toks[i+1].Kind != kdl.String) {
		return i, fmt.Errorf("line %d: expected a number after ask-cols", t.Line)
	}
	v := toks[i+1]
	n, err := strconv.Atoi(v.Value)
	if err != nil {
		return i, fmt.Errorf("line %d: ask-cols must be a number, got %q", v.Line, v.Value)
	}
	if n < minAskCols || n > maxAskCols {
		return i, fmt.Errorf("line %d: ask-cols must be %d to %d, got %d", v.Line, minAskCols, maxAskCols, n)
	}
	cfg.askCols = n
	cfg.askColsSet = true
	return i + 2, nil
}

// parseAskSplit reads the share of the ask box the detail column takes.
func parseAskSplit(toks []kdl.Token, i int, cfg *Config) (int, error) {
	t := toks[i]
	if cfg.askSplitSet {
		return i, fmt.Errorf("line %d: duplicate ask-split node", t.Line)
	}
	if i+1 >= len(toks) || (toks[i+1].Kind != kdl.Ident && toks[i+1].Kind != kdl.String) {
		return i, fmt.Errorf("line %d: expected a number after ask-split", t.Line)
	}
	v := toks[i+1]
	n, err := strconv.Atoi(v.Value)
	if err != nil {
		return i, fmt.Errorf("line %d: ask-split must be a number, got %q", v.Line, v.Value)
	}
	if n < minAskSplit || n > maxAskSplit {
		return i, fmt.Errorf("line %d: ask-split must be %d to %d, got %d", v.Line, minAskSplit, maxAskSplit, n)
	}
	cfg.askSplit = n
	cfg.askSplitSet = true
	return i + 2, nil
}

// parseDashboardLayout reads the dashboard's shape: the whole screen, or a float
// centred over the panes.
func parseDashboardLayout(toks []kdl.Token, i int, cfg *Config) (int, error) {
	t := toks[i]
	if cfg.dashFullSet {
		return i, fmt.Errorf("line %d: duplicate dashboard-layout node", t.Line)
	}
	if i+1 >= len(toks) || toks[i+1].Kind != kdl.String {
		return i, fmt.Errorf("line %d: expected a quoted layout after dashboard-layout", t.Line)
	}
	v := toks[i+1]
	switch v.Value {
	case "full":
		cfg.dashFull = true
	case "float":
		cfg.dashFull = false
	default:
		return i, fmt.Errorf("line %d: dashboard-layout must be \"full\" or \"float\", got %q", v.Line, v.Value)
	}
	cfg.dashFullSet = true
	return i + 2, nil
}

// parseDashboardPeek reads the side of the dashboard preview band.
func parseDashboardPeek(toks []kdl.Token, i int, cfg *Config) (int, error) {
	t := toks[i]
	if cfg.dashPeekSet {
		return i, fmt.Errorf("line %d: duplicate dashboard-peek node", t.Line)
	}
	if i+1 >= len(toks) || toks[i+1].Kind != kdl.String {
		return i, fmt.Errorf("line %d: expected a quoted side after dashboard-peek", t.Line)
	}
	v := toks[i+1]
	switch v.Value {
	case "down":
		cfg.dashPeekRight = false
	case "right":
		cfg.dashPeekRight = true
	default:
		return i, fmt.Errorf("line %d: dashboard-peek must be \"right\" or \"down\", got %q", v.Line, v.Value)
	}
	cfg.dashPeekSet = true
	return i + 2, nil
}

// parseFloatShadow reads the drop shadow switch the floats paint with.
func parseFloatShadow(toks []kdl.Token, i int, cfg *Config) (int, error) {
	t := toks[i]
	if cfg.floatShadowSet {
		return i, fmt.Errorf("line %d: duplicate float-shadow node", t.Line)
	}
	if i+1 >= len(toks) || toks[i+1].Kind != kdl.String {
		return i, fmt.Errorf("line %d: expected a quoted switch after float-shadow", t.Line)
	}
	v := toks[i+1]
	switch v.Value {
	case "off":
		cfg.floatShadow = false
	case "on":
		cfg.floatShadow = true
	default:
		return i, fmt.Errorf("line %d: float-shadow must be \"off\" or \"on\", got %q", v.Line, v.Value)
	}
	cfg.floatShadowSet = true
	return i + 2, nil
}

// parseShelfLayout reads where the shelf float stands.
func parseShelfLayout(toks []kdl.Token, i int, cfg *Config) (int, error) {
	t := toks[i]
	if cfg.shelfCenteredSet {
		return i, fmt.Errorf("line %d: duplicate shelf-layout node", t.Line)
	}
	if i+1 >= len(toks) || toks[i+1].Kind != kdl.String {
		return i, fmt.Errorf("line %d: expected a quoted layout after shelf-layout", t.Line)
	}
	v := toks[i+1]
	switch v.Value {
	case "centered":
		cfg.shelfCentered = true
	case "pane":
		cfg.shelfCentered = false
	default:
		return i, fmt.Errorf("line %d: shelf-layout must be \"centered\" or \"pane\", got %q", v.Line, v.Value)
	}
	cfg.shelfCenteredSet = true
	return i + 2, nil
}

// parseShelfSize reads the centred shelf's share of the pane area.
func parseShelfSize(toks []kdl.Token, i int, cfg *Config) (int, error) {
	t := toks[i]
	if cfg.shelfSizeSet {
		return i, fmt.Errorf("line %d: duplicate shelf-size node", t.Line)
	}
	if i+1 >= len(toks) || (toks[i+1].Kind != kdl.Ident && toks[i+1].Kind != kdl.String) {
		return i, fmt.Errorf("line %d: expected a number after shelf-size", t.Line)
	}
	v := toks[i+1]
	n, err := strconv.Atoi(v.Value)
	if err != nil {
		return i, fmt.Errorf("line %d: shelf-size must be a number, got %q", v.Line, v.Value)
	}
	if n < minShelfSize || n > 100 {
		return i, fmt.Errorf("line %d: shelf-size must be %d to 100, got %d", v.Line, minShelfSize, n)
	}
	cfg.shelfSize = n
	cfg.shelfSizeSet = true
	return i + 2, nil
}

// parseScrollSize reads a scroll mode column's share of the view width.
func parseScrollSize(toks []kdl.Token, i int, cfg *Config) (int, error) {
	t := toks[i]
	if cfg.scrollSizeSet {
		return i, fmt.Errorf("line %d: duplicate scroll-size node", t.Line)
	}
	if i+1 >= len(toks) || (toks[i+1].Kind != kdl.Ident && toks[i+1].Kind != kdl.String) {
		return i, fmt.Errorf("line %d: expected a number after scroll-size", t.Line)
	}
	v := toks[i+1]
	n, err := strconv.Atoi(v.Value)
	if err != nil {
		return i, fmt.Errorf("line %d: scroll-size must be a number, got %q", v.Line, v.Value)
	}
	if n < minScrollSize || n > 100 {
		return i, fmt.Errorf("line %d: scroll-size must be %d to 100, got %d", v.Line, minScrollSize, n)
	}
	cfg.scrollSize = n
	cfg.scrollSizeSet = true
	return i + 2, nil
}

// parseDiffCommand reads the shell command the dashboard diff key runs.
func parseDiffCommand(toks []kdl.Token, i int, cfg *Config) (int, error) {
	t := toks[i]
	if cfg.diffCommand != "" {
		return i, fmt.Errorf("line %d: duplicate diff-command node", t.Line)
	}
	if i+1 >= len(toks) || toks[i+1].Kind != kdl.String {
		return i, fmt.Errorf("line %d: expected a quoted command after diff-command", t.Line)
	}
	v := toks[i+1]
	if strings.TrimSpace(v.Value) == "" {
		return i, fmt.Errorf("line %d: diff-command must not be empty", v.Line)
	}
	cfg.diffCommand = v.Value
	return i + 2, nil
}

// parseWebAddr reads the listen address dm web falls back to.
func parseWebAddr(toks []kdl.Token, i int, cfg *Config) (int, error) {
	t := toks[i]
	if cfg.webAddrSet {
		return i, fmt.Errorf("line %d: duplicate web-addr node", t.Line)
	}
	if i+1 >= len(toks) || toks[i+1].Kind != kdl.String {
		return i, fmt.Errorf("line %d: expected a quoted address after web-addr", t.Line)
	}
	v := toks[i+1]
	if err := checkWebAddr(v.Value); err != nil {
		return i, fmt.Errorf("line %d: web-addr %s, got %q", v.Line, err, v.Value)
	}
	cfg.webAddr = v.Value
	cfg.webAddrSet = true
	return i + 2, nil
}

// parseWebToken reads the access token dm web falls back to.
func parseWebToken(toks []kdl.Token, i int, cfg *Config) (int, error) {
	t := toks[i]
	if cfg.webTokenSet {
		return i, fmt.Errorf("line %d: duplicate web-token node", t.Line)
	}
	if i+1 >= len(toks) || toks[i+1].Kind != kdl.String {
		return i, fmt.Errorf("line %d: expected a quoted token after web-token", t.Line)
	}
	v := toks[i+1]
	if err := checkWebToken(v.Value); err != nil {
		return i, fmt.Errorf("line %d: web-token %s, got %q", v.Line, err, v.Value)
	}
	cfg.webToken = v.Value
	cfg.webTokenSet = true
	return i + 2, nil
}

// parseWebAuto reads whether the session daemon starts the web listener on its
// own. KDL true and false only: a quoted "true" or any other bare word is refused
// with the line, so a typo never reads as off while the operator believes the
// page is live.
func parseWebAuto(toks []kdl.Token, i int, cfg *Config) (int, error) {
	t := toks[i]
	if cfg.webAutoSet {
		return i, fmt.Errorf("line %d: duplicate web-auto node", t.Line)
	}
	if i+1 >= len(toks) || (toks[i+1].Kind != kdl.Ident && toks[i+1].Kind != kdl.String) || toks[i+1].Bol {
		return i, fmt.Errorf("line %d: expected true or false after web-auto", t.Line)
	}
	v := toks[i+1]
	if v.Kind != kdl.Ident || (v.Value != "true" && v.Value != "false") {
		return i, fmt.Errorf("line %d: web-auto must be the bare word true or false, got %q", v.Line, v.Value)
	}
	cfg.webAuto = v.Value == "true"
	cfg.webAutoSet = true
	return i + 2, nil
}

// parseThemeNode reads the theme name the config draws with.
func parseThemeNode(toks []kdl.Token, i int, cfg *Config) (int, error) {
	if i+1 >= len(toks) || toks[i+1].Kind != kdl.String {
		return i, fmt.Errorf("line %d: expected quoted theme name after theme", toks[i].Line)
	}
	if cfg.themeName != "" {
		return i, fmt.Errorf("line %d: duplicate theme node", toks[i].Line)
	}
	name := toks[i+1].Value
	if err := theme.CheckThemeName(name); err != nil {
		return i, fmt.Errorf("line %d: %w", toks[i+1].Line, err)
	}
	cfg.themeName = name
	return i + 2, nil
}

// parsePlanHarness reads the harness dm plan up spawns a plan's lanes under
// when the plan names none. Only the two harness names a plan may carry are
// accepted: a value the spawn could not resolve would refuse every up.
func parsePlanHarness(toks []kdl.Token, i int, cfg *Config) (int, error) {
	t := toks[i]
	if cfg.planHarnessSet {
		return i, fmt.Errorf("line %d: duplicate plan-harness node", t.Line)
	}
	if i+1 >= len(toks) || toks[i+1].Kind != kdl.String {
		return i, fmt.Errorf("line %d: expected a quoted harness after plan-harness", t.Line)
	}
	v := toks[i+1]
	switch v.Value {
	case "pi", "sin":
		cfg.planHarness = v.Value
	default:
		return i, fmt.Errorf("line %d: plan-harness must be \"pi\" or \"sin\", got %q", v.Line, v.Value)
	}
	cfg.planHarnessSet = true
	return i + 2, nil
}
