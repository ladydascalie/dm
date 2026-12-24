package sin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// A tool is a name, a schema and a function that turns arguments into text.
// Nothing else is a tool. The core knows no tool by name.
type toolFn func(ctx context.Context, args json.RawMessage) string

type toolSpec struct {
	origin string
	// exposure is how far the tool reaches the model. Direct tools are
	// declared; every other exposure is not.
	exposure Exposure
	// about is the tool's own sentence, kept apart from the declaration's
	// description. A search matches on it and shows it, so a server's own
	// sentence does not answer for every one of its tools.
	about string
	// poll marks a tool whose call is a question asked again: a box watch, a
	// plan status. Such a call is never a repeat, whatever its arguments say,
	// because asking again is what the tool is for and the prompt tells the
	// model to ask again. Nil is not a poll. A predicate narrows the mark to
	// the calls it names: the dm door polls when its action reads and never
	// when it writes.
	poll func(args json.RawMessage) bool
	decl ToolDecl
	run  toolFn
}

type registry struct {
	root string
	// mu guards the tool surface: fns and notes. The background MCP connect
	// writes them while the turn goroutine reads them. A reader copies what it
	// needs and lets the lock go, so no dial and no tool run holds it.
	mu      sync.RWMutex
	fns     map[string]toolSpec
	sh      Runner
	shelf   ShelfRunner
	dm      DM
	asker   Asker
	hooks   Hooks
	skills  map[string]Skill
	session string
	// configDir is dm's config directory, where the operator's own
	// sin-tool-* wrappers live under toolsName. sin reads it, never writes it.
	configDir string
	toolsDir  string
	// scratch is the session's directory outside the workspace, where a probe
	// file belongs. Empty means the session has no state root and no absolute
	// path is allowed. It is keyed by the workspace the registry already holds
	// in root, so the scratch tree spells a workspace as the sessions tree does.
	scratch string
	// runtime is the interpreter the run tool names. Empty means auto.
	runtime string
	notes   []string
	// mcpClients is one live connection per connected server, keyed by name,
	// and mcpCtx is their lifetime: close cancels it, so the children go.
	mcpClients map[string]MCPClient
	mcpCtx     context.Context
	mcpCancel  context.CancelFunc
	// mcpDef is the definition a warm start connects, and mcpOnce/mcpDone are
	// its gate: the connect runs in the background, every surface read waits,
	// and no reader can see half a tool surface.
	mcpDef     *MCPConfig
	mcpOnce    sync.Once
	mcpDone    chan struct{}
	mcpStarted atomic.Bool
	// code is the session's script bridge. Nil when the host owns no pane, so
	// a script has nowhere to live.
	code *CodeBridge
	// mcpFailed names every server that did not connect, so a search can say
	// which server it could not offer.
	mcpFailed []string
	// poolNote is the once-per-session note a pool that could not serve earns:
	// the operator reads one line, not one per server or per call.
	poolNote sync.Once
	// loaded is every tool a search declared early. A loaded tool is
	// declared like a direct one for the rest of the session.
	loaded map[string]bool
	// log records what a search loaded, so a resumed session declares the
	// same tools. Nil leaves the surface unrecorded, which is what a listing
	// wants.
	log *Session
	// gate is the tool gate: every call asks until the operator allows that
	// exact call. Nil leaves the surface ungated, which is what a listing and
	// an ungated session have.
	gate *callGate
}

// toolsConfig groups what a registry needs, so the constructor signature does
// not grow with every new primitive.
type toolsConfig struct {
	root    string
	sh      Runner
	dm      DM
	asker   Asker
	hooks   Hooks
	skills  map[string]Skill
	session string
	// configDir is dm's config directory. The operator's own wrappers live in
	// its sin-tools leaf, which sin reads and never writes. Empty reads none.
	configDir string
	// toolsDir is where the shipped wrappers are materialized. Empty means
	// ship nothing, which is what a test with no state directory wants.
	toolsDir string
	// runtime is the configured interpreter. Empty means auto.
	runtime string
	// mcp is the definition to connect. Nil builds no MCP tools. mcpWarm
	// starts that connect in the background: the caller starts it after
	// discovery, and the first surface read waits for it.
	mcp     *MCPConfig
	mcpWarm bool
	// mcpNote is a refused MCP file, kept so the startup line says why.
	mcpNote string
	// loaded is every tool a searched branch already declared.
	loaded []string
	// log is the session to record a load to. Nil records nothing.
	log *Session
	// stateDir is sin's state root. Its code directory holds the script
	// bridge, so the bridge is regenerable and never a config path.
	stateDir string
	// gate is the tool gate to install. Nil is a registry with no gate, which
	// runs every call as it stands.
	gate *callGate
}

