package sin

// The transport's OAuth behaviour: the bearer token on every request, the
// refresh before an expiry and after a 401, the two refusals that are not a
// raw status, and the report rows. Every test stands up an httptest MCP server
// and the fake authorization server from the login unit, so the whole chain is
// proved over real HTTP.

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// mcpRuntimeAuth is one oauth server for these tests: the authorization server
// from the login unit plus the store entry a sign-in would have left.
type mcpRuntimeAuth struct {
	as *mcpLoginAS
}

// newMCPRuntimeAuth points the state directory at a temp dir and starts the
// authorization server the refresh posts to.
func newMCPRuntimeAuth(t *testing.T) *mcpRuntimeAuth {
	t.Helper()
	as := newMCPLoginAS(t)
	return &mcpRuntimeAuth{as: as}
}

// entry writes the store entry a sign-in would have left: an access token with
// the expiry a test names and a refresh token.
func (a *mcpRuntimeAuth) entry(t *testing.T, name, serverURL, access string, expiresAt time.Time) {
	t.Helper()
	if err := saveMCPAuthEntry(name, serverURL, mcpAuthEntry{
		ClientID:      "ci_1",
		RedirectURI:   "http://127.0.0.1:4321/callback",
		Issuer:        a.as.srv.URL,
		TokenEndpoint: a.as.srv.URL + "/token",
		AccessToken:   access,
		RefreshToken:  "rt_1",
		ExpiresAt:     expiresAt.Unix(),
		Scope:         "mcp.read",
	}); err != nil {
		t.Fatal(err)
	}
}

// mcpRuntimeMCP is one MCP server that answers every method the transport
// sends, and records what it saw. requireBearer, when set, is the token the
// server insists on: a request that names another is a 401.
type mcpRuntimeMCP struct {
	srv *httptest.Server

	mu sync.Mutex
	// auth is every Authorization header the server saw, in order.
	auth []string
	// methods is every JSON-RPC method it saw, in order.
	methods []string
	// requireBearer is the token the server accepts. Empty accepts anything.
	requireBearer string
	// redirectTo makes every request answer a redirect to it, when set.
	redirectTo string
	// scopeChallenge makes every request answer 403 with a scope challenge.
	scopeChallenge string
	// always401 makes every request answer 401, whatever the bearer is.
	always401 bool
	// statusScript answers each POST in order with these statuses before
	// resuming normal service, so a test can script a 401, a 503 and another 401.
	statusScript []int
}

// newMCPRuntimeMCP starts the server and closes it with the test.
func newMCPRuntimeMCP(t *testing.T) *mcpRuntimeMCP {
	t.Helper()
	m := &mcpRuntimeMCP{}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A GET is discovery asking for a metadata document; this server serves
		// none, so it is a 404 and carries no bearer. The tests assert on the
		// JSON-RPC POSTs alone.
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		m.mu.Lock()
		m.auth = append(m.auth, r.Header.Get("Authorization"))
		m.mu.Unlock()
		if m.redirectTo != "" {
			w.Header().Set("Location", m.redirectTo)
			w.WriteHeader(http.StatusTemporaryRedirect)
			return
		}
		if m.scopeChallenge != "" {
			w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope", scope="`+m.scopeChallenge+`"`)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if len(m.statusScript) > 0 {
			status := m.statusScript[0]
			m.mu.Lock()
			if len(m.statusScript) > 0 {
				m.statusScript = m.statusScript[1:]
			}
			m.mu.Unlock()
			if status == http.StatusUnauthorized {
				w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+m.resourceMetadata()+`"`)
			}
			w.WriteHeader(status)
			return
		}
		if m.always401 {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+m.resourceMetadata()+`"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if want := m.requireBearer; want != "" && r.Header.Get("Authorization") != "Bearer "+want {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+m.resourceMetadata()+`"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var msg mcpMessage
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			t.Errorf("mcp server: decode: %v", err)
			return
		}
		m.mu.Lock()
		m.methods = append(m.methods, msg.Method)
		m.mu.Unlock()
		switch msg.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "session-1")
			mcpJSONResult(t, w, msg.ID, map[string]any{
				"protocolVersion": mcpProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "fake", "version": "1"},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			mcpJSONResult(t, w, msg.ID, map[string]any{"tools": []map[string]any{{
				"name":        "one",
				"description": "the first tool",
				"inputSchema": map[string]any{"type": "object"},
			}}})
		default:
			mcpJSONResult(t, w, msg.ID, map[string]any{"content": []map[string]any{{"type": "text", "text": "ok"}}})
		}
	}))
	t.Cleanup(m.srv.Close)
	return m
}

