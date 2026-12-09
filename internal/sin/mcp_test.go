package sin

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// mcpHome points HOME and XDG_CONFIG_HOME at a temp dir and clears both MCP
// overrides, so a test reads only the files it writes.
func mcpHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv(MCPFileEnv, "")
	t.Setenv(MCPConfigEnv, "")
	return home
}

// writeMCPFileAt writes pi's server file under a temp home.
func writeMCPFileAt(t *testing.T, home, body string) string {
	t.Helper()
	path := filepath.Join(home, ".pi", "agent", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// writeMCPSelectionAt writes sin's selection file under a temp home.
func writeMCPSelectionAt(t *testing.T, home, body string) string {
	t.Helper()
	path := filepath.Join(home, ".config", "sin", "mcp.kdl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// mcpFixture is a pi-shaped file: the fields sin uses, every field it does
// not, and the two transports.
const mcpFixture = `{
  "mcpServers": {
    "chrome-devtools": {
      "command": "npx",
      "args": ["-y", "chrome-devtools-mcp@1.10.1", "--isolated", "~/bin/chromium"],
      "exposure": "codemode",
      "protocol": "auto",
      "description": "Drive a live browser."
    },
    "grafana": {
      "command": "uvx",
      "args": ["mcp-grafana", "--disable-write"],
      "env": {
        "GRAFANA_URL": "https://lootlocker.grafana.net",
        "GRAFANA_SERVICE_ACCOUNT_TOKEN": "!cat ~/.pi/agent/secrets/grafana-token"
      },
      "timeout": 30,
      "enabled": true
    },
    "github": {
      "url": "https://api.githubcopilot.com/mcp/",
      "headers": {
        "Authorization": "!echo Bearer $(gh auth token)",
        "X-MCP-Toolsets": "all"
      },
      "oauth": {"clientId": "ignored"},
      "auth": "ignored"
    },
    "quiet": {"enabled": false, "command": "echo"}
  }
}`

// TestMCPJSONShape proves every field sin reads, pi's two defaults, and that
// the fields sin does not use are ignored rather than refused.
func TestMCPJSONShape(t *testing.T) {
	home := mcpHome(t)
	writeMCPFileAt(t, home, mcpFixture)

	m, err := LoadMCP()
	if err != nil {
		t.Fatal(err)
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
	// A leading ~ in an argument names the home directory.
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

	github, _ := findMCPServer(m.Servers, "github")
	if github.Transport() != "http" {
		t.Errorf("transport = %q, want http", github.Transport())
	}
	if github.Headers["X-MCP-Toolsets"] != "all" {
		t.Errorf("headers = %v", github.Headers)
	}

	quiet, _ := findMCPServer(m.Servers, "quiet")
	if quiet.Enabled {
		t.Error("enabled false reads true")
	}
}

// TestMCPIllTypedEntryNamesTheServer proves an entry sin cannot read is
// refused by its own name and the field, not by a JSON offset.
func TestMCPIllTypedEntryNamesTheServer(t *testing.T) {
	home := mcpHome(t)
	writeMCPFileAt(t, home, `{"mcpServers": {"broken": {"command": "x", "timeout": "soon"}}}`)

	_, err := LoadMCP()
	if err == nil {
		t.Fatal("LoadMCP = nil, want a refusal")
	}
	var r *MCPRefusal
	if !errors.As(err, &r) {
		t.Fatalf("err = %T (%v), want *MCPRefusal", err, err)
	}
	if r.Server != "broken" {
		t.Errorf("server = %q, want broken", r.Server)
	}
	if !strings.Contains(err.Error(), "timeout") {
		t.Errorf("refusal %q does not name the field", err)
	}
}

// TestMCPRelativeCwdResolvesAgainstTheSessionDir proves pi's rule: a relative
// cwd is the session's directory, and a leading ~ names home.
func TestMCPRelativeCwdResolvesAgainstTheSessionDir(t *testing.T) {
	home := mcpHome(t)
	writeMCPFileAt(t, home, `{"mcpServers": {
		"a": {"command": "x", "cwd": "sub/dir"},
		"b": {"command": "x", "cwd": "~/work"},
		"c": {"command": "x"}
	}}`)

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
				t.Fatalf("err = %T, want *MCPRefusal", err)
			}
			if r.Server != "svc" {
				t.Errorf("server = %q, want svc", r.Server)
			}
			if !strings.Contains(r.Error(), tc.key) {
				t.Errorf("refusal %q does not name %q", r.Error(), tc.key)
			}
		})
	}
}

// TestMCPSelectionShape proves the selection file: tool children, a server
// with none declaring all of its tools, and the file order.
func TestMCPSelectionShape(t *testing.T) {
	home := mcpHome(t)
	writeMCPFileAt(t, home, mcpFixture)
	writeMCPSelectionAt(t, home, `// sin connects to two of pi's servers.
server "grafana" {
    tool "list_datasources"
    tool "query_prometheus"
}
server "github"
`)
	m, err := LoadMCP()
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Selected) != 2 {
		t.Fatalf("selected = %d, want 2", len(m.Selected))
	}
	if m.Selected[0].Server != "grafana" || len(m.Selected[0].Tools) != 2 {
		t.Errorf("first pick = %+v", m.Selected[0])
	}
	if m.Selected[1].Server != "github" || len(m.Selected[1].Tools) != 0 {
		t.Errorf("second pick = %+v, want every tool", m.Selected[1])
	}
}

