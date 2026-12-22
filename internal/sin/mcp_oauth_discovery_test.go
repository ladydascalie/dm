package sin

// The discovery half of sin's MCP OAuth: the 401 challenge, the protected
// resource metadata, the authorization server metadata and every rule that
// holds them. Each test stands up its own httptest servers, so the well-known
// paths, the fallbacks and the refusals are proved against real HTTP.

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

// mcpOAuthFake is one httptest server with a route table. A route answers with
// a body and a status; anything unlisted is 404.
type mcpOAuthFake struct {
	srv    *httptest.Server
	routes map[string]mcpOAuthRoute
	hits   map[string]int
}

// mcpOAuthRoute is one path's reply.
type mcpOAuthRoute struct {
	status int
	body   string
}

// newMCPOAuthFake starts a server and closes it with the test.
func newMCPOAuthFake(t *testing.T, routes map[string]mcpOAuthRoute) *mcpOAuthFake {
	t.Helper()
	f := &mcpOAuthFake{routes: routes, hits: map[string]int{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits[r.URL.Path]++
		route, ok := f.routes[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if route.status != 0 {
			w.WriteHeader(route.status)
		}
		_, _ = w.Write([]byte(route.body))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// url is the server's base URL.
func (f *mcpOAuthFake) url() string { return f.srv.URL }

// mcpOAuthServer builds one HTTP server definition for a test.
func mcpOAuthServer(name, url string, oauth *MCPOAuth) MCPServer {
	return MCPServer{Name: name, Enabled: true, URL: url, OAuth: oauth}
}

// asDocument is an authorization server metadata document.
func asDocument(issuer, authEndpoint, tokenEndpoint string) string {
	return fmt.Sprintf(`{
  "issuer": %q,
  "authorization_endpoint": %q,
  "token_endpoint": %q,
  "registration_endpoint": %q,
  "scopes_supported": ["mcp.read", "mcp.write"],
  "response_types_supported": ["code"],
  "grant_types_supported": ["authorization_code", "refresh_token"],
  "code_challenge_methods_supported": ["S256"],
  "token_endpoint_auth_methods_supported": ["none"]
}`, issuer, authEndpoint, tokenEndpoint, issuer+"/oauth/register")
}

// TestMCPOAuthChallenge proves the WWW-Authenticate reader: a Bearer or DPoP
// challenge with quoted and bare values, and nothing from another scheme.
func TestMCPOAuthChallenge(t *testing.T) {
	cases := []struct {
		name   string
		header string
		want   mcpOAuthChallenge
	}{
		{
			"quoted values",
			`Bearer realm="OAuth", resource_metadata="https://mcp.sentry.dev/.well-known/oauth-protected-resource/mcp"`,
			mcpOAuthChallenge{ResourceMetadataURL: "https://mcp.sentry.dev/.well-known/oauth-protected-resource/mcp"},
		},
		{
			"bare values",
			`Bearer resource_metadata=https://e.test/.well-known/oauth-protected-resource, scope=mcp.read`,
			mcpOAuthChallenge{ResourceMetadataURL: "https://e.test/.well-known/oauth-protected-resource", Scope: "mcp.read"},
		},
		{
			"dpop",
			`DPoP resource_metadata="https://e.test/prm", scope="mcp"`,
			mcpOAuthChallenge{ResourceMetadataURL: "https://e.test/prm", Scope: "mcp"},
		},
		{
			"error and description",
			`Bearer error="invalid_token", error_description="The token expired"`,
			mcpOAuthChallenge{Error: "invalid_token", ErrorDescription: "The token expired"},
		},
		{
			"a quoted value keeps its comma",
			`Bearer scope="a b", error="invalid_token"`,
			mcpOAuthChallenge{Scope: "a b", Error: "invalid_token"},
		},
		{
			"an empty value names nothing",
			`Bearer scope="", resource_metadata="https://e.test/prm"`,
			mcpOAuthChallenge{ResourceMetadataURL: "https://e.test/prm"},
		},
		{
			"another scheme yields nothing",
			`Basic realm="mcp", resource_metadata="https://e.test/prm"`,
			mcpOAuthChallenge{},
		},
		{
			"negotiate yields nothing",
			`Negotiate resource_metadata="https://e.test/prm"`,
			mcpOAuthChallenge{},
		},
		{
			"empty",
			``,
			mcpOAuthChallenge{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseMCPOAuthChallenge(tc.header); got != tc.want {
				t.Errorf("challenge = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestMCPOAuthDiscoveryRoot proves a server with no path reads the root
// well-known document and resolves its authorization server.
func TestMCPOAuthDiscoveryRoot(t *testing.T) {
	server := newMCPOAuthFake(t, nil)
	server.routes = map[string]mcpOAuthRoute{
		"/.well-known/oauth-protected-resource": {body: fmt.Sprintf(`{
			"resource": %q,
			"authorization_servers": [%q],
			"scopes_supported": ["prm.scope"]
		}`, server.url(), server.url())},
		"/.well-known/oauth-authorization-server": {body: asDocument(
			server.url(), server.url()+"/oauth/authorize", server.url()+"/oauth/token")},
	}

	s := mcpOAuthServer("demo", server.url(), &MCPOAuth{})
	got, err := discoverMCPOAuth(context.Background(), s, mcpOAuthChallenge{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Resource != server.url() {
		t.Errorf("resource = %q, want %q", got.Resource, server.url())
	}
	if want := server.url() + "/.well-known/oauth-protected-resource"; got.ResourceMetadataURL != want {
		t.Errorf("resource metadata URL = %q, want %q", got.ResourceMetadataURL, want)
	}
	if got.Issuer != server.url() {
		t.Errorf("issuer = %q, want %q", got.Issuer, server.url())
	}
	if want := server.url() + "/oauth/authorize"; got.AuthorizationEndpoint != want {
		t.Errorf("authorization endpoint = %q, want %q", got.AuthorizationEndpoint, want)
	}
	if want := server.url() + "/oauth/token"; got.TokenEndpoint != want {
		t.Errorf("token endpoint = %q, want %q", got.TokenEndpoint, want)
	}
	if want := server.url() + "/oauth/register"; got.RegistrationEndpoint != want {
		t.Errorf("registration endpoint = %q, want %q", got.RegistrationEndpoint, want)
	}
	if !mcpOAuthHas(got.CodeChallengeMethods, "S256") {
		t.Errorf("code challenge methods = %v, want S256", got.CodeChallengeMethods)
	}
	if !mcpOAuthHas(got.GrantTypes, "refresh_token") {
		t.Errorf("grant types = %v, want refresh_token", got.GrantTypes)
	}
	if !mcpOAuthHas(got.TokenEndpointAuthMethods, "none") {
		t.Errorf("auth methods = %v, want none", got.TokenEndpointAuthMethods)
	}
	// The resource document's scope list wins: a scope is about the resource.
	if len(got.ScopesSupported) != 1 || got.ScopesSupported[0] != "prm.scope" {
		t.Errorf("scopes = %v, want the resource document's own", got.ScopesSupported)
	}
}

// TestMCPOAuthDiscoveryPathSuffix proves a server with a path reads the
// path-suffixed well-known document first.
func TestMCPOAuthDiscoveryPathSuffix(t *testing.T) {
	server := newMCPOAuthFake(t, nil)
	server.routes = map[string]mcpOAuthRoute{
		"/.well-known/oauth-protected-resource/mcp": {body: fmt.Sprintf(`{
			"resource": %q,
			"authorization_servers": [%q]
		}`, server.url()+"/mcp", server.url())},
		"/.well-known/oauth-authorization-server": {body: asDocument(
			server.url(), server.url()+"/oauth/authorize", server.url()+"/oauth/token")},
	}
	got, err := discoverMCPOAuth(context.Background(), mcpOAuthServer("demo", server.url()+"/mcp", &MCPOAuth{}), mcpOAuthChallenge{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Resource != server.url()+"/mcp" {
		t.Errorf("resource = %q, want the path-suffixed one", got.Resource)
	}
	if want := server.url() + "/.well-known/oauth-protected-resource/mcp"; got.ResourceMetadataURL != want {
		t.Errorf("resource metadata URL = %q, want %q", got.ResourceMetadataURL, want)
	}
	if server.hits["/.well-known/oauth-protected-resource"] != 0 {
		t.Errorf("the root well-known was tried after the path-suffixed one answered")
	}
}

// TestMCPOAuthDiscoveryFallback proves a 404 on the path-suffixed well-known
// falls back to the root one.
func TestMCPOAuthDiscoveryFallback(t *testing.T) {
	server := newMCPOAuthFake(t, nil)
	server.routes = map[string]mcpOAuthRoute{
		"/.well-known/oauth-protected-resource/mcp": {status: http.StatusNotFound, body: "Not Found"},
		"/.well-known/oauth-protected-resource": {body: fmt.Sprintf(`{
			"resource": %q,
			"authorization_servers": [%q]
		}`, server.url(), server.url())},
		"/.well-known/oauth-authorization-server": {body: asDocument(
			server.url(), server.url()+"/oauth/authorize", server.url()+"/oauth/token")},
	}
	got, err := discoverMCPOAuth(context.Background(), mcpOAuthServer("demo", server.url()+"/mcp", &MCPOAuth{}), mcpOAuthChallenge{})
	if err != nil {
		t.Fatal(err)
	}
	if want := server.url() + "/.well-known/oauth-protected-resource"; got.ResourceMetadataURL != want {
		t.Errorf("resource metadata URL = %q, want the root fallback %q", got.ResourceMetadataURL, want)
	}
	if resource, want := got.Resource, server.url(); resource != want {
		t.Errorf("resource = %q, want %q", resource, want)
	}
	if server.hits["/.well-known/oauth-protected-resource/mcp"] != 1 {
		t.Errorf("the path-suffixed well-known was tried %d times, want 1", server.hits["/.well-known/oauth-protected-resource/mcp"])
	}
}

// TestMCPOAuthDiscoveryNoDocument proves a server with no resource metadata is
// its own resource and its origin is the authorization server.
func TestMCPOAuthDiscoveryNoDocument(t *testing.T) {
	server := newMCPOAuthFake(t, nil)
	server.routes = map[string]mcpOAuthRoute{
		"/.well-known/oauth-authorization-server": {body: asDocument(
			server.url(), server.url()+"/oauth/authorize", server.url()+"/oauth/token")},
	}
	got, err := discoverMCPOAuth(context.Background(), mcpOAuthServer("demo", server.url()+"/mcp", &MCPOAuth{}), mcpOAuthChallenge{})
	if err != nil {
		t.Fatal(err)
	}
	if got.ResourceMetadataURL != "" {
		t.Errorf("resource metadata URL = %q, want empty: no document answered", got.ResourceMetadataURL)
	}
	if got.Resource != server.url()+"/mcp" {
		t.Errorf("resource = %q, want the server's own URL", got.Resource)
	}
	if got.AuthorizationEndpoint == "" || got.TokenEndpoint == "" {
		t.Errorf("endpoints = %+v, want both", got)
	}
}

// TestMCPOAuthDiscoveryFrom401 proves a 401 naming resource_metadata reads that
// URL instead of the well-known guesses.
func TestMCPOAuthDiscoveryFrom401(t *testing.T) {
	server := newMCPOAuthFake(t, nil)
	server.routes = map[string]mcpOAuthRoute{
		"/custom-prm": {body: fmt.Sprintf(`{
			"resource": %q,
			"authorization_servers": [%q]
		}`, server.url()+"/mcp", server.url())},
		"/.well-known/oauth-authorization-server": {body: asDocument(
			server.url(), server.url()+"/oauth/authorize", server.url()+"/oauth/token")},
	}
	challenge := mcpOAuthChallenge{ResourceMetadataURL: server.url() + "/custom-prm"}
	got, err := discoverMCPOAuth(context.Background(), mcpOAuthServer("demo", server.url()+"/mcp", &MCPOAuth{}), challenge)
	if err != nil {
		t.Fatal(err)
	}
	if got.ResourceMetadataURL != server.url()+"/custom-prm" {
		t.Errorf("resource metadata URL = %q, want the URL the 401 named", got.ResourceMetadataURL)
	}
	if server.hits["/.well-known/oauth-protected-resource/mcp"] != 0 || server.hits["/.well-known/oauth-protected-resource"] != 0 {
		t.Errorf("the well-known guesses were tried after the 401 named a URL: %v", server.hits)
	}
}

// TestMCPOAuthDiscoveryIssuerMismatch proves metadata whose issuer does not
// match the authorization server is refused, and the refusal names both.
func TestMCPOAuthDiscoveryIssuerMismatch(t *testing.T) {
	server := newMCPOAuthFake(t, nil)
	server.routes = map[string]mcpOAuthRoute{
		"/.well-known/oauth-protected-resource": {body: fmt.Sprintf(`{
			"resource": %q,
			"authorization_servers": [%q]
		}`, server.url(), server.url())},
		"/.well-known/oauth-authorization-server": {body: asDocument(
			"https://another.example", server.url()+"/oauth/authorize", server.url()+"/oauth/token")},
	}
	_, err := discoverMCPOAuth(context.Background(), mcpOAuthServer("demo", server.url(), &MCPOAuth{}), mcpOAuthChallenge{})
	if err == nil {
		t.Fatal("discovery = nil, want an issuer mismatch refusal")
	}
	if !strings.Contains(err.Error(), "does not match the authorization server") {
		t.Errorf("refusal %q does not name the mismatch", err)
	}
	if !strings.Contains(err.Error(), "https://another.example") {
		t.Errorf("refusal %q does not name the document's issuer", err)
	}
	if !strings.Contains(err.Error(), server.url()) {
		t.Errorf("refusal %q does not name the authorization server", err)
	}
}

// TestMCPOAuthDiscoveryIssuerTrailingSlash proves the issuer comparison ignores
// the trailing slash URL parsing adds to a bare origin.
func TestMCPOAuthDiscoveryIssuerTrailingSlash(t *testing.T) {
	server := newMCPOAuthFake(t, nil)
	server.routes = map[string]mcpOAuthRoute{
		"/.well-known/oauth-protected-resource": {body: fmt.Sprintf(`{
			"resource": %q,
			"authorization_servers": [%q]
		}`, server.url(), server.url())},
		"/.well-known/oauth-authorization-server": {body: asDocument(
			server.url()+"/", server.url()+"/oauth/authorize", server.url()+"/oauth/token")},
	}
	if _, err := discoverMCPOAuth(context.Background(), mcpOAuthServer("demo", server.url(), &MCPOAuth{}), mcpOAuthChallenge{}); err != nil {
		t.Fatalf("a trailing slash on the issuer was refused: %v", err)
	}
}

// TestMCPOAuthDiscoveryResourceOnAnotherOrigin proves a resource document naming
// another origin is refused.
func TestMCPOAuthDiscoveryResourceOnAnotherOrigin(t *testing.T) {
	other := newMCPOAuthFake(t, nil)
	server := newMCPOAuthFake(t, nil)
	server.routes = map[string]mcpOAuthRoute{
		"/.well-known/oauth-protected-resource": {body: fmt.Sprintf(`{
			"resource": %q,
			"authorization_servers": [%q]
		}`, other.url()+"/mcp", server.url())},
	}
	_, err := discoverMCPOAuth(context.Background(), mcpOAuthServer("demo", server.url(), &MCPOAuth{}), mcpOAuthChallenge{})
	if err == nil {
		t.Fatal("discovery = nil, want a resource origin refusal")
	}
	if !strings.Contains(err.Error(), "another origin") {
		t.Errorf("refusal %q does not name the origin rule", err)
	}
}

// TestMCPOAuthDiscoveryResourcePath proves the resource path must cover the
// server's: a resource under a different path is refused, and a resource at the
// root passes.
func TestMCPOAuthDiscoveryResourcePath(t *testing.T) {
	server := newMCPOAuthFake(t, nil)
	server.routes = map[string]mcpOAuthRoute{
		"/.well-known/oauth-protected-resource/mcp": {body: fmt.Sprintf(`{
			"resource": %q,
			"authorization_servers": [%q]
		}`, server.url()+"/other", server.url())},
	}
	_, err := discoverMCPOAuth(context.Background(), mcpOAuthServer("demo", server.url()+"/mcp", &MCPOAuth{}), mcpOAuthChallenge{})
	if err == nil {
		t.Fatal("discovery = nil, want a resource path refusal")
	}
	if !strings.Contains(err.Error(), "does not cover the server path") {
		t.Errorf("refusal %q does not name the path rule", err)
	}

	// A root resource covers every path.
	if err := matchMCPOAuthResource(mustURL(t, server.url()+"/mcp"), server.url()); err != nil {
		t.Errorf("a root resource was refused: %v", err)
	}
	// A resource that is a prefix of another segment does not cover it.
	if err := matchMCPOAuthResource(mustURL(t, server.url()+"/mcpother"), server.url()+"/mcp"); err == nil {
		t.Error("/mcpother was taken to cover /mcp")
	}
}

// TestMCPOAuthDiscoveryNonHTTPSEndpoint proves a document naming an endpoint
// with a scheme sin will not hand to a browser is refused: file, a custom
// scheme, and plain http on a host that is not loopback.
func TestMCPOAuthDiscoveryNonHTTPSEndpoint(t *testing.T) {
	cases := []struct {
		name string
		as   func(base string) string
		want string
	}{
		{
			"a file: authorization endpoint",
			func(base string) string {
				return asDocument(base, "file:///etc/passwd", base+"/oauth/token")
			},
			`uses scheme "file"`,
		},
		{
			"a custom scheme authorization endpoint",
			func(base string) string {
				return asDocument(base, "myapp://authorize", base+"/oauth/token")
			},
			`uses scheme "myapp"`,
		},
		{
			"plain http on a non-loopback host",
			func(base string) string {
				return asDocument(base, "http://auth.example.test/authorize", base+"/oauth/token")
			},
			"must use https unless it is on localhost",
		},
		{
			"a non-https token endpoint",
			func(base string) string {
				return asDocument(base, base+"/oauth/authorize", "ftp://e.test/token")
			},
			`uses scheme "ftp"`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := newMCPOAuthFake(t, nil)
			server.routes = map[string]mcpOAuthRoute{
				"/.well-known/oauth-protected-resource": {body: fmt.Sprintf(`{
					"resource": %q,
					"authorization_servers": [%q]
				}`, server.url(), server.url())},
				"/.well-known/oauth-authorization-server": {body: tc.as(server.url())},
			}
			_, err := discoverMCPOAuth(context.Background(), mcpOAuthServer("demo", server.url(), &MCPOAuth{}), mcpOAuthChallenge{})
			if err == nil {
				t.Fatal("discovery = nil, want a scheme refusal")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("refusal %q does not name %q", err, tc.want)
			}
		})
	}
}

// TestMCPOAuthDiscoveryLoopbackEndpoint proves http on a loopback host is
// accepted, since the test servers themselves are loopback http.
func TestMCPOAuthDiscoveryLoopbackEndpoint(t *testing.T) {
	for _, raw := range []string{
		"http://localhost:8080/authorize",
		"http://127.0.0.1:8080/authorize",
		"http://[::1]:8080/authorize",
		"https://auth.example.test/authorize",
	} {
		if err := checkMCPOAuthEndpoint(raw); err != nil {
			t.Errorf("%s refused: %v", raw, err)
		}
	}
}

// TestMCPOAuthDiscovery5xx proves a 5xx on a well-known URL is an error, not a
// miss: a server that is down is not a server with no document.
func TestMCPOAuthDiscovery5xx(t *testing.T) {
	server := newMCPOAuthFake(t, map[string]mcpOAuthRoute{
		"/.well-known/oauth-protected-resource": {status: http.StatusInternalServerError, body: "boom"},
	})
	_, err := discoverMCPOAuth(context.Background(), mcpOAuthServer("demo", server.url(), &MCPOAuth{}), mcpOAuthChallenge{})
	if err == nil {
		t.Fatal("discovery = nil, want a 5xx refusal")
	}
	if !strings.Contains(err.Error(), "500") {
		t.Errorf("refusal %q does not name the status", err)
	}
}

// TestMCPOAuthDiscoveryNoRegistrationEndpoint proves a metadata document with
// no registration_endpoint resolves: a pre-registered clientId must still work.
func TestMCPOAuthDiscoveryNoRegistrationEndpoint(t *testing.T) {
	server := newMCPOAuthFake(t, nil)
	server.routes = map[string]mcpOAuthRoute{
		"/.well-known/oauth-protected-resource": {body: fmt.Sprintf(`{
			"resource": %q,
			"authorization_servers": [%q]
		}`, server.url(), server.url())},
		"/.well-known/oauth-authorization-server": {body: fmt.Sprintf(`{
			"issuer": %q,
			"authorization_endpoint": %q,
			"token_endpoint": %q,
			"response_types_supported": ["code"]
		}`, server.url(), server.url()+"/oauth/authorize", server.url()+"/oauth/token")},
	}
	got, err := discoverMCPOAuth(context.Background(), mcpOAuthServer("demo", server.url(), &MCPOAuth{ClientID: "ci_1"}), mcpOAuthChallenge{})
	if err != nil {
		t.Fatal(err)
	}
	if got.RegistrationEndpoint != "" {
		t.Errorf("registration endpoint = %q, want empty", got.RegistrationEndpoint)
	}
	if got.AuthorizationEndpoint == "" || got.TokenEndpoint == "" {
		t.Errorf("endpoints = %+v, want both", got)
	}
	// A document that lists no grants is taken at its word: RFC 8414 makes
	// authorization_code the default.
	if len(got.GrantTypes) != 0 {
		t.Errorf("grant types = %v, want none advertised", got.GrantTypes)
	}
}

// TestMCPOAuthDiscoveryResponseTypes proves a document without `code` is
// refused, and one without authorization_code in its grants is refused.
func TestMCPOAuthDiscoveryResponseTypes(t *testing.T) {
	cases := []struct {
		name string
		doc  func(base string) string
		want string
	}{
		{
			"no code response type",
			func(base string) string {
				return fmt.Sprintf(`{
					"issuer": %q,
					"authorization_endpoint": %q,
					"token_endpoint": %q,
					"response_types_supported": ["token"]
				}`, base, base+"/oauth/authorize", base+"/oauth/token")
			},
			"response_types_supported carries no code",
		},
		{
			"no response types at all",
			func(base string) string {
				return fmt.Sprintf(`{
					"issuer": %q,
					"authorization_endpoint": %q,
					"token_endpoint": %q
				}`, base, base+"/oauth/authorize", base+"/oauth/token")
			},
			"response_types_supported carries no code",
		},
		{
			"no authorization_code grant",
			func(base string) string {
				return fmt.Sprintf(`{
					"issuer": %q,
					"authorization_endpoint": %q,
					"token_endpoint": %q,
					"response_types_supported": ["code"],
					"grant_types_supported": ["client_credentials"]
				}`, base, base+"/oauth/authorize", base+"/oauth/token")
			},
			"grant_types_supported carries no authorization_code",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := newMCPOAuthFake(t, nil)
			server.routes = map[string]mcpOAuthRoute{
				"/.well-known/oauth-protected-resource": {body: fmt.Sprintf(`{
					"resource": %q,
					"authorization_servers": [%q]
				}`, server.url(), server.url())},
				"/.well-known/oauth-authorization-server": {body: tc.doc(server.url())},
			}
			_, err := discoverMCPOAuth(context.Background(), mcpOAuthServer("demo", server.url(), &MCPOAuth{}), mcpOAuthChallenge{})
			if err == nil {
				t.Fatal("discovery = nil, want a refusal")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("refusal %q does not name %q", err, tc.want)
			}
		})
	}
}

// TestMCPOAuthDiscoveryMetadataOverride proves authServerMetadataUrl replaces
// discovery and is trusted as configured: its issuer need not match, and the
// well-known URLs are never tried.
func TestMCPOAuthDiscoveryMetadataOverride(t *testing.T) {
	auth := newMCPOAuthFake(t, nil)
	auth.routes = map[string]mcpOAuthRoute{
		"/meta": {body: asDocument("https://issuer.example", auth.url()+"/oauth/authorize", auth.url()+"/oauth/token")},
	}
	server := newMCPOAuthFake(t, nil)
	server.routes = map[string]mcpOAuthRoute{
		"/.well-known/oauth-protected-resource": {body: fmt.Sprintf(`{
			"resource": %q,
			"authorization_servers": [%q]
		}`, server.url(), server.url())},
	}
	s := mcpOAuthServer("demo", server.url(), &MCPOAuth{AuthServerMetadataURL: auth.url() + "/meta"})
	got, err := discoverMCPOAuth(context.Background(), s, mcpOAuthChallenge{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Issuer != "https://issuer.example" {
		t.Errorf("issuer = %q, want the configured document's own", got.Issuer)
	}
	if auth.hits["/meta"] != 1 {
		t.Errorf("the configured document was read %d times, want 1", auth.hits["/meta"])
	}
	for path := range auth.hits {
		if strings.HasPrefix(path, "/.well-known/") {
			t.Errorf("discovery was tried at %q after a metadata override: %v", path, auth.hits)
		}
	}
}

// TestMCPOAuthDiscoveryOpenIDFallback proves the OpenID documents are tried
// when the RFC 8414 URL misses, in the order the brief names.
func TestMCPOAuthDiscoveryOpenIDFallback(t *testing.T) {
	cases := []struct {
		name  string
		route string
	}{
		{"the RFC 8414 URL", "/.well-known/oauth-authorization-server"},
		{"the OpenID URL", "/.well-known/openid-configuration"},
		{"the OpenID URL under the issuer's path", "/issuer/.well-known/openid-configuration"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := newMCPOAuthFake(t, nil)
			authServer := server.url()
			if tc.route == "/issuer/.well-known/openid-configuration" {
				// A path-suffixed issuer, so the third candidate exists.
				authServer = server.url() + "/issuer"
			}
			doc := asDocument(authServer, authServer+"/oauth/authorize", authServer+"/oauth/token")
			if tc.route == "/issuer/.well-known/openid-configuration" {
				doc = asDocument(authServer, server.url()+"/oauth/authorize", server.url()+"/oauth/token")
			}
			server.routes = map[string]mcpOAuthRoute{
				"/.well-known/oauth-protected-resource": {body: fmt.Sprintf(`{
					"resource": %q,
					"authorization_servers": [%q]
				}`, server.url(), authServer)},
				tc.route: {body: doc},
			}
			got, err := discoverMCPOAuth(context.Background(), mcpOAuthServer("demo", server.url(), &MCPOAuth{}), mcpOAuthChallenge{})
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if got.TokenEndpoint == "" {
				t.Errorf("%s resolved no token endpoint", tc.name)
			}
		})
	}
}

// TestMCPOAuthDiscoveryBodyCap proves a document larger than the body cap is
// refused rather than truncated.
func TestMCPOAuthDiscoveryBodyCap(t *testing.T) {
	big := strings.Repeat("x", mcpHTTPBodyLimit+100)
	server := newMCPOAuthFake(t, nil)
	server.routes = map[string]mcpOAuthRoute{
		"/.well-known/oauth-protected-resource": {body: `{"resource": "` + big + `"}`},
	}
	_, err := discoverMCPOAuth(context.Background(), mcpOAuthServer("demo", server.url(), &MCPOAuth{}), mcpOAuthChallenge{})
	if err == nil {
		t.Fatal("discovery = nil, want a body cap refusal")
	}
	if !strings.Contains(err.Error(), "larger than") {
		t.Errorf("refusal %q does not name the body cap", err)
	}
}

// TestMCPOAuthDiscoveryNeedsAnHTTPServer proves a stdio server is refused:
// discovery has no URL to read.
func TestMCPOAuthDiscoveryNeedsAnHTTPServer(t *testing.T) {
	_, err := discoverMCPOAuth(context.Background(), MCPServer{Name: "demo", Command: "x", OAuth: &MCPOAuth{}}, mcpOAuthChallenge{})
	if err == nil {
		t.Fatal("discovery = nil, want an HTTP-only refusal")
	}
	if !strings.Contains(err.Error(), "needs an http") {
		t.Errorf("refusal %q does not name the transport rule", err)
	}
}

// TestMCPOAuthDiscoveryURLs proves the candidate lists are the ones the brief
// names, in order.
func TestMCPOAuthDiscoveryURLs(t *testing.T) {
	got := mcpOAuthProtectedResourceURLs(mustURL(t, "https://mcp.sentry.dev/mcp"))
	want := []string{
		"https://mcp.sentry.dev/.well-known/oauth-protected-resource/mcp",
		"https://mcp.sentry.dev/.well-known/oauth-protected-resource",
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("resource URLs = %v, want %v", got, want)
	}
	root := mcpOAuthProtectedResourceURLs(mustURL(t, "https://mcp.stripe.com"))
	if len(root) != 1 || root[0] != "https://mcp.stripe.com/.well-known/oauth-protected-resource" {
		t.Errorf("root resource URLs = %v, want the one root", root)
	}

	as, err := mcpOAuthServerMetadataURLs("https://access.stripe.com/mcp")
	if err != nil {
		t.Fatal(err)
	}
	wantAS := []string{
		"https://access.stripe.com/.well-known/oauth-authorization-server/mcp",
		"https://access.stripe.com/.well-known/openid-configuration/mcp",
		"https://access.stripe.com/mcp/.well-known/openid-configuration",
	}
	if strings.Join(as, " ") != strings.Join(wantAS, " ") {
		t.Errorf("authorization server URLs = %v, want %v", as, wantAS)
	}
	bare, err := mcpOAuthServerMetadataURLs("https://mcp.sentry.dev")
	if err != nil {
		t.Fatal(err)
	}
	if len(bare) != 2 {
		t.Errorf("bare issuer URLs = %v, want the two root candidates", bare)
	}
}

// TestMCPOAuthDiscoveryLive proves the two real servers fit the model. It is
// opt-in: SIN_MCP_LIVE=1, so an offline run stays fast and quiet.
func TestMCPOAuthDiscoveryLive(t *testing.T) {
	if os.Getenv("SIN_MCP_LIVE") == "" {
		t.Skip("set SIN_MCP_LIVE=1 to run discovery against the two real servers")
	}
	cases := []struct {
		name string
		url  string
	}{
		{"stripe", "https://mcp.stripe.com"},
		{"sentry", "https://mcp.sentry.dev/mcp"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := mcpOAuthServer(tc.name, tc.url, &MCPOAuth{})
			got, err := discoverMCPOAuth(context.Background(), s, mcpOAuthChallenge{})
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			t.Logf("%s: issuer=%s resource=%s authorize=%s token=%s register=%s scopes=%v",
				tc.name, got.Issuer, got.Resource, got.AuthorizationEndpoint, got.TokenEndpoint,
				got.RegistrationEndpoint, got.ScopesSupported)
			if got.AuthorizationEndpoint == "" {
				t.Errorf("%s resolved no authorization endpoint", tc.name)
			}
			if got.TokenEndpoint == "" {
				t.Errorf("%s resolved no token endpoint", tc.name)
			}
			if got.Resource == "" || got.Issuer == "" {
				t.Errorf("%s resolved resource %q or issuer %q empty", tc.name, got.Resource, got.Issuer)
			}
		})
	}
}

// mustURL parses a URL a test writes, failing the test when it does not parse.
func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return u
}

// TestMCPOAuthDiscoveryPKCE proves a server that advertises challenge methods
// without S256 is refused: sin signs in with PKCE S256 and nothing weaker.
func TestMCPOAuthDiscoveryPKCE(t *testing.T) {
	server := newMCPOAuthFake(t, nil)
	server.routes = map[string]mcpOAuthRoute{
		"/.well-known/oauth-protected-resource": {body: fmt.Sprintf(`{
			"resource": %q,
			"authorization_servers": [%q]
		}`, server.url(), server.url())},
		"/.well-known/oauth-authorization-server": {body: fmt.Sprintf(`{
			"issuer": %q,
			"authorization_endpoint": %q,
			"token_endpoint": %q,
			"response_types_supported": ["code"],
			"code_challenge_methods_supported": ["plain"]
		}`, server.url(), server.url()+"/oauth/authorize", server.url()+"/oauth/token")},
	}
	_, err := discoverMCPOAuth(context.Background(), mcpOAuthServer("demo", server.url(), &MCPOAuth{}), mcpOAuthChallenge{})
	if err == nil {
		t.Fatal("discovery = nil, want a PKCE refusal")
	}
	if !strings.Contains(err.Error(), "carries no S256") {
		t.Errorf("refusal %q does not name the PKCE rule", err)
	}
}
