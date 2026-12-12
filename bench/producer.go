package bench

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"golang.org/x/term"
)

// ProducerFlag is the argument the rig passes to this package's own binary to
// run a producer instead of a test. A pane runs the rig's binary with it, so a
// rate write is one program and no shell sits in the path.
const ProducerFlag = "soak-produce"

// ProduceMain runs a producer when this process was started as one and reports
// whether it did. A test binary is a program like any other: it takes the flag,
// writes its bytes on stdout for the scenario's duration and exits without
// running a test. A shell script or `yes` under a rate limiter is rejected on
// purpose: a rate is the independent variable here, and a thundering herd
// measures the kernel pipe instead.
func ProduceMain(args []string) (bool, error) {
	for _, a := range args {
		if a == "-"+ProducerFlag || a == "--"+ProducerFlag {
			return true, produceFromFlags(args)
		}
	}
	return false, nil
}

// produceFromFlags parses a producer's command line and runs it.
func produceFromFlags(args []string) error {
	fs := flag.NewFlagSet(ProducerFlag, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	rate := fs.Int(ProducerFlag, 0, "bytes per second")
	out := fs.String("soak-out", "", "status file, one JSON row per line written")
	ns := fs.Int64("soak-ns", 0, "how long to produce, in nanoseconds")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return Produce(os.Stdout, ProduceOpts{Rate: *rate, Status: *out, Duration: time.Duration(*ns)})
}

// ProduceOpts is one producer's settings.
type ProduceOpts struct {
	// Rate is bytes per second on stdout, spread evenly over the second.
	Rate int
	// Status is the file the producer appends one row per line to:
	// {"t": ms since start, "bytes": n}. The rig reads it as the produced
	// count, so that number is the producer's own, never the server's.
	Status string
	// Duration is how long to produce. Zero produces until the writer fails.
	Duration time.Duration
}

// Produce writes fixed-width stamped lines to w at opts.Rate bytes per second.
//
// The schedule is absolute, not a sleep per line: line i is due at
// start + i*period, so a late line is caught up instead of pushing every later
// line back. That is what holds the rate to a few percent. A sleep per line
// accumulates the scheduler's overshoot; an absolute schedule does not.
//
// When w is a terminal, Produce puts it in raw mode first. A pane hands its
// program a pty, whose output processing would turn every newline into a CRLF
// and change the byte count the scenario asked for.
func Produce(w io.Writer, opts ProduceOpts) error {
	if opts.Rate < lineWidth {
		return fmt.Errorf("bench: producer rate %d is under one %d byte line", opts.Rate, lineWidth)
	}
	if f, ok := w.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		if old, err := term.MakeRaw(int(f.Fd())); err == nil {
			defer func() { _ = term.Restore(int(f.Fd()), old) }()
		}
	}
	var status io.Writer
	if opts.Status != "" {
		f, err := os.OpenFile(opts.Status, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		status = f
	}
	out := bufio.NewWriterSize(w, 64*1024)

	linesPerSec := opts.Rate / lineWidth
	period := time.Second / time.Duration(linesPerSec)
	start := time.Now()
	deadline := start.Add(opts.Duration)
	line := make([]byte, lineWidth)
	for i := 0; ; i++ {
		due := start.Add(time.Duration(i) * period)
		if opts.Duration > 0 && due.After(deadline) {
			break
		}
		if wait := time.Until(due); wait > 0 {
			time.Sleep(wait)
		} else if wait < -time.Second {
			// A second behind means the machine cannot hold this rate. Writing
			// the backlog at full speed would measure the catch-up instead of
			// the rate, so the producer reports the failure and stops.
			return fmt.Errorf("bench: producer is %s behind a %d byte per second schedule", -wait, opts.Rate)
		}
		stampLine(line, time.Now())
		if _, err := out.Write(line); err != nil {
			return err
		}
		if err := out.Flush(); err != nil {
			return err
		}
		if status != nil {
			row, err := json.Marshal(struct {
				T     int64 `json:"t"`
				Bytes int64 `json:"bytes"`
			}{T: time.Since(start).Milliseconds(), Bytes: int64(lineWidth)})
			if err != nil {
				return err
			}
			if _, err := status.Write(append(row, '\n')); err != nil {
				return err
			}
		}
	}
	return out.Flush()
}

// stampLine fills line with the prefix, this write's nanosecond clock as 16 hex
// bytes and a filler, so every line is exactly lineWidth bytes. The client
// reads the 16 bytes back as one big-endian count, which is what makes the
// produce-to-deliver stage measurable without a token on the wire.
func stampLine(line []byte, now time.Time) {
	n := copy(line, linePrefix)
	var raw [8]byte
	binary.BigEndian.PutUint64(raw[:], uint64(now.UnixNano()))
	hex.Encode(line[n:n+16], raw[:])
	n += 16
	for i := n; i < lineWidth-1; i++ {
		line[i] = '.'
	}
	line[lineWidth-1] = '\n'
}
