package sin

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Agent is the loop: send the log, stream the answer, run the tools, append
// everything, repeat until the model stops asking for tools.
//
// One Agent serves one session. A view that switches logs builds another, which
// is also what re-points a session-bound Runner.
type Agent struct {
	// Stream receives the answer as it arrives.
	Stream func(string)
	// Think receives the model's reasoning as it arrives.
	Think func(string)
	// Steps receives each thing the loop did, so the view can redraw after it.
	Steps func(Turn)

	client  *Client
	log     *Session
	tools   *registry
	prompts Prompts
	hooks   Hooks
	notes   []string
	budget  int
	limit   int
}

// Tool is one registered tool: its name, and whether it is a builtin or the
// program that provides it.
type Tool struct {
	Name   string
	Origin string
}

// Turn is one thing the loop did: the line the operator sent, a tool call, or a
// tool result.
type Turn struct {
	Kind string // "user", "tool" or "result"
	Name string
	Text string
}

const maxRounds = 24

// The tool call id travels in the context, because a host keys an ask by the
// call that produced it and a tool handler only sees its arguments.
type ctxKey int

const callIDKey ctxKey = 0

func withCallID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, callIDKey, id)
}

func callIDFrom(ctx context.Context) string {
	if id, ok := ctx.Value(callIDKey).(string); ok && id != "" {
		return id
	}
	return "sin"
}

// Options is the host's half of the harness. The zero value is a harness with
// no host: commands run as child processes, status is inert, and the model has
// no ask tool.
type Options struct {
	Runner Runner
	Hooks  Hooks
	Asker  Asker
	// Prompts replaces the resolved prompt set, so a caller that already loaded
	// it need not walk the filesystem twice.
	Prompts *Prompts
	// Env is what external tools are discovered from. Nil means the process
	// environment, so a test can say "none".
	Env func(string) string
}

// NewAgent wires one session: the log, the tools confined to the workspace, and
// every external tool named sin-tool-* on PATH.
func NewAgent(cfg Config, log *Session, o Options) *Agent {
	runner := o.Runner
	if runner == nil {
		runner = LocalRunner{Root: cfg.Workspace}
	}
	hooks := o.Hooks
	if hooks == nil {
		hooks = NopHooks{}
	}
	prompts := LoadPrompts(DefaultPromptPaths(cfg))
	if o.Prompts != nil {
		prompts = *o.Prompts
	}

	// State is regenerable, so the shipped wrappers live there. A config with
	// no state directory ships nothing rather than writing into the workspace.
	toolsDir := ""
	if cfg.State != "" {
		toolsDir = filepath.Join(cfg.State, "tools")
	}

	a := &Agent{
		client:  NewClient(cfg),
		log:     log,
		prompts: prompts,
		hooks:   hooks,
		budget:  cfg.Budget,
		limit:   cfg.TurnLimit,
	}
	a.tools = newRegistry(toolsConfig{
		root:     cfg.Workspace,
		sh:       runner,
		asker:    o.Asker,
		hooks:    hooks,
		skills:   prompts.SkillMap(),
		session:  log.ID(),
		toolsDir: toolsDir,
		runtime:  cfg.Runtime,
	})
	env := o.Env
	if env == nil {
		env = os.Getenv
	}
	a.notes = a.tools.discover(env)
	return a
}

// Session is the log this agent appends to.
func (a *Agent) Session() *Session { return a.log }

// Prompts is the resolved prompt set this agent sends.
func (a *Agent) Prompts() Prompts { return a.prompts }

// Model is the model id the next call names.
func (a *Agent) Model() string { return a.client.Model }

// SetModel switches the model for the rest of the session.
func (a *Agent) SetModel(id string) { a.client.Model = id }

// Key is the provider key, for the catalog request and nothing else.
func (a *Agent) Key() string { return a.client.Key }

// Budget is the prompt size at which the loop folds the conversation.
func (a *Agent) Budget() int { return a.budget }

// Tools is every registered tool, so a view can list them.
func (a *Agent) Tools() []Tool { return a.tools.list() }

// ToolNotes is what external tool discovery complained about, for the startup
// line.
func (a *Agent) ToolNotes() []string { return a.notes }

