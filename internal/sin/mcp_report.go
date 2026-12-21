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
		writeMCPOAuthState(w, s)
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

// writeMCPOAuthState prints where the server's sign-in stands, read from the
// store: signed in with a rounded time left, expired with the login remedy, or
// signed out with the same remedy. A store that does not parse says so and names
// its path, so a damaged file is never reported as a plain sign-out. Never a
// token, and never an expiry timestamp that could be mistaken for one.
func writeMCPOAuthState(w io.Writer, s MCPServer) {
	if _, err := loadMCPAuth(); err != nil {
		fmt.Fprintf(w, "  %-8s %s\n", "auth", "store unreadable: run "+mcpOAuthLoginRemedy(s.Name)+" ("+MCPAuthPath()+")")
		return
	}
	if mcpAuthSignedOut(s) {
		fmt.Fprintf(w, "  %-8s %s\n", "auth", "signed out: run "+mcpOAuthLoginRemedy(s.Name))
		return
	}
	e, _ := mcpAuthEntryFor(s)
	// The row asks whether the token is good right now, not whether it is worth
	// sending: the 60s refresh skew is the transport's rule, and a token with
	// 30s left is signed in until it is not.
	// The expiry is stored in whole Unix seconds, so the fraction a Save lost is
	// added back: without it a token saved for two hours reads 1h.
	left := time.Until(time.Unix(e.ExpiresAt, 0)) + time.Second
	if e.AccessToken != "" && (e.ExpiresAt == 0 || left > 0) {
		if e.ExpiresAt == 0 {
			fmt.Fprintf(w, "  %-8s %s\n", "auth", "signed in")
			return
		}
		fmt.Fprintf(w, "  %-8s %s\n", "auth", "signed in, expires in "+mcpOAuthLeftRounded(left))
		return
	}
	fmt.Fprintf(w, "  %-8s %s\n", "auth", "expired: run "+mcpOAuthLoginRemedy(s.Name))
}

// mcpOAuthLeftRounded is the time a token has left, in the largest unit that
// reads plainly, rounded down so it never claims more time than there is. A
// rounded number cannot be mistaken for a timestamp, which is the point.
func mcpOAuthLeftRounded(left time.Duration) string {
	if left <= 0 {
		return "0m"
	}
	for _, u := range []struct {
		unit time.Duration
		name string
	}{{time.Hour, "h"}, {time.Minute, "m"}, {time.Second, "s"}} {
		if left >= u.unit {
			return fmt.Sprintf("%d%s", left/u.unit, u.name)
		}
	}
	return "0m"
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
