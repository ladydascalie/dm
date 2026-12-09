package sin

import (
	"context"
	"errors"
	"os/exec"
)

// Runner is where a command actually runs. The harness never forks the work
// itself: the runner decides whether a command lands in a host's pane or in a
// plain child process.
type Runner interface {
	// Exec runs one command line and returns its output and exit code. A
	// non-zero exit is the output's business, not an error.
	Exec(ctx context.Context, cmdline string) (out string, code int, err error)
}

// ShelfRunner is a Runner that can also start a command in its own pane, so
// work that outlives the turn has a home. The shelf tool is registered only for
// one.
type ShelfRunner interface {
	Runner
	Shelf(ctx context.Context, cmdline string) (pane string, err error)
}

// LocalRunner runs a command as a child process in Root. It is the default, and
// it is inert by design: a harness with no host still runs, and tests need no
// pane.
type LocalRunner struct {
	Root string
}

// Exec runs the command line with /bin/sh -lc in Root.
func (l LocalRunner) Exec(ctx context.Context, cmdline string) (string, int, error) {
	cmd := exec.CommandContext(ctx, "/bin/sh", "-lc", cmdline)
	cmd.Dir = l.Root
	out, err := cmd.CombinedOutput()
	if err == nil {
		return string(out), 0, nil
	}

	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return string(out), exit.ExitCode(), nil
	}
	if ctx.Err() != nil {
		return string(out), -1, ctx.Err()
	}
	return string(out), -1, err
}
