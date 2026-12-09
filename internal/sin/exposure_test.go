package sin

// Exposure decides what the model is offered from a server's tool list. These
// tests prove the resolution rule, the four names, and the doors: a declared
// tool, a listed but undeclared one, and a hidden one no door reaches.

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// TestExposureResolves proves the rule: an exact name beats every pattern, the
// first matching pattern wins over the later ones, and a server that names
// nothing is codemode.
func TestExposureResolves(t *testing.T) {
	s := MCPServer{
		Name: "svc",
		Overrides: []Override{
			{Pattern: "query_*", Exposure: ExposureCodemode},
			{Pattern: "query_prometheus", Exposure: ExposureHidden},
			{Pattern: "list_*", Exposure: ExposureDeferred},
			{Pattern: "*", Exposure: ExposureHidden},
		},
	}
	cases := []struct {
		tool string
		want Exposure
	}{
		{"query_metrics", ExposureCodemode},    // the first pattern
		{"query_prometheus", ExposureHidden},   // the exact name beats it
		{"list_datasources", ExposureDeferred}, // its own pattern
		{"read_thing", ExposureHidden},         // the trailing catch-all
	}
	for _, tc := range cases {
		if got := s.exposureFor(tc.tool); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.tool, got, tc.want)
		}
	}

	// No exposure on the node is codemode, and the resolved zero value too.
	if got := (MCPServer{Name: "bare"}).exposureFor("anything"); got != ExposureCodemode {
		t.Errorf("a bare server = %q, want codemode", got)
	}
	// A server's own exposure is the fallback under its overrides.
	s.Exposure = ExposureDirect
	if got := s.exposureFor("search_dashboards"); got != ExposureHidden {
		t.Errorf("the catch-all was skipped: %q", got)
	}
	if got := s.exposureFor("other"); got != ExposureHidden {
		t.Errorf("other = %q, want the catch-all", got)
	}
	bare := MCPServer{Name: "bare", Exposure: ExposureDirect, Overrides: []Override{
		{Pattern: "query_*", Exposure: ExposureCodemode},
	}}
	if got := bare.exposureFor("read_thing"); got != ExposureDirect {
		t.Errorf("read_thing = %q, want the server's direct", got)
	}
	if got := bare.exposureFor("query_loki_logs"); got != ExposureCodemode {
		t.Errorf("query_loki_logs = %q, want the pattern's codemode", got)
	}
}

// TestExposureGlob proves the pattern language: * is any run of characters and
// every other byte is itself.
func TestExposureGlob(t *testing.T) {
	cases := []struct {
		pattern, name string
		want          bool
	}{
		{"*", "", true},
		{"*", "anything", true},
		{"query_*", "query_prometheus", true},
		{"query_*", "list_datasources", false},
		{"*_logs", "query_loki_logs", true},
		{"*_logs", "query_loki_log", false},
		{"list_*_names", "list_loki_label_names", true},
		{"read_thing", "read_thing", true},
		{"read_thing", "read_things", false},
		{"a*b*c", "abc", true},
		{"a*b*c", "axxbyyc", true},
		{"a*b*c", "axxbyy", false},
	}
	for _, tc := range cases {
		if got := globMatch(tc.pattern, tc.name); got != tc.want {
			t.Errorf("globMatch(%q, %q) = %v, want %v", tc.pattern, tc.name, got, tc.want)
		}
	}
}

// TestExposureDirectServerDeclared proves a direct server's tools are declared
// to the model and marked direct on the listing.
func TestExposureDirectServerDeclared(t *testing.T) {
	s := mcpFakeSurface(t)
	s.Exposure = ExposureDirect
	r, notes := mcpToolsRegistry(t, []MCPServer{s})
	if len(notes) != 0 {
		t.Fatalf("notes = %v, want none", notes)
	}
	declared := map[string]bool{}
	for _, d := range r.decls() {
		declared[d.Function.Name] = true
	}
	for _, name := range []string{"mcp__fake__read_thing", "mcp__fake__image", "mcp__fake__fail"} {
		if !declared[name] {
			t.Errorf("%s is not declared; have %v", name, r.names())
		}
	}
	for _, tool := range r.list() {
		if strings.HasPrefix(tool.Name, "mcp__") && tool.Exposure != string(ExposureDirect) {
			t.Errorf("%s has exposure %q, want direct", tool.Name, tool.Exposure)
		}
	}
}

// TestExposureDeferredListedNotDeclared proves a deferred server contributes to
// the listing and not to the model's surface.
func TestExposureDeferredListedNotDeclared(t *testing.T) {
	s := mcpFakeSurface(t)
	s.Exposure = ExposureDeferred
	r, _ := mcpToolsRegistry(t, []MCPServer{s})
	for _, d := range r.decls() {
		if strings.HasPrefix(d.Function.Name, "mcp__fake__") {
			t.Errorf("%s is declared, want a deferred tool undeclared", d.Function.Name)
		}
	}
	listed := map[string]string{}
	for _, tool := range r.list() {
		listed[tool.Name] = tool.Exposure
	}
	if got := listed["mcp__fake__read_thing"]; got != string(ExposureDeferred) {
		t.Errorf("read_thing is listed as %q, want deferred", got)
	}
}

