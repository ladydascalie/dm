package sin

// The span tree is proved with a fake tracer, not with the SDK. internal/sin
// imports the trace API and nothing else, so the test builds the same two
// interfaces the loop uses and records what it is handed.

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// spanRecord is one span the fake tracer saw, as the assertions read it.
type spanRecord struct {
	name   string
	attrs  map[string]attribute.Value
	parent trace.SpanID
	id     trace.SpanID
	ended  bool
}

// fakeTracer draws spans into a slice. It hands every span a valid context, so
// the loop stamps the session with a trace id exactly as it would with a real
// provider.
type fakeTracer struct {
	// Tracer is embedded and nil: it is how a type outside the API package
	// satisfies the interface's unexported method. Start below shadows it.
	trace.Tracer
	mu    sync.Mutex
	spans []*spanRecord
	byID  map[trace.SpanID]*spanRecord
	trace trace.TraceID
	next  uint8
}

func newFakeTracer() *fakeTracer {
	var id trace.TraceID
	for i := range id {
		id[i] = byte(i + 1)
	}
	return &fakeTracer{byID: map[trace.SpanID]*spanRecord{}, trace: id}
}

func (f *fakeTracer) Start(ctx context.Context, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	cfg := trace.NewSpanStartConfig(opts...)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	var id trace.SpanID
	id[0] = f.next
	rec := &spanRecord{name: name, attrs: map[string]attribute.Value{}, id: id}
	for _, kv := range cfg.Attributes() {
		rec.attrs[string(kv.Key)] = kv.Value
	}
	if parent := trace.SpanContextFromContext(ctx); parent.IsValid() {
		rec.parent = parent.SpanID()
	}
	f.spans = append(f.spans, rec)
	f.byID[id] = rec
	sc := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    f.trace,
		SpanID:     id,
		TraceFlags: trace.FlagsSampled,
	})
	return trace.ContextWithSpanContext(ctx, sc), &fakeSpan{tracer: f, rec: rec, sc: sc}
}

// named returns the spans called name, oldest first.
func (f *fakeTracer) named(name string) []*spanRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*spanRecord
	for _, s := range f.spans {
		if s.name == name {
			out = append(out, s)
		}
	}
	return out
}

// root returns the one span with no parent.
func (f *fakeTracer) root(t *testing.T) *spanRecord {
	t.Helper()
	var roots []*spanRecord
	for _, s := range f.named(spanTurn) {
		if s.parent == (trace.SpanID{}) {
			roots = append(roots, s)
		}
	}
	if len(roots) != 1 {
		t.Fatalf("the turn has %d root spans, want 1", len(roots))
	}
	return roots[0]
}

// unended returns the spans that were never ended, which is the leak a turn
// must not have.
func (f *fakeTracer) unended() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, s := range f.spans {
		if !s.ended {
			out = append(out, s.name)
		}
	}
	sort.Strings(out)
	return out
}

// str reads a string attribute, empty when it is absent.
func (r *spanRecord) str(key string) string {
	v, ok := r.attrs[key]
	if !ok {
		return ""
	}
	return v.AsString()
}

// num reads an int attribute, and reports whether it was set.
func (r *spanRecord) num(key string) (int64, bool) {
	v, ok := r.attrs[key]
	if !ok {
		return 0, false
	}
	return v.AsInt64(), true
}

// fakeSpan records the two calls the loop makes after a span opens.
type fakeSpan struct {
	trace.Span
	tracer *fakeTracer
	rec    *spanRecord
	sc     trace.SpanContext
}

func (s *fakeSpan) End(...trace.SpanEndOption) {
	s.tracer.mu.Lock()
	s.rec.ended = true
	s.tracer.mu.Unlock()
}

func (s *fakeSpan) SetAttributes(kv ...attribute.KeyValue) {
	s.tracer.mu.Lock()
	defer s.tracer.mu.Unlock()
	for _, a := range kv {
		s.rec.attrs[string(a.Key)] = a.Value
	}
}

func (s *fakeSpan) SpanContext() trace.SpanContext { return s.sc }

