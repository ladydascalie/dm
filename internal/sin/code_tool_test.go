package sin

// The script door runs on the real bridge program, so these tests prove the
// sandbox the model actually gets: the globals, the exposure rules, and the
// result the tool hands back.

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// adoptBridge starts the real program the way a restart adopts it: the ready
// file and the pid are the launcher's, so the manager never starts its own.
func adoptBridge(t *testing.T, b *CodeBridge, pane *fakePane) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on PATH")
	}
	if err := os.MkdirAll(b.work, 0o700); err != nil {
		t.Fatal(err)
	}
	nonce := "code-tools-nonce"
	side := &bytes.Buffer{}
	child := exec.Command(node, b.program, "--socket", b.sockPath(), "--nonce", nonce, "--ready", b.readyPath())
	child.Stdout, child.Stderr = side, side
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = child.Process.Kill()
		_ = child.Wait()
	})
	for start := time.Now(); !fileExists(b.readyPath()); {
		if time.Since(start) > 10*time.Second {
			t.Fatalf("the bridge said nothing: %s", side.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := b.writeState(bridgeState{Pane: "pane-1", PID: child.Process.Pid, Nonce: nonce}); err != nil {
		t.Fatal(err)
	}
	if pane != nil {
		pane.onWrite = func(line string) { t.Errorf("the adopted bridge was started again: %s", line) }
	}
}

// codeRegistry is a registry whose script door is live, over the given MCP
// servers.
func codeRegistry(t *testing.T, servers []MCPServer) *registry {
	t.Helper()
	mcpStdioHome(t)
	pane := &fakePane{local: LocalRunner{Root: t.TempDir()}}
	log, err := OpenSession(t.TempDir(), "s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	r := newRegistry(toolsConfig{
		root:     t.TempDir(),
		sh:       pane,
		session:  "s",
		stateDir: t.TempDir(),
		log:      log,
		mcp:      &MCPConfig{File: "mcp.json", Servers: servers},
	})
	t.Cleanup(r.closeMCP)
	if r.code == nil {
		t.Fatal("a pane runner and a state dir must build a bridge")
	}
	adoptBridge(t, r.code, pane)
	return r
}

// runCode runs one script through the code tool and returns its result text.
func runCode(t *testing.T, r *registry, script string) string {
	t.Helper()
	args, err := json.Marshal(map[string]string{"script": script})
	if err != nil {
		t.Fatal(err)
	}
	return r.run(context.Background(), "code", string(args))
}

// TestCodeToolPrintsAndReturns proves the two halves of a result: what the
// script printed, then the value it resolved.
func TestCodeToolPrintsAndReturns(t *testing.T) {
	r := codeRegistry(t, nil)
	if got := runCode(t, r, `console.log("printed"); return 7`); got != "printed\n7" {
		t.Errorf("result = %q, want the output then the value", got)
	}
	if got := runCode(t, r, `return "just a value"`); got != "just a value" {
		t.Errorf("result = %q", got)
	}
	if got := runCode(t, r, `console.log("only output")`); got != "only output" {
		t.Errorf("result = %q", got)
	}
	if got := runCode(t, r, `return undefined`); got != "(no output)" {
		t.Errorf("result = %q, want the empty form", got)
	}
}

// TestCodeToolThrown proves a script that throws reports its own message, with
// what it printed before it.
func TestCodeToolThrown(t *testing.T) {
	r := codeRegistry(t, nil)
	got := runCode(t, r, `console.log("before"); throw new Error("boom")`)
	if want := "error: before\nboom"; got != want {
		t.Errorf("result = %q, want %q", got, want)
	}
}

// TestCodeToolTextAndImage proves the two content builders, as one value and as
// a list.
func TestCodeToolTextAndImage(t *testing.T) {
	r := codeRegistry(t, nil)
	if got := runCode(t, r, `return text("hi")`); got != "hi" {
		t.Errorf("text = %q", got)
	}
	if got := runCode(t, r, `return image("image/png", "AAAA")`); got != "[image: image/png]" {
		t.Errorf("image = %q", got)
	}
	if got := runCode(t, r, `return [text("a"), image("image/png", "AAAA"), text("b")]`); got != "a\n[image: image/png]\nb" {
		t.Errorf("content list = %q", got)
	}
	if got := runCode(t, r, `return {n: 1, ok: true}`); got != `{"n":1,"ok":true}` {
		t.Errorf("object = %q, want its JSON", got)
	}
}

// TestCodeToolCapped proves a big result is cut with the cut named.
func TestCodeToolCapped(t *testing.T) {
	r := codeRegistry(t, nil)
	got := runCode(t, r, `return "x".repeat(20000)`)
	// clip keeps the cap's worth of body and adds the name of the cut.
	if len(got) > codeOutputCap+64 {
		t.Errorf("result of %d bytes, want the cap of %d", len(got), codeOutputCap)
	}
	if !strings.Contains(got, "bytes clipped") {
		t.Errorf("the cut is not named:\n%s", got[:200])
	}
}

// TestCodeToolCodemodeReachableNotDeclared proves a codemode MCP tool is
// callable from a script and never on the model's declaration list.
func TestCodeToolCodemodeReachableNotDeclared(t *testing.T) {
	r := codeRegistry(t, []MCPServer{mcpFakeSurface(t)})
	if declaredName(r, "mcp__fake__read_thing") {
		t.Fatal("a codemode tool is declared")
	}
	got := runCode(t, r, `return await tools.mcp__fake__read_thing({id: "7"})`)
	if got != "read 7" {
		t.Fatalf("result = %q, want the tool's text", got)
	}
}

// TestCodeToolDirectBothWays proves a direct tool is declared and callable from
// a script.
func TestCodeToolDirectBothWays(t *testing.T) {
	server := mcpFakeSurface(t)
	server.Exposure = ExposureDirect
	r := codeRegistry(t, []MCPServer{server})
	if !declaredName(r, "mcp__fake__read_thing") {
		t.Fatal("a direct tool is not declared")
	}
	if got := runCode(t, r, `return await tools.mcp__fake__read_thing({id: "8"})`); got != "read 8" {
		t.Errorf("result = %q", got)
	}
}

// TestCodeToolHiddenRefused proves a hidden tool is refused inside the script,
// with the refusal naming it.
func TestCodeToolHiddenRefused(t *testing.T) {
	server := mcpFakeSurface(t)
	server.Exposure = ExposureDirect
	server.Overrides = []Override{{Pattern: "read_thing", Exposure: ExposureHidden}}
	r := codeRegistry(t, []MCPServer{server})
	got := runCode(t, r, `try { await tools.mcp__fake__read_thing({}) } catch (e) { return "caught: " + e.message }`)
	if !strings.Contains(got, "hidden") || !strings.Contains(got, "read_thing") {
		t.Fatalf("result = %q, want the hidden tool named", got)
	}
	// A hidden tool is not in the list either.
	if got := runCode(t, r, `return ALL_TOOLS.filter(t => t.name === "mcp__fake__read_thing").length`); got != "0" {
		t.Errorf("ALL_TOOLS carries a hidden tool: %q", got)
	}
}

// TestCodeToolSearchAndDescribe proves the catalogue globals: searchTools finds
// a deferred tool without declaring it, and describeTool names it with its
// exposure and schema.
func TestCodeToolSearchAndDescribe(t *testing.T) {
	server := mcpFakeSurface(t)
	server.Exposure = ExposureDeferred
	r := codeRegistry(t, []MCPServer{server})

	got := runCode(t, r, `
		const hits = await searchTools("read");
		const one = await describeTool("mcp__fake__read_thing");
		return [hits.length, hits[0].name, one.name, one.exposure, one.parameters.type].join("|");
	`)
	want := "1|mcp__fake__read_thing|mcp__fake__read_thing|deferred|object"
	if got != want {
		t.Fatalf("result = %q, want %q", got, want)
	}
	// A search does not declare anything: the tool is the script's, not the
	// model's.
	if declaredName(r, "mcp__fake__read_thing") {
		t.Error("searchTools declared a tool")
	}
	// An unknown name is the script's error, not sin's.
	got = runCode(t, r, `try { await describeTool("nope") } catch (e) { return "caught: " + e.message }`)
	if !strings.Contains(got, `no tool named "nope"`) {
		t.Errorf("describeTool result = %q", got)
	}
}

// TestCodeToolAllTools proves the list: every callable tool, hidden ones never.
func TestCodeToolAllTools(t *testing.T) {
	r := codeRegistry(t, nil)
	got := runCode(t, r, `
		return [
			ALL_TOOLS.some(t => t.name === "read" && t.exposure === "direct" && t.origin === "builtin"),
			ALL_TOOLS.some(t => t.name === "code"),
			ALL_TOOLS.length > 0,
		].join("|");
	`)
	// The script door lists everything it may call, and not itself.
	if got != "true|false|true" {
		t.Errorf("ALL_TOOLS = %q", got)
	}
}

// TestCodeToolUnknownToolIsInsideTheScript proves an unknown tool is the
// script's error, and the bridge serves the next script.
func TestCodeToolUnknownToolIsInsideTheScript(t *testing.T) {
	r := codeRegistry(t, nil)
	got := runCode(t, r, `try { await tools.nope({}) } catch (e) { return "caught: " + e.message }`)
	if !strings.Contains(got, `no tool named "nope"`) {
		t.Fatalf("result = %q", got)
	}
	// An uncaught one fails the script, and the bridge is still there.
	if got := runCode(t, r, `return await tools.nope({})`); !strings.HasPrefix(got, "error: ") || !strings.Contains(got, "nope") {
		t.Fatalf("uncaught result = %q", got)
	}
	if got := runCode(t, r, `return 1+1`); got != "2" {
		t.Errorf("the bridge did not survive a failed tool call: %q", got)
	}
}

// TestCodeToolTwoScriptsDoNotInterleave proves one bridge serves one script at a
// time: two calls in one turn each get their own result.
func TestCodeToolTwoScriptsDoNotInterleave(t *testing.T) {
	r := codeRegistry(t, []MCPServer{mcpFakeSurface(t)})
	var wg sync.WaitGroup
	results := make([]string, 2)
	scripts := []string{
		`await tools.mcp__fake__read_thing({id: "A"}); return "A"`,
		`await tools.mcp__fake__read_thing({id: "B"}); return "B"`,
	}
	for i := range scripts {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = runCode(t, r, scripts[i])
		}(i)
	}
	wg.Wait()
	if results[0] != "A" || results[1] != "B" {
		t.Errorf("results = %v, want each script its own value", results)
	}
}

