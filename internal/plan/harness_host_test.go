package plan

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The check path stays host-independent: the loader leaves the harness as the
// file wrote it, so the same plan validates the same on every machine. Only a
// run fills the harness it detects.
func TestLoadPlanLeavesTheHarnessToTheRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plan.yaml")
	if err := os.WriteFile(path, []byte(goodPlan), 0o644); err != nil {
		t.Fatal(err)
	}
	p, findings, err := LoadPlan(path)
	if err != nil || len(findings) > 0 {
		t.Fatalf("load: %v %v", err, findings)
	}
	if p.Harness != "" {
		t.Fatalf("the loader filled harness %q; a check may not depend on the host", p.Harness)
	}
}

// An explicit node is the plan's, and no loader overrides it.
func TestLoadPlanKeepsTheNamedHarness(t *testing.T) {
	src := strings.Replace(goodPlan,
		"encounter: fix-auth-timeouts",
		"encounter: fix-auth-timeouts\nharness: sin", 1)
	path := filepath.Join(t.TempDir(), "plan.yaml")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	p, findings, err := LoadPlan(path)
	if err != nil || len(findings) > 0 {
		t.Fatalf("load: %v %v", err, findings)
	}
	if p.Harness != HarnessSin {
		t.Fatalf("harness = %q, want %q", p.Harness, HarnessSin)
	}
}