func (s *fakeSpan) IsRecording() bool { return true }

func (s *fakeSpan) SetName(string) {}

func (s *fakeSpan) SetStatus(_ codes.Code, _ string) {}

// tracedAgent is testAgent with a fake tracer on it.
func tracedAgent(t *testing.T, url string) (*Agent, *fakeTracer) {
	t.Helper()
	f := newFakeTracer()
	a := testAgent(t, url)
	a.trace = f
	return a, f
}

// TestTurnSpanTree proves one turn draws one root with a model call under it,
// and that the root carries the session, the model and the turn's own numbers.
func TestTurnSpanTree(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, streamText("ok", 11, 3))
	}))
	defer srv.Close()

	a, f := tracedAgent(t, srv.URL)
	if err := a.Turn(context.Background(), "hello there"); err != nil {
		t.Fatal(err)
	}

	root := f.root(t)
	if got := root.str(attrSession); got != a.Session().ID() {
		t.Errorf("%s = %q, want the session id %q", attrSession, got, a.Session().ID())
	}
	if got := root.str(attrGenAIRequestModel); got != "test/model" {
		t.Errorf("%s = %q", attrGenAIRequestModel, got)
	}
	if got, ok := root.num(attrInputChars); !ok || got != int64(len("hello there")) {
		t.Errorf("%s = %d, want the typed length", attrInputChars, got)
	}
	if got := root.str(attrTurnEnd); got != endAnswered {
		t.Errorf("%s = %q, want %q", attrTurnEnd, got, endAnswered)
	}

	calls := f.named(spanModelCall)
	if len(calls) != 1 {
		t.Fatalf("%d model.call spans, want 1", len(calls))
	}
	call := calls[0]
	if call.parent != root.id {
		t.Error("the model.call span is not a child of the turn")
	}
	if got, ok := call.num(attrGenAIInputTokens); !ok || got != 11 {
		t.Errorf("%s = %d, want 11", attrGenAIInputTokens, got)
	}
	if got, ok := call.num(attrGenAIOutputTokens); !ok || got != 3 {
		t.Errorf("%s = %d, want 3", attrGenAIOutputTokens, got)
	}
	if got := call.str(attrGenAISystem); got != genAISystem {
		t.Errorf("%s = %q", attrGenAISystem, got)
	}
	if left := f.unended(); len(left) > 0 {
		t.Fatalf("spans left unended: %v", left)
	}
}

// TestToolSpansAreChildren proves one span per call in a batch, named, sized and
// closed, with the arguments' length only.
func TestToolSpansAreChildren(t *testing.T) {
	srv := newAnswerServer(t, streamCall("read", 4, 1), streamText("done", 5, 2))
	a, f := tracedAgent(t, srv.URL)
	if err := a.Turn(context.Background(), "read the file"); err != nil {
		t.Fatal(err)
	}
	root := f.root(t)
	tools := f.named(spanTool)
	if len(tools) != 1 {
		t.Fatalf("%d tool spans, want 1", len(tools))
	}
	tool := tools[0]
	if tool.parent != root.id {
		t.Error("the tool span is not a child of the turn")
	}
	if got := tool.str(attrToolName); got != "read" {
		t.Errorf("%s = %q, want read", attrToolName, got)
	}
	if _, ok := tool.num(attrToolArgs); !ok {
		t.Error("the tool span recorded no argument size")
	}
	if _, ok := tool.num(attrToolResult); !ok {
		t.Error("the tool span recorded no result size")
	}
	if left := f.unended(); len(left) > 0 {
		t.Fatalf("spans left unended: %v", left)
	}
}

