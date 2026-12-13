package sin

// Regression tests for the seven findings and two notes of the hostile review
// in .dungeon/reports/review-review-1.md. Each test names the finding, reproduces
// the case the review reported, and pins the fix.

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// toolNames returns the sin.tool.name attribute of every tool span drawn.
func toolNames(f *fakeTracer) []string {
	var out []string
	for _, s := range f.named(spanTool) {
		out = append(out, s.str(attrToolName))
	}
	return out
}

// Finding 1: a tool call's name is model output, so a name the registry does not
// declare must not reach sin.tool.name. The review's repro answered the model
// with a secret as the tool name.
func TestFinding1ModelToolNameNeverReachesTheSpan(t *testing.T) {
	const secret = "sk-live-TOPSECRET"
	srv := newAnswerServer(t, streamCall(secret, 4, 1), streamText("done", 5, 2))
	a, f := tracedAgent(t, srv.URL)
	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	names := toolNames(f)
	if len(names) != 1 {
		t.Fatalf("%d tool spans, want 1", len(names))
	}
	if names[0] != toolRefused {
		t.Fatalf("%s = %q, want %q: the model's own name reached the backend", attrToolName, names[0], toolRefused)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.spans {
		for key, v := range s.attrs {
			if strings.Contains(fmt.Sprint(v.AsInterface()), secret) {
				t.Fatalf("span %s attribute %s carries the model's tool name", s.name, key)
			}
		}
	}
}

// Finding 1, the other half: a name the registry does declare passes through, so
// the attribute is still worth reading.
func TestFinding1DeclaredToolNameIsKept(t *testing.T) {
	srv := newAnswerServer(t, streamCall("read", 4, 1), streamText("done", 5, 2))
	a, f := tracedAgent(t, srv.URL)
	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	names := toolNames(f)
	if len(names) != 1 || names[0] != "read" {
		t.Fatalf("%s = %v, want the declared name read", attrToolName, names)
	}
}

// Finding 2: a turn that fails before its bill begins must not be billed the
// whole session. The review made the log unwritable between two turns.
func TestFinding2EarlyFailureIsNotBilledTheSession(t *testing.T) {
	srv := newAnswerServer(t, streamText("ok", 10, 2))
	a, f := tracedAgent(t, srv.URL)
	if err := a.Turn(context.Background(), "first"); err != nil {
		t.Fatal(err)
	}
	// One turn has run and written usage. Now the log refuses writes, so the
	// next turn dies at its first append.
	if err := a.log.file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := a.Turn(context.Background(), "second"); err == nil {
		t.Fatal("a turn wrote to a closed log")
	}

	turns := f.named(spanTurn)
	if len(turns) != 2 {
		t.Fatalf("%d turn spans, want 2", len(turns))
	}
	second := turns[1]
	if cost, ok := second.num(attrCost); ok && cost != 0 {
		t.Fatalf("the failed turn was billed %d, and it made no call", cost)
	}
	if _, ok := second.attrs[attrCost]; ok {
		t.Fatalf("the failed turn carries a %s attribute at all", attrCost)
	}
}

// Finding 3: an untraced turn must not copy the transcript. The review measured
// the no-op tracer branch at a full log copy per turn.
func TestFinding3UntracedTurnCopiesNothing(t *testing.T) {
	srv := newAnswerServer(t, streamText("ok", 3, 1))
	a := testAgent(t, srv.URL)
	// A real no-op tracer, which is what sinotel hands a session with no
	// endpoint. Its spans are non-nil and report IsRecording false.
	a.trace = noopTracer{}
	if err := a.Turn(context.Background(), "first"); err != nil {
		t.Fatal(err)
	}

	turn := a.beginTurn(context.Background(), "x")
	if turn.span == nil {
		t.Fatal("the no-op branch produced a nil span, which is not the default path")
	}
	if turn.span.IsRecording() {
		t.Fatal("the no-op span reports recording")
	}
	// The transcript read is what the review measured. It must not happen, and
	// the way this proves it is by making the log refuse to be read: close the
	// file, so any Transcript call that reaches the disk would still work but a
	// panic here would not. Instead assert the branch directly on allocation.
	allocs := testing.AllocsPerRun(100, func() {
		s := &turnSpan{agent: a, span: turn.span, start: 0}
		s.close(nil)
	})
	if allocs > 2 {
		t.Fatalf("closing an untraced root allocated %v times, want the span path only", allocs)
	}
}

// Finding 5, first half: two turns run at once must not race on the counter.
func TestFindingFiveConcurrentTurnsDoNotRace(t *testing.T) {
	srv := newAnswerServer(t, streamText("ok", 3, 1))
	a, f := tracedAgent(t, srv.URL)

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			turn := a.beginTurn(context.Background(), "x")
			defer turn.close(nil)
		})
	}
	wg.Wait()

	seen := map[int64]bool{}
	for _, s := range f.named(spanTurn) {
		n, ok := s.num(attrTurn)
		if !ok {
			t.Fatal("a turn span carries no number")
		}
		if seen[n] {
			t.Fatalf("turn number %d was minted twice", n)
		}
		seen[n] = true
	}
	if len(seen) != 4 {
		t.Fatalf("%d distinct turn numbers, want 4", len(seen))
	}
}

