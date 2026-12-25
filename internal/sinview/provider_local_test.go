package sinview

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dm/internal/sin"
	"dm/internal/tui"
)

// customProviderLoop implements every OpenRouter-only surface and records
// whether the view reaches it. A correct refusal happens before any call.
type customProviderLoop struct {
	model     string
	base      string
	key       string
	keys      []string
	modelSets int
	keySets   int
	floorSets int
	routes    int
	reroutes  int
	reload    sin.SkillReload
}

func (c *customProviderLoop) ReloadSkills() sin.SkillReload { return c.reload }

func (c *customProviderLoop) TurnTyped(context.Context, string, string, []string) error { return nil }
func (c *customProviderLoop) CustomProvider() bool                                      { return true }
func (c *customProviderLoop) ProviderURL() string                                       { return c.base }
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

// TestCustomProviderCommandsRefuseBeforeOpenRouterContacts proves /route,
// /reroute, /route-floor and /key still refuse clearly and make no call for a
// custom provider, while /model is now open and lists the local rows.
func TestCustomProviderCommandsRefuseBeforeOpenRouterContacts(t *testing.T) {
	log := fakeLog(t, "main")
	m := modelFor(t, log, 80, 24)
	loop := &customProviderLoop{model: "hackoffice/Qwen4-Uncensored:IQ2_XXS", base: "http://127.0.0.1:9931/v1", keys: []string{"work"}}
	m.agent = loop
	m.catalogPath = t.TempDir() + "/models.json"

	cases := []struct {
		line string
		want []string
	}{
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
	if loop.modelSets != 0 || loop.keySets != 0 || loop.floorSets != 0 || loop.routes != 0 || loop.reroutes != 0 {
		t.Fatalf("an OpenRouter-only method was called: %+v", loop)
	}
}

// TestCustomProviderKeylessModelOpensAndSwitches proves /model now opens for a
// keyless custom session: the picker lists the local rows, and selecting one
// switches the session model and its window from the custom catalog.
func TestCustomProviderKeylessModelOpensAndSwitches(t *testing.T) {
	log := fakeLog(t, "main")
	m := modelFor(t, log, 80, 24)
	loop := &customProviderLoop{model: "local/one", base: "http://127.0.0.1:9931/v1"}
	m.agent = loop
	m.catalogPath = filepath.Join(t.TempDir(), "models-local.json")
	m.models = []sin.ModelEntry{
		{ID: "local/one", Name: "local/one", ContextLength: 16384},
		{ID: "local/two", Name: "local/two", ContextLength: 32768},
	}
	m.window = m.windowFor(loop.model)
	if m.window != 16384 {
		t.Fatalf("the frame's window is %d, want the catalog's 16384", m.window)
	}

	if cmds := m.command("/model"); len(cmds) != 0 {
		t.Fatalf("a keyless custom /model asked for %d commands, want the held rows", len(cmds))
	}
	if !m.modelOpen {
		t.Fatalf("/model opened no list for a keyless custom session: %q", m.notice)
	}
	if got := len(m.modelMatches()); got != 2 {
		t.Fatalf("the list holds %d rows, want the local catalog's 2", got)
	}

	typeLine(m, "two")
	m.key(tui.Key{Name: "enter"})
	if loop.model != "local/two" || loop.modelSets != 1 {
		t.Fatalf("the switch landed on %q (%d sets), want local/two", loop.model, loop.modelSets)
	}
	if m.modelID != "local/two" || m.window != 32768 {
		t.Fatalf("the frame is %q window %d, want local/two window 32768", m.modelID, m.window)
	}
}

// TestCustomProviderModelFetchesLocalCatalog proves a custom /model with no held
// rows fetches the local catalog at <base>/models keyless, and caches it in its
// own file without writing the OpenRouter models.json. The loop is a stub whose
// Key() is empty, so the OpenRouter-key isolation is pinned with the real loop
// in TestCustomCatalogRequestNeverCarriesTheOpenRouterKey.
func TestCustomProviderModelFetchesLocalCatalog(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[{"id":"qwen4","meta":{"n_ctx":16384}}]}`)
	}))
	defer srv.Close()

	log := fakeLog(t, "main")
	m := modelFor(t, log, 80, 24)
	// Key() is the stub's provider key, empty here: what reaches the fetch is
	// the header checked below.
	loop := &customProviderLoop{model: "qwen4", base: srv.URL + "/v1"}
	m.agent = loop
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)
	m.catalogPath = sin.CustomModelsCachePath(loop.base)

	readModel(t, m, m.command("/model"))
	if gotPath != "/v1/models" {
		t.Fatalf("path = %q, want /v1/models", gotPath)
	}
	if gotAuth != "" {
		t.Fatalf("Authorization = %q, want none keyless", gotAuth)
	}
	if !m.modelOpen || len(m.models) != 1 || m.models[0].ID != "qwen4" || m.models[0].ContextLength != 16384 {
		t.Fatalf("the custom catalog read = %+v open=%v", m.models, m.modelOpen)
	}
	if _, err := os.Stat(m.catalogPath); err != nil {
		t.Fatalf("the custom catalog was not cached: %v", err)
	}
	if _, err := os.Stat(sin.ModelsCachePath()); !os.IsNotExist(err) {
		t.Fatalf("the OpenRouter models.json was written: %v", err)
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

// TestCustomProviderReloadClearsAndRefetchesCustomCatalog proves /reload clears
// the held local rows and the custom cache file and then refetches the custom
// catalog at <base>/models in the same command, so one /reload leaves the custom
// catalog current without a second /model.
func TestCustomProviderReloadClearsAndRefetchesCustomCatalog(t *testing.T) {
	calls := 0
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[{"id":"qwen4","meta":{"n_ctx":16384}}]}`)
	}))
	defer srv.Close()

	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	log := fakeLog(t, "main")
	m := modelFor(t, log, 80, 24)
	loop := &customProviderLoop{model: "qwen4", base: srv.URL + "/v1"}
	loop.reload = sin.SkillReload{Total: 7}
	m.agent = loop
	m.catalogPath = sin.CustomModelsCachePath(loop.base)

	readModel(t, m, m.command("/model"))
	if calls != 1 || gotPath != "/v1/models" {
		t.Fatalf("the first read made %d calls at %q, want one at /v1/models", calls, gotPath)
	}
	if _, err := os.Stat(m.catalogPath); err != nil {
		t.Fatalf("the custom catalog was not cached: %v", err)
	}
	m.key(tui.Key{Name: "esc"})

	typeLine(m, "/reload")
	cmds := m.enter()
	if len(cmds) != 1 || cmds[0].Read == nil {
		t.Fatalf("/reload asked for %d commands, want one refetch read", len(cmds))
	}
	if calls != 1 {
		t.Fatalf("/reload fetched on the key path: %d calls", calls)
	}
	if !strings.Contains(m.notice, "reading the catalog") || !strings.Contains(m.notice, "skills 7") {
		t.Fatalf("notice = %q, want the skill report and the read named", m.notice)
	}
	m.apply(cmds[0].Read())
	if calls != 2 || gotPath != "/v1/models" {
		t.Fatalf("/reload made %d calls at %q, want one refetch at /v1/models", calls, gotPath)
	}
	if len(m.models) != 1 || m.models[0].ID != "qwen4" || m.models[0].ContextLength != 16384 {
		t.Fatalf("the refetched catalog = %+v", m.models)
	}
	if _, err := os.Stat(m.catalogPath); err != nil {
		t.Fatalf("the refetch did not repopulate the custom cache: %v", err)
	}
	if m.noticeErr || !strings.Contains(m.notice, "skills 7") || !strings.Contains(m.notice, "catalog 1 models") {
		t.Fatalf("notice = %q err=%v, want the skill report and the refetch count", m.notice, m.noticeErr)
	}
	if m.modelOpen {
		t.Fatal("a /reload refetch opened the picker")
	}
	// A second /model now opens the refetched rows with no third request.
	before := calls
	if cmds := m.command("/model"); len(cmds) != 0 {
		t.Fatalf("a /model after the refetch asked for %d commands", len(cmds))
	}
	if calls != before {
		t.Fatalf("the /model after the refetch made %d calls, want the held rows", calls-before)
	}
}

