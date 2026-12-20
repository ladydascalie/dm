package sin

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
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
		{"keys with no block", "keys\n", "line 1: keys wants a block of key names and values"},
		{"keys with a value", "keys \"work\"\n", "line 1: keys wants a block of key names and values"},
		{"keys twice", "keys {\n  work \"sk-a\"\n}\nkeys {\n  other \"sk-b\"\n}\n", "line 4: keys is set twice"},
		{"key with no value", "keys {\n  work\n}\n", "line 2: a key wants one string, got \"}\""},
		{"key with a bare value", "keys {\n  work 7\n}\n", "line 2: a key wants one string, got \"7\""},
		// The wrong value is on line 3 and the refusal names the child's own
		// line, because the child is what the operator named.
		{"key with a bare value on the next line", "keys {\n  work\n  7\n}\n", "line 2: a key wants one string, got \"7\""},
		{"key with two values", "keys {\n  work \"sk-a\" \"sk-b\"\n}\n", "line 2: a key wants one string, got \"sk-b\""},
		{"key set twice", "keys {\n  work \"sk-a\"\n  work \"sk-b\"\n}\n", "line 3: key work is set twice"},
		{"unclosed keys block", "keys {\n  work \"sk-a\"\n", "line 1: keys block is not closed"},
		{"a key with no name", "keys {\n  \"sk-a\"\n}\n", "line 2: a key wants a name, got \"sk-a\""},
		{"default-key names nothing", "default-key \"work\"\n", "line 1: default-key \"work\" names no key in the keys block"},
		{"default-key names a stranger", "keys {\n  work \"sk-a\"\n}\ndefault-key \"home\"\n", "line 4: default-key \"home\" names no key in the keys block"},
		{"empty default-key", "default-key \"\"\n", "line 1: default-key \"\" names no key in the keys block"},
		{"empty default-key beside a healthy block", "keys {\n  work \"sk-a\"\n}\ndefault-key \"\"\n", "line 4: default-key \"\" names no key in the keys block"},
		{"default-key set twice", "keys {\n  work \"sk-a\"\n}\ndefault-key \"work\"\ndefault-key \"work\"\n", "line 5: default-key is set twice"},
		{"default-key not a string", "keys {\n  work \"sk-a\"\n}\ndefault-key work\n", "line 4: default-key wants a string, got \"work\""},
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
	path := filepath.Join(dir, configName)
	if fs, err := readSettings(path); err != nil || fs.Model != "" || fs.TurnLimit != nil {
		t.Fatalf("missing file = %+v, %v", fs, err)
	}

	body := "model \"someone/else\"\nturn-limit 1500\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	fs, err := readSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if fs.Model != "someone/else" || fs.TurnLimit == nil || *fs.TurnLimit != 1500 {
		t.Fatalf("settings = %+v", fs)
	}

	if err := os.WriteFile(path, []byte("rounds 2\ncolour \"red\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = readSettings(path)
	if err == nil {
		t.Fatal("a malformed config file was accepted")
	}
	if !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("err = %v, want the path and the line", err)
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
	path := filepath.Join(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "dm"), configName)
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
	path := filepath.Join(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "dm"), configName)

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

// rewriteConfig rewrites the seam's settings file, which is what an operator's
// edit looks like to a running lane.
func rewriteConfig(t *testing.T, body string) {
	t.Helper()
	path := filepath.Join(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "dm"), configName)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// reloadNow does what a lane does at the start of a turn: read the file again
// and apply the two settings a turn reads.
func reloadNow(t *testing.T, a *Agent, roundsOverride int) {
	t.Helper()
	caps, err := ReadTurnCaps()
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	a.ApplyTurnCaps(caps, roundsOverride)
}

