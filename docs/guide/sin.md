# sin

`dm sin` is dm's own chat loop over OpenRouter or a custom OpenAI-compatible provider. The pane holds the conversation, and the tools read, edit and run commands in the workspace. Read this page to start a session, to type at one, and to find the file behind each setting.

sin is dm's harness, so dm compiles it into the binary. It needs no install and no `dm provision` run. A dm update moves sin and its skills with the binary.

The loop reads a session log, calls a model and runs tools. The frame shows the conversation, the line you type into, and the queue a turn has not read yet.

## Start a session

```sh
dm sin                       # a fresh log for this workspace
dm sin -s refactor-api       # open that log, or continue it
dm sin --resume              # pick one of this workspace's logs first
dm sin -r                    # the same switch, short
dm sin --once                # print one frame and exit
dm sin -p 'what changed?'    # one turn, the answer on stdout
```

| switch | what it does |
| --- | --- |
| `-s name` | names the session log; without it a writing run starts a fresh one |
| `--resume` | opens this workspace's session picker before the frame, and opens no log until you choose |
| `-r` | short for `--resume` |
| `--once` | prints one frame and exits |
| `-p text` | sends one turn, streams the answer to stdout and exits |
| `--rounds N` | caps this turn at N rounds, so sin asks whether to carry on |
| `--timebox D` | reports the timebox to the model, a Go duration like `20m` or `1h30m` |

`dm sin -h` prints the same switches with the argument each takes. A session belongs to the directory it was opened in. The same name in two checkouts is two conversations.

A turn needs an OpenRouter key, and so does `--routes`, because the host table carries throughput. A frame on a terminal needs the same key. A piped `--once` frame and the other reports need none. sin reads the key from `OPENROUTER_API_KEY`, then from the `keys` block in `sin.kdl`, then from `sin-key`, then from pi's `~/.pi/agent/auth.json`. A value that starts with `!` runs as a shell command, and sin uses its output as the key.

A custom provider is selected by `provider-url` or `SIN_PROVIDER_URL`. Such a run needs no OpenRouter key and never resolves, falls back to or sends one. Its optional `provider-key` or `SIN_PROVIDER_KEY` uses the same literal or `!command` grammar. With no provider key, sin sends no `Authorization` header. A custom provider opens a keyless frame, `-p`, `--once` and the reports, and `--routes` refuses because routing is OpenRouter-only.

`--rounds` sets the round cap for this run. At the cap sin asks Continue or Hand off. Every other setting that decides a turn lives in the config, below.

`--timebox 20m` gives this run's turns a deadline in the model's own view. On every model call the harness appends one line to the request: the UTC time, how long the turn has run, the timebox and how far the turn is from it, and the round. When a tool call in the batch just run was a verbatim repeat inside this turn, the line also carries a clause: `repeated call: <tool> same verbatim call as round N (nth time this turn)`. It names the tool, the round the first call was made in and the count, and never the arguments. A poll is never named: a box watch, a dm read or status, a planner status, next or check asks its question again by design, so its repeat is the tool doing its job. The box and the distance read as whole minutes, and a remainder under a minute reads in seconds, so the line never says `0m left` a second before the deadline. A turn exactly on the deadline names the box alone. The model reads it as a report. It is not a gate and it is not an abort: nothing stops the turn at the deadline, no question is asked and no record is written. The line never enters the session log. The line itself carries the instruction to stop and report, and only once the turn is past the box: a session with no timebox never reads the word, so the preamble names no timebox at all.

A timebox under a minute is allowed and reads in seconds, so `--timebox 30s` is a box the model can see. One second is the shortest box: a shorter value is refused, because the line spells whole seconds and would read it as `0s`. Zero is no timebox: `--timebox 0` leaves the run without one.

## The frame keys

`/keybindings` prints this list inside a session. The footer never does.

| key | what it does |
| --- | --- |
| `enter` | send the line, or run the command it names |
| `!` | the shell runs the rest of the line. The model reads the line and its output, and it costs no turn |
| `esc` | cancel: drop the line, or abort the turn in flight |
| `ctrl+c` | quit, or abort the turn in flight |
| `shift+enter` | break the line |
| `up` / `down` | recall a sent line, newest first |
| `left` / `right` | move the cursor |
| `ctrl+a` / `ctrl+e` | cursor to the start or the end of the line |
| `ctrl+w` | delete the word before the cursor |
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

The command list owns the keys while the line starts with `/`.

| key | what it does |
| --- | --- |
| `up` / `down` | move the selection |
| `tab` | complete the highlighted command |
| `enter` | run the highlighted command |

The file list owns the keys while the cursor sits in an `@word`. The picker section below carries them.

The session picker owns the keys at `/session` and at `--resume`. It lists the logs that hold a turn, so a log opened and closed without one gets no row.

| key | what it does |
| --- | --- |
| `enter` | open the session |
| `ctrl+d` | delete its log |
| `esc` | close the list, or quit the start-up picker |

The annotate mode owns the keys while it is open, and swallows every other key. The annotate mode section below carries them.

The notes column owns the keys while it is open. `alt+n` or `/notes` opens it from a closed frame, `esc` and `alt+n` close it, and every other key edits the line, which is the column's filter.

| key | what it does |
| --- | --- |
| `up` / `down` | move the selection |
| `enter` | insert the selected note into the line |
| `ctrl+n` | open a fresh note in `$EDITOR` |
| `esc` | close the column and restore the line |

## The commands

