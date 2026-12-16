package sin

// sin's MCP file is one JSON document in the client shape. These tests prove
// both transports, every field, every refusal, a foreign client's block, the
// two interpolations, the redacted listing, and that no definition is read out
// of pi's tree.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// mcpHome points HOME and XDG_CONFIG_HOME at a temp dir and clears the MCP
// override, so a test reads only the files it writes.
func mcpHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv(MCPConfigEnv, "")
	return home
}

// mcpPath is sin's MCP file in dm's config directory under a temp home.
func mcpPath(home string) string {
	return filepath.Join(home, ".config", "dm", mcpName)
}

// writeMCPAt writes sin's MCP file under a temp home.
func writeMCPAt(t *testing.T, home, body string) string {
	t.Helper()
	path := mcpPath(home)
	writeMCPFileAt(t, path, body)
	return path
}

// writeMCPFileAt writes one MCP document where a test names it.
func writeMCPFileAt(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// writeMCPFake writes sin's file from one fake server, so a listing test reads
// the same definition it connects.
func writeMCPFake(t *testing.T, home string, s MCPServer, exposure string, overrides map[string]string) {
	t.Helper()
	entry := map[string]any{"command": s.Command, "exposure": exposure}
	if len(s.Args) > 0 {
		entry["args"] = s.Args
	}
	if len(s.Env) > 0 {
		entry["env"] = s.Env
	}
	if s.Description != "" {
		entry["description"] = s.Description
	}
	if len(overrides) > 0 {
		entry["toolExposure"] = overrides
	}
	body, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"fake": entry}})
	if err != nil {
		t.Fatal(err)
	}
	writeMCPAt(t, home, string(body))
}

// mcpFixture is sin's file as an operator writes it: the client shape, both
// transports, every field, an args array, env and headers, a declared tool and
// a disabled server.
const mcpFixture = `{
  "mcpServers": {
    "chrome-devtools": {
      "command": "npx",
      "args": ["-y", "chrome-devtools-mcp@1.10.1", "--isolated", "~/bin/chromium"],
      "description": "Drive a live browser."
    },
    "grafana": {
      "command": "uvx",
      "args": ["mcp-grafana", "--disable-write"],
      "env": {
        "GRAFANA_URL": "https://lootlocker.grafana.net",
        "GRAFANA_SERVICE_ACCOUNT_TOKEN": "!op read op://Private/grafana/credential"
      },
      "timeout": 30,
      "exposure": "direct",
      "toolExposure": {"query_*": "codemode", "list_datasources": "deferred"}
    },
    "github": {
      "url": "https://api.githubcopilot.com/mcp/",
      "headers": {
        "Authorization": "!echo Bearer $(gh auth token)",
        "X-MCP-Toolsets": "all"
      }
    },
    "quiet": {
      "command": "echo",
      "enabled": false
    }
  }
}
`

