package planview

import (
	"context"
	"time"

	"dm/internal/plan"
	"dm/internal/tui"
)

// The fleet view is a renderer over FleetModel. The list reads no plan and no
// state of its own: every fact on screen is in the model, and the only live
// read is the selected lane's preview on the refresh tick. An opened encounter
// is the exception: it keeps a whole viewModel, refreshed on the same tick, so
// the split shows the encounter view's own facts and not a copy of them.
//
// The frame is the runtime's: the table paints segment runs into a Screen, the
// columns are measured by cells, and the keys are the runtime's decoded tui.Key
// events. Deferred work is a fleetCmd, so the loop that runs it is not this
// file's business. frame.go carries the one bridge still left: the program's
// tea.Model entry points, which run.go needs and which run-port deletes.

const (
	fleetSectionWorking = iota
	fleetSectionBlocked
	fleetSectionReady
	fleetSectionFailed
	fleetSectionSettled
)

// Sections in screen order. WORKING leads because the live lane is what an
// operator is watching, and a failed verdict is history: the fix that answered
// it never rewrites the failed unit, so failures would otherwise own the screen.
// FAILED and SETTLED fold to one row per encounter.
var fleetSectionDefs = []struct {
	label    string
	status   string
	folded   bool
	foldStat string // the status a folded summary carries, empty when it never folds
}{
	{"WORKING", "working", false, ""},
	{"BLOCKED", "blocked", false, ""},
	{"READY", "ready", false, ""},
	{"FAILED", "failed", true, "failed"},
	{"SETTLED", "done", true, "done"},
}

type fleetItem struct {
	row       plan.FleetRow
	encounter string
	label     string
	status    string
	summary   bool
	fold      string // the fold key a summary toggles, empty on a unit row
	broken    bool
	live      bool
	count     int
	err       string
	lastTouch time.Time
}

func fleetRowKey(row plan.FleetRow) string {
	return "row\x00" + row.Encounter + "\x00" + row.ID
}

func fleetItemKey(it fleetItem) string {
	if it.summary {
		return "summary\x00" + it.fold
	}
	if it.broken {
		return "broken\x00" + it.encounter
	}
	return fleetRowKey(it.row)
}

type fleetMsg struct {
	model         plan.FleetModel
	keep          string
	preview       string
	previewHeader string
	previewErr    string
	at            time.Time
}

type fleetNoticeMsg struct {
	text string
	err  error
}

// fleetEvent is one read's answer, wrapped so a read can report any of the
// fleet's messages without the loop naming their types.
type fleetEvent struct{ msg any }

// fleetCmd is what a key or a tick asks the loop to do. Exactly one field is
// set; the zero value is nothing to do. A read runs off the key path, a process
// runs on the terminal, and quit ends the view.
type fleetCmd struct {
	read func() fleetEvent
	exec *tui.Exec
	quit bool
}

type fleetViewModel struct {
	interval time.Duration
	backend  string
	session  Session
	cache    *plan.FleetCache
	run      plan.CommandRunner
	// roots is every repo the aggregate spans, called once per refresh so a repo
	// that starts a plan after the view opens appears without a restart. Nil
	// reads the working directory's nearest .dungeon.
	roots func() []string
	// running drops every encounter with no unit in play.
	running bool

	model  plan.FleetModel
	err    error
	notice string
	// loading is set while the scan that fills model is in flight: the frame
	// says so in one line rather than claiming an empty fleet.
	loading bool
	// modelAt is when the shown snapshot was built. It is the only clock the
	// view holds, and the honest age of every fact the model carries.
	modelAt time.Time

	overlay string // "", "detail" or "actions"
	action  int

	expanded map[string]bool

	// plan is the encounter opened under the fleet, nil when closed. focus is
	// "fleet" or "plan": the plan keeps the whole viewModel, so the innards of
	// a running encounter are one enter away and need no second process.
	plan        *viewModel
	planName    string
	planLoading bool
	want        string
	focus       string

	cursor int

	preview       string
	previewHeader string
	previewErr    string

	width  int
	height int
}

