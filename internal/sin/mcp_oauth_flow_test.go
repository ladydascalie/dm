package sin

// The sign-in flow and its refresh, against an httptest authorization server
// that implements registration, authorize and token. The browser is a fake that
// calls the callback the way a browser would, so no test opens a window and
// every step is proved over real HTTP.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// mcpLoginAS is one authorization server with registration, authorize and token
// endpoints. Every request it receives is recorded so a test can assert on the
// client authentication and the form it sent.
type mcpLoginAS struct {
	t   *testing.T
	srv *httptest.Server

	mu sync.Mutex
	// lastToken is the form and headers of the last token request.
	lastToken url.Values
	lastAuth  string
	// registrations is every registration request body.
	registrations []map[string]any
	// tokenCount counts token requests, so a test proves no refresh happened.
	tokenCount int

	// tokenReply is what the token endpoint answers. Zero means the happy
	// reply: an access token, a refresh token and an hour.
	tokenReply func(w http.ResponseWriter, form url.Values)
	// authMethods is token_endpoint_auth_methods_supported.
	authMethods []string
	// issuer is the issuer the metadata document names. Empty is the server's
	// own URL.
	issuer string
	// noRegistration drops registration_endpoint from the metadata.
	noRegistration bool
	// noDocument makes every well-known path 404.
	noDocument bool
	// scope is scopes_supported in the metadata.
	scope []string
	// grants is grant_types_supported.
	grants []string
	// tokenPath is the token endpoint's path, so a test can move it. Empty is
	// /token.
	tokenPath string
}

// newMCPLoginAS starts the authorization server and points the state directory
// at a temp dir with it.
func newMCPLoginAS(t *testing.T) *mcpLoginAS {
	t.Helper()
	mcpAuthHome(t)
	as := &mcpLoginAS{t: t, grants: []string{"authorization_code", "refresh_token"}}
	mux := http.NewServeMux()
	as.srv = httptest.NewServer(mux)
	t.Cleanup(as.srv.Close)

	mux.HandleFunc("/.well-known/oauth-protected-resource", func(w http.ResponseWriter, r *http.Request) {
		if as.noDocument {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, map[string]any{
			"resource":              as.srv.URL,
			"authorization_servers": []string{as.srv.URL},
			"scopes_supported":      as.scope,
		})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		if as.noDocument {
			http.NotFound(w, r)
			return
		}
		issuer := as.issuer
		if issuer == "" {
			issuer = as.srv.URL
		}
		doc := map[string]any{
			"issuer":                                issuer,
			"authorization_endpoint":                as.srv.URL + "/authorize",
			"token_endpoint":                        as.srv.URL + as.tokenEndpointPath(),
			"response_types_supported":              []string{"code"},
			"grant_types_supported":                 as.grants,
			"code_challenge_methods_supported":      []string{"S256"},
			"token_endpoint_auth_methods_supported": as.authMethods,
		}
		if len(as.scope) > 0 {
			doc["scopes_supported"] = as.scope
		}
		if !as.noRegistration {
			doc["registration_endpoint"] = as.srv.URL + "/register"
		}
		writeJSON(w, doc)
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		as.mu.Lock()
		as.registrations = append(as.registrations, body)
		as.mu.Unlock()
		// A registration that asked for a public client gets no secret, as a
		// real authorization server answers: there is nothing to authenticate.
		reply := map[string]any{
			"client_id":     "ci_registered",
			"redirect_uris": body["redirect_uris"],
		}
		if body["token_endpoint_auth_method"] != "none" {
			reply["client_secret"] = "cl_registered"
		}
		writeJSON(w, reply)
	})
	tokenHandler := func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		as.mu.Lock()
		as.lastToken = r.PostForm
		as.lastAuth = r.Header.Get("Authorization")
		as.tokenCount++
		reply := as.tokenReply
		as.mu.Unlock()
		if reply != nil {
			reply(w, r.PostForm)
			return
		}
		writeJSON(w, map[string]any{
			"access_token":  "at_1",
			"token_type":    "Bearer",
			"expires_in":    3600,
			"refresh_token": "rt_1",
			"scope":         "mcp.read",
		})
	}
	// /token is the default endpoint; /token2 exists so a test can move it.
	mux.HandleFunc("/token", tokenHandler)
	mux.HandleFunc("/token2", tokenHandler)
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "the test drives the callback directly", http.StatusNotImplemented)
	})
	return as
}

// writeJSON answers one JSON document.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// server builds one sin server pointing at this authorization server.
func (as *mcpLoginAS) server(oauth *MCPOAuth) MCPServer {
	return MCPServer{Name: "demo", Enabled: true, URL: as.srv.URL, OAuth: oauth}
}

// driveBrowser is the fake browser: it reads the authorization URL the flow
// printed, takes the state it sent, and calls the callback the way a browser
// would. modify, when set, edits the callback query before it is sent.
func (as *mcpLoginAS) driveBrowser(modify func(q url.Values)) func(authURL string) error {
	return func(authURL string) error {
		u, err := url.Parse(authURL)
		if err != nil {
			return err
		}
		q := u.Query()
		redirect, err := url.Parse(q.Get("redirect_uri"))
		if err != nil {
			return err
		}
		cb := redirect.Query()
		cb.Set("code", "code_1")
		cb.Set("state", q.Get("state"))
		if modify != nil {
			modify(cb)
		}
		callback := *redirect
		callback.RawQuery = cb.Encode()
		go func() {
			res, err := http.Get(callback.String())
			if err == nil {
				_ = res.Body.Close()
			}
		}()
		return nil
	}
}

