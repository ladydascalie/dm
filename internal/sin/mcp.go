package sin

// The MCP homes: pi owns the server definitions, sin owns the selection.
// Nothing here connects. A definition is read, resolved and handed to a
// transport, and the selection says which servers and tools sin declares.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The environment variables that move the two files a run reads.
const (
	// MCPFileEnv overrides pi's server file.
	MCPFileEnv = "SIN_MCP_FILE"
	// MCPConfigEnv overrides sin's selection file.
	MCPConfigEnv = "SIN_MCP_CONFIG"
)

// mcpTimeout is the per-request timeout pi defaults to, in seconds.
const mcpTimeout = 60 * time.Second

// MCPServer is one entry of pi's mcp.json, resolved for use. A command selects
// the stdio transport and a url selects streamable HTTP.
type MCPServer struct {
	Name        string
	Enabled     bool
	Command     string
	Args        []string
	Env         map[string]string
	Cwd         string
	URL         string
	Headers     map[string]string
	Timeout     time.Duration
	Description string
	// ConnectTimeout bounds the handshake only. Zero uses Timeout. It is
	// sin's own build rule, not a field mcp.json carries, so a slow server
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

// MCPSelect is one server node of sin's mcp.kdl: the server and the tools it
// declares. An empty Tools declares every tool the server lists.
type MCPSelect struct {
	Server string
	Tools  []string
}

// MCPConfig is both files read and resolved: every server pi defines, and the
// selection sin declares.
type MCPConfig struct {
	// File is pi's server file the run read.
	File string
	// Selection is sin's selection file, whether or not it exists.
	Selection string
	// Servers is every defined server, sorted by name.
	Servers []MCPServer
	// Selected is the selection in file order.
	Selected []MCPSelect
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

// mcpFileShape is the JSON pi reads: a map of names under mcpServers. Every
// field sin does not use is absent from the entry, so encoding/json drops it
// and never refuses it.
type mcpFileShape struct {
	Servers map[string]json.RawMessage `json:"mcpServers"`
}

// mcpEntry is one server as mcp.json writes it. Enabled is a pointer so an
// absent field is the default true, not false.
type mcpEntry struct {
	Command     string            `json:"command"`
	Args        []string          `json:"args"`
	Env         map[string]string `json:"env"`
	Cwd         string            `json:"cwd"`
	URL         string            `json:"url"`
	Headers     map[string]string `json:"headers"`
	Timeout     *float64          `json:"timeout"`
	Description string            `json:"description"`
	Enabled     *bool             `json:"enabled"`
}

// LoadMCP reads pi's server file and sin's selection and resolves both. The
// mcp-file and mcp-config settings move the paths, and the environment wins
// over them. A missing file is empty, not an error: no mcp.json means no
// servers, and no mcp.kdl means no MCP.
func LoadMCP() (MCPConfig, error) {
	dir := filepath.Join(configHome(), "sin")
	fs, err := readSettings(dir)
	if err != nil {
		return MCPConfig{}, err
	}
	file := mcpPathFrom(fs.MCPFile, MCPFileEnv, filepath.Join(homeDir(), ".pi", "agent", "mcp.json"))
	selection := mcpPathFrom(fs.MCPConfig, MCPConfigEnv, filepath.Join(configHome(), "sin", "mcp.kdl"))
	m := MCPConfig{File: file, Selection: selection}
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
	m.Servers = servers
	m.Selected, err = readMCPSelection(selection, servers)
	if err != nil {
		return m, err
	}
	return m, nil
}

// mcpPathFrom resolves one path: the environment, then the config key, then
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

// readMCPFile parses pi's mcp.json. A missing file is zero servers. An
// ill-typed entry is refused by name, because a definition sin cannot read is
// not a definition.
func readMCPFile(path string) ([]MCPServer, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	servers, err := parseMCPServers(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return servers, nil
}

// parseMCPServers reads the mcpServers map of one document, sorted by name so
// the listing and the dial order never move.
func parseMCPServers(b []byte) ([]MCPServer, error) {
	var file mcpFileShape
	if err := json.Unmarshal(b, &file); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(file.Servers))
	for name := range file.Servers {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]MCPServer, 0, len(names))
	for _, name := range names {
		// One entry at a time, so an ill-typed field is refused by server:
		// the decoder alone names the field, never the entry it sits in.
		var e mcpEntry
		if err := json.Unmarshal(file.Servers[name], &e); err != nil {
			return nil, refuse(name, "", "%v", err)
		}
		s, err := convertMCPEntry(name, e)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

// convertMCPEntry turns one JSON entry into a definition, filling pi's
// defaults: enabled unless stated, and a 60 second request timeout.
func convertMCPEntry(name string, e mcpEntry) (MCPServer, error) {
	s := MCPServer{
		Name:        name,
		Enabled:     e.Enabled == nil || *e.Enabled,
		Command:     e.Command,
		Args:        e.Args,
		Env:         e.Env,
		Cwd:         e.Cwd,
		URL:         e.URL,
		Headers:     e.Headers,
		Timeout:     mcpTimeout,
		Description: e.Description,
	}
	if e.Timeout != nil {
		if *e.Timeout < 0 {
			return MCPServer{}, refuse(name, "timeout", "%v is negative", *e.Timeout)
		}
		s.Timeout = time.Duration(*e.Timeout * float64(time.Second))
	}
	if s.Command == "" && s.URL == "" {
		// pi skips an entry with neither a command nor a url. sin carries it
		// anyway, disabled and nameless on the wire, so the listing can say
		// why it will never connect.
		s.Enabled = false
	}
	return s, nil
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

// resolveMCPValues interpolates every env and header value. A whole-value
// !command runs through sh -lc and its output is the value. A ${VAR} takes the
// environment's value. The result is for the connect only: it is never logged
// or listed, and a refusal names the server and the key, never the value.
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
// value, which is pi's rule, so a leading ! is the only form that runs.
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

// findMCPServer returns one named server and whether pi defines it.
func findMCPServer(servers []MCPServer, name string) (MCPServer, bool) {
	for _, s := range servers {
		if s.Name == name {
			return s, true
		}
	}
	return MCPServer{}, false
}