// TestMCPFileShape proves every field sin reads, both transports and the two
// defaults: enabled unless stated, and a 60 second request timeout.
func TestMCPFileShape(t *testing.T) {
	home := mcpHome(t)
	path := writeMCPAt(t, home, mcpFixture)

	m, err := LoadMCP()
	if err != nil {
		t.Fatal(err)
	}
	if m.File != path {
		t.Errorf("file = %q, want %q", m.File, path)
	}
	if got := len(m.Servers); got != 4 {
		t.Fatalf("servers = %d, want 4", got)
	}
	names := []string{"chrome-devtools", "github", "grafana", "quiet"}
	for i, want := range names {
		if m.Servers[i].Name != want {
			t.Fatalf("server %d = %q, want %q (sorted by name)", i, m.Servers[i].Name, want)
		}
	}

	chrome, _ := findMCPServer(m.Servers, "chrome-devtools")
	if !chrome.Enabled {
		t.Error("an absent enabled reads false, want the default true")
	}
	if chrome.Timeout != 60*time.Second {
		t.Errorf("timeout = %v, want the 60s default", chrome.Timeout)
	}
	if chrome.Description != "Drive a live browser." {
		t.Errorf("description = %q", chrome.Description)
	}
	if chrome.Transport() != "stdio" {
		t.Errorf("transport = %q, want stdio", chrome.Transport())
	}
	// The array keeps its order, and a leading ~ in an argument names home.
	if len(chrome.Args) != 4 {
		t.Fatalf("args = %v, want the four values", chrome.Args)
	}
	if want := filepath.Join(home, "bin", "chromium"); chrome.Args[3] != want {
		t.Errorf("arg = %q, want %q", chrome.Args[3], want)
	}

	grafana, _ := findMCPServer(m.Servers, "grafana")
	if grafana.Timeout != 30*time.Second {
		t.Errorf("timeout = %v, want 30s", grafana.Timeout)
	}
	if grafana.Env["GRAFANA_URL"] != "https://lootlocker.grafana.net" {
		t.Errorf("env = %v", grafana.Env)
	}
	if grafana.Exposure != ExposureDirect {
		t.Errorf("exposure = %q, want direct", grafana.Exposure)
	}
	if len(grafana.Overrides) != 2 {
		t.Fatalf("tool-exposure = %v, want the two overrides", grafana.Overrides)
	}
	if grafana.Overrides[0] != (Override{Pattern: "query_*", Exposure: ExposureCodemode}) {
		t.Errorf("first override = %+v", grafana.Overrides[0])
	}
	for tool, want := range map[string]Exposure{
		"query_prometheus":  ExposureCodemode, // the pattern
		"list_datasources":  ExposureDeferred, // the exact name
		"search_dashboards": ExposureDirect,   // the server's own exposure
	} {
		if got := grafana.exposureFor(tool); got != want {
			t.Errorf("%s = %q, want %q", tool, got, want)
		}
	}

	github, _ := findMCPServer(m.Servers, "github")
	if github.Transport() != "http" {
		t.Errorf("transport = %q, want http", github.Transport())
	}
	if github.Headers["X-MCP-Toolsets"] != "all" {
		t.Errorf("headers = %v", github.Headers)
	}
	// A server with no exposure is codemode, as pi's is.
	if github.Exposure != defaultExposure {
		t.Errorf("exposure = %q, want the codemode default", github.Exposure)
	}
	if got := github.exposureFor("get_me"); got != ExposureCodemode {
		t.Errorf("get_me = %q, want codemode", got)
	}

	quiet, _ := findMCPServer(m.Servers, "quiet")
	if quiet.Enabled {
		t.Error("enabled false reads true")
	}
}

// TestMCPForeignShape proves a block written for another client works: the
// type key is accepted, and a server with no sin field keeps every default.
func TestMCPForeignShape(t *testing.T) {
	src := `{
  "mcpServers": {
    "filesystem": {
      "type": "stdio",
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem", "."]
    },
    "docs": {
      "type": "http",
      "url": "https://example.test/mcp",
      "headers": {"Authorization": "Bearer ${DOCS_TOKEN}"}
    }
  }
}`
	servers, err := parseMCPFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 2 {
		t.Fatalf("servers = %d, want 2", len(servers))
	}
	stdio, _ := findMCPServer(servers, "filesystem")
	if stdio.Transport() != "stdio" || len(stdio.Args) != 3 {
		t.Errorf("filesystem = %+v", stdio)
	}
	if !stdio.Enabled || stdio.Timeout != 60*time.Second || stdio.Exposure != defaultExposure {
		t.Errorf("a foreign block lost a default: %+v", stdio)
	}
	http, _ := findMCPServer(servers, "docs")
	if http.Transport() != "http" || http.Headers["Authorization"] != "Bearer ${DOCS_TOKEN}" {
		t.Errorf("docs = %+v", http)
	}
}

