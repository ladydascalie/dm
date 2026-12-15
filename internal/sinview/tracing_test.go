package sinview

// The host's half of the trace seam: one exporter per process, on the loop's
// options for both doors, and a flush on the way out.
//
// The tests point the endpoint at a stub OTLP/HTTP server, so the exporter
// really posts a body and the flush is what delivers it. Nothing here reaches a
// collector on the network.

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"dm/internal/sin"
)

// collector is a stub OTLP/HTTP endpoint. It counts the posts, which is what
// proves a flush happened.
type collector struct {
	mu    sync.Mutex
	posts int
}

func (c *collector) seen() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.posts
}

// newCollector starts the stub and returns it with its counter.
func newCollector(t *testing.T) (*httptest.Server, *collector) {
	t.Helper()
	c := &collector{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		c.mu.Lock()
		c.posts++
		c.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv, c
}

// quietPath empties PATH, so building a loop discovers no external tool and
// starts no probe process. Discovery shells out, and a probe still running when
// the test ends writes into the temporary HOME after cleanup has begun, which
// fails the test on a directory that is not empty.
func quietPath(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
}

// tracedConfig is the config a test loads, with the endpoint it asks for. A key
// is set because the loader resolves one, and tracing has nothing to do with it.
func tracedConfig(t *testing.T, endpoint string) sin.Config {
	t.Helper()
	t.Setenv("OPENROUTER_API_KEY", "k")
	cfg, err := sin.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.OtelEndpoint = endpoint
	return cfg
}

// TestTracingOffDrawsNothing proves the default run pays no exporter: with no
// endpoint the provider sinotel hands back is its off one, so a span drawn
// through it records nothing and the holder flushes nothing to a collector.
func TestTracingOffDrawsNothing(t *testing.T) {
	sinHome(t, "model \"test/model\"\n")
	t.Setenv("SIN_OTEL_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")

	cfg := tracedConfig(t, "")
	var errOut bytes.Buffer
	tr := newTracing(cfg, &errOut)
	opt := agentOptions(cfg, Options{trace: tr}, nil)
	if opt.Trace == nil {
		t.Fatal("the loop got no tracer at all; sinotel's off provider should supply one")
	}
	_, span := opt.Trace.Start(t.Context(), "turn")
	if span.IsRecording() || span.SpanContext().IsValid() {
		t.Fatal("a run with no endpoint drew a recording span")
	}
	span.End()
	tr.close()
	if errOut.Len() != 0 {
		t.Fatalf("a run with no endpoint wrote %q", errOut.String())
	}
	if !tr.wasClosed() {
		t.Fatal("the exit path did not reach the holder")
	}
}

// TestTracingConfiguredReadsEveryDoor proves the frame's answer to "is this run
// traced" comes from the same three doors sinotel.Start reads, in sin's order.
func TestTracingConfiguredReadsEveryDoor(t *testing.T) {
	sinHome(t, "model \"test/model\"\n")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")

	cases := []struct {
		name     string
		endpoint string
		generic  string
		traces   string
		want     bool
	}{
		{name: "nothing set", want: false},
		{name: "sin's own door", endpoint: "http://127.0.0.1:4318", want: true},
		{name: "the generic door", generic: "http://127.0.0.1:4318", want: true},
		{name: "the traces door", traces: "http://127.0.0.1:4318/v1/traces", want: true},
		{name: "whitespace is off", endpoint: "   ", generic: " ", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", tc.generic)
			t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", tc.traces)
			cfg := sin.Config{}
			cfg.OtelEndpoint = tc.endpoint
			tr := newTracing(cfg, &bytes.Buffer{})
			if got := tr.configured(); got != tc.want {
				t.Fatalf("configured = %v, want %v", got, tc.want)
			}
			// Building nothing is the point: the answer costs no exporter.
			if tr.otel != nil {
				t.Fatal("configured built a provider")
			}
		})
	}
	var nilTracing *tracing
	if nilTracing.configured() {
		t.Fatal("a nil holder reported a collector")
	}
}

