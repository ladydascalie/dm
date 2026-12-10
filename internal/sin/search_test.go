package sin

// tool_search is the deferred door. These tests prove the matching rule, the
// cap, the two exclusions (declared and hidden), the failed server named once,
// and that a load survives a reopen of the log.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// searchRegistry builds a registry over the given servers with a log to record
// loads to, and the names a resumed session already declared.
func searchRegistry(t *testing.T, servers []MCPServer, log *Session, loaded []string) (*registry, []string) {
	t.Helper()
	mcpStdioHome(t)
	r := newRegistry(toolsConfig{
		root:   t.TempDir(),
		mcp:    &MCPConfig{File: "mcp.json", Servers: servers},
		log:    log,
		loaded: loaded,
	})
	t.Cleanup(r.closeMCP)
	return r, r.discover(func(string) string { return "" })
}

// declaredName reports whether the model is offered this tool.
func declaredName(r *registry, name string) bool {
	for _, d := range r.decls() {
		if d.Function.Name == name {
			return true
		}
	}
	return false
}

// TestToolSearchLoadsADeferredTool proves the door: a deferred tool is not
// declared until a search finds it, the answer names origin, tool and
// description, and the next request declares it.
func TestToolSearchLoadsADeferredTool(t *testing.T) {
	s := mcpFakeSurface(t)
	s.Exposure = ExposureDeferred
	r, notes := searchRegistry(t, []MCPServer{s}, nil, nil)
	if len(notes) != 0 {
		t.Fatalf("notes = %v, want none", notes)
	}
	if !declaredName(r, "tool_search") {
		t.Fatal("tool_search is not declared, so the door cannot be called")
	}
	if declaredName(r, "mcp__fake__read_thing") {
		t.Fatal("a deferred tool is declared before any search")
	}

	got := r.run(context.Background(), "tool_search", `{"query":"read_thing"}`)
	for _, want := range []string{
		"mcp:fake  mcp__fake__read_thing  Read a thing.",
		"1 tool loaded and declared from the next request",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("answer %q does not name %q", got, want)
		}
	}
	if !declaredName(r, "mcp__fake__read_thing") {
		t.Fatalf("read_thing is not declared after the search:\n%s", got)
	}
	// The existing registry path runs it, so the loaded tool is callable.
	if got := r.run(context.Background(), "mcp__fake__read_thing", `{"id":"7"}`); got != "read 7" {
		t.Errorf("read_thing = %q, want read 7", got)
	}
}

// TestToolSearchExactName proves a query that is the declared name finds the
// tool.
func TestToolSearchExactName(t *testing.T) {
	s := mcpFakeSurface(t)
	s.Exposure = ExposureDeferred
	r, _ := searchRegistry(t, []MCPServer{s}, nil, nil)
	got := r.run(context.Background(), "tool_search", `{"query":"mcp__fake__read_thing"}`)
	if !strings.Contains(got, "mcp__fake__read_thing") {
		t.Fatalf("the exact name did not find the tool:\n%s", got)
	}
	if !declaredName(r, "mcp__fake__read_thing") {
		t.Fatal("the exact match was not loaded")
	}
}

// TestToolSearchMatching proves the rule: case does not matter, name hits come
// before description hits, and the cap counts both.
func TestToolSearchMatching(t *testing.T) {
	catalog := []searchHit{
		{Name: "mcp__s__alpha", Origin: "mcp:s", Desc: "nothing here"},
		{Name: "mcp__s__beta", Origin: "mcp:s", Desc: "an Alpha thing"},
		{Name: "mcp__s__gamma", Origin: "mcp:s", Desc: "alpha again"},
		{Name: "mcp__s__delta", Origin: "mcp:s", Desc: "unrelated"},
	}
	hits := searchHits(catalog, "ALPHA", 8)
	names := make([]string, len(hits))
	for i, h := range hits {
		names[i] = h.Name
	}
	want := []string{"mcp__s__alpha", "mcp__s__beta", "mcp__s__gamma"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Errorf("hits = %v, want %v (name hits first, then description hits)", names, want)
	}
	if got := searchHits(catalog, "alpha", 2); len(got) != 2 || got[1].Name != "mcp__s__beta" {
		t.Errorf("limit 2 = %v", got)
	}
	if got := searchHits(catalog, "", 3); len(got) != 3 {
		t.Errorf("an empty query offers the catalog, capped: %v", got)
	}
}