// TestCustomProviderReloadRefetchFailureIsOneNotice proves a failed custom
// refetch is one error notice, and the held rows stay empty rather than stale.
func TestCustomProviderReloadRefetchFailureIsOneNotice(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusBadGateway)
	}))
	defer srv.Close()

	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	m := modelFor(t, fakeLog(t, "main"), 80, 24)
	loop := &customProviderLoop{model: "qwen4", base: srv.URL + "/v1", reload: sin.SkillReload{Total: 7}}
	m.agent = loop
	m.catalogPath = sin.CustomModelsCachePath(loop.base)
	m.models = []sin.ModelEntry{{ID: "stale/row", ContextLength: 16384}}

	typeLine(m, "/reload")
	cmds := m.enter()
	if len(cmds) != 1 || cmds[0].Read == nil {
		t.Fatalf("/reload asked for %d commands, want one refetch read", len(cmds))
	}
	m.apply(cmds[0].Read())
	if !m.noticeErr || !strings.Contains(m.notice, "custom provider 502") {
		t.Fatalf("notice = %q err=%v, want one custom provider error", m.notice, m.noticeErr)
	}
	if len(m.models) != 0 {
		t.Fatalf("a failed refetch restored %d stale rows", len(m.models))
	}
	if m.modelOpen {
		t.Fatal("a failed refetch opened the picker")
	}
}

