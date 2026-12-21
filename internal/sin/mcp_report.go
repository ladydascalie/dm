package sin

// The MCP listing: the definition sin holds and where each server would
// connect. It reads one file and never connects, so it needs no model and no
// key. No interpolated value appears: a !command is redacted and a ${VAR}
// prints as the variable's name, never its value.

import (
	"fmt"
	"io"
	"strings"
	"time"

	"dm/internal/redact"
)

// ReportMCP writes the MCP listing and returns a refused file's error. A
// missing sin-mcp.json is no MCP, so the ordinary machine prints a listing
// with a
// server count of zero and exits zero.
func ReportMCP(w io.Writer) error {
	m, err := LoadMCP()
	if err != nil {
		return err
	}
	writeMCP(w, m)
	return nil
}

// writeMCP prints the file and every server it defines.
func writeMCP(w io.Writer, m MCPConfig) {
	if fileExists(m.File) {
		fmt.Fprintf(w, "%-8s %s (%d servers)\n", "mcp", m.File, len(m.Servers))
	} else {
		fmt.Fprintf(w, "%-8s %s (absent: no MCP)\n", "mcp", m.File)
	}
	for _, s := range m.Servers {
		writeMCPServer(w, s)
	}
}

// writeMCPServer prints one definition: its state, its endpoint and its
// declared tools. Every value that could carry a secret is printed as its
// source, never as the resolved value.
func writeMCPServer(w io.Writer, s MCPServer) {
	fmt.Fprintf(w, "\n%-16s %-5s %s\n", s.Name, s.Transport(), mcpState(s))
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
	if s.Timeout != defaultMCPTimeout {
		fmt.Fprintf(w, "  %-8s %s\n", "timeout", mcpTimeoutString(s.Timeout))
	}
	for _, k := range sortedMCPKeys(s.Env) {
		fmt.Fprintf(w, "  %-8s %s=%s\n", "env", k, listedMCPValue(k, s.Env[k]))
	}
	for _, k := range sortedMCPKeys(s.Headers) {
		fmt.Fprintf(w, "  %-8s %s: %s\n", "header", k, listedMCPValue(k, s.Headers[k]))
	}
	if s.OAuth != nil {
		writeMCPOAuth(w, s.OAuth)
	}
	if s.Description != "" {
		fmt.Fprintf(w, "  %-8s %s\n", "about", s.Description)
	}
	fmt.Fprintf(w, "  %-8s %s\n", "exposure", s.Exposure)
	for _, e := range s.Overrides {
		fmt.Fprintf(w, "  %-8s %s %s\n", "override", e.Pattern, e.Exposure)
	}
}

// writeMCPOAuth prints an oauth block as sources, never as values. The client
// is dynamic or a pre-registered id, the callback is the URL or the port it
// binds, and the secret prints the way a !command env or header value does.
func writeMCPOAuth(w io.Writer, o *MCPOAuth) {
	client := "dynamic"
	if o.ClientID != "" {
		client = o.ClientID
	}
	fmt.Fprintf(w, "  %-8s %s\n", "oauth", "client "+client)
	if o.ClientSecret != "" {
		fmt.Fprintf(w, "  %-8s %s\n", "secret", listedMCPValue("clientSecret", o.ClientSecret))
	}
	if callback := o.oauthCallback(); callback != "" {
		fmt.Fprintf(w, "  %-8s %s\n", "callback", callback)
	}
	if o.Scope != "" {
		fmt.Fprintf(w, "  %-8s %s\n", "scope", o.Scope)
	}
	fmt.Fprintf(w, "  %-8s %s\n", "register", o.registrationMode())
	if o.AuthServerMetadataURL != "" {
		fmt.Fprintf(w, "  %-8s %s\n", "metadata", o.AuthServerMetadataURL)
	}
}

// mcpState says whether sin connects to this server.
func mcpState(s MCPServer) string {
	if s.Enabled {
		return "enabled"
	}
	return "disabled"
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

// mcpTimeoutString renders a timeout without the trailing zero a Duration
// prints for whole seconds, so a listing reads 60s rather than 1m0s.
func mcpTimeoutString(d time.Duration) string {
	if d%time.Second == 0 {
		return fmt.Sprintf("%ds", int64(d/time.Second))
	}
	return d.String()
}
