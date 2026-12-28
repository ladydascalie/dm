package configdoc

import (
	"fmt"

	"dm/internal/keymap"
	"dm/internal/theme"
)

// ConfigNodes lists every top-level config.kdl node in the order the parser
// accepts them.
var ConfigNodes = []ConfigNode{
	{
		Name:    "prefix",
		Value:   `a quoted key name, one sequence`,
		Default: `"ctrl+b"`,
		Desc:    "Set the prefix key that opens the main keymap.",
	},
	{
		Name:    "default-fold",
		Value:   `"fold" or "unfold"`,
		Default: `"unfold"`,
		Desc:    "Set whether a new window's rail starts folded or unfolded. A reload applies it to windows created after it.",
	},
	{
		Name:    "tab-min-width",
		Value:   "an integer of at least 3 cells",
		Default: "8",
		Desc:    "Set the smallest tab width in the window tab bar.",
	},
	{
		Name:    "tab-max-width",
		Value:   "an integer of at least 3 cells, not below tab-min-width",
		Default: "20",
		Desc:    "Set the largest tab width before the label is cut.",
	},
	{
		Name:    "padding",
		Value:   "an integer from 0 to 4 cells",
		Default: "0",
		Desc:    "Set the blank cells between a pane's border and its content. A reload resizes every pane.",
	},
	{
		Name:    "history-lines",
		Value:   "an integer from 100 to 32768 lines",
		Default: "10000",
		Desc:    "Set the scrollback window and the pane ring budget: about 256 bytes per line, capped at 8 MiB.",
	},
	{
		Name:    "glyphs",
		Value:   `"auto", "ascii", "unicode" or "nerd"`,
		Default: `"auto"`,
		Desc:    "Choose the glyph vocabulary the chrome draws with.",
	},
	{
		Name:    "window-label",
		Value:   "a quoted Go template",
		Default: `"{{if .Named}}{{.Name}}{{else}}{{.ID}}{{with base .Root}} {{.}}{{end}}{{end}}"`,
		Desc:    "Set the template that renders a window label.",
	},
	{
		Name:    "dashboard-preview",
		Value:   "an integer from 0 to 100",
		Default: "40",
		Desc:    "Set the share of the dashboard body the preview band opens at. Zero opens on the table alone; the peek key still shows the band.",
	},
	{
		Name:    "palette-rows",
		Value:   "an integer of at least 1",
		Default: "10",
		Desc:    "Set how many entries the command palette shows before it scrolls. A screen too small for the cap holds fewer.",
	},
	{
		Name:    "ask-rows",
		Value:   "an integer from 8 to 64",
		Default: "30",
		Desc:    "Set the fewest interior rows the ask float reserves. The detail pane fills the rows the floor leaves, so a taller box reads more of a long description or preview before it elides.",
	},
	{
		Name:    "ask-cols",
		Value:   "an integer from 40 to 240",
		Default: "96",
		Desc:    "Set the widest the ask float may stand, in columns. The float still keeps six columns clear of the screen edge, so a value wider than the terminal only uses what is there.",
	},
	{
		Name:    "ask-split",
		Value:   "an integer from 20 to 80",
		Default: "60",
		Desc:    "Set the share of the ask box's width the detail column takes, in percent. The options are labels on one row each, so the detail column, which carries the description and the preview, takes the larger half.",
	},
	{
		Name:    "diff-command",
		Value:   "a quoted shell command",
		Default: `"hunk diff"`,
		Desc:    "Set the command the dashboard diff key runs in a floating pane, or in a split pane with the dashboard's diff-split key. It runs through sh -c in the selected pane folder.",
	},
	{
		Name:    "web-addr",
		Value:   `a quoted host:port, as in "you.ts.net:8099"`,
		Default: `"` + keymap.DefaultWebAddr + `"`,
		Desc:    "Set the host:port dm web listens on. It applies only when --addr is not passed, so an explicit flag always wins. An absent or empty node keeps the loopback default; a value that is not host:port is refused when the config loads.",
	},
	{
		Name:    "web-token",
		Value:   "a quoted token of letters, digits, underscore or hyphen",
		Default: "",
		Desc:    "Set the token dm web serves. It applies only when --token is not passed. A pinned token never changes, so a bookmarked URL and an installed phone app keep working across restarts, new session directories and a moved state tree; an absent or empty node lets the session's web.token decide.",
	},
	{
		Name:    "web-auto",
		Value:   "true or false",
		Default: "false",
		Desc:    "Start the web listener with the session daemon, the moment the server starts, so the page is live with no dm web in a pane. It binds web-addr with the token web-token pins, else the session's web.token, and a later dm web with no --addr and no --token prints that URL instead of binding a second listener. The web-url key shows the URL and its QR. A failed bind leaves the session running and reports the error to that key.",
	},
	{
		Name:    "dashboard-layout",
		Value:   `"full" or "float"`,
		Default: `"float"`,
		Desc:    "Draw the dashboard over the whole screen, or as a palette centred over the panes.",
	},
	{
		Name:    "dashboard-peek",
		Value:   `"right" or "down"`,
		Default: `"down"`,
		Desc:    "Set where the dashboard preview band sits: under the table, or beside it on the right. The peek key still shows and hides the band.",
	},
	{
		Name:    "shelf-layout",
		Value:   `"centered" or "pane"`,
		Default: `"centered"`,
		Desc:    "Place the summoned shelf as a centred tray over the pane area, or over the focused pane. The rail, the tab bar and the status bar stay visible in both.",
	},
	{
		Name:    "shelf-rail",
		Value:   `"follow" or "bottom"`,
		Default: `"follow"`,
		Desc:    "Place the rail's shelf section: right after the last workspace row, or pinned to the last rows above the control row while the tree plus the shelf fits the sidebar. A taller tree pads nothing and the shelf scrolls with the list.",
	},
	{
		Name:    "shelf-size",
		Value:   "an integer from 20 to 100",
		Default: "80",
		Desc:    "Set the share of the pane area a centred shelf takes, in percent. The strip and at least three rows of screen are always kept.",
	},
	{
		Name:    "scroll-size",
		Value:   "an integer from 10 to 100",
		Default: "100",
		Desc:    "Set the share of the view width a scroll mode column takes, in percent. 100 fills the pane area with one pane; 50 shows two columns side by side. A reload resizes the columns on the next resync.",
	},
	{
		Name:    "float-shadow",
		Value:   `"off" or "on"`,
		Default: `"off"`,
		Desc:    "Set the drop shadow the floats paint beside and under their box: the prefix help box, the rename prompt and every floating pane.",
	},
	{
		Name:    "plan-harness",
		Value:   `"pi" or "sin"`,
		Default: "",
		Desc:    "Set the harness dm plan up spawns a plan's lanes under when the plan names none. An absent node keeps the harness dm plan runs under: the harness this command was started in, then pi. A plan's own harness node still wins.",
	},
	{
		Name:    "theme",
		Value:   `a quoted theme name matching [A-Za-z0-9_-]+`,
		Default: "",
		Desc:    "Select a theme from the themes directory beside config.kdl; no node keeps the built-in theme.",
	},
	{
		Name:    "keymap",
		Value:   `a quoted mode name and a { "action" "key" } block`,
		Default: "the built-in table",
		Desc:    "Patch one keymap mode; an action the file leaves out keeps its built-in key.",
	},
	{
		Name:    "command",
		Value:   `a quoted name matching [A-Za-z0-9_-]+ and a { run "..." } block`,
		Default: "none",
		Desc:    `Define a command a keymap can run: bind "command:<name>" to a key and it runs the run text through sh -c in the window's folder.`,
	},
	{
		Name:    "plugin",
		Value:   `a quoted name matching [A-Za-z0-9_-]+ and a { exec ... where ... } block`,
		Default: "none",
		Desc:    `Declare a plugin: bind "plugin:<name>" to a key and it opens the exec argv in a split or window pane, in its folder, with its env.`,
	},
}

