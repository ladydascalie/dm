package sin

// The oauth block of one MCP server: the shape it reads, every rule a value
// passes, and the listing that prints its sources. A block with no oauth key
// must leave the definition it was before.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// TestMCPOAuthBlockParses proves a full oauth block reads every field.
func TestMCPOAuthBlockParses(t *testing.T) {
	src := `{
  "mcpServers": {
    "stripe": {
      "url": "https://mcp.stripe.com/mcp",
      "oauth": {
        "clientId": "ci_abc",
        "clientSecret": "!op read op://b/stripe/secret",
        "callbackPort": 4321,
        "callbackUrl": "http://127.0.0.1:4321/callback",
        "scope": "mcp.read mcp.write",
        "clientName": "sin-dev",
        "clientRegistration": "dcr",
        "authServerMetadataUrl": "https://auth.example.test/.well-known/oauth-authorization-server"
      }
    }
  }
}`
	servers, err := parseMCPFile(src)
	if err != nil {
		t.Fatal(err)
	}
	s, ok := findMCPServer(servers, "stripe")
	if !ok {
		t.Fatal("stripe is missing")
	}
	if s.OAuth == nil {
		t.Fatal("oauth = nil, want the block")
	}
	want := &MCPOAuth{
		ClientID:              "ci_abc",
		ClientSecret:          "!op read op://b/stripe/secret",
		CallbackPort:          4321,
		CallbackURL:           "http://127.0.0.1:4321/callback",
		Scope:                 "mcp.read mcp.write",
		ClientName:            "sin-dev",
		ClientRegistration:    "dcr",
		AuthServerMetadataURL: "https://auth.example.test/.well-known/oauth-authorization-server",
	}
	if !reflect.DeepEqual(s.OAuth, want) {
		t.Errorf("oauth = %+v, want %+v", *s.OAuth, *want)
	}
}

// TestMCPOAuthDefaults proves a block that names no registration and no client
// name reads the defaults without writing them into the definition.
func TestMCPOAuthDefaults(t *testing.T) {
	servers, err := parseMCPFile(`{"mcpServers": {"a": {"url": "https://e.test/mcp", "oauth": {"callbackPort": 8080}}}}`)
	if err != nil {
		t.Fatal(err)
	}
	o := servers[0].OAuth
	if o == nil {
		t.Fatal("oauth = nil, want the block")
	}
	if got := o.registrationMode(); got != "auto" {
		t.Errorf("registration = %q, want auto", got)
	}
	if got := o.clientNameValue(); got != "sin" {
		t.Errorf("client name = %q, want sin", got)
	}
	if o.ClientRegistration != "" || o.ClientName != "" {
		t.Errorf("a default was written into the definition: %+v", *o)
	}
	if o.CallbackURL != "" || o.Scope != "" || o.ClientID != "" {
		t.Errorf("an absent field is not empty: %+v", *o)
	}
}

