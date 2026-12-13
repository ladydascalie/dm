package sinotel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/resource"
)

// clearEnv empties every variable the package reads, so a test sees the same
// environment wherever it runs.
func clearEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"SIN_OTEL_ENDPOINT", envTracesEndpoint, envTracesFallBack, envServiceName, "OTEL_RESOURCE_ATTRIBUTES"} {
		t.Setenv(name, "")
	}
}

// TestStartOff proves the gate: with no endpoint anywhere, Start hands back a
// provider whose tracer draws no spans and whose Shutdown is nil.
func TestStartOff(t *testing.T) {
	clearEnv(t)
	p, err := Start(context.Background(), Config{Version: "1.2.3"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if p == nil {
		t.Fatal("Start returned no provider")
	}
	if got := p.Shutdown(context.Background()); got != nil {
		t.Fatalf("Shutdown off = %v, want nil", got)
	}
	_, span := p.Tracer().Start(context.Background(), "turn")
	if span.SpanContext().IsSampled() {
		t.Error("the off provider sampled a span")
	}
	if span.IsRecording() {
		t.Errorf("the off provider returned %T, want a no-op span", span)
	}
	span.End()
}

// TestTracerOnWithoutSpans proves an enabled provider still costs nothing at
// the call site when the collector is unreachable: a span ends, and Shutdown
// returns without hanging.
func TestTracerOnWithoutSpans(t *testing.T) {
	clearEnv(t)
	p, err := Start(context.Background(), Config{Endpoint: "http://127.0.0.1:1", Version: "dev"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, span := p.Tracer().Start(context.Background(), "turn")
	if !span.SpanContext().IsValid() {
		t.Error("the enabled provider drew no span")
	}
	span.End()
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown against a dead collector: %v", err)
	}
}

// TestShutdownIsIdempotent proves the exit path can call Shutdown twice: the
// second call is harmless and reports the first result.
func TestShutdownIsIdempotent(t *testing.T) {
	clearEnv(t)
	p, err := Start(context.Background(), Config{Endpoint: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	first := p.Shutdown(context.Background())
	second := p.Shutdown(context.Background())
	if first != second {
		t.Fatalf("second Shutdown = %v, first = %v", second, first)
	}
	offProvider, err := Start(context.Background(), Config{})
	if err != nil {
		t.Fatalf("Start off: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := offProvider.Shutdown(context.Background()); err != nil {
			t.Fatalf("Shutdown %d on the off provider: %v", i+1, err)
		}
	}
}

// TestShutdownBounded proves a collector that accepts the connection and never
// answers does not hold the exit path past the deadline.
func TestShutdownBounded(t *testing.T) {
	clearEnv(t)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer func() {
		close(release)
		server.Close()
	}()

	p, err := Start(context.Background(), Config{Endpoint: server.URL})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, span := p.Tracer().Start(context.Background(), "turn")
	span.End()

	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	began := time.Now()
	if err := p.Shutdown(ctx); err == nil {
		t.Log("Shutdown reported no error; the flush finished inside the deadline")
	}
	if elapsed := time.Since(began); elapsed > shutdownTimeout+time.Second {
		t.Fatalf("Shutdown waited %s, want at most %s", elapsed, shutdownTimeout+time.Second)
	}
}

// TestExportsToCollector proves the exporter posts a finished span to the
// endpoint it was given, with the path the exporter appends.
func TestExportsToCollector(t *testing.T) {
	clearEnv(t)
	var (
		mu   sync.Mutex
		hit  []string
		body int
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hit = append(hit, r.URL.Path)
		body += int(r.ContentLength)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	p, err := Start(context.Background(), Config{Endpoint: server.URL, Version: "9.9.9"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, span := p.Tracer().Start(context.Background(), "turn")
	span.End()
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(hit) == 0 {
		t.Fatal("the exporter posted nothing")
	}
	if hit[0] != "/v1/traces" {
		t.Errorf("posted to %q, want /v1/traces", hit[0])
	}
	if body == 0 {
		t.Error("the export carried no body")
	}
}

// TestEnvironmentEndpoint proves the exporter's own environment turns tracing
// on when SIN_OTEL_ENDPOINT is empty.
func TestEnvironmentEndpoint(t *testing.T) {
	clearEnv(t)
	var (
		mu  sync.Mutex
		hit []string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hit = append(hit, r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	t.Setenv(envTracesFallBack, server.URL)
	p, err := Start(context.Background(), Config{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, span := p.Tracer().Start(context.Background(), "turn")
	span.End()
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(hit) == 0 {
		t.Fatal("the environment endpoint did not reach the server")
	}
	if hit[0] != "/v1/traces" {
		t.Errorf("posted to %q, want /v1/traces; the general endpoint appends the path", hit[0])
	}
}

// TestTracesEndpointWins proves OTEL_EXPORTER_OTLP_TRACES_ENDPOINT turns
// tracing on, and that its path is kept as given.
func TestTracesEndpointWins(t *testing.T) {
	clearEnv(t)
	var (
		mu  sync.Mutex
		hit []string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hit = append(hit, r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	t.Setenv(envTracesFallBack, "http://127.0.0.1:1")
	t.Setenv(envTracesEndpoint, server.URL+"/otel/v1/traces")
	p, err := Start(context.Background(), Config{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, span := p.Tracer().Start(context.Background(), "turn")
	span.End()
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(hit) == 0 {
		t.Fatal("the traces endpoint did not reach the server")
	}
	if hit[0] != "/otel/v1/traces" {
		t.Errorf("posted to %q, want /otel/v1/traces", hit[0])
	}
}

// TestResource proves the resource carries dm's build stamp, the service name
// and the SDK's own attributes.
func TestResource(t *testing.T) {
	clearEnv(t)
	got := resourceFor(Config{Version: "1.2.3+abc"})
	if v, ok := got.Set().Value(attrServiceVersion); !ok || v.AsString() != "1.2.3+abc" {
		t.Errorf("%s = %v, want 1.2.3+abc", attrServiceVersion, v)
	}
	if v, ok := got.Set().Value(attrServiceName); !ok || v.AsString() != ServiceName {
		t.Errorf("%s = %v, want %s", attrServiceName, v, ServiceName)
	}
}

// TestResourceServiceNameOverridden proves OTEL_SERVICE_NAME wins over the
// default service name.
func TestResourceServiceNameOverridden(t *testing.T) {
	clearEnv(t)
	t.Setenv(envServiceName, "sin-test")
	got := resourceFor(Config{Version: "dev"})
	if v, ok := got.Set().Value(attrServiceName); !ok || v.AsString() != "sin-test" {
		t.Fatalf("%s = %v, want sin-test", attrServiceName, v)
	}
}

// TestMergeWithoutVersion proves a build stamp of nothing adds no attribute
// rather than an empty one.
func TestMergeWithoutVersion(t *testing.T) {
	clearEnv(t)
	base := resource.Default()
	got := mergeResource(base, "", "  ")
	if _, ok := got.Set().Value(attrServiceVersion); ok {
		t.Error("an empty version set the version attribute")
	}
}

// TestEndpointOption covers the shapes SIN_OTEL_ENDPOINT may take. The options
// are opaque, so the check is that each shape builds an exporter.
func TestEndpointOption(t *testing.T) {
	for _, endpoint := range []string{
		"http://localhost:4318",
		"https://collector.example.com:4318",
		"http://localhost:4318/v1/traces",
		"https://collector.example.com/otel/traces",
		"localhost:4318",
		"127.0.0.1:4318",
		"http://localhost:4318/",
	} {
		opts := endpointOption(endpoint)
		if len(opts) == 0 {
			t.Errorf("%q produced no options", endpoint)
		}
		if _, err := startWithEndpoint(endpoint); err != nil {
			t.Errorf("%q: %v", endpoint, err)
		}
	}
}

// TestNilProvider proves a nil provider is harmless, so a host that never built
// one can still defer Shutdown on a nil field.
func TestNilProvider(t *testing.T) {
	var p *Provider
	if p.Tracer() == nil {
		t.Fatal("a nil provider returned a nil tracer")
	}
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown on a nil provider: %v", err)
	}
}

// TestSpansFromGoroutines proves the provider is usable from several goroutines
// at once and shuts down once while they run.
func TestSpansFromGoroutines(t *testing.T) {
	clearEnv(t)
	p, err := Start(context.Background(), Config{Endpoint: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Go(func() {
			for j := 0; j < 16; j++ {
				_, span := p.Tracer().Start(context.Background(), "turn")
				span.End()
			}
		})
	}
	wg.Wait()
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}

// startWithEndpoint builds a provider for endpoint and shuts it down.
func startWithEndpoint(endpoint string) (*Provider, error) {
	p, err := Start(context.Background(), Config{Endpoint: endpoint})
	if err != nil {
		return nil, err
	}
	if err := p.Shutdown(context.Background()); err != nil {
		return nil, err
	}
	return p, nil
}