// EnvVars lists every environment variable dm reads. The source comment names
// the file that reads each one.
var EnvVars = []EnvVar{
	// internal/paths/paths.go
	{Name: "DM_STATE", Desc: "State directory; overrides XDG_STATE_HOME."},
	// internal/paths/paths.go
	{Name: "XDG_STATE_HOME", Desc: "State directory base; dm uses $XDG_STATE_HOME/dm."},
	// internal/keymap/config_load.go
	{Name: "XDG_CONFIG_HOME", Desc: "Config directory base; dm reads $XDG_CONFIG_HOME/dm/config.kdl."},
	// internal/sin/model.go
	{Name: "XDG_CACHE_HOME", Desc: "Cache directory base; sin caches the OpenRouter model catalog at $XDG_CACHE_HOME/sin/models.json."},
	// internal/keymap/config_load.go
	{Name: "HOME", Desc: "Home directory base; dm reads $HOME/.config/dm and $HOME/.local/state/dm when the XDG variables are unset."},
	// internal/cli/cli.go and internal/client/client_model.go
	{Name: "DM_SESSION", Desc: "The session a pane belongs to; dm refuses to attach that session from inside it, and refuses a name with no live session, which would nest a new one in the pane."},
	// internal/cli/cli.go
	{Name: "DM_PANE", Desc: "The pane id a pane's shell runs in."},
	// internal/rail/rail.go
	{Name: "DM_NERD", Desc: "1 forces Nerd Font glyphs, 0 forces the Unicode fallback."},
	// internal/notify/notify.go
	{Name: "DM_NOTIFY", Desc: "0 turns desktop notifications off."},
	// internal/client/client_model.go
	{Name: "DM_STATS", Desc: `Non-empty prints two stderr lines when the client exits: "dm: style cache: <hits> hits, <misses> misses, <rate>% hit rate" and "dm: pacing: <frames> frames written, <wakes> wakes, <ms>ms interval".`},
	// internal/cli/cli.go
	{Name: "COLUMNS", Desc: "Terminal width when the client cannot ask the terminal."},
	// internal/pane/pane.go and internal/server/server_core.go
	{Name: "SHELL", Desc: "The shell a new pane runs."},
	// internal/client/client_input.go
	{Name: "TMUX", Desc: "Set inside tmux; dm uses it to pick its terminal behaviour."},
	// internal/esctest/esctest.go
	{Name: "ESCTEST_DIR", Desc: "Test only: the esctest2 directory the conformance harness searches.", TestOnly: true},
	// internal/sin/config.go
	{Name: "SIN_MODEL", Desc: "sin only: the model to run for one run; overrides sin.kdl's model node and the built-in default (internal/sin/config.go)."},
	// internal/sin/config.go
	{Name: "SIN_TURN_LIMIT", Desc: "sin only: the tokens one turn may spend, which turns the cap on; overrides sin.kdl's turn-limit node (internal/sin/config.go)."},
	// internal/sin/config.go
	{Name: "SIN_ROUNDS", Desc: "sin only: the rounds a turn runs before the gate asks to carry on; overrides sin.kdl's rounds node, and a value below 1 is refused (internal/sin/config.go)."},
	// internal/sin/config.go
	{Name: "SIN_ROUTE_CONTEXT", Desc: "sin only: the context floor a routed host must hold, as 500k, 1m, 250000 or off; overrides sin.kdl's route-context node (internal/sin/config.go)."},
	// internal/sin/run.go
	{Name: "SIN_RUNTIME", Desc: "sin only: the interpreter the code tool drives, auto or one of python3, lua, node, deno; overrides sin.kdl's runtime node (internal/sin/run.go)."},
	// internal/sin/config.go
	{Name: "SIN_OTEL_ENDPOINT", Desc: "sin only: the collector sin sends its spans to; empty is off, and a value that looks wrong never refuses a session. It has no sin.kdl node (internal/sin/config.go)."},
	// internal/sin/prompt.go
	{Name: "SIN_PROMPT", Desc: "sin only: the system prompt file for one run; overrides sin-system.md in dm's config directory (internal/sin/prompt.go)."},
	// internal/sin/external.go
	{Name: "SIN_TOOLS", Desc: "sin only: a path list of directories to search for sin-tool-* wrappers, ahead of sin-tools/ in dm's config directory (internal/sin/external.go)."},
	// internal/sin/mcp.go
	{Name: "SIN_MCP_CONFIG", Desc: "sin only: the MCP server list to read; overrides sin.kdl's mcp-config node and sin-mcp.json. sin names it in MCPConfigEnv (internal/sin/mcp.go)."},
	// internal/sin/config.go
	{Name: "SIN_BUDGET", Desc: "sin only, and dead: it is read only to print one stderr line saying sin no longer reads it, because it named a fold threshold the harness does not have (internal/sin/config.go)."},
}

