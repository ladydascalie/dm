package configdoc

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"dm/internal/kdl"
	"dm/internal/keymap"
	"dm/internal/sin"
	"dm/internal/theme"
)

// TestActionDesc proves every action the built-in keymap binds has a
// description, and that the map carries no action the keymap does not bind.
func TestActionDesc(t *testing.T) {
	bound := map[string]bool{}
	for _, m := range keymap.LoadDefault().Keymaps() {
		for _, a := range m.Actions {
			bound[a.Action] = true
		}
	}
	var missing, extra []string
	for name := range bound {
		if ActionDesc[name] == "" {
			missing = append(missing, name)
		}
	}
	for name := range ActionDesc {
		if !bound[name] {
			extra = append(extra, name)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 {
		t.Errorf("actions without a description: %s", strings.Join(missing, ", "))
	}
	if len(extra) > 0 {
		t.Errorf("descriptions for actions no mode binds: %s", strings.Join(extra, ", "))
	}
}

// TestKeymapModes proves the table carries the nine modes in the keymap
// view's order and that each action has a key and a description.
func TestKeymapModes(t *testing.T) {
	want := []string{"main", "menu", "picker", "switcher", "layout", "scroll", "rename", "box", "help"}
	modes := KeymapModes()
	if len(modes) != len(want) {
		t.Fatalf("got %d modes, want %d", len(modes), len(want))
	}
	for i, name := range want {
		if modes[i].Name != name {
			t.Errorf("mode %d = %q, want %q", i, modes[i].Name, name)
		}
		if modes[i].Desc == "" {
			t.Errorf("mode %q has no description", name)
		}
		if len(modes[i].Actions) == 0 {
			t.Errorf("mode %q has no actions", name)
		}
		for _, a := range modes[i].Actions {
			if a.Key == "" {
				t.Errorf("mode %q action %q has no key", name, a.Name)
			}
			if a.Desc == "" {
				t.Errorf("mode %q action %q has no description", name, a.Name)
			}
		}
	}
}

// TestKeymapModesFoldsPicks proves the nine numbered pick actions print as one
// row per mode that binds the whole run, and that no row claims a key a mode
// does not bind.
func TestKeymapModesFoldsPicks(t *testing.T) {
	for _, m := range KeymapModes() {
		folded := false
		for _, a := range m.Actions {
			if a.Name == "pick-1" {
				t.Errorf("mode %q lists pick-1 on its own", m.Name)
			}
			if a.Name != "pick-1..pick-9" {
				continue
			}
			folded = true
			if a.Key != "1-9" || a.Desc == "" {
				t.Errorf("mode %q folded row = %+v, want key 1-9 and a description", m.Name, a)
			}
		}
		switch m.Name {
		case "menu", "picker", "switcher":
			if !folded {
				t.Errorf("mode %q binds the nine pick keys but has no folded row", m.Name)
			}
		default:
			if folded {
				t.Errorf("mode %q has a folded row but does not bind the run", m.Name)
			}
		}
	}
}

// TestKeymapModesFoldsQueryEdits proves the query-edit pair prints as one row
// in the modes that bind both, and that no other mode carries the folded row.
func TestKeymapModesFoldsQueryEdits(t *testing.T) {
	for _, m := range KeymapModes() {
		folded := false
		for _, a := range m.Actions {
			switch a.Name {
			case "backspace":
				t.Errorf("mode %q lists backspace on its own", m.Name)
			case "delete-word":
				t.Errorf("mode %q lists delete-word on its own", m.Name)
			case "backspace, delete-word":
				folded = true
				if a.Key != "backspace, ctrl+w" {
					t.Errorf("mode %q folded row key = %q, want %q", m.Name, a.Key, "backspace, ctrl+w")
				}
				if a.Desc == "" {
					t.Errorf("mode %q folded row has no description", m.Name)
				}
			}
		}
		bindsBoth := m.Name == "switcher" || m.Name == "rename"
		if bindsBoth != folded {
			t.Errorf("mode %q folded = %v, want %v", m.Name, folded, bindsBoth)
		}
	}
}

// TestConfigNodesParse builds a config that names every node in the table and
// proves the parser accepts it and the getters return the values it sets.
func TestConfigNodesParse(t *testing.T) {
	samples := map[string]string{
		"prefix":            `prefix "ctrl+a"`,
		"default-fold":      `default-fold "unfold"`,
		"tab-min-width":     `tab-min-width 10`,
		"tab-max-width":     `tab-max-width 30`,
		"padding":           `padding 3`,
		"history-lines":     `history-lines 4000`,
		"glyphs":            `glyphs "nerd"`,
		"window-label":      `window-label "{{.ID}}"`,
		"dashboard-preview": `dashboard-preview 25`,
		"palette-rows":      `palette-rows 12`,
		"ask-rows":          `ask-rows 30`,
		"ask-cols":          `ask-cols 120`,
		"ask-split":         `ask-split 70`,
		"diff-command":      `diff-command "git diff --stat"`,
		"web-addr":          `web-addr "you.ts.net:8099"`,
		"web-token":         `web-token "phonepin0001"`,
		"web-auto":          `web-auto true`,
		"dashboard-layout":  `dashboard-layout "float"`,
		"dashboard-peek":    `dashboard-peek "right"`,
		"shelf-layout":      `shelf-layout "pane"`,
		"shelf-rail":        `shelf-rail "bottom"`,
		"shelf-size":        `shelf-size 35`,
		"scroll-size":       `scroll-size 60`,
		"float-shadow":      `float-shadow "on"`,
		"plan-harness":      `plan-harness "sin"`,
		"theme":             `theme "probe"`,
		"keymap":            `keymap "main" { "detach" "D" }`,
		"command":           `command "check" { run "go test ./..." }`,
		"plugin":            `plugin "rail" { exec "/bin/true" where "split" }`,
	}
	if len(samples) != len(ConfigNodes) {
		t.Fatalf("table has %d nodes, test has %d samples", len(ConfigNodes), len(samples))
	}
	var b strings.Builder
	for _, n := range ConfigNodes {
		s, ok := samples[n.Name]
		if !ok {
			t.Fatalf("node %q has no sample", n.Name)
		}
		b.WriteString(s)
		b.WriteString("\n")
	}
	src := b.String()

	cfg, err := keymap.ParseConfig(src)
	if err != nil {
		t.Fatalf("ParseConfig: %v\n%s", err, src)
	}
	if got := cfg.PrefixName(); got != "ctrl+a" {
		t.Errorf("PrefixName = %q, want ctrl+a", got)
	}
	if !cfg.DefaultFoldSet() || !cfg.DefaultFold() {
		t.Errorf("DefaultFoldSet = %v, DefaultFold = %v, want true, true", cfg.DefaultFoldSet(), cfg.DefaultFold())
	}
	if got := cfg.TabMinWidth(); got != 10 {
		t.Errorf("TabMinWidth = %d, want 10", got)
	}
	if got := cfg.TabMaxWidth(); got != 30 {
		t.Errorf("TabMaxWidth = %d, want 30", got)
	}
	if got := cfg.Padding(); got != 3 {
		t.Errorf("Padding = %d, want 3", got)
	}
	if got := cfg.HistoryLines(); got != 4000 {
		t.Errorf("HistoryLines = %d, want 4000", got)
	}
	if got := cfg.GlyphSet(); got != theme.GlyphNerd {
		t.Errorf("GlyphSet = %v, want nerd", got)
	}
	if got := cfg.WindowLabel(); got != "{{.ID}}" {
		t.Errorf("WindowLabel = %q, want %q", got, "{{.ID}}")
	}
	if got := cfg.DashboardPreview(); got != 25 {
		t.Errorf("DashboardPreview = %d, want 25", got)
	}
	if got := cfg.PaletteRows(); got != 12 {
		t.Errorf("PaletteRows = %d, want 12", got)
	}
	if got := cfg.DiffCommand(); got != "git diff --stat" {
		t.Errorf("DiffCommand = %q, want %q", got, "git diff --stat")
	}
	if got := cfg.WebAddr(); got != "you.ts.net:8099" {
		t.Errorf("WebAddr = %q, want %q", got, "you.ts.net:8099")
	}
	if !cfg.WebAddrSet() {
		t.Error("WebAddrSet = false, want true")
	}
	if got := cfg.WebToken(); got != "phonepin0001" {
		t.Errorf("WebToken = %q, want %q", got, "phonepin0001")
	}
	if !cfg.WebTokenSet() {
		t.Error("WebTokenSet = false, want true")
	}
	if !cfg.WebAuto() {
		t.Error("WebAuto = false, want true")
	}
	if !cfg.FloatShadow() {
		t.Error("FloatShadow = false, want true")
	}
	if got := cfg.PlanHarness(); got != "sin" {
		t.Errorf("PlanHarness = %q, want %q", got, "sin")
	}
	if cfg.DashboardFullScreen() {
		t.Error("DashboardFullScreen = true, want the float layout")
	}
	if cfg.DashboardPeekDown() {
		t.Error("DashboardPeekDown = true, want the right band")
	}
	// The node's other value: down is the default the table names.
	down, err := keymap.ParseConfig(`dashboard-peek "down"`)
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	if !down.DashboardPeekDown() {
		t.Error("DashboardPeekDown = false, want the down band")
	}
	if cfg.ShelfCentered() {
		t.Error("ShelfCentered = true, want the pane layout")
	}
	if got := cfg.ShelfSize(); got != 35 {
		t.Errorf("ShelfSize = %d, want 35", got)
	}
	if got := cfg.ScrollSize(); got != 60 {
		t.Errorf("ScrollSize = %d, want 60", got)
	}
	if got := cfg.Key("main", "detach"); got != "D" {
		t.Errorf("Key(main, detach) = %q, want D", got)
	}

	// The theme node carries no name getter, so LoadPath is what proves it
	// reaches the theme loader. The theme file sets one slot the built-in theme
	// does not use.
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "config.kdl"), src)
	writeFile(t, filepath.Join(dir, "themes", "probe.kdl"), `palette {
	"rail-bg" "#010203"
}`)
	loaded, err := keymap.LoadPath(filepath.Join(dir, "config.kdl"))
	if err != nil {
		t.Fatalf("LoadPath: %v", err)
	}
	want := theme.RGB{R: 1, G: 2, B: 3}
	if got := loaded.Theme().Palette.RailBG; got != want {
		t.Errorf("theme rail-bg = %+v, want %+v", got, want)
	}
}