func newRegistry(c toolsConfig) *registry {
	sh := c.sh
	if sh == nil {
		sh = LocalRunner{Root: c.root}
	}
	hooks := c.hooks
	if hooks == nil {
		hooks = NopHooks{}
	}
	r := &registry{
		root:       c.root,
		fns:        map[string]toolSpec{},
		sh:         sh,
		dm:         c.dm,
		asker:      c.asker,
		hooks:      hooks,
		skills:     c.skills,
		session:    c.session,
		configDir:  c.configDir,
		toolsDir:   c.toolsDir,
		scratch:    ScratchDir(c.stateDir, c.root, c.session),
		runtime:    c.runtime,
		mcpClients: map[string]MCPClient{},
		loaded:     map[string]bool{},
		log:        c.log,
		gate:       c.gate,
	}
	// The scratch directory is made at open, so the model's first probe file
	// lands in a directory that is already there. A state root that refuses
	// the directory leaves a note and no absolute path.
	if r.scratch != "" {
		if err := os.MkdirAll(r.scratch, 0o755); err != nil {
			r.note("scratch: " + err.Error())
			r.scratch = ""
		}
	}
	for _, name := range c.loaded {
		r.loaded[name] = true
	}
	// Registry build is the one place the shipped wrappers are written, and
	// they go to state, never to the operator's config directory.
	if c.toolsDir != "" {
		if err := InstallKit(c.toolsDir); err != nil {
			r.note("kit: " + err.Error())
		}
	}
	if c.mcpNote != "" {
		r.note(c.mcpNote)
	}
	// The MCP surface is either connected now, for a report or a test that
	// reads it immediately, or warmed in the background by an agent, which
	// cannot paint a frame until the handshakes finish otherwise.
	if c.mcp != nil {
		r.mcpDef = c.mcp
		r.mcpCtx, r.mcpCancel = context.WithCancel(context.Background())
		if c.mcpWarm {
			r.mcpDone = make(chan struct{})
		} else {
			r.connectMCP(*c.mcp)
		}
	}
	// The scratch directory is named in the description, so the model knows
	// where a probe file belongs without guessing at an absolute path.
	scratchNote := ""
	pathDesc := "Workspace-relative path."
	if r.scratch != "" {
		scratchNote = " Absolute paths are allowed only under the scratch directory " + r.scratch + "."
		pathDesc = "Workspace-relative path, or an absolute path under the scratch directory."
	}
	r.add("read", "Read a file. Lines are numbered."+scratchNote, object(map[string]any{
		"path":   strProp(pathDesc),
		"offset": intProp("1-based first line."),
		"limit":  intProp("How many lines."),
	}, "path"), r.read)

	r.add("write", "Write a whole file."+scratchNote, object(map[string]any{
		"path":    strProp(pathDesc),
		"content": strProp("Complete content."),
	}, "path", "content"), r.write)

	r.add("edit", "Replace an exact string once. Add context until it is unique.", object(map[string]any{
		"path": strProp("Workspace-relative path."),
		"old":  strProp("Exact text, indentation included."),
		"new":  strProp("Replacement text."),
	}, "path", "old", "new"), r.edit)

	r.add("bash", "Run a shell command. By default it waits and returns the output and exit code, which is the door for any command you need to read. background true starts it in its own pane and returns only the pane id, for work that outlives the turn; close that pane with the dm tool when it is done. A shell's own file writes are not guarded by the read record.", object(map[string]any{
		"command":    strProp("Command, run with /bin/sh."),
		"background": map[string]any{"type": "boolean", "description": "Start it in its own pane and return the pane id at once instead of waiting."},
	}, "command"), r.bash)

	r.addRun()
	r.addToolSearch()

	// The script bridge is one program per session, materialized at the build
	// and started on the first script. A host with no pane has none.
	if bridge, err := NewCodeBridge(c.sh, c.log, c.stateDir); err == nil {
		r.code = bridge
	} else {
		r.note(err.Error())
	}
	if r.code != nil {
		r.code.OnCall(r.scriptCall)
		r.addCode()
	}

	if len(r.skills) > 0 {
		r.addSkillTool()
	}

	// A background command needs a runner that can own a pane. The flag on bash
	// stays declared either way, so a host without one refuses with a sentence
	// rather than hiding the parameter from a model that just read about it.
	if sr, ok := sh.(ShelfRunner); ok {
		r.shelf = sr
	}

	// The dm door reaches every pane, the layout and the box. A host with no
	// door registers nothing, so the model is offered no verb it cannot run.
	if r.dm != nil {
		r.addDM()
		r.addBoxWatch()
	}

	if r.asker != nil {
		r.add("ask", askAbout, askParams(), r.askTool)
	}

	return r
}

