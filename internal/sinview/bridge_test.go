package sinview

// The dm adapters' tests: the command surface sin reaches, and the two
// attention channels. A fake dm on PATH proves the argv and the stdin the
// adapters hand it.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dm/internal/sin"
)

// fakeDM puts a shell script named dm at the head of PATH. The script is the
// caller's: it may record argv, read stdin, or answer.
func fakeDM(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "dm")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

// TestNewRunnerPicksTheSeam pins where a command runs: locally outside a pane,
// and on the shelf inside one.
func TestNewRunnerPicksTheSeam(t *testing.T) {
	log := fakeLog(t, "main")
	cfg := sin.Config{Workspace: "/work"}

	t.Setenv("DM_SESSION", "")
	t.Setenv("DM_PANE", "")
	r := newRunner(cfg, log)
	local, ok := r.(sin.LocalRunner)
	if !ok || local.Root != "/work" {
		t.Fatalf("outside a pane the runner is %T (%+v), want LocalRunner in /work", r, r)
	}
	if _, ok := r.(sin.ShelfRunner); ok {
		t.Error("LocalRunner advertises the shelf tool")
	}

	t.Setenv("DM_SESSION", "s1")
	t.Setenv("DM_PANE", "p1")
	r = newRunner(cfg, log)
	if _, ok := r.(sin.ShelfRunner); !ok {
		t.Fatalf("inside a pane the runner is %T, which cannot shelf", r)
	}
}

// TestStatusAndPostAreInertWithoutAPane pins the guards: a run outside dm
// writes no escape and posts no box entry.
func TestStatusAndPostAreInertWithoutAPane(t *testing.T) {
	t.Setenv("DM_SESSION", "")
	var buf bytes.Buffer
	h := newHooks(&buf, &sync.Mutex{})
	h.Status("working", "go test")
	h.Post("done", "all green", "main")
	if buf.Len() != 0 {
		t.Fatalf("an inert hook wrote %q", buf.String())
	}
}

// TestStatusSequence pins the OSC 7501 frame: the state, the app, and a base64
// message so free text cannot forge the frame.
func TestStatusSequence(t *testing.T) {
	msg := base64.StdEncoding.EncodeToString([]byte("go test"))
	want := "\x1b]7501;state=working:app=sin:msg=" + msg + "\x07"
	if got := statusSequence("working", "go test"); got != want {
		t.Fatalf("status sequence is %q, want %q", got, want)
	}
	if got := statusSequence("idle", ""); got != "\x1b]7501;state=idle:app=sin\x07" {
		t.Fatalf("an empty message still carries msg: %q", got)
	}

	t.Setenv("DM_SESSION", "s1")
	var buf bytes.Buffer
	newHooks(&buf, &sync.Mutex{}).Status("blocked", "which base?")
	if !strings.Contains(buf.String(), "state=blocked:app=sin:msg=") {
		t.Fatalf("the hook wrote %q", buf.String())
	}
}

// TestBoxArgs pins one box post: the key is the session's.
func TestBoxArgs(t *testing.T) {
	got := boxArgs("done", "all  green\nnow", "main")
	want := []string{"msg", "post", "--state", "done", "--key", "sin/main", "--msg", "all green now"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("box args are %q, want %q", got, want)
	}
}

