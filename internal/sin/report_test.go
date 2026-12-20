package sin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestReports pins each headless section. The reports read the config and the
// filesystem, so the test owns both: a temporary home, one config file, and one
// skill set.
func TestReports(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))

	dir := filepath.Join(home, ".config")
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
				line("prompt", filepath.Join(dir, promptName), "absent"),
				line("embedded", "prompts/system.md", "present"),
				line("fold", "prompts/fold.md", "present"),
				line("key", filepath.Join(dir, keyName), "absent"),
				line("agents", filepath.Join(home, ".agents", "AGENTS.md"), "absent"),
				line("tools", filepath.Join(dir, toolsName), "absent"),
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
		Dir:       filepath.Join(home, ".config"),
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

// routeFixture builds one host table by hand: two hosts, one clearing the
// floors, so the renderer's mark and its numbers are both visible.
func routeFixture() RouteTable {
	tps := 156.0
	lat := 1200.0
	up := 99.5
	slow := 40.0
	return RouteTable{
		Model: "deepseek/deepseek-v4.1-flash",
		Floor: RouteFloorDefault,
		Order: []string{"deepinfra"},
		Rows: []RouteHost{
			{
				Slug: "deepinfra", Name: "DeepInfra", ContextLength: 1_000_000,
				Prompt: 0.00000011, CacheRead: 0.00000002, Completion: 0.00000024,
				Blended: 0.00000005, Quantization: "fp8",
				Uptime: &up, Throughput: &tps, Latency: &lat,
			},
			{
				Slug: "creek", Name: "Creek", ContextLength: 128_000,
				Prompt: 0.0000001, CacheRead: 0.0000001, Completion: 0.0000002,
				Blended: 0.0000001, Uptime: &up, Throughput: &slow, Latency: &lat,
			},
		},
	}
}

// TestRouteTableRender pins the table an operator reads: the pick, the floor,
// and one row per host with the eligible mark on the host that clears it.
func TestRouteTableRender(t *testing.T) {
	var b bytes.Buffer
	routeFixture().Render(&b)
	out := b.String()
	for _, want := range []string{
		"route deepseek/deepseek-v4.1-flash  floor 500k  pinned DeepInfra",
		"host", "ctx", "in", "cache", "out", "blended", "tok/s", "lat",
		"* DeepInfra", "1M", "156",
		"Creek", "128k", "40",
		"clears the 500k floor and 80 tok/s",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the table is missing %q:\n%s", want, out)
		}
	}
	// Creek holds 128k, so it must not wear the mark.
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "Creek") && strings.HasPrefix(strings.TrimSpace(line), "*") {
			t.Errorf("Creek is marked eligible under a 500k floor: %s", line)
		}
	}
}

// TestRouteTableRenderFailure proves a failed lookup writes its one line and no
// table: an empty table would read as a model with no hosts.
func TestRouteTableRenderFailure(t *testing.T) {
	var b bytes.Buffer
	RouteTable{Model: "m", Floor: RouteFloorDefault, Err: errors.New("the host list is unreachable")}.Render(&b)
	out := b.String()
	if !strings.Contains(out, "route m: the host list is unreachable") {
		t.Fatalf("the failure is not named:\n%s", out)
	}
	if strings.Contains(out, "clears the") || strings.Contains(out, "tok/s") {
		t.Fatalf("a failed lookup drew a table:\n%s", out)
	}
}

// TestRouteTableLine pins the transcript line's exact numbers, in the shape the
// gate line already takes.
func TestRouteTableLine(t *testing.T) {
	line := routeFixture().Line()
	want := "route: DeepInfra, $0.110/M in, $0.020/M cache, $0.240/M out, $0.050/M blended, 1M ctx, 156 tok/s"
	if line != want {
		t.Fatalf("line = %q\nwant %q", line, want)
	}
}

// TestRouteTableLineNeedsAPick proves an unpinned or failed table draws no
// line: a failure is not a routing decision.
func TestRouteTableLineNeedsAPick(t *testing.T) {
	if line := (RouteTable{Model: "m"}).Line(); line != "" {
		t.Fatalf("an unpinned table drew %q", line)
	}
	if line := (RouteTable{Model: "m", Err: errors.New("nope")}).Line(); line != "" {
		t.Fatalf("a failed table drew %q", line)
	}
}

// TestRouterSetFloorDropsTheCache proves a floor move re-reads rather than
// ranking the old list under a new floor.
func TestRouterSetFloorDropsTheCache(t *testing.T) {
	r, api, _ := newRouteServer(t, routeBody(hostCreek, hostDeepInfra))
	if _, err := r.Hosts(context.Background(), routeTestModel, false); err != nil {
		t.Fatal(err)
	}
	if got := api.count(); got != 1 {
		t.Fatalf("requests = %d, want the first read", got)
	}
	r.SetFloor(1_000_000)
	if r.Floor != 1_000_000 {
		t.Fatalf("Floor = %d, want 1m", r.Floor)
	}
	if _, err := r.Hosts(context.Background(), routeTestModel, false); err != nil {
		t.Fatal(err)
	}
	if got := api.count(); got != 2 {
		t.Fatalf("requests = %d, want a re-read after the floor moved", got)
	}
}

