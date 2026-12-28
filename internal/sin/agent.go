package sin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/trace"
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
	limit   int
	rounds  int
	// floor is the routing floor this session was built with, kept for a
	// session with no router to report and for a setter to move.
	floor int
	// keys is the keys block the config carried, in file order, and keyName is
	// which entry the session runs on. The turn goroutine answers a view's
	// question about them while the key path can switch, so both sit under
	// keysMu.
	keys    []KeyEntry
	keyName string
	keysMu  sync.Mutex
	git     Git
	resumed bool
	// q is what the key path adds to while the turn runs: steers read after a
	// tool batch, follow-ups read when the model asks for no tools.
	q queue
	// route is the last pick this session recorded: the model and floor it was
	// decided under, and the host. A turn that decides the same pick writes no
	// second record, so the transcript carries one line per decision.
	route routePick
	// gates counts the gates this turn has asked. A gate is not a tool call, so
	// it has no id of its own; the counter is what makes two gates in one turn
	// distinct without pretending either is a tool call.
	gates int
	// trace is where the turn's spans go. Nil draws nothing, which is what a
	// session with no endpoint has, so an untraced turn is the same turn with a
	// nil field.
	trace trace.Tracer
	// turns counts the turns this agent has run, so a span says which one it is
	// in the session. turnsMu guards it: TurnTyped is exported, so nothing in
	// the package stops a caller running two turns at once.
	turns   int
	turnsMu sync.Mutex
	// gate is the tool gate: the store, the asker and the refusal reason, one
	// per session. It is nil in a session that never built one.
	gate *callGate
	// dir is dm's config directory and workspace is the tree the session stands
	// in, kept so SetGate can resolve the identity again: a `git remote
	// set-url` mid-session moves it.
	dir       string
	workspace string
	// timebox is how long a turn may run before the harness line tells the
	// model it is over. Zero is off. The key path sets it while the turn
	// goroutine reads it for every call, so it sits under timeboxMu the way
	// keys sits under keysMu.
	timebox   time.Duration
	timeboxMu sync.Mutex
	// now is the clock the harness line reads. Nil is time.Now, so a session
	// with no seam runs on the wall clock; a test scripts it to see a turn past
	// its deadline without sleeping.
	now func() time.Time
}

// Steer queues a line for the turn in flight. The loop appends it as a user
// message at three moments, and always before a model call: at the top of a
// turn, after the last tool result of a batch, and before a turn that would end
// on an answer with no tools returns. The model therefore reads the line in the
// call it was meant to change, not one turn later. A caller may add from the key
// path while the turn goroutine reads.
func (a *Agent) Steer(input string) { a.q.add(queueSteer, input) }

// FollowUp queues the operator's next line. The loop reads it when the model
// asks for no tools, so the turn runs one more model call instead of returning.
// A follow-up that arrives while steered work is still flowing waits for that
// work to finish, so nothing is delivered out of order.
func (a *Agent) FollowUp(input string) { a.q.add(queueFollowUp, input) }

// QueuedLine is one line waiting in the queue, and the door it came through:
// "steer" or "follow-up". A view paints these, so the operator sees what the
// turn has not read yet.
type QueuedLine struct {
	Kind  string
	Input string
}

// Queued is every line still waiting, in arrival order, without taking any. A
// view reads it to paint the queue; the turn keeps the lines, so a paint can
// never steal one.
func (a *Agent) Queued() []QueuedLine {
	items := a.q.pending()
	out := make([]QueuedLine, 0, len(items))
	for _, it := range items {
		out = append(out, QueuedLine{Kind: it.kind, Input: it.input})
	}
	return out
}

// Take empties the queue and hands back everything it held, in arrival order.
// It is the operator's door: a view that restores the queued lines to the field
// must take them here, because a line left in the queue would also be delivered
// by the turn, and the operator would read their own words twice.
func (a *Agent) Take() []QueuedLine {
	items := a.q.take()
	out := make([]QueuedLine, 0, len(items))
	for _, it := range items {
		out = append(out, QueuedLine{Kind: it.kind, Input: it.input})
	}
	return out
}

// Tool is one registered tool: its name, whether it is a builtin or the
// program that provides it, and how far it reaches the model.
type Tool struct {
	Name     string
	Origin   string
	Exposure string
}

