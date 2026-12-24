# Pet

`prefix T` opens a screen of small creatures, one per live pane, each drawn from
the state word its pane reports. Read this page to see what the session is doing
at a glance, and to know which state word each creature comes from.

`ctrl+b T` opens the screen over the whole terminal. `esc` closes it, and so
does a second `prefix T`. The dashboard stays the plain table; this screen is the
other view of the same session.

## Opening and closing

The screen is a full-screen panel titled ` pet `, drawn over the whole terminal
and over every pane in the session. It holds one creature per live pane that is
not on the shelf.

| key | what it does |
| --- | --- |
| `prefix T` | open the pet screen |
| `prefix T` again | close it |
| `esc` / `q` | close it |

The screen reads its own keys, so no keymap mode carries it. It swallows every
key you press while it is open, and every key reaches no pane. Only `esc` and
`q` close it. The pointer picks an entry too; read on for the pointer and the
bubble.

## The entries

One entry per live pane that is not shelved, packed left to right and wrapped
down the screen. A shelved pane has no entry.

| part of the entry | what it shows |
| --- | --- |
| the name row | the pane's name, clipped to the width of the creature |
| the creature | five rows of half blocks in the pane state's colour |
| the state word | the word the pane reported: `working`, `idle`, `blocked`, `done`, `error` or `unknown` |
| the bubble row | the last line of the pane's visible screen, elided at about 20 cells |

The bubble reads the bottom-most line of the pane that is not blank. A pane in
the active window is read straight from its own terminal, with no request. A
pane in another window is asked for a read once a second while the screen is
open, and the bubble holds the last line that reply carried. A pane that has
reported nothing yet draws a blank bubble row, and a screen too small for an
entry draws its one line as before.

A pane takes the theme colour of its state word as the creature's colour, and
the sidebar ground as the ground behind it. No new theme key and no new palette
colour belongs to the screen.

## The pointer

A left press on an entry closes the screen and goes to that pane, in whatever
window or workspace the pane lives. The press picks the entry the reader sees:
the same slot that drew the creature takes the click.

A press outside every entry does nothing and the screen stays open. So do a
right press, a wheel, and a release.

## The moods

Each state word draws one mood. A mood is a set of frames, all in the creature's
colour.

| state word | mood | what it reads as |
| --- | --- | --- |
| `working` | `busy` | a creature at work |
| `idle` | `rest` | a creature at rest |
| `blocked` | `want` | a creature that wants you |
| `done` | `glad` | a creature that finished well |
| `error` | `hurt` | a creature that failed |
| anything else | `egg` | an egg, until a program reports a state |

A pane that never reported a state reads as a shell, and draws the egg. So does
a pane whose word is `unknown`, and any word dm does not know, because dm maps
an unknown state to `unknown`.

## The animation

The creature steps through its mood's frames every 400 milliseconds. The clock
starts when the screen opens, so a pane you have just opened the screen to see
starts its cycle at the first frame.

## The ASCII glyph set

On the `glyphs "ascii"` set the creature is one line of plain ASCII in the
first creature row, and the rows under it stay blank inside the same entry
height. Every mood has its own line, so the moods stay apart with no half
blocks on the screen. The `glyphs` node picks the set; [Themes](themes.md)
covers the values.

## A screen too small

A terminal too small for one entry shows one line that says the screen does not
fit, and nothing else. Resize the pane or the window and the creatures return.

## Where the rest is

- [Dashboard](dashboard.md) is the same session as a plain table.
- [Status](status.md) covers the state words and the sequence that reports one.
- [Shelf](shelf.md) covers the panes the pet screen leaves out.
- [Themes](themes.md) covers the `glyphs` node and the theme colour of a state.
- [Panes](panes.md) covers the panes the entries stand for.
