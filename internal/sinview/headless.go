package sinview

// The headless doors: one section written to a pipe, or one turn streamed to
// it. Nothing here paints a frame, and only the one-shot turn opens the model.

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"dm/internal/sin"
)

// Headless is what a pipe or a script asks for instead of the screen. It is
// sin's own flag set; one run answers one switch.
type Headless struct {
	// OneShot is -p: send one turn, stream the answer, exit.
	OneShot string
	// Prompt is --prompt: print the prompt report.
	Prompt bool
	// Stats is --stats: print the session timetable.
	Stats bool
	// Config is --config: print the settings and every path.
	Config bool
	// Tools is --tools: list the registry.
	Tools bool
	// Skills is --skills: list discovery.
	Skills bool
	// MCP is --mcp: list sin's MCP servers and declared tools.
	MCP bool
	// Routes is --routes: print the host table for the current model.
	Routes bool
	// MCPCall is --mcp-call: one tool call through one server, no model.
	MCPCall *MCPCall
}

// MCPCall is one debug call: the server, the tool and its arguments object.
type MCPCall struct {
	Server string
	Tool   string
	Args   string
}

// Active reports whether a headless switch was set.
func (h Headless) Active() bool {
	return h.OneShot != "" || h.Prompt || h.Stats || h.Config || h.Tools || h.Skills || h.MCP || h.Routes || h.MCPCall != nil
}

// runHeadless answers one headless request. Only -p needs a key: the reports
// print what the config and the filesystem already say, and the timetable reads
// the log without one.
func runHeadless(ctx context.Context, o Options, id string) int {
	// The same one lock the live door takes. Run wraps the stream, and this door
	// is reachable on its own from a test, so it wraps too; serializeErr is
	// idempotent.
	serializeErr(&o)
	cfg, cfgErr := sin.LoadConfig()
	// A refused file answers no switch, not even the one that only prints: a
	// report from a half-built config would be a guess dressed as a setting.
	if refuseConfig(o.ErrOut, cfgErr) {
		return 1
	}
	// The flag sets this run's allowance, so the report names the number the
	// loop would use, never the file's for a run that overrode it.
	if o.Rounds > 0 {
		cfg.Rounds = o.Rounds
	}
	// One exporter for the whole run, built on the first turn and flushed when
	// this door returns. A report door never starts a turn, so it never builds
	// one and the flush is a no-op. A caller that already made the holder keeps
	// it: Run builds one for the live path, and a test builds its own.
	if o.trace == nil {
		o.trace = newTracing(cfg, o.ErrOut)
	}
	// The flush is the door's, whoever built the holder: a caller that already
	// made one still needs it flushed before this function returns. Closing
	// twice is harmless, so the live path's own defer cannot double-flush.
	defer o.trace.close()
	if cfg.State == "" {
		fmt.Fprintf(o.ErrOut, "sin: no session directory: %v\n", cfgErr)
		return 1
	}
	sessions, err := sin.SessionRoot(cfg.State, cfg.Workspace)
	if err != nil {
		fmt.Fprintf(o.ErrOut, "sin: session: %v\n", err)
		return 1
	}
	prompts := sin.LoadPrompts(sin.DefaultPromptPaths(cfg))
	switch {
	case o.Headless.Config:
		sin.ReportConfig(o.Out, cfg)
	case o.Headless.Skills:
		sin.ReportSkills(o.Out, prompts)
	case o.Headless.Prompt:
		sin.ReportPrompt(o.Out, prompts)
	case o.Headless.Tools:
		for _, note := range sin.ReportTools(o.Out, cfg, sin.Options{
			Runner:  reportRunner(cfg),
			Asker:   newAsker(cfg),
			DM:      newDoor(cfg),
			Hooks:   sin.NopHooks{},
			Prompts: &prompts,
		}, id) {
			fmt.Fprintln(o.ErrOut, "sin: tool", note)
		}
	case o.Headless.MCPCall != nil:
		return runMCPCall(ctx, o, *o.Headless.MCPCall)
	case o.Headless.MCP:
		if err := sin.ReportMCP(o.Out); err != nil {
			fmt.Fprintf(o.ErrOut, "sin: %v\n", err)
			return 1
		}
	case o.Headless.Routes:
		return runRoutes(ctx, o, cfg, sessions, id)
	case o.Headless.Stats:
		return runStats(o, cfg, sessions, id)
	default:
		return runOneShot(ctx, o, cfg, sessions, cfgErr, id)
	}
	return 0
}

