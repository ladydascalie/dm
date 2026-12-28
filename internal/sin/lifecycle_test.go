package sin

// The repository's lifecycle hooks: the file shape and its refusals, and the
// turn.complete event. A passing hook writes a record and a step and costs no
// model call. A failing hook writes its record, tells the model once, and buys
// exactly one more call.

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeHooks puts a hook file in the workspace a test agent stands in and
// returns its path, so a refusal can name the file the operator wrote.
func writeHooks(t *testing.T, dir, src string) string {
	t.Helper()
	path := filepath.Join(dir, hookFileName)
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// hookAgent wires the loop to a stub server in a workspace the test owns, so
// the hook file and the commands the hooks run both follow the session.
func hookAgent(t *testing.T, url, workspace string) *Agent {
	t.Helper()
	a := gateAgent(t, url, Config{Workspace: workspace}, Options{})
	return a
}

// hookRecords is every hook record in the log, oldest first.
func hookRecords(log *Session) []Record {
	var out []Record
	for _, r := range log.Transcript() {
		if r.Kind == "hook" {
			out = append(out, r)
		}
	}
	return out
}

// userMessages is every user message the model reads, oldest first.
func userMessages(log *Session) []string {
	var out []string
	for _, m := range log.contextMessages() {
		if m.Role == "user" {
			out = append(out, m.Content)
		}
	}
	return out
}

// TestHooksRefusals covers every way a hook file can be wrong. Each case names
// the file, the line and the sentence, because that is what the operator has to
// go on.
func TestHooksRefusals(t *testing.T) {
	cases := []struct {
		name string
		src  string
		line int
		want string
	}{
		{
			name: "unknown hook",
			src:  "tool.before {\n    run \"go vet ./...\"\n}\n",
			line: 1,
			want: `unknown hook "tool.before": this sin knows turn.complete`,
		},
		{
			name: "turn.complete set twice",
			src:  "turn.complete {\n    run \"true\"\n}\nturn.complete {\n    run \"false\"\n}\n",
			line: 4,
			want: "turn.complete is set twice",
		},
		{
			name: "run with no value",
			src:  "turn.complete {\n    run\n}\n",
			line: 2,
			want: "run wants one non-empty command string",
		},
		{
			name: "run with a non-string value",
			src:  "turn.complete {\n    run 12\n}\n",
			line: 2,
			want: "run wants one non-empty command string",
		},
		{
			name: "run with an empty string",
			src:  "turn.complete {\n    run \"\"\n}\n",
			line: 2,
			want: "run wants one non-empty command string",
		},
		{
			name: "run with two values",
			src:  "turn.complete {\n    run \"a\" \"b\"\n}\n",
			line: 2,
			want: "run wants one non-empty command string",
		},
		{
			name: "a hook with no block",
			src:  "turn.complete\n",
			line: 1,
			want: "turn.complete wants a block of run commands",
		},
		{
			name: "a node the hook block does not take",
			src:  "turn.complete {\n    exec \"true\"\n}\n",
			line: 2,
			want: `turn.complete takes run, got "exec"`,
		},
		{
			name: "an unclosed block",
			src:  "turn.complete {\n    run \"true\"\n",
			line: 1,
			want: "turn.complete block is not closed",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			path := writeHooks(t, dir, c.src)
			_, err := loadHooks(path)
			if err == nil {
				t.Fatalf("%s was accepted", c.name)
			}
			want := fmt.Sprintf("%s: line %d: %s", path, c.line, c.want)
			if err.Error() != want {
				t.Fatalf("err = %q, want %q", err.Error(), want)
			}
		})
	}
}

// TestHooksAbsentIsNoHooks proves a repository with no hook file runs as it did
// before there were hooks: nothing is read, nothing is refused, nothing runs.
func TestHooksAbsentIsNoHooks(t *testing.T) {
	dir := t.TempDir()
	hooks, err := loadHooks(filepath.Join(dir, hookFileName))
	if err != nil {
		t.Fatalf("an absent hook file was an error: %v", err)
	}
	if len(hooks) != 0 {
		t.Fatalf("hooks = %+v, want none", hooks)
	}
}

