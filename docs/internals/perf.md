# Performance

This page states how dm measures its own speed, what number would make the
measurement fail, and where each measurement lives. Read it before you claim a
change is fast, and before you add a benchmark.

dm proves its performance at three tiers. Each tier answers a different
question, and a number from one tier does not stand for another. Tier 1 costs
one operation. Tier 2 costs one session under a known load. Tier 3 costs one
keystroke to the screen. The render and the pacer only meet at tier 3, so that
is the only tier where the client's timing is real.

## The three tiers

| tier | what it measures | where it runs | what it cannot tell you |
| --- | --- | --- | --- |
| 1, micro | one operation, with an allocation count | `go test -bench` in the owning package | nothing about load, a queue or a client |
| 2, soak | one session fed at an exact rate, with clients that decode and never draw | the rig under `bench/`, gated by `DM_BENCH=1` | nothing about paint or the pacer |
| 3, the human edge | one keystroke to the painted frame, in a real terminal | `scripts/perf-tier3.sh` | almost nothing; it is the noisiest tier and the only one that includes the render |

Tier 1 is the gate. An allocation count is stable across machines, so a doubling
is a real regression. Tier 2 finds the cliffs. Tier 3 records, because wall time
on a shared machine is noise.

Nine benchmarks exist in the tree today, each born from a regression:
`internal/viewer/snapshot_alloc_test.go`, `internal/sinview/render_bench_test.go`,
`internal/redact/redact_test.go` and `internal/planview/bench_test.go`. They
cover the paint and the redaction and nothing about a session under load. The
tier-1 benches this page's suspect list calls for, and the soak rig under
`bench/`, are the work the pass table is written to receive. Read this page as
the contract that work answers, not as a description of a rig that runs today.

## The load paths

A load path is one chain of work with one cost driver and one cliff. They fail
differently, so one headline number would lie about all four.

| path | cost driver | cliff | anchor |
| --- | --- | --- | --- |
| pane daemon | the OSC filter, the scrub, `vt.Write`, the ring, the broadcast | an 8 MiB ring, a 16 ms flush | `internal/pane/stream.go#paneProc.publishLocked`, `internal/pane/ring.go#ringMax` |
| server fan-out | panes times clients, and one JSON encode per client | 1 MiB outbound, then stale and a resync | `internal/server/server_core.go#outboundBytes`, `internal/server/server_client.go#client.enqueueLocked` |
| client | decode, render, the damage diff, the pacer | the 16 ms frame floor | `internal/client/pacing.go#paceFloor` |
| message log | subscribers times posts, and one state file write | the trim caps | `internal/server/server_box.go#package` |

## Prime suspects

Measure these first. If they are cheap, the rest is cheap.

1. `wire.Msg.Data []byte` travels as JSON, so every output byte is base64. That
   is 4/3 on the wire, and the encode happens once per client
   (`internal/wire/wire.go#Msg`).
2. `msgBytes` marshals a snapshot once per client to price a frame
   (`internal/server/server_client.go#msgBytes`). `broadcastLocked` calls it per
   client while `s.mu` is held
   (`internal/server/server_core.go#server.broadcastLocked`). A snapshot broadcast
   therefore costs one snapshot marshal per client, serialised.
3. `snapshotLocked` clones the tree on every mutation
   (`internal/server/server_view.go#server.snapshotLocked`).
4. `scrubber.feed` may be linear in the registered secret count
   (`internal/pane/scrub.go#scrubber.feed`). A session with 20 secrets then pays
   20 passes over every byte, per pane.

The message log is a fifth suspect with a different shape. `boxStoreLocked`
writes the whole state file and fsyncs it under the server's lock, so one post
is one full rewrite (`internal/server/server_box.go#server.boxStoreLocked`). A
counter in the server's stats cannot see that cost, because the cost is the file
write rather than the frame.

## The hardware line

A number without the machine beside it is noise. Every result line carries:

- `nproc`, and the cpus the process was allowed to run on
- the CPU model, read from `/proc/cpuinfo`
- the governor, read from
  `/sys/devices/system/cpu/cpu0/cpufreq/scaling_governor`, or from `cpupower
  frequency-info -p` when that file is absent
- the kernel release, the `go version`, the `git` sha and the binary's hash
- the terminal size, so a frame's byte count means something

