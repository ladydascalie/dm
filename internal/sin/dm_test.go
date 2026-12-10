package sin

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// fakeDoor is a DM with no dm binary: it records every argv and answers with
// the test's reply or failure.
type fakeDoor struct {
	reply string
	err   error
	calls [][]string
}

func (f *fakeDoor) Run(_ context.Context, args ...string) (string, error) {
	f.calls = append(f.calls, args)
	return f.reply, f.err
}

// dmRegistry is a registry whose door is the test's.
func dmRegistry(t *testing.T, door DM) *registry {
	t.Helper()
	root := t.TempDir()
	return newRegistry(toolsConfig{root: root, sh: LocalRunner{Root: root}, dm: door, session: "test"})
}

// dmCall runs one dm tool call and returns the result and the door's calls.
func dmCall(t *testing.T, door *fakeDoor, args string) (string, [][]string) {
	t.Helper()
	r := dmRegistry(t, door)
	return r.run(context.Background(), "dm", args), door.calls
}

// TestDMToolArgv pins every action's exact argv. The --json flag appears only
// where dm's own verb carries it: list, split, msg list and msg wait.
func TestDMToolArgv(t *testing.T) {
	seq := 7
	tests := []struct {
		name string
		args dmToolArgs
		want []string
		// reply is the door's answer; empty is "ok". A wait reads its answer
		// as JSON, so those rows carry the object.
		reply string
		// result is what the tool returns; empty is the reply unchanged.
		result string
	}{
		{
			name: "pane-read shows the screen",
			args: dmToolArgs{Action: "pane-read", Target: "w2", Lines: 20},
			want: []string{"read", "w2", "--lines", "20"},
		},
		{
			name: "pane-read shows history and trims it",
			args: dmToolArgs{Action: "pane-read", Target: "w2", Scrollback: 200, Lines: 20},
			want: []string{"read", "w2", "--scrollback", "200", "--lines", "20"},
		},
		{
			name: "pane-read with no target leaves the slot for the door",
			args: dmToolArgs{Action: "pane-read"},
			want: []string{"read", ""},
		},
		{
			name: "pane-write types and enters",
			args: dmToolArgs{Action: "pane-write", Target: "w2", Msg: "go test ./...", Enter: true},
			want: []string{"write-to", "w2", "--msg", "go test ./...", "--enter"},
		},
		{
			name: "pane-write without enter",
			args: dmToolArgs{Action: "pane-write", Target: "w2", Msg: "y"},
			want: []string{"write-to", "w2", "--msg", "y"},
		},
		{
			name: "pane-status names one pane",
			args: dmToolArgs{Action: "pane-status", Target: "w2"},
			want: []string{"status", "w2"},
		},
		{
			name: "pane-status with no target reports every pane",
			args: dmToolArgs{Action: "pane-status"},
			want: []string{"status"},
		},
		{
			name: "pane-list is JSON",
			args: dmToolArgs{Action: "pane-list"},
			want: []string{"list", "--json"},
		},
		{
			name:   "pane-wait defaults its timeout and asks for JSON",
			args:   dmToolArgs{Action: "pane-wait", Target: "w2"},
			want:   []string{"wait", "w2", "--timeout", "1m0s", "--json"},
			reply:  `{"exit":0,"reason":"mark","timed_out":false}`,
			result: "pane w2: exit 0 (mark)",
		},
		{
			name:   "pane-wait carries the timeout and clamps it",
			args:   dmToolArgs{Action: "pane-wait", Target: "w2", Timeout: 5000},
			want:   []string{"wait", "w2", "--timeout", "15m0s", "--json"},
			reply:  `{"exit":0,"reason":"mark","timed_out":false}`,
			result: "pane w2: exit 0 (mark)",
		},
		{
			name: "split carries the direction, the argv and JSON",
			args: dmToolArgs{Action: "split", Target: "w2", Dir: "right", Argv: []string{"go", "test"}},
			want: []string{"split", "w2", "--dir", "right", "--argv", "go", "--argv", "test", "--json"},
		},
		{
			name: "focus names one pane",
			args: dmToolArgs{Action: "focus", Target: "w2"},
			want: []string{"focus", "w2"},
		},
		{
			name: "pane-close disposes a runtime",
			args: dmToolArgs{Action: "pane-close", Target: "w2"},
			want: []string{"exec", `{"action":"close-pane","target":"w2"}`},
		},
		{
			name: "box-post posts one entry",
			args: dmToolArgs{Action: "box-post", Key: "build", State: "done", Msg: "all green", Body: "two tests"},
			want: []string{"msg", "post", "--key", "build", "--state", "done", "--msg", "all green", "--body", "two tests"},
		},
		{
			name: "box-list lists the box past a cursor",
			args: dmToolArgs{Action: "box-list", Prefix: "lane", Seq: &seq, Limit: 20},
			want: []string{"msg", "list", "--prefix", "lane", "--after", "7", "--limit", "20", "--json"},
		},
		{
			name: "box-list with no cursor carries no --after",
			args: dmToolArgs{Action: "box-list"},
			want: []string{"msg", "list", "--json"},
		},
		{
			name: "box-wait waits on a prefix and a state",
			args: dmToolArgs{Action: "box-wait", Prefix: "lane", State: "done", Seq: &seq, Timeout: 10},
			want: []string{"msg", "wait", "--prefix", "lane", "--state", "done", "--after", "7", "--timeout", "10s", "--json"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reply, want := tc.reply, tc.result
			if reply == "" {
				reply = "ok"
			}
			if want == "" {
				want = reply
			}
			door := &fakeDoor{reply: reply}
			raw, _ := json.Marshal(tc.args)
			got, calls := dmCall(t, door, string(raw))
			if got != want {
				t.Fatalf("result = %q, want %q", got, want)
			}
			if len(calls) != 1 {
				t.Fatalf("calls = %v, want one", calls)
			}
			if strings.Join(calls[0], "|") != strings.Join(tc.want, "|") {
				t.Fatalf("%s sent %q, want %q", tc.args.Action, calls[0], tc.want)
			}
		})
	}
}

