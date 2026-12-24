package sin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestParseProviderURLAcceptsAndRejects covers the config-line rules for an
// OpenAI-compatible API base.
func TestParseProviderURLAcceptsAndRejects(t *testing.T) {
	good := map[string]string{
		"http://127.0.0.1:9931/v1":        "http://127.0.0.1:9931/v1",
		"HTTP://127.0.0.1:9931/v1/":       "http://127.0.0.1:9931/v1",
		"https://provider.example/api/v1": "https://provider.example/api/v1",
		"":                                "",
	}
	for raw, want := range good {
		got, err := parseProviderURL(raw)
		if err != nil {
			t.Errorf("parseProviderURL(%q): %v", raw, err)
			continue
		}
		if got != want {
			t.Errorf("parseProviderURL(%q) = %q, want %q", raw, got, want)
		}
	}
	bad := []string{
		"127.0.0.1:9931/v1",
		"ftp://127.0.0.1/v1",
		"http:///v1",
		"http://127.0.0.1:9931/v1?x=1",
		"http://127.0.0.1:9931/v1#frag",
		"http://user:pass@127.0.0.1:9931/v1",
	}
	for _, raw := range bad {
		if _, err := parseProviderURL(raw); err == nil {
			t.Errorf("parseProviderURL(%q) accepted a bad base", raw)
		}
	}
}

// TestProviderURLConfigLineRefusesBadValue proves validation happens at the
// config line with the file and line named.
func TestProviderURLConfigLineRefusesBadValue(t *testing.T) {
	seamHome(t, "model \"test/model\"\nprovider-url \"ftp://127.0.0.1/v1\"\n")
	_, err := LoadConfig()
	if err == nil {
		t.Fatal("a bad provider-url was accepted")
	}
	if !strings.Contains(err.Error(), "sin.kdl") || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("err = %v, want the config path and line 2", err)
	}
	if !strings.Contains(err.Error(), "http or https") {
		t.Fatalf("err = %v, want the scheme rule", err)
	}
}

// TestProviderURLPrecedence proves the file sets the base and SIN_PROVIDER_URL
// overrides it for one run.
func TestProviderURLPrecedence(t *testing.T) {
	seamHome(t, "model \"test/model\"\nprovider-url \"http://127.0.0.1:9931/v1\"\n")
	t.Setenv("OPENROUTER_API_KEY", "")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ProviderURL != "http://127.0.0.1:9931/v1" {
		t.Fatalf("ProviderURL = %q, want the file's base", cfg.ProviderURL)
	}
	if !cfg.CustomProvider() {
		t.Fatal("a provider-url config did not select the custom provider")
	}

	t.Setenv("SIN_PROVIDER_URL", "http://127.0.0.1:9941/v1/")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ProviderURL != "http://127.0.0.1:9941/v1" {
		t.Fatalf("ProviderURL = %q, want the environment's normalized base", cfg.ProviderURL)
	}

	t.Setenv("SIN_PROVIDER_URL", "file:///tmp/v1")
	if _, err := LoadConfig(); err == nil || !strings.Contains(err.Error(), "SIN_PROVIDER_URL") {
		t.Fatalf("err = %v, want SIN_PROVIDER_URL refused", err)
	}
}

// TestCustomProviderKeylessConfig proves a custom provider loads without any
// OpenRouter credential and never resolves one.
func TestCustomProviderKeylessConfig(t *testing.T) {
	seamHome(t, "model \"hackoffice/Qwen4-Uncensored:IQ2_XXS\"\nprovider-url \"http://127.0.0.1:9931/v1\"\n")
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("HOME", t.TempDir())
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Key != "" || cfg.KeyFrom != "" {
		t.Fatalf("key = %q from %q, want no OpenRouter key resolved", cfg.Key, cfg.KeyFrom)
	}
	if cfg.ProviderKey != "" || cfg.ProviderKeyFrom != "" {
		t.Fatalf("provider key = %q from %q, want none", cfg.ProviderKey, cfg.ProviderKeyFrom)
	}
	if cfg.Window != 0 {
		t.Fatalf("Window = %d, want zero without an OpenRouter catalog read", cfg.Window)
	}
}