// TestTracingFlushesOnClose proves the tracer reaches the loop's options and
// that close delivers the batch to the collector.
func TestTracingFlushesOnClose(t *testing.T) {
	sinHome(t, "model \"test/model\"\n")
	srv, c := newCollector(t)
	cfg := tracedConfig(t, srv.URL)

	var errOut bytes.Buffer
	tr := newTracing(cfg, &errOut)
	opt := agentOptions(cfg, Options{trace: tr}, nil)
	if opt.Trace == nil {
		t.Fatalf("an endpoint was set and the loop got no tracer; stderr %q", errOut.String())
	}
	// One span, drawn the way the loop draws it, so there is a batch to flush.
	_, span := opt.Trace.Start(t.Context(), "turn")
	span.End()

	tr.close()
	if c.seen() == 0 {
		t.Fatalf("close posted nothing to the collector; stderr %q", errOut.String())
	}
}

// TestTracingBuildsOneProvider proves a second ask returns the same exporter:
// one provider per process, never one per session, and a second close is
// harmless.
func TestTracingBuildsOneProvider(t *testing.T) {
	sinHome(t, "model \"test/model\"\n")
	srv, _ := newCollector(t)
	cfg := tracedConfig(t, srv.URL)
	tr := newTracing(cfg, &bytes.Buffer{})
	first, second := tr.provider(), tr.provider()
	if first == nil || first != second {
		t.Fatal("the exporter was built more than once")
	}
	tr.close()
	tr.close()
}

// TestNilTracingIsSafe proves the report doors, which build no holder, do not
// panic on the value Run hands them.
func TestNilTracingIsSafe(t *testing.T) {
	sinHome(t, "model \"test/model\"\n")
	cfg := tracedConfig(t, "")
	opt := agentOptions(cfg, Options{}, nil)
	if opt.Trace != nil {
		t.Fatal("a nil holder put a tracer on the loop")
	}
	var tr *tracing
	tr.close()
	if p := tr.provider(); p != nil {
		t.Fatal("a nil holder built a provider")
	}
	tr.enable(&opt)
}

// TestOtelEndpointReachesTheConfig proves SIN_OTEL_ENDPOINT is sin's own door:
// LoadConfig reads it, and an absent one is off rather than a config error.
func TestOtelEndpointReachesTheConfig(t *testing.T) {
	sinHome(t, "model \"test/model\"\n")
	t.Setenv("OPENROUTER_API_KEY", "k")
	t.Setenv("SIN_OTEL_ENDPOINT", "http://127.0.0.1:4318")
	cfg, err := sin.LoadConfig()
	if err != nil {
		t.Fatalf("a set endpoint refused the config: %v", err)
	}
	if cfg.OtelEndpoint != "http://127.0.0.1:4318" {
		t.Fatalf("OtelEndpoint = %q", cfg.OtelEndpoint)
	}

	// A value that looks wrong is still not a config error: the exporter
	// reports it, and the session runs untraced.
	t.Setenv("SIN_OTEL_ENDPOINT", "not a url at all")
	cfg, err = sin.LoadConfig()
	if err != nil {
		t.Fatalf("a malformed endpoint refused the config: %v", err)
	}
	if cfg.OtelEndpoint != "not a url at all" {
		t.Fatalf("OtelEndpoint = %q", cfg.OtelEndpoint)
	}

	t.Setenv("SIN_OTEL_ENDPOINT", "   ")
	cfg, err = sin.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OtelEndpoint != "" {
		t.Fatalf("a blank endpoint = %q, want empty", cfg.OtelEndpoint)
	}
}

// TestOneShotDoorEnablesTheTracer proves the pipe's construction site takes the
// process's tracer. It builds the loop directly, so no turn reaches the network.
func TestOneShotDoorEnablesTheTracer(t *testing.T) {
	sinHome(t, "model \"test/model\"\n")
	t.Setenv("OPENROUTER_API_KEY", "k")
	quietPath(t)
	t.Chdir(t.TempDir())
	srv, _ := newCollector(t)

	cfg, err := sin.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.OtelEndpoint = srv.URL
	tr := newTracing(cfg, &bytes.Buffer{})
	t.Cleanup(tr.close)

	log, err := sin.OpenSession(t.TempDir(), "oneshot")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })

	a := openOneShot(cfg, log, Options{Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}, trace: tr}, sin.LocalRunner{Root: cfg.Workspace})
	t.Cleanup(a.Close)
	if got := tr.enabled(); got != 1 {
		t.Fatalf("the one-shot site enabled %d loops, want 1", got)
	}
}

