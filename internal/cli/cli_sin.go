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
	if err := c.extraArg(0); err != nil {
		return err
	}
	code := sinview.Run(context.Background(), sinview.Options{
		Once:    c.once,
		Session: c.session,
		// The flag sets this run's allowance; zero leaves the config to decide.
		Rounds: c.rounds,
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
		},
	})
	if code != 0 {
		return fmt.Errorf("sin: exited %d", code)
	}
	return nil
}
