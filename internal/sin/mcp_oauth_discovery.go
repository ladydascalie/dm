package sin

// sin's OAuth discovery: what a protected resource's 401 names, the resource
// metadata that document advertises, and the authorization server metadata a
// sign-in needs. Nothing here signs in, and nothing here prints a credential:
// the documents are read, held to their rules and handed to the flow.
//
// RFC 9728 for the protected resource, RFC 8414 (or an OpenID document) for
// the authorization server. Every fetch is bounded in time and body size, and
// every URL a document names is held to https, or http on a loopback host: the
// authorization endpoint is handed to a browser, so a file: or a custom scheme
// is refused rather than launched.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// mcpOAuthDiscoverTimeout bounds one metadata fetch.
const mcpOAuthDiscoverTimeout = 10 * time.Second

// mcpOAuthRedirects is how many redirects one metadata fetch follows. A hop to
// a host the scheme rule refuses ends the fetch.
const mcpOAuthRedirects = 3

// mcpOAuthChallenge is what a 401 WWW-Authenticate header names. Every field
// may be empty: a server that challenges with a bare Bearer names nothing.
type mcpOAuthChallenge struct {
	ResourceMetadataURL string
	Scope               string
	Error               string
	ErrorDescription    string
}

// resolvedOAuth is every endpoint and capability a sign-in needs, resolved from
// the two metadata documents (or from authServerMetadataUrl, which replaces the
// second one). No field is a secret.
type resolvedOAuth struct {
	// Resource is the protected resource the token is for, validated against
	// the server's own origin and path. The token request carries it.
	Resource string
	// ResourceMetadataURL is the protected resource metadata sin read: the URL
	// the 401 named, or the well-known URL that answered. Empty when the server
	// serves none.
	ResourceMetadataURL string
	// Issuer is the authorization server, as its own metadata spells it.
	Issuer                   string
	AuthorizationEndpoint    string
	TokenEndpoint            string
	RegistrationEndpoint     string
	ScopesSupported          []string
	CodeChallengeMethods     []string
	GrantTypes               []string
	TokenEndpointAuthMethods []string
	// ClientIDMetadataDocumentSupported is the server's own claim. sin never
	// uses a document, so it is recorded and not acted on.
	ClientIDMetadataDocumentSupported bool
}

// mcpOAuthProtectedResource is RFC 9728 metadata: only the fields sin reads.
type mcpOAuthProtectedResource struct {
	Resource             string   `json:"resource"`
	AuthorizationServers []string `json:"authorization_servers"`
	ScopesSupported      []string `json:"scopes_supported"`
}

// mcpOAuthASMetadata is RFC 8414 metadata: only the fields sin reads.
type mcpOAuthASMetadata struct {
	Issuer                            string   `json:"issuer"`
	AuthorizationEndpoint             string   `json:"authorization_endpoint"`
	TokenEndpoint                     string   `json:"token_endpoint"`
	RegistrationEndpoint              string   `json:"registration_endpoint"`
	ScopesSupported                   []string `json:"scopes_supported"`
	ResponseTypesSupported            []string `json:"response_types_supported"`
	GrantTypesSupported               []string `json:"grant_types_supported"`
	TokenEndpointAuthMethodsSupported []string `json:"token_endpoint_auth_methods_supported"`
	CodeChallengeMethodsSupported     []string `json:"code_challenge_methods_supported"`
	ClientIDMetadataDocumentSupported bool     `json:"client_id_metadata_document_supported"`
}

// parseMCPOAuthChallenge reads one WWW-Authenticate header. Only a Bearer or a
// DPoP challenge names a sign-in sin can start: a header in another scheme
// yields nothing. A value may be quoted or bare.
func parseMCPOAuthChallenge(header string) mcpOAuthChallenge {
	fields := mcpAuthParams(header)
	scheme := strings.ToLower(fields[""])
	if scheme != "bearer" && scheme != "dpop" {
		return mcpOAuthChallenge{}
	}
	return mcpOAuthChallenge{
		ResourceMetadataURL: fields["resource_metadata"],
		Scope:               fields["scope"],
		Error:               fields["error"],
		ErrorDescription:    fields["error_description"],
	}
}

