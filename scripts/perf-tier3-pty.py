#!/usr/bin/env python3
"""perf-tier3-pty.py drives the real client on a pty and records key to frame.

scripts/perf-tier3.sh calls this file. It prints one JSON object per line:

  kind "hardware"  the machine, once, first
  kind "measure"   one line per key of the fixed sequence
  kind "burst"     one line for a burst of keys, which is where the floor shows
  kind "summary"   the percentiles, the workload and the floor verdict, last

It records. It does not gate: no threshold in this file fails the run, and the
exit status says only whether the harness itself worked. A number that moves is
a finding for a human, not a red build.

Why python and not bash: dm attach needs a terminal it owns, and a keystroke
cannot be timed to the millisecond from a shell. Python's pty and select do
both, so the shell script is a guard around this one program.

Read internal/client/pacing.go#paceFloor before trusting a number here. The
pacer draws at most one frame per 16 ms, so a single key from a settled client
may be answered sooner and that is correct: the floor bounds consecutive
frames, not one key after a pause. The burst line is the one that shows the
floor, and summary.burst.floor_held says whether it held. A single key faster
than 16 ms is not a wrong measurement; a burst whose gaps fall under 16 ms is.
"""

import argparse
import fcntl
import hashlib
import json
import os
import pty
import select
import statistics
import struct
import subprocess
import sys
import termios
import threading
import time

# frameOpen and frameClose bracket one frame in the client's output stream
# (internal/client/client_view.go#frameClose). The close is the bytes that mean
# the frame has been handed to the terminal, so it is the mark we time to.
FRAME_OPEN = b"\x1b[?2026h"
FRAME_CLOSE = b"\x1b[?2026l"

# The fixed key sequence. A name, so a run names the same step as the run before
# it, and the bytes. Pairs open and close, so the session is in the same state
# at the end of the sequence as at the start, and two runs start from the same
# screen. Esc closes an overlay; a letter that a shell would echo is avoided.
SEQUENCE = [
    ("rail-off", b"b"),
    ("rail-on", b"b"),
    ("next-pane", b"n"),
    ("prev-pane", b"p"),
    ("zoom-on", b"z"),
    ("zoom-off", b"z"),
    ("focus-right", b"l"),
    ("focus-left", b"h"),
    ("help-open", b"?"),
    ("help-close", b"q"),
    ("picker-open", b"s"),
    ("picker-close", b"q"),
    ("scroll-open", b"["),
    ("scroll-up", b"k"),
    ("scroll-down", b"j"),
    ("scroll-close", b"q"),
]

# The pacer's floor, copied from the code rather than guessed. It is asserted
# here as a reading and never used as a threshold, so a pacer changed to 8 ms
# shows up as floor_held false and a human reads it. See
# internal/client/pacing.go#paceFloor.
PACE_FLOOR_MS = 16.0
# One millisecond of slack, because the reader thread wakes from select and
# stamps a frame a few hundred microseconds after the pty has it. A gap under
# the floor less this slack is either the floor failing or the counter lying,
# and the number alone cannot tell them apart.
FLOOR_SLACK_MS = 1.0

DWELL = 0.150  # seconds between keys, part of the fixed workload
BURST_KEYS = 16
BURST_DWELL = 0.004  # four milliseconds, well inside the 16 ms floor
COLS, ROWS = 120, 32
LINES = 2000  # the workload: `seq 1 2000` into the first pane
SETTLE = 0.400  # silence that means no frame is in flight
TIMEOUT = 1.5  # a key that draws nothing in this long is reported unanswered


def emit(obj):
    print(json.dumps(obj, separators=(",", ":")), flush=True)


def file_sha(path):
    h = hashlib.sha256()
    try:
        with open(path, "rb") as f:
            for chunk in iter(lambda: f.read(1 << 20), b""):
                h.update(chunk)
    except OSError:
        return ""
    return h.hexdigest()[:16]


