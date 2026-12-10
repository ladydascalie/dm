package sin

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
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
	asker   Asker
	notes   []string
	budget  int
	limit   int
	rounds  int
	git     Git
	resumed bool
}

// Tool is one registered tool: its name, whether it is a builtin or the
// program that provides it, and how far it reaches the model.
type Tool struct {
	Name     string
	Origin   string
	Exposure string
}

// Turn is one thing the loop did: the line the operator sent, a tool call, a
// tool result, or the gate asking whether to carry on.
type Turn struct {
	Kind string // "user", "tool", "result" or "gate"
	Name string
	Text string
}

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
	// DM is the door to dm's own verbs. Nil offers the model no dm tool.
	DM DM
	// Rounds is the turn's allowance, for a caller that dispatches its own
	// agents instead of inheriting the file's. Zero inherits the config.
	Rounds int
	// Prompts replaces the resolved prompt set, so a caller that already loaded
	// it need not walk the filesystem twice.
	Prompts *Prompts
	// Env is what external tools are discovered from. Nil means the process
	// environment, so a test can say "none".
	Env func(string) string
	// MCP overrides the MCP definition the tool surface connects. Nil reads
	// sin's mcp.json.
	MCP *MCPConfig
	// Git is how a resumed session reads the tree. Nil runs the git on PATH.
	Git Git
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

	rounds := cfg.Rounds
	if o.Rounds > 0 {
		rounds = o.Rounds
	}
	a := &Agent{
		client:  NewClient(cfg),
		log:     log,
		prompts: prompts,
		hooks:   hooks,
		asker:   o.Asker,
		budget:  cfg.Budget,
		limit:   cfg.TurnLimit,
		rounds:  rounds,
		git:     o.Git,
	}
	mcp, mcpNote := mcpForBuild(o.MCP)
	a.tools = newRegistry(toolsConfig{
		root:     cfg.Workspace,
		sh:       runner,
		dm:       o.DM,
		asker:    o.Asker,
		hooks:    hooks,
		skills:   prompts.SkillMap(),
		session:  log.ID(),
		toolsDir: toolsDir,
		runtime:  cfg.Runtime,
		mcp:      mcp,
		mcpWarm:  true,
		mcpNote:  mcpNote,
		log:      log,
		loaded:   loadedTools(log),
		stateDir: cfg.State,
	})
	env := o.Env
	if env == nil {
		env = os.Getenv
	}
	a.notes = a.tools.discover(env)
	// The server handshakes are a background job: the frame paints and takes
	// typing while they run, and the first surface read waits for them.
	a.tools.startMCP()
	return a
}

// loadedTools is what a resumed session already declared through a search, so
// a rebuild declares the same surface.
func loadedTools(log *Session) []string {
	if log == nil {
		return nil
	}
	return log.LoadedTools()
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

// Close releases the tool surface's connections. A session that ends without
// it leaves an MCP server process running.
func (a *Agent) Close() { a.tools.closeMCP() }

// Tools is every registered tool, so a view can list them.
func (a *Agent) Tools() []Tool { return a.tools.list() }

// Surface is the declared tool names, sorted: exactly what the model is offered
// on the next call.
func (a *Agent) Surface() []string {
	return a.tools.currentNames()
}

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
			return a.fail("turn", err)
		}
		// The turn is in the log now; tell the screen before the first token, or
		// the operator waits through thinking with no sign of their own line.
		a.report(Turn{Kind: "user"})
	}
	a.hooks.Status(StateWorking, firstLine(input))

	// Every usage record this turn writes counts against the cap, the fold
	// included: the sum is measured, never estimated.
	start := len(a.log.Transcript())

	// The allowance is a block, and a Continue extends it by the same block, so
	// the operator's answer is about how much longer, never a fraction of it.
	allowance := a.rounds
	if allowance < 1 {
		allowance = DefaultRounds
	}
	limit := a.limit
	round := 0

	for {
		// The cap is asked, not obeyed: past the limit the operator decides
		// whether the turn runs on, and a Continue doubles the cap.
		if spent := turnTokens(a.log.Transcript()[start:]); limit > 0 && spent > limit {
			bill := turnCost(a.log.Transcript()[start:])
			after := fmt.Sprintf("%d tokens of %d", spent, limit)
			end, err := a.askGate(ctx, capQuestion(spent, limit, bill), gateBoundary(after, round, allowance, bill))
			if err != nil {
				// The ask answered but its own record failed to write, so no
				// gate record carries this failure.
				return a.fail("gate", err)
			}
			if end != gateCarry {
				return a.closeTurn(ctx, round, end, fmt.Sprintf("the %d token cap was passed", limit))
			}
			limit *= 2
			continue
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
			// A refusal the fold repaired is in the log as the fold itself, so
			// only the failure that stands is a provider failure.
			return a.fail("provider", err)
		}
		if answer.Reasoning != "" {
			if err := a.log.think(answer.Reasoning); err != nil {
				return a.fail("turn", err)
			}
		}
		if err := a.log.append(*answer); err != nil {
			return a.fail("turn", err)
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
				return a.fail("turn", err)
			}
			a.report(Turn{Kind: "result", Name: call.Function.Name, Text: result})
		}

		round++
		if round < allowance {
			continue
		}
		// The boundary: the allowance is spent and the model still wants tools.
		// The turn asks before it gives up, and a Continue buys another block.
		bill := turnCost(a.log.Transcript()[start:])
		end, err := a.askGate(ctx, roundQuestion(round, allowance, bill),
			gateBoundary(fmt.Sprintf("%d rounds", round), round, allowance, bill))
		if err != nil {
			return a.fail("gate", err)
		}
		if end != gateCarry {
			return a.closeTurn(ctx, round, end, "the round allowance was spent")
		}
		allowance += allowance
	}
}

