package sin

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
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

turn-limit "9000" // the cap
rounds 6
runtime "lua"
skills-hide "htmx-*" "mockery"
`
	fs, err := parseSettings(src)
	if err != nil {
		t.Fatal(err)
	}
	if fs.Model != "someone/else" {
		t.Fatalf("Model = %q", fs.Model)
	}
	if fs.TurnLimit == nil || *fs.TurnLimit != 9000 {
		t.Fatalf("TurnLimit = %v", fs.TurnLimit)
	}
	if fs.Rounds == nil || *fs.Rounds != 6 {
		t.Fatalf("Rounds = %v", fs.Rounds)
	}
	if fs.Runtime != "lua" {
		t.Fatalf("Runtime = %q", fs.Runtime)
	}
	if strings.Join(fs.SkillsHide, ",") != "htmx-*,mockery" {
		t.Fatalf("SkillsHide = %v", fs.SkillsHide)
	}
}

// TestParseSettingsEmpty proves a comment-only file is zero settings.
func TestParseSettingsEmpty(t *testing.T) {
	fs, err := parseSettings("// nothing set\n\n")
	if err != nil {
		t.Fatal(err)
	}
	if fs.Model != "" || fs.TurnLimit != nil || fs.Rounds != nil || fs.Runtime != "" {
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
		{"unknown node", "rounds 2\ncolour \"red\"\n", `line 2: unknown node "colour"`},
		{"duplicate node", "rounds 2\nmodel \"a/b\"\nrounds 3\n", "line 3: rounds is set twice"},
		{"budget is gone", "budget 1500\n", "line 1: budget is gone: sin warns on the model's window and folds only when you ask"},
		{"fractional turn limit", "turn-limit 1.5\n", `line 1: turn-limit wants a non-negative integer, got "1.5"`},
		{"negative turn limit", "turn-limit -5\n", `line 1: turn-limit wants a non-negative integer, got "-5"`},
		{"zero rounds", "rounds 0\n", `line 1: rounds wants a whole number of rounds, at least 1, got "0"`},
		{"negative rounds", "rounds -3\n", `line 1: rounds wants a whole number of rounds, at least 1, got "-3"`},
		{"non-integer rounds", "rounds lots\n", `line 1: rounds wants a whole number of rounds, at least 1, got "lots"`},
		{"stringless model", "model deepseek/x\n", `line 1: model wants a string, got "deepseek/x"`},
		{"stringless runtime", "runtime lua\n", `line 1: runtime wants a string, got "lua"`},
		{"two values", "turn-limit 1000 2000\n", "line 1: turn-limit takes one value"},
		{"stringless hide", "skills-hide 7\n", `line 1: skills-hide wants a string, got "7"`},
		{"empty hide", "skills-hide\n", "line 1: skills-hide takes at least one value"},
		{"bad hide pattern", "skills-hide \"[\"\n", `line 1: skills-hide "[" is not a pattern`},
		{"no value", "turn-limit\n", "line 1: turn-limit takes one value"},
		{"block", "turn-limit {\n  }\n", "line 1: turn-limit takes no block"},
		{"unterminated string", "model \"open\n", "line 1: unterminated string"},
		{"unterminated comment", "turn-limit 1 /*\n", "line 1: unterminated block comment"},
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
	if fs, err := readSettings(dir); err != nil || fs.Model != "" || fs.TurnLimit != nil {
		t.Fatalf("missing file = %+v, %v", fs, err)
	}

	body := "model \"someone/else\"\nturn-limit 1500\n"
	if err := os.WriteFile(filepath.Join(dir, configName), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	fs, err := readSettings(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fs.Model != "someone/else" || fs.TurnLimit == nil || *fs.TurnLimit != 1500 {
		t.Fatalf("settings = %+v", fs)
	}

	path := filepath.Join(dir, configName)
	if err := os.WriteFile(path, []byte("rounds 2\ncolour \"red\"\n"), 0o644); err != nil {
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
	if fs.TurnLimit != nil || fs.Model != "" || fs.Runtime != "" {
		t.Fatalf("settings = %+v, want the defaults: the JSON file is not parsed", fs)
	}
	const want = "sin: config.json is no longer read; settings live in config.kdl\n"
	if out != want {
		t.Fatalf("stderr = %q, want exactly %q", out, want)
	}
	if n := strings.Count(out, "config.json"); n != 1 {
		t.Fatalf("the stale warning names config.json %d times, want once", n)
	}

	if err := os.WriteFile(filepath.Join(dir, configName), []byte("rounds 5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out = captureStderr(t, func() { _, _ = readSettings(dir) })
	if out != "" {
		t.Fatalf("stderr = %q, want nothing when config.kdl is present", out)
	}
}

// TestLoadConfigKDLSettings proves the loader reads the keys from the file and
// reports them.
func TestLoadConfigKDLSettings(t *testing.T) {
	seamHome(t, "model \"someone/else\"\nturn-limit 5000\nruntime \"lua\"\n")

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "someone/else" {
		t.Fatalf("Model = %q", cfg.Model)
	}
	if cfg.TurnLimit != 5000 {
		t.Fatalf("TurnLimit = %d, want the file's cap", cfg.TurnLimit)
	}
	if cfg.Runtime != "lua" {
		t.Fatalf("Runtime = %q", cfg.Runtime)
	}
}

// TestLoadConfigSkillsHide proves the hide list reaches the prompt paths, which
// is the only reader that decides what the model is told about.
func TestLoadConfigSkillsHide(t *testing.T) {
	seamHome(t, "skills-hide \"htmx-*\" \"mockery\"\n")

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(cfg.SkillsHide, ",") != "htmx-*,mockery" {
		t.Fatalf("SkillsHide = %v", cfg.SkillsHide)
	}
	if got := DefaultPromptPaths(cfg).Hide; strings.Join(got, ",") != "htmx-*,mockery" {
		t.Fatalf("prompt hides = %v", got)
	}
}

// TestLoadConfigEnvWins proves every environment override still wins over the
// file, and that no seam setting a cap leaves it off.
func TestLoadConfigEnvWins(t *testing.T) {
	seamHome(t, "model \"file/model\"\nturn-limit 5000\nruntime \"lua\"\n")
	t.Setenv("SIN_MODEL", "env/model")
	t.Setenv("SIN_TURN_LIMIT", "4000")
	t.Setenv("SIN_RUNTIME", "node")

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "env/model" {
		t.Fatalf("Model = %q, want the environment's", cfg.Model)
	}
	if cfg.TurnLimit != 4000 {
		t.Fatalf("TurnLimit = %d, want the environment's", cfg.TurnLimit)
	}
	if cfg.Runtime != "node" {
		t.Fatalf("Runtime = %q, want the environment's", cfg.Runtime)
	}

	// Nothing but the file or SIN_TURN_LIMIT turns a cap on: an allowance
	// alone leaves it off.
	seamHome(t, "rounds 12\n")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TurnLimit != 0 {
		t.Fatalf("TurnLimit = %d, want 0: an allowance derives no cap", cfg.TurnLimit)
	}
}

// TestLoadConfigMalformedNamesThePath proves a malformed file refuses the load
// and names the file and the line, never a silent default.
func TestLoadConfigMalformedNamesThePath(t *testing.T) {
	seamHome(t, "rounds 2\ncolour \"red\"\n")

	_, err := LoadConfig()
	if err == nil {
		t.Fatal("a malformed config.kdl was accepted")
	}
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "sin", configName)
	if !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("err = %v, want %s and line 2", err, path)
	}
}

// TestLoadConfigRounds pins the allowance's three seams: the default, the file,
// and the environment over it. A count below one is refused at its own line,
// because a turn that may not run cannot answer.
func TestLoadConfigRounds(t *testing.T) {
	seamHome(t, "")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Rounds != 0 {
		t.Fatalf("Rounds = %d, want no cap by default", cfg.Rounds)
	}

	seamHome(t, "rounds 3\n")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Rounds != 3 {
		t.Fatalf("Rounds = %d, want the file's 3", cfg.Rounds)
	}
	// The allowance bounds the turn alone: three rounds derive no token cap.
	if cfg.TurnLimit != 0 {
		t.Fatalf("TurnLimit = %d, want 0: the allowance derives no cap", cfg.TurnLimit)
	}

	t.Setenv("SIN_ROUNDS", "6")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Rounds != 6 {
		t.Fatalf("Rounds = %d, want the environment's 6", cfg.Rounds)
	}
}

// TestLoadConfigRefusesZeroRounds proves a refused allowance names the file and
// the line, and that the environment gets the same refusal with no file to
// name.
func TestLoadConfigRefusesZeroRounds(t *testing.T) {
	seamHome(t, "turn-limit 1000\nrounds 0\n")
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "sin", configName)

	cfg, err := LoadConfig()
	if err == nil {
		t.Fatal("a turn of no rounds was accepted")
	}
	var ce *ConfigError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v (%T), want a *ConfigError", err, err)
	}
	if ce.Path != path || ce.Line != 2 {
		t.Fatalf("ConfigError = %+v, want %s line 2", ce, path)
	}
	if !reflect.DeepEqual(cfg, Config{}) {
		t.Fatalf("cfg = %+v, want the zero value", cfg)
	}

	seamHome(t, "")
	t.Setenv("SIN_ROUNDS", "0")
	_, err = LoadConfig()
	if err == nil || !strings.Contains(err.Error(), "SIN_ROUNDS") || !strings.Contains(err.Error(), "at least 1") {
		t.Fatalf("err = %v, want SIN_ROUNDS refused", err)
	}
	if errors.As(err, &ce) && (ce.Path != "" || ce.Line != 0) {
		t.Fatalf("ConfigError = %+v, want no file and no line for the environment", ce)
	}
}

// TestParseRouteFloor pins the guard's /context-floor grammar, which the file,
// the environment and the session all share.
func TestParseRouteFloor(t *testing.T) {
	ok := []struct {
		raw  string
		want int
	}{
		{"500k", 500_000},
		{"1m", 1_000_000},
		{"2m", 2_000_000},
		{"250000", 250_000},
		{"1.5m", 1_500_000},
		{"500_000", 500_000},
		{"1,000,000", 1_000_000},
		{"0", 0},
		{"off", 0},
		{"OFF", 0},
		{" 1M ", 1_000_000},
	}
	for _, c := range ok {
		if got, valid := parseRouteFloor(c.raw); !valid || got != c.want {
			t.Fatalf("parseRouteFloor(%q) = %d, %v, want %d", c.raw, got, valid, c.want)
		}
	}
	for _, raw := range []string{"", "wide", "500kk", "-1", "1e400", "3000000000"} {
		if got, valid := parseRouteFloor(raw); valid {
			t.Fatalf("parseRouteFloor(%q) = %d, want a refusal", raw, got)
		}
	}
}

// TestRouteFloorLabel proves the floor reads back as the guard spells it.
func TestRouteFloorLabel(t *testing.T) {
	cases := map[int]string{
		0:         "off",
		250_000:   "250k",
		500_000:   "500k",
		1_000_000: "1M",
		2_000_000: "2M",
	}
	for floor, want := range cases {
		if got := RouteFloorLabel(floor); got != want {
			t.Fatalf("RouteFloorLabel(%d) = %q, want %q", floor, got, want)
		}
	}
}

// TestLoadConfigRouteFloor pins the floor's three doors: the default, the file
// in the grammar the guard parses, and the environment over the file.
func TestLoadConfigRouteFloor(t *testing.T) {
	// The seam clears the other doors but not this one, so the default case
	// below would read whatever the operator exported.
	t.Setenv("SIN_ROUTE_CONTEXT", "")
	seamHome(t, "")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RouteFloor != RouteFloorDefault {
		t.Fatalf("RouteFloor = %d, want the default %d", cfg.RouteFloor, RouteFloorDefault)
	}

	file := []struct {
		body string
		want int
	}{
		{"route-context 1m\n", 1_000_000},
		{"route-context off\n", 0},
		{"route-context 250000\n", 250_000},
		{"route-context \"500k\"\n", 500_000},
		{"route-context 1.5m\n", 1_500_000},
	}
	for _, c := range file {
		seamHome(t, c.body)
		cfg, err := LoadConfig()
		if err != nil {
			t.Fatalf("%q: %v", c.body, err)
		}
		if cfg.RouteFloor != c.want {
			t.Fatalf("%q: RouteFloor = %d, want %d", c.body, cfg.RouteFloor, c.want)
		}
	}

	seamHome(t, "route-context 1m\n")
	t.Setenv("SIN_ROUTE_CONTEXT", "250k")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RouteFloor != 250_000 {
		t.Fatalf("RouteFloor = %d, want the environment's 250k over the file's 1m", cfg.RouteFloor)
	}

	// The environment's own off is a floor nobody set, and it wins too.
	t.Setenv("SIN_ROUTE_CONTEXT", "off")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RouteFloor != 0 {
		t.Fatalf("RouteFloor = %d, want the environment's off", cfg.RouteFloor)
	}
}

// TestLoadConfigRefusesRouteFloor proves a value the guard cannot parse is
// refused where it is written, never routed on.
func TestLoadConfigRefusesRouteFloor(t *testing.T) {
	t.Setenv("SIN_ROUTE_CONTEXT", "")
	seamHome(t, "turn-limit 1000\nroute-context 500kk\n")
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "sin", configName)

	cfg, err := LoadConfig()
	if err == nil {
		t.Fatal("an unparseable floor was accepted")
	}
	var ce *ConfigError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v (%T), want a *ConfigError", err, err)
	}
	if ce.Path != path || ce.Line != 2 {
		t.Fatalf("ConfigError = %+v, want %s line 2", ce, path)
	}
	if !strings.Contains(ce.Err.Error(), "500kk") || !strings.Contains(ce.Err.Error(), "off") {
		t.Fatalf("err = %v, want the value and the accepted spellings", ce.Err)
	}
	if !reflect.DeepEqual(cfg, Config{}) {
		t.Fatalf("cfg = %+v, want the zero value", cfg)
	}

	seamHome(t, "")
	t.Setenv("SIN_ROUTE_CONTEXT", "wide")
	_, err = LoadConfig()
	if err == nil || !strings.Contains(err.Error(), "SIN_ROUTE_CONTEXT") {
		t.Fatalf("err = %v, want SIN_ROUTE_CONTEXT refused", err)
	}
	if errors.As(err, &ce) && (ce.Path != "" || ce.Line != 0) {
		t.Fatalf("ConfigError = %+v, want no file and no line for the environment", ce)
	}
}
