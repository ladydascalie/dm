package sin

// The fix for the review's second round: a connection that resolved discovery
// once must notice a stored credential for another authorization server, so a
// login after the metadata moved clears the wedge instead of repeating it.

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestMCPOAuthFix2StaleDiscoveryClearsAfterLogin is the review's repro: a dial
// whose metadata names issuer A, then a metadata document that names issuer B
// and a stored credential for B, the way a login leaves one. The next call on
// the same connection must use the credential, not refuse it against the cached
// issuer A.
func TestMCPOAuthFix2StaleDiscoveryClearsAfterLogin(t *testing.T) {
	rt := newMCPRuntimeAuth(t)
	mcp := newMCPRuntimeMCP(t)
	def := mcp.definition(rt.as)
	const issuerA = "https://issuer-a.example"
	const issuerB = "https://issuer-b.example"

	// The metadata document names issuer A, and the stored credential is for A.
	rt.as.issuer = issuerA
	mcp.requireBearer = "at_a"
	rt.as.tokenReply = func(w http.ResponseWriter, _ url.Values) {
		writeJSON(w, map[string]any{"access_token": "at_a", "token_type": "Bearer", "expires_in": 3600})
	}
	if err := saveMCPAuthEntry(def.Name, def.URL, mcpAuthEntry{
		ClientID:      "ci_1",
		Issuer:        issuerA,
		TokenEndpoint: rt.as.srv.URL + "/token",
		AccessToken:   "at_old",
		RefreshToken:  "rt_1",
		ExpiresAt:     time.Now().Add(-time.Hour).Unix(),
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := DialMCPHTTP(ctx, def)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = client.Close() }()
	if _, err := client.ListTools(ctx); err != nil {
		t.Fatalf("first call: %v", err)
	}

	// The metadata moves to issuer B, and a login stores a credential for B.
	// Its token is expired, so the next call must refresh it rather than take
	// the still-good shortcut.
	rt.as.issuer = issuerB
	mcp.requireBearer = "at_b"
	rt.as.tokenReply = func(w http.ResponseWriter, _ url.Values) {
		writeJSON(w, map[string]any{"access_token": "at_b", "token_type": "Bearer", "expires_in": 3600})
	}
	if err := saveMCPAuthEntry(def.Name, def.URL, mcpAuthEntry{
		ClientID:      "ci_1",
		Issuer:        issuerB,
		TokenEndpoint: rt.as.srv.URL + "/token",
		AccessToken:   "at_stale_b",
		RefreshToken:  "rt_b",
		ExpiresAt:     time.Now().Add(-time.Hour).Unix(),
	}); err != nil {
		t.Fatal(err)
	}

	// The same connection: this is what the pool host holds across a session.
	if _, err := client.ListTools(ctx); err != nil {
		t.Fatalf("call after re-login: %v (the cached discovery wedged the connection)", err)
	}
}

// TestMCPOAuthFix2GenuineMismatchStillRefused proves the fix does not weaken the
// issuer guard: a stored credential for an authorization server that the
// metadata never names is still refused with the login prompt.
func TestMCPOAuthFix2GenuineMismatchStillRefused(t *testing.T) {
	rt := newMCPRuntimeAuth(t)
	mcp := newMCPRuntimeMCP(t)
	def := mcp.definition(rt.as)
	rt.as.issuer = "https://issuer-a.example"
	if err := saveMCPAuthEntry(def.Name, def.URL, mcpAuthEntry{
		ClientID:      "ci_1",
		Issuer:        "https://issuer-elsewhere.example",
		TokenEndpoint: rt.as.srv.URL + "/token",
		AccessToken:   "at_old",
		RefreshToken:  "rt_1",
		ExpiresAt:     time.Now().Add(-time.Hour).Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := DialMCPHTTP(ctx, def)
	if err == nil {
		t.Fatal("dial = nil, want the login prompt for a mismatched credential")
	}
	if !strings.Contains(err.Error(), "run dm mcp login demo") {
		t.Errorf("error %q does not carry the login remedy", err)
	}
	rt.as.mu.Lock()
	n := rt.as.tokenCount
	rt.as.mu.Unlock()
	if n != 0 {
		t.Errorf("token POSTs = %d, want none for a mismatched credential", n)
	}
}

// TestMCPOAuthFix2NoResolvePerRequest proves the fix re-resolves only when the
// stored credential's issuer or endpoint changes, not on every request: a
// stable store and a stable document cost one discovery for the connection.
func TestMCPOAuthFix2NoResolvePerRequest(t *testing.T) {
	rt := newMCPRuntimeAuth(t)
	mcp := newMCPRuntimeMCP(t)
	def := mcp.definition(rt.as)
	rt.entry(t, def.Name, def.URL, "at_stored", time.Now().Add(time.Hour))

	var fetches atomic.Int32
	inner := rt.as.srv.Config.Handler
	rt.as.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/oauth-authorization-server" {
			fetches.Add(1)
		}
		inner.ServeHTTP(w, r)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := DialMCPHTTP(ctx, def)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	for i := 0; i < 3; i++ {
		if _, err := client.ListTools(ctx); err != nil {
			t.Fatalf("list %d: %v", i, err)
		}
	}
	if got := fetches.Load(); got != 1 {
		t.Errorf("metadata fetches = %d, want 1 for a stable store and document", got)
	}
}

// TestMCPOAuthFix2MovedTokenEndpointClears proves the same wedge clears when the
// token endpoint moves under one issuer: the stored entry names it, so a login
// that stored a credential for the new endpoint must not be refused against the
// cached old one.
func TestMCPOAuthFix2MovedTokenEndpointClears(t *testing.T) {
	rt := newMCPRuntimeAuth(t)
	mcp := newMCPRuntimeMCP(t)
	def := mcp.definition(rt.as)
	rt.as.tokenReply = func(w http.ResponseWriter, _ url.Values) {
		writeJSON(w, map[string]any{"access_token": "at_1", "token_type": "Bearer", "expires_in": 3600})
	}
	if err := saveMCPAuthEntry(def.Name, def.URL, mcpAuthEntry{
		ClientID:      "ci_1",
		Issuer:        rt.as.srv.URL,
		TokenEndpoint: rt.as.srv.URL + "/token",
		AccessToken:   "at_old",
		RefreshToken:  "rt_1",
		ExpiresAt:     time.Now().Add(-time.Hour).Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := DialMCPHTTP(ctx, def)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = client.Close() }()
	if _, err := client.ListTools(ctx); err != nil {
		t.Fatalf("first call: %v", err)
	}

	// The document now names another token endpoint, and a login stored a
	// credential for it.
	rt.as.mu.Lock()
	rt.as.tokenPath = "/token2"
	rt.as.mu.Unlock()
	if err := saveMCPAuthEntry(def.Name, def.URL, mcpAuthEntry{
		ClientID:      "ci_1",
		Issuer:        rt.as.srv.URL,
		TokenEndpoint: rt.as.srv.URL + "/token2",
		AccessToken:   "at_stale2",
		RefreshToken:  "rt_2",
		ExpiresAt:     time.Now().Add(-time.Hour).Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ListTools(ctx); err != nil {
		t.Fatalf("call after the token endpoint moved: %v (the cached discovery wedged the connection)", err)
	}
	rt.as.mu.Lock()
	form := rt.as.lastToken
	rt.as.mu.Unlock()
	if form.Get("refresh_token") != "rt_2" {
		t.Errorf("refresh_token = %q, want rt_2 at the moved endpoint", form.Get("refresh_token"))
	}
}

// TestMCPOAuthFix2RealLoginClearsTheWedge is the review's scenario end to end:
// a connection resolved against issuer A, the metadata and a real login moving
// to issuer B, then the next call on the same connection. The login the error
// names must be the remedy that clears it.
func TestMCPOAuthFix2RealLoginClearsTheWedge(t *testing.T) {
	rt := newMCPRuntimeAuth(t)
	mcp := newMCPRuntimeMCP(t)
	def := mcp.definition(rt.as)
	const issuerA = "https://issuer-a.example"
	const issuerB = "https://issuer-b.example"

	rt.as.issuer = issuerA
	rt.as.tokenReply = func(w http.ResponseWriter, _ url.Values) {
		writeJSON(w, map[string]any{"access_token": "at_a", "token_type": "Bearer", "expires_in": 3600})
	}
	if err := saveMCPAuthEntry(def.Name, def.URL, mcpAuthEntry{
		ClientID:      "ci_1",
		Issuer:        issuerA,
		TokenEndpoint: rt.as.srv.URL + "/token",
		AccessToken:   "at_old",
		RefreshToken:  "rt_1",
		ExpiresAt:     time.Now().Add(-time.Hour).Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := DialMCPHTTP(ctx, def)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = client.Close() }()
	if _, err := client.ListTools(ctx); err != nil {
		t.Fatalf("first call: %v", err)
	}

	// The metadata moves, and the operator signs in again: a real login, with
	// the callback the fake browser drives.
	rt.as.issuer = issuerB
	rt.as.tokenReply = nil
	if err := saveMCPAuthEntry(def.Name, def.URL, mcpAuthEntry{
		ClientID:      "ci_1",
		Issuer:        issuerA,
		TokenEndpoint: rt.as.srv.URL + "/token",
		AccessToken:   "at_a",
		RefreshToken:  "rt_1",
		ExpiresAt:     time.Now().Add(-time.Hour).Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	opts := MCPLoginOptions{OpenBrowser: rt.as.driveBrowser(nil), Timeout: 5 * time.Second}
	loginErr := MCPOAuthLogin(context.Background(), def, opts)
	if loginErr != nil {
		// The response states that a login must still be possible; the
		// legitimate outcome is a stored credential for issuer B.
		t.Fatalf("the login the error names does not work: %v", loginErr)
	}
	e, ok := mcpAuthEntryFor(def)
	if !ok || e.Issuer != issuerB {
		t.Fatalf("stored issuer = %q, want %q after the re-login", e.Issuer, issuerB)
	}
	// An hour later: the access token the login stored has expired, so the next
	// call has to refresh at the new issuer. This is the state the wedge was
	// found in.
	e.ExpiresAt = time.Now().Add(-time.Hour).Unix()
	if err := saveMCPAuthEntry(def.Name, def.URL, e); err != nil {
		t.Fatal(err)
	}

	// The next call on the same connection, the one the pool host holds.
	if _, err := client.ListTools(ctx); err != nil {
		t.Fatalf("call after a real re-login: %v (the cached discovery wedged the connection)", err)
	}
}
