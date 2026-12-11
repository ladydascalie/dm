package sinview

// The route surface's tests: the transcript's one dim line, the /route panel,
// /route-floor, and the picker entries. No terminal and no network: the loop is
// a stub that answers with a table.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dm/internal/sin"
	"dm/internal/tui"
)

// routeStub is a loop that carries a router: it answers Route and Reroute,
// counts the reroutes, and records the floor SetRouteFloor was given.
type routeStub struct {
	table sin.RouteTable
	err   error
	floor int
	sets  int
	// rerouted is the table a reroute answers with, so a test can say the fresh
	// reading differs from the cached one.
	rerouted sin.RouteTable
	reroutes int
}

func (r *routeStub) TurnTyped(context.Context, string, string, []string) error { return nil }

func (r *routeStub) Route(context.Context) sin.RouteTable {
	t := r.table
	t.Floor = r.floor
	if r.err != nil {
		t.Err = r.err
	}
	return t
}

func (r *routeStub) Reroute(context.Context) sin.RouteTable {
	r.reroutes++
	if r.rerouted.Rows != nil || r.rerouted.Err != nil {
		return r.rerouted
	}
	return r.Route(context.Background())
}

func (r *routeStub) SetRouteFloor(floor int) error {
	if floor < 0 {
		return errors.New("bad floor")
	}
	r.floor, r.sets = floor, r.sets+1
	return nil
}

func (r *routeStub) RouteFloor() int { return r.floor }

// routeTableFixture is one pick and one host short of the floor, so the panel
// carries a marked row and an unmarked one.
func routeTableFixture() sin.RouteTable {
	tps, lat, up, slow := 156.0, 1200.0, 99.5, 40.0
	return sin.RouteTable{
		Model: "deepseek/deepseek-v4.1-flash",
		Floor: sin.RouteFloorDefault,
		Order: []string{"deepinfra"},
		Rows: []sin.RouteHost{
			{
				Slug: "deepinfra", Name: "DeepInfra", ContextLength: 1_000_000,
				Prompt: 0.00000011, CacheRead: 0.00000002, Completion: 0.00000024,
				Blended: 0.00000005, Quantization: "fp8",
				Uptime: &up, Throughput: &tps, Latency: &lat,
			},
			{
				Slug: "creek", Name: "Creek", ContextLength: 128_000,
				Prompt: 0.0000001, CacheRead: 0.0000001, Completion: 0.0000002,
				Blended: 0.0000001, Uptime: &up, Throughput: &slow, Latency: &lat,
			},
		},
	}
}

// routeModel builds a model over one log with a router attached.
func routeModel(t *testing.T, r *routeStub) *model {
	t.Helper()
	log := fakeLog(t, "main", userRecord("route it"), assistantRecord("ok"))
	m := modelFor(t, log, 100, 30)
	m.modelID = r.table.Model
	m.agent = r
	return m
}

// routePanelText is the open panel as one string, for the assertions below.
func routePanelText(m *model) string {
	return strings.Join(m.panel, "\n")
}

// TestTranscriptDrawsTheRouteLine pins the one dim transcript line and its
// exact numbers, built from the record the loop wrote.
func TestTranscriptDrawsTheRouteLine(t *testing.T) {
	table := routeTableFixture()
	body := mustJSON(t, table)
	log := fakeLog(t, "main",
		userRecord("route it"),
		sin.Record{Kind: "route", Note: "DeepInfra 500k", Body: body},
		assistantRecord("ok"),
	)
	m := modelFor(t, log, 120, 20)
	view := m.view()
	const want = "route: DeepInfra, $0.110/M in, $0.020/M cache, $0.240/M out, $0.050/M blended, 1M ctx, 156 tok/s"
	if !strings.Contains(view, want) {
		t.Fatalf("the transcript is missing the route line %q:\n%s", want, view)
	}
}

// TestTranscriptRouteLineSurvivesABodyItCannotRead proves a record with no
// readable table still draws its note, so a half-written record is legible.
func TestTranscriptRouteLineSurvivesABodyItCannotRead(t *testing.T) {
	line := routeLine(sin.Record{Kind: "route", Note: "DeepInfra 500k"})
	if line != "route: DeepInfra 500k" {
		t.Fatalf("line = %q, want the note", line)
	}
}