// TestMCPRelativeCwdResolvesAgainstTheSessionDir proves a relative cwd is the
// session's directory, and a leading ~ names home.
func TestMCPRelativeCwdResolvesAgainstTheSessionDir(t *testing.T) {
	home := mcpHome(t)
	writeMCPAt(t, home, `{
  "mcpServers": {
    "a": {"command": "x", "cwd": "sub/dir"},
    "b": {"command": "x", "cwd": "~/work"},
    "c": {"command": "x"}
  }
}`)

	m, err := LoadMCP()
	if err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	a, _ := findMCPServer(m.Servers, "a")
	if a.Cwd != filepath.Join(wd, "sub", "dir") {
		t.Errorf("cwd = %q, want %q", a.Cwd, filepath.Join(wd, "sub", "dir"))
	}
	b, _ := findMCPServer(m.Servers, "b")
	if b.Cwd != filepath.Join(home, "work") {
		t.Errorf("cwd = %q, want %q", b.Cwd, filepath.Join(home, "work"))
	}
	c, _ := findMCPServer(m.Servers, "c")
	if c.Cwd != "" {
		t.Errorf("cwd = %q, want empty", c.Cwd)
	}
}

// TestMCPRefusals proves every refusal names the line it sits on: an unknown
// key, a repeated key, a missing transport, two transports, an ill-typed value
// and a syntax error.
func TestMCPRefusals(t *testing.T) {
	cases := []struct {
		name string
		src  string
		line int
		want string
	}{
		{"unknown top key", `{"servers": {}}`, 1, "unknown key"},
		{"missing mcpServers", `{}`, 1, "missing mcpServers"},
		{"top level not an object", `[]`, 1, `expected "{"`},
		{"unknown server key", `{
  "mcpServers": {
    "a": {
      "command": "x",
      "resource": "r"
    }
  }
}`, 5, "unknown key"},
		{"server twice", `{
  "mcpServers": {
    "a": {"command": "x"},
    "a": {"command": "y"}
  }
}`, 4, "set twice"},
		{"env key twice", `{"mcpServers": {"a": {"command": "x", "env": {"K": "1", "K": "2"}}}}`, 1, "set twice"},
		{"header key twice", `{"mcpServers": {"a": {"url": "u", "headers": {"K": "1", "K": "2"}}}}`, 1, "set twice"},
		{"no command or url", `{"mcpServers": {"a": {"cwd": "~"}}}`, 1, "neither a command nor a url"},
		{"both transports", `{"mcpServers": {"a": {"command": "x", "url": "https://e.test"}}}`, 1, "both a command and a url"},
		{"unknown exposure", `{"mcpServers": {"a": {"command": "x", "exposure": "public"}}}`, 1, "direct, deferred, codemode or hidden"},
		{"unknown tool exposure", `{"mcpServers": {"a": {"command": "x", "toolExposure": {"t*": "public"}}}}`, 1, "direct, deferred, codemode or hidden"},
		{"override twice", `{"mcpServers": {"a": {"command": "x", "toolExposure": {"t*": "direct", "t*": "hidden"}}}}`, 1, "set twice"},
		{"args not an array", `{"mcpServers": {"a": {"command": "x", "args": "y"}}}`, 1, `expected "["`},
		{"args element not a string", `{"mcpServers": {"a": {"command": "x", "args": [1]}}}`, 1, "args wants a string"},
		{"env not an object", `{"mcpServers": {"a": {"command": "x", "env": []}}}`, 1, `expected "{"`},
		{"env value not a string", `{"mcpServers": {"a": {"command": "x", "env": {"K": 1}}}}`, 1, "env K wants a string"},
		{"tool exposure not a string", `{"mcpServers": {"a": {"command": "x", "toolExposure": {"t*": 3}}}}`, 1, "toolExposure t* wants a string"},
		{"timeout not a number", `{"mcpServers": {"a": {"command": "x", "timeout": "soon"}}}`, 1, "timeout wants a number"},
		{"timeout fractional", `{"mcpServers": {"a": {"command": "x", "timeout": 1.5}}}`, 1, "whole number of seconds"},
		{"timeout negative", `{"mcpServers": {"a": {"command": "x", "timeout": -5}}}`, 1, "whole number of seconds"},
		{"enabled not a switch", `{"mcpServers": {"a": {"command": "x", "enabled": "maybe"}}}`, 1, "enabled wants true or false"},
		{"sse transport", `{"mcpServers": {"a": {"type": "sse", "url": "u"}}}`, 1, "does not speak"},
		{"type without its transport", `{"mcpServers": {"a": {"type": "stdio", "url": "u"}}}`, 1, "has no command"},
		{"unknown type", `{"mcpServers": {"a": {"type": "grpc", "command": "x"}}}`, 1, "is not stdio or http"},
		{"invalid JSON", `{"mcpServers": {`, 1, "invalid JSON"},
		{"trailing garbage", `{"mcpServers": {}} {}`, 1, "after the document"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseMCPFile(tc.src)
			if err == nil {
				t.Fatal("parse = nil, want a refusal")
			}
			var ce *ConfigError
			if !errors.As(err, &ce) {
				t.Fatalf("err = %T (%v), want *ConfigError", err, err)
			}
			if ce.Line != tc.line {
				t.Errorf("line = %d, want %d (%v)", ce.Line, tc.line, err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("refusal %q does not name %q", err, tc.want)
			}
		})
	}
}

