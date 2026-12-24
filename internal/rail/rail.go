package rail

import (
	"dm/internal/layout"
	"dm/internal/wire"
	"dm/internal/wlabel"
)

// RailKind is the row type the sidebar paints: a project header, a workspace
// row, a window line, that window's dim second line, a pane, or the gap
// between workspace blocks.
type RailKind int

const (
	Project RailKind = iota
	Workspace
	Window
	WindowNote
	Pane
	Gap
	// ShelfHeader is the foldable header of the shelf section that follows the
	// last workspace. ShelfGroupHeader is one group's foldable subheader under
	// it, and Shelf is one shelved pane's row under that.
	ShelfHeader
	Shelf
	ShelfGroupHeader
)

// RailItem is one sidebar row. It exists so drawing and hit-testing share the
// same grouping.
type RailItem struct {
	Kind       RailKind
	Text       string
	Label      string
	Workspace  string
	Folder     string
	Cwd        string
	Branch     string
	Worktree   string
	Message    string
	Pane       string
	PaneName   string
	Window     string
	WindowName string
	Status     string
	// State is the state a group row rolls up: a window row carries the worst
	// state of its panes, a workspace row the worst of its windows and a
	// project row the worst of its workspaces. A pane row carries its own
	// state word in Status instead. An unknown member reads as no state, so the
	// empty word is the one that paints nothing.
	State   string
	Count   int
	Added   int
	Deleted int
	// Head is the short sha of the commit the row's HEAD names and HeadSubject
	// its subject. Upstream is the ref the branch tracks; Ahead and Behind
	// count the commits each side has that the other does not. Files counts the
	// files the working tree changes and FileNames lists the first of them in
	// git's order. A window row carries them, so the git float reads the same
	// probe the row was painted from.
	Head        string
	HeadSubject string
	Upstream    string
	Ahead       int
	Behind      int
	Files       int
	FileNames   []string
	Accent      int // an accent slot, resolved against the theme by the painter
	// Project is the project the row belongs to, empty outside a project.
	// ProjectAccent is that project's accent slot, set on every row of the
	// group so the painter can tie them with one bar.
	Project       string
	ProjectAccent int
	App           string
	Agent         bool
	Dirty         bool
	InRepo        bool
	Folded        bool
	Focus         bool
	Active        bool
	// Ask is true when the session lists a question on this pane. The rail
	// paints the badge, so a question in a window the reader is not looking at
	// still says so without stealing the desk.
	Ask bool
	// Gate is true when the pane reported a kind on OSC 7501: the pane is
	// more than a shell or an agent, and one that gates every tool call says
	// so here. The rail paints a badge beside the ask badge.
	Gate bool
	// PaneMark is true when a pane row carries a git mark of its own: the pane
	// sits in a repository the window row does not speak for, so the row says
	// which repo it is in. The thin rail has no window row to hoist the facts
	// to, so there every pane row inside a repository is its own mark.
	PaneMark bool
	// Group is the shelf group a subheader names, empty for the default group.
	// Text is what the row paints, so the default group's label and its name
	// are told apart here.
	Group string
	// Pad is true on a gap row that exists only to push the shelf section to
	// the bottom of the sidebar. A padding row carries no project and answers
	// no click, no hover and no drop, so a live drag never paints on it.
	Pad bool
}

// askPanes is the set of panes the session lists a question on. The snapshot
// carries the asks, so the rail reads them without the client handing anything
// down.
func askPanes(snap *wire.Snapshot) map[string]bool {
	if snap == nil || len(snap.Ask) == 0 {
		return nil
	}
	out := make(map[string]bool, len(snap.Ask))
	for _, a := range snap.Ask {
		out[a.Pane] = true
	}
	return out
}

// WindowSource returns the pane a window's label and git context come from:
// the focused pane when it carries a branch, else the first pane in the window
// that carries a branch, else the focused pane, else the window's first pane.
func WindowSource(snap *wire.Snapshot, window string) (wire.AllPane, bool) {
	var focus, first, withBranch *wire.AllPane
	for i := range snap.All {
		p := &snap.All[i]
		if p.Window != window {
			continue
		}
		if first == nil {
			first = p
		}
		if p.Focus {
			focus = p
		}
		if p.Branch != "" && withBranch == nil {
			withBranch = p
		}
	}
	if focus != nil && focus.Branch != "" {
		return *focus, true
	}
	if withBranch != nil {
		return *withBranch, true
	}
	if focus != nil {
		return *focus, true
	}
	if first != nil {
		return *first, true
	}
	return wire.AllPane{}, false
}