// gateEnd is how the loop left a boundary. Only gateCarry runs on.
type gateEnd int

const (
	// gateCarry is a Continue answer: the allowance grew, so the loop carries
	// on.
	gateCarry gateEnd = iota
	// gateClose is a Hand off, an ask error or an ask timeout: the turn ends
	// as done, after the handoff call.
	gateClose
	// gateTruncated is no asker at all: the handoff is the answer, and the
	// turn must say it is not finished.
	gateTruncated
)

// gateTimeout is how long the gate waits for the operator. A boundary is a
// decision, not a prompt in a pipeline, so it waits minutes.
const gateTimeout = 5 * time.Minute

// roundQuestion is the gate at the round boundary: the allowance is spent.
// A known spend says so, so the operator decides on the bill as well as on the
// rounds.
func roundQuestion(round, block int, spend float64) Question {
	q := fmt.Sprintf("The turn has run %d rounds", round)
	if spend > 0 {
		q += " and spent " + money(spend)
	}
	return Question{
		Header:   "turn gate",
		Question: fmt.Sprintf("%s. Continue for %d more, or hand off?", q, block),
		Options:  []string{"Continue", "Hand off"},
		OptionDescriptions: []string{
			fmt.Sprintf("run %d more rounds and carry on", block),
			"stop here: the model says what is done, what is left and the next step",
		},
	}
}

// capQuestion is the gate at the token cap. It is the same two answers as the
// round boundary, because the cap is the same decision about how much longer.
func capQuestion(tokens, limit int, spend float64) Question {
	q := fmt.Sprintf("The turn has spent %d tokens of its %d", tokens, limit)
	if spend > 0 {
		q += " and " + money(spend)
	}
	return Question{
		Header:   "turn gate",
		Question: fmt.Sprintf("%s. Continue for %d more, or hand off?", q, limit),
		Options:  []string{"Continue", "Hand off"},
		OptionDescriptions: []string{
			fmt.Sprintf("double the cap to %d tokens for this turn", limit*2),
			"stop here: the model says what is done, what is left and the next step",
		},
	}
}

// gateBoundary is what a host announces at a boundary: one line after the ask
// id, and the numbers a parent script reads from the body. A zero or unknown
// bill leaves both the sentence and the cost line out, so nothing ever reads
// $0.00.
func gateBoundary(after string, rounds, allowance int, spend float64) Boundary {
	b := Boundary{Rounds: rounds, Allowance: allowance, Line: "continue after " + after}
	if spend > 0 {
		b.Cost = money(spend)
		b.Line += ", " + b.Cost + " this turn"
	}
	return b
}

// money renders a bill: two decimals for an amount a person reads as cents,
// and full precision below a cent, so a real spend never prints as $0.00.
func money(c float64) string {
	if c >= 0.01 {
		return fmt.Sprintf("$%.2f", c)
	}
	return "$" + strconv.FormatFloat(c, 'f', -1, 64)
}

// askGate puts one boundary to the operator and records the answer. It is the
// only place the Asker is asked outside the ask tool, and the only place a gate
// is marked, so a host can tell the two doors apart. The question never enters
// the model's messages: the turn asks the operator, not the conversation.
func (a *Agent) askGate(ctx context.Context, q Question, b Boundary) (gateEnd, error) {
	if a.asker == nil {
		// No asker has no answer to log, but the boundary still happened.
		if err := a.log.gate(q.Question, "no asker", ""); err != nil {
			return gateClose, err
		}
		a.report(Turn{Kind: "gate", Name: "gate", Text: "no asker: the turn hands off"})
		return gateTruncated, nil
	}

	// The operator's attention is the point, so say so on the status channel
	// while the ask is open.
	a.hooks.Status(StateBlocked, q.Question)
	answer, err := a.asker.Ask(ctx, AskRequest{
		Questions: []Question{q},
		Timeout:   gateTimeout,
		Gate:      true,
		Boundary:  b,
	})
	a.hooks.Status(StateWorking, "")

	// Anything but an explicit Continue hands off. The safe direction when the
	// answer is unreadable, late or absent is to stop, not to run unattended.
	end, note := gateClose, "hand off"
	if err != nil {
		note = "hand off: " + err.Error()
	} else if gateContinue(answer) {
		end, note = gateCarry, "continue"
	}
	if werr := a.log.gate(q.Question, note, answer); werr != nil {
		return end, werr
	}
	a.report(Turn{Kind: "gate", Name: "gate", Text: note})
	return end, nil
}