// TestDMToolRefusesAMissingFieldByName proves a required field is refused
// before any call runs, and that the refusal names the field.
func TestDMToolRefusesAMissingFieldByName(t *testing.T) {
	tests := []struct {
		name string
		args dmToolArgs
		want string
	}{
		{"a write with no msg", dmToolArgs{Action: "pane-write", Target: "w2"}, "msg is required for pane-write"},
		{"a split with no dir", dmToolArgs{Action: "split", Target: "w2"}, "dir is required for split"},
		{"a close with no target", dmToolArgs{Action: "pane-close"}, "target is required for pane-close"},
		{"a post with no key", dmToolArgs{Action: "box-post", State: "done", Msg: "x"}, "key is required for box-post"},
		{"a post with no state", dmToolArgs{Action: "box-post", Key: "k", Msg: "x"}, "state is required for box-post"},
		{"a post with no msg", dmToolArgs{Action: "box-post", Key: "k", State: "done"}, "msg is required for box-post"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			door := &fakeDoor{reply: "ok"}
			raw, _ := json.Marshal(tc.args)
			got, calls := dmCall(t, door, string(raw))
			if !strings.HasPrefix(got, "error: ") || !strings.Contains(got, tc.want) {
				t.Fatalf("result = %q, want the refusal naming %q", got, tc.want)
			}
			if len(calls) != 0 {
				t.Fatalf("calls = %v, want none", calls)
			}
		})
	}
}

// TestDMToolRefusesAnUnknownAction proves the refusal carries the whole enum, so
// the model can pick a verb that exists.
func TestDMToolRefusesAnUnknownAction(t *testing.T) {
	for _, action := range []string{"pane-kill", ""} {
		door := &fakeDoor{reply: "ok"}
		got, calls := dmCall(t, door, `{"action":`+jsonQuote(action)+`}`)
		if !strings.HasPrefix(got, "error: ") {
			t.Fatalf("%q returned %q, want a refusal", action, got)
		}
		for _, verb := range dmVerbs {
			if !strings.Contains(got, verb) {
				t.Fatalf("%q refusal omits %q: %s", action, verb, got)
			}
		}
		if len(calls) != 0 {
			t.Fatalf("%q made %d calls, want none", action, len(calls))
		}
	}
}

// TestDMToolReturnsADoorFailureAsText proves a failed dm call is a tool result
// the model can read, not a panic and not an empty reply.
func TestDMToolReturnsADoorFailureAsText(t *testing.T) {
	door := &fakeDoor{err: errors.New("dm focus: exit status 1: no pane ghost")}
	got, _ := dmCall(t, door, `{"action":"focus","target":"ghost"}`)
	if got != "error: dm focus: exit status 1: no pane ghost" {
		t.Fatalf("result = %q, want the door's failure as text", got)
	}
}

// TestDMToolCarriesTheReadAndWaitOfThePaneTool proves the two behaviours the
// old pane tool had: the reply is the screen as dm printed it, trailing
// newlines trimmed, and a blank screen reads as a sentence rather than nothing.
func TestDMToolCarriesTheReadAndWaitOfThePaneTool(t *testing.T) {
	door := &fakeDoor{reply: "line one\nline two\n\n"}
	got, _ := dmCall(t, door, `{"action":"pane-read","target":"w2","lines":5}`)
	if got != "line one\nline two" {
		t.Fatalf("pane-read = %q, want the screen", got)
	}

	door = &fakeDoor{reply: "\n"}
	got, _ = dmCall(t, door, `{"action":"pane-read","target":"w2"}`)
	if got != "(no output)" {
		t.Fatalf("blank pane-read = %q, want a sentence", got)
	}
}