// WindowVars returns the label template variables for a window: its id and
// name, and the source pane's working directory and repository root.
func WindowVars(snap *wire.Snapshot, w wire.WindowInfo) wlabel.Vars {
	v := wlabel.Vars{ID: w.ID, Name: w.Name, Named: w.Named}
	if p, ok := WindowSource(snap, w.ID); ok {
		v.Cwd, v.Root = p.Cwd, p.Root
	}
	return v
}

// Paint is one frame of the rail's own state: Off is the first item row
// painted on the rail's first line, the client's scroll offset; Hover is the
// item row the pointer rests on, -1 when none; Drop is the live drag's hint,
// nil when none; Open is the window whose git mark a float has open and OpenPane
// the pane whose own mark a float has open, both empty when none. One box at a
// time means at most one of the two is set.
type Paint struct {
	Off      int
	Hover    int
	Drop     *Drop
	Open     string
	OpenPane string
}

// Drop is the live drag's paint hint: Row is the items row the drop boundary
// rests above, Lift is the dragged window's id, LiftWs the dragged
// workspace's id (one of the two is set), and Accent is the dragged
// project's accent slot for the insertion line. A nil Drop paints a
// drag-free rail.
type Drop struct {
	Row    int
	Lift   string
	LiftWs string
	Accent int
}

// RailItems flattens a snapshot into sidebar rows in the server's order: a
// workspace row, then per window a Window row, that window's note row when it
// has a message and is unfolded, and its pane rows when it is unfolded. A gap
// row separates workspace blocks. A folded workspace hides its windows and
// panes; a folded window hides only its panes. The thin rail is a glyph
// column: one pane row per pane, in snapshot order, whatever the fold. It has
// no workspace row, no window row, no note row and no gap row. Its pane rows
// still carry their project and accent, so the bar ties them to their
// project even when no project row is drawn. Shelved panes are in no window,
// so the server lists them in All with an empty workspace and window and the
// shelf section names them below. They are skipped here, or their empty
// workspace would paint a nameless group row that folds nothing.
//
// A shelf adds one blank gap row between the tree and its header, so the
// shelf never touches the last workspace row. In bottom mode (snap.ShelfBottom)
// the list is padded with more gap rows past the tree while it still fits the
// sidebar, so the shelf section rests in the last rows above the control row.
// Padding gaps carry no project, so the project bar stops where the tree stops.
// A tree too tall to pad leaves the shelf following the list.
func RailItems(snap *wire.Snapshot) []RailItem {
	if snap == nil {
		return nil
	}
	g := railGroupOf(snap)
	if layout.RailCompact(snap.Rail) {
		return railItemsThin(snap, g)
	}
	var out []RailItem
	c := railCursor{}
	for _, p := range snap.All {
		if p.Shelf {
			continue
		}
		out = append(out, railBlockRows(snap, g, &c, p)...)
	}
	shelf := railShelfRows(g, snap)
	if len(shelf) == 0 {
		return out
	}
	if snap.ShelfBottom {
		// The shelf gap counts toward the list, so the section still ends on
		// the last paintable row with one blank row right above its header.
		out = append(out, railShelfPadding(len(out)+1, len(shelf), snap.Rows)...)
	}
	out = append(out, railShelfGap())
	return append(out, shelf...)
}

// railShelfGap is the blank row between the tree and the shelf header. It
// carries no project, so the project bar ends at the tree.
func railShelfGap() RailItem {
	return RailItem{Kind: Gap}
}

// railShelfPadding is the gap rows that push the shelf section to the last
// rows above the control row. rows is the item count already in the list,
// shelfLen the section's height and screenRows the snapshot's rows, the same
// value DrawRail and the hit tests count with: item rows run 0..screenRows-3,
// so the section's last row lands on screenRows-3 and its header above it. A
// tree that leaves no room pads nothing and the shelf follows the list.
func railShelfPadding(rows, shelfLen, screenRows int) []RailItem {
	pad := screenRows - 2 - shelfLen - rows
	if pad <= 0 {
		return nil
	}
	out := make([]RailItem, pad)
	for i := range out {
		out[i] = RailItem{Kind: Gap, Pad: true}
	}
	return out
}

// railItemsThin is the thin rail's rows: one pane row per pane, in snapshot
// order, whatever the fold. The window line has nowhere to hoist the facts to,
// so every pane in a repository says its own.
func railItemsThin(snap *wire.Snapshot, g *railGroup) []RailItem {
	seen := map[string]int{}
	out := make([]RailItem, 0, len(snap.All))
	for _, p := range snap.All {
		if p.Shelf {
			continue
		}
		row := RailPaneRow(p)
		row.Ask = g.asked[p.ID]
		row.PaneMark = p.InRepo
		if p.Project != "" {
			s, ok := seen[p.Project]
			if !ok {
				s = g.projectSlot(p.Project)
				seen[p.Project] = s
			}
			row.Project, row.ProjectAccent = p.Project, s
		}
		out = append(out, row)
	}
	return out
}