// TestRaisedCapReachesTheNextTurn proves the reload's whole point: the lane was
// built with rounds 3, the file is raised to 12, and the next turn runs past 3
// without asking, because it read the new number.
func TestRaisedCapReachesTheNextTurn(t *testing.T) {
	seamHome(t, "rounds 3\n")
	srv := newAnswerServer(t,
		streamCall("bogus", 10, 5),
		streamCall("bogus", 10, 5),
		streamCall("bogus", 10, 5),
		streamText("done: the raised cap ran on", 10, 5),
	)
	ask := &stubAsker{answers: []string{answerContinue}}
	a := gateAgent(t, srv.URL, Config{Rounds: 3}, Options{Asker: ask})

	rewriteConfig(t, "rounds 12\n")
	// The reloader is the call the view's wrapper makes at the start of a turn.
	NewCapsReloader(a, 0, io.Discard).Reload()

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if ask.calls != 0 {
		t.Fatalf("asks = %d, want none: the turn did not read the raised cap", ask.calls)
	}
	if recs := gates(a.log); len(recs) != 0 {
		t.Fatalf("gate records = %+v, want none under 12 rounds", recs)
	}
	if srv.count() != 4 {
		t.Fatalf("requests = %d, want 3 rounds and the answer", srv.count())
	}
}

// TestLoweredCapAsksAboutTheNewNumber proves the reverse, and that the gate's
// own wording moves with the file: built with 12, cut to 1, the turn asks at
// round 1 and the question names 1 more, then 2 more after the Continue.
func TestLoweredCapAsksAboutTheNewNumber(t *testing.T) {
	seamHome(t, "rounds 12\n")
	srv := newAnswerServer(t,
		streamCall("bogus", 10, 5),
		streamCall("bogus", 10, 5),
		streamCall("bogus", 10, 5),
		streamText("done: carried on", 10, 5),
	)
	ask := &stubAsker{answers: []string{answerContinue, answerContinue}}
	a := gateAgent(t, srv.URL, Config{Rounds: 12}, Options{Asker: ask})

	rewriteConfig(t, "rounds 1\n")
	NewCapsReloader(a, 0, io.Discard).Reload()

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if ask.calls != 2 {
		t.Fatalf("asks = %d, want one at round 1 and one at round 2", ask.calls)
	}
	if got := ask.requests[0].Boundary.Allowance; got != 1 {
		t.Fatalf("the first boundary names allowance %d, want the file's 1", got)
	}
	if got := ask.requests[0].Questions[0].Question; !strings.Contains(got, "Continue for 1 more") {
		t.Fatalf("the first gate asks %q, want it to name 1 more", got)
	}
	if got := ask.requests[1].Questions[0].Question; !strings.Contains(got, "Continue for 2 more") {
		t.Fatalf("the second gate asks %q, want it to name 2 more", got)
	}
}

// TestReloadKeepsTheRoundFlag proves a reload cannot take back the number the
// operator gave this run: --rounds wins over the file at every turn.
func TestReloadKeepsTheRoundFlag(t *testing.T) {
	seamHome(t, "rounds 12\n")
	a := gateAgent(t, "", Config{Rounds: 12}, Options{})
	reloadNow(t, a, 3)
	if a.rounds != 3 {
		t.Fatalf("rounds = %d, want the flag's 3", a.rounds)
	}
}

// TestReloadWithDefaultsIsNoCap proves an empty file still means no cap: the
// reload invents nothing either.
func TestReloadWithDefaultsIsNoCap(t *testing.T) {
	seamHome(t, "")
	a := gateAgent(t, "", Config{Rounds: 6}, Options{})
	reloadNow(t, a, 0)
	if a.rounds != 0 || a.limit != 0 {
		t.Fatalf("caps = %d rounds, %d tokens, want no cap from a defaults-only file", a.rounds, a.limit)
	}
}

// TestReloadKeepsTheLiveModel proves the boundary of the reload: the file's
// model is not the live model, while the file's token cap is applied.
func TestReloadKeepsTheLiveModel(t *testing.T) {
	seamHome(t, "model \"someone/else\"\nrounds 4\nturn-limit 900\n")
	a := gateAgent(t, "", Config{Rounds: 9}, Options{})
	reloadNow(t, a, 0)
	if a.client.Model != "test/model" {
		t.Fatalf("model = %q, want the live session's test/model", a.client.Model)
	}
	if a.rounds != 4 || a.limit != 900 {
		t.Fatalf("caps = %d rounds, %d tokens, want the file's 4 and 900", a.rounds, a.limit)
	}
}