// TestMCPOAuthLoginHappyPath proves the whole flow: registration, the printed
// URL, the callback, the token exchange, and the stored entry.
func TestMCPOAuthLoginHappyPath(t *testing.T) {
	as := newMCPLoginAS(t)
	as.scope = []string{"mcp.read", "mcp.write"}

	var out strings.Builder
	var seenURL string
	opts := MCPLoginOptions{
		Out: &out,
		OpenBrowser: func(u string) error {
			seenURL = u
			return as.driveBrowser(nil)(u)
		},
		Timeout: 5 * time.Second,
	}
	if err := MCPOAuthLogin(context.Background(), as.server(&MCPOAuth{}), opts); err != nil {
		t.Fatalf("login: %v", err)
	}

	// The authorization URL carries every parameter the brief names, and the
	// verifier is not in it.
	u, err := url.Parse(seenURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("response_type") != "code" {
		t.Errorf("response_type = %q, want code", q.Get("response_type"))
	}
	if q.Get("client_id") != "ci_registered" {
		t.Errorf("client_id = %q, want the registered one", q.Get("client_id"))
	}
	if q.Get("code_challenge_method") != "S256" {
		t.Errorf("code_challenge_method = %q, want S256", q.Get("code_challenge_method"))
	}
	if q.Get("code_challenge") == "" {
		t.Error("code_challenge is empty")
	}
	if q.Get("state") == "" {
		t.Error("state is empty")
	}
	if q.Get("scope") != "mcp.read mcp.write" {
		t.Errorf("scope = %q, want the advertised scopes space separated", q.Get("scope"))
	}
	if q.Get("resource") != as.srv.URL {
		t.Errorf("resource = %q, want the validated resource", q.Get("resource"))
	}
	if strings.Contains(seenURL, "code_verifier") {
		t.Errorf("the authorization URL carries the verifier: %s", seenURL)
	}

	// The printed output names the URL and the signed-in line, and carries no
	// token.
	printed := out.String()
	if !strings.Contains(printed, "open this URL to sign in to demo") {
		t.Errorf("output does not print the URL:\n%s", printed)
	}
	if !strings.Contains(printed, "signed in to demo as mcp.read") {
		t.Errorf("output does not print the signed-in line:\n%s", printed)
	}
	for _, secret := range []string{"at_1", "rt_1", "cl_registered"} {
		if strings.Contains(printed, secret) {
			t.Errorf("output carries the secret %q:\n%s", secret, printed)
		}
	}

	// The token request carried the code, the verifier and the resource, and
	// used "none" because the block names no secret.
	as.mu.Lock()
	form, auth := as.lastToken, as.lastAuth
	as.mu.Unlock()
	if form.Get("grant_type") != "authorization_code" {
		t.Errorf("grant_type = %q", form.Get("grant_type"))
	}
	if form.Get("code") != "code_1" {
		t.Errorf("code = %q", form.Get("code"))
	}
	if form.Get("code_verifier") == "" {
		t.Error("the token request carries no code_verifier")
	}
	if form.Get("redirect_uri") == "" {
		t.Error("the token request carries no redirect_uri")
	}
	if form.Get("resource") != as.srv.URL {
		t.Errorf("resource = %q, want the validated resource", form.Get("resource"))
	}
	if form.Get("client_id") != "ci_registered" {
		t.Errorf("client_id = %q, want the registered one", form.Get("client_id"))
	}
	if auth != "" {
		t.Errorf("a client with no secret sent an Authorization header: %q", auth)
	}

	// The entry is stored with the registration, the redirect URI it was made
	// for, the endpoints and the tokens, and no pending state is left.
	f, err := loadMCPAuth()
	if err != nil {
		t.Fatal(err)
	}
	e, ok := f.entry("demo", as.srv.URL)
	if !ok {
		t.Fatal("no entry after the login")
	}
	if e.AccessToken != "at_1" || e.RefreshToken != "rt_1" {
		t.Errorf("tokens = %q / %q, want the exchange's", e.AccessToken, e.RefreshToken)
	}
	if e.ClientID != "ci_registered" {
		t.Errorf("client id = %q, want the registration's", e.ClientID)
	}
	if e.ClientSecret != "" {
		t.Errorf("client secret = %q, want none for a public client", e.ClientSecret)
	}
	if e.RedirectURI == "" || !strings.Contains(e.RedirectURI, "/callback") {
		t.Errorf("redirect URI = %q, want the callback URI", e.RedirectURI)
	}
	if e.Issuer != as.srv.URL {
		t.Errorf("issuer = %q, want %q", e.Issuer, as.srv.URL)
	}
	if e.TokenEndpoint != as.srv.URL+"/token" {
		t.Errorf("token endpoint = %q", e.TokenEndpoint)
	}
	if e.Scope != "mcp.read" {
		t.Errorf("scope = %q, want the granted one", e.Scope)
	}
	if e.ExpiresAt == 0 {
		t.Error("expires_at = 0, want the stated lifetime")
	}
	if e.Pending != nil {
		t.Errorf("pending = %+v, want it cleared", e.Pending)
	}

	// The registrationasked for what the brief names, with the callback URI.
	as.mu.Lock()
	regs := as.registrations
	as.mu.Unlock()
	if len(regs) != 1 {
		t.Fatalf("registrations = %d, want 1", len(regs))
	}
	reg := regs[0]
	if reg["client_name"] != "sin" {
		t.Errorf("client_name = %v, want sin by default", reg["client_name"])
	}
	if reg["token_endpoint_auth_method"] != "none" {
		t.Errorf("token_endpoint_auth_method = %v, want none", reg["token_endpoint_auth_method"])
	}
	if uris, _ := reg["redirect_uris"].([]any); len(uris) != 1 || !strings.Contains(uris[0].(string), "/callback") {
		t.Errorf("redirect_uris = %v, want the callback URI", reg["redirect_uris"])
	}
	for field, want := range map[string]string{
		"grant_types":    "authorization_code",
		"response_types": "code",
	} {
		list, _ := reg[field].([]any)
		found := false
		for _, v := range list {
			if v == want {
				found = true
			}
		}
		if !found {
			t.Errorf("%s = %v, want it to carry %q", field, reg[field], want)
		}
	}
}

// TestMCPOAuthLoginStateMismatch proves a callback with the wrong state is
// refused without ending the wait, and a later good callback still signs in.
func TestMCPOAuthLoginStateMismatch(t *testing.T) {
	as := newMCPLoginAS(t)
	opts := MCPLoginOptions{
		OpenBrowser: func(authURL string) error {
			// First a wrong state, then the right one: a wrong state must not
			// kill the login.
			if err := as.driveBrowser(func(q url.Values) { q.Set("state", "wrong-state") })(authURL); err != nil {
				return err
			}
			time.Sleep(50 * time.Millisecond)
			return as.driveBrowser(nil)(authURL)
		},
		Timeout: 5 * time.Second,
	}
	if err := MCPOAuthLogin(context.Background(), as.server(&MCPOAuth{}), opts); err != nil {
		t.Fatalf("login = %v, want the good callback to still sign in", err)
	}
	if _, ok := storeEntry(t, "demo", as.srv.URL); !ok {
		t.Error("no entry after the login")
	}

	// A login with only a wrong-state callback never stores anything, and ends
	// on the timeout.
	as2 := newMCPLoginAS(t)
	opts2 := MCPLoginOptions{
		OpenBrowser: as2.driveBrowser(func(q url.Values) { q.Set("state", "wrong-state") }),
		Timeout:     200 * time.Millisecond,
	}
	err := MCPOAuthLogin(context.Background(), as2.server(&MCPOAuth{}), opts2)
	if err == nil {
		t.Fatal("login = nil, want a timeout refusal")
	}
	if !strings.Contains(err.Error(), "no sign-in callback within the login timeout") {
		t.Errorf("refusal %q does not name the timeout", err)
	}
	if _, ok := storeEntry(t, "demo", as2.srv.URL); ok {
		t.Error("a login that never got a good callback stored an entry")
	}
}

// storeEntry reads one server's entry out of the store.
func storeEntry(t *testing.T, name, serverURL string) (mcpAuthEntry, bool) {
	t.Helper()
	f, err := loadMCPAuth()
	if err != nil {
		t.Fatal(err)
	}
	return f.entry(name, serverURL)
}

// TestMCPOAuthLoginWrongCallbackPath proves a request at another path is ignored
// and the login goes on to serve the callback that arrives.
func TestMCPOAuthLoginWrongCallbackPath(t *testing.T) {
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
			// A favicon request first: it must not end the wait.
			stray := *redirect
			stray.Path = "/favicon.ico"
			go func() {
				res, err := http.Get(stray.String())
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
		t.Fatalf("login = %v, want the wrong path ignored and the login served", err)
	}
	if _, ok := storeEntry(t, "demo", as.srv.URL); !ok {
		t.Error("no entry after the login")
	}
}

// TestMCPOAuthLoginErrorCallback proves an error callback is refused with the
// server's own code and description, and stores nothing.
func TestMCPOAuthLoginErrorCallback(t *testing.T) {
	as := newMCPLoginAS(t)
	opts := MCPLoginOptions{
		OpenBrowser: as.driveBrowser(func(q url.Values) {
			q.Del("code")
			q.Set("error", "access_denied")
			q.Set("error_description", "The user refused the sign-in")
		}),
		Timeout: 5 * time.Second,
	}
	err := MCPOAuthLogin(context.Background(), as.server(&MCPOAuth{}), opts)
	if err == nil {
		t.Fatal("login = nil, want the server's refusal")
	}
	for _, want := range []string{"access_denied", "The user refused the sign-in"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q does not carry %q", err, want)
		}
	}
	if _, ok := storeEntry(t, "demo", as.srv.URL); ok {
		t.Error("an error callback stored an entry")
	}
	// A refused login leaves no pending state behind.
	if e, ok := storeEntry(t, "demo", as.srv.URL); ok && e.Pending != nil {
		t.Errorf("pending = %+v, want it cleared", e.Pending)
	}
}