// TestSessionRouteRecord pins the record's round trip: the pick and the floor
// are written, and the last one reads back.
func TestSessionRouteRecord(t *testing.T) {
	log, err := OpenSession(t.TempDir(), "route")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })

	if _, ok := log.LastRoute(); ok {
		t.Fatal("an empty log holds a route decision")
	}
	if err := log.route(routeFixture()); err != nil {
		t.Fatal(err)
	}
	// A failed table is not a decision, so it writes nothing.
	if err := log.route(RouteTable{Model: "m", Err: errors.New("nope")}); err != nil {
		t.Fatal(err)
	}
	got, ok := log.LastRoute()
	if !ok {
		t.Fatal("the decision did not read back")
	}
	if got.Model != routeFixture().Model || got.Floor != RouteFloorDefault || !got.Pinned() {
		t.Fatalf("read back %+v", got)
	}
	if got.Rows[0].Slug != "deepinfra" {
		t.Fatalf("pick = %q, want deepinfra", got.Rows[0].Slug)
	}
	routes := 0
	for _, r := range log.Transcript() {
		if r.Kind == "route" {
			routes++
		}
	}
	if routes != 1 {
		t.Fatalf("route records = %d, want one decision and no failure", routes)
	}
}

// TestAgentRecordsOneRoutePerDecision pins the loop's side: the pick is written
// once for a model and floor, a second turn inside the cache adds nothing, and a
// model switch or a floor move each add one. A failed lookup adds none.
func TestAgentRecordsOneRoutePerDecision(t *testing.T) {
	router, api, _ := newRouteServer(t, routeBody(hostCreek, hostDeepInfra))
	log, err := OpenSession(t.TempDir(), "route")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })

	a := &Agent{client: &Client{Key: "k", Model: routeTestModel, Router: router}, log: log, floor: RouteFloorDefault}
	routes := func() int {
		n := 0
		for _, r := range log.Transcript() {
			if r.Kind == "route" {
				n++
			}
		}
		return n
	}

	a.noteRoute(context.Background())
	a.noteRoute(context.Background())
	if got := routes(); got != 1 {
		t.Fatalf("route records = %d after two turns of one pick, want 1", got)
	}
	if got := api.count(); got != 1 {
		t.Fatalf("fetches = %d, want the cache to serve the second turn", got)
	}

	a.client.Model = "other/model"
	a.noteRoute(context.Background())
	if got := routes(); got != 2 {
		t.Fatalf("route records = %d after a model switch, want 2", got)
	}

	if err := a.SetRouteFloor(1_000_000); err != nil {
		t.Fatal(err)
	}
	a.noteRoute(context.Background())
	if got := routes(); got != 3 {
		t.Fatalf("route records = %d after a floor move, want 3", got)
	}
	if got := a.RouteFloor(); got != 1_000_000 {
		t.Fatalf("floor = %d, want the moved 1m", got)
	}

	// A failed lookup is not a decision.
	api.set(http.StatusInternalServerError, "")
	a.client.Model = "third/model"
	a.noteRoute(context.Background())
	if got := routes(); got != 3 {
		t.Fatalf("route records = %d after a failed lookup, want it to write none", got)
	}
}

// TestAgentSetRouteFloorNeedsARouter proves a keyless session refuses to move a
// floor it does not have.
func TestAgentSetRouteFloorNeedsARouter(t *testing.T) {
	log, err := OpenSession(t.TempDir(), "route")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	a := &Agent{client: &Client{Model: "m"}, log: log, floor: RouteFloorDefault}
	if err := a.SetRouteFloor(1_000_000); err == nil {
		t.Fatal("a keyless session moved a floor")
	}
	if got := a.RouteFloor(); got != RouteFloorDefault {
		t.Fatalf("floor = %d, want it unmoved", got)
	}
	if table := a.Route(context.Background()); table.Err == nil {
		t.Fatalf("a keyless session answered a route table: %+v", table)
	}
}

// TestRouterSetFloorDuringAFetch proves a floor move while a fetch is in flight
// does not lose the fetch's result and does not panic on a nil map. The rows
// are floor-independent, so the late write is a true reading.
func TestRouterSetFloorDuringAFetch(t *testing.T) {
	router, api, _ := newRouteServer(t, routeBody(hostCreek, hostDeepInfra))
	gate := api.hold()

	done := make(chan error, 1)
	go func() {
		_, err := router.Hosts(context.Background(), routeTestModel, false)
		done <- err
	}()
	// Let the fetch register itself, then move the floor under it.
	for api.count() == 0 {
		time.Sleep(time.Millisecond)
	}
	router.SetFloor(1_000_000)
	api.release()
	_ = gate

	if err := <-done; err != nil {
		t.Fatalf("the fetch failed after a floor move: %v", err)
	}
	if got := router.Floor; got != 1_000_000 {
		t.Fatalf("floor = %d, want 1m", got)
	}
	// The late write landed in a live map, so a later read must not refetch.
	before := api.count()
	if _, err := router.Hosts(context.Background(), routeTestModel, false); err != nil {
		t.Fatal(err)
	}
	if got := api.count(); got != before {
		t.Fatalf("requests = %d after %d, want the late write to serve the read", got, before)
	}
}