// TestToolSearchDeclaredNotOffered proves an already declared tool is never
// offered again, whether its exposure is direct or a search loaded it.
func TestToolSearchDeclaredNotOffered(t *testing.T) {
	s := mcpFakeSurface(t)
	s.Exposure = ExposureDeferred
	s.Overrides = []Override{{Pattern: "read_thing", Exposure: ExposureDirect}}
	r, _ := searchRegistry(t, []MCPServer{s}, nil, nil)
	got := r.run(context.Background(), "tool_search", `{"query":"read_thing"}`)
	if strings.Contains(got, "mcp__fake__read_thing") {
		t.Fatalf("a declared tool was offered:\n%s", got)
	}

	// The second search for a tool the first one loaded finds nothing.
	s = mcpFakeSurface(t)
	s.Exposure = ExposureDeferred
	r, _ = searchRegistry(t, []MCPServer{s}, nil, nil)
	if got := r.run(context.Background(), "tool_search", `{"query":"read_thing"}`); !strings.Contains(got, "loaded") {
		t.Fatalf("the first search did not load it:\n%s", got)
	}
	if got := r.run(context.Background(), "tool_search", `{"query":"read_thing"}`); strings.Contains(got, "mcp__fake__read_thing") {
		t.Fatalf("a loaded tool was offered again:\n%s", got)
	}
}

// TestToolSearchHiddenAbsent proves a hidden tool never reaches the catalog,
// even under a deferred server.
func TestToolSearchHiddenAbsent(t *testing.T) {
	s := mcpFakeSurface(t)
	s.Exposure = ExposureDeferred
	s.Overrides = []Override{{Pattern: "read_thing", Exposure: ExposureHidden}}
	r, _ := searchRegistry(t, []MCPServer{s}, nil, nil)
	got := r.run(context.Background(), "tool_search", `{"query":"read"}`)
	if strings.Contains(got, "read_thing") {
		t.Fatalf("a hidden tool appeared in the answer:\n%s", got)
	}
	if declaredName(r, "mcp__fake__read_thing") {
		t.Fatal("a hidden tool is declared")
	}
}

// TestToolSearchLimit proves the cap: two matches asked, two loaded.
func TestToolSearchLimit(t *testing.T) {
	s := mcpFakeSurface(t)
	s.Exposure = ExposureDeferred
	r, _ := searchRegistry(t, []MCPServer{s}, nil, nil)
	got := r.run(context.Background(), "tool_search", `{"query":"","limit":2}`)
	if !strings.Contains(got, "2 tools loaded and declared from the next request") {
		t.Fatalf("answer does not honour the limit:\n%s", got)
	}
	var mcp int
	for _, d := range r.decls() {
		if strings.HasPrefix(d.Function.Name, "mcp__") {
			mcp++
		}
	}
	if mcp != 2 {
		t.Fatalf("%d MCP tools declared, want the two matches", mcp)
	}
}

// TestToolSearchNamesAFailedServer proves a server that never connected is
// named once in the answer, not once per hit or per search.
func TestToolSearchNamesAFailedServer(t *testing.T) {
	s := mcpFakeSurface(t)
	s.Exposure = ExposureDeferred
	down := MCPServer{
		Name:    "down",
		Enabled: true,
		Command: filepath.Join(t.TempDir(), "no-such-server"),
		Timeout: 2 * time.Second,
	}
	r, notes := searchRegistry(t, []MCPServer{s, down}, nil, nil)
	if len(notes) == 0 || !strings.Contains(strings.Join(notes, " "), "down") {
		t.Fatalf("notes = %v, want the failed server named at startup", notes)
	}

	got := r.run(context.Background(), "tool_search", `{"query":""}`)
	if n := strings.Count(got, "down"); n != 1 {
		t.Fatalf("the failed server is named %d times, want once:\n%s", n, got)
	}
	if !strings.Contains(got, "not connected: down") {
		t.Errorf("the answer does not say which server is missing:\n%s", got)
	}
}