| command | what it does |
| --- | --- |
| `/new [name]` | start a session, or open the named one |
| `/session [name]` | switch to a session, or list them |
| `/system-prompt` | show the prompt every call sends |
| `/timeline` | show the session's timetable |
| `/keybindings` | show the keys the frame answers |
| `/fold` | fold the conversation into a summary |
| `/reload` | reload skills and clear the model catalog cache; a custom provider refetches its catalog now, OpenRouter fetches on the next `/model` |
| `/model` | switch the session's model; with a custom provider it reads the local `/v1/models` catalog |
| `/route` | show the hosts this model could route to; unavailable with a custom provider |
| `/reroute` | read the host list again and pin what it ranks |
| `/route-floor` | set the context floor: `500k`, `1m`, `250000` or `off` |
| `/timebox [D\|off]` | set the timebox the model reads: `20m`, `1h30m`, `30s` or `off`; with no argument it reports the current one, and `/timebox 0` clears it |
| `/key [name]` | switch the session's key; with no name it opens a picker over the names the block holds, and `/key work` switches straight |
| `/gate [on\|off]` | show or set the tool gate for this repository |
| `/annotate` | annotate the last answer; `/comment` is the alias |
| `/notes` | open or close the notes column |

`/sessions` is the plural that dispatches `/session`. `/comment` dispatches `/annotate`.

With a custom provider, `/route`, `/reroute`, `/route-floor` and `/key` each refuse with `is unavailable with a custom provider in this increment` rather than contacting OpenRouter or using OpenRouter-only semantics. `/model` opens the local picker: sin fetches the OpenAI-compatible catalog at `<provider-base>/models` (for example `http://127.0.0.1:9931/v1/models`), one row per model. A keyless custom session may open it; the catalog request carries `Authorization: Bearer <provider-key>` only when `provider-key` is set, and never the OpenRouter key. Both the chat client and the catalog fetch strip `Authorization` on a redirect that changes scheme, host or port. A llama-server row takes `id` from the row, its window from top-level `context_length` when present, else from `meta.n_ctx` (the served per-slot window, for example 16384), and its name falls back to the id. A llama-server in router mode reports `context_length` as the model's trained window and `meta.n_ctx` as the served slot, so the top-level value wins there and the window reads larger than the slot the server will actually serve. Selecting a row switches the session's model, and the window in the header, the meter and `--config` comes from that catalog. The picker writes nothing, so `sin.kdl` stays yours. A fetch failure is one error notice and no list.

`/reload` walks the skill directories again and clears the catalog rows this session holds. The cache file is `<cache>/sin/models.json` for OpenRouter, and a separate file keyed by the provider URL for a custom provider, so a custom catalog never overwrites the OpenRouter one. For OpenRouter it removes the cache without calling the network, so the next `/model` fetches the catalog and writes the cache again. For a custom provider it clears the rows and cache and refetches `<provider-base>/models` in the same command, reading the local server off the key path, so one `/reload` leaves the custom catalog current without a second `/model`; a failed refetch is one error notice and leaves no stale rows. An absent cache counts as cleared. If a catalog read is still in flight, `/reload` keeps the rows and cache and asks you to retry `/reload`, so an old answer cannot restore stale state. The notice reports the skill reload and either the catalog result or the removal error.

`/timeline` builds the timetable from the log and puts it over the transcript. Inside that panel `b` writes the same table to a page beside the log and opens it in the browser. The page opens held still, so you can read an expanded row. Press `b` again to follow the running turn, then reload the tab once. Press `s` to stop the page from either live state. `pgup` and `pgdown` scroll, and any other key closes the panel.

## The tool gate

The tool gate asks before every tool call. A call runs without a question only once the operator has allowed that exact call forever. The gate is off by default and turned on per repository, so an ordinary code repository keeps its silence.

It sits on `callTool`, the one path every door shares, so the model's own call, a script's `tools.<name>` and an MCP tool all pass it, and no tool is exempt. It covers tool calls and nothing else: a repository's lifecycle hook runs as a command and not as a tool call, so the gate never sees it. The Lifecycle hooks section below says what that means.

`/gate` reports the gate for this repository and `/gate on` or `/gate off` writes the toggle. A turn in flight refuses the command, the way it refuses `/model` and `/key`, because the write touches the file the session hashed. A third word is refused: `gate wants on or off, got "bogus"`. While the gate is on, the header carries one more field after the model, `gate 2` for two allowed calls, and the field is whole or absent: a narrow pane drops it before the name. The notice reads `gate off`, or `gate on, github.com/b/dm, 3 allowed` for a repository with three allowed calls. The gate is on only for a repository, so the notice names one whenever it reports on. A toggle the store refused is one error notice, `gate: <the reason>`.