// Files lists the state and config files dm reads and writes.
var Files = []File{
	{
		Path:  "$DM_STATE/sessions/<name>/state.json",
		Desc:  "Session state: workspaces, windows, panes, layouts and names.",
		Write: true,
	},
	{
		Path:  "$DM_STATE/sessions/<name>/server.sock",
		Desc:  "Unix socket the session server listens on.",
		Write: true,
	},
	{
		Path:  "$DM_STATE/sessions/<name>/panes/<id>.sock",
		Desc:  "Unix socket one pane's mux listens on.",
		Write: true,
	},
	{
		Path:  "$DM_STATE/sessions/<name>/panes/<id>.log",
		Desc:  "Pane output log.",
		Write: true,
	},
	{
		Path:  "$XDG_CONFIG_HOME/dm/config.kdl",
		Desc:  "Holds prefix, keymaps, commands, plugins, default-fold, tab-min-width, tab-max-width, padding, history-lines, glyphs, window-label, dashboard-preview, palette-rows, ask-rows, ask-cols, ask-split, diff-command, web-addr, web-token, web-auto, plan-harness, dashboard-layout, dashboard-peek, shelf-layout, shelf-size, shelf-rail, scroll-size, float-shadow and theme name; written on first run.",
		Write: true,
	},
	{
		Path:  "$XDG_CONFIG_HOME/dm/themes/<name>.kdl",
		Desc:  "Theme palette, accents, glyphs and state styles.",
		Write: false,
	},
	{
		Path:  "$XDG_CONFIG_HOME/dm/sin.kdl",
		Desc:  "sin's settings: model, turn-limit, rounds, state-days-kept, route-context, runtime, mcp-config, skills-hide, keys and default-key. sin reads it and never writes it.",
		Write: false,
	},
	{
		Path:  "$XDG_CONFIG_HOME/dm/sin-system.md",
		Desc:  "sin's system prompt, in place of the embedded one.",
		Write: false,
	},
	{
		Path:  "$XDG_CONFIG_HOME/dm/sin-key",
		Desc:  "sin's OpenRouter key, or a !command whose output is the key.",
		Write: false,
	},
	{
		Path:  "$XDG_CONFIG_HOME/dm/sin-mcp.json",
		Desc:  "sin's MCP server list, in the shape every MCP client uses.",
		Write: false,
	},
	{
		Path:  "$XDG_CONFIG_HOME/dm/sin-tools/",
		Desc:  "sin's own sin-tool-* wrappers; sin reads this directory and never writes it.",
		Write: false,
	},
	{
		Path:  "$XDG_CONFIG_HOME/dm/sin-allow/<name>.jsonl",
		Desc:  "One repository's tool gate: the toggle record, then one record per tool call the operator allowed forever, named by the sha256 head of the normalized git origin upstream.",
		Write: true,
	},
	{
		Path:  "<workspace>/.sin-hooks.kdl",
		Desc:  "One repository's lifecycle hooks: one event node, turn.complete, with a block of run commands sin runs at the end of a turn. sin reads it every turn and never writes it.",
		Write: false,
	},
	{
		Path:  "$XDG_STATE_HOME/sin/tools/",
		Desc:  "The sin-tool-* wrappers sin ships, materialized on first use.",
		Write: true,
	},
	{
		Path:  "$XDG_STATE_HOME/sin/sessions/<workspace>/<session>.jsonl",
		Desc:  "One sin conversation: a workspace's session log, one JSON record per line.",
		Write: true,
	},
	{
		Path:  "$XDG_STATE_HOME/sin/scratch/<workspace>/<session>/",
		Desc:  "The files sin's tools write for one session, such as a code tool's script and its output, keyed by workspace then session so two checkouts cannot share one.",
		Write: true,
	},
	{
		Path:  "$XDG_STATE_HOME/sin/mcp.log",
		Desc:  "One line per MCP handshake and failure, rolled to mcp.log.1 at 5 MiB.",
		Write: true,
	},
	{
		Path:  "$XDG_STATE_HOME/sin/mcp-auth.json",
		Desc:  "sin's MCP OAuth credentials and pending sign-ins, one entry per server, at mode 0600.",
		Write: true,
	},
	{
		Path:  "$XDG_CACHE_HOME/sin/models.json",
		Desc:  "The OpenRouter model catalog: what sin measures a prompt against and names in its header.",
		Write: true,
	},
	{
		Path:  "$DM_STATE/sessions/<name>/mcp.sock",
		Desc:  "Unix socket the MCP pool sin's host serves for the dm session listens on.",
		Write: true,
	},
}