// TestMCPOAuthRefusals proves every rule a block can break is refused with the
// server named and the message carrying the rule.
func TestMCPOAuthRefusals(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			"unknown key in oauth",
			`{"mcpServers": {"a": {"url": "https://e.test", "oauth": {"tokenUrl": "https://e.test/t"}}}}`,
			`oauth: unknown key "tokenUrl"`,
		},
		{
			"oauth on a stdio server",
			`{"mcpServers": {"a": {"command": "npx", "oauth": {"scope": "read"}}}}`,
			"oauth is HTTP only",
		},
		{
			"oauth beside an Authorization header",
			`{"mcpServers": {"a": {"url": "https://e.test", "headers": {"Authorization": "Bearer x"}, "oauth": {"scope": "read"}}}}`,
			"one credential from two sources",
		},
		{
			"oauth beside a lowercase authorization header",
			`{"mcpServers": {"a": {"url": "https://e.test", "headers": {"authorization": "Bearer x"}, "oauth": {"scope": "read"}}}}`,
			"one credential from two sources",
		},
		{
			"callbackUrl and callbackPort disagree",
			`{"mcpServers": {"a": {"url": "https://e.test", "oauth": {"callbackUrl": "http://127.0.0.1:4321/callback", "callbackPort": 5000}}}}`,
			"must match",
		},
		{
			"clientRegistration cimd",
			`{"mcpServers": {"a": {"url": "https://e.test", "oauth": {"clientRegistration": "cimd"}}}}`,
			"sin publishes no Client ID Metadata Document",
		},
		{
			"clientRegistration named the message names a clientId too",
			`{"mcpServers": {"a": {"url": "https://e.test", "oauth": {"clientRegistration": "cimd"}}}}`,
			"a document URL works as a plain clientId",
		},
		{
			"clientRegistration unknown",
			`{"mcpServers": {"a": {"url": "https://e.test", "oauth": {"clientRegistration": "manual"}}}}`,
			`wants "auto" or "dcr"`,
		},
		{
			"metadata URL not https",
			`{"mcpServers": {"a": {"url": "https://e.test", "oauth": {"authServerMetadataUrl": "http://auth.example.test/.well-known/oauth-authorization-server"}}}}`,
			"authServerMetadataUrl wants https",
		},
		{
			"metadata URL is not a URL",
			`{"mcpServers": {"a": {"url": "https://e.test", "oauth": {"authServerMetadataUrl": "not a url"}}}}`,
			"is not a URL",
		},
		{
			"callbackUrl on another host",
			`{"mcpServers": {"a": {"url": "https://e.test", "oauth": {"callbackUrl": "http://example.test:4321/callback"}}}}`,
			"is not loopback",
		},
		{
			"callbackUrl is https",
			`{"mcpServers": {"a": {"url": "https://e.test", "oauth": {"callbackUrl": "https://127.0.0.1:4321/callback"}}}}`,
			"callbackUrl wants an http URL on a loopback host",
		},
		{
			"callbackUrl carries a query",
			`{"mcpServers": {"a": {"url": "https://e.test", "oauth": {"callbackUrl": "http://127.0.0.1:4321/callback?x=1"}}}}`,
			"query or a fragment",
		},
		{
			"callbackUrl carries a fragment",
			`{"mcpServers": {"a": {"url": "https://e.test", "oauth": {"callbackUrl": "http://127.0.0.1:4321/callback#f"}}}}`,
			"query or a fragment",
		},
		{
			"callbackUrl port out of range",
			`{"mcpServers": {"a": {"url": "https://e.test", "oauth": {"callbackUrl": "http://127.0.0.1:70000/callback"}}}}`,
			"callbackUrl port wants a port from 1 to 65535",
		},
		{
			"callbackPort zero",
			`{"mcpServers": {"a": {"url": "https://e.test", "oauth": {"callbackPort": 0}}}}`,
			"callbackPort wants a port from 1 to 65535",
		},
		{
			"callbackPort too large",
			`{"mcpServers": {"a": {"url": "https://e.test", "oauth": {"callbackPort": 65536}}}}`,
			"callbackPort wants a port from 1 to 65535",
		},
		{
			"callbackPort not a number",
			`{"mcpServers": {"a": {"url": "https://e.test", "oauth": {"callbackPort": "soon"}}}}`,
			"callbackPort wants a number",
		},
		{
			"clientName blank",
			`{"mcpServers": {"a": {"url": "https://e.test", "oauth": {"clientName": "  "}}}}`,
			"clientName wants a name",
		},
		{
			"scope not a string",
			`{"mcpServers": {"a": {"url": "https://e.test", "oauth": {"scope": 3}}}}`,
			"oauth scope wants a string",
		},
		{
			"oauth not an object",
			`{"mcpServers": {"a": {"url": "https://e.test", "oauth": []}}}`,
			`expected "{"`,
		},
		{
			"oauth key twice",
			`{"mcpServers": {"a": {"url": "https://e.test", "oauth": {"scope": "a", "scope": "b"}}}}`,
			"set twice",
		},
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
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("refusal %q does not name %q", err, tc.want)
			}
			if !strings.Contains(err.Error(), `server "a"`) {
				t.Errorf("refusal %q does not name the server", err)
			}
		})
	}
}

// TestMCPOAuthLoopbackAccepted proves the two plain http doors: a metadata
// document and a callback URL on each of the three loopback hosts, with
// callbackUrl and callbackPort agreeing on one port.
func TestMCPOAuthLoopbackAccepted(t *testing.T) {
	for _, host := range []string{"localhost", "127.0.0.1", "[::1]"} {
		t.Run(host, func(t *testing.T) {
			src := `{"mcpServers": {"a": {"url": "https://e.test/mcp", "oauth": {
				"callbackUrl": "http://` + host + `:4321/callback",
				"callbackPort": 4321,
				"authServerMetadataUrl": "http://` + host + `:8080/.well-known/oauth-authorization-server"
			}}}}`
			if _, err := parseMCPFile(src); err != nil {
				t.Fatalf("%s refused: %v", host, err)
			}
		})
	}
}

