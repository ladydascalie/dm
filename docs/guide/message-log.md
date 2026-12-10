# Message log

One session keeps one append-only log, and any pane posts an entry into it.
Read this page to report from one pane and wait in another, without polling
the screen.

A worker agent posts `blocked` and the agent supervising it waits for `done`.
Every pane, script and agent reads the same log.

## The entry

```json
{"seq":7,"at":"2026-11-03T14:40:12Z","from":"w3p1","key":"lane/go-backend/api",
 "state":"done","msg":"accept command green","body":""}
```

Every field is always present, so a reader can tell an empty key from a missing
one.

| field | what it is |
| --- | --- |
| `seq` | the entry number, from 1; only grows, never repeats, and a clear does not reset it |
| `at` | the post time, to the second, in UTC |
| `from` | the posting pane's id, empty when the poster runs outside a pane |
| `key` | the topic, at most 128 bytes |
| `state` | one of the five states below |
| `msg` | the one-line text, at most 2000 bytes |
| `body` | the long text under it, at most 16 KiB, newlines allowed |

The server owns `seq` and `at`. `from` must name a pane in the tree, and the CLI
fills it inside a pane. The key and the message must be UTF-8 with no control
characters, because an entry prints on one row.

## States

| state | what it says |
| --- | --- |
| `note` | something happened, and no progress is implied |
| `working` | the job is running |
| `blocked` | the job waits on someone else |
| `done` | the job finished well |
| `error` | the job finished badly |

`clear` is a pane status, not a log state, and `dm msg post` refuses it.

## A key is a topic

A key is a flat string, and it groups entries. A publisher names a branch:
`msg/broadcast` for one, and `reply/w1p1` for one addressed to a pane. A reader
names an exact topic with `--key`, or a branch with `--prefix`. A prefix matches
on the text, so `--prefix lane/` covers `lane/go-backend/api` and
`lane/docs-guide/w4` alike.

| topic shape | who uses it |
| --- | --- |
| `lane/<plan>/<worker>` | one worker agent's reports |
| `notify/<pane>` | the session, for pane state changes |
| `sin/<log>` | sin's own news for one session log |
| `gate/<lane>` | a sin gate waiting on the operator |
| `plugin/<name>/...` | a plugin's own traffic |
| `msg/broadcast`, `reply/w1p1` | anything else two readers agree on |

An empty key on `list`, `wait` and `clear` means the whole log.

## Two ways to read

A wait without `--after` reads a status board. A wait with `--after` reads a
stream.

| read | what you send | what you get |
| --- | --- | --- |
| status board | the topic, `--state` when you want one state, and no `--after` | the newest entry under the topic that carries the state |
| stream | the topic, `--state`, and `--after <seq>` | the oldest entry past your cursor that matches the topic and the state |

A status board answers "what is true now", so a newer `blocked` outranks an older
`done` on the same key. A stream answers "what did I miss", so the cursor decides
and no entry is skipped.

The reader keeps the cursor. The server holds no subscription state, so a caller
that restarts resumes from the last `seq` it stored. A reply that carries
`trimmed` says the cursor sits behind the oldest row the log still holds. Read
from the oldest row the log keeps.

The log is not a queue. Nothing is consumed, so every reader sees the whole log
for its key and two orchestrators both see every report. Post a pointer, not a
document: a reader that needs the file reads the file.

## Bounds

| bound | value |
| --- | --- |
| entries kept | 1000 |
| bytes kept | 256 KiB |
| one key | 128 bytes |
| one message | 2000 bytes |
| one body | 16 KiB |
| one wait, default | 5 minutes |
| one wait, longest | 1 hour |

Past either whole-log bound, the oldest entries go. A clear drops the entries a
key or prefix names and keeps every other key. `seq` continues from where it was.
The log lives in the session's `state.json`, so a restart keeps every entry, its
order and its `seq`.

## The CLI

