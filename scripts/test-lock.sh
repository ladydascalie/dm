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
# The child pid cannot be written before the child exists, so the line has two
# phases to close the last gap: `phase=start` (the wrapper's own pid and
# starttime, no child yet) is written before the child starts, and the final
# `phase=run child=<pid> cstart=<starttime>` line replaces it once the child
# exists. A `kill -9` on the wrapper inside that window leaves a phase=start
# line whose wrapper is dead, and the next run fails closed on it: it refuses,
# says an earlier run may have left an orphan, and says how to check. A clean
# run always ends with its phase=run line (or a cleared phase=idle line from
# the trap when no child had started), so the ambiguous shape only appears
# after a kill in the gap.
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

# started is when this wrapper began, in unix seconds. Both holder lines carry
# it as at=, so a refusal names the time an earlier run started.
started=$(date +%s)

# cmd is the wrapped command line as the holder line records it. It is captured
# here because $* inside the trap function is the function's own argument list,
# which is empty.
cmd=$*

# holder_line prints the current holder line, newline and padding spaces
# stripped. A missing or unreadable file is an empty line, which every caller
# reads as "no holder".
holder_line() {
	tr -d '\n' <"$lock_path" 2>/dev/null | sed 's/[[:space:]]*$//' || true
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
	# $(<file) is a builtin read, no fork: this sits inside the window between
	# the child starting and its pid being written down, so every fork there
	# widens it.
	stat=$(<"/proc/$pid/stat") || return 0
	rest=${stat##*) }
	read -ra fields <<<"$rest"
	printf '%s' "${fields[19]}"
	return 0
}

# orphan_is_orphan reports whether the recorded child is still running, so the
# caller must refuse. Three answers:
#   pid dead, or a zombie          -> no orphan: the child is gone.
#   pid alive, start recorded      -> orphan when /proc's starttime matches the
#                                     recorded one, a reused pid when it does not.
#   pid alive, start empty/missing -> orphan: fail closed. An instant command
#                                     leaves cstart empty, so a stale line can
#                                     name a live pid with no starttime to check
#                                     it against; refuse rather than skip.
# The zombie check comes first: a zombie has exited and only waits to be reaped.
orphan_is_orphan() {
	local pid=$1 want=$2 stat rest
	local -a fields=()
	kill -0 "$pid" 2>/dev/null || return 1
	[ -r "/proc/$pid/stat" ] || return 1
	stat=$(<"/proc/$pid/stat") || return 1
	rest=${stat##*) }
	read -ra fields <<<"$rest"
	case ${fields[0]} in
	Z | X) return 1 ;;
	esac
	if [ -z "$want" ]; then
		return 0
	fi
	[ "${fields[19]}" = "$want" ]
}

# cmdline_of prints a process's command line for a refusal message.
cmdline_of() {
	[ -r "/proc/$1/cmdline" ] || return 0
	tr '\0' ' ' <"/proc/$1/cmdline" 2>/dev/null | sed 's/[[:space:]]*$//'
}

# write_holder replaces the holder line with one built from the arguments.
#
# It writes in place with 1<> so the lock file's INODE never changes: flock(2)
# is held on that inode, and replacing the file by rename would drop the lock
# (measured: a temp file mv'd over the lock path lets a second wrapper take the
# lock while the first still runs). It does not use > either, because > opens
# with O_TRUNC: a kill -9 between the truncate and the write leaves the file
# EMPTY, an empty line has no phase, and the next run would start a second
# suite beside the orphan (measured). With 1<> there is no truncate step: the
# line is one write(2) at offset 0 of a small record, so the file always holds
# one run's complete line or the other, never nothing.
#
# Padding: the new line is space padded to at least the BYTE length of the old
# one, and the newline goes in the same write, so a shorter line completely
# covers the longer line it replaces (its own newline included). Without that,
# the old tail would stay in the file and parse as extra fields (an old child=
# or cstart= would still be readable). Trailing spaces parse as nothing:
# field_of splits on whitespace and holder_line trims them.
#
# The length is counted in BYTES, not characters. Bash counts characters in a
# UTF-8 locale while printf writes bytes and 1<> overwrites n bytes, so a
# multibyte old line (a cmd= holding a Japanese argument, say) measured in
# characters left a byte tail past the new newline: the file became two lines
# and the leftover bytes glued themselves to the holder line a waiter reads
# (measured). LC_ALL=C makes ${#cur} and ${#rec} count bytes. It is local to
# this function, so the rest of the script keeps the caller's locale.
#
# 2>/dev/null: the command substitutions here are the first place bash notices
# a child that has died by a signal, and it prints a job line ("line N: PID
# Killed ...") on stderr when it does.
write_holder() {
	{
		local rec=$1 cur n
		local LC_ALL=C
		cur=$(<"$lock_path") || cur=""
		n=${#cur}
		if [ "$n" -gt "${#rec}" ]; then
			printf -v rec "%s%*s" "$rec" "$((n - ${#rec}))" ""
		fi
		printf '%s\n' "$rec" 1<>"$lock_path"
	} 2>/dev/null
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
#
# An empty cstart does not skip the check: an instant command leaves cstart
# empty when its /proc entry is already gone by the time the line is written,
# and a stale line like that can name a live pid (measured). A live child whose
# recorded starttime is empty or unreadable is therefore treated as still the
# orphan: fail closed, never open.
prev=$(holder_line)
phase=$(field_of "$prev" phase)
orphan_pid=$(field_of "$prev" child)
orphan_start=$(field_of "$prev" cstart)
if [ -n "$orphan_pid" ] && orphan_is_orphan "$orphan_pid" "$orphan_start"; then
	printf 'test-lock: refusing: the previous holder left an orphan still running: pid %s (%s).\n' \
		"$orphan_pid" "$(cmdline_of "$orphan_pid")" >&2
	printf 'test-lock: it kept the suite lock until its wrapper died; kill %s and run again.\n' \
		"$orphan_pid" >&2
	exit 1
fi

# Fail closed on the gap: a phase=start line means the previous wrapper died
# before it wrote its child down, so it may or may not have started one. A phase
# value that is neither run nor idle (a line cut off mid-write by a kill) is the
# same class. Refuse rather than guess, and say how to check. The shape only
# exists after a kill: a clean run ends with its phase=run line, or a phase=idle
# line from the trap when no child had started. The Go side writes no phase, so
# its line is the normal path too.
if [ -n "$phase" ] && [ "$phase" != "run" ] && [ "$phase" != "idle" ]; then
	prev_pid=$(field_of "$prev" pid)
	prev_at=$(field_of "$prev" at)
	# cmd is the last field and holds spaces, so take the rest of the line after
	# cmd= rather than the first word field_of would return.
	prev_cmd=${prev#*cmd=}
	prev_when=$(date -d "@$prev_at" '+%Y-%m-%d %H:%M:%S' 2>/dev/null || printf 'at=%s' "$prev_at")
	printf 'test-lock: refusing: the previous holder died before it wrote its child down: wrapper pid %s, started %s, cmd %s.\n' \
		"$prev_pid" "$prev_when" "$prev_cmd" >&2
	printf 'test-lock: it may have left a command running. The wrapper is gone, so pgrep -P %s finds nothing: look for a child started at that time:\n' \
		"$prev_pid" >&2
	printf "test-lock:   ps -eo pid,ppid,lstart,args | grep -- '%s'\n" "$prev_cmd" >&2
	printf 'test-lock: if nothing matches, remove %s and run again.\n' "$lock_path" >&2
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
	# A signal can land between the fork and the child= assignment, so child may
	# still be 0 while the command is already running. jobs -rp names every
	# running background job, and the wrapped command is the only one this
	# wrapper starts, so it finds the child either way.
	local target=$child j
	if [ "$target" -le 0 ]; then
		for j in $(jobs -rp); do
			target=$j
			break
		done
	fi
	if [ "$target" -gt 0 ]; then
		# Record the child before waiting: a second signal that kills this shell
		# mid-wait then leaves a phase=run line the next run can check, not the
		# ambiguous phase=start line.
		write_holder "pid=$$ phase=run child=$target cstart=$(starttime_of "$target") at=$started cmd=$cmd"
		kill -TERM "$target" 2>/dev/null || true
		wait "$target" 2>/dev/null || true
	fi
	# The child is gone or never started, so leave a line that says exactly that:
	# a clean exit must never look like the gap a kill leaves behind.
	write_holder "pid=$$ phase=idle at=$started cmd=$cmd"
	exit 143
}
trap forward TERM INT HUP

# Write the phase=start line before the child exists, so a kill -9 in the gap
# between starting the child and recording it is not silent: the line names this
# wrapper, and the next run fails closed on it.
write_holder "pid=$$ phase=start at=$started cmd=$cmd"

# <&0 because bash points a background command's stdin at /dev/null unless it
# is redirected: without it a wrapped `cat` or `go test -v` reading stdin
# would get EOF at once. The other descriptors are inherited as they were.
"$@" 9>&- <&0 &
child=$!

# Now the child pid is known: replace the phase=start line with the final one,
# the same three fields the Go side writes plus the child and its starttime.
write_holder "pid=$$ phase=run child=$child cstart=$(starttime_of "$child") at=$started cmd=$cmd"

# 2>/dev/null: a child killed by a signal makes bash print a job line on stderr
# as the wait reaps it, and the exit status below already carries that fact. The
# status is re-reported from $?, so a signal death still exits 137.
status=0
wait "$child" 2>/dev/null || status=$?

# The child is gone: leave a line that names no child. A finished run must not
# leave a dead child pid behind, because the orphan check treats a live pid with
# no cstart as an orphan, and a pid the kernel later reuses would then refuse a
# clean run. An instant command leaves cstart empty for exactly that reason, so
# clearing the child here is what keeps that refusal tied to a real orphan.
write_holder "pid=$$ phase=idle at=$started cmd=$cmd"
exit "$status"