// gateContinue is the only answer that extends the turn.
func gateContinue(answer string) bool {
	return strings.Contains(answer, "picked: Continue")
}

// handoffPrompt is the request-only instruction the last call sends. It is
// never appended to the log, so the next turn does not read it as something the
// operator said.
const handoffPrompt = "The turn is being handed off. Say what is done, what is left, and the next concrete step. Answer in prose: this call has no tools."

// handoff makes the last call of a gated turn: no tool declarations, one
// instruction, and the answer in the log so the operator reads it.
func (a *Agent) handoff(ctx context.Context) error {
	msgs := append(a.prompts.Messages(a.log.contextMessages()),
		Message{Role: "user", Content: handoffPrompt})
	chars := requestChars(msgs, nil, len(a.prompts.System))
	answer, usage, err := a.client.Chat(ctx, msgs, nil, StreamSink{Text: a.Stream, Think: a.Think})
	if err != nil {
		return a.fail("provider", fmt.Errorf("handoff: %w", err))
	}
	if answer.Reasoning != "" {
		if err := a.log.think(answer.Reasoning); err != nil {
			return a.fail("turn", err)
		}
	}
	if err := a.log.append(*answer); err != nil {
		return a.fail("turn", err)
	}
	if usage != nil {
		// The handoff is a model call like any other, so the bill names it.
		_ = a.log.noteUsage(usage, a.client.Model, chars)
	}
	a.report(Turn{Kind: "result", Name: "handoff", Text: answer.Content})
	return nil
}

// closeTurn is how a gated turn ends: one last tool-less call writing the
// handoff, then the operator's notice. A turn with no asker closes as
// truncated, because its answer is a handoff and a script must be able to tell
// that from a finished turn.
func (a *Agent) closeTurn(ctx context.Context, round int, end gateEnd, why string) error {
	if err := a.handoff(ctx); err != nil {
		a.report(Turn{Kind: "result", Name: "handoff", Text: err.Error()})
		a.hooks.Status(StateError, err.Error())
		a.hooks.Post(StateError, err.Error(), a.log.ID())
		return err
	}
	if end == gateTruncated {
		// The gate record stays: it says what the harness saw. The failure
		// gets one record of its own, under the turn, because a script reads
		// the turn as unfinished from the fail record alone.
		err := fmt.Errorf("turn truncated at round %d after %s: no asker, so the answer is a handoff, not a finished turn", round, why)
		a.report(Turn{Kind: "result", Name: "gate", Text: err.Error()})
		a.hooks.Status(StateError, err.Error())
		a.hooks.Post(StateError, err.Error(), a.log.ID())
		return a.fail("turn", err)
	}
	notice := fmt.Sprintf("turn closed at round %d", round)
	a.report(Turn{Kind: "result", Name: "gate", Text: notice})
	a.hooks.Status(StateDone, notice)
	return nil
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

// turnCost sums the dollars across the same usage records, so the gate asks on
// a bill the provider reported, never on an estimate. A provider that names no
// cost adds nothing, which leaves the sentence out.
func turnCost(recs []Record) float64 {
	total := 0.0
	for _, r := range recs {
		if r.Usage != nil {
			total += r.Usage.Cost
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
		return a.fail("fold", fmt.Errorf("fold: %w", err))
	}
	if usage != nil {
		// The fold is a model call like any other, so the bill names it.
		_ = a.log.noteUsage(usage, a.client.Model, ReqChars{Sys: len(a.prompts.Fold), Msgs: b.Len()})
	}
	if strings.TrimSpace(summary.Content) == "" {
		return a.fail("fold", fmt.Errorf("fold: the model returned no summary"))
	}

	// A rewritten context is worth the operator's eyes: it changes what the
	// model remembers for the rest of the session.
	a.hooks.Status(StateWorking, "folding the conversation")
	a.hooks.Post(StateNote, fmt.Sprintf("%s: folded %d messages into a summary (%d bytes)",
		a.log.ID(), len(abs)-keep, len(summary.Content)), a.log.ID())

	if err := a.log.compact(len(abs)-keep, summary.Content); err != nil {
		return a.fail("fold", err)
	}
	return nil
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

// fail writes the one record a failure gets: its source and the full text. It
// hands the error back unchanged, so the caller reports it and returns it
// without writing a second record for the same failure.
func (a *Agent) fail(source string, err error) error {
	if err == nil {
		return nil
	}
	_ = a.log.Fail(source, err.Error())
	return err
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