// mcpAuthParams splits an auth header into its scheme, under the empty key, and
// its name=value pairs. A quoted value keeps its commas and spaces; an empty
// value counts as absent, so `scope=""` names nothing.
func mcpAuthParams(header string) map[string]string {
	out := map[string]string{}
	s := strings.TrimSpace(header)
	if s == "" {
		return out
	}
	i := strings.IndexAny(s, " \t")
	if i < 0 {
		out[""] = s
		return out
	}
	out[""] = s[:i]
	s = strings.TrimSpace(s[i:])
	for s != "" {
		s = strings.TrimLeft(s, " \t,")
		if s == "" {
			break
		}
		eq := strings.IndexByte(s, '=')
		if eq < 0 {
			// A token with no value names nothing sin reads.
			break
		}
		name := strings.ToLower(strings.TrimSpace(s[:eq]))
		s = s[eq+1:]
		var value string
		if strings.HasPrefix(s, `"`) {
			end := strings.IndexByte(s[1:], '"')
			if end < 0 {
				value, s = s[1:], ""
			} else {
				value, s = s[1:1+end], s[2+end:]
			}
		} else {
			comma := strings.IndexByte(s, ',')
			if comma < 0 {
				value, s = s, ""
			} else {
				value, s = s[:comma], s[comma:]
			}
			value = strings.TrimSpace(value)
		}
		if value != "" && name != "" {
			out[name] = value
		}
	}
	return out
}

// discoverMCPOAuth resolves the endpoints of one server's sign-in. A 401's
// challenge decides where the resource metadata is read from when the header
// named one; authServerMetadataUrl replaces authorization server discovery and
// is trusted as configured.
func discoverMCPOAuth(ctx context.Context, s MCPServer, challenge mcpOAuthChallenge) (resolvedOAuth, error) {
	if s.URL == "" {
		return resolvedOAuth{}, fmt.Errorf("mcp: server %q: oauth needs an http server: this one has no url", s.Name)
	}
	server, err := url.Parse(s.URL)
	if err != nil || server.Host == "" || server.Scheme != "http" && server.Scheme != "https" {
		return resolvedOAuth{}, fmt.Errorf("mcp: server %q: oauth needs an http url, got %q", s.Name, s.URL)
	}
	client := newMCPOAuthClient()
	out := resolvedOAuth{ResourceMetadataURL: challenge.ResourceMetadataURL}
	if challenge.ResourceMetadataURL != "" {
		if err := checkMCPOAuthEndpoint(challenge.ResourceMetadataURL); err != nil {
			return resolvedOAuth{}, fmt.Errorf("mcp: server %q: 401 resource_metadata %v", s.Name, err)
		}
	}

	var prm mcpOAuthProtectedResource
	found := false
	if out.ResourceMetadataURL != "" {
		if err := client.get(ctx, out.ResourceMetadataURL, &prm); err != nil {
			return resolvedOAuth{}, fmt.Errorf("mcp: server %q: resource metadata: %v", s.Name, err)
		}
		found = true
	} else {
		var readURL string
		prm, readURL, err = discoverMCPOAuthProtectedResource(ctx, client, server)
		if err != nil {
			return resolvedOAuth{}, fmt.Errorf("mcp: server %q: resource metadata: %v", s.Name, err)
		}
		found = readURL != ""
		out.ResourceMetadataURL = readURL
	}

	// The resource the token is for. A document that names one must match the
	// server; a server with no document is its own resource.
	authServer := server.Scheme + "://" + server.Host
	if found {
		if err := checkMCPOAuthEndpoint(prm.Resource); err != nil {
			return resolvedOAuth{}, fmt.Errorf("mcp: server %q: resource %v", s.Name, err)
		}
		if err := matchMCPOAuthResource(server, prm.Resource); err != nil {
			return resolvedOAuth{}, fmt.Errorf("mcp: server %q: %v", s.Name, err)
		}
		out.Resource = prm.Resource
		if len(prm.AuthorizationServers) > 0 {
			first := prm.AuthorizationServers[0]
			if err := checkMCPOAuthEndpoint(first); err != nil {
				return resolvedOAuth{}, fmt.Errorf("mcp: server %q: authorization server %v", s.Name, err)
			}
			authServer = first
		}
	} else {
		out.Resource = mcpOAuthResourceURL(server)
	}

	as, err := discoverMCPOAuthServerMetadata(ctx, client, s, authServer)
	if err != nil {
		return resolvedOAuth{}, fmt.Errorf("mcp: server %q: authorization server metadata: %v", s.Name, err)
	}
	if err := checkMCPOAuthServerDocument(as); err != nil {
		return resolvedOAuth{}, fmt.Errorf("mcp: server %q: authorization server metadata: %v", s.Name, err)
	}
	out.Issuer = as.Issuer
	out.AuthorizationEndpoint = as.AuthorizationEndpoint
	out.TokenEndpoint = as.TokenEndpoint
	out.RegistrationEndpoint = as.RegistrationEndpoint
	// The scopes the resource advertises win: a scope is about the resource,
	// and the authorization server's own list is the fallback.
	if len(prm.ScopesSupported) > 0 {
		out.ScopesSupported = prm.ScopesSupported
	} else {
		out.ScopesSupported = as.ScopesSupported
	}
	out.CodeChallengeMethods = as.CodeChallengeMethodsSupported
	out.GrantTypes = as.GrantTypesSupported
	out.TokenEndpointAuthMethods = as.TokenEndpointAuthMethodsSupported
	out.ClientIDMetadataDocumentSupported = as.ClientIDMetadataDocumentSupported
	return out, nil
}

