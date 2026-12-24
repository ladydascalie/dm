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
	return parseIntNode(toks, i, intNode{
		name:  "padding",
		lo:    0,
		hi:    maxPadding,
		field: &cfg.padding,
		set:   &cfg.paddingSet,
	})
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
	return parseIntNode(toks, i, intNode{
		name:  "dashboard-preview",
		lo:    0,
		hi:    100,
		field: &cfg.dashPreview,
		set:   &cfg.dashPreviewSet,
	})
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

// intNode is one bounded integer node: the name its errors report, the bounds
// it accepts, and the field and flag the value lands in.
type intNode struct {
	name  string
	lo    int
	hi    int
	field *int
	set   *bool
}

// parseIntNode reads the value of a bounded integer node, a bare number or a
// quoted one, and refuses a duplicate.
func parseIntNode(toks []kdl.Token, i int, node intNode) (int, error) {
	if *node.set {
		return i, fmt.Errorf("line %d: duplicate %s node", toks[i].Line, node.name)
	}
	if i+1 >= len(toks) || (toks[i+1].Kind != kdl.Ident && toks[i+1].Kind != kdl.String) {
		return i, fmt.Errorf("line %d: expected a number after %s", toks[i].Line, node.name)
	}
	v := toks[i+1]
	n, err := strconv.Atoi(v.Value)
	if err != nil {
		return i, fmt.Errorf("line %d: %s must be a number, got %q", v.Line, node.name, v.Value)
	}
	if n < node.lo || n > node.hi {
		return i, fmt.Errorf("line %d: %s must be %d to %d, got %d", v.Line, node.name, node.lo, node.hi, n)
	}
	*node.field = n
	*node.set = true
	return i + 2, nil
}

// parseAskRows reads the fewest interior rows the ask float reserves.
func parseAskRows(toks []kdl.Token, i int, cfg *Config) (int, error) {
	return parseIntNode(toks, i, intNode{
		name:  "ask-rows",
		lo:    minAskRows,
		hi:    maxAskRows,
		field: &cfg.askRows,
		set:   &cfg.askRowsSet,
	})
}

// parseAskCols reads the widest the ask float may stand, in columns.
func parseAskCols(toks []kdl.Token, i int, cfg *Config) (int, error) {
	return parseIntNode(toks, i, intNode{
		name:  "ask-cols",
		lo:    minAskCols,
		hi:    maxAskCols,
		field: &cfg.askCols,
		set:   &cfg.askColsSet,
	})
}

// parseAskSplit reads the share of the ask box the detail column takes.
func parseAskSplit(toks []kdl.Token, i int, cfg *Config) (int, error) {
	return parseIntNode(toks, i, intNode{
		name:  "ask-split",
		lo:    minAskSplit,
		hi:    maxAskSplit,
		field: &cfg.askSplit,
		set:   &cfg.askSplitSet,
	})
}

// boolWordNode is one quoted node that accepts two words: the name and noun its
// errors report, the words in the order the error names them, which of them
// means true, and the field and flag the value lands in.
type boolWordNode struct {
	name     string
	noun     string
	words    [2]string
	trueWord string
	field    *bool
	set      *bool
}

// parseBoolWordNode reads the quoted word of a two-word node, refuses a
// duplicate and refuses a word the node does not accept.
func parseBoolWordNode(toks []kdl.Token, i int, node boolWordNode) (int, error) {
	if *node.set {
		return i, fmt.Errorf("line %d: duplicate %s node", toks[i].Line, node.name)
	}
	if i+1 >= len(toks) || toks[i+1].Kind != kdl.String {
		return i, fmt.Errorf("line %d: expected a quoted %s after %s", toks[i].Line, node.noun, node.name)
	}
	v := toks[i+1]
	switch v.Value {
	case node.words[0], node.words[1]:
		*node.field = v.Value == node.trueWord
	default:
		return i, fmt.Errorf("line %d: %s must be %q or %q, got %q",
			v.Line, node.name, node.words[0], node.words[1], v.Value)
	}
	*node.set = true
	return i + 2, nil
}

// parseDashboardLayout reads the dashboard's shape: the whole screen, or a float
// centred over the panes.
func parseDashboardLayout(toks []kdl.Token, i int, cfg *Config) (int, error) {
	return parseBoolWordNode(toks, i, boolWordNode{
		name:     "dashboard-layout",
		noun:     "layout",
		words:    [2]string{"full", "float"},
		trueWord: "full",
		field:    &cfg.dashFull,
		set:      &cfg.dashFullSet,
	})
}

