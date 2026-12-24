package sin

// The span tree a turn emits: one root, one child per model call, tool call,
// gate and fold.
//
// The loop holds a trace.Tracer and nothing else. A nil tracer, or a tracer
// that hands back a no-op, draws nothing: every call site here reads a span it
// opens and closes, and a non-recording span costs the call that opens it.
//
// Nothing secret reaches an attribute. Message content, reasoning, tool
// arguments, tool results and command lines stay out; this file records lengths,
// names and counts. The pane path runs secrets through this harness, and a
// trace backend is a second place they must not land.
//
// A tool's name is the one attribute the model chooses, so it is not trusted:
// only a name the registry declares reaches the span, and any other name is
// recorded as refused. See startTool.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// The span names. They are the tree a reader sees in a backend.
const (
	spanTurn      = "turn"
	spanModelCall = "model.call"
	spanTool      = "tool"
	spanGate      = "gate"
	spanFold      = "fold"
)

// The attribute keys. The gen_ai.* names are the OpenTelemetry GenAI convention
// where it has one; everything sin knows on its own goes under sin.
const (
	attrGenAISystem       = "gen_ai.system"
	attrGenAIRequestModel = "gen_ai.request.model"
	attrGenAIInputTokens  = "gen_ai.usage.input_tokens"
	attrGenAIOutputTokens = "gen_ai.usage.output_tokens"

	attrSession      = "sin.session"
	attrTurn         = "sin.turn"
	attrRound        = "sin.round"
	attrCost         = "sin.cost"
	attrCharsSys     = "sin.chars.sys"
	attrCharsTools   = "sin.chars.tools"
	attrCharsMsgs    = "sin.chars.msgs"
	attrInputChars   = "sin.input.chars"
	attrTurnEnd      = "sin.end"
	attrToolName     = "sin.tool.name"
	attrToolArgs     = "sin.tool.args_bytes"
	attrToolResult   = "sin.tool.result_bytes"
	attrGateAnswer   = "sin.gate.answer"
	attrFoldMessages = "sin.fold.messages"
	attrFoldBytes    = "sin.fold.bytes"
)

// genAISystem names the provider behind the model calls.
const genAISystem = "openrouter"
const customGenAISystem = "custom-provider"

// noopSpan is what a call site gets when there is no tracer. It is a span with
// no parent and nothing recording it: End, SetAttributes and SetStatus on it do
// nothing, and IsRecording reports false, which is what tells a caller the span
// is not worth feeding.
var noopSpan = trace.SpanFromContext(context.Background())

// startSpan opens a child span on the agent's tracer. It returns ctx unchanged
// and a non-recording span when the agent has no tracer, so every call site can
// read the same two values whether tracing is on or off.
func (a *Agent) startSpan(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	// The nil context is normalized before the guard, not after it: a caller
	// that hands one over must fail the same way traced and untraced, and the
	// untraced path is the one that carries it into the request.
	if ctx == nil {
		ctx = context.Background()
	}
	if a == nil || a.trace == nil {
		return ctx, noopSpan
	}
	return a.trace.Start(ctx, name, trace.WithAttributes(attrs...))
}

// endSpan closes a span a call site opened. A nil span is nothing to close.
func endSpan(span trace.Span) {
	if span != nil {
		span.End()
	}
}

// modelName is the model id the next call names, safe on a zero Agent.
func (a *Agent) modelName() string {
	if a == nil || a.client == nil {
		return ""
	}
	return a.client.ModelOf()
}

// sessionID is the log's name, safe on a zero Agent.
func (a *Agent) sessionID() string {
	if a == nil || a.log == nil {
		return ""
	}
	return a.log.ID()
}

// turnSpan is the root of one turn: the span, the context its children hang
// from, and the facts that are only known once the turn stops.
type turnSpan struct {
	agent  *Agent
	span   trace.Span
	ctx    context.Context
	rounds int
	reason string
	// number is this turn's own label, minted once by this turn.
	number int
	// start is the log index the turn began at, so the bill it ran up is the
	// usage records written after it. It is startUnknown until the turn reaches
	// the point where that index means something: a turn that failed before
	// then spent nothing this turn, and billing it the whole session would be a
	// number nobody measured.
	start int
	// release gives the session's trace id back. It is a no-op when the turn
	// set none, which is the untraced case.
	release func()
	// started is the wall time the turn began, read once here and read again on
	// every model call, so the harness line reports one turn's elapsed time and
	// never a second clock that disagrees with the first.
	started time.Time
	// calls is the tool calls this turn has already made, keyed by callKey. It
	// belongs to one turn: beginTurn allocates it, nothing carries it across
	// turns, and a folded conversation cannot leave an entry in it.
	calls map[string]callSeen
	// repeat is the last repeated call of the most recent tool batch, and the
	// zero value when that batch repeated nothing. The harness line reads it,
	// so a clean batch leaves the line exactly as it was.
	repeat repeatCall
}

