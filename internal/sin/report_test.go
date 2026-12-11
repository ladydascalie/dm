package sin

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReports pins each headless section. The reports read the config and the
// filesystem, so the test owns both: a temporary home, one config file, and one
// skill set.
func TestReports(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))

	dir := filepath.Join(home, ".config", "sin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// The config file is present, the key is not: a report must not need one.
	if err := os.WriteFile(filepath.Join(dir, configName), []byte("turn-limit 200000\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := Config{
		Model:     "test/model",
		Window:    1048576,
		TurnLimit: 200000,
		Dir:       dir,
		State:     filepath.Join(home, ".local", "state", "sin"),
		Workspace: filepath.Join(home, "work"),
	}
	prompts := Prompts{
		Base:    "you are sin",
		Source:  "prompts/system.md",
		Context: []ContextFile{{Path: filepath.Join(home, "work", "AGENTS.md"), Body: "rule one"}},
		Skills: []Skill{
			{Name: "alpha", Description: "does alpha", Path: "/skills/alpha/SKILL.md"},
			{Name: "beta", Description: "does beta", Path: "/skills/beta/SKILL.md", Hidden: true},
		},
		Fold: "fold it",
	}
	prompts.System = prompts.Base + "\n\nrule one"

	log, err := OpenSession(t.TempDir(), "main")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	if err := log.write(Record{Kind: "msg", Msg: &Message{Role: "user", Content: "read a.txt"}}); err != nil {
		t.Fatal(err)
	}

	// line is how a presence row reads: label, path, verdict.
	line := func(label, path, state string) string {
		return fmt.Sprintf("%-8s %-40s %s", label, path, state)
	}

	tests := []struct {
		name string
		run  func(io.Writer)
		want []string
		not  []string
	}{
		{
			name: "config names every path and its presence",
			run:  func(w io.Writer) { ReportConfig(w, cfg) },
			want: []string{
				"model    test/model",
				// The fixture sets no floor, so the row is off. The floor row
				// sits between the model and the window.
				"route    off",
				"window   1048576 tok (1M)",
				"turn cap 200000 tok",
				"rounds   off",
				"dir      " + dir,
				line("config", filepath.Join(dir, configName), "present"),
				line("prompt", filepath.Join(dir, "system.md"), "absent"),
				line("embedded", "prompts/system.md", "present"),
				line("fold", "prompts/fold.md", "present"),
				line("key", filepath.Join(dir, "key"), "absent"),
				line("agents", filepath.Join(home, ".agents", "AGENTS.md"), "absent"),
				line("tools", filepath.Join(dir, "tools"), "absent"),
				line("shipped", filepath.Join(cfg.State, "tools"), "absent"),
				line("state", cfg.State, "absent"),
				line("scratch", filepath.Join(cfg.State, "scratch"), "absent"),
			},
			not: []string{"key from"},
		},
		{
			name: "prompt names the parts and prints both prompts",
			run:  func(w io.Writer) { ReportPrompt(w, prompts) },
			want: []string{
				"preamble  prompts/system.md  11 chars",
				"context   " + filepath.Join(home, "work", "AGENTS.md") + "  8 chars",
				"skills    1 advertised",
				"total     21 chars  ~5 tok",
				"you are sin\n\nrule one",
				"--- fold  prompts/fold.md  7 chars ---\nfold it",
			},
			not: []string{"does beta"},
		},
		{
			name: "skills split advertised from hidden",
			run:  func(w io.Writer) { ReportSkills(w, prompts) },
			want: []string{
				fmt.Sprintf("%-11s %-22s %5d chars  %s", "advertised", "alpha", 10, "/skills/alpha/SKILL.md"),
				fmt.Sprintf("%-11s %-22s %5d chars  %s", "hidden", "beta", 9, "/skills/beta/SKILL.md"),
			},
		},
		{
			name: "tools name the registry and the origin",
			run: func(w io.Writer) {
				ReportTools(w, cfg, Options{Prompts: &prompts, Env: func(string) string { return "" }}, "main")
			},
			want: []string{
				fmt.Sprintf("%-34s %-9s %s", "bash", "direct", "builtin"),
				fmt.Sprintf("%-34s %-9s %s", "edit", "direct", "builtin"),
				fmt.Sprintf("%-34s %-9s %s", "read", "direct", "builtin"),
				fmt.Sprintf("%-34s %-9s %s", "skill", "direct", "builtin"),
				fmt.Sprintf("%-34s %-9s %s", "write", "direct", "builtin"),
			},
			// A registry with no host has no ask tool and no background command.
			not: []string{"ask"},
		},
		{
			name: "a set door lists the dm tool by name and origin",
			run: func(w io.Writer) {
				ReportTools(w, cfg, Options{Prompts: &prompts, DM: &fakeDoor{}, Env: func(string) string { return "" }}, "main")
			},
			want: []string{fmt.Sprintf("%-34s %-9s %s", "dm", "direct", "builtin")},
		},
		{
			name: "a nil door names the dm tool absent",
			run: func(w io.Writer) {
				ReportTools(w, cfg, Options{Prompts: &prompts, Env: func(string) string { return "" }}, "main")
			},
			want: []string{"note: dm has no door, so no dm tool is registered"},
			not:  []string{"dm                                 direct"},
		},
		{
			name: "stats read the log alone",
			run:  func(w io.Writer) { ReportStats(w, log, "main") },
			want: []string{
				"session main",
				"1 turn",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			tc.run(&b)
			out := b.String()
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q:\n%s", want, out)
				}
			}
			for _, not := range tc.not {
				if strings.Contains(out, not) {
					t.Errorf("unwanted %q:\n%s", not, out)
				}
			}
		})
	}
}

