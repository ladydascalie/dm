package sin

// The dm door: one builtin tool over dm's pane, layout and box verbs. The
// harness composes argv and knows no client, socket or session; the host
// implements the door over dm's command line, which is the stable contract.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// DM runs one dm argv and returns the reply. The implementation owns the
// session flag and the working directory, so the harness names neither: it
// hands over argv and reads text back.
//
// A pane action with no target sends an empty argument where the pane id
// belongs. The door fills that slot with the session's own pane, because the
// pane's name lives in the host and nowhere in the harness.
type DM interface {
	Run(ctx context.Context, args ...string) (string, error)
}

// dmVerbs is the one action enum. A verb the enum lacks is a bash call, and the
// tool's description says so.
var dmVerbs = []string{
	"pane-read", "pane-write", "pane-status", "pane-list", "pane-wait", "pane-close",
	"split", "focus", "box-post", "box-list", "box-wait",
}

// dmWaitSeconds is how long a wait sits quiet before it ends. It is also the
// cap: a turn must not park for an hour on one wait.
const (
	dmWaitDefaultSeconds = 60
	dmWaitCapSeconds     = 900
)

// dmToolArgs is the tool's arguments, one field per flag dm carries.
type dmToolArgs struct {
	Action     string   `json:"action"`
	Target     string   `json:"target"`
	Msg        string   `json:"msg"`
	Body       string   `json:"body"`
	Enter      bool     `json:"enter"`
	Lines      int      `json:"lines"`
	Scrollback int      `json:"scrollback"`
	Timeout    int      `json:"timeout"`
	Dir        string   `json:"dir"`
	Argv       []string `json:"argv"`
	Key        string   `json:"key"`
	Prefix     string   `json:"prefix"`
	State      string   `json:"state"`
	Seq        *int     `json:"seq"`
	Limit      int      `json:"limit"`
}

// addDM registers the dm tool. A host with no door registers nothing: a tool
// that cannot reach dm is worse than an absent one.
func (r *registry) addDM() {
	r.addPoll("dm", "dm panes: pane-read, pane-write, pane-status, pane-list, pane-wait, pane-close, split, focus. dm box: box-post, box-list, box-wait. Prefer this over the dm CLI; another verb, run dm llms.", object(map[string]any{
		"action": map[string]any{
			"type":        "string",
			"enum":        dmVerbs,
			"description": "The dm verb to run.",
		},
		"target":     strProp("Pane id. Omit for this session's own pane; pane-status with no target reports every pane."),
		"msg":        strProp("Text a write types, or a box entry's line."),
		"body":       strProp("A box entry's long body."),
		"enter":      map[string]any{"type": "boolean", "description": "Press enter after the write."},
		"lines":      intProp("Screen rows a read shows."),
		"scrollback": intProp("History rows above the screen a read shows."),
		"timeout":    intProp("Seconds a wait sits quiet. Default 60, at most 900."),
		"dir":        strProp("Split direction: left, right, up or down."),
		"argv":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "A split pane's program, one word per entry."},
		"key":        strProp("Box key a post lands on."),
		"prefix":     strProp("Box key prefix to list or wait on."),
		"state":      strProp("Box state: note, working, blocked, done or error."),
		"seq":        intProp("Box cursor: entries after this sequence number."),
		"limit":      intProp("Rows to list. 0 or less is the whole box."),
	}, "action"), r.dmTool, dmPolls)
}

// dmPolls marks the dm actions that ask a question rather than change
// anything. A pane read, a status or a wait repeated is a model looking again,
// which is what those verbs are for; the same pane-close twice is a loop worth
// naming. An action this does not list, and an argument object that does not
// parse, are both not polls.
func dmPolls(raw json.RawMessage) bool {
	var a dmToolArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return false
	}
	switch a.Action {
	case "pane-read", "pane-status", "pane-list", "pane-wait", "box-list", "box-wait":
		return true
	}
	return false
}

// dmTool runs one action's argv through the door. A refusal carries the name of
// the field or the whole enum, and a door failure comes back as the result's
// text, never as a panic.
func (r *registry) dmTool(ctx context.Context, raw json.RawMessage) string {
	var a dmToolArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return "error: " + err.Error()
	}
	argv, err := a.argv()
	if err != nil {
		return "error: " + err.Error()
	}
	out, err := r.dm.Run(ctx, argv...)
	// A wait's own exit code mirrors the waited command's, so dm reports a
	// command that ended badly as a failed call. The JSON object is the
	// answer, and it is read whatever the exit code said.
	if a.Action == "pane-wait" {
		return paneWait(a.Target, out, err)
	}
	if err != nil {
		return "error: " + strings.TrimSpace(err.Error())
	}
	out = strings.TrimRight(out, "\n")
	if strings.TrimSpace(out) == "" {
		out = "(no output)"
	}
	return clip(out, 32*1024)
}

