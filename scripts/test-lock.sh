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
# line before this run owns the lock. The descriptor is not close-on-exec, so
# the command below inherits it and the lock stays held for the whole run.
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

exec "$@"