// TestReportShippedTools pins the seam a live agent has: a report build must
// install the embedded wrappers into <state>/tools, exactly where the agent
// does, and discovery must then find all five. Before the build, the shipped
// row in --config reads absent, so the operator can see the install happen.
func TestReportShippedTools(t *testing.T) {
	// The MCP file is the machine's own state; this build pins the shipped
	// wrappers, so it reads a file that is not there.
	t.Setenv(MCPConfigEnv, filepath.Join(t.TempDir(), "mcp.json"))
	home := t.TempDir()
	cfg := Config{
		Model:     "test/model",
		Dir:       filepath.Join(home, ".config", "sin"),
		State:     t.TempDir(),
		Workspace: t.TempDir(),
	}
	shipped := filepath.Join(cfg.State, "tools")
	row := func(state string) string {
		return fmt.Sprintf("%-8s %-40s %s", "shipped", shipped, state)
	}

	configOut := func() string {
		var b bytes.Buffer
		ReportConfig(&b, cfg)
		return b.String()
	}
	if out := configOut(); !strings.Contains(out, row("absent")) {
		t.Errorf("shipped row before the build:\n%s", out)
	}

	var b bytes.Buffer
	notes := ReportTools(&b, cfg, Options{Env: func(string) string { return "" }}, "main")
	if len(notes) != 0 {
		t.Errorf("ReportTools notes %q, want none", notes)
	}
	// The listing has a door on the live path and none here, so it names the
	// dm tool absent rather than listing a verb the model could not run.
	if out := b.String(); !strings.Contains(out, "note: dm has no door") {
		t.Errorf("the listing does not name the absent dm tool:\n%s", out)
	}
	out := b.String()
	for _, name := range []string{"mem", "plan", "ved-edit", "ved-insert", "ved-sub"} {
		origin := "sin-tool-" + name
		want := fmt.Sprintf("%-34s %-9s %s", name, "direct", origin)
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}

	if out := configOut(); !strings.Contains(out, row("present")) {
		t.Errorf("shipped row after the build:\n%s", out)
	}
	if _, err := os.Stat(shipped); err != nil {
		t.Errorf("shipped dir: %v", err)
	}
}