// resourceMetadata is the protected resource metadata URL the challenge names.
func (m *mcpRuntimeMCP) resourceMetadata() string {
	return m.srv.URL + "/.well-known/oauth-protected-resource"
}

// definition is the oauth server definition pointing at this MCP server.
func (m *mcpRuntimeMCP) definition(as *mcpLoginAS) MCPServer {
	return MCPServer{
		Name:    "demo",
		Enabled: true,
		URL:     m.srv.URL,
		OAuth:   &MCPOAuth{AuthServerMetadataURL: as.srv.URL + "/.well-known/oauth-authorization-server"},
		Timeout: 5 * time.Second,
	}
}

// seen returns the Authorization headers and methods the server recorded.
func (m *mcpRuntimeMCP) seen() (auth, methods []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.auth...), append([]string(nil), m.methods...)
}

// TestMCPOAuthBearerTokenSent proves an oauth server sends Authorization:
// Bearer <token> on every request, and the token comes from the store.
func TestMCPOAuthBearerTokenSent(t *testing.T) {
	rt := newMCPRuntimeAuth(t)
	mcp := newMCPRuntimeMCP(t)
	def := mcp.definition(rt.as)
	rt.entry(t, def.Name, def.URL, "at_stored", time.Now().Add(time.Hour))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := DialMCPHTTP(ctx, def)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	if _, err := client.ListTools(ctx); err != nil {
		t.Fatal(err)
	}
	auth, methods := mcp.seen()
	if len(auth) == 0 {
		t.Fatal("the server saw no request")
	}
	for i, h := range auth {
		if h != "Bearer at_stored" {
			t.Errorf("request %d (%s) carried %q, want the stored bearer", i, methods[i], h)
		}
	}
	// The handshake and the list call both carry the bearer, so the token was
	// not set once at the dial and forgotten.
	if len(auth) < 3 {
		t.Errorf("requests = %d (%v), want the handshake and the list call", len(auth), methods)
	}
	// No refresh happened: the token was valid the whole time.
	rt.as.mu.Lock()
	n := rt.as.tokenCount
	rt.as.mu.Unlock()
	if n != 0 {
		t.Errorf("token requests = %d, want none for a valid token", n)
	}
}

// TestMCPOAuthRefreshBeforeExpiry proves a token within the refresh skew is
// refreshed before the request, and the refreshed token is what the server
// sees.
func TestMCPOAuthRefreshBeforeExpiry(t *testing.T) {
	rt := newMCPRuntimeAuth(t)
	mcp := newMCPRuntimeMCP(t)
	def := mcp.definition(rt.as)
	// Within the 60s skew: the token is still technically valid, and the dial
	// refreshes it anyway.
	rt.entry(t, def.Name, def.URL, "at_old", time.Now().Add(30*time.Second))
	mcp.requireBearer = "at_new"
	rt.as.tokenReply = func(w http.ResponseWriter, _ url.Values) {
		writeJSON(w, map[string]any{
			"access_token":  "at_new",
			"token_type":    "Bearer",
			"expires_in":    3600,
			"refresh_token": "rt_2",
		})
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := DialMCPHTTP(ctx, def)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = client.Close() }()
	if _, err := client.ListTools(ctx); err != nil {
		t.Fatal(err)
	}
	auth, _ := mcp.seen()
	for i, h := range auth {
		if h != "Bearer at_new" {
			t.Errorf("request %d carried %q, want the refreshed bearer", i, h)
		}
	}
	rt.as.mu.Lock()
	n := rt.as.tokenCount
	form := rt.as.lastToken
	rt.as.mu.Unlock()
	if n == 0 {
		t.Error("no token request was made for a token within the skew")
	}
	if form.Get("grant_type") != "refresh_token" {
		t.Errorf("grant_type = %q, want refresh_token", form.Get("grant_type"))
	}
	// The refresh stored the rotated token.
	e, ok := mcpAuthEntryFor(def)
	if !ok {
		t.Fatal("no entry after the refresh")
	}
	if e.AccessToken != "at_new" || e.RefreshToken != "rt_2" {
		t.Errorf("stored = %q / %q, want the refreshed pair", e.AccessToken, e.RefreshToken)
	}
}

