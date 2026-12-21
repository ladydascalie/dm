package clidoc

import (
	"fmt"
	"strings"

	"dm/internal/configdoc"
	"dm/internal/keymap"
)

// ManPage renders the man page from cliCommands, the same table the usage text
// comes from. docs/dm.1 is a committed snapshot of this output, and a test
// fails when the two drift.

// manDate is the page date. It changes only when the page changes.
const manDate = "2026-11-27"

// manField is one JSON field dm exec accepts.
type manField struct {
	name string
	desc string
}

// manActionFields is the JSON surface of dm exec, in the order the page lists
// it. The names are the json tags on Msg.
var manActionFields = []manField{
	{"action", "the action name, required"},
	{"target", "the pane, window or workspace id the action acts on"},
	{"dir", "split or focus direction: left, right, up or down; swap-panes, move-window and move-workspace swap by direction instead of other"},
	{"fg", "term-colours: the foreground colour the client terminal reported"},
	{"bg", "term-colours: the background colour the client terminal reported"},
	{"other", "the second pane: resize-split, swap-panes and move-pane"},
	{"msg", "text to type into a pane"},
	{"enter", "press enter after msg"},
	{"name", "a new name for a window, workspace or pane; split: the name the new pane carries from its first state"},
	{"window", "new-workspace: the window name"},
	{"index", "select-window: the window number; set-rail: the rail width"},
	{"id", "request id, echoed in the reply"},
	{"cwd", "working directory for a new pane, window or workspace"},
	{"ratio", "split ratio, 0 to 1"},
	{"nofocus", "do not move focus to the new pane"},
	{"shelf", "split: leave the new pane on the shelf"},
	{"group", "split: the shelf group the new pane joins, shown as a subheader in the sidebar"},
	{"owner", "split: an owner mark on the new shelf pane, carried from PaneState; dm stores the string and reads no meaning into it"},
	{"layout", "select-layout: even-horizontal, even-vertical, main-horizontal, main-vertical or tiled; next cycles the stored preset forward"},
	{"on", "synchronize-panes and scroll-layout: true or false; absent toggles"},
	{"float", "float-open and float-close: the client-chosen float id"},
	{"command", "float-open: the command to run instead of the diff command"},
	{"label", "float-open: the float title, default the command's first word"},
	{"argv", "split, new-window and new-workspace: the program and arguments a new pane runs instead of a shell"},
	{"cols", "terminal columns"},
	{"rows", "terminal rows"},
	{"keys", "raw bytes to write to a pane"},
	{"data", "raw bytes"},
	{"count", "history rows above the screen"},
	{"res", "the verb payload for the msg-* actions; set-secrets carries the redaction values"},
	{"tool", "secret-register: the tool that prints the value, op or pass"},
	{"ref", "secret-register: the op:// URI or store path the tool resolves"},
	{"upstream", "secret-register: the proxy upstream URL the secret rides to"},
	{"header", "secret-register: the proxy header template, {} marks the value slot"},
	{"path", "secret-hydrate: the file the value is written to, out of band"},
	{"trust", "secret-sync: true trusts a mapping outside the config directory, false enforces the untrusted rule; absent resolves it from the mapping's path"},
	{"env", "secret-register: extra environment entries for the tool, as KEY=VALUE; credential names are refused"},
}

// manActionNames is every action the server accepts through dm exec.
var manActionNames = []string{
	"ping", "term-colours", "stats", "list", "read", "screen", "history", "yank", "replay", "status",
	"write-to", "exec", "keys",
	"split", "zoom-pane", "set-rail", "reload", "restart", "resize-split",
	"focus", "focus-dir", "next-pane", "prev-pane", "close-pane",
	"close-window", "new-window", "next-window", "prev-window", "select-window",
	"new-workspace", "next-workspace", "prev-workspace", "list-workspaces",
	"list-panes", "pane", "toggle-fold", "set-pane-name",
	"focus-window", "focus-workspace", "close-workspace",
	"rename-window", "rename-workspace", "set-project",
	"swap-panes", "move-pane", "move-window", "move-workspace",
	"select-layout", "layout", "web-info", "synchronize-panes", "scroll-layout",
	"float-open", "float-close",
	"shelve-pane", "pop-pane",
	"msg-post", "msg-list", "msg-clear", "msg-wait", "msg-sub",
	"msg-watchers", "msg-schema",
	"secret-register", "secret-list", "secret-revoke",
	"secret-use", "secret-hydrate", "secret-type",
	"secret-sync",
	"ask-open", "ask-await", "ask-answer", "ask-close", "ask-list",
	"form-open", "form-await", "form-answer", "form-close", "form-list",
}