The identity is the repository's git origin upstream: `remote.origin.url`, normalized. The user and the scheme go, a trailing `.git` and a trailing slash go, and the host is lowercased. The path keeps its case. `git@github.com:b/dm.git` and `https://github.com/b/dm` are therefore one repository and one allowlist, and a second clone inherits it. The gate resolves the identity when the session opens and again at every gated call, because `git remote set-url` inside the workspace moves which store applies. An origin that moved under the session refuses every stored entry, asks again with a line of its own, and writes nothing for the rest of the session. A workspace with no origin has no identity, so `/gate on` gives one error notice, `gate: no git origin upstream: the gate is keyed by the repository's origin`, and nothing is stored.

`/gate off` writes the toggle and keeps every entry, and a repository left off keeps its entries for the next time you turn it on. A store that did not load refuses the toggle, and so does an origin that moved: the toggle reads the file again and writes nothing rather than dropping the records it could not parse.

### The mark in dm

A gated pane is marked in dm, so you can see which pane will ask before it does. sin reports `kind=gate` on its OSC 7501 status frame while the gate is on, and dm paints that pane's border amber and gives its sidebar row a flag badge. `kind=` is absent while the gate is off, so an ungated pane looks as it always did. [Status](status.md) describes the field and the mark.

The frame is re-sent when the gate changes and at start, so the mark follows `/gate on` and `/gate off` at once and not at the next turn boundary. A turn's own status frame carries the same kind, so a later `working`, `blocked`, `done` or `error` never clears the mark.

### The store

One JSONL file per repository, beside `sin.kdl`: `<config>/sin-allow/<name>.jsonl`. The name is the first 16 hex characters of the sha256 of the normalized upstream. The first record is the toggle, and every other record is one allowed call:

```jsonl
{"repo":"github.com/b/dm","gate":"on"}
{"tool":"bash","args":{"command":"mise run list-something"}}
```

The toggle carries `repo` verbatim and the loader compares it with the resolved identity byte for byte, so a name collision is a refusal and never a shared allowlist. An allow record carries the tool name and the argument object itself, not a string holding JSON, and the arguments are written with no HTML escaping, so a command holding `&&` is stored as written. The `gate` value is `on` or `off`, and an absent toggle is off. A line that parses as neither record refuses the whole store.

A store that does not load does not refuse the session. The gate asks for every call, writes nothing, and the `gate` row of `dm sin --config` reads `gate refused: <why>`. While the gate is on, the row reads `gate on <repo>, <n> allowed`.

### The match

The match is exact. The tool name must be equal, and the argument JSON must equal the stored entry byte for byte after one canonicalization: the object's keys are sorted and the whitespace is gone, and nothing else is touched. Numbers keep the value they were written with, `"true"` and `true` stay two values, `./a` and `a` stay two commands, and the whitespace inside a shell string is significant. There is no glob, no regexp, no prefix and no case folding. `{"a":1,"b":2}` and `{ "b": 2, "a": 1 }` are one call and one entry.

### The question

The gate asks through the same question float as the round cap, with the header `Gate`:

```
Allow bash?
  command  mise run list-something
