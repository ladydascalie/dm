package sinview

// The script bridge's live proof: the program really starts in a shelf pane and
// really answers. It is opt-in, because it needs a dm session to split and a
// node on PATH.

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"dm/internal/sin"
)

// TestCodeBridgeLive proves the bridge starts in a real shelf pane and returns
// 1+1. Set SIN_CODE_LIVE=1 and run it from inside a dm pane.
func TestCodeBridgeLive(t *testing.T) {
	if os.Getenv("SIN_CODE_LIVE") != "1" {
		t.Skip("set SIN_CODE_LIVE=1 to start a bridge in a real shelf pane")
	}
	if os.Getenv("DM_SESSION") == "" || os.Getenv("DM_PANE") == "" {
		t.Skip("no dm session to split a pane from")
	}
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	cfg := sin.Config{Workspace: root, State: t.TempDir()}
	log, err := sin.OpenSession(cfg.State, "code-live")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()

	runner := newRunner(cfg, log)
	bridge, err := sin.NewCodeBridge(runner, log, cfg.State)
	if err != nil {
		t.Fatal(err)
	}
	if bridge == nil {
		t.Fatal("the dm runner owns a pane, so it must get a bridge")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := bridge.Job(ctx, "return 1+1", 60*time.Second)
	if err != nil {
		t.Fatalf("job: %v", err)
	}
	t.Logf("pane %s, program %s, result %s, stdout %q, error %q",
		log.LastNote("pane"), bridge.Program(), res.Result, res.Stdout, res.Err)
	if string(res.Result) != "2" {
		t.Fatalf("result = %s, want 2", res.Result)
	}
	// The pane's shell is still free: the launcher ran in the background, so
	// the bash door keeps working while a bridge lives.
	out, code, err := runner.Exec(ctx, "echo after-bridge")
	if err != nil {
		t.Fatalf("the pane's shell did not answer after the bridge started: %v", err)
	}
	t.Logf("the same pane ran a command after the bridge: %q, exit %d", strings.TrimSpace(out), code)
	if code != 0 || strings.TrimSpace(out) != "after-bridge" {
		t.Fatalf("pane exec = %q, exit %d", out, code)
	}
}
