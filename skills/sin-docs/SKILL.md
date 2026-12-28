---
name: sin-docs
description: "Use when you ask about sin, dm's chat loop over OpenRouter or a custom OpenAI-compatible provider: which model it runs, where the key comes from, provider-url and provider-key, the round or token cap, the context floor, the runtime, skills-hide, MCP servers and their exposures, the frame key bindings, the slash commands, the tool gate that asks before every tool call, steering a running turn, and where sin keeps its config, state and logs. Names sin.kdl, provider-url, sin-allow, $XDG_CONFIG_HOME/dm, SIN_MODEL, SIN_PROVIDER_URL and docs/guide/sin.md."
---

# sin-docs

This skill is the map. `docs/guide/sin.md` is the page, and it owns the detail. Where the two disagree, the guide wins and this skill is wrong.

## Change the model

Three doors, in the order you reach for them.

| door | what you type | what it changes |
| --- | --- | --- |
| standing | `model "vendor/model-id"` in `$XDG_CONFIG_HOME/dm/sin.kdl`, else `~/.config/dm/sin.kdl` | every run from now on |
| one run | `SIN_MODEL=vendor/model-id dm sin` | this run only, and the environment wins over the file |
| one session | `/model` typed in the frame | this session's model only; it writes nothing, so the file stays yours |

The quotes are part of the line. A model is a KDL string, so an unquoted id is refused at its own line:

```
sin: ~/.config/dm/sin.kdl: line 1: model wants a string, got "vendor/model-id"
```

The built-in default is `DefaultModel` in `internal/sin/config.go`, and it is `deepseek/deepseek-v4.1-flash-1017`. For OpenRouter the window and the `/model` picker both read the catalog cache at `$XDG_CACHE_HOME/sin/models.json`, so a missing cache reads as a model with no known window, and `/model` needs a key; the file and `SIN_MODEL` do not. With a custom provider, `/model` reads the local OpenAI-compatible catalog at `<provider-base>/models` and caches it in its own file keyed by the provider URL, so the OpenRouter `models.json` is never touched. A keyless custom session may open `/model`, and the catalog request sends `Authorization: Bearer <provider-key>` only when a provider key is set, never the OpenRouter key. A llama-server row takes its window from `context_length`, else `meta.n_ctx`, and its name falls back to the id. In router mode llama-server reports `context_length` as the trained window and `meta.n_ctx` as the served slot, so the top-level value wins and the window can read larger than the slot.

## The settings file

One file holds every sin setting: `sin.kdl` in dm's config directory. One node per line, in the KDL shape dm's own `config.kdl` uses. sin keeps no config directory of its own.

| node | value | what it changes |
| --- | --- | --- |
| `model` | a quoted model id | the model every call sends |
| `provider-url` | a quoted `http` or `https` API base with a host and no query or fragment | use a custom OpenAI-compatible provider; unset keeps OpenRouter |
| `provider-key` | a quoted secret or `!command` | optional bearer credential for the custom provider; never falls back to the OpenRouter key |
| `turn-limit` | an integer of at least 0, bare or quoted | the tokens one turn may spend; unset is no cap |
| `rounds` | an integer of at least 1, bare or quoted | the rounds before sin asks whether to carry on; unset is no cap |
| `state-days-kept` | an integer of 1 to 36500, bare or quoted | how many days a session log or a scratch directory may sit before sin removes it; unset is 30 |
| `route-context` | `500k`, `1m`, `250000` or `off`, bare or quoted | the context window a routed host must hold |
| `runtime` | a quoted name: `python3`, `python`, `lua`, `node`, `deno` or `auto` | the interpreter the run tool drives |
| `mcp-config` | a quoted path | the MCP file this run reads |
| `skills-hide` | one or more quoted patterns | the skills sin leaves out of the advertisement, by name or glob |
| `keys` | a block, one child per key name with one quoted value | the named OpenRouter keys sin resolves, in file order |
| `default-key` | a quoted name from the `keys` block | the entry a session runs on; unset is the first entry in file order |

```kdl
model "deepseek/deepseek-v4.1-flash-1017"
turn-limit 40000
rounds 8
state-days-kept 30
route-context 500k
runtime "python3"
mcp-config "~/.config/dm/sin-mcp.json"
skills-hide "htmx-*"
keys {
  work "sk-or-v1-aaa"
  personal "!op read op://b/openrouter/key"
}
default-key "work"
```

For llama-server on this machine, use its OpenAI-compatible base and the local model id:

```kdl
model "hackoffice/Qwen4-Uncensored:IQ2_XXS"
provider-url "http://127.0.0.1:9931/v1"
```

