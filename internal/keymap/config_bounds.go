package keymap

// defaultDashboardPreview is the built-in share of the dashboard body the
// preview band takes when it opens.
const defaultDashboardPreview = 40

// defaultDashboardPeekDown is the built-in side of the dashboard preview band:
// under the table, where a wide terminal has rows to spare. A config without
// the node reports it.
const defaultDashboardPeekDown = true

// The shelf float's placement and share. A centred shelf takes
// defaultShelfSize percent of the pane area, never under minShelfSize. The
// placement defaults to centred: the shelf is a tray over the work, not a
// pane in the grid.
const (
	defaultShelfCentered = true
	defaultShelfSize     = 80
	minShelfSize         = 20
)

// defaultShelfBottom is the rail's shelf placement when the config names no
// shelf-rail node: follow, so the shelf section sits right after the tree.
const defaultShelfBottom = false

// The scroll mode column's share of the view width, in percent. The whole view
// is the default, so one pane is on screen at a time with its border filling
// the pane area. minScrollSize is the floor the parser accepts, so the operator
// can narrow the column but never ask for a sliver.
const (
	defaultScrollSize = 100
	minScrollSize     = 10
)

// defaultPaletteRows is the built-in command palette row cap.
const defaultPaletteRows = 10

// The ask float's box: ask-rows interior rows and ask-cols columns, never under
// the floor and never past the ceiling of either. The detail pane fills the rows
// the floor leaves, so a taller box reads more of a long description or preview
// before it elides.
const (
	defaultAskRows = 30
	minAskRows     = 8
	maxAskRows     = 64
	defaultAskCols = 96
	minAskCols     = 40
	maxAskCols     = 240
	// ask-split is the share of the box the detail column takes, in percent. The
	// options are labels on one row each; the detail carries the prose and the
	// previews, so it gets the larger half.
	defaultAskSplit = 60
	minAskSplit     = 20
	maxAskSplit     = 80
)

// defaultDiffCommand is the built-in command the dashboard diff key runs in a
// floating pane.
const defaultDiffCommand = "hunk diff"

// DefaultWebAddr is the listen address dm web uses when neither --addr nor the
// web-addr node names one. It is loopback: reaching the network is a choice
// the operator makes.
const DefaultWebAddr = "127.0.0.1:8099"

// defaultPadding is the built-in blank cells between a pane's border and its
// content, and maxPadding is the largest the config accepts. A pane too small
// for the padding drops it rather than going empty. The default is 0: the
// border already separates a pane from its neighbours, and a blank ring costs
// two columns and two rows on every pane. A padding change resizes every pane
// on reload, so the reflow follows.
const (
	defaultPadding = 0
	maxPadding     = 4
)

// The history window bounds in lines, the bytes a line is budgeted, and the
// pane ring bounds. historyLineBytes is the average a terminal row costs, so
// the default 10000 lines is 2.5 MiB and historyFloorBytes keeps every pane at
// today's 512 KiB ring. The 32768 line maximum is the 8 MiB cap exactly.
const (
	defaultHistoryLines = 10000
	minHistoryLines     = 100
	maxHistoryLines     = 32768
	historyLineBytes    = 256
	historyFloorBytes   = 512 << 10
	historyMinBytes     = 64 << 10
	historyMaxBytes     = 8 << 20
)
