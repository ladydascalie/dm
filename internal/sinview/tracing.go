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

// The environment doors sinotel's exporter reads when sin names no endpoint of
// its own. They are named here a second time for one reason only: the frame has
// to answer "is this run traced" before a turn has run and before any exporter
// exists. The order is sinotel's.
var (
	tracesEndpointEnv = "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"
	endpointEnv       = "OTEL_EXPORTER_OTLP_ENDPOINT"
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
}

// newTracing returns the exporter holder for one process. It builds nothing:
// a run that never starts a turn never pays for an exporter, and the report
// doors are runs like that.
func newTracing(cfg sin.Config, errOut io.Writer) *tracing {
	return &tracing{cfg: cfg, errOut: errOut}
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
// building one. It reads the same three doors sinotel.Start reads, and the
// answer is what the timeline header turns into one hint.
func (t *tracing) configured() bool {
	if t == nil {
		return false
	}
	if strings.TrimSpace(t.cfg.OtelEndpoint) != "" {
		return true
	}
	for _, name := range []string{tracesEndpointEnv, endpointEnv} {
		if strings.TrimSpace(os.Getenv(name)) != "" {
			return true
		}
	}
	return false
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