`scripts/perf-tier3.sh` prints this line first, as its `hardware` record.

## The pass table

Each experiment is one line, and each line is a pass or a fail. No line says
"looks fine". The table is the contract the soak rig is built to answer.

| # | experiment | pass |
| --- | --- | --- |
| E1 | per-byte cost over three corpora: plain, SGR heavy and OSC heavy | 30 panes at 200 KB/s each hold under 25 percent of one core |
| E2 | the fan-out knee: server CPU against panes times clients | 30 panes and 2 clients: zero resyncs, zero stale, p99 delivery under 100 ms |
| E3 | snapshot cost at 64 panes and 20 mutations a second | p99 build under 1 ms, and no steady-state allocation |
| E4 | one slow client beside one fast client | a stalled client costs the pane nothing, and recovery after the 1 MiB overflow is bounded and counted |
| E5 | replay at 10 panes at the 8 MiB ring, with a concurrent `dm read --scrollback` | p99 under 200 ms, and no frame near `MaxFrame` (`internal/wire/wire.go#MaxFrame`) |
| E6 | the message log at 200 subscribers and 100 posts a second | linear and bounded, and state file growth bounded |
| E7 | memory: per-pane RSS at the ring budget, server RSS against clients | linear in panes and in clients, and the `debug.SetMemoryLimit` headroom is real |
| E8 | the attach storm: 30 panes adopted after a restart, 50 attach cycles | time to the first correct frame bounded, and no duplicate pane |

A row is filled by the tier that can answer it. E1 is tier 1. E5 and E6 are tier
2. The rest are tier 2 with the rig's scenario values varied. No row has a
number yet. Each one is the sentence a result has to beat.

## Results

Every row below comes from a `bench.Result` a run wrote. Nothing here is typed
by hand: the hardware line is `bench.Hardware.Line`, the table is
`bench.E1Table` over the reduced verdicts, and `TestE1DocsMatchRecords` fails
when this page and the records under `bench/results/` disagree. The block
between the markers is rewritten by the `-update` test the block itself names.

### E1, the per-byte cost of a pane

Produced by:

    DM_BENCH=1 go test ./bench/ -run 'TestE1$' -count=1

The figure is a share of ONE core: `(server CPU seconds + pane CPU seconds) /
wall seconds`. It is never divided by nproc.

What the figure is: server CPU plus pane daemon CPU. What it is not: the
producer's own CPU is excluded, and so is the rig's own and the kernel's socket
work. The producer is a real process the rig started and it writes a status row
per line, so the machine cost of the scenario is higher than this figure by
roughly the producer's share.

Each case is five runs: the first is discarded as the warm one and the median
and p99 are taken over the other four, which is the validity rule's shape.

<!-- E1:generated:start -->

Hardware line, from the record's own `hardware` block:

    16 cores 13th Gen Intel(R) Core(TM) i5-13400F governor=powersave kernel=7.3.7-2-cachyos sha=4240ef494b71 go1.27.4 pinned=2-5

| corpus | secrets | runs | floor readings | server CPU | pane CPU | core share | server frames | lines/frame | us/frame | verdict |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| plain | 0 | 4 | 0 | 5.680 s | 23.470 s | 291.5% | 278749 | 3.46 | 104.57 | FAIL |
| plain | 50 | 4 | 0 | 5.720 s | 25.510 s | 312.3% | 279366 | 3.46 | 111.79 | FAIL |
| sgr | 0 | 4 | 0 | 5.550 s | 22.960 s | 285.1% | 263117 | 3.67 | 108.35 | FAIL |
| sgr | 50 | 4 | 0 | 5.090 s | 25.760 s | 308.5% | 238259 | 4.06 | 129.48 | FAIL |
| osc | 0 | 4 | 0 | 6.660 s | 21.830 s | 284.9% | 316263 | 3.05 | 90.08 | FAIL |
| osc | 50 | 4 | 0 | 6.070 s | 22.200 s | 282.7% | 270650 | 3.56 | 104.45 | FAIL |

Regenerate with:

    rm -rf bench/results   # WriteResult refuses a second run of one sha
    DM_BENCH=1 DM_BENCH_PIN=2-5 go test ./bench/ -run 'TestE1$' -count=1
    go test ./bench/ -run TestE1DocsUpdate -count=1 -update