// TestGateSpanRecordsDecision proves a gate draws a span whose answer is the
// decision, never the operator's words.
func TestGateSpanRecordsDecision(t *testing.T) {
	srv := newAnswerServer(t, streamCall("read", 4, 1), streamText("done", 5, 2))
	a, f := tracedAgent(t, srv.URL)
	// One round of allowance, and the model asks for a tool on the first call,
	// so the turn reaches the boundary and the gate answers Continue.
	a.rounds = 1
	a.asker = &stubAsker{answers: []string{"picked: Continue"}}
	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	gates := f.named(spanGate)
	if len(gates) != 1 {
		t.Fatalf("%d gate spans, want 1", len(gates))
	}
	if got := gates[0].str(attrGateAnswer); got != "continue" {
		t.Errorf("%s = %q, want continue", attrGateAnswer, got)
	}
	if left := f.unended(); len(left) > 0 {
		t.Fatalf("spans left unended: %v", left)
	}
}

// TestFoldSpan proves a fold draws its own span with the sizes it folded, and
// that the summary itself is not an attribute.
func TestFoldSpan(t *testing.T) {
	const summary = "the operator asked about folding"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, streamText(summary, 7, 4))
	}))
	defer srv.Close()

	a, f := tracedAgent(t, srv.URL)
	for i := range 10 {
		if err := a.log.append(Message{Role: "user", Content: fmt.Sprintf("m%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Fold(context.Background()); err != nil {
		t.Fatal(err)
	}
	folds := f.named(spanFold)
	if len(folds) != 1 {
		t.Fatalf("%d fold spans, want 1", len(folds))
	}
	if got, ok := folds[0].num(attrFoldMessages); !ok || got <= 0 {
		t.Errorf("%s = %d, want the message count", attrFoldMessages, got)
	}
	if got, ok := folds[0].num(attrFoldBytes); !ok || got <= 0 {
		t.Errorf("%s = %d, want the byte count", attrFoldBytes, got)
	}
	if len(f.named(spanModelCall)) != 1 {
		t.Errorf("the fold's call drew %d model.call spans, want 1", len(f.named(spanModelCall)))
	}
	for key, v := range folds[0].attrs {
		if strings.Contains(fmt.Sprint(v.AsInterface()), summary) {
			t.Fatalf("the fold span's %s carries the summary", key)
		}
	}
	if left := f.unended(); len(left) > 0 {
		t.Fatalf("spans left unended: %v", left)
	}
}

// TestHandoffSpanIsUnderTheTurn proves the handoff's call is a model.call under
// the turn, so the last call of a gated turn is measured like any other.
func TestHandoffSpanIsUnderTheTurn(t *testing.T) {
	srv := newAnswerServer(t, streamCall("read", 4, 1), streamText("handed off", 5, 2))
	a, f := tracedAgent(t, srv.URL)
	a.rounds = 1
	a.asker = &stubAsker{answers: []string{"picked: Hand off"}}
	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	root := f.root(t)
	// The batch's call, then the handoff's.
	calls := f.named(spanModelCall)
	if len(calls) != 2 {
		t.Fatalf("%d model.call spans, want 2", len(calls))
	}
	for _, call := range calls {
		if call.parent != root.id {
			t.Error("a model.call span is not a child of the turn")
		}
	}
	if got := root.str(attrTurnEnd); got != endGate {
		t.Errorf("%s = %q, want %q", attrTurnEnd, got, endGate)
	}
	if left := f.unended(); len(left) > 0 {
		t.Fatalf("spans left unended: %v", left)
	}
}

// TestNoEndpointDrawsNothing proves a nil tracer is the untraced session: no
// panics, no spans, and no trace id in the log.
func TestNoEndpointDrawsNothing(t *testing.T) {
	srv := newAnswerServer(t, streamText("ok", 3, 1))
	a := testAgent(t, srv.URL)
	if err := a.Turn(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if got := a.Session().TraceID(); got != "" {
		t.Fatalf("TraceID = %q, want empty", got)
	}
	for _, r := range a.Session().Transcript() {
		if r.Trace != "" {
			t.Fatalf("record %d carries trace %q with no tracer", r.Seq, r.Trace)
		}
	}
}

// TestZeroAgentIsSafe proves every span call site survives a zero Agent, which
// is what a caller that forgot to wire one reaches.
func TestZeroAgentIsSafe(t *testing.T) {
	var a Agent
	ctx, span := a.startSpan(context.Background(), spanTurn)
	if ctx == nil {
		t.Fatal("startSpan returned a nil context")
	}
	if span == nil {
		t.Fatal("startSpan returned a nil span")
	}
	span.End()

	turn := a.beginTurn(context.Background(), "x")
	turn.close(nil)

	var nilAgent *Agent
	//nolint:staticcheck // a nil ctx is exactly what the guard is for: a host may hand one over.
	_, span = nilAgent.startSpan(nil, spanTool)
	span.End()
	if got := nilAgent.modelName(); got != "" {
		t.Fatalf("modelName on a nil agent = %q", got)
	}
	if got := nilAgent.sessionID(); got != "" {
		t.Fatalf("sessionID on a nil agent = %q", got)
	}
	endSpan(nil)
	endModelCall(nil, nil)
	endTool(nil, "")
	finishGate(nil, gateCarry)

	var nilSession *Session
	nilSession.holdTrace("abc", nil)()
	if got := nilSession.TraceID(); got != "" {
		t.Fatalf("TraceID on a nil session = %q", got)
	}
}

// TestTurnErrorEndsSpans proves an early return ends the tree: the provider
// fails, the turn fails, and nothing is left open.
func TestTurnErrorEndsSpans(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"no capacity available"}}`, http.StatusBadRequest)
	}))
	defer srv.Close()

	a, f := tracedAgent(t, srv.URL)
	err := a.Turn(context.Background(), "hello")
	if err == nil {
		t.Fatal("a 400 was accepted")
	}
	if left := f.unended(); len(left) > 0 {
		t.Fatalf("spans left unended after a failed turn: %v", left)
	}
	root := f.root(t)
	if got := root.str(attrTurnEnd); got != endError {
		t.Errorf("%s = %q, want %q", attrTurnEnd, got, endError)
	}
	if got := root.str(attrGenAIRequestModel); got != "" && got != "test/model" {
		t.Errorf("%s = %q", attrGenAIRequestModel, got)
	}
}

// TestTurnStampsTraceOnRecords proves every record a turn writes carries its
// trace id, and a record written between turns carries none.
func TestTurnStampsTraceOnRecords(t *testing.T) {
	srv := newAnswerServer(t, streamText("ok", 3, 1))
	a, f := tracedAgent(t, srv.URL)
	if err := a.Turn(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	want := f.trace.String()
	recs := a.Session().Transcript()
	if len(recs) == 0 {
		t.Fatal("the turn wrote nothing")
	}
	for _, r := range recs {
		if r.Trace != want {
			t.Fatalf("record %d (%s) carries trace %q, want %q", r.Seq, r.Kind, r.Trace, want)
		}
	}
	if got := a.Session().TraceID(); got != "" {
		t.Fatalf("the session kept trace %q after the turn", got)
	}

	// A record written outside a turn carries no trace.
	if err := a.Session().Note("test", "outside"); err != nil {
		t.Fatal(err)
	}
	recs = a.Session().Transcript()
	if got := recs[len(recs)-1].Trace; got != "" {
		t.Fatalf("a record written between turns carries trace %q", got)
	}
}

// TestKeyPathRecordCarriesTheTurnTrace proves a record written from another
// goroutine while the turn holds a trace is stamped with it, under the lock.
func TestKeyPathRecordCarriesTheTurnTrace(t *testing.T) {
	dir := t.TempDir()
	log, err := OpenSession(dir, "conc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })

	release := log.holdTrace("4bf92f3577b34da6a3ce929d0e0e4736", "owner")
	var wg sync.WaitGroup
	wg.Go(func() {
		if err := log.Note("key", "typed"); err != nil {
			t.Error(err)
		}
	})
	wg.Wait()
	recs := log.Transcript()
	if got := recs[len(recs)-1].Trace; got != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("concurrent record trace = %q", got)
	}
	release()
	if got := log.TraceID(); got != "" {
		t.Fatalf("TraceID after release = %q", got)
	}
}

// TestTraceSurvivesReplay proves a log written with trace ids replays them, and
// a log written without any still replays.
func TestTraceSurvivesReplay(t *testing.T) {
	dir := t.TempDir()
	log, err := OpenSession(dir, "replay")
	if err != nil {
		t.Fatal(err)
	}
	release := log.holdTrace("0af7651916cd43dd8448eb211c80319c", "owner")
	if err := log.appendInput(Message{Role: "user", Content: "hi"}, ""); err != nil {
		t.Fatal(err)
	}
	release()
	// An old log: one record with no trace field at all.
	if err := osAppendLine(log.Path(), `{"kind":"msg","ts":"2020-01-01T00:00:00Z","seq":99,"msg":{"role":"user","content":"old"}}`); err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenSession(dir, "replay")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	recs := reopened.Transcript()
	if len(recs) != 2 {
		t.Fatalf("%d records replayed, want 2", len(recs))
	}
	if got := recs[0].Trace; got != "0af7651916cd43dd8448eb211c80319c" {
		t.Errorf("replayed trace = %q", got)
	}
	if got := recs[1].Trace; got != "" {
		t.Errorf("a record with no trace field replayed as %q", got)
	}
}

// TestNoSecretReachesASpan proves the hard rule: no attribute carries message
// content, a tool argument, a tool result or a command line.
func TestNoSecretReachesASpan(t *testing.T) {
	const secret = "sk-live-TOPSECRET"
	srv := newAnswerServer(t, streamCall("read", 4, 1), streamText(secret, 5, 2))
	a, f := tracedAgent(t, srv.URL)
	if err := a.Turn(context.Background(), "my key is "+secret); err != nil {
		t.Fatal(err)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.spans) == 0 {
		t.Fatal("the turn drew no spans")
	}
	for _, s := range f.spans {
		for key, v := range s.attrs {
			text := fmt.Sprint(v.AsInterface())
			if strings.Contains(text, secret) {
				t.Fatalf("span %s attribute %s carries the secret", s.name, key)
			}
		}
	}
	// The rule in the other direction: the answer itself never reaches one
	// either.
	for _, s := range f.spans {
		for key, v := range s.attrs {
			if v.Type() == attribute.STRING && v.AsString() == secret {
				t.Fatalf("span %s attribute %s carries the answer", s.name, key)
			}
		}
	}
}

// TestErroredTurnKeepsNoSecret proves a failure's text, which may carry a path
// or a provider body, stays out of the span: the end reason is a word.
func TestErroredTurnKeepsNoSecret(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"invalid key sk-live-TOPSECRET"}}`, http.StatusBadRequest)
	}))
	defer srv.Close()

	a, f := tracedAgent(t, srv.URL)
	if err := a.Turn(context.Background(), "hi"); err == nil {
		t.Fatal("a 400 was accepted")
	}
	root := f.root(t)
	for key, v := range root.attrs {
		if strings.Contains(fmt.Sprint(v.AsInterface()), "TOPSECRET") {
			t.Fatalf("the turn span's %s carries the provider's body", key)
		}
	}
}

// osAppendLine appends one line to a log, which is how the replay test writes a
// record no current binary would write.
func osAppendLine(path, line string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = io.WriteString(f, line+"\n")
	return err
}

// TestAbortedTurnEndsItsSpanAsAborted proves the tree tells an esc from a
// failure: the operator stopped the turn, so the root says aborted and the
// spans still end.
func TestAbortedTurnEndsItsSpanAsAborted(t *testing.T) {
	srv := heldStream(t)
	a, f := tracedAgent(t, srv.URL)
	a.client.Router = nil
	ctx, cancel := context.WithCancelCause(context.Background())
	a.Stream = func(string) { cancel(ErrOperatorAbort) }
	if err := a.Turn(ctx, "go"); err == nil {
		t.Fatal("an aborted turn returned no error")
	}
	if left := f.unended(); len(left) > 0 {
		t.Fatalf("spans left unended after an abort: %v", left)
	}
	if got := f.root(t).str(attrTurnEnd); got != endAborted {
		t.Errorf("%s = %q, want %q", attrTurnEnd, got, endAborted)
	}
}