def hardware(env, repo):
    """The line a number needs beside it, or the number is noise."""
    model = "unknown"
    try:
        with open("/proc/cpuinfo", encoding="utf-8") as f:
            for line in f:
                if line.startswith("model name"):
                    model = line.split(":", 1)[1].strip()
                    break
    except OSError:
        # /proc/cpuinfo is absent on some hosts and unreadable under a
        # restricted procfs mount. The model stays "unknown" and the number
        # still prints, which is the point: no CPU name is not a failure.
        pass
    governor = ""
    try:
        with open(
            "/sys/devices/system/cpu/cpu0/cpufreq/scaling_governor", encoding="utf-8"
        ) as f:
            governor = f.read().strip()
    except OSError:
        # cpupower is the fallback the draft names: the sysfs node is absent on
        # a kernel with no cpufreq driver, and then there is no governor to
        # report and the field stays empty rather than guessed.
        try:
            out = subprocess.run(
                ["cpupower", "frequency-info", "-p"],
                capture_output=True,
                text=True,
                timeout=10,
            ).stdout
            for line in out.splitlines():
                if "governor" in line:
                    governor = line.split('"')[1] if '"' in line else line.strip()
        except (OSError, subprocess.SubprocessError, IndexError):
            pass
    sha = ""
    try:
        sha = subprocess.run(
            ["git", "-C", repo, "rev-parse", "--short", "HEAD"],
            capture_output=True,
            text=True,
            timeout=10,
        ).stdout.strip()
    except (OSError, subprocess.SubprocessError):
        pass
    gover = subprocess.run(
        ["go", "version"], capture_output=True, text=True
    ).stdout.strip()
    try:
        allowed = sorted(os.sched_getaffinity(0))
    except OSError:
        allowed = []
    return {
        "kind": "hardware",
        "tier": 3,
        "nproc": os.cpu_count(),
        "cpus_allowed": allowed,
        "cpu": model,
        "governor": governor,
        "kernel": os.uname().release,
        "go": gover,
        "git_sha": sha,
        "term": env.get("TERM", ""),
        "cols": COLS,
        "rows": ROWS,
        "binary": env["DM_PERF_BIN"],
        "bin_sha256": file_sha(env["DM_PERF_BIN"]),
    }


def short_hw(hw):
    return "%d cores, %s, governor %s, %s, %s" % (
        hw["nproc"],
        hw["cpu"],
        hw["governor"] or "unknown",
        hw["git_sha"] or "no sha",
        hw["go"],
    )


class Pty:
    """The client's terminal, and a reader thread that stamps every frame.

    The reader is a thread and not a read in the measure loop for one reason:
    the pty buffer holds a whole frame's bytes, and a read that starts after
    the client has written 4 KiB returns that frame late. The thread is blocked
    in select, so it wakes on the first byte the client writes and stamps the
    frame close as it arrives.
    """

    def __init__(self, pid, fd):
        self.pid = pid
        self.fd = fd
        self.frames = []  # (monotonic seconds, byte length), append only
        self.last_read = time.monotonic()  # when the client last wrote a byte
        self.lock = threading.Lock()
        self.closed = False
        self.thread = threading.Thread(target=self._read, daemon=True)
        self.thread.start()

    def _take(self, now, data):
        while True:
            i = data.find(FRAME_CLOSE)
            if i < 0:
                return data
            j = data.rfind(FRAME_OPEN, 0, i)
            start = j if j >= 0 else 0
            with self.lock:
                self.frames.append((now, i - start + len(FRAME_CLOSE)))
            data = data[i + len(FRAME_CLOSE) :]

    def _read(self):
        pending = bytearray()
        while not self.closed:
            try:
                rl, _, _ = select.select([self.fd], [], [], 0.05)
            except (OSError, ValueError):
                return
            if not rl:
                continue
            try:
                chunk = os.read(self.fd, 65536)
            except OSError:
                return
            if not chunk:
                return
            now = time.monotonic()
            with self.lock:
                self.last_read = now
            pending.extend(chunk)
            pending = bytearray(self._take(now, bytes(pending)))

    def mark(self):
        """The frame counter's position now, for measuring from here."""
        with self.lock:
            return len(self.frames)

    def since(self, mark):
        with self.lock:
            return self.frames[mark:]

    def write(self, data):
        os.write(self.fd, data)

    def quiet(self, mark=0, quiet=SETTLE, cap=3.0):
        """Wait until the client has written no byte for quiet seconds.

        This is what makes a key measurement mean something: with no byte in
        flight, the first frame after the key cannot be a frame that was
        already on its way for something else. The wait is over the raw last
        read rather than the last frame, because a frame still arriving has
        written a byte and is not finished yet. It returns the frames that
        landed since mark, which a settled client answers with none.
        """
        end = time.monotonic() + cap
        while time.monotonic() < end:
            with self.lock:
                idle = time.monotonic() - self.last_read
            if idle >= quiet:
                return self.since(mark)
            time.sleep(0.002)
        return self.since(mark)

    def measure(self, key, timeout=TIMEOUT):
        """Write one key and time the first frame that answers it."""
        mark = self.mark()
        t0 = time.monotonic()
        self.write(key)
        end = t0 + timeout
        while time.monotonic() < end:
            seen = self.since(mark)
            if seen:
                return seen[0][0] - t0, seen[0][1]
            time.sleep(0.0005)
        return None, 0

    def burst(self, key, count, dwell, cap=TIMEOUT):
        """Write count keys dwell apart and return when each frame landed.

        The gaps between the returned times are the floor under load: two
        frames closer together than paceFloor mean the harness matched bytes
        that are not two frames. The reader thread stamps each close as it
        lands, so a gap is the client's spacing rather than this loop's sleep.
        """
        mark = self.mark()
        for _ in range(count):
            t0 = time.monotonic()
            self.write(key)
            rest = dwell - (time.monotonic() - t0)
            if rest > 0:
                time.sleep(rest)
        end = time.monotonic() + cap
        while time.monotonic() < end:
            seen = self.since(mark)
            if seen and time.monotonic() - seen[-1][0] >= 0.25:
                break
            time.sleep(0.002)
        return [t for t, _ in self.since(mark)]

    def close(self):
        self.closed = True
        try:
            os.write(self.fd, b"d")
        except OSError:
            # The quit byte is a request, not a contract: the dm process can
            # already be gone by the time close runs, and a write to a dead
            # pty master is EPIPE or EIO. The waitpid and kill below are what
            # actually reap it.
            pass
        end = time.monotonic() + 5
        while time.monotonic() < end:
            try:
                pid, _ = os.waitpid(self.pid, os.WNOHANG)
            except ChildProcessError:
                pid = self.pid
            if pid:
                break
            time.sleep(0.02)
        try:
            os.close(self.fd)
        except OSError:
            # close is not idempotent against a fd the kernel already
            # reclaimed after the child exited. Nothing left to release.
            pass
        try:
            os.kill(self.pid, 9)
        except OSError:
            # The child was reaped by the waitpid loop above, or died on its
            # own. Either way there is no pid left to signal.
            pass


