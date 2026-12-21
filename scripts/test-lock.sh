#!/usr/bin/env bash
# test-lock.sh runs a command under the machine-wide suite lock, so two test
# suite runs cannot overlap.
#
#   scripts/test-lock.sh make test
#   scripts/test-lock.sh go test ./...
#
# The lock is an exclusive flock(1) on the same file the Go side takes:
# internal/testutil/suitelock.go SuiteLockPath, <DM_STATE>/test.lock. Both sides
# write and read the same holder line (pid, when it was taken, the command), so
# a waiter on either side names the holder the same way. flock(1) is in
# util-linux on every Linux and in macOS as well, and flock(2) is behind it, so
# the lock is the same kind the Go side takes. Where flock(1) is absent the
# command runs unlocked with a one-line warning, never silently.
#
# TEST_LOCK_WAIT sets the wait in seconds, matching the Go side: unset is a
# ten-minute bound, and 0 refuses at once, naming the holder and saying how to
# wait.
set -euo pipefail

if [ "$#" -eq 0 ]; then
	printf 'usage: scripts/test-lock.sh <command> [args...]\n' >&2
	exit 2
fi

# The state root, resolved the way internal/paths.StateDir resolves it: DM_STATE
# first, then XDG_STATE_HOME/dm, then ~/.local/state/dm. A test can move it, so
# a test never locks the operator's run.
if [ -n "${DM_STATE:-}" ]; then
	state=$DM_STATE
elif [ -n "${XDG_STATE_HOME:-}" ]; then
	state=$XDG_STATE_HOME/dm
else
	state=$HOME/.local/state/dm
fi
lock_path=$state/test.lock
mkdir -p "$(dirname "$lock_path")"

if ! command -v flock >/dev/null 2>&1; then
	printf 'test-lock: flock(1) is absent, so this suite run is unlocked and may overlap another\n' >&2
	exec "$@"
fi

wait=${TEST_LOCK_WAIT:-600}

# The holder line names what a waiter on either side reads: the same three
# fields internal/testutil/suitelock.go writes.
holder="pid=$$ at=$(date +%s) cmd=$*"

# fd 9 is the lock descriptor. >> so opening the file never truncates a holder's
# line before this run owns the lock. This shell holds fd 9 for the whole run;
# the command runs as a child with that descriptor closed, so nothing it spawns
# can inherit the lock and keep holding it after the run ends.
exec 9>>"$lock_path"

if flock -n -x 9; then
	:
elif [ "$wait" = "0" ] || [ "$wait" = "0s" ]; then
	printf 'test-lock: the suite lock is held: %s; unset TEST_LOCK_WAIT to wait for it\n' \
		"$(tr -d '\n' <"$lock_path" 2>/dev/null || true)" >&2
	exit 1
else
	printf 'test-lock: waiting for the suite lock: %s\n' \
		"$(tr -d '\n' <"$lock_path" 2>/dev/null || true)" >&2
	if ! flock -x -w "$wait" 9; then
		printf 'test-lock: gave up after %ss waiting for %s\n' "$wait" \
			"$(tr -d '\n' <"$lock_path" 2>/dev/null || true)" >&2
		exit 1
	fi
fi

# Now that the lock is ours, write this run's holder line. It is a separate open
# with > so the previous holder's line is replaced, not appended to.
printf '%s\n' "$holder" >"$lock_path"

# Run the command as a child with fd 9 closed. Closing it in this shell instead
# (exec 9>&- or exec "$@" 9>&-) would drop the lock: flock(2) holds it while any
# descriptor on the file stays open, and this shell is the one that must keep
# it. Leaving fd 9 open in the command is the bug the review found: a daemon a
# locked command spawns inherits the descriptor, holds the lock past the run,
# and every later make test waits the full ten minutes behind a dead run.
#
# The command is a child rather than an exec, so this shell stays alive to hold
# the lock. A signal sent to this pid alone therefore lands on this shell and
# not on the command, which would orphan it; the trap forwards it, so killing
# the wrapper kills the run the way the exec form did.
child=0
forward() {
	trap - TERM INT HUP
	if [ "$child" -gt 0 ]; then
		kill -TERM "$child" 2>/dev/null || true
		wait "$child" 2>/dev/null || true
	fi
	exit 143
}
trap forward TERM INT HUP

# <&0 because bash points a background command's stdin at /dev/null unless it
# is redirected: without it a wrapped `cat` or `go test -v` reading stdin
# would get EOF at once. The other descriptors are inherited as they were.
"$@" 9>&- <&0 &
child=$!
status=0
wait "$child" || status=$?
exit "$status"
