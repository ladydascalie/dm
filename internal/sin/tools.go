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
	decl  ToolDecl
	run   toolFn
}

type registry struct {
	root     string
	fns      map[string]toolSpec
	sh       Runner
	shelf    ShelfRunner
	panes    PaneScreen
	asker    Asker
	hooks    Hooks
	skills   map[string]Skill
	session  string
	toolsDir string
	// scratch is the session's directory outside the workspace, where a probe
	// file belongs. Empty means the session has no state root and no absolute
	// path is allowed.
	scratch string
	// runtime is the interpreter the run tool names. Empty means auto.
	runtime string
	notes   []string
	// mcpClients is one live connection per connected server, keyed by name,
	// and mcpCtx is their lifetime: close cancels it, so the children go.
	mcpClients map[string]MCPClient
	mcpCtx     context.Context
	mcpCancel  context.CancelFunc
	// code is the session's script bridge. Nil when the host owns no pane, so
	// a script has nowhere to live.
	code *CodeBridge
	// mcpFailed names every server that did not connect, so a search can say
	// which server it could not offer.
	mcpFailed []string
	// loaded is every tool a search declared early. A loaded tool is
	// declared like a direct one for the rest of the session.
	loaded map[string]bool
	// log records what a search loaded, so a resumed session declares the
	// same tools. Nil leaves the surface unrecorded, which is what a listing
	// wants.
	log *Session
}

// toolsConfig groups what a registry needs, so the constructor signature does
// not grow with every new primitive.
type toolsConfig struct {
	root    string
	sh      Runner
	asker   Asker
	hooks   Hooks
	skills  map[string]Skill
	session string
	// toolsDir is where the shipped wrappers are materialized. Empty means
	// ship nothing, which is what a test with no state directory wants.
	toolsDir string
	// runtime is the configured interpreter. Empty means auto.
	runtime string
	// mcp is the definition to connect. Nil builds no MCP tools.
	mcp *MCPConfig
	// mcpNote is a refused MCP file, kept so the startup line says why.
	mcpNote string
	// loaded is every tool a searched branch already declared.
	loaded []string
	// log is the session to record a load to. Nil records nothing.
	log *Session
	// stateDir is sin's state root. Its code directory holds the script
	// bridge, so the bridge is regenerable and never a config path.
	stateDir string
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
		asker:      c.asker,
		hooks:      hooks,
		skills:     c.skills,
		session:    c.session,
		toolsDir:   c.toolsDir,
		scratch:    ScratchDir(c.stateDir, c.session),
		runtime:    c.runtime,
		mcpClients: map[string]MCPClient{},
		loaded:     map[string]bool{},
		log:        c.log,
	}
	// The scratch directory is made at open, so the model's first probe file
	// lands in a directory that is already there. A state root that refuses
	// the directory leaves a note and no absolute path.
	if r.scratch != "" {
		if err := os.MkdirAll(r.scratch, 0o755); err != nil {
			r.notes = append(r.notes, "scratch: "+err.Error())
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
			r.notes = append(r.notes, "kit: "+err.Error())
		}
	}
	if c.mcpNote != "" {
		r.notes = append(r.notes, c.mcpNote)
	}
	// The build connects, so the declarations are on the surface before the
	// model's first request.
	if c.mcp != nil {
		r.connectMCP(*c.mcp)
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

	r.add("bash", "Run a shell command in the workspace. A shell's own file writes are not guarded by the read record.", object(map[string]any{
		"command": strProp("Command, run with /bin/sh."),
	}, "command"), r.bash)

	r.addRun()
	r.addToolSearch()

	// The script bridge is one program per session, materialized at the build
	// and started on the first script. A host with no pane has none.
	if bridge, err := NewCodeBridge(c.sh, c.log, c.stateDir); err == nil {
		r.code = bridge
	} else {
		r.notes = append(r.notes, err.Error())
	}
	if r.code != nil {
		r.code.OnCall(r.scriptCall)
		r.addCode()
	}

	if len(r.skills) > 0 {
		r.add("skill", "Load a skill's full instructions by name.", object(map[string]any{
			"name": strProp("Skill name from the skills list."),
		}, "name"), r.loadSkillTool)
	}

	if sr, ok := sh.(ShelfRunner); ok {
		r.shelf = sr
		r.add("shelf", "Start a command in its own shelf run. Returns a pane id.", object(map[string]any{
			"command": strProp("Command, run with /bin/sh -lc."),
		}, "command"), r.shelfTool)
	}

	// A pane the session owns is also a pane the model can look at and wait
	// on. A runner with no pane has neither, so the tool does not exist there.
	if ps, ok := sh.(PaneScreen); ok {
		r.panes = ps
		r.add("pane", "Read a pane's screen, or wait for its command to finish.", object(map[string]any{
			"action": map[string]any{
				"type":        "string",
				"enum":        []string{"read", "wait"},
				"description": "read shows the screen; wait reports the exit code.",
			},
			"target":     strProp("Pane id. Omit for this session's own pane."),
			"lines":      intProp("Rows to show. Default is the visible screen, or 100 for scrollback."),
			"scrollback": map[string]any{"type": "boolean", "description": "Read history above the screen."},
			"timeout":    intProp("Seconds a wait may sit quiet before it times out. Default 60."),
		}, "action"), r.paneTool)
	}

	if r.asker != nil {
		r.add("ask", "Ask the operator a question and wait for the answer. Use it when a decision is theirs.", object(map[string]any{
			"questions": map[string]any{
				"type":        "array",
				"description": "One entry per question.",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"question":    strProp("The question, ending with a question mark."),
						"header":      strProp("Short chip label."),
						"options":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Choices. Empty for free text."},
						"multiSelect": map[string]any{"type": "boolean", "description": "Several options may be picked."},
					},
					"required": []string{"question"},
				},
			},
			"timeout": intProp("Seconds to wait. Default 300."),
		}, "questions"), r.askTool)
	}

	return r
}