```

| option | what it does |
| --- | --- |
| `Allow once` | run this call now, ask again next time, write nothing |
| `Allow this exact call` | run it and append it to this repository's allowlist |

The question shows one labelled line per argument, in the order the match sorts the keys. Only a newline, a carriage return and a tab fold to one space, which keeps the call on one line: a run of spaces, and a leading or trailing space, print as the model wrote them, and any other control character prints as `·`. That is display only: the match still compares the tool name and the canonical argument bytes. A call too long to print whole prints in part: a value is cut at 200 characters and ends with `… (20000 chars)`, a tool name too long to leave the argument block a readable size is cut the same way, and the block ends with `… 20031 bytes of arguments, shown in part`. The whole question is at most 7800 bytes, under the ask store's 8000-byte cap, and `Allow this exact call` stores the whole canonical arguments either way. A store that changed on disk adds one line, `The allowlist changed on disk since this session read it, so no stored entry is trusted.`, and an origin that moved under the session adds another, `The repository identity changed under this session, so no stored entry is trusted.` Anything else is a no: a decline, a timeout, a typed answer and a failed ask all refuse, and the model reads `gate: the operator did not allow this call`. The gate waits five minutes for an answer. A session with no asker refuses every call rather than running one unattended.

### What it protects, and what it does not

It protects against the model composing a destructive command at runtime: `tofu apply -auto-approve`, `kubectl delete --force`, `helm uninstall`. No list of patterns over a command string holds that line, because the model writes the string. The gate decides on one line of the answer text, and it cannot tell who wrote that line: `dm ask answer` is a shell verb the model can run, the shell inherits `DM_SESSION`, and a process left behind can answer a later ask, so the gate is only as strong as the uid boundary behind it. The match on the call is exact, on the tool name and the arguments with their keys sorted, and no value is normalized.

That is the whole promise. The gate is a consent surface and not a boundary, and it does not stop a model that means to get its way. A model can write an argument that reads as persuasive to you, and the gate puts that argument in front of you with no opinion about it. The bash tool runs as your uid, so the model can write the store from a tool call. The session hashes the store when it builds the gate and re-checks the hash at every call, so a store that changed under the session trusts no entry, takes no write for the rest of the session, and asks again with the note above. That is detection. A store the model writes and never uses to allow a call is not caught. Closing it needs a separate uid for the agent, which is a different decision.

It does not make a destructive cloud call fail either. The credential the command holds is what makes the call a refusal, and that is your IAM policy, not sin. The two work together: the gate asks you, the credential can still say no.

## The file picker

A typed `@` opens the workspace's files, ranked by the word after it. The tree is read once per workspace and kept, so a second `@` costs nothing. A very large workspace keeps the head of the list and says it was cut.

| key | what it does |
| --- | --- |
| `up` / `down` | move the selection |
| `tab` | complete the highlighted path |
| `enter` | complete the highlighted path, then a space |
| `esc` | close the list and leave the line as it is |

A mention is a run of non-space characters whose first character is `@`. The run ends at the next space. Punctuation after a path therefore rides on the token, and that token names no file. End a clause after the mention, or put the punctuation after a space.

A sent line carries the content of every file its mentions name. The line itself arrives as typed, mention and all. Each file arrives beside it as its own part.

| bound | value |
| --- | --- |
| one file | 64 KB |
| one turn | 256 KB |

Files are taken in the order you named them, so a late file may find the turn's budget spent. A part a bound cut carries a line naming the file's real size. A missing file, a directory and a binary file each attach nothing: the token stays a plain word, and the turn's report says why. A relative path is resolved against the workspace. An absolute path is refused unless it sits under the session's scratch directory.

The log keeps paths and not bytes, so each request re-reads the files. An edit after a turn changes what the model reads on the next round.

`ctrl+v` attaches a clipboard image that the same turn carries. `SIN_IMAGE_DIR` moves where the image lands on disk.

A paste longer than 512 characters lands as one placeholder painted `[pasted N characters]`, so the frame stays cheap. The line carries the whole block when you send it, `ctrl+g` opens the editor on the real text, and backspace removes a placeholder in one press.

## The notes column

The notes column is a side panel of your own note files, for a snippet you want to paste into a line without leaving the frame. `alt+n` or `/notes` opens it from a closed frame, and `alt+n` or `esc` closes it. While the column is open the line is its filter, so a typed `/notes` becomes filter text and closes nothing. The notes live in `<state>/notes/<workspace>/`, beside the sessions tree and outside the pruner's walk, so a note is never state to delete.

The rows are filtered by note title, and the title is the first non-empty line of the file, cut at 80 runes. `up` and `down` move the selection, and `enter` inserts the whole note into the line and closes the column. The note is read from disk at that moment, so an edit made since the column opened is what lands. A note over 512 characters folds to one `[pasted N characters]` placeholder, the same way a bracketed paste of that size does.

`ctrl+n` opens a fresh note in `$EDITOR`. The file is named from the clock, `20261224-125301.md`, and the editor creates it. A note left empty is removed with the notice `note empty: removed` and joins no row, and a note with text joins the list with the selection on it. A turn in flight refuses `ctrl+n` with the busy notice.

`ctrl+d` removes the selected note's file with no confirmation, and the notice names it: `deleted <title>`. `ctrl+e` opens the selected note in `$EDITOR`; a note emptied there is removed with the same `note empty: removed` notice. Both keys act on the row the filter selects, and a turn in flight refuses `ctrl+e` with the busy notice.

`esc` closes the column and puts the line back the way it was before the column opened, caret and all. The column is a third of the frame, from 20 cells to 36, and the conversation is clipped to what is left rather than re-wrapped. A frame under 60 columns refuses with one notice, `notes: the frame is under 60 columns`, and opens nothing. A turn in flight answers `/notes` at once, because the column is a read and queues nothing.

## The annotate mode

`/annotate` opens a mode over the last answer and selects its first word. The target is the last assistant answer in the log whose content is not blank. An answer still streaming is not a target, so annotate it once it settles. An earlier answer is out of reach. A second `/annotate` while the mode is open is refused, and so is one with no answer to annotate.

A word is a run of letters, digits or underscore, so punctuation and spaces break one. The selection is a byte range in the answer's own text, so it survives a rewrap at another width. The mode only reads, so it opens while a turn runs.

A double click on a word of the last answer selects that word, and opens the mode on it when the mode is closed. One click does nothing, because focusing the pane sends one click too. A double click on an earlier answer changes nothing. While the mode is open, one click on a word of the answer selects it.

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

The mode swallows every other key, so a stray rune never lands in the line.

`enter` opens a comment on the selection, and the line edits as it always does. `enter` again keeps it. An empty comment is refused and stays in the line, and so is a comment on an empty selection. `esc` drops the half-written comment and keeps the selection. A second `esc` leaves the mode and drops the comments with it. `ctrl+d` drops the comment whose range covers the selection, and drops the last one when none covers it. An empty list says nothing. A session switch leaves the mode too, because the answer it names belongs to the log you left.

The strip above the line shows the annotation count and the keys while you select. While you write, it quotes the selection and names the keys that keep or drop it. The selection paints as a full accent band with the rail ground as its ink, so it reads at every width and no role colour sits on the band.

`ctrl+s` sends every comment as one user turn and leaves the mode. An empty list says there is nothing to send and stays in the mode. A turn in flight refuses with the busy notice and sends nothing.

```
Annotating your last answer:

1. "the quoted words"
  the comment
