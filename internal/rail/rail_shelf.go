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

// ShelfGroup is one shelf group: the name a split gave its members, empty for
// the default group, and the members in shelf order.
type ShelfGroup struct {
	Name  string
	Panes []wire.PaneInfo
}

// ShelfGroups splits a shelf into its groups: the default group first, then the
// named groups in name order, each member keeping shelf order. A group with no
// members is not listed, so a painter never draws a header that folds nothing.
// The rail's subheaders and the shelf float's chip strip read this one order.
func ShelfGroups(shelf []wire.PaneInfo) []ShelfGroup {
	var groups []ShelfGroup
	at := map[string]int{}
	for _, p := range shelf {
		i, ok := at[p.Group]
		if !ok {
			i = len(groups)
			at[p.Group] = i
			groups = append(groups, ShelfGroup{Name: p.Group})
		}
		groups[i].Panes = append(groups[i].Panes, p)
	}
	// The default group leads, the named ones follow in name order. The sort is
	// stable so members keep shelf order inside their group.
	sort.SliceStable(groups, func(i, j int) bool {
		if groups[i].Name == "" || groups[j].Name == "" {
			return groups[i].Name == ""
		}
		return groups[i].Name < groups[j].Name
	})
	return groups
}

// ShelfGroupLabel is the label a painter gives a group: its name, or the
// default group's name for the unnamed one.
func ShelfGroupLabel(name string) string {
	if name == "" {
		return defaultShelfGroupName
	}
	return name
}

// ShelfGroupNamed reports whether the shelf holds a group a split named. The
// default group is drawn only then, so a shelf with no named group reads
// exactly the rows and chips it had before groups existed.
func ShelfGroupNamed(groups []ShelfGroup) bool {
	for _, gr := range groups {
		if gr.Name != "" {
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
	groups := ShelfGroups(shelf)
	// One group is the shelf as it always was: its member rows sit straight
	// under the section header, with no subheader to name the only group.
	if !ShelfGroupNamed(groups) {
		for i, p := range shelf {
			out = append(out, shelfMemberRow(g, p, i, snap))
		}
		return out
	}
	for _, gr := range groups {
		folded := wire.ShelfGroupIsFolded(snap.ShelfGroupFolded, gr.Name)
		out = append(out, RailItem{
			Kind: ShelfGroupHeader, Text: ShelfGroupLabel(gr.Name), Group: gr.Name,
			Count: len(gr.Panes), Folded: folded,
		})
		if folded {
			continue
		}
		for _, p := range gr.Panes {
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