sin appends `/chat/completions` for chat. This run needs no `provider-key` and sends no `Authorization` header. Add `provider-key "!op read op://local/llama/key"` only when the server requires bearer authentication. `provider-url` must be `http` or `https`, name a host, and carry no query, fragment or user information; a bad value is refused at its line.

A wrong value is refused at its line, with the file named first:

| mistake | the line sin prints |
| --- | --- |
| `budget 500k` | `budget is gone: sin warns on the model's window and folds only when you ask` |
| an unknown node | `line 1: unknown node "modle"` |
| a node set twice | `line 2: rounds is set twice` |
| an unquoted `model` or `runtime` | `line 1: model wants a string, got "vendor/model-id"` |
| `rounds 0` | `rounds wants a whole number of rounds, at least 1, got "0"` |
| `state-days-kept 0` | `state-days-kept wants a whole number of days, at least 1, got "0"` |
| `state-days-kept 106752` | `state-days-kept wants at most 36500 days, got "106752"` |
| `turn-limit -1` | `turn-limit wants a non-negative integer, got "-1"` |
| `route-context big` | `route-context wants 500k, 1m, 250000 or off, got "big"` |
| `runtime "rust"` | `runtime "rust" is not one of python3, python, lua, node, deno, auto` |
| `keys "work"` | `keys wants a block of key names and values` |
| a `keys` block with no closing brace | `line 1: keys block is not closed` |
| a key whose value is not a string | `line 2: a key wants one string, got "7"` |
| one name set twice in the block | `line 3: key work is set twice` |
| `default-key "home"`, no such entry | `default-key "home" names no key in the keys block` |
| a `default-key` that is not a quoted name | `line 4: default-key wants a string, got "work"` |

A refused file answers no report, not even the one that only prints. sin prints the file and the line on stderr and exits non-zero.

The frame re-reads `rounds` and `SIN_ROUNDS` at the start of each turn, so a raised allowance lands without a restart. A file that breaks mid-session keeps the last good values and warns once.

`state-days-kept` is the one setting that deletes anything. A prune runs in the background at every sin start, at most once a day, and it removes by modification time alone: a session log nobody opened inside the window goes whole, because opening a log touches it, so the window counts from the last time a run opened it, the timeline page beside it goes with it, the workspace directory goes once it holds no log and everything left inside it is older than the window, so a page younger than the window holds its directory, and a timeline page with no log beside it goes on its own age, and a scratch directory old enough goes with everything under it. The log this run opened is never touched, and neither is its scratch directory or, on `--resume`, any log in the workspace the picker is offering. A symlink is never followed, never written through and never removed, and the target it names is never touched; a directory holding one is left alone. The touch is at open and not a heartbeat: a pane left idle longer than the window after it opened still ages out. There is no trash. Zero is refused at its line, and so is a window past 36500 days. sin keeps state for at least one day, and a window that wide would wrap the arithmetic and delete everything.

## The repository's hooks

A repository keeps its own commands for sin to run at a fixed event, in `<workspace>/.sin-hooks.kdl`, in the repository and not in the config directory. sin re-reads it every turn, so an edit lands on the next turn, and an absent file is no hooks and no error.

The one event sin knows is `turn.complete`: the model asked for no tools and nothing is queued. One node per event holds a block of `run` lines, each with one command string, and several run one at a time in file order:

```
turn.complete {
  run "mise run lint"
}
```

A hook that exits 0 only reports: one `hook` record in the log, one `⚙ turn.complete <cmd>` dim line in the transcript with the command's output indented two spaces under it, and the turn ends. A non-zero exit feeds the output back to the model as one user line, `The repository hook turn.complete failed: "<cmd>" exited with code N.`, and buys exactly one more model call. A hook that fails again after that feedback writes its record and the turn ends there. A failing hook also stops the remaining commands for that pass, so the feedback names one command.

One command is bounded at two minutes and its output is clipped to 4000 bytes, with `... N bytes clipped ...` counted inside the cap. `esc` while a hook runs aborts the turn and writes no `fail` record. A broken file fails the turn and never the session, naming the file and the line: `unknown hook "x": this sin knows turn.complete`, `turn.complete is set twice`, `run wants one non-empty command string`, `turn.complete wants a block of run commands`, `turn.complete takes run, got "exec"`, `turn.complete block is not closed`.

While a hook runs the state row reads `hook: <cmd>`. A piped run prints one stderr line, the `⚙` mark and then the step text clipped to 160 characters, so a script tells a hook from a tool result. `dm sin --config` prints a `hooks` row naming the file, present or absent.