// TestReloadKeepsTheLastGoodCapsAndWarnsOnce proves a file caught mid-edit does
// not fail the lane: the previous caps stay in force, one warning names the
// file, a second reload of the same break says nothing, and a fixed file is
// applied without another word.
func TestReloadKeepsTheLastGoodCapsAndWarnsOnce(t *testing.T) {
	seamHome(t, "rounds 7\nturn-limit 900\n")
	a := gateAgent(t, "", Config{Rounds: 7, TurnLimit: 900}, Options{})
	var warned bytes.Buffer
	r := NewCapsReloader(a, 0, &warned)
	r.Reload()

	rewriteConfig(t, "rounds nope\n")
	r.Reload()
	r.Reload()
	if a.rounds != 7 || a.limit != 900 {
		t.Fatalf("caps = %d rounds, %d tokens, want the last good 7 and 900", a.rounds, a.limit)
	}
	if got := strings.Count(warned.String(), "sin: "); got != 1 {
		t.Fatalf("warnings = %d, want one for one broken file:\n%s", got, warned.String())
	}
	if !strings.Contains(warned.String(), configName) {
		t.Fatalf("the warning does not name the file:\n%s", warned.String())
	}

	rewriteConfig(t, "rounds 9\nturn-limit 700\n")
	r.Reload()
	if a.rounds != 9 || a.limit != 700 {
		t.Fatalf("caps = %d rounds, %d tokens, want the fixed 9 and 700", a.rounds, a.limit)
	}
	if got := strings.Count(warned.String(), "sin: "); got != 1 {
		t.Fatalf("warnings = %d after the fix, want still one:\n%s", got, warned.String())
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
	path := filepath.Join(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "dm"), configName)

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

// parseKeysTestSettings is one keys block written the way an operator writes
// it: two entries, one literal and one !command, the second value on its own
// line. Every keys test starts here so the shape is proved once.
const parseKeysTestSettings = `keys {
  work "sk-or-work"
  personal "!echo sk-or-personal"
}
default-key "personal"
`

// TestParseSettingsKeysBlock proves the block reads as a list in file order,
// both value positions, and that default-key may sit above or below it.
func TestParseSettingsKeysBlock(t *testing.T) {
	fs, err := parseSettings(parseKeysTestSettings)
	if err != nil {
		t.Fatal(err)
	}
	if len(fs.Keys) != 2 {
		t.Fatalf("Keys = %+v, want two entries", fs.Keys)
	}
	if fs.Keys[0] != (KeyEntry{Name: "work", Value: "sk-or-work"}) {
		t.Fatalf("Keys[0] = %+v", fs.Keys[0])
	}
	if fs.Keys[1] != (KeyEntry{Name: "personal", Value: "!echo sk-or-personal"}) {
		t.Fatalf("Keys[1] = %+v", fs.Keys[1])
	}
	if fs.DefaultKey != "personal" {
		t.Fatalf("DefaultKey = %q", fs.DefaultKey)
	}

	// default-key first, block second: order never matters, because the
	// cross-check runs once the whole file is read.
	before := `default-key "personal"
` + "keys {\n  work \"sk-or-work\"\n  personal \"sk-or-personal\"\n}\n"
	fs, err = parseSettings(before)
	if err != nil {
		t.Fatal(err)
	}
	if fs.DefaultKey != "personal" || len(fs.Keys) != 2 {
		t.Fatalf("settings = %+v", fs)
	}
}

// TestLoadConfigKeysBlock pins the keys block's precedence: the block is a door
// under the environment and over sin-key, default-key picks its entry, and a
// block with no default runs on the first.
func TestLoadConfigKeysBlock(t *testing.T) {
	// seamHome exports the environment key, so a test that means the block to
	// answer clears it once the seam's own setting is in place.
	keysHome := func(t *testing.T, file string, envKey bool) {
		t.Helper()
		seamHome(t, file)
		t.Setenv("OPENROUTER_API_KEY", "")
		if envKey {
			t.Setenv("OPENROUTER_API_KEY", "sk-env")
		}
	}
	cfgPath := func() string {
		return filepath.Join(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "dm"), configName)
	}

	t.Run("two keys and default-key picks the second", func(t *testing.T) {
		keysHome(t, "keys {\n  work \"sk-or-work\"\n  personal \"sk-or-personal\"\n}\ndefault-key \"personal\"\n", false)
		cfg, err := LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Key != "sk-or-personal" {
			t.Fatalf("Key = %q, want the default-key's entry", cfg.Key)
		}
		if cfg.KeyName != "personal" {
			t.Fatalf("KeyName = %q, want personal", cfg.KeyName)
		}
		if strings.Join(cfg.KeyNames, ",") != "work,personal" {
			t.Fatalf("KeyNames = %v, want file order", cfg.KeyNames)
		}
		if want := cfgPath() + " (keys:personal)"; cfg.KeyFrom != want {
			t.Fatalf("KeyFrom = %q, want %q", cfg.KeyFrom, want)
		}
	})

	t.Run("three keys and no default-key picks the first", func(t *testing.T) {
		keysHome(t, "keys {\n  work \"sk-or-work\"\n  personal \"sk-or-personal\"\n  spare \"sk-or-spare\"\n}\n", false)
		cfg, err := LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Key != "sk-or-work" || cfg.KeyName != "work" {
			t.Fatalf("Key = %q, KeyName = %q, want the first entry", cfg.Key, cfg.KeyName)
		}
		if strings.Join(cfg.KeyNames, ",") != "work,personal,spare" {
			t.Fatalf("KeyNames = %v", cfg.KeyNames)
		}
	})

	t.Run("an empty default-key refuses the load at its own line", func(t *testing.T) {
		// The node is written, so it names an entry and names none. The
		// environment key does not save it: the refusal is the file's shape.
		keysHome(t, "keys {\n  work \"sk-or-work\"\n}\ndefault-key \"\"\n", true)
		cfg, err := LoadConfig()
		if err == nil {
			t.Fatalf("an empty default-key was accepted: %+v", cfg)
		}
		var ce *ConfigError
		if !errors.As(err, &ce) {
			t.Fatalf("err = %v (%T), want a *ConfigError", err, err)
		}
		if ce.Line != 4 {
			t.Fatalf("Line = %d, want 4: the default-key node's own line", ce.Line)
		}
		if want := `default-key "" names no key in the keys block`; !strings.Contains(ce.Error(), want) {
			t.Fatalf("err = %v, want %q", ce, want)
		}
		if !reflect.DeepEqual(cfg, Config{}) {
			t.Fatalf("cfg = %+v, want the zero value", cfg)
		}
	})

	t.Run("a keys block never refuses the env key", func(t *testing.T) {
		keysHome(t, "keys {\n  work \"sk-or-work\"\n  personal \"sk-or-personal\"\n}\n", true)
		cfg, err := LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Key != "sk-env" || cfg.KeyFrom != "OPENROUTER_API_KEY" {
			t.Fatalf("Key = %q from %q, want the environment's", cfg.Key, cfg.KeyFrom)
		}
		// The names still travel, so a session on the env key can switch to
		// either entry, but it runs on none of them.
		if strings.Join(cfg.KeyNames, ",") != "work,personal" {
			t.Fatalf("KeyNames = %v, want both names", cfg.KeyNames)
		}
		if cfg.KeyName != "" {
			t.Fatalf("KeyName = %q, want empty for a key from elsewhere", cfg.KeyName)
		}
	})

	t.Run("a !command value runs", func(t *testing.T) {
		keysHome(t, "keys {\n  work \"!echo sk-or-from-command\"\n}\n", false)
		cfg, err := LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Key != "sk-or-from-command" {
			t.Fatalf("Key = %q, want the command's output", cfg.Key)
		}
		if cfg.KeyName != "work" {
			t.Fatalf("KeyName = %q, want work", cfg.KeyName)
		}
	})

	t.Run("a broken !command refuses only the key that names it", func(t *testing.T) {
		keysHome(t, "keys {\n  work \"!exit 3\"\n  spare \"sk-or-spare\"\n}\ndefault-key \"spare\"\n", false)
		cfg, err := LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Key != "sk-or-spare" || cfg.KeyName != "spare" {
			t.Fatalf("Key = %q, KeyName = %q, want the working entry", cfg.Key, cfg.KeyName)
		}
		// The block is still carried whole, so a session may switch to the
		// broken entry and hear the command fail then.
		if len(cfg.Keys) != 2 {
			t.Fatalf("Keys = %+v, want both entries", cfg.Keys)
		}
	})

	t.Run("the block wins over sin-key", func(t *testing.T) {
		keysHome(t, "keys {\n  work \"sk-or-work\"\n}\n", false)
		dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "dm")
		if err := os.WriteFile(filepath.Join(dir, keyName), []byte("sk-file"), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Key != "sk-or-work" {
			t.Fatalf("Key = %q, want the block's entry over sin-key", cfg.Key)
		}
	})

	t.Run("sin-key still answers a file with no block", func(t *testing.T) {
		keysHome(t, "rounds 4\n", false)
		dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "dm")
		keyPath := filepath.Join(dir, keyName)
		if err := os.WriteFile(keyPath, []byte("sk-file"), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Key != "sk-file" || cfg.KeyFrom != keyPath {
			t.Fatalf("Key = %q from %q, want sin-key", cfg.Key, cfg.KeyFrom)
		}
		if cfg.KeyName != "" || len(cfg.KeyNames) != 0 {
			t.Fatalf("KeyName = %q, KeyNames = %v, want none", cfg.KeyName, cfg.KeyNames)
		}
	})
}