```

One blank line sits between two entries. A quote is the selected bytes, with a newline in it written as one space. A quote longer than 200 runes is cut and ends with `…`. The comment sits on the line below, indented two spaces, and every line of it carries the same indent.

## Steering a turn

A turn holds the transcript while it runs. You still have three doors into it.

| line | what happens |
| --- | --- |
| plain `enter` | queues a steer. The model reads it after the tool batch it just finished, so it changes the work in flight |
| `alt+enter` | queues a follow-up. The model reads it when it asks for no more tools, so the turn runs one more call |
| `alt+up` | takes every queued line back into the line, oldest first, and empties the queue |

The queue paints above the line, so you see what the turn has not read yet. A slash command that only reads runs at once, because it asks the log for what the log already holds. Every other command line refuses with `busy: finish or esc first`. So does every `!` line, because the turn uses the same shell.

`esc` aborts the turn in flight and drops the line. `ctrl+c` does the same, and quits when nothing runs.

An abort is not a failure. The turn writes one `abort` record instead of a `fail` record, and the message it carries joins the conversation, so the model reads that a person at the keyboard stopped the turn. Without that line a turn cut off mid-batch reads to the model as the environment taking its work away, and it tries to explain a crash that never happened. A cancel nobody chose, such as the screen closing or a dead host, still fails the turn and writes a `fail` record, and the model reads no abort line for it.

## Lifecycle hooks

A repository keeps its own commands for sin to run at a fixed event, in `<workspace>/.sin-hooks.kdl`. The file sits in the repository, so the hooks belong to that repository and not to the session. sin reads it again at every turn, so an edit lands on the next turn without a restart. A repository with no hook file runs as it did before there were hooks.

A hook command does not pass through the tool gate. The gate sits on the tool call, and a hook is not a tool call: the command runs as you, with no question asked, no allowlist entry and no `kind=gate` mark on the pane. The file lives in the working tree, so a repository you cloned can carry one, and it is read with no confirmation the first time you run sin there. Read `.sin-hooks.kdl` before you run sin in a repository you do not trust. The gate still covers every tool call, which is what the word "tool" means throughout this page.

The file takes one node per event, and each event holds a block of `run` lines. One `run` carries one command string, and several run one at a time in file order:

```kdl
turn.complete {
  run "mise run lint"
}
```

`turn.complete` is the one event sin knows. It fires when the model asks for no tools and nothing is queued, after the steer and the follow-up drains have taken what you typed. A hook that exits 0 only reports: sin writes one record, paints one line and the turn ends. A hook that exits non-zero puts its output in front of the model as one more user line and buys one more call, so the model sees what its work failed on.

```
The repository hook turn.complete failed: "mise run lint" exited with code 1.
Fix the failure, then finish the turn.

