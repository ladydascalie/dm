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
	"syscall"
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
// live runner names sin, the report runner leaves the pane ungrouped, and the
// command travels as a script path under the state directory.
func TestShelfRunCarriesTheSinGroup(t *testing.T) {
	dir := fakeDM(t, `
printf '%s\n' "$@" > "$DM_TEST_DIR/args"
echo w1p9
`)
	t.Setenv("DM_TEST_DIR", dir)
	root, state := t.TempDir(), t.TempDir()
	r := &dmRunner{session: "s1", name: "sin-x", root: root, state: state, group: sinShelfGroup}
	if _, err := r.Shelf(context.Background(), "go run ."); err != nil {
		t.Fatal(err)
	}
	got := readLines(t, filepath.Join(dir, "args"))
	if len(got) != 6 || strings.Join(got[:5], " ") != "dev --shelf --group sin sh" {
		t.Fatalf("shelf argv = %q, want dev --shelf --group sin sh <script>", got)
	}
	assertShelfScript(t, got[5], state, "go run .")

	r = &dmRunner{session: "s1", name: "sin-report", root: root, state: state}
	if _, err := r.Shelf(context.Background(), "go run ."); err != nil {
		t.Fatal(err)
	}
	got = readLines(t, filepath.Join(dir, "args"))
	if len(got) != 4 || strings.Join(got[:3], " ") != "dev --shelf sh" {
		t.Fatalf("report shelf argv = %q, want dev --shelf sh <script>", got)
	}
	assertShelfScript(t, got[3], state, "go run .")
}

// TestShelfCommandWithACommaStarts proves the script path is what makes a
// comma legal: the command reaches the pane as file content, and the argv
// element stays one comma-free path.
func TestShelfCommandWithACommaStarts(t *testing.T) {
	dir := fakeDM(t, `
printf '%s\n' "$@" > "$DM_TEST_DIR/args"
echo w1p9
`)
	t.Setenv("DM_TEST_DIR", dir)
	root, state := t.TempDir(), t.TempDir()
	r := &dmRunner{session: "s1", name: "sin-x", root: root, state: state, group: sinShelfGroup}
	if _, err := r.Shelf(context.Background(), "echo one,two"); err != nil {
		t.Fatalf("Shelf refused a command with a comma: %v", err)
	}
	got := readLines(t, filepath.Join(dir, "args"))
	if len(got) != 6 {
		t.Fatalf("shelf argv = %q, want one script path after sh", got)
	}
	assertShelfScript(t, got[5], state, "echo one,two")
}

