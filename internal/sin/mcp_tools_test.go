package sin

// The tool surface is tested through the same fake stdio server the transport
// uses: a registry build connects it and declares what it lists.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// mcpToolsRegistry builds a registry over the given selection and returns the
// notes a startup line would show.
func mcpToolsRegistry(t *testing.T, servers []MCPServer, picks []MCPSelect) (*registry, []string) {
	t.Helper()
	mcpStdioHome(t)
	r := newRegistry(toolsConfig{
		root: t.TempDir(),
		mcp:  &MCPConfig{File: "mcp.json", Servers: servers, Selected: picks},
	})
	t.Cleanup(r.closeMCP)
	notes := r.discover(func(string) string { return "" })
	return r, notes
}

// mcpFakeSurface is the definition that serves the four test tools.
func mcpFakeSurface(t *testing.T) MCPServer {
	t.Helper()
	s := mcpHelperServer(t, "toolsurface")
	s.Timeout = 5 * time.Second
	s.Description = "Fake server."
	return s
}

// TestMCPToolsNaming proves the declared name and the sanitising rule.
func TestMCPToolsNaming(t *testing.T) {
	cases := []struct{ server, tool, want string }{
		{"grafana", "list_datasources", "mcp__grafana__list_datasources"},
		{"chrome-devtools", "take_snapshot", "mcp__chrome_devtools__take_snapshot"},
		{"a.b/c", "x y.v2", "mcp__a_b_c__x_y_v2"},
		{"github", "get_me", "mcp__github__get_me"},
	}
	for _, tc := range cases {
		if got := mcpToolName(tc.server, tc.tool); got != tc.want {
			t.Errorf("mcpToolName(%q, %q) = %q, want %q", tc.server, tc.tool, got, tc.want)
		}
	}
}