// Turn is one thing the loop did: the line the operator sent, a tool call, a
// tool result, the gate asking whether to carry on, or what a turn attached.
type Turn struct {
	Kind string // "user", "tool", "result", "gate" or "attach"
	// Name is which door a user line came through: "steer" or "follow-up" for
	// a line the queue delivered, and empty for the turn's opening line. The
	// view reads it to tell a mid-turn line from the one that started the turn.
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
	// sin's sin-mcp.json.
	MCP *MCPConfig
	// Git is how a resumed session reads the tree. Nil runs the git on PATH.
	Git Git
	// Timebox is how long one turn may run before the harness line tells the
	// model it is past its deadline. Zero is no timebox, and that is the
	// default: nothing here invents a deadline the operator never asked for.
	Timebox time.Duration
	// Trace draws the span tree of a turn. Nil, or a tracer that returns a
	// no-op, emits nothing: the loop still runs its call sites and pays a
	// method call for each.
	Trace trace.Tracer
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
		client:    NewClient(cfg),
		log:       log,
		prompts:   prompts,
		hooks:     hooks,
		asker:     o.Asker,
		limit:     cfg.TurnLimit,
		rounds:    rounds,
		keys:      cfg.Keys,
		keyName:   cfg.KeyName,
		git:       o.Git,
		trace:     o.Trace,
		dir:       cfg.Dir,
		workspace: cfg.Workspace,
		timebox:   o.Timebox,
	}
	// One router per session, so every turn shares one endpoint list and one
	// cache. It answers for whichever model the client names, because a model
	// switch keeps the session and its router. A keyless run has nothing to
	// ask with, so it routes nothing rather than fetching into a refusal.
	a.floor = cfg.RouteFloor
	if cfg.ProviderURL == "" && cfg.Key != "" {
		a.client.Router = &Router{Key: cfg.Key, Floor: cfg.RouteFloor}
	}
	mcp, mcpNote := mcpForBuild(o.MCP)
	// The tool gate reads its store once per session, here, so the registry and
	// the view's /gate read one store and hash.
	a.gate = gateFor(cfg, o.Asker, hooks, log, a.git)
	a.tools = newRegistry(toolsConfig{
		root:      cfg.Workspace,
		sh:        runner,
		dm:        o.DM,
		asker:     o.Asker,
		hooks:     hooks,
		skills:    prompts.SkillMap(),
		session:   log.ID(),
		configDir: cfg.Dir,
		toolsDir:  toolsDir,
		runtime:   cfg.Runtime,
		mcp:       mcp,
		mcpWarm:   true,
		mcpNote:   mcpNote,
		log:       log,
		loaded:    loadedTools(log),
		stateDir:  cfg.State,
		gate:      a.gate,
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

// GateOn reports whether the tool gate is asking for this repository. A
// session with no store answers false.
func (a *Agent) GateOn() bool { return a.gate.on() }

// AllowCount is how many calls this repository's allowlist holds.
func (a *Agent) AllowCount() int { return a.gate.count() }

// GateRepo is the repository identity this session's allowlist belongs to: the
// normalized git origin upstream. Empty when the workspace has no origin, which
// is a session with no allowlist to key. The view names it in the /gate notice.
func (a *Agent) GateRepo() string { return a.gate.repo() }

// SetGate turns the tool gate on or off for this repository and writes the
// toggle. A workspace with no git origin has no identity to key a gate by, so
// the toggle is refused rather than stored where nothing reads it back.
func (a *Agent) SetGate(on bool) error {
	if a.gate == nil {
		a.gate = gateFor(Config{Dir: a.dir, Workspace: a.workspace}, a.asker, a.tools.hooks, a.log, a.git)
	}
	if a.gate == nil {
		return errors.New("no config directory: the gate has no store to write")
	}
	if err := a.gate.enable(a.git, a.dir, a.workspace, on); err != nil {
		return err
	}
	a.tools.gate = a.gate
	return nil
}

// Model is the model id the next call names. The turn goroutine reads it while
// the key path can switch it, so both go through the client's lock.
func (a *Agent) Model() string { return a.client.ModelOf() }

// CustomProvider reports whether this session uses a native provider.
func (a *Agent) CustomProvider() bool {
	return a != nil && a.client != nil && a.client.custom
}

// ProviderURL is the custom provider's API base, empty for OpenRouter. The
// view's /model picker reads it to build the local /models catalog URL and its
// own cache path.
func (a *Agent) ProviderURL() string {
	if a == nil || a.client == nil {
		return ""
	}
	return a.client.ProviderBase()
}

const customProviderCommandRefusal = " is unavailable with a custom provider in this increment"

// SetModel switches the model for the rest of the session. Nothing is written
// to a config: the next start reads the model the file names.
func (a *Agent) SetModel(id string) { a.client.SetModelId(id) }

// Key is the provider key the next call carries, for the catalog request and
// nothing else.
func (a *Agent) Key() string { return a.client.KeyOf() }

// KeyName is which named key of the keys block this session runs on, empty when
// the key came from the environment, sin-key or pi's auth store.
func (a *Agent) KeyName() string {
	a.keysMu.Lock()
	defer a.keysMu.Unlock()
	return a.keyName
}

// KeyNames are the block's names in file order, which is the order a refusal
// lists them. A session with no block has none.
func (a *Agent) KeyNames() []string {
	a.keysMu.Lock()
	defer a.keysMu.Unlock()
	return keyNamesOf(a.keys)
}

// SetKey switches the session to one named key. The value resolves again, so a
// !command runs now and a rotated secret is picked up without a restart. Nothing
// is written to any file: the switch lasts the session, like SetModel.
//
// A name the block does not hold is refused with the names it does hold, so the
// operator reads the list they meant to pick from.
func (a *Agent) SetKey(name string) error {
	a.keysMu.Lock()
	defer a.keysMu.Unlock()
	if a.CustomProvider() {
		return errors.New("/key" + customProviderCommandRefusal)
	}
	if len(a.keys) == 0 {
		return errors.New("no keys block in sin.kdl")
	}
	entry, ok := keyNamed(a.keys, name)
	if !ok {
		return fmt.Errorf("no key named %q; keys: %s", name, strings.Join(keyNamesOf(a.keys), ", "))
	}
	key, err := resolveSecret(entry.Value)
	if err != nil {
		return fmt.Errorf("key %s: %w", name, err)
	}
	a.client.SetKeyId(key)
	if r, ok := a.client.Router.(*Router); ok {
		r.SetKey(key)
	}
	a.keyName = name
	return nil
}

// clock is the wall time the harness line reads, safe on a zero Agent.
func (a *Agent) clock() time.Time {
	if a == nil || a.now == nil {
		return time.Now()
	}
	return a.now()
}

// Timebox is how long a turn may run before the harness line says it is past
// its deadline. Zero is no timebox, which is the default and what a zero Agent
// reports.
func (a *Agent) Timebox() time.Duration {
	if a == nil {
		return 0
	}
	a.timeboxMu.Lock()
	defer a.timeboxMu.Unlock()
	return a.timebox
}

// MinTimebox is the shortest timebox a session arms. The harness line spells a
// duration to whole seconds, so a box under one second is a box the model reads
// as "0s", which names nothing. Both doors and the setter refuse it, so the
// line can never print a zero it was handed.
const MinTimebox = time.Second

// CheckTimebox is the one rule every door applies: zero is off, a negative
// value is a mistake, and a box under MinTimebox is a box the line cannot
// spell. It is one function so the flag, the /timebox command and the setter
// cannot disagree about what a timebox may be.
func CheckTimebox(d time.Duration) error {
	switch {
	case d < 0:
		return fmt.Errorf("timebox %v is negative: a timebox is a positive duration of at least %s, or zero to turn it off", d, TimeboxLabel(MinTimebox))
	case d > 0 && d < MinTimebox:
		return fmt.Errorf("timebox %v is under %s: the model reads whole seconds, so a shorter box would read as 0s", d, TimeboxLabel(MinTimebox))
	}
	return nil
}

// SetTimebox moves the session's timebox. Zero turns it off. A negative value
// is refused rather than clamped: a deadline before the turn began is not a
// number the operator asked for, and silently reading it as off would hide the
// mistake. A box under MinTimebox is refused too, because the harness line
// spells whole seconds and would print "0s". A nil Agent has no field to hold
// the value, so it is refused rather than silently dropped; the getter answers
// zero on the same receiver.
func (a *Agent) SetTimebox(d time.Duration) error {
	if a == nil {
		return errors.New("no agent: there is no session to carry a timebox")
	}
	if err := CheckTimebox(d); err != nil {
		return err
	}
	a.timeboxMu.Lock()
	defer a.timeboxMu.Unlock()
	a.timebox = d
	return nil
}

// RouteFloor is the context floor this session routs on. A session with no
// router reports the configured floor, so a view can show it either way.
func (a *Agent) RouteFloor() int {
	if r, ok := a.client.Router.(*Router); ok {
		return r.Floor
	}
	return a.floor
}

// SetRouteFloor moves the session's context floor and drops the ranking cache
// for every model, so the next call ranks against the new floor. A session with
// no router has nothing to move and refuses: the floor is a routing knob, and
// a keyless run routes nothing.
func (a *Agent) SetRouteFloor(floor int) error {
	if a.CustomProvider() {
		return errors.New("/route-floor" + customProviderCommandRefusal)
	}
	r, ok := a.client.Router.(*Router)
	if !ok {
		return errors.New("this session has no router: it runs without a key")
	}
	r.SetFloor(floor)
	a.floor = floor
	return nil
}

// Route asks the router for the current host table, so a view or a pipe can
// print it without waiting for a turn.
func (a *Agent) Route(ctx context.Context) RouteTable {
	if a.CustomProvider() {
		return RouteTable{Model: a.client.ModelOf(), Floor: a.floor, Err: errors.New("/route" + customProviderCommandRefusal)}
	}
	r, ok := a.client.Router.(*Router)
	if !ok {
		return RouteTable{Model: a.client.ModelOf(), Floor: a.floor, Err: errors.New("this session has no router: it runs without a key")}
	}
	return r.Route(ctx, a.client.ModelOf())
}

// Reroute re-reads the host list past the router's cache and records the
// decision it lands on. A host's price, limits or uptime can move under a
// session, and the cache would carry the old reading for up to fifteen minutes;
// this is the operator's door to ask again now. The rows it reads are the ones
// the cache now holds, so the next call is pinned by this decision and not by
// the stale one, and every call after it ranks the same rows for the rest of
// the window.
func (a *Agent) Reroute(ctx context.Context) RouteTable {
	if a.CustomProvider() {
		return RouteTable{Model: a.client.ModelOf(), Floor: a.floor, Err: errors.New("/reroute" + customProviderCommandRefusal)}
	}
	r, ok := a.client.Router.(*Router)
	if !ok {
		return RouteTable{Model: a.client.ModelOf(), Floor: a.floor, Err: errors.New("this session has no router: it runs without a key")}
	}
	table := r.Reroute(ctx, a.client.ModelOf())
	a.recordRoute(table)
	return table
}

// routePick is one recorded decision: what the request was pinned to, under
// which model and floor. It is the identity that decides whether a turn writes
// a new record.
type routePick struct {
	model string
	floor int
	slug  string
}

// noteRoute decides the pick for this turn and records it when it changed. A
// failed lookup writes nothing: a failure is not a decision, and the turn goes
// on unpinned. It returns the failure for a caller that wants to say so; the
// loop itself only records.
func (a *Agent) noteRoute(ctx context.Context) RouteTable {
	if a.CustomProvider() {
		return RouteTable{}
	}
	r, ok := a.client.Router.(*Router)
	if !ok {
		return RouteTable{}
	}
	table := r.Route(ctx, a.client.ModelOf())
	a.recordRoute(table)
	return table
}

// recordRoute writes the decision a table carries, unless this session already
// recorded the same one. It is the one place a pick reaches the log, so a turn
// and a reroute cannot write two records for one decision, and the identity
// rule cannot drift between them.
func (a *Agent) recordRoute(table RouteTable) {
	if table.Err != nil || !table.Pinned() {
		return
	}
	pick := routePick{model: table.Model, floor: table.Floor, slug: table.Rows[0].Slug}
	if pick == a.route {
		return
	}
	a.route = pick
	_ = a.log.route(table)
}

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

// SkillReload is what one skill reload changed: the names that arrived and the
// names that left. A reload that found the same set reports empty lists.
type SkillReload struct {
	Added   []string
	Removed []string
	Total   int
}

// ReloadSkills walks the skill directories again and swaps the result into the
// prompt and the skill tool. It is the /reload door: the operator installs a
// skill while the session runs, reloads, and the next call advertises it.
//
// The new set is built before the old one is replaced, so a turn reading the
// prompt or loading a skill sees one whole set or the other, never a mix.
func (a *Agent) ReloadSkills() SkillReload {
	before := a.prompts.Skills
	next := a.prompts.reloadSkills()
	changed := SkillReload{
		Added:   addedSkills(next.Skills, before),
		Removed: removedSkills(next.Skills, before),
		Total:   len(next.Skills),
	}
	a.prompts = next
	a.tools.setSkills(next.SkillMap())
	return changed
}

// ErrOperatorAbort is the cancellation cause of a turn the operator cut short
// at the keyboard. It rides the turn's context, so the loop can tell the
// operator's esc from a cancel nobody asked for: a shutdown or a dead host ends
// the turn the same way, but only the keyboard writes the abort record.
var ErrOperatorAbort = errors.New("operator aborted the turn")

// operatorAborted reports whether err is the operator cutting the turn short:
// the turn's context carries that cause and the error is the cancellation. The
// provider wraps whichever context error ended the request, so both the
// cancel and the cause count as one. A cancel with any other cause, or no
// cause, is not an abort and fails the turn as it always did.
func operatorAborted(ctx context.Context, err error) bool {
	if !errors.Is(context.Cause(ctx), ErrOperatorAbort) {
		return false
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, ErrOperatorAbort)
}

// abortTurn ends a turn the operator cut short. It is not a failure: the log
// keeps the one abort record the model reads, the queued lines stay for the
// next turn, and the caller gets the cancellation it already knows how to show.
func (a *Agent) abortTurn() error {
	if err := a.log.Abort(); err != nil {
		return a.fail("turn", err)
	}
	// A cut-short turn keeps what the operator queued, and says so rather than
	// ending quietly, exactly as a gated turn does.
	a.reportHeld()
	a.hooks.Status(StateIdle, "")
	return context.Canceled
}

// Turn runs one turn from the operator's line.
func (a *Agent) Turn(ctx context.Context, input string) error {
	return a.TurnTyped(ctx, input, input, nil)
}

// TurnTyped runs one turn and records the line the operator typed. The two
// differ for a skill: the content is the expanded instructions, the typed line
// is /skill:name, and that is what the input history recalls. Images are local
// paths the request turns into content parts.
//
// The line is parsed here, before the message is written, because the parse
// belongs to the turn: input is what the model reads, typed is what the operator
// wrote, and the paths an @mention named belong to the message. The typed line
// reaches the log unchanged, so history recalls "@internal/sin/tools.go" and not
// a line with the paths taken out. A turn whose only content is an attachment is
// a real turn, the same way an image-only turn is.
func (a *Agent) TurnTyped(ctx context.Context, input, typed string, images []string) (err error) {
	// The root span opens before anything below can fail, and the defer is what
	// ends it: every early return in this function, the eight a.fail calls
	// included, leaves through that defer with the error it carries. The happy
	// path is not what closes the tree.
	turn := a.beginTurn(ctx, typed)
	defer func() { turn.close(err) }()
	ctx = turn.ctx

	// The parse reads the operator's line, not the content, because a skill's
	// expansion is not something they typed. A line that named no file attaches
	// nothing and says nothing.
	att := a.attach(typed)

	if input != "" || len(images) > 0 || len(att.Files) > 0 {
		if err := a.log.appendInput(Message{Role: "user", Content: input, Images: images, Files: att.Files}, typed); err != nil {
			return a.fail("turn", err)
		}
		// The turn is in the log now; tell the screen before the first token, or
		// the operator waits through thinking with no sign of their own line.
		a.report(Turn{Kind: "user"})
	}
	// One report line per turn that attached something, or that could not. It
	// comes after the user line so a view shows the line first and what came with
	// it second.
	if att.Report != "" {
		a.report(Turn{Kind: "attach", Name: "attach", Text: att.Report})
	}
	a.hooks.Status(StateWorking, firstLine(input))

	// The routing decision is recorded once per model and floor, before the
	// first call, so the transcript carries the pick the turn was pinned to. A
	// failed lookup records nothing and the turn goes on unpinned.
	a.noteRoute(ctx)

	// The gate counter is the turn's: a fresh turn asks its own gates from one,
	// so an id reads as the turn's second boundary rather than as the lane's
	// sixty-first.
	a.gates = 0

	// Every usage record this turn writes counts against the cap, the fold
	// included: the sum is measured, never estimated. This is also where the
	// turn's own bill begins, so a turn that failed before it spent nothing and
	// is not billed the session.
	start := len(a.log.Transcript())
	turn.start = start

	// The allowance is a block, and a Continue extends it by the same block, so
	// the operator's answer is about how much longer, never a fraction of it.
	//
	// Zero is no cap, and that is the default: nothing here invents a number.
	// A cap the operator never set would be a question they never asked for,
	// and it would stop a turn that is doing exactly what it was told. The
	// token cap is the other bound, and it is off unless set too.
	allowance := a.rounds
	limit := a.limit
	round := 0
	// hookFedBack is the turn's one feedback round. A failing turn.complete
	// hook buys exactly one more model call, so the loop cannot be held open
	// by a hook that fails every time it runs.
	hookFedBack := false

	// A steer typed while the lane sat idle has no batch to land after, so it
	// lands here, before the first model call. pi drains steering once at the
	// start of a run for exactly this case: a line queued between turns belongs
	// to the turn that follows, not to some later turn's tool batch.
	if _, err := a.deliver(queueSteer); err != nil {
		return a.fail("turn", err)
	}

	for {
		// The cap is asked, not obeyed: past the limit the operator decides
		// whether the turn runs on, and a Continue doubles the cap.
		if spent := turnTokens(a.log.Transcript()[start:]); limit > 0 && spent > limit {
			bill := turnCost(a.log.Transcript()[start:])
			after := fmt.Sprintf("%d tokens of %d", spent, limit)
			end, err := a.askGate(ctx, round, capQuestion(spent, limit, bill), gateBoundary(after, round, allowance, bill))
			if err != nil {
				// The ask answered but its own record failed to write, so no
				// gate record carries this failure.
				a.reportHeld()
				return a.fail("gate", err)
			}
			if end != gateCarry {
				turn.reason = endGate
				return a.closeTurn(ctx, round, end, fmt.Sprintf("the %d token cap was passed", limit))
			}
			limit *= 2
			continue
		}

		msgs := a.prompts.Messages(a.log.contextMessages())
		// The census counts what the conversation is made of, before the harness
		// line joins the request: the line is the harness's own clock, so it is
		// not part of the transcript's share.
		decls := a.tools.decls()
		chars := requestChars(msgs, decls, len(a.prompts.System))
		// The harness line is built fresh for this call and appended to the
		// wire slice only: it is the model's clock, never something the operator
		// said, so it never reaches the log.
		msgs = append(msgs, Message{Role: "user", Content: a.harnessLine(turn, round+1)})
		sink := StreamSink{Text: a.Stream, Think: a.Think}
		// The span wraps the call itself, so its duration is measured rather
		// than inferred from the log's timestamps, and it ends as the call
		// returns, before anything here decides what the failure means.
		// The round is set before the call that runs in it, so a turn that makes
		// one call and no tool batch reports round 1 rather than the zero it
		// started at.
		turn.rounds = round + 1
		callCtx, callSpan := a.startModelCall(ctx, round+1, chars)
		answer, usage, err := a.client.Chat(callCtx, msgs, decls, sink)
		endModelCall(callSpan, usage)
		if err != nil {
			// A refusal on size is the operator's decision, not the harness's:
			// the turn fails naming the two ways forward, and nothing rewrites
			// the conversation behind their back. An esc is the operator's
			// decision too, and it is not a failure: it writes the abort record
			// the model reads and leaves the turn with the cancellation.
			if operatorAborted(ctx, err) {
				return a.abortTurn()
			}
			a.reportHeld()
			if overflow(err) {
				err = fmt.Errorf("%w: the conversation is over the model's window, so /fold it or start a new session", err)
			}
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
			_ = a.log.noteUsage(usage, a.client.ModelOf(), chars)
		} else if a.CustomProvider() {
			_ = a.log.noteUsageUnknown(a.client.ModelOf())
		}

		if len(answer.ToolCalls) == 0 {
			// The model asked for no tools, so the turn is about to end. A steer
			// that arrived while this answer streamed belongs to this turn: it
			// lands here and the loop runs one more call, which is pi's
			// `hasMoreToolCalls || pendingMessages.length > 0`. Letting it wait
			// for a later tool batch would strand it for an unrelated turn.
			steered, err := a.deliver(queueSteer)
			if err != nil {
				return a.fail("turn", err)
			}
			if steered > 0 {
				continue
			}
			// No steer is left, so this is where a follow-up belongs: the
			// operator's next line turns that answer into one more call instead
			// of a return. It is read only after the steers, which keeps it
			// behind the steered work still flowing.
			followed, err := a.deliver(queueFollowUp)
			if err != nil {
				return a.fail("turn", err)
			}
			if followed > 0 {
				continue
			}
			// The turn has nothing left to say, so this is the event the
			// repository's turn.complete hooks are for. They run after the
			// operator's queued lines, so a line they typed is still delivered
			// first, exactly as it was before there were hooks.
			more, err := a.runHooks(ctx, !hookFedBack)
			if err != nil {
				// An esc while a hook ran is the operator's stop, not a failure,
				// and it takes the abort path the rest of the turn takes.
				if operatorAborted(ctx, err) {
					return a.abortTurn()
				}
				a.reportHeld()
				return a.fail("hook", err)
			}
			if more {
				hookFedBack = true
				continue
			}
			// A line the key path added after those drains is still waiting. It
			// stays queued for the next turn, and the report names it rather than
			// letting the line vanish.
			a.reportHeld()
			a.hooks.Status(StateIdle, "")
			return nil
		}
		// This batch's repeats, not the last one's: a clean batch clears what an
		// earlier batch set, so the harness line goes back to its clock-only
		// shape the moment the model stops asking the same thing twice.
		turn.repeat = repeatCall{}
		for _, call := range answer.ToolCalls {
			// Look the call up before it runs and record it after, so the memory
			// holds what the turn asked for and never the call in flight. A call
			// the turn already made is a repeat, and the most recent one is what
			// the harness line names on the next model call.
			key := callKey(call.Function.Name, call.Function.Arguments)
			// A poll is a question asked again, so its repeat is the tool doing
			// its job and the line never names it. It is still noted in the
			// turn's memory: the exemption is about the note, not the count.
			if seen, ok := turn.seenCall(key); ok && !a.tools.isPoll(call.Function.Name, call.Function.Arguments) {
				turn.repeat = repeatCall{tool: a.toolName(call.Function.Name), first: seen.first, count: seen.count + 1}
			}
			turn.noteCall(key, round+1)
			a.report(Turn{Kind: "tool", Name: call.Function.Name, Text: call.Function.Arguments})
			toolCtx, toolSpan := a.startTool(ctx, round+1, a.toolName(call.Function.Name), call.Function.Arguments)
			result := a.tools.run(withCallID(toolCtx, call.ID), call.Function.Name, call.Function.Arguments)
			endTool(toolSpan, result)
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

		// A steer lands after the batch's last result and before the next call,
		// so the model reads it beside the results it just produced.
		if _, err := a.deliver(queueSteer); err != nil {
			return a.fail("turn", err)
		}

		round++
		turn.rounds = round
		// No allowance is no round gate: the turn runs until the model stops
		// asking for tools or the operator aborts it. esc is what bounds it,
		// and the turn is still one goroutine, so an unlimited turn is still
		// interruptible.
		if allowance < 1 || round < allowance {
			continue
		}
		// The boundary: the allowance is spent and the model still wants tools.
		// The turn asks before it gives up, and a Continue buys another block.
		bill := turnCost(a.log.Transcript()[start:])
		end, err := a.askGate(ctx, round, roundQuestion(round, allowance, bill),
			gateBoundary(fmt.Sprintf("%d rounds", round), round, allowance, bill))
		if err != nil {
			a.reportHeld()
			return a.fail("gate", err)
		}
		if end != gateCarry {
			turn.reason = endGate
			return a.closeTurn(ctx, round, end, "the round allowance was spent")
		}
		allowance += allowance
	}
}

// deliver appends every queued line of one kind to the log, oldest first, and
// tells the view. Each line takes the same path the opening line takes, so a
// steer shows in the transcript and the model reads it on the next call. The
// count is how the loop knows a follow-up turned a finished answer into one
// more call; an empty queue appends nothing, reports nothing and counts zero.
//
// A queued line is a user line the operator typed, so it obeys the opening
// line's grammar: an @mention in it attaches its file and reports, exactly as a
// sent line does. The parse is a scan of one string and the read happens on this
// goroutine, which is already the turn's, so a queued line costs the queue
// nothing.
func (a *Agent) deliver(kind string) (int, error) {
	items := a.q.drain(kind)
	for _, it := range items {
		att := a.attach(it.input)
		if err := a.log.appendInput(Message{Role: "user", Content: it.input, Files: att.Files}, ""); err != nil {
			return 0, err
		}
		// The log first: the view renders from it, so the line must be there
		// before the step tells it to redraw.
		a.report(Turn{Kind: "user", Name: kind})
		if att.Report != "" {
			a.report(Turn{Kind: "attach", Name: "attach", Text: att.Report})
		}
	}
	return len(items), nil
}

// reportHeld says what a cut-short turn left queued, so a line the operator sent
// is never dropped in silence. The lines stay queued for the next turn; only the
// report is new, and an empty queue reports nothing.
func (a *Agent) reportHeld() {
	left := a.q.pending()
	if len(left) == 0 {
		return
	}
	lines := make([]string, 0, len(left))
	for _, it := range left {
		lines = append(lines, it.kind+": "+firstLine(it.input))
	}
	a.report(Turn{
		Kind: "result",
		Name: "queue",
		Text: fmt.Sprintf("%d left queued: %s", len(left), strings.Join(lines, "; ")),
	})
}

// gateCallID names the gate a turn is asking. A gate is not a tool call, so it
// has no call id to report, and dm's ask store refuses an empty --tool-call.
// The counter is what keeps two gates in one turn apart: without it the second
// boundary of a turn would reuse the first one's name.
//
// The id is minted here, in the loop, and not in the host's asker. The loop is
// the only place that knows a turn is running and which boundary this is; an
// asker that invented a name would have no per-turn state to make it unique,
// and two gates of one turn would collide. Keeping the decision here also
// leaves the asker a pipe, which is what lets a test stand a fake in for dm
// without implementing a naming rule.
//
// The shape is dm's: printable, no space and no control character. "gate-" and
// a decimal pass it at any plausible count.
func (a *Agent) gateCallID() string {
	a.gates++
	return fmt.Sprintf("gate-%d", a.gates)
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
		Options: []AskOption{
			{Label: "Continue", Description: fmt.Sprintf("run %d more rounds and carry on", block)},
			{Label: "Hand off", Description: "stop here: the model says what is done, what is left and the next step"},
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
		Options: []AskOption{
			{Label: "Continue", Description: fmt.Sprintf("double the cap to %d tokens for this turn", limit*2)},
			{Label: "Hand off", Description: "stop here: the model says what is done, what is left and the next step"},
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
//
// round names the round the boundary closed. The span records the decision and
// nothing else: what the operator was asked, and what they typed back, are the
// transcript's business.
func (a *Agent) askGate(ctx context.Context, round int, q Question, b Boundary) (end gateEnd, err error) {
	gateCtx, gateSpan := a.startGate(ctx, round)
	defer func() { finishGate(gateSpan, end) }()
	ctx = gateCtx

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
		CallID:    a.gateCallID(),
		Gate:      true,
		Boundary:  b,
	})
	a.hooks.Status(StateWorking, "")

	// Anything but an explicit Continue hands off. The safe direction when the
	// answer is unreadable, late or absent is to stop, not to run unattended.
	end = gateClose
	note := "hand off"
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
//
// round is the round the turn closed on, so its span sits at the same place in
// the tree the boundary did.
func (a *Agent) handoff(ctx context.Context, round int) error {
	msgs := append(a.prompts.Messages(a.log.contextMessages()),
		Message{Role: "user", Content: handoffPrompt})
	chars := requestChars(msgs, nil, len(a.prompts.System))
	callCtx, callSpan := a.startModelCall(ctx, round, chars)
	answer, usage, err := a.client.Chat(callCtx, msgs, nil, StreamSink{Text: a.Stream, Think: a.Think})
	endModelCall(callSpan, usage)
	if err != nil {
		// An esc during the handoff ends the turn as an abort, never as a
		// failure: the operator stopped it, and the model reads that.
		if operatorAborted(ctx, err) {
			return context.Canceled
		}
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
		_ = a.log.noteUsage(usage, a.client.ModelOf(), chars)
	} else if a.CustomProvider() {
		_ = a.log.noteUsageUnknown(a.client.ModelOf())
	}
	a.report(Turn{Kind: "result", Name: "handoff", Text: answer.Content})
	return nil
}

// closeTurn is how a gated turn ends: one last tool-less call writing the
// handoff, then the operator's notice. A turn with no asker closes as
// truncated, because its answer is a handoff and a script must be able to tell
// that from a finished turn.
func (a *Agent) closeTurn(ctx context.Context, round int, end gateEnd, why string) error {
	if err := a.handoff(ctx, round); err != nil {
		a.report(Turn{Kind: "result", Name: "handoff", Text: err.Error()})
		// An esc while the handoff ran is still the operator's stop, so the
		// turn ends as an abort and not as a failure the model has to explain.
		// abortTurn reports the queue itself, so nothing is said twice.
		if operatorAborted(ctx, err) {
			return a.abortTurn()
		}
		// The turn ends here with whatever is still queued, so say so before
		// the failure: a queued line is never dropped in silence.
		a.reportHeld()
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
		a.reportHeld()
		a.hooks.Status(StateError, err.Error())
		a.hooks.Post(StateError, err.Error(), a.log.ID())
		return a.fail("turn", err)
	}
	// A hand off is a cut-short turn: whatever the operator queued is still
	// waiting, and the notice says so rather than ending quietly.
	a.reportHeld()
	notice := fmt.Sprintf("turn closed at round %d", round)
	a.report(Turn{Kind: "result", Name: "gate", Text: notice})
	a.hooks.Status(StateDone, notice)
	return nil
}

// Local runs a command the operator typed with the "!" prefix. It costs no
// turn: the loop runs no round and makes no call. What it does write is one cmd
// record, which the transcript paints and the next request carries, so a
// question about what the operator just ran has an answer in the conversation.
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

// TimeboxLabel is a timebox as a reader spells it: whole minutes as "20m",
// hours and minutes as "1h30m", and anything under a minute in seconds, so a
// sub-minute box reads as the number the operator typed and never as "0m". The
// line and the /timebox notice both call this, so the two cannot drift. A
// non-zero duration under a second reads "under 1s" rather than "0s": no door
// arms one, and a label that lied about the value would still be worse.
func TimeboxLabel(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	if d < time.Second {
		return "under 1s"
	}
	switch {
	case d < time.Minute:
		return strconv.Itoa(int(d/time.Second)) + "s"
	case d < time.Hour:
		m, s := int(d/time.Minute), int(d%time.Minute/time.Second)
		if s == 0 {
			return strconv.Itoa(m) + "m"
		}
		return strconv.Itoa(m) + "m" + strconv.Itoa(s) + "s"
	}
	h, m, s := int(d/time.Hour), int(d%time.Hour/time.Minute), int(d%time.Minute/time.Second)
	out := strconv.Itoa(h) + "h"
	// A zero part is dropped rather than printed, so 1h30s reads as an hour and
	// thirty seconds and not as the longer 1h0m30s.
	if m > 0 {
		out += strconv.Itoa(m) + "m"
	}
	if s > 0 {
		out += strconv.Itoa(s) + "s"
	}
	return out
}

// harnessLine is the clock the model reads: the wall time, how long this turn
// has run, the timebox when one is set, and the round the call is in. It is
// built fresh at every model call, so the minute and the round it names are the
// call's own.
//
// The timebox clause names the box and how far the turn is from it, and it uses
// the exact distance rather than floored minutes: a remainder under a minute is
// written in seconds, because "0m left" a second before the deadline and "0m
// past the timebox" a second after it each name no distance at all. A turn
// exactly on the deadline names the box alone, which is the truth: it is
// neither inside it nor past it.
//
// The instruction to stop rides the line and not the preamble. A preamble rule
// about a timebox is read by every session, including the many with no box at
// all, and a model that read it once claimed a deadline it was never given.
// The line is the only place that knows the box and the turn's distance from
// it, so the line is the only place that asks for the stop.
//
// The line is the harness speaking, not the operator, so it rides a role "user"
// message with the harness: prefix and never reaches the log. A provider that
// refused a mid-conversation system message would break the request outright,
// and OpenRouter passes some models through providers that do exactly that;
// the prefix is what tells the model, and a later reader, that this line is
// harness talk and not the operator's words.
func (a *Agent) harnessLine(t *turnSpan, round int) string {
	now := a.clock()
	started := now
	// A span whose start was never stamped is the same case as no span: the
	// difference from the zero time is not a duration anyone measured.
	if t != nil && !t.started.IsZero() {
		started = t.started
	}
	elapsed := now.Sub(started)
	if elapsed < 0 {
		elapsed = 0
	}
	var b strings.Builder
	fmt.Fprintf(&b, "harness: time %s UTC, turn %dm",
		now.UTC().Format("15:04"), int(elapsed.Minutes()))
	// past says the turn is over the box: the line then carries the stop
	// instruction, and only then. A session with no box never reads the word, so
	// it cannot claim a deadline it was not given.
	past := false
	if box := a.Timebox(); box > 0 {
		switch {
		case elapsed > box:
			past = true
			fmt.Fprintf(&b, ", timebox %s, %s past the timebox", TimeboxLabel(box), TimeboxLabel(elapsed-box))
		case elapsed < box:
			fmt.Fprintf(&b, ", timebox %s, %s left", TimeboxLabel(box), TimeboxLabel(box-elapsed))
		default:
			fmt.Fprintf(&b, ", timebox %s", TimeboxLabel(box))
		}
	}
	fmt.Fprintf(&b, ", round %d", round)
	// The repeat clause is a note like the clock beside it: one clause, only
	// when the most recent batch made a call this turn had already made. A clean
	// batch adds nothing, so the line stays byte-identical to the clock-only
	// line. The tool's name is the registry's name, never a name the model made
	// up, and the arguments are never here: a bash command can hold a secret.
	if t != nil && t.repeat.count > 1 {
		fmt.Fprintf(&b, ", repeated call: %s same verbatim call as round %d (%s time this turn)",
			t.repeat.tool, t.repeat.first, ordinal(t.repeat.count))
	}
	if past {
		fmt.Fprint(&b, ". Stop reading and report: what is done, what is left, and the next step.")
	}
	return b.String()
}

// ordinal spells a count as an ordinal: 1st, 2nd, 3rd, 4th. A repeat is always
// at least the second, and the teens are the exception the rule needs.
func ordinal(n int) string {
	switch {
	case n%100 >= 11 && n%100 <= 13:
		return strconv.Itoa(n) + "th"
	case n%10 == 1:
		return strconv.Itoa(n) + "st"
	case n%10 == 2:
		return strconv.Itoa(n) + "nd"
	case n%10 == 3:
		return strconv.Itoa(n) + "rd"
	default:
		return strconv.Itoa(n) + "th"
	}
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

// Fold rewrites the conversation into a summary. It runs on the operator's word
// and nothing else: the harness never folds on its own, so what the model
// remembers changes only when someone asks for it. The summary stands in for
// every message but the last few, which stay verbatim.
func (a *Agent) Fold(ctx context.Context) error {
	// A fold is not a turn, so it draws its own root, and the two records it
	// writes carry that root's id: without it the timetable could not point a
	// fold's row at the tree behind it.
	ctx = normalizeCtx(ctx)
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

	foldCtx, foldSpan := a.startFold(ctx, len(old), b.Len())
	defer endSpan(foldSpan)
	// The fold holds the id for its own records and gives it back when it
	// returns, whether it succeeded or failed.
	release := a.log.holdTrace(spanTraceID(foldSpan), foldSpan)
	defer release()
	// The fold's call is the one a host reads as the expensive part, so it gets
	// a model.call of its own under the fold span.
	callCtx, callSpan := a.startModelCall(foldCtx, 0, ReqChars{Sys: len(a.prompts.Fold), Msgs: b.Len()})
	summary, usage, err := a.client.Chat(callCtx, []Message{
		{Role: "system", Content: a.prompts.Fold},
		{Role: "user", Content: b.String()},
	}, nil, StreamSink{})
	endModelCall(callSpan, usage)
	if err != nil {
		return a.fail("fold", fmt.Errorf("fold: %w", err))
	}
	if usage != nil {
		// The fold is a model call like any other, so the bill names it.
		_ = a.log.noteUsage(usage, a.client.ModelOf(), ReqChars{Sys: len(a.prompts.Fold), Msgs: b.Len()})
	} else if a.CustomProvider() {
		_ = a.log.noteUsageUnknown(a.client.ModelOf())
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
//
// A message's attachments count at what the wire will carry for them, so
// /timeline does not under-report a turn that carried 200 KB of source.
func requestChars(msgs []Message, decls []ToolDecl, sysChars int) ReqChars {
	c := ReqChars{Sys: sysChars}
	if b, err := json.Marshal(decls); err == nil {
		c.Tools = len(b)
	}
	for _, m := range msgs {
		if m.Role == "system" {
			continue
		}
		c.Msgs += len(m.Content) + 8 + attachChars(m.Files)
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