def stats(values):
    if not values:
        return {}
    s = sorted(values)

    def p(q):
        return s[min(len(s) - 1, int(q * (len(s) - 1) + 0.5))]

    return {
        "min": round(s[0], 3),
        "p50": round(statistics.median(s), 3),
        "p90": round(p(0.90), 3),
        "max": round(s[-1], 3),
        "mean": round(statistics.fmean(s), 3),
    }


def run_dm(env, *args, timeout=30):
    return subprocess.run(
        [env["DM_PERF_BIN"], *args],
        env=env,
        capture_output=True,
        text=True,
        timeout=timeout,
    )


def start_session(env, session):
    """A scratch session with two panes and a known line count in one of them."""
    run_dm(env, "reset", "-s", session, "--force")
    out = run_dm(env, "new", "-s", session)
    if out.returncode != 0:
        raise SystemExit("perf-tier3: dm new failed: %s" % out.stderr.strip())
    for _ in range(120):
        if "w1p1" in run_dm(env, "list", "-s", session).stdout:
            break
        time.sleep(0.1)
    else:
        raise SystemExit("perf-tier3: session %s never came up" % session)
    # A second pane, so next-pane has somewhere to go and both pane paints are
    # on the measured path.
    run_dm(env, "split", "w1p1", "--dir", "right", "-s", session)
    # The workload: a known number of lines, then the pane sits still. Two runs
    # start from the same screen, so their numbers can be compared.
    run_dm(
        env, "write-to", "w1p1", "--msg", "seq 1 %d" % LINES, "--enter", "-s", session
    )
    time.sleep(1.5)


