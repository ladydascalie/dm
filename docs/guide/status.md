# Status

A program reports what it is doing in one escape sequence, and dm shows that
state on every surface of the session. Read this page to report a state from
your program, and to read one at the terminal.

The sequence is the terminal protocol OSC 7501. dm implements the terminal
side. Your program writes the sequence to its own output, and the pane answers
it.

## The sequence

```
ESC ] 7501 ; state=working:app=pi:msg=<base64> ESC \
```

`ESC` is the byte `0x1b`, `BEL` is `0x07`, and `ST` is `ESC \`. A shell writes
the sequence with `printf`:

```sh
printf '\033]7501;state=working:app=pi\033\\'
```

The pane consumes the sequence, so it never paints on the screen. dm splits the
body on `:` and reads each `key=value` pair, and drops a key it does not know.

## Fields

| field | required | what it is |
| --- | --- | --- |
| `state=` | yes | one word from the state set below |
| `app=` | no | display only; the sidebar label for a pane with no name of its own |
| `kind=` | no | a short wire word naming what sort of pane this is; `sin` reports `gate` |
| `msg=` | no | base64 UTF-8; `dm status` and the bar decode it |

dm reads `kind=` when its value is one lowercase letter followed by up to 31
lowercase letters, digits or hyphens. A value of another shape is dropped and
the field reads empty, so a kind is never free text. A kind is kept as
reported: `gate` is the value sin reports for a pane that gates its tool calls,
and dm paints a pane with any kind in amber, on its border and on its rail row.
Any other pair is dropped too, so a program may carry its own keys.

A report replaces the whole record, so a report without `app=` clears the label
dm read before it.

The message decodes once. A `msg=` value that is not base64 stores no message,
and the state still lands.

## States

| state | what the pane is doing |
| --- | --- |
| `idle` | nothing is running |
| `working` | a turn is running |
| `blocked` | the program waits on you |
| `done` | the last run finished well |
| `error` | the last run failed |
| `unknown` | no program named a state |

dm maps any other word to `unknown`. A state is a wire word, so a report cannot
put free text in `dm status` or in the sidebar.

## The clear word

`state=clear` removes the record. The pane then reads `unknown`, and the
message goes with the state.

Write `clear` as a state, never as a message-log state. `dm msg post` refuses
`clear`, because the message log carries `note`, `working`, `blocked`, `done` and
`error`.

## The probe

A program checks for support before it reports. Send the sequence with a bare
`?` and wait for the terminal to echo the body back:

```
ESC ] 7501 ; ? ESC \
```

dm answers through the pane's PTY, in the same format:

```
ESC ] 7501 ; ?state=working:app=pi:kind=gate:msg=<base64> ESC \
```

`kind=` rides in the answer only when the pane carries a kind, so a pane with
none answers without it.

The `?` comes first in the answer. A program matches that token and switches
reporting on. A pane that never reported answers `state=unknown`:

```
ESC ] 7501 ; ?state=unknown ESC \
```

## Terminators

dm accepts both forms. `BEL` ends the sequence, and so does `ST`.

```
ESC ] 7501 ; state=working BEL
ESC ] 7501 ; state=working ESC \
```

`ST` is the form the protocol defines, and it is the one to print. `BEL` ends the
sequence too.

## Older forms

dm accepts the JSON body `ESC ] 7501 ; {"state":"working"} ESC \` and the bare
state word `ESC ] 7501 ; working ESC \` as older forms. Both normalise like the
keyed form, so a word outside the set reads `unknown`.

## Where a state shows

| surface | what it paints |
| --- | --- |
| sidebar | the state mark at the margin of the pane row, and a blank cell while the pane reads `unknown` |
| status bar | the focus chip: the mark, the pane id, the name and the state word |
| `dm status` | one row per pane, as `PANE STATE MESSAGE` |
| `dm status <pane>` | the same row for one pane |
| `dm list` | the `STATUS` column, with `-` for `unknown` |
| `dm exec` | `{"action":"status","target":"w1p1"}` returns the record as JSON |

The theme owns the mark and its colour. The built-in Unicode set reads:

| state | mark |
| --- | --- |
| `working` | `●` |
| `idle` | `○` |
| `blocked` | `▲` |
| `done` | `✓` |
| `error` | `✕` |
| `unknown` | `?` |

The bar paints a pane that never reported with the shell mark, `▶`. The sidebar
keeps its state cell blank. `DM_NERD=1` forces the Nerd Font marks, and `DM_NERD=0`
forces the Unicode fallback.

## A pane with a kind

A report that carries `kind=` marks the pane in the TUI: its pane border and
its sidebar row. The other read surfaces keep their own shape: `dm status`
prints the state and the message, the `dm list` table prints the state and no
message, and `dm list --json` prints the snapshot verbatim with the kind in it.
The web dashboard carries no kind, so the mark is the terminal's. The border
is amber, `#f5be50` from the theme's `RailWorking`, focused or not: the gate
colour is the fact the operator needs first, and a focused kind-bearing pane
keeps its amber in bold. The focus still reads elsewhere too, in the status
bar's focus chip and in the sidebar row's own focus ground. A focused pane with
no kind keeps its bright cyan. The sidebar pane row carries a one-cell badge
beside its state mark, the flag `⚑`, or `G` on an ASCII terminal, in the same
amber. A pane that both lists a question and carries a kind paints both badges,
the question mark first and the flag after it. On the thin rail the one badge
cell shows the question mark when both apply.

A report replaces the whole record, so a report without `kind=` clears the kind
and the pane reads unmarked. `state=clear` drops the state and the message, and
keeps the kind the report carried. A kind of another shape is dropped, so the
pane reads unmarked.

## Notifications

A pane that enters `blocked` or `error` posts one entry to the message log under
`notify/<pane>`. A pane that enters `done` with a message does the same, and so
does a pane that exits. A second report replaces the pane's row, so the topic
holds one entry per pane.

| where | what happens |
| --- | --- |
| a pane not in view | `notify-send` pops the `blocked` and `error` entries |
| an attached client | the client toasts every entry it has not seen |
| the pane in view | the entry is logged, and nothing pops |
| the phone | the web page pushes `blocked` and `error` only |

`DM_NOTIFY=0` turns desktop notifications off for the session. The entry still
lands in the log, and the sidebar and the bar still carry the state.

## Where the rest is

- [Message log](message-log.md) explains the topic a state posts to.
- [Themes](themes.md) explains the glyph and colour a state takes.
- [Web](web.md) explains the phone, and the push that goes with it.
- `dm man` carries every verb and its flags. `dm status` answers in one call.