// TestMCPToolsDeclared proves the schema is the server's own, the description
// carries the server's sentence, and the origin names the server.
func TestMCPToolsDeclared(t *testing.T) {
	r, notes := mcpToolsRegistry(t, []MCPServer{mcpFakeSurface(t)}, []MCPSelect{{Server: "fake"}})
	if len(notes) != 0 {
		t.Fatalf("notes = %v, want none", notes)
	}
	name := "mcp__fake__read_thing"
	spec, ok := r.fns[name]
	if !ok {
		t.Fatalf("%s is not declared; have %v", name, r.names())
	}
	if spec.origin != "mcp:fake" {
		t.Errorf("origin = %q, want mcp:fake", spec.origin)
	}
	if want := "Fake server.\n\nRead a thing."; spec.decl.Function.Description != want {
		t.Errorf("description = %q, want %q", spec.decl.Function.Description, want)
	}
	got, err := json.Marshal(spec.decl.Function.Parameters)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"properties":{"id":{"description":"Thing id.","type":"string"}},"required":["id"],"type":"object"}`
	if string(got) != want {
		t.Errorf("parameters = %s, want the server's schema %s", got, want)
	}
	// The name with punctuation is declared under underscores.
	if _, ok := r.fns["mcp__fake__weird_name_v2"]; !ok {
		t.Errorf("the sanitised name is missing; have %v", r.names())
	}
}

// TestMCPToolsSelectedOnly proves a selection of named tools declares those
// tools alone, and names a tool the server does not list.
func TestMCPToolsSelectedOnly(t *testing.T) {
	r, notes := mcpToolsRegistry(t, []MCPServer{mcpFakeSurface(t)}, []MCPSelect{{
		Server: "fake",
		Tools:  []string{"read_thing", "no_such_tool"},
	}})
	if _, ok := r.fns["mcp__fake__read_thing"]; !ok {
		t.Fatalf("read_thing is not declared; have %v", r.names())
	}
	for _, absent := range []string{"mcp__fake__image", "mcp__fake__fail", "mcp__fake__weird_name_v2"} {
		if _, ok := r.fns[absent]; ok {
			t.Errorf("%s is declared, want only the selected tools", absent)
		}
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "no_such_tool") {
		t.Fatalf("notes = %v, want the missing tool named", notes)
	}
}

// TestMCPToolsCall proves a call passes its arguments, joins the text, names an
// image, and prefixes a tool's own refusal.
func TestMCPToolsCall(t *testing.T) {
	r, _ := mcpToolsRegistry(t, []MCPServer{mcpFakeSurface(t)}, []MCPSelect{{Server: "fake"}})
	ctx := context.Background()

	if got := r.run(ctx, "mcp__fake__read_thing", `{"id":"7"}`); got != "read 7" {
		t.Errorf("read_thing = %q, want read 7", got)
	}
	if got := r.run(ctx, "mcp__fake__image", `{}`); got != "[image: image/png]" {
		t.Errorf("image = %q, want the one-line note", got)
	}
	if got := r.run(ctx, "mcp__fake__fail", `{}`); got != "error: the tool refused" {
		t.Errorf("fail = %q, want the error prefix", got)
	}
}

// TestMCPToolsTransportFailure proves a dead server is a readable error naming
// the server and the tool, not a panic and not an empty answer.
func TestMCPToolsTransportFailure(t *testing.T) {
	r, _ := mcpToolsRegistry(t, []MCPServer{mcpFakeSurface(t)}, []MCPSelect{{Server: "fake"}})
	// Close the connection behind the registry's back, the way a server exit
	// does, and call one of its tools.
	client := r.mcpClients["fake"]
	if client == nil {
		t.Fatal("no client for fake")
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	got := r.run(context.Background(), "mcp__fake__read_thing", `{"id":"7"}`)
	for _, want := range []string{"error:", "fake", "read_thing"} {
		if !strings.Contains(got, want) {
			t.Errorf("call result %q does not name %q", got, want)
		}
	}
}

// TestMCPToolsFailedServerIsANote proves a server that will not start is a
// note and the other server's tools still arrive.
func TestMCPToolsFailedServerIsANote(t *testing.T) {
	broken := MCPServer{
		Name:    "broken",
		Enabled: true,
		Command: filepath.Join(t.TempDir(), "no-such-command"),
		Timeout: 2 * time.Second,
	}
	r, notes := mcpToolsRegistry(t, []MCPServer{mcpFakeSurface(t), broken}, []MCPSelect{
		{Server: "fake"},
		{Server: "broken"},
	})
	if _, ok := r.fns["mcp__fake__read_thing"]; !ok {
		t.Fatalf("the good server did not arrive; have %v", r.names())
	}
	if len(notes) == 0 {
		t.Fatal("notes = none, want the failed server named")
	}
	if !strings.Contains(notes[0], "broken") {
		t.Errorf("note %q does not name the server", notes[0])
	}
}

// TestMCPToolsDisabledServerIsANote proves a disabled server is never started.
func TestMCPToolsDisabledServerIsANote(t *testing.T) {
	off := mcpFakeSurface(t)
	off.Enabled = false
	r, notes := mcpToolsRegistry(t, []MCPServer{off}, []MCPSelect{{Server: "fake"}})
	for name := range r.fns {
		if strings.HasPrefix(name, "mcp__") {
			t.Errorf("%s is declared for a disabled server", name)
		}
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "disabled") {
		t.Fatalf("notes = %v, want the disabled server named", notes)
	}
}

// TestMCPToolsListing proves --tools prints the MCP tools with their origin
// beside the builtins, reading the two files the environment names.
func TestMCPToolsListing(t *testing.T) {
	home := mcpHome(t)
	server := mcpFakeSurface(t)
	// The file carries the fake's command, args and env, which is how a real
	// machine names a server.
	file := map[string]any{"mcpServers": map[string]any{
		"fake": map[string]any{
			"command":     server.Command,
			"args":        server.Args,
			"env":         server.Env,
			"description": server.Description,
		},
	}}
	body, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".pi", "agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".pi", "agent", "mcp.json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	writeMCPSelectionAt(t, home, "server \"fake\"\n")

	var buf strings.Builder
	cfg := Config{Workspace: t.TempDir()}
	notes := ReportTools(&buf, cfg, Options{Env: func(string) string { return "" }}, "test")
	if len(notes) != 0 {
		t.Fatalf("notes = %v, want none", notes)
	}
	out := buf.String()
	for _, want := range []string{
		"mcp__fake__read_thing mcp:fake",
		"mcp__fake__image mcp:fake",
		"read       builtin",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("listing omits %q:\n%s", want, out)
		}
	}
}

// TestMCPToolsCloseLeavesNoProcess proves the registry close reaps a server
// that ignores stdin end and SIGTERM.
func TestMCPToolsCloseLeavesNoProcess(t *testing.T) {
	mcpStdioHome(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	s := mcpHelperServer(t, "stubborn")
	s.Env["SIN_MCP_HELPER_PID"] = pidFile
	r := newRegistry(toolsConfig{
		root: t.TempDir(),
		mcp:  &MCPConfig{File: "mcp.json", Servers: []MCPServer{s}, Selected: []MCPSelect{{Server: "fake"}}},
	})
	pid := readMCPHelperPID(t, pidFile)

	r.closeMCP()
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("pid %d still answers after the registry close: %v", pid, err)
	}
}

// TestMCPActivationCost asks the provider what the declarations cost: one
// request with the MCP tools and one without, and reads the usage the model
// itself reported. It is opt-in: it spends a key.
func TestMCPActivationCost(t *testing.T) {
	if os.Getenv("SIN_MCP_LIVE") != "1" {
		t.Skip("set SIN_MCP_LIVE=1 to spend one call on the cost")
	}
	picks := []string{
		"list_datasources", "query_prometheus", "search_dashboards",
		"list_prometheus_metric_names", "query_loki_logs",
	}
	m, err := LoadMCP()
	if err != nil {
		t.Fatal(err)
	}
	mcpStdioHome(t)
	r := newRegistry(toolsConfig{
		root: t.TempDir(),
		mcp: &MCPConfig{File: m.File, Servers: m.Servers, Selected: []MCPSelect{{
			Server: "grafana",
			Tools:  picks,
		}}},
	})
	defer r.closeMCP()
	if notes := r.discover(func(string) string { return "" }); len(notes) != 0 {
		t.Fatalf("notes = %v", notes)
	}

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(cfg)
	msgs := []Message{{Role: "user", Content: "Reply with the single word: ok"}}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// The MCP declarations alone: the builtins are the same tool surface
	// either way, so they are not part of the activation's cost.
	var decls []ToolDecl
	for _, name := range r.names() {
		if strings.HasPrefix(r.fns[name].origin, "mcp:") {
			decls = append(decls, r.fns[name].decl)
		}
	}
	_, withTools, err := client.Chat(ctx, msgs, decls, StreamSink{})
	if err != nil {
		t.Fatal(err)
	}
	_, bare, err := client.Chat(ctx, msgs, nil, StreamSink{})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d tools declared; prompt %d tok with, %d tok without, %d tok for the activation",
		len(decls), withTools.PromptTokens, bare.PromptTokens, withTools.PromptTokens-bare.PromptTokens)
	if withTools.PromptTokens <= bare.PromptTokens {
		t.Errorf("the declarations cost nothing: %d vs %d", withTools.PromptTokens, bare.PromptTokens)
	}
}

// TestMCPToolsLive reports the declared schema cost of the grafana selection
// the operator names. It is opt-in: it needs uvx, the network and the token.
func TestMCPToolsLive(t *testing.T) {
	if os.Getenv("SIN_MCP_LIVE") != "1" {
		t.Skip("set SIN_MCP_LIVE=1 to measure a real server's declarations")
	}
	picks := []string{
		"list_datasources", "query_prometheus", "search_dashboards",
		"list_prometheus_metric_names", "query_loki_logs",
	}
	if v := os.Getenv("SIN_MCP_TOOLS"); v != "" {
		picks = strings.Split(v, ",")
	}
	m, err := LoadMCP()
	if err != nil {
		t.Fatal(err)
	}
	grafana, ok := findMCPServer(m.Servers, "grafana")
	if !ok {
		t.Fatal("pi defines no grafana server")
	}
	mcpStdioHome(t)
	r := newRegistry(toolsConfig{
		root: t.TempDir(),
		mcp: &MCPConfig{File: m.File, Servers: m.Servers, Selected: []MCPSelect{{
			Server: "grafana",
			Tools:  picks,
		}}},
	})
	defer r.closeMCP()
	notes := r.discover(func(string) string { return "" })
	t.Logf("notes: %v", notes)
	if len(notes) > 0 {
		// A selection that names a tool the server does not list says which
		// names it does have, so the operator can fix the file.
		if client := r.mcpClients["grafana"]; client != nil {
			if tools, err := client.ListTools(context.Background()); err == nil {
				names := make([]string, len(tools))
				for i, tool := range tools {
					names[i] = tool.Name
				}
				t.Logf("grafana lists: %s", strings.Join(names, " "))
			}
		}
	}

	var cost int
	var n int
	for _, name := range r.names() {
		spec := r.fns[name]
		if !strings.HasPrefix(spec.origin, "mcp:") {
			continue
		}
		b, err := json.Marshal(spec.decl.Function)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s  %d chars", name, len(b))
		cost += len(b)/4 + 1
		n++
	}
	if n == 0 {
		t.Fatalf("no MCP tools declared for %v; %d tools listed: %v", picks, len(r.mcpClients), notes)
	}
	t.Logf("grafana: %d tools declared, %d tokens of schema (chars/4 + 1 per tool)", n, cost)
	if n > 5 {
		t.Errorf("%d tools declared, want five or fewer", n)
	}
	if grafana.Transport() != "stdio" {
		t.Errorf("grafana transport = %q", grafana.Transport())
	}
}
