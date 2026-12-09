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
	"strconv"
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

// TestSessionPaneJoinsTheSinGroup pins the split that creates sin's session
// shell, the pane the code bridge shares: it carries the sin group, so the
// rail draws it under its own subheader rather than among the dev rows.
func TestSessionPaneJoinsTheSinGroup(t *testing.T) {
	dir := fakeDM(t, `
case "$1" in
  exec) printf '%s' "$2" > "$DM_TEST_DIR/action"; echo '{"pane":"w1p9"}';;
esac
`)
	t.Setenv("DM_TEST_DIR", dir)
	t.Setenv("DM_PANE", "")
	r := &dmRunner{session: "s1", name: "sin-x", root: "/work", group: sinShelfGroup}
	if err := r.ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.pane != "w1p9" {
		t.Fatalf("pane = %q, want the split's answer", r.pane)
	}
	b, err := os.ReadFile(filepath.Join(dir, "action"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"group":"sin"`) {
		t.Fatalf("split request = %s, want the sin group", b)
	}
	if !strings.Contains(string(b), `"shelf":true`) {
		t.Fatalf("split request = %s, want the shelf mark", b)
	}
}

// TestReportRunnerKeepsTheDefaultGroup pins the report runner's place: it
// creates no pane in sin's group, so a report never mingles with the
// operator's sin.
func TestReportRunnerKeepsTheDefaultGroup(t *testing.T) {
	dir := fakeDM(t, `
case "$1" in
  exec) printf '%s' "$2" > "$DM_TEST_DIR/action"; echo '{"pane":"w1p9"}';;
esac
`)
	t.Setenv("DM_TEST_DIR", dir)
	t.Setenv("DM_PANE", "")
	r := &dmRunner{session: "s1", name: "sin-report", root: "/work"}
	if err := r.ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "action"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "group") {
		t.Fatalf("report split request = %s, want no group", b)
	}
}

// TestShelfRunCarriesTheSinGroup pins the dev call behind the shelf tool: the
// live runner names sin, and the report runner leaves the pane ungrouped.
func TestShelfRunCarriesTheSinGroup(t *testing.T) {
	dir := fakeDM(t, `
printf '%s\n' "$@" > "$DM_TEST_DIR/args"
echo w1p9
`)
	t.Setenv("DM_TEST_DIR", dir)
	root := t.TempDir()
	r := &dmRunner{session: "s1", name: "sin-x", root: root, group: sinShelfGroup}
	if _, err := r.Shelf(context.Background(), "go run ."); err != nil {
		t.Fatal(err)
	}
	got := readLines(t, filepath.Join(dir, "args"))
	want := []string{"dev", "--shelf", "--group", "sin", "sh", "-lc", "go run ."}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("shelf argv = %q, want %q", got, want)
	}

	r = &dmRunner{session: "s1", name: "sin-report", root: root}
	if _, err := r.Shelf(context.Background(), "go run ."); err != nil {
		t.Fatal(err)
	}
	got = readLines(t, filepath.Join(dir, "args"))
	want = []string{"dev", "--shelf", "sh", "-lc", "go run ."}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("report shelf argv = %q, want %q", got, want)
	}
}

// readLines reads one line per element, without the trailing empty line.
func readLines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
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

// gateScript is a fake dm that answers an ask and records every msg post, one
// argv file per argument, so a test reads the exact line and body it was given.
const gateScript = `
case "$1 $2" in
  "ask open")
    cat > "$DM_TEST_DIR/open.json"
    echo a12
    ;;
  "ask await")
    echo '{"answer":{"items":[{"questionIndex":0,"optionIndexes":[0]}]}}'
    ;;
  "msg post")
    n=0
    if [ -f "$DM_TEST_DIR/posts" ]; then n=$(cat "$DM_TEST_DIR/posts"); fi
    n=$((n+1))
    echo "$n" > "$DM_TEST_DIR/posts"
    i=0
    for a in "$@"; do
      printf '%s' "$a" > "$DM_TEST_DIR/post.$n.$i"
      i=$((i+1))
    done
    ;;