// TestProviderKeyResolution proves provider-key uses the same literal and
// !command grammar as the other secret doors, with the environment winning.
func TestProviderKeyResolution(t *testing.T) {
	seamHome(t, "provider-url \"http://127.0.0.1:9931/v1\"\nprovider-key \"local-file-key\"\n")
	t.Setenv("OPENROUTER_API_KEY", "")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ProviderKey != "local-file-key" {
		t.Fatalf("ProviderKey = %q, want the file's value", cfg.ProviderKey)
	}
	if cfg.Key != "" {
		t.Fatalf("Key = %q, want OpenRouter key untouched", cfg.Key)
	}

	seamHome(t, "provider-url \"http://127.0.0.1:9931/v1\"\nprovider-key \"!printf local-command-key\"\n")
	t.Setenv("OPENROUTER_API_KEY", "")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ProviderKey != "local-command-key" {
		t.Fatalf("ProviderKey = %q, want the command's output", cfg.ProviderKey)
	}

	seamHome(t, "provider-url \"http://127.0.0.1:9931/v1\"\nprovider-key \"local-file-key\"\n")
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("SIN_PROVIDER_KEY", "local-env-key")
	cfg, err = LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ProviderKey != "local-env-key" || cfg.ProviderKeyFrom != "SIN_PROVIDER_KEY" {
		t.Fatalf("ProviderKey = %q from %q, want the environment's", cfg.ProviderKey, cfg.ProviderKeyFrom)
	}
}

// TestNewClientProviderEndpoints proves the default endpoint is unchanged and
// a custom base gets /chat/completions appended.
func TestNewClientProviderEndpoints(t *testing.T) {
	def := NewClient(Config{Key: "sk-or", Model: "test/model"})
	if def.URL != defaultEndpoint || def.Key != "sk-or" || def.custom {
		t.Fatalf("default client = %+v, want the unchanged OpenRouter endpoint", def)
	}

	custom := NewClient(Config{Key: "sk-or", ProviderKey: "local-key", Model: "m", ProviderURL: "http://127.0.0.1:9931/v1"})
	if custom.URL != "http://127.0.0.1:9931/v1/chat/completions" {
		t.Fatalf("URL = %q, want the chat endpoint", custom.URL)
	}
	if custom.Key != "local-key" {
		t.Fatalf("Key = %q, want only the custom provider key", custom.Key)
	}
	if !custom.custom {
		t.Fatal("a provider-url client is not marked custom")
	}
}

// TestCustomProviderRequestsNoAuthorizationKeyless proves a keyless custom
// provider sends no Authorization header, never the OpenRouter key, and uses
// the custom path.
func TestCustomProviderRequestsNoAuthorizationKeyless(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		var b bytes.Buffer
		_, _ = b.ReadFrom(r.Body)
		gotBody = b.String()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, streamText("ok", 5, 2))
	}))
	defer srv.Close()

	c := NewClient(Config{Key: "sk-or-MUST-NOT-LEAK", Model: "local/model", ProviderURL: srv.URL + "/v1"})
	if _, _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, StreamSink{}); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/chat/completions" {
		t.Fatalf("path = %q, want the appended chat route", gotPath)
	}
	if gotAuth != "" {
		t.Fatalf("Authorization = %q, want no header on a keyless custom provider", gotAuth)
	}
	if strings.Contains(gotBody, "sk-or-MUST-NOT-LEAK") {
		t.Fatalf("the OpenRouter key reached the custom request body: %s", gotBody)
	}
}

// TestCustomProviderOptionalAuthorization proves provider-key becomes the
// bearer token when it is set.
func TestCustomProviderOptionalAuthorization(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, streamText("ok", 5, 2))
	}))
	defer srv.Close()

	c := NewClient(Config{Key: "sk-or", ProviderKey: "local-secret", Model: "m", ProviderURL: srv.URL})
	if _, _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, StreamSink{}); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer local-secret" {
		t.Fatalf("Authorization = %q, want the custom provider key", gotAuth)
	}
}

