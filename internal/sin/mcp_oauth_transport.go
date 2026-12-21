package sin

// The transport's side of OAuth: the bearer token on every request, the
// refresh before an expiry and after a 401, and the two refusals that are not
// a raw status. Nothing here logs a token, and no error string carries one.

import (
	"context"
	"fmt"
	"io"
	"net/http"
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
// first time. A 401 whose WWW-Authenticate names a resource metadata URL other
// than the one discovery used resolves again: the server is pointing at a
// document sin has not read.
func (c *mcpHTTP) authResolve(ctx context.Context, challenge mcpOAuthChallenge) (resolvedOAuth, error) {
	c.authMu.Lock()
	defer c.authMu.Unlock()
	have := c.dis.TokenEndpoint != "" || c.dis.AuthorizationEndpoint != ""
	if have && (challenge.ResourceMetadataURL == "" || challenge.ResourceMetadataURL == c.dis.ResourceMetadataURL) {
		return c.dis, nil
	}
	dis, err := discoverMCPOAuth(ctx, c.server, challenge)
	if err != nil {
		return resolvedOAuth{}, err
	}
	c.dis = dis
	return dis, nil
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
