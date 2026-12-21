package sin

// sin's MCP OAuth sign-in: the authorization code + PKCE flow, and the refresh
// that keeps a token good. Neither door imports a browser: the flow takes an
// OpenBrowser hook, so the CLI passes internal/browser.Open and a test passes a
// fake.
//
// The flow is bounded by the caller's context and by the login timeout. Nothing
// here prints a token, a verifier or a client secret: the authorization URL and
// the signed-in line are the whole of what reaches the writer, and the URL
// carries a PKCE challenge, never the verifier.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// defaultMCPLoginTimeout bounds the wait for the browser redirect when the
// caller names no shorter one.
const defaultMCPLoginTimeout = 5 * time.Minute

// mcpOAuthHTTPTimeout bounds one token or registration POST.
const mcpOAuthHTTPTimeout = 15 * time.Second

// mcpOAuthRefreshSkew is how long before expiry a token is treated as spent, so
// a call never leaves with a token that dies in flight.
const mcpOAuthRefreshSkew = 60 * time.Second

// mcpOAuthCallbackPath is the path a redirect URI sin builds itself names.
const mcpOAuthCallbackPath = "/callback"

// MCPOAuthLoginError is a sign-in sin will not finish: the message names the
// server, and when a command fixes it, that command too. Every door that needs
// a sign-in reports the same remedy, so the pool host, --mcp-call and the tool
// registry all print one sentence.
type MCPOAuthLoginError struct {
	// Server is the server whose sign-in failed.
	Server string
	// Remedy is the command that fixes it, when there is one.
	Remedy string
	// Detail is why, kept in parentheses beside the remedy so the remedy stays
	// the one string a reader can copy.
	Detail string
	// Err is the cause.
	Err error
}

// Error names the server, the sign-in prompt and the remedy, in that order. The
// prompt reads `needs sign-in: run dm mcp login <server>` so every door that
// reaches a server through this transport says the same thing.
func (e *MCPOAuthLoginError) Error() string {
	switch {
	case e.Remedy != "" && e.Detail != "":
		return fmt.Sprintf("mcp: server %q: needs sign-in: run %s (%s)", e.Server, e.Remedy, e.Detail)
	case e.Remedy != "":
		return fmt.Sprintf("mcp: server %q: needs sign-in: run %s", e.Server, e.Remedy)
	default:
		return fmt.Sprintf("mcp: server %q: %v", e.Server, e.Err)
	}
}

// Unwrap keeps the cause reachable.
func (e *MCPOAuthLoginError) Unwrap() error { return e.Err }

// mcpOAuthLoginRemedy is the one command a failed sign-in names.
func mcpOAuthLoginRemedy(server string) string {
	return "dm mcp login " + server
}

// mcpOAuthNeedsLogin is the error every door reports when a server needs a
// sign-in: the login prompt and the one command that fixes it, with the reason
// in parentheses. Err is the prompt itself, so a caller that wants the plain
// sentence reads it there.
func mcpOAuthNeedsLogin(server, reason string) error {
	return &MCPOAuthLoginError{
		Server: server,
		Remedy: mcpOAuthLoginRemedy(server),
		Detail: reason,
		Err:    errors.New("needs sign-in"),
	}
}

// MCPLoginOptions are the flow's hooks and its bound. A nil Out discards the
// URL; a nil OpenBrowser is a login that only prints it.
type MCPLoginOptions struct {
	// Out takes the authorization URL and the signed-in line.
	Out io.Writer
	// OpenBrowser opens the authorization URL. A failure is not an error: the
	// printed URL is the fallback and the flow keeps waiting.
	OpenBrowser func(url string) error
	// Timeout bounds the wait for the redirect. Zero uses the default.
	Timeout time.Duration
}