// TestAskPayload pins the body dm ask open reads: a label per option.
func TestAskPayload(t *testing.T) {
	body, err := askPayload([]sin.Question{{
		Question:           "Which base?",
		Header:             "base",
		Options:            []string{"main", "old"},
		OptionDescriptions: []string{"the trunk", ""},
		MultiSelect:        true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Questions []struct {
			Question    string `json:"question"`
			Header      string `json:"header"`
			MultiSelect bool   `json:"multiSelect"`
			Options     []struct {
				Label       string `json:"label"`
				Description string `json:"description"`
			} `json:"options"`
		} `json:"questions"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Questions) != 1 {
		t.Fatalf("payload holds %d questions", len(got.Questions))
	}
	q := got.Questions[0]
	if q.Question != "Which base?" || q.Header != "base" || !q.MultiSelect || len(q.Options) != 2 || q.Options[1].Label != "old" {
		t.Fatalf("payload question is %+v", q)
	}
	// The description travels beside its label, and a label without one sends
	// nothing: dm renders what it is given.
	if q.Options[0].Description != "the trunk" || q.Options[1].Description != "" {
		t.Fatalf("payload options are %+v", q.Options)
	}
}

// TestFormatAnswer pins the prose: the label, never the index, and the three
// endings.
func TestFormatAnswer(t *testing.T) {
	questions := []sin.Question{{Question: "Which base?", Options: []string{"main", "old"}}}

	pending := formatAnswer(questions, dmAwaitReply{Pending: true})
	if !strings.HasPrefix(pending, "pending:") {
		t.Errorf("a pending ask reads %q", pending)
	}
	declined := formatAnswer(questions, dmAwaitReply{Answer: &dmAnswer{Cancel: true}})
	if !strings.HasPrefix(declined, "declined:") {
		t.Errorf("a declined ask reads %q", declined)
	}
	var picked dmAnswer
	picked.Items = append(picked.Items, struct {
		QuestionIndex int    `json:"questionIndex"`
		OptionIndexes []int  `json:"optionIndexes,omitempty"`
		Text          string `json:"text,omitempty"`
		Notes         string `json:"notes,omitempty"`
	}{QuestionIndex: 0, OptionIndexes: []int{1}})
	got := formatAnswer(questions, dmAwaitReply{Answer: &picked})
	if got != "Q: Which base?\n  picked: old" {
		t.Fatalf("the answer reads %q", got)
	}
}

// TestDMCLIStdin pins the adapter's call: the verb, its flags, and the body on
// stdin.
func TestDMCLIStdin(t *testing.T) {
	dir := fakeDM(t, `
printf '%s\n' "$@" > "$DM_TEST_DIR/args"
cat > "$DM_TEST_DIR/stdin"
echo reply
`)
	t.Setenv("DM_TEST_DIR", dir)
	out, err := dmCLIStdin(context.Background(), "", []byte(`{"questions":[]}`), "ask", "open", "-s", "s1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != "reply" {
		t.Fatalf("dm answered %q", out)
	}
	args, err := os.ReadFile(filepath.Join(dir, "args"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(args)); strings.Join(got, " ") != "ask open -s s1" {
		t.Fatalf("dm saw argv %q", got)
	}
	body, err := os.ReadFile(filepath.Join(dir, "stdin"))
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != `{"questions":[]}` {
		t.Fatalf("dm saw stdin %q", body)
	}
}

// TestAskerOverFakeDM pins the ask loop: open with the call id and the pane,
// await inside dm's bound, and render the picked label.
func TestAskerOverFakeDM(t *testing.T) {
	dir := fakeDM(t, `
printf '%s\n' "$@" > "$DM_TEST_DIR/await.args"
case "$1 $2" in
  "ask open")
    cat > "$DM_TEST_DIR/open.json"
    echo a1
    ;;
  "ask await")
    echo '{"answer":{"items":[{"questionIndex":0,"optionIndexes":[1]}]}}'
    ;;
esac
`)
	t.Setenv("DM_TEST_DIR", dir)
	a := dmAsker{session: "s1", pane: "p1"}
	got, err := a.Ask(context.Background(), sin.AskRequest{
		Questions: []sin.Question{{Question: "Which?", Options: []string{"one", "two"}}},
		Timeout:   time.Minute,
		CallID:    "call1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got != "Q: Which?\n  picked: two" {
		t.Fatalf("the ask answered %q", got)
	}
	body, err := os.ReadFile(filepath.Join(dir, "open.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"label":"two"`) {
		t.Fatalf("the open body is %q", body)
	}
}

// TestShellQuoteAndWaitFile pins the two file primitives the pane runner uses.
func TestShellQuoteAndWaitFile(t *testing.T) {
	if got := shellQuote("it's"); got != `'it'\''s'` {
		t.Fatalf("shellQuote is %q", got)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "code")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	go func() {
		time.Sleep(60 * time.Millisecond)
		_ = os.WriteFile(path, []byte("0"), 0o644)
	}()
	if err := waitFile(ctx, path); err != nil {
		t.Fatalf("waitFile missed the file: %v", err)
	}

	dead, stop := context.WithCancel(context.Background())
	stop()
	if err := waitFile(dead, filepath.Join(dir, "never")); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled wait returned %v", err)
	}
}