// discoverMCPOAuthProtectedResource tries the well-known URLs of one server:
// the path-suffixed one first, then the root when the server has a path and the
// first missed. A total miss is no document, not an error; the returned URL is
// empty then.
func discoverMCPOAuthProtectedResource(ctx context.Context, client *mcpOAuthClient, server *url.URL) (mcpOAuthProtectedResource, string, error) {
	for _, candidate := range mcpOAuthProtectedResourceURLs(server) {
		var doc mcpOAuthProtectedResource
		found, err := client.tryGet(ctx, candidate, &doc)
		if err != nil {
			return mcpOAuthProtectedResource{}, "", err
		}
		if found {
			return doc, candidate, nil
		}
	}
	return mcpOAuthProtectedResource{}, "", nil
}

// mcpOAuthProtectedResourceURLs is the candidate list for one server: the
// path-suffixed well-known URL, then the root one when the server has a path.
func mcpOAuthProtectedResourceURLs(server *url.URL) []string {
	suffix := strings.TrimSuffix(server.Path, "/")
	origin := server.Scheme + "://" + server.Host
	if suffix == "" {
		return []string{origin + "/.well-known/oauth-protected-resource"}
	}
	return []string{
		origin + "/.well-known/oauth-protected-resource" + suffix,
		origin + "/.well-known/oauth-protected-resource",
	}
}

// discoverMCPOAuthServerMetadata reads the authorization server document.
// authServerMetadataUrl replaces discovery and skips issuer validation: the
// document is trusted as configured. Otherwise the three well-known URLs are
// tried in order, and the issuer must match the authorization server sin asked
// about.
func discoverMCPOAuthServerMetadata(ctx context.Context, client *mcpOAuthClient, s MCPServer, authServer string) (mcpOAuthASMetadata, error) {
	if s.OAuth != nil && s.OAuth.AuthServerMetadataURL != "" {
		var doc mcpOAuthASMetadata
		if err := client.get(ctx, s.OAuth.AuthServerMetadataURL, &doc); err != nil {
			return mcpOAuthASMetadata{}, err
		}
		return doc, nil
	}
	urls, err := mcpOAuthServerMetadataURLs(authServer)
	if err != nil {
		return mcpOAuthASMetadata{}, err
	}
	for _, candidate := range urls {
		var doc mcpOAuthASMetadata
		found, err := client.tryGet(ctx, candidate, &doc)
		if err != nil {
			return mcpOAuthASMetadata{}, err
		}
		if !found {
			continue
		}
		if err := mcpOAuthIssuerMatch(authServer, doc.Issuer); err != nil {
			return mcpOAuthASMetadata{}, err
		}
		return doc, nil
	}
	return mcpOAuthASMetadata{}, fmt.Errorf("no metadata document at %s", strings.Join(urls, ", "))
}

