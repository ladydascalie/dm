package dispatch

import (
	"context"
	"dm/internal/fleet"
	"dm/internal/plan"
	"errors"
	"time"
)

// A pin is a request. The plan may name the pane a minion should run in, because
// a pane the operator chose is where their attention already is. The pin is
// checked against the multiplexer at spawn time and abandoned if the pane is
// gone, so a stale plan degrades to a fresh split instead of a failure.

var errNoPane = errors.New("no live agent and no known pane for this minion")

func PaneExists(ctx context.Context, h fleet.Client, pane string) bool {
	_, err := h.Pane(ctx, pane)
	return err == nil
}

// LaneAsk is one request for a lane's pane: the encounter tab it joins, the
// pane the plan pins, the root pane to record, and where the split opens.
type LaneAsk struct {
	Encounter string
	Pinned    string
	Root      *string
	Cwd       string
	Ratio     float64
}

// LanePane returns the pane a minion should run in. It creates the encounter tab
// once, on the first minion that needs one, and records it through ask.Root.
func LanePane(ctx context.Context, h fleet.Client, ask LaneAsk) (string, error) {
	if ask.Pinned != "" && PaneExists(ctx, h, ask.Pinned) {
		return ask.Pinned, nil
	}
	if *ask.Root == "" {
		_, rootPane, err := h.CreateTab(ctx, "", ask.Encounter, ask.Cwd)
		if err != nil {
			return "", err
		}
		*ask.Root = rootPane
	}
	return h.SplitPane(ctx, *ask.Root, "down", ask.Cwd, ask.Ratio)
}

// StopPinned exits the agent and leaves the shell. The two interrupts must be
// separate writes with a gap: sent together, the agent coalesces them and keeps
// running, which down would then have to report as a lie.
func StopPinned(ctx context.Context, h fleet.Client, agent string) error {
	if err := h.SendKeys(ctx, agent, "ctrl+c"); err != nil {
		return err
	}
	time.Sleep(400 * time.Millisecond)
	return h.SendKeys(ctx, agent, "ctrl+c")
}

// VerifyDown re-reads the fleet before down reports. A lane that ignores the
// interrupt is still running, and counting it as stopped would be the kind of
// claim this tool refuses everywhere else.
func VerifyDown(ctx context.Context, h fleet.Client, st *plan.State, stopped, refused []string) ([]string, []string) {
	time.Sleep(500 * time.Millisecond)
	after, err := h.Agents(ctx)
	if err != nil {
		// Without the fleet there is no proof anything stopped, so nothing is
		// called stopped.
		for _, id := range stopped {
			setStatus(nil, st.SetMinion, id, "lost", "could not read the fleet, so it cannot be called stopped")
			refused = append(refused, id)
		}
		return nil, refused
	}
	var done []string
	for _, id := range stopped {
		if _, live := after[st.AgentName(id)]; live {
			setStatus(nil, st.SetMinion, id, "busy", "ignored the interrupt, still live")
			refused = append(refused, id)
			continue
		}
		done = append(done, id)
	}
	return done, refused
}

// FocusLane jumps the operator to a lane. A live agent is the exact answer: the
// multiplexer focuses the pane hosting it. With no live agent, the pane hint
// recorded at spawn is all there is, and the best move is to focus its tab.
func FocusLane(ctx context.Context, h fleet.Client, agent, hint string) error {
	if err := h.FocusAgent(ctx, agent); err == nil {
		return nil
	}
	if hint == "" {
		return errNoPane
	}
	info, err := h.Pane(ctx, hint)
	if err != nil {
		return err
	}
	if info.Tab == "" {
		return errNoPane
	}
	return h.FocusTab(ctx, info.Tab)
}

// StopLane ends a lane. A pane the operator pinned is theirs, so the agent is
// interrupted twice and its shell survives: one ctrl+c interrupts a turn, two
// exits the agent. A pane dungeon created is dungeon's to close.
func StopLane(ctx context.Context, h fleet.Client, agent, pane string, pinned bool) error {
	if pinned {
		return StopPinned(ctx, h, agent)
	}
	return h.ClosePane(ctx, pane)
}