// TestConfigNodeDefaults proves the built-in default each table row names is
// the one the shipped default config uses. Every value it can read comes from
// keymap.LoadDefault(), which parses defaultConfigKDL, so a changed default
// fails here instead of leaving the page lying with a green gate. A node with
// no getter keeps its literal: theme names no default theme, and keymap is the
// shipped table itself.
func TestConfigNodeDefaults(t *testing.T) {
	cfg := keymap.LoadDefault()
	either := func(on bool, yes, no string) string {
		if on {
			return yes
		}
		return no
	}
	declared := func(n int) string {
		if n == 0 {
			return "none"
		}
		return strconv.Itoa(n) + " in the shipped default"
	}
	want := map[string]string{
		"prefix":            `"` + cfg.PrefixName() + `"`,
		"default-fold":      either(cfg.DefaultFold(), `"unfold"`, `"fold"`),
		"tab-min-width":     strconv.Itoa(cfg.TabMinWidth()),
		"tab-max-width":     strconv.Itoa(cfg.TabMaxWidth()),
		"padding":           strconv.Itoa(cfg.Padding()),
		"history-lines":     strconv.Itoa(cfg.HistoryLines()),
		"glyphs":            `"` + cfg.GlyphSet().String() + `"`,
		"window-label":      `"` + cfg.WindowLabel() + `"`,
		"dashboard-preview": strconv.Itoa(cfg.DashboardPreview()),
		"palette-rows":      strconv.Itoa(cfg.PaletteRows()),
		"ask-rows":          strconv.Itoa(cfg.AskRows()),
		"ask-cols":          strconv.Itoa(cfg.AskCols()),
		"ask-split":         strconv.Itoa(cfg.AskSplit()),
		"diff-command":      `"` + cfg.DiffCommand() + `"`,
		"web-addr":          `"` + cfg.WebAddr() + `"`,
		"web-token":         "",
		"web-auto":          either(cfg.WebAuto(), "true", "false"),
		"dashboard-layout":  either(cfg.DashboardFullScreen(), `"full"`, `"float"`),
		"dashboard-peek":    either(cfg.DashboardPeekDown(), `"down"`, `"right"`),
		"shelf-layout":      either(cfg.ShelfCentered(), `"centered"`, `"pane"`),
		"shelf-rail":        either(cfg.ShelfBottom(), `"bottom"`, `"follow"`),
		"shelf-size":        strconv.Itoa(cfg.ShelfSize()),
		"scroll-size":       strconv.Itoa(cfg.ScrollSize()),
		"float-shadow":      either(cfg.FloatShadow(), `"on"`, `"off"`),
		"plan-harness":      cfg.PlanHarness(),
		"theme":             "",
		"keymap":            "the built-in table",
		"command":           declared(len(cfg.Commands())),
		"plugin":            declared(len(cfg.Plugins())),
	}
	for _, n := range ConfigNodes {
		if got, ok := want[n.Name]; !ok {
			t.Errorf("node %q has no expected default in the test", n.Name)
		} else if n.Default != got {
			t.Errorf("node %q default = %q, want %q", n.Name, n.Default, got)
		}
	}
	for name := range want {
		found := false
		for _, n := range ConfigNodes {
			if n.Name == name {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("test expects node %q, table has none", name)
		}
	}
}

// TestThemeKeys writes a theme file that names every key in the table and loads
// it. The parser rejects an unknown key, so the test proves the list matches
// the parser. Naming every key at its default must reproduce the built-in
// theme.
func TestThemeKeys(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "themes", "probe.kdl"), themeFileFromKeys(ThemeKeys()))
	got, err := theme.LoadThemeFile(dir, "probe")
	if err != nil {
		t.Fatalf("LoadThemeFile: %v", err)
	}
	if want := sampleDefaultTheme(); !reflect.DeepEqual(got, want) {
		t.Errorf("theme from named defaults does not equal the built-in theme")
	}
}

