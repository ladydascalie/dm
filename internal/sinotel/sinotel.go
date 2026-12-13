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
	// which lands between two frame writes on a live terminal and smears the
	// screen. Every line that reaches here is the host's to place, and the host
	// writes it once so a collector that restarted cannot repaint the frame four
	// times in one turn.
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
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" && configuredEndpoint() == "" {
		return off(), nil
	}
	// A value that names no collector is refused here rather than passed to the
	// exporter, which would accept it and post to a host that does not exist.
	// The caller reports the refusal once and runs untraced, which is what the
	// docs promise: a log is never stamped with ids that name nothing in any
	// backend.
	if endpoint != "" {
		if err := validEndpoint(endpoint); err != nil {
			return nil, err
		}
	}

	// The SDK's default handler logs to os.Stderr, where a live view is painting.
	// The host's writer takes its place before the exporter exists, so no line
	// ever escapes to the terminal unasked.
	installErrorHandler(cfg.Report)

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
	if endpoint != "" {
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

// configuredEndpoint reads the exporter's endpoint from the environment, traces first.
func configuredEndpoint() string {
	if v := strings.TrimSpace(os.Getenv(envTracesEndpoint)); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv(envTracesFallBack))
}

// Configured reports whether Start would build an exporter, without building
// one. It is the same question Start asks in the same order, so a host that
// wants to say "traces are on" or "traces are off" cannot disagree with the
// exporter it is describing.
func Configured(endpoint string) bool {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return configuredEndpoint() != ""
	}
	return validEndpoint(endpoint) == nil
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

// installErrorHandler points the SDK's own error handling at the host's writer.
//
// A nil writer is silent rather than a stream of lines nobody placed: the SDK
// logs every failed export, and a collector that is down would otherwise repeat
// itself for the life of the process.
func installErrorHandler(w io.Writer) {
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		if w == nil || err == nil {
			return
		}
		fmt.Fprintf(w, "sin: trace: %v\n", err)
	}))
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