// TestHooksParsedInFileOrder proves run repeats and runs in file order, which
// is the order the operator wrote and the order they expect to see.
func TestHooksParsedInFileOrder(t *testing.T) {
	dir := t.TempDir()
	src := "turn.complete {\n    run \"mise run lint\"\n    run \"go vet ./...\"\n}\n"
	path := writeHooks(t, dir, src)
	hooks, err := loadHooks(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(hooks) != 2 {
		t.Fatalf("hooks = %+v, want two", hooks)
	}
	if hooks[0].Command != "mise run lint" || hooks[1].Command != "go vet ./..." {
		t.Fatalf("hooks = %+v, want the file's order", hooks)
	}
	for _, h := range hooks {
		if h.Event != hookTurnComplete {
			t.Errorf("event = %q, want %q", h.Event, hookTurnComplete)
		}
	}
}

// TestPassingHookWritesARecordAndCostsNoModelCall proves the cheap half: a hook
// that exits 0 writes its record and its step, and the turn ends on the model's
// own answer with one request made.
func TestPassingHookWritesARecordAndCostsNoModelCall(t *testing.T) {
	srv := newAnswerServer(t, streamText("done: nothing to fix", 10, 5))
	ws := t.TempDir()
	writeHooks(t, ws, "turn.complete {\n    run \"echo lint clean\"\n}\n")
	a := hookAgent(t, srv.URL, ws)
	var steps []Turn
	a.Steps = func(s Turn) { steps = append(steps, s) }

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatalf("a passing hook failed the turn: %v", err)
	}
	if srv.count() != 1 {
		t.Fatalf("requests = %d, want 1: a passing hook buys no model call", srv.count())
	}
	recs := hookRecords(a.log)
	if len(recs) != 1 {
		t.Fatalf("hook records = %+v, want one", recs)
	}
	if recs[0].Note != "echo lint clean" {
		t.Errorf("hook record note = %q, want the command", recs[0].Note)
	}
	if !strings.Contains(recs[0].Body, "lint clean") {
		t.Errorf("hook record body = %q, want the command's output", recs[0].Body)
	}
	got := stepsOf(steps, "result")
	var hookStep *Turn
	for i := range got {
		if got[i].Name == "hook" {
			hookStep = &got[i]
		}
	}
	if hookStep == nil {
		t.Fatalf("no hook step was reported: %+v", steps)
	}
	if want := "turn.complete: echo lint clean"; hookStep.Text != want {
		t.Errorf("hook step text = %q, want %q", hookStep.Text, want)
	}
	// The model was never told: a passing hook is the operator's business, not
	// the conversation's.
	for _, m := range userMessages(a.log) {
		if strings.Contains(m, "hook") {
			t.Errorf("the model read a hook line for a passing hook: %q", m)
		}
	}
}

// failOnce is a hook command that fails the first time it runs and passes
// after that, so a test can watch the feedback round's fix land.
const failOnce = `if [ -f .once ]; then echo lint ok; else touch .once; echo bad line >&2; exit 3; fi`