// TestRunWiringSetsTheCustomCatalogPath proves Run wires the frame's catalog
// path from the provider: a custom session reads its own cache file keyed by
// the provider URL, not the OpenRouter models.json. The frame Run built is
// captured through newFrameModel, so deleting the assignment in run.go leaves
// the frame on sin.ModelsCachePath and fails this test.
func TestRunWiringSetsTheCustomCatalogPath(t *testing.T) {
	base := "http://127.0.0.1:9931/v1"
	sinHome(t, fmt.Sprintf("model \"local/model\"\nprovider-url \"%s\"\n", base))
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	var built *model
	was := newFrameModel
	newFrameModel = func(session string) *model {
		built = was(session)
		return built
	}
	t.Cleanup(func() { newFrameModel = was })

	var out bytes.Buffer
	if code := Run(t.Context(), Options{Once: true, Width: 40, Height: 8, Session: "work", Out: &out, ErrOut: io.Discard}); code != 0 {
		t.Fatalf("--once left %d", code)
	}
	if built == nil {
		t.Fatal("Run built no frame")
	}
	want := sin.CustomModelsCachePath(base)
	if built.catalogPath != want {
		t.Fatalf("catalogPath = %q, want the custom catalog %q", built.catalogPath, want)
	}
	if built.catalogPath == sin.ModelsCachePath() {
		t.Fatalf("the custom frame reads the OpenRouter catalog %q", built.catalogPath)
	}
}