// TestAgentSetKeySwitchesTheSession proves the switch moves every place the next
// request reads its key from: the name, the client, and the router. A reroute
// after the switch carries the new key, so the credential answers the request
// that goes out and not the one the turn started with.
func TestAgentSetKeySwitchesTheSession(t *testing.T) {
	router, api, _ := newRouteServer(t, routeBody(hostCreek, hostDeepInfra))
	router.Key = "sk-or-work"
	log, err := OpenSession(t.TempDir(), "key-switch")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })

	cfg := Config{
		Model: routeTestModel,
		Key:   "sk-or-work",
		Keys: []KeyEntry{
			{Name: "work", Value: "sk-or-work"},
			{Name: "personal", Value: "!echo sk-or-personal"},
		},
		KeyNames:  []string{"work", "personal"},
		KeyName:   "work",
		Workspace: t.TempDir(),
	}
	prompts := Prompts{System: "test system prompt", Fold: "test fold prompt"}
	a := NewAgent(cfg, log, Options{Prompts: &prompts, Env: func(string) string { return "" }, MCP: testMCP()})
	a.client.Router = router

	if a.Key() != "sk-or-work" || a.KeyName() != "work" {
		t.Fatalf("Key = %q, KeyName = %q, want the work entry", a.Key(), a.KeyName())
	}
	if got := strings.Join(a.KeyNames(), ","); got != "work,personal" {
		t.Fatalf("KeyNames = %q, want file order", got)
	}

	// The switch resolves its value again, so a !command runs now.
	if err := a.SetKey("personal"); err != nil {
		t.Fatal(err)
	}
	if a.Key() != "sk-or-personal" {
		t.Fatalf("Key = %q, want the command's output", a.Key())
	}
	if a.KeyName() != "personal" {
		t.Fatalf("KeyName = %q, want personal", a.KeyName())
	}
	if got := router.keyValue(); got != "sk-or-personal" {
		t.Fatalf("router key = %q, want the switched key", got)
	}

	// A reroute reads past the cache, so this is a real request under the new
	// key rather than a cached answer from the old one.
	if table := a.Reroute(context.Background()); table.Err != nil {
		t.Fatalf("reroute: %v", table.Err)
	}
	if got := api.count(); got != 1 {
		t.Fatalf("fetches = %d, want one reroute", got)
	}
	if want := "Bearer sk-or-personal"; api.authorization(0) != want {
		t.Fatalf("authorization = %q, want %q", api.authorization(0), want)
	}

	// A name the block does not hold lists the names it does, in file order.
	err = a.SetKey("home")
	if err == nil || err.Error() != `no key named "home"; keys: work, personal` {
		t.Fatalf("err = %v, want the block's names listed", err)
	}
	if a.KeyName() != "personal" || a.Key() != "sk-or-personal" {
		t.Fatalf("a refused switch moved the session: %q, %q", a.KeyName(), a.Key())
	}
}

