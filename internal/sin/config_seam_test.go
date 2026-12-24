package sin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// seamHome points the config at an empty temp home with a given sin.kdl body.
// Every setting the two seams share is cleared, so each test sets only what it
// means to prove.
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
	t.Setenv("SIN_PROVIDER_URL", "")
	_ = os.Unsetenv("SIN_PROVIDER_URL")
	t.Setenv("SIN_PROVIDER_KEY", "")
	_ = os.Unsetenv("SIN_PROVIDER_KEY")
	t.Setenv("SIN_ROUNDS", "")

	dir := filepath.Join(cfgHome, "dm")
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

	// An allowance is not a cap: the turn is bounded by its rounds alone, so
	// the operator is asked at one boundary, not two.
	t.Setenv("SIN_ROUNDS", "3")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Rounds != 3 {
		t.Fatalf("Rounds = %d, want the environment's 3", cfg.Rounds)
	}
	if cfg.TurnLimit != 0 {
		t.Fatalf("TurnLimit = %d, want 0 after SIN_ROUNDS", cfg.TurnLimit)
	}
	if cfg.Runtime != RuntimeAuto {
		t.Fatalf("Runtime = %q, want auto", cfg.Runtime)
	}
}

// TestLoadConfigSeamExplicitHonoursBoth proves the second seam: an explicit
// runtime and an explicit cap both survive, from the file and from the
// environment.
func TestLoadConfigSeamExplicitHonoursBoth(t *testing.T) {
	seamHome(t, "runtime \"lua\"\nturn-limit 5000\n")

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

// TestLoadConfigSeamWindow proves the window's seam: it belongs to the final
// model, it is read from the catalog and nowhere else, and nothing folds on it.
func TestLoadConfigSeamWindow(t *testing.T) {
	seamHome(t, "")

	// A catalog that names no window leaves the session without one, which is
	// the honest answer: the meter prints no share rather than a guess.
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Window != 0 {
		t.Fatalf("Window = %d, want none from an absent catalog", cfg.Window)
	}

	// A catalog that names the window resolves it against the final model.
	seamCatalog(t, ModelEntry{ID: DefaultModel, ContextLength: 1048576})
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Window != 1048576 {
		t.Fatalf("Window = %d, want the catalog's 1048576", cfg.Window)
	}

	// SIN_MODEL moves the model, and the window follows it rather than staying
	// on the model the file named.
	t.Setenv("SIN_MODEL", "someone/else")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Window != 0 {
		t.Fatalf("Window = %d, want none for a model the catalog does not name", cfg.Window)
	}

	// A budget is refused at its own line, because there is no fold threshold
	// left for it to set.
	seamHome(t, "budget 1500\n")
	_, err = LoadConfig()
	if err == nil || !strings.Contains(err.Error(), "budget is gone") {
		t.Fatalf("err = %v, want the gone-budget refusal", err)
	}

	// SIN_BUDGET says the same thing once on stderr and changes nothing else.
	seamHome(t, "")
	t.Setenv("SIN_BUDGET", "1500")
	var got Config
	var lerr error
	out := captureStderr(t, func() { got, lerr = LoadConfig() })
	if lerr != nil {
		t.Fatal(lerr)
	}
	if !strings.Contains(out, "SIN_BUDGET is no longer read") {
		t.Fatalf("stderr = %q, want the SIN_BUDGET note", out)
	}
	if got.Window != 0 {
		t.Fatalf("Window = %d: SIN_BUDGET is not a window", got.Window)
	}
}

// TestConfigLivesInDmsDirectory pins the layout: sin keeps no config directory
// of its own. Every path the loader resolves is a sin-named file in dm's config
// directory, so one dir holds the settings that outlive a session, whichever
// harness reads them.
func TestConfigLivesInDmsDirectory(t *testing.T) {
	seamHome(t, "")

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "dm")
	if cfg.Dir != root {
		t.Fatalf("Dir = %q, want dm's config directory %q", cfg.Dir, root)
	}
	leaves := map[string]string{
		"config": configName,
		"prompt": promptName,
		"key":    keyName,
		"tools":  toolsName,
		"mcp":    mcpName,
	}
	for what, name := range leaves {
		if got, want := filepath.Join(cfg.Dir, name), filepath.Join(root, name); got != want {
			t.Errorf("%s leaf = %q, want %q", what, got, want)
		}
		// A leaf named after sin is what keeps one config dir readable: an
		// unprefixed name would read as dm's own.
		if !strings.HasPrefix(name, "sin") {
			t.Errorf("%s leaf %q does not carry the sin prefix", what, name)
		}
	}
	// The prompt sin would send comes from the same directory: a leaf that
	// stayed behind would be a second config directory by another name.
	if got := DefaultPromptPaths(cfg).Override; got != filepath.Join(root, promptName) {
		t.Errorf("prompt override = %q, want the config directory's leaf", got)
	}
}