A hook command does not pass through the tool gate. The gate covers tool calls, and a hook goes straight to the runner, so the command runs with your uid, with no question asked and no `kind=gate` mark. The file is in the working tree, so a cloned repository can carry one: read `.sin-hooks.kdl` before you run sin in a repository you do not trust.

## The environment doors

The environment wins over the file, for one run.

| variable | what it sets |
| --- | --- |
| `SIN_MODEL` | the model |
| `SIN_PROVIDER_URL` | a custom OpenAI-compatible API base for one run; empty keeps the file's setting |
| `SIN_PROVIDER_KEY` | the optional custom-provider key for one run, using the same secret grammar |
| `SIN_TURN_LIMIT` | the turn's token cap |
| `SIN_ROUNDS` | the round cap; a value below 1 is refused |
| `SIN_ROUTE_CONTEXT` | the context floor, in the same grammar as `route-context` |
| `SIN_RUNTIME` | the interpreter the run tool drives |
| `SIN_PROMPT` | a prompt file that replaces the embedded prompt and `sin-system.md` |
| `SIN_TOOLS` | directories of `sin-tool-*` wrappers, read before the config directory |
| `SIN_MCP_CONFIG` | the MCP file, ahead of `mcp-config` |
| `SIN_OTEL_ENDPOINT` | the collector that receives sin's spans; unset is off |
| `SIN_IMAGE_DIR` | where a pasted clipboard image lands |
| `SIN_BOX` | set it to `0` and sin posts nothing to the message log |
| `SIN_BUDGET` | dead: sin prints one line saying it no longer reads it |

## The key

sin resolves the OpenRouter key in this order, and stops at the first hit:

1. `OPENROUTER_API_KEY` in the environment. It still wins at startup.
2. the `keys` block in `sin.kdl`: `default-key`'s entry, else the first entry in file order.
3. the `sin-key` file in dm's config directory.
4. the `openrouter` entry in pi's `~/.pi/agent/auth.json`.

A value that starts with `!` runs the rest as a shell command, and sin uses that command's output as the key. That holds for `sin-key` and for every entry of the `keys` block.

```kdl
keys {
  work "sk-or-v1-aaa"
  personal "!op read op://b/openrouter/key"
}
default-key "work"
```

The lines inside the block are key names, not nodes. `default-key` names the entry a session starts on, and with no `default-key` the first entry is the one. A `default-key` that names no entry is refused at its own line. A `keys` node with no block, a child whose value is not one string, and a child name set twice are each refused at their line, and those refusals land whichever door holds a key, because the file parses before any key is asked. A block that parses is not read at all when the environment answers, and a broken `!command` in one entry refuses only that entry, so a session on another entry runs and can switch to the broken one later.

`sin-key` stays the single unnamed file; the named keys live in `sin.kdl`. `/key` lists the names the block holds and switches the session to one, and `/key work` switches straight. The switch lasts the session and writes no file. An unknown name is one notice: `no key named "home"; keys: work, personal`. With no keys block, both doors refuse with `no keys block in sin.kdl`.

For a custom provider the separate order is `SIN_PROVIDER_KEY`, then `provider-key` in `sin.kdl`. A set `SIN_PROVIDER_KEY` wins over the file even when its value is empty, and an empty value means no `Authorization` header. The OpenRouter key is never consulted, resolved or sent to a custom provider. With no provider key, a custom-provider frame, `-p`, `--once` and reports start without an OpenRouter key.

An interactive frame in a terminal needs an OpenRouter key when `provider-url` is unset. With no key it prints `sin: no OpenRouter key: set OPENROUTER_API_KEY or write <config>/sin-key` and exits 1. `--once` answers with no key, in a terminal or through a pipe, and so do `--prompt`, `--stats`, `--config`, `--tools`, `--skills`, `--mcp` and `--mcp-call`. For OpenRouter, `--routes`, `-p` and `/model` need a key. A custom provider starts keyless, may open `/model` keyless, and never installs the OpenRouter router. `--routes` refuses with `sin: --routes is unavailable with a custom provider in this increment`. `/route`, `/reroute`, `/route-floor` and `/key` refuse clearly with a custom-provider message instead of contacting OpenRouter.

## Where sin keeps its files

The config directory is `$XDG_CONFIG_HOME/dm`, or `$HOME/.config/dm`. The state directory is `$XDG_STATE_HOME/sin`, or `$HOME/.local/state/sin`. The cache directory is `$XDG_CACHE_HOME/sin`, or `$HOME/.cache/sin`.