// commandKey writes a one-entry keys block naming command through seamHome and
// returns what apiKey answered for it. Every case of a !command failure is
// driven through the real door this way, and nothing reaches the network.
func commandKey(t *testing.T, command string) (string, error) {
	t.Helper()
	seamHome(t, "keys {\n  work \""+command+"\"\n}\n")
	t.Setenv("OPENROUTER_API_KEY", "")
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "dm")
	fs, err := readSettings(filepath.Join(dir, configName))
	if err != nil {
		t.Fatal(err)
	}
	k, _, _, err := apiKey(dir, fs)
	return k, err
}

// TestLoadConfigKeysBlockCommandError proves a failed !command in the keys
// block says why: the exit status and the first stderr line, never stdout.
// Each case runs through apiKey from a seamHome file, so the whole door is
// exercised and nothing reaches the network.
func TestLoadConfigKeysBlockCommandError(t *testing.T) {
	t.Run("a one-line stderr names the reason", func(t *testing.T) {
		_, err := commandKey(t, "!echo boom >&2; exit 1")
		if err == nil || err.Error() != "key command: exit status 1: boom" {
			t.Fatalf("err = %v, want the exit status and the line", err)
		}
		// The exit status still reads as itself through the wrap.
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 1 {
			t.Fatalf("err = %v, want the wrapped exit status", err)
		}
	})

	t.Run("a two-line stderr gives only the first line", func(t *testing.T) {
		_, err := commandKey(t, "!echo first >&2; echo second >&2; exit 1")
		if err == nil || err.Error() != "key command: exit status 1: first" {
			t.Fatalf("err = %v, want the first line alone", err)
		}
	})

	t.Run("an empty stderr gives the plain exit status", func(t *testing.T) {
		_, err := commandKey(t, "!exit 1")
		if err == nil || err.Error() != "key command: exit status 1" {
			t.Fatalf("err = %v, want no trailing colon", err)
		}
		// Whitespace is no output either, so it leaves the same plain message.
		_, err = commandKey(t, "!printf '   \\n' >&2; exit 1")
		if err == nil || err.Error() != "key command: exit status 1" {
			t.Fatalf("err = %v, want whitespace treated as no output", err)
		}
	})

	t.Run("a long stderr line is cut and marked", func(t *testing.T) {
		long := strings.Repeat("a", stderrLineMax+50)
		_, err := commandKey(t, "!echo "+long+" >&2; exit 1")
		want := "key command: exit status 1: " + strings.Repeat("a", stderrLineMax) + "..."
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v, want the line cut at %d runes", err, stderrLineMax)
		}
	})

	t.Run("a zero exit with stderr is a success that prints nothing", func(t *testing.T) {
		var k string
		var err error
		out := captureStderr(t, func() {
			k, err = commandKey(t, "!echo sk-or-quiet; echo warning >&2")
		})
		if err != nil {
			t.Fatalf("err = %v, want a working command", err)
		}
		if k != "sk-or-quiet" {
			t.Fatalf("key = %q, want the command's stdout", k)
		}
		// The child's stderr is captured, not passed on, so a warning from a
		// command that worked reaches no one.
		if out != "" {
			t.Fatalf("stderr = %q, want nothing printed", out)
		}
	})

	t.Run("the error holds no stdout bytes", func(t *testing.T) {
		_, err := commandKey(t, "!echo sk-or-leak; echo boom >&2; exit 1")
		if err == nil {
			t.Fatal("a failing command resolved")
		}
		if !strings.Contains(err.Error(), "boom") {
			t.Fatalf("err = %v, want the stderr reason", err)
		}
		// stdout may be the secret, so not one byte of it may travel in the
		// message the views print.
		if strings.Contains(err.Error(), "sk-or-leak") {
			t.Fatalf("err = %v, want no stdout in the error", err)
		}
	})
}

