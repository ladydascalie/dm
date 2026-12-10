package sin

import (
	"context"
	"errors"
	"os/exec"
	"time"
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

// PaneRunner is a Runner whose session owns one pane that outlives a turn. The
// script bridge runs there, because a script outlives the call that started it.
// Pane adopts the pane the log names, so a restart finds the same shell.
type PaneRunner interface {
	Runner
	// Pane returns the session's pane id, creating the pane when it is absent.
	Pane(ctx context.Context) (pane string, err error)
	// Write sends one line, with its Enter, into the pane and does not wait.
	Write(ctx context.Context, line string) error
	// Interrupt sends ctrl-c into the pane.
	Interrupt(ctx context.Context) error
}

// PaneWait is how a pane's wait ended: the command's exit code when the pane
// could observe one, the reason the wait ended, and whether the timeout fired
// before the command did.
type PaneWait struct {
	Pane     string
	Exit     int
	Observed bool
	Reason   string
	TimedOut bool
}

// PaneScreen is a PaneRunner that can show a pane's screen and wait on a
// command. The pane tool is registered only for one, because a runner with no
// pane has no screen to read and no command to wait on.
type PaneScreen interface {
	PaneRunner
	// ReadPane returns a pane's screen, or its history above the screen when
	// scrollback is set. An empty target names the session's own pane.
	ReadPane(ctx context.Context, target string, lines int, scrollback bool) (string, error)
	// WaitPane waits for the pane's command to end and reports how it ended.
	WaitPane(ctx context.Context, target string, timeout time.Duration) (PaneWait, error)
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
