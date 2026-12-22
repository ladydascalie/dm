package sin

// sin's MCP file: one JSON document in the shape every MCP client uses, which
// defines every server sin connects to and the tools it declares. Nothing here
// connects. A definition is read, resolved and handed to a transport.

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// MCPConfigEnv points sin at its MCP file.
const MCPConfigEnv = "SIN_MCP_CONFIG"

// mcpName is sin's MCP file in dm's config directory. The name and the shape
// follow the client convention, so a block pasted from a README works. It is
// declared with the other sin-named config leaves, in config.go.

// defaultMCPTimeout is the request timeout a server that names none gets.
const defaultMCPTimeout = 60 * time.Second

// MCPServer is one mcpServers entry of sin's sin-mcp.json, resolved for use. A
// command selects the stdio transport, a url selects streamable HTTP, and the
// exposure decides how far each of its tools reaches.
type MCPServer struct {
	Name    string
	Enabled bool
	// Exposure is the server's default for its tools. Empty is codemode.
	Exposure Exposure
	// Overrides are the per-tool exposure overrides, in file order.
	Overrides []Override
	Command   string
	Args      []string
	Env       map[string]string
	Cwd       string
	URL       string
	Headers   map[string]string
	// OAuth is the server's oauth block, nil when the file sets none. A
	// server with no block and an Authorization header is unchanged.
	OAuth       *MCPOAuth
	Timeout     time.Duration
	Description string
	// ConnectTimeout bounds the handshake only. Zero uses Timeout. It is
	// sin's own build rule, not a field the file carries, so a slow server
	// cannot delay the tool surface and a connected one keeps its request
	// timeout.
	ConnectTimeout time.Duration
}

// Transport names the wire a server's definition selects.
func (s MCPServer) Transport() string {
	if s.URL != "" {
		return "http"
	}
	if s.Command != "" {
		return "stdio"
	}
	return ""
}

// MCPConfig is sin's MCP file read and resolved: every server it defines,
// sorted by name.
type MCPConfig struct {
	// File is the MCP definition the run read.
	File string
	// Servers is every defined server.
	Servers []MCPServer
}

// MCPRefusal is a value sin will not use: the server, the key inside it and
// why. It never carries the value itself, so a refusal is safe to print.
type MCPRefusal struct {
	Server string
	Key    string
	Err    error
}

// Error names the server and the key before the reason.
func (e *MCPRefusal) Error() string {
	if e.Key != "" {
		return fmt.Sprintf("mcp: server %q: %s: %v", e.Server, e.Key, e.Err)
	}
	return fmt.Sprintf("mcp: server %q: %v", e.Server, e.Err)
}

// Unwrap keeps the reason reachable.
func (e *MCPRefusal) Unwrap() error { return e.Err }

// refuse names one server's problem.
func refuse(server, key string, format string, args ...any) *MCPRefusal {
	return &MCPRefusal{Server: server, Key: key, Err: fmt.Errorf(format, args...)}
}

// LoadMCP reads sin's MCP file and resolves every server it defines. The
// mcp-config setting moves the path and the environment wins over it. A
// missing file is no MCP, not an error.
func LoadMCP() (MCPConfig, error) {
	dir := dmConfigDir()
	fs, err := readSettings(filepath.Join(dir, configName))
	if err != nil {
		return MCPConfig{}, err
	}
	file := mcpPathFrom(fs.MCPConfig, MCPConfigEnv, filepath.Join(dir, mcpName))
	m := MCPConfig{File: file}
	servers, err := readMCPFile(file)
	if err != nil {
		return m, err
	}
	wd, err := os.Getwd()
	if err != nil {
		return m, err
	}
	home := homeDir()
	for i := range servers {
		servers[i] = resolveMCPServer(servers[i], wd, home)
	}
	sort.Slice(servers, func(i, j int) bool { return servers[i].Name < servers[j].Name })
	m.Servers = servers
	return m, nil
}

// mcpPathFrom resolves the file: the environment, then the config key, then
// the default. A leading ~ in any of them names the home directory.
func mcpPathFrom(configured, env, fallback string) string {
	if v := os.Getenv(env); v != "" {
		return expandHome(v, homeDir())
	}
	if configured != "" {
		return expandHome(configured, homeDir())
	}
	return fallback
}

