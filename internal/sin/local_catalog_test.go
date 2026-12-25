package sin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestCustomCatalogURLJoinsBase proves the catalog endpoint is <base>/models,
// with a trailing slash on the base handled the same way the chat endpoint is.
func TestCustomCatalogURLJoinsBase(t *testing.T) {
	for base, want := range map[string]string{
		"http://127.0.0.1:9931/v1":  "http://127.0.0.1:9931/v1/models",
		"http://127.0.0.1:9931/v1/": "http://127.0.0.1:9931/v1/models",
	} {
		if got := customModelsURL(base); got != want {
			t.Errorf("customModelsURL(%q) = %q, want %q", base, got, want)
		}
	}
}

// TestCustomCatalogParsesLlamaServerAndGatewayRows pins the row shapes: llama
// server names the window at meta.n_ctx, a gateway names it at the top level,
// and the top level wins when a row carries both. A row with no name falls back
// to its id, and a row with no window reads zero.
func TestCustomCatalogParsesLlamaServerAndGatewayRows(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[
			{"id":"llama/local","meta":{"n_ctx":16384},"object":"model"},
			{"id":"gw/model","name":"Gateway Model","context_length":131072,"meta":{"n_ctx":4096}},
			{"id":"bare/model","context_length":0,"meta":{"n_ctx":8192}},
			{"id":"none/model"},
			{"name":"no id"}
		]}`))
	}))
	defer srv.Close()

	got, err := fetchCustomModels(context.Background(), srv.Client(), srv.URL+"/v1/models", "")
	if err != nil {
		t.Fatal(err)
	}
	want := []ModelEntry{
		{ID: "llama/local", Name: "llama/local", ContextLength: 16384},
		{ID: "gw/model", Name: "Gateway Model", ContextLength: 131072},
		{ID: "bare/model", Name: "bare/model", ContextLength: 8192},
		{ID: "none/model", Name: "none/model", ContextLength: 0},
	}
	if len(got) != len(want) {
		t.Fatalf("catalog = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// TestCustomCatalogKeylessSendsNoAuthorization proves the whole seam: with an
// OpenRouter key sitting in the environment, a config with provider-url never
// resolves it, and the catalog fetch carries no Authorization header at all.
// The fetch is given cfg.ProviderKey, the only credential field a custom config
// has, so an OpenRouter key leaking into this request would arrive here.
func TestCustomCatalogKeylessSendsNoAuthorization(t *testing.T) {
	var gotAuth string
	var gotPath string
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"m","meta":{"n_ctx":16384}}]}`))
	}))
	defer srv.Close()

	seamHome(t, fmt.Sprintf("model \"local/model\"\nprovider-url \"%s/v1\"\n", srv.URL))
	// seamHome sets OPENROUTER_API_KEY to test-key; make sure a real-looking
	// OpenRouter key is present so a leak would be visible in the header.
	t.Setenv("OPENROUTER_API_KEY", "sk-or-MUST-NOT-LEAK")

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Key != "" || cfg.KeyFrom != "" {
		t.Fatalf("key = %q from %q, want the OpenRouter key never resolved for a custom provider", cfg.Key, cfg.KeyFrom)
	}
	if _, err := FetchCustomModels(context.Background(), cfg.ProviderURL, cfg.ProviderKey); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/models" {
		t.Fatalf("path = %q, want /v1/models", gotPath)
	}
	if gotAuth != "" {
		t.Fatalf("Authorization = %q, want no header for a keyless custom provider", gotAuth)
	}
	if strings.Contains(gotBody, "MUST-NOT-LEAK") {
		t.Fatalf("the OpenRouter key reached the custom catalog request body: %s", gotBody)
	}
}

// TestCustomCatalogProviderKeyIsSent proves a set provider key becomes the
// bearer token on the catalog fetch, exactly as on the chat fetch.
func TestCustomCatalogProviderKeyIsSent(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
	}))
	defer srv.Close()

	if _, err := FetchCustomModels(context.Background(), srv.URL+"/v1", "local-secret"); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer local-secret" {
		t.Fatalf("Authorization = %q, want the provider key", gotAuth)
	}
}