| path | what it holds | sin writes it? |
| --- | --- | --- |
| `<config>/sin.kdl` | the settings | no, you do |
| `<config>/sin-mcp.json` | the MCP server list | no, you do |
| `<config>/sin-system.md` | the prompt that replaces the embedded one | no, you do |
| `<config>/sin-key` | the OpenRouter key, or a `!command` that prints it | no, you do |
| `<config>/sin-tools/` | your own `sin-tool-*` wrappers | no, it only reads |
| `<config>/sin-allow/<name>.jsonl` | one repository's tool gate: a toggle record, then one record per allowed call | yes, when you allow a call forever or run `/gate on` |
| `<workspace>/.sin-hooks.kdl` | one repository's lifecycle hooks, in the repository and not the config directory: one event node, with a block of `run` commands | no, you do |
| `<config>/themes/` | dm's themes, beside `config.kdl` | no |
| `<state>/tools/` | the `sin-tool-*` wrappers dm ships | yes, on a registry build |
| `<state>/sessions/<workspace>/` | one `.jsonl` log per session, and its `*.timeline.html` page | yes |
| `<state>/notes/<workspace>/` | one `.md` file per note the notes column lists, outside the pruner's walk | yes: the directory on every open of the column, a `.md` file on `ctrl+n` through the editor, `ctrl+e` opens the selected note in the editor, and a file goes on `ctrl+d` or when an editor empties it |
| `<state>/scratch/<workspace>/<session>/` | the probe files the tools write | yes |
| `<state>/mcp.log` | one line per MCP handshake and failure | yes |
| `<state>/mcp-auth.json` | the MCP OAuth credential and pending sign-ins, one entry per server, at mode 0600 | yes, on a login |
| `<cache>/sin/models.json` | the OpenRouter model catalog the picker and the window read | yes |
| `<cache>/sin/models-<hash>.json` | a custom provider's model catalog, keyed by the provider URL | yes |

A workspace directory under the sessions tree writes the workspace path with its separators as dashes: `/home/b/dm` becomes `--home-b-dm--`. The scratch tree spells a workspace the same way and for the same reason: two checkouts that open a session in the same second mint the same id, so the workspace key is what keeps their probe files apart. `dm sin --config` prints the model, route, window, turn, rounds, runtime, gate and dir rows, then the config, prompt, embedded, fold, catalog, key, agents, hooks, tools, shipped, state and scratch paths, each marked present or absent. It does not print `sin-mcp.json`, `themes`, `sessions` or `mcp.log`. A custom-provider run adds `provider <url>`, `route    unavailable with a custom provider`, a `window` row read from the custom catalog (or `unknown: the catalog names no size` before it is fetched), a `catalog` row naming that custom catalog file, and `provider key from` when a provider key is resolved. It never prints the key. Custom errors identify the custom provider by name; OpenRouter errors keep `openrouter`.

A scratch directory written under the old flat name, `<state>/scratch/<session>/`, is orphaned: the pruner walks the workspace-keyed shape and never sees it. Delete `<state>/scratch/*` by hand once.

sin reads the wrappers in this order, and the first `sin-tool-*` that names a tool wins: `SIN_TOOLS`, then `<config>/sin-tools/`, then `<state>/tools/`, then `PATH`. Your own wrapper therefore beats the shipped copy.

## The frame keys

`/keybindings` prints this list inside a session.

| key | what it does |
| --- | --- |
| `enter` | send the line, or run the command it names |
| `!` | the shell runs the rest of the line; the model reads it and its output, and it costs no turn |
| `esc` | cancel: drop the line, or abort the turn in flight |
| `ctrl+c` | quit, or abort the turn in flight |
| `shift+enter` | break the line |
| `up` / `down` | recall a sent line, newest first |
| `left` / `right` | move the caret |
| `ctrl+a` / `ctrl+e` | caret to the start or the end of the line |
| `ctrl+w` | delete the word before the caret |
| `ctrl+u` | clear the line |
| `pgup` / `pgdown` | scroll the conversation half a screen |
| `home` / `end` | jump to the top or the tail |
| `ctrl+end` | jump to the tail without losing your place first |
| `ctrl+g` | edit the line in `$EDITOR` |
| `alt+n` | open or close the notes column |
| `ctrl+v` | attach a clipboard image |
| `ctrl+x` | drop the attachments |
| `ctrl+t` | show or hide thinking |
| `ctrl+o` | expand or collapse tool output |
| `b` | in the timetable panel: open its browser page, or turn following on and off |
| `s` | in the timetable panel: stop the page |
| `/` | list the commands |
| `@` | list the workspace's files |

A paste longer than 512 characters lands as one placeholder painted `[pasted N characters]`, while `ctrl+v` still attaches a clipboard image. The line carries the whole block when you send it, `ctrl+g` opens the editor on the real text, and backspace removes a placeholder in one press.