// TestMCPOAuthSecretResolves proves a clientSecret resolves the way an env or
// header value does, and that the definition it came from keeps its source.
func TestMCPOAuthSecretResolves(t *testing.T) {
	t.Setenv("SIN_MCP_TEST_CLIENT_SECRET", "cl_secret")
	servers, err := parseMCPFile(`{"mcpServers": {"a": {"url": "https://e.test/mcp", "oauth": {
		"clientId": "ci_1",
		"clientSecret": "${SIN_MCP_TEST_CLIENT_SECRET}"
	}}}}`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := resolveMCPValues(context.Background(), servers[0], nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.OAuth.ClientSecret != "cl_secret" {
		t.Errorf("secret = %q, want the variable's value", got.OAuth.ClientSecret)
	}
	if servers[0].OAuth.ClientSecret != "${SIN_MCP_TEST_CLIENT_SECRET}" {
		t.Errorf("resolution wrote back to the definition: %q", servers[0].OAuth.ClientSecret)
	}
	if got.OAuth == servers[0].OAuth {
		t.Error("the resolved block is the definition's own pointer")
	}

	// A failed command reports its exit and nothing it printed.
	bad, err := parseMCPFile(`{"mcpServers": {"a": {"url": "https://e.test/mcp", "oauth": {
		"clientSecret": "!echo leak; exit 3"
	}}}}`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = resolveMCPValues(context.Background(), bad[0], func(string) (string, bool) { return "", false })
	if err == nil {
		t.Fatal("resolve = nil, want a refusal")
	}
	if strings.Contains(err.Error(), "leak") {
		t.Errorf("the refusal carries the command's output: %q", err)
	}
	if !strings.Contains(err.Error(), "oauth clientSecret") {
		t.Errorf("the refusal does not name the key: %q", err)
	}
}

// TestMCPOAuthReportRedactsSecret proves the listing prints the oauth block as
// sources: the client is dynamic or an id, the callback is the URL or the port,
// and a !command secret is the redaction marker. No resolved secret reaches it.
func TestMCPOAuthReportRedactsSecret(t *testing.T) {
	src := `{
  "mcpServers": {
    "stripe": {
      "url": "https://mcp.stripe.com/mcp",
      "oauth": {
        "clientId": "ci_abc",
        "clientSecret": "!op read op://b/stripe/secret",
        "callbackUrl": "http://127.0.0.1:4321/callback",
        "scope": "mcp.read",
        "clientRegistration": "auto",
        "authServerMetadataUrl": "https://auth.example.test/meta"
      }
    },
    "sentry": {
      "url": "https://mcp.sentry.dev/mcp",
      "oauth": {"callbackPort": 9000}
    }
  }
}`
	servers, err := parseMCPFile(src)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	writeMCP(&buf, MCPConfig{File: "sin-mcp.json", Servers: servers})
	out := buf.String()

	for _, secret := range []string{"op://b/stripe", "op read"} {
		if strings.Contains(out, secret) {
			t.Errorf("listing carries the secret source %q:\n%s", secret, out)
		}
	}
	for _, want := range []string{
		"oauth    client ci_abc",
		"secret   [clientSecret redacted]",
		"callback http://127.0.0.1:4321/callback",
		"scope    mcp.read",
		"register auto",
		"metadata https://auth.example.test/meta",
		"oauth    client dynamic",
		"callback port 9000",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("listing omits %q:\n%s", want, out)
		}
	}
	// A server with no callback prints no callback row, and one with no
	// metadata override prints no metadata row.
	if strings.Count(out, "metadata ") != 1 {
		t.Errorf("listing prints a metadata row for a server with no override:\n%s", out)
	}
	if strings.Count(out, "secret   ") != 1 {
		t.Errorf("listing prints a secret row for a server with no secret:\n%s", out)
	}
	if strings.Contains(out, "ci_") && strings.Count(out, "client ci_abc") != 1 {
		t.Errorf("listing prints the client id more than once:\n%s", out)
	}
}

// TestMCPOAuthAbsentIsUnchanged proves a server with no oauth key reads the
// definition it read before: no block, the same JSON encoding, and no oauth row
// in the listing.
func TestMCPOAuthAbsentIsUnchanged(t *testing.T) {
	before := `{"mcpServers": {"a": {"url": "https://e.test/mcp", "headers": {"X-Tool": "1"}}}}`
	servers, err := parseMCPFile(before)
	if err != nil {
		t.Fatal(err)
	}
	s := servers[0]
	if s.OAuth != nil {
		t.Errorf("oauth = %+v, want nil", *s.OAuth)
	}
	// The definition is exactly what the file said, field for field: no oauth
	// block and no other field moved.
	want := MCPServer{
		Name:     "a",
		Enabled:  true,
		URL:      "https://e.test/mcp",
		Headers:  map[string]string{"X-Tool": "1"},
		Timeout:  defaultMCPTimeout,
		Exposure: defaultExposure,
	}
	if !reflect.DeepEqual(s, want) {
		t.Errorf("server = %+v, want %+v", s, want)
	}
	encoded, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), `"OAuth":{`) {
		t.Errorf("a server with no oauth block carries one: %s", encoded)
	}

	var buf bytes.Buffer
	writeMCP(&buf, MCPConfig{File: "sin-mcp.json", Servers: servers})
	out := buf.String()
	for _, row := range []string{"oauth ", "secret ", "callback ", "register ", "scope ", "metadata "} {
		if strings.Contains(out, row) {
			t.Errorf("listing prints a %q row for a server with no oauth block:\n%s", row, out)
		}
	}
	if !strings.Contains(out, "header   X-Tool: 1") {
		t.Errorf("listing lost the server's header:\n%s", out)
	}
}