// ActionDesc describes every action the built-in keymap binds. The text says
// what the code does, not what the key is called.
var ActionDesc = map[string]string{
	// main
	"send-prefix":         "Send the prefix key through to the pane instead of waiting for a key command.",
	"reload":              "Reload config.kdl and its theme file.",
	"settings":            "Open the settings form over the focused pane: the config.kdl nodes the config guide lists under Change a setting from inside dm. It writes the nodes you change to config.kdl and reloads.",
	"restart-server":      "Restart the session's server and this client, keeping every pane running. Both settle on the binary on disk, so an upgrade lands without a detach.",
	"split-right":         "Split the focused pane side by side, with the new pane on the right.",
	"split-down":          "Split the focused pane top and bottom, with the new pane below.",
	"split-down-alt":      "Split the focused pane top and bottom, with the new pane below; alternative key.",
	"split-left":          "Split the focused pane side by side, with the new pane on the left.",
	"split-up":            "Split the focused pane top and bottom, with the new pane above.",
	"scrollback":          "Open the focused pane's scrollback.",
	"copy-output":         "Copy the focused pane's output since the last Enter.",
	"copy-screen":         "Copy the focused pane's visible screen.",
	"copy-pane-id":        "Copy a pane's id to the clipboard: the focused pane, or the selected row in the dashboard.",
	"focus-left":          "Move focus to the pane left of the focused pane.",
	"focus-down":          "Move focus to the pane below the focused pane.",
	"focus-up":            "Move focus to the pane above the focused pane.",
	"focus-right":         "Move focus to the pane right of the focused pane.",
	"next-pane":           "Focus the next pane in the window.",
	"prev-pane":           "Focus the previous pane in the window.",
	"close-pane":          "Close the focused pane.",
	"close-window":        "Close the active window and every pane in it.",
	"shelve-pane":         "Set the focused pane aside on the shelf: it keeps its shell running, leaves the layout and takes no room.",
	"toggle-shelf":        "Open or close the shelf over the focused pane: a strip of shelved panes above the active one's screen.",
	"pop-pane":            "Put the active shelf pane back in the layout, split off the focused pane's right, and focus it.",
	"zoom-pane":           "Toggle the focused pane between zoomed and tiled.",
	"new-window":          "Create a window in the active workspace.",
	"next-window":         "Select the next window in the active workspace.",
	"prev-window":         "Select the previous window in the active workspace.",
	"swap-next":           "Swap the focused pane with the neighbour to its right.",
	"swap-prev":           "Swap the focused pane with the neighbour to its left.",
	"next-layout":         "Cycle the active window to the next preset layout.",
	"layout-picker":       "Open the layout palette over the active window's panes.",
	"command-palette":     "Open the command palette: type to filter every main action, enter runs one, ? explains the selected one.",
	"synchronize-panes":   "Toggle synchronization of panes in the active window; on and false set, absent toggles.",
	"toggle-secrets":      "Toggle the focused pane's secret redaction. Off passes the pane's output through untouched; on scrubs the secret values again and repaints the pane's history and screen, so what the reveal drew is not left behind for a scrollback to serve. A convenience for human editing; an agent attacking the dm socket can flip it, as it can already type keys and read panes.",
	"new-workspace":       "Create a workspace.",
	"next-workspace":      "Select the next workspace.",
	"switcher":            "Open the dashboard: a full-screen table of every pane.",
	"pet":                 "Open the pet screen: one creature per pane, drawn from its state.",
	"picker":              "Open the session picker.",
	"rename-workspace":    "Rename the active workspace.",
	"set-project":         "Set or clear the active workspace project.",
	"toggle-rail":         "Cycle the rail between full, thin and hidden.",
	"pan-left":            "Pan the scrolling strip one column left. Acts on this client: the camera is the client's own, so nothing is sent to the session.",
	"pan-right":           "Pan the scrolling strip one column right. Acts on this client: the camera is the client's own, so nothing is sent to the session.",
	"scroll-layout":       "Toggle scroll mode for the active window, which draws its panes as a strip of one column each. Needs at least two panes: the server refuses a one pane window. The session holds the flag, so the snapshot carries it as Scroll.",
	"message-box":         "Open the message box.",
	"notification-centre": "Open the message box filtered to notify/ entries.",
	"web-url":             "Open the URL the session daemon serves the page on, with its QR code under it; when the web listener is off, the reason and the command that starts it by hand.",
	"toggle-ask":          "Put the question float away so the pane takes the keys again, or bring it back with the answers so far.",
	"detach":              "Detach the client and leave the session running.",
	"detach-alt":          "Detach the client and leave the session running; alternative key.",
	"window-1":            "Select window 1 in the active workspace.",
	"window-2":            "Select window 2 in the active workspace.",
	"window-3":            "Select window 3 in the active workspace.",
	"window-4":            "Select window 4 in the active workspace.",
	"window-5":            "Select window 5 in the active workspace.",
	"window-6":            "Select window 6 in the active workspace.",
	"window-7":            "Select window 7 in the active workspace.",
	"window-8":            "Select window 8 in the active workspace.",
	"window-9":            "Select window 9 in the active workspace.",
	"window-10":           "Select window 10 in the active workspace.",
	"help":                "Open the help overlay.",
	"dismiss-esc":         "Dismiss the current overlay without choosing anything.",
	"focus-up-arrow":      "Move focus to the pane above the focused pane; arrow key alternative.",
	"focus-down-arrow":    "Move focus to the pane below the focused pane; arrow key alternative.",
	"focus-left-arrow":    "Move focus to the pane left of the focused pane; arrow key alternative.",
	"focus-right-arrow":   "Move focus to the pane right of the focused pane; arrow key alternative.",

	// menu
	"down":       "Move the selection down one row.",
	"down-arrow": "Move the selection down one row; arrow key alternative.",
	"up":         "Move the selection up one row.",
	"up-arrow":   "Move the selection up one row; arrow key alternative.",
	"pick":       "Run the selected item.",
	"close":      "Close the overlay without choosing anything.",
	"close-esc":  "Close the overlay without choosing anything; esc is an alternative close key.",
	"pick-1":     "Run item 1.",
	"pick-2":     "Run item 2.",
	"pick-3":     "Run item 3.",
	"pick-4":     "Run item 4.",
	"pick-5":     "Run item 5.",
	"pick-6":     "Run item 6.",
	"pick-7":     "Run item 7.",
	"pick-8":     "Run item 8.",
	"pick-9":     "Run item 9.",

	// picker
	"close-s":     "Close the picker without choosing; s is an alternative close key.",
	"close-left":  "Close the picker without choosing; left is an alternative close key.",
	"close-right": "Close the picker without choosing; right is an alternative close key.",

	// layout
	"next-arrow": "Move the selection down one row; the down arrow is an alternative key.",
	"prev-arrow": "Move the selection up one row; the up arrow is an alternative key.",

	// switcher
	"close-ctrl-c":    "Close the overlay without choosing; ctrl+c is an alternative close key.",
	"filter":          "Start filtering; in filter mode every printable key edits the query and esc leaves it.",
	"clear-query":     "Clear the dashboard query.",
	"backspace":       "Delete the last character of the query or name.",
	"delete-word":     "Delete the word before the caret, the spaces in front of it included.",
	"down-ctrl-n":     "Move the selection down one row; ctrl+n is an alternative key.",
	"up-ctrl-p":       "Move the selection up one row; ctrl+p is an alternative key.",
	"sort":            "Cycle the dashboard ordering: recent, project, status.",
	"preview-up":      "Scroll the preview toward older rows.",
	"preview-down":    "Scroll the preview toward newer rows.",
	"preview-bigger":  "Widen the preview band.",
	"preview-smaller": "Narrow the preview band.",
	"peek":            "Hide or show the preview band.",
	"diff":            "Run the diff command on the selected pane in a floating pane.",
	"diff-split":      "Run the diff command on the selected pane in a split pane.",

	// scroll and box
	"page-up":     "Scroll up one page.",
	"page-down":   "Scroll down one page.",
	"top":         "Jump to the top of the list or scrollback.",
	"bottom":      "Jump to the bottom of the list or scrollback.",
	"close-q":     "Close without choosing anything; q is an alternative close key.",
	"toggle-page": "Switch the message box between the entry page and the list page.",

	// scroll
	"close-bracket": "Close the scrollback; [ is an alternative close key.",

	// rename
	"cancel":       "Cancel the rename and keep the old name.",
	"cancel-up":    "Cancel the rename; up is an alternative cancel key.",
	"cancel-down":  "Cancel the rename; down is an alternative cancel key.",
	"cancel-left":  "Cancel the rename; left is an alternative cancel key.",
	"cancel-right": "Cancel the rename; right is an alternative cancel key.",
	"submit":       "Save the new name.",
	"clear":        "Clear the whole input.",

	// box
	"body":          "Open the selected entry's body.",
	"filter-notify": "Toggle the notify topic filter.",
	"jump-pane":     "Focus the pane the selected entry is about.",
	"clear-entry":   "Clear the selected entry's key.",
	"clear-filter":  "Clear what the view shows.",
	"close-prefix":  "Close the overlay without choosing anything; the prefix key is an alternative close key.",

	// help
	"search":         "Start a search in the open view.",
	"next-match":     "Jump to the next search match.",
	"prev-match":     "Jump to the previous search match.",
	"close-question": "Close help; ? is an alternative close key.",
}

