# Config

`config.kdl` holds the settings that outlive a session. Read this page to set a
node, to define a command a key can run, and to reload a change without
detaching.

## The file

| path | what it holds |
| --- | --- |
| `$XDG_CONFIG_HOME/dm/config.kdl` | the config, when `XDG_CONFIG_HOME` is set |
| `$HOME/.config/dm/config.kdl` | the config, when `XDG_CONFIG_HOME` is unset |
| `themes/<name>.kdl` | one theme file, in the folder beside the config |
| `config.kdl.good` | the last text that parsed |
| `config.kdl.error` | the last load failure |

The first attach writes the file when it is missing. The file carries the
built-in value of the nodes it ships, the nine keymap blocks, and a commented
`command` example. You add `theme`, `window-label`, a `web-*` node, a `plugin`
or a live `command` block yourself. Only a client writes the file.

Every node is optional, and each one overrides its built-in value.

## The nodes

| node | values | default | what it changes |
| --- | --- | --- | --- |
| `prefix` | one key sequence | `"ctrl+b"` | the key that opens the main keymap |
| `default-fold` | `"fold"` or `"unfold"` | `"unfold"` | whether a new window's sidebar starts folded; a reload reaches windows created after it |
| `tab-min-width` | an integer of at least 3 cells | `8` | the smallest tab width in the window tab bar |
| `tab-max-width` | an integer of at least 3 cells, not below `tab-min-width` | `20` | the largest tab width before the label is cut |
| `padding` | an integer from 0 to 4 cells | `0` | the blank cells inside a pane's border; a change resizes every pane |
| `history-lines` | an integer from 100 to 32768 lines | `10000` | the scrollback window, and the buffer budget behind it |
| `glyphs` | `"auto"`, `"ascii"`, `"unicode"` or `"nerd"` | `"auto"` | the glyph vocabulary the chrome draws |
| `window-label` | a quoted Go template | the id and folder template | the text a window tab reads |
| `dashboard-layout` | `"full"` or `"float"` | `"float"` | the whole screen, or a panel over the panes |
| `dashboard-peek` | `"right"` or `"down"` | `"down"` | where the dashboard preview strip sits |
| `dashboard-preview` | an integer from 0 to 100 | `40` | the share of the dashboard body the preview opens at |
| `shelf-layout` | `"centered"` or `"pane"` | `"centered"` | where the shelved pane tray lands |
| `shelf-rail` | `"follow"` or `"bottom"` | `"follow"` | where the shelf section sits in the sidebar |
| `shelf-size` | an integer from 20 to 100 | `80` | the share of the pane area a centred shelf takes |
| `scroll-size` | an integer from 10 to 100 | `100` | the share of the view width a scroll mode column takes |
| `float-shadow` | `"off"` or `"on"` | `"off"` | the drop shadow a floating pane paints |
| `palette-rows` | an integer of at least 1 | `10` | the rows the command palette shows before it scrolls |
| `ask-rows` | an integer from 8 to 64 | `30` | the fewest interior rows the question panel reserves |
| `ask-cols` | an integer from 40 to 240 | `96` | the widest the question panel may stand |
| `ask-split` | an integer from 20 to 80 | `60` | the share of the panel width the detail column takes |
| `diff-command` | a quoted shell command | `"hunk diff"` | the command the dashboard diff key runs |
| `web-addr` | a quoted host:port | `"127.0.0.1:8099"` | the address `dm web` listens on |
| `web-token` | letters, digits, underscore or hyphen | none | the token `dm web` serves |
| `web-auto` | `true` or `false` | `false` | start the web listener with the session |
| `plan-harness` | `"pi"` or `"sin"` | none | the harness a plan lane runs under when the plan names none |
| `theme` | a name matching `[A-Za-z0-9_-]+` | none | the theme file dm paints with |
| `keymap` | a mode name and a block | the built-in table | patch one keymap mode |
| `command` | a name and a `run` block | none | a named shell text a key can run |
| `plugin` | a name and a block | none | a plugin a key can run |

A scalar node named twice is a config error, and so is a second `command` or
`plugin` with a name the file holds. Two keymap blocks for one mode add up.
`dm man` prints this list with the same values, and `dm html` renders it as a
page.