// TestCustomProviderReloadRefetchUpdatesTheWindow proves a /reload refetch whose
// catalog reports a new n_ctx moves the frame's window for the current model,
// so the header and the meter measure against the size the server now serves.
// Deleting the window refresh in applyCatalog's quiet branch fails this test.
func TestCustomProviderReloadRefetchUpdatesTheWindow(t *testing.T) {
	nctx := 16384
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"data":[{"id":"qwen4","meta":{"n_ctx":%d}}]}`, nctx)
	}))
	defer srv.Close()

	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	m := modelFor(t, fakeLog(t, "main"), 80, 24)
	loop := &customProviderLoop{model: "qwen4", base: srv.URL + "/v1", reload: sin.SkillReload{Total: 7}}
	m.agent = loop
	m.catalogPath = sin.CustomModelsCachePath(loop.base)
	// The session runs the model the local server serves.
	m.modelID = "qwen4"

	readModel(t, m, m.command("/model"))
	// Enter on the row switches to it, which is what sets the frame's window.
	m.key(tui.Key{Name: "enter"})
	if m.window != 16384 {
		t.Fatalf("the window after the first read is %d, want 16384", m.window)
	}
	if m.modelID != "qwen4" {
		t.Fatalf("the model is %q, want qwen4", m.modelID)
	}

	// The server restarts with a bigger slot before the operator reloads.
	nctx = 32768
	typeLine(m, "/reload")
	m.apply(m.enter()[0].Read())
	if m.window != 32768 {
		t.Fatalf("the window after the refetch is %d, want the refetched 32768", m.window)
	}
	if got := m.windowFor(m.modelID); got != 32768 {
		t.Fatalf("windowFor = %d, want 32768", got)
	}
}

// TestCustomCatalogRequestNeverCarriesTheOpenRouterKey drives the real loop the
// view builds through openFor: the config names a custom provider, an OpenRouter
// key sits in the environment and would be resolved for any OpenRouter run, and
// the catalog request /model makes carries no Authorization header keyless. With
// a provider key set, it carries that key alone. The loop is the real Agent, so
// the isolation is the one the shipped path has and not a stub's.
func TestCustomCatalogRequestNeverCarriesTheOpenRouterKey(t *testing.T) {
	var gotAuth, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[{"id":"qwen4","meta":{"n_ctx":16384}}]}`)
	}))
	defer srv.Close()

	cases := []struct {
		name        string
		providerKey string
		wantAuth    string
	}{
		{"keyless", "", ""},
		{"provider key", "local-secret", "Bearer local-secret"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf("model \"qwen4\"\nprovider-url \"%s\"\n", srv.URL+"/v1")
			if tc.providerKey != "" {
				body += fmt.Sprintf("provider-key \"%s\"\n", tc.providerKey)
			}
			sinHome(t, body)
			// sinHome clears the key; a real-looking OpenRouter key goes back so
			// a leak would show up in the header the server reads.
			t.Setenv("OPENROUTER_API_KEY", "sk-or-MUST-NOT-LEAK")
			t.Setenv("XDG_CACHE_HOME", t.TempDir())
			t.Chdir(t.TempDir())

			cfg, err := sin.LoadConfig()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Key != "" {
				t.Fatalf("Key = %q, want the OpenRouter key never resolved for a custom provider", cfg.Key)
			}
			sessions, err := sin.SessionRoot(cfg.State, cfg.Workspace)
			if err != nil {
				t.Fatal(err)
			}
			w := agentWiring{buf: &streamBuffer{}, mu: &sync.Mutex{}}
			o, err := openFor(cfg, sessions, Options{Out: io.Discard, ErrOut: io.Discard}, "custom-catalog-key", w)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = o.log.Close()
				if o.release != nil {
					o.release()
				}
			})

			m := newModel("custom-catalog-key")
			m.cols, m.rows = 80, 24
			m.sessionOpened(o)
			m.catalogPath = sin.CustomModelsCachePath(cfg.ProviderURL)

			readModel(t, m, m.command("/model"))
			if gotPath != "/v1/models" {
				t.Fatalf("path = %q, want /v1/models", gotPath)
			}
			if gotAuth != tc.wantAuth {
				t.Fatalf("Authorization = %q, want %q", gotAuth, tc.wantAuth)
			}
			if !m.modelOpen || len(m.models) != 1 || m.models[0].ID != "qwen4" || m.models[0].ContextLength != 16384 {
				t.Fatalf("the custom catalog read = %+v open=%v", m.models, m.modelOpen)
			}
		})
	}
}