// mcpOAuthServerMetadataURLs is the candidate list for one authorization
// server: the RFC 8414 URL, then the OpenID one, then the OpenID URL under the
// issuer's own path when it has one.
func mcpOAuthServerMetadataURLs(authServer string) ([]string, error) {
	issuer, err := url.Parse(authServer)
	if err != nil || issuer.Host == "" {
		return nil, fmt.Errorf("%q is not a URL", authServer)
	}
	suffix := strings.TrimSuffix(issuer.Path, "/")
	origin := issuer.Scheme + "://" + issuer.Host
	urls := []string{
		origin + "/.well-known/oauth-authorization-server" + suffix,
		origin + "/.well-known/openid-configuration" + suffix,
	}
	if suffix != "" {
		urls = append(urls, origin+suffix+"/.well-known/openid-configuration")
	}
	return urls, nil
}

// mcpOAuthIssuerMatch holds a document's issuer to the authorization server sin
// asked about. URL parsing adds a trailing slash to a bare origin, so both
// sides are compared without one.
func mcpOAuthIssuerMatch(want, got string) error {
	if strings.TrimSuffix(want, "/") == strings.TrimSuffix(got, "/") {
		return nil
	}
	return fmt.Errorf("issuer %q does not match the authorization server %q", got, want)
}

// matchMCPOAuthResource holds a document's resource to the server: the same
// origin, and the server's path starts with the resource's. Stripe's `/`
// resource against `https://mcp.stripe.com` passes.
func matchMCPOAuthResource(server *url.URL, resource string) error {
	doc, err := url.Parse(resource)
	if err != nil || doc.Host == "" {
		return fmt.Errorf("resource %q is not a URL", resource)
	}
	if !strings.EqualFold(doc.Scheme, server.Scheme) || !strings.EqualFold(doc.Host, server.Host) {
		return fmt.Errorf("resource %q is on another origin: the server is %s://%s", resource, server.Scheme, server.Host)
	}
	serverPath := mcpOAuthDir(server.Path)
	docPath := mcpOAuthDir(doc.Path)
	if !strings.HasPrefix(serverPath, docPath) {
		return fmt.Errorf("resource %q does not cover the server path %q", resource, server.Path)
	}
	return nil
}

// mcpOAuthDir gives a path a trailing slash, so a prefix test compares whole
// segments: `/mcp` and `/mcp/x` agree, `/mcpother` does not.
func mcpOAuthDir(p string) string {
	if p == "" {
		return "/"
	}
	if !strings.HasSuffix(p, "/") {
		return p + "/"
	}
	return p
}

// mcpOAuthResourceURL is the resource a server with no metadata document is.
// The fragment is dropped, since a resource identifier has none.
func mcpOAuthResourceURL(server *url.URL) string {
	u := *server
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
}

// checkMCPOAuthServerDocument holds an authorization server document to the
// rules sin's flow depends on: every endpoint uses a scheme sin will hand to a
// browser, a response type sin can ask for, and a grant it can redeem.
func checkMCPOAuthServerDocument(as mcpOAuthASMetadata) error {
	if err := checkMCPOAuthEndpoint(as.Issuer); err != nil {
		return fmt.Errorf("issuer %v", err)
	}
	if err := checkMCPOAuthEndpoint(as.AuthorizationEndpoint); err != nil {
		return fmt.Errorf("authorization_endpoint %v", err)
	}
	if err := checkMCPOAuthEndpoint(as.TokenEndpoint); err != nil {
		return fmt.Errorf("token_endpoint %v", err)
	}
	if as.RegistrationEndpoint != "" {
		if err := checkMCPOAuthEndpoint(as.RegistrationEndpoint); err != nil {
			return fmt.Errorf("registration_endpoint %v", err)
		}
	}
	if !mcpOAuthHas(as.ResponseTypesSupported, "code") {
		return fmt.Errorf("response_types_supported carries no code: got %v", as.ResponseTypesSupported)
	}
	// sin signs in with PKCE S256 and nothing weaker. A server that advertises
	// its challenge methods must carry S256; one that advertises none is taken
	// at its word.
	if len(as.CodeChallengeMethodsSupported) > 0 && !mcpOAuthHas(as.CodeChallengeMethodsSupported, "S256") {
		return fmt.Errorf("code_challenge_methods_supported carries no S256: got %v", as.CodeChallengeMethodsSupported)
	}
	// A server that lists its grants must offer the one sin signs in with. A
	// server that lists none is taken at its word: RFC 8414 says the default is
	// authorization_code and refresh_token.
	if len(as.GrantTypesSupported) > 0 && !mcpOAuthHas(as.GrantTypesSupported, "authorization_code") {
		return fmt.Errorf("grant_types_supported carries no authorization_code: got %v", as.GrantTypesSupported)
	}
	return nil
}