// SkillBody returns a skill's instructions for the operator, hidden or not. The
// model's door is the skill tool, which refuses a hidden skill.
func (a *Agent) SkillBody(name string) (string, bool) {
	s, ok := a.prompts.SkillMap()[name]
	if !ok {
		return "", false
	}
	return skillBody(s), true
}

// Turn runs one turn from the operator's line.
func (a *Agent) Turn(ctx context.Context, input string) error {
	return a.TurnTyped(ctx, input, input, nil)
}

// TurnTyped runs one turn and records the line the operator typed. The two
// differ for a skill: the content is the expanded instructions, the typed line
// is /skill:name, and that is what the input history recalls. Images are local
// paths the request turns into content parts.
func (a *Agent) TurnTyped(ctx context.Context, input, typed string, images []string) error {
	if input != "" || len(images) > 0 {
		if err := a.log.appendInput(Message{Role: "user", Content: input, Images: images}, typed); err != nil {
			return err
		}
		// The turn is in the log now; tell the screen before the first token, or
		// the operator waits through thinking with no sign of their own line.
		a.report(Turn{Kind: "user"})
	}
	a.hooks.Status(StateWorking, firstLine(input))

	// Every usage record this turn writes counts against the cap, the fold
	// included: the sum is measured, never estimated.
	start := len(a.log.Transcript())

	for range maxRounds {
		if spent := turnTokens(a.log.Transcript()[start:]); a.limit > 0 && spent > a.limit {
			err := fmt.Errorf("turn ended at its cap: %d tokens spent, SIN_TURN_LIMIT is %d", spent, a.limit)
			a.report(Turn{Kind: "result", Name: "limit", Text: err.Error()})
			a.hooks.Status(StateError, err.Error())
			a.hooks.Post(StateError, err.Error(), a.log.ID())
			return err
		}

		msgs := a.prompts.Messages(a.log.contextMessages())
		decls := a.tools.decls()
		chars := requestChars(msgs, decls, len(a.prompts.System))
		sink := StreamSink{Text: a.Stream, Think: a.Think}
		answer, usage, err := a.client.Chat(ctx, msgs, decls, sink)
		if err != nil && overflow(err) {
			// The provider named the size of the problem, so fold on its word
			// rather than on a measurement, then ask once more. Once: a second
			// refusal is the answer.
			if ferr := a.compact(ctx); ferr != nil {
				a.report(Turn{Kind: "result", Name: "fold", Text: ferr.Error()})
			}
			msgs = a.prompts.Messages(a.log.contextMessages())
			decls = a.tools.decls()
			chars = requestChars(msgs, decls, len(a.prompts.System))
			answer, usage, err = a.client.Chat(ctx, msgs, decls, sink)
		}
		if err != nil {
			return err
		}
		if answer.Reasoning != "" {
			if err := a.log.think(answer.Reasoning); err != nil {
				return err
			}
		}
		if err := a.log.append(*answer); err != nil {
			return err
		}
		if usage != nil {
			_ = a.log.noteUsage(usage, a.client.Model, chars)
			if err := a.fold(ctx, usage.PromptTokens); err != nil {
				a.report(Turn{Kind: "result", Name: "fold", Text: err.Error()})
			}
		}

		if len(answer.ToolCalls) == 0 {
			a.hooks.Status(StateIdle, "")
			return nil
		}
		for _, call := range answer.ToolCalls {
			a.report(Turn{Kind: "tool", Name: call.Function.Name, Text: call.Function.Arguments})
			result := a.tools.run(withCallID(ctx, call.ID), call.Function.Name, call.Function.Arguments)
			// The log first: the screen renders from it, so the result must be
			// there before the step tells the view to redraw.
			if err := a.log.append(Message{
				Role:       "tool",
				ToolCallID: call.ID,
				Content:    result,
			}); err != nil {
				return err
			}
			a.report(Turn{Kind: "result", Name: call.Function.Name, Text: result})
		}
	}
	err := fmt.Errorf("stopped after %d rounds without an answer", maxRounds)
	a.hooks.Status(StateError, err.Error())
	a.hooks.Post(StateError, err.Error(), a.log.ID())
	return err
}