// modeDesc names the moment each keymap mode takes keys.
var modeDesc = map[string]string{
	"main":     "The table the prefix key opens.",
	"menu":     "The right-click menu.",
	"picker":   "The session picker.",
	"switcher": "The dashboard, a full-screen pane table.",
	"layout":   "The layout palette over the active window.",
	"scroll":   "The scrollback view.",
	"rename":   "The rename prompt.",
	"box":      "The message box.",
	"help":     "The keymap view and the armed help overlay.",
}

// pickFold is the run of numbered pick actions the docs print as one row. The
// menu, the picker and the dashboard bind the same nine keys to the same job,
// so nine rows per mode say no more than one. The help overlay folds the window
// digits the same way.
var pickFold = [9]string{
	"pick-1", "pick-2", "pick-3", "pick-4", "pick-5",
	"pick-6", "pick-7", "pick-8", "pick-9",
}

// KeymapModes returns every mode the built-in config binds, in the order the
// keymap view lists them. Action names and keys come from LoadDefault, so a
// change to the default keymap reaches this table without an edit here.
func KeymapModes() []Mode {
	src := keymap.LoadDefault().Keymaps()
	out := make([]Mode, 0, len(src))
	for _, km := range src {
		m := Mode{Name: km.Name, Desc: modeDesc[km.Name]}
		for _, a := range km.Actions {
			m.Actions = append(m.Actions, Action{
				Name: a.Action,
				Key:  a.Key,
				Desc: ActionDesc[a.Action],
			})
		}
		m.Actions = foldQueryEdits(foldPicks(m.Actions))
		out = append(out, m)
	}
	return out
}