func (r *registry) add(name, desc string, params map[string]any, fn toolFn) {
	r.addPoll(name, desc, params, fn, nil)
}

// addPoll registers a builtin and marks it a poll, so the repeat note never
// names its calls. A nil poll is an ordinary tool.
func (r *registry) addPoll(name, desc string, params map[string]any, fn toolFn, poll func(json.RawMessage) bool) {
	r.registerTool(name, toolSpec{
		origin:   "builtin",
		exposure: ExposureDirect,
		poll:     poll,
		decl:     ToolDecl{Type: "function", Function: FuncDecl{Name: name, Description: desc, Parameters: params}},
		run:      fn,
	})
}

// pollAny marks every call of a poll tool.
func pollAny(json.RawMessage) bool { return true }

// isPoll reports whether this call is a question asked again, and so never a
// repeat. An unknown tool and a nil registry are both not a poll: a name the
// registry has never heard of cannot earn the exemption.
func (r *registry) isPoll(name, rawArgs string) bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	spec, ok := r.fns[name]
	r.mu.RUnlock()
	if !ok || spec.poll == nil {
		return false
	}
	return spec.poll(json.RawMessage(rawArgs))
}

// registerTool records one tool on the surface. The build writes it and so does
// the background MCP connect, so every write holds the surface lock.
func (r *registry) registerTool(name string, spec toolSpec) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fns[name] = spec
}

// note appends one line to the registry's notes. The background connect and the
// build both write them, so the append holds the surface lock and a reader never
// sees a half-built slice.
func (r *registry) note(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.notes = append(r.notes, line)
}

// decls is the tool surface the model is offered: a direct tool, and a tool a
// search already declared. A deferred tool waits for a search, a codemode tool
// waits for a script, and a hidden tool waits for nothing.
func (r *registry) decls() []ToolDecl {
	names := r.names()
	out := make([]ToolDecl, 0, len(names))
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, name := range names {
		if r.declaredLocked(name) {
			out = append(out, r.fns[name].decl)
		}
	}
	return out
}

// setSkills swaps in a freshly discovered skill set. /reload calls it, so the
// skill tool serves the same list the prompt advertises: a skill added while
// the session runs is loadable at once, and one that left is refused.
func (r *registry) setSkills(skills map[string]Skill) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.skills = skills
}

// addSkillTool registers the model's door to the skill bodies.
func (r *registry) addSkillTool() {
	r.add("skill", "Load a skill's full instructions by name.", object(map[string]any{
		"name": strProp("Skill name from the skills list."),
	}, "name"), r.loadSkillTool)
}

// exists reports whether the registry has a tool by this name at all, declared
// or not. It is what a trace attribute is allowed to name: a name the registry
// has never heard of is model invention and must not be written anywhere but the
// log.
func (r *registry) exists(name string) bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.fns[name]
	return ok
}