// TestMCPOAuthLoginIssMismatch proves a callback whose iss names another
// authorization server is refused.
func TestMCPOAuthLoginIssMismatch(t *testing.T) {
	as := newMCPLoginAS(t)
	opts := MCPLoginOptions{
		OpenBrowser: as.driveBrowser(func(q url.Values) { q.Set("iss", "https://another.example") }),
		Timeout:     5 * time.Second,
	}
	err := MCPOAuthLogin(context.Background(), as.server(&MCPOAuth{}), opts)
	if err == nil {
		t.Fatal("login = nil, want an iss mismatch refusal")
	}
	if !strings.Contains(err.Error(), "does not match the authorization server") {
		t.Errorf("refusal %q does not name the iss rule", err)
	}
	if _, ok := storeEntry(t, "demo", as.srv.URL); ok {
		t.Error("an iss mismatch stored an entry")
	}

	// A callback that carries the right iss against an issuer whose document
	// names a trailing slash still passes.
	as2 := newMCPLoginAS(t)
	as2.issuer = as2.srv.URL + "/"
	opts2 := MCPLoginOptions{
		OpenBrowser: as2.driveBrowser(func(q url.Values) { q.Set("iss", as2.srv.URL) }),
		Timeout:     5 * time.Second,
	}
	if err := MCPOAuthLogin(context.Background(), as2.server(&MCPOAuth{}), opts2); err != nil {
		t.Errorf("a trailing slash on the issuer refused a good callback: %v", err)
	}
}