<!-- E1:generated:end -->

## Tier 3, the procedure

Run `scripts/perf-tier3.sh` from a shell outside dm. The script builds the
client from its own checkout, then points `DM_STATE` and `XDG_CONFIG_HOME` at a
scratch tree under `$TMPDIR`, so the measurement never sees your sessions and
your sessions never see the measurement.

```
scripts/perf-tier3.sh --out /tmp/perf-tier3.jsonl
```

The script is the guard, and the guard is the point. A run inside the session
you are typing in is noise, because your own keys arrive at the same client and
the frame the script waits for may answer your key instead. So the script
refuses to start when `DM_STATE` is set, or when `DM_SESSION` and `DM_PANE` are
both set. A shell outside dm has none of the three.

What it does, in order:

1. Builds the client from the worktree and starts a scratch session.
2. Opens a second pane and runs `seq 1 2000` in the first, so the workload is a
   known line count and two runs start from the same screen.
3. Attaches the real client on a pty it owns, at 120 by 32 cells, pinned to one
   CPU.
4. Waits for silence, then sends a fixed key sequence with a fixed 150 ms dwell
   between keys. It times each key from the write to the frame that answers it.
5. Sends a burst of 16 keys 4 ms apart and records the gaps between the frames
   that answer them.
6. Detaches, stops the session and prints the summary.

The fixed sequence pairs every key that opens something with the key that closes
it, so the session ends where it started. A run names the same 16 steps as the
run before it.

### Reading the output

One JSON object per line. The `kind` field says which record it is.

| kind | when | what it holds |
| --- | --- | --- |
| `hardware` | first, once | the hardware line above |
| `measure` | once per key | the key name, the dwell, the frames already in flight, and `to_frame_ms` |
| `burst` | once | the frame gaps, the smallest gap, and whether the floor held |
| `summary` | last | the percentiles, the workload, the CPU pin and the burst repeat |

A `measure` line with `"answered": false` means the key drew no frame inside the
timeout. That is a reading, not a failure. An overlay that changes nothing on
screen draws nothing, and that is correct.

### The floor

The pacer allows one frame per 16 ms (`internal/client/pacing.go#paceFloor`), so
read a single key against that bound and a burst against the same bound.

A single key after a pause may be answered faster than 16 ms. That is correct:
the floor bounds two consecutive frames, not one key after a still screen
(`internal/client/client_model_run.go#tui.wake`).

A burst is where the floor shows. Sixteen keys 4 ms apart cannot each get a
frame, because the pacer coalesces them. The gaps between the frames that do
land are the floor under load. A gap under 15 ms means either the floor failed
or the harness counted something that is not a frame, and the two cannot be told
apart from the number alone. The `burst` record carries `floor_held` as a
reading, and no threshold in the script fails on it.

### What it does not do

The script records and does not gate. No number it prints fails it, and its exit
status says only whether the harness itself worked. A wall-clock gate on a
shared machine reddens for noise, and a gate that reddens for noise gets
ignored. The gates are the allocation ceilings and the pass table, both of which
are stable across machines.

The script also does not cover the server. One client attached to a quiet
session measures the render and the pacer. It says nothing about fan-out, and
that is tier 2's question.

## Validity rules

A number from a loaded laptop is noise. These rules are part of the contract.

- Pin the measured process with `taskset` or a CPU affinity call, and record the
  pin in the line.
- Warm once, measure several times, and report the median and p99. A mean hides
  a cliff.
- Compare with `benchstat`, never by eye.
- Record the sha, the `go version`, the kernel and the governor with every
  result.
- Gate on allocations and on the pass table. Never gate on wall time from a
  shared runner.
- Never measure inside the session the operator is typing in.
- A number taken while a test suite runs is noise: `make test` is capped at
  `TEST_PARALLEL` and holds the machine-wide suite lock, so measure on a quiet
  machine and not beside a run.

## Where the rest is

- [The client](06-client.md) for the frame, the damage diff and the pacer in
  full.
- [The server](04-server.md) for the lock, the queue and the resync path.
- [The pane daemon](05-pane.md) for the ring and the scrub that tier 1
  benchmarks.
- [Layers](11-layers.md) for where a new package such as the soak rig has to
  sit.
