package sin

// The headless reports: the doors a pipe or a script uses instead of the screen.
// Each one writes a section and returns. None of them calls the model, and none
// of them needs a key.

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ReportConfig writes the resolved settings and every path sin reads, each
// marked present or absent. The key's source is named when there is one, so
// "present" never hides where the value came from.
func ReportConfig(w io.Writer, cfg Config) {
	fmt.Fprintf(w, "model    %s\n", cfg.Model)
	if cfg.CustomProvider() {
		fmt.Fprintf(w, "provider %s\n", cfg.ProviderURL)
		fmt.Fprintf(w, "%-8s unavailable with a custom provider\n", "route")
	} else if cfg.RouteFloor > 0 {
		fmt.Fprintf(w, "%-8s %s ctx\n", "route", RouteFloorLabel(cfg.RouteFloor))
	} else {
		fmt.Fprintf(w, "%-8s off\n", "route")
	}
	windowRow(w, cfg)
	// The cap is off unless the file or the environment sets one, so the
	// ordinary row says off.
	if cfg.TurnLimit > 0 {
		fmt.Fprintf(w, "turn cap %d tok\n", cfg.TurnLimit)
	} else {
		fmt.Fprintf(w, "turn cap off\n")
	}
	// The allowance is the other half of a turn's limit: the gate asks when the
	// cap or the round count is reached. Zero is no cap, and that is the
	// default, so the row says off rather than borrowing a number nothing set.
	if cfg.Rounds > 0 {
		fmt.Fprintf(w, "%-8s %d rounds\n", "rounds", cfg.Rounds)
	} else {
		fmt.Fprintf(w, "%-8s off\n", "rounds")
	}
	// The hide list is a setting, not a discovery result: it says which skills
	// the prompt leaves out before discovery even runs.
	if len(cfg.SkillsHide) > 0 {
		fmt.Fprintf(w, "%-8s %s\n", "hide", strings.Join(cfg.SkillsHide, " "))
	}
	// The runtime sits beside the settings it changes. The resolver is the one
	// the run tool calls, so this row cannot disagree with the door.
	runtimeRow(w, cfg.Runtime)
	gateRow(w, cfg)
	fmt.Fprintf(w, "dir      %s\n", cfg.Dir)
	presence(w, "config", filepath.Join(cfg.Dir, configName))
	presence(w, "prompt", filepath.Join(cfg.Dir, promptName))
	// The embedded and fold prompts are compiled in, so they are present in
	// every build and have no path of their own to stat.
	carried(w, "embedded", "prompts/system.md")
	carried(w, "fold", "prompts/fold.md")
	// The catalog is where the window comes from, so a row that reads unknown
	// is explained by the row beneath it being absent. A custom provider has its
	// own catalog file keyed by its URL.
	presence(w, "catalog", CatalogPath(cfg.ProviderURL))
	presence(w, "key", filepath.Join(cfg.Dir, keyName))
	if cfg.KeyFrom != "" {
		fmt.Fprintf(w, "%-8s %s\n", "key from", cfg.KeyFrom)
	}
	if cfg.ProviderKeyFrom != "" {
		fmt.Fprintf(w, "%-8s %s\n", "provider key from", cfg.ProviderKeyFrom)
	}
	presence(w, "agents", filepath.Join(homeDir(), ".agents", "AGENTS.md"))
	// The repository's own lifecycle hooks, named after the workspace the turn
	// stands in, because the hooks belong to that repository and not the
	// session.
	presence(w, "hooks", hookPath(cfg.Workspace))
	// Two tool homes, named apart: the operator's own directory, which sin
	// only ever reads, and the shipped set dm materializes into state. The
	// shipped row stays absent until a registry build installs the kit.
	presence(w, "tools", filepath.Join(cfg.Dir, toolsName))
	presence(w, "shipped", filepath.Join(cfg.State, "tools"))
	presence(w, "state", cfg.State)
	// The scratch root is where a session's probe files live. A config verb
	// resolves no session, so the row names the root, not one session's
	// directory under it.
	if root := ScratchRoot(cfg.State); root != "" {
		presence(w, "scratch", root)
	}
}

// gateRow names the tool gate: off, on with the repository it is keyed by and
// how many calls it allows, or refused with the reason the store would not
// read. A refused store leaves the gate asking for every call, so the row says
// refused rather than off.
func gateRow(w io.Writer, cfg Config) {
	switch {
	case cfg.GateNote != "":
		fmt.Fprintf(w, "%-8s refused: %s\n", "gate", cfg.GateNote)
	case cfg.GateOn:
		fmt.Fprintf(w, "%-8s on %s, %d allowed\n", "gate", cfg.GateRepo, cfg.GateEntries)
	default:
		fmt.Fprintf(w, "%-8s off\n", "gate")
	}
}

// windowRow names the context window the meter measures against. Nothing folds
// on it: it is the size the header warns about, so a session that reads unknown
// has no warning to give.
func windowRow(w io.Writer, cfg Config) {
	if cfg.Window <= 0 {
		fmt.Fprintf(w, "window   unknown: the catalog names no size\n")
		return
	}
	fmt.Fprintf(w, "window   %d tok (%s)\n", cfg.Window, ContextSize(cfg.Window))
}