// declared reports whether the model is offered this tool: its exposure is
// direct, or a search loaded it.
func (r *registry) declared(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.declaredLocked(name)
}

// declaredLocked is declared for a caller that already holds the surface lock.
// A read lock can never be taken twice in one goroutine, so the nested call has
// to be this one.
func (r *registry) declaredLocked(name string) bool {
	return r.fns[name].exposure == ExposureDirect || r.loaded[name]
}

func (r *registry) names() []string {
	r.ensureMCP()
	return r.currentNames()
}

// currentNames is the surface registered now, without waiting for a background
// MCP connect. The resume note takes this: a note that waited for every
// handshake would put the whole connect back on the open path, and the note is
// about the tools the run was offered, not the ones still arriving.
func (r *registry) currentNames() []string {
	r.mu.RLock()
	names := make([]string, 0, len(r.fns))
	for name := range r.fns {
		names = append(names, name)
	}
	r.mu.RUnlock()
	sort.Strings(names)
	return names
}

// list is the registry as a view prints it: name, where it came from and how
// far it reaches. A tool a search loaded is listed as direct, because that is
// what it now is.
func (r *registry) list() []Tool {
	names := r.names()
	out := make([]Tool, 0, len(names))
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, name := range names {
		spec := r.fns[name]
		t := Tool{Name: name, Origin: spec.origin, Exposure: string(spec.exposure)}
		if r.loaded[name] {
			t.Exposure = string(ExposureDirect)
		}
		out = append(out, t)
	}
	return out
}

// callTool is the one execution path every door shares: the model's call, a
// script's tools.<name>, and any later door. Hidden is refused here, so no door
// reaches it.
func (r *registry) callTool(ctx context.Context, name string, args json.RawMessage) (string, error) {
	r.ensureMCP()
	r.mu.RLock()
	spec, ok := r.fns[name]
	r.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("no tool named %q", name)
	}
	if spec.exposure == ExposureHidden {
		return "", fmt.Errorf("tool %q is hidden: no door reaches it", name)
	}
	if len(bytes.TrimSpace(args)) == 0 {
		args = json.RawMessage("{}")
	}
	if !json.Valid(args) {
		return "", errors.New("arguments are not valid JSON")
	}
	// The gate sits here, after the cheap refusals and before the tool runs,
	// so every door (the model's call, a script's tools.<name> and an MCP
	// tool) asks the same question about the same bytes.
	if err := r.gate.check(ctx, name, args); err != nil {
		return "", err
	}
	return spec.run(ctx, args), nil
}

// run is callTool with the model's error shape: a result's text, and a refusal
// as a readable "error: ..." the model can act on.
func (r *registry) run(ctx context.Context, name, rawArgs string) string {
	out, err := r.callTool(ctx, name, json.RawMessage(rawArgs))
	if err != nil {
		return "error: " + err.Error()
	}
	return out
}