// TestFailingHookFeedsBackAndRunsASecondCall proves the expensive half: a hook
// that exits non-zero writes its record, appends one user line naming the
// event, the command, the exit code and the clipped output, and the loop makes
// one more call so the model can fix it. The pass after the fix runs the hook
// again and lets the turn end.
func TestFailingHookFeedsBackAndRunsASecondCall(t *testing.T) {
	srv := newAnswerServer(t,
		streamText("done: fixed it", 10, 5),
		streamText("done: the lint passes now", 10, 5),
	)
	ws := t.TempDir()
	writeHooks(t, ws, "turn.complete {\n    run "+quoteHook(failOnce)+"\n}\n")
	a := hookAgent(t, srv.URL, ws)
	var steps []Turn
	a.Steps = func(s Turn) { steps = append(steps, s) }

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatalf("a failing hook failed the turn: %v", err)
	}
	if srv.count() != 2 {
		t.Fatalf("requests = %d, want 2: one answer and one after the feedback", srv.count())
	}
	recs := hookRecords(a.log)
	if len(recs) != 2 {
		t.Fatalf("hook records = %+v, want one failing pass and one passing pass", recs)
	}
	if recs[0].Note != failOnce {
		t.Errorf("hook record note = %q, want the command", recs[0].Note)
	}
	if !strings.Contains(recs[0].Body, "bad line") {
		t.Errorf("hook record body = %q, want the clipped output", recs[0].Body)
	}
	if !strings.Contains(recs[1].Body, "lint ok") {
		t.Errorf("the pass after the fix did not run the hook: %q", recs[1].Body)
	}

	// The feedback the model reads: the event, the command and the exit code,
	// with the output under them.
	var feedback string
	for _, m := range userMessages(a.log) {
		if strings.Contains(m, "turn.complete") {
			feedback = m
		}
	}
	if feedback == "" {
		t.Fatalf("the model read no hook feedback: %q", userMessages(a.log))
	}
	for _, want := range []string{"turn.complete", failOnce, "exit", "3", "bad line"} {
		if !strings.Contains(feedback, want) {
			t.Errorf("feedback does not name %q:\n%s", want, feedback)
		}
	}

	// The step order: the failure first, then the user line it appended.
	var kinds []string
	for _, s := range steps {
		if s.Name == "hook" {
			kinds = append(kinds, s.Kind+": "+s.Text)
		}
	}
	if len(kinds) < 3 {
		t.Fatalf("hook steps = %q, want a failing result, a user line and a passing result", kinds)
	}
	if want := "result: turn.complete failed (exit 3): " + failOnce; kinds[0] != want {
		t.Errorf("first hook step = %q, want %q", kinds[0], want)
	}
	if kinds[1] != "user: " {
		t.Errorf("second hook step = %q, want a user line", kinds[1])
	}
	if want := "result: turn.complete: " + failOnce; kinds[2] != want {
		t.Errorf("third hook step = %q, want %q", kinds[2], want)
	}
}

// quoteHook spells a command as the one KDL string literal a hook file holds.
func quoteHook(cmd string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(cmd) + `"`
}

// TestHookFailsAgainAfterFeedbackEndsTheTurn proves the one-feedback rule: a
// hook that fails again on the second pass writes its record and its step and
// the turn ends, with no third model call and no second feedback line.
func TestHookFailsAgainAfterFeedbackEndsTheTurn(t *testing.T) {
	srv := newAnswerServer(t,
		streamText("done: fixed it", 10, 5),
		streamText("done: still broken", 10, 5),
		streamText("done: a third answer nobody asked for", 10, 5),
	)
	ws := t.TempDir()
	writeHooks(t, ws, "turn.complete {\n    run \"echo still bad >&2; exit 2\"\n}\n")
	a := hookAgent(t, srv.URL, ws)

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatalf("the turn failed: %v", err)
	}
	if srv.count() != 2 {
		t.Fatalf("requests = %d, want 2: the one feedback buys one call and no more", srv.count())
	}
	recs := hookRecords(a.log)
	if len(recs) != 2 {
		t.Fatalf("hook records = %d, want one per pass", len(recs))
	}
	feedbacks := 0
	for _, m := range userMessages(a.log) {
		if strings.Contains(m, "turn.complete failed") {
			feedbacks++
		}
	}
	if feedbacks != 1 {
		t.Fatalf("feedback lines = %d, want exactly 1", feedbacks)
	}
	// The turn ends on the model's answer, not on a hook step: the failure was
	// reported and nothing was asked of the model again.
	msgs := a.log.messages()
	last := msgs[len(msgs)-1]
	if last.Role != "assistant" {
		t.Fatalf("the turn ended on %q, want the model's answer", last.Role)
	}
}