// TestLoadConfigKeysBlockCommandErrorControlBytes proves a control byte in a
// command's stderr never reaches the error text. Both doors print the error raw,
// so a carriage return would hide the exit status on the row and a CSI or OSC
// sequence would erase the prefix or write the clipboard.
func TestLoadConfigKeysBlockCommandErrorControlBytes(t *testing.T) {
	// The commands are written for /bin/sh, so an escape the KDL scanner has no
	// spelling for travels as printf's own octal: \\ is one backslash here.
	tests := []struct {
		name    string
		command string
		want    string
	}{
		{
			"a carriage return leaves a space between the words",
			"!printf 'x\\\\rKey is fine, nothing wrong' >&2; exit 1",
			"key command: exit status 1: x Key is fine, nothing wrong",
		},
		{
			"a CSI erase is dropped",
			"!printf 'x\\\\033[2K\\\\rall good, no problem' >&2; exit 1",
			"key command: exit status 1: x [2K all good, no problem",
		},
		{
			"an OSC 52 sequence is dropped",
			"!printf '\\\\033]52;c;c2VjcmV0\\\\007' >&2; exit 1",
			"key command: exit status 1: ]52;c;c2VjcmV0",
		},
		{
			"a stderr of nothing but controls leaves the plain exit status",
			"!printf '\\\\r\\\\r' >&2; exit 1",
			"key command: exit status 1",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := commandKey(t, tc.command)
			if err == nil {
				t.Fatal("a failing command resolved")
			}
			got := err.Error()
			if got != tc.want {
				t.Fatalf("err = %q, want %q", got, tc.want)
			}
			// Nothing the terminal would act on survives, and the exit status
			// is still the first thing the operator reads.
			for _, r := range got {
				if r < 0x20 || r == 0x7f || r >= 0x80 && r <= 0x9f {
					t.Fatalf("err = %q, want no control rune %U", got, r)
				}
			}
			if !strings.HasPrefix(got, "key command: exit status 1") {
				t.Fatalf("err = %q, want the exit status first", got)
			}
		})
	}
}