// argv is the action's dm argv. Every action maps to arguments and never to a
// shell string, so a pane id and a text body cannot be spliced into a command.
func (a dmToolArgs) argv() ([]string, error) {
	switch a.Action {
	case "pane-read":
		// dm honours both flags at once: the scrollback picks the rows, the
		// lines trims them to the last N. A caller asking for 20 rows of
		// history gets 20, not the whole 200.
		argv := []string{"read", a.Target}
		if a.Scrollback > 0 {
			argv = append(argv, "--scrollback", strconv.Itoa(a.Scrollback))
		}
		if a.Lines > 0 {
			argv = append(argv, "--lines", strconv.Itoa(a.Lines))
		}
		return argv, nil
	case "pane-write":
		if strings.TrimSpace(a.Msg) == "" {
			return nil, errors.New("msg is required for pane-write")
		}
		argv := []string{"write-to", a.Target, "--msg", a.Msg}
		if a.Enter {
			argv = append(argv, "--enter")
		}
		return argv, nil
	case "pane-status":
		argv := []string{"status"}
		if a.Target != "" {
			argv = append(argv, a.Target)
		}
		return argv, nil
	case "pane-list":
		return []string{"list", "--json"}, nil
	case "pane-wait":
		return []string{"wait", a.Target, "--timeout", a.wait().String(), "--json"}, nil
	case "split":
		if a.Dir == "" {
			return nil, errors.New("dir is required for split: left, right, up or down")
		}
		argv := []string{"split", a.Target, "--dir", a.Dir}
		for _, word := range a.Argv {
			argv = append(argv, "--argv", word)
		}
		return append(argv, "--json"), nil
	case "pane-close":
		// A pane is a runtime, and a runtime is disposable. The session's own
		// pane is not: a close with no target would kill the harness asking.
		if strings.TrimSpace(a.Target) == "" {
			return nil, errors.New("target is required for pane-close")
		}
		body, err := json.Marshal(map[string]string{"action": "close-pane", "target": a.Target})
		if err != nil {
			return nil, err
		}
		return []string{"exec", string(body)}, nil
	case "focus":
		return []string{"focus", a.Target}, nil
	case "box-post":
		if a.Key == "" {
			return nil, errors.New("key is required for box-post")
		}
		if a.State == "" {
			return nil, errors.New("state is required for box-post: note, working, blocked, done or error")
		}
		if strings.TrimSpace(a.Msg) == "" {
			return nil, errors.New("msg is required for box-post")
		}
		argv := []string{"msg", "post", "--key", a.Key, "--state", a.State, "--msg", a.Msg}
		if a.Body != "" {
			argv = append(argv, "--body", a.Body)
		}
		return argv, nil
	case "box-list":
		argv := []string{"msg", "list"}
		if a.Prefix != "" {
			argv = append(argv, "--prefix", a.Prefix)
		}
		if a.Seq != nil {
			argv = append(argv, "--after", strconv.Itoa(*a.Seq))
		}
		if a.Limit > 0 {
			argv = append(argv, "--limit", strconv.Itoa(a.Limit))
		}
		return append(argv, "--json"), nil
	case "box-wait":
		argv := []string{"msg", "wait"}
		if a.Prefix != "" {
			argv = append(argv, "--prefix", a.Prefix)
		}
		if a.State != "" {
			argv = append(argv, "--state", a.State)
		}
		if a.Seq != nil {
			argv = append(argv, "--after", strconv.Itoa(*a.Seq))
		}
		return append(argv, "--timeout", a.wait().String(), "--json"), nil
	case "":
		return nil, fmt.Errorf("action is required: one of %s", strings.Join(dmVerbs, ", "))
	default:
		return nil, fmt.Errorf("action %q is not one of %s", a.Action, strings.Join(dmVerbs, ", "))
	}
}

// wait is the quiet-idle timeout a wait runs with, clamped so one call cannot
// park the turn for longer than the cap.
func (a dmToolArgs) wait() time.Duration {
	n := a.Timeout
	if n <= 0 {
		n = dmWaitDefaultSeconds
	}
	return time.Duration(min(n, dmWaitCapSeconds)) * time.Second
}

// waitReply is dm's one JSON object for a wait: how the wait ended, and the
// command's exit code when the pane could observe one.
type waitReply struct {
	Exit     *int   `json:"exit"`
	Reason   string `json:"reason"`
	TimedOut bool   `json:"timed_out"`
}

// paneWait is the pane-wait action's answer. dm prints one JSON object on
// stdout while the pane's own stream goes to stderr, and the door returns both
// fused, so the object is the last line that carries a reason. A wait outcome
// is a result: a timeout says the pane sat quiet, and a command's exit code is
// the command's business. Only a reply with no object is a failure.
func paneWait(target, out string, err error) string {
	subject := "pane " + target
	if target == "" {
		subject = "the session pane"
	}
	rep, ok := lastWaitReply(out)
	if !ok {
		if err != nil {
			return "error: " + strings.TrimSpace(err.Error())
		}
		return "error: dm wait returned no reply"
	}
	switch {
	case rep.TimedOut:
		return subject + ": timeout"
	case rep.Exit != nil:
		return fmt.Sprintf("%s: exit %d (%s)", subject, *rep.Exit, orDash(rep.Reason))
	default:
		return fmt.Sprintf("%s: exit unknown (%s)", subject, orDash(rep.Reason))
	}
}

// lastWaitReply reads the wait object out of the door's reply: the last line
// that is a JSON object carrying a reason. dm writes it after the stream, so
// the search runs from the end.
func lastWaitReply(out string) (waitReply, bool) {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var probe map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &probe); err != nil {
			continue
		}
		if _, ok := probe["reason"]; !ok {
			continue
		}
		var rep waitReply
		if err := json.Unmarshal([]byte(line), &rep); err != nil {
			continue
		}
		return rep, true
	}
	return waitReply{}, false
}
