package sin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// seamHome points the config at an empty temp home with a given config.kdl
// body. Every setting the two seams share is cleared, so each test sets only
// what it means to prove.
func seamHome(t *testing.T, file string) {
	t.Helper()
	t.Setenv("OPENROUTER_API_KEY", "test-key")
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	// The catalog cache is a seam of its own: a test that leaves it unset reads
	// the operator's real catalog, and the fold threshold would then depend on
	// the machine.
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("SIN_RUNTIME", "")
	t.Setenv("SIN_TURN_LIMIT", "")
	t.Setenv("SIN_BUDGET", "")
	t.Setenv("SIN_MODEL", "")
	t.Setenv("SIN_ROUNDS", "")

	dir := filepath.Join(cfgHome, "sin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if file != "" {
		if err := os.WriteFile(filepath.Join(dir, configName), []byte(file), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// TestLoadConfigSeamDefaults proves the union's first seam: with no runtime and
// no cap the loader probes a runtime and leaves the cap off. Neither the budget
// nor the allowance derives one.
func TestLoadConfigSeamDefaults(t *testing.T) {
	fakePath(t, "lua")
	seamHome(t, "")

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Runtime != RuntimeAuto {
		t.Fatalf("Runtime = %q, want auto", cfg.Runtime)
	}
	if cfg.TurnLimit != 0 {
		t.Fatalf("TurnLimit = %d, want 0: no seam set a cap", cfg.TurnLimit)
	}

	// The probed runtime is the one auto resolves, not the host's first install.
	name, _, err := pickRuntime("", cfg.Runtime, exec.LookPath)
	if err != nil || name != "lua" {
		t.Fatalf("pickRuntime = %q, %v, want lua", name, err)
	}

	// A budget and an allowance are not a cap: the turn is bounded by its
	// rounds alone, so the operator is asked at one boundary, not two.
	t.Setenv("SIN_BUDGET", "1000")
	t.Setenv("SIN_ROUNDS", "3")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Budget != 1000 || cfg.Rounds != 3 {
		t.Fatalf("Budget, Rounds = %d, %d, want the environment's 1000 and 3", cfg.Budget, cfg.Rounds)
	}
	if cfg.TurnLimit != 0 {
		t.Fatalf("TurnLimit = %d, want 0 after SIN_BUDGET and SIN_ROUNDS", cfg.TurnLimit)
	}
	if cfg.Runtime != RuntimeAuto {
		t.Fatalf("Runtime = %q, want auto", cfg.Runtime)
	}
}

// TestLoadConfigSeamExplicitHonoursBoth proves the second seam: an explicit
// runtime and an explicit cap both survive, from the file and from the
// environment.
func TestLoadConfigSeamExplicitHonoursBoth(t *testing.T) {
	seamHome(t, "runtime \"lua\"\nturn-limit 5000\nbudget 1000\n")

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Runtime != "lua" {
		t.Fatalf("Runtime = %q, want lua", cfg.Runtime)
	}
	if cfg.TurnLimit != 5000 {
		t.Fatalf("TurnLimit = %d, want 5000: the file's cap wins over the budget", cfg.TurnLimit)
	}

	// The environment overrules both, and the explicit cap survives on its own:
	// nothing derives one behind it.
	t.Setenv("SIN_RUNTIME", "node")
	t.Setenv("SIN_TURN_LIMIT", "4000")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Runtime != "node" {
		t.Fatalf("Runtime = %q, want node", cfg.Runtime)
	}
	if cfg.TurnLimit != 4000 {
		t.Fatalf("TurnLimit = %d, want 4000", cfg.TurnLimit)
	}

	// A file that says zero means off, not a fallback: the setting is the only
	// way a cap exists.
	seamHome(t, "turn-limit 0\n")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TurnLimit != 0 {
		t.Fatalf("TurnLimit = %d, want 0: the file said off", cfg.TurnLimit)
	}
}

// TestLoadConfigSeamUnknownRuntimeRefuses proves the third seam: an unknown
// runtime is refused at load even when an explicit cap is set.
func TestLoadConfigSeamUnknownRuntimeRefuses(t *testing.T) {
	seamHome(t, "")
	t.Setenv("SIN_RUNTIME", "ruby")
	t.Setenv("SIN_TURN_LIMIT", "4000")
	_, err := LoadConfig()
	if err == nil || !strings.Contains(err.Error(), "python3, python, lua, node, deno, auto") {
		t.Fatalf("err = %v, want the accepted set named", err)
	}

	seamHome(t, "runtime \"ruby\"\nturn-limit 4000\n")
	_, err = LoadConfig()
	if err == nil || !strings.Contains(err.Error(), "python3, python, lua, node, deno, auto") {
		t.Fatalf("err = %v, want the accepted set named", err)
	}
}

// seamCatalog seeds the catalog cache the fold threshold reads its window from.
// It runs after seamHome, which is what points the cache at a temp directory.
func seamCatalog(t *testing.T, models ...ModelEntry) {
	t.Helper()
	if err := writeModels(ModelsCachePath(), models); err != nil {
		t.Fatal(err)
	}
}

// TestLoadConfigSeamFoldBudget proves the fold threshold's seam: the operator's
// number wins when one is given, and the model's own window otherwise.
func TestLoadConfigSeamFoldBudget(t *testing.T) {
	seamHome(t, "")

	// A catalog that names no window leaves the flat default standing, and the
	// threshold says so rather than pretending to a window.
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Budget != DefaultBudget || cfg.BudgetFrom != "default" || cfg.Window != 0 {
		t.Fatalf("Budget, from, Window = %d, %q, %d, want the default and no window", cfg.Budget, cfg.BudgetFrom, cfg.Window)
	}

	// A catalog that names the window gives three quarters of it.
	seamCatalog(t, ModelEntry{ID: DefaultModel, ContextLength: 1048576})
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Window != 1048576 || cfg.Budget != 786432 || cfg.BudgetFrom != "window" {
		t.Fatalf("Budget, from, Window = %d, %q, %d, want 786432 from the window", cfg.Budget, cfg.BudgetFrom, cfg.Window)
	}

	// A model the catalog does not name is a window nobody knows: the flat
	// default, not another model's window.
	seamHome(t, "model \"someone/else\"\n")
	seamCatalog(t, ModelEntry{ID: DefaultModel, ContextLength: 1048576})
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Budget != DefaultBudget || cfg.BudgetFrom != "default" {
		t.Fatalf("Budget, from = %d, %q, want the default for an unknown model", cfg.Budget, cfg.BudgetFrom)
	}

	// The file's number wins over the window, and SIN_BUDGET wins over both.
	seamHome(t, "budget 800000\n")
	seamCatalog(t, ModelEntry{ID: DefaultModel, ContextLength: 1048576})
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Budget != 800000 || cfg.BudgetFrom != "config" {
		t.Fatalf("Budget, from = %d, %q, want the file's 800000", cfg.Budget, cfg.BudgetFrom)
	}
	t.Setenv("SIN_BUDGET", "120000")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Budget != 120000 || cfg.BudgetFrom != "env" {
		t.Fatalf("Budget, from = %d, %q, want the environment's 120000", cfg.Budget, cfg.BudgetFrom)
	}

	// Zero is off, not a window: the setting says so and the report repeats it.
	seamHome(t, "budget 0\n")
	seamCatalog(t, ModelEntry{ID: DefaultModel, ContextLength: 1048576})
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Budget != 0 || cfg.BudgetFrom != "config" {
		t.Fatalf("Budget, from = %d, %q, want off by the file", cfg.Budget, cfg.BudgetFrom)
	}
}