def attach(env, session, cols, rows):
    pid, fd = pty.fork()
    if pid == 0:
        # Child: own the pty, then become the client. A failure here must not
        # return into the harness.
        try:
            fcntl.ioctl(0, termios.TIOCSWINSZ, struct.pack("HHHH", rows, cols, 0, 0))
            os.execvpe(
                env["DM_PERF_BIN"], [env["DM_PERF_BIN"], "attach", "-s", session], env
            )
        except BaseException:
            os._exit(127)
    fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", rows, cols, 0, 0))
    os.set_blocking(fd, False)
    # Pin the client to one allowed cpu, the highest one, so the render is not
    # chasing a migration. A machine that refuses the call keeps the number and
    # loses the pin, and says so in the line.
    pin = None
    try:
        allowed = sorted(os.sched_getaffinity(0))
        pin = allowed[-1]
        os.sched_setaffinity(pid, {pin})
    except OSError:
        pin = None
    return Pty(pid, fd), pin


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--bin", required=True)
    ap.add_argument("--session", required=True)
    ap.add_argument("--repo", required=True)
    ap.add_argument("--state", required=True)
    ap.add_argument("--config", required=True)
    args = ap.parse_args()

    env = dict(os.environ)
    # The pty is a real terminal boundary. A pane's exports would make the
    # client think it is attaching from inside a session it already runs.
    env.pop("DM_SESSION", None)
    env.pop("DM_PANE", None)
    env["DM_STATE"] = args.state
    env["XDG_CONFIG_HOME"] = args.config
    env["DM_NO_UPDATE_CHECK"] = "1"
    env["DM_PERF_BIN"] = args.bin
    env.setdefault("TERM", "xterm-256color")

    warn = sys.stderr
    hw = hardware(env, args.repo)
    emit(hw)
    hwline = short_hw(hw)

    start_session(env, args.session)
    ptyc, pin = attach(env, args.session, COLS, ROWS)

    # Settle: the attach paints, and a key measured before that paint is
    # answered by the attach rather than by the key.
    startup = ptyc.quiet(quiet=0.40, cap=8.0)
    print("perf-tier3: attach painted %d frame(s)" % len(startup), file=warn)

    results = []
    for i, (name, key) in enumerate(SEQUENCE, 1):
        # A frame still arriving at the moment the key is written would be
        # credited to the key. Settle first, and record what was in flight.
        inflight = ptyc.quiet(ptyc.mark(), quiet=SETTLE, cap=3.0)
        secs, size = ptyc.measure(key)
        results.append((name, secs, size))
        emit(
            {
                "kind": "measure",
                "tier": 3,
                "index": i,
                "name": name,
                "key": key.decode("latin-1").encode("unicode_escape").decode("ascii"),
                "dwell_ms": int(DWELL * 1000),
                "inflight_frames": len(inflight),
                "to_frame_ms": None if secs is None else round(secs * 1000, 3),
                "frame_bytes": size,
                "answered": secs is not None,
                "hw": hwline,
            }
        )
        time.sleep(DWELL)

    ptyc.quiet(quiet=SETTLE, cap=2.0)
    stamps = ptyc.burst(b"n", BURST_KEYS, BURST_DWELL)
    gaps = [
        round((stamps[i + 1] - stamps[i]) * 1000, 3) for i in range(len(stamps) - 1)
    ]
    min_gap = min(gaps) if gaps else None
    floor_held = None if min_gap is None else min_gap >= PACE_FLOOR_MS - FLOOR_SLACK_MS
    emit(
        {
            "kind": "burst",
            "tier": 3,
            "keys": BURST_KEYS,
            "dwell_ms": int(BURST_DWELL * 1000),
            "frames": len(stamps),
            "gaps_ms": gaps,
            "min_gap_ms": min_gap,
            "floor_held": floor_held,
            "hw": hwline,
        }
    )

    ptyc.close()

    times = [r[1] * 1000 for r in results if r[1] is not None]
    answered = len(times)
    summary = {
        "kind": "summary",
        "tier": 3,
        "keys": len(results),
        "answered": answered,
        "missed": [r[0] for r in results if r[1] is None],
        "to_frame_ms": stats(times),
        "pace_floor_ms": PACE_FLOOR_MS,
        "burst": {
            "keys": BURST_KEYS,
            "dwell_ms": int(BURST_DWELL * 1000),
            "frames": len(stamps),
            "min_gap_ms": min_gap,
            "floor_held": floor_held,
        },
        "workload": {
            "lines": LINES,
            "panes": 2,
            "cols": COLS,
            "rows": ROWS,
            "dwell_ms": int(DWELL * 1000),
            "sequence": [n for n, _ in SEQUENCE],
        },
        "cpu_pin": pin,
        "hw": hwline,
        "gated": False,
    }
    emit(summary)

    run_dm(env, "reset", "-s", args.session, "--force", timeout=15)
    if pin is None:
        print("perf-tier3: client not pinned to a core", file=warn)
    if answered < len(results):
        print(
            "perf-tier3: %d key(s) drew no frame: %s"
            % (len(results) - answered, ", ".join(summary["missed"])),
            file=warn,
        )
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except KeyboardInterrupt:
        sys.exit(130)