// MCPOAuthLogin runs the authorization code + PKCE flow for one server and
// stores the credential it gets. A failure stores nothing and clears the
// pending state it wrote.
func MCPOAuthLogin(ctx context.Context, s MCPServer, opts MCPLoginOptions) error {
	if s.URL == "" || s.Command != "" {
		return &MCPOAuthLoginError{Server: s.Name, Err: errors.New("oauth is HTTP only: this server speaks stdio")}
	}
	if s.OAuth == nil {
		return &MCPOAuthLoginError{Server: s.Name, Err: errors.New("no oauth block in the server's definition: add one to sin-mcp.json")}
	}
	out := opts.Out
	if out == nil {
		out = io.Discard
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultMCPLoginTimeout
	}
	// A damaged store is moved aside first, so a login the operator asked for is
	// the way out of it: the error message names this command, and this command
	// has to work. The damaged bytes are kept, never deleted.
	if _, err := quarantineMCPAuth(time.Now()); err != nil {
		return &MCPOAuthLoginError{Server: s.Name, Err: err}
	}
	// A login that ends for any reason clears the pending state it wrote, so a
	// half-finished sign-in never sits in the store looking live.
	defer func() { _ = clearMCPAuthPending(s.Name, s.URL) }()

	// Step 1: the block's interpolated values, so a !command secret works and
	// never prints.
	resolved, err := resolveMCPValues(ctx, s, nil)
	if err != nil {
		return &MCPOAuthLoginError{Server: s.Name, Err: err}
	}
	oauth := resolved.OAuth

	// Step 2: discovery. A server that is not HTTP is refused above.
	dis, err := discoverMCPOAuth(ctx, s, mcpOAuthChallenge{})
	if err != nil {
		return &MCPOAuthLoginError{Server: s.Name, Err: err}
	}
	if dis.AuthorizationEndpoint == "" || dis.TokenEndpoint == "" {
		return &MCPOAuthLoginError{Server: s.Name, Err: errors.New("the authorization server names no authorization or token endpoint")}
	}

	// Step 5 first, because the listener needs the state it expects before it
	// serves: PKCE S256 and a random state. The state is fixed before any
	// request can reach the handler, so no request races the value.
	verifier, err := mcpOAuthRandom()
	if err != nil {
		return &MCPOAuthLoginError{Server: s.Name, Err: err}
	}
	state, err := mcpOAuthRandom()
	if err != nil {
		return &MCPOAuthLoginError{Server: s.Name, Err: err}
	}

	// Step 4: the listener, bound before the client is known because the
	// registration sends the callback URI. Listening before the browser opens
	// is what makes a slow browser harmless.
	callback, err := listenMCPOAuthCallback(oauth, dis, state)
	if err != nil {
		return &MCPOAuthLoginError{Server: s.Name, Err: err}
	}
	defer func() { _ = callback.Close() }()

	// Step 3: client identity. A configured clientId is used as given;
	// otherwise sin registers dynamically and reuses a registration made for the
	// same callback URI.
	client, err := mcpOAuthClientIdentity(ctx, s, oauth, dis, callback.redirectURI)
	if err != nil {
		return &MCPOAuthLoginError{Server: s.Name, Err: err}
	}

	// The pending state is stored before the redirect, so a second process can
	// see a login in flight.
	if err := saveMCPAuthPending(s.Name, s.URL, mcpAuthPending{
		CodeVerifier: verifier,
		State:        state,
		RedirectURI:  callback.redirectURI,
		Issuer:       dis.Issuer,
	}); err != nil {
		return &MCPOAuthLoginError{Server: s.Name, Err: err}
	}

	// Step 6: the authorization URL, printed, then opened.
	scope := mcpOAuthScope(oauth, dis)
	authURL := mcpOAuthAuthorizeURL(dis, client, callback.redirectURI, state, mcpOAuthChallengeFor(verifier), scope)
	fmt.Fprintf(out, "open this URL to sign in to %s:\n%s\n", s.Name, authURL)
	if opts.OpenBrowser != nil {
		// A browser that cannot open leaves the operator the printed URL. The
		// wait is already running, so the login goes on.
		_ = opts.OpenBrowser(authURL)
	}

	// Steps 7 and 8: one request on the callback, the state and the iss checked
	// before the code is returned. The wait is bounded by the timeout and ctx.
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	code, err := callback.wait(waitCtx)
	if err != nil {
		return &MCPOAuthLoginError{Server: s.Name, Err: err}
	}

	// Step 9: exchange the code for a token.
	tok, err := mcpOAuthExchange(waitCtx, s.Name, dis, client, callback.redirectURI, code, verifier)
	if err != nil {
		var te *mcpOAuthTokenError
		if errors.As(err, &te) && te.needsLogin() {
			return mcpOAuthNeedsLogin(s.Name, te.Error())
		}
		return &MCPOAuthLoginError{Server: s.Name, Err: err}
	}

	// Step 10: store the entry, print the granted scope and the expiry. A
	// definition-supplied client secret is not stored: a refresh reads it from
	// the definition again, so a rotated secret is picked up without a login.
	entry := mcpAuthEntry{
		ClientID:      client.id,
		ClientSecret:  client.storedSecret,
		RedirectURI:   callback.redirectURI,
		Issuer:        dis.Issuer,
		TokenEndpoint: dis.TokenEndpoint,
		AccessToken:   tok.AccessToken,
		RefreshToken:  tok.RefreshToken,
		ExpiresAt:     tok.expiresAt(time.Now()),
		Scope:         tok.scopeOr(scope),
	}
	if err := saveMCPAuthEntry(s.Name, s.URL, entry); err != nil {
		return &MCPOAuthLoginError{Server: s.Name, Err: err}
	}
	writeMCPOAuthSignedIn(out, s.Name, entry)
	return nil
}