A line that starts with `/` hands the keys to the command list: `up` / `down` move the selection, `tab` completes it, `enter` runs it. The caret inside an `@word` hands them to the file list.

The annotate mode owns the keys while it is open, at `/annotate`. It swallows every other key.

| key | what it does |
| --- | --- |
| `w` | extend the selection to the end of the next word |
| `b` | move the whole selection to the previous word |
| `h` / `l` | move the selection's far edge one rune left or right |
| `e` | extend the selection to the end of the word it ends in |
| `enter` | comment the selection, or keep the comment |
| `ctrl+d` | drop the comment over the selection, else the last one |
| `ctrl+s` | send the comments as one turn, and leave the mode |
| `esc` | drop a half-written comment, else leave the mode |

The notes column owns the keys while it is open. `alt+n` or `/notes` opens it from a closed frame, `esc` or `alt+n` closes it, and the rest of the keys edit the line, which is the filter: a typed `/notes` while the column is open is filter text and closes nothing. `up` / `down` move the selection, `enter` inserts the whole note and closes the column, and `ctrl+n` opens a fresh note in `$EDITOR`. `ctrl+d` removes the selected note's file with no confirmation and the notice names it; `ctrl+e` opens the selected note in `$EDITOR`, and a note emptied in the editor is removed. Both act on the row the filter selects, and `ctrl+e` refuses while a turn runs. `esc` also restores the held line and caret. Opening the column creates `<state>/notes/<workspace>/`; `ctrl+n` adds a `.md` file through the editor.

| key | what it does |
| --- | --- |
| `up` / `down` | move the selection |
| `enter` | insert the selected note into the line |
| `ctrl+n` | open a fresh note in `$EDITOR` |
| `ctrl+d` | delete the selected note's file |
| `ctrl+e` | open the selected note in `$EDITOR` |
| `esc` | close the column and restore the line |

## The slash commands

| command | what it does |
| --- | --- |
| `/new` | start a session, or open the named one |
| `/session` | switch to a session, or list them |
| `/system-prompt` | show the prompt every call sends |
| `/timeline` | show the session's timetable |
| `/keybindings` | show the keys the frame answers |
| `/fold` | fold the conversation into a summary |
| `/reload` | reload skills and clear the model catalog cache; a custom provider refetches its catalog now, OpenRouter fetches on the next `/model` |
| `/model` | switch the session's model; with a custom provider it reads the local `/v1/models` catalog |
| `/route` | show the hosts this model could route to |
| `/reroute` | read the host list again and pin what it ranks |
| `/route-floor` | set the context floor: `500k`, `1m`, `250000` or `off` |
| `/timebox` | set the timebox the model reads: `/timebox 20m` sets it, `/timebox off` and `/timebox 0` clear it, `/timebox` reports it |
| `/key` | switch the session's key |
| `/gate` | show or set the tool gate for this repository: `/gate` reports, `/gate on` and `/gate off` write the toggle |
| `/annotate` | annotate the last answer: open the mode over it |
| `/notes` | open or close the notes column |
| `/comment` | the alias that dispatches `/annotate` |
| `/sessions` | the plural alias that dispatches `/session` |

`/key` with no name opens a picker over the names the `keys` block holds: the line is the filter, `up` / `down` move, `enter` switches, `esc` closes, and the current row is marked `current`. `/key work` switches straight, and the notice names the key it landed on. With a custom provider, `/route`, `/reroute`, `/route-floor` and `/key` refuse with `is unavailable with a custom provider in this increment`. `/model` instead opens the local picker over `<provider-base>/models`; a keyless custom session may open it, selecting a row switches the session model, and the window comes from that catalog. A catalog fetch failure is one error notice and no list.

`/reload` walks the skill directories again, clears the session's held catalog rows, and clears the catalog cache file. That file is `<cache>/sin/models.json` for OpenRouter, or the provider-URL-keyed custom catalog file for a custom provider. For OpenRouter the cache is removed without calling the network, and the next `/model` fetches and caches the catalog again. For a custom provider `/reload` also refetches `<provider-base>/models` in the same command, so one `/reload` leaves the local catalog current; a failed refetch is one error notice and leaves no stale rows. An absent cache counts as cleared. If a catalog read is in flight, `/reload` keeps the rows and cache and tells the operator to retry `/reload`, so an old answer cannot restore stale state. The notice keeps the skill report and adds the catalog result or removal error.

`/annotate` opens a mode over the last assistant answer that has content, with its first word selected. An answer still streaming is not a target. A word is a run of letters, digits or underscore. A double click on a word of the last answer selects it and enters the mode when the mode is closed: one click does not, because focusing the pane sends one click too. While the mode is open, one click selects the word under the pointer. A click on an earlier answer changes nothing. The selection is a byte range in the answer's own text, so it survives a rewrap. A second `/annotate` while the mode is open is refused, and an empty comment is refused and stays in the line, and so is a comment on an empty selection.