// TestCustomProviderSSEAndToolCalls proves llama-server style reasoning_content,
// text, tool-call deltas and usage decode on the custom path.
func TestCustomProviderSSEAndToolCalls(t *testing.T) {
	body := strings.Join([]string{
		`data: {"choices":[{"delta":{"reasoning_content":"weigh "}}]}`,
		`data: {"choices":[{"delta":{"content":"Hi"}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"read","arguments":"{\"path\":\"a.txt\"}"}}]}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`,
		`data: [DONE]`,
	}, "\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, body)
	}))
	defer srv.Close()

	c := NewClient(Config{Model: "m", ProviderURL: srv.URL})
	var thought, text strings.Builder
	msg, usage, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "go"}}, nil, StreamSink{
		Think: func(s string) { thought.WriteString(s) },
		Text:  func(s string) { text.WriteString(s) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if msg.Reasoning != "weigh " || thought.String() != "weigh " {
		t.Fatalf("reasoning = %q / %q, want reasoning_content decoded", msg.Reasoning, thought.String())
	}
	if msg.Content != "Hi" || text.String() != "Hi" {
		t.Fatalf("content = %q / %q", msg.Content, text.String())
	}
	if len(msg.ToolCalls) != 1 || msg.ToolCalls[0].Function.Name != "read" {
		t.Fatalf("tool calls = %+v, want the assembled read call", msg.ToolCalls)
	}
	if usage == nil || usage.PromptTokens != 10 || !usage.CostUnknown {
		t.Fatalf("usage = %+v, want tokens and no reported cost", usage)
	}
}

// TestCustomProviderNeverRoutesOrPins proves a custom client neither installs
// the OpenRouter router nor sends an OpenRouter provider pin.
func TestCustomProviderNeverRoutesOrPins(t *testing.T) {
	log, err := OpenSession(t.TempDir(), "custom-route")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	cfg := Config{Key: "sk-or", Model: "m", ProviderURL: "http://127.0.0.1:9931/v1", Workspace: t.TempDir()}
	a := NewAgent(cfg, log, Options{Prompts: &Prompts{System: "s", Fold: "f"}, Env: func(string) string { return "" }, MCP: testMCP()})
	if a.client.Router != nil {
		t.Fatalf("Router = %#v, want none for a custom provider", a.client.Router)
	}

	srv := newBodyServer(t, streamOK)
	order := &fakeOrder{order: []string{"deepinfra"}}
	c := NewClient(cfg)
	c.URL = srv.URL
	c.Router = order
	if _, _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, StreamSink{}); err != nil {
		t.Fatal(err)
	}
	if order.count() != 0 {
		t.Fatalf("the router was asked %d times, want 0", order.count())
	}
	if _, raw := srv.sent(t, 0); strings.Contains(raw, `"provider"`) {
		t.Fatalf("a provider pin reached a custom request: %s", raw)
	}
}

// TestCustomProviderErrorsAreLabeled proves custom failures identify the
// provider and default OpenRouter errors keep their old wording.
func TestCustomProviderErrorsAreLabeled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"bad model"}}`, http.StatusBadRequest)
	}))
	defer srv.Close()

	c := NewClient(Config{Model: "m", ProviderURL: srv.URL})
	_, _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, StreamSink{})
	if err == nil || !strings.HasPrefix(err.Error(), "custom provider 400:") {
		t.Fatalf("err = %v, want a custom provider label", err)
	}

	d := NewClient(Config{Key: "k", Model: "m"})
	d.URL = srv.URL
	_, _, err = d.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, StreamSink{})
	if err == nil || !strings.HasPrefix(err.Error(), "openrouter 400:") {
		t.Fatalf("default err = %v, want the unchanged OpenRouter label", err)
	}

	streamErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"error":{"code":500,"message":"boom"}}`)
	}))
	defer streamErr.Close()
	c2 := NewClient(Config{Model: "m", ProviderURL: streamErr.URL})
	_, _, err = c2.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, StreamSink{})
	if err == nil || !strings.HasPrefix(err.Error(), "custom provider:") {
		t.Fatalf("stream err = %v, want a custom provider label", err)
	}
}