func (r *registry) read(_ context.Context, raw json.RawMessage) string {
	var a struct {
		Path   string `json:"path"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return "error: " + err.Error()
	}
	path, err := r.resolve(a.Path)
	if err != nil {
		return "error: " + err.Error()
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "error: " + err.Error()
	}
	// The read records what it saw, so a later write or edit can tell whether
	// the file changed under the session.
	r.recordFile(path, b)
	lines := strings.Split(string(b), "\n")
	start := max(a.Offset-1, 0)
	if start > len(lines) {
		start = len(lines)
	}
	end := len(lines)
	if a.Limit > 0 && start+a.Limit < end {
		end = start + a.Limit
	}

	var sb strings.Builder
	for i := start; i < end; i++ {
		fmt.Fprintf(&sb, "%6d\t%s\n", i+1, lines[i])
	}
	if end < len(lines) {
		fmt.Fprintf(&sb, "... %d more lines\n", len(lines)-end)
	}
	return clip(sb.String(), 40*1024)
}

func (r *registry) write(_ context.Context, raw json.RawMessage) string {
	var a struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return "error: " + err.Error()
	}
	path, err := r.resolve(a.Path)
	if err != nil {
		return "error: " + err.Error()
	}
	if err := r.fileGuard(path, a.Path); err != nil {
		return "error: " + err.Error()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "error: " + err.Error()
	}
	if err := os.WriteFile(path, []byte(a.Content), 0o644); err != nil {
		return "error: " + err.Error()
	}
	r.recordFile(path, []byte(a.Content))
	return fmt.Sprintf("wrote %d bytes to %s", len(a.Content), a.Path)
}

func (r *registry) edit(_ context.Context, raw json.RawMessage) string {
	var a struct {
		Path string `json:"path"`
		Old  string `json:"old"`
		New  string `json:"new"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return "error: " + err.Error()
	}
	path, err := r.resolve(a.Path)
	if err != nil {
		return "error: " + err.Error()
	}
	if err := r.fileGuard(path, a.Path); err != nil {
		return "error: " + err.Error()
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "error: " + err.Error()
	}
	body := string(b)
	n := strings.Count(body, a.Old)
	switch {
	case a.Old == "":
		return "error: old is empty"
	case n == 0:
		return "error: that text does not occur in " + a.Path
	case n > 1:
		return fmt.Sprintf("error: that text occurs %d times; add context to make it unique", n)
	}
	next := []byte(strings.Replace(body, a.Old, a.New, 1))
	if err := os.WriteFile(path, next, 0o644); err != nil {
		return "error: " + err.Error()
	}
	r.recordFile(path, next)
	return "edited " + a.Path
}

// fileGuard refuses a write or edit when the file changed since the session
// last recorded its hash. A file the session never read has no record, so the
// guard keeps today's behaviour there.
func (r *registry) fileGuard(path, shown string) error {
	if r.log == nil {
		return nil
	}
	last, ok := r.log.FileHash(path)
	if !ok {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%s changed since the session read it; read it again", shown)
	}
	sum := sha256.Sum256(b)
	if hex.EncodeToString(sum[:]) != last {
		return fmt.Errorf("%s changed since the session read it; read it again", shown)
	}
	return nil
}

// recordFile writes the hash of content for the resolved path. A registry with
// no log records nothing, which is what a listing wants.
func (r *registry) recordFile(path string, content []byte) {
	if r.log == nil {
		return
	}
	sum := sha256.Sum256(content)
	_ = r.log.RecordFile(path, hex.EncodeToString(sum[:]))
}