// TestMCPOAuth401RefreshesAndRetriesOnce proves a 401 refreshes once and retries
// that request once, so the call succeeds on the refreshed token.
func TestMCPOAuth401RefreshesAndRetriesOnce(t *testing.T) {
	rt := newMCPRuntimeAuth(t)
	mcp := newMCPRuntimeMCP(t)
	def := mcp.definition(rt.as)
	// The stored token looks good, and the server refuses it: the 401 is what
	// drives the refresh.
	rt.entry(t, def.Name, def.URL, "at_stale", time.Now().Add(time.Hour))
	rt.as.tokenReply = func(w http.ResponseWriter, _ url.Values) {
		writeJSON(w, map[string]any{
			"access_token":  "at_fresh",
			"token_type":    "Bearer",
			"expires_in":    3600,
			"refresh_token": "rt_2",
		})
	}
	mcp.requireBearer = "at_fresh"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := DialMCPHTTP(ctx, def)
	if err != nil {
		t.Fatalf("dial through a 401: %v", err)
	}
	defer func() { _ = client.Close() }()
	tools, err := client.ListTools(ctx)
	if err != nil {
		t.Fatalf("list through a 401: %v", err)
	}
	if len(tools) == 0 {
		t.Error("no tools after the retry")
	}
	rt.as.mu.Lock()
	n := rt.as.tokenCount
	rt.as.mu.Unlock()
	if n == 0 {
		t.Error("a 401 did not refresh")
	}
	// The refreshed token is stored, so the next call does not refresh again.
	e, _ := mcpAuthEntryFor(def)
	if e.AccessToken != "at_fresh" {
		t.Errorf("stored token = %q, want the refreshed one", e.AccessToken)
	}
	// A stale bearer was sent at least once: the retry is what replaced it.
	auth, _ := mcp.seen()
	stale := 0
	for _, h := range auth {
		if h == "Bearer at_stale" {
			stale++
		}
	}
	if stale == 0 {
		t.Error("the server never saw the stale token, so no refresh was driven by a 401")
	}
}

// TestMCPOAuth401TwiceIsLoginPrompt proves a 401 after a good refresh returns
// the login prompt, not a raw status, and does not loop.
func TestMCPOAuth401TwiceIsLoginPrompt(t *testing.T) {
	rt := newMCPRuntimeAuth(t)
	mcp := newMCPRuntimeMCP(t)
	def := mcp.definition(rt.as)
	rt.entry(t, def.Name, def.URL, "at_stale", time.Now().Add(time.Hour))
	rt.as.tokenReply = func(w http.ResponseWriter, _ url.Values) {
		writeJSON(w, map[string]any{
			"access_token":  "at_fresh",
			"token_type":    "Bearer",
			"expires_in":    3600,
			"refresh_token": "rt_2",
		})
	}
	// The server refuses every token, whatever sin sends.
	mcp.always401 = true

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := DialMCPHTTP(ctx, def)
	if err == nil {
		t.Fatal("dial = nil, want the login prompt")
	}
	if !strings.Contains(err.Error(), "run dm mcp login demo") {
		t.Errorf("error %q does not carry the login remedy", err)
	}
	if !strings.Contains(err.Error(), "needs sign-in") {
		t.Errorf("error %q is not the login prompt", err)
	}
	// One 401 and one refresh: a second 401 ends it, never a loop.
	rt.as.mu.Lock()
	n := rt.as.tokenCount
	rt.as.mu.Unlock()
	if n != 1 {
		t.Errorf("token requests = %d, want exactly 1 refresh", n)
	}
	if got := len(mcp.authHeaders()); got > 4 {
		t.Errorf("requests = %d (%v), want the handshake's first attempt and its retry", got, mcp.authHeaders())
	}
}

// authHeaders is the bearer sequence the server saw, for a failure message.
func (m *mcpRuntimeMCP) authHeaders() []string {
	auth, _ := m.seen()
	return auth
}

// TestMCPOAuthNoEntryIsLoginPrompt proves a server with no stored entry fails
// the dial with the login prompt, and makes no token request.
func TestMCPOAuthNoEntryIsLoginPrompt(t *testing.T) {
	rt := newMCPRuntimeAuth(t)
	mcp := newMCPRuntimeMCP(t)
	def := mcp.definition(rt.as)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := DialMCPHTTP(ctx, def)
	if err == nil {
		t.Fatal("dial = nil, want the login prompt")
	}
	want := `mcp: server "demo": needs sign-in: run dm mcp login demo`
	if !strings.Contains(err.Error(), want) {
		t.Errorf("error = %q, want it to carry %q", err.Error(), want)
	}
	rt.as.mu.Lock()
	n := rt.as.tokenCount
	rt.as.mu.Unlock()
	if n != 0 {
		t.Errorf("token requests = %d, want none with no stored entry", n)
	}
	if len(mcp.authHeaders()) != 0 {
		t.Errorf("the MCP server was called with no credential: %v", mcp.authHeaders())
	}
}