// TestCodeLimitIsTheDefaultOrTheCap pins the per-call budget: a script that
// names none gets the default, and one that asks for more than a turn should
// hold is clamped.
func TestCodeLimitIsTheDefaultOrTheCap(t *testing.T) {
	cases := []struct {
		seconds int
		want    time.Duration
	}{
		{0, codeTimeout},
		{-5, codeTimeout},
		{30, 30 * time.Second},
		{6000, codeTimeoutCap},
	}
	for _, tc := range cases {
		if got := codeLimit(tc.seconds); got != tc.want {
			t.Errorf("codeLimit(%d) = %v, want %v", tc.seconds, got, tc.want)
		}
	}
}

// TestCodeToolTimeout proves the script's own bound: a silent bridge is a
// timeout the tool reports, and the bridge is started again for the next call.
func TestCodeToolTimeout(t *testing.T) {
	pid := sleepPID(t)
	pane := &fakePane{local: LocalRunner{Root: t.TempDir()}}
	log, err := OpenSession(t.TempDir(), "s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	r := newRegistry(toolsConfig{root: t.TempDir(), sh: pane, session: "s", stateDir: t.TempDir(), log: log})
	t.Cleanup(r.closeMCP)
	if r.code == nil {
		t.Fatal("no bridge")
	}
	pane.onWrite = func(string) {
		if err := os.MkdirAll(r.code.work, 0o700); err != nil {
			t.Error(err)
			return
		}
		_ = os.WriteFile(r.code.readyPath(), []byte("ready"), 0o600)
		_ = os.WriteFile(r.code.pidPath(), []byte(strconv.Itoa(pid)), 0o600)
	}

	old := codeTimeout
	codeTimeout = 250 * time.Millisecond
	t.Cleanup(func() { codeTimeout = old })

	done := make(chan string, 1)
	go func() { done <- runCode(t, r, `return 1`) }()
	// The fake bridge reads the job and never answers.
	p := dialPeer(t, r.code.sockPath())
	_ = p.read(t)
	got := <-done
	p.close()
	if !strings.HasPrefix(got, "error: ") || !strings.Contains(got, "timed out") {
		t.Fatalf("result = %q, want the timeout named", got)
	}
	if pane.interrupts == 0 {
		t.Error("no ctrl-c went into the pane")
	}
	if len(pane.writes) != 2 {
		t.Errorf("pane writes = %d, want the restart after the timeout", len(pane.writes))
	}
}

// TestCodeToolAbsentWithoutAPane proves a host with no pane gets no code tool:
// the sandbox has nowhere to run.
func TestCodeToolAbsentWithoutAPane(t *testing.T) {
	r := newRegistry(toolsConfig{root: t.TempDir(), session: "s", stateDir: t.TempDir()})
	if r.code != nil {
		t.Fatal("a local runner got a bridge")
	}
	for _, d := range r.decls() {
		if d.Function.Name == "code" {
			t.Fatal("the code tool is declared with no bridge")
		}
	}
}

// TestRenderCodeValue proves the value renderer's cases without a script.
func TestRenderCodeValue(t *testing.T) {
	cases := []struct{ raw, want string }{
		{``, ""},
		{`null`, ""},
		{`"text"`, "text"},
		{`2`, "2"},
		{`true`, "true"},
		{`{"text":"t"}`, "t"},
		{`{"image":{"mime":"image/png","data":"AA"}}`, "[image: image/png]"},
		{`{"image":{"data":"AA"}}`, "[image]"},
		{`["a","b"]`, `["a","b"]`},
		{`[{"text":"a"},{"image":{"mime":"image/png"}}]`, "a\n[image: image/png]"},
	}
	for _, tc := range cases {
		if got := renderCodeValue(json.RawMessage(tc.raw)); got != tc.want {
			t.Errorf("renderCodeValue(%s) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

// TestFormatCodeResult proves the three shapes the model reads, including the
// script's error with its output.
func TestFormatCodeResult(t *testing.T) {
	if got := formatCodeResult(CodeResult{Stdout: "out\n", Result: json.RawMessage(`"v"`)}); got != "out\nv" {
		t.Errorf("result = %q", got)
	}
	if got := formatCodeResult(CodeResult{Stdout: "out", Err: "boom"}); got != "error: out\nboom" {
		t.Errorf("error result = %q", got)
	}
	if got := formatCodeResult(CodeResult{}); got != "(no output)" {
		t.Errorf("empty result = %q", got)
	}
	big := strings.Repeat("x", codeOutputCap*2)
	if got := formatCodeResult(CodeResult{Stdout: big}); len(got) > codeOutputCap+64 || !strings.Contains(got, "bytes clipped") {
		t.Errorf("cap did not hold: %d bytes", len(got))
	}
}

// TestCodeToolCannotCallItself proves the one tool a script may not call: the
// script door, which would wait on the job that asked for it.
func TestCodeToolCannotCallItself(t *testing.T) {
	r := codeRegistry(t, nil)
	got := runCode(t, r, `try { await tools.code({script: "return 1"}) } catch (e) { return "caught: " + e.message }`)
	if !strings.Contains(got, "cannot run a script from a script") {
		t.Fatalf("result = %q, want the door refused", got)
	}
	if got := runCode(t, r, `return 2+2`); got != "4" {
		t.Errorf("the bridge did not survive: %q", got)
	}
}

// TestCodeToolNestedMCP proves the nested path: a script calls a tool that
// itself reaches MCP, twice, while sin serves the socket.
func TestCodeToolNestedMCP(t *testing.T) {
	r := codeRegistry(t, []MCPServer{mcpFakeSurface(t)})
	got := runCode(t, r, `
		const first = await tools.mcp__fake__read_thing({id: "1"});
		const second = await tools.mcp__fake__read_thing({id: "2"});
		return [first, second].join("|");
	`)
	if got != "read 1|read 2" {
		t.Errorf("result = %q", got)
	}
}