// railGroup is what a full rail reads off the snapshot before it draws: which
// pane speaks for each window, the state each group rolls up to, the number of
// workspaces in each project and the accent slot each project takes.
type railGroup struct {
	panes          map[string]int
	focus          map[string]int
	first          map[string]int
	withBranch     map[string]int
	bars           map[string][]string
	wsWindows      map[string][]string
	projWorkspaces map[string][]string
	projectCount   map[string]int
	windowState    map[string]string
	workspaceState map[string]string
	projectState   map[string]string
	slotsFor       map[string]int
	projectAccent  func(string) int
	accent         func(string) int
	asked          map[string]bool
}

// railGroupOf reads the snapshot's grouping.
func railGroupOf(snap *wire.Snapshot) *railGroup {
	g := &railGroup{
		panes:          map[string]int{},
		focus:          map[string]int{},
		first:          map[string]int{},
		withBranch:     map[string]int{},
		bars:           map[string][]string{},
		wsWindows:      map[string][]string{},
		projWorkspaces: map[string][]string{},
		projectCount:   map[string]int{},
		slotsFor:       map[string]int{},
		projectAccent:  railProjectAccents(snap),
		accent:         railAccentAllocator(),
		asked:          askPanes(snap),
	}
	railGroupCounts(snap, g)
	railGroupStates(g)
	return g
}

// railAccentAllocator returns a slot allocator. A slot is preferred by hashing
// its name. When two live names hash alike, the later one takes the next free
// slot, so no two names in a session ever share an accent.
func railAccentAllocator() func(string) int {
	used := map[int]bool{}
	return func(name string) int {
		slot := RailAccentFree(used, name)
		used[slot] = true
		return slot
	}
}

// railProjectAccents returns the slot a project's column takes. The server pins
// a slot to a project name and carries it in the snapshot, so a project keeps
// its hue when its neighbours join and leave, and the painter trusts the carried
// slot. A snapshot that predates the field carries none, and those names fall
// back to the live allocator over the snapshot's own names.
func railProjectAccents(snap *wire.Snapshot) func(string) int {
	carried := map[string]int{}
	for _, p := range snap.All {
		if p.Project == "" || !p.ProjectAccentSet {
			continue
		}
		if _, ok := carried[p.Project]; !ok {
			carried[p.Project] = p.ProjectAccent
		}
	}
	live := railAccentAllocator()
	return func(name string) int {
		if slot, ok := carried[name]; ok {
			return slot
		}
		return live(name)
	}
}

// railGroupCounts walks the snapshot once: it counts each workspace's panes,
// lists the windows of each workspace and the workspaces of each project in the
// order the snapshot lists them, and notes the pane each window draws its facts
// from. A project row names its group once, before the group's first workspace,
// and carries the number of workspaces in the group.
func railGroupCounts(snap *wire.Snapshot, g *railGroup) {
	winSeen := map[string]bool{}
	wsSeen := map[string]bool{}
	for i, p := range snap.All {
		if p.Shelf {
			continue
		}
		g.panes[p.Workspace]++
		g.bars[p.Window] = append(g.bars[p.Window], p.Status)
		if !winSeen[p.Window] {
			winSeen[p.Window] = true
			g.wsWindows[p.Workspace] = append(g.wsWindows[p.Workspace], p.Window)
		}
		if !wsSeen[p.Workspace] {
			wsSeen[p.Workspace] = true
			g.projWorkspaces[p.Project] = append(g.projWorkspaces[p.Project], p.Workspace)
			if p.Project != "" {
				g.projectCount[p.Project]++
			}
		}
		if _, ok := g.first[p.Window]; !ok {
			g.first[p.Window] = i
		}
		if p.Focus {
			g.focus[p.Window] = i
		}
		if p.Branch != "" {
			if _, ok := g.withBranch[p.Window]; !ok {
				g.withBranch[p.Window] = i
			}
		}
	}
}

