package sin

// The script door's live proof. It is opt-in: it needs node, a bridge, the
// operator's MCP file and its credentials, and the cost test spends one call.

import (
	"context"
	"os"
	"testing"
	"time"
)

// liveCodeRegistry is a registry with the real bridge and the operator's MCP
// servers, so a script reaches real tools.
func liveCodeRegistry(t *testing.T) *registry {
	t.Helper()
	if os.Getenv("SIN_CODE_LIVE") != "1" {
		t.Skip("set SIN_CODE_LIVE=1 to run a script against real servers")
	}
	m, err := LoadMCP()
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Servers) == 0 {
		t.Skip("no MCP servers in " + m.File)
	}
	mcpStdioHome(t)
	pane := &fakePane{local: LocalRunner{Root: t.TempDir()}}
	log, err := OpenSession(t.TempDir(), "code-live")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	r := newRegistry(toolsConfig{
		root:     t.TempDir(),
		sh:       pane,
		session:  "code-live",
		stateDir: t.TempDir(),
		log:      log,
		mcp:      &m,
	})
	t.Cleanup(r.closeMCP)
	if r.code == nil {
		t.Fatal("no bridge")
	}
	adoptBridge(t, r.code, pane)
	if notes := r.discover(func(string) string { return "" }); len(notes) != 0 {
		t.Fatalf("notes = %v", notes)
	}
	return r
}

// TestCodeLiveGrafana is the brief's live pair: one script that lists the
// datasources and queries Prometheus through tools.<name>, filters the series in
// JS and prints only the up=0 pods, and one that searches grafana's tools.
func TestCodeLiveGrafana(t *testing.T) {
	if m, err := LoadMCP(); err != nil {
		t.Fatal(err)
	} else if _, ok := findMCPServer(m.Servers, "grafana"); !ok {
		t.Skip("the MCP file defines no grafana server")
	}
	r := liveCodeRegistry(t)

	down := runCode(t, r, `
		const list = JSON.parse(await tools.mcp__grafana__list_datasources({}));
		const prom = list.datasources.find(d => d.type === "prometheus" && d.uid === "grafanacloud-prom");
		if (!prom) return "no prometheus datasource";
		const raw = await tools.mcp__grafana__query_prometheus({
			datasourceUid: prom.uid,
			expr: "up == 0",
			startTime: "now-15m",
			endTime: "now",
			stepSeconds: 60,
		});
		const rows = JSON.parse(raw).data ?? [];
		const down = rows.filter(r => r.values && r.values[r.values.length - 1][1] === "0");
		for (const r of down) console.log(r.metric.namespace + "/" + r.metric.pod + " " + r.metric.job);
		return down.length + " of " + rows.length + " series are down";
	`)
	t.Logf("up == 0 script:\n%s", down)
	if down == "" || down == "(no output)" {
		t.Fatal("the script printed nothing")
	}

	search := runCode(t, r, `
		const hits = await searchTools("grafana", { limit: 10 });
		const described = await describeTool(hits[0].name);
		return [hits.length, hits[0].name, described.exposure, described.origin].join("|");
	`)
	t.Logf("searchTools script: %s", search)
	if search == "" {
		t.Fatal("the search printed nothing")
	}
}

// TestCodeActivationCost asks the provider what the code declaration costs: one
// request with it and one without, read from the usage the model reported. It is
// opt-in: it spends a call.
func TestCodeActivationCost(t *testing.T) {
	if os.Getenv("SIN_CODE_LIVE") != "1" {
		t.Skip("set SIN_CODE_LIVE=1 to spend one call on the cost")
	}
	r := liveCodeRegistry(t)
	var decl ToolDecl
	for _, d := range r.decls() {
		if d.Function.Name == "code" {
			decl = d
		}
	}
	if decl.Function.Name == "" {
		t.Fatal("the code tool is not declared")
	}

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(cfg)
	msgs := []Message{{Role: "user", Content: "Reply with the single word: ok"}}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_, with, err := client.Chat(ctx, msgs, []ToolDecl{decl}, StreamSink{})
	if err != nil {
		t.Fatal(err)
	}
	_, bare, err := client.Chat(ctx, msgs, nil, StreamSink{})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("code declaration: %d tok with, %d tok without, %d tok for the declaration",
		with.PromptTokens, bare.PromptTokens, with.PromptTokens-bare.PromptTokens)
	if with.PromptTokens <= bare.PromptTokens {
		t.Errorf("the declaration costs nothing: %d vs %d", with.PromptTokens, bare.PromptTokens)
	}
}