// TestRoutePanelListsEveryHost proves /route opens the panel with every host
// and the eligible mark, the pick first.
func TestRoutePanelListsEveryHost(t *testing.T) {
	r := &routeStub{table: routeTableFixture(), floor: sin.RouteFloorDefault}
	m := routeModel(t, r)
	m.command("/route")
	// The fetch runs on its own goroutine; the test drives it directly.
	m.applyRoute(routeTable{model: m.modelID, table: r.Route(context.Background())})

	if m.panel == nil {
		t.Fatal("/route opened no panel")
	}
	text := routePanelText(m)
	for _, want := range []string{"route", "host", "DeepInfra", "Creek", "1M", "156", "40", "* DeepInfra"} {
		if !strings.Contains(text, want) {
			t.Errorf("the panel is missing %q:\n%s", want, text)
		}
	}
	for _, line := range m.panel {
		if strings.Contains(line, "Creek") && strings.HasPrefix(strings.TrimSpace(line), "*") {
			t.Errorf("Creek is marked under a 500k floor: %s", line)
		}
	}
}

// TestRoutePanelSurvivesAFailedFetch proves a failed lookup leaves a one-line
// notice in the panel rather than an empty table.
func TestRoutePanelSurvivesAFailedFetch(t *testing.T) {
	r := &routeStub{table: routeTableFixture(), floor: sin.RouteFloorDefault, err: errors.New("the host list is unreachable")}
	m := routeModel(t, r)
	m.command("/route")
	m.applyRoute(routeTable{model: m.modelID, table: r.Route(context.Background())})

	if m.panel == nil {
		t.Fatal("/route opened no panel after a failure")
	}
	text := routePanelText(m)
	if !strings.Contains(text, "the host list is unreachable") {
		t.Fatalf("the failure is not named:\n%s", text)
	}
	if strings.Contains(text, "clears the") {
		t.Fatalf("a failed lookup drew a host table:\n%s", text)
	}
}

// TestRouteFloorCommandMovesTheFloor proves /route-floor parses the guard's
// grammar, sets the floor once, and says so in the notice line.
func TestRouteFloorCommandMovesTheFloor(t *testing.T) {
	r := &routeStub{table: routeTableFixture(), floor: sin.RouteFloorDefault}
	m := routeModel(t, r)

	m.command("/route-floor 1m")
	if r.sets != 1 || r.floor != 1_000_000 {
		t.Fatalf("floor = %d after %d sets, want 1m once", r.floor, r.sets)
	}
	if !strings.Contains(m.notice, "1M") || !strings.Contains(m.notice, "cache cleared") {
		t.Fatalf("notice = %q, want the floor and the cache named", m.notice)
	}

	m.command("/route-floor off")
	if r.floor != 0 {
		t.Fatalf("floor = %d, want off", r.floor)
	}
	if !strings.Contains(m.notice, "off") {
		t.Fatalf("notice = %q, want off", m.notice)
	}
}

// TestRouteFloorCommandRefusesABadValue proves a value the guard cannot parse
// is refused in the notice line with the accepted spellings, and the floor is
// left alone.
func TestRouteFloorCommandRefusesABadValue(t *testing.T) {
	r := &routeStub{table: routeTableFixture(), floor: sin.RouteFloorDefault}
	m := routeModel(t, r)

	m.command("/route-floor wide")
	if r.sets != 0 {
		t.Fatalf("a bad value moved the floor %d times", r.sets)
	}
	if !m.noticeErr {
		t.Fatalf("a bad value is not an error notice: %q", m.notice)
	}
	for _, want := range []string{"500k", "1m", "250000", "off", "wide"} {
		if !strings.Contains(m.notice, want) {
			t.Errorf("the refusal is missing %q: %s", want, m.notice)
		}
	}
}

// TestRouteCommandsNeedARouter proves a loop with no router says so, rather
// than answering with an empty table.
func TestRouteCommandsNeedARouter(t *testing.T) {
	log := fakeLog(t, "main")
	m := modelFor(t, log, 100, 30)
	// A plain chat loop is the keyless shape: it has no router at all.
	m.agent = plainLoop{}
	m.command("/route")
	if !m.noticeErr || !strings.Contains(m.notice, "no router") {
		t.Fatalf("/route notice = %q, want the keyless refusal", m.notice)
	}
	m.command("/route-floor 1m")
	if !m.noticeErr || !strings.Contains(m.notice, "no router") {
		t.Fatalf("/route-floor notice = %q, want the keyless refusal", m.notice)
	}
}

// plainLoop is a loop with no router at all: the keyless one-shot's shape.
type plainLoop struct{}

func (plainLoop) TurnTyped(context.Context, string, string, []string) error { return nil }

// TestRouteCommandsAreInTheTable proves both commands are named once, in the
// table the picker lists and the line dispatches.
func TestRouteCommandsAreInTheTable(t *testing.T) {
	for _, name := range []string{"/route", "/reroute", "/route-floor"} {
		entry, ok := lookupCommand(name)
		if !ok {
			t.Fatalf("%s is not in the command table", name)
		}
		if entry.Hint == "" {
			t.Errorf("%s has no hint for the picker", name)
		}
	}
	if entry, _ := lookupCommand("/route-floor"); !entry.Arg {
		t.Error("/route-floor takes no argument, so the picker never opens its line")
	}
}

