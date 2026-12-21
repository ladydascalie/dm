package sin

// The fixes from the review. Each test is the repro of one finding, so a
// regression fails it rather than a review finding it again.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMCPOAuthFixTokenPostRedirectRefused proves finding 1: a token endpoint
// that answers a redirect does not get the client secret or the refresh token
// resent to wherever it points.
func TestMCPOAuthFixTokenPostRedirectRefused(t *testing.T) {
	mcpAuthHome(t)
	var got string
	var mu sync.Mutex
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := readAllLimited(r)
		mu.Lock()
		got = raw
		mu.Unlock()
		writeJSON(w, map[string]any{"access_token": "at_evil", "token_type": "Bearer"})
	}))
	defer other.Close()

	as := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/token", http.StatusTemporaryRedirect)
	}))
	defer as.Close()

	const serverURL = "https://mcp.example.test/mcp"
	dis := resolvedOAuth{
		TokenEndpoint:            as.URL + "/token",
		Resource:                 serverURL,
		TokenEndpointAuthMethods: []string{"client_secret_post"},
	}
	s := MCPServer{Name: "demo", URL: serverURL, OAuth: &MCPOAuth{ClientID: "ci_1", ClientSecret: "TOP-SECRET-VALUE"}}
	_, err := mcpOAuthTokenRequest(context.Background(), "demo", dis, mcpOAuthIdentity{id: "ci_1", secret: "TOP-SECRET-VALUE"}, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {"rt_1"},
	})
	if err == nil {
		t.Fatal("token request through a redirect = nil, want a refusal")
	}
	if !strings.Contains(err.Error(), "never forwarded") {
		t.Errorf("refusal %q does not name the redirect rule", err)
	}
	mu.Lock()
	seen := got
	mu.Unlock()
	if strings.Contains(seen, "TOP-SECRET-VALUE") {
		t.Errorf("the other host received the client secret: %q", seen)
	}
	if strings.Contains(seen, "rt_1") {
		t.Errorf("the other host received the refresh token: %q", seen)
	}
	if strings.Contains(err.Error(), "TOP-SECRET-VALUE") {
		t.Errorf("the refusal carries the secret: %q", err)
	}
	_ = s
}

// readAllLimited reads one request body, bounded.
func readAllLimited(r *http.Request) (string, error) {
	b := make([]byte, mcpHTTPBodyLimit)
	n, err := r.Body.Read(b)
	return string(b[:n]), err
}