// TestCustomCatalogStripsAuthorizationOnCrossOriginRedirect proves the catalog
// fetch drops the bearer credential when a redirect moves scheme, host or port,
// and keeps it on a same-origin redirect. It matches the chat client's rule.
func TestCustomCatalogStripsAuthorizationOnCrossOriginRedirect(t *testing.T) {
	var crossAuth, crossPath string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		crossAuth, crossPath = r.Header.Get("Authorization"), r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
	}))
	defer target.Close()

	var sameAuth string
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			http.Redirect(w, r, target.URL+"/elsewhere/models", http.StatusTemporaryRedirect)
		case "/same/v1/models":
			http.Redirect(w, r, "/same/v1/models2", http.StatusTemporaryRedirect)
		default:
			sameAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[]}`))
		}
	}))
	defer origin.Close()

	if _, err := fetchCustomModels(context.Background(), crossOriginRedirect(origin.Client()), origin.URL+"/v1/models", "local-secret"); err != nil {
		t.Fatal(err)
	}
	if crossPath != "/elsewhere/models" {
		t.Fatalf("the redirect landed on %q, want /elsewhere/models", crossPath)
	}
	if crossAuth != "" {
		t.Fatalf("Authorization = %q crossed to another origin", crossAuth)
	}

	// A same-origin redirect keeps the bearer credential.
	if _, err := fetchCustomModels(context.Background(), crossOriginRedirect(origin.Client()), origin.URL+"/same/v1/models", "local-secret"); err != nil {
		t.Fatal(err)
	}
	if sameAuth != "Bearer local-secret" {
		t.Fatalf("Authorization = %q after a same-origin redirect, want the credential kept", sameAuth)
	}
}

// TestCustomCatalogReportsOneClearError proves a failed catalog fetch is one
// error naming the custom provider, not a bare network error.
func TestCustomCatalogReportsOneClearError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no such path", http.StatusNotFound)
	}))
	defer srv.Close()

	_, err := FetchCustomModels(context.Background(), srv.URL+"/v1", "")
	if err == nil || !strings.HasPrefix(err.Error(), "custom provider 404:") {
		t.Fatalf("err = %v, want a custom provider error", err)
	}
}

// TestCustomCatalogSeparateCachePath proves a custom provider's catalog file is
// keyed by the provider URL and never overwrites the OpenRouter models.json,
// and that two providers keep two files.
func TestCustomCatalogSeparateCachePath(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	a := CustomModelsCachePath("http://127.0.0.1:9931/v1")
	b := CustomModelsCachePath("http://127.0.0.1:9941/v1")
	if a == b {
		t.Fatalf("two provider URLs shared one cache: %s", a)
	}
	if a == ModelsCachePath() || b == ModelsCachePath() {
		t.Fatalf("a custom catalog path collided with the OpenRouter one: %s %s", a, b)
	}
	if got := CatalogPath(""); got != ModelsCachePath() {
		t.Fatalf("CatalogPath(\"\") = %q, want the OpenRouter catalog", got)
	}
	if got := CatalogPath("http://127.0.0.1:9931/v1/"); got != a {
		t.Fatalf("CatalogPath with a trailing slash = %q, want the keyed path %q", got, a)
	}

	// Write one provider's catalog and prove the OpenRouter cache stays absent.
	if err := writeModels(a, []ModelEntry{{ID: "local/one", ContextLength: 16384}}); err != nil {
		t.Fatal(err)
	}
	if w := CatWindow(a, "local/one"); w != 16384 {
		t.Fatalf("custom cache window = %d, want 16384", w)
	}
	if w := CatWindow(ModelsCachePath(), "local/one"); w != 0 {
		t.Fatalf("the OpenRouter cache named a local model's window: %d", w)
	}
}

// TestDefaultCatalogRequestUnchanged proves an unset provider-url keeps the
// OpenRouter catalog URL and bearer key byte-identical.
func TestDefaultCatalogRequestUnchanged(t *testing.T) {
	if got := CatalogPath(""); got != ModelsCachePath() {
		t.Fatalf("CatalogPath = %q, want the OpenRouter cache path byte for byte", got)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gotAuth := r.Header.Get("Authorization"); gotAuth != "Bearer sk-or" {
			t.Errorf("Authorization = %q, want the OpenRouter key", gotAuth)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{
			{"id": "openai/gpt-4o", "context_length": 128000},
		}})
	}))
	defer srv.Close()

	got, err := getModels(context.Background(), srv.Client(), srv.URL, "sk-or")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "openai/gpt-4o" || got[0].ContextLength != 128000 {
		t.Fatalf("catalog = %+v", got)
	}
}

// TestCustomProviderWindowResolvesFromCustomCatalog proves the config's window
// for a custom provider comes from the custom catalog file, not zero and not the
// OpenRouter cache.
func TestCustomProviderWindowResolvesFromCustomCatalog(t *testing.T) {
	seamHome(t, "model \"local/one\"\nprovider-url \"http://127.0.0.1:9931/v1\"\n")
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("HOME", t.TempDir())

	// The OpenRouter cache names the local model a window it must never be read
	// for: the custom session reads its own file.
	if err := writeModels(ModelsCachePath(), []ModelEntry{{ID: "local/one", ContextLength: 999999}}); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Window != 0 {
		t.Fatalf("Window = %d, want zero before the custom catalog is fetched", cfg.Window)
	}

	if err := writeModels(CustomModelsCachePath("http://127.0.0.1:9931/v1"), []ModelEntry{{ID: "local/one", ContextLength: 16384}}); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Window != 16384 {
		t.Fatalf("Window = %d, want the custom catalog's 16384", cfg.Window)
	}
}

// TestReportConfigCustomProviderWindow proves the config report names the custom
// catalog path and its window once the custom catalog names one.
func TestReportConfigCustomProviderWindow(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	base := "http://127.0.0.1:9931/v1"
	path := CustomModelsCachePath(base)
	if err := writeModels(path, []ModelEntry{{ID: "local/one", ContextLength: 16384}}); err != nil {
		t.Fatal(err)
	}

	var b bytes.Buffer
	ReportConfig(&b, Config{
		Model:       "local/one",
		ProviderURL: base,
		Window:      16384,
		Dir:         t.TempDir(),
		State:       t.TempDir(),
	})
	out := b.String()
	for _, want := range []string{
		"window   16384 tok (16k)",
		"catalog  " + path,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("report is missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, ModelsCachePath()) {
		t.Fatalf("the report named the OpenRouter catalog for a custom provider:\n%s", out)
	}
}
