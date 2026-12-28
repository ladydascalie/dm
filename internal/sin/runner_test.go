package sin

// The runner's bound. A context deadline must end the command within a small
// multiple of the deadline, even when the shell leaves a grandchild holding the
// output pipe open. Killing the direct child alone left CombinedOutput waiting
// for an EOF that never came, so a 2 second bound took 12 seconds.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// TestRunnerBoundHoldsWithAGrandchildHoldingStdout proves the bound the
// reviewer measured: `sleep 12; echo done` under a 2 second context returns
// near 2 seconds with the deadline error, not after 12.
func TestRunnerBoundHoldsWithAGrandchildHoldingStdout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	out, code, err := LocalRunner{Root: t.TempDir()}.Exec(ctx, "sleep 12; echo done")
	took := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the deadline: the caller reports a timeout from it", err)
	}
	if code != -1 {
		t.Errorf("code = %d, want -1: no exit code came back", code)
	}
	if strings.Contains(out, "done") {
		t.Errorf("out = %q, want no output past the deadline", out)
	}
	// Two seconds of deadline plus the one second pipe backstop is the worst
	// case; the measured run is 2.0s.
	if took > 4*time.Second {
		t.Errorf("took %s for a 2s context, want a small multiple of the deadline", took.Round(time.Millisecond))
	}
	t.Logf("took=%s code=%d err=%v", took.Round(time.Millisecond), code, err)
}

// TestRunnerKeepsOrdinaryOutputIntact proves the bound costs a plain command
// nothing: its output arrives whole, with no wait-delay error, and a large
// output is not cut.
func TestRunnerKeepsOrdinaryOutputIntact(t *testing.T) {
	out, code, err := LocalRunner{Root: t.TempDir()}.Exec(context.Background(), "echo hi")
	if err != nil || code != 0 {
		t.Fatalf("echo hi: code=%d err=%v", code, err)
	}
	if out != "hi\n" {
		t.Errorf("out = %q, want %q", out, "hi\n")
	}

	big, code, err := LocalRunner{Root: t.TempDir()}.Exec(context.Background(), "seq 1 20000")
	if err != nil || code != 0 {
		t.Fatalf("seq: code=%d err=%v", code, err)
	}
	if lines := strings.Count(big, "\n"); lines != 20000 {
		t.Errorf("seq returned %d lines, want 20000 whole", lines)
	}
}

// TestRunnerKeepsANonZeroExitCode proves a command that fails on its own keeps
// its own status, so the bound changed nothing about the ordinary failure path.
func TestRunnerKeepsANonZeroExitCode(t *testing.T) {
	out, code, err := LocalRunner{Root: t.TempDir()}.Exec(context.Background(), "echo bad >&2; exit 7")
	if err != nil {
		t.Fatalf("err = %v, want the status in code", err)
	}
	if code != 7 {
		t.Errorf("code = %d, want 7", code)
	}
	if !strings.Contains(out, "bad") {
		t.Errorf("out = %q, want the stderr output", out)
	}
}

// TestHookBoundHoldsWithAGrandchild proves the hook path honours the same
// bound: with the hook timeout shortened, a hook that leaves a grandchild
// holding stdout returns near the bound and writes the timed-out record.
func TestHookBoundHoldsWithAGrandchild(t *testing.T) {
	old := hookTimeout
	hookTimeout = 500 * time.Millisecond
	t.Cleanup(func() { hookTimeout = old })

	srv := newAnswerServer(t, streamText("done: the answer", 10, 5), streamText("done: again", 10, 5))
	ws := t.TempDir()
	// The hook fails twice: once on the first pass and once on the pass after
	// the feedback, so two bounds are spent and the turn then ends.
	writeHooks(t, ws, "turn.complete {\n    run \"sleep 12; echo done\"\n}\n")
	a := gateAgent(t, srv.URL, Config{Workspace: ws}, Options{})

	start := time.Now()
	err := a.Turn(context.Background(), "go")
	took := time.Since(start)
	if err != nil {
		t.Fatalf("a timed out hook failed the turn: %v", err)
	}
	// Two hooks at 500ms each, plus the runner's one second pipe backstop at
	// worst. The unbounded case would be 12 seconds per pass.
	if took > 4*time.Second {
		t.Fatalf("the turn took %s, want near the hook's bound", took.Round(time.Millisecond))
	}
	recs := hookRecords(a.log)
	if len(recs) != 2 {
		t.Fatalf("hook records = %d, want one per pass", len(recs))
	}
	for _, r := range recs {
		if !strings.Contains(r.Body, "hook timed out after 500ms") {
			t.Errorf("hook record body = %q, want the timeout named", r.Body)
		}
		if strings.Contains(r.Body, "done") {
			t.Errorf("hook record body = %q, want no output past the bound", r.Body)
		}
	}
	t.Logf("took=%s records=%d body=%q", took.Round(time.Millisecond), len(recs), recs[0].Body)
}
