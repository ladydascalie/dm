package cli

import (
	"context"
	"fmt"
	"os"
	"time"

	"dm/internal/sinview"
)

// runSinVerb opens the sin view: one static conversation frame on dm's engine.
// It reads nothing from the session, so the parse only resolves the name the
// header shows and the one-frame switch.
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
		// The frame is static: no state behind it changes on a tick, so a short
		// interval repaints for nothing.
		Interval: time.Hour,
		Out:      os.Stdout,
		ErrOut:   os.Stderr,
	})
	if code != 0 {
		return fmt.Errorf("sin: exited %d", code)
	}
	return nil
}
