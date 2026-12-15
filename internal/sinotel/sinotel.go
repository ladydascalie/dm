// Package sinotel builds the OpenTelemetry tracer provider that sin writes its
// turns to.
//
// It is the only package in dm that imports the OpenTelemetry SDK or an
// exporter. The loop holds a trace.Tracer and nothing else, so the SDK, the
// batch processor and the wire format stay on this side of the seam.
//
// Start is off unless an endpoint is set. Config.Endpoint is SIN_OTEL_ENDPOINT,
// sin's own door; when it is empty Start reads the exporter's own environment,
// OTEL_EXPORTER_OTLP_TRACES_ENDPOINT then OTEL_EXPORTER_OTLP_ENDPOINT. With
// neither set, Start returns a Provider whose Tracer is the no-op tracer and
// whose Shutdown is nil: an untraced session pays nothing per span and never
// waits on a collector.
//
// The package imports no package of dm, so it sits in the leaf layer. The build
// version arrives as Config.Version, and the caller reads it from
// dm/internal/version.
package sinotel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

const (
	// ServiceName is the service.name every span carries unless
	// OTEL_SERVICE_NAME overrides it.
	ServiceName = "sin"

	// TracerName is the name of the tracer the loop draws its spans from.
	TracerName = "sin"

	// envTracesEndpoint and envTracesFallBack are the exporter's own doors, read
	// here only to decide whether tracing is on at all. The exporter reads them
	// too and keeps its URL handling.
	envTracesEndpoint = "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"
	envTracesFallBack = "OTEL_EXPORTER_OTLP_ENDPOINT"
	envServiceName    = "OTEL_SERVICE_NAME"

	attrServiceName    = "service.name"
	attrServiceVersion = "service.version"
)

// The timings that keep a dead collector out of the operator's way. A turn must
// never wait on the exporter and an exit must never hang on it.
const (
	// requestTimeout bounds one POST to the collector.
	requestTimeout = 5 * time.Second
	// retryElapsed bounds the retry backoff around one POST, so a collector
	// that is down is given up on quickly instead of being retried for a
	// minute.
	retryElapsed = 10 * time.Second
	// batchTimeout is how long a finished span waits in the queue before it is
	// shipped.
	batchTimeout = 2 * time.Second
	// exportTimeout bounds one batch export.
	exportTimeout = 3 * time.Second
	// shutdownTimeout bounds the flush at exit. The turn is over by then, so
	// the operator waits at most this long for the last batch.
	shutdownTimeout = 3 * time.Second
)

// Config is what the host hands Start.
type Config struct {
	// Endpoint is SIN_OTEL_ENDPOINT: a collector URL such as
	// http://localhost:4318, or a bare host:port read as plain HTTP. Empty
	// leaves the exporter to read its own environment.
	Endpoint string
	// Report receives what the SDK itself has to say: a failed export, a
	// dropped batch. Nil discards it.
	//
	// The SDK's own default writes to os.Stderr through the standard logger,
	// which lands between two frame writes on a live terminal. This field moves
	// the text to a writer the host chose, and the handler rate-limits it to one
	// line per reportWindow with a count of what it suppressed, so a collector
	// that is down cannot repaint the frame on every export.
	//
	// The writer is called from the SDK's batch processor goroutine as well as
	// from any goroutine the host writes it on, so it must be safe for concurrent
	// use. *os.File is. A bytes.Buffer is not, and a host that passes one owns
	// the lock: sinview wraps its ErrOut in reportWriter for exactly this.
	Report io.Writer
	// Version is dm's build stamp, dm/internal/version.String(). It becomes the
	// service.version resource attribute, so a trace says which build produced
	// it.
	Version string
}

// Provider is the tracer provider a process holds and shuts down.
//
// It is safe from the turn goroutine: Tracer and Shutdown both are. Shutdown is
// meant for the exit path and runs once; a second call returns the first
// result instead of flushing again.
type Provider struct {
	tp     *sdktrace.TracerProvider
	tracer trace.Tracer

	once sync.Once
	err  error
}

