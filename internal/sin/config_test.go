package sin

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// captureStderr runs fn with os.Stderr on a pipe and returns what it wrote.
// The stderr swap is process-wide, so a test that uses it stays serial.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	fn()
	os.Stderr = old
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestParseSettingsKeys proves every key reads, bare or quoted for the
// integers, with comments and blank lines between the nodes.
func TestParseSettingsKeys(t *testing.T) {
	src := `// sin settings
model "someone/else"

budget 1500 // the fold size
turn-limit "9000"
runtime "lua"
`
	fs, err := parseSettings(src)
	if err != nil {
		t.Fatal(err)
	}
	if fs.Model != "someone/else" {
		t.Fatalf("Model = %q", fs.Model)
	}
	if fs.Budget == nil || *fs.Budget != 1500 {
		t.Fatalf("Budget = %v", fs.Budget)
	}
	if fs.TurnLimit == nil || *fs.TurnLimit != 9000 {
		t.Fatalf("TurnLimit = %v", fs.TurnLimit)
	}
	if fs.Runtime != "lua" {
		t.Fatalf("Runtime = %q", fs.Runtime)
	}
}

// TestParseSettingsEmpty proves a comment-only file is zero settings.
func TestParseSettingsEmpty(t *testing.T) {
	fs, err := parseSettings("// nothing set\n\n")
	if err != nil {
		t.Fatal(err)
	}
	if fs.Model != "" || fs.Budget != nil || fs.TurnLimit != nil || fs.Runtime != "" {
		t.Fatalf("settings = %+v, want zero", fs)
	}
}

