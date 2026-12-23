package cli

import (
	"context"
	"fmt"
	"os"
	"time"

	"dm/internal/sinview"
)

// runSinVerb opens the sin view: a live conversation over sin's session log.
// The view loads sin's config and prompts and builds the agent; the parse only
// resolves the session name and the switches. A headless switch answers one
// section instead of drawing, so a pipe or a script never needs the screen.
func runSinVerb(root string, args []string) error {
	c := newFlagsAt(root, "sin")
	if err := c.parse(args); err != nil {
		return err
	}
	// The debug door takes three positionals: server, tool, arguments. Every
	// other switch takes none.
	var call *sinview.MCPCall
	if c.mcpCall {
		if len(c.args) != 3 {
			return fmt.Errorf("sin: --mcp-call wants a server, a tool and a JSON object")
		}
		call = &sinview.MCPCall{Server: c.args[0], Tool: c.args[1], Args: c.args[2]}
	} else if err := c.extraArg(0); err != nil {
		return err
	}
	// sin's -s names one of sin's logs, not a dm session, so an absent flag is
	// passed on as absent: the view mints a fresh log for a run that writes, and
	// reports the workspace's last log for one that reads. DM_SESSION is a dm
	// session and decides nothing here.
	session := ""
	if c.sessionFlag {
		session = c.session
	}
	code := sinview.Run(context.Background(), sinview.Options{
		Once:    c.once,
		Session: session,
		Resume:  c.resume,
		// The flag sets this run's allowance; zero leaves the config to decide.
		Rounds: c.rounds,
		// The flag sets the timebox the model reads in its harness line; zero
		// is no timebox.
		Timebox: c.timebox,
		// An answer streams in between ticks, so the tick is short while a turn
		// runs. An idle frame costs one repaint per tick with nothing changed.
		Interval: 50 * time.Millisecond,
		Out:      os.Stdout,
		ErrOut:   os.Stderr,
		Headless: sinview.Headless{
			OneShot: c.oneShot,
			Prompt:  c.promptReport,
			Stats:   c.statsPrint,
			Config:  c.configPrint,
			Tools:   c.toolsPrint,
			Skills:  c.skillsPrint,
			MCP:     c.mcpPrint,
			Routes:  c.routesPrint,
			MCPCall: call,
		},
	})
	if code != 0 {
		return fmt.Errorf("sin: exited %d", code)
	}
	return nil
}
