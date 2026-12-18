# Settings

Press the prefix key, then `,`. The settings surface opens over the focused pane
and shows the values the running config holds. It is the same floating form a
program opens with `dm form`, except the client builds this one itself: no pane
program asked, and the answer never leaves the client.

A save writes `config.kdl` and reloads it. Only the rows you moved are written,
so a row you never touched keeps whatever the file holds, including a change
another client saved while the form was open.

## The keys

The surface obeys the form float's key table, which [Forms](forms.md) owns. The
short version:

| key | does |
| --- | --- |
| `j` `k`, `up` `down` | the next and previous row inside the tab |
| `tab` `shift-tab` | the next and previous tab |
| `h` `l`, `left` `right` | the row's value |
| `space` | take the pick on a choice or a multi |
| `1` to `9` | take that option on a choice or a multi |
| `ctrl+s` | save from any row of any tab |
| `ctrl+f` | search the rows by label; `/` also searches on a row that does not take typing |
| `enter` | take a pick, or move on from the last row of a tab to the next |
| `esc` | close without writing |

## The rows

| tab | setting | values |
| --- | --- | --- |
| Display | `theme` | built-in, then every theme file beside the config; built-in removes the node |
| Display | `glyphs` | `auto`, `ascii`, `unicode`, `nerd` |
| Display | `float-shadow` | off, on |
| Display | `padding` | 0 to 4 |
| Display | `tab-min-width` | 3 or more |
| Display | `tab-max-width` | 3 or more, not below `tab-min-width` |
| Display | `dashboard-layout` | `float`, `full` |
| Display | `dashboard-peek` | `down`, `right` |
| Display | `dashboard-preview` | 0 to 100 |
| Display | `window-label` | a Go template; an empty row writes an empty string, which runs the built-in template |
| Behaviour | `default-fold` | `unfold`, `fold` |
| Behaviour | `history-lines` | 100 to 32768 |
| Behaviour | `palette-rows` | 1 or more |
| Behaviour | `shelf-layout` | `centered`, `pane` |
| Behaviour | `shelf-size` | 20 to 100 |
| Ask | `ask-rows` | 8 to 64 |
| Ask | `ask-cols` | 40 to 240 |
| Ask | `ask-split` | 20 to 80 |

A row opens on the value in force. `padding` and `default-fold` come from the
snapshot, because the server lays panes out and gives new windows their fold;
every other row comes from the config the client loaded. A node absent from the
file shows its built-in value.

## A save

`ctrl+s` writes the nodes whose value changed, saves the file and reloads it. A
row moved on one tab still writes after you move to another. Esc writes nothing.

Two rules the flat form cannot express are checked before anything is written:

- `tab-min-width` must not exceed `tab-max-width`.
- A `window-label` template must parse.

A refusal keeps the form open with the reason on its status row and writes
nothing. A file that would not parse is refused the same way, so a save never
installs a config the next load rejects.

A read-only client, and a client with no config file to write, opens the form on
the values, says why on the status row and offers no save. The rows still move.

## What is not here

- `prefix` is a key, not a value row.
- `keymap`, `command` and `plugin` are block nodes, which the flat field
  vocabulary cannot carry.
- `web-addr`, `web-token` and `web-auto` apply to `dm web` or need a listener
  started, so a save would change nothing you can see. Set them in the file.
- `diff-command` is a shell command. A row could hold it, but nothing would
  check it.
- `plan-harness` is a plan setting. A save would change nothing until the next
  plan spawns.

## Where the rest is

- [Config](config.md) lists every node and what it changes, and explains the
  file dm writes here.
- [Forms](forms.md) carries the field vocabulary, the key table and the
  contract a program follows when it asks with `dm form`.
- [Keybindings](keybindings.md) explains how to rebind the key that opens this.
- [Themes](themes.md) explains the theme files the `theme` row lists.