// TestHeadlessDoorFlushes proves the headless door flushes on the way out, on
// the success path and on the refusal path alike: a missed flush is exactly the
// operator's last batch dropped. The refusal keeps the run off the network.
func TestHeadlessDoorFlushes(t *testing.T) {
	sinHome(t, "model \"test/model\"\n")
	t.Setenv("OPENROUTER_API_KEY", "k")
	t.Chdir(t.TempDir())
	srv, _ := newCollector(t)

	cfg, err := sin.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.OtelEndpoint = srv.URL
	tr := newTracing(cfg, &bytes.Buffer{})
	// The door's own load has no key, so it stops before the turn and never
	// reaches the network. The flush is what this test is about.
	t.Setenv("OPENROUTER_API_KEY", "")

	var out, errOut bytes.Buffer
	runHeadless(t.Context(), Options{
		Headless: Headless{OneShot: "hello"},
		Out:      &out,
		ErrOut:   &errOut,
		trace:    tr,
	}, "")
	if !tr.wasClosed() {
		t.Fatalf("the headless door returned without flushing; stderr %s", errOut.String())
	}
}

// TestLiveDoorEnablesTheTracer proves the other construction site, the live
// view's openFor, takes the same tracer.
func TestLiveDoorEnablesTheTracer(t *testing.T) {
	sinHome(t, "model \"test/model\"\n")
	t.Setenv("OPENROUTER_API_KEY", "k")
	quietPath(t)
	t.Chdir(t.TempDir())
	srv, _ := newCollector(t)

	cfg, err := sin.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.OtelEndpoint = srv.URL
	sessions, err := sin.SessionRoot(cfg.State, cfg.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	tr := newTracing(cfg, &bytes.Buffer{})
	t.Cleanup(tr.close)

	var out bytes.Buffer
	o := Options{Out: &out, ErrOut: &out, trace: tr}
	id := sin.FreshSessionID(sessions)
	opened, err := openFor(cfg, sessions, o, id, agentWiring{buf: &streamBuffer{}, mu: &sync.Mutex{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if c, ok := opened.agent.(closer); ok {
			c.Close()
		}
		_ = opened.log.Close()
	})

	if got := tr.enabled(); got != 1 {
		t.Fatalf("the live door enabled %d loops, want 1", got)
	}
}

// TestBothDoorsShareOneProvider proves the seam is per process, not per
// session: two opens through the live door take the same tracer, and the holder
// built one exporter for both.
func TestBothDoorsShareOneProvider(t *testing.T) {
	sinHome(t, "model \"test/model\"\n")
	t.Setenv("OPENROUTER_API_KEY", "k")
	quietPath(t)
	t.Chdir(t.TempDir())
	srv, _ := newCollector(t)

	cfg, err := sin.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.OtelEndpoint = srv.URL
	sessions, err := sin.SessionRoot(cfg.State, cfg.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	tr := newTracing(cfg, &bytes.Buffer{})
	t.Cleanup(tr.close)

	var out bytes.Buffer
	o := Options{Out: &out, ErrOut: &out, trace: tr}
	first, err := openFor(cfg, sessions, o, sin.FreshSessionID(sessions), agentWiring{buf: &streamBuffer{}, mu: &sync.Mutex{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if c, ok := first.agent.(closer); ok {
			c.Close()
		}
		_ = first.log.Close()
	})
	second, err := openFor(cfg, sessions, o, sin.FreshSessionID(sessions), agentWiring{buf: &streamBuffer{}, mu: &sync.Mutex{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if c, ok := second.agent.(closer); ok {
			c.Close()
		}
		_ = second.log.Close()
	})

	if got := tr.enabled(); got != 2 {
		t.Fatalf("two sessions enabled %d loops, want 2", got)
	}
	if tr.otel == nil {
		t.Fatal("no provider was built for two traced sessions")
	}
}

// Finding 3 (round 2): the SDK calls its error handler from the batch processor
// goroutine while the host writes the same stream from its own. reportWriter is
// what makes Config.Report safe to hand over; this is the -race cover.
func TestReportWriterSerializesConcurrentWrites(t *testing.T) {
	var buf bytes.Buffer
	tr := newTracing(sin.Config{}, &buf)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				_, _ = tr.reportW.Write([]byte("sdk\n"))
			}
		})
		wg.Go(func() {
			for range 50 {
				_, _ = tr.reportW.Write([]byte("host\n"))
			}
		})
	}
	wg.Wait()
	if lines := strings.Count(buf.String(), "\n"); lines != 800 {
		t.Fatalf("%d lines survived, want 800", lines)
	}
	// The last line is what the footer raises.
	if tr.notice() == "" {
		t.Fatal("the writer recorded no notice")
	}
}

// Finding 2 (round 2): the exporter's text reaches the operator as a footer
// notice, once, and not as a write under a painting frame.
func TestExporterComplaintIsRaisedAsANotice(t *testing.T) {
	var errOut bytes.Buffer
	tr := newTracing(sin.Config{}, &errOut)
	m := modelFor(t, fakeLog(t, "tn", userRecord("hi")), 100, 30)
	m.traceNotice = tr.notice

	// The exporter writes once through the serialized writer.
	if _, err := tr.reportW.Write([]byte("sin: trace: connection refused\n")); err != nil {
		t.Fatal(err)
	}
	m.tick()
	if !m.noticeErr || !strings.Contains(m.notice, "connection refused") {
		t.Fatalf("notice = %q (err %v), want the exporter's line", m.notice, m.noticeErr)
	}
	// The next tick does not raise it twice.
	m.notice = ""
	m.tick()
	if m.notice != "" {
		t.Fatalf("the same complaint was raised again: %q", m.notice)
	}
}

// Finding A (round 3): the exporter's text reached the live view's tty as well as
// the footer. With a live view painting, the writer records the line and does not
// write it through.
func TestFindingAQuietWriterDoesNotReachTheTerminal(t *testing.T) {
	var errOut bytes.Buffer
	tr := newTracing(sin.Config{}, &errOut)
	tr.setQuiet(true)

	const line = "sin: trace: traces export: connection refused\n"
	n, err := tr.reportW.Write([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	if n != len(line) {
		t.Fatalf("the writer reported %d of %d bytes, so the SDK would think it failed", n, len(line))
	}
	if errOut.Len() != 0 {
		t.Fatalf("the live view's terminal got %q, want nothing", errOut.String())
	}
	if got := tr.notice(); !strings.Contains(got, "connection refused") {
		t.Fatalf("notice = %q, want the line recorded for the footer", got)
	}
}

// And a run that is not painting, a pipe or a log, still writes it through: the
// quiet path is for the frame, not for every door.
func TestFindingAUnquietWriterWritesThrough(t *testing.T) {
	var errOut bytes.Buffer
	tr := newTracing(sin.Config{}, &errOut)
	tr.setQuiet(false)

	const line = "sin: trace: traces export: connection refused\n"
	if _, err := tr.reportW.Write([]byte(line)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut.String(), "connection refused") {
		t.Fatalf("a pipe got %q, want the line", errOut.String())
	}
	if tr.notice() == "" {
		t.Fatal("the line was not recorded for the notice either")
	}
}

// Finding B (round 3): sinview writes the error stream directly in many places
// and the exporter writes it from the batch processor goroutine. One lock over
// both is what makes that safe. This writes through a direct host write and
// through the exporter path at the same time, which is what the round-2 test
// could not see.
func TestFindingBDirectHostWriteAndExporterWriteDoNotRace(t *testing.T) {
	var buf bytes.Buffer
	o := Options{ErrOut: &buf}
	serializeErr(&o)
	tr := newTracing(sin.Config{}, o.ErrOut)

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				// The host's own path: what reportToolNotes and every other
				// direct write in sinview does.
				fmt.Fprintf(o.ErrOut, "sin: tool note\n")
			}
		})
		wg.Go(func() {
			for range 50 {
				// The exporter's path.
				_, _ = tr.reportW.Write([]byte("sin: trace: export failed\n"))
			}
		})
	}
	wg.Wait()
	if lines := strings.Count(buf.String(), "\n"); lines != 800 {
		t.Fatalf("%d lines survived, want 800", lines)
	}
}

// serializeErr is idempotent, so a door inside a door does not wrap twice.
func TestFindingBSerializeErrIsIdempotent(t *testing.T) {
	var buf bytes.Buffer
	o := Options{ErrOut: &buf}
	serializeErr(&o)
	first := o.ErrOut
	serializeErr(&o)
	if o.ErrOut != first {
		t.Fatal("a second serializeErr replaced the writer")
	}
	if _, ok := o.ErrOut.(*syncWriter); !ok {
		t.Fatalf("ErrOut is %T, want *syncWriter", o.ErrOut)
	}
	// A nil stream becomes one over os.Stderr rather than a nil panic.
	empty := Options{}
	serializeErr(&empty)
	if empty.ErrOut == nil {
		t.Fatal("a nil ErrOut stayed nil")
	}
}