// TestToolSearchRecordsTheLoad proves the load reaches the log, and that a
// reopened session declares the same tool without a search.
func TestToolSearchRecordsTheLoad(t *testing.T) {
	dir := t.TempDir()
	log, err := OpenSession(dir, "s")
	if err != nil {
		t.Fatal(err)
	}
	s := mcpFakeSurface(t)
	s.Exposure = ExposureDeferred
	r, _ := searchRegistry(t, []MCPServer{s}, log, nil)
	if got := r.run(context.Background(), "tool_search", `{"query":"read_thing"}`); !strings.Contains(got, "loaded") {
		t.Fatalf("the search did not load it:\n%s", got)
	}

	var found bool
	for _, rec := range log.Transcript() {
		if rec.Kind != "tool-load" {
			continue
		}
		found = true
		if rec.Note != "mcp__fake__read_thing" || rec.Body != "mcp:fake" {
			t.Errorf("record = %+v, want the declared name and its origin", rec)
		}
	}
	if !found {
		t.Fatal("no tool-load record in the session log")
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}

	onDisk, err := os.ReadFile(filepath.Join(dir, "s.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(onDisk), `"kind":"tool-load"`) {
		t.Errorf("the log file does not carry the record:\n%s", onDisk)
	}

	// The resumed session: the same log, a fresh connection, no search.
	reopened, err := OpenSession(dir, "s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	loaded := reopened.LoadedTools()
	if len(loaded) != 1 || loaded[0] != "mcp__fake__read_thing" {
		t.Fatalf("LoadedTools = %v, want the one name", loaded)
	}
	s2 := mcpFakeSurface(t)
	s2.Exposure = ExposureDeferred
	r2, _ := searchRegistry(t, []MCPServer{s2}, reopened, loaded)
	if !declaredName(r2, "mcp__fake__read_thing") {
		t.Fatal("a resumed session did not declare the loaded tool")
	}
}

// TestToolSearchLive proves the deferred door against a real server. It is
// opt-in: it needs the network, gh and a github server in SIN_MCP_CONFIG.
func TestToolSearchLive(t *testing.T) {
	if os.Getenv("SIN_MCP_LIVE") != "1" {
		t.Skip("set SIN_MCP_LIVE=1 to prove a deferred github server")
	}
	m, err := LoadMCP()
	if err != nil {
		t.Fatal(err)
	}
	github, ok := findMCPServer(m.Servers, "github")
	if !ok {
		t.Fatal("the file defines no github server")
	}
	github.Exposure = ExposureDeferred
	github.Overrides = nil
	mcpStdioHome(t)
	r := newRegistry(toolsConfig{
		root: t.TempDir(),
		mcp:  &MCPConfig{File: m.File, Servers: []MCPServer{github}},
	})
	defer r.closeMCP()
	if notes := r.discover(func(string) string { return "" }); len(notes) != 0 {
		t.Fatalf("notes = %v", notes)
	}
	if declaredName(r, "mcp__github__search_code") {
		t.Fatal("search_code is declared before any search")
	}

	answer := r.run(context.Background(), "tool_search", `{"query":"code"}`)
	t.Logf("tool_search:\n%s", answer)
	if !declaredName(r, "mcp__github__search_code") {
		t.Fatalf("search_code was not loaded:\n%s", answer)
	}

	call := r.run(context.Background(), "mcp__github__search_code", `{"query":"\"mcp.kdl\" language:go"}`)
	t.Logf("search_code:\n%s", clip(call, 900))
	if strings.HasPrefix(call, "error:") {
		t.Fatalf("the loaded tool did not run: %s", call)
	}
}