func (r *registry) add(name, desc string, params map[string]any, fn toolFn) {
	r.fns[name] = toolSpec{
		origin:   "builtin",
		exposure: ExposureDirect,
		decl:     ToolDecl{Type: "function", Function: FuncDecl{Name: name, Description: desc, Parameters: params}},
		run:      fn,
	}
}

// decls is the tool surface the model is offered: a direct tool, and a tool a
// search already declared. A deferred tool waits for a search, a codemode tool
// waits for a script, and a hidden tool waits for nothing.
func (r *registry) decls() []ToolDecl {
	out := make([]ToolDecl, 0, len(r.fns))
	for _, name := range r.names() {
		if r.declared(name) {
			out = append(out, r.fns[name].decl)
		}
	}
	return out
}

// declared reports whether the model is offered this tool: its exposure is
// direct, or a search loaded it.
func (r *registry) declared(name string) bool {
	return r.fns[name].exposure == ExposureDirect || r.loaded[name]
}

func (r *registry) names() []string {
	names := make([]string, 0, len(r.fns))
	for name := range r.fns {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// list is the registry as a view prints it: name, where it came from and how
// far it reaches. A tool a search loaded is listed as direct, because that is
// what it now is.
func (r *registry) list() []Tool {
	out := make([]Tool, 0, len(r.fns))
	for _, name := range r.names() {
		t := Tool{Name: name, Origin: r.fns[name].origin, Exposure: string(r.fns[name].exposure)}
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
	spec, ok := r.fns[name]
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
		Command string `json:"command"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return "error: " + err.Error()
	}
	if strings.TrimSpace(a.Command) == "" {
		return "error: command is empty"
	}

	ctx, cancel := context.WithTimeout(ctx, 300*time.Second)
	defer cancel()

	out, code, err := r.sh.Exec(ctx, a.Command)
	if err != nil {
		if out == "" {
			return "error: " + err.Error()
		}
		return clip(out+"\nerror: "+err.Error(), 32*1024)
	}
	out = strings.TrimRight(out, "\n")
	if strings.TrimSpace(out) == "" {
		out = "(no output)"
	}
	if code != 0 {
		out += fmt.Sprintf("\nexit: %d", code)
	}
	return clip(out, 32*1024)
}

func (r *registry) loadSkillTool(_ context.Context, raw json.RawMessage) string {
	var a struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return "error: " + err.Error()
	}
	text, ok := loadSkill(r.skills, a.Name)
	if !ok {
		if s, known := r.skills[a.Name]; known && s.Hidden {
			return fmt.Sprintf("error: %q is not available to you; the operator must call it", a.Name)
		}
		return fmt.Sprintf("error: no skill named %q", a.Name)
	}
	return stripANSI(text)
}

// askArgs is the ask tool's arguments: the questions in the wire shape.
type askArgs struct {
	Questions []Question `json:"questions"`
	Timeout   int        `json:"timeout"`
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

func (r *registry) shelfTool(ctx context.Context, raw json.RawMessage) string {
	var a struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return "error: " + err.Error()
	}
	if strings.TrimSpace(a.Command) == "" {
		return "error: command is empty"
	}

	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	pane, err := r.shelf.Shelf(ctx, a.Command)
	if err != nil {
		return "error: " + err.Error()
	}
	return fmt.Sprintf("running in pane %s", pane)
}

// paneTool reads a pane's screen or waits for its command. The wait answers in
// the pane's terms: the exit code and how the wait ended, or that it timed out.
func (r *registry) paneTool(ctx context.Context, raw json.RawMessage) string {
	var a struct {
		Action     string `json:"action"`
		Target     string `json:"target"`
		Lines      int    `json:"lines"`
		Scrollback bool   `json:"scrollback"`
		Timeout    int    `json:"timeout"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return "error: " + err.Error()
	}
	name := a.Target
	if name == "" {
		name = "the session pane"
	}

	switch a.Action {
	case "read":
		readCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		out, err := r.panes.ReadPane(readCtx, a.Target, a.Lines, a.Scrollback)
		if err != nil {
			return "error: " + err.Error()
		}
		out = strings.TrimRight(stripANSI(out), "\n")
		if strings.TrimSpace(out) == "" {
			return "(blank screen)"
		}
		return clip(out, 32*1024)
	case "wait":
		timeout := a.Timeout
		if timeout <= 0 {
			timeout = 60
		}
		wait := time.Duration(timeout) * time.Second
		waitCtx, cancel := context.WithTimeout(ctx, wait+time.Minute)
		defer cancel()
		got, err := r.panes.WaitPane(waitCtx, a.Target, wait)
		if err != nil {
			if waitCtx.Err() != nil {
				return fmt.Sprintf("pane %s: timed out after %s", name, wait)
			}
			return "error: " + err.Error()
		}
		if pane := got.Pane; pane != "" {
			name = pane
		}
		switch {
		case got.TimedOut:
			return fmt.Sprintf("pane %s: timed out after %s", name, wait)
		case got.Observed:
			return fmt.Sprintf("pane %s: exit %d (%s)", name, got.Exit, got.Reason)
		default:
			return fmt.Sprintf("pane %s: exit unknown (%s)", name, got.Reason)
		}
	default:
		return `error: action must be "read" or "wait"`
	}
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