func (r *registry) bash(ctx context.Context, raw json.RawMessage) string {
	var a struct {
		Command    string `json:"command"`
		Background bool   `json:"background"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return "error: " + err.Error()
	}
	if strings.TrimSpace(a.Command) == "" {
		return "error: command is empty"
	}

	ctx, cancel := context.WithTimeout(ctx, 300*time.Second)
	defer cancel()

	// One door for a command, because a second one was misused for anything a
	// model wanted to run: a background call returns no output, so the model
	// redirected to a file and read it back.
	if a.Background {
		if r.shelf == nil {
			return "error: this host cannot run a background command; run it in the foreground"
		}
		pane, err := r.shelf.Shelf(ctx, a.Command)
		if err != nil {
			return "error: " + err.Error()
		}
		return fmt.Sprintf("started in pane %s (background: no output is returned)", pane)
	}

	out, code, err := r.sh.Exec(ctx, a.Command)
	// The operator's esc killed the command with the turn. The tool result says
	// who stopped it, because a bare "exit: -1" reads to a model as the
	// environment killing its work. A command that completed is reported as it
	// ran: an abort that landed after it finished took nothing from it.
	if err != nil && operatorAborted(ctx, ctx.Err()) {
		out = strings.TrimRight(out, "\n")
		if out != "" {
			out += "\n"
		}
		return clip(out+"the operator aborted this command with the turn\nexit: 1", 32*1024)
	}
	// The status line is appended on every path, clean and failed alike, so a
	// result from this tool always ends with the fact of whether the command
	// completed. The transcript's painter reads that line and nothing else to
	// rank the block's state, so a result that does not end with it would be
	// read by the refusal rule instead, and a command whose own output begins
	// with "error: " would paint as a failure.
	if err != nil {
		// The exec layer's own failure: the command may have printed and died
		// at the door. The status is not zero, because the command did not
		// complete.
		if out == "" {
			return "error: " + err.Error() + "\nexit: 1"
		}
		return clip(out+"\nerror: "+err.Error()+"\nexit: 1", 32*1024)
	}
	out = strings.TrimRight(out, "\n")
	if strings.TrimSpace(out) == "" {
		out = "(no output)"
	}
	out += fmt.Sprintf("\nexit: %d", code)
	return clip(out, 32*1024)
}

func (r *registry) loadSkillTool(_ context.Context, raw json.RawMessage) string {
	var a struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return "error: " + err.Error()
	}
	r.mu.RLock()
	skills := r.skills
	r.mu.RUnlock()
	text, ok := loadSkill(skills, a.Name)
	if !ok {
		if s, known := skills[a.Name]; known && s.Hidden {
			return fmt.Sprintf("error: %q is not available to you; the operator must call it", a.Name)
		}
		return fmt.Sprintf("error: no skill named %q", a.Name)
	}
	return stripANSI(text)
}

// askAbout is the ask tool's description. It names the surface the question
// lands on, because a model that cannot tell how its question is drawn writes
// the choices into the question text instead of the option list.
const askAbout = "Ask the operator a question and block until they answer. The question is drawn on their screen as numbered choices; they pick with a digit, space or enter, type their own answer, or escape to decline. Use it when a decision is theirs and the work cannot proceed without it." +
	"\nPut the decision in question and the choices in options: 2 to 4 of them, each a short label and one line on what it buys. Never write the choices into the question text and never list them in your message, because the box draws every option for the operator to pick." +
	"\nWhen you recommend an option, say so: put it first, add \"(recommended)\" to its label, and say why in its description. A recommendation with no reason earns nothing, and the ask is refused until the reason is there."

// askParams is the ask tool's schema. The option list is an object per choice,
// not a bare string, so a choice can say what it buys, and the count is bounded
// because the box numbers the rows.
func askParams() map[string]any {
	return object(map[string]any{
		"questions": map[string]any{
			"type":        "array",
			"description": "The questions to put to the operator, 1 to 4.",
			"items": object(map[string]any{
				"question": strProp("The decision, in a sentence or two, ending with a question mark. Say the situation; do not list the options here."),
				"header":   strProp("A chip label of 16 cells or fewer, e.g. \"Scope\" or \"Branch\"."),
				"options": map[string]any{
					"type":        "array",
					"description": "The choices, 2 to 4. The operator picks one, or types their own answer.",
					"minItems":    askMinOptions,
					"maxItems":    askMaxOptions,
					"items": object(map[string]any{
						"label":       strProp("The choice, 1 to 5 words. Add \"(recommended)\" when you recommend it, and put that option first."),
						"description": strProp("What the choice means or what it costs, in one line. On a recommended option say why you recommend it."),
					}, "label", "description"),
				},
				"multiSelect": map[string]any{"type": "boolean", "description": "True when several choices may be picked."},
			}, "question", "options"),
		},
		"timeout": intProp("Seconds to wait. Default 300."),
	}, "questions")
}

// askMinOptions is the fewest choices a question carries, and askMaxOptions the
// most. One choice is not a decision, and the box draws one numbered row per
// choice.
const (
	askMinOptions = 2
	askMaxOptions = 4
)

// askArgs is the ask tool's arguments: the questions in the wire shape.
type askArgs struct {
	Questions []Question `json:"questions"`
	Timeout   int        `json:"timeout"`
}

// checkAskOptions refuses a question that the box cannot draw as a decision:
// too few choices to pick between, too many for the numbered rows, a choice
// with no label, or a recommended choice with no reason. The refusal names the
// count so the model can fix the call instead of asking a question the operator
// can only answer by typing. A recommendation with no reason is refused because
// the operator cannot weigh it: a bare "(recommended)" is a push, not advice.
func checkAskOptions(opts []AskOption) error {
	if n := len(opts); n < askMinOptions || n > askMaxOptions {
		return fmt.Errorf("give every question %d to %d options, got %d", askMinOptions, askMaxOptions, n)
	}
	for i, o := range opts {
		if strings.TrimSpace(o.Label) == "" {
			return fmt.Errorf("option %d has no label", i+1)
		}
		if isRecommended(o.Label) && strings.TrimSpace(o.Description) == "" {
			return fmt.Errorf("option %d (%s) is marked recommended but says nothing about why; say why in its description, or drop the mark", i+1, o.Label)
		}
	}
	return nil
}

// isRecommended reports whether a label carries the recommended mark. The match
// ignores case because a model holds capitalisation loosely and a miss here
// would let a bare push through unseen.
func isRecommended(label string) bool {
	return strings.Contains(strings.ToLower(label), "recommended")
}

// askTool puts the model's question to the operator through the Asker. The
// harness owns the attention channels around it; the Asker owns the store.
func (r *registry) askTool(ctx context.Context, raw json.RawMessage) string {
	var a askArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return "error: " + err.Error()
	}
	if len(a.Questions) == 0 {
		return "error: questions is empty"
	}
	for _, q := range a.Questions {
		if strings.TrimSpace(q.Question) == "" {
			return "error: every question needs text"
		}
		if err := checkAskOptions(q.Options); err != nil {
			return "error: " + err.Error()
		}
	}

	timeout := a.Timeout
	if timeout <= 0 {
		timeout = 300
	}
	// The host clamps the wait to its own bound, so ask for no more than it
	// grants.
	timeout = min(timeout, 570)

	// The operator's attention is the point, so say so on both channels.
	r.hooks.Status(StateBlocked, a.Questions[0].Question)
	r.hooks.Post(StateBlocked, a.Questions[0].Question, r.session)
	defer r.hooks.Status(StateWorking, "")

	answer, err := r.asker.Ask(ctx, AskRequest{
		Questions: a.Questions,
		Timeout:   time.Duration(timeout) * time.Second,
		CallID:    callIDFrom(ctx),
	})
	if err != nil {
		return "error: " + strings.TrimSpace(err.Error())
	}
	return answer
}

// resolve anchors a path to the workspace and refuses to leave it. An absolute
// path is allowed only inside the session's scratch directory, because that is
// where a probe file belongs and the checkout must not collect them.
func (r *registry) resolve(p string) (string, error) {
	if p == "" {
		return "", fmt.Errorf("path is empty")
	}
	if filepath.IsAbs(p) {
		if r.inScratch(p) {
			return filepath.Clean(p), nil
		}
		return "", fmt.Errorf("path must be relative to the workspace")
	}
	clean := filepath.Clean(p)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("path %q escapes the workspace", p)
	}
	return filepath.Join(r.root, clean), nil
}

// inScratch reports whether p is the scratch directory or sits under it. A
// sibling whose name merely starts with the scratch name is not under it.
func (r *registry) inScratch(p string) bool {
	if r.scratch == "" {
		return false
	}
	rel, err := filepath.Rel(r.scratch, filepath.Clean(p))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func object(props map[string]any, required ...string) map[string]any {
	if required == nil {
		required = []string{}
	}
	return map[string]any{"type": "object", "properties": props, "required": required}
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func intProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	head := n * 2 / 3
	return s[:head] + fmt.Sprintf("\n... %d bytes clipped ...\n", len(s)-n) + s[len(s)-(n-head):]
}

// stripANSI removes CSI and OSC sequences, so a pane's colours never reach the
// model's context.
func stripANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != 0x1b {
			b.WriteByte(s[i])
			continue
		}
		if i+1 >= len(s) {
			break
		}
		switch s[i+1] {
		case '[': // CSI ... final byte in 0x40-0x7e
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			i = j
		case ']': // OSC ... BEL or ST
			j := i + 2
			for j < len(s) && s[j] != 0x07 {
				if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
					j++
					break
				}
				j++
			}
			i = j
		default:
			i++
		}
	}
	return b.String()
}