// TestMCPRefusalNamesThePath proves a refused document is a ConfigError that
// carries the file it came from, not only the line.
func TestMCPRefusalNamesThePath(t *testing.T) {
	home := mcpHome(t)
	path := writeMCPAt(t, home, `{
  "mcpServers": {
    "a": {"cwd": "~"}
  }
}`)

	_, err := LoadMCP()
	if err == nil {
		t.Fatal("LoadMCP = nil, want a refusal")
	}
	var ce *ConfigError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %T (%v), want *ConfigError", err, err)
	}
	if ce.Path != path || ce.Line != 3 {
		t.Errorf("refusal = %s: line %d, want %s: line 3", ce.Path, ce.Line, path)
	}
}

// TestMCPEnvVarAndCommand proves both interpolations: ${VAR} from the
// environment, embedded or whole, and a whole-value !command through sh -lc.
func TestMCPEnvVarAndCommand(t *testing.T) {
	t.Setenv("SIN_MCP_TEST_HOST", "example.test")
	s := MCPServer{
		Name: "demo",
		Env: map[string]string{
			"URL":     "https://${SIN_MCP_TEST_HOST}/mcp",
			"WHOLE":   "${SIN_MCP_TEST_HOST}",
			"COMMAND": "!printf 'ran'",
		},
		Headers: map[string]string{
			"Authorization": "Bearer ${SIN_MCP_TEST_HOST}",
		},
	}
	got, err := resolveMCPValues(context.Background(), s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Env["URL"] != "https://example.test/mcp" {
		t.Errorf("URL = %q", got.Env["URL"])
	}
	if got.Env["WHOLE"] != "example.test" {
		t.Errorf("WHOLE = %q", got.Env["WHOLE"])
	}
	if got.Env["COMMAND"] != "ran" {
		t.Errorf("COMMAND = %q, want the command's output", got.Env["COMMAND"])
	}
	if got.Headers["Authorization"] != "Bearer example.test" {
		t.Errorf("Authorization = %q", got.Headers["Authorization"])
	}
	// The source definition is not mutated: a connect interpolates a copy.
	if s.Env["WHOLE"] != "${SIN_MCP_TEST_HOST}" {
		t.Errorf("interpolation wrote back to the definition: %q", s.Env["WHOLE"])
	}
}

// TestMCPRefusalNamesTheServerAndKey proves a missing variable and a failed
// command are refused by server and key, and the refusal carries no value.
func TestMCPRefusalNamesTheServerAndKey(t *testing.T) {
	t.Setenv("SIN_MCP_TEST_SECRET", "")
	cases := []struct {
		name  string
		value string
		key   string
	}{
		{"missing variable", "${SIN_MCP_TEST_UNSET}", "env TOKEN"},
		{"failed command", "!exit 3", "header Authorization"},
		{"unterminated", "${SIN_MCP_TEST_SECRET", "env TOKEN"},
		{"bad name", "${not a name}", "env TOKEN"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := MCPServer{Name: "svc", Env: map[string]string{"TOKEN": "x"}, Headers: map[string]string{"Authorization": "y"}}
			if strings.HasPrefix(tc.key, "env") {
				s.Env["TOKEN"] = tc.value
			} else {
				s.Headers["Authorization"] = tc.value
			}
			_, err := resolveMCPValues(context.Background(), s, func(string) (string, bool) { return "", false })
			if err == nil {
				t.Fatal("resolve = nil, want a refusal")
			}
			var r *MCPRefusal
			if !errors.As(err, &r) {
				t.Fatalf("err = %T (%v), want *MCPRefusal", err, err)
			}
			if r.Server != "svc" {
				t.Errorf("server = %q, want svc", r.Server)
			}
			if !strings.Contains(r.Error(), tc.key) {
				t.Errorf("refusal %q does not name %q", r.Error(), tc.key)
			}
		})
	}
	// A failed command reports its exit and nothing it printed: the output may
	// be the secret itself.
	t.Setenv("SIN_MCP_TEST_SECRET", "")
	_, err := resolveMCPValues(context.Background(), MCPServer{
		Name: "svc",
		Env:  map[string]string{"TOKEN": "!echo leak; exit 3"},
	}, nil)
	if err == nil {
		t.Fatal("resolve = nil, want a refusal")
	}
	if strings.Contains(err.Error(), "leak") {
		t.Errorf("refusal carries the command's output: %q", err)
	}
	if !strings.Contains(err.Error(), "exit status 3") {
		t.Errorf("refusal %q does not name the exit", err)
	}
}

