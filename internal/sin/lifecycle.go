package sin

// The repository's own lifecycle hooks: commands the operator keeps in the
// workspace and sin runs when a turn reaches a fixed event. They are not
// hooks.go, which is how the harness tells its host what it is doing. A
// lifecycle hook changes what the turn does: a failing one puts its output in
// the model's context and buys one more call.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dm/internal/kdl"
)

// hookFileName is the hook file at the workspace root. It sits in the
// repository the operator works in, so the hooks belong to that repository and
// not to the session.
const hookFileName = ".sin-hooks.kdl"

// hookTurnComplete is the event this sin knows: a turn the model has finished,
// with no tool call, no steer and no follow-up left to deliver.
const hookTurnComplete = "turn.complete"

// hookEvents is every event a hook file may name, in the order a refusal lists
// them.
var hookEvents = []string{hookTurnComplete}

// hookTimeout bounds one hook command. A turn can wait two minutes for a lint
// the operator asked for; it does not wait forever on a command that hung. It
// is a var so a test can shorten the bound it proves without sleeping two
// minutes, the way codeTimeout is.
var hookTimeout = 120 * time.Second

// hookOutputCap is what one hook may put in the log and in the feedback.
const hookOutputCap = 4000

// lifecycleHook is one command the file names for one event.
type lifecycleHook struct {
	Event   string
	Command string
}

// hookPath is the hook file of one workspace. The report row and the turn read
// the same path, so the row cannot name a file the loop never reads.
func hookPath(workspace string) string {
	return filepath.Join(workspace, hookFileName)
}

// loadHooks reads one hook file. An absent file is no hooks and no error: a
// repository that keeps none runs exactly as it did before there were hooks. A
// broken file is refused with its path and its line, the way a broken settings
// file is, so the operator has a place to go and fix.
func loadHooks(path string) ([]lifecycleHook, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	hooks, err := parseHooks(string(b))
	if err != nil {
		return nil, withPath(err, path)
	}
	return hooks, nil
}

// knownHook reports whether the event is one this sin fires. A file naming
// another event is refused rather than accepted and never run: a hook that
// silently never fires is worse than a hook the operator cannot save.
func knownHook(event string) bool {
	for _, e := range hookEvents {
		if e == event {
			return true
		}
	}
	return false
}

// parseHooks reads the hook shape: one node per event, with a block of run
// nodes, each holding one string command. A node name with a dot is an Ident to
// internal/kdl, so turn.complete needs no grammar of its own. Comments and
// blank lines are the scanner's business.
func parseHooks(src string) ([]lifecycleHook, error) {
	var hooks []lifecycleHook
	toks, err := kdl.Scan(src)
	if err != nil {
		return nil, scanRefusal(err)
	}
	// seen holds the events the file already set, so a repeat is named at the
	// line the second one sits on.
	seen := make(map[string]bool, len(hookEvents))
	for i := 0; i < len(toks); {
		t := toks[i]
		if t.Kind == kdl.EOF {
			break
		}
		if t.Kind != kdl.Ident || !t.Bol {
			return nil, refusal(t.Line, "expected a hook name, got %q", t.Value)
		}
		if !knownHook(t.Value) {
			return nil, refusal(t.Line, "unknown hook %q: this sin knows %s", t.Value, strings.Join(hookEvents, " "))
		}
		if seen[t.Value] {
			return nil, refusal(t.Line, "%s is set twice", t.Value)
		}
		seen[t.Value] = true
		// A hook is a block of commands. A node with no block asks for nothing,
		// so refusing it names the shape the operator wanted instead of reading
		// as a hook that runs nothing.
		if i+1 >= len(toks) || toks[i+1].Kind != kdl.LBrace {
			return nil, refusal(t.Line, "%s wants a block of run commands", t.Value)
		}
		runs := &hookRuns{event: t.Value, openLine: t.Line, toks: toks, i: i + 2}
		next, err := parseRuns(runs)
		if err != nil {
			return nil, err
		}
		hooks = append(hooks, runs.hooks...)
		i = next
	}
	return hooks, nil
}

// hookRuns is the parse state of one hook block: the event it belongs to, the
// line the block opened on, the token stream, where the cursor sits, and the
// commands read so far. A struct because the five travel together and a five
// argument call is what AGENTS.md asks to group.
type hookRuns struct {
	event    string
	openLine int
	toks     []kdl.Token
	i        int
	hooks    []lifecycleHook
}

// parseRuns reads the children of one hook block: each child is a run node with
// one string value, and run repeats in file order. openLine is the line the
// block opened on, which is where an unclosed block is named: the end of the
// file is no place to send an operator. The return value is the index of the
// token after the closing brace.
func parseRuns(state *hookRuns) (int, error) {
	toks, event, openLine := state.toks, state.event, state.openLine
	i := state.i
	for i < len(toks) {
		t := toks[i]
		if t.Kind == kdl.EOF {
			return i, refusal(openLine, "%s block is not closed", event)
		}
		if t.Kind == kdl.RBrace {
			return i + 1, nil
		}
		if t.Kind != kdl.Ident {
			return i, refusal(t.Line, "expected run, got %q", t.Value)
		}
		if t.Value != "run" {
			return i, refusal(t.Line, "%s takes run, got %q", event, t.Value)
		}
		line := t.Line
		i++
		// One value, on this line or the next: an operator writes a long
		// command on its own line and sin reads it either way. Every refusal
		// names the line the operator wrote run on, because that is the entry
		// to go and fix.
		if i >= len(toks) || toks[i].Kind == kdl.EOF {
			return i - 1, refusal(line, "run wants one non-empty command string")
		}
		v := toks[i]
		if v.Kind != kdl.String || v.Value == "" {
			return i - 1, refusal(line, "run wants one non-empty command string")
		}
		i++
		// A second value on the same line is a run with two commands, and the
		// shape says one string each. The brace that closes the block is not a
		// second value.
		if i < len(toks) && !toks[i].Bol && toks[i].Kind != kdl.RBrace && toks[i].Kind != kdl.EOF {
			return i - 1, refusal(line, "run wants one non-empty command string")
		}
		state.hooks = append(state.hooks, lifecycleHook{Event: event, Command: v.Value})
	}
	return i, refusal(openLine, "%s block is not closed", event)
}