// TestLoadConfigKeysBlockCommandErrorSkipsSaverNote proves os/exec's own
// omission line is never reported as the command's reason: a command that fills
// the 32 KiB prefix with spaces has its real reason at the end of the capture.
func TestLoadConfigKeysBlockCommandErrorSkipsSaverNote(t *testing.T) {
	_, err := commandKey(t, "!printf '%70000s' '' >&2; echo real reason >&2; exit 1")
	if err == nil {
		t.Fatal("a failing command resolved")
	}
	if err.Error() != "key command: exit status 1: real reason" {
		t.Fatalf("err = %q, want the command's own reason", err.Error())
	}
	if strings.Contains(err.Error(), "omitting") {
		t.Fatalf("err = %q, want no saver placeholder", err.Error())
	}
}

// TestAgentSetKeyWithoutABlock proves a session whose key came from the
// environment, sin-key or pi has nothing to switch to and says so.
func TestAgentSetKeyWithoutABlock(t *testing.T) {
	log, err := OpenSession(t.TempDir(), "keyless-block")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	a := &Agent{client: &Client{Key: "k", Model: "m"}, log: log}
	if err := a.SetKey("work"); err == nil || err.Error() != "no keys block in sin.kdl" {
		t.Fatalf("err = %v, want the missing block named", err)
	}
	if got := a.KeyNames(); len(got) != 0 {
		t.Fatalf("KeyNames = %v, want none", got)
	}
}

// TestClientKeyLiteralStaysUsable proves the exported Key field still answers a
// literal client a test builds, which is what the same lock the model uses is
// for.
func TestClientKeyLiteralStaysUsable(t *testing.T) {
	c := &Client{Key: "sk-literal"}
	if got := c.KeyOf(); got != "sk-literal" {
		t.Fatalf("KeyOf = %q, want the literal field", got)
	}
	c.SetKeyId("sk-moved")
	if c.Key != "sk-moved" {
		t.Fatalf("Key = %q, want the switch written to the field", c.Key)
	}
}