// TestCustomProviderTelemetry proves spans name the custom provider and omit a
// cost the provider never reported.
func TestCustomProviderTelemetry(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, streamText("ok", 11, 3))
	}))
	defer srv.Close()

	f := newFakeTracer()
	log, err := OpenSession(t.TempDir(), "trace")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	prompts := Prompts{System: "s", Fold: "f"}
	a := NewAgent(Config{Model: "m", ProviderURL: srv.URL, Workspace: t.TempDir()}, log, Options{
		Prompts: &prompts, Env: func(string) string { return "" }, MCP: testMCP(), Trace: f,
	})
	if err := a.Turn(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	calls := f.named(spanModelCall)
	if len(calls) != 1 {
		t.Fatalf("%d model.call spans, want 1", len(calls))
	}
	if got := calls[0].str(attrGenAISystem); got != customGenAISystem {
		t.Fatalf("%s = %q, want %q", attrGenAISystem, got, customGenAISystem)
	}
	if _, ok := calls[0].attrs[attrCost]; ok {
		t.Fatalf("a custom call with no reported price carries %s", attrCost)
	}
}

// TestCustomProviderCommandDoorsRefuse proves the agent itself refuses the
// OpenRouter-only doors for a custom provider.
func TestCustomProviderCommandDoorsRefuse(t *testing.T) {
	log, err := OpenSession(t.TempDir(), "custom-doors")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	cfg := Config{Key: "sk-or", Model: "m", ProviderURL: "http://127.0.0.1:9931/v1", Workspace: t.TempDir(),
		Keys: []KeyEntry{{Name: "work", Value: "sk-or"}}}
	a := NewAgent(cfg, log, Options{Prompts: &Prompts{System: "s", Fold: "f"}, Env: func(string) string { return "" }, MCP: testMCP()})

	if err := a.SetKey("work"); err == nil || !strings.Contains(err.Error(), "custom provider") {
		t.Fatalf("SetKey err = %v, want custom-provider refusal", err)
	}
	if err := a.SetRouteFloor(500_000); err == nil || !strings.Contains(err.Error(), "custom provider") {
		t.Fatalf("SetRouteFloor err = %v, want custom-provider refusal", err)
	}
	if table := a.Route(context.Background()); table.Err == nil || !strings.Contains(table.Err.Error(), "custom provider") {
		t.Fatalf("Route = %+v, want custom-provider refusal", table)
	}
	if table := a.Reroute(context.Background()); table.Err == nil || !strings.Contains(table.Err.Error(), "custom provider") {
		t.Fatalf("Reroute = %+v, want custom-provider refusal", table)
	}
}

// TestReportConfigCustomProvider proves the report names the base, the
// unavailable route and the provider key source without leaking the key.
func TestReportConfigCustomProvider(t *testing.T) {
	var b bytes.Buffer
	ReportConfig(&b, Config{
		Model:           "hackoffice/Qwen4-Uncensored:IQ2_XXS",
		ProviderURL:     "http://127.0.0.1:9931/v1",
		ProviderKey:     "local-secret",
		ProviderKeyFrom: "SIN_PROVIDER_KEY",
		Dir:             t.TempDir(),
		State:           t.TempDir(),
	})
	out := b.String()
	for _, want := range []string{
		"provider http://127.0.0.1:9931/v1",
		"route    unavailable with a custom provider",
		"provider key from SIN_PROVIDER_KEY",
		"window   unknown: the custom-provider catalog is a follow-up",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("report is missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "local-secret") {
		t.Fatalf("the report leaked the provider key:\n%s", out)
	}
}

// TestDefaultProviderRequestUnchanged proves an unset provider-url keeps the
// OpenRouter endpoint, bearer key and wire body exactly as before.
func TestDefaultProviderRequestUnchanged(t *testing.T) {
	srv := newBodyServer(t, streamOK)
	c := NewClient(Config{Key: "sk-or", Model: "test/model"})
	c.URL = srv.URL
	var auth string
	wrapped := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		srv.Server.Config.Handler.ServeHTTP(w, r)
	}))
	defer wrapped.Close()
	c.URL = wrapped.URL
	if _, _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, StreamSink{}); err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer sk-or" {
		t.Fatalf("Authorization = %q, want the OpenRouter key", auth)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(srv.bodies[0]), &body); err != nil {
		t.Fatal(err)
	}
	if body["model"] != "test/model" {
		t.Fatalf("body = %v", body)
	}
}