// assertShelfScript checks the generated script sits under the state
// directory, carries no comma in its name, and holds the command.
func assertShelfScript(t *testing.T, script, state, cmdline string) {
	t.Helper()
	if strings.Contains(filepath.Base(script), ",") {
		t.Fatalf("script name = %q, want no comma", script)
	}
	if want := filepath.Join(state, "shelf"); filepath.Dir(script) != want {
		t.Fatalf("script path = %q, want under %q", script, want)
	}
	b, err := os.ReadFile(script)
	if err != nil {
		t.Fatalf("script %q: %v", script, err)
	}
	if string(b) != "#!/bin/sh\n"+cmdline+"\n" {
		t.Fatalf("script body = %q, want the command", b)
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

// seamAction is one action a dmRunner's seam receives.
type seamAction struct {
	Action string `json:"action"`
	Target string `json:"target"`
	Msg    string `json:"msg"`
	Owner  string `json:"owner"`
}

// readAction decodes the action in a dm exec argv.
func readAction(t *testing.T, args []string) seamAction {
	t.Helper()
	if len(args) < 2 || args[0] != "exec" {
		t.Fatalf("dm argv %q is not an exec", args)
	}
	var a seamAction
	if err := json.Unmarshal([]byte(args[1]), &a); err != nil {
		t.Fatalf("action %q: %v", args[1], err)
	}
	return a
}

// playLine runs a pane line the way a live shell would: it leaves the output
// and status files Exec then reads.
func playLine(t *testing.T, ctx context.Context, root, line string) {
	t.Helper()
	if _, _, err := (sin.LocalRunner{Root: root}).Exec(ctx, line); err != nil {
		t.Fatalf("playing the pane line: %v", err)
	}
}

// TestExecMarksTheHarnessAndKeepsTheCapture proves the marked line still does
// the job: the marker reaches the command and a child it starts, the output
// still lands in the file, and the exit code still comes back.
func TestExecMarksTheHarnessAndKeepsTheCapture(t *testing.T) {
	var line string
	r := &dmRunner{session: "s1", name: "sin-x", root: t.TempDir()}
	r.cli = func(ctx context.Context, dir string, args ...string) (string, error) {
		a := readAction(t, args)
		switch a.Action {
		case "split":
			return `{"pane":"p1"}`, nil
		case "read":
			return "x", nil
		case "write-to":
			line = a.Msg
			playLine(t, ctx, r.root, a.Msg)
			return "", nil
		}
		return "", nil
	}
	out, code, err := r.Exec(context.Background(),
		`printf 'child=%s' "$(sh -c 'printf %s "$DM_HARNESS"')"; exit 3`)
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if !strings.Contains(line, "exec env 'DM_HARNESS=sin' /bin/sh") {
		t.Fatalf("the line does not mark or exec the harness: %s", line)
	}
	if !strings.Contains(line, "> ") || !strings.Contains(line, "printf '%s' $?") {
		t.Fatalf("the line lost its redirect or its exit capture: %s", line)
	}
	if strings.TrimSpace(out) != "child=sin" || code != 3 {
		t.Fatalf("Exec = %q, exit %d, want child=sin, exit 3", out, code)
	}
}

// TestExecRetriesTheWriteOnce proves a refused write costs one retry, not the
// command: the second write carries it and its output returns.
func TestExecRetriesTheWriteOnce(t *testing.T) {
	var writes []string
	r := &dmRunner{session: "s1", name: "sin-x", root: t.TempDir()}
	r.cli = func(ctx context.Context, dir string, args ...string) (string, error) {
		a := readAction(t, args)
		switch a.Action {
		case "split":
			return `{"pane":"p1"}`, nil
		case "read":
			return "x", nil
		case "write-to":
			writes = append(writes, a.Msg)
			if len(writes) == 1 {
				return "", errors.New("dm exec: exit status 1: write-to: pane busy")
			}
			playLine(t, ctx, r.root, a.Msg)
			return "", nil
		}
		return "", nil
	}
	out, code, err := r.Exec(context.Background(), "echo hi")
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if code != 0 || strings.TrimSpace(out) != "hi" {
		t.Fatalf("Exec = %q, exit %d, want hi", out, code)
	}
	if len(writes) != 2 {
		t.Fatalf("writes = %d, want one retry", len(writes))
	}
}

// TestExecRecreatesADeadPane proves the retry's other half: a write that fails
// because the pane died makes ensure a new pane, and the line lands there.
func TestExecRecreatesADeadPane(t *testing.T) {
	splits, writes := 0, 0
	r := &dmRunner{session: "s1", name: "sin-x", root: t.TempDir()}
	r.cli = func(ctx context.Context, dir string, args ...string) (string, error) {
		a := readAction(t, args)
		switch a.Action {
		case "split":
			splits++
			pane := `{"pane":"p1"}`
			if splits > 1 {
				pane = `{"pane":"p2"}`
			}
			return pane, nil
		case "read":
			return "", errors.New("dm exec: exit status 1: read: no such pane")
		case "write-to":
			writes++
			if writes == 1 {
				return "", errors.New("dm exec: exit status 1: write-to: pane gone")
			}
			playLine(t, ctx, r.root, a.Msg)
			return "", nil
		}
		return "", nil
	}
	out, code, err := r.Exec(context.Background(), "echo after-recreate")
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if code != 0 || strings.TrimSpace(out) != "after-recreate" {
		t.Fatalf("Exec = %q, exit %d, want after-recreate", out, code)
	}
	if splits != 2 {
		t.Fatalf("splits = %d, want a second pane after the first died", splits)
	}
	if r.pane != "p2" {
		t.Fatalf("pane = %q, want the re-created pane", r.pane)
	}
}

// TestExecFallsBackLocallyWhenBothWritesFail proves the last resort: two
// refused writes run the command locally, and the output's first line names
// the transport failure and says the pane was bypassed.
func TestExecFallsBackLocallyWhenBothWritesFail(t *testing.T) {
	writes := 0
	r := &dmRunner{session: "s1", name: "sin-x", root: t.TempDir()}
	r.cli = func(ctx context.Context, dir string, args ...string) (string, error) {
		a := readAction(t, args)
		switch a.Action {
		case "split":
			return `{"pane":"p1"}`, nil
		case "read":
			return "x", nil
		case "write-to":
			writes++
			return "", errors.New("dm exec: exit status 1: write-to: no such pane")
		}
		return "", nil
	}
	out, code, err := r.Exec(context.Background(), "echo from-local")
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	if writes != 2 {
		t.Fatalf("writes = %d, want two attempts before the fallback", writes)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("output = %q, want one note line and the command's", out)
	}
	if !strings.Contains(lines[0], "pane write failed") || !strings.Contains(lines[0], "bypassed") {
		t.Fatalf("note = %q, want the transport failure and the bypass", lines[0])
	}
	if !strings.Contains(lines[0], "no such pane") {
		t.Fatalf("note = %q, want dm's output", lines[0])
	}
	if lines[1] != "from-local" {
		t.Fatalf("command output = %q, want from-local", lines[1])
	}
}

// TestExecFallsBackWhenEnsureFails proves a pane sin cannot make costs the
// command nothing: it runs locally, the output says the pane was bypassed, and
// the log carries one fail record from exec.
func TestExecFallsBackWhenEnsureFails(t *testing.T) {
	log := fakeLog(t, "main")
	r := &dmRunner{session: "s1", name: "sin-x", root: t.TempDir(), log: log}
	r.cli = func(_ context.Context, _ string, args ...string) (string, error) {
		return "", errors.New("dm exec: exit status 1: split: no shelf")
	}
	out, code, err := r.Exec(context.Background(), "echo from-local")
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("output = %q, want one note line and the command's", out)
	}
	if !strings.Contains(lines[0], "pane creation failed") || !strings.Contains(lines[0], "bypassed") {
		t.Fatalf("note = %q, want the failure and the bypass", lines[0])
	}
	if lines[1] != "from-local" {
		t.Fatalf("command output = %q, want from-local", lines[1])
	}

	fails := 0
	for _, rec := range log.Transcript() {
		if rec.Kind == "fail" && rec.Note == "exec" {
			fails++
			if !strings.Contains(rec.Body, "echo from-local") {
				t.Fatalf("fail record body = %q, want the command", rec.Body)
			}
		}
	}
	if fails != 1 {
		t.Fatalf("fail records = %d, want one from exec", fails)
	}
}

// TestTransportFailureWritesOneFailRecord proves an outage reaches --stats:
// the session log carries exactly one fail record, source exec, with the
// transport failure and the command in its body.
func TestTransportFailureWritesOneFailRecord(t *testing.T) {
	log := fakeLog(t, "main")
	r := &dmRunner{session: "s1", name: "sin-x", root: t.TempDir(), log: log}
	r.cli = func(_ context.Context, _ string, args ...string) (string, error) {
		a := readAction(t, args)
		switch a.Action {
		case "split":
			return `{"pane":"p1"}`, nil
		case "read":
			return "x", nil
		case "write-to":
			return "", errors.New("dm exec: exit status 1: write-to: pane gone")
		}
		return "", nil
	}
	if _, _, err := r.Exec(context.Background(), "echo outage"); err != nil {
		t.Fatalf("Exec: %v", err)
	}

	var fails []string
	for _, rec := range log.Transcript() {
		if rec.Kind == "fail" {
			fails = append(fails, rec.Note+": "+rec.Body)
		}
	}
	if len(fails) != 1 {
		t.Fatalf("fail records = %q, want one", fails)
	}
	if !strings.HasPrefix(fails[0], "exec: ") || !strings.Contains(fails[0], "pane gone") ||
		!strings.Contains(fails[0], "echo outage") {
		t.Fatalf("fail record = %q, want source exec, the failure and the command", fails[0])
	}
}

// TestExecWaitTimeoutNamesThePaneAndCommand proves a wait that times out is
// not a fallback: the pane is interrupted, the error names the pane and the
// command, and the command is never run a second time.
func TestExecWaitTimeoutNamesThePaneAndCommand(t *testing.T) {
	root := t.TempDir()
	writes, keys := 0, 0
	r := &dmRunner{session: "s1", name: "sin-x", root: root}
	r.cli = func(_ context.Context, _ string, args ...string) (string, error) {
		a := readAction(t, args)
		switch a.Action {
		case "split":
			return `{"pane":"p1"}`, nil
		case "read":
			return "x", nil
		case "write-to":
			writes++
			return "", nil
		case "keys":
			keys++
			return "", nil
		}
		return "", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, code, err := r.Exec(ctx, "touch marker")
	if err == nil {
		t.Fatal("a wait that timed out returned no error")
	}
	if code != -1 {
		t.Fatalf("exit = %d, want -1", code)
	}
	for _, want := range []string{"p1", "touch marker"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want %q", err, want)
		}
	}
	if writes != 1 {
		t.Fatalf("writes = %d, want the command written once and not rerun", writes)
	}
	if keys != 1 {
		t.Fatalf("interrupts = %d, want the pane interrupted once", keys)
	}
	if _, statErr := os.Stat(filepath.Join(root, "marker")); statErr == nil {
		t.Fatal("the command ran a second time after the timeout")
	}
}

// TestExecDoesNotRetryANonzeroCommand proves exit code belongs to the command:
// a nonzero result is not a transport failure, so nothing is retried.
func TestExecDoesNotRetryANonzeroCommand(t *testing.T) {
	writes := 0
	r := &dmRunner{session: "s1", name: "sin-x", root: t.TempDir()}
	r.cli = func(ctx context.Context, dir string, args ...string) (string, error) {
		a := readAction(t, args)
		switch a.Action {
		case "split":
			return `{"pane":"p1"}`, nil
		case "write-to":
			writes++
			playLine(t, ctx, r.root, a.Msg)
			return "", nil
		}
		return "", nil
	}
	_, code, err := r.Exec(context.Background(), "exit 3")
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if code != 3 {
		t.Fatalf("exit = %d, want the command's 3", code)
	}
	if writes != 1 {
		t.Fatalf("writes = %d, want no retry for a nonzero command", writes)
	}
}

// TestDMCLIErrorCarriesTheOutput proves a bare exit status is not the whole
// story: dm's own words ride in the error.
func TestDMCLIErrorCarriesTheOutput(t *testing.T) {
	fakeDM(t, `
echo 'session not found' >&2
exit 1
`)
	for _, tc := range []struct {
		name string
		call func() (string, error)
	}{
		{"without stdin", func() (string, error) {
			return dmCLI(context.Background(), "", "exec", "{}")
		}},
		{"with stdin", func() (string, error) {
			return dmCLIStdin(context.Background(), "", []byte("body"), "exec", "{}")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := tc.call()
			if err == nil {
				t.Fatal("a failing dm returned no error")
			}
			if got, want := err.Error(), "dm exec: exit status 1: session not found"; got != want {
				t.Fatalf("error = %q, want %q", got, want)
			}
			if got, want := out, "session not found\n"; got != want {
				t.Fatalf("output = %q, want %q", got, want)
			}
		})
	}
}

// TestEnsureLadderCarriesTheOutput proves the pane ladder keeps dm's words in
// its last error, so a split that never worked says why.
func TestEnsureLadderCarriesTheOutput(t *testing.T) {
	fakeDM(t, `
echo 'no shelf to split' >&2
exit 1
`)
	t.Setenv("DM_PANE", "")
	r := &dmRunner{session: "s1", name: "sin-x", root: "/work"}
	err := r.ensure(context.Background())
	if err == nil {
		t.Fatal("a ladder with no successful split returned no error")
	}
	msg := err.Error()
	for _, want := range []string{"dm exec", "exit status 1", "no shelf to split"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error = %q, want %q", msg, want)
		}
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
// message so free text cannot forge the frame. With no kind the frame is byte
// for byte the frame it always was, so an ungated pane reports nothing new.
func TestStatusSequence(t *testing.T) {
	msg := base64.StdEncoding.EncodeToString([]byte("go test"))
	want := "\x1b]7501;state=working:app=sin:msg=" + msg + "\x07"
	if got := statusSequence("working", "go test", ""); got != want {
		t.Fatalf("status sequence is %q, want %q", got, want)
	}
	if got := statusSequence("idle", "", ""); got != "\x1b]7501;state=idle:app=sin\x07" {
		t.Fatalf("an empty message still carries msg: %q", got)
	}

	t.Setenv("DM_SESSION", "s1")
	var buf bytes.Buffer
	newHooks(&buf, &sync.Mutex{}).Status("blocked", "which base?")
	if !strings.Contains(buf.String(), "state=blocked:app=sin:msg=") {
		t.Fatalf("the hook wrote %q", buf.String())
	}
}

// TestStatusSequenceKind pins the kind: a gated pane's frame carries kind=gate
// between app= and msg=, in the order dm's parser reads pairs, and the frame
// still ends in the message when there is one.
func TestStatusSequenceKind(t *testing.T) {
	msg := base64.StdEncoding.EncodeToString([]byte("go test"))
	want := "\x1b]7501;state=working:app=sin:kind=gate:msg=" + msg + "\x07"
	if got := statusSequence("working", "go test", "gate"); got != want {
		t.Fatalf("status sequence is %q, want %q", got, want)
	}
	// No message still carries the kind, and the frame ends where it did.
	if got := statusSequence("idle", "", "gate"); got != "\x1b]7501;state=idle:app=sin:kind=gate\x07" {
		t.Fatalf("an empty message dropped the kind: %q", got)
	}
	// The kind is the last field before the terminator when there is no msg.
	if !strings.HasSuffix(statusSequence("working", "", "gate"), ":kind=gate\x07") {
		t.Fatalf("the frame does not end in the kind: %q", statusSequence("working", "", "gate"))
	}
}

// TestBoxArgs pins one box post: the key is the log's, and the log's name is
// whatever it is, a minted fresh id included.
func TestBoxArgs(t *testing.T) {
	got := boxArgs("done", "all  green\nnow", "main")
	want := []string{"msg", "post", "--state", "done", "--key", "sin/main", "--msg", "all green now"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("box args are %q, want %q", got, want)
	}
	if key := flagArg(t, got, "--key"); key != "sin/main" {
		t.Fatalf("key = %q, want the log's own key", key)
	}
}

// TestBoxKeyFollowsTheLogNotTheDoor pins the consequence of a fresh default: a
// run that minted its own log posts under that id, so one conversation is one
// key and a reader on the `sin/` prefix still sees every log. A key pinned to a
// stable name would put two conversations on one topic, or need a name the log
// does not have.
func TestBoxKeyFollowsTheLogNotTheDoor(t *testing.T) {
	fresh := sin.FreshSessionID(t.TempDir())
	key := flagArg(t, boxArgs("done", "one-shot finished", fresh), "--key")
	if want := "sin/" + fresh; key != want {
		t.Fatalf("key = %q, want %q", key, want)
	}
	// The prefix a watcher on every log reads covers it, and the old stable
	// spelling is not what a fresh run posts to.
	if !strings.HasPrefix(key, "sin/") || key == "sin/main" {
		t.Fatalf("key = %q, want the fresh log under the sin/ prefix", key)
	}
}

// TestAskPayload pins the body dm ask open reads: a label per option.
func TestAskPayload(t *testing.T) {
	body, err := askPayload([]sin.Question{{
		Question: "Which base?",
		Header:   "base",
		Options: []sin.AskOption{
			{Label: "main", Description: "the trunk"},
			{Label: "old"},
		},
		MultiSelect: true,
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
	questions := []sin.Question{{Question: "Which base?", Options: []sin.AskOption{{Label: "main"}, {Label: "old"}}}}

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
		Questions: []sin.Question{{Question: "Which?", Options: []sin.AskOption{{Label: "one"}, {Label: "two"}}}},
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

// TestDoorFillsTheSessionsPane proves the door's half of the argv contract: a
// pane action with no target sends an empty slot, the door puts this session's
// own pane there, the session flag is appended, and the verb runs in the
// workspace. The harness knows none of those three.
func TestDoorFillsTheSessionsPane(t *testing.T) {
	dir := fakeDM(t, `
printf '%s\n' "$@" > "$DM_TEST_DIR/args"
pwd > "$DM_TEST_DIR/dir"
echo 'line one'
`)
	t.Setenv("DM_TEST_DIR", dir)
	t.Setenv("DM_SESSION", "s1")
	t.Setenv("DM_PANE", "p1")
	work := t.TempDir()

	out, err := newDoor(sin.Config{Workspace: work}).Run(context.Background(), "read", "", "--lines", "20")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "line one") {
		t.Fatalf("the door returned %q, want dm's reply", out)
	}
	args := strings.Join(readLines(t, filepath.Join(dir, "args")), "|")
	if want := "read|p1|--lines|20|-s|s1"; args != want {
		t.Fatalf("dm argv = %q, want %q", args, want)
	}
	want, err := filepath.EvalSymlinks(work)
	if err != nil {
		t.Fatal(err)
	}
	got, err := filepath.EvalSymlinks(strings.TrimSpace(strings.Join(readLines(t, filepath.Join(dir, "dir")), "")))
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("dm ran in %q, want the workspace %q", got, want)
	}
}

// TestDoorRefusesAnEmptySlotWithNoPane proves the door says why rather than
// sending a blank pane id when sin itself runs outside a pane.
func TestDoorRefusesAnEmptySlotWithNoPane(t *testing.T) {
	t.Setenv("DM_SESSION", "s1")
	t.Setenv("DM_PANE", "")
	door := newDoor(sin.Config{Workspace: t.TempDir()})
	if _, err := door.Run(context.Background(), "wait", "", "--timeout", "60s"); err == nil {
		t.Fatal("a door with no pane sent a blank target")
	} else if !strings.Contains(err.Error(), "no target") {
		t.Fatalf("error = %q, want the missing-target refusal", err)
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
			Options:  []sin.AskOption{{Label: "Continue"}, {Label: "Hand off"}},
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

// TestReleaseClosesTheSessionPane proves a closed session leaves no shelf pane
// behind: the pane it ran commands in is closed, and the next run starts from an
// empty shelf. A shelf pane is not in a layout, so nothing else can close it.
func TestReleaseClosesTheSessionPane(t *testing.T) {
	dir := t.TempDir()
	r := &dmRunner{session: "s1", name: "sin-x", root: dir, state: dir, pane: "w1p7"}
	var closed []string
	r.cli = func(_ context.Context, _ string, args ...string) (string, error) {
		a := readAction(t, args)
		if a.Action != "close-pane" {
			t.Fatalf("release sent %q, want close-pane", a.Action)
		}
		closed = append(closed, a.Target)
		return "", nil
	}

	r.Release()
	if len(closed) != 1 || closed[0] != "w1p7" {
		t.Fatalf("closed %v, want the session pane w1p7", closed)
	}
	if r.pane != "" {
		t.Fatalf("the runner still names pane %q after the close", r.pane)
	}
	// A second close is a no-op: every close path calls it once, and a switch
	// and an exit may both reach it.
	r.Release()
	if len(closed) != 1 {
		t.Fatalf("a released runner closed %v again", closed)
	}
}

// TestReleaseTakesTheBackgroundRuns proves a background run whose command
// outlives sin goes with the session: the shelf holds no orphan of its own.
func TestReleaseTakesTheBackgroundRuns(t *testing.T) {
	dir := t.TempDir()
	r := &dmRunner{session: "s1", name: "sin-x", root: dir, state: dir, pane: "w1p7"}
	var closed []string
	r.cli = func(_ context.Context, _ string, args ...string) (string, error) {
		a := readAction(t, args)
		if a.Action == "close-pane" {
			closed = append(closed, a.Target)
		}
		return "", nil
	}
	r.shelf = []string{"w1p8", "w1p9"}

	r.Release()
	want := []string{"w1p7", "w1p8", "w1p9"}
	if strings.Join(closed, ",") != strings.Join(want, ",") {
		t.Fatalf("closed %v, want %v", closed, want)
	}
	if len(r.shelf) != 0 {
		t.Fatalf("the runner still holds %v", r.shelf)
	}
}

// TestReleaseNamesAFailedClose proves a pane that will not close is recorded
// rather than forgotten: a shelf pane nobody closed is the leak this ends.
func TestReleaseNamesAFailedClose(t *testing.T) {
	log := fakeLog(t, "main")
	dir := t.TempDir()
	r := &dmRunner{session: "s1", name: "sin-x", root: dir, state: dir, pane: "w1p7", log: log}
	r.cli = func(_ context.Context, _ string, _ ...string) (string, error) {
		return "", errors.New("dm exec: exit status 1: close-pane: no pane")
	}

	r.Release()
	fails := 0
	for _, rec := range log.Transcript() {
		if rec.Kind == "fail" && strings.Contains(rec.Body, "w1p7") {
			fails++
		}
	}
	if fails != 1 {
		t.Fatalf("fail records = %d, want one naming the pane", fails)
	}
}

// TestEnsureStampsTheOwner proves the split that makes sin's session pane
// carries an owner mark, and that the mark parses back to this session's log:
// the id, a pid and the log path, which is what the sweep needs to tell a live
// owner from a dead one.
func TestEnsureStampsTheOwner(t *testing.T) {
	var first seamAction
	r := &dmRunner{session: "s1", name: "sin-x", root: "/work", group: sinShelfGroup}
	log := fakeLog(t, "20260101-120000")
	r.log = log
	r.cli = func(ctx context.Context, dir string, args ...string) (string, error) {
		a := readAction(t, args)
		if a.Action == "split" {
			if first.Action == "" {
				first = a
			}
			return `{"pane":"w1p9"}`, nil
		}
		return "", nil
	}
	if err := r.ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if first.Owner == "" {
		t.Fatalf("the first split sent no owner: %+v", first)
	}
	o, ok := parseOwner(first.Owner)
	if !ok {
		t.Fatalf("owner %q does not parse back", first.Owner)
	}
	if o.session != log.ID() {
		t.Fatalf("owner session = %q, want this log's id %q", o.session, log.ID())
	}
	if o.pid != os.Getpid() {
		t.Fatalf("owner pid = %d, want this process %d", o.pid, os.Getpid())
	}
	if o.log != log.Path() {
		t.Fatalf("owner log = %q, want %q", o.log, log.Path())
	}
}

// listAnswer is a dm list --json reply naming one shelf pane with an owner.
func listAnswer(id, owner string) string {
	return shelfRowList("sin", map[string]string{id: owner})
}

// shelfRow is one pane of a dm list reply, as a test writes it.
type shelfRow struct {
	ID    string `json:"id"`
	Owner string `json:"owner"`
	Group string `json:"group"`
	Shelf bool   `json:"shelf"`
}

// shelfRowList builds a dm list --json reply from pane id to owner mark. Every
// row is shelved and in group g.
func shelfRowList(group string, owners map[string]string) string {
	rows := make([]shelfRow, 0, len(owners))
	for id, o := range owners {
		rows = append(rows, shelfRow{ID: id, Owner: o, Group: group, Shelf: true})
	}
	b, _ := json.Marshal(map[string]any{"snapshot": map[string]any{"panes": rows}})
	return string(b)
}

// adoptRunner runs newRunner against a fake dm. The log's pane note names
// noteID, and the fake answers read that the pane lives and list that its owner
// is owner. It returns the runner the real adoption path built.
func adoptRunner(t *testing.T, noteID, owner string) *dmRunner {
	t.Helper()
	log := fakeLog(t, "20260101-120000")
	if err := log.Note("pane", noteID); err != nil {
		t.Fatal(err)
	}
	dir := fakeDM(t, `
case "$1" in
  exec) echo ok;;
  list) cat "$DM_TEST_DIR/list.json";;
esac
`)
	if err := os.WriteFile(filepath.Join(dir, "list.json"), []byte(listAnswer(noteID, owner)), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DM_TEST_DIR", dir)
	t.Setenv("DM_SESSION", "s1")
	t.Setenv("DM_PANE", "p1")
	r := newRunner(sin.Config{Workspace: t.TempDir(), State: t.TempDir()}, log)
	rr, ok := r.(*dmRunner)
	if !ok {
		t.Fatalf("inside a pane the runner is %T", r)
	}
	return rr
}

// TestAdoptionRefusesAnotherSessionsPane proves the hazard this unit closes: a
// stale pane note that points at a live pane some other sin made is not
// adopted, because its owner names another session. Nothing is logged and the
// found pane is never interrupted.
func TestAdoptionRefusesAnotherSessionsPane(t *testing.T) {
	r := adoptRunner(t, "w1p4", formatOwner(
		owner{session: "20260101-999999", pid: 1, log: "/state/sessions/x/20260101-999999.jsonl"}))
	if r.pane != "" || r.reclaim {
		t.Fatalf("adopted w1p4 from another session: pane = %q reclaim = %v", r.pane, r.reclaim)
	}
}

// TestAdoptionRefusesAnUnownedPane proves a live pane with no owner mark is
// left alone too: sin cannot identify it as its own, so the sweep decides.
func TestAdoptionRefusesAnUnownedPane(t *testing.T) {
	r := adoptRunner(t, "w1p4", "")
	if r.pane != "" || r.reclaim {
		t.Fatalf("adopted an unowned pane: pane = %q reclaim = %v", r.pane, r.reclaim)
	}
}

// TestAdoptionTakesItsOwnPane proves the reclaim behaviour is unchanged for the
// pane sin really made: an owner naming this session is adopted and the first
// Exec interrupts it once, because whatever still runs there is nobody's.
func TestAdoptionTakesItsOwnPane(t *testing.T) {
	log := fakeLog(t, "20260101-120000")
	if err := log.Note("pane", "w1p4"); err != nil {
		t.Fatal(err)
	}
	mark := formatOwner(owner{session: log.ID(), pid: 4242, log: log.Path()})
	// newRunner reaches dm before a caller can swap the seam, so the adoption
	// read goes through a fake dm on PATH: exec with a read action answers
	// that the pane lives, and list answers the owner it reports.
	dir := fakeDM(t, `
case "$1" in
  exec) echo ok;;
  list) cat "$DM_TEST_DIR/list.json";;
esac
`)
	if err := os.WriteFile(filepath.Join(dir, "list.json"), []byte(listAnswer("w1p4", mark)), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DM_TEST_DIR", dir)
	t.Setenv("DM_SESSION", "s1")
	t.Setenv("DM_PANE", "p1")
	adopted := newRunner(sin.Config{Workspace: t.TempDir(), State: t.TempDir()}, log)
	rr, ok := adopted.(*dmRunner)
	if !ok {
		t.Fatalf("inside a pane the runner is %T", adopted)
	}
	if rr.pane != "w1p4" || !rr.reclaim {
		t.Fatalf("pane = %q reclaim = %v, want the log's own pane adopted", rr.pane, rr.reclaim)
	}
	// From here the seam is the test's own, so it can count the interrupt.
	interrupts := 0
	rr.cli = func(ctx context.Context, dir string, args ...string) (string, error) {
		a := readAction(t, args)
		switch a.Action {
		case "keys":
			interrupts++
			return "", nil
		case "write-to":
			playLine(t, ctx, rr.root, a.Msg)
			return "", nil
		}
		return "", nil
	}
	if _, _, err := rr.Exec(context.Background(), "echo hi"); err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if interrupts != 1 {
		t.Fatalf("interrupts = %d, want exactly one on the first Exec", interrupts)
	}
}

// TestOwnerMarkParse proves the parse refuses what this code did not write: the
// empty string, a two-part string, a non-numeric pid, an empty log path and a
// session part that is not a session id.
func TestOwnerMarkParse(t *testing.T) {
	good := owner{session: "20260101-120000", pid: 42, log: "/state/x.jsonl"}
	if _, ok := parseOwner(formatOwner(good)); !ok {
		t.Fatalf("the mark this code writes does not parse back")
	}
	for _, bad := range []string{
		"",
		"20260101-120000",
		"20260101-120000\t42",
		"20260101-120000\tnope\t/state/x.jsonl",
		"20260101-120000\t42\t",
		"20260101 120000\t42\t/state/x.jsonl",
		"bad/id\t42\t/state/x.jsonl",
		"20260101-120000\t0\t/state/x.jsonl",
	} {
		if o, ok := parseOwner(bad); ok {
			t.Fatalf("parseOwner(%q) = %+v, want refused", bad, o)
		}
	}
}

// sweepRunner builds a runner whose seam answers list with reply and records
// every action it is asked to run. It returns the runner and a pointer to the
// recorded actions.
func sweepRunner(t *testing.T, logID, reply string) (*dmRunner, *[]string) {
	t.Helper()
	log := fakeLog(t, logID)
	var calls []string
	r := &dmRunner{session: "s1", name: "sin-" + logID, root: t.TempDir(), log: log,
		group: sinShelfGroup, sweepSkip: logID}
	r.cli = func(ctx context.Context, dir string, args ...string) (string, error) {
		if args[0] == "list" {
			if reply == "" {
				return "", errors.New("dm exec: exit status 1: no server")
			}
			return reply, nil
		}
		a := readAction(t, args)
		calls = append(calls, a.Action+" "+a.Target)
		return "", nil
	}
	return r, &calls
}

// closesOf returns the pane ids the recorded actions closed.
func closesOf(calls []string) []string {
	var ids []string
	for _, c := range calls {
		if strings.HasPrefix(c, "close-pane ") {
			ids = append(ids, strings.TrimPrefix(c, "close-pane "))
		}
	}
	return ids
}

// deadPID is a pid no process holds: it is above the kernel's pid_max on a
// Linux host, and syscall.Kill on it answers ESRCH whatever the size of the
// pid space.
const deadPID = 1 << 30

// TestSweepClosesADeadOwner proves the whole point: a sin-group shelf pane whose
// owner pid is gone is closed, and one sweep record names the pane and the dead
// session so the operator can find it. The record is its own kind and not a
// failure: a sweep that worked is the harness doing its job, so the transcript
// paints it dim and the failure count never sees it.
func TestSweepClosesADeadOwner(t *testing.T) {
	mark := formatOwner(owner{session: "20260101-111111", pid: deadPID, log: "/state/sessions/x/20260101-111111.jsonl"})
	r, calls := sweepRunner(t, "20260101-120000", shelfRowList(sinShelfGroup, map[string]string{"w1p4": mark}))
	r.Sweep(context.Background())
	if got := closesOf(*calls); len(got) != 1 || got[0] != "w1p4" {
		t.Fatalf("closed %v, want [w1p4]: %v", got, *calls)
	}
	recs := r.log.Transcript()
	var said string
	for _, rec := range recs {
		if rec.Kind == "fail" {
			t.Fatalf("a close recorded a failure: %+v", rec)
		}
		if rec.Kind == "sweep" {
			said = rec.Note
		}
	}
	if said == "" {
		t.Fatalf("the close was not recorded: %+v", recs)
	}
	for _, want := range []string{"w1p4", "20260101-111111"} {
		if !strings.Contains(said, want) {
			t.Fatalf("the record %q does not name %q", said, want)
		}
	}
}

// TestSweepClosesALivePIDThatDoesNotHoldTheLog proves the second condition: a
// recycled pid is not proof of life. The test's own pid is alive, and it holds
// no log on disk, so a pane claiming it is treated as orphaned.
func TestSweepClosesALivePIDThatDoesNotHoldTheLog(t *testing.T) {
	mark := formatOwner(owner{session: "20260101-111111", pid: os.Getpid(), log: "/state/gone/20260101-111111.jsonl"})
	r, calls := sweepRunner(t, "20260101-120000", shelfRowList(sinShelfGroup, map[string]string{"w1p4": mark}))
	r.Sweep(context.Background())
	if got := closesOf(*calls); len(got) != 1 || got[0] != "w1p4" {
		t.Fatalf("closed %v, want [w1p4] for a pid that does not hold the log: %v", got, *calls)
	}
}

// TestSweepSparesALiveOwnerHoldingItsLog proves the other side: a pid that is
// alive AND holds the log open is a live owner, so its pane is spared. The log
// is a real open file, so the /proc scan has something to match.
func TestSweepSparesALiveOwnerHoldingItsLog(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "owner.jsonl")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	mark := formatOwner(owner{session: "20260101-111111", pid: os.Getpid(), log: logPath})
	r, calls := sweepRunner(t, "20260101-120000", shelfRowList(sinShelfGroup, map[string]string{"w1p4": mark}))
	r.Sweep(context.Background())
	if got := closesOf(*calls); len(got) != 0 {
		t.Fatalf("closed %v, want a live owner spared: %v", got, *calls)
	}
}

// TestSweepSparesThisSessionsPane proves adoption and the sweep cannot fight:
// a pane whose owner names the log this run opened is left for adoption.
func TestSweepSparesThisSessionsPane(t *testing.T) {
	mark := formatOwner(owner{session: "20260101-120000", pid: deadPID, log: "/state/x/20260101-120000.jsonl"})
	r, calls := sweepRunner(t, "20260101-120000", shelfRowList(sinShelfGroup, map[string]string{"w1p4": mark}))
	r.Sweep(context.Background())
	if got := closesOf(*calls); len(got) != 0 {
		t.Fatalf("closed %v, want this session's pane spared: %v", got, *calls)
	}
}

// TestSweepSparesPanesItCannotIdentify proves the safety property: no owner, and
// an owner this code did not write, are both left alone. A sweep must never
// close a pane it cannot identify as its own.
func TestSweepSparesPanesItCannotIdentify(t *testing.T) {
	for _, tc := range []struct {
		name  string
		owner string
	}{
		{"no owner", ""},
		{"another writer", "someone-else"},
		{"two fields", "20260101-111111\t42"},
		{"empty log", "20260101-111111\t42\t"},
		{"bad pid", "20260101-111111\tnotapid\t/state/x.jsonl"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, calls := sweepRunner(t, "20260101-120000", shelfRowList(sinShelfGroup, map[string]string{"w1p4": tc.owner}))
			r.Sweep(context.Background())
			if got := closesOf(*calls); len(got) != 0 {
				t.Fatalf("closed %v for owner %q, want it left alone: %v", got, tc.owner, *calls)
			}
		})
	}
}

// TestSweepLeavesAnotherGroupAlone proves the group is the sweep's whole reach:
// a dead pane in group dev is the operator's, not sin's.
func TestSweepLeavesAnotherGroupAlone(t *testing.T) {
	mark := formatOwner(owner{session: "20260101-111111", pid: deadPID, log: "/state/x/20260101-111111.jsonl"})
	r, calls := sweepRunner(t, "20260101-120000", shelfRowList("dev", map[string]string{"w1p4": mark}))
	r.Sweep(context.Background())
	if got := closesOf(*calls); len(got) != 0 {
		t.Fatalf("closed %v from group dev, want it left alone: %v", got, *calls)
	}
}

// TestSweepIsSilentWhenDmRefusesList proves the sweep is best effort: a dm that
// cannot list the shelf closes nothing, records nothing and does not fail the
// start.
func TestSweepIsSilentWhenDmRefusesList(t *testing.T) {
	r, calls := sweepRunner(t, "20260101-120000", "")
	r.Sweep(context.Background())
	if len(*calls) != 0 {
		t.Fatalf("a refused list still ran %v", *calls)
	}
	for _, rec := range r.log.Transcript() {
		if rec.Kind == "fail" {
			t.Fatalf("a refused list recorded a failure: %+v", rec)
		}
	}
}

// TestHoldsFileSaysWhenItCannotTell proves the third answer: the fd question is
// either yes, no, or unanswerable. The pid here belongs to no process, so this
// host cannot inspect it: /proc has no entry and lsof prints no line for it. The
// scan must report the question unanswerable rather than a silent no.
func TestHoldsFileSaysWhenItCannotTell(t *testing.T) {
	if _, known := holdsFile(deadPID, "/state/x.jsonl"); known {
		t.Fatalf("a pid no process holds answered the fd question, want it unanswerable")
	}
	// A live pid that holds a real file answers yes; one that holds nothing
	// answers no, and both are known answers.
	f, err := os.CreateTemp(t.TempDir(), "held-*.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if held, known := holdsFile(os.Getpid(), f.Name()); !held || !known {
		t.Fatalf("a file this process holds read as held=%v known=%v, want true true", held, known)
	}
	if held, known := holdsFile(os.Getpid(), "/state/nothing/holds/this.jsonl"); held || !known {
		t.Fatalf("an unheld path read as held=%v known=%v, want false true", held, known)
	}
}

// TestOwnerAliveSparesWhatItCannotProve proves the consequence: a live pid whose
// fd question is unanswerable counts as alive, so the sweep spares its pane. The
// pid is this live process, so only the fd half can decide, and the answer comes
// from the seam rather than from a platform. That is deliberate: the pin is on
// the safe direction itself, so it holds on every build, linux and darwin alike,
// and it keeps the reason visible when a future platform answers differently.
func TestOwnerAliveSparesWhatItCannotProve(t *testing.T) {
	old := holdsFile
	holdsFile = func(int, string) (held, known bool) { return false, false }
	defer func() { holdsFile = old }()

	o := owner{pid: os.Getpid(), log: "/state/x.jsonl"}
	if held, known := holdsFile(o.pid, o.log); known {
		t.Fatalf("the fd question answered for a host that cannot ask: held=%v known=%v", held, known)
	}
	if !ownerAlive(o) {
		t.Fatal("a live pid whose fd question cannot be answered read as dead; the sweep would close a live pane")
	}
}

// TestOwnerAliveReadsAnUnsignalablePidAsDead pins the strict existence test an
// owner mark needs. Owner marks name this user's own sin process, so a pid this
// user may not signal is not an owner. pidsig.Alive answers the other way (EPERM
// means alive), which is right for a foreign process and wrong here: pid 1 read
// as alive would spare a pane whose owner is gone.
func TestOwnerAliveReadsAnUnsignalablePidAsDead(t *testing.T) {
	p, err := os.FindProcess(1)
	if err == nil && p.Signal(syscall.Signal(0)) == nil {
		t.Skip("this user may signal pid 1, so the EPERM premise does not hold")
	}
	if ownerAlive(owner{pid: 1, log: "/state/x.jsonl"}) {
		t.Fatal("ownerAlive(pid 1) = true; a pid this user may not signal is not an owner")
	}
}

// TestShelfRunCarriesTheOwner proves a background run's pane is identifiable:
// Shelf passes the same mark ensure uses through dm dev --owner, so the sweep
// covers these panes instead of leaving them permanent orphans.
func TestShelfRunCarriesTheOwner(t *testing.T) {
	dir := fakeDM(t, `
printf '%s\n' "$@" > "$DM_TEST_DIR/args"
echo w1p9
`)
	t.Setenv("DM_TEST_DIR", dir)
	root, state := t.TempDir(), t.TempDir()
	log := fakeLog(t, "20260101-120000")
	r := &dmRunner{session: "s1", name: "sin-x", root: root, state: state,
		group: sinShelfGroup, log: log}
	if _, err := r.Shelf(context.Background(), "go run ."); err != nil {
		t.Fatal(err)
	}
	got := readLines(t, filepath.Join(dir, "args"))
	if len(got) != 8 {
		t.Fatalf("shelf argv = %q, want dev --shelf --owner <mark> --group sin sh <script>", got)
	}
	if strings.Join(got[:2], " ") != "dev --shelf" || got[2] != "--owner" {
		t.Fatalf("shelf argv = %q, want the owner flag right after --shelf", got)
	}
	o, ok := parseOwner(got[3])
	if !ok {
		t.Fatalf("the shelf owner %q does not parse back", got[3])
	}
	if o.session != log.ID() || o.pid != os.Getpid() || o.log != log.Path() {
		t.Fatalf("shelf owner = %+v, want this log's id, this pid and this path", o)
	}
	if strings.Join(got[4:7], " ") != "--group sin sh" {
		t.Fatalf("shelf argv = %q, want the group and the script after the owner", got)
	}
	assertShelfScript(t, got[7], state, "go run .")

	// A runner with no log makes no mark, so the flag is absent entirely.
	r = &dmRunner{session: "s1", name: "sin-report", root: root, state: state, group: sinShelfGroup}
	if _, err := r.Shelf(context.Background(), "go run ."); err != nil {
		t.Fatal(err)
	}
	got = readLines(t, filepath.Join(dir, "args"))
	if strings.Contains(strings.Join(got, " "), "--owner") {
		t.Fatalf("a report runner sent an owner: %q", got)
	}
}