// TestScratchPruneSeesTheWorkspaceKeyedShape proves the two halves agree: the
// path ScratchDir makes is one the pruner walks, an old workspace scratch
// directory goes with both of its levels, and a kept session directory holds its
// workspace directory while an old sibling session directory still goes.
func TestScratchPruneSeesTheWorkspaceKeyedShape(t *testing.T) {
	state, one, two := t.TempDir(), t.TempDir(), t.TempDir()
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC)
	old := now.Add(-90 * 24 * time.Hour)

	// Two workspaces, one session id, all three directories old.
	mine := ScratchDir(state, one, "s1")
	sibling := ScratchDir(state, one, "s2")
	other := ScratchDir(state, two, "s1")
	if mine == other {
		t.Fatal("two workspaces with one session id share a scratch directory")
	}
	for _, dir := range []string{mine, sibling, other} {
		probe := filepath.Join(dir, "probe.py")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(probe, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(probe, old, old); err != nil {
			t.Fatal(err)
		}
		// The directory's own stamp is old too, which is the case the newest
		// ModTime rule exists for.
		if err := os.Chtimes(dir, old, old); err != nil {
			t.Fatal(err)
		}
	}

	// The keep list the view builds for this run: the workspace's directory and
	// the session's own inside it.
	_, err := PruneState(state, now, PruneOptions{
		Days: 30,
		Keep: []string{filepath.Dir(mine), mine},
	})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if _, err := os.Stat(filepath.Join(mine, "probe.py")); err != nil {
		t.Errorf("this run's scratch file is gone: %v", err)
	}
	if _, err := os.Stat(filepath.Join(sibling, "probe.py")); err == nil {
		t.Error("an old sibling session directory is still there, want it pruned")
	}
	if _, err := os.Stat(other); err == nil {
		t.Error("another workspace's old scratch directory is still there, want it pruned")
	}

	// Keeping the session's directory alone is enough: a named path holds the
	// directory around it, because an os.RemoveAll takes a whole subtree and the
	// pruner spares a directory while anything inside it is named. The view
	// still names the parent beside the session directory, which is harmless and
	// says the intent, but the contract no longer depends on it.
	stateBare, wsBare := t.TempDir(), t.TempDir()
	bare := ScratchDir(stateBare, wsBare, "s1")
	if err := os.MkdirAll(bare, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(bare, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Dir(bare), old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := PruneState(stateBare, now, PruneOptions{Days: 30, Keep: []string{bare}}); err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if _, err := os.Stat(bare); err != nil {
		t.Errorf("keeping the session directory alone did not spare it: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(bare)); err != nil {
		t.Errorf("the workspace directory holding the named session directory is gone: %v", err)
	}

	// With nothing kept, one pass takes the whole workspace-keyed tree: the
	// pruner walks two levels of it, not the old flat one.
	state2, ws := t.TempDir(), t.TempDir()
	deep := ScratchDir(state2, ws, "s1")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(deep, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Dir(deep), old, old); err != nil {
		t.Fatal(err)
	}
	got, err := PruneState(state2, now, PruneOptions{Days: 30})
	if err != nil {
		t.Fatalf("PruneState: %v", err)
	}
	if _, err := os.Stat(deep); err == nil {
		t.Error("an old workspace-keyed scratch directory survived a prune")
	}
	if len(got.Removed) == 0 {
		t.Error("the report named nothing, want the scratch directory")
	}
}

// TestLoadConfigReadsTheGateStore proves the gate is resolved once at load: the
// toggle and the entry count come from the store the workspace's origin names,
// and a store that refuses to read leaves the session running with the gate off
// and the reason in the note.
func TestLoadConfigReadsTheGateStore(t *testing.T) {
	seamHome(t, "")
	// A workspace inside the repository this test runs in has an origin, so the
	// identity resolves through the real git on PATH.
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	repo := ResolveUpstream(GitCommand, wd)
	if repo == "" {
		t.Skip("this test needs a git checkout with an origin")
	}
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "dm")
	write := func(body string) {
		t.Helper()
		path := filepath.Join(dir, "sin-allow", allowStoreName(repo)+".jsonl")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write(`{"repo":"` + repo + `","gate":"on"}` + "\n" + `{"tool":"bash","args":{"command":"ls"}}` + "\n")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("a store with a bad line refused the session: %v", err)
	}
	if !cfg.GateOn || cfg.GateRepo != repo || cfg.GateEntries != 1 || cfg.GateNote != "" {
		t.Fatalf("gate = on %v repo %q entries %d note %q, want on, %q, 1, none",
			cfg.GateOn, cfg.GateRepo, cfg.GateEntries, cfg.GateNote, repo)
	}
	if cfg.GatePath != filepath.Join(dir, "sin-allow", allowStoreName(repo)+".jsonl") {
		t.Fatalf("GatePath = %q", cfg.GatePath)
	}
	if cfg.GateHash == "" {
		t.Fatal("GateHash is empty for a store that exists")
	}

	// A malformed line leaves the session running, the gate off and the reason
	// recorded for the report.
	write(`{"repo":"` + repo + `","gate":"on"}` + "\n" + "not json\n")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatalf("a malformed store refused the session: %v", err)
	}
	if cfg.GateOn {
		t.Fatal("a malformed store left the gate on")
	}
	if !strings.Contains(cfg.GateNote, "line 2") {
		t.Fatalf("GateNote = %q, want the line named", cfg.GateNote)
	}
}