// TestMCPOAuthLoginNoRegistration proves a server with no registration_endpoint
// is refused without a clientId and works with one.
func TestMCPOAuthLoginNoRegistration(t *testing.T) {
	as := newMCPLoginAS(t)
	as.noRegistration = true
	as.authMethods = []string{"none"}
	opts := MCPLoginOptions{OpenBrowser: as.driveBrowser(nil), Timeout: 5 * time.Second}

	err := MCPOAuthLogin(context.Background(), as.server(&MCPOAuth{}), opts)
	if err == nil {
		t.Fatal("login = nil, want a refusal naming clientId")
	}
	if !strings.Contains(err.Error(), "registration_endpoint") {
		t.Errorf("refusal %q does not name the missing endpoint", err)
	}
	if !strings.Contains(err.Error(), "clientId") {
		t.Errorf("refusal %q does not name the clientId key", err)
	}
	if _, ok := storeEntry(t, "demo", as.srv.URL); ok {
		t.Error("a refused login stored an entry")
	}

	// The same server with a configured clientId signs in, and never registers.
	if err := MCPOAuthLogin(context.Background(), as.server(&MCPOAuth{ClientID: "ci_pre"}), opts); err != nil {
		t.Fatalf("login with a clientId = %v", err)
	}
	e, ok := storeEntry(t, "demo", as.srv.URL)
	if !ok {
		t.Fatal("no entry after the login")
	}
	if e.ClientID != "ci_pre" {
		t.Errorf("client id = %q, want the configured one", e.ClientID)
	}
	if e.ClientSecret != "" {
		t.Errorf("client secret = %q, want a definition's secret not stored", e.ClientSecret)
	}
	as.mu.Lock()
	regs := len(as.registrations)
	as.mu.Unlock()
	if regs != 0 {
		t.Errorf("registrations = %d, want none with a configured clientId", regs)
	}
}

// TestMCPOAuthLoginAuthMethods proves the client authentication method follows
// what the server advertises: client_secret_basic first, then
// client_secret_post, and a server that advertises neither is refused.
func TestMCPOAuthLoginAuthMethods(t *testing.T) {
	cases := []struct {
		name      string
		supported []string
		want      string
	}{
		{"basic preferred", []string{"client_secret_post", "client_secret_basic"}, "client_secret_basic"},
		{"post when only post", []string{"client_secret_post"}, "client_secret_post"},
		{"basic when only basic", []string{"client_secret_basic"}, "client_secret_basic"},
		{"none advertised", nil, "client_secret_basic"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			as := newMCPLoginAS(t)
			as.authMethods = tc.supported
			opts := MCPLoginOptions{
				OpenBrowser: as.driveBrowser(nil),
				Timeout:     5 * time.Second,
			}
			block := &MCPOAuth{ClientID: "ci_pre", ClientSecret: "cl_pre"}
			if err := MCPOAuthLogin(context.Background(), as.server(block), opts); err != nil {
				t.Fatalf("login: %v", err)
			}
			as.mu.Lock()
			form, auth := as.lastToken, as.lastAuth
			as.mu.Unlock()
			switch tc.want {
			case "client_secret_basic":
				if auth == "" {
					t.Error("no Authorization header: client_secret_basic was not used")
				}
				want := "Basic " + base64.StdEncoding.EncodeToString([]byte("ci_pre:cl_pre"))
				if auth != want {
					t.Errorf("Authorization = %q, want %q", auth, want)
				}
				if form.Get("client_secret") != "" {
					t.Error("the secret was also sent in the form")
				}
			case "client_secret_post":
				if auth != "" {
					t.Errorf("a client_secret_post server got an Authorization header: %q", auth)
				}
				if form.Get("client_secret") != "cl_pre" {
					t.Errorf("client_secret = %q, want it in the form", form.Get("client_secret"))
				}
			}
			if form.Get("client_id") != "ci_pre" && auth == "" {
				t.Errorf("no client id was sent: %v", form)
			}
		})
	}

	// A server that advertises neither is refused, and the refusal names both.
	as := newMCPLoginAS(t)
	as.authMethods = []string{"private_key_jwt"}
	opts := MCPLoginOptions{OpenBrowser: as.driveBrowser(nil), Timeout: 5 * time.Second}
	err := MCPOAuthLogin(context.Background(), as.server(&MCPOAuth{ClientID: "ci_pre", ClientSecret: "cl_pre"}), opts)
	if err == nil {
		t.Fatal("login = nil, want a refusal for the unsupported methods")
	}
	for _, want := range []string{"client_secret_basic", "client_secret_post"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q does not name %q", err, want)
		}
	}
}

// TestMCPOAuthLoginBadTokenResponse proves a token reply without an access
// token, and one with another token type, are refused.
func TestMCPOAuthLoginBadTokenResponse(t *testing.T) {
	cases := []struct {
		name  string
		reply map[string]any
		want  string
	}{
		{
			"no access token",
			map[string]any{"token_type": "Bearer", "expires_in": 3600},
			"carries no access_token",
		},
		{
			"another token type",
			map[string]any{"access_token": "at_1", "token_type": "DPoP", "expires_in": 3600},
			"is not Bearer",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			as := newMCPLoginAS(t)
			as.tokenReply = func(w http.ResponseWriter, _ url.Values) { writeJSON(w, tc.reply) }
			opts := MCPLoginOptions{OpenBrowser: as.driveBrowser(nil), Timeout: 5 * time.Second}
			err := MCPOAuthLogin(context.Background(), as.server(&MCPOAuth{}), opts)
			if err == nil {
				t.Fatal("login = nil, want a refusal")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("refusal %q does not name %q", err, tc.want)
			}
			if _, ok := storeEntry(t, "demo", as.srv.URL); ok {
				t.Error("a refused token reply stored an entry")
			}
		})
	}
}

