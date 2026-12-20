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
	"time"

	"dm/internal/osc"
	"dm/internal/sin"
	"dm/internal/testutil"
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

// gitAt runs one git command in dir and returns its trimmed output. The child
// gets testutil.GitEnv's environment, which points GIT_CONFIG_GLOBAL at
// /dev/null: a host commit.gpgsign = true would otherwise make every commit
// here wait on a signing key the test has no business touching.
func gitAt(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = testutil.GitEnv()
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
	t.Cleanup(func() {
		if err := o.log.Close(); err != nil {
			t.Errorf("close the log: %v", err)
		}
	})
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
		if err := o.log.Close(); err != nil {
			t.Fatalf("close %s: %v", id, err)
		}
	}

	b, err := os.ReadFile(filepath.Join(dir, "hits"))
	if err != nil {
		t.Fatalf("the sweep never listed the shelf: %v", err)
	}
	if got := strings.Count(string(b), "hit"); got != 1 {
		t.Fatalf("the shelf was listed %d times for two opens, want once per process", got)
	}
}

// TestPruneOptionsSpareTheLogsTheDoorsOffer proves the two exemptions the two
// doors need, driving pruneOptions itself rather than a copy of the keep list it
// builds. The bare `--resume` door has opened no log, and its picker fills from
// the workspace directory, so every log in that directory has to survive; a
// named session's own log, page and scratch directory have to survive too.
func TestPruneOptionsSpareTheLogsTheDoorsOffer(t *testing.T) {
	state := t.TempDir()
	cfg := sin.Config{Workspace: t.TempDir(), State: state, StateDaysKept: 30}
	sessions, err := sin.SessionRoot(cfg.State, cfg.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC)
	old := now.Add(-90 * 24 * time.Hour)

	// Two old logs in this run's workspace: the picker offers both on the bare
	// resume door, and the named door writes a third.
	logs := []string{
		filepath.Join(sessions, "20250101-000000.jsonl"),
		filepath.Join(sessions, "20250102-000000.jsonl"),
	}
	for _, p := range logs {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	// An old log in another workspace, which both doors must still prune.
	other := filepath.Join(state, "sessions", "--elsewhere--", "20250101-000000.jsonl")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(other, old, old); err != nil {
		t.Fatal(err)
	}

	// The bare --resume door: no id, so the picker has opened no log.
	o := pruneOptions(cfg, sessions, "", true)
	if got, err := sin.PruneState(state, now, o); err != nil {
		t.Fatalf("PruneState: %v", err)
	} else {
		for _, p := range logs {
			if _, err := os.Stat(p); err != nil {
				t.Errorf("the resume door removed the log %s the picker offers: %v", p, got.Removed)
			}
		}
	}
	if _, err := os.Stat(other); err == nil {
		t.Error("the resume door left another workspace's old log, want it pruned")
	}

	// A second pass one day on proves the named door keeps its own log, page and
	// scratch directory while the rest of the tree still goes.
	if err := os.WriteFile(filepath.Join(sessions, "mine.jsonl"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(sessions, "mine.timeline.html")
	if err := os.WriteFile(page, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	scratch := sin.ScratchDir(cfg.State, cfg.Workspace, "mine")
	oldFile := filepath.Join(scratch, "sub", "old.bin")
	if err := os.MkdirAll(filepath.Dir(oldFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldFile, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(sessions, "mine.jsonl"), page, oldFile} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{sessions, scratch, filepath.Dir(oldFile)} {
		if err := os.Chtimes(d, old, old); err != nil {
			t.Fatal(err)
		}
	}
	// The first pass took that workspace directory with its log, so it is
	// planted again for the second pass.
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(other, old, old); err != nil {
		t.Fatal(err)
	}

	// The named door knows exactly which log it writes, so it spares that one,
	// its page and its whole scratch directory, and the sibling logs in the same
	// workspace are nobody's and go.
	o = pruneOptions(cfg, sessions, "mine", false)
	got, err := sin.PruneState(state, now.Add(48*time.Hour), o)
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	for _, kept := range []string{filepath.Join(sessions, "mine.jsonl"), page, oldFile} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("the named door removed %s, want this run's session kept: %v", kept, got.Removed)
		}
	}
	for _, gone := range append(append([]string{}, logs...), other) {
		if _, err := os.Stat(gone); err == nil {
			t.Errorf("the named door left %s, want it pruned: it is not this run's log", gone)
		}
	}
}

// TestPruneOptionsOnAResumeDoorWithANamedSession proves the one pair that walks
// through both rules: --resume names a session, so id is set, and the picker
// still offers every log in the workspace. Every one of them has to survive.
func TestPruneOptionsOnAResumeDoorWithANamedSession(t *testing.T) {
	state := t.TempDir()
	cfg := sin.Config{Workspace: t.TempDir(), State: state, StateDaysKept: 30}
	sessions, err := sin.SessionRoot(cfg.State, cfg.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC)
	old := now.Add(-90 * 24 * time.Hour)

	var logs []string
	for _, name := range []string{"20250101-000000.jsonl", "20250102-000000.jsonl"} {
		p := filepath.Join(sessions, name)
		if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
		logs = append(logs, p)
	}

	o := pruneOptions(cfg, sessions, "picked", true)
	got, err := sin.PruneState(state, now, o)
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	for _, p := range logs {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("--resume with -s removed the log %s the picker offers: %v", p, got.Removed)
		}
	}
}

// TestPruneStateJoinWaitsForTheWalk proves the join pruneState returns really
// waits: the walk has finished removing an old log by the time the join
// returns. Without the join the walk is still running when the caller gets
// control back, which is what let a test's TempDir cleanup race the stamp write
// and fail with "directory not empty".
func TestPruneStateJoinWaitsForTheWalk(t *testing.T) {
	state := t.TempDir()
	cfg := sin.Config{Workspace: t.TempDir(), State: state, StateDaysKept: 30}
	sessions, err := sin.SessionRoot(cfg.State, cfg.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	// One old log in another workspace, which the walk removes.
	oldLog := filepath.Join(state, "sessions", "--elsewhere--", "20250101-000000.jsonl")
	if err := os.MkdirAll(filepath.Dir(oldLog), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldLog, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-90 * 24 * time.Hour)
	if err := os.Chtimes(oldLog, old, old); err != nil {
		t.Fatal(err)
	}

	join := pruneState(cfg, sessions, "", false)
	join()

	if _, err := os.Stat(oldLog); err == nil {
		t.Fatal("the old log is still there after the join returned: the join does not wait for the walk")
	}
}

// TestRunLeavesTheStateRootQuiescent proves the door's own join: after Run
// returns, removing the state root always succeeds, because nothing is still
// writing under it. Without the join the walk writes prune.stamp while the
// caller is already deleting, and this fails with "directory not empty" the way
// t.TempDir did.
func TestRunLeavesTheStateRootQuiescent(t *testing.T) {
	for i := 0; i < 20; i++ {
		state := t.TempDir()
		config := t.TempDir()
		t.Setenv("XDG_STATE_HOME", state)
		t.Setenv("XDG_CONFIG_HOME", config)
		t.Setenv("OPENROUTER_API_KEY", "test")
		var buf bytes.Buffer
		if code := Run(t.Context(), Options{Once: true, Width: 40, Height: 8, Session: "work", Out: &buf}); code != 0 {
			t.Fatalf("run %d: Run returned %d", i, code)
		}
		// The walk must be done: every file under the state root is now quiet,
		// so a strict removal of the root cannot meet a late write.
		if err := os.RemoveAll(filepath.Join(state, "sin")); err != nil {
			t.Fatalf("run %d: state root is not quiescent after Run returned: %v", i, err)
		}
	}
}

// TestPruneOptionsKeepsTheScratchParentForItsWindow proves why the door still
// names the workspace scratch directory beside the session's own: the registry
// that makes the session directory is built after the walk starts, so there is a
// window where the parent is empty and old and nothing inside it is named. The
// parent entry is what spares it in that window.
func TestPruneOptionsKeepsTheScratchParentForItsWindow(t *testing.T) {
	state := t.TempDir()
	cfg := sin.Config{Workspace: t.TempDir(), State: state, StateDaysKept: 30}
	sessions, err := sin.SessionRoot(cfg.State, cfg.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC)
	old := now.Add(-90 * 24 * time.Hour)

	parent := filepath.Dir(sin.ScratchDir(cfg.State, cfg.Workspace, "mine"))
	if err := os.MkdirAll(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(parent, old, old); err != nil {
		t.Fatal(err)
	}
	// The session's own scratch directory is not on disk yet: the registry that
	// makes it has not run.
	o := pruneOptions(cfg, sessions, "mine", false)
	got, err := sin.PruneState(state, now, o)
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if _, err := os.Lstat(parent); err != nil {
		t.Errorf("the door's keep list let the scratch parent go before the session directory existed: %v", got.Removed)
	}
}

// TestPruneOptionsParentIsNotWhatSparesTheChild proves the F11 half of the same
// comment: with the session directory on disk, its own KeepWhole entry holds the
// parent through holdsNamed, so the parent entry adds nothing.
func TestPruneOptionsParentIsNotWhatSparesTheChild(t *testing.T) {
	state := t.TempDir()
	cfg := sin.Config{Workspace: t.TempDir(), State: state, StateDaysKept: 30}
	sessions, err := sin.SessionRoot(cfg.State, cfg.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC)
	old := now.Add(-90 * 24 * time.Hour)

	live := sin.ScratchDir(cfg.State, cfg.Workspace, "mine")
	parent := filepath.Dir(live)
	if err := os.MkdirAll(live, 0o755); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(live, "probe.py")
	if err := os.WriteFile(probe, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{probe, live, parent} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}

	o := pruneOptions(cfg, sessions, "mine", false)
	// Drop the parent entry to prove the child's own entry is enough.
	var kept []string
	for _, k := range o.Keep {
		if filepath.Clean(k) != filepath.Clean(parent) {
			kept = append(kept, k)
		}
	}
	o.Keep = kept
	got, err := sin.PruneState(state, now, o)
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if _, err := os.Stat(live); err != nil {
		t.Errorf("the named session directory is gone without the parent entry: %v", got.Removed)
	}
	if _, err := os.Stat(parent); err != nil {
		t.Errorf("the parent of a named session directory is gone: %v", got.Removed)
	}
}