`ctrl+s` sends every comment as one plain user line and leaves the mode. An empty list says there is nothing to send and stays in the mode, and a turn in flight refuses with the busy notice. One blank line sits between two entries and each line of a comment is indented two spaces:

```
Annotating your last answer:

1. "the quoted words"
  the comment
```

A quote folds a newline inside it to one space. A quote longer than 200 runes is cut and ends with `…`.

## The tool gate

The tool gate asks before every tool call. A call runs with no question only once that exact call is allowed forever. It is off by default and on per repository, and it lasts across sessions because the store holds both the toggle and the entries.

`/gate` reports the state as one notice, `/gate on` and `/gate off` write the toggle and report the same sentence the report would, and any other word is `gate wants on or off, got "bogus"`. The notice reads "gate off" when the gate is off, and "gate on, github.com/b/dm, 3 allowed" when it is on. The gate is on only for a repository, so the notice names one whenever it reports on. A toggle the store refused is one error notice, "gate: <the reason>". While the gate is on the header carries the gate count, and the header drops that field before it drops the name. A turn in flight refuses `/gate`, the way it refuses `/model` and `/key`, because the write touches the file the session hashed.

The identity is the git origin upstream of the workspace, normalized: the user and the scheme go, a trailing `.git` and a trailing slash go, the host is lowercased, and the path keeps its case. The gate resolves it when the session opens and again at every gated call, because `git remote set-url` in the workspace moves which store applies. An origin that moved refuses every stored entry, asks with a line of its own, and writes nothing for the rest of the session. A workspace with no origin has no identity, so `/gate on` refuses and nothing is stored.

A gated pane reports `kind=gate` on its OSC 7501 status frame while the gate is on, so dm paints its border amber and gives its sidebar row a flag badge; the frame is re-sent when the gate is toggled, so the mark follows `/gate on` and `/gate off` at once.

The store is `<config>/sin-allow/<name>.jsonl`. The first record is the toggle, `{"repo":"github.com/b/dm","gate":"on"}`, and every other record is one allowed call, `{"tool":"bash","args":{"command":"…"}}`. The arguments go down with no HTML escaping, so a command holding `&&` is stored as written, and an older file that escaped it still loads and grants the same call. The loader compares `repo` with the resolved identity byte for byte, so a name collision is a refusal. A store that does not load does not refuse the session: the gate asks for every call, and it refuses a write, the toggle included, so the file the operator can fix is never dropped.

The match is exact. The tool name must be equal and the canonical argument JSON must be equal byte for byte, with object keys sorted and no whitespace. Nothing else is normalized: no glob, no regexp, no prefix, no case folding, and `./a` and `a` are two calls. `dm sin --config` prints a row named `gate`: it reads "gate off", "gate on <repo>, <n> allowed", or "gate refused: <why>".

The question has the header `Gate` and reads `Allow <tool>?` on its first line, with one labelled line per argument under it:

```
Allow bash?
  command  mise run list-something
```

A string value prints raw and any other value prints its compact JSON. Only a newline, a carriage return and a tab fold to one space, so the call stays on one line; a run of spaces and a leading or trailing space print as written, and any other control character prints as `·`. The match still compares the canonical argument bytes. A call too long to print whole prints in part: a value is cut at 200 characters and ends with `… (20000 chars)`, a tool name too long to leave the argument block a readable size is cut the same way, and the block ends with `… 20031 bytes of arguments, shown in part`. The whole question is at most 7800 bytes, under the ask store's 8000-byte cap, and `Allow this exact call` stores the whole canonical arguments either way. The two options are `Allow once` (run it, write nothing) and `Allow this exact call` (run it and append it to this repository's allowlist). The gate decides on one line of the answer text, and it cannot tell who wrote that line: `dm ask answer` is a shell verb the model can run, the shell inherits `DM_SESSION`, and a process left behind can answer a later ask. The gate is only as strong as the uid boundary behind it. A typed answer is a no even when its text carries a label. Anything else refuses, and the model reads `gate: the operator did not allow this call`. A store that changed on disk, and an origin that moved, each add one line to the question.

The gate is a consent surface and not a boundary. The match on the call is exact on the tool name and the arguments with keys sorted. It does not stop a model that means to get its way: a model can write an argument that persuades you, the bash tool runs as your uid so the model can write the store from a tool call, and a destructive cloud call is stopped by the credential, not by the gate. The session hashes the store at start and re-checks it at every call, so a store that changed asks again with `The allowlist changed on disk since this session read it, so no stored entry is trusted.` and takes no further write. An origin that moved adds `The repository identity changed under this session, so no stored entry is trusted.` to the question and takes no write for the rest of the session.