// TestDMToolNeedsADoor proves the tool exists only where the host wired one: a
// harness with no door offers no dm verb at all.
func TestDMToolNeedsADoor(t *testing.T) {
	r := testRegistry(t.TempDir())
	if spec, ok := r.fns["dm"]; ok && spec.run != nil {
		t.Fatal("a registry with no door registered the dm tool")
	}
	if strings.Contains(strings.Join(r.names(), ","), "dm") {
		t.Fatalf("tools = %v, want no dm tool", r.names())
	}
}

// jsonQuote is a JSON string literal for a test's action name.
func jsonQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// TestDMDescriptionStaysShort proves the declaration is prose the model pays
// for on every call, so the description stays under 200 characters and names
// every verb the enum carries.
func TestDMDescriptionStaysShort(t *testing.T) {
	r := dmRegistry(t, &fakeDoor{})
	decl := r.fns["dm"].decl
	desc := decl.Function.Description
	if len(desc) > 200 {
		t.Fatalf("dm description is %d chars, want at most 200: %q", len(desc), desc)
	}
	if !strings.Contains(desc, "dm llms") {
		t.Fatalf("dm description = %q, want the pointer to dm llms", desc)
	}
	for _, verb := range dmVerbs {
		if !strings.Contains(desc, verb) {
			t.Errorf("dm description omits %q: %q", verb, desc)
		}
	}
}

// TestDMPaneWaitAnswersTheWait proves a wait's ending is a result whatever the
// door's exit code said: dm mirrors the waited command's code, so a timeout and
// a nonzero exit both arrive as failures with the JSON object in the reply.
func TestDMPaneWaitAnswersTheWait(t *testing.T) {
	tests := []struct {
		name  string
		reply string
		err   error
		want  string
	}{
		{
			name:  "a timeout",
			reply: `{"exit":null,"reason":"timeout","timed_out":true}` + "\n",
			err:   errors.New("dm wait: exit status 124: * timeout"),
			want:  "pane w2: timeout",
		},
		{
			name:  "a command's exit code",
			reply: `{"exit":7,"reason":"mark","timed_out":false}` + "\n",
			err:   errors.New("dm wait: exit status 7: * done, exit 7"),
			want:  "pane w2: exit 7 (mark)",
		},
		{
			name:  "a dead pane",
			reply: `{"exit":null,"reason":"dead","timed_out":false}` + "\n",
			err:   errors.New("dm wait: exit status 1: * dead"),
			want:  "pane w2: exit unknown (dead)",
		},
		{
			name:  "the pane's stream ahead of the object",
			reply: "line one\nline two\n" + `{"exit":3,"reason":"mark","timed_out":false}` + "\n",
			err:   errors.New("dm wait: exit status 3: line one\nline two"),
			want:  "pane w2: exit 3 (mark)",
		},
		{
			name: "no object at all",
			err:  errors.New("dm wait: exit status 1: pane ghost not found"),
			want: "error: dm wait: exit status 1: pane ghost not found",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			door := &fakeDoor{reply: tc.reply, err: tc.err}
			raw, _ := json.Marshal(dmToolArgs{Action: "pane-wait", Target: "w2"})
			got, _ := dmCall(t, door, string(raw))
			if got != tc.want {
				t.Fatalf("result = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestDMPaneWaitNamesTheSessionPane proves an omitted target names the pane the
// door filled in, without inventing its id.
func TestDMPaneWaitNamesTheSessionPane(t *testing.T) {
	door := &fakeDoor{reply: `{"exit":null,"reason":"timeout","timed_out":true}`}
	got, _ := dmCall(t, door, `{"action":"pane-wait"}`)
	if got != "the session pane: timeout" {
		t.Fatalf("result = %q, want the session pane named", got)
	}
}

// TestDMTargetDescriptionNamesPaneStatus proves the target no longer promises
// one pane where pane-status reports the fleet: the schema says which action
// reads a missing target as every pane.
func TestDMTargetDescriptionNamesPaneStatus(t *testing.T) {
	r := dmRegistry(t, &fakeDoor{})
	props, ok := r.fns["dm"].decl.Function.Parameters["properties"].(map[string]any)
	if !ok {
		t.Fatal("the dm schema has no properties")
	}
	target, ok := props["target"].(map[string]any)
	if !ok {
		t.Fatal("the dm schema has no target")
	}
	desc, _ := target["description"].(string)
	if !strings.Contains(desc, "pane-status") || !strings.Contains(desc, "every pane") {
		t.Fatalf("target description = %q, want it to say pane-status reports every pane", desc)
	}
}