// TestMCPSelectionRefusesAnUnknownServer proves a name pi does not define is
// refused with the file and the line.
func TestMCPSelectionRefusesAnUnknownServer(t *testing.T) {
	home := mcpHome(t)
	writeMCPFileAt(t, home, mcpFixture)
	path := writeMCPSelectionAt(t, home, "server \"grafana\"\nserver \"ghost\"\n")

	_, err := LoadMCP()
	if err == nil {
		t.Fatal("LoadMCP = nil, want a refusal")
	}
	var ce *ConfigError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %T (%v), want *ConfigError", err, err)
	}
	if ce.Path != path {
		t.Errorf("path = %q, want %q", ce.Path, path)
	}
	if ce.Line != 2 {
		t.Errorf("line = %d, want 2", ce.Line)
	}
	if !strings.Contains(err.Error(), "ghost") {
		t.Errorf("refusal %q does not name the server", err)
	}
}

// TestMCPSelectionRefusals proves a malformed file names its line, and an
// unknown node inside a server names the server.
func TestMCPSelectionRefusals(t *testing.T) {
	servers := []MCPServer{{Name: "a", Command: "x", Enabled: true}}
	cases := []struct {
		name string
		src  string
		line int
	}{
		{"unknown top node", "server \"a\"\nnonsense \"b\"\n", 2},
		{"unknown child", "server \"a\" {\n    tool \"t\"\n    resource \"r\"\n}\n", 3},
		{"two names", "server \"a\" \"b\"\n", 1},
		{"repeat", "server \"a\"\nserver \"a\"\n", 2},
		{"repeat tool", "server \"a\" {\n    tool \"t\"\n    tool \"t\"\n}\n", 3},
		{"malformed", "server \"a\n", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseMCPSelection(tc.src, servers)
			if err == nil {
				t.Fatal("parse = nil, want a refusal")
			}
			var ce *ConfigError
			if !errors.As(err, &ce) {
				t.Fatalf("err = %T (%v), want *ConfigError", err, err)
			}
			if ce.Line != tc.line {
				t.Errorf("line = %d, want %d", ce.Line, tc.line)
			}
		})
	}
}

// TestMCPNoSelectionFile proves no mcp.kdl is no MCP, not an error, and the
// listing says so.
func TestMCPNoSelectionFile(t *testing.T) {
	home := mcpHome(t)
	writeMCPFileAt(t, home, mcpFixture)

	m, err := LoadMCP()
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Selected) != 0 {
		t.Fatalf("selected = %v, want none", m.Selected)
	}
	var buf bytes.Buffer
	if err := ReportMCP(&buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "absent: no MCP") {
		t.Errorf("listing does not say MCP is off:\n%s", buf.String())
	}
}