// TestConfigScratchRowNamesTheDirectory proves the config row names the scratch
// root and flips from absent to present when a session has made one.
func TestConfigScratchRowNamesTheDirectory(t *testing.T) {
	state := t.TempDir()
	cfg := Config{Dir: t.TempDir(), State: state}
	root := filepath.Join(state, "scratch")
	row := func(verdict string) string {
		return fmt.Sprintf("%-8s %-40s %s", "scratch", root, verdict)
	}

	var b bytes.Buffer
	ReportConfig(&b, cfg)
	if !strings.Contains(b.String(), row("absent")) {
		t.Fatalf("scratch row before a session opens:\n%s", b.String())
	}

	if err := os.MkdirAll(filepath.Join(root, "main"), 0o755); err != nil {
		t.Fatal(err)
	}
	b.Reset()
	ReportConfig(&b, cfg)
	if !strings.Contains(b.String(), row("present")) {
		t.Fatalf("scratch row after a session opens:\n%s", b.String())
	}
}

// TestConfigRouteRowNamesTheFloor proves the --config report names the resolved
// routing floor in the guard's spelling, and says off when a config floors
// nothing.
func TestConfigRouteRowNamesTheFloor(t *testing.T) {
	cases := []struct {
		floor int
		want  string
	}{
		{RouteFloorDefault, "route    500k ctx"},
		{250_000, "route    250k ctx"},
		{1_000_000, "route    1M ctx"},
		{0, "route    off"},
	}
	for _, c := range cases {
		var b bytes.Buffer
		ReportConfig(&b, Config{Model: "test/model", RouteFloor: c.floor})
		if !strings.Contains(b.String(), c.want) {
			t.Fatalf("floor %d, want the row %q:\n%s", c.floor, c.want, b.String())
		}
	}
}

// TestConfigRouteRowFollowsTheFile proves the row reads what the config
// resolved, not a constant: the file moves it and the environment moves it
// again.
func TestConfigRouteRowFollowsTheFile(t *testing.T) {
	t.Setenv("SIN_ROUTE_CONTEXT", "")
	seamHome(t, "model \"test/model\"\nroute-context 1m\n")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	ReportConfig(&b, cfg)
	if !strings.Contains(b.String(), "route    1M ctx") {
		t.Fatalf("the file's 1m is not in the report:\n%s", b.String())
	}

	t.Setenv("SIN_ROUTE_CONTEXT", "off")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	b.Reset()
	ReportConfig(&b, cfg)
	if !strings.Contains(b.String(), "route    off") {
		t.Fatalf("the environment's off is not in the report:\n%s", b.String())
	}
}

// reportConfig is the --config output for one runtime setting, with a PATH the
// test owns.
func reportConfig(t *testing.T, runtime string) string {
	t.Helper()
	var b bytes.Buffer
	ReportConfig(&b, Config{
		Model:   "test/model",
		Window:  1048576,
		Runtime: runtime,
		Dir:     t.TempDir(),
		State:   t.TempDir(),
	})
	return b.String()
}

// rowRuntime reads the interpreter the runtime row names.
func rowRuntime(t *testing.T, out string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, "runtime  ") {
			continue
		}
		rest := strings.TrimPrefix(line, "runtime  ")
		rest = strings.TrimPrefix(rest, "auto: ")
		if i := strings.Index(rest, " "); i >= 0 {
			return rest[:i]
		}
		return rest
	}
	t.Fatalf("no runtime row:\n%s", out)
	return ""
}

