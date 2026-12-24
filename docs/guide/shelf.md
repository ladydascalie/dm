# Shelf

`prefix f` takes the focused pane off the grid and puts it on the shelf. Read
this page to set a pane aside and bring it back.

A shelved pane keeps running with no rectangle and no window. The shelf is one
list per session, and the server owns it.

<div data-cast="docs/casts/panes.cast" data-poster="npt:0:11"></div>

`ctrl+b z` zooms the focused pane, and the same key zooms it back. `ctrl+b f`
shelves it, `ctrl+b F` opens the shelf as a floating pane, and `ctrl+b G` pops
the member back into the layout.

## What shelving keeps

The pane stays a pane: it answers to its id and keeps what it was running.
Shelving changes where the pane sits, not what it holds.

| what a shelved pane keeps |
| --- |
| the process and its terminal |
| the scrollback |
| the status and the message |
| the id |

| what shelving does |
| --- |
| takes the rectangle away |
| leaves the window's tree |
| collapses the split the pane left |
| lists the pane in the sidebar's shelf section |

A shelved pane survives a detach and a server restart, because the session state
holds it. When the pane you shelved held the focus, the focus moves to the pane
that took its place.

## The shelf keys

The shelf opens as a floating pane over the panes. The prefix is the only key the
shelf keeps, and every other key goes to the active member.

| key | what it does |
| --- | --- |
| `prefix F` | open the shelf, or put it away |
| `prefix f` | shelve the focused pane |
| `prefix n` | make the next member active |
| `prefix p` | make the previous member active |
| `prefix G` | pop the active member back into the layout |
| `prefix ctrl+r` | reload `config.kdl` and refit the shelf |

`prefix F` on an empty shelf says the shelf is empty and opens nothing. A move
key does nothing while the shelf holds one member. A prefix chord with no shelf
action reaches no member and says so.

Closing the shelf leaves every member running. Closing is not popping.

## The chip strip

The strip on the first row shows one group: the group of the active member. A
shelf mark opens the row, then the group's name, then one chip per member of
that group in shelf order, with the member's state glyph and name. The other
groups follow as one switch chip each, a dim bar between them and the scope:
the group's name and its member count, `sin (2)`. The active member's screen
fills the space under the strip, and its chip reads as selected. The shelf's
header keeps the total member count.

The scope is the active member's group. With no active member it is the first
group in the sidebar's order. A press on a switch chip focuses that group's
first member, and the next snapshot re-scopes the strip.

The groups are the sidebar's groups, in the sidebar's order: the default group
first, the named groups in name order. A member of another group is never a
member chip in this float.

The sidebar's group folds are the sidebar's fact. Folding or unfolding a group
there leaves the strip as it was, and moving the scope folds nothing.

A box too narrow for the scope drops the trailing switch chips first, so the
members stay. A scope that still does not fit drops whole chips and ends the row
with `…`; when the chips that fit would leave the active member out, the strip
keeps it whole and elides the rest instead.

## The pointer

| event | what it does |
| --- | --- |
| a click on a member's chip | make that member active |
| a click on a switch chip | move the scope to that group |
| a double click on a chip | open the rename prompt for that pane |
| a drag over the screen | select text and copy it on release |
| a right press | open the shelf's own menu |
| a press outside the shelf | put the shelf away |

The menu carries Rename pane, Pop pane and Close shelf. Next pane and Previous
pane join it while the shelf holds more than one member. The rename prompt is the
only way to name a pane that no window shows. The sidebar's shelf row menu
carries the same item. A double click on a shelf row opens it too.

The shelf section of the sidebar names the shelf itself, so a press there belongs
to the sidebar and leaves the floating pane up.

## Popping a member

`prefix G` puts the active member back: it splits off the right of the focused
pane and takes the focus. The rest of the layout keeps the shape you gave it.

A popped pane is the same pane. It keeps its id, its process and its scrollback,
and its program reflows to its new rectangle.

## Placement and size

Three nodes place the shelf.

| node | value | default | what it does |
| --- | --- | --- | --- |
| `shelf-layout` | `"centered"` or `"pane"` | `"centered"` | a tray in the middle of the pane area, or over the focused pane |
| `shelf-rail` | `"follow"` or `"bottom"` | `"follow"` | the sidebar's shelf section follows the tree, or sits at the bottom while the tree fits |
| `shelf-size` | an integer from 20 to 100 | `80` | the share of the pane area a centred shelf takes, in percent |

`shelf-size` takes 20 to 100. A smaller value fails the load and names its line.
A centred shelf keeps the sidebar, the tab bar and the status bar visible, and it
always keeps the strip and three rows of screen.

`shelf-layout "pane"` insets the shelf one cell inside the focused pane's
rectangle, so its border lands on the pane's own frame. A focused pane too small
for the strip and three rows of screen falls back to the centred tray.

A reload refits an open shelf, so `prefix ctrl+r` shows a new size or placement
at once.

## Two refusals

dm refuses two moves.

| what you try | what dm answers |
| --- | --- |
| shelve the last pane of a window | refused, because the window would hold no pane |
| close the last pane in the layout while the shelf holds one | refused; pop a member first |

The second refusal protects the pop: a shelved pane lands in a window, and
without one the session could never pop it.

## When a pane exits

When the exit leaves no pane in the layout, the active shelf member fills the
window it emptied. The member leaves the shelf and keeps its process. The window
keeps its place in the workspace.

A shelved pane that exits leaves the shelf. A member that leaves before the
active one keeps the same pane active. The active member leaving moves the index
to the next member, or to the last.

## Commands that reach it

A shelved pane keeps its id, so the verbs that address a pane by id reach it.

| command | what it prints |
| --- | --- |
| `dm read <id>` | the pane's screen |
| `dm status <id>` | the state and message the pane last reported |
| `dm list` | the pane's row, with `WS shelf` |

A verb that addresses the layout does not reach it. `dm write-to` answers `no
pane` while the pane sits on the shelf.

## Where the rest is

- [Panes](panes.md) covers splitting, focus and zoom.
- [Dashboard](dashboard.md) lists shelved panes after the live ones.
- [Sidebar](sidebar.md) draws the shelf section.
- [Sessions](sessions.md) covers what a detach keeps.
- [Config](config.md) takes `shelf-layout` and `shelf-size`.
- `dm man` prints the shelf verbs and every config node.