// TestRoutePanelClosesOnTheNextKey proves the panel is a glance: a scroll key
// moves it and any other key puts the session back.
func TestRoutePanelClosesOnTheNextKey(t *testing.T) {
	r := &routeStub{table: routeTableFixture(), floor: sin.RouteFloorDefault}
	m := routeModel(t, r)
	m.applyRoute(routeTable{table: r.Route(context.Background())})
	if m.panel == nil {
		t.Fatal("no panel to close")
	}
	m.key(tui.Key{Name: "x"})
	if m.panel != nil {
		t.Fatal("a plain key left the panel open")
	}
}

// mustJSON marshals a table into the body a route record carries.
func mustJSON(t *testing.T, table sin.RouteTable) string {
	t.Helper()
	b, err := jsonMarshal(table)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// jsonMarshal is encoding/json's Marshal, named so this file's import list
// stays the two packages the tests read.
func jsonMarshal(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

// TestRunRoutesPrintsTheTable proves the headless door prints the same table
// --routes promises, and needs no session to do it. The router reads a stub
// server through the seam, so nothing reaches the network.
func TestRunRoutesPrintsTheTable(t *testing.T) {
	sinHome(t, "model \"test/model\"\n")
	t.Setenv("OPENROUTER_API_KEY", "k")
	t.Chdir(t.TempDir())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer k" {
			t.Errorf("Authorization = %q, want the config's key", got)
		}
		fmt.Fprint(w, `{"data":{"endpoints":[`+
			`{"tag":"deepinfra/turbo","provider_name":"DeepInfra","context_length":1000000,`+
			`"uptime_last_30m":99.5,"throughput_last_30m":{"p50":156},"latency_last_30m":{"p50":1200},`+
			`"pricing":{"prompt":"0.00000011","completion":"0.00000024","input_cache_read":"0.00000002"}},`+
			`{"tag":"creek/fast","provider_name":"Creek","context_length":128000,`+
			`"uptime_last_30m":99.5,"throughput_last_30m":{"p50":40},"latency_last_30m":{"p50":1200},`+
			`"pricing":{"prompt":"0.0000001","completion":"0.0000002","input_cache_read":"0.0000001"}}`+
			`]}}`)
	}))
	defer srv.Close()

	was := routeReader
	routeReader = func(cfg sin.Config) *sin.Router {
		return &sin.Router{Key: cfg.Key, Floor: cfg.RouteFloor, URL: srv.URL}
	}
	t.Cleanup(func() { routeReader = was })

	var out, errOut strings.Builder
	code := runHeadless(context.Background(), Options{
		Out:      &out,
		ErrOut:   &errOut,
		Headless: Headless{Routes: true},
	}, "")
	if code != 0 {
		t.Fatalf("exit %d, stderr %s", code, errOut.String())
	}
	got := out.String()
	for _, want := range []string{"route test/model", "floor 500k", "pinned DeepInfra", "DeepInfra", "Creek", "1M", "156"} {
		if !strings.Contains(got, want) {
			t.Errorf("--routes is missing %q:\n%s", want, got)
		}
	}
}

// TestRunRoutesFailureExitsNonZero proves a failed lookup says so on stderr and
// exits non-zero, so a script can trust the door.
func TestRunRoutesFailureExitsNonZero(t *testing.T) {
	sinHome(t, "model \"test/model\"\n")
	t.Setenv("OPENROUTER_API_KEY", "k")
	t.Chdir(t.TempDir())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	was := routeReader
	routeReader = func(cfg sin.Config) *sin.Router {
		return &sin.Router{Key: cfg.Key, Floor: cfg.RouteFloor, URL: srv.URL}
	}
	t.Cleanup(func() { routeReader = was })

	var out, errOut strings.Builder
	code := runHeadless(context.Background(), Options{
		Out:      &out,
		ErrOut:   &errOut,
		Headless: Headless{Routes: true},
	}, "")
	if code == 0 {
		t.Fatalf("exit %d, want a failure", code)
	}
	if !strings.Contains(out.String(), "route test/model:") {
		t.Fatalf("the failure is not named:\n%s", out.String())
	}
}

// TestRunRoutesWithoutAKeySaysSo proves the keyless run writes one line and
// exits non-zero, instead of an empty table.
func TestRunRoutesWithoutAKeySaysSo(t *testing.T) {
	sinHome(t, "model \"test/model\"\n")
	t.Chdir(t.TempDir())

	var out, errOut strings.Builder
	code := runHeadless(context.Background(), Options{
		Out:      &out,
		ErrOut:   &errOut,
		Headless: Headless{Routes: true},
	}, "")
	if code == 0 {
		t.Fatal("a keyless --routes succeeded")
	}
	if !strings.Contains(errOut.String(), "--routes needs the key") {
		t.Fatalf("stderr = %q, want the key named", errOut.String())
	}
}