| verb | what it does |
| --- | --- |
| `dm msg post` | appends one entry and prints it |
| `dm msg list` | prints entries newest first |
| `dm msg show` | prints one entry's body, or its summary line |
| `dm msg wait` | blocks until one entry matches, or the timeout |
| `dm msg sub` | streams each matching entry as it lands |
| `dm msg clear` | drops a key, a prefix, or the whole log |
| `dm msg watchers` | prints one row per reader position |
| `dm msg schema` | prints the schema the server serves |

Inside a pane, `dm msg list` and `dm msg wait` send `from` for you, so `dm msg
watchers` names your pane.

`dm man` carries every flag. `--json` prints the reply as JSON, and `dm msg sub
--json` prints one object per line, so a subscriber reads lines and never
reconnects.

A timeout prints `box: wait timed out` plus the newest entry it saw, and exits 1.
The next wait with `--after` reads it.

## A worked exchange

The worker runs in a pane of the session. The parent runs in another pane, or in
a script with the same session.

```sh
# in the worker's pane
dm msg post --key lane/go-backend/api --state blocked --msg "ready for review"

# in the parent
dm msg wait --key lane/go-backend/api --state done --timeout 10m

# in the worker's pane, after the accept command
dm msg post --key lane/go-backend/api --state done --msg "accept command green"
```

The parent unblocks on the second post and reads one row. A parent that must wait
for this round sends `--after` with the last `seq` it saw. An older `done` cannot
then stand in for this one. A restart resumes from the same cursor. A dead pane
posts nothing, so a timeout means a lost worker.

## The pane

<div data-cast="docs/casts/msg.cast" data-poster="npt:0:10"></div>

`prefix m` opens the log in a floating pane over the panes. `prefix N` opens the
same pane on the `notify/` branch.

One row per entry, newest first, as `MARK COUNT SEQ STATE KEY FROM AGE MSG`. The
mark is `*` while an entry is unread. The count is how many reader positions the
entry reached, up to 99. The state takes the colour the sidebar gives that
state.

The floating pane grows with the log up to 22 rows, and then scrolls.

| key | what it does |
| --- | --- |
| `j`, `k`, arrows | move the selection one row |
| wheel | move three rows |
| `PgUp`, `PgDn` | move one page |
| `g`, `G` | select the newest row, then the oldest |
| `enter` | open the selected entry's body |
| `w` | show the reader positions instead of the log |
| `m` | filter to `notify/`, and back to the whole log |
| `p` | focus the pane a `notify/` key names |
| `x`, `X` | clear the selected entry's key, then the whole view |
| `esc`, `q`, the prefix key | close the pane |

The reader positions page prints one row per reader position as `PANE FILTER
@CURSOR`, with a `wait` mark while a wait is parked on that filter.

`enter` opens a reader over the entry: the message on top, the body under it,
scrolled with `j` and `k` and closed with `esc`. Opening an entry marks it read,
and the bar's unread badge counts from the same mark.

## The notify topic

A pane posts under `notify/<pane id>` on its own: on entering `blocked` or
`error`, on entering `done` with a message, and on exiting. A second report
replaces the pane's row, so the topic holds one entry per pane. A group of agents
that reports every turn cannot fill the log.

The server renders the entry with `notify-send` when the pane is not in view, and
only `blocked` and `error` reach it. An attached client raises a toast for every
entry it has not seen, and an entry for the pane in view pops nothing.

A plugin reads the topic with `dm msg sub --prefix notify/ --json` and keeps its
own cursor. PLUGINS.md carries that side of the contract.

## Where the rest is

- [Scripting](scripting.md) explains a loop that drives dm from outside.
- [Status](status.md) explains the pane state that posts a `notify/` entry.
- [Web](web.md) explains the phone, and the compose row that posts here.
- PLUGINS.md carries the wire contract for a program that posts and subscribes.
- `dm man` prints every verb with its flags. `dm msg schema` prints the schema.
