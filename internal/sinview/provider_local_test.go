package sinview

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dm/internal/sin"
)

// customProviderLoop implements every OpenRouter-only surface and records
// whether the view reaches it. A correct refusal happens before any call.
type customProviderLoop struct {
	model     string
	key       string
	keys      []string
	modelSets int
	keySets   int
	floorSets int
	routes    int
	reroutes  int
	fetches   int
}

func (c *customProviderLoop) TurnTyped(context.Context, string, string, []string) error { return nil }
func (c *customProviderLoop) CustomProvider() bool                                      { return true }
func (c *customProviderLoop) Model() string                                             { return c.model }
func (c *customProviderLoop) SetModel(id string)                                        { c.model, c.modelSets = id, c.modelSets+1 }
func (c *customProviderLoop) Key() string                                               { return c.key }
func (c *customProviderLoop) KeyName() string                                           { return "" }
func (c *customProviderLoop) KeyNames() []string                                        { return append([]string(nil), c.keys...) }
func (c *customProviderLoop) SetKey(string) error                                       { c.keySets++; return nil }
func (c *customProviderLoop) Route(context.Context) sin.RouteTable {
	c.routes++
	return sin.RouteTable{}
}
func (c *customProviderLoop) Reroute(context.Context) sin.RouteTable {
	c.reroutes++
	return sin.RouteTable{}
}
func (c *customProviderLoop) SetRouteFloor(int) error { c.floorSets++; return nil }
func (c *customProviderLoop) RouteFloor() int         { return 0 }
func (c *customProviderLoop) fetch(context.Context) ([]sin.ModelEntry, error) {
	c.fetches++
	return nil, nil
}

// TestCustomProviderCommandsRefuseBeforeOpenRouterContacts proves /model,
// /route, /reroute, /route-floor and /key refuse clearly and make no call.
func TestCustomProviderCommandsRefuseBeforeOpenRouterContacts(t *testing.T) {
	log := fakeLog(t, "main")
	m := modelFor(t, log, 80, 24)
	loop := &customProviderLoop{model: "hackoffice/Qwen4-Uncensored:IQ2_XXS", keys: []string{"work"}}
	m.agent = loop
	m.catalogPath = t.TempDir() + "/models.json"
	m.catalog = loop.fetch
	m.models = []sin.ModelEntry{{ID: loop.model, ContextLength: 32768}}

	cases := []struct {
		line string
		want []string
	}{
		{"/model", []string{"custom provider", "/v1/models"}},
		{"/route", []string{"custom provider"}},
		{"/reroute", []string{"custom provider"}},
		{"/route-floor 1m", []string{"custom provider"}},
		{"/key", []string{"custom provider"}},
		{"/key work", []string{"custom provider"}},
	}
	for _, tc := range cases {
		cmds := m.command(tc.line)
		if len(cmds) != 0 {
			t.Errorf("%s asked for %d commands", tc.line, len(cmds))
		}
		if !m.noticeErr {
			t.Errorf("%s notice = %q, want an error notice", tc.line, m.notice)
		}
		for _, want := range tc.want {
			if !strings.Contains(m.notice, want) {
				t.Errorf("%s notice = %q, want %q", tc.line, m.notice, want)
			}
		}
	}
	if m.modelOpen || m.keyOpen || m.panel != nil {
		t.Fatal("a custom-provider refusal opened a picker or panel")
	}
	if loop.fetches != 0 || loop.modelSets != 0 || loop.keySets != 0 || loop.floorSets != 0 || loop.routes != 0 || loop.reroutes != 0 {
		t.Fatalf("an OpenRouter-only method was called: %+v", loop)
	}
	if got := m.windowFor(loop.model); got != 0 {
		t.Fatalf("windowFor = %d, want 0 for a custom provider", got)
	}
}

// TestRunRoutesRefusesCustomProvider proves the headless route report refuses
// without building a router.
func TestRunRoutesRefusesCustomProvider(t *testing.T) {
	sinHome(t, "model \"local/model\"\nprovider-url \"http://127.0.0.1:9931/v1\"\n")
	t.Chdir(t.TempDir())

	var out, errOut strings.Builder
	code := runHeadless(context.Background(), Options{
		Out:      &out,
		ErrOut:   &errOut,
		Headless: Headless{Routes: true},
	}, "")
	if code == 0 {
		t.Fatal("--routes succeeded for a custom provider")
	}
	if !strings.Contains(errOut.String(), "custom provider") {
		t.Fatalf("stderr = %q, want the custom-provider refusal", errOut.String())
	}
}

// TestCustomProviderOneShotStartsWithoutOpenRouterKey drives the real
// headless one-shot door: no OpenRouter key exists, no Authorization header is
// sent, the custom chat endpoint is called, and the answer reaches stdout.
func TestCustomProviderOneShotStartsWithoutOpenRouterKey(t *testing.T) {
	quietPath(t)
	var gotPath, gotAuth, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"local answer\"}}]}\n"+
			"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2,\"total_tokens\":7}}\n"+
			"data: [DONE]\n")
	}))
	defer srv.Close()

	sinHome(t, fmt.Sprintf("model \"hackoffice/Qwen4-Uncensored:IQ2_XXS\"\nprovider-url \"%s/v1\"\n", srv.URL))
	t.Chdir(t.TempDir())
	var out, errOut strings.Builder
	code := runHeadless(context.Background(), Options{
		Out:      &out,
		ErrOut:   &errOut,
		Headless: Headless{OneShot: "hello"},
	}, "")
	if code != 0 {
		t.Fatalf("exit %d, stderr %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "local answer") {
		t.Fatalf("stdout = %q, want the streamed answer", out.String())
	}
	if gotPath != "/v1/chat/completions" {
		t.Fatalf("path = %q, want the appended chat route", gotPath)
	}
	if gotAuth != "" {
		t.Fatalf("Authorization = %q, want no header on a keyless custom provider", gotAuth)
	}
	var body struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal([]byte(gotBody), &body); err != nil {
		t.Fatal(err)
	}
	if body.Model != "hackoffice/Qwen4-Uncensored:IQ2_XXS" {
		t.Fatalf("model = %q, want the configured local model", body.Model)
	}
}