// TestMCPListRedactsSecrets proves the listing prints the source of a value,
// never the value: a !command is a redaction marker, ${VAR} a variable name.
func TestMCPListRedactsSecrets(t *testing.T) {
	home := mcpHome(t)
	writeMCPFileAt(t, home, mcpFixture)
	writeMCPSelectionAt(t, home, "server \"grafana\" {\n    tool \"list_datasources\"\n}\n")
	// A resolved secret is what a listing must never print. This run does not
	// interpolate, so the value cannot reach it.
	t.Setenv("SIN_MCP_TEST_SECRET", "supersecret")
	t.Setenv("GRAFANA_SERVICE_ACCOUNT_TOKEN", "anothersecret")

	var buf bytes.Buffer
	if err := ReportMCP(&buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, secret := range []string{"supersecret", "anothersecret", "gh auth token"} {
		if strings.Contains(out, secret) {
			t.Errorf("listing carries the secret %q:\n%s", secret, out)
		}
	}
	for _, want := range []string{
		"mcp      ",
		"select   ",
		"grafana          stdio selected",
		"command  uvx mcp-grafana --disable-write",
		"env      GRAFANA_URL=https://lootlocker.grafana.net",
		"env      GRAFANA_SERVICE_ACCOUNT_TOKEN=[GRAFANA_SERVICE_ACCOUNT_TOKEN redacted]",
		"tools    list_datasources",
		"github           http  not selected",
		"header   Authorization: [Authorization redacted]",
		"header   X-MCP-Toolsets: all",
		"quiet            stdio disabled",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("listing omits %q:\n%s", want, out)
		}
	}
}

// TestMCPListShowsEveryTool proves a server node with no tool children prints
// all, and a moved timeout is named while the default is silent.
func TestMCPListShowsEveryTool(t *testing.T) {
	home := mcpHome(t)
	writeMCPFileAt(t, home, mcpFixture)
	writeMCPSelectionAt(t, home, "server \"github\"\n")

	var buf bytes.Buffer
	if err := ReportMCP(&buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, "github           http  selected") {
		t.Errorf("listing omits the github state:\n%s", out)
	}
	if !strings.Contains(out, "tools    all") {
		t.Errorf("listing does not declare all tools:\n%s", out)
	}
	if !strings.Contains(out, "timeout  30s") {
		t.Errorf("listing omits the moved timeout:\n%s", out)
	}
	if strings.Count(out, "timeout  60s") != 0 {
		t.Errorf("listing prints the default timeout:\n%s", out)
	}
}

// TestMCPFileOverride proves SIN_MCP_FILE and SIN_MCP_CONFIG move the paths,
// and that a config key does it when the environment is empty.
func TestMCPFileOverride(t *testing.T) {
	home := mcpHome(t)
	elsewhere := filepath.Join(home, "elsewhere")
	if err := os.MkdirAll(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	serverPath := filepath.Join(elsewhere, "servers.json")
	if err := os.WriteFile(serverPath, []byte(`{"mcpServers": {"one": {"command": "x"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	selectPath := filepath.Join(elsewhere, "select.kdl")
	if err := os.WriteFile(selectPath, []byte("server \"one\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(MCPFileEnv, "~"+strings.TrimPrefix(serverPath, home))
	t.Setenv(MCPConfigEnv, selectPath)

	m, err := LoadMCP()
	if err != nil {
		t.Fatal(err)
	}
	if m.File != serverPath {
		t.Errorf("file = %q, want %q", m.File, serverPath)
	}
	if len(m.Selected) != 1 || m.Selected[0].Server != "one" {
		t.Errorf("selected = %v", m.Selected)
	}

	// The environment is cleared; the config keys carry the same paths.
	t.Setenv(MCPFileEnv, "")
	t.Setenv(MCPConfigEnv, "")
	dir := filepath.Join(home, ".config", "sin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	settings := "mcp-file \"" + serverPath + "\"\nmcp-config \"" + selectPath + "\"\n"
	if err := os.WriteFile(filepath.Join(dir, configName), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err = LoadMCP()
	if err != nil {
		t.Fatal(err)
	}
	if m.File != serverPath || m.Selection != selectPath {
		t.Errorf("config keys did not move the paths: %q %q", m.File, m.Selection)
	}
}

// TestMCPListEnvironment prints the listing of the files SIN_MCP_FILE and
// SIN_MCP_CONFIG name. It is opt-in, so an operator or a lane can prove a live
// config without a key.
func TestMCPListEnvironment(t *testing.T) {
	if os.Getenv(MCPFileEnv) == "" {
		t.Skip("set " + MCPFileEnv + " to print a live listing")
	}
	var buf bytes.Buffer
	if err := ReportMCP(&buf); err != nil {
		t.Fatal(err)
	}
	t.Logf("\n%s", buf.String())
}