// foldQueryEdits prints the two query edits as one row when a mode binds them
// back to back: backspace deletes one rune and delete-word deletes the word
// before the caret, one job at two granularities. The pair takes one row, which
// keeps the keymap tables and the one-pass llms.txt inside their line budget.
func foldQueryEdits(actions []Action) []Action {
	out := make([]Action, 0, len(actions))
	for i := 0; i < len(actions); i++ {
		if i+1 < len(actions) && actions[i].Name == "backspace" && actions[i+1].Name == "delete-word" {
			out = append(out, Action{
				Name: "backspace, delete-word",
				Key:  actions[i].Key + ", " + actions[i+1].Key,
				Desc: actions[i].Desc + " " + actions[i+1].Desc,
			})
			i++
			continue
		}
		out = append(out, actions[i])
	}
	return out
}

// foldPicks prints a complete run of numbered pick actions as one row, named by
// the whole run so a config still learns the action pattern. A partial run
// stays as it is, so the table never claims a key the mode does not bind.
func foldPicks(actions []Action) []Action {
	out := make([]Action, 0, len(actions))
	for i := 0; i < len(actions); i++ {
		if actions[i].Name != pickFold[0] {
			out = append(out, actions[i])
			continue
		}
		n := 1
		for n < len(pickFold) && i+n < len(actions) && actions[i+n].Name == pickFold[n] {
			n++
		}
		if n < len(pickFold) {
			out = append(out, actions[i])
			continue
		}
		out = append(out, Action{
			Name: pickFold[0] + ".." + pickFold[len(pickFold)-1],
			Key:  actions[i].Key + "-" + actions[i+n-1].Key,
			Desc: "Run item 1 to 9.",
		})
		i += n - 1
	}
	return out
}