// runtimeRow names the interpreter a run call would use and where it lives. An
// auto pick is marked as one, so a probe's surprise reads as a surprise; a
// configured name prints bare. Nothing resolved prints none.
func runtimeRow(w io.Writer, configured string) {
	source := ""
	if configured == "" || configured == RuntimeAuto {
		source = "auto: "
	}
	name, path, err := runtimeDefault(configured)
	if err != nil {
		if source == "" {
			source = configured + ": "
		}
		fmt.Fprintf(w, "%-8s %snone\n", "runtime", source)
		return
	}
	fmt.Fprintf(w, "%-8s %s%s (%s)\n", "runtime", source, name, path)
}

// presence names one path and whether it is on disk.
func presence(w io.Writer, label, path string) {
	state := "absent"
	if fileExists(path) {
		state = "present"
	}
	fmt.Fprintf(w, "%-8s %-40s %s\n", label, path, state)
}

// carried marks a path the binary carries: it is present in every build.
func carried(w io.Writer, label, path string) {
	fmt.Fprintf(w, "%-8s %-40s %s\n", label, path, "present")
}

// ReportPrompt writes what one call would send: the preamble, the context
// files, the skill advertisement and the total, then the two prompts in full.
func ReportPrompt(w io.Writer, p Prompts) {
	fmt.Fprintf(w, "preamble  %s  %d chars\n", p.Source, len(p.Base))
	fmt.Fprintf(w, "cwd       %s\n", p.Cwd)
	for _, f := range p.Context {
		fmt.Fprintf(w, "context   %s  %d chars\n", f.Path, len(f.Body))
	}
	fmt.Fprintf(w, "skills    %d advertised  %d chars\n", advertised(p.Skills), len(skillsPrompt(p.Skills)))
	fmt.Fprintf(w, "total     %d chars  ~%d tok\n\n", len(p.System), len(p.System)/4)
	fmt.Fprintln(w, p.System)
	fmt.Fprintf(w, "\n--- fold  prompts/fold.md  %d chars ---\n%s\n", len(p.Fold), p.Fold)
}

// advertised counts the skills the model is told about: a hidden or unlisted
// skill is in the set, but never in the advertisement.
func advertised(skills []Skill) int {
	n := 0
	for _, s := range skills {
		if !s.Hidden && !s.Unlisted {
			n++
		}
	}
	return n
}

// ReportSkills writes every discovered skill, with the description length that
// is paid on every call and the file it was read from.
func ReportSkills(w io.Writer, p Prompts) {
	for _, s := range p.Skills {
		state := "advertised"
		switch {
		case s.Hidden:
			state = "hidden"
		case s.Unlisted:
			state = "unlisted"
		}
		fmt.Fprintf(w, "%-11s %-22s %5d chars  %s\n", state, s.Name, len(s.Description), s.Path)
	}
}

// ReportTools writes every registered tool, its exposure and where it came
// from. The registry is built exactly as a live one is, so what it lists is
// what a turn could reach, and an undeclared tool is visible beside a declared
// one. A tool that failed to describe itself comes back as a note for the
// caller to report; it is not a failure of the listing.
func ReportTools(w io.Writer, cfg Config, o Options, session string) []string {
	prompts := LoadPrompts(DefaultPromptPaths(cfg))
	if o.Prompts != nil {
		prompts = *o.Prompts
	}
	runner := o.Runner
	if runner == nil {
		runner = LocalRunner{Root: cfg.Workspace}
	}
	hooks := o.Hooks
	if hooks == nil {
		hooks = NopHooks{}
	}
	// The same toolsDir a live agent passes, so the build installs the shipped
	// wrappers before discovery runs. State is regenerable; a config with no
	// state directory ships nothing.
	toolsDir := ""
	if cfg.State != "" {
		toolsDir = filepath.Join(cfg.State, "tools")
	}
	mcp, mcpNote := mcpForBuild(o.MCP)
	r := newRegistry(toolsConfig{
		root:      cfg.Workspace,
		sh:        runner,
		dm:        o.DM,
		asker:     o.Asker,
		hooks:     hooks,
		skills:    prompts.SkillMap(),
		session:   session,
		configDir: cfg.Dir,
		toolsDir:  toolsDir,
		mcp:       mcp,
		mcpNote:   mcpNote,
		stateDir:  cfg.State,
		// The same runtime a live agent passes, so the run tool described by
		// the listing names the default the config row names.
		runtime: cfg.Runtime,
	})
	// The listing connected the selected servers, so it closes them before it
	// returns: a report must leave no server process running.
	defer r.closeMCP()
	env := o.Env
	if env == nil {
		env = os.Getenv
	}
	notes := r.discover(env)
	// A build with no door registers no dm tool, and the listing says so by
	// name: an operator reading it learns the verbs are absent, not missing.
	if o.DM == nil {
		fmt.Fprintln(w, "note: dm has no door, so no dm tool is registered")
	}
	for _, t := range r.list() {
		fmt.Fprintf(w, "%-34s %-9s %s\n", t.Name, t.Exposure, t.Origin)
	}
	return notes
}

// ReportStats writes one session's timetable. It reads the log alone, so a
// session can be reported while a turn is still appending to it.
func ReportStats(w io.Writer, log *Session, id string) {
	BuildStats(log.Transcript()).Render(w, id)
}