// railGroupStates rolls the pane states up to the window, the workspace and the
// project. The state a group row rolls up is the worst state of its members: a
// window row the worst of its panes, a workspace row the worst of its windows, a
// project row the worst of its workspaces. A pane that never reported
// contributes nothing to the ranking, so a group of them rolls up to no state at
// all.
func railGroupStates(g *railGroup) {
	g.windowState = map[string]string{}
	for w, statuses := range g.bars {
		g.windowState[w] = railRollup(statuses)
	}
	g.workspaceState = map[string]string{}
	for ws, wins := range g.wsWindows {
		statuses := make([]string, len(wins))
		for i, w := range wins {
			statuses[i] = g.windowState[w]
		}
		g.workspaceState[ws] = railRollup(statuses)
	}
	g.projectState = map[string]string{}
	for name, wss := range g.projWorkspaces {
		statuses := make([]string, len(wss))
		for i, ws := range wss {
			statuses[i] = g.workspaceState[ws]
		}
		g.projectState[name] = railRollup(statuses)
	}
}

// source returns the pane a window's folder and git facts come from: the
// focused pane when it carries a branch, else the first pane in that window
// that carries a branch, else the focused pane, else the window's first pane.
func (g *railGroup) source(snap *wire.Snapshot, window string) (wire.AllPane, bool) {
	if i, ok := g.focus[window]; ok && snap.All[i].Branch != "" {
		return snap.All[i], true
	}
	if i, ok := g.withBranch[window]; ok {
		return snap.All[i], true
	}
	if i, ok := g.focus[window]; ok {
		return snap.All[i], true
	}
	if i, ok := g.first[window]; ok {
		return snap.All[i], true
	}
	return wire.AllPane{}, false
}

// projectSlot is the accent slot a project's column takes at the workspaces it
// still paints, and the slot a pane row takes in the thin rail.
func (g *railGroup) projectSlot(name string) int {
	if s, ok := g.slotsFor[name]; ok {
		return s
	}
	s := g.projectAccent(name)
	g.slotsFor[name] = s
	return s
}

// railCursor is where the full rail's walk over the snapshot has got to: the
// workspace and window it last drew, the project before the current one, that
// project's accent slot and whether a fold hides its rows.
type railCursor struct {
	ws, win string
	project string
	prev    string
	folded  bool
	slot    int
}

// railBlockRows appends the rows one pane entry brings: the gap and the project
// and workspace rows when it opens a new block, then the window row, its note
// row and its own pane row while the folds show them.
func railBlockRows(snap *wire.Snapshot, g *railGroup, c *railCursor, p wire.AllPane) []RailItem {
	var out []RailItem
	if p.Workspace != c.ws {
		if c.ws != "" && !c.folded {
			gap := RailItem{Kind: Gap}
			// A gap between two workspaces of one project stays inside the
			// group, so the bar runs on through it.
			if c.project != "" && p.Project == c.project {
				gap.Project, gap.ProjectAccent = c.project, c.slot
			}
			out = append(out, gap)
		}
		c.ws, c.win = p.Workspace, ""
		c.project, c.prev, c.slot = p.Project, c.project, 0
		c.folded = p.ProjectFolded
		// Projects own their column. Workspaces keep their old per-workspace
		// slot for the callers that still read it, though the rail no longer
		// paints it.
		if c.project != "" {
			c.slot = g.projectSlot(c.project)
			if c.project != c.prev {
				out = append(out, RailItem{
					Kind: Project, Text: c.project, Project: c.project,
					ProjectAccent: c.slot, Count: g.projectCount[c.project],
					State: g.projectState[c.project], Folded: c.folded,
				})
			}
		}
		// A folded project hides its workspaces, windows and panes.
		if c.folded {
			return out
		}
		name := p.WorkspaceName
		if name == "" {
			name = p.Workspace
		}
		out = append(out, RailItem{
			Kind: Workspace, Text: name, Workspace: p.Workspace,
			Count: g.panes[p.Workspace], Accent: g.accent(p.Workspace),
			Project: c.project, ProjectAccent: c.slot,
			State:  g.workspaceState[p.Workspace],
			Active: p.WorkspaceActive,
			Folded: !p.WorkspaceUnfolded,
		})
	}
	// A folded project or workspace hides its windows and their panes.
	if c.folded || !p.WorkspaceUnfolded {
		return out
	}
	if p.Window != c.win {
		c.win = p.Window
		item := railItemWindow(g, snap, c, p)
		out = append(out, item)
		if item.Message != "" && p.WindowUnfolded {
			out = append(out, railItemNote(item, p))
		}
	}
	// A folded window hides only its panes.
	if !p.WindowUnfolded {
		return out
	}
	return append(out, railItemPane(g, snap, c, p))
}