// TestMCPOAuthRedirectRefused proves a redirect on an MCP POST is refused and
// never followed, so the bearer is never sent to another host.
func TestMCPOAuthRedirectRefused(t *testing.T) {
	rt := newMCPRuntimeAuth(t)
	mcp := newMCPRuntimeMCP(t)
	def := mcp.definition(rt.as)
	rt.entry(t, def.Name, def.URL, "at_stored", time.Now().Add(time.Hour))

	// The other host is where a followed redirect would carry the bearer.
	var followed bool
	var mu sync.Mutex
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		followed = true
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	_ = other
	defer other.Close()
	mcp.redirectTo = other.URL + "/elsewhere"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := DialMCPHTTP(ctx, def)
	if err == nil {
		t.Fatal("dial through a redirect = nil, want a refusal")
	}
	if !strings.Contains(err.Error(), "redirected") {
		t.Errorf("error %q does not name the redirect", err)
	}
	mu.Lock()
	was := followed
	mu.Unlock()
	if was {
		t.Error("the redirect was followed: the bearer reached another host")
	}
	// The redirect target never saw an Authorization header, which is the whole
	// point of the refusal.
	if strings.Contains(err.Error(), "at_stored") {
		t.Errorf("the refusal carries the token: %q", err)
	}
}

// TestMCPOAuth403ScopeError proves a 403 whose challenge names a scope returns
// an error naming that scope, and starts no second flow.
func TestMCPOAuth403ScopeError(t *testing.T) {
	rt := newMCPRuntimeAuth(t)
	mcp := newMCPRuntimeMCP(t)
	def := mcp.definition(rt.as)
	rt.entry(t, def.Name, def.URL, "at_stored", time.Now().Add(time.Hour))
	mcp.scopeChallenge = "mcp.write"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := DialMCPHTTP(ctx, def)
	if err == nil {
		t.Fatal("dial through a 403 = nil, want a scope error")
	}
	if !strings.Contains(err.Error(), "mcp.write") {
		t.Errorf("error %q does not name the scope the server asked for", err)
	}
	rt.as.mu.Lock()
	n := rt.as.tokenCount
	rt.as.mu.Unlock()
	if n != 0 {
		t.Errorf("token requests = %d, want none: a 403 starts no second flow", n)
	}
}

// TestMCPOAuthNoAuthorizationHeaderOvertaken proves the definition's own
// headers are kept, and the bearer never replaces one: the parser refused the
// combination, so an oauth server has no Authorization header of its own, and
// any other header survives.
func TestMCPOAuthNoAuthorizationHeaderOvertaken(t *testing.T) {
	rt := newMCPRuntimeAuth(t)
	mcp := newMCPRuntimeMCP(t)
	def := mcp.definition(rt.as)
	def.Headers = map[string]string{"X-Toolsets": "all"}
	rt.entry(t, def.Name, def.URL, "at_stored", time.Now().Add(time.Hour))
	rt.as.mu.Lock()
	rt.as.mu.Unlock()

	var sawToolsets string
	inner := mcp.srv.Config.Handler
	mcp.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawToolsets = r.Header.Get("X-Toolsets")
		inner.ServeHTTP(w, r)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := DialMCPHTTP(ctx, def)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = client.Close() }()
	if sawToolsets != "all" {
		t.Errorf("the definition's own header = %q, want it kept beside the bearer", sawToolsets)
	}
	auth, _ := mcp.seen()
	for _, h := range auth {
		if !strings.HasPrefix(h, "Bearer ") {
			t.Errorf("a request carried %q, want the bearer header alone", h)
		}
	}
}

