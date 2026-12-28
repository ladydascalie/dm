# Config and the CLI surface

This page answers where a verb, a config node and a rendered page live, and
where a change goes. Read it to add a verb, a config node, a theme key or an
action.

`dm` is a command line: a verb is the first word after `dm` (`dm split`,
`dm attach`). Every verb is one row in a Go table, and `help` is the one word
answered before the table (`main.go#main`). `dm attach`, or the bare `dm`,
starts the TUI client and creates the session if needed. Every config file is a
patch over a built-in default. The table holds 98 rows: `dm help` prints them,
and `dm <verb> -h` prints one verb's flags.

## The verb path

```mermaid
flowchart TD
  A["dm &lt;verb&gt;"] --> B["cli.Run (internal/cli/cli.go#Run)"]
  B --> C["transport.RPC (internal/transport/transport.go#RPC)"]
  C --> D["server.handleReq (internal/server/server_rpc.go#server.handleReq)"]
  D --> E["wire.Msg reply"]
  E --> F["printRPC (internal/cli/cli_secret.go#printRPC) or run&lt;Verb&gt;"]
```

`internal/wire` is the socket contract: one `Msg` envelope
(`internal/wire/wire.go#Msg`) per message in each direction. It carries `Type`
(`req` or `resp`), the action name, the target and the result JSON. An action
is one named command the server runs (`split`, `focus`, `write-to`).
`internal/transport` is the CLI side: `RPC` dials the session, sends one `Msg`,
and returns the reply.

## One table, four surfaces

`cliCommands` (`internal/clidoc/clidoc.go#cliCommands`) holds 98 rows, including
the subverbs of `layout`, `msg`, `ask`, `form`, `secret`, `plugin`, `dev`, `mcp`
and `plan`. A subverb is a row whose name is two words. `(*cmdFlags).parse`
(`internal/cli/cli.go#cmdFlags.parse`) promotes a known subverb to its own row,
so `dm msg post` registers the `msg post` flags. An unknown subverb skips the
parse and reaches the group's dispatcher, which reports the name.

A row (`cliCommand`, `internal/clidoc/clidoc.go#cliCommand`) carries `name`,
`aliases`, `args`, `summary`, `flags`, `example`, `group` and `extra`. The field
`extra` is an alternate usage line with its own summary. `cliGroups`
(`internal/clidoc/clidoc.go#cliGroups`) fixes twelve groups in render order:
Sessions, Layouts, Panes, Windows and workspaces, Observe, Dev, Message box,
Ask, Form, Secrets, Plan, Docs.

`(*cmdFlags).parse` (`internal/cli/cli.go#cmdFlags.parse`) asks the row which
flags to register, so a verb gets exactly its own flags. A missing `register`
case is an error naming the flag, raised when the verb parses
(`internal/cli/cli.go#cmdFlags.register`). The table generates no shell
completion.

| renderer | function | surface |
| --- | --- | --- |
| usage text | `UsageText` (`internal/clidoc/clidoc.go#UsageText`) | `dm help`, one row per verb under its group header, and `VerbHelp` (`internal/clidoc/clidoc.go#VerbHelp`) for `dm <verb> -h` |
| man page | `ManPage` (`internal/clidoc/man.go#ManPage`) | roff from the rows, the action examples and the `configdoc` tables |
| teaching page | `LLMsText` (`internal/clidoc/llms.go#LLMsText`) | one markdown page, with actions packed by `llmsActionGroups` |
| html page | `HTMLPage` (`internal/clidoc/html.go#HTMLPage`) | one self-contained page, painted from `theme.DefaultTheme()` |

`dm help` prints a summary only when the row fits 42 columns (`usageMaxWidth`,
`internal/clidoc/clidoc.go#usageMaxWidth`). It then prints a closing block with
one example request. The fields `dm exec` sets on a `Msg` are
`action`, `target`, `msg` (text) and `enter` (return). `internal/configdoc`
holds the config surface as plain data: the node table, the environment table,
the file list, the action descriptions and the theme keys.

## The docs check

Three snapshots hold the generated pages. The tests compare the committed file
byte for byte. A row that changes a rendered page fails until the snapshot is
regenerated.