// stateNames is the order the state keys appear in a theme file and in this
// table.
var stateNames = []string{"working", "idle", "blocked", "done", "error", "unknown", "shell"}

// ThemeKeys returns every theme-file key with the built-in value mapped from
// DefaultTheme. A field rename in the theme package fails the build here, so
// the defaults are never retyped by hand.
func ThemeKeys() []ThemeKey {
	d := theme.DefaultTheme()
	keys := []ThemeKey{
		{"palette", "rail-bg", rgbHex(d.Palette.RailBG), "Rail background."},
		{"palette", "rail-focus-bg", rgbHex(d.Palette.RailFocusBG), "Focused rail row background."},
		{"palette", "rail-hover-bg", rgbHex(d.Palette.RailHoverBG), "Hovered rail row background."},
		{"palette", "rail-text", rgbHex(d.Palette.RailText), "Primary rail text."},
		{"palette", "rail-dim", rgbHex(d.Palette.RailDim), "Dim rail text and secondary rows."},
		{"palette", "rail-header", rgbHex(d.Palette.RailHeader), "Workspace header text."},
		{"palette", "rail-window", rgbHex(d.Palette.RailWindow), "Window row text."},
		{"palette", "rail-diff-add", rgbHex(d.Palette.RailDiffAdd), "Added-line count."},
		{"palette", "rail-diff-del", rgbHex(d.Palette.RailDiffDel), "Deleted-line count."},
		{"palette", "rail-working", rgbHex(d.Palette.RailWorking), "Working state text in the rail."},
		{"palette", "bar-accent", rgbHex(d.Palette.BarAccent), "Status bar accent."},

		{"accents", "accent-1", rgbHex(d.Accents[0]), "Workspace accent colour 1."},
		{"accents", "accent-2", rgbHex(d.Accents[1]), "Workspace accent colour 2."},
		{"accents", "accent-3", rgbHex(d.Accents[2]), "Workspace accent colour 3."},
		{"accents", "accent-4", rgbHex(d.Accents[3]), "Workspace accent colour 4."},
		{"accents", "accent-5", rgbHex(d.Accents[4]), "Workspace accent colour 5."},
		{"accents", "accent-6", rgbHex(d.Accents[5]), "Workspace accent colour 6."},

		{"glyphs", "grip", d.Glyphs.Grip, "Drag grip on a pane divider."},
		{"glyphs", "divider-row", d.Glyphs.DividerRow, "Horizontal split divider."},
		{"glyphs", "divider-col", d.Glyphs.DividerCol, "Vertical split divider."},
		{"glyphs", "border-top-left", d.Glyphs.BorderTopLeft, "Top-left pane border corner."},
		{"glyphs", "border-top-right", d.Glyphs.BorderTopRight, "Top-right pane border corner."},
		{"glyphs", "border-bottom-left", d.Glyphs.BorderBottomLeft, "Bottom-left pane border corner."},
		{"glyphs", "border-bottom-right", d.Glyphs.BorderBottomRight, "Bottom-right pane border corner."},
		{"glyphs", "border-horizontal", d.Glyphs.BorderHorizontal, "Horizontal pane border run."},
		{"glyphs", "border-vertical", d.Glyphs.BorderVertical, "Vertical pane border run."},
		{"glyphs", "border-tee-left", d.Glyphs.BorderTeeLeft, "Left-facing border tee."},
		{"glyphs", "border-tee-right", d.Glyphs.BorderTeeRight, "Right-facing border tee."},
		{"glyphs", "fold-open", d.Glyphs.FoldOpen, "Open fold caret; also replaces the Nerd Font form."},
		{"glyphs", "fold-closed", d.Glyphs.FoldClosed, "Closed fold caret; also replaces the Nerd Font form."},
		{"glyphs", "active-mark", d.Glyphs.ActiveMark, "Mark beside the active window."},
		{"glyphs", "workspace-bar", d.Glyphs.WorkspaceBar, "Bar beside the active workspace."},
		{"glyphs", "dirty", d.Glyphs.Dirty, "Dirty worktree dot."},
		{"glyphs", "git-mark", d.Glyphs.GitMark, "Git mark at the end of a window row; every set draws it, and the Nerd Font form applies when the glyph set is nerd."},
		{"glyphs", "shadow", d.Glyphs.Shadow, "Drop shadow mark beside and under a float."},
	}
	for _, name := range stateNames {
		style := d.States[name]
		keys = append(keys,
			ThemeKey{"states." + name, "glyph", style.Glyph, fmt.Sprintf("%s state glyph; also replaces the Nerd Font form.", name)},
			ThemeKey{"states." + name, "colour", rgbHex(style.Colour), fmt.Sprintf("%s state colour.", name)},
		)
	}
	return keys
}