## Change a setting from inside dm

Press the prefix key, then `,`. A form opens with the values the running config
holds, and a save writes the nodes you moved and reloads the file. [Settings](settings.md)
is the page for it: the keys, the three tabs, every row and its values.

## A command block

A command is named shell text the config carries. Define it at the top level,
then bind `command:<name>` to a key.

```kdl
command "tests" {
    run "go test ./..."
}

keymap "main" {
    "command:tests" "T"
}
```

The key opens a floating pane on the focused pane's folder. The pane runs the
text through `sh -c` and the border carries the name.

| refusal | the error says |
| --- | --- |
| a name used twice | `duplicate command` |
| a second `run` in one block | `duplicate run` |
| no `run`, or an empty one | `needs a run key`, then `must not be empty` |
| any other key inside the block | `unknown key` |
| a name the built-in actions use | `collides with a built-in action` |
| a name outside 1 to 32 bytes of letters, digits, `_` and `-` | the name rule |
| a key bound to `command:<name>` with no such block | `names no command in this file` |

Each refusal names its line. `plugin` takes the same name rule.

## The reload

`ctrl+r` runs the `reload` action. It re-reads the file on both sides of the
socket.

| side | what it re-reads |
| --- | --- |
| the client | the config, the theme it names, the glyph set, the window label and the hints on the floating panes |
| the server | the same file, for `padding`, `default-fold` and the scrollback budget |

The server hands every pane the new scrollback budget. A pane that does not
answer keeps the budget it was born with, and the rest of the reload lands.

A reload that lands raises the toast `config reloaded`. A `padding` change
resizes every pane, so the layout reflows. A `history-lines` change drops the
cached scrollback and asks the pane for a fresh replay.

## When it fails

A failed read on either side keeps the values already running. The client raises
one toast, `config error, see: dm config`, because the toast has no room for the
line.

| command | what it prints |
| --- | --- |
| `dm config` | `ok` and the path on one line, or the parse error in full |
| `dm config --json` | one object: `path`, `ok`, and `error`, `note` or `stale` |

`dm config` exits non-zero when the file does not parse. A missing file reports
`absent, built-in defaults` as a note.

dm keeps the last text that parsed beside the config, as `config.kdl.good`, and
runs it when a later edit breaks. A load error lands in `config.kdl.error`, so the
whole line survives the toast, and `dm config` reports it as `stale` once the file
parses again.

## Environment variables

| variable | effect |
| --- | --- |
| `DM_STATE` | State directory; overrides `XDG_STATE_HOME`. |
| `XDG_STATE_HOME` | State directory base; dm uses `$XDG_STATE_HOME/dm`. |
| `XDG_CONFIG_HOME` | Config directory base; dm reads `$XDG_CONFIG_HOME/dm/config.kdl`. |
| `HOME` | Home directory base; the fallback for both XDG paths. |
| `DM_SESSION` | The session a pane belongs to. |
| `DM_PANE` | The pane id a pane's shell runs in. |
| `DM_NERD` | `1` forces Nerd Font glyphs, `0` forces the Unicode fallback. |
| `DM_NOTIFY` | `0` turns desktop notifications off. |
| `DM_STATS` | Non-empty prints style-cache and frame-pacing stats to stderr on exit. |
| `COLUMNS` | Terminal width when the client cannot ask the terminal. |
| `SHELL` | The shell a new pane runs. |
| `TMUX` | Set inside tmux; dm uses it to pick its terminal behaviour. |
| `ESCTEST_DIR` | Test only: the esctest2 directory the conformance harness searches. |

`DM_NERD` settles the glyph set when the `glyphs` node says `"auto"`.

## Where the rest is

- [Keybindings](keybindings.md) covers the `keymap` block, a key name and the
  help tag.
- [Themes](themes.md) covers the four blocks of a theme file.
- [Web](web.md) covers `web-addr`, `web-token` and `web-auto`.
- [Durability](durability.md) covers the state tree that `DM_STATE` moves.
- `dm man` prints the nodes, the environment and the theme keys, and `dm llms`
  carries them in one pass.