// TestMCPNoFile proves no mcp.json is no MCP, not an error, and the listing says
// so.
func TestMCPNoFile(t *testing.T) {
	home := mcpHome(t)

	m, err := LoadMCP()
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Servers) != 0 {
		t.Fatalf("servers = %v, want none", m.Servers)
	}
	var buf bytes.Buffer
	if err := ReportMCP(&buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "absent: no MCP") {
		t.Errorf("listing does not say MCP is off:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), mcpPath(home)) {
		t.Errorf("listing does not name the file it read:\n%s", buf.String())
	}
}

// TestMCPListRedactsSecrets proves the listing prints the source of a value,
// never the value: a !command is a redaction marker, ${VAR} a variable name.
func TestMCPListRedactsSecrets(t *testing.T) {
	home := mcpHome(t)
	writeMCPAt(t, home, mcpFixture)
	// A resolved secret is what a listing must never print. This run does not
	// interpolate, so the value cannot reach it.
	t.Setenv("SIN_MCP_TEST_SECRET", "supersecret")
	t.Setenv("GRAFANA_SERVICE_ACCOUNT_TOKEN", "anothersecret")

	var buf bytes.Buffer
	if err := ReportMCP(&buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, secret := range []string{"supersecret", "anothersecret", "gh auth token", "op://Private"} {
		if strings.Contains(out, secret) {
			t.Errorf("listing carries the secret %q:\n%s", secret, out)
		}
	}
	for _, want := range []string{
		"mcp      ",
		"grafana          stdio enabled",
		"command  uvx mcp-grafana --disable-write",
		"env      GRAFANA_URL=https://lootlocker.grafana.net",
		"env      GRAFANA_SERVICE_ACCOUNT_TOKEN=[GRAFANA_SERVICE_ACCOUNT_TOKEN redacted]",
		"exposure direct",
		"override query_* codemode",
		"override list_datasources deferred",
		"github           http  enabled",
		"header   Authorization: [Authorization redacted]",
		"header   X-MCP-Toolsets: all",
		"quiet            stdio disabled",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("listing omits %q:\n%s", want, out)
		}
	}
	for _, stale := range []string{".pi", "pi's"} {
		if strings.Contains(out, stale) {
			t.Errorf("listing names pi (%q):\n%s", stale, out)
		}
	}
}

// TestMCPListShowsEveryTool proves a server with no tool child prints all, and
// a moved timeout is named while the default is silent.
func TestMCPListShowsEveryTool(t *testing.T) {
	home := mcpHome(t)
	writeMCPAt(t, home, mcpFixture)

	var buf bytes.Buffer
	if err := ReportMCP(&buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, "github           http  enabled") {
		t.Errorf("listing omits the github state:\n%s", out)
	}
	if !strings.Contains(out, "exposure codemode") {
		t.Errorf("listing omits the default exposure:\n%s", out)
	}
	if !strings.Contains(out, "timeout  30s") {
		t.Errorf("listing omits the moved timeout:\n%s", out)
	}
	if strings.Count(out, "timeout  60s") != 0 {
		t.Errorf("listing prints the default timeout:\n%s", out)
	}
}