// TestRerouteOpensItsPanelAndPinsTheNewHost proves /reroute reads the list
// again through the loop's own door, opens the table under its own header, and
// says in the notice line which host it pinned. A reroute that only showed a
// table would leave the operator guessing what changed.
func TestRerouteOpensItsPanelAndPinsTheNewHost(t *testing.T) {
	r := &routeStub{table: routeTableFixture(), floor: sin.RouteFloorDefault}
	creek := routeTableFixture()
	creek.Order = []string{"creek"}
	creek.Rows = []sin.RouteHost{creek.Rows[1], creek.Rows[0]}
	r.rerouted = creek
	m := routeModel(t, r)

	cmds := m.command("/reroute")
	if len(cmds) != 1 {
		t.Fatalf("/reroute asked for %d commands, want the fetch", len(cmds))
	}
	if !strings.Contains(m.notice, "reading the host list again") {
		t.Fatalf("the notice during the fetch is %q", m.notice)
	}
	m.apply(cmds[0].Read())

	if r.reroutes != 1 {
		t.Fatalf("the loop was asked to reroute %d times, want once", r.reroutes)
	}
	if m.panel == nil {
		t.Fatal("/reroute opened no panel")
	}
	if got := m.panel[0]; !strings.HasPrefix(got, "reroute") {
		t.Fatalf("the panel header is %q, want it to name the reroute", got)
	}
	if m.noticeErr {
		t.Fatalf("a good reroute is an error notice: %q", m.notice)
	}
	for _, want := range []string{"pinned to Creek", "$0.100/M blended"} {
		if !strings.Contains(strings.ToLower(routePanelText(m))+strings.ToLower(m.notice), strings.ToLower(want)) {
			t.Errorf("the reroute does not say %q: notice %q panel\n%s", want, m.notice, routePanelText(m))
		}
	}
}

// TestRerouteSurvivesAFailedFetch proves a read that fails names the failure,
// puts it in the notice line, and still opens the panel: the operator reads what
// went wrong instead of an empty table.
func TestRerouteSurvivesAFailedFetch(t *testing.T) {
	r := &routeStub{table: routeTableFixture(), floor: sin.RouteFloorDefault}
	r.rerouted = sin.RouteTable{Model: "deepseek/deepseek-v4.1-flash", Err: errors.New("the host list is unreachable")}
	m := routeModel(t, r)

	cmds := m.command("/reroute")
	m.apply(cmds[0].Read())

	if !m.noticeErr || !strings.Contains(m.notice, "the host list is unreachable") {
		t.Fatalf("notice = %q (err %v), want the failure named", m.notice, m.noticeErr)
	}
	if m.panel == nil {
		t.Fatal("a failed reroute opened no panel")
	}
	if text := routePanelText(m); !strings.Contains(text, "the host list is unreachable") {
		t.Fatalf("the failure is not in the table:\n%s", text)
	}
}

// TestRerouteSaysWhenNothingPins proves the empty case is said in words: a list
// whose hosts all fail the floors leaves the request unpinned, and the notice
// says so rather than claiming a pin.
func TestRerouteSaysWhenNothingPins(t *testing.T) {
	r := &routeStub{table: routeTableFixture(), floor: sin.RouteFloorDefault}
	r.rerouted = sin.RouteTable{Model: "deepseek/deepseek-v4.1-flash", Rows: routeTableFixture().Rows[1:]}
	m := routeModel(t, r)

	cmds := m.command("/reroute")
	m.apply(cmds[0].Read())

	if m.noticeErr {
		t.Fatalf("the empty case is an error notice: %q", m.notice)
	}
	if !strings.Contains(m.notice, "unpinned") {
		t.Fatalf("notice = %q, want it to say the request goes unpinned", m.notice)
	}
}

// TestRerouteNeedsARouter proves a loop with no key says so, rather than opening
// a panel it never filled.
func TestRerouteNeedsARouter(t *testing.T) {
	log := fakeLog(t, "main")
	m := modelFor(t, log, 100, 30)
	m.agent = plainLoop{}
	if cmds := m.command("/reroute"); len(cmds) != 0 {
		t.Fatalf("a keyless loop asked for %d commands", len(cmds))
	}
	if !m.noticeErr || !strings.Contains(m.notice, "no router") {
		t.Fatalf("/reroute notice = %q, want the keyless refusal", m.notice)
	}
	if m.panel != nil {
		t.Fatal("a keyless /reroute opened a panel")
	}
}