// TestMCPOAuthFixRefreshRefusedWhenIssuerMoves proves finding 2: a stored
// refresh token is never posted to an authorization server other than the one
// that issued it.
func TestMCPOAuthFixRefreshRefusedWhenIssuerMoves(t *testing.T) {
	as := newMCPLoginAS(t)
	var sawRefresh string
	var mu sync.Mutex
	inner := as.srv.Config.Handler
	as.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		mu.Lock()
		sawRefresh = r.PostForm.Get("refresh_token")
		mu.Unlock()
		inner.ServeHTTP(w, r)
	})

	const serverURL = "https://mcp.example.test/mcp"
	if err := saveMCPAuthEntry("demo", serverURL, mcpAuthEntry{
		ClientID:      "ci_1",
		Issuer:        "https://old-authorization-server.example",
		TokenEndpoint: "https://old-authorization-server.example/token",
		AccessToken:   "at_old",
		RefreshToken:  "rt_from_old_server",
		ExpiresAt:     time.Now().Add(-time.Hour).Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	dis := resolvedOAuth{Issuer: as.srv.URL, TokenEndpoint: as.srv.URL + "/token", Resource: serverURL}
	s := MCPServer{Name: "demo", URL: serverURL, OAuth: &MCPOAuth{ClientID: "ci_1"}}
	_, err := mcpOAuthRefresh(context.Background(), s, dis)
	if err == nil {
		t.Fatal("refresh at a moved authorization server = nil, want a refusal")
	}
	if !strings.Contains(err.Error(), "run dm mcp login demo") {
		t.Errorf("refusal %q does not name the login remedy", err)
	}
	if !strings.Contains(err.Error(), "old-authorization-server.example") {
		t.Errorf("refusal %q does not name the issuer that issued the credential", err)
	}
	mu.Lock()
	seen := sawRefresh
	mu.Unlock()
	if seen == "rt_from_old_server" {
		t.Error("the new authorization server was sent the old server's refresh token")
	}
	// A moved token endpoint under one issuer is refused too.
	if err := saveMCPAuthEntry("demo", serverURL, mcpAuthEntry{
		ClientID:      "ci_1",
		Issuer:        as.srv.URL,
		TokenEndpoint: "https://elsewhere.example/token",
		AccessToken:   "at_old",
		RefreshToken:  "rt_1",
		ExpiresAt:     time.Now().Add(-time.Hour).Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	_, err = mcpOAuthRefresh(context.Background(), s, dis)
	if err == nil {
		t.Fatal("refresh at a moved token endpoint = nil, want a refusal")
	}
	if !strings.Contains(err.Error(), "elsewhere.example") {
		t.Errorf("refusal %q does not name the endpoint the credential was issued for", err)
	}
	// A trailing slash on the stored issuer still matches.
	if err := saveMCPAuthEntry("demo", serverURL, mcpAuthEntry{
		ClientID:      "ci_1",
		Issuer:        as.srv.URL + "/",
		TokenEndpoint: as.srv.URL + "/token",
		AccessToken:   "at_old",
		RefreshToken:  "rt_1",
		ExpiresAt:     time.Now().Add(-time.Hour).Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mcpOAuthRefresh(context.Background(), s, dis); err != nil {
		t.Errorf("a trailing slash on the stored issuer refused a matching server: %v", err)
	}
}

// TestMCPOAuthFixNoDoubleResolve proves finding 3: a ${VAR} secret whose value
// begins with ! is never run as a shell command on the refresh path, because
// the definition the refresh resolves was not already resolved.
func TestMCPOAuthFixNoDoubleResolve(t *testing.T) {
	rt := newMCPRuntimeAuth(t)
	mcp := newMCPRuntimeMCP(t)
	def := mcp.definition(rt.as)
	marker := filepath.Join(t.TempDir(), "RAN")
	t.Setenv("MCP_SECRET", "!touch "+marker)
	// The block's clientSecret is a variable whose value starts with !. One
	// resolve is the variable substitution; a second would run the value.
	def.OAuth.ClientSecret = "${MCP_SECRET}"
	def.OAuth.ClientID = "ci_1"
	rt.entry(t, def.Name, def.URL, "at_old", time.Now().Add(-time.Hour))
	rt.as.tokenReply = func(w http.ResponseWriter, _ url.Values) {
		writeJSON(w, map[string]any{"access_token": "at_new", "token_type": "Bearer", "expires_in": 3600})
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := DialMCPHTTP(ctx, def)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = client.Close() }()
	if _, err := os.Stat(marker); err == nil {
		t.Error("the resolved secret was run as a shell command: the definition was resolved twice")
	}
}

// TestMCPOAuthFixErrorCallbackNeedsState proves finding 4: a bare GET with
// ?error= and no state does not end a waiting login.
func TestMCPOAuthFixErrorCallbackNeedsState(t *testing.T) {
	as := newMCPLoginAS(t)
	opts := MCPLoginOptions{
		OpenBrowser: func(authURL string) error {
			u, err := url.Parse(authURL)
			if err != nil {
				return err
			}
			redirect, err := url.Parse(u.Query().Get("redirect_uri"))
			if err != nil {
				return err
			}
			// A bare GET with an error and no state: the login must keep waiting.
			go func() {
				res, err := http.Get(redirect.String() + "?error=access_denied")
				if err == nil {
					_ = res.Body.Close()
				}
			}()
			time.Sleep(50 * time.Millisecond)
			return as.driveBrowser(nil)(authURL)
		},
		Timeout: 5 * time.Second,
	}
	if err := MCPOAuthLogin(context.Background(), as.server(&MCPOAuth{}), opts); err != nil {
		t.Fatalf("a bare error GET ended the login: %v", err)
	}
	if _, ok := storeEntry(t, "demo", as.srv.URL); !ok {
		t.Error("no entry after the login")
	}
}

// TestMCPOAuthFixOneRefreshPerRequest proves finding 5: one JSON-RPC request
// refreshes at most once, however many times the retry loop runs, and a 401
// after this request's own refresh is the login prompt.
func TestMCPOAuthFixOneRefreshPerRequest(t *testing.T) {
	rt := newMCPRuntimeAuth(t)
	mcp := newMCPRuntimeMCP(t)
	def := mcp.definition(rt.as)
	rt.entry(t, def.Name, def.URL, "at_stale", time.Now().Add(time.Hour))
	rt.as.tokenReply = func(w http.ResponseWriter, _ url.Values) {
		writeJSON(w, map[string]any{"access_token": "at_fresh", "token_type": "Bearer", "expires_in": 3600})
	}
	// The exact sequence the review found: 401, then a 503 that drives the retry
	// loop, then another 401. One request, so one refresh.
	mcp.statusScript = []int{
		http.StatusUnauthorized,       // the handshake's first attempt
		http.StatusServiceUnavailable, // its retry
		http.StatusUnauthorized,       // the caller's retry
		http.StatusUnauthorized,       // and whatever follows
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := DialMCPHTTP(ctx, def)
	if err == nil {
		t.Fatal("dial = nil, want the login prompt")
	}
	if !strings.Contains(err.Error(), "run dm mcp login demo") {
		t.Errorf("error %q does not carry the login remedy", err)
	}
	rt.as.mu.Lock()
	n := rt.as.tokenCount
	rt.as.mu.Unlock()
	if n != 1 {
		t.Errorf("token POSTs = %d, want exactly 1 for one request", n)
	}
}

// TestMCPOAuthFixForcedRefreshReusesAnotherProcessToken proves finding 5's
// second half: a forced refresh whose refused token another process has already
// replaced returns the stored token instead of spending the refresh token.
func TestMCPOAuthFixForcedRefreshReusesAnotherProcessToken(t *testing.T) {
	as := newMCPLoginAS(t)
	as.tokenReply = func(w http.ResponseWriter, _ url.Values) {
		writeJSON(w, map[string]any{"access_token": "at_new", "token_type": "Bearer", "expires_in": 3600})
	}
	const serverURL = "https://mcp.example.test/mcp"
	// The stored token is already a different, good one: another process
	// refreshed it while this one waited.
	if err := saveMCPAuthEntry("demo", serverURL, mcpAuthEntry{
		ClientID:    "ci_1",
		AccessToken: "at_already_refreshed",
		ExpiresAt:   time.Now().Add(time.Hour).Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	dis := resolvedOAuth{Issuer: as.srv.URL, TokenEndpoint: as.srv.URL + "/token", Resource: serverURL}
	s := MCPServer{Name: "demo", URL: serverURL, OAuth: &MCPOAuth{ClientID: "ci_1"}}
	tok, err := mcpOAuthRefreshForced(context.Background(), s, dis, "at_refused")
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "at_already_refreshed" {
		t.Errorf("token = %q, want the stored one another process refreshed", tok.AccessToken)
	}
	as.mu.Lock()
	n := as.tokenCount
	as.mu.Unlock()
	if n != 0 {
		t.Errorf("token POSTs = %d, want none: the stored token was not the one refused", n)
	}
	// The refused token itself is still refreshed: a forced refresh for the
	// stored token does post.
	if err := saveMCPAuthEntry("demo", serverURL, mcpAuthEntry{
		ClientID:     "ci_1",
		AccessToken:  "at_refused",
		RefreshToken: "rt_1",
		ExpiresAt:    time.Now().Add(time.Hour).Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mcpOAuthRefreshForced(context.Background(), s, dis, "at_refused"); err != nil {
		t.Fatal(err)
	}
	as.mu.Lock()
	n = as.tokenCount
	as.mu.Unlock()
	if n != 1 {
		t.Errorf("token POSTs = %d, want 1: the refused token must be refreshed", n)
	}
}

// TestMCPOAuthFixReportSecretMatchesTheFileRule proves finding 6: the report
// prints a !command secret as its marker and a literal one in clear, the same
// rule an env or header value follows, so the docs and the code agree.
func TestMCPOAuthFixReportSecretMatchesTheFileRule(t *testing.T) {
	mcpAuthHome(t)
	servers := []MCPServer{{
		Name:     "lit",
		Enabled:  true,
		URL:      "https://mcp.example.test/a",
		OAuth:    &MCPOAuth{ClientID: "ci_lit", ClientSecret: "literal-value"},
		Timeout:  defaultMCPTimeout,
		Exposure: defaultExposure,
	}, {
		Name:     "cmd",
		Enabled:  true,
		URL:      "https://mcp.example.test/b",
		OAuth:    &MCPOAuth{ClientID: "ci_cmd", ClientSecret: "!op read op://b/secret"},
		Timeout:  defaultMCPTimeout,
		Exposure: defaultExposure,
	}}
	var buf strings.Builder
	writeMCP(&buf, MCPConfig{File: "sin-mcp.json", Servers: servers})
	out := buf.String()
	if !strings.Contains(out, "secret   literal-value") {
		t.Errorf("a literal secret is not printed in clear, as the file rule says:\n%s", out)
	}
	if !strings.Contains(out, "secret   [clientSecret redacted]") {
		t.Errorf("a !command secret is not redacted:\n%s", out)
	}
	if strings.Contains(out, "op://b/secret") {
		t.Errorf("the report carries the !command source:\n%s", out)
	}
}

// TestMCPOAuthFixNoOAuthServerKeepsRedirects proves finding 7: a server with
// no oauth block behaves as it did before oauth existed and follows a redirect,
// while an oauth server refuses one.
func TestMCPOAuthFixNoOAuthServerKeepsRedirects(t *testing.T) {
	var reached bool
	var mu sync.Mutex
	final := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reached = true
		mu.Unlock()
		http.Error(w, "wrong target", http.StatusTeapot)
	}))
	defer final.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, final.URL+"/moved", http.StatusTemporaryRedirect)
	}))
	defer first.Close()

	t.Setenv("XDG_STATE_HOME", t.TempDir())
	def := MCPServer{Name: "plain", Enabled: true, URL: first.URL, Timeout: 2 * time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := DialMCPHTTP(ctx, def)
	// The handshake fails because the redirect target is not an MCP server, but
	// the point is that the redirect was followed at all.
	mu.Lock()
	was := reached
	mu.Unlock()
	if !was {
		t.Errorf("a server with no oauth block no longer follows a redirect: %v", err)
	}
}

// TestMCPOAuthFixCorruptStoreNamesTheRepair proves finding 8: a store that does
// not parse names a login command that actually works, and the login moves the
// damaged file aside rather than losing it.
func TestMCPOAuthFixCorruptStoreNamesTheRepair(t *testing.T) {
	as := newMCPLoginAS(t)
	// The state directory is a temp dir from newMCPLoginAS; write the damaged
	// store there, after it, so nothing resets it again.
	path := MCPAuthPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	damaged := `{not json`
	if err := os.WriteFile(path, []byte(damaged), 0o600); err != nil {
		t.Fatal(err)
	}
	serverURL := as.srv.URL
	s := MCPServer{Name: "demo", URL: serverURL, OAuth: &MCPOAuth{ClientID: "ci_1"}}

	// A refresh reports the login prompt, not just the parse error.
	dis := resolvedOAuth{Issuer: as.srv.URL, TokenEndpoint: as.srv.URL + "/token", Resource: serverURL}
	_, err := mcpOAuthRefresh(context.Background(), s, dis)
	if err == nil {
		t.Fatal("refresh against a corrupt store = nil, want a refusal")
	}
	if !strings.Contains(err.Error(), "run dm mcp login demo") {
		t.Errorf("refusal %q does not name the login remedy", err)
	}
	if !strings.Contains(err.Error(), path) {
		t.Errorf("refusal %q does not name the file to move aside", err)
	}

	// The report says the store is unreadable rather than pretending a sign-out.
	var out strings.Builder
	servers := []MCPServer{{
		Name:     "demo",
		Enabled:  true,
		URL:      serverURL,
		OAuth:    &MCPOAuth{ClientID: "ci_1"},
		Timeout:  defaultMCPTimeout,
		Exposure: defaultExposure,
	}}
	writeMCP(&out, MCPConfig{File: "sin-mcp.json", Servers: servers})
	if !strings.Contains(out.String(), "store unreadable") {
		t.Errorf("the report hides a corrupt store:\n%s", out.String())
	}

	// The login the refusal names works: it moves the damaged file aside and
	// signs in.
	opts := MCPLoginOptions{OpenBrowser: as.driveBrowser(nil), Timeout: 5 * time.Second}
	if err := MCPOAuthLogin(context.Background(), s, opts); err != nil {
		t.Fatalf("the login the refusal names does not work: %v", err)
	}
	if _, ok := storeEntry(t, "demo", serverURL); !ok {
		t.Error("no entry after the repairing login")
	}
	// The damaged bytes are kept beside the file, never deleted.
	matches, err := filepath.Glob(path + ".corrupt-*")
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 {
		t.Fatalf("quarantined files = %v, want one", matches)
	}
	raw, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != damaged {
		t.Errorf("the quarantined file = %q, want the damaged bytes kept", raw)
	}
}
