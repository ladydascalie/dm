#!/usr/bin/env bash
# test-scope.sh runs a suite command inside a systemd scope, so a test run
# cannot take every core of the machine.
#
#   scripts/test-scope.sh make test
#   scripts/test-scope.sh go test ./internal/sin/
#
# Why a cgroup and not -p: go test's -p and -parallel cap the tests go test
# schedules. They do not cap the `go build` processes each test starts, which is
# where the CPU went: 114 whole-binary builds per blackbox run, and a bare
# `go test ./blackbox/` at 22:32 took load from 6 to 42 with -p 2 set in the
# Makefile. So the door is a cgroup, not a flag.
#
# Measured on this host, 2026-12-21, and this is the part to read before
# changing a knob:
#   - systemd-run --user --scope -p CPUQuota=50% writes cpu.max "50000 100000"
#     and NEVER throttles: nr_throttled stayed 0 and a busy loop ran at full
#     speed. The kernel runs sched_ext with scx_lavd loaded
#     (/sys/kernel/sched_ext/state = enabled, ops = lavd_1.1.5), and CFS
#     bandwidth control does not bind under it. CPUQuota alone is a no-op here.
#     It is passed anyway: it is free, and right where it does bind.
#   - -p AllowedCPUs=0-3 DOES bind: 8 busy processes dropped from 25.5
#     CPU-seconds to 6.2 in 3 s wall. The cpuset is the knob that holds.
#   - -p MemoryMax=1G DOES bind. The cap exists to stop a runaway, not to
#     squeeze a normal run: at 500M the documented gate shape (-p 2, RACE=1,
#     blackbox plus internal/server) hit memory.peak 524292096 against
#     memory.max 524288000 with memory.events max 1293. The tests passed, but
#     headroom was zero, and a run over the cap dies with an opaque
#     "link: mapping output file failed: cannot allocate memory" rather than a
#     clear out-of-memory line. 1G is the default for that reason. Lower it
#     when you want a tighter fence, and expect the linker error.
#
# The three knobs come from the environment, so a heavy run can widen them
# without editing a file:
#   DM_TEST_CPUS   the cpuset, default 0-3
#   DM_TEST_MEM    the memory cap, default 1G
#   DM_TEST_QUOTA  the CPU quota, default 50%
#
# No systemd-run, or a --user bus that refuses the scope: one warning naming
# that the run is UNBOUNDED, then the bare command. A run never fails over it.
set -euo pipefail

if [ "$#" -eq 0 ]; then
	printf 'usage: scripts/test-scope.sh <command> [args...]\n' >&2
	exit 2
fi

cpus=${DM_TEST_CPUS:-0-3}
mem=${DM_TEST_MEM:-1G}
quota=${DM_TEST_QUOTA:-50%}

unbounded() {
	printf 'test-scope: %s, so this run is UNBOUNDED and may take every core\n' "$1" >&2
	shift
	exec "$@"
}

if ! command -v systemd-run >/dev/null 2>&1; then
	unbounded "systemd-run is absent" "$@"
fi

# Probe the bus with a scope of its own before the real command, so a refusal
# (no user bus, a systemd without scopes, a policy that forbids them) falls
# back to unbounded, and a command that fails inside a working scope keeps its
# own exit status instead of being read as a scope failure. The probe is one
# short true, and a scope for it costs nothing.
if ! systemd-run --user --scope --quiet \
	-p "AllowedCPUs=$cpus" -p "MemoryMax=$mem" -p "CPUQuota=$quota" \
	-- true >/dev/null 2>&1; then
	unbounded "the systemd --user bus refused the scope" "$@"
fi

# --scope makes the command the scope's own main process, so a signal reaches
# it and its exit status is the command's. --quiet keeps systemd's "Running as
# unit ..." line off stdout, which a script parsing the command's output would
# see. exec, so this process is replaced and no wrapper sits between the caller
# and the scope.
exec systemd-run --user --scope --quiet \
	-p "AllowedCPUs=$cpus" -p "MemoryMax=$mem" -p "CPUQuota=$quota" \
	-- "$@"