// roffEscape makes text safe for a roff line. A backslash becomes \e, and a
// leading dot or apostrophe, which roff reads as a control line, gets \&.
func roffEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\e`)
	if strings.HasPrefix(s, ".") || strings.HasPrefix(s, "'") {
		s = `\&` + s
	}
	return s
}

// roffBold wraps escaped text in bold.
func roffBold(s string) string { return `\fB` + roffEscape(s) + `\fP` }

// roffItalic wraps escaped text in italic.
func roffItalic(s string) string { return `\fI` + roffEscape(s) + `\fP` }

// ManPage renders the whole page.
func ManPage() string {
	var b strings.Builder
	manHeader(&b)
	manCommands(&b)
	manActions(&b)
	manKeys(&b)

	b.WriteString(manKeymaps())

	b.WriteString(manConfig())
	b.WriteString(manTheme())

	b.WriteString(manCopySelect())

	b.WriteString(manPromptMarks())

	b.WriteString(manLayouts())
	b.WriteString(manForms())

	manFiles(&b)
	manEnvironment(&b)

	b.WriteString(".SH SEE ALSO\n")
	b.WriteString(".BR tmux (1)\n")

	return b.String()
}

// manHeader is the title, the name and the synopsis.
func manHeader(b *strings.Builder) {
	fmt.Fprintf(b, ".TH DM 1 %q %q %q\n", manDate, "dm", "User Commands")

	b.WriteString(".SH NAME\n")
	b.WriteString("dm \\- durable terminal multiplexer\n")

	b.WriteString(".SH SYNOPSIS\n")
	b.WriteString(".B dm\n")
	b.WriteString("[\\fIcommand\\fP] [\\fIoptions\\fP]\n")
	b.WriteString(".br\n")
	b.WriteString(".B dm\n")
	b.WriteString("[\\fB\\-s\\fP \\fIname\\fP]\n")
	b.WriteString(".br\n")
	b.WriteString(".B dm\n")
	b.WriteString("[\\fB\\-L\\fP \\fIlayout\\fP] [\\fB\\-s\\fP \\fIname\\fP] [\\fB\\-\\-force\\fP]\n")
}

// manCommands is the COMMANDS section: one entry per row of the table, with its
// aliases, its flags and its example.
func manCommands(b *strings.Builder) {
	b.WriteString(".SH COMMANDS\n")
	b.WriteString("A command is the first word after dm. With no command, dm attaches to a session, creating it if needed.\n")
	for _, c := range cliCommands {
		b.WriteString(".TP\n")
		b.WriteString(roffBold(c.line()))
		b.WriteString("\n")
		b.WriteString(roffEscape(c.summary))
		b.WriteString("\n")
		if len(c.aliases) > 0 {
			b.WriteString(".br\n")
			b.WriteString("Aliases: ")
			b.WriteString(roffEscape(strings.Join(c.aliases, ", ")))
			b.WriteString(".\n")
		}
		for _, f := range c.flags {
			b.WriteString(".br\n")
			b.WriteString(roffBold(f.text()))
			b.WriteString(" ")
			b.WriteString(roffEscape(f.desc))
			b.WriteString("\n")
		}
		for _, e := range c.extra {
			b.WriteString(".br\n")
			b.WriteString(roffBold("dm " + c.name + " " + e.args))
			b.WriteString(" ")
			b.WriteString(roffEscape(e.summary))
			b.WriteString("\n")
		}
		if c.example != "" {
			b.WriteString(".br\n")
			b.WriteString("Example: ")
			b.WriteString(roffBold(c.example))
			b.WriteString("\n")
		}
	}
}

// manActions is the ACTIONS section: the JSON fields, then one example per
// action.
func manActions(b *strings.Builder) {
	b.WriteString(".SH ACTIONS\n")
	b.WriteString("dm exec takes one JSON object. The fields are:\n")
	for _, f := range manActionFields {
		b.WriteString(".TP\n")
		b.WriteString(roffBold(f.name))
		b.WriteString("\n")
		b.WriteString(roffEscape(f.desc))
		b.WriteString("\n")
	}
	b.WriteString(".PP\n")
	b.WriteString("The action field names one of these. Each example is one JSON object, carrying only the fields that action needs.\n")
	for _, n := range manActionNames {
		b.WriteString(".TP\n")
		b.WriteString(roffBold(n))
		b.WriteString("\n")
		ex, ok := actionExampleOf(n)
		if !ok {
			ex = `{"action":"` + n + `"}`
		}
		b.WriteString(".nf\n")
		b.WriteString(roffEscape(ex))
		b.WriteString("\n")
		b.WriteString(".fi\n")
	}
}

// manKeys is the KEYS section: the default keymap, and the two notes the page
// closes it with.
func manKeys(b *strings.Builder) {
	b.WriteString(".SH KEYS\n")
	b.WriteString("The default keymap. A key label is the key pressed after the prefix key.\n")
	for _, e := range keymap.LoadDefault().HelpEntries() {
		b.WriteString(".TP\n")
		b.WriteString(roffBold(e.Key))
		b.WriteString("\n")
		action := e.Action
		if e.Section != "" {
			action += " (" + e.Section + ")"
		}
		b.WriteString(roffEscape(action))
		b.WriteString("\n")
	}
	b.WriteString(".PP\n")
	b.WriteString(roffEscape(ToggleSecretsNote))
	b.WriteString("\n")
	b.WriteString(".PP\n")
	b.WriteString(roffEscape(WebNote))
	b.WriteString("\n")
}

// manFiles is the FILES section.
func manFiles(b *strings.Builder) {
	b.WriteString(".SH FILES\n")
	b.WriteString("Paths use $DM_STATE, $XDG_CONFIG_HOME, $XDG_STATE_HOME and $XDG_CACHE_HOME as ENVIRONMENT describes. A sin path is a sin-named file in dm's config directory, or a directory under $XDG_STATE_HOME/sin.\n")
	for _, f := range docsFiles() {
		b.WriteString(".TP\n")
		b.WriteString(roffBold(f.Path))
		b.WriteString("\n")
		b.WriteString(roffEscape(f.Desc))
		b.WriteString("\n")
	}
}

// manEnvironment is the ENVIRONMENT section, with the pane note it closes on.
func manEnvironment(b *strings.Builder) {
	b.WriteString(".SH ENVIRONMENT\n")
	for _, e := range configdoc.EnvVars {
		if e.TestOnly {
			continue
		}
		b.WriteString(".TP\n")
		b.WriteString(roffBold(e.Name))
		b.WriteString("\n")
		b.WriteString(roffEscape(e.Desc))
		b.WriteString("\n")
	}
	b.WriteString("\n")
	b.WriteString(roffEscape(PaneEnvNote))
	b.WriteString("\n")
}

// manLayouts renders the LAYOUTS section: what a layout file holds, how it is
// captured, the seeding rule, the fidelity limit and one sample file.
func manLayouts() string {
	var b strings.Builder
	b.WriteString(".SH LAYOUTS\n")
	b.WriteString(roffEscape(LayoutsIntro))
	b.WriteString("\n")
	b.WriteString(".PP\n")
	b.WriteString(roffEscape(LayoutsSeed))
	b.WriteString("\n")
	b.WriteString(".PP\n")
	b.WriteString(roffEscape(LayoutsVerbs))
	b.WriteString("\n")
	b.WriteString(".PP\n")
	b.WriteString(roffEscape(LayoutsLimit))
	b.WriteString("\n")
	b.WriteString(".PP\n")
	b.WriteString("One layout file:\n")
	b.WriteString(".nf\n")
	b.WriteString(roffEscape(LayoutsSample))
	b.WriteString("\n")
	b.WriteString(".fi\n")
	return b.String()
}

// manForms renders the FORMS section: the two documents, the closed vocabulary,
// the JSON each verb prints and the refusals.
func manForms() string {
	var b strings.Builder
	b.WriteString(".SH FORMS\n")
	for _, p := range []string{FormsIntro, FormsFlow, FormsPayload} {
		b.WriteString(roffEscape(p))
		b.WriteString("\n.PP\n")
	}
	b.WriteString("The kinds. Every field also takes the keys listed after them.\n")
	for _, k := range formKinds {
		b.WriteString(".TP\n")
		b.WriteString(roffBold(k.kind))
		b.WriteString("\n")
		b.WriteString(roffEscape("value " + k.value + ", takes " + k.keys + ", answers with " + k.answer + "."))
		b.WriteString("\n")
	}
	b.WriteString(".PP\n")
	b.WriteString("Every kind also takes: ")
	for i, f := range formFieldKeys {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(roffBold(f.name))
		b.WriteString(" (")
		b.WriteString(roffEscape(f.typ))
		b.WriteString("), ")
		b.WriteString(roffEscape(f.desc))
	}
	b.WriteString(".\n.PP\n")
	b.WriteString("Under --json each verb prints one object:\n")
	for _, j := range formJSONs {
		b.WriteString(".TP\n")
		b.WriteString(roffBold(j.verb))
		b.WriteString("\n")
		b.WriteString(".nf\n")
		b.WriteString(roffEscape(j.shape))
		b.WriteString("\n.fi\n")
	}
	b.WriteString(".PP\n")
	b.WriteString(roffEscape(FormsCodes))
	b.WriteString("\n")
	for _, c := range formCodes {
		b.WriteString(".TP\n")
		b.WriteString(roffBold(c.code))
		b.WriteString("\n")
		b.WriteString(roffEscape(c.when))
		b.WriteString("\n")
	}
	return b.String()
}

// manCopySelect renders the COPY AND PASTE section: the mouse selection, the
// text it yields, the terminal key that takes a drag back, and the clipboard.
func manCopySelect() string {
	var b strings.Builder
	b.WriteString(".SH COPY AND PASTE\n")
	b.WriteString(roffEscape(CopyDrag))
	b.WriteString("\n")
	b.WriteString(".PP\n")
	b.WriteString(roffEscape(CopyRows + " " + CopyDrop))
	b.WriteString("\n")
	b.WriteString(".PP\n")
	b.WriteString(roffEscape(CopyTerminal))
	b.WriteString("\n")
	b.WriteString(".PP\n")
	b.WriteString(roffEscape(CopyClipboard))
	b.WriteString("\n")
	b.WriteString(".PP\n")
	b.WriteString(roffEscape(CopyPaste))
	b.WriteString("\n")
	b.WriteString(".PP\n")
	b.WriteString(roffBold("iTerm2"))
	b.WriteString("\n")
	b.WriteString(roffEscape(CopyIterm2))
	b.WriteString("\n")
	return b.String()
}

// manPromptMarks renders the PROMPT MARKS section: what a copy uses the marks
// for, the marks dm reads, and the hook that emits them.
func manPromptMarks() string {
	var b strings.Builder
	b.WriteString(".SH PROMPT MARKS\n")
	b.WriteString(roffEscape(PromptMarkIntro))
	b.WriteString("\n")
	b.WriteString(".PP\n")
	b.WriteString(roffEscape(PromptMarkWhere))
	b.WriteString("\n")
	b.WriteString(".PP\n.nf\n")
	b.WriteString(roffEscape(PromptMarkHook))
	b.WriteString("\n")
	b.WriteString(".fi\n")
	b.WriteString(".PP\n")
	b.WriteString("dm reads these marks:\n")
	for _, m := range PromptMarks {
		b.WriteString(".TP\n")
		b.WriteString(roffBold("OSC 133;" + m.Letter))
		b.WriteString("\n")
		b.WriteString(roffEscape(m.Meaning))
		b.WriteString(".\n")
	}
	b.WriteString(".PP\n")
	b.WriteString(roffEscape(PromptMarkLanes))
	b.WriteString("\n")
	b.WriteString(".PP\n")
	b.WriteString("The marks are defined by the semantic prompts proposal: ")
	b.WriteString(roffEscape(PromptMarkSpec))
	b.WriteString("\n")
	return b.String()
}

// manKeymaps renders the KEYMAPS section: one entry per mode, and the actions
// the built-in config binds in it.
func manKeymaps() string {
	var b strings.Builder
	b.WriteString(".SH KEYMAPS\n")
	b.WriteString("A keymap mode is a table of actions. A keymap node in config.kdl patches one mode, and an action the file leaves out keeps its built-in key. The built-in bindings are:\n")
	for _, m := range configdoc.KeymapModes() {
		b.WriteString(".TP\n")
		b.WriteString(roffBold(m.Name))
		b.WriteString("\n")
		if m.Desc != "" {
			b.WriteString(roffEscape(m.Desc))
			b.WriteString("\n")
		}
		parts := make([]string, 0, len(m.Actions))
		for _, a := range m.Actions {
			parts = append(parts, roffBold(a.Name)+" "+roffItalic(a.Key))
		}
		if len(parts) > 0 {
			b.WriteString(".br\n")
			b.WriteString(strings.Join(parts, ", "))
			b.WriteString("\n")
		}
	}
	return b.String()
}

// manConfig renders the CONFIGURATION section from configdoc.ConfigNodes.
func manConfig() string {
	var b strings.Builder
	b.WriteString(".SH CONFIGURATION\n")
	b.WriteString("dm reads $XDG_CONFIG_HOME/dm/config.kdl, or $HOME/.config/dm/config.kdl when XDG_CONFIG_HOME is unset. A missing file means the built-in values; dm writes a default file on first run. The file is a patch over the built-in values: a node the file leaves out keeps its built-in value. The nodes are:\n")
	for _, n := range configdoc.ConfigNodes {
		b.WriteString(".TP\n")
		b.WriteString(roffBold(n.Name))
		b.WriteString("\n")
		b.WriteString("Value: ")
		b.WriteString(roffItalic(n.Value))
		b.WriteString(". ")
		if n.Default == "" {
			b.WriteString("Default: none.\n")
		} else {
			b.WriteString("Default: ")
			b.WriteString(roffItalic(n.Default))
			b.WriteString(".\n")
		}
		b.WriteString(roffEscape(n.Desc))
		b.WriteString("\n")
	}
	return b.String()
}

// manTheme renders the THEME section from configdoc.ThemeKeys, grouped by
// block in the order the keys appear in a theme file.
func manTheme() string {
	var b strings.Builder
	b.WriteString(".SH THEME\n")
	b.WriteString("A theme file is $XDG_CONFIG_HOME/dm/themes/<name>.kdl. The theme node in config.kdl names one, and no theme node keeps the built-in theme. Every block and every key is optional: the file reads over the built-in theme, so it carries only what it changes. A block or key given twice, an unknown block or key, a colour that is not #rrggbb, or a glyph that is not one cell wide is an error. The keys are:\n")
	block := ""
	for _, k := range configdoc.ThemeKeys() {
		root, state, _ := strings.Cut(k.Block, ".")
		if root != block {
			block = root
			b.WriteString(".PP\n")
			b.WriteString(roffBold(root))
			b.WriteString("\n")
		}
		name := k.Name
		if state != "" {
			name = state + " " + k.Name
		}
		b.WriteString(".TP\n")
		b.WriteString(roffBold(name))
		b.WriteString("\n")
		b.WriteString(roffEscape(k.Desc))
		b.WriteString(" Default ")
		b.WriteString(roffItalic(k.Default))
		b.WriteString(".\n")
	}
	return b.String()
}
