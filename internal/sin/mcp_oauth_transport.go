package sin

// The transport's side of OAuth: the bearer token on every request, the
// refresh before an expiry and after a 401, and the two refusals that are not
// a raw status. Nothing here logs a token, and no error string carries one.

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// mcpHTTPTransport is the connection pool the transport shares. Every
// connection is the default one, cloned so a test's own transport cannot move
// it, and the client wraps it with the redirect refusal DialMCPHTTP sets.
func mcpHTTPTransport() *http.Transport {
	return http.DefaultTransport.(*http.Transport).Clone()
}

// authToken returns the bearer token one request carries, empty for a server
// with no oauth block. It resolves the endpoints once, then asks the store, so
// a login in another pane applies to the very next call without restarting the
// pool host.
func (c *mcpHTTP) authToken(ctx context.Context) (string, error) {
	if c.server.OAuth == nil {
		return "", nil
	}
	dis, err := c.authResolve(ctx, mcpOAuthChallenge{})
	if err != nil {
		return "", err
	}
	tok, err := mcpOAuthRefresh(ctx, c.server, dis)
	if err != nil {
		return "", err
	}
	return tok.AccessToken, nil
}

// refreshToken gets a fresh token after the server answered 401 with refused. It
// forces the refresh: a token whose expiry still looks good has just been
// refused, so the stored expiry is not the truth about it. refused rides through
// to the re-read under the lock, so a token another process replaced is reused.
func (c *mcpHTTP) refreshToken(ctx context.Context, refused string) (string, error) {
	if c.server.OAuth == nil {
		return "", nil
	}
	dis, err := c.authResolve(ctx, mcpOAuthChallenge{})
	if err != nil {
		return "", err
	}
	tok, err := mcpOAuthRefreshForced(ctx, c.server, dis, refused)
	if err != nil {
		return "", err
	}
	return tok.AccessToken, nil
}

// authResolve returns the endpoints for this connection, running discovery the
// first time. It resolves again in three cases: the connection has none yet, a
// 401's WWW-Authenticate names a resource metadata URL other than the one
// discovery used, or the stored credential belongs to an authorization server
// the cached discovery does not name.
//
// The third case is what lets a login clear a moved authorization server. The
// pool host keeps one connection per server for the life of the session, and
// the refresh refuses a stored credential whose issuer or token endpoint is not
// the resolved one. Without re-resolving, a login that stored a credential for
// the new issuer would be refused against the cached old one, and the remedy the
// error names could not clear it. The stored pair is the key, so a stable store
// and a stable document still cost one discovery for the connection.
func (c *mcpHTTP) authResolve(ctx context.Context, challenge mcpOAuthChallenge) (resolvedOAuth, error) {
	c.authMu.Lock()
	defer c.authMu.Unlock()
	have := c.dis.TokenEndpoint != "" || c.dis.AuthorizationEndpoint != ""
	challengeMoved := challenge.ResourceMetadataURL != "" && challenge.ResourceMetadataURL != c.dis.ResourceMetadataURL
	key := c.authStoreKey()
	// An empty key is a store with no entry for this server, or one that does
	// not parse. Neither re-resolves: the refresh reports both, and discovery
	// on every request would only add fetches to a call that cannot succeed.
	storeMoved := key != "" && key != c.authFor
	if have && !challengeMoved && !storeMoved {
		return c.dis, nil
	}
	dis, err := discoverMCPOAuth(ctx, c.server, challenge)
	if err != nil {
		return resolvedOAuth{}, err
	}
	c.dis = dis
	if key != "" {
		c.authFor = key
	}
	return dis, nil
}

// authStoreKey is the issuer and token endpoint of the stored credential, the
// pair the cached discovery was resolved against. It is empty when the store
// holds no entry for this server, and when the store does not parse: a damaged
// store is the refresh's to report, with the login remedy beside it.
func (c *mcpHTTP) authStoreKey() string {
	f, err := loadMCPAuth()
	if err != nil {
		return ""
	}
	e, ok := f.entry(c.server.Name, c.server.URL)
	if !ok {
		return ""
	}
	return strings.TrimSuffix(e.Issuer, "/") + "|" + e.TokenEndpoint
}

// forbiddenScopeError turns a 403 whose WWW-Authenticate names a scope into an
// error naming that scope. sin never starts a second flow on its own: the
// operator signs in again with the wider scope.
func (c *mcpHTTP) forbiddenScopeError(res *http.Response, method string) error {
	challenge := parseMCPOAuthChallenge(res.Header.Get("WWW-Authenticate"))
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, mcpHTTPBodyLimit))
	if challenge.Scope == "" {
		return fmt.Errorf("mcp: server %q: %s: %s: the token lacks the scope the server wants, and its challenge named none", c.name, method, res.Status)
	}
	return fmt.Errorf("mcp: server %q: %s: %s: the token lacks the scope %q: run %s", c.name, method, res.Status, challenge.Scope, mcpOAuthLoginRemedy(c.name))
}
