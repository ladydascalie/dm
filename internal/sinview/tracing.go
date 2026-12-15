package sinview

// One span exporter per process, built the first time a door asks for a loop
// and flushed once when the process leaves.
//
// The provider is not per session: a session switch keeps the same exporter, so
// one trace id space covers the whole run. It hangs off the Options value Run
// already carries to both doors, which is why there is no second global here
// beside poolAuto and sweepOnce.

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"dm/internal/sin"
	"dm/internal/sinotel"
	"dm/internal/version"
)

// traceFlushTimeout bounds the flush at exit. The turn is over by then, so the
// operator waits at most this long for the last batch and never hangs on a
// collector that is down.
const traceFlushTimeout = 2 * time.Second

// tracing is the process's exporter: the provider and the one build attempt
// that makes it. A nil tracing is a run with no exporter, so every method
// tolerates it.
type tracing struct {
	cfg    sin.Config
	errOut io.Writer

	mu    sync.Mutex
	otel  *sinotel.Provider
	built bool
	// enables counts the loops that took the tracer, so a test can prove both
	// construction sites reach this seam.
	enables int
	// closed records that the exit path flushed. A test asserts it, because a
	// flusher that is never called is the failure this seam exists to avoid.
	closed bool
	// reportW is the writer the SDK's own text goes to: errOut behind a lock, so
	// the batch processor goroutine and the host's goroutines cannot corrupt it.
	reportW io.Writer
	// lastLine is the most recent line the exporter wrote about itself. A live
	// view shows it as a footer notice instead of printing under the frame.
	lastLine string
	// quiet says a live view is painting the frame on the same terminal, so the
	// exporter's text must not be written through to it. Guarded by mu.
	quiet bool
}

// setQuiet tells the holder whether a live view is painting. It is set once, on
// the live path, before the provider is built.
func (t *tracing) setQuiet(q bool) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.quiet = q
	t.mu.Unlock()
}

// syncWriter is the one lock over the host's error stream.
//
// The host writes that stream from several goroutines, and the SDK's batch
// processor writes it too through reportWriter. Serializing one of those paths
// alone is not enough: a lock the other path does not take is decoration. Run
// and runHeadless wrap the stream here once, and every writer below them,
// Config.Report included, goes through it.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func newSyncWriter(w io.Writer) *syncWriter { return &syncWriter{w: w} }

func (s *syncWriter) Write(p []byte) (int, error) {
	if s == nil || s.w == nil {
		return len(p), nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// serializeErr gives the error stream its one lock. It is idempotent, so a door
// that runs inside another door does not wrap twice.
func serializeErr(o *Options) {
	if o.ErrOut == nil {
		o.ErrOut = os.Stderr
	}
	o.ErrOut = asSyncWriter(o.ErrOut)
}

// asSyncWriter returns w behind the one lock, reusing the wrapper when w already
// has one. Wrapping twice would be two locks over one stream, which is the race
// this type exists to remove.
func asSyncWriter(w io.Writer) *syncWriter {
	if s, ok := w.(*syncWriter); ok {
		return s
	}
	return newSyncWriter(w)
}

// reportWriter turns the exporter's own text into a footer line.
//
// The SDK calls its error handler from the batch processor goroutine. When a
// live view is painting the frame on the same terminal, the line is recorded for
// the footer and not written through: the frame and the error stream are one
// tty, so writing there would smear the screen. Everywhere else, a pipe or a
// log, it writes through to the serialized stream.
type reportWriter struct {
	w   io.Writer
	rec *tracing
}

func (r *reportWriter) Write(p []byte) (int, error) {
	if r == nil {
		return len(p), nil
	}
	toTerminal := true
	if r.rec != nil {
		r.rec.mu.Lock()
		r.rec.lastLine = strings.TrimSpace(string(p))
		toTerminal = !r.rec.quiet
		r.rec.mu.Unlock()
	}
	if !toTerminal || r.w == nil {
		// Consumed, so the SDK sees no error and does not retry the report.
		return len(p), nil
	}
	return r.w.Write(p)
}

// notice is the exporter's last complaint, for a live view to show in the footer
// rather than printing it under a painting frame.
func (t *tracing) notice() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lastLine
}

// newTracing returns the exporter holder for one process. It builds nothing:
// a run that never starts a turn never pays for an exporter, and the report
// doors are runs like that.
func newTracing(cfg sin.Config, errOut io.Writer) *tracing {
	t := &tracing{cfg: cfg, errOut: errOut}
	// The holder owns the guarantee, not the door: a caller that hands over a raw
	// buffer, as every test does, still gets a serialized stream. A door that
	// already wrapped it hands back the same wrapper, so there is one lock.
	t.reportW = &reportWriter{w: asSyncWriter(errOut), rec: t}
	return t
}

// provider builds the exporter on first use and returns the same one after.
//
// A nil provider is the answer for every reason tracing is off: no endpoint,
// or an exporter that would not build. Neither is fatal. A broken trace must
// not stop a session, so the failure is one line on stderr and the run goes on
// untraced.
func (t *tracing) provider() *sinotel.Provider {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.built {
		return t.otel
	}
	t.built = true
	ctx, cancel := context.WithTimeout(context.Background(), traceFlushTimeout)
	defer cancel()
	p, err := sinotel.Start(ctx, sinotel.Config{
		Endpoint: t.cfg.OtelEndpoint,
		Version:  version.String(),
		// The SDK's own complaints come here, not to os.Stderr, because the live
		// view is painting that terminal. reportW serializes them.
		Report: t.reportW,
	})
	if err != nil {
		// Once, because the exporter is built once: this line is the operator's
		// only notice, and a second one would be the same notice twice.
		fmt.Fprintf(t.errOut, "sin: trace: %v; running untraced\n", err)
		return nil
	}
	t.otel = p
	return p
}

// configured reports whether this run has a collector to send to, without
// building one. sinotel answers, so the frame and the exporter cannot disagree
// about what counts as an endpoint.
func (t *tracing) configured() bool {
	if t == nil {
		return false
	}
	return sinotel.Configured(t.cfg.OtelEndpoint)
}

// enable puts the process's tracer on a loop's options. A run with no exporter
// leaves the field nil, which the loop reads as no spans.
func (t *tracing) enable(opt *sin.Options) {
	if t == nil {
		return
	}
	p := t.provider()
	if p == nil {
		return
	}
	opt.Trace = p.Tracer()
	t.mu.Lock()
	t.enables++
	t.mu.Unlock()
}

// enabled is how many loops took the process's tracer, for a test that proves
// both construction sites reach this seam.
func (t *tracing) enabled() int {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.enables
}

// wasClosed reports whether the exit path flushed. A holder that was never
// closed dropped its last batch, which is exactly the turn an operator wants to
// read.
func (t *tracing) wasClosed() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.closed
}

// close flushes the exporter and stops it. It is the last thing a process does,
// so the batch holding the operator's last turn reaches the collector before
// the exit; a second call is harmless. A run that never built a provider has
// nothing to flush and returns at once.
func (t *tracing) close() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.closed = true
	p := t.otel
	t.mu.Unlock()
	if p == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), traceFlushTimeout)
	defer cancel()
	if err := p.Shutdown(ctx); err != nil {
		fmt.Fprintf(t.errOut, "sin: trace: flush: %v\n", err)
	}
}