// rgbHex spells an RGB colour as the theme file does.
func rgbHex(c theme.RGB) string {
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}

// ThemeSampleKDL is a theme file that names every theme key at its built-in
// value. Pasted as a theme it paints the built-in theme.
const ThemeSampleKDL = `palette {
    "rail-bg"       "#14131a"
    "rail-focus-bg" "#1f1e27"
    "rail-hover-bg" "#21202d"
    "rail-text"     "#e9eaf1"
    "rail-dim"      "#8f93a8"
    "rail-header"   "#a6a9bd"
    "rail-window"   "#9599ae"
    "rail-diff-add" "#78dc82"
    "rail-diff-del" "#ff7d7d"
    "rail-working"  "#f5be50"
    "bar-accent"    "#7ac0eb"
}

accents {
    "accent-1" "#bb9af7"
    "accent-2" "#6edceb"
    "accent-3" "#f08cd7"
    "accent-4" "#7ea9ff"
    "accent-5" "#f0a05a"
    "accent-6" "#8cd79b"
}

glyphs {
    "grip"                "•"
    "divider-row"         "━"
    "divider-col"         "┃"
    "border-top-left"     "╭"
    "border-top-right"    "╮"
    "border-bottom-left"  "╰"
    "border-bottom-right" "╯"
    "border-horizontal"   "─"
    "border-vertical"     "│"
    "border-tee-left"     "├"
    "border-tee-right"    "┤"
    "fold-open"           "▾"
    "fold-closed"         "▸"
    "active-mark"         "▸"
    "workspace-bar"       "▌"
    "dirty"               "●"
    "git-mark"            "⎇"
    "shadow"              "░"
}

states {
    "working" {
        "glyph"  "●"
        "colour" "#f5be50"
    }
    "idle" {
        "glyph"  "○"
        "colour" "#78c8e1"
    }
    "blocked" {
        "glyph"  "▲"
        "colour" "#ff6e6e"
    }
    "done" {
        "glyph"  "✓"
        "colour" "#6ee191"
    }
    "error" {
        "glyph"  "✕"
        "colour" "#ff82a0"
    }
    "unknown" {
        "glyph"  "?"
        "colour" "#8f93a8"
    }
    "shell" {
        "glyph"  "▶"
        "colour" "#8f93a8"
    }
}
`