// TestExposureDefaultIsCodemode proves a server that names no exposure declares
// nothing: each tool is registered and named codemode.
func TestExposureDefaultIsCodemode(t *testing.T) {
	r, _ := mcpToolsRegistry(t, []MCPServer{mcpFakeSurface(t)})
	for _, d := range r.decls() {
		if strings.HasPrefix(d.Function.Name, "mcp__fake__") {
			t.Errorf("%s is declared, want nothing from a codemode server", d.Function.Name)
		}
	}
	for _, tool := range r.list() {
		if strings.HasPrefix(tool.Name, "mcp__fake__") && tool.Exposure != string(ExposureCodemode) {
			t.Errorf("%s has exposure %q, want codemode", tool.Name, tool.Exposure)
		}
	}
}

// TestExposureToolOverride proves one exact tool-exposure names beats the
// server's exposure while its neighbours keep it.
func TestExposureToolOverride(t *testing.T) {
	s := mcpFakeSurface(t)
	s.Exposure = ExposureCodemode
	s.Overrides = []Override{{Pattern: "read_thing", Exposure: ExposureDirect}}
	r, _ := mcpToolsRegistry(t, []MCPServer{s})
	declared := map[string]bool{}
	for _, d := range r.decls() {
		declared[d.Function.Name] = true
	}
	if !declared["mcp__fake__read_thing"] {
		t.Errorf("read_thing is not declared; have %v", r.names())
	}
	for _, name := range []string{"mcp__fake__image", "mcp__fake__fail"} {
		if declared[name] {
			t.Errorf("%s is declared, want the override to name one tool", name)
		}
	}
}

// TestExposureHiddenRefusedByEveryDoor proves a hidden tool is registered, is
// not declared, and is refused by the registry's call path and by --mcp-call,
// with the refusal naming it.
func TestExposureHiddenRefusedByEveryDoor(t *testing.T) {
	s := mcpFakeSurface(t)
	s.Exposure = ExposureDirect
	s.Overrides = []Override{{Pattern: "read_thing", Exposure: ExposureHidden}}
	r, _ := mcpToolsRegistry(t, []MCPServer{s})

	for _, d := range r.decls() {
		if d.Function.Name == "mcp__fake__read_thing" {
			t.Fatal("a hidden tool is declared")
		}
	}
	if _, ok := r.fns["mcp__fake__read_thing"]; !ok {
		t.Fatal("a hidden tool is not registered")
	}
	got := r.run(context.Background(), "mcp__fake__read_thing", `{"id":"7"}`)
	for _, want := range []string{"hidden", "read_thing"} {
		if !strings.Contains(got, want) {
			t.Errorf("registry refusal %q does not name %q", got, want)
		}
	}

	// The debug door reads the definition, so the refusal arrives before the
	// server starts: the command here would fail if it were dialed.
	m := MCPConfig{
		File: "mcp.kdl",
		Servers: []MCPServer{{
			Name:      "fake",
			Enabled:   true,
			Command:   "/nonexistent/mcp-server",
			Exposure:  ExposureDirect,
			Overrides: []Override{{Pattern: "read_thing", Exposure: ExposureHidden}},
		}},
	}
	var out bytes.Buffer
	err := MCPCall(context.Background(), &out, m, "fake", "read_thing", `{"id":"7"}`)
	if err == nil {
		t.Fatal("--mcp-call for a hidden tool = nil, want a refusal")
	}
	for _, want := range []string{"hidden", "read_thing"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("call refusal %q does not name %q", err, want)
		}
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want nothing", out.String())
	}
}

// TestExposureListingShowsAnUndeclaredTool proves --tools prints the exposure
// beside the origin, so a tool the model is not offered is still visible.
func TestExposureListingShowsAnUndeclaredTool(t *testing.T) {
	s := mcpFakeSurface(t)
	home := mcpHome(t)
	body := "server \"fake\" {\n    command " + kdlQuote(s.Command) + "\n"
	for _, a := range s.Args {
		body += "    args " + kdlQuote(a) + "\n"
	}
	for _, k := range sortedMCPKeys(s.Env) {
		body += "    env " + kdlQuote(k) + " " + kdlQuote(s.Env[k]) + "\n"
	}
	body += "    exposure \"direct\"\n    tool-exposure \"fail\" \"hidden\"\n}\n"
	writeMCPAt(t, home, body)

	var buf strings.Builder
	cfg := Config{Workspace: t.TempDir()}
	notes := ReportTools(&buf, cfg, Options{Env: func(string) string { return "" }}, "test")
	if len(notes) != 0 {
		t.Fatalf("notes = %v, want none", notes)
	}
	out := buf.String()
	rows := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 {
			rows[fields[0]] = fields[1]
		}
	}
	if got := rows["mcp__fake__read_thing"]; got != string(ExposureDirect) {
		t.Errorf("read_thing is listed as %q, want direct; listing:\n%s", got, out)
	}
	if got := rows["mcp__fake__fail"]; got != string(ExposureHidden) {
		t.Errorf("fail is listed as %q, want hidden; listing:\n%s", got, out)
	}
	if got := rows["read"]; got != string(ExposureDirect) {
		t.Errorf("the builtin read is listed as %q, want direct", got)
	}
}
