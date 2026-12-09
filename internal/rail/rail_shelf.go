package rail

import (
	"sort"

	"dm/internal/wire"
)

// defaultShelfGroupName is the name the rail paints for the default group, the
// one holding every shelved pane no split gave a group. That group's own name
// is the empty string, which is no label at all.
const defaultShelfGroupName = "default"

// ShelfPanes returns the snapshot's shelved panes in shelf order: the pane
// entries carrying the shelf flag, in the order the server listed them. They
// carry no rect, so nothing here reads geometry.
func ShelfPanes(snap *wire.Snapshot) []wire.PaneInfo {
	if snap == nil {
		return nil
	}
	var out []wire.PaneInfo
	for _, p := range snap.Panes {
		if p.Shelf {
			out = append(out, p)
		}
	}
	return out
}

// shelfGroup is one shelf group: the name a split gave its members, empty for
// the default group, and the members in shelf order.
type shelfGroup struct {
	name  string
	panes []wire.PaneInfo
}

// shelfGroups splits a shelf into its groups: the default group first, then the
// named groups in name order, each member keeping shelf order. A group with no
// members is not listed, so the rail never draws a header that folds nothing.
func shelfGroups(shelf []wire.PaneInfo) []shelfGroup {
	var groups []shelfGroup
	at := map[string]int{}
	for _, p := range shelf {
		i, ok := at[p.Group]
		if !ok {
			i = len(groups)
			at[p.Group] = i
			groups = append(groups, shelfGroup{name: p.Group})
		}
		groups[i].panes = append(groups[i].panes, p)
	}
	// The default group leads, the named ones follow in name order. The sort is
	// stable so members keep shelf order inside their group.
	sort.SliceStable(groups, func(i, j int) bool {
		if groups[i].name == "" || groups[j].name == "" {
			return groups[i].name == ""
		}
		return groups[i].name < groups[j].name
	})
	return groups
}

// shelfGroupName is the label the rail paints for a group: its name, or the
// default group's name for the unnamed one.
func shelfGroupName(name string) string {
	if name == "" {
		return defaultShelfGroupName
	}
	return name
}

// shelfGroupNamed reports whether the shelf holds a group a split named. The
// default group's subheader appears only then, so a shelf with no named group
// draws exactly the rows it drew before groups existed.
func shelfGroupNamed(groups []shelfGroup) bool {
	for _, gr := range groups {
		if gr.name != "" {
			return true
		}
	}
	return false
}

// railShelfRows is the shelf section: its header, and one subheader per group
// with the group's member rows under it while the group is open. A folded
// section hides its subheaders and their rows the way a folded window hides its
// panes. A folded group hides only its member rows and keeps its subheader, so
// the group stays one press away. The section follows the last workspace, so a
// pane set aside keeps a row to click and to read its state from.
func railShelfRows(g *railGroup, snap *wire.Snapshot) []RailItem {
	shelf := ShelfPanes(snap)
	if len(shelf) == 0 {
		return nil
	}
	out := []RailItem{{
		Kind: ShelfHeader, Text: "shelf", Count: len(shelf),
		Folded: snap.ShelfFolded,
	}}
	if snap.ShelfFolded {
		return out
	}
	groups := shelfGroups(shelf)
	// One group is the shelf as it always was: its member rows sit straight
	// under the section header, with no subheader to name the only group.
	if !shelfGroupNamed(groups) {
		for i, p := range shelf {
			out = append(out, shelfMemberRow(g, p, i, snap))
		}
		return out
	}
	for _, gr := range groups {
		folded := wire.ShelfGroupIsFolded(snap.ShelfGroupFolded, gr.name)
		out = append(out, RailItem{
			Kind: ShelfGroupHeader, Text: shelfGroupName(gr.name), Group: gr.name,
			Count: len(gr.panes), Folded: folded,
		})
		if folded {
			continue
		}
		for _, p := range gr.panes {
			// The active index counts the shelf slice, not the group.
			out = append(out, shelfMemberRow(g, p, shelfIndexOf(shelf, p.ID), snap))
		}
	}
	return out
}

// shelfMemberRow is one shelved pane's row, marked active when the shelf's
// active index names it.
func shelfMemberRow(g *railGroup, p wire.PaneInfo, at int, snap *wire.Snapshot) RailItem {
	row := ShelfRow(p)
	row.Focus = at == snap.ShelfActive
	row.Ask = g.asked[p.ID]
	return row
}

// shelfIndexOf is the index of id in the shelf slice, or -1 when it is not a
// member.
func shelfIndexOf(shelf []wire.PaneInfo, id string) int {
	for i, p := range shelf {
		if p.ID == id {
			return i
		}
	}
	return -1
}