// resolveMCPServer expands a leading ~ in the command, each argument and the
// cwd, and resolves a relative cwd against the session directory. It does not
// touch env or header values: those are secrets until the connect.
func resolveMCPServer(s MCPServer, workspace, home string) MCPServer {
	s.Command = expandHome(s.Command, home)
	args := make([]string, len(s.Args))
	for i, a := range s.Args {
		args[i] = expandHome(a, home)
	}
	s.Args = args
	if s.Cwd != "" {
		cwd := expandHome(s.Cwd, home)
		if !filepath.IsAbs(cwd) {
			cwd = filepath.Join(workspace, cwd)
		}
		s.Cwd = cwd
	}
	return s
}

// expandHome replaces a leading ~ or ~/ with the home directory.
func expandHome(path, home string) string {
	if path == "~" {
		return home
	}
	rest, ok := strings.CutPrefix(path, "~/")
	if !ok {
		return path
	}
	return filepath.Join(home, rest)
}

// resolveMCPValues interpolates every env and header value, and an oauth
// clientSecret. A whole-value !command runs through sh -lc and its output is
// the value. A ${VAR} takes the environment's value. The result is for the
// connect only: it is never logged or listed, and a refusal names the server
// and the key, never the value.
func resolveMCPValues(ctx context.Context, s MCPServer, lookup func(string) (string, bool)) (MCPServer, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	env, err := resolveMCPMap(ctx, s.Name, "env", s.Env, lookup)
	if err != nil {
		return MCPServer{}, err
	}
	headers, err := resolveMCPMap(ctx, s.Name, "header", s.Headers, lookup)
	if err != nil {
		return MCPServer{}, err
	}
	s.Env, s.Headers = env, headers
	if s.OAuth != nil && s.OAuth.ClientSecret != "" {
		// The block is a copy: a connect interpolates a copy, and the
		// definition a report reads keeps its source.
		o := *s.OAuth
		secret, err := interpolateMCPValue(ctx, s.Name, "oauth clientSecret", o.ClientSecret, lookup)
		if err != nil {
			return MCPServer{}, err
		}
		o.ClientSecret = secret
		s.OAuth = &o
	}
	return s, nil
}

// resolveMCPMap interpolates one map, key by key, so a refusal names the key.
func resolveMCPMap(ctx context.Context, server, kind string, values map[string]string, lookup func(string) (string, bool)) (map[string]string, error) {
	if values == nil {
		return nil, nil
	}
	out := make(map[string]string, len(values))
	for _, key := range sortedMCPKeys(values) {
		v, err := interpolateMCPValue(ctx, server, kind+" "+key, values[key], lookup)
		if err != nil {
			return nil, err
		}
		out[key] = v
	}
	return out, nil
}

// interpolateMCPValue resolves one value. A command must make up the whole
// value, so a leading ! is the only form that runs.
func interpolateMCPValue(ctx context.Context, server, key, value string, lookup func(string) (string, bool)) (string, error) {
	if command, ok := strings.CutPrefix(strings.TrimSpace(value), "!"); ok {
		out, err := runMCPCommand(ctx, command)
		if err != nil {
			return "", refuse(server, key, "%v", err)
		}
		return out, nil
	}
	var b strings.Builder
	rest := value
	for {
		i := strings.Index(rest, "${")
		if i < 0 {
			b.WriteString(rest)
			return b.String(), nil
		}
		b.WriteString(rest[:i])
		rest = rest[i:]
		end := strings.Index(rest, "}")
		if end < 0 {
			return "", refuse(server, key, "unterminated ${ in %q", value)
		}
		name := rest[2:end]
		if !mcpVarName(name) {
			return "", refuse(server, key, "${%s} is not a variable name", name)
		}
		v, ok := lookup(name)
		if !ok {
			return "", refuse(server, key, "%s is not set", "${"+name+"}")
		}
		b.WriteString(v)
		rest = rest[end+1:]
	}
}

// mcpVarName reports whether s names a variable: a letter or _, then letters,
// digits and _.
func mcpVarName(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		switch {
		case r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z':
		case i > 0 && r >= '0' && r <= '9':
		default:
			return false
		}
	}
	return true
}

// runMCPCommand runs one !command through sh -lc and returns its trimmed
// output. On failure it reports the exit, never the output: the output may be
// the secret itself.
func runMCPCommand(ctx context.Context, command string) (string, error) {
	out, err := exec.CommandContext(ctx, "/bin/sh", "-lc", command).Output()
	if err != nil {
		return "", fmt.Errorf("command failed: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// sortedMCPKeys returns a map's keys in order, so a listing and a connect read
// the same key sequence every run.
func sortedMCPKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// findMCPServer returns one named server and whether the file defines it.
func findMCPServer(servers []MCPServer, name string) (MCPServer, bool) {
	for _, s := range servers {
		if s.Name == name {
			return s, true
		}
	}
	return MCPServer{}, false
}