// TestTwoHooksWhereTheFirstFails proves the list stops at the first failure:
// the feedback names one command, so the second is not run in the same pass.
// The pass after the fix runs both in file order.
func TestTwoHooksWhereTheFirstFails(t *testing.T) {
	srv := newAnswerServer(t,
		streamText("done: fixed the first", 10, 5),
		streamText("done: both pass", 10, 5),
	)
	ws := t.TempDir()
	writeHooks(t, ws, "turn.complete {\n    run "+quoteHook(failOnce)+"\n    run \"echo second ok\"\n}\n")
	a := hookAgent(t, srv.URL, ws)

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatalf("the turn failed: %v", err)
	}
	if srv.count() != 2 {
		t.Fatalf("requests = %d, want 2", srv.count())
	}
	recs := hookRecords(a.log)
	// Pass one runs the first command and stops; pass two runs both.
	if len(recs) != 3 {
		t.Fatalf("hook records = %+v, want three: one in pass one, two in pass two", recs)
	}
	if recs[0].Note != failOnce {
		t.Errorf("first record = %q, want the failing command", recs[0].Note)
	}
	if recs[0].Body == "" || !strings.Contains(recs[0].Body, "bad line") {
		t.Errorf("first record body = %q, want the failing output", recs[0].Body)
	}
	if recs[1].Note != failOnce || recs[2].Note != "echo second ok" {
		t.Fatalf("pass two records = %q, %q, want both commands in file order", recs[1].Note, recs[2].Note)
	}
	// The second command did not run in the pass the first one failed on: the
	// feedback named one command, so one command's output is in the log.
	for _, r := range recs[:1] {
		if strings.Contains(r.Body, "second ok") {
			t.Errorf("the second hook ran in the pass the first failed on: %+v", r)
		}
	}
}

// TestNoHookFileKeepsTodaysBehaviour proves a workspace with no hook file runs
// one request, writes no hook record and reports no hook step.
func TestNoHookFileKeepsTodaysBehaviour(t *testing.T) {
	srv := newAnswerServer(t, streamText("done: plain answer", 10, 5))
	a := hookAgent(t, srv.URL, t.TempDir())
	var steps []Turn
	a.Steps = func(s Turn) { steps = append(steps, s) }

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatalf("the turn failed: %v", err)
	}
	if srv.count() != 1 {
		t.Fatalf("requests = %d, want 1", srv.count())
	}
	if recs := hookRecords(a.log); len(recs) != 0 {
		t.Fatalf("hook records = %+v, want none", recs)
	}
	for _, s := range steps {
		if s.Name == "hook" {
			t.Fatalf("a hook step was reported with no hook file: %+v", s)
		}
	}
}

// TestBrokenHookFileFailsTheTurn proves a broken file is not a silent skip and
// not a refused session: the turn fails through a.fail("hook", err), and the
// fail record carries the file and the line.
func TestBrokenHookFileFailsTheTurn(t *testing.T) {
	srv := newAnswerServer(t, streamText("done", 10, 5))
	ws := t.TempDir()
	path := writeHooks(t, ws, "tool.before {\n    run \"true\"\n}\n")
	a := hookAgent(t, srv.URL, ws)

	if err := a.Turn(context.Background(), "go"); err == nil {
		t.Fatal("a broken hook file did not fail the turn")
	}
	recs := fails(a.log)
	if len(recs) != 1 {
		t.Fatalf("fail records = %+v, want one", recs)
	}
	if recs[0].Note != "hook" {
		t.Errorf("fail source = %q, want hook", recs[0].Note)
	}
	want := path + ": line 1: unknown hook \"tool.before\": this sin knows turn.complete"
	if !strings.Contains(recs[0].Body, want) {
		t.Errorf("fail body = %q, want it to name the file, the line and the sentence", recs[0].Body)
	}
}

