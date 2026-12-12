package sinview

// The command's switches as the loop reads them.

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dm/internal/osc"
	"dm/internal/sin"
)

// TestRoundFlagReachesTheLoop proves the command's allowance travels into the
// loop's options, and that an absent flag leaves the config to decide: zero is
// the absent mark, never a second meaning for a turn of no rounds.
func TestRoundFlagReachesTheLoop(t *testing.T) {
	cfg := sin.Config{Workspace: t.TempDir(), Rounds: 9}
	if got := agentOptions(cfg, Options{Rounds: 3}, nil).Rounds; got != 3 {
		t.Fatalf("Rounds = %d, want the flag's 3", got)
	}
	if got := agentOptions(cfg, Options{}, nil).Rounds; got != 0 {
		t.Fatalf("Rounds = %d, want zero so the config decides", got)
	}
}

// gitAt runs one git command in dir and returns its trimmed output.
func gitAt(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// TestResumeLineReachesStderr proves the live door carries the resume line: a
// fresh session records the tree and says nothing, a moved HEAD prints one line,
// and the model's prompt gains the paragraph. It builds a real repository, so
// the git the harness runs is the git the operator runs.
func TestResumeLineReachesStderr(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	t.Setenv("DM_SESSION", "")
	t.Setenv("DM_PANE", "")

	repo := t.TempDir()
	gitAt(t, repo, "init", "-q", "-b", "main")
	gitAt(t, repo, "config", "user.email", "test@example.com")
	gitAt(t, repo, "config", "user.name", "test")
	gitAt(t, repo, "commit", "-q", "--allow-empty", "-m", "one")
	first := gitAt(t, repo, "rev-parse", "HEAD")

	cfg := sin.Config{Workspace: repo, State: t.TempDir()}
	sessions, err := sin.SessionRoot(cfg.State, cfg.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	w := agentWiring{buf: &streamBuffer{}, mu: &sync.Mutex{}}

	// The first open records the tree and prints nothing: there is no earlier
	// run to compare with.
	var fresh bytes.Buffer
	openedFirst, err := openFor(cfg, sessions, Options{ErrOut: &fresh}, "resume", w)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Len() != 0 {
		t.Fatalf("a fresh session printed %q", fresh.String())
	}
	if openedFirst.agent.(interface{ Session() *sin.Session }).Session().LastNote("session") == "" {
		t.Fatal("a fresh session recorded no session note")
	}

	gitAt(t, repo, "commit", "-q", "--allow-empty", "-m", "two")
	second := gitAt(t, repo, "rev-parse", "HEAD")

	var moved bytes.Buffer
	openedAgain, err := openFor(cfg, sessions, Options{ErrOut: &moved}, "resume", w)
	if err != nil {
		t.Fatal(err)
	}
	line := moved.String()
	if !strings.HasPrefix(line, "sin: resumed:") {
		t.Fatalf("stderr = %q, want one resumed line", line)
	}
	if !strings.Contains(line, first[:7]) || !strings.Contains(line, second[:7]) {
		t.Fatalf("line %q does not name both HEADs", line)
	}
	if strings.Count(line, "\n") != 1 {
		t.Fatalf("stderr = %q, want exactly one line", line)
	}
	if !strings.Contains(openedAgain.agent.(interface{ Prompts() sin.Prompts }).Prompts().System, "Re-read a file before you edit it") {
		t.Fatal("the prompt does not carry the resume paragraph")
	}
}

// TestOpenReportsTheSessionToThePane proves a run inside a pane names the log it
// writes, and that dm decodes the frame back to that path: dm web draws the
// session instead of the screen only because this report lands.
func TestOpenReportsTheSessionToThePane(t *testing.T) {
	t.Setenv("DM_SESSION", "s1")
	t.Setenv("DM_PANE", "w1p1")
	cfg := sin.Config{Workspace: t.TempDir(), State: t.TempDir()}
	sessions, err := sin.SessionRoot(cfg.State, cfg.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	w := agentWiring{buf: &streamBuffer{}, mu: &sync.Mutex{}}

	var out bytes.Buffer
	sess, err := openFor(cfg, sessions, Options{Out: &out, ErrOut: io.Discard}, "report", w)
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := sess.agent.(interface{ Close() error }); ok {
		defer func() { _ = c.Close() }()
	}
	defer func() { _ = sess.log.Close() }()

	frame := out.String()
	if !strings.HasPrefix(frame, "\x1b]7502;") || !strings.HasSuffix(frame, "\x07") {
		t.Fatalf("out = %q, want one OSC 7502 frame", frame)
	}
	body := strings.TrimSuffix(strings.TrimPrefix(frame, "\x1b]7502;"), "\x07")
	got, outcome := osc.ParseSession(body)
	if outcome != osc.SessionSet {
		t.Fatalf("outcome = %v, want the session set", outcome)
	}
	if got.File != sess.log.Path() || got.ID != "report" {
		t.Fatalf("decoded = %+v, want %s and report", got, sess.log.Path())
	}
}

// TestOpenOutsideAPaneReportsNothing proves the report is for the host: a run
// with no dm session behind it writes no frame the screen would have to strip.
func TestOpenOutsideAPaneReportsNothing(t *testing.T) {
	t.Setenv("DM_SESSION", "")
	cfg := sin.Config{Workspace: t.TempDir(), State: t.TempDir()}
	sessions, err := sin.SessionRoot(cfg.State, cfg.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	w := agentWiring{buf: &streamBuffer{}, mu: &sync.Mutex{}}

	var out bytes.Buffer
	sess, err := openFor(cfg, sessions, Options{Out: &out, ErrOut: io.Discard}, "quiet", w)
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := sess.agent.(interface{ Close() error }); ok {
		defer func() { _ = c.Close() }()
	}
	defer func() { _ = sess.log.Close() }()
	if out.Len() != 0 {
		t.Fatalf("out = %q, want nothing outside a pane", out.String())
	}
}

// TestOpenForWiresTheReloader proves the loop the view drives is the reloading
// wrapper, so every line the operator types reads the settings file again. It
// also proves the wrapper keeps the doors the view asserts: a wrapper that hid
// one would drop steer, fold, prompts, notes or close in silence.
func TestOpenForWiresTheReloader(t *testing.T) {
	t.Setenv("DM_SESSION", "")
	t.Setenv("DM_PANE", "")

	cfg := sin.Config{Workspace: t.TempDir(), State: t.TempDir()}
	sessions, err := sin.SessionRoot(cfg.State, cfg.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	w := agentWiring{buf: &streamBuffer{}, mu: &sync.Mutex{}}
	o, err := openFor(cfg, sessions, Options{}, "reload-wiring", w)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = o.log.Close() })
	if o.release != nil {
		t.Cleanup(o.release)
	}

	loop, ok := o.agent.(*reloadingChat)
	if !ok {
		t.Fatalf("the view's loop is %T, want the reloading wrapper", o.agent)
	}
	if loop.caps == nil {
		t.Fatal("the loop carries no reloader, so no turn would read the file")
	}
	for name, door := range map[string]any{
		"steer":      any(loop).(steerer),
		"follow-up":  any(loop).(followUpper),
		"take":       any(loop).(taker),
		"queue":      any(loop).(queuer),
		"fold":       any(loop).(folder),
		"prompts":    any(loop).(promptter),
		"close":      any(loop).(closer),
		"tool notes": any(loop).(noted),
	} {
		if door == nil {
			t.Fatalf("the wrapper lost the %s door", name)
		}
	}
}

// TestSweepRunsOnceAtTheFirstOpen proves the wiring, not only the method: the
// first session a run opens sweeps the shelf and the second does not, so a /new
// does not re-walk it. The fake dm records every list call.
func TestSweepRunsOnceAtTheFirstOpen(t *testing.T) {
	dir := fakeDM(t, `
case "$1" in
  list) echo hit >> "$DM_TEST_DIR/hits"; cat "$DM_TEST_DIR/list.json";;
  exec) echo ok;;
esac
`)
	mark := formatOwner(owner{session: "20260101-111111", pid: deadPID, log: "/state/x/20260101-111111.jsonl"})
	if err := os.WriteFile(filepath.Join(dir, "list.json"),
		[]byte(shelfRowList(sinShelfGroup, map[string]string{"w1p4": mark})), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DM_TEST_DIR", dir)
	t.Setenv("DM_SESSION", "s1")
	t.Setenv("DM_PANE", "p1")
	resetSweepOnce()

	cfg := sin.Config{Workspace: t.TempDir(), State: t.TempDir()}
	sessions, err := sin.SessionRoot(cfg.State, cfg.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"first", "second"} {
		o, err := openFor(cfg, sessions, Options{Out: io.Discard, ErrOut: io.Discard}, id, agentWiring{})
		if err != nil {
			t.Fatalf("open %s: %v", id, err)
		}
		o.log.Close()
	}

	b, err := os.ReadFile(filepath.Join(dir, "hits"))
	if err != nil {
		t.Fatalf("the sweep never listed the shelf: %v", err)
	}
	if got := strings.Count(string(b), "hit"); got != 1 {
		t.Fatalf("the shelf was listed %d times for two opens, want once per process", got)
	}
}