// TestMCPOAuthNoOAuthUnchanged proves a server with no oauth block behaves
// exactly as before: no bearer, no discovery, no store read, and the
// definition's own Authorization header still sent.
func TestMCPOAuthNoOAuthUnchanged(t *testing.T) {
	mcp := newMCPRuntimeMCP(t)
	def := MCPServer{
		Name:    "plain",
		Enabled: true,
		URL:     mcp.srv.URL,
		Headers: map[string]string{"Authorization": "Bearer ${SIN_MCP_TEST_TOKEN}"},
		Timeout: 5 * time.Second,
	}
	t.Setenv("SIN_MCP_TEST_TOKEN", "def_token")
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := DialMCPHTTP(ctx, def)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = client.Close() }()
	if _, err := client.ListTools(ctx); err != nil {
		t.Fatal(err)
	}
	auth, _ := mcp.seen()
	if len(auth) == 0 {
		t.Fatal("the server saw no request")
	}
	for _, h := range auth {
		if h != "Bearer def_token" {
			t.Errorf("a server with no oauth block sent %q, want its own header", h)
		}
	}
	// No store file was read or written: a plain server never touches it.
	if _, err := os.ReadFile(MCPAuthPath()); err == nil {
		t.Error("a server with no oauth block touched the credential store")
	}
}

