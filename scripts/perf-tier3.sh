#!/usr/bin/env bash
# perf-tier3.sh measures the human edge: one keystroke to the painted frame.
#
#   scripts/perf-tier3.sh              measure, one JSON line per record
#   scripts/perf-tier3.sh --out FILE   also write the JSONL to FILE
#   scripts/perf-tier3.sh --keep       leave the scratch state and the JSONL
#
# The JSONL goes to stdout: one object per line, a hardware line first and a
# summary line last. The human summary goes to stderr, so a pipe to jq or to a
# file gets records and nothing else.
#
# This is tier 3 of the ladder in docs/internals/perf.md. Tier 1 is a micro
# benchmark in the owning package. Tier 2 is the soak rig under bench/, which
# feeds panes at an exact rate and attaches synthetic clients that never draw.
# Tier 3 is the real TUI in a real terminal, timed from the write of a key to
# the frame that answers it. Read pacing.go before trusting a number here: the
# pacer allows one frame per 16 ms, so a burst shows the floor and a single key
# after a pause does not.
#
# It records rather than gates. No threshold in this script fails a run, and
# the exit status says only whether the harness itself worked: a key that drew
# no frame is a warning line on stderr, not a failure. A number that moves is a
# finding for a human. A gate that reddens for noise gets ignored, and a
# wall-clock gate on a shared machine is noise.
#
# The run is hermetic. It builds the client from this worktree, then points
# DM_STATE and XDG_CONFIG_HOME at its own scratch tree, so the operator's
# sessions and config never reach the measurement and the measurement never
# touches them.
#
# The guard, and why it exists: a measurement taken inside the session the
# operator is typing in is noise. The operator's own keystrokes arrive at the
# same client, the server is already busy, and the frame this script waits for
# may answer the operator's key instead. So the script refuses to run when
# DM_STATE is set (a pane exports it and it names the operator's session) or
# when DM_SESSION and DM_PANE are set (a shell inside a pane exports both). A
# run outside dm has none of the three, which is the only place this harness
# may measure.
set -euo pipefail

here=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
root=$(cd -- "$here/.." && pwd)

session=perf-tier3
out=
keep=0
while [ $# -gt 0 ]; do
	case $1 in
	--out)
		out=${2:?--out needs a path}
		shift 2
		;;
	--keep)
		keep=1
		shift
		;;
	-h | --help)
		sed -n '2,35p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
		exit 0
		;;
	*)
		printf 'perf-tier3: unknown argument %s\n' "$1" >&2
		exit 2
		;;
	esac
done

refuse() {
	printf 'perf-tier3: %s\n' "$1" >&2
	printf 'perf-tier3: run this from a shell outside dm, not from a dm pane\n' >&2
	exit 1
}

# A pane exports DM_STATE for the session it belongs to, and its own DM_SESSION
# and DM_PANE. A run outside dm has none of them. Any of the three set means an
# operator is typing somewhere on this machine, and this run would measure that.
if [ -n "${DM_STATE:-}" ]; then
	refuse "DM_STATE is set to $DM_STATE: this shell is inside a live dm session"
fi
if [ -n "${DM_SESSION:-}" ] || [ -n "${DM_PANE:-}" ]; then
	refuse "DM_SESSION and DM_PANE are set (${DM_SESSION:-} ${DM_PANE:-}): this shell is a pane"
fi

for tool in python3 go; do
	command -v "$tool" >/dev/null 2>&1 || {
		printf 'perf-tier3: %s is required and not on PATH\n' "$tool" >&2
		exit 1
	}
done

work=${TMPDIR:-/tmp}/dm-perf-tier3
state=$work/state
config=$work/config
bin=$work/dm
jsonl=$work/records.jsonl

rm -rf "$work"
mkdir -p "$state" "$config"

cleanup() {
	# reset, not kill: kill stops the server and leaves the pane daemons it
	# spawned, and a leftover pane daemon holds a shell open for this session
	# forever. reset takes the session lock and removes the directory, panes
	# included, which is the whole teardown this scratch tree needs.
	DM_STATE=$state "$bin" reset -s "$session" --force >/dev/null 2>&1 || true
	if [ "$keep" -eq 0 ]; then
		rm -rf "$work"
	else
		printf 'perf-tier3: kept %s\n' "$work" >&2
	fi
}
trap cleanup EXIT

# Build the client from this tree, so the number describes this commit and not
# whatever dm the operator happens to have installed. A build failure is the
# harness failing, so it is fatal.
(cd "$root" && go build -o "$bin" .)

# The python driver owns the pty, the key timing and the frame count. Keeping
# it out of this shell is what makes the dwell exact: a shell sleep cannot hold
# four milliseconds, and the burst phase needs that. Its stdout is the record,
# so it goes to the file and to this script's stdout unchanged.
python3 "$here/perf-tier3-pty.py" \
	--bin "$bin" \
	--session "$session" \
	--repo "$root" \
	--state "$state" \
	--config "$config" | tee "$jsonl"

if [ -n "$out" ]; then
	mkdir -p "$(dirname -- "$out")"
	cp "$jsonl" "$out"
	printf 'perf-tier3: wrote %s\n' "$out" >&2
fi

# Read the run back for a human summary. jq is the same tool the docs name for
# reading the soak rig's JSONL. A machine without it still gets every record on
# stdout, which is the part that matters.
if command -v jq >/dev/null 2>&1; then
	jq -r '
		if .kind == "hardware" then
			"hardware: \(.nproc) cores, \(.cpu), governor \(.governor // "unknown"), \(.kernel), \(.go)"
		elif .kind == "measure" then
			"key \(.index) \(.name): \(.to_frame_ms // "no frame") ms, \(.frame_bytes) bytes"
		elif .kind == "burst" then
			"burst \(.keys) keys \(.dwell_ms) ms apart: \(.frames) frames, min gap \(.min_gap_ms // "n/a") ms, floor held \(.floor_held)"
		elif .kind == "summary" then
			"summary: \(.answered)/\(.keys) keys answered, p50 \(.to_frame_ms.p50 // "n/a") ms, p90 \(.to_frame_ms.p90 // "n/a") ms, max \(.to_frame_ms.max // "n/a") ms",
			"workload: \(.workload.lines) lines, \(.workload.panes) panes, \(.workload.cols)x\(.workload.rows), \(.workload.dwell_ms) ms dwell, cpu pin \(.cpu_pin // "none")",
			"recorded, not gated: no threshold in this run can fail it"
		else empty end
	' "$jsonl" >&2
fi

printf 'perf-tier3: %d records. Recorded, not gated.\n' "$(wc -l <"$jsonl")" >&2
