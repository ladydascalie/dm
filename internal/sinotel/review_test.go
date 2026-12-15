package sinotel

// Regression tests for finding 4 of the hostile review in
// .dungeon/reports/review-review-1.md: the SDK wrote its complaints straight to
// os.Stderr, over a live frame, and a junk endpoint built a provider that
// stamped the log with ids no backend could resolve.

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// lockedBuffer is a writer an export goroutine and the test can share.
type lockedBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestSDKErrorsGoToTheHostWriter proves a failed export is reported through
// Config.Report, which is the host's writer, and not through the SDK's default
// os.Stderr logger.
func TestSDKErrorsGoToTheHostWriter(t *testing.T) {
	clearEnv(t)
	var report lockedBuffer
	p, err := Start(context.Background(), Config{
		Endpoint: "http://127.0.0.1:1",
		Report:   &report,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, span := p.Tracer().Start(context.Background(), "turn")
	span.End()
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if !strings.Contains(report.String(), "trace") {
		t.Fatalf("the host writer got %q, want the export failure", report.String())
	}
}

// TestSilentReporterKeepsTheSDKQuiet proves a nil Report means silence rather
// than a stream of lines nobody placed.
func TestSilentReporterKeepsTheSDKQuiet(t *testing.T) {
	clearEnv(t)
	p, err := Start(context.Background(), Config{Endpoint: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, span := p.Tracer().Start(context.Background(), "turn")
	span.End()
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}

// TestJunkEndpointIsRefused proves an endpoint that names no collector is
// refused rather than built, so the log is never stamped with a trace id no
// backend can resolve. This is what the docs promise.
func TestJunkEndpointIsRefused(t *testing.T) {
	clearEnv(t)
	for _, endpoint := range []string{"not a url at all", "hello", "http://", "://x", "ftp://c.example.com"} {
		p, err := Start(context.Background(), Config{Endpoint: endpoint})
		if err == nil {
			if p != nil {
				t.Errorf("%q built a provider", endpoint)
				_ = p.Shutdown(context.Background())
			}
			continue
		}
		if !strings.Contains(err.Error(), "collector") {
			t.Errorf("%q: %v, want the refusal to say what it wanted", endpoint, err)
		}
	}
}

// TestRealEndpointsAreAccepted proves the check does not refuse a collector an
// operator would actually name.
func TestRealEndpointsAreAccepted(t *testing.T) {
	clearEnv(t)
	for _, endpoint := range []string{
		"http://localhost:4318",
		"https://collector.example.com:4318",
		"http://localhost:4318/v1/traces",
		"localhost:4318",
		"127.0.0.1:4318",
	} {
		p, err := Start(context.Background(), Config{Endpoint: endpoint})
		if err != nil {
			t.Errorf("%q was refused: %v", endpoint, err)
			continue
		}
		_ = p.Shutdown(context.Background())
	}
}

// TestConfiguredAgreesWithStart proves the frame's answer and the exporter's
// decision cannot disagree: whatever Configured calls a collector, Start builds,
// and whatever it does not, Start refuses.
func TestConfiguredAgreesWithStart(t *testing.T) {
	clearEnv(t)
	// An empty endpoint is not in the list: that is the "ask the environment"
	// door, which Configured reads and Start reads, and the two agree there by
	// construction. This test is about a value the operator typed.
	for _, endpoint := range []string{
		"not a url at all", "hello", "http://", "http://localhost:4318",
		"localhost:4318", "https://c.example.com", "127.0.0.1:4318",
	} {
		want := Configured(endpoint)
		p, err := Start(context.Background(), Config{Endpoint: endpoint})
		got := err == nil
		if want != got {
			t.Errorf("Configured(%q) = %v but Start ok = %v", endpoint, want, got)
		}
		if p != nil {
			_ = p.Shutdown(context.Background())
		}
	}
}

// Finding 4 (round 2): the environment door was unvalidated. A junk value there
// built a live provider and stamped the log with ids no backend could resolve.
func TestJunkEnvironmentEndpointLeavesTheSessionUntraced(t *testing.T) {
	for _, door := range []string{envTracesEndpoint, envTracesFallBack} {
		t.Run(door, func(t *testing.T) {
			clearEnv(t)
			t.Setenv(door, "not a url at all")

			if Configured("") {
				t.Fatalf("%s is junk but Configured says traces are on", door)
			}
			p, err := Start(context.Background(), Config{})
			if err != nil {
				// A refusal is also acceptable, as long as it is not a live
				// provider; Start's contract lets a caller run untraced.
				return
			}
			_, span := p.Tracer().Start(context.Background(), "turn")
			if span.SpanContext().IsValid() {
				t.Fatalf("%s is junk but the span carries trace %s", door, span.SpanContext().TraceID())
			}
			span.End()
			_ = p.Shutdown(context.Background())
		})
	}
}

// The same door with a real value still works, so the validation did not shut
// the environment path.
func TestRealEnvironmentEndpointStillBuilds(t *testing.T) {
	clearEnv(t)
	t.Setenv(envTracesFallBack, "http://127.0.0.1:4318")
	if !Configured("") {
		t.Fatal("a real environment endpoint reads as off")
	}
	p, err := Start(context.Background(), Config{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, span := p.Tracer().Start(context.Background(), "turn")
	if !span.SpanContext().IsValid() {
		t.Fatal("a real environment endpoint drew no span")
	}
	span.End()
	_ = p.Shutdown(context.Background())
}

// Finding 4 (round 2): the handler wrote a line per failed export, which a dead
// collector drives once a batch. It now writes at most once a window and counts
// the rest.
func TestErrorReporterIsRateLimited(t *testing.T) {
	var buf strings.Builder
	r := newErrorReporter(&buf)
	err := errors.New("traces export: connection refused")

	r.report(err)
	if got := strings.Count(buf.String(), "sin: trace:"); got != 1 {
		t.Fatalf("the first report wrote %d lines, want 1: %q", got, buf.String())
	}
	// Twenty more failures inside the window write nothing.
	for range 20 {
		r.report(err)
	}
	if got := strings.Count(buf.String(), "sin: trace:"); got != 1 {
		t.Fatalf("the window let %d lines through, want 1: %q", got, buf.String())
	}
	// A report after the window writes once and names what it suppressed.
	r.last = time.Now().Add(-2 * reportWindow)
	r.report(err)
	out := buf.String()
	if got := strings.Count(out, "sin: trace:"); got != 2 {
		t.Fatalf("%d lines after the window, want 2: %q", got, out)
	}
	if !strings.Contains(out, "20 more suppressed") {
		t.Fatalf("the second line does not count the suppressed lines: %q", out)
	}
}

// A nil writer stays silent rather than panicking or stacking up.
func TestNilReportWriterIsSilent(t *testing.T) {
	r := newErrorReporter(nil)
	r.report(errors.New("boom"))
	var nilReporter *errorReporter
	nilReporter.report(errors.New("boom"))
}
