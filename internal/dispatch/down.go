package dispatch

import (
	"context"
	"dm/internal/fleet"
	"dm/internal/plan"
	"fmt"
	"io"
)

// down stops the fleet and leaves everything the encounter wrote. Closing a pane
// kills the lane in it, so a working lane is refused unless the operator says
// otherwise: stopping work silently is the one thing this tool must not do.

// DownOpts is one down: what to stop, how hard, and where to say it.
type DownOpts struct {
	Plan  plan.Plan
	State *plan.State
	Force bool
	Out   io.Writer
}

func Down(ctx context.Context, h fleet.Client, o DownOpts) (stopped, refused []string, err error) {
	agents, err := h.Agents(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("could not read the fleet: %w", err)
	}

	for _, m := range o.Plan.Minions {
		// The multiplexer knows the lane by the run's derived name, never the
		// bare id.
		agent := o.State.AgentName(m.ID)
		a, live := agents[agent]
		if !live {
			setStatus(o.Out, o.State.SetMinion, m.ID, "absent", "")
			continue
		}
		// A working lane is refused, and so is one the backend cannot classify:
		// closing a pane on a guess stops work silently, which is the one thing
		// this command must not do.
		if (a.Status == plan.AgentWorking || a.Status == plan.AgentUnknown) && !o.Force {
			refused = append(refused, m.ID)
			fmt.Fprintf(o.Out, "%s is %s in %s; not closing it. pass --force to stop it anyway\n",
				m.ID, a.Status, a.Pane)
			continue
		}
		if err := StopLane(ctx, h, agent, a.Pane, m.Pane != "" && m.Pane == a.Pane); err != nil {
			fmt.Fprintf(o.Out, "%s: %v\n", m.ID, err)
			continue
		}
		// The pane is closed, so the fleet says stopped whatever the state could
		// record. A refused write is printed by setStatus.
		setStatus(o.Out, o.State.SetMinion, m.ID, "absent", "")
		stopped = append(stopped, m.ID)
	}

	if len(refused) == 0 {
		if err := CloseEncounter(ctx, h, o.Plan); err != nil {
			fmt.Fprintf(o.Out, "could not close the %s workspace: %v\n", o.Plan.Encounter, err)
		}
	}
	stopped, refused = VerifyDown(ctx, h, o.State, stopped, refused)
	return stopped, refused, nil
}

func StatePathDir(statePath string) string {
	if i := len(statePath) - len("/state.json"); i > 0 && statePath[i:] == "/state.json" {
		return statePath[:i]
	}
	return statePath
}