// writeMCPOAuthSignedIn prints the one line a finished login writes: the server,
// the scope the server granted and the expiry. It never prints a token.
func writeMCPOAuthSignedIn(out io.Writer, server string, e mcpAuthEntry) {
	scope := e.Scope
	if scope == "" {
		scope = "no scope stated"
	}
	fmt.Fprintf(out, "signed in to %s as %s", server, scope)
	if e.ExpiresAt > 0 {
		fmt.Fprintf(out, ", expires %s", time.Unix(e.ExpiresAt, 0).UTC().Format(time.RFC3339))
	}
	fmt.Fprintln(out)
}

// MCPOAuthLogout drops one server's stored credential. A server with none is a
// success: a logout has nothing to undo.
func MCPOAuthLogout(s MCPServer) error {
	if s.URL == "" {
		return &MCPOAuthLoginError{Server: s.Name, Err: errors.New("oauth is HTTP only: this server speaks stdio")}
	}
	if err := deleteMCPAuthEntry(s.Name, s.URL); err != nil {
		return &MCPOAuthLoginError{Server: s.Name, Err: err}
	}
	return nil
}

// mcpOAuthToken is one token response.
type mcpOAuthToken struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
}

// expiresAt is when the token stops being good, in Unix seconds. Zero is a
// token with no stated lifetime.
func (t mcpOAuthToken) expiresAt(now time.Time) int64 {
	if t.ExpiresIn <= 0 {
		return 0
	}
	return now.Add(time.Duration(t.ExpiresIn) * time.Second).Unix()
}

// scopeOr is the granted scope, falling back to what the flow asked for when
// the response names none.
func (t mcpOAuthToken) scopeOr(asked string) string {
	if t.Scope != "" {
		return t.Scope
	}
	return asked
}

// mcpOAuthIdentity is the client identity a login uses. storedSecret is the one
// sin must keep, which is only the secret of a registration it made itself: a
// definition's secret is resolved from the definition on every use.
type mcpOAuthIdentity struct {
	id           string
	secret       string
	storedSecret string
}

// mcpOAuthClientIdentity resolves the client: a configured clientId is used as
// given, with its secret if the block names one; otherwise sin registers
// dynamically at the registration endpoint and reuses a registration made for
// the same callback URI.
func mcpOAuthClientIdentity(ctx context.Context, s MCPServer, oauth *MCPOAuth, dis resolvedOAuth, redirectURI string) (mcpOAuthIdentity, error) {
	if oauth.ClientID != "" {
		return mcpOAuthIdentity{id: oauth.ClientID, secret: oauth.ClientSecret}, nil
	}
	if dis.RegistrationEndpoint == "" {
		return mcpOAuthIdentity{}, errors.New("the authorization server names no registration_endpoint, so sin cannot register a client: set the clientId key in the server's oauth block")
	}
	// A stored registration is reused while the callback URI it was made for is
	// the one this login binds; a changed callback port registers again.
	f, err := loadMCPAuth()
	if err != nil {
		return mcpOAuthIdentity{}, err
	}
	if e, ok := f.entry(s.Name, s.URL); ok && e.ClientID != "" && e.RedirectURI == redirectURI {
		return mcpOAuthIdentity{id: e.ClientID, secret: e.ClientSecret, storedSecret: e.ClientSecret}, nil
	}
	return mcpOAuthRegister(ctx, s.Name, oauth, dis, redirectURI)
}

// mcpOAuthRegister registers a client dynamically (RFC 7591) for one callback
// URI and stores the result on the server's entry.
func mcpOAuthRegister(ctx context.Context, server string, oauth *MCPOAuth, dis resolvedOAuth, redirectURI string) (mcpOAuthIdentity, error) {
	raw, err := json.Marshal(map[string]any{
		"client_name":                oauth.clientNameValue(),
		"redirect_uris":              []string{redirectURI},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	})
	if err != nil {
		return mcpOAuthIdentity{}, err
	}
	payload, status, err := mcpOAuthPostJSON(ctx, dis.RegistrationEndpoint, raw)
	if err != nil {
		return mcpOAuthIdentity{}, fmt.Errorf("registration: %v", err)
	}
	if status < 200 || status >= 300 {
		return mcpOAuthIdentity{}, fmt.Errorf("registration: %s", strings.TrimSpace(string(payload)))
	}
	var got struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	}
	if err := json.Unmarshal(payload, &got); err != nil {
		return mcpOAuthIdentity{}, fmt.Errorf("registration: %v", err)
	}
	if got.ClientID == "" {
		return mcpOAuthIdentity{}, errors.New("registration: the reply carries no client_id")
	}
	return mcpOAuthIdentity{id: got.ClientID, secret: got.ClientSecret, storedSecret: got.ClientSecret}, nil
}

