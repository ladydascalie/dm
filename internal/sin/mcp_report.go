package sin

// The MCP listing: what pi defines, what sin selects, and where each server
// would connect. It reads two files and never connects, so it needs no model
// and no key. No interpolated value appears: a !command is redacted and a
// ${VAR} prints as the variable's name, never its value.

import (
	"fmt"
	"io"
	"strings"
	"time"

	"dm/internal/redact"
)

// ReportMCP writes the MCP listing and returns a refused file's error. A
// missing mcp.json is no servers and a missing mcp.kdl is no MCP, so the
// ordinary machine prints a listing with nothing selected and exits zero.
func ReportMCP(w io.Writer) error {
	m, err := LoadMCP()
	if err != nil {
		return err
	}
	writeMCP(w, m)
	return nil
}

// writeMCP prints both files and every server they name. The selection is the
// per-server state, so a server sin does not connect to is still listed.
func writeMCP(w io.Writer, m MCPConfig) {
	fmt.Fprintf(w, "%-8s %s (%d servers)\n", "mcp", m.File, len(m.Servers))
	if fileExists(m.Selection) {
		fmt.Fprintf(w, "%-8s %s (%d selected)\n", "select", m.Selection, len(m.Selected))
	} else {
		fmt.Fprintf(w, "%-8s %s (absent: no MCP)\n", "select", m.Selection)
	}
	for _, s := range m.Servers {
		writeMCPServer(w, s, m.Selected)
	}
}

// writeMCPServer prints one definition: its state, its endpoint and its
// selected tools. Every value that could carry a secret is printed as its
// source, never as the resolved value.
func writeMCPServer(w io.Writer, s MCPServer, selected []MCPSelect) {
	fmt.Fprintf(w, "\n%-16s %-5s %s\n", s.Name, s.Transport(), mcpState(s, selected))
	if s.Command != "" {
		fmt.Fprintf(w, "  %-8s %s\n", "command", strings.Join(append([]string{s.Command}, s.Args...), " "))
	}
	if s.URL != "" {
		fmt.Fprintf(w, "  %-8s %s\n", "url", s.URL)
	}
	if s.Cwd != "" {
		fmt.Fprintf(w, "  %-8s %s\n", "cwd", s.Cwd)
	}
	// Only a moved timeout is worth a row: the default is the silence.
	if s.Timeout != mcpTimeout {
		fmt.Fprintf(w, "  %-8s %s\n", "timeout", mcpTimeoutString(s.Timeout))
	}
	for _, k := range sortedMCPKeys(s.Env) {
		fmt.Fprintf(w, "  %-8s %s=%s\n", "env", k, listedMCPValue(k, s.Env[k]))
	}
	for _, k := range sortedMCPKeys(s.Headers) {
		fmt.Fprintf(w, "  %-8s %s: %s\n", "header", k, listedMCPValue(k, s.Headers[k]))
	}
	if s.Description != "" {
		fmt.Fprintf(w, "  %-8s %s\n", "about", s.Description)
	}
	if pick, ok := findMCPSelect(selected, s.Name); ok {
		fmt.Fprintf(w, "  %-8s %s\n", "tools", listedMCPTools(pick.Tools))
	}
}

// mcpState says whether sin connects to this server and why not.
func mcpState(s MCPServer, selected []MCPSelect) string {
	_, picked := findMCPSelect(selected, s.Name)
	switch {
	case s.Transport() == "":
		return "no command or url"
	case !s.Enabled && picked:
		return "selected, disabled"
	case !s.Enabled:
		return "disabled"
	case picked:
		return "selected"
	}
	return "not selected"
}

// listedMCPValue prints one env or header value. A !command is a secret's
// source, so it prints as the key's redaction marker. A ${VAR} prints as
// written: the name is not the secret.
func listedMCPValue(key, value string) string {
	if strings.HasPrefix(strings.TrimSpace(value), "!") {
		return redact.Marker(key)
	}
	return value
}

// listedMCPTools names the selected tools, or every tool the server lists.
func listedMCPTools(tools []string) string {
	if len(tools) == 0 {
		return "all"
	}
	return strings.Join(tools, ", ")
}

// findMCPSelect returns one server's selection.
func findMCPSelect(selected []MCPSelect, name string) (MCPSelect, bool) {
	for _, p := range selected {
		if p.Server == name {
			return p, true
		}
	}
	return MCPSelect{}, false
}

// mcpTimeoutString renders a timeout without the trailing zero a Duration
// prints for whole seconds, so a listing reads 60s rather than 1m0s.
func mcpTimeoutString(d time.Duration) string {
	if d%time.Second == 0 {
		return fmt.Sprintf("%ds", int64(d/time.Second))
	}
	return d.String()
}