// Local runs a command the operator typed with the "!" prefix. It never reaches
// the model: the output goes to the screen and the log, not to messages.
func (a *Agent) Local(ctx context.Context, cmdline string) (string, error) {
	start := time.Now()
	out, code, err := a.tools.sh.Exec(ctx, cmdline)
	if err != nil {
		return out, err
	}
	if code != 0 {
		out += fmt.Sprintf("\nexit: %d", code)
	}
	if err := a.log.cmd(cmdline, out, time.Since(start)); err != nil {
		return out, err
	}
	return out, nil
}

// turnTokens sums prompt and completion tokens across usage records, which is
// what a turn's cap is about: one number per call, reported by the provider.
func turnTokens(recs []Record) int {
	total := 0
	for _, r := range recs {
		if r.Usage != nil {
			total += r.Usage.PromptTokens + r.Usage.CompletionTokens
		}
	}
	return total
}

// fold happens when the provider reports a prompt past the budget. The trigger
// is the measured size, never an estimate: the same number that decides the
// bill decides when the harness rewrites the conversation.
func (a *Agent) fold(ctx context.Context, promptTokens int) error {
	if a.budget <= 0 || promptTokens < a.budget {
		return nil
	}
	return a.compact(ctx)
}

// compact is the fold itself, with no opinion on why it runs: the measured
// prompt crossed the budget, or the provider refused the request for its size.
func (a *Agent) compact(ctx context.Context) error {
	const keep = 6
	abs := a.log.messages()
	if len(abs) < keep+4 {
		return nil
	}
	// Fold once per keep-sized batch of new messages. Without this, a budget
	// near the fixed surface folds on every call and pays for it every time.
	if len(abs)-a.log.compactAt < keep {
		return nil
	}

	view := a.log.contextMessages()
	old := view[:len(view)-keep]
	var b strings.Builder
	for _, m := range old {
		fmt.Fprintf(&b, "%s: %s\n", m.Role, clip(m.Content, 900))
		for _, call := range m.ToolCalls {
			fmt.Fprintf(&b, "  call %s(%s)\n", call.Function.Name, clip(call.Function.Arguments, 200))
		}
	}

	summary, usage, err := a.client.Chat(ctx, []Message{
		{Role: "system", Content: a.prompts.Fold},
		{Role: "user", Content: b.String()},
	}, nil, StreamSink{})
	if err != nil {
		return fmt.Errorf("fold: %w", err)
	}
	if usage != nil {
		// The fold is a model call like any other, so the bill names it.
		_ = a.log.noteUsage(usage, a.client.Model, ReqChars{Sys: len(a.prompts.Fold), Msgs: b.Len()})
	}
	if strings.TrimSpace(summary.Content) == "" {
		return fmt.Errorf("fold: the model returned no summary")
	}

	// A rewritten context is worth the operator's eyes: it changes what the
	// model remembers for the rest of the session.
	a.hooks.Status(StateWorking, "folding the conversation")
	a.hooks.Post(StateNote, fmt.Sprintf("%s: folded %d messages into a summary (%d bytes)",
		a.log.ID(), len(abs)-keep, len(summary.Content)), a.log.ID())

	return a.log.compact(len(abs)-keep, summary.Content)
}

// requestChars counts what the request is made of, so the timetable can say how
// much of every prompt is the harness itself. Characters, not tokens: the
// provider reports the real total, and the split is proportional.
func requestChars(msgs []Message, decls []ToolDecl, sysChars int) ReqChars {
	c := ReqChars{Sys: sysChars}
	if b, err := json.Marshal(decls); err == nil {
		c.Tools = len(b)
	}
	for _, m := range msgs {
		if m.Role == "system" {
			continue
		}
		c.Msgs += len(m.Content) + 8
		for _, call := range m.ToolCalls {
			c.Msgs += len(call.Function.Name) + len(call.Function.Arguments) + 8
		}
	}
	return c
}

func (a *Agent) report(s Turn) {
	if a.Steps != nil {
		a.Steps(s)
	}
}

// firstLine clips a message to one line, for a status row.
func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return clip(s, 160)
}