// mcpOAuthPostJSON sends one JSON POST and returns the body and its status.
func mcpOAuthPostJSON(ctx context.Context, endpoint string, raw []byte) ([]byte, int, error) {
	reqCtx, cancel := context.WithTimeout(ctx, mcpOAuthHTTPTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, strings.NewReader(string(raw)))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	res, err := mcpOAuthHTTPClient().Do(req)
	if err != nil {
		if ctxErr := reqCtx.Err(); ctxErr != nil {
			return nil, 0, ctxErr
		}
		return nil, 0, err
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, mcpHTTPBodyLimit))
	if err != nil {
		return nil, res.StatusCode, err
	}
	return body, res.StatusCode, nil
}

// mcpOAuthExchange trades one authorization code for a token.
func mcpOAuthExchange(ctx context.Context, server string, dis resolvedOAuth, client mcpOAuthIdentity, redirectURI, code, verifier string) (mcpOAuthToken, error) {
	return mcpOAuthTokenRequest(ctx, server, dis, client, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {verifier},
		"resource":      {dis.Resource},
	})
}

// mcpOAuthTokenRequest posts one token request with the client authentication
// the server advertises, and reads the token response. A server may report an
// OAuth error with any status, so the body's own error key is read first.
func mcpOAuthTokenRequest(ctx context.Context, server string, dis resolvedOAuth, client mcpOAuthIdentity, form url.Values) (mcpOAuthToken, error) {
	method, err := mcpOAuthAuthMethod(client, dis.TokenEndpointAuthMethods)
	if err != nil {
		return mcpOAuthToken{}, err
	}
	body := url.Values{}
	for k, v := range form {
		body[k] = v
	}
	headers := http.Header{}
	switch method {
	case "client_secret_basic":
		// RFC 6749 section 2.3.1: the id and the secret are form-encoded
		// before they are base64ed.
		pair := url.QueryEscape(client.id) + ":" + url.QueryEscape(client.secret)
		headers.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(pair)))
	case "client_secret_post":
		body.Set("client_id", client.id)
		body.Set("client_secret", client.secret)
	case "none":
		body.Set("client_id", client.id)
	}
	reqCtx, cancel := context.WithTimeout(ctx, mcpOAuthHTTPTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, dis.TokenEndpoint, strings.NewReader(body.Encode()))
	if err != nil {
		return mcpOAuthToken{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	for k := range headers {
		req.Header.Set(k, headers.Get(k))
	}
	res, err := mcpOAuthHTTPClient().Do(req)
	if err != nil {
		if ctxErr := reqCtx.Err(); ctxErr != nil {
			return mcpOAuthToken{}, fmt.Errorf("token request: %w", ctxErr)
		}
		return mcpOAuthToken{}, fmt.Errorf("token request: %v", err)
	}
	defer func() { _ = res.Body.Close() }()
	payload, err := io.ReadAll(io.LimitReader(res.Body, mcpHTTPBodyLimit))
	if err != nil {
		return mcpOAuthToken{}, fmt.Errorf("token request: %v", err)
	}
	var shape struct {
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
		AccessToken      string `json:"access_token"`
		TokenType        string `json:"token_type"`
		ExpiresIn        int64  `json:"expires_in"`
		RefreshToken     string `json:"refresh_token"`
		Scope            string `json:"scope"`
	}
	decoded := json.Unmarshal(payload, &shape) == nil
	if decoded && shape.Error != "" {
		return mcpOAuthToken{}, &mcpOAuthTokenError{Server: server, Code: shape.Error, Description: shape.ErrorDescription}
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return mcpOAuthToken{}, fmt.Errorf("token request: %s: %s", res.Status, strings.TrimSpace(string(payload)))
	}
	if !decoded {
		return mcpOAuthToken{}, errors.New("token request: the reply is not JSON")
	}
	if shape.AccessToken == "" {
		return mcpOAuthToken{}, errors.New("token request: the reply carries no access_token")
	}
	if shape.TokenType != "" && !strings.EqualFold(shape.TokenType, "Bearer") {
		return mcpOAuthToken{}, fmt.Errorf("token request: token_type %q is not Bearer", shape.TokenType)
	}
	return mcpOAuthToken{
		AccessToken:  shape.AccessToken,
		TokenType:    shape.TokenType,
		ExpiresIn:    shape.ExpiresIn,
		RefreshToken: shape.RefreshToken,
		Scope:        shape.Scope,
	}, nil
}

// mcpOAuthTokenError is the authorization server's own refusal, carrying the
// code it sent and never a token.
type mcpOAuthTokenError struct {
	Server      string
	Code        string
	Description string
}

// Error names the code and the server's own words.
func (e *mcpOAuthTokenError) Error() string {
	if e.Description != "" {
		return e.Code + ": " + e.Description
	}
	return e.Code
}

// needsLogin reports whether the code means the stored credential is no good
// and the operator must sign in again.
func (e *mcpOAuthTokenError) needsLogin() bool {
	switch e.Code {
	case "invalid_grant", "invalid_client", "unauthorized_client":
		return true
	}
	return false
}

// mcpOAuthAuthMethod picks the client authentication the server advertises.
// With no secret the method is "none". With a secret: client_secret_basic
// first, then client_secret_post, and a server that advertises neither is
// refused, because sin does not guess a method.
func mcpOAuthAuthMethod(client mcpOAuthIdentity, supported []string) (string, error) {
	if client.secret == "" {
		return "none", nil
	}
	if len(supported) == 0 {
		// RFC 8414 makes client_secret_basic the default when a server
		// advertises no method list.
		return "client_secret_basic", nil
	}
	for _, want := range []string{"client_secret_basic", "client_secret_post"} {
		if mcpOAuthHas(supported, want) {
			return want, nil
		}
	}
	return "", fmt.Errorf("token_endpoint_auth_methods_supported offers neither client_secret_basic nor client_secret_post: got %v", supported)
}

// mcpOAuthAuthorizeURL builds the URL the browser opens.
func mcpOAuthAuthorizeURL(dis resolvedOAuth, client mcpOAuthIdentity, redirectURI, state, challenge, scope string) string {
	u, _ := url.Parse(dis.AuthorizationEndpoint)
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", client.id)
	q.Set("redirect_uri", redirectURI)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	if scope != "" {
		q.Set("scope", scope)
	}
	// RFC 8707: the resource the token is for, so the authorization server
	// issues a token for this server and no other.
	if dis.Resource != "" {
		q.Set("resource", dis.Resource)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// mcpOAuthScope is the scope to ask for: the block's own, else the scope the
// server advertises, space separated.
func mcpOAuthScope(oauth *MCPOAuth, dis resolvedOAuth) string {
	if oauth.Scope != "" {
		return oauth.Scope
	}
	return strings.Join(dis.ScopesSupported, " ")
}

// mcpOAuthHTTPClient is the client a token or registration POST uses. Every
// redirect is refused, not only one to another host: a token POST carries a
// code, a refresh token or a client secret in its body, and Go resends that
// body to wherever a 307 or 308 points. A token endpoint has no redirect reply
// to give, so a refusal costs nothing and a followed redirect could leak the
// credential.
func mcpOAuthHTTPClient() *http.Client {
	return &http.Client{
		CheckRedirect: func(req *http.Request, _ []*http.Request) error {
			// The scheme, host and path only: a redirect target may carry a
			// query, and a refusal must print no part of one.
			return fmt.Errorf("a credential POST was redirected to %s://%s: it is never forwarded", req.URL.Scheme, req.URL.Host)
		},
	}
}

// mcpOAuthRandom returns 32 random bytes, base64url encoded without padding:
// the shape a PKCE verifier and a state both take.
func mcpOAuthRandom() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("random: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// mcpOAuthChallengeFor is the S256 PKCE challenge of one verifier.
func mcpOAuthChallengeFor(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// saveMCPAuthPending records a sign-in in flight on one server's entry,
// leaving the client and the tokens it already holds alone.
func saveMCPAuthPending(name, serverURL string, p mcpAuthPending) error {
	return updateMCPAuthEntry(name, serverURL, func(e *mcpAuthEntry) error {
		next := p
		e.Pending = &next
		return nil
	})
}

// clearMCPAuthPending drops a sign-in in flight. It runs on every exit path of
// a login: complete, refused or abandoned. An entry that holds nothing but the
// pending state goes with it, so a failed login leaves no trace in the store.
func clearMCPAuthPending(name, serverURL string) error {
	return withMCPAuthLock(func() error {
		f, err := loadMCPAuth()
		if err != nil {
			return err
		}
		key := mcpAuthKey(name, serverURL)
		e, ok := f.entries[key]
		if !ok || e.Pending == nil {
			return nil
		}
		e.Pending = nil
		if e.empty() {
			delete(f.entries, key)
		} else {
			f.entries[key] = e
		}
		return writeMCPAuth(f)
	})
}

// mcpOAuthCallback is the loopback listener the redirect lands on. It binds
// before the browser opens, so a slow browser cannot miss the redirect, and it
// answers a wrong path or a wrong state without ending the wait.
type mcpOAuthCallback struct {
	listener    net.Listener
	server      *http.Server
	redirectURI string
	path        string
	issuer      string
	// expected is the state sin sent. It is set when the listener is built,
	// before the listener serves anything, so the handler only ever reads it.
	expected string
	// code is the authorization code the one good request carried.
	code chan string
	// failure is the reason the one good request refused.
	failure chan error
}

// listenMCPOAuthCallback binds the callback URL: the block's callbackUrl when
// it has one, otherwise http://127.0.0.1:<port or free port>/callback. The
// expected state arrives here, so the handler reads a value that never moves.
func listenMCPOAuthCallback(oauth *MCPOAuth, dis resolvedOAuth, state string) (*mcpOAuthCallback, error) {
	host, port, path := "127.0.0.1", "", mcpOAuthCallbackPath
	if oauth.CallbackURL != "" {
		u, err := url.Parse(oauth.CallbackURL)
		if err != nil {
			return nil, fmt.Errorf("callbackUrl: %v", err)
		}
		host = u.Hostname()
		port = u.Port()
		if u.Path != "" {
			path = u.Path
		}
	}
	if port == "" && oauth.CallbackPort != 0 {
		port = fmt.Sprintf("%d", oauth.CallbackPort)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, port))
	if err != nil {
		if port != "" {
			return nil, fmt.Errorf("callback port %s cannot be bound on %s: %v", port, host, err)
		}
		return nil, fmt.Errorf("callback listener on %s: %v", host, err)
	}
	// A free port is the one the kernel just gave, so the redirect URI names
	// the port the listener holds.
	bound := ln.Addr().(*net.TCPAddr).Port
	c := &mcpOAuthCallback{
		listener:    ln,
		redirectURI: "http://" + net.JoinHostPort(host, fmt.Sprintf("%d", bound)) + path,
		path:        path,
		issuer:      dis.Issuer,
		expected:    state,
		code:        make(chan string, 1),
		failure:     make(chan error, 1),
	}
	c.server = &http.Server{Handler: http.HandlerFunc(c.serve), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = c.server.Serve(ln) }()
	return c, nil
}

// serve answers one request: the good one carries the code, and every other
// request is refused without ending the wait.
func (c *mcpOAuthCallback) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != c.path {
		// A favicon or a stray probe must not kill a login that is waiting.
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	// The state is checked first, before anything in the query is believed. A
	// bare GET with ?error= and no state would otherwise end a waiting login,
	// and any local process can send one.
	if !c.matchesState(q.Get("state")) {
		// A wrong state is answered with a page, and the wait goes on: a later
		// request with the right state is still the login's.
		writeMCPOAuthPage(w, http.StatusBadRequest, "Sign-in refused",
			"That link carried the wrong state. Start the login again.")
		return
	}
	if errCode := q.Get("error"); errCode != "" {
		msg := errCode
		if desc := q.Get("error_description"); desc != "" {
			msg += ": " + desc
		}
		c.fail(w, fmt.Errorf("the authorization server refused: %s", msg))
		return
	}
	if iss := q.Get("iss"); iss != "" && !mcpOAuthIssuerSame(iss, c.issuer) {
		c.fail(w, fmt.Errorf("the callback's iss %q does not match the authorization server %q", iss, c.issuer))
		return
	}
	code := q.Get("code")
	if code == "" {
		c.fail(w, errors.New("the callback carries no code"))
		return
	}
	writeMCPOAuthPage(w, http.StatusOK, "Signed in", "You can close this tab and return to dm.")
	select {
	case c.code <- code:
	default:
	}
}

// fail answers the browser with the reason and hands the wait one error.
func (c *mcpOAuthCallback) fail(w http.ResponseWriter, err error) {
	writeMCPOAuthPage(w, http.StatusBadRequest, "Sign-in failed", err.Error())
	select {
	case c.failure <- err:
	default:
	}
}

// matchesState compares the callback's state with the expected one in constant
// time, so a wrong state is refused with no timing signal.
func (c *mcpOAuthCallback) matchesState(state string) bool {
	return c.expected != "" && subtle.ConstantTimeCompare([]byte(state), []byte(c.expected)) == 1
}

// wait serves the one good request or ends on the timeout or ctx. The state it
// checks was fixed when the listener was built.
func (c *mcpOAuthCallback) wait(ctx context.Context) (string, error) {
	select {
	case code := <-c.code:
		return code, nil
	case err := <-c.failure:
		return "", err
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", errors.New("no sign-in callback within the login timeout")
		}
		return "", errors.New("sign-in cancelled")
	}
}

// Close stops the listener. A login that ends either way releases the port.
func (c *mcpOAuthCallback) Close() error { return c.server.Close() }

// writeMCPOAuthPage answers the browser with the plain HTML page: one heading,
// one line, no script and no external resource.
func writeMCPOAuthPage(w http.ResponseWriter, status int, heading, line string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprint(w, `<!doctype html>
<meta charset="utf-8">
<title>`+html.EscapeString(heading)+`</title>
<body style="font:16px system-ui;margin:3rem auto;max-width:32rem">
<h1>`+html.EscapeString(heading)+`</h1>
<p>`+html.EscapeString(line)+`</p>
</body>
`)
}

// mcpOAuthRefresh returns a usable token for one server, refreshing it when it
// is spent. It holds the store lock across the whole read, the token POST and
// the write, so two processes cannot both spend one rotating refresh token: the
// second sees what the first stored and returns it. A token that is still valid
// is returned without a POST.
func mcpOAuthRefresh(ctx context.Context, s MCPServer, dis resolvedOAuth) (mcpOAuthToken, error) {
	return mcpOAuthRefreshNow(ctx, s, dis, "")
}

// mcpOAuthRefreshForced refreshes after the server answered 401 with the token
// the transport sent. It skips the still-good shortcut, because the server has
// said the token is no good whatever its expiry. The refused token is read
// under the lock: a token another process already replaced is returned instead
// of spending the refresh token a second time.
func mcpOAuthRefreshForced(ctx context.Context, s MCPServer, dis resolvedOAuth, refused string) (mcpOAuthToken, error) {
	return mcpOAuthRefreshNow(ctx, s, dis, refused)
}

// mcpOAuthRefreshNow is the refresh both doors use. refused is the token the
// server answered 401 with, empty when the caller has not sent one and wants a
// usable token back. A non-empty refused token skips the still-good shortcut and
// makes the re-read under the lock decide: a different stored token means
// another process refreshed it already.
func mcpOAuthRefreshNow(ctx context.Context, s MCPServer, dis resolvedOAuth, refused string) (mcpOAuthToken, error) {
	force := refused != ""
	if s.URL == "" || s.Command != "" {
		return mcpOAuthToken{}, &MCPOAuthLoginError{Server: s.Name, Err: errors.New("oauth is HTTP only: this server speaks stdio")}
	}
	// A token that is already good is returned before anything is resolved or
	// locked. This is the path every request takes, so it stays cheap: a
	// clientSecret written as a !command would otherwise spawn a shell per
	// request. The locked path below re-reads the entry, so a fast answer here
	// can never be the one that decides a refresh.
	if !force {
		f, err := loadMCPAuth()
		if err != nil {
			return mcpOAuthToken{}, mcpAuthStoreFailure(s, err)
		}
		if e, ok := f.entry(s.Name, s.URL); ok && e.AccessToken != "" && mcpOAuthTokenGood(e, time.Now()) {
			return mcpOAuthToken{AccessToken: e.AccessToken, TokenType: "Bearer", RefreshToken: e.RefreshToken, Scope: e.Scope}, nil
		}
	}
	// The block's secret may be a !command or a ${VAR}: a refresh resolves it
	// the way a login does.
	resolved, err := resolveMCPValues(ctx, s, nil)
	if err != nil {
		return mcpOAuthToken{}, &MCPOAuthLoginError{Server: s.Name, Err: err}
	}
	oauth := resolved.OAuth
	var out mcpOAuthToken
	err = withMCPAuthLock(func() error {
		f, err := loadMCPAuth()
		if err != nil {
			return mcpAuthStoreFailure(s, err)
		}
		e, ok := f.entry(s.Name, s.URL)
		if !ok || e.AccessToken == "" && e.RefreshToken == "" {
			return mcpOAuthNeedsLogin(s.Name, "no stored credential")
		}
		// Another process may have refreshed while this one waited for the
		// lock, so the entry read under it decides.
		if !force && e.AccessToken != "" && mcpOAuthTokenGood(e, time.Now()) {
			out = mcpOAuthToken{AccessToken: e.AccessToken, TokenType: "Bearer", RefreshToken: e.RefreshToken, Scope: e.Scope}
			return nil
		}
		if force && e.AccessToken != "" && e.AccessToken != refused && mcpOAuthTokenGood(e, time.Now()) {
			// Another process refreshed while this one waited for the lock: the
			// stored token is not the one the server refused, and it is good.
			out = mcpOAuthToken{AccessToken: e.AccessToken, TokenType: "Bearer", RefreshToken: e.RefreshToken, Scope: e.Scope}
			return nil
		}
		if e.RefreshToken == "" {
			return mcpOAuthNeedsLogin(s.Name, "the stored token expired and no refresh token was granted")
		}
		// A refresh token belongs to the authorization server that issued it. A
		// metadata document that now names another issuer or another token
		// endpoint means this credential is not for that server: spending it
		// would hand one server's refresh token to another.
		if e.Issuer != "" && dis.Issuer != "" && !mcpOAuthIssuerSame(e.Issuer, dis.Issuer) {
			return mcpOAuthNeedsLogin(s.Name, fmt.Sprintf("the stored credential was issued by %s, and the authorization server is now %s", e.Issuer, dis.Issuer))
		}
		if e.TokenEndpoint != "" && dis.TokenEndpoint != "" && e.TokenEndpoint != dis.TokenEndpoint {
			return mcpOAuthNeedsLogin(s.Name, fmt.Sprintf("the stored credential was issued for token endpoint %s, and it is now %s", e.TokenEndpoint, dis.TokenEndpoint))
		}
		client := mcpOAuthIdentity{id: e.ClientID, secret: e.ClientSecret}
		if oauth != nil && oauth.ClientID != "" {
			// A configured client is the definition's, and its secret is the
			// definition's too: a rotated secret is picked up without a login.
			client = mcpOAuthIdentity{id: oauth.ClientID, secret: oauth.ClientSecret}
		}
		tok, err := mcpOAuthTokenRequest(ctx, s.Name, dis, client, url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {e.RefreshToken},
			"resource":      {dis.Resource},
		})
		if err != nil {
			var te *mcpOAuthTokenError
			if errors.As(err, &te) && te.needsLogin() {
				return mcpOAuthNeedsLogin(s.Name, te.Error())
			}
			return err
		}
		// A rotated refresh token replaces the stored one; an absent one keeps
		// the old one, so a server that does not rotate stays usable.
		next := e
		next.AccessToken = tok.AccessToken
		next.ExpiresAt = tok.expiresAt(time.Now())
		if tok.RefreshToken != "" {
			next.RefreshToken = tok.RefreshToken
		}
		if tok.Scope != "" {
			next.Scope = tok.Scope
		}
		if dis.Issuer != "" {
			next.Issuer = dis.Issuer
		}
		if dis.TokenEndpoint != "" {
			next.TokenEndpoint = dis.TokenEndpoint
		}
		f.entries[mcpAuthKey(s.Name, s.URL)] = next
		if err := writeMCPAuth(f); err != nil {
			return err
		}
		out = mcpOAuthToken{AccessToken: next.AccessToken, TokenType: "Bearer", RefreshToken: next.RefreshToken, Scope: next.Scope}
		return nil
	})
	if err != nil {
		return mcpOAuthToken{}, err
	}
	return out, nil
}

// mcpOAuthTokenGood reports whether a stored access token is still worth
// sending: one with a stated expiry must sit more than the skew away, and one
// with no stated expiry is taken at its word.
func mcpOAuthTokenGood(e mcpAuthEntry, now time.Time) bool {
	if e.ExpiresAt == 0 {
		return true
	}
	return time.Unix(e.ExpiresAt, 0).After(now.Add(mcpOAuthRefreshSkew))
}

// mcpOAuthIssuerSame compares two issuer values with trailing slashes trimmed,
// because URL parsing adds one to a bare origin.
func mcpOAuthIssuerSame(a, b string) bool {
	return strings.TrimSuffix(a, "/") == strings.TrimSuffix(b, "/")
}

// mcpAuthStoreFailure wraps a store error with the sign-in remedy, so a door
// that needs a sign-in says the same thing whatever went wrong, and the cause
// stays readable beside it.
func mcpAuthStoreFailure(s MCPServer, err error) error {
	if err == nil {
		return nil
	}
	var le *MCPOAuthLoginError
	if errors.As(err, &le) {
		return err
	}
	return &MCPOAuthLoginError{
		Server: s.Name,
		Remedy: mcpOAuthLoginRemedy(s.Name),
		Detail: err.Error(),
		Err:    errors.New("needs sign-in"),
	}
}
