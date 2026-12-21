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
# The bash holder line also carries child=<pid> and cstart=<starttime>: the
# command this wrapper started and its /proc starttime. Both come before cmd=,
# and the Go reader (suitelock.go readHolder) ignores both keys and keeps
# parsing pid, at and cmd as before, so the two sides agree on the fields they
# share.
#
# That pair closes the one window the child form opens. flock drops with the
# wrapper shell, so `kill -9 <wrapper pid>` leaves the command running as an
# orphan with the lock free, and the next run would start a second suite beside
# it. So a run that has just taken the lock reads the previous holder line and,
# when its child is still alive and still the same process (same pid, same
# starttime), refuses and names the orphan to kill. pid plus starttime is the
# identity: a reused pid has a later starttime, and cmdline alone would be
# wrong because a shebang rewrites argv (`sh -c 'sleep 5'` shows `sleep 5`). A
# dead child, a pid that now names another process, a line with no child field
# (the Go side's), or a host with no /proc is the normal path: take the lock
# and run.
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

# holder_line prints the current holder line, newline stripped. A missing or
# unreadable file is an empty line, which every caller reads as "no holder".
holder_line() {
	tr -d '\n' <"$lock_path" 2>/dev/null || true
}

# field_of prints the value of one key from a holder line: field_of "pid=1 at=2" at -> 2.
# It takes the first match, and the bash side writes its own fields before cmd=,
# so a command argument that happens to read child=99 cannot be mistaken for it.
field_of() {
	local line=$1 key=$2 field
	local -a fields=()
	# read -ra is the parse here: the holder line is space separated, and a word
	# split without glob expansion keeps a command argument holding * or ? from
	# matching files in the working directory. It works on bash 3.2 too.
	read -ra fields <<<"$line"
	for field in "${fields[@]}"; do
		case $field in
		"$key"=*)
			printf '%s' "${field#*=}"
			return 0
			;;
		esac
	done
	return 0
}

# starttime_of prints field 22 of /proc/<pid>/stat, the process's start time in
# clock ticks since boot. The comm field in brackets may hold spaces and
# parentheses, so the parse starts after the last ') '.
starttime_of() {
	local pid=$1 stat rest
	local -a fields=()
	[ -r "/proc/$pid/stat" ] || return 0
	stat=$(cat "/proc/$pid/stat" 2>/dev/null) || return 0
	rest=${stat##*) }
	read -ra fields <<<"$rest"
	printf '%s' "${fields[19]}"
	return 0
}

# orphan_alive reports whether pid is still the process that recorded start,
# and still running rather than a zombie. kill -0 alone would match a reused
# pid, so the starttime is the identity.
orphan_alive() {
	local pid=$1 want=$2 stat rest
	local -a fields=()
	[ -r "/proc/$pid/stat" ] || return 1
	kill -0 "$pid" 2>/dev/null || return 1
	stat=$(cat "/proc/$pid/stat" 2>/dev/null) || return 1
	rest=${stat##*) }
	read -ra fields <<<"$rest"
	case ${fields[0]} in
	Z | X) return 1 ;;
	esac
	[ "${fields[19]}" = "$want" ]
}

# cmdline_of prints a process's command line for a refusal message.
cmdline_of() {
	[ -r "/proc/$1/cmdline" ] || return 0
	tr '\0' ' ' <"/proc/$1/cmdline" 2>/dev/null | sed 's/[[:space:]]*$//'
}

# fd 9 is the lock descriptor. >> so opening the file never truncates a holder's
# line before this run owns the lock. This shell holds fd 9 for the whole run;
# the command runs as a child with that descriptor closed, so nothing it spawns
# can inherit the lock and keep holding it after the run ends.
exec 9>>"$lock_path"

if flock -n -x 9; then
	:
elif [ "$wait" = "0" ] || [ "$wait" = "0s" ]; then
	printf 'test-lock: the suite lock is held: %s; unset TEST_LOCK_WAIT to wait for it\n' \
		"$(holder_line)" >&2
	exit 1
else
	printf 'test-lock: waiting for the suite lock: %s\n' "$(holder_line)" >&2
	if ! flock -x -w "$wait" 9; then
		printf 'test-lock: gave up after %ss waiting for %s\n' "$wait" "$(holder_line)" >&2
		exit 1
	fi
fi

# Now that the lock is ours, check the previous holder's line for an orphan: a
# command that outlived its wrapper, because kill -9 on the wrapper pid frees
# flock but leaves the command running. If its child is alive and still that
# same process, refuse rather than start a second suite beside it.
prev=$(holder_line)
orphan_pid=$(field_of "$prev" child)
orphan_start=$(field_of "$prev" cstart)
if [ -n "$orphan_pid" ] && [ -n "$orphan_start" ] && orphan_alive "$orphan_pid" "$orphan_start"; then
	printf 'test-lock: refusing: the previous holder left an orphan still running: pid %s (%s).\n' \
		"$orphan_pid" "$(cmdline_of "$orphan_pid")" >&2
	printf 'test-lock: it kept the suite lock until its wrapper died; kill %s and run again.\n' \
		"$orphan_pid" >&2
	exit 1
fi

# Run the command as a child with fd 9 closed. Closing it in this shell instead
# (exec 9>&- or exec "$@" 9>&-) would drop the lock: flock(2) holds it while any
# descriptor on the file stays open, and this shell is the one that must keep
# it. Leaving fd 9 open in the command is the bug round 1 found: a daemon a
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

# Now the child pid is known, write this run's holder line: the same three
# fields the Go side writes, plus the child and its starttime. A separate open
# with > so the previous holder's line is replaced, not appended to.
#
# 2>/dev/null on the block: the command substitution here is the first place
# bash notices a child that has already died by a signal, and it prints a job
# line ("line N: PID Killed ...") on stderr when it does. That is why the
# redirect sits on the block and not only on the wait below.
{
	holder="pid=$$ child=$child cstart=$(starttime_of "$child") at=$(date +%s) cmd=$*"
	printf '%s\n' "$holder" >"$lock_path"
} 2>/dev/null

# 2>/dev/null again: a child killed by a signal makes bash print a job line on
# stderr as the wait reaps it, and the exit status below already carries that
# fact. The status is re-reported from $?, so a signal death still exits 137.
status=0
wait "$child" 2>/dev/null || status=$?
exit "$status"