// Start builds the tracer provider for the process.
//
// It returns an untraced Provider and a nil error when no endpoint is set, so a
// caller never has to branch on whether tracing is on. It returns an error only
// when the exporter cannot be built; a collector that is down is not an error,
// because the first span is not exported yet.
func Start(ctx context.Context, cfg Config) (*Provider, error) {
	// One resolver decides which collector this process talks to, and judges it.
	// It reads sin's own door first and the exporter's two environment doors
	// after, so a junk value is refused whichever of the three carried it: a log
	// is never stamped with ids that name nothing in any backend.
	endpoint, fromEnv, err := resolveEndpoint(cfg.Endpoint)
	if err != nil {
		return nil, err
	}
	if endpoint == "" {
		return off(), nil
	}

	// The SDK's default handler logs to os.Stderr, where a live view is painting.
	// The host's writer takes its place before the exporter exists, and the
	// handler bounds what it writes, so no line escapes to the terminal at a rate
	// the collector can drive.
	installErrorHandler(newErrorReporter(cfg.Report))

	opts := []otlptracehttp.Option{
		otlptracehttp.WithTimeout(requestTimeout),
		otlptracehttp.WithRetry(otlptracehttp.RetryConfig{
			Enabled:         true,
			InitialInterval: time.Second,
			MaxInterval:     retryElapsed,
			MaxElapsedTime:  retryElapsed,
		}),
	}
	// With no endpoint of our own, the exporter reads its environment and keeps
	// its URL handling: a general endpoint gains /v1/traces, which a URL given
	// here would suppress.
	if !fromEnv {
		opts = append(opts, endpointOption(endpoint)...)
	}

	exporter, err := otlptracehttp.New(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("sinotel: building the OTLP/HTTP exporter: %w", err)
	}

	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter,
			sdktrace.WithBatchTimeout(batchTimeout),
			sdktrace.WithExportTimeout(exportTimeout),
		),
		sdktrace.WithResource(resourceFor(cfg)),
	)
	return &Provider{tp: tp, tracer: tp.Tracer(TracerName)}, nil
}

// Tracer returns the tracer the loop draws its spans from. It is the no-op
// tracer when tracing is off, and a nil Provider reads as off.
func (p *Provider) Tracer() trace.Tracer {
	if p == nil || p.tracer == nil {
		return noop.NewTracerProvider().Tracer(TracerName)
	}
	return p.tracer
}

// Shutdown flushes the batch processor and stops the exporter, and reports what
// went wrong in a form the caller can print.
//
// The flush is bounded by shutdownTimeout and by ctx, whichever comes first. A
// collector that is down therefore costs at most that long at exit, and the
// error it returns is the flush's, not the collector's: a failed export is
// already reported per export. A second call returns the first result and never
// panics.
func (p *Provider) Shutdown(ctx context.Context) error {
	if p == nil || p.tp == nil {
		return nil
	}
	p.once.Do(func() {
		if ctx == nil {
			ctx = context.Background()
		}
		flushCtx, cancel := context.WithTimeout(ctx, shutdownTimeout)
		defer cancel()
		p.err = p.tp.Shutdown(flushCtx)
	})
	return p.err
}

// off returns a Provider with no SDK behind it: the no-op tracer and a nil
// Shutdown.
func off() *Provider {
	return &Provider{tracer: noop.NewTracerProvider().Tracer(TracerName)}
}

// resolveEndpoint decides which collector this process talks to, and refuses a
// value that names none.
//
// It answers three things: the endpoint in force (empty when there is none),
// whether that endpoint came from the exporter's own environment rather than
// from cfg, and the refusal when the value in force is not a collector address.
// Having one resolver is the point: Start and Configured both ask it, so what
// the frame says and what the exporter builds cannot drift apart.
//
// The order is sin's own door first, then OTEL_EXPORTER_OTLP_TRACES_ENDPOINT,
// then OTEL_EXPORTER_OTLP_ENDPOINT. Every one of the three is validated, which
// is what makes a junk environment variable run untraced instead of stamping
// the log with ids nothing can resolve.
func resolveEndpoint(cfgEndpoint string) (endpoint string, fromEnv bool, err error) {
	if v := strings.TrimSpace(cfgEndpoint); v != "" {
		if err := validEndpoint(v); err != nil {
			return "", false, err
		}
		return v, false, nil
	}
	for _, name := range []string{envTracesEndpoint, envTracesFallBack} {
		v := strings.TrimSpace(os.Getenv(name))
		if v == "" {
			continue
		}
		if err := validEndpoint(v); err != nil {
			return "", false, fmt.Errorf("%s: %w", name, err)
		}
		return v, true, nil
	}
	return "", false, nil
}

// Configured reports whether Start would build an exporter, without building
// one. It asks the same resolver, so a host that wants to say "traces are on" or
// "traces are off" cannot disagree with the exporter it is describing, and a
// junk environment endpoint reads as off here exactly as it does in Start.
func Configured(endpoint string) bool {
	got, _, err := resolveEndpoint(endpoint)
	return err == nil && got != ""
}

// errNotACollector is the reason a malformed endpoint is refused.
var errNotACollector = errors.New("not a collector address")