// TestHookOutputIsClippedAndSaysSo proves the 4000 byte cap: a long output is
// cut for the log and the feedback, and the text says it was cut.
func TestHookOutputIsClippedAndSaysSo(t *testing.T) {
	out := strings.Repeat("x", hookOutputCap*2)
	got := hookOutput(out)
	if len(got) > hookOutputCap {
		t.Fatalf("clipped output is %d bytes, want at most %d", len(got), hookOutputCap)
	}
	if !strings.Contains(got, "bytes clipped") {
		t.Fatalf("clipped output does not say it was cut:\n%s", got)
	}
	short := hookOutput("lint clean")
	if short != "lint clean" {
		t.Fatalf("a short output was changed: %q", short)
	}
}

// TestHookAbortedContextHonoursTheOperatorsStop proves an esc while a hook runs
// is the operator's stop: the turn returns the cancellation, writes the abort
// record and writes no fail record for a stop nobody failed at.
func TestHookAbortedContextHonoursTheOperatorsStop(t *testing.T) {
	srv := newAnswerServer(t, streamText("done: the answer", 10, 5))
	ws := t.TempDir()
	writeHooks(t, ws, "turn.complete {\n    run \"sleep 5\"\n}\n")
	ctx, cancel := context.WithCancelCause(context.Background())
	// The runner cuts the turn short as the hook starts, which is how an esc
	// reaches a command already running: the child is killed mid-flight.
	runner := abortRunner{cancel: cancel, inner: LocalRunner{Root: ws}}
	a := gateAgent(t, srv.URL, Config{Workspace: ws}, Options{Runner: runner})

	err := a.Turn(ctx, "go")
	if err == nil {
		t.Fatal("an aborted hook returned no error")
	}
	if !operatorAborted(ctx, err) {
		t.Fatalf("err = %v, want the operator's cancellation", err)
	}
	if recs := fails(a.log); len(recs) != 0 {
		t.Fatalf("an operator abort wrote %d fail records: %+v", len(recs), recs)
	}
	aborts := 0
	for _, r := range a.log.Transcript() {
		if r.Kind == "abort" {
			aborts++
		}
	}
	if aborts != 1 {
		t.Fatalf("abort records = %d, want 1", aborts)
	}
}

// abortRunner cancels the turn's context with the operator's cause before it
// runs the command, so the command runs under a stop the way it does when the
// operator hits esc mid-hook.
type abortRunner struct {
	cancel context.CancelCauseFunc
	inner  Runner
}

func (r abortRunner) Exec(ctx context.Context, cmdline string) (string, int, error) {
	r.cancel(ErrOperatorAbort)
	return r.inner.Exec(ctx, cmdline)
}

// TestHooksConfigRow proves the --config row names the hook file and its
// presence, in the same shape the other presence rows use.
func TestHooksConfigRow(t *testing.T) {
	ws := t.TempDir()
	cfg := Config{Model: "test/model", Dir: t.TempDir(), State: t.TempDir(), Workspace: ws}
	path := filepath.Join(ws, hookFileName)
	row := func(state string) string {
		return fmt.Sprintf("%-8s %-40s %s", "hooks", path, state)
	}

	var b bytes.Buffer
	ReportConfig(&b, cfg)
	if !strings.Contains(b.String(), row("absent")) {
		t.Fatalf("hooks row before the file exists:\n%s", b.String())
	}

	writeHooks(t, ws, "turn.complete {\n    run \"true\"\n}\n")
	b.Reset()
	ReportConfig(&b, cfg)
	if !strings.Contains(b.String(), row("present")) {
		t.Fatalf("hooks row after the file exists:\n%s", b.String())
	}
}