// TestThemeSampleKDL proves the sample parses, paints the built-in theme, and
// names every key in the table.
func TestThemeSampleKDL(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "themes", "sample.kdl"), ThemeSampleKDL)
	got, err := theme.LoadThemeFile(dir, "sample")
	if err != nil {
		t.Fatalf("LoadThemeFile: %v", err)
	}
	if want := sampleDefaultTheme(); !reflect.DeepEqual(got, want) {
		t.Errorf("ThemeSampleKDL does not paint the built-in theme")
	}

	named := sampleKeyNames(t, ThemeSampleKDL)
	for _, k := range ThemeKeys() {
		name := k.Block + "." + k.Name
		if !named[name] {
			t.Errorf("ThemeSampleKDL does not name %s", name)
		}
	}
	if !named["glyphs.git-mark"] {
		t.Error("ThemeSampleKDL does not name the git mark, the one glyph key that carries a Nerd Font form")
	}
}

// TestEnvVars proves every variable in the table is read by a source file: by
// a literal os.Getenv call, by an env func the caller injects, or by a named
// constant. sin reads SIN_TOOLS through an injected env func, so a search for
// os.Getenv alone would either miss it or force the reader to spell the name
// twice.
func TestEnvVars(t *testing.T) {
	root := repoRoot(t)
	reads := map[string]bool{}
	// sin.MCPConfigEnv is the one variable sin names as a constant, and its
	// value is the table's row.
	consts := map[string]bool{sin.MCPConfigEnv: true}
	re := regexp.MustCompile(`(?:os\.Getenv|env)\(\s*"([A-Z0-9_]+)"\s*\)`)
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "testdata" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range re.FindAllStringSubmatch(string(data), -1) {
			reads[m[1]] = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	for _, e := range EnvVars {
		if !reads[e.Name] && !consts[e.Name] {
			t.Errorf("%s has no os.Getenv or env() read and no constant in a source file", e.Name)
		}
	}
}

// TestFilesConfigKDL proves the config.kdl row names every node the parser
// accepts, so the prose cannot lag the node table again, and pins the file
// paths the table lists.
func TestFilesConfigKDL(t *testing.T) {
	var desc string
	paths := make([]string, 0, len(Files))
	for _, f := range Files {
		paths = append(paths, f.Path)
		if f.Path == "$XDG_CONFIG_HOME/dm/config.kdl" {
			desc = f.Desc
		}
	}
	if desc == "" {
		t.Fatal("Files has no config.kdl row")
	}
	lower := strings.ToLower(desc)
	var missing []string
	for _, n := range ConfigNodes {
		if !strings.Contains(lower, n.Name) {
			missing = append(missing, n.Name)
		}
	}
	if len(missing) > 0 {
		t.Errorf("config.kdl description omits the nodes: %s", strings.Join(missing, ", "))
	}
	want := []string{
		"$DM_STATE/sessions/<name>/state.json",
		"$DM_STATE/sessions/<name>/server.sock",
		"$DM_STATE/sessions/<name>/panes/<id>.sock",
		"$DM_STATE/sessions/<name>/panes/<id>.log",
		"$XDG_CONFIG_HOME/dm/config.kdl",
		"$XDG_CONFIG_HOME/dm/themes/<name>.kdl",
		"$XDG_CONFIG_HOME/dm/sin.kdl",
		"$XDG_CONFIG_HOME/dm/sin-system.md",
		"$XDG_CONFIG_HOME/dm/sin-key",
		"$XDG_CONFIG_HOME/dm/sin-mcp.json",
		"$XDG_CONFIG_HOME/dm/sin-tools/",
		"$XDG_CONFIG_HOME/dm/sin-allow/<name>.jsonl",
		"<workspace>/.sin-hooks.kdl",
		"$XDG_STATE_HOME/sin/tools/",
		"$XDG_STATE_HOME/sin/sessions/<workspace>/<session>.jsonl",
		"$XDG_STATE_HOME/sin/scratch/<workspace>/<session>/",
		"$XDG_STATE_HOME/sin/mcp.log",
		"$XDG_STATE_HOME/sin/mcp-auth.json",
		"$XDG_CACHE_HOME/sin/models.json",
		"$DM_STATE/sessions/<name>/mcp.sock",
	}
	if !reflect.DeepEqual(paths, want) {
		t.Errorf("Files paths = %v, want %v", paths, want)
	}
}

// sampleDefaultTheme is the theme a file that names every key at its default
// paints. An explicit fold caret, git mark or state glyph also replaces its
// Nerd Font form.
func sampleDefaultTheme() theme.Theme {
	d := theme.DefaultTheme()
	d.Glyphs.NerdFoldOpen = d.Glyphs.FoldOpen
	d.Glyphs.NerdFoldClosed = d.Glyphs.FoldClosed
	d.Glyphs.NerdGitMark = d.Glyphs.GitMark
	for name, style := range d.States {
		style.NerdGlyph = style.Glyph
		d.States[name] = style
	}
	return d
}

// themeFileFromKeys renders a theme file that names every key at its default.
func themeFileFromKeys(keys []ThemeKey) string {
	var palette, accents, glyphs []ThemeKey
	states := map[string][]ThemeKey{}
	for _, k := range keys {
		switch {
		case k.Block == "palette":
			palette = append(palette, k)
		case k.Block == "accents":
			accents = append(accents, k)
		case k.Block == "glyphs":
			glyphs = append(glyphs, k)
		case strings.HasPrefix(k.Block, "states."):
			name := strings.TrimPrefix(k.Block, "states.")
			states[name] = append(states[name], k)
		default:
			panic("unknown theme block " + k.Block)
		}
	}
	var b strings.Builder
	writeBlock := func(block string, ks []ThemeKey) {
		b.WriteString(block)
		b.WriteString(" {\n")
		for _, k := range ks {
			b.WriteString("\t\"")
			b.WriteString(k.Name)
			b.WriteString("\" \"")
			b.WriteString(k.Default)
			b.WriteString("\"\n")
		}
		b.WriteString("}\n\n")
	}
	writeBlock("palette", palette)
	writeBlock("accents", accents)
	writeBlock("glyphs", glyphs)
	b.WriteString("states {\n")
	for _, name := range stateNames {
		ks, ok := states[name]
		if !ok {
			panic("theme keys are missing state " + name)
		}
		b.WriteString("\t\"")
		b.WriteString(name)
		b.WriteString("\" {\n")
		for _, k := range ks {
			b.WriteString("\t\t\"")
			b.WriteString(k.Name)
			b.WriteString("\" \"")
			b.WriteString(k.Default)
			b.WriteString("\"\n")
		}
		b.WriteString("\t}\n")
	}
	b.WriteString("}\n")
	return b.String()
}

// sampleKeyNames scans a theme file and returns "block.key" for every key. A
// state key is "states.<state>.<key>".
func sampleKeyNames(t *testing.T, src string) map[string]bool {
	t.Helper()
	toks, err := kdl.Scan(src)
	if err != nil {
		t.Fatalf("kdl.Scan: %v", err)
	}
	out := map[string]bool{}
	i := 0
	for i < len(toks) && toks[i].Kind != kdl.EOF {
		block := toks[i].Value
		i++
		i = skip(t, toks, i, kdl.LBrace)
		for i < len(toks) && toks[i].Kind != kdl.RBrace {
			if block == "states" {
				state := toks[i].Value
				i++
				i = skip(t, toks, i, kdl.LBrace)
				for i < len(toks) && toks[i].Kind != kdl.RBrace {
					key := toks[i].Value
					i += 2
					out["states."+state+"."+key] = true
				}
				i = skip(t, toks, i, kdl.RBrace)
				continue
			}
			key := toks[i].Value
			i += 2
			out[block+"."+key] = true
		}
		i = skip(t, toks, i, kdl.RBrace)
	}
	return out
}

// skip proves toks[i] has kind want and returns i+1.
func skip(t *testing.T, toks []kdl.Token, i int, want kdl.Kind) int {
	t.Helper()
	if i >= len(toks) || toks[i].Kind != want {
		t.Fatalf("token %d is not the expected kind %v", i, want)
	}
	return i + 1
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("MkdirAll %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile %s: %v", path, err)
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test directory")
		}
		dir = parent
	}
}