esac
`

// postsOf reads the argv of every msg post the fake dm saw, oldest first.
func postsOf(t *testing.T, dir string) [][]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "posts"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatalf("post count %q: %v", b, err)
	}
	out := make([][]string, 0, n)
	for p := 1; p <= n; p++ {
		var argv []string
		for i := 0; ; i++ {
			b, err := os.ReadFile(filepath.Join(dir, "post."+strconv.Itoa(p)+"."+strconv.Itoa(i)))
			if errors.Is(err, os.ErrNotExist) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			argv = append(argv, string(b))
		}
		if len(argv) == 0 {
			t.Fatalf("post %d recorded no argv", p)
		}
		out = append(out, argv)
	}
	return out
}

// flagArg is the value beside a flag in one recorded argv.
func flagArg(t *testing.T, argv []string, flag string) string {
	t.Helper()
	for i, a := range argv {
		if a == flag && i+1 < len(argv) {
			return argv[i+1]
		}
	}
	t.Fatalf("argv %q carries no %s", argv, flag)
	return ""
}

// gateRequest is one gate ask in the shape the loop sends it.
func gateRequest() sin.AskRequest {
	return sin.AskRequest{
		Questions: []sin.Question{{
			Header:   "turn gate",
			Question: "The turn has run 96 rounds and spent $0.42. Continue for 96 more, or hand off?",
			Options:  []string{"Continue", "Hand off"},
		}},
		Timeout:  time.Minute,
		Gate:     true,
		Boundary: sin.Boundary{Line: "continue after 96 rounds, $0.42 this turn", Rounds: 96, Allowance: 96, Cost: "$0.42"},
	}
}

// TestGateAskPostsOneLineUnderTheLaneKey proves a gate ask posts exactly one
// box line: under the lane's key when the pane carries the encounter and the
// minion, naming the ask id and the numbers, with the pane and the numbers in
// the body, one per line. The ask itself still opens and answers.
func TestGateAskPostsOneLineUnderTheLaneKey(t *testing.T) {
	dir := fakeDM(t, gateScript)
	t.Setenv("DM_TEST_DIR", dir)
	t.Setenv("DM_SESSION", "s1")
	t.Setenv("DM_ENCOUNTER", "enc")
	t.Setenv("DM_MINION", "w1")
	t.Setenv("SIN_BOX", "")

	a := dmAsker{session: "s1", pane: "p1"}
	got, err := a.Ask(context.Background(), gateRequest())
	if err != nil {
		t.Fatal(err)
	}
	if got != "Q: The turn has run 96 rounds and spent $0.42. Continue for 96 more, or hand off?\n  picked: Continue" {
		t.Fatalf("the ask answered %q", got)
	}

	posts := postsOf(t, dir)
	if len(posts) != 1 {
		t.Fatalf("posts = %d, want exactly one line for one gate", len(posts))
	}
	argv := posts[0]
	if key := flagArg(t, argv, "--key"); key != "gate/enc/w1" {
		t.Fatalf("key = %q, want the lane's gate key", key)
	}
	if state := flagArg(t, argv, "--state"); state != "blocked" {
		t.Fatalf("state = %q, want blocked: the turn is waiting", state)
	}
	if msg := flagArg(t, argv, "--msg"); msg != "a12: continue after 96 rounds, $0.42 this turn" {
		t.Fatalf("msg = %q", msg)
	}
	want := "pane: p1\nrounds: 96\nallowance: 96\ncost: $0.42"
	if body := flagArg(t, argv, "--body"); body != want {
		t.Fatalf("body = %q, want %q", body, want)
	}
}

// TestGateAskFallsBackToTheSessionKey proves a gate outside a lane key posts
// under the sin session's key, and that a gate with no known cost carries no
// cost line.
func TestGateAskFallsBackToTheSessionKey(t *testing.T) {
	dir := fakeDM(t, gateScript)
	t.Setenv("DM_TEST_DIR", dir)
	t.Setenv("DM_SESSION", "s1")
	t.Setenv("DM_ENCOUNTER", "")
	t.Setenv("DM_MINION", "")
	t.Setenv("SIN_BOX", "")

	req := gateRequest()
	req.Boundary = sin.Boundary{Line: "continue after 96 rounds", Rounds: 96, Allowance: 96}
	if _, err := (dmAsker{session: "s1", pane: "p1"}).Ask(context.Background(), req); err != nil {
		t.Fatal(err)
	}

	posts := postsOf(t, dir)
	if len(posts) != 1 {
		t.Fatalf("posts = %d, want one", len(posts))
	}
	argv := posts[0]
	if key := flagArg(t, argv, "--key"); key != "gate/s1" {
		t.Fatalf("key = %q, want the session's gate key", key)
	}
	if msg := flagArg(t, argv, "--msg"); msg != "a12: continue after 96 rounds" {
		t.Fatalf("msg = %q, want no cost", msg)
	}
	if body := flagArg(t, argv, "--body"); body != "pane: p1\nrounds: 96\nallowance: 96" {
		t.Fatalf("body = %q, want no cost line", body)
	}
}

// TestAskToolPostsNothingOnTheGateKey proves the model's door is untouched: a
// request that is not a gate posts no gate line, whatever the pane carries.
func TestAskToolPostsNothingOnTheGateKey(t *testing.T) {
	dir := fakeDM(t, gateScript)
	t.Setenv("DM_TEST_DIR", dir)
	t.Setenv("DM_SESSION", "s1")
	t.Setenv("DM_ENCOUNTER", "enc")
	t.Setenv("DM_MINION", "w1")
	t.Setenv("SIN_BOX", "")

	req := gateRequest()
	req.Gate, req.Boundary = false, sin.Boundary{}
	if _, err := (dmAsker{session: "s1", pane: "p1"}).Ask(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if posts := postsOf(t, dir); len(posts) != 0 {
		t.Fatalf("a model ask posted %d gate lines", len(posts))
	}
}

// TestGatePostFailureLeavesTheAskOpen proves a box that is down changes
// nothing: the ask is open, it still answers, and the failure is not the ask's.
func TestGatePostFailureLeavesTheAskOpen(t *testing.T) {
	dir := fakeDM(t, `
case "$1 $2" in
  "ask open")
    echo a12
    ;;
  "ask await")
    echo '{"answer":{"items":[{"questionIndex":0,"optionIndexes":[1]}]}}'
    ;;
  "msg post")
    echo "box is down" >&2
    exit 1
    ;;
esac
`)
	t.Setenv("DM_TEST_DIR", dir)
	t.Setenv("DM_SESSION", "s1")
	t.Setenv("SIN_BOX", "")

	got, err := (dmAsker{session: "s1", pane: "p1"}).Ask(context.Background(), gateRequest())
	if err != nil {
		t.Fatalf("a dead box failed the ask: %v", err)
	}
	if !strings.Contains(got, "picked: Hand off") {
		t.Fatalf("the ask answered %q", got)
	}
}