// TestMCPOAuthLoginRegistrationReuse proves the registration decision: a stored
// client keyed to the callback URI this login binds is reused with no
// registration POST, and a changed callback port registers again.
func TestMCPOAuthLoginRegistrationReuse(t *testing.T) {
	as := newMCPLoginAS(t)
	// A fixed callback port, so the redirect URI is the same on every run.
	port := freeLoopbackPort(t)
	fixed := "http://127.0.0.1:" + port + "/callback"
	block := &MCPOAuth{CallbackPort: atoiOrZero(port)}
	login := func() {
		t.Helper()
		opts := MCPLoginOptions{OpenBrowser: as.driveBrowser(nil), Timeout: 5 * time.Second}
		if err := MCPOAuthLogin(context.Background(), as.server(block), opts); err != nil {
			t.Fatalf("login: %v", err)
		}
	}
	login()
	as.mu.Lock()
	first := len(as.registrations)
	as.mu.Unlock()
	if first != 1 {
		t.Fatalf("registrations = %d, want 1 on the first login", first)
	}
	e, ok := storeEntry(t, "demo", as.srv.URL)
	if !ok {
		t.Fatal("no entry after the first login")
	}
	if e.RedirectURI != fixed {
		t.Fatalf("stored redirect URI = %q, want %q", e.RedirectURI, fixed)
	}

	// The same callback URI again: the stored client is reused, so no second
	// registration POST.
	login()
	as.mu.Lock()
	second := len(as.registrations)
	as.mu.Unlock()
	if second != first {
		t.Errorf("registrations grew from %d to %d: a stored registration was not reused", first, second)
	}

	// A changed callback port: the registration was made for another URI, so
	// sin registers again.
	other := freeLoopbackPort(t)
	block = &MCPOAuth{CallbackPort: atoiOrZero(other)}
	login()
	as.mu.Lock()
	third := len(as.registrations)
	as.mu.Unlock()
	if third != second+1 {
		t.Errorf("registrations = %d, want %d: a changed callback port must register again", third, second+1)
	}
	e, _ = storeEntry(t, "demo", as.srv.URL)
	if want := "http://127.0.0.1:" + other + "/callback"; e.RedirectURI != want {
		t.Errorf("stored redirect URI = %q, want %q after the change", e.RedirectURI, want)
	}
}