// routeReader is the router --routes reads with. It is a variable so a test can
// point the fetch at its own server: the shipped one reaches OpenRouter, and a
// test that did so would need the network and a bill.
var routeReader = func(cfg sin.Config) *sin.Router {
	return &sin.Router{Key: cfg.Key, Floor: cfg.RouteFloor}
}

// runRoutes prints the host table for the current model and exits. The table
// carries throughput, so it needs the key: a keyless run fails with one line
// instead of an empty table that reads as a model with no hosts.
func runRoutes(ctx context.Context, o Options, cfg sin.Config, sessions, id string) int {
	if cfg.CustomProvider() {
		fmt.Fprintln(o.ErrOut, "sin: --routes is unavailable with a custom provider in this increment")
		return 1
	}
	if cfg.Key == "" {
		fmt.Fprintln(o.ErrOut, "sin: --routes needs the key: the host table carries throughput and only the key reads it")
		return 1
	}
	// A one-shot or a named session may already hold a decision, so the report
	// names the model it is about rather than guessing.
	if id != "" {
		if log, err := sin.OpenSession(sessions, id); err == nil {
			if last, ok := log.LastRoute(); ok {
				cfg.Model = last.Model
			}
			_ = log.Close()
		}
	}
	table := routeReader(cfg).Route(ctx, cfg.Model)
	table.Render(o.Out)
	if table.Err != nil {
		return 1
	}
	return 0
}

// runMCPCall answers one debug call: the text on stdout, the refusal on stderr
// and a non-zero exit, so a shell test can trust it.
func runMCPCall(ctx context.Context, o Options, call MCPCall) int {
	m, err := sin.LoadMCP()
	if err != nil {
		fmt.Fprintf(o.ErrOut, "sin: %v\n", err)
		return 1
	}
	if err := sin.MCPCall(ctx, o.Out, m, call.Server, call.Tool, call.Args); err != nil {
		fmt.Fprintf(o.ErrOut, "sin: %v\n", err)
		return 1
	}
	return 0
}

// runStats writes the timetable of an existing session. A missing log is
// refused: an empty file made by the report would say nothing. A run that names
// no session has no timetable to print, so the report names the log this
// workspace touched last instead of minting one it never wrote.
func runStats(o Options, cfg sin.Config, sessions, id string) int {
	if id == "" {
		if id = sin.LatestSessionID(sessions); id != "" {
			fmt.Fprintf(o.ErrOut, "sin: no session named, so this is the last one this workspace wrote: %s\n", id)
		}
	}
	path := filepath.Join(sessions, id+".jsonl")
	if _, err := os.Stat(path); err != nil {
		fmt.Fprintf(o.ErrOut, "sin: no session %q at %s; name one with -s\n", id, path)
		return 1
	}
	log, err := sin.OpenSession(sessions, id)
	if err != nil {
		fmt.Fprintf(o.ErrOut, "sin: session: %v\n", err)
		return 1
	}
	defer func() { _ = log.Close() }()
	sin.ReportStats(o.Out, log, id)
	return 0
}

