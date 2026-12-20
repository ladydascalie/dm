package sinview

// The tool gate's command: /gate reports the gate for this repository and
// turns it on or off. There is no picker here, because the gate has two states
// and one count, so the report is one notice and the toggle is one word.
//
// The toggle writes the repository's allowlist, and the session hashes that
// file at start so a store written under a running turn is caught. So /gate is
// not a read command: a turn in flight refuses it, the way it refuses /model
// and /key, and the toggle lands between turns or it does not land.

import (
	"fmt"
	"strconv"
	"strings"

	"dm/internal/sin"
)

// gateRepoer is a loop that can also name the repository its allowlist belongs
// to: the normalized git origin upstream. The gate is keyed by that identity,
// so the report names it. A loop that implements gater alone still reports the
// toggle and the count.
type gateRepoer interface {
	GateRepo() string
}

// openGate is /gate. With no argument it reports one notice: off, or on with
// the repository and the calls already allowed. With "on" or "off" it writes
// the toggle and then reports the same sentence, so the operator reads the
// state the write left behind and not a promise about it. Any other argument
// is refused, naming the two words that exist: a third word that changed
// nothing would be a command that lied about what it did.
func (m *model) openGate(arg string) {
	g, why, ok := m.canGate()
	if !ok {
		m.notice, m.noticeErr = why, true
		return
	}
	switch arg {
	case "":
	case "on":
		if err := g.SetGate(true); err != nil {
			m.notice, m.noticeErr = "gate: "+err.Error(), true
			return
		}
	case "off":
		if err := g.SetGate(false); err != nil {
			m.notice, m.noticeErr = "gate: "+err.Error(), true
			return
		}
	default:
		m.notice, m.noticeErr = "gate wants on or off, got "+strconv.Quote(arg), true
		return
	}
	if arg != "" {
		m.reportGateKind()
	}
	m.notice, m.noticeErr = gateNotice(g), false
}

// reportGateKind re-sends the pane status after the toggle, so dm learns that
// the pane is gated, or is not, now and not at the next turn boundary. It is
// the same channel announceReady writes through, so the toggle and the startup
// report cannot disagree about the kind: the frame takes the gate as it stands
// when the frame is written, which is the state the toggle just left.
//
// The /gate command already refused a turn in flight, so no turn is running
// here and the idle state is the honest one. A view with no channel, as a
// headless or one-frame run has, reports nothing to nobody.
func (m *model) reportGateKind() {
	if m.statusHooks == nil {
		return
	}
	m.statusHooks.Status(sin.StateIdle, "")
}

// canGate is the one gate every door into /gate asks: the typed command and
// the argument both. A turn in flight refuses it, because the file the write
// would touch is the one the running session hashed. A loop with no gate
// surface has nothing to toggle, which is the same refusal /key and /fold give.
func (m *model) canGate() (gater, string, bool) {
	if m.agent == nil {
		return nil, "no session open", false
	}
	g, ok := m.agent.(gater)
	if !ok {
		return nil, "this session cannot gate tool calls", false
	}
	if m.busy {
		return nil, "busy: finish or esc first", false
	}
	return g, "", true
}

// gateNotice is the gate's state as one sentence: off, or on with the
// repository and the count of calls already allowed. The toggle answers with
// this same sentence, so a report and a toggle cannot say two different
// things about one store.
func gateNotice(g gater) string {
	if !g.GateOn() {
		return "gate off"
	}
	parts := []string{"gate on"}
	if r, ok := g.(gateRepoer); ok && r.GateRepo() != "" {
		parts = append(parts, r.GateRepo())
	}
	return fmt.Sprintf("%s, %d allowed", strings.Join(parts, ", "), g.AllowCount())
}

// gateLabel is the header's gate field while the gate is on, and empty when it
// is off. The count is the calls this repository already allows, so the header
// says what a run will still ask about.
func (m *model) gateLabel() string {
	g, ok := m.agent.(gater)
	if !ok || !g.GateOn() {
		return ""
	}
	return fmt.Sprintf("gate %d", g.AllowCount())
}
