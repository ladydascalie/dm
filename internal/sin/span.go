package sin

// The span tree a turn emits: one root, one child per model call, tool call,
// gate and fold.
//
// The loop holds a trace.Tracer and nothing else. A nil tracer, or a tracer
// that hands back a no-op, draws nothing: every call site here reads a span it
// opens and closes, and a non-recording span costs a method call.
//
// Nothing secret reaches an attribute. Message content, reasoning, tool
// arguments, tool results and command lines stay out; this file records lengths,
// names and counts. The pane path runs secrets through this harness, and a
// trace backend is a second place they must not land.

import (
	"context"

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

// noopSpan is what a call site gets when there is no tracer. It is a span with
// no parent and nothing recording it: End, SetAttributes and SetStatus on it do
// nothing, so an untraced session pays one method call per span.
var noopSpan = trace.SpanFromContext(context.Background())

// startSpan opens a child span on the agent's tracer. It returns ctx unchanged
// and a non-recording span when the agent has no tracer, so every call site can
// read the same two values whether tracing is on or off.
func (a *Agent) startSpan(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	if a == nil || a.trace == nil {
		return ctx, noopSpan
	}
	if ctx == nil {
		ctx = context.Background()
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
// from, and the two facts that are only known when the turn closes.
type turnSpan struct {
	agent  *Agent
	span   trace.Span
	ctx    context.Context
	rounds int
	reason string
	// start is the log index the turn began at, so the bill the turn ran up is
	// the usage records written after it.
	start int
	// release clears the session's current trace id. It is a no-op when the
	// turn set none, which is the untraced case.
	release func()
}

// beginTurn opens the turn's root span and stamps the session with its trace
// id, so every record the turn writes carries the id of the tree it belongs to.
//
// The root is a child of whatever ctx already holds, so a host that runs a turn
// inside a span of its own gets the turn under it.
func (a *Agent) beginTurn(ctx context.Context, typed string) *turnSpan {
	t := &turnSpan{ctx: ctx, reason: endAnswered}
	if a == nil {
		return t
	}
	a.turns++
	t.agent = a
	ctx, span := a.startSpan(ctx, spanTurn,
		attribute.String(attrGenAIRequestModel, a.modelName()),
		attribute.String(attrSession, a.sessionID()),
		attribute.Int(attrTurn, a.turns),
		attribute.Int(attrInputChars, len(typed)),
	)
	t.ctx, t.span = ctx, span
	if a.log != nil && span != nil {
		if sc := span.SpanContext(); sc.IsValid() {
			t.release = a.log.holdTrace(sc.TraceID().String())
		}
	}
	return t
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
	}
	if reason == "" {
		reason = endAnswered
	}
	t.span.SetAttributes(
		attribute.Int(attrRound, t.rounds),
		attribute.String(attrTurnEnd, reason),
	)
	if t.agent != nil && t.agent.log != nil {
		recs := t.agent.log.Transcript()
		if t.start < len(recs) {
			t.span.SetAttributes(attribute.Float64(attrCost, turnCost(recs[t.start:])))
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
)

// startModelCall opens the span around one Chat call. The request sizes are
// known before it goes out; the tokens arrive with the last stream chunk, so
// endModelCall sets them.
func (a *Agent) startModelCall(ctx context.Context, round int, chars ReqChars) (context.Context, trace.Span) {
	attrs := []attribute.KeyValue{
		attribute.String(attrGenAISystem, genAISystem),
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
			attribute.Float64(attrCost, usage.Cost),
		)
	}
	span.End()
}

// startTool opens the span around one tool call in a batch. The name is the
// tool's, never its arguments.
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

// holdTrace stamps the session's current trace id and returns the function that
// puts it back. A record written from the key path while a turn runs carries
// the turn's id, because write reads the same field under the same lock.
//
// It returns a no-op function when there is nothing to stamp, so a caller never
// branches on whether tracing is on.
func (s *Session) holdTrace(id string) func() {
	if s == nil || id == "" {
		return func() {}
	}
	s.mu.Lock()
	prev := s.trace
	s.trace = id
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		if s.trace == id {
			s.trace = prev
		}
		s.mu.Unlock()
	}
}

// TraceID is the trace the session is inside right now, empty outside a turn.
func (s *Session) TraceID() string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.trace
}