// validEndpoint checks that an endpoint names something the exporter can post
// to. A bare host:port is accepted, because that is the local collector case; a
// URL needs a scheme and a host. Anything else is refused, and this is the one
// place that decides, so the code and the docs cannot disagree.
func validEndpoint(endpoint string) error {
	if endpoint == "" {
		return fmt.Errorf("%w: %q", errNotACollector, endpoint)
	}
	// A bare host:port is checked before the URL parse, because that parse reads
	// "localhost:4318" as the scheme "localhost" with the opaque part "4318" and
	// reports no error at all. The split only answers the bare form: "http://"
	// also splits, into the host "http" and no port, and that is a URL a
	// collector cannot live behind.
	if !strings.Contains(endpoint, "://") {
		host, port, err := net.SplitHostPort(endpoint)
		if err != nil {
			return fmt.Errorf("%w: %q wants host:port or a URL", errNotACollector, endpoint)
		}
		if host == "" || port == "" {
			return fmt.Errorf("%w: %q names no host or no port", errNotACollector, endpoint)
		}
		return nil
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return fmt.Errorf("%w: %q: %v", errNotACollector, endpoint, err)
	}
	if u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("%w: %q wants host:port or a URL", errNotACollector, endpoint)
	}
	switch u.Scheme {
	case "http", "https":
		return nil
	}
	return fmt.Errorf("%w: %q wants http or https", errNotACollector, endpoint)
}

// reportWindow is how often the SDK's error handler may write. A dead collector
// fails one export every batch timeout, and the text is the same line each time,
// so a window is what turns four repaints of the frame into one.
const reportWindow = time.Minute

// errorReporter is the SDK's error handler. It rate-limits the text and counts
// what it suppressed, and it serializes the write, because the SDK calls it from
// the batch processor goroutine while the host may be writing the same writer.
type errorReporter struct {
	// mu guards the two fields below and holds the writer for the write itself.
	mu   sync.Mutex
	w    io.Writer
	last time.Time
	held int
}

// newErrorReporter returns the handler for w. A nil writer is silent rather than
// a stream of lines nobody placed.
func newErrorReporter(w io.Writer) *errorReporter {
	return &errorReporter{w: w}
}

// report writes one line, at most once per reportWindow. The lines it drops are
// counted, and the count rides on the next line that is written, so a long
// outage says how long it was without repeating itself on the frame.
func (r *errorReporter) report(err error) {
	if r == nil || err == nil || r.w == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	if !r.last.IsZero() && now.Sub(r.last) < reportWindow {
		r.held++
		return
	}
	line := fmt.Sprintf("sin: trace: %v", err)
	if r.held > 0 {
		line = fmt.Sprintf("%s (%d more suppressed)", line, r.held)
	}
	r.last, r.held = now, 0
	fmt.Fprintln(r.w, line)
}

// installErrorHandler points the SDK's own error handling at the reporter, so
// the SDK's text never reaches os.Stderr unasked.
func installErrorHandler(r *errorReporter) {
	otel.SetErrorHandler(otel.ErrorHandlerFunc(r.report))
}

// endpointOption turns an endpoint into the exporter's own options.
//
// A value with a scheme is a URL: the scheme picks TLS, and its path is used
// only when one is given, so http://collector:4318 still posts to /v1/traces. A
// bare host:port is read as plain HTTP, the local collector case.
func endpointOption(endpoint string) []otlptracehttp.Option {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return []otlptracehttp.Option{
			otlptracehttp.WithEndpoint(endpoint),
			otlptracehttp.WithInsecure(),
		}
	}
	if u.Path != "" && u.Path != "/" {
		return []otlptracehttp.Option{otlptracehttp.WithEndpointURL(endpoint)}
	}
	opts := []otlptracehttp.Option{otlptracehttp.WithEndpoint(u.Host)}
	if u.Scheme == "http" {
		opts = append(opts, otlptracehttp.WithInsecure())
	}
	return opts
}

// resourceFor merges dm's attributes into the default resource, which already
// carries the SDK's own and whatever OTEL_SERVICE_NAME and
// OTEL_RESOURCE_ATTRIBUTES set.
func resourceFor(cfg Config) *resource.Resource {
	return mergeResource(resource.Default(), os.Getenv(envServiceName), cfg.Version)
}

// mergeResource puts the service name and the build stamp on base.
//
// The name is set here as well as by the SDK's detector, because the detector
// reads OTEL_SERVICE_NAME once per process and caches the answer: a name set
// after that first read would never reach a span. Setting it from the
// environment is what the SDK would have done. The schema URL clash Merge can
// report is not fatal: the merged set is worth more than a session that will
// not start.
func mergeResource(base *resource.Resource, serviceEnv, version string) *resource.Resource {
	name := strings.TrimSpace(serviceEnv)
	if name == "" {
		name = ServiceName
	}
	attrs := []attribute.KeyValue{attribute.String(attrServiceName, name)}
	if v := strings.TrimSpace(version); v != "" {
		attrs = append(attrs, attribute.String(attrServiceVersion, v))
	}
	merged, err := resource.Merge(base, resource.NewSchemaless(attrs...))
	if err != nil {
		return base
	}
	return merged
}
