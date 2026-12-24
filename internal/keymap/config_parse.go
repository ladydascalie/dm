package keymap

import (
	"fmt"

	"dm/internal/kdl"
	"dm/internal/theme"
)

// parseKeymaps walks the top-level tokens and fills cfg.modes and cfg.commands.
// It rejects unknown nodes, duplicate actions in one mode, empty keys,
// malformed blocks and bindings to commands the file does not define. Multiple
// keymap nodes for one mode merge.
func parseKeymaps(toks []kdl.Token, cfg *Config) error {
	plugins, err := findPlugins(toks)
	if err != nil {
		return err
	}
	cfg.plugins = plugins
	commands, err := findCommands(toks)
	if err != nil {
		return err
	}
	cfg.commands = commands
	return parseNodes(toks, cfg)
}

// parseNodes walks the top-level nodes and fills cfg with what each one names.
// Every node parser returns the index past the node it read.
func parseNodes(toks []kdl.Token, cfg *Config) error {
	for i := 0; i < len(toks); {
		t := toks[i]
		if t.Kind == kdl.EOF {
			return nil
		}
		if t.Kind != kdl.Ident {
			return fmt.Errorf("line %d: expected node name, got %q", t.Line, t.Value)
		}
		next, err := parseNode(toks, i, cfg)
		if err != nil {
			return err
		}
		i = next
	}
	return nil
}

// parseNode parses the node at toks[i], which is its name ident, and returns
// the index past it.
func parseNode(toks []kdl.Token, i int, cfg *Config) (int, error) {
	switch toks[i].Value {
	case "prefix":
		return parsePrefixNode(toks, i)
	case "default-fold":
		return parseDefaultFold(toks, i, cfg)
	case "tab-min-width":
		return parseTabWidthNode(toks, i, cfg, "tab-min-width", &cfg.tabMin)
	case "tab-max-width":
		return parseTabWidthNode(toks, i, cfg, "tab-max-width", &cfg.tabMax)
	case "padding":
		return parsePadding(toks, i, cfg)
	case "history-lines":
		return parseHistoryLines(toks, i, cfg)
	case "glyphs":
		return parseGlyphs(toks, i, cfg)
	case "window-label":
		return parseWindowLabel(toks, i, cfg)
	case "dashboard-preview":
		return parseDashboardPreview(toks, i, cfg)
	case "palette-rows":
		return parsePaletteRows(toks, i, cfg)
	case "ask-rows":
		return parseAskRows(toks, i, cfg)
	case "ask-cols":
		return parseAskCols(toks, i, cfg)
	case "ask-split":
		return parseAskSplit(toks, i, cfg)
	case "dashboard-layout":
		return parseDashboardLayout(toks, i, cfg)
	case "dashboard-peek":
		return parseDashboardPeek(toks, i, cfg)
	case "float-shadow":
		return parseFloatShadow(toks, i, cfg)
	case "shelf-layout":
		return parseShelfLayout(toks, i, cfg)
	case "shelf-size":
		return parseShelfSize(toks, i, cfg)
	case "shelf-rail":
		return parseShelfRail(toks, i, cfg)
	case "scroll-size":
		return parseScrollSize(toks, i, cfg)
	case "diff-command":
		return parseDiffCommand(toks, i, cfg)
	case "web-addr":
		return parseWebAddr(toks, i, cfg)
	case "web-token":
		return parseWebToken(toks, i, cfg)
	case "web-auto":
		return parseWebAuto(toks, i, cfg)
	case "plan-harness":
		return parsePlanHarness(toks, i, cfg)
	case "theme":
		return parseThemeNode(toks, i, cfg)
	case "keymap":
		return parseKeymapNode(toks, i, cfg)
	case "command", "plugin":
		// findCommands and findPlugins parsed and validated the block;
		// consume its tokens so the body is not read as nodes.
		return consumeDeclBlock(toks, i), nil
	}
	return i, fmt.Errorf("line %d: unknown node %q", toks[i].Line, toks[i].Value)
}

// parseConfig parses the frozen KDL keymap shape. It returns a clear error with
// the line when the text is malformed.
func parseConfig(src string) (*Config, error) {
	toks, err := kdl.Scan(src)
	if err != nil {
		return nil, err
	}
	prefixName, prefixBytes, err := findPrefix(toks)
	if err != nil {
		return nil, err
	}
	cfg := &Config{
		prefixName:  prefixName,
		prefixBytes: prefixBytes,
		modes:       make(map[string]*mode),
		theme:       theme.DefaultTheme(),
	}
	if err := parseKeymaps(toks, cfg); err != nil {
		return nil, err
	}
	// A min above the effective max, the default included, clamps every tab
	// up to the min and back down to the max, so the node is a silent no-op.
	// The same holds for a max below the effective min. The default bound is
	// consulted only for the node the file does not name: a pair that names
	// both bounds is internally consistent whatever the defaults are.
	switch {
	case cfg.tabMin != 0 && cfg.tabMax != 0 && cfg.tabMax < cfg.tabMin:
		return nil, fmt.Errorf("tab-max-width %d is below tab-min-width %d", cfg.tabMax, cfg.tabMin)
	case cfg.tabMin != 0 && cfg.tabMax == 0 && cfg.tabMin > defaultTabMax:
		return nil, fmt.Errorf("tab-min-width %d is above the default tab-max-width %d; set tab-max-width too", cfg.tabMin, defaultTabMax)
	case cfg.tabMax != 0 && cfg.tabMin == 0 && cfg.tabMax < defaultTabMin:
		return nil, fmt.Errorf("tab-max-width %d is below the default tab-min-width %d; set tab-min-width too", cfg.tabMax, defaultTabMin)
	}
	return cfg, nil
}

// ParseConfig parses the frozen KDL keymap shape. It returns a clear error with
// the line when the text is malformed.
func ParseConfig(src string) (*Config, error) {
	return parseConfig(src)
}