// TestAgentRerouteRepinsAndRecords proves the operator's door: a reroute reads
// past the cache, records the pick it lands on, and writes one record per
// decision, exactly as a turn does. A second reroute over unchanged rows writes
// nothing, and the next turn inherits the pin without a second fetch.
func TestAgentRerouteRepinsAndRecords(t *testing.T) {
	router, api, _ := newRouteServer(t, routeBody(hostCreek, hostDeepInfra))
	log, err := OpenSession(t.TempDir(), "reroute")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })

	a := &Agent{client: &Client{Key: "k", Model: routeTestModel, Router: router}, log: log, floor: RouteFloorDefault}
	routes := func() int {
		n := 0
		for _, r := range log.Transcript() {
			if r.Kind == "route" {
				n++
			}
		}
		return n
	}

	// The turn's own decision first: DeepInfra wins on the blend.
	a.noteRoute(context.Background())
	if got := routes(); got != 1 {
		t.Fatalf("route records = %d after the turn, want 1", got)
	}

	// Creek's price drops under the session, which is the case the command is
	// for: the cached list would keep DeepInfra for another fifteen minutes.
	api.set(0, routeBody(hostDeepInfra, `{"tag":"creek/fast","provider_name":"Creek",`+
		`"context_length":1000000,"uptime_last_30m":99.5,"throughput_last_30m":{"p50":200},`+
		`"pricing":{"prompt":"0.00000001","completion":"0.00000002","input_cache_read":"0.000000001"}}`))
	table := a.Reroute(context.Background())
	if table.Err != nil {
		t.Fatal(table.Err)
	}
	if !table.Pinned() || table.Rows[0].Slug != "creek" {
		t.Fatalf("the reroute pinned %+v, want creek", table.Order)
	}
	if got := routes(); got != 2 {
		t.Fatalf("route records = %d after the reroute, want the new decision", got)
	}
	last, ok := log.LastRoute()
	if !ok || last.Rows[0].Slug != "creek" {
		t.Fatalf("the log's last decision is %+v, want creek", last)
	}

	// A reroute that lands on the same pick is not a new decision.
	a.Reroute(context.Background())
	if got := routes(); got != 2 {
		t.Fatalf("route records = %d after a reroute of one pick, want 2", got)
	}

	// The turn inherits the pin and pays no second fetch.
	before := api.count()
	a.noteRoute(context.Background())
	if got := api.count(); got != before {
		t.Fatalf("the turn after a reroute fetched again: %d requests", got)
	}
	if got := routes(); got != 2 {
		t.Fatalf("route records = %d after a turn on the same pick, want 2", got)
	}
}

// TestAgentRerouteNeedsARouter proves a keyless session refuses the door rather
// than answering an empty table it never read.
func TestAgentRerouteNeedsARouter(t *testing.T) {
	log, err := OpenSession(t.TempDir(), "reroute")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	a := &Agent{client: &Client{Model: "m"}, log: log, floor: RouteFloorDefault}
	if table := a.Reroute(context.Background()); table.Err == nil {
		t.Fatalf("a keyless session rerouted: %+v", table)
	}
	for _, r := range log.Transcript() {
		if r.Kind == "route" {
			t.Fatal("a keyless reroute wrote a decision")
		}
	}
}

// TestConfigGateRow proves the --config report names the tool gate: off by
// default, on with the repository it is keyed by and its entry count, and
// refused with the reason when the store would not read. A refused store is
// never reported as off, because the gate still asks on every call.
func TestConfigGateRow(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
		want string
	}{
		{"off", Config{Model: "test/model"}, "gate     off"},
		{"on with no entries", Config{Model: "test/model", GateOn: true, GateRepo: "github.com/b/dm"}, "gate     on github.com/b/dm, 0 allowed"},
		{"on with entries", Config{Model: "test/model", GateOn: true, GateRepo: "github.com/b/dm", GateEntries: 3}, "gate     on github.com/b/dm, 3 allowed"},
		{"refused", Config{Model: "test/model", GateNote: "sin-allow/x.jsonl line 2: not a JSON record"}, "gate     refused: sin-allow/x.jsonl line 2: not a JSON record"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var b bytes.Buffer
			ReportConfig(&b, c.cfg)
			if !strings.Contains(b.String(), c.want) {
				t.Fatalf("missing %q:\n%s", c.want, b.String())
			}
		})
	}
}