// callSeen is one entry in the turn's call memory: the round the call was first
// made in and how many times it has now been made this turn.
type callSeen struct {
	first int
	count int
}

// repeatCall is a call the most recent batch made again: the tool's name, the
// round the call was first made in and the number of times it has now been made
// this turn. The arguments are not here and never will be: a bash command can
// hold a secret.
type repeatCall struct {
	tool  string
	first int
	count int
}

// callKey is the identity of one tool call: the tool's name and a hash of its
// arguments in the canonical form the allow store already compares. Two calls
// whose argument JSON differs only in key order or whitespace are one call.
//
// The result is not part of the key. A status line such as "exit: 1" belongs to
// what the call returned, and the point here is the same call asked twice.
//
// An argument string that is not JSON has no key, so it cannot be a repeat of
// anything: the empty string says so.
func callKey(name, args string) string {
	canon, err := CanonicalArgs(json.RawMessage(args))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256([]byte(canon))
	return name + ":" + hex.EncodeToString(sum[:])
}

// seenCall reports what the turn's memory already holds for one call: the round
// it was first made in and how many times it has been made. A call the turn has
// not made, an invalid call with no key and a nil span are all simply not a
// repeat.
func (t *turnSpan) seenCall(key string) (callSeen, bool) {
	if t == nil || key == "" || t.calls == nil {
		return callSeen{}, false
	}
	seen, ok := t.calls[key]
	return seen, ok
}

// noteCall records one call in the turn's memory. It runs after the call, not
// before, so the lookup a batch did ahead of the tool never finds its own
// entry: the first call of a pair is not a repeat of itself.
func (t *turnSpan) noteCall(key string, round int) {
	if t == nil || key == "" {
		return
	}
	if t.calls == nil {
		t.calls = map[string]callSeen{}
	}
	seen, ok := t.calls[key]
	if !ok {
		seen.first = round
	}
	seen.count++
	t.calls[key] = seen
}

// startUnknown marks a turn that never reached the point where its own bill
// begins.
const startUnknown = -1

// beginTurn opens the turn's root span and stamps the session with its trace
// id, so every record the turn writes carries the id of the tree it belongs to.
//
// The root is a child of whatever ctx already holds, so a host that runs a turn
// inside a span of its own gets the turn under it.
func (a *Agent) beginTurn(ctx context.Context, typed string) *turnSpan {
	t := &turnSpan{ctx: normalizeCtx(ctx), reason: endAnswered, start: startUnknown, started: a.clock(), calls: map[string]callSeen{}}
	if a == nil {
		return t
	}
	t.agent = a
	// The number is this turn's, minted by this turn. A shared counter would be
	// read and written by two turns at once the moment a caller runs two, and
	// the number would then name neither of them.
	t.number = a.nextTurnNumber()
	ctx, span := a.startSpan(t.ctx, spanTurn,
		attribute.String(attrGenAIRequestModel, a.modelName()),
		attribute.String(attrSession, a.sessionID()),
		attribute.Int(attrTurn, t.number),
		attribute.Int(attrInputChars, len(typed)),
	)
	t.ctx, t.span = ctx, span
	if a.log != nil {
		// The id is held for the record writer even when nothing records a
		// span: a provider that samples nothing still leaves the log pointing
		// at the trace it decided not to keep, which is honest.
		t.release = a.log.holdTrace(t.traceID(), t)
	}
	return t
}

