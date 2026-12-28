package sin

import (
	"context"
	"errors"
	"os/exec"
	"syscall"
	"time"

	"dm/internal/pidsig"
)

// runnerWaitDelay is how long a command's pipes may stay open after the child
// has gone or the context has ended. A grandchild that outlived the kill can
// hold the output pipe indefinitely, so this is the backstop that keeps the
// bound honest. One second, not zero: an ordinary command whose output is still
// draining must be allowed to finish writing it.
const runnerWaitDelay = time.Second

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
	// The child gets its own process group, so a cancel can take the whole tree
	// it spawned. Killing the direct child alone leaves its grandchildren alive
	// and holding the output pipe open, and CombinedOutput then waits for an EOF
	// that never comes: a 2 second bound measured 12 seconds on `sleep 12; echo
	// done`, because -sh forked the sleep instead of exec'ing it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// The group id is the child's pid, and the pid is read here rather than
		// from the Process later: os.Process.Release sets Pid to -1, and -1 as a
		// group id would signal every process this user owns.
		pid := cmd.Process.Pid
		err := pidsig.SignalGroup(pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			// The group is already gone, so nothing is left to kill. Reporting
			// it as a success lets the caller see the context's own error.
			return nil
		}
		return err
	}
	// A grandchild that left the group can still hold the pipe after the kill.
	// WaitDelay is the backstop: once the delay passes, Wait closes the pipes
	// and returns, so no orphan can hold the bound open. It is one second and
	// not zero, because a pipe that is already draining must be allowed to
	// finish: the ordinary command that wrote its output and exited keeps every
	// byte of it.
	cmd.WaitDelay = runnerWaitDelay
	out, err := cmd.CombinedOutput()
	// A command that exited cleanly but left a background child holding the pipe
	// ends in ErrWaitDelay, with a zero status. That is a successful command
	// with an output that arrived late, not a failure.
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
		return string(out), 0, nil
	}
	if err == nil {
		return string(out), 0, nil
	}

	var exit *exec.ExitError
	if errors.As(err, &exit) {
		// A process the cancel signal killed reports status -1, which is no
		// exit code at all. On a deadline that is the context's own error, so
		// the caller reads a timeout rather than a command that failed.
		if ctx.Err() != nil && exit.ExitCode() == -1 {
			return string(out), -1, ctx.Err()
		}
		return string(out), exit.ExitCode(), nil
	}
	if ctx.Err() != nil {
		return string(out), -1, ctx.Err()
	}
	return string(out), -1, err
}
