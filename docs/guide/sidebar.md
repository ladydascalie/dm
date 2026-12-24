# Sidebar

The sidebar lists every workspace, window and pane in the session. Read this
page to read the tree, group a project, and change the width.

## The tree

The tree nests projects, workspaces, windows and panes. A window row sits under
its workspace, and its pane rows sit under it.

| row | what it carries |
| --- | --- |
| project | an arrow, the project name in its colour, a count when collapsed |
| workspace | an arrow, the name, a count when collapsed, the state at the margin |
| window | an arrow, the rendered window label, branch, added and deleted counts |
| pane | an indent, an agent mark, the label, the state at the margin |

A collapsed project hides its workspaces. A collapsed workspace hides its
windows and their panes. A collapsed window hides only its panes. A collapsed
project row carries its workspace count, and a collapsed workspace row its pane
count.

A window row with a commit subject shows a dim note row under it. The note comes
from the window's source pane, the same pane the label and the git facts read.

## Project groups

Workspaces with the same project name form one block, and the block leads with a
project row. A workspace with no project stays its own row.

Six group colours exist, in the theme's `accents` block. A project keeps the slot
it took, so a neighbour joining or leaving does not move its hue.

<div data-cast="docs/casts/project.cast" data-poster="npt:0:09"></div>

`ctrl+b P` opens the project prompt on the active workspace. The typed name
regroups that workspace under a new project block. The block takes its own
colour, and every workspace with that name joins it. `dm ls` prints the same
project, so the tree and the verb agree.

Press a project row to focus the first pane in the group. Press its arrow to
collapse or expand the group.

## A pane row

An indent, an agent mark and a space come before the label. The label falls
back from the pane's recorded name to the app it last reported to its id.

The state glyph sits in the last content cell, in its state's colour. A shell
with no reported state leaves that cell blank.

A pane whose repository differs from its window's source pane carries a git mark
before the state. A press on that mark opens a floating pane
with that branch's facts, and the same mark closes it.

A left press on the row focuses that pane. A pane in another window makes that
window active too. A double-click opens the pane rename prompt.

## The question badge

A pane with an open question carries a bold `?` before its state. The badge
answers whether a question waits in a window you are not looking at.

A press on the row focuses that pane. `A` shows or hides the question panel, and
`dm ask list` prints the questions the session holds.

## The shelf section

The shelf is the session's set of shelved panes, and its section follows the last
workspace. Its header is an arrow, the word `shelf` and the shelf mark. One blank
row always sits above the header, so the shelf never touches the last workspace
row.

`shelf-rail "bottom"` pins the shelf section to the last rows above the control
row while the tree plus the shelf fits the sidebar. A taller tree pads nothing,
and the shelf scrolls with the list. The default, `"follow"`, keeps the shelf
right after the tree.

A collapsed header carries the number of shelved panes. An open section lists one
row per shelved pane: its name, else its id, with the state at the margin.

A press on a shelf row selects that member and opens the shelf when it is closed.
A double-click renames that pane, and a press on the header opens the shelf or
puts it away.

## Sidebar widths

| width | what it shows |
| --- | --- |
| full, 34 columns by default | project, workspace, window and pane rows |
| thin, 6 columns | a drag strip and five cells: project bar, agent mark, git cell, state, badge |
| hidden | nothing, and the panes take the columns |

The full sidebar is at most a third of the screen and never wider than 46
columns. The thin sidebar paints one row per pane and no group row. It shows no names.
The state is the one cell a row keeps while it has any.

`b` runs `toggle-rail` and cycles full, thin and hidden. A hidden or thin
sidebar comes back at the last expanded width, else at 34. `set-rail` sets a
width outright.

Drag the sidebar's last column to resize it. The drag asks for a width between 6
columns and the maximum, so it never hides the sidebar. A press on the bottom
row toggles full and thin, and hiding stays on `prefix b`.

## Mouse gestures

| gesture | what it does |
| --- | --- |
| left press a pane row | focus that pane; its window becomes active |
| left press a window row | focus its first pane; that window becomes active |
| left press a workspace row | focus its first pane |
| left press a project row | focus the first pane in the group |
| left press the arrow | collapse or expand that group, and keep the focus |
| left press the bottom row | toggle full and thin |
| left press a git mark | open that branch's facts, or close them |
| double-click a row | rename the workspace, window, pane or shelf member |
| right press a row | open that row's menu |
| drag the last column | resize the sidebar |
| drag a window or workspace row | reorder it inside its own block |
| wheel over the sidebar | scroll the list |

A window drag stays inside its workspace, and a workspace drag stays inside its
project's run of workspaces.

## The row menu

| row | items |
| --- | --- |
| workspace | New window, Rename workspace, Set project, Move workspace up or down, Close workspace |
| window | Rename window, Move window up or down, Close window, Fold/unfold, Focus |
| pane | Focus, Rename pane, Split right, down, left or up, Zoom, Close pane, Scrollback |
| shelf pane | Rename pane, Pop pane, Show shelf |
| bottom row | New workspace, Switch session, Detach |

A move item appears only when the row has a neighbour that way. A project row
opens no menu. A row menu closes on its own action, and `esc` closes it.

## Where the rest is

- [Sessions](sessions.md) starts a session and explains the ids.
- [Panes](panes.md) splits, focuses and zooms a pane.
- [Windows](windows.md) adds a window and sets its project.
- [Shelf](shelf.md) takes a pane off the grid and brings it back.
- [Asks](asks.md) answers the question behind a badge.
- [Status](status.md) explains the state glyph and the agent mark.
- `dm list` prints the panes the tree draws, and `dm man` names the verbs.