// parseDashboardPeek reads the side of the dashboard preview band.
func parseDashboardPeek(toks []kdl.Token, i int, cfg *Config) (int, error) {
	return parseBoolWordNode(toks, i, boolWordNode{
		name:     "dashboard-peek",
		noun:     "side",
		words:    [2]string{"right", "down"},
		trueWord: "right",
		field:    &cfg.dashPeekRight,
		set:      &cfg.dashPeekSet,
	})
}

// parseFloatShadow reads the drop shadow switch the floats paint with.
func parseFloatShadow(toks []kdl.Token, i int, cfg *Config) (int, error) {
	return parseBoolWordNode(toks, i, boolWordNode{
		name:     "float-shadow",
		noun:     "switch",
		words:    [2]string{"off", "on"},
		trueWord: "on",
		field:    &cfg.floatShadow,
		set:      &cfg.floatShadowSet,
	})
}

// parseShelfLayout reads where the shelf float stands.
func parseShelfLayout(toks []kdl.Token, i int, cfg *Config) (int, error) {
	return parseBoolWordNode(toks, i, boolWordNode{
		name:     "shelf-layout",
		noun:     "layout",
		words:    [2]string{"centered", "pane"},
		trueWord: "centered",
		field:    &cfg.shelfCentered,
		set:      &cfg.shelfCenteredSet,
	})
}

// parseShelfRail reads where the rail's shelf section sits: following the
// tree, or pinned to the bottom of the sidebar while the tree fits.
func parseShelfRail(toks []kdl.Token, i int, cfg *Config) (int, error) {
	return parseBoolWordNode(toks, i, boolWordNode{
		name:     "shelf-rail",
		noun:     "placement",
		words:    [2]string{"follow", "bottom"},
		trueWord: "bottom",
		field:    &cfg.shelfBottom,
		set:      &cfg.shelfBottomSet,
	})
}

// parseShelfSize reads the centred shelf's share of the pane area.
func parseShelfSize(toks []kdl.Token, i int, cfg *Config) (int, error) {
	return parseIntNode(toks, i, intNode{
		name:  "shelf-size",
		lo:    minShelfSize,
		hi:    100,
		field: &cfg.shelfSize,
		set:   &cfg.shelfSizeSet,
	})
}

// parseScrollSize reads a scroll mode column's share of the view width.
func parseScrollSize(toks []kdl.Token, i int, cfg *Config) (int, error) {
	return parseIntNode(toks, i, intNode{
		name:  "scroll-size",
		lo:    minScrollSize,
		hi:    100,
		field: &cfg.scrollSize,
		set:   &cfg.scrollSizeSet,
	})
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

// checkedStringNode is one quoted string node held to a validator: the name and
// the noun its errors report, the check it must pass, and the field and flag the
// value lands in.
type checkedStringNode struct {
	name  string
	noun  string
	field *string
	set   *bool
	check func(string) error
}

// parseCheckedStringNode reads the quoted value of a node, refuses a duplicate
// and passes the value through the node's check.
func parseCheckedStringNode(toks []kdl.Token, i int, node checkedStringNode) (int, error) {
	if *node.set {
		return i, fmt.Errorf("line %d: duplicate %s node", toks[i].Line, node.name)
	}
	if i+1 >= len(toks) || toks[i+1].Kind != kdl.String {
		return i, fmt.Errorf("line %d: expected a quoted %s after %s", toks[i].Line, node.noun, node.name)
	}
	v := toks[i+1]
	if err := node.check(v.Value); err != nil {
		return i, fmt.Errorf("line %d: %s %s, got %q", v.Line, node.name, err, v.Value)
	}
	*node.field = v.Value
	*node.set = true
	return i + 2, nil
}

// parseWebAddr reads the listen address dm web falls back to.
func parseWebAddr(toks []kdl.Token, i int, cfg *Config) (int, error) {
	return parseCheckedStringNode(toks, i, checkedStringNode{
		name:  "web-addr",
		noun:  "address",
		field: &cfg.webAddr,
		set:   &cfg.webAddrSet,
		check: checkWebAddr,
	})
}

// parseWebToken reads the access token dm web falls back to.
func parseWebToken(toks []kdl.Token, i int, cfg *Config) (int, error) {
	return parseCheckedStringNode(toks, i, checkedStringNode{
		name:  "web-token",
		noun:  "token",
		field: &cfg.webToken,
		set:   &cfg.webTokenSet,
		check: checkWebToken,
	})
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