output:
<the command's output, or (no output)>
```

The feedback round happens at most once in a turn. A hook that fails again after it writes its record and its line and the turn ends there, so a hook that fails every time cannot hold a turn open. A failing hook also stops the list for that pass: the feedback names one command, and the pass after the fix starts again from the top.

One command is bounded at two minutes. A hook that outlives that bound fails as the hook's failure and not the turn's: the record ends with `error: hook timed out after 2m0s`, and the turn takes the feedback round the same way it takes a non-zero exit. `esc` while a hook runs is your stop and not a failure, so the turn writes its `abort` record and no `fail` record.

One command puts at most 4000 bytes into the record and the feedback. A longer output is cut with `... N bytes clipped ...` counted inside the cap, keeping the head and the tail, so neither the log nor the model reads a clipped output as a whole one.

A broken file is refused at its line and fails the turn rather than the session, so the file is the thing to go and fix:

| mistake | the line sin prints |
| --- | --- |
| an unknown event | `unknown hook "tool.before": this sin knows turn.complete` |
| the event set twice | `turn.complete is set twice` |
| `run` with no value, a bare number, an empty string or two values | `run wants one non-empty command string` |
| an event with no block | `turn.complete wants a block of run commands` |
| a child of the block that is not `run` | `turn.complete takes run, got "exec"` |
| a token where sin wanted a hook name | `expected a hook name, got "x"` |
| a token where the block wanted `run` | `expected run, got "x"` |
| an unclosed block | `turn.complete block is not closed` |

Each sentence carries the file and the line first, the way a refused `sin.kdl` does: `<workspace>/.sin-hooks.kdl: line 1: unknown hook "tool.before": this sin knows turn.complete`.

The frame paints the hook as one dim line naming the command, `⚙ turn.complete mise run lint`, and hangs the command's output under it indented two spaces. A hook that failed takes the same quiet ink and adds no error mark, because its own output says what it did. While a hook runs the pane's state reads `hook: <the command>`. A piped run prints one stderr line in place of the frame row, `⚙ ` then the step text clipped to 160 characters: `⚙ turn.complete: mise run lint` when it passed, `⚙ turn.complete failed (exit 1): mise run lint` when it did not. `dm sin --config` prints a `hooks` row naming the file and whether it exists, present or absent.

## Headless reports

Each switch answers one report and exits. None of them calls the model. Only `--routes` and `-p` need an OpenRouter key. `--routes` refuses for a custom provider; `-p` runs keyless when the custom provider has no provider key.

| switch | what it prints | one command |
| --- | --- | --- |
| `--prompt` | the preamble, the context, the skills, the system prompt and the prompt `/fold` sends | `dm sin --prompt` |
| `--stats` | the timetable of `-s`, or of the log this workspace wrote last | `dm sin --stats -s 20261211-103846` |
| `--config` | the model, the window, the caps, the directory and each path, present or absent | `dm sin --config` |
| `--tools` | every registered tool, its exposure and its origin | `dm sin --tools` |
| `--skills` | every discovered skill, advertised, hidden or unlisted | `dm sin --skills` |
| `--mcp` | sin's MCP servers and their exposure, with each `!command` value redacted | `dm sin --mcp` |
| `--routes` | the host table for the current model: the pick, its prices, context, tok/s and latency | `dm sin --routes` |
| `--mcp-call` | one server, one tool and its text, with no model and no key | `dm sin --mcp-call chrome-devtools list_pages '{}'` |

A refused settings file answers no report, not even the one that only prints. sin prints the file and the line on stderr, and exits non-zero.

## The config

sin keeps no directory of its own. Its settings are sin-named files in dm's config directory, so one place holds them whatever harness reads them.

The `sin-docs` skill carries the same settings in the form an agent reads. dm compiles it into the binary with the kit, so it needs no install. An agent loads it to answer how to change sin.

`sin.kdl` takes one node per line, in the KDL shape dm's own `config.kdl` uses. A node sin does not know is refused with its line. So is a node set twice, and so is a value of the wrong type.

| node | values | what it changes |
| --- | --- | --- |
| `model` | a model id | the model every call sends; the default is `deepseek/deepseek-v4.1-flash-1017` |
| `provider-url` | a quoted `http` or `https` API base with a host and no query or fragment | use a custom OpenAI-compatible provider; unset keeps OpenRouter |
| `provider-key` | a quoted secret or `!command` | optional bearer credential for the custom provider; never falls back to the OpenRouter key |
| `turn-limit` | an integer of at least 0 | the tokens one turn may spend; unset is no cap |
| `rounds` | an integer of at least 1 | the rounds before sin asks whether to carry on; unset is no cap |
| `state-days-kept` | an integer of 1 to 36500 | how many days a session log or a scratch directory may sit before sin removes it; unset is 30 |
| `route-context` | `500k`, `1m`, `250000` or `off` | the context window a routed host must hold |
| `runtime` | `python3`, `python`, `lua`, `node`, `deno` or `auto` | the interpreter the run tool drives |
| `mcp-config` | a path | the MCP file this run reads |
| `skills-hide` | one or more patterns | the skills sin leaves out of the advertisement, by name or glob |
| `keys` | a block of `name "value"` children | the named OpenRouter keys sin can run on |
| `default-key` | a name from the `keys` block | the entry a session starts on; unset is the first entry in file order |

`budget` is refused with a line of its own. sin warns on the model's window instead of summarising on a budget.

A llama-server on this machine uses an OpenAI-compatible base ending in `/v1`. sin appends `/chat/completions` for chat:

```kdl
model "hackoffice/Qwen4-Uncensored:IQ2_XXS"
provider-url "http://127.0.0.1:9931/v1"
```

That run needs no `provider-key` and sends no `Authorization` header. Add `provider-key "!op read op://local/llama/key"` only when the server requires bearer authentication. A bad `provider-url` is refused at its own line: the scheme must be `http` or `https`, the host must exist, and a query, fragment or user information is refused.

`state-days-kept` is the one setting that deletes anything. A prune starts in the background at every sin start, at most once a day, and removes by modification time alone: a session log nobody opened inside the window goes whole, because opening a log touches it, so the window counts from the last time a run opened it, the timeline page beside it goes with it, the workspace directory goes once it holds no log and everything left inside it is older than the window, so a page younger than the window holds its directory, and a timeline page with no log beside it goes on its own age, and a scratch directory old enough goes with everything under it. The log this run opened is never touched, and neither is its scratch directory or, on `--resume`, any log in the workspace the picker is offering. A symlink is never followed, never written through and never removed, and the target it names is never touched; a directory holding one is left alone. The touch is at open and not a heartbeat: a pane left idle longer than the window after it opened still ages out. There is no trash. Zero is refused at its line, and so is a window past 36500 days: sin keeps state for at least one day, and a window that wide would wrap the arithmetic and delete everything.

Every setting that can move for one run has an environment override. The environment wins over the file.

| variable | what it sets |
| --- | --- |
| `SIN_MODEL` | the model |
| `SIN_PROVIDER_URL` | a custom OpenAI-compatible API base for one run; empty keeps the file's setting |
| `SIN_PROVIDER_KEY` | the optional custom-provider key for one run, using the same secret grammar |
| `SIN_TURN_LIMIT` | the turn's token cap |
| `SIN_ROUNDS` | the round cap; below 1 is refused |
| `SIN_ROUTE_CONTEXT` | the context floor, in the same grammar as `route-context` |
| `SIN_RUNTIME` | the interpreter |
| `SIN_PROMPT` | a prompt file that replaces the embedded prompt and `sin-system.md` |
| `SIN_TOOLS` | directories of `sin-tool-*` wrappers, read before the config directory |
| `SIN_MCP_CONFIG` | the MCP file, ahead of `mcp-config` |
| `SIN_OTEL_ENDPOINT` | the collector that receives sin's spans |
| `SIN_IMAGE_DIR` | where a pasted image lands |
| `SIN_BOX` | set it to `0` and sin posts nothing to the message log |
| `SIN_BUDGET` | dead: sin prints one line saying it is not read |

The frame re-reads `rounds` and `SIN_ROUNDS` at the start of each turn, so a raised allowance lands without a restart. A file that breaks mid-session keeps the last good values and warns once.

## The keys

A `keys` block holds one child per name, each with one value: a literal key, or a `!command` whose output is the key. The lines inside the block are key names and not nodes, so a name is free to be any word.

```kdl
keys {
  work "sk-or-v1-aaa"
  personal "!op read op://b/openrouter/key"
}
default-key "work"
```

`default-key` names the entry a session starts on. With no `default-key` the first entry in file order is the one, so a block is a list you read top down. A `default-key` that names no entry of the block is refused at its own line, whichever side of the block it sits on.

For a custom provider the separate order is `SIN_PROVIDER_KEY`, then `provider-key` in `sin.kdl`. A set `SIN_PROVIDER_KEY` wins over the file even when its value is empty, and an empty value means no `Authorization` header. The OpenRouter key is never consulted, resolved or sent to a custom provider. For OpenRouter the order is unchanged: `OPENROUTER_API_KEY` first, then the `keys` block, then `sin-key`, then pi's `~/.pi/agent/auth.json`. The environment still wins at startup. A block that parses is not read at all when the environment answers, and a broken `!command` in one entry refuses only that entry, so a session on another entry runs and can switch to the broken one later. A block that does not parse refuses the file whichever door holds a key. `sin-key` stays the single unnamed file, and the named keys live in `sin.kdl`.

`/key` opens a picker over the names the block holds and switches the session to the row you pick. `/key work` switches straight. The switch lasts the session: nothing writes `sin.kdl`, so the file stays yours. An unknown name is one notice naming the keys the block does hold: `no key named "home"; keys: work, personal`.

## The files

The config directory is `$XDG_CONFIG_HOME/dm`, or `$HOME/.config/dm` when `XDG_CONFIG_HOME` is unset. The state directory is `$XDG_STATE_HOME/sin`, or `$HOME/.local/state/sin`. The cache directory is `$XDG_CACHE_HOME/sin`, or `$HOME/.cache/sin`.

| path | what it holds |
| --- | --- |
| `sin.kdl` | the settings |
| `sin-mcp.json` | the MCP server list, in the shape every MCP client uses |
| `sin-system.md` | the prompt that replaces the embedded one |
| `sin-key` | the OpenRouter key, or a `!command` that prints it |
| `sin-tools/` | your own `sin-tool-*` wrappers; sin reads this and never writes it |
| `sin-allow/<name>.jsonl` | one repository's tool gate: the toggle, then one line per allowed call, named by the sha256 head of the normalized origin upstream |
| `<workspace>/.sin-hooks.kdl` | one repository's lifecycle hooks: one node per event, with a block of `run` commands |
| `<state>/tools` | the wrappers dm ships, written by a registry build |
| `<state>/sessions/<workspace>/` | one `.jsonl` log per session, and the timeline page beside it |
| `<state>/notes/<workspace>/` | one `.md` file per note the notes column lists, kept outside the pruner's walk |
| `<state>/scratch/<workspace>/<session>/` | the probe files the tools write, keyed by workspace and then by session |
| `<state>/mcp-auth.json` | the MCP OAuth credential and pending sign-ins, one entry per server, at mode 0600 |
| `<cache>/sin/models.json` | the OpenRouter model catalog, which the model picker reads |
| `<cache>/sin/models-<hash>.json` | a custom provider's catalog, keyed by the provider URL |

A workspace directory under the sessions tree writes the workspace path with its separators as dashes. The scratch tree spells a workspace the same way and for the same reason: two checkouts that open a session in the same second mint the same id, so the workspace key is what keeps their probe files apart. `dm sin --config` prints six of these rows and whether each exists: `sin.kdl`, `sin-system.md`, `sin-key`, `sin-tools/`, `<state>/tools` and the catalog. It adds the agents file, the hooks file of the workspace, the state directory, the scratch root, the directory, the embedded prompt and the fold prompt. It does not print `sin-mcp.json`, the themes, the sessions tree or `mcp.log`. A run that took its key from the `keys` block adds a `key from` row reading `<config>/sin.kdl (keys:work)`. That row already answered for `sin-key` and for pi's store, so no row changed; only this value can. A custom-provider run adds a `provider <url>` row, a `route` row reading `unavailable with a custom provider`, a `window` row read from the custom catalog (or `unknown: the catalog names no size` before it is fetched), a `catalog` row naming that custom catalog file, and a `provider key from` row when a provider key is resolved. It does not print the key. Custom-provider errors read `custom provider <status>: ...` or `custom provider: ...`. The `gate` row names the tool gate: `gate off`, `gate on <repo>, <n> allowed`, or `gate refused: <why>`. It is not one of the six, because it reports a state and not whether a path exists.

A scratch directory written under the old flat name, `<state>/scratch/<session>/`, is orphaned: the pruner walks the workspace-keyed shape and never sees it. Delete `<state>/scratch/*` by hand once.

The registry reads every wrapper it finds, in this order: `SIN_TOOLS`, then `sin-tools/`, then `<state>/tools`, then `PATH`. Your own wrapper therefore wins over the shipped copy. The shipped copy needs no install.

## The MCP pool

sin reaches MCP servers through one host per dm session. The host holds one connection per enabled server on one unix socket. Every sin pane in the session asks the host instead of starting its own copy. Four servers over twelve panes therefore cost four processes.

A pane starts the host in the background through `dm mcp ensure`. A host that does not answer is not an error: the pane dials the server itself for that call. A broken pool therefore costs one call and never the session. `dm mcp status -s main` reads the socket and each server's tool count.

`sin-mcp.json` takes the shape every MCP client uses, so a block pasted from a client's README works unchanged. sin adds four keys: `exposure`, `toolExposure`, `timeout` and `description`. A `command` selects stdio and a `url` selects streamable HTTP. A server that names both is refused.

`dm sin --mcp` redacts an `env` or header value that starts with `!`, and prints any other value in clear. A literal secret in that file therefore reaches the report.

A server that signs in with OAuth carries an `oauth` object. OAuth is HTTP only, so an `oauth` on a server with a `command` is refused. A server that sets both `oauth` and an `Authorization` header is refused as well: that is one credential from two sources, and the file keeps one.

| key | value | what it means |
| --- | --- | --- |
| `clientId` | string | a pre-registered client id; absent means dynamic registration at login |
| `clientSecret` | string, maybe `${VAR}` or `!command` | the pre-registered secret, resolved the way an `env` or header value is, and never printed |
| `callbackPort` | integer 1 to 65535 | the loopback callback port |
| `callbackUrl` | http URL on `localhost`, `127.0.0.1` or `[::1]`, no query and no fragment | the redirect URI registered for `clientId` |
| `scope` | space separated string | what to ask for; the default is the scope the server advertises |
| `clientName` | string | the `client_name` sent with a dynamic registration, default `sin` |
| `clientRegistration` | `auto` or `dcr`, default `auto` | how sin identifies itself without a `clientId` |
| `authServerMetadataUrl` | https URL, or http on loopback | the metadata document to read instead of discovering one through the server |

`cimd` is refused: sin publishes no Client ID Metadata Document, and a document URL works as a plain `clientId`. A `callbackUrl` and a `callbackPort` that name different ports are refused. Any URL field must be https, except http on loopback, and a `callbackUrl` on another host is refused.

`dm sin --mcp` prints the `oauth` block as sources, not values. The client reads `client dynamic` or `client <id>`, the callback reads the URL or the port it binds, and a `!command` secret prints as its redaction marker. Any other secret prints in clear, the same way a literal `env` or header value does: a literal secret in that file therefore reaches the report. The resolved secret never reaches the report.

Two verbs sign a server in and out: `dm mcp login <server>` and `dm mcp logout <server>`. A login discovers the authorization server, registers sin as a client when the server allows it and the block names no `clientId`, prints the authorization URL, opens the browser unless `--no-browser` is given, and waits for the redirect on a loopback listener. The wait is bounded by `--timeout`, five minutes by default. A browser that cannot open is not an error: the printed URL is the fallback, and the flow keeps waiting. A registration is reused while its callback URI is the same, so a changed `callbackPort` registers again. A server with no `registration_endpoint` and no `clientId` is refused, and the refusal names the `clientId` key.

The credential lives in `<state>/mcp-auth.json` at mode 0600, keyed by server name and URL, so two names for one URL sign in separately and one name for a changed URL starts clean. A store file that does not parse is an error naming the path and the remedy, never a silent reset: losing a refresh token with no message is worse than refusing. `dm mcp login <server>` is the way out: it moves the damaged file aside to `<state>/mcp-auth.json.corrupt-<UTC time>` rather than deleting it, then signs in and writes a fresh store. Every other door reports the error and leaves the file alone.

`dm mcp logout <server>` removes one server's stored credential and says so. A server with no credential is a success with a message, because a logout has nothing to undo.

A signed-in server sends `Authorization: Bearer <token>` on every request. The token is read from the store each time, so a login in another pane applies to the next call without restarting the pool host. A token within 60 seconds of its expiry is refreshed before the request, and a 401 from the server refreshes once and retries that request once. A second 401, or a refresh that cannot succeed, is the login prompt and nothing else: a server with no stored credential fails its dial with `mcp: server "<name>": needs sign-in: run dm mcp login <name>`. The pool host, `--mcp-call` and the tool registry all reach a server through this transport, so that one message covers them. It means the server refused the credential and needs a sign-in: run the command it names, and the next call uses the new credential with nothing restarted.

A 403 whose `WWW-Authenticate` names a `scope` is a different thing: the token is good and too narrow, so sin names the scope and starts no second sign-in. A redirect on an MCP POST is refused rather than followed: a JSON-RPC POST has no redirect reply, and following one could carry the bearer to another host.

`dm sin --mcp` adds an `auth` row for an `oauth` server, read from the store: `auth     signed in, expires in 2h`, `auth     expired: run dm mcp login <server>`, or `auth     signed out: run dm mcp login <server>`. The time is rounded to hours, minutes or seconds, so the row never prints an expiry timestamp. Never a token.

The access token and the refresh token reach no report, no log line, no span attribute and no error string: an error names the server, the method and the status, and a scope refusal names the scope. A resolved `clientSecret` never reaches the report either. The source of a `clientSecret` follows the rule every other value in the file follows: a `!command` prints as its redaction marker, and any other value prints in clear, so write it as a `!command` or a `${VAR}` whose variable holds it.

Each server's tools reach the model in one of four ways.

| exposure | what it means |
| --- | --- |
| `direct` | declared to the model on every request |
| `deferred` | not declared; a tool search loads it into a request |
| `codemode` | not declared; a code script calls it by name |
| `hidden` | registered and listed, and no door reaches it; `--mcp-call` refuses it |

A server that names no exposure gives its tools `codemode`. `toolExposure` sets one tool or a pattern, and an exact name beats every pattern.

## Trace spans

`SIN_OTEL_ENDPOINT` names the collector sin sends spans to. Unset is off, which is the default. A value that looks wrong leaves tracing off rather than failing the session. Until you set the variable, the timetable panel says `no trace endpoint: set SIN_OTEL_ENDPOINT to a collector to record spans`.

A turn emits one root span. Each model call, tool call, round-cap ask and summary is a child of it. The attributes carry lengths, names and counts: the characters sent, the tokens used, the cost, the argument bytes and the result bytes. OpenRouter keeps `gen_ai.system=openrouter`. A custom provider sets `gen_ai.system=custom-provider` and omits `sin.cost` when the provider reports no price; the meter and timetable read `cost not reported` instead of billing `$0.00000`. They also carry the answer you gave at an ask. They never carry message content, reasoning, tool arguments, tool results or command lines.

## Where the rest is

- [Config](config.md) explains dm's own `config.kdl`, the file beside `sin.kdl`.
- [Keybindings](keybindings.md) explains how a key is named, and what a keymap mode is.
- [Message log](message-log.md) explains the key sin posts to when it runs beside other agents.
- [Scripting](scripting.md) explains the shell door into a pane, for a script that drives one.
- `skills/sin-docs/SKILL.md` is the sin-docs skill. It carries these facts in the form the model reads, so an agent asked how to change sin answers from the skill. An agent reads this page for the detail.
- `docs/internals/13-harnesses.md` explains why sin is compiled in and provision is not.
- `dm man` and `dm llms` carry the same switches beside the verbs, and `dm html` renders them as a page.