// TestParseSettingsRefuses pins each refusal with the line it names.
func TestParseSettingsRefuses(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want string
	}{
		{"unknown node", "budget 1000\ncolour \"red\"\n", `line 2: unknown node "colour"`},
		{"duplicate node", "budget 1000\nmodel \"a/b\"\nbudget 2000\n", "line 3: budget is set twice"},
		{"non-integer budget", "budget lots\n", `line 1: budget wants a non-negative integer, got "lots"`},
		{"fractional budget", "budget 1.5\n", `line 1: budget wants a non-negative integer, got "1.5"`},
		{"negative budget", "budget -1\n", `line 1: budget wants a non-negative integer, got "-1"`},
		{"negative turn limit", "turn-limit -5\n", `line 1: turn-limit wants a non-negative integer, got "-5"`},
		{"stringless model", "model deepseek/x\n", `line 1: model wants a string, got "deepseek/x"`},
		{"stringless runtime", "runtime lua\n", `line 1: runtime wants a string, got "lua"`},
		{"two values", "budget 1000 2000\n", "line 1: budget takes one value"},
		{"no value", "budget\n", "line 1: budget takes one value"},
		{"block", "budget {\n  }\n", "line 1: budget takes no block"},
		{"unterminated string", "model \"open\n", "line 1: unterminated string"},
		{"unterminated comment", "budget 1 /*\n", "line 1: unterminated block comment"},
		{"value on its own line", "model\n\"a/b\"\n", "line 1: model takes one value"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseSettings(tc.src)
			if err == nil {
				t.Fatalf("parseSettings(%q) accepted", tc.src)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// TestReadSettings proves the file seam: absent is zero settings, present is
// what the file says, and a malformed file names its own path and line.
func TestReadSettings(t *testing.T) {
	dir := t.TempDir()
	if fs, err := readSettings(dir); err != nil || fs.Model != "" || fs.Budget != nil {
		t.Fatalf("missing file = %+v, %v", fs, err)
	}

	body := "model \"someone/else\"\nbudget 1500\n"
	if err := os.WriteFile(filepath.Join(dir, configName), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	fs, err := readSettings(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fs.Model != "someone/else" || fs.Budget == nil || *fs.Budget != 1500 {
		t.Fatalf("settings = %+v", fs)
	}

	path := filepath.Join(dir, configName)
	if err := os.WriteFile(path, []byte("budget 1000\ncolour \"red\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = readSettings(dir)
	if err == nil {
		t.Fatal("a malformed config file was accepted")
	}
	if !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("err = %v, want the path and the line", err)
	}
}

// TestReadSettingsStaleJSON proves a config.json beside an absent config.kdl is
// named exactly once and never parsed, and that a present config.kdl says
// nothing about the stale file.
func TestReadSettingsStaleJSON(t *testing.T) {
	dir := t.TempDir()
	// A JSON body no KDL loader could read: it is present only to be ignored.
	if err := os.WriteFile(filepath.Join(dir, staleConfigName), []byte(`{"budget":1500}`), 0o644); err != nil {
		t.Fatal(err)
	}

	var fs fileSettings
	var err error
	out := captureStderr(t, func() { fs, err = readSettings(dir) })
	if err != nil {
		t.Fatal(err)
	}
	if fs.Budget != nil || fs.Model != "" || fs.Runtime != "" {
		t.Fatalf("settings = %+v, want the defaults: the JSON file is not parsed", fs)
	}
	const want = "sin: config.json is no longer read; settings live in config.kdl\n"
	if out != want {
		t.Fatalf("stderr = %q, want exactly %q", out, want)
	}
	if n := strings.Count(out, "config.json"); n != 1 {
		t.Fatalf("the stale warning names config.json %d times, want once", n)
	}

	if err := os.WriteFile(filepath.Join(dir, configName), []byte("budget 1000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out = captureStderr(t, func() { _, _ = readSettings(dir) })
	if out != "" {
		t.Fatalf("stderr = %q, want nothing when config.kdl is present", out)
	}
}

// TestLoadConfigKDLSettings proves the loader reads the four keys from the file
// and reports them.
func TestLoadConfigKDLSettings(t *testing.T) {
	seamHome(t, "model \"someone/else\"\nbudget 1000\nturn-limit 5000\nruntime \"lua\"\n")

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "someone/else" {
		t.Fatalf("Model = %q", cfg.Model)
	}
	if cfg.Budget != 1000 {
		t.Fatalf("Budget = %d", cfg.Budget)
	}
	if cfg.TurnLimit != 5000 {
		t.Fatalf("TurnLimit = %d, want the file's cap", cfg.TurnLimit)
	}
	if cfg.Runtime != "lua" {
		t.Fatalf("Runtime = %q", cfg.Runtime)
	}
}

// TestLoadConfigEnvWins proves every environment override still wins over the
// file, and that the turn cap derives from the final budget when neither the
// file nor the environment sets one.
func TestLoadConfigEnvWins(t *testing.T) {
	seamHome(t, "model \"file/model\"\nbudget 1000\nturn-limit 5000\nruntime \"lua\"\n")
	t.Setenv("SIN_MODEL", "env/model")
	t.Setenv("SIN_BUDGET", "2000")
	t.Setenv("SIN_TURN_LIMIT", "4000")
	t.Setenv("SIN_RUNTIME", "node")

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "env/model" {
		t.Fatalf("Model = %q, want the environment's", cfg.Model)
	}
	if cfg.Budget != 2000 {
		t.Fatalf("Budget = %d, want the environment's", cfg.Budget)
	}
	if cfg.TurnLimit != 4000 {
		t.Fatalf("TurnLimit = %d, want the environment's", cfg.TurnLimit)
	}
	if cfg.Runtime != "node" {
		t.Fatalf("Runtime = %q, want the environment's", cfg.Runtime)
	}

	// With neither seam setting a cap, the cap derives from the final budget.
	seamHome(t, "budget 1000\n")
	t.Setenv("SIN_BUDGET", "2000")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if want := defaultTurnLimit(2000); cfg.TurnLimit != want {
		t.Fatalf("TurnLimit = %d, want %d: the cap follows the final budget", cfg.TurnLimit, want)
	}
}

// TestLoadConfigMalformedNamesThePath proves a malformed file refuses the load
// and names the file and the line, never a silent default.
func TestLoadConfigMalformedNamesThePath(t *testing.T) {
	seamHome(t, "budget 1000\ncolour \"red\"\n")

	_, err := LoadConfig()
	if err == nil {
		t.Fatal("a malformed config.kdl was accepted")
	}
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "sin", configName)
	if !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("err = %v, want %s and line 2", err, path)
	}
}