## Steering a running turn

A turn holds the transcript while it runs. Three doors still reach it.

| line | what happens |
| --- | --- |
| plain `enter` | queues a steer; the model reads it after the tool batch it just finished, so it changes the work in flight |
| `alt+enter` | queues a follow-up; the model reads it when it asks for no more tools, so the turn runs one more call |
| `alt+up` | takes every queued line back into the line, oldest first, and empties the queue |

The queue paints above the line. A slash command that only reads (`/system-prompt`, `/timeline`, `/keybindings`, `/route`, `/annotate`) runs at once, because it asks for what the log already holds. Every other slash command refuses with `busy: finish or esc first`, and so does every `!` line, because the turn uses the same shell. `esc` aborts the turn and drops the line; `ctrl+c` does the same and quits when nothing runs. An abort is not a failure: the log gets one `abort` record and not a `fail` record, and the message it carries joins the conversation, so the model reads that the operator stopped the turn. A cancel nobody chose still writes `fail`.

## The run switches

Two switches shape a running turn rather than printing a report.

| switch | what it does |
| --- | --- |
| `--rounds N` | the round cap; at the cap sin asks Continue or Hand off |
| `--timebox D` | a Go duration like `20m`, `1h30m` or `30s`; the harness line on every model call names the timebox and how far the turn is from it |

The timebox is a report and not a gate: nothing stops the turn at the deadline, no question is asked, and the line never enters the log. Once the turn is past the box the line itself tells the model to stop and report; a session with no box never reads the word, so the preamble names no timebox. The same line carries a repeated-call clause: when the model makes a call the turn already made, the line names the tool, the round the first call was made in and how many times it has now been made, and the prompt tells the model not to make that call again. A poll is exempt: box_watch, a dm read, status, list or wait, and a planner status, next or check never take the clause, because asking again is what they are for. `/timebox` sets or reports it for one session, and it refuses while a turn runs, like every other writing command. Zero is no timebox, so `--timebox 0` and `/timebox 0` both leave the run without one. A box under a minute is allowed and reads in seconds, and a distance under a minute does too, so the line never says `0m left`. One second is the shortest box: a shorter value is refused, because the line spells whole seconds and would read it as `0s`.

## Headless reports

Each switch answers one report and exits. None of them calls the model.

| switch | what it prints | needs a key |
| --- | --- | --- |
| `--prompt` | the preamble, the context, the skills, the system prompt and the prompt `/fold` sends | no |
| `--stats` | the timetable of `-s`, or of the log this workspace wrote last | no |
| `--config` | the model, the route floor, the window, the caps, the directory and each path, present or absent | no |
| `--tools` | every registered tool, its exposure and its origin | no |
| `--skills` | every discovered skill, advertised, hidden or unlisted | no |
| `--mcp` | sin's MCP servers and their exposure | no |
| `--routes` | the host table for the current model: the pick, its prices, context, tok/s and latency | yes |
| `--mcp-call` | one server, one tool and its text | no |

`-p text` is the other headless door: one turn, the answer on stdout, and it needs a key. `dm sin --mcp-call chrome-devtools list_pages '{}'` takes three positionals: server, tool, JSON arguments.

`--mcp` redacts a value that is a `!command`, and prints a literal secret in `env` or `headers` in clear. Keep a literal key out of `sin-mcp.json`, or know that `--mcp` prints it.

## Tools and skills

The builtins are `ask`, `bash`, `box_watch`, `code`, `dm`, `edit`, `read`, `run`, `skill`, `tool_search` and `write`. A builtin name always beats an external wrapper of the same name. The binary also ships five `sin-tool-*` wrappers, `mem`, `plan`, `ved-edit`, `ved-insert` and `ved-sub`, which a registry build materializes into `<state>/tools`.

Discovery for wrappers is the order in the paths section above. Discovery for skills is this order, and the first claim on a name wins:

1. `<workspace>/.agents/skills`
2. `<workspace>/.pi/skills`
3. `~/.agents/skills`
4. `~/.pi/agent/skills`
5. the kit dm carries inside the binary, last

`skills-hide` marks a matching skill unlisted: it leaves the prompt, and the model can still load it by name when you name it. `disable-model-invocation: true` in a `SKILL.md` makes it hidden instead, and then no door of the model's reaches it. An embedded skill loads by name exactly like a disk skill, and its body names its kit path, `internal/provision/kit/<name>`.

## MCP servers