// toolDefault reads the interpreter the run tool's description names as its
// default.
func toolDefault(t *testing.T, desc string) string {
	t.Helper()
	const marker = "defaults to "
	i := strings.LastIndex(desc, marker)
	if i < 0 {
		t.Fatalf("description names no default: %s", desc)
	}
	rest := desc[i+len(marker):]
	if j := strings.IndexAny(rest, ".,; "); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

// TestReportRuntimeRow pins the three answers --config gives for the batch
// door: the probe found one, the config named one, and nothing resolved. Each
// case owns the PATH, so the test never reads the machine's interpreters.
func TestReportRuntimeRow(t *testing.T) {
	withPython := t.TempDir()
	fakeInterpreter(t, withPython, "python3", "")
	none := t.TempDir()

	tests := []struct {
		name    string
		path    string
		runtime string
		want    string
	}{
		{"the probe finds python3", withPython, RuntimeAuto, "runtime  auto: python3 (" + filepath.Join(withPython, "python3") + ")"},
		{"the config names python3", withPython, "python3", "runtime  python3 (" + filepath.Join(withPython, "python3") + ")"},
		{"nothing resolves", none, RuntimeAuto, "runtime  auto: none"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PATH", tc.path)
			out := reportConfig(t, tc.runtime)
			if !strings.Contains(out, tc.want) {
				t.Errorf("missing %q:\n%s", tc.want, out)
			}
			// The row sits with the settings: after the turn cap, before dir.
			capAt := strings.Index(out, "turn cap ")
			runAt := strings.Index(out, "runtime  ")
			dirAt := strings.Index(out, "dir      ")
			if capAt < 0 || runAt < 0 || dirAt < 0 || capAt >= runAt || runAt >= dirAt {
				t.Errorf("runtime row is not after the turn cap and before dir:\n%s", out)
			}
		})
	}
}

// TestRunToolNamesDefault pins the description the model reads: one clause,
// naming the interpreter a call with no language gets. It never lists the probe
// order.
func TestRunToolNamesDefault(t *testing.T) {
	dir := t.TempDir()
	fakeInterpreter(t, dir, "python3", "")
	t.Setenv("PATH", dir)

	r := newRegistry(toolsConfig{root: t.TempDir(), runtime: RuntimeAuto})
	decl, ok := r.fns["run"]
	if !ok {
		t.Fatal("the run tool is not registered")
	}
	desc := decl.decl.Function.Description
	if got := toolDefault(t, desc); got != "python3" {
		t.Errorf("tool default = %q, want python3: %s", got, desc)
	}
	for _, not := range []string{"lua", "node, deno", "probe"} {
		if strings.Contains(desc, not) {
			t.Errorf("description lists %q: %s", not, desc)
		}
	}
	props, _ := decl.decl.Function.Parameters["properties"].(map[string]any)
	lang, _ := props["language"].(map[string]any)
	if got, _ := lang["description"].(string); !strings.Contains(got, "Defaults to python3.") {
		t.Errorf("language description = %q, want the default named", got)
	}
}

// TestRowAndToolNameOneRuntime holds the seam the plan asks for: for one config
// the row the operator reads and the default the model reads name the same
// interpreter, because both resolve through the same function.
func TestRowAndToolNameOneRuntime(t *testing.T) {
	dir := t.TempDir()
	fakeInterpreter(t, dir, "python3", "")
	fakeInterpreter(t, dir, "lua", "")
	t.Setenv("PATH", dir)

	tests := []struct {
		runtime string
		want    string
	}{
		{RuntimeAuto, "python3"},
		{"lua", "lua"},
	}
	for _, tc := range tests {
		t.Run(tc.runtime, func(t *testing.T) {
			row := rowRuntime(t, reportConfig(t, tc.runtime))
			r := newRegistry(toolsConfig{root: t.TempDir(), runtime: tc.runtime})
			decl := r.fns["run"]
			tool := toolDefault(t, decl.decl.Function.Description)
			if row != tool {
				t.Fatalf("row names %q, tool names %q for runtime %q", row, tool, tc.runtime)
			}
			if row != tc.want {
				t.Fatalf("both name %q, want %q", row, tc.want)
			}
		})
	}
}
