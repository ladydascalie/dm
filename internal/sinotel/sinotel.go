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
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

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