// mcpOAuthHas reports whether a list holds one value.
func mcpOAuthHas(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// checkMCPOAuthEndpoint holds one server-supplied URL to the scheme rule: https,
// or http on a loopback host. The authorization endpoint is handed to a browser,
// so a file: or a custom scheme is refused.
func checkMCPOAuthEndpoint(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return fmt.Errorf("%q is not a URL", raw)
	}
	switch u.Scheme {
	case "https":
		if u.Host == "" {
			return fmt.Errorf("%q has no host", raw)
		}
		return nil
	case "http":
		if u.Host == "" {
			return fmt.Errorf("%q has no host", raw)
		}
		if oauthLoopback(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("%q is http on %q: an endpoint must use https unless it is on localhost, 127.0.0.1 or [::1]", raw, u.Hostname())
	default:
		return fmt.Errorf("%q uses scheme %q: an endpoint must be https, or http on a loopback host", raw, u.Scheme)
	}
}

// mcpOAuthClient is one discovery run's HTTP client: a redirect may not leave
// https or loopback, and every fetch is bounded in time and body size.
type mcpOAuthClient struct {
	http *http.Client
}

// mcpOAuthClient builds a discovery client.
func newMCPOAuthClient() *mcpOAuthClient {
	return &mcpOAuthClient{http: &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > mcpOAuthRedirects {
				return fmt.Errorf("stopped after %d redirects", mcpOAuthRedirects)
			}
			return checkMCPOAuthEndpoint(req.URL.String())
		},
	}}
}

// tryGet reads one candidate document. A 4xx is a miss; a 5xx, a network
// failure or a document over the body cap is an error.
func (c *mcpOAuthClient) tryGet(ctx context.Context, rawURL string, out any) (bool, error) {
	res, cancel, err := c.do(ctx, rawURL)
	if err != nil {
		return false, err
	}
	defer cancel()
	if res.StatusCode >= 400 && res.StatusCode < 500 {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, mcpHTTPBodyLimit))
		_ = res.Body.Close()
		return false, nil
	}
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, mcpHTTPBodyLimit))
		_ = res.Body.Close()
		return false, fmt.Errorf("%s: %s", rawURL, res.Status)
	}
	return true, mcpOAuthDecode(res, rawURL, out)
}

// get reads one document that must be there: a URL the file or the 401 named. A
// miss is an error here, not a fallback.
func (c *mcpOAuthClient) get(ctx context.Context, rawURL string, out any) error {
	res, cancel, err := c.do(ctx, rawURL)
	if err != nil {
		return err
	}
	defer cancel()
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, mcpHTTPBodyLimit))
		_ = res.Body.Close()
		return fmt.Errorf("%s: %s", rawURL, res.Status)
	}
	return mcpOAuthDecode(res, rawURL, out)
}

// do sends one GET under its own timeout. The caller cancels when the body is
// read, so a slow document cannot hold the fetch open past its budget.
func (c *mcpOAuthClient) do(ctx context.Context, rawURL string) (*http.Response, context.CancelFunc, error) {
	fctx, cancel := context.WithTimeout(ctx, mcpOAuthDiscoverTimeout)
	req, err := http.NewRequestWithContext(fctx, http.MethodGet, rawURL, nil)
	if err != nil {
		cancel()
		return nil, nil, fmt.Errorf("%s: %v", rawURL, err)
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		cancel()
		return nil, nil, fmt.Errorf("%s: %v", rawURL, err)
	}
	return res, cancel, nil
}

// mcpOAuthDecode reads one JSON document, bounded by the body cap. A body over
// the cap is refused rather than truncated: half a document is not a document.
func mcpOAuthDecode(res *http.Response, rawURL string, out any) error {
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, mcpHTTPBodyLimit+1))
	if err != nil {
		return fmt.Errorf("%s: %v", rawURL, err)
	}
	if len(body) > mcpHTTPBodyLimit {
		return fmt.Errorf("%s: the document is larger than %d bytes", rawURL, mcpHTTPBodyLimit)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%s: %v", rawURL, err)
	}
	return nil
}