// hookOutput keeps a hook's output within the cap and says in the text when it
// was cut, so neither the log nor the model takes a clipped output for a whole
// one. The note is counted inside the cap, so the promise is the cap itself.
func hookOutput(s string) string {
	if len(s) <= hookOutputCap {
		return s
	}
	note := fmt.Sprintf("\n... %d bytes clipped ...\n", len(s)-hookOutputCap)
	keep := hookOutputCap - len(note)
	head := keep / 2
	return s[:head] + note + s[len(s)-(keep-head):]
}

// hookFeedback is the user line a failing hook puts in the model's context. It
// names the event, the command and the exit code first, so the model knows what
// failed before it reads a line of output, and it says plainly that the turn
// gets one more call to fix it.
func hookFeedback(event, cmd string, code int, out string) string {
	body := strings.TrimRight(out, "\n")
	if strings.TrimSpace(body) == "" {
		body = "(no output)"
	}
	return fmt.Sprintf("The repository hook %s failed: %q exited with code %d.\nFix the failure, then finish the turn.\n\noutput:\n%s",
		event, cmd, code, body)
}

// runHooks runs the turn.complete hooks and records what each command did. It
// runs one command at a time, in file order, through the same runner the bash
// tool uses, so the cwd and the host follow the session.
//
// allowFeedback is true on the turn's first pass. A failing hook then appends
// one user line and asks for one more model call, and the list stops at that
// failure: the feedback names one command, and the pass after the fix starts
// from the top. A later pass runs the hooks again with allowFeedback false, so
// a hook that fails again writes its record and its step and the turn ends.
//
// more is true when a hook failed and its feedback asked for another call.
func (a *Agent) runHooks(ctx context.Context, allowFeedback bool) (more bool, err error) {
	hooks, err := loadHooks(hookPath(a.workspace))
	if err != nil {
		return false, err
	}
	for _, h := range hooks {
		if h.Event != hookTurnComplete {
			continue
		}
		// The operator sees which hook is holding the turn, because a lint can
		// take a minute and a quiet screen reads as a hang.
		a.hooks.Status(StateWorking, "hook: "+firstLine(h.Command))
		// The timeout derives from the turn's context, so an esc while a hook
		// runs still reaches it.
		hctx, cancel := context.WithTimeout(ctx, hookTimeout)
		out, code, herr := a.tools.sh.Exec(hctx, h.Command)
		// An esc while a hook runs is the operator's stop, not the hook's
		// failure, so it goes up for the turn to honour. The turn's own cause
		// is what says an operator stopped it, so a hook that timed out on its
		// own bound is never mistaken for one.
		if errors.Is(context.Cause(ctx), ErrOperatorAbort) {
			cancel()
			return false, context.Cause(ctx)
		}
		// A hook that outlived its own timeout is the hook's failure: the turn
		// is fine and the command is not. The runner hands back the deadline,
		// so the message names the bound the operator set rather than a bare
		// "context deadline exceeded".
		if errors.Is(herr, context.DeadlineExceeded) && ctx.Err() == nil {
			herr = fmt.Errorf("hook timed out after %s", hookTimeout)
		}
		cancel()
		if herr != nil {
			// Anything else is the hook failing to run. The text says what went
			// wrong, because the runner reports -1 for a command that produced
			// no exit code, and "exit -1" explains nothing.
			if out != "" && !strings.HasSuffix(out, "\n") {
				out += "\n"
			}
			out += "error: " + herr.Error()
			if code <= 0 {
				code = 1
			}
		}
		out = hookOutput(out)
		// The log first: the view renders from it, so the record must be there
		// before the step tells it to redraw, exactly as a tool result is.
		if err := a.log.write(Record{Kind: "hook", Note: h.Command, Body: out}); err != nil {
			return false, err
		}
		if code == 0 {
			a.report(Turn{Kind: "result", Name: "hook", Text: fmt.Sprintf("%s: %s", h.Event, h.Command)})
			continue
		}
		a.report(Turn{Kind: "result", Name: "hook", Text: fmt.Sprintf("%s failed (exit %d): %s", h.Event, code, h.Command)})
		if !allowFeedback {
			// The one feedback round is spent, so the failure is the turn's
			// last word: the record and the step above carry it, and the model
			// is never told a second time.
			return false, nil
		}
		if err := a.log.appendInput(Message{Role: "user", Content: hookFeedback(h.Event, h.Command, code, out)}, ""); err != nil {
			return false, err
		}
		a.report(Turn{Kind: "user", Name: "hook"})
		return true, nil
	}
	return false, nil
}
