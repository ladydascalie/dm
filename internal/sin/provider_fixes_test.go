package sin

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestEmptyEnvProviderKeyOverridesFile proves defect 1: a present-but-empty
// SIN_PROVIDER_KEY wins over provider-key in sin.kdl and means no header.
func TestEmptyEnvProviderKeyOverridesFile(t *testing.T) {
	seamHome(t, "provider-url \"http://127.0.0.1:9931/v1\"\nprovider-key \"file-key\"\n")
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("SIN_PROVIDER_KEY", "")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ProviderKey != "" {
		t.Fatalf("ProviderKey = %q, want empty from the present environment variable", cfg.ProviderKey)
	}
	if cfg.ProviderKeyFrom != "" {
		t.Fatalf("ProviderKeyFrom = %q, want empty when the environment disables it", cfg.ProviderKeyFrom)
	}

	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, streamText("ok", 5, 2))
	}))
	defer srv.Close()
	cfg.ProviderURL = srv.URL
	c := NewClient(cfg)
	if c.Key != "" {
		t.Fatalf("client Key = %q, want none", c.Key)
	}
	if _, _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, StreamSink{}); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "" {
		t.Fatalf("Authorization = %q, want no header when SIN_PROVIDER_KEY is present but empty", gotAuth)
	}
}

// TestCustomProviderDropsAuthAcrossRedirect proves defect 2: a custom provider
// sends its bearer token to its own origin and never to another host or port.
func TestCustomProviderDropsAuthAcrossRedirect(t *testing.T) {
	var crossAuth string
	cross := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		crossAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, streamText("ok", 5, 2))
	}))
	defer cross.Close()

	var crossPortAuth string
	// A second server on a different port, same host: a distinct origin.
	crossPort := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		crossPortAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, streamText("ok", 5, 2))
	}))
	defer crossPort.Close()

	for _, tc := range []struct {
		name   string
		target string
		got    *string
	}{
		{"cross-origin", cross.URL, &crossAuth},
		{"cross-port", crossPort.URL, &crossPortAuth},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var firstAuth string
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				firstAuth = r.Header.Get("Authorization")
				http.Redirect(w, r, tc.target+"/v1/chat/completions", http.StatusTemporaryRedirect)
			}))
			defer origin.Close()
			*tc.got = "sentinel"

			c := NewClient(Config{ProviderKey: "local-secret", Model: "m", ProviderURL: origin.URL + "/v1"})
			if _, _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, StreamSink{}); err != nil {
				t.Fatal(err)
			}
			if firstAuth != "Bearer local-secret" {
				t.Fatalf("origin Authorization = %q, want the configured key", firstAuth)
			}
			if *tc.got != "" {
				t.Fatalf("%s redirect carried Authorization = %q, want none", tc.name, *tc.got)
			}
		})
	}
}

// TestOpenRouterRedirectKeepsItsPolicy proves the custom redirect guard does
// not change the default client's redirect behavior.
func TestOpenRouterRedirectKeepsItsPolicy(t *testing.T) {
	var gotAuth string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, streamText("ok", 5, 2))
	}))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/chat", http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	c := NewClient(Config{Key: "sk-or", Model: "m"})
	c.URL = origin.URL
	if _, _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, StreamSink{}); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer sk-or" {
		t.Fatalf("OpenRouter redirect Authorization = %q, want the unchanged default policy", gotAuth)
	}
}

// TestCustomProviderNoUsageOmitsCost proves defect 3: a custom turn whose
// stream carries no usage at all omits sin.cost from both spans.
func TestCustomProviderNoUsageOmitsCost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n"+
			"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n"+
			"data: [DONE]\n")
	}))
	defer srv.Close()

	f := newFakeTracer()
	log, err := OpenSession(t.TempDir(), "nousage")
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
	for _, s := range append([]*spanRecord{f.root(t)}, f.named(spanModelCall)...) {
		if _, ok := s.attrs[attrCost]; ok {
			t.Fatalf("span %s carried %s with no usage reported", s.name, attrCost)
		}
	}
	if _, ok := f.root(t).attrs[attrCost]; ok {
		t.Fatalf("turn span carried %s with no usage reported", attrCost)
	}
}

// TestUsageCostZeroVersusAbsent proves defect 4: an explicit cost of zero is a
// known zero, while an absent cost is unknown.
func TestUsageCostZeroVersusAbsent(t *testing.T) {
	read := func(usage string) *Usage {
		t.Helper()
		body := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n" +
			"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":" + usage + "}\n" +
			"data: [DONE]\n"
		_, u, err := readProviderStream(strings.NewReader(body), StreamSink{}, "custom provider")
		if err != nil {
			t.Fatal(err)
		}
		return u
	}

	zero := read(`{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7,"cost":0}`)
	if zero == nil || zero.CostUnknown {
		t.Fatalf("explicit zero cost = %+v, want a known zero", zero)
	}
	if zero.Cost != 0 {
		t.Fatalf("explicit zero cost = %v, want 0", zero.Cost)
	}

	absent := read(`{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}`)
	if absent == nil || !absent.CostUnknown {
		t.Fatalf("absent cost = %+v, want unknown", absent)
	}

	// OpenRouter keeps its existing behavior: an absent cost is not marked.
	openAbsent := func() *Usage {
		body := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n" +
			"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2,\"total_tokens\":7}}\n" +
			"data: [DONE]\n"
		_, u, err := readProviderStream(strings.NewReader(body), StreamSink{}, "openrouter")
		if err != nil {
			t.Fatal(err)
		}
		return u
	}()
	if openAbsent == nil || openAbsent.CostUnknown {
		t.Fatalf("OpenRouter absent cost = %+v, want unchanged behavior", openAbsent)
	}
}
