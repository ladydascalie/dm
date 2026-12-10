package sinview

// The command's switches as the loop reads them.

import (
	"bytes"
	"os/exec"
	"strings"
	"sync"
	"testing"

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
	_, firstAgent, err := openFor(cfg, sessions, Options{ErrOut: &fresh}, "resume", w)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Len() != 0 {
		t.Fatalf("a fresh session printed %q", fresh.String())
	}
	if firstAgent.(interface{ Session() *sin.Session }).Session().LastNote("session") == "" {
		t.Fatal("a fresh session recorded no session note")
	}

	gitAt(t, repo, "commit", "-q", "--allow-empty", "-m", "two")
	second := gitAt(t, repo, "rev-parse", "HEAD")

	var moved bytes.Buffer
	_, a, err := openFor(cfg, sessions, Options{ErrOut: &moved}, "resume", w)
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
	if !strings.Contains(a.(interface{ Prompts() sin.Prompts }).Prompts().System, "Re-read a file before you edit it") {
		t.Fatal("the prompt does not carry the resume paragraph")
	}
}