// runOneShot streams one turn to the pipe and exits. stdout carries the answer
// alone; tool traffic goes to stderr, so a script can consume the answer. A run
// that names no session writes a fresh log, so one call never inherits the
// conversation of the call before it.
func runOneShot(ctx context.Context, o Options, cfg sin.Config, sessions string, cfgErr error, id string) int {
	if cfgErr != nil {
		fmt.Fprintf(o.ErrOut, "sin: %v\n", cfgErr)
		return 1
	}
	if id == "" {
		id = sin.FreshSessionID(sessions)
	}
	log, err := sin.OpenSession(sessions, id)
	if err != nil {
		fmt.Fprintf(o.ErrOut, "sin: session: %v\n", err)
		return 1
	}

	// A one-shot mints a pane like the view does, so it sweeps the shelf too.
	// The call is the same one openFor makes and it sits at the same point: the
	// first log this process opened. sweepShelfOnce keeps it to one pass, so a
	// process that somehow reaches both doors still walks the shelf once.
	sweepShelfOnce(cfg, log)
	runner := newRunner(cfg, log)
	// A one-shot runs commands in a pane like the view does, so it releases
	// that pane on the way out: the shelf holds nothing once the pipe ends.
	defer func() {
		if release := releaseFunc(runner); release != nil {
			release()
		}
		_ = log.Close()
	}()
	a := openOneShot(cfg, log, o, runner)
	beginResume(o.ErrOut, a, cfg.Workspace)
	reportToolNotes(o.ErrOut, a)
	// The turn's tool surface holds MCP connections; the pipe ends with them.
	defer a.Close()
	// A one-shot has no pane to carry its status, so the box is the only way a
	// fleet learns it finished. The status frame goes nowhere: the pipe holds
	// the answer.
	hooks := newHooks(io.Discard, nil)
	if err := a.Turn(ctx, o.Headless.OneShot); err != nil {
		fmt.Fprintln(o.ErrOut, err)
		hooks.Post(sin.StateError, "one-shot failed: "+err.Error(), id)
		return 1
	}
	hooks.Post(sin.StateDone, "one-shot finished", id)
	fmt.Fprintln(o.Out)
	return 0
}

// openOneShot builds the loop the pipe reads: the same prompts and tools as the
// view, with the answer written as it arrives and the steps on stderr.
func openOneShot(cfg sin.Config, log *sin.Session, o Options, runner sin.Runner) *sin.Agent {
	prompts := sin.LoadPrompts(sin.DefaultPromptPaths(cfg))
	opt := agentOptions(cfg, o, &prompts)
	opt.Runner = runner
	opt.Hooks = newHooks(io.Discard, nil)
	a := sin.NewAgent(cfg, log, opt)
	a.Stream = func(s string) { fmt.Fprint(o.Out, s) }
	a.Steps = stepPrinter(o.ErrOut)
	return a
}

// stepPrinter draws tool traffic on stderr, so a pipe's stdout holds the answer
// alone. A lifecycle hook's result takes the same door: one clipped line
// carrying the loop's own words, which already name the command and the exit
// code, so a hook that failed reaches a script's stderr.
func stepPrinter(w io.Writer) func(sin.Turn) {
	return func(s sin.Turn) {
		// A hook result goes out under its own mark so a script reading stderr
		// can tell a lifecycle check from a tool result. The text already names
		// the command and the exit code, so one clipped line carries it all.
		if s.Kind == "result" && s.Name == "hook" {
			fmt.Fprintf(w, "⚙ %s\n", clipLine(s.Text, 160))
			return
		}
		switch s.Kind {
		case "tool":
			fmt.Fprintf(w, "▸ %s %s\n", s.Name, clipLine(s.Text, 160))
		case "result":
			fmt.Fprintf(w, "← %s\n", clipLine(s.Text, 160))
		}
	}
}

// reportRunner is the runner a report names: the same choice a live session
// makes, without adopting the shelf pane a session owns.
func reportRunner(cfg sin.Config) sin.Runner {
	if os.Getenv("DM_SESSION") == "" || os.Getenv("DM_PANE") == "" {
		return sin.LocalRunner{Root: cfg.Workspace}
	}
	return &dmRunner{session: os.Getenv("DM_SESSION"), name: "sin-report", root: cfg.Workspace}
}