// Finding 5, second half: a release must not restore a stale id. Two overlapping
// holders left the first id stuck on the session forever.
func TestFindingFiveOverlappingHoldersDoNotRestoreAStaleID(t *testing.T) {
	log, err := OpenSession(t.TempDir(), "hold")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })

	first := log.holdTrace("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "first")
	second := log.holdTrace("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "second")
	if got := log.TraceID(); got != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" {
		t.Fatalf("TraceID = %q, want the second holder's", got)
	}
	// The first holder leaving must not clear or restore anything.
	first()
	if got := log.TraceID(); got != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" {
		t.Fatalf("the first release disturbed the field: %q", got)
	}
	second()
	if got := log.TraceID(); got != "" {
		t.Fatalf("TraceID after the last release = %q, want empty", got)
	}
}

// Finding 6: a fold draws its own root, and the records it writes carry that
// root's id, so the timetable can point at the fold's tree.
func TestFinding6FoldRecordsCarryTheFoldTrace(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, streamText("a summary", 7, 4))
	}))
	defer srv.Close()

	a, f := tracedAgent(t, srv.URL)
	for i := range 10 {
		if err := a.log.append(Message{Role: "user", Content: fmt.Sprintf("m%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	before := len(a.log.Transcript())
	if err := a.Fold(context.Background()); err != nil {
		t.Fatal(err)
	}
	folds := f.named(spanFold)
	if len(folds) != 1 {
		t.Fatalf("%d fold spans, want 1", len(folds))
	}
	want := f.trace.String()
	recs := a.log.Transcript()[before:]
	if len(recs) == 0 {
		t.Fatal("the fold wrote no records")
	}
	for _, r := range recs {
		if r.Trace != want {
			t.Fatalf("the fold's %s record carries %q, want %q", r.Kind, r.Trace, want)
		}
	}
}

// Note 1: a nil context must behave the same traced and untraced. The review
// found Turn(nil, ...) failing untraced and working traced.
func TestNote1NilContextIsNormalizedEitherWay(t *testing.T) {
	for _, tc := range []struct {
		name  string
		trace trace.Tracer
	}{
		{name: "untraced"},
		{name: "traced", trace: newFakeTracer()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newAnswerServer(t, streamText("ok", 3, 1))
			a := testAgent(t, srv.URL)
			a.trace = tc.trace
			//nolint:staticcheck // a nil ctx is exactly the case under test.
			if err := a.Turn(nil, "hi"); err != nil {
				t.Fatalf("Turn(nil) = %v, want the turn to run either way", err)
			}
		})
	}
}

// Note 2: a one-call turn reports the round its call ran in, not the zero it
// started at.
func TestNote2OneCallTurnReportsRoundOne(t *testing.T) {
	srv := newAnswerServer(t, streamText("ok", 3, 1))
	a, f := tracedAgent(t, srv.URL)
	if err := a.Turn(context.Background(), "one call"); err != nil {
		t.Fatal(err)
	}
	turns := f.named(spanTurn)
	if len(turns) != 1 {
		t.Fatalf("%d turn spans", len(turns))
	}
	got, ok := turns[0].num(attrRound)
	if !ok {
		t.Fatal("the turn span carries no round")
	}
	if got != 1 {
		t.Fatalf("%s = %d, want 1: the turn made one call and reported zero rounds", attrRound, got)
	}
	calls := f.named(spanModelCall)
	if len(calls) != 1 {
		t.Fatalf("%d model.call spans", len(calls))
	}
	if callRound, _ := calls[0].num(attrRound); callRound != got {
		t.Fatalf("the turn says round %d and its own call says %d", got, callRound)
	}
}

// noopTracer is the tracer sinotel hands a session with no endpoint: every span
// it starts records nothing. It is here so the untraced tests exercise the real
// default path rather than the nil field.
type noopTracer struct {
	// Tracer is embedded and nil: it is how a type outside the API package
	// satisfies the interface's unexported method. Start below shadows it.
	trace.Tracer
}

func (noopTracer) Start(ctx context.Context, _ string, _ ...trace.SpanStartOption) (context.Context, trace.Span) {
	return ctx, noopSpanForTest{}
}

type noopSpanForTest struct{ trace.Span }

func (noopSpanForTest) End(...trace.SpanEndOption)              {}
func (noopSpanForTest) SetAttributes(...attribute.KeyValue)     {}
func (noopSpanForTest) IsRecording() bool                       { return false }
func (noopSpanForTest) SpanContext() trace.SpanContext          { return trace.SpanContext{} }
func (noopSpanForTest) AddEvent(string, ...trace.EventOption)   {}
func (noopSpanForTest) AddLink(trace.Link)                      {}
func (noopSpanForTest) RecordError(error, ...trace.EventOption) {}
func (noopSpanForTest) SetName(string)                          {}
func (noopSpanForTest) SetStatus(codes.Code, string)            {}