// fleetViewSpec is how the fleet view is opened: its tick, its backend, and the
// roots and filter the aggregate reads. A nil Roots is the model's default.
type fleetViewSpec struct {
	Interval time.Duration
	Backend  string
	Roots    func() []string
	Running  bool
}

func newFleetViewModel(spec fleetViewSpec) fleetViewModel {
	return fleetViewModel{
		interval: spec.Interval,
		backend:  spec.Backend,
		roots:    spec.Roots,
		running:  spec.Running,
		cache:    &plan.FleetCache{},
		expanded: map[string]bool{},
		width:    120,
		height:   30,
	}
}

// callRoots calls a roots function, nil-safe: a nil one is the model's own
// default, the working directory's nearest .dungeon. A roots read that fails is
// the caller's to answer with an empty, non-nil slice, which the model reads as
// no plans.
func callRoots(roots func() []string) []string {
	if roots == nil {
		return nil
	}
	return roots()
}

// refresh builds the snapshot read. The loop runs it off the key path and hands
// the fleetMsg back through update: this file starts no goroutine.
func (m fleetViewModel) refresh() fleetCmd {
	backend, keep := m.backend, m.selectedKey()
	expanded := m.expanded
	cache, run := m.cache, m.run
	roots, running := m.roots, m.running
	return fleetCmd{read: func() fleetEvent {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		// The roots are read per scan, not at open: a repo that starts a plan
		// while the view is up appears on the next tick.
		model := plan.BuildFleetModel(ctx, plan.FleetOptions{
			Roots:       callRoots(roots),
			RunningOnly: running,
			Run:         run,
			Cache:       cache,
		})
		at := time.Now()
		if keep == "" {
			keep = fleetFirstKey(model, expanded)
		}
		var preview, header, previewErr string
		// The plan pane owns the rows the preview would use, so skip the pane
		// capture while it is open and pay for it again once the split closes.
		if m.plan == nil {
			preview, header, previewErr = fleetPreview(ctx, m.session, backend, model, keep)
		}
		return fleetEvent{msg: fleetMsg{
			model:         model,
			keep:          keep,
			preview:       preview,
			previewHeader: header,
			previewErr:    previewErr,
			at:            at,
		}}
	}}
}

// update applies one message the loop feeds back and returns the work that
// message asks for.
func (m fleetViewModel) update(msg any) (fleetViewModel, []fleetCmd) {
	switch msg := msg.(type) {
	case fleetEvent:
		return m.update(msg.msg)

	case fleetMsg:
		m.loading = false
		m.model = msg.model
		if msg.keep == "" {
			msg.keep = fleetFirstKey(msg.model, m.expanded)
		}
		m.rebuildOrder(msg.keep)
		m.preview = msg.preview
		m.previewHeader = msg.previewHeader
		m.previewErr = msg.previewErr
		m.modelAt = msg.at
		m.err = nil
		return m, nil

	case refreshedMsg:
		// The plan pane's own loads arrive here. The fleet model sends fleetMsg,
		// so the two never mix.
		if m.plan == nil {
			return m, nil
		}
		*m.plan = m.plan.applyRefresh(msg)
		m.planLoading = false
		if m.want != "" {
			m.plan.rebuildOrder(m.want)
			m.want = ""
		}
		return m, nil

	case fleetNoticeMsg:
		if msg.err != nil {
			m.notice = msg.text + ": " + msg.err.Error()
		} else {
			m.notice = msg.text
		}
		return m, nil

	case tui.Key:
		return m, m.key(msg)
	}
	return m, nil
}

// onTick is one refresh tick: the fleet's snapshot and the open plan's, on the
// same tick so the split never drifts against itself. The loop owns the timer.
func (m fleetViewModel) onTick() (fleetViewModel, []fleetCmd) {
	cmds := []fleetCmd{m.refresh()}
	if cmd := m.planCmd(); cmd.read != nil {
		cmds = append(cmds, cmd)
	}
	return m, cmds
}