// freeLoopbackPort picks one free loopback port by binding and releasing it, so
// a test can name a port it means to bind again.
func freeLoopbackPort(t *testing.T) string {
	t.Helper()
	ln, err := netListenLoopback()
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := strings.Cut(ln.Addr().String(), ":")
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

// TestMCPOAuthLoginCancelledClearsPending proves a cancelled login closes the
// listener, stores nothing, and leaves no pending state behind.
func TestMCPOAuthLoginCancelledClearsPending(t *testing.T) {
	as := newMCPLoginAS(t)
	ctx, cancel := context.WithCancel(context.Background())
	opts := MCPLoginOptions{
		// The browser never calls back: the test cancels instead.
		OpenBrowser: func(string) error { return nil },
		Timeout:     5 * time.Second,
	}
	done := make(chan error, 1)
	go func() { done <- MCPOAuthLogin(ctx, as.server(&MCPOAuth{}), opts) }()
	// Wait for the pending state to land, so the test cancels while it is there.
	deadline := time.Now().Add(2 * time.Second)
	for {
		if e, ok := storeEntry(t, "demo", as.srv.URL); ok && e.Pending != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the pending state never landed")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	err := <-done
	if err == nil {
		t.Fatal("a cancelled login = nil, want a refusal")
	}
	if !strings.Contains(err.Error(), "cancelled") {
		t.Errorf("refusal %q does not name the cancel", err)
	}
	e, ok := storeEntry(t, "demo", as.srv.URL)
	if ok && e.Pending != nil {
		t.Errorf("pending = %+v, want it cleared on a cancelled login", e.Pending)
	}
	if ok && e.AccessToken != "" {
		t.Errorf("a cancelled login stored a token: %q", e.AccessToken)
	}
}

// TestMCPOAuthRefreshGoodTokenIsReturned proves a token that is still valid is
// returned with no token POST at all.
func TestMCPOAuthRefreshGoodTokenIsReturned(t *testing.T) {
	as := newMCPLoginAS(t)
	const url = "https://mcp.example.test/mcp"
	if err := saveMCPAuthEntry("demo", url, mcpAuthEntry{
		ClientID:    "ci_1",
		AccessToken: "at_good",
		ExpiresAt:   time.Now().Add(time.Hour).Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	dis := resolvedOAuth{TokenEndpoint: as.srv.URL + "/token", Resource: url}
	s := MCPServer{Name: "demo", URL: url, OAuth: &MCPOAuth{}}
	tok, err := mcpOAuthRefresh(context.Background(), s, dis)
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "at_good" {
		t.Errorf("token = %q, want the stored one", tok.AccessToken)
	}
	as.mu.Lock()
	n := as.tokenCount
	as.mu.Unlock()
	if n != 0 {
		t.Errorf("token requests = %d, want none for a valid token", n)
	}
}

// TestMCPOAuthRefreshRotates proves a refresh sends grant_type=refresh_token
// and stores the rotated refresh token the server answered with.
func TestMCPOAuthRefreshRotates(t *testing.T) {
	as := newMCPLoginAS(t)
	as.tokenReply = func(w http.ResponseWriter, _ url.Values) {
		writeJSON(w, map[string]any{
			"access_token":  "at_2",
			"token_type":    "Bearer",
			"expires_in":    3600,
			"refresh_token": "rt_2",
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
	dis := resolvedOAuth{TokenEndpoint: as.srv.URL + "/token", Resource: url}
	s := MCPServer{Name: "demo", URL: url, OAuth: &MCPOAuth{}}
	tok, err := mcpOAuthRefresh(context.Background(), s, dis)
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "at_2" {
		t.Errorf("token = %q, want the refreshed one", tok.AccessToken)
	}
	as.mu.Lock()
	form := as.lastToken
	as.mu.Unlock()
	if form.Get("grant_type") != "refresh_token" {
		t.Errorf("grant_type = %q, want refresh_token", form.Get("grant_type"))
	}
	if form.Get("refresh_token") != "rt_1" {
		t.Errorf("refresh_token = %q, want the stored one", form.Get("refresh_token"))
	}
	e, ok := storeEntry(t, "demo", url)
	if !ok {
		t.Fatal("no entry after the refresh")
	}
	if e.AccessToken != "at_2" {
		t.Errorf("stored access token = %q, want the refreshed one", e.AccessToken)
	}
	if e.RefreshToken != "rt_2" {
		t.Errorf("stored refresh token = %q, want the rotated one", e.RefreshToken)
	}
}

// TestMCPOAuthRefreshKeepsAbsentRefreshToken proves a refresh reply that omits
// the refresh token keeps the stored one, so a server that does not rotate
// stays usable.
func TestMCPOAuthRefreshKeepsAbsentRefreshToken(t *testing.T) {
	as := newMCPLoginAS(t)
	as.tokenReply = func(w http.ResponseWriter, _ url.Values) {
		writeJSON(w, map[string]any{
			"access_token": "at_2",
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
	dis := resolvedOAuth{TokenEndpoint: as.srv.URL + "/token", Resource: url}
	s := MCPServer{Name: "demo", URL: url, OAuth: &MCPOAuth{}}
	if _, err := mcpOAuthRefresh(context.Background(), s, dis); err != nil {
		t.Fatal(err)
	}
	e, ok := storeEntry(t, "demo", url)
	if !ok {
		t.Fatal("no entry after the refresh")
	}
	if e.RefreshToken != "rt_1" {
		t.Errorf("stored refresh token = %q, want the old one kept", e.RefreshToken)
	}
	if e.AccessToken != "at_2" {
		t.Errorf("stored access token = %q, want the refreshed one", e.AccessToken)
	}
}

// TestMCPOAuthRefreshInvalidGrantNamesLogin proves a refresh the server refuses
// with invalid_grant reports the signed-in remedy, so every door prints the same
// command.
func TestMCPOAuthRefreshInvalidGrantNamesLogin(t *testing.T) {
	as := newMCPLoginAS(t)
	as.tokenReply = func(w http.ResponseWriter, _ url.Values) {
		w.WriteHeader(http.StatusBadRequest)
		writeJSON(w, map[string]any{
			"error":             "invalid_grant",
			"error_description": "The refresh token is no longer valid",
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
	dis := resolvedOAuth{TokenEndpoint: as.srv.URL + "/token", Resource: url}
	s := MCPServer{Name: "demo", URL: url, OAuth: &MCPOAuth{}}
	_, err := mcpOAuthRefresh(context.Background(), s, dis)
	if err == nil {
		t.Fatal("refresh = nil, want a refusal")
	}
	if !strings.Contains(err.Error(), "run dm mcp login demo") {
		t.Errorf("refusal %q does not name the login remedy", err)
	}
	if !strings.Contains(err.Error(), "invalid_grant") {
		t.Errorf("refusal %q does not carry the server's code", err)
	}
	// A refused refresh leaves the stored refresh token where it was: the
	// operator may still be able to sign in again with it elsewhere.
	e, ok := storeEntry(t, "demo", url)
	if !ok {
		t.Fatal("no entry after a refused refresh")
	}
	if e.RefreshToken != "rt_1" {
		t.Errorf("stored refresh token = %q, want it kept", e.RefreshToken)
	}
}

// TestMCPOAuthRefreshNoEntryNamesLogin proves a server with no stored entry
// reports the login remedy and makes no token request.
func TestMCPOAuthRefreshNoEntryNamesLogin(t *testing.T) {
	as := newMCPLoginAS(t)
	const url = "https://mcp.example.test/mcp"
	dis := resolvedOAuth{TokenEndpoint: as.srv.URL + "/token", Resource: url}
	s := MCPServer{Name: "demo", URL: url, OAuth: &MCPOAuth{}}
	_, err := mcpOAuthRefresh(context.Background(), s, dis)
	if err == nil {
		t.Fatal("refresh = nil, want a refusal")
	}
	if !strings.Contains(err.Error(), "run dm mcp login demo") {
		t.Errorf("refusal %q does not name the login remedy", err)
	}
	as.mu.Lock()
	n := as.tokenCount
	as.mu.Unlock()
	if n != 0 {
		t.Errorf("token requests = %d, want none with no stored entry", n)
	}
}

// TestMCPOAuthRefresh5xxIsAnOrdinaryError proves a 5xx from the token endpoint
// is an ordinary error: it names the status and never the login remedy, because
// signing in again would not fix a server that is down.
func TestMCPOAuthRefresh5xxIsAnOrdinaryError(t *testing.T) {
	as := newMCPLoginAS(t)
	as.tokenReply = func(w http.ResponseWriter, _ url.Values) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("upstream is down"))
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
	dis := resolvedOAuth{TokenEndpoint: as.srv.URL + "/token", Resource: url}
	s := MCPServer{Name: "demo", URL: url, OAuth: &MCPOAuth{}}
	_, err := mcpOAuthRefresh(context.Background(), s, dis)
	if err == nil {
		t.Fatal("refresh = nil, want an error")
	}
	if !strings.Contains(err.Error(), "500") {
		t.Errorf("error %q does not name the status", err)
	}
	if strings.Contains(err.Error(), "dm mcp login") {
		t.Errorf("error %q names the login remedy for a 5xx", err)
	}
}

// TestMCPOAuthLogout proves a logout removes the entry, and a logout with none
// is a success.
func TestMCPOAuthLogout(t *testing.T) {
	mcpAuthHome(t)
	const url = "https://mcp.example.test/mcp"
	s := MCPServer{Name: "demo", URL: url, OAuth: &MCPOAuth{}}
	if MCPOAuthSignedIn(s) {
		t.Error("signed in with no entry")
	}
	if err := MCPOAuthLogout(s); err != nil {
		t.Errorf("logout with no entry = %v, want nil", err)
	}
	if err := saveMCPAuthEntry("demo", url, mcpAuthSample()); err != nil {
		t.Fatal(err)
	}
	if !MCPOAuthSignedIn(s) {
		t.Error("not signed in with an entry")
	}
	if err := MCPOAuthLogout(s); err != nil {
		t.Fatal(err)
	}
	if _, ok := storeEntry(t, "demo", url); ok {
		t.Error("the entry survived its logout")
	}
	if MCPOAuthSignedIn(s) {
		t.Error("still signed in after the logout")
	}
	// A stdio server is refused: a logout has no credential to drop.
	if err := MCPOAuthLogout(MCPServer{Name: "stdio", Command: "x"}); err == nil {
		t.Error("logout of a stdio server = nil, want a refusal")
	}
}

// TestMCPOAuthLoginStdioRefused proves a stdio server and a server with no
// oauth block are refused by name.
func TestMCPOAuthLoginStdioRefused(t *testing.T) {
	mcpAuthHome(t)
	if err := MCPOAuthLogin(context.Background(), MCPServer{Name: "stdio", Command: "x"}, MCPLoginOptions{}); err == nil {
		t.Error("login of a stdio server = nil, want a refusal")
	} else if !strings.Contains(err.Error(), "HTTP only") {
		t.Errorf("refusal %q does not name the transport rule", err)
	}
	if err := MCPOAuthLogin(context.Background(), MCPServer{Name: "plain", URL: "https://e.test"}, MCPLoginOptions{}); err == nil {
		t.Error("login of a server with no oauth block = nil, want a refusal")
	} else if !strings.Contains(err.Error(), "no oauth block") {
		t.Errorf("refusal %q does not name the missing block", err)
	}
}

// TestMCPOAuthLoginCallbackPortBusy proves a callbackPort that cannot be bound
// is an error naming the port.
func TestMCPOAuthLoginCallbackPortBusy(t *testing.T) {
	as := newMCPLoginAS(t)
	// A listener already on one port is the busy port: a second bind fails.
	busy, err := netListenLoopback()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = busy.Close() }()
	port := busy.Addr().(interface{ String() string }).String()
	_, port, _ = strings.Cut(port, ":")
	opts := MCPLoginOptions{OpenBrowser: as.driveBrowser(nil), Timeout: 2 * time.Second}
	err = MCPOAuthLogin(context.Background(), as.server(&MCPOAuth{CallbackPort: atoiOrZero(port)}), opts)
	if err == nil {
		t.Fatal("login = nil, want a busy-port refusal")
	}
	if !strings.Contains(err.Error(), "cannot be bound") {
		t.Errorf("refusal %q does not name the bind rule", err)
	}
	if !strings.Contains(err.Error(), port) {
		t.Errorf("refusal %q does not name the port %s", err, port)
	}
}

// TestMCPOAuthLoginScopeFromBlock proves the block's own scope wins over the
// advertised one, and the advertised one is used when the block names none.
func TestMCPOAuthLoginScopeFromBlock(t *testing.T) {
	as := newMCPLoginAS(t)
	as.scope = []string{"adv.a", "adv.b"}
	var seen string
	opts := MCPLoginOptions{
		OpenBrowser: func(u string) error {
			parsed, err := url.Parse(u)
			if err != nil {
				return err
			}
			seen = parsed.Query().Get("scope")
			return as.driveBrowser(nil)(u)
		},
		Timeout: 5 * time.Second,
	}
	if err := MCPOAuthLogin(context.Background(), as.server(&MCPOAuth{Scope: "block.a block.b"}), opts); err != nil {
		t.Fatalf("login: %v", err)
	}
	if seen != "block.a block.b" {
		t.Errorf("scope = %q, want the block's own", seen)
	}

	as2 := newMCPLoginAS(t)
	as2.scope = []string{"adv.a", "adv.b"}
	seen = ""
	opts2 := MCPLoginOptions{
		OpenBrowser: func(u string) error {
			parsed, _ := url.Parse(u)
			seen = parsed.Query().Get("scope")
			return as2.driveBrowser(nil)(u)
		},
		Timeout: 5 * time.Second,
	}
	if err := MCPOAuthLogin(context.Background(), as2.server(&MCPOAuth{}), opts2); err != nil {
		t.Fatalf("login: %v", err)
	}
	if seen != "adv.a adv.b" {
		t.Errorf("scope = %q, want the advertised scopes space separated", seen)
	}
}

// TestMCPOAuthLoginSecretResolves proves a definition's !command clientSecret
// resolves the way a header's does, reaches the token endpoint, and never
// reaches the printed output or the store.
func TestMCPOAuthLoginSecretResolves(t *testing.T) {
	as := newMCPLoginAS(t)
	as.authMethods = []string{"client_secret_post"}
	var out strings.Builder
	block := &MCPOAuth{ClientID: "ci_pre", ClientSecret: "!printf 'cl_from_command'"}
	opts := MCPLoginOptions{
		Out:         &out,
		OpenBrowser: as.driveBrowser(nil),
		Timeout:     5 * time.Second,
	}
	if err := MCPOAuthLogin(context.Background(), as.server(block), opts); err != nil {
		t.Fatalf("login: %v", err)
	}
	as.mu.Lock()
	form := as.lastToken
	as.mu.Unlock()
	if form.Get("client_secret") != "cl_from_command" {
		t.Errorf("client_secret = %q, want the command's output", form.Get("client_secret"))
	}
	if strings.Contains(out.String(), "cl_from_command") {
		t.Errorf("the printed output carries the resolved secret:\n%s", out.String())
	}
	e, ok := storeEntry(t, "demo", as.srv.URL)
	if !ok {
		t.Fatal("no entry after the login")
	}
	if e.ClientSecret != "" {
		t.Errorf("stored client secret = %q, want a definition's secret not stored", e.ClientSecret)
	}
}

// TestMCPOAuthLoginKeepsSignedInEntryAcrossLogins proves the store keeps one
// entry per server: a second login replaces it rather than adding one.
func TestMCPOAuthLoginKeepsOneEntryPerServer(t *testing.T) {
	as := newMCPLoginAS(t)
	opts := MCPLoginOptions{OpenBrowser: as.driveBrowser(nil), Timeout: 5 * time.Second}
	for i := 0; i < 2; i++ {
		if err := MCPOAuthLogin(context.Background(), as.server(&MCPOAuth{}), opts); err != nil {
			t.Fatalf("login %d: %v", i, err)
		}
	}
	f, err := loadMCPAuth()
	if err != nil {
		t.Fatal(err)
	}
	if len(f.entries) != 1 {
		t.Errorf("entries = %d, want one per server: %v", len(f.entries), keysOf(f.entries))
	}
}

// TestMCPOAuthLoginSignedInLineNamesTheExpiry proves the printed line carries
// the expiry when the server states one, and omits it when it does not.
func TestMCPOAuthLoginSignedInLineNamesTheExpiry(t *testing.T) {
	as := newMCPLoginAS(t)
	var out strings.Builder
	opts := MCPLoginOptions{Out: &out, OpenBrowser: as.driveBrowser(nil), Timeout: 5 * time.Second}
	if err := MCPOAuthLogin(context.Background(), as.server(&MCPOAuth{}), opts); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "expires ") {
		t.Errorf("the signed-in line names no expiry:\n%s", out.String())
	}

	as2 := newMCPLoginAS(t)
	as2.tokenReply = func(w http.ResponseWriter, _ url.Values) {
		writeJSON(w, map[string]any{"access_token": "at_1", "token_type": "Bearer"})
	}
	out.Reset()
	opts2 := MCPLoginOptions{Out: &out, OpenBrowser: as2.driveBrowser(nil), Timeout: 5 * time.Second}
	if err := MCPOAuthLogin(context.Background(), as2.server(&MCPOAuth{}), opts2); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "expires ") {
		t.Errorf("the signed-in line names an expiry the server never stated:\n%s", out.String())
	}
}

// TestMCPOAuthLoginSignedInReadsTheStore proves the CLI's "was there anything to
// log out of" question reads the store the login wrote.
func TestMCPOAuthLoginSignedInReadsTheStore(t *testing.T) {
	as := newMCPLoginAS(t)
	s := as.server(&MCPOAuth{})
	if MCPOAuthSignedIn(s) {
		t.Error("signed in before any login")
	}
	opts := MCPLoginOptions{OpenBrowser: as.driveBrowser(nil), Timeout: 5 * time.Second}
	if err := MCPOAuthLogin(context.Background(), s, opts); err != nil {
		t.Fatal(err)
	}
	if !MCPOAuthSignedIn(s) {
		t.Error("not signed in after a login")
	}
}

// TestMCPOAuthLoginFindingAServer proves the door's lookup finds one server by
// name out of sin's file.
func TestMCPOAuthLoginFindingAServer(t *testing.T) {
	servers := []MCPServer{{Name: "a"}, {Name: "b"}}
	cfg := MCPConfig{File: "sin-mcp.json", Servers: servers}
	if s, ok := FindMCPServer(cfg, "b"); !ok || s.Name != "b" {
		t.Errorf("FindMCPServer(b) = %+v, %v", s, ok)
	}
	if _, ok := FindMCPServer(cfg, "nope"); ok {
		t.Error("FindMCPServer(nope) found a server")
	}
}

// TestMCPOAuthFlowNoBrowserNeeded proves a nil OpenBrowser is not a panic and
// not an error by itself: the printed URL is the whole fallback, so the login
// still waits for a callback that arrives over the printed listener.
func TestMCPOAuthFlowNoBrowserNeeded(t *testing.T) {
	as := newMCPLoginAS(t)
	var out strings.Builder
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	err := MCPOAuthLogin(ctx, as.server(&MCPOAuth{}), MCPLoginOptions{Out: &out, Timeout: 5 * time.Second})
	if err == nil {
		t.Fatal("a login with no callback = nil, want the timeout")
	}
	if !strings.Contains(err.Error(), "no sign-in callback within the login timeout") {
		t.Errorf("refusal %q does not name the timeout, so the flow did something else", err)
	}
	// The URL reached the writer, which is all a nil hook leaves the operator.
	if !strings.Contains(out.String(), "open this URL to sign in to demo") {
		t.Errorf("the flow printed no URL with a nil OpenBrowser:\n%s", out.String())
	}
	// The URL's redirect_uri names the listener that was bound.
	line := ""
	for _, row := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(row, "http") {
			line = row
		}
	}
	u, parseErr := url.Parse(line)
	if parseErr != nil {
		t.Fatalf("the printed URL does not parse: %v", parseErr)
	}
	if u.Query().Get("redirect_uri") == "" {
		t.Errorf("the printed URL carries no redirect_uri: %s", line)
	}
}

// netListenLoopback binds one free loopback port, so the busy-port test has a
// port that is genuinely taken.
func netListenLoopback() (net.Listener, error) {
	return net.Listen("tcp", "127.0.0.1:0")
}

// atoiOrZero is a whole number or zero, for a test that reads a port from a
// string.
func atoiOrZero(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}

// tokenEndpointPath is the token endpoint's path for this fake: /token unless a
// test moved it.
func (as *mcpLoginAS) tokenEndpointPath() string {
	if as.tokenPath != "" {
		return as.tokenPath
	}
	return "/token"
}