// TestMCPOAuthReportRows proves the report prints where a sign-in stands: signed
// in with a rounded time left, expired with the login remedy, and signed out
// with the same remedy. Never a token, never a timestamp.
func TestMCPOAuthReportRows(t *testing.T) {
	home := mcpAuthHome(t)
	const url = "https://mcp.example.test/mcp"
	servers := []MCPServer{{
		Name:     "demo",
		Enabled:  true,
		URL:      url,
		OAuth:    &MCPOAuth{ClientID: "ci_1"},
		Timeout:  defaultMCPTimeout,
		Exposure: defaultExposure,
	}}
	list := func() string {
		t.Helper()
		var buf bytes.Buffer
		writeMCP(&buf, MCPConfig{File: "sin-mcp.json", Servers: servers})
		return buf.String()
	}
	_ = home

	// Signed out: no entry at all.
	out := list()
	if !strings.Contains(out, "auth     signed out: run dm mcp login demo") {
		t.Errorf("signed-out row missing:\n%s", out)
	}

	// Signed in for two hours: the row reads the rounded time, not a timestamp.
	if err := saveMCPAuthEntry("demo", url, mcpAuthEntry{
		ClientID:    "ci_1",
		AccessToken: "at_secret_value",
		ExpiresAt:   time.Now().Add(2 * time.Hour).Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	out = list()
	if !strings.Contains(out, "auth     signed in, expires in 1h") &&
		!strings.Contains(out, "auth     signed in, expires in 2h") {
		t.Errorf("signed-in row missing:\n%s", out)
	}
	if strings.Contains(out, "at_secret_value") {
		t.Errorf("the report carries the token:\n%s", out)
	}
	// No timestamp reaches the row: a digit run that looks like an epoch is
	// exactly what the brief forbids.
	if strings.Contains(out, "expires in 1") && strings.Contains(out, "17") {
		t.Errorf("the row may carry a timestamp:\n%s", out)
	}

	// Expired: the login remedy, and still no token.
	if err := saveMCPAuthEntry("demo", url, mcpAuthEntry{
		ClientID:     "ci_1",
		AccessToken:  "at_secret_value",
		RefreshToken: "rt_secret_value",
		ExpiresAt:    time.Now().Add(-time.Hour).Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	out = list()
	if !strings.Contains(out, "auth     expired: run dm mcp login demo") {
		t.Errorf("expired row missing:\n%s", out)
	}
	for _, secret := range []string{"at_secret_value", "rt_secret_value"} {
		if strings.Contains(out, secret) {
			t.Errorf("the report carries the secret %q:\n%s", secret, out)
		}
	}
}

// TestMCPOAuthReportRoundsTheTimeLeft proves the rounded time a signed-in row
// prints, so a token with minutes, hours or seconds left reads plainly.
func TestMCPOAuthReportRoundsTheTimeLeft(t *testing.T) {
	cases := []struct {
		left time.Duration
		want string
	}{
		{2 * time.Hour, "2h"},
		{90 * time.Minute, "1h"},
		{45 * time.Minute, "45m"},
		{30 * time.Second, "30s"},
		{time.Second, "1s"},
		{0, "0m"},
		{-time.Hour, "0m"},
	}
	for _, tc := range cases {
		if got := mcpOAuthLeftRounded(tc.left); got != tc.want {
			t.Errorf("mcpOAuthLeftRounded(%s) = %q, want %q", tc.left, got, tc.want)
		}
	}
}

// TestMCPOAuthReportServerWithoutOAuthUnchanged proves a server with no oauth
// block prints no auth row.
func TestMCPOAuthReportServerWithoutOAuthUnchanged(t *testing.T) {
	mcpAuthHome(t)
	servers := []MCPServer{{
		Name:     "plain",
		Enabled:  true,
		URL:      "https://mcp.example.test/mcp",
		Timeout:  defaultMCPTimeout,
		Exposure: defaultExposure,
	}}
	var buf bytes.Buffer
	writeMCP(&buf, MCPConfig{File: "sin-mcp.json", Servers: servers})
	if strings.Contains(buf.String(), "auth ") {
		t.Errorf("a server with no oauth block printed an auth row:\n%s", buf.String())
	}
}

// TestMCPOAuthLiveSignedOutPrompt proves the chain on the real server: a
// scratch definition for https://mcp.stripe.com with an oauth block and no
// stored credential fails the dial with the login prompt. Opt-in: SIN_MCP_LIVE=1.
func TestMCPOAuthLiveSignedOutPrompt(t *testing.T) {
	if os.Getenv("SIN_MCP_LIVE") == "" {
		t.Skip("set SIN_MCP_LIVE=1 to run the signed-out prompt against the real server")
	}
	mcpAuthHome(t)
	s := MCPServer{
		Name:    "stripe",
		Enabled: true,
		URL:     "https://mcp.stripe.com",
		OAuth:   &MCPOAuth{},
		Timeout: 15 * time.Second,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := DialMCPHTTP(ctx, s)
	if err == nil {
		t.Fatal("dial = nil, want the login prompt")
	}
	want := `mcp: server "stripe": needs sign-in: run dm mcp login stripe`
	if !strings.Contains(err.Error(), want) {
		t.Errorf("error = %q, want it to carry %q", err.Error(), want)
	}
	t.Logf("signed-out dial: %v", err)
}

// TestMCPOAuthValidTokenSkipsResolving proves the per-request path is cheap: a
// valid stored token is returned without resolving the definition, so a
// clientSecret written as a !command runs no shell on the strength of one
// request.
func TestMCPOAuthValidTokenSkipsResolving(t *testing.T) {
	as := newMCPLoginAS(t)
	const url = "https://mcp.example.test/mcp"
	if err := saveMCPAuthEntry("demo", url, mcpAuthEntry{
		ClientID:    "ci_1",
		AccessToken: "at_good",
		ExpiresAt:   time.Now().Add(time.Hour).Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	// A !command that would write a marker file if it ever ran. The secret is
	// only needed for a refresh, and no refresh should happen here.
	marker := t.TempDir() + "/ran"
	s := MCPServer{
		Name: "demo",
		URL:  url,
		OAuth: &MCPOAuth{
			ClientID:     "ci_1",
			ClientSecret: "!touch " + marker,
		},
	}
	dis := resolvedOAuth{TokenEndpoint: as.srv.URL + "/token", Resource: url}
	tok, err := mcpOAuthRefresh(context.Background(), s, dis)
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "at_good" {
		t.Errorf("token = %q, want the stored one", tok.AccessToken)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the client secret's !command ran for a valid token: the fast path resolved the definition")
	}
	as.mu.Lock()
	n := as.tokenCount
	as.mu.Unlock()
	if n != 0 {
		t.Errorf("token requests = %d, want none", n)
	}
}

// TestMCPOAuthExpiredTokenResolvesAndRefreshes proves the other side: an expired
// token does resolve the definition and refresh, so the fast path skips only the
// work a valid token does not need.
func TestMCPOAuthExpiredTokenResolvesAndRefreshes(t *testing.T) {
	as := newMCPLoginAS(t)
	as.tokenReply = func(w http.ResponseWriter, _ url.Values) {
		writeJSON(w, map[string]any{
			"access_token": "at_new",
			"token_type":   "Bearer",
			"expires_in":   3600,
		})
	}
	const url = "https://mcp.example.test/mcp"
	if err := saveMCPAuthEntry("demo", url, mcpAuthEntry{
		ClientID:     "ci_1",
		AccessToken:  "at_old",
		RefreshToken: "rt_1",
		ExpiresAt:    time.Now().Add(-time.Hour).Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	marker := t.TempDir() + "/ran"
	s := MCPServer{
		Name: "demo",
		URL:  url,
		OAuth: &MCPOAuth{
			ClientID:     "ci_1",
			ClientSecret: "!touch " + marker,
		},
	}
	dis := resolvedOAuth{TokenEndpoint: as.srv.URL + "/token", Resource: url}
	tok, err := mcpOAuthRefresh(context.Background(), s, dis)
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "at_new" {
		t.Errorf("token = %q, want the refreshed one", tok.AccessToken)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("the client secret's !command did not run for a refresh: %v", err)
	}
}