The list lives in `<config>/sin-mcp.json`, or wherever `mcp-config` or `SIN_MCP_CONFIG` points. It takes the shape every MCP client uses, so a block pasted from a client's README works unchanged. sin adds four keys: `exposure`, `toolExposure`, `timeout` and `description`.

A `command` selects stdio and a `url` selects streamable HTTP. A server that names both is refused, and so is one that names neither.

| exposure | what it means |
| --- | --- |
| `direct` | declared to the model on every request |
| `deferred` | not declared; `tool_search` loads it into a request |
| `codemode` | not declared; a `code` script calls it by name |
| `hidden` | registered and listed, and no door reaches it; `--mcp-call` refuses it |

A server that names no exposure gives its tools `codemode`. `toolExposure` sets one tool name or a pattern, and an exact name beats every pattern.

A server that signs in with OAuth carries an `oauth` object. OAuth is HTTP only, so `oauth` on a server with a `command` is refused. A server that sets both `oauth` and an `Authorization` header is refused too: one credential, two sources.

| key | value | what it means |
| --- | --- | --- |
| `clientId` | string | a pre-registered client id; absent means dynamic registration at login |
| `clientSecret` | string, maybe `${VAR}` or `!command` | resolved like an env value, and never printed |
| `callbackPort` | an integer from 1 to 65535 | the loopback callback port |
| `callbackUrl` | http on `localhost`, `127.0.0.1` or `[::1]`, no query and no fragment | the redirect URI registered for `clientId` |
| `scope` | space separated string | the default is the scope the server advertises |
| `clientName` | string | the `client_name` sent with a dynamic registration, default `sin` |
| `clientRegistration` | `auto` or `dcr`, default `auto` | how sin identifies itself without a `clientId` |
| `authServerMetadataUrl` | https, or http on loopback | the metadata document to read instead of discovery |

Registering with a Client ID Metadata Document is refused: sin publishes none, and a document URL works as a plain `clientId`. A `callbackUrl` and a `callbackPort` that name different ports are refused, a URL field that is not https is refused except on loopback, and a `callbackUrl` on another host is refused. `dm sin --mcp` prints the block as sources: the client row reads `dynamic` or the client id, the callback row reads the URL or the port, and a `!command` secret prints as its redaction marker. Any other secret prints in clear, like a literal `env` or header value, so a literal secret in that file reaches the report. The resolved secret never reaches the report.

Two verbs sign a server in and out.

| verb | what it does |
| --- | --- |
| `dm mcp login <server>` | discover, register or use the `clientId`, print the URL, open the browser, wait for the redirect, store the credential |
| `dm mcp logout <server>` | remove one server's stored credential, or say there was none |

A login takes `--timeout D`, five minutes by default, and `--no-browser`, which prints the URL and never opens one. The credential lives in `<state>/mcp-auth.json` at mode 0600, keyed by server name and URL. A store that does not parse is moved aside to `mcp-auth.json.corrupt-<UTC time>` by `dm mcp login <server>`, never deleted, and every other door refuses with the path named. A server with no `registration_endpoint` and no `clientId` is refused, and the refusal names the `clientId` key.

A signed-in server sends `Authorization: Bearer <token>`, read from the store on every request, so a login in another pane applies to the next call. A token within 60s of expiry is refreshed before the request; a 401 refreshes once and retries that request once. A second 401, or a refresh that cannot succeed, is one message: `mcp: server "<name>": needs sign-in: run dm mcp login <name>`. It means the server refused the credential: run the command it names, and the next call uses the new credential with nothing restarted. A 403 whose challenge names a `scope` names that scope and starts no sign-in. A redirect on an MCP POST is refused, so the bearer never follows one to another host.

`dm sin --mcp` adds an `auth` row: `signed in, expires in 2h`, `expired: run dm mcp login <server>`, or `signed out: run dm mcp login <server>`. Never a token, and never an expiry timestamp.

The access token and the refresh token reach no report, log line, span or error string, and a resolved `clientSecret` never reaches the report. The source of a `clientSecret` follows the file's rule: a `!command` prints as its redaction marker, any other value prints in clear.

## Where the code is

| file | what lives there |
| --- | --- |
| `internal/sin/config.go` | `parseSettings`, `setSetting` and the key resolution: the settings truth |
| `internal/sin/skills.go` | skill discovery and the hide list |
| `internal/sinview/view.go` | `commandTable`, `commandAliases` and the frame keys |
| `docs/guide/sin.md` | the prose page, which owns the detail this skill points at |
| `docs/internals/13-harnesses.md` | why sin is compiled into dm and provision is not |
| `internal/provision/kit` | the skills the binary carries, mirrored by `scripts/kit-copy.sh` |
