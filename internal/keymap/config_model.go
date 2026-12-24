// Package keymap holds the keymap config model, the KDL loader and the help
// table.
package keymap

import (
	"dm/internal/theme"
)

// MatchState tells the caller what Match found in the input buffer.
type MatchState int

const (
	// NoMatch means no binding matches the buffer.
	NoMatch MatchState = iota
	// Partial means the buffer is a prefix of a longer binding. The caller
	// waits for more bytes. The action and consumed count are zero.
	Partial
	// Match means a binding matched. The action and consumed count are set.
	Match
)

// binding maps a key sequence to an action name.
type binding struct {
	bytes  []byte
	action string
}

// mode is one keymap: action to key name, key bytes to action, the help
// section tag per action, and the actions the file unbind with "none".
type mode struct {
	actions  map[string]string
	sections map[string]string
	unbound  map[string]bool
	bindings []binding
}

// Command is one user-defined command: the name a keymap action refers to as
// "command:<name>", and the shell text it runs.
// Plugin is one user-declared plugin: the argv the host runs, the folder it
// runs in, where its pane opens, and the environment it adds. A keymap names
// it as "plugin:<name>".
type Plugin struct {
	Name  string
	Exec  []string
	Cwd   string
	Where string
	Env   []string
}

type Command struct {
	Name string
	Run  string
}

// Config is the loaded keymap. It carries the prefix key and one keymap per
// mode. A zero Config is not valid; use LoadDefault or a Load function. A nil
// Config reads as the built-in defaults, because every accessor reports one.
type Config struct {
	prefixName     string
	prefixBytes    []byte
	modes          map[string]*mode
	themeName      string
	theme          theme.Theme
	defaultFold    bool
	defaultFoldSet bool
	tabMin         int
	tabMax         int
	padding        int
	paddingSet     bool
	// historyLines is the scrollback window in lines. Zero means the config
	// never named the node.
	historyLines   int
	glyphSet       theme.GlyphSet
	glyphSetSet    bool
	windowLabel    string
	windowLabelSet bool
	// dashPreview is the dashboard's starting preview share of the body, in
	// percent. Zero means the band starts hidden; dashPreviewSet separates that
	// from a config that never named the node.
	dashPreview    int
	dashPreviewSet bool
	// paletteRows caps the command palette's visible rows. paletteRowsSet
	// separates the default from a config that never named the node.
	paletteRows    int
	paletteRowsSet bool
	// askRows is the fewest interior rows the ask float reserves and askCols the
	// most columns it takes. The Set fields separate the defaults from a config
	// that never named the nodes.
	askRows    int
	askRowsSet bool
	askCols    int
	askColsSet bool
	// askSplit is the share of the ask box the detail column takes, in percent.
	// askSplitSet separates the default from a config that never named it.
	askSplit    int
	askSplitSet bool
	// dashFull is the dashboard's shape: true takes the whole screen, false
	// centres the palette over the panes. dashFullSet separates the default
	// from a config that never named the node.
	dashFull    bool
	dashFullSet bool
	// dashPeekRight is the dashboard preview band's side: true puts it beside
	// the table on the right, false under it. The zero value is the down band,
	// which is the default. dashPeekSet separates the default from a config
	// that never named the node.
	dashPeekRight bool
	dashPeekSet   bool
	// floatShadow is the drop shadow the floats paint beside and under their
	// box. floatShadowSet separates the default from a config that never
	// named the node.
	floatShadow    bool
	floatShadowSet bool
	// shelfCentered places the shelf float: true centres it over the pane
	// area, false lays it over the focused pane. shelfCenteredSet separates the
	// default from a config that never named the node.
	shelfCentered    bool
	shelfCenteredSet bool
	// shelfSize is the centred shelf's share of the pane area, in percent.
	// shelfSizeSet separates the default from a config that never named it.
	shelfSize    int
	shelfSizeSet bool
	// shelfBottom pins the rail's shelf section to the bottom of the sidebar
	// while the tree fits, instead of letting it follow the tree.
	// shelfBottomSet separates the default from a config that never named the
	// node.
	shelfBottom    bool
	shelfBottomSet bool
	// scrollSize is a scroll mode column's share of the view width, in percent.
	// scrollSizeSet separates the default from a config that never named it.
	scrollSize    int
	scrollSizeSet bool
	// diffCommand is the shell command the dashboard diff key runs in a
	// floating pane. An empty value means the config never named the node.
	diffCommand string
	// webAddr is the host:port dm web listens on when --addr is absent. An
	// empty value means the config never named the node, or named it empty.
	// webAddrSet separates a named empty value from a config with no node.
	webAddr    string
	webAddrSet bool
	// webToken is the access token dm web serves when --token is absent, so a
	// phone's URL survives every restart, every state tree move and every new
	// session directory. An empty value means the config never named the node,
	// and the session's web.token decides.
	webToken    string
	webTokenSet bool
	// webAuto is true when the session daemon starts the web listener on its
	// own, so the page is live without a `dm web` in a pane. Absent or false
	// means off: a listener nobody asked for is a listener nobody watches.
	webAuto    bool
	webAutoSet bool
	// planHarness is the harness `dm plan up` spawns a plan's lanes under when
	// the plan names none. An empty value means the config never named the node.
	// planHarnessSet separates a named value from a config with no node, and
	// carries the duplicate refusal.
	planHarness    string
	planHarnessSet bool
	// commands maps a command name to its run text. A config without a
	// command block carries an empty map.
	commands map[string]string
	// plugins maps a plugin name to its declaration. A config without a
	// plugin block carries an empty map.
	plugins map[string]Plugin
}
