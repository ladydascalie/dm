package sinview

// The gate's ask, over a fake dm that enforces dm's own rule. Before the loop
// minted a gate id, this fake refused the call the way the real CLI does, so
// every gate came back as an error and the turn handed off instead of asking.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dm/internal/sin"
)

// strictAskDM is a fake dm that refuses an empty --tool-call, exactly as
// internal/cli/cli_ask.go does, and records the value it was given when it
// accepts the call. It answers Continue.
const strictAskDM = `
case "$1 $2" in
  "ask open")
    prev=""
    got=""
    for a in "$@"; do
      if [ "$prev" = "--tool-call" ]; then got="$a"; fi
      prev="$a"
    done
    if [ -z "$got" ]; then
      echo "dm: ask open needs --tool-call" >&2
      exit 1
    fi
    printf '%s' "$got" > "$DM_TEST_DIR/tool-call"
    cat > "$DM_TEST_DIR/open.json"
    echo a12
    ;;
  "ask await")
    echo '{"answer":{"items":[{"questionIndex":0,"optionIndexes":[0]}]}}'
    ;;
esac
`

// TestGateAskOpensOverFakeDM proves the whole seam: a gate request carrying the
// loop's id reaches `dm ask open --tool-call <id>`, the fake accepts it, and the
// answer is a Continue rather than a refusal that would hand the turn off.
func TestGateAskOpensOverFakeDM(t *testing.T) {
	dir := fakeDM(t, strictAskDM)
	t.Setenv("DM_TEST_DIR", dir)
	t.Setenv("DM_SESSION", "s1")
	t.Setenv("DM_PANE", "p1")
	t.Setenv("SIN_BOX", "0")

	a := newAsker(sin.Config{Workspace: t.TempDir()})
	got, err := a.Ask(context.Background(), sin.AskRequest{
		Questions: []sin.Question{{Question: "Continue?", Options: []sin.AskOption{{Label: "Continue"}, {Label: "Hand off"}}}},
		Timeout:   time.Minute,
		CallID:    "gate-1",
		Gate:      true,
	})
	if err != nil {
		t.Fatalf("a gate ask failed: %v", err)
	}
	if !strings.Contains(got, "picked: Continue") {
		t.Fatalf("the gate answered %q, want a Continue", got)
	}
	// The id the fake accepted is the one the loop sent, verbatim.
	b, err := os.ReadFile(filepath.Join(dir, "tool-call"))
	if err != nil {
		t.Fatalf("the fake dm saw no --tool-call: %v", err)
	}
	if string(b) != "gate-1" {
		t.Fatalf("--tool-call was %q, want gate-1", b)
	}
}

// TestGateAskWithoutAnIDIsRefused proves the fake is a real witness: with no id
// the same ask fails, which is the bug this unit fixed. If the fake accepted an
// empty id, the test above would prove nothing.
func TestGateAskWithoutAnIDIsRefused(t *testing.T) {
	dir := fakeDM(t, strictAskDM)
	t.Setenv("DM_TEST_DIR", dir)
	t.Setenv("DM_SESSION", "s1")
	t.Setenv("DM_PANE", "p1")
	t.Setenv("SIN_BOX", "0")

	a := newAsker(sin.Config{Workspace: t.TempDir()})
	_, err := a.Ask(context.Background(), sin.AskRequest{
		Questions: []sin.Question{{Question: "Continue?", Options: []sin.AskOption{{Label: "Continue"}, {Label: "Hand off"}}}},
		Timeout:   time.Minute,
		Gate:      true,
	})
	if err == nil {
		t.Fatal("an empty call id was accepted, so the fake does not enforce dm's rule")
	}
	if !strings.Contains(err.Error(), "needs --tool-call") {
		t.Fatalf("the refusal is %v, want dm's --tool-call complaint", err)
	}
}