// normalizeCtx turns the nil context a caller may hand over into a background
// one, so every path below reads a context and none of them has to ask.
func normalizeCtx(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// nextTurnNumber mints the number a turn's span is labelled with. It is guarded
// because TurnTyped is exported and nothing stops a caller running two turns at
// once.
func (a *Agent) nextTurnNumber() int {
	a.turnsMu.Lock()
	defer a.turnsMu.Unlock()
	a.turns++
	return a.turns
}

// traceID is the id of the tree this turn draws, empty when nothing recorded
// it.
func (t *turnSpan) traceID() string {
	if t == nil {
		return ""
	}
	return spanTraceID(t.span)
}

// spanTraceID is the trace a span belongs to, empty when the span records
// nothing. It is what a log record is stamped with.
func spanTraceID(span trace.Span) string {
	if span == nil {
		return ""
	}
	sc := span.SpanContext()
	if !sc.IsValid() {
		return ""
	}
	return sc.TraceID().String()
}

// close ends the root span. The round count and the end reason are set here
// because they are only known once the turn stops. A turn that returned an
// error says so; a turn that ran to its answer says that.
func (t *turnSpan) close(err error) {
	if t == nil {
		return
	}
	if t.release != nil {
		t.release()
		t.release = nil
	}
	if t.span == nil {
		return
	}
	reason := t.reason
	if err != nil {
		reason = endError
		// An esc is not a failure, and the tree says which: a turn the operator
		// stopped at the keyboard carries its own end reason, so a backend
		// does not read a deliberate stop as an error.
		if operatorAborted(t.ctx, err) {
			reason = endAborted
		}
	}
	if reason == "" {
		reason = endAnswered
	}
	t.span.SetAttributes(
		attribute.Int(attrRound, t.rounds),
		attribute.String(attrTurnEnd, reason),
	)
	// A span nothing is recording has nothing to read the attribute, so the
	// bill is not worth a copy of the log. This is the untraced default: the
	// no-op tracer hands back a span that is not recording, and skipping here
	// is what keeps that session free of a per-turn allocation.
	if t.span.IsRecording() && t.agent != nil && t.agent.log != nil && t.start != startUnknown {
		recs := t.agent.log.Transcript()
		if t.start < len(recs) {
			turnRecs := recs[t.start:]
			// A custom provider that reported no price, or no usage at all,
			// leaves sin.cost off the span rather than claiming $0.
			if !costUnknown(turnRecs) && (hasUsage(turnRecs) || !t.agent.CustomProvider()) {
				t.span.SetAttributes(attribute.Float64(attrCost, turnCost(turnRecs)))
			}
		}
	}
	t.span.End()
}

// The end reasons a turn carries. They are words, not error text: a failure's
// message can carry a path or a provider's body, and neither belongs in a
// backend.
const (
	endAnswered = "answered"
	endGate     = "gate"
	endError    = "error"
	endAborted  = "aborted"
)

// startModelCall opens the span around one Chat call. The request sizes are
// known before it goes out; the tokens arrive with the last stream chunk, so
// endModelCall sets them.
func (a *Agent) startModelCall(ctx context.Context, round int, chars ReqChars) (context.Context, trace.Span) {
	system := genAISystem
	if a.CustomProvider() {
		system = customGenAISystem
	}
	attrs := []attribute.KeyValue{
		attribute.String(attrGenAISystem, system),
		attribute.String(attrGenAIRequestModel, a.modelName()),
		attribute.Int(attrCharsSys, chars.Sys),
		attribute.Int(attrCharsTools, chars.Tools),
		attribute.Int(attrCharsMsgs, chars.Msgs),
	}
	// A fold runs outside any round, so it carries no round rather than a zero
	// that would read as the first one.
	if round > 0 {
		attrs = append(attrs, attribute.Int(attrRound, round))
	}
	return a.startSpan(ctx, spanModelCall, attrs...)
}

// endModelCall sets what the provider measured and closes the span. Usage is
// nil when the provider reported none, which leaves the numbers off rather than
// writing a zero nobody measured.
func endModelCall(span trace.Span, usage *Usage) {
	if span == nil {
		return
	}
	if usage != nil {
		span.SetAttributes(
			attribute.Int(attrGenAIInputTokens, usage.PromptTokens),
			attribute.Int(attrGenAIOutputTokens, usage.CompletionTokens),
		)
		if !usage.CostUnknown {
			span.SetAttributes(attribute.Float64(attrCost, usage.Cost))
		}
	}
	span.End()
}

// toolRefused is the name a tool span carries when the model named a tool the
// registry does not declare. It is a word sin writes, not a word the model
// wrote, so a hostile answer cannot put anything of its own in the attribute.
const toolRefused = "refused"

// toolName is the name a tool span may carry. A tool call's name is model
// output: it arrives in the same JSON object as the arguments, nothing validates
// it, and the registry would refuse a name it does not know. Writing it straight
// into an attribute would export whatever the model put there, up to and
// including a secret, so only a declared name is passed through and everything
// else is recorded as refused.
func (a *Agent) toolName(name string) string {
	if a == nil || a.tools == nil {
		return toolRefused
	}
	if a.tools.exists(name) {
		return name
	}
	return toolRefused
}

// startTool opens the span around one tool call in a batch. The name has already
// been through toolName, so it is either a name the registry declares or the
// word refused; the arguments never reach an attribute, only their length.
func (a *Agent) startTool(ctx context.Context, round int, name string, args string) (context.Context, trace.Span) {
	return a.startSpan(ctx, spanTool,
		attribute.String(attrToolName, name),
		attribute.Int(attrToolArgs, len(args)),
		attribute.Int(attrRound, round),
	)
}

// endTool records how much the tool returned and closes the span. The result
// itself stays in the log, where the operator may read it and the backend must
// not.
func endTool(span trace.Span, result string) {
	if span == nil {
		return
	}
	span.SetAttributes(attribute.Int(attrToolResult, len(result)))
	span.End()
}

// startGate opens the span around one boundary question. The answer is recorded
// as the decision, never as the operator's words.
func (a *Agent) startGate(ctx context.Context, round int) (context.Context, trace.Span) {
	return a.startSpan(ctx, spanGate, attribute.Int(attrRound, round))
}

// finishGate closes the gate span with the decision the harness made of the
// answer. Anything but an explicit Continue hands off, so the decision is one
// of two words, whatever the operator typed.
func finishGate(span trace.Span, end gateEnd) {
	if span == nil {
		return
	}
	answer := "handoff"
	if end == gateCarry {
		answer = "continue"
	}
	span.SetAttributes(attribute.String(attrGateAnswer, answer))
	span.End()
}

// startFold opens the span around one fold: how much went in, and no word of
// what it said.
func (a *Agent) startFold(ctx context.Context, messages, bytes int) (context.Context, trace.Span) {
	return a.startSpan(ctx, spanFold,
		attribute.Int(attrFoldMessages, messages),
		attribute.Int(attrFoldBytes, bytes),
	)
}

// holdTrace pushes a trace id and returns the function that pops it. A record
// written from the key path while a turn runs carries the turn's id, because
// write reads the field under the same lock this holds.
//
// The holders are a stack, and the stack is what makes overlapping holds safe.
// The id in force is the top entry's, so an inner holder's records carry the
// inner id and an outer holder's carry the outer one; a release removes the
// entry its own owner pushed and leaves every other entry alone. An inner hold
// therefore cannot take the outer id away, and an outer release cannot clear an
// id an inner hold is still using.
//
// An empty id is the untraced case and still takes a place on the stack: a turn
// running untraced inside a traced one writes records with no id for its
// duration, and the outer id is in force again when it pops.
//
// The common case is one entry. A stack is here because two holders can overlap
// even though the TUI does not do it today: /fold is not a Reads command and a
// turn cannot start during a turn, so nothing in the product nests them yet.
func (s *Session) holdTrace(id string, owner any) func() {
	if s == nil {
		return func() {}
	}
	s.mu.Lock()
	s.holders = append(s.holders, traceHold{id: id, owner: owner})
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		// Remove the entry this owner pushed, from the top down. A release is
		// not assumed to come back in stack order: an outer hold may pop before
		// an inner one, and the inner one must still find and drop its own row.
		for i := len(s.holders) - 1; i >= 0; i-- {
			if s.holders[i].owner == owner {
				s.holders = append(s.holders[:i], s.holders[i+1:]...)
				return
			}
		}
	}
}

// traceHold is one entry on the session's trace stack: the id a holder pushed and
// the holder that pushed it.
type traceHold struct {
	id    string
	owner any
}

// TraceID is the trace the session is inside right now: the id on top of the
// stack, empty outside a turn.
func (s *Session) TraceID() string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.topTrace()
}

// topTrace is the id in force. It reads the stack, so a caller must hold the
// lock.
func (s *Session) topTrace() string {
	if len(s.holders) == 0 {
		return ""
	}
	return s.holders[len(s.holders)-1].id
}