// TestMCPConfigOverride proves SIN_MCP_CONFIG and the mcp-config key move the
// file, and that the old mcp-file key is gone.
func TestMCPConfigOverride(t *testing.T) {
	home := mcpHome(t)
	elsewhere := filepath.Join(home, "elsewhere")
	path := filepath.Join(elsewhere, "servers.json")
	writeMCPFileAt(t, path, `{"mcpServers": {"one": {"command": "x"}}}`)
	t.Setenv(MCPConfigEnv, "~"+strings.TrimPrefix(path, home))

	m, err := LoadMCP()
	if err != nil {
		t.Fatal(err)
	}
	if m.File != path {
		t.Errorf("file = %q, want %q", m.File, path)
	}
	if len(m.Servers) != 1 || m.Servers[0].Name != "one" {
		t.Errorf("servers = %v", m.Servers)
	}

	// The environment is cleared; the config key carries the same path.
	t.Setenv(MCPConfigEnv, "")
	dir := filepath.Join(home, ".config", "dm")
	writeMCPFileAt(t, filepath.Join(dir, configName), "mcp-config \""+path+"\"\n")
	m, err = LoadMCP()
	if err != nil {
		t.Fatal(err)
	}
	if m.File != path {
		t.Errorf("the config key did not move the file: %q", m.File)
	}

	// mcp-file named pi's JSON document. It is no longer a setting.
	writeMCPFileAt(t, filepath.Join(dir, configName), "mcp-file \"/tmp/mcp.json\"\n")
	if _, err := LoadMCP(); err == nil {
		t.Fatal("mcp-file = nil, want an unknown node refusal")
	} else if !strings.Contains(err.Error(), "unknown node") {
		t.Errorf("refusal = %v, want the unknown node named", err)
	}
}

// TestMCPReadsNoPiFile proves no definition comes out of pi's tree: a server
// named only under ~/.pi/agent is not sin's, and sin's own file is.
func TestMCPReadsNoPiFile(t *testing.T) {
	home := mcpHome(t)
	piDir := filepath.Join(home, ".pi", "agent")
	writeMCPFileAt(t, filepath.Join(piDir, "mcp.json"), `{"mcpServers":{"pionly":{"command":"x"}}}`)
	writeMCPFileAt(t, filepath.Join(piDir, "mcp.kdl"), "server \"pionly\" {\n    command \"x\"\n}\n")
	writeMCPAt(t, home, `{"mcpServers": {"mine": {"command": "x"}}}`)

	m, err := LoadMCP()
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Servers) != 1 || m.Servers[0].Name != "mine" {
		t.Fatalf("servers = %v, want only sin's own", m.Servers)
	}
}

// TestMCPNoPiPath proves no code path under internal/sin reads a pi path for
// its MCP definition: the package's sources may spell one only in the two files
// that hold the pi facts sin shares on purpose, and each of those spells a leaf
// this test names.
func TestMCPNoPiPath(t *testing.T) {
	// knownPiReaders are the pi files sin still reads by design: the key store
	// it shares with pi, and the skills directory dm provisions into pi.
	// Neither is an MCP definition, and taking them out is a change of its own.
	knownPiReaders := map[string]string{
		"config.go": "auth.json",
		"skills.go": "skills",
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if !strings.Contains(line, `".pi"`) && !strings.Contains(line, ".pi/agent") {
				continue
			}
			leaf, ok := knownPiReaders[name]
			if ok && strings.Contains(line, leaf) {
				continue
			}
			t.Errorf("%s:%d reads pi's tree: %s", name, i+1, strings.TrimSpace(line))
		}
	}
}

// TestMCPListEnvironment prints the listing of the file SIN_MCP_CONFIG names.
// It is opt-in, so an operator or a lane can prove a live config without a key.
func TestMCPListEnvironment(t *testing.T) {
	if os.Getenv(MCPConfigEnv) == "" {
		t.Skip("set " + MCPConfigEnv + " to print a live listing")
	}
	var buf bytes.Buffer
	if err := ReportMCP(&buf); err != nil {
		t.Fatal(err)
	}
	t.Logf("\n%s", buf.String())
}