// railItemWindow is a window row. The window line takes its folder and git
// state from one pane: the focused pane, else the first pane in that window
// that carries a branch, else the window's first pane.
func railItemWindow(g *railGroup, snap *wire.Snapshot, c *railCursor, p wire.AllPane) RailItem {
	item := RailItem{
		Kind: Window, Text: p.WindowName, Window: p.Window,
		WindowName: p.WindowName, Workspace: p.Workspace,
		Project: c.project, ProjectAccent: c.slot,
		State: g.windowState[p.Window], Folded: !p.WindowUnfolded,
	}
	if src, ok := g.source(snap, p.Window); ok {
		item.Folder = RailFolder(src.Cwd, src.Root)
		item.Cwd = src.Cwd
		item.Branch = src.Branch
		item.Worktree = src.Worktree
		item.InRepo = src.InRepo
		item.Dirty = src.Dirty
		item.Added = src.Added
		item.Deleted = src.Deleted
		item.Head = src.Head
		item.HeadSubject = src.HeadSubject
		item.Upstream = src.Upstream
		item.Ahead = src.Ahead
		item.Behind = src.Behind
		item.Files = src.Files
		item.FileNames = src.FileNames
		item.Message = src.Message
	}
	item.Label = wlabel.Render(snap.WindowLabel, WindowVars(snap, wire.WindowInfo{ID: p.Window, Name: p.WindowName, Named: p.WindowNamed}))
	return item
}

// railItemNote is a window's dim second line, which carries the window row's
// message and its context.
func railItemNote(item RailItem, p wire.AllPane) RailItem {
	return RailItem{
		Kind: WindowNote, Text: item.Message, Window: p.Window,
		WindowName: p.WindowName, Workspace: p.Workspace,
		Project: item.Project, ProjectAccent: item.ProjectAccent,
		Folder: item.Folder, Cwd: item.Cwd,
	}
}

// railItemPane is a pane row under its window line. The window line already
// speaks for its source pane's repository, so only a pane whose repository root
// differs carries a mark of its own. A window whose panes share one repository
// paints exactly what it always did.
func railItemPane(g *railGroup, snap *wire.Snapshot, c *railCursor, p wire.AllPane) RailItem {
	row := RailPaneRow(p)
	row.Project, row.ProjectAccent = c.project, c.slot
	row.Ask = g.asked[p.ID]
	if p.InRepo {
		srcRoot := ""
		if src, ok := g.source(snap, p.Window); ok {
			srcRoot = src.Root
		}
		row.PaneMark = p.Root != srcRoot
	}
	return row
}

// ShelfRow is one shelved pane's rail row. The label falls back from the pane
// name to its id, and a status word alone marks an agent: a shelved pane
// carries no app through the snapshot's pane entry.
func ShelfRow(p wire.PaneInfo) RailItem {
	label := p.Name
	if label == "" {
		label = p.ID
	}
	return RailItem{
		Kind: Shelf, Text: label, Pane: p.ID, PaneName: p.Name,
		Status: p.Status,
		Agent:  p.Status != "" && p.Status != "unknown",
		Gate:   p.Kind != "",
	}
}

// RailPaneRow is the pane row both rails draw. The label falls back from the
// pane name to its app to its id. The row carries the pane's own git facts, as
// a window row carries its source pane's, so a facts box opened from the row
// reads the pane it describes. Folder is the pane's folder below its repository
// root, which is the name that box takes.
func RailPaneRow(p wire.AllPane) RailItem {
	label := p.Name
	if label == "" {
		label = p.App
	}
	if label == "" {
		label = p.ID
	}
	return RailItem{
		Kind: Pane, Text: label, Pane: p.ID, PaneName: p.Name,
		Window: p.Window, WindowName: p.WindowName, Workspace: p.Workspace,
		Status: p.Status, Agent: p.Agent, Focus: p.Focus, App: p.App,
		Gate:   p.Kind != "",
		Folder: RailFolder(p.Cwd, p.Root), Cwd: p.Cwd,
		Branch: p.Branch, Worktree: p.Worktree, InRepo: p.InRepo,
		Dirty: p.Dirty, Added: p.Added, Deleted: p.Deleted,
		Head: p.Head, HeadSubject: p.HeadSubject, Upstream: p.Upstream,
		Ahead: p.Ahead, Behind: p.Behind, Files: p.Files, FileNames: p.FileNames,
	}
}

// RailPaneItem returns the row a pane's git facts are read from, and false when
// the snapshot no longer carries the pane. It builds the row the pane would get
// whether or not the rail draws it: a folded window hides its pane rows, and a
// box a window mark opened still reads its source pane.
func RailPaneItem(snap *wire.Snapshot, pane string) (RailItem, bool) {
	if snap == nil || pane == "" {
		return RailItem{}, false
	}
	for _, p := range snap.All {
		if p.ID == pane {
			return RailPaneRow(p), true
		}
	}
	return RailItem{}, false
}