| snapshot | command | test |
| --- | --- | --- |
| `docs/dm.1` | `go run . man -o docs/dm.1` | `TestManPageMatchesSnapshot` (`internal/cli/man_test.go#TestManPageMatchesSnapshot`) |
| `docs/llms.txt` | `go run . llms -o docs/llms.txt` | `TestLLMSTextMatchesSnapshot` (`internal/cli/llms_test.go#TestLLMSTextMatchesSnapshot`) |
| `docs/dm.html` | `go run . html -o docs/dm.html` | `TestHTMLPageMatchesSnapshot` (`internal/cli/html_test.go#TestHTMLPageMatchesSnapshot`) |

The site is a second check. `scripts/docs-site.sh` stages the published pages
into `.site/` from a git-tracked allowlist, then runs `zensical build`
(`mkdocs.yml` sets `strict: true`). The build fails on a broken link, or on a
page that is staged but missing from the nav. A new page in `docs/internals`
therefore needs a nav entry in `mkdocs.yml`, and nothing else. `make docs-site`
runs the same script. The pages workflow publishes the site at
`https://darkmage.dev/dm/`, and `mkdocs.yml` sets `site_url`.

The site wears [hex](https://github.com/ladydascalie/hex), a design language
with its own repository. `make hex-vendor` downloads the pinned tag's tokens,
fonts and licence into `docs/assets/hex/`, and `hex.css` there maps them onto
Material and squares off the components Material draws round. A host that is
not Material links `tokens.css` and `fonts.css` and skips `hex.css`; the tokens
answer `data-theme="light"` on `<html>` as well as Material's scheme attribute.
`docs-site.sh` stages the directory like any other asset.

`PLUGINS.md` is the plugin contract by hand. It covers a program in a pane, the
declaration, the environment, the message log topics and the example under
`examples/`.

## Adding a verb

Do these in order. The row and the flag plumbing must agree, or the tests fail.

1. Insert the row in its group's contiguous run in `cliCommands`
   (`internal/clidoc/clidoc.go#cliCommands`).
   `TestGroupsAreCompleteAndOrdered`
   (`internal/clidoc/clidoc_test.go#TestGroupsAreCompleteAndOrdered`) fails an
   appended row.
2. Land the flag plumbing and the row together: the `cmdFlags` field
   (`internal/cli/cli.go#cmdFlags`), the `register` case
   (`internal/cli/cli.go#cmdFlags.register`), and `withValue`
   (`internal/cli/cli.go#withValue`).
3. Fill the row's `name`, `aliases`, `args`, `summary`, `flags`, `example` and
   `group`.
4. Add a `case "<verb>":` in `Run` (`internal/cli/cli.go#Run`): `newFlagsAt`,
   `c.parse`, `c.extraArg`, then `run<Verb>(c)` or `transport.RPC`.
5. Print the answer: `printRPC` (`internal/cli/cli_secret.go#printRPC`) for JSON, or a
   `run<Verb>` helper.
6. Add the flag tests: `fieldFlag`
   (`internal/cli/verb_flags_test.go#fieldFlag`), `flagDefaults`
   (`internal/cli/verb_flags_test.go#flagDefaults`) and the `verbOf` alias map
   (`internal/cli/verb_flags_test.go#TestEveryVerbReadsOnlyDeclaredFlags`). The
   alias map links a `Run` label to its table row.
7. A subverb is a row whose name has a space. Add its case to the group verb's
   dispatcher: `runBox` for `msg` (`internal/cli/cli_box.go#runBox`), `runSecret` for
   `secret` (`internal/cli/cli_secret.go#runSecret`), `runPlugin` for `plugin`
   (`internal/cli/cli_box.go#runPlugin`).
8. For a new action, change `wire.Msg` (`internal/wire/wire.go#Msg`),
   `handleReq` (`internal/server/server_rpc.go#server.handleReq`) and
   `s.mutation` (`internal/server/server_mutate.go#server.mutation`). Then add
   the name to `manActionNames` (`internal/clidoc/man.go#manActionNames`),
   `actionExamples` (`internal/clidoc/actions.go#actionExamples`) and
   `llmsActionGroups` (`internal/clidoc/llms.go#llmsActionGroups`).
9. For a new key, change `builtinActions`
   (`internal/keymap/actions.go#builtinActions`), `defaultConfigKDL`
   (`internal/keymap/default_config.go#defaultConfigKDL`) and
   `configdoc.ActionDesc` (`internal/configdoc/tables.go#ActionDesc`), which
   describes one action.
10. Set `manDate` (`internal/clidoc/man.go#manDate`) to today. The man page
    prints it in `.TH`, and the snapshot compares byte for byte.
11. Regenerate the three snapshots with the commands in the check table.
    `docs/llms.txt` stays under 580 lines, guarded by `TestLLMSTextStaysOnePass`
    (`internal/cli/llms_test.go#TestLLMSTextStaysOnePass`). A row that takes the
    page to 580 means cutting a paragraph in `LLMsText`
    (`internal/clidoc/llms.go#LLMsText`).

## The config files

All three paths are KDL: a text config of nodes and braces. A node is a name, an
optional quoted string, and an optional `{ }` block of child nodes
(`internal/kdl`). The prefix key is the one the TUI client keeps for itself. The
bytes before it go to the pane. The next key is read as a binding from the
current mode, not as text (`internal/client/client_input.go#tui.processInput`).
`prefix "ctrl+b"` sets it.

| path | role |
| --- | --- |
| `$XDG_CONFIG_HOME/dm/config.kdl`, or `$HOME/.config/dm/config.kdl` when `XDG_CONFIG_HOME` is unset | keymap, prefix and options; written on first attach with mode 0600, in a directory created 0700 |
| `$XDG_CONFIG_HOME/dm/themes/<name>.kdl` | palette, accents, glyphs, state styles |
| `$XDG_CONFIG_HOME/dm/config.kdl.good` | the last text that parsed, kept as a fallback |
| `$XDG_CONFIG_HOME/dm/config.kdl.error` | the last load failure, written on a failed load and removed on a clean one |

`defaultConfigPath` (`internal/keymap/config_load.go#defaultConfigPath`) picks
the path. An attach writes the file when it is missing
(`internal/client/client_model_attach.go#attachConn`).

A boolean node is the bare word: `web-auto true` turns the session daemon's web listener on, and any other value than KDL `true` or `false` is a load error with the line. Its neighbours `web-addr` and `web-token` only shape that listener, and their flat keys beside it mean neither value has a second home.

The node table is data: `configdoc.ConfigNodes`
(`internal/configdoc/tables.go#ConfigNodes`) holds every node, its value, its
default and its effect. `dm man` and `dm html` print it. `dm html` opens every
table here, with the keymaps and the theme keys, as one page in the browser.

## sin's config file

sin keeps no config directory of its own. Its settings are a file in dm's config
directory, beside dm's own: `$XDG_CONFIG_HOME/dm/sin.kdl`, or
`$HOME/.config/dm/sin.kdl` when `XDG_CONFIG_HOME` is unset. `LoadConfig`
(`internal/sin/config.go#LoadConfig`) reads it, and `readSettings`
(`internal/sin/config.go#readSettings`) is the reader. Every other file sin reads
from the config root is a dm file with a sin prefix, so one directory holds the
settings that outlive a session whichever harness reads them:

| leaf | role |
| --- | --- |
| `sin.kdl` | the settings, the same KDL shape as dm's `config.kdl` |
| `sin-mcp.json` | the MCP server list, in the shape every MCP client uses |
| `sin-system.md` | the prompt override, in place of the embedded prompt |
| `sin-key` | the OpenRouter key, or a `!command` that prints it |
| `sin-tools/` | the operator's own `sin-tool-*` wrappers; sin reads it, never writes it |

`sin.kdl` parses through sin's own scanner rather than dm's keymap parser: one
node per line, the same KDL `internal/kdl` reads. sin's prompt override and its
settings are separate files because a prompt is prose and the settings are names.

The one sin file outside the config root is `<workspace>/.sin-hooks.kdl`, the
repository's own lifecycle hooks. It sits in the workspace because it belongs
to the repository, not the session, and sin re-reads it every turn through the
same scanner. `dm sin --config` prints it as the `hooks` row. [The sin
guide](../guide/sin.md) owns the shape, the event and the refusals.

The nodes are `model`, `turn-limit`, `rounds`, `route-context`, `runtime`,
`mcp-config`, `skills-hide`, `keys` and `default-key`
(`internal/sin/config.go#parseSettings`). A node sin does not know is refused at
its line, and so is a node it knows a second time. A refused file answers
nothing: even `dm sin --config` exits non-zero rather than print a half-built
config dressed as a setting.

`keys` is the one node with a block: one child per key name, one string value
each, in file order. `default-key` names the entry a session starts on, and a
block with no `default-key` starts on its first entry. The cross-check runs once
the whole file is read, so `default-key` may sit above or below the block. The
key order is unchanged: `OPENROUTER_API_KEY`, then the block, then `sin-key`,
then pi's auth store (`internal/sin/config.go#apiKey`). `Config.KeyNames` lists
the block's names and `Config.KeyName` is the active one, empty for every other
door. `Agent.SetKey` moves the session to another name, and the `/key` picker in
`internal/sinview` calls it.

Every node that can move for one run has an environment override that wins over
the file: `SIN_MODEL`, `SIN_TURN_LIMIT`, `SIN_ROUNDS`, `SIN_ROUTE_CONTEXT` and
`SIN_RUNTIME`. A bad environment value is refused with no file and no line,
because the value came from neither.

`SIN_BUDGET` is the exception, and it is dead. It named a fold threshold the
harness no longer has, so sin prints one line saying it is not read and carries
on (`internal/sin/config.go#LoadConfig`). Nothing in the tree folds on a budget:
the header warns on the model's own window instead.

`SIN_OTEL_ENDPOINT` is the other exception, and it has no node: a collector is a
property of the machine more than of the conversation, so it lives in the
environment alone (`internal/sin/config.go#Config.OtelEndpoint`). An empty value
is off, and that is the default. A value that looks wrong is still not a config
error: the exporter reports it and the session runs untraced. [Traces](#traces)
says what the endpoint turns on.

`route-context` is the routing floor and the newest node
(`internal/sin/config.go#Config.RouteFloor`). It takes `500k`, `1m`, `250000` or
`off`, and `ParseRouteFloor` (`internal/sin/config.go#ParseRouteFloor`) is the
one parser the file, `SIN_ROUTE_CONTEXT` and the session's `/route-floor` share,
so the three doors cannot drift. The default is 500 thousand tokens. What the
floor does is in [Harnesses](13-harnesses.md#host-routing).

## Traces

sin can emit one span tree per turn as OTLP/HTTP. It is off until
`SIN_OTEL_ENDPOINT` names a collector, and when it is off a turn draws no spans
and the process starts no exporter.

The gate is three doors in a fixed order. `Config.OtelEndpoint` is sin's own.
When it is empty sin reads the exporter's own environment, taking
`OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` before `OTEL_EXPORTER_OTLP_ENDPOINT`. With
none of the three set, `sinotel.Start` (`internal/sinotel/sinotel.go#Start`)
returns a provider whose tracer is the no-op one, so a turn pays one method call
per span and never waits on a collector.

Every one of the three is validated before it is used
(`internal/sinotel/sinotel.go#resolveEndpoint`), so a value that names no
collector runs the session untraced whichever door carried it. Without that, a
junk `OTEL_EXPORTER_OTLP_ENDPOINT` would build a live exporter and stamp the log
with trace ids that resolve in no backend. `sinotel.Configured` asks the same
resolver, so the frame's answer and the exporter's decision cannot disagree.

sin is narrower than the exporter here: it accepts a full `http` or `https` URL
such as `http://localhost:4318`, or a bare `host:port` read as plain HTTP, and
refuses anything else. That is a deliberate narrowing of what the exporter
itself would read, and it is why the code and this page both say "collector
address" rather than "whatever the exporter accepts". A URL with no path keeps
the exporter's `/v1/traces` append; a URL that names a path uses it as given.

The exporter's own complaints, a failed export above all, go through a
rate-limited handler (`internal/sinotel/sinotel.go#errorReporter`): one line a
minute, with a count of what it suppressed. Where the line lands depends on the
door, because the frame and the error stream are the same tty on a live view:

| door | what happens to the line |
| --- | --- |
| the live view | it is recorded and raised as a footer notice only (`internal/sinview/view.go#model.pollTrace`); it is not written to the terminal at all |
| `-p`, a report, a pipe | it is written to the error stream, behind the one lock |

The live view sets that behaviour before the exporter is built
(`internal/sinview/tracing.go#tracing.setQuiet`).

The SDK's handler runs on the batch processor goroutine, and sin's own doors
write the same error stream from several goroutines of their own, so that stream
has one lock for every writer (`internal/sinview/tracing.go#syncWriter`). `Run`
and `runHeadless` wrap it once at the top, and everything below them, the
exporter's writer included, goes through that wrapper. A lock only one of two
writers takes would not be a lock.

The tree is one root per turn, from `TurnTyped`
(`internal/sin/agent.go#Agent.TurnTyped`), with a child per model call, per tool call
in a batch, per gate, and one for a fold. The root carries the session, the
model, the typed line's length, the round count and the end reason;
`model.call` carries the request sizes and, once the provider reports them, the
token counts and the cost. Every attribute is a length, a name or a count. No
message content, reasoning, tool argument, tool result or command line reaches
one: a trace backend is a second place the pane path's secrets must not land.

The `trace` field of a log record (`internal/sin/session.go#Record.Trace`)
carries the turn's trace id, so a row of the timetable points at the span tree
behind it. A record written outside a turn carries none, and a log from before
traces replays unchanged.

The exporter's holder is one per process, not one per session
(`internal/sinview/tracing.go#tracing`): the live view's `openFor` and a
one-shot's `openOneShot` both take the same tracer, so a session switch keeps
writing to the same exporter. The exit path flushes it, bounded to two seconds,
on both doors: Esc and `ctrl+c` leave through `Run`, and a finished `-p` leaves
through `runOneShot`. A collector that is down costs that bounded wait at exit
and never stalls a turn.

`internal/sinotel` is the only package that imports the OpenTelemetry SDK or an
exporter. The loop and the host hold a `trace.Tracer` and nothing else, and the
layer model keeps it that way: `internal/sinotel` sits in the leaf layer.

## Load order and overrides

```mermaid
flowchart TD
  A["defaultConfigKDL: defaults in the binary"] --> B["config.kdl"]
  B --> C["kdl.Scan (internal/kdl/kdl.go#Scan)"]
  C --> D["parseConfig (internal/keymap/config_parse.go#parseConfig)"]
  D --> E["checkActions (internal/keymap/config_bindings.go#Config.checkActions): known actions only"]
  E --> F["mergeDefaults: fill gaps from the built-in keymap"]
  F --> G["applyTheme: themes/&lt;name&gt;.kdl over DefaultTheme()"]
  G --> H["*keymap.Config"]
  D -->|"parse error"| I["config.kdl.good, else the built-in defaults"]
  I --> H
```

A missing file gives the built-in defaults. `<name>` is the `theme` node of
`config.kdl`, and `applyTheme` reads `themes/<name>.kdl`
(`internal/theme/theme.go#LoadThemeFile`). A bound action the built-in set does
not know (`internal/keymap/actions.go#builtinActions`) is a load error.

The file is a patch, not a replacement: every node and theme key is optional. A
`keymap` block names one mode and may repeat. An action the file leaves out
takes its built-in key when that key is free. `mergeDefaults` drops a default
whose key is bound, and one that is the prefix in `main`
(`internal/keymap/config_bindings.go#mergeDefaults`). `"none"` unbinds one action,
and a duplicate action in one mode is an error.

A broken file costs one toast. On a reload the client keeps the running keymap
and theme. On a load, a parse error falls back to `config.kdl.good`, the
last text that parsed, when that copy exists. A failed theme read keeps the
built-in theme.

A toast holds forty cells, elides the text and dies in three seconds, so a load
records its whole error beside the file and removes that record on the next
clean load (`internal/keymap/config_load.go#recordLoadError`). `dm config` is
where the line gets read: it parses the file and prints `ok` with the path, or
hands back the error and exits non-zero. `dm config --json` carries the same
facts for a script. The verb writes nothing.

The reload key, `ctrl+r` by default, re-reads `config.kdl` and the theme file it
names (`internal/client/client_keys.go#tui.reload`). It also asks the server to
re-read the same file, because the server owns `padding` and `default-fold`
(`internal/server/server_rpc.go#server.handleReq`). A `padding` change resizes
every pane. A `history-lines` change resizes every pane's scrollback buffer in
place and drops the cached replay.

## The keymap model

A config holds the prefix key and one mode per name. A mode is one set of
bindings, chosen by what has the keyboard. It carries an action-to-key-name map,
the byte sequences that fire each action, and the actions the file unbound.
`Match` (`internal/keymap/config_keymap.go#Config.Match`) gives a longer binding
priority, and reports `Partial` while the bytes so far begin a longer binding.

Nine modes are configurable, in `keymapOrder`
(`internal/keymap/config_keymap.go#keymapOrder`). Each name is followed by the
`Match` call that reads it.

| mode | what has the keyboard | reader |
| --- | --- | --- |
| `main` | the panes | `internal/client/client_input_key.go#tui.armedKey` |
| `menu` | the right-click menu | `internal/client/client_keys_menu.go#tui.menuKey` |
| `picker` | the session picker | `internal/client/client_keys_menu.go#tui.pickerKey` |
| `switcher` | the dashboard | `internal/client/client_keys.go#tui.switcherKey` |
| `layout` | the layout palette | `internal/client/layout_switcher.go#tui.layoutKey` |
| `scroll` | scrollback | `internal/client/client_input_scroll.go#tui.scrollKey` |
| `rename` | the rename prompt | `internal/client/client_input_prompt.go#tui.renameKey` |
| `box` | the message log | `internal/client/client_floats.go#tui.boxKey` |
| `help` | the keymap view | `internal/client/client_floats.go#tui.keymapKey` |

A `keymap` block outside `keymapOrder` is an error
(`internal/keymap/config_parse.go#parseKeymaps`). Three more configs are errors:
a key that names an unknown sequence, a duplicate action in one mode, and a
`main` binding on the prefix bytes. The prefix arms before `main` sees the key,
so that binding would never fire unarmed. `send-prefix` is the one action that means the prefix bytes.

A key name resolves through `KeySequences`
(`internal/keymap/config_keys.go#KeySequences`). One printable character is one
key. `ctrl+` takes one letter. The named sequences are `esc`, `enter`, `tab`,
`space`, `backspace`, `up`, `down`, `left`, `right`, `pgup`, `pgdn`, `shift-tab`
and `prefix`. A key with two terminal encodings binds both, which is why `enter`
is CR and LF.

A binding line in `main` may carry a help tag: `"zoom-pane" "z" help "Layout"`
(`internal/keymap/config_parse.go#parseKeymaps`). The tag moves that row to the
named section of the armed help box, and an untagged row keeps its built-in
section. The five built-in names are Layout, Pane, Window, Session and Utility,
and the client derives them from the action label
(`internal/client/render_modal_help.go#helpCategory`). Any other name is a custom
section, and it takes the Utility colour
(`internal/client/render_modal_help.go#helpSectionColor`). The tag moves a row the
help box already lists, and never adds one
(`internal/keymap/config_help.go#Config.HelpEntries`).

## Commands and plugins

A `command` block is a named shell text. `run` is required, one non-empty quoted
string, and the name matches `[A-Za-z0-9_-]+` in at most 32 bytes
(`internal/keymap/config_checks.go#checkCommandName`). Bind `command:<name>` in a
keymap. The key opens a floating pane on the focused pane's folder and runs the
text through `/bin/sh -c`
(`internal/server/server_float.go#server.openFloat`).

Each of these is a config error that names its line: a duplicate command name, a
second `run`, or a missing `run`. So is an unknown key inside the block, or a
name that collides with a built-in action
(`internal/keymap/config_decls.go#findCommands`). So is a binding to a
`command:<name>` the file does not define.

A `plugin` block declares a program the server starts. Bind `plugin:<name>` to a
key. [PLUGINS.md](../../PLUGINS.md) holds the contract, and a `DM_` name in a
plugin's env is refused (`internal/keymap/config_checks.go#checkPluginEnv`).

## The theme file

`theme.Theme` (`internal/theme/theme.go#Theme`) holds an 11-colour `Palette` for
the sidebar and the status bar. It also holds six workspace `Accents`, the
structural `Glyphs`, one `StateStyle` per pane state, and the fixed `RailMarks`.
The states are `working`, `idle`, `blocked`, `done`, `error`, `unknown` and
`shell`. A theme file takes four blocks: `palette`, `accents`, `glyphs` and
`states`.

The `config.kdl` `theme` node names one file, at most once, and its name matches
`[A-Za-z0-9_-]+` (`internal/theme/theme.go#CheckThemeName`). No node keeps the
built-in theme. Every block and every key is optional, so a theme names only
what it changes.

An unknown or duplicate block or key fails the load. So does a colour that is
not `#rrggbb`, or a glyph that is not one rune of one cell. The error names the
line. A missing or malformed theme file toasts the error, and dm runs on the
built-in theme.

An explicit theme glyph wins over the Nerd Font icon, and a state glyph replaces
both forms. The agent and shell marks stay compiled in and are not themeable
(`RailMark`, `internal/rail/rail_glyph.go#RailMark`).

Colours are explicit RGB, so a theme may map an entry to a colour that fails
contrast. The built-in palette passes WCAG AA, and `TestRailContrast`
(`internal/client/dm_test.go#TestRailContrast`) guards it. A user theme is not
checked for contrast, only for form.

Every theme key, its block and its built-in value is data:
`configdoc.ThemeKeys` (`internal/configdoc/tables.go#ThemeKeys`).
`configdoc.ThemeSampleKDL` (`internal/configdoc/tables.go#ThemeSampleKDL`) holds
a sample file that names every key at its built-in value. Pasted as a theme, it
paints the built-in theme.

## The KDL scanner

`internal/kdl` is a scanner, not a parser: `kdl.Scan`
(`internal/kdl/kdl.go#Scan`) turns text into identifiers, strings and braces. A
value between `"""` is one string, read raw and dedented
(`internal/kdl/kdl.go#scanner.scanMultiline`).
The keymap parser, the theme parser and the secret mapping reader in
`internal/server/server_sync.go` all read it. The subset is frozen at a node
name, an optional quoted string and a `{ }` block. Each reader rejects what it
does not know.

## The release environment

Two environment variables belong to shipping, not to `config.kdl`. Both are read
outside the config parser. The startup update check asks the first before it
decides to refresh (`internal/client/update.go#shouldCheck`), and the release
reader asks the second once, in `NewReader`
(`internal/release/release.go#NewReader`).

| variable | default | effect |
| --- | --- | --- |
| `DM_NO_UPDATE_CHECK` | unset | any value stops the attach's background release check (`internal/client/update.go#updateSkipEnv`). It does not suppress a notice already cached; [Shipping](12-release.md) has the rule. |
| `DM_RELEASE_API` | `https://api.github.com/repos/ladydascalie/dm/releases` (`internal/release/release.go#DefaultAPI`) | names the releases base that `dm upgrade` and the startup check read. It is the one extension point a test points at a stub (`internal/release/release.go#APIEnv`). |

## Where changes go

A new verb is `cliCommands` plus a `Run` case: steps 1 to 6 above, then 10 and
11. A new key is `internal/keymap/actions.go`, `defaultConfigKDL` and
`configdoc.ActionDesc`. A new config node is `parseConfig`
(`internal/keymap/config_parse.go#parseConfig`) and `configdoc.ConfigNodes`. A
new theme key is `internal/theme/theme.go` (field, default, setter), then
`configdoc.ThemeKeys` and `configdoc.ThemeSampleKDL`. The first is the key list;
the second is a sample file that names every key.

## See also

- [Entry point](01-entry-point.md), [Lifecycle](02-lifecycle.md), [The protocol](03-protocol.md), [The server](04-server.md)
- [The pane](05-pane.md), [The client](06-client.md), [Layout](07-layout.md), [Surfaces](08-surfaces.md), [Secrets](09-secrets.md)
