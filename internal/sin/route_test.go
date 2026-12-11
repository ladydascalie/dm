package sin

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const routeTestModel = "deepseek/deepseek-v4.1-flash"

// The two hosts of the blend case. DeepInfra charges the dearer prompt and the
// cheaper cache read; Creek is the other way round.
const (
	hostDeepInfra = `{"tag":"deepinfra/turbo","provider_name":"DeepInfra","context_length":1000000,` +
		`"uptime_last_30m":99.5,"throughput_last_30m":{"p50":100},"latency_last_30m":{"p50":1200},` +
		`"pricing":{"prompt":"0.0000004","completion":"0.0000016","input_cache_read":"0.00000004"}}`
	hostCreek = `{"tag":"creek/fast","provider_name":"Creek","context_length":1000000,` +
		`"uptime_last_30m":99.5,"throughput_last_30m":{"p50":200},"latency_last_30m":{"p50":900},` +
		`"pricing":{"prompt":"0.0000001","completion":"0.0000002","input_cache_read":"0.000001"}}`
)

// hostShrunk is DeepInfra after it cut its context window below the floor: the
// same host, the same price, no longer able to carry the session.
const hostShrunk = `{"tag":"deepinfra/turbo","provider_name":"DeepInfra","context_length":128000,` +
	`"uptime_last_30m":99.5,"throughput_last_30m":{"p50":100},"latency_last_30m":{"p50":1200},` +
	`"pricing":{"prompt":"0.0000004","completion":"0.0000016","input_cache_read":"0.00000004"}}`

// routeAPI is an httptest server for one model's endpoint list. It counts what
// it served, records each request, and a test may change the answer or hold it
// open.
type routeAPI struct {
	mu       sync.Mutex
	requests int
	paths    []string
	auth     []string
	status   int
	body     string
	gate     chan struct{}
}

func (a *routeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	a.requests++
	a.paths = append(a.paths, r.RequestURI)
	a.auth = append(a.auth, r.Header.Get("Authorization"))
	status, body, gate := a.status, a.body, a.gate
	a.mu.Unlock()

	if gate != nil {
		<-gate
	}
	if status != 0 && status != http.StatusOK {
		w.WriteHeader(status)
		return
	}
	_, _ = io.WriteString(w, body)
}

func (a *routeAPI) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.requests
}

func (a *routeAPI) path(i int) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.paths[i]
}

func (a *routeAPI) authorization(i int) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.auth[i]
}

func (a *routeAPI) set(status int, body string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.status, a.body = status, body
}

// hold blocks every answer on a gate, which release then opens.
func (a *routeAPI) hold() chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.gate == nil {
		a.gate = make(chan struct{})
	}
	return a.gate
}

func (a *routeAPI) release() {
	close(a.hold())
}

// testClock is the router's clock, moved by hand.
type testClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

// routeBody is the endpoint list as the API sends it: prices are decimal
// strings and an unmeasured reading is null.
func routeBody(endpoints ...string) string {
	return `{"data":{"id":"` + routeTestModel + `","endpoints":[` + strings.Join(endpoints, ",") + `]}}`
}

// newRouteServer serves body and returns a router that reads it, with the clock
// fixed at the day the mix was measured.
func newRouteServer(t *testing.T, body string) (*Router, *routeAPI, *testClock) {
	t.Helper()
	api := &routeAPI{body: body}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	clock := &testClock{at: time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC)}
	r := &Router{
		Key:   "test-key",
		HTTP:  srv.Client(),
		URL:   srv.URL,
		Floor: RouteFloorDefault,
		now:   clock.now,
	}
	return r, api, clock
}

// routeRow is a ranked row built by hand, for the pure ranking tests.
func routeRow(slug string, blended, tps float64) RouteHost {
	return RouteHost{
		Slug:          slug,
		Name:          slug,
		ContextLength: 1_000_000,
		Prompt:        blended,
		CacheRead:     blended,
		Blended:       blended,
		Throughput:    &tps,
	}
}

func rowBySlug(t *testing.T, rows []RouteHost, slug string) RouteHost {
	t.Helper()
	for _, row := range rows {
		if row.Slug == slug {
			return row
		}
	}
	t.Fatalf("no row for %q in %+v", slug, rows)
	return RouteHost{}
}

func wantSlugs(want string, got []string) bool {
	return strings.Join(got, ",") == want
}

func TestRouteOrderBlendsTheAccountMix(t *testing.T) {
	r, api, _ := newRouteServer(t, routeBody(hostCreek, hostDeepInfra))
	slugs, rows, err := r.Order(context.Background(), routeTestModel+":free")
	if err != nil {
		t.Fatal(err)
	}
	deep, creek := rowBySlug(t, rows, "deepinfra"), rowBySlug(t, rows, "creek")

	// The case only means something if the prompt price picks the other host.
	if deep.Prompt <= creek.Prompt {
		t.Fatalf("DeepInfra's prompt must be the dearer one: deep=%v creek=%v", deep.Prompt, creek.Prompt)
	}
	// 0.036 * 4e-7 + 0.964 * 4e-8 + 0.0049 * 1.6e-6.
	if want := 6.08e-8; math.Abs(deep.Blended-want) > 1e-15 {
		t.Fatalf("DeepInfra blended = %v, want %v", deep.Blended, want)
	}
	if deep.Blended >= creek.Blended {
		t.Fatalf("the blend keeps the dear host: deep=%v creek=%v", deep.Blended, creek.Blended)
	}
	if !wantSlugs("deepinfra,creek", slugs) {
		t.Fatalf("order = %v, want deepinfra,creek", slugs)
	}
	// encodeURI on the model keeps the namespace slash and the :free variant.
	if want := "/api/v1/models/deepseek/deepseek-v4.1-flash:free/endpoints"; api.path(0) != want {
		t.Fatalf("path = %q, want %q", api.path(0), want)
	}
	if want := "Bearer test-key"; api.authorization(0) != want {
		t.Fatalf("authorization = %q, want %q", api.authorization(0), want)
	}
}

func TestRouteRowsReadTheWire(t *testing.T) {
	cases := []struct {
		name      string
		endpoint  string
		wantSlug  string
		wantName  string
		wantTPS   string
		wantLat   string
		wantCache string
	}{
		{
			name: "tag's first segment is the slug, workload p50 wins",
			endpoint: `{"tag":"deepinfra/turbo","provider_name":"DeepInfra","name":"DeepSeek | DeepInfra",` +
				`"context_length":1000000,"quantization":"fp8","uptime_last_30m":99.5,` +
				`"throughput_last_30m":{"p50":50},"latency_last_30m":{"p50":900},` +
				`"perf_last_30m_by_workload":{"text_generation":{"throughput":{"p50":156},` +
				`"latency":{"p50":1200}}},"pricing":{"prompt":"0.0000004","completion":"0.0000016",` +
				`"input_cache_read":"0.00000004"}}`,
			wantSlug:  "deepinfra",
			wantName:  "DeepInfra",
			wantTPS:   "156",
			wantLat:   "1.20s",
			wantCache: "$0.040",
		},
		{
			name:      "no tag falls back to the provider label, top-level p50 next",
			endpoint:  `{"provider_name":"Fireworks AI","name":"Fireworks AI | DeepSeek","context_length":1000000,"throughput_last_30m":{"p50":90},"latency_last_30m":{"p50":800},"pricing":{"prompt":"0.0000002","completion":"0.000001","input_cache_read":"0.0000002"}}`,
			wantSlug:  "fireworksai",
			wantName:  "Fireworks AI",
			wantTPS:   "90",
			wantLat:   "0.80s",
			wantCache: "$0.200",
		},
		{
			name:      "no provider_name takes the name before the pipe, empty tag included",
			endpoint:  `{"tag":null,"name":"Novita | DeepSeek","context_length":1000000,"uptime_last_30m":null,"throughput_last_30m":{"p50":120},"pricing":{"prompt":"0.0000002","completion":"0.000001","input_cache_read":"0.0000002"}}`,
			wantSlug:  "novita",
			wantName:  "Novita",
			wantTPS:   "120",
			wantLat:   "-",
			wantCache: "$0.200",
		},
		{
			name:      "both readings null is unknown, never zero",
			endpoint:  `{"tag":"blind/host","provider_name":"Blind","context_length":1000000,"throughput_last_30m":{"p50":null},"latency_last_30m":null,"perf_last_30m_by_workload":{"text_generation":{"throughput":null,"latency":null}},"pricing":{"prompt":"0.0000002","completion":"0.000001","input_cache_read":"0.0000002"}}`,
			wantSlug:  "blind",
			wantName:  "Blind",
			wantTPS:   "-",
			wantLat:   "-",
			wantCache: "$0.200",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, _, _ := newRouteServer(t, routeBody(c.endpoint))
			rows, err := r.Hosts(context.Background(), routeTestModel, false)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 1 {
				t.Fatalf("rows = %+v, want one", rows)
			}
			row := rows[0]
			if row.Slug != c.wantSlug || row.Name != c.wantName {
				t.Fatalf("slug, name = %q, %q, want %q, %q", row.Slug, row.Name, c.wantSlug, c.wantName)
			}
			if got := Throughput(row.Throughput); got != c.wantTPS {
				t.Fatalf("throughput = %q, want %q", got, c.wantTPS)
			}
			if got := Latency(row.Latency); got != c.wantLat {
				t.Fatalf("latency = %q, want %q", got, c.wantLat)
			}
			if got := PricePerMillion(row.CacheRead); got != c.wantCache {
				t.Fatalf("cache price = %q, want %q", got, c.wantCache)
			}
		})
	}
}

func TestRouteUnlistedCachePriceIsThePromptPrice(t *testing.T) {
	// No input_cache_read: such a host bills every re-read at full price.
	body := routeBody(`{"tag":"plain/host","provider_name":"Plain","context_length":1000000,` +
		`"uptime_last_30m":99,"throughput_last_30m":{"p50":120},` +
		`"pricing":{"prompt":"0.0000002","completion":"0.000001"}}`)
	r, _, _ := newRouteServer(t, body)
	rows, err := r.Hosts(context.Background(), routeTestModel, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %+v, want one", rows)
	}
	row := rows[0]
	if row.CacheRead != row.Prompt {
		t.Fatalf("cache read = %v, want the prompt price %v", row.CacheRead, row.Prompt)
	}
	// 2e-7 + 0.0049 * 1e-6.
	if want := 2.049e-7; math.Abs(row.Blended-want) > 1e-18 {
		t.Fatalf("blended = %v, want %v", row.Blended, want)
	}
}

func TestRouteRankKeepsTheCheapestRowPerSlug(t *testing.T) {
	// Both deepinfra tiers clear the floor, and the cheaper one is the slower
	// one. Dedupe runs before the band, so the cheap tier competes and the fast
	// one is gone: creek, the faster host, then deepinfra at its cheaper price.
	rows := []RouteHost{
		routeRow("deepinfra", 2e-6, 300),
		routeRow("deepinfra", 1e-6, 90),
		routeRow("creek", 1.2e-6, 120),
	}
	got := Rank(rows, 0, RouteMinThroughput, routeMaxHosts)
	if !wantSlugs("creek,deepinfra", slugsOf(got)) {
		t.Fatalf("rank = %v, want creek,deepinfra", slugsOf(got))
	}
	if deep := rowBySlug(t, got, "deepinfra"); deep.Blended != 1e-6 {
		t.Fatalf("deepinfra kept blended %v, want the cheapest 1e-6", deep.Blended)
	}
}

func TestRouteRankBand(t *testing.T) {
	cases := []struct {
		name string
		rows []RouteHost
		want string
	}{
		{
			name: "inside the band competes on throughput, outside on cost",
			rows: []RouteHost{
				routeRow("cheap", 1e-6, 100),
				routeRow("mid", 1.2e-6, 300),
				routeRow("far", 1.5e-6, 900),
			},
			want: "mid,cheap,far",
		},
		{
			name: "the band edge is 1.25x the cheapest",
			rows: []RouteHost{
				routeRow("cheap", 1e-6, 100),
				routeRow("inside", 1.2499e-6, 300),
				routeRow("outside", 1.2501e-6, 900),
			},
			want: "inside,cheap,outside",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := slugsOf(Rank(c.rows, 0, RouteMinThroughput, routeMaxHosts)); !wantSlugs(c.want, got) {
				t.Fatalf("rank = %v, want %s", got, c.want)
			}
		})
	}
}

// stageHost is one endpoint for the stage cases: uptime and throughput are
// written raw so a case can send null.
func stageHost(tag string, context int, uptime, throughput string) string {
	return fmt.Sprintf(
		`{"tag":%q,"provider_name":%q,"context_length":%d,"uptime_last_30m":%s,`+
			`"throughput_last_30m":%s,"pricing":{"prompt":"0.0000002","completion":"0.000001",`+
			`"input_cache_read":"0.0000002"}}`,
		tag, tag, context, uptime, throughput)
}

func TestRouteOrderStages(t *testing.T) {
	cases := []struct {
		name      string
		endpoints []string
		want      string
		wantRows  int
	}{
		{
			name:      "the first stage keeps the fast host",
			endpoints: []string{stageHost("fast/one", 1_000_000, "99", `{"p50":90}`), stageHost("slow/two", 1_000_000, "99", `{"p50":20}`)},
			want:      "fast",
			wantRows:  2,
		},
		{
			name:      "80 relaxes to 50",
			endpoints: []string{stageHost("mid/one", 1_000_000, "99", `{"p50":60}`), stageHost("slow/two", 1_000_000, "99", `{"p50":20}`)},
			want:      "mid",
			wantRows:  2,
		},
		{
			name:      "50 relaxes to 0",
			endpoints: []string{stageHost("slow/one", 1_000_000, "99", `{"p50":30}`)},
			want:      "slow",
			wantRows:  1,
		},
		{
			name:      "a missing throughput reading never qualifies",
			endpoints: []string{stageHost("blind/one", 1_000_000, "99", "null")},
			want:      "",
			wantRows:  1,
		},
		{
			name:      "context never relaxes",
			endpoints: []string{stageHost("small/one", RouteFloorDefault-1, "99", `{"p50":900}`)},
			want:      "",
			wantRows:  1,
		},
		{
			name:      "uptime never relaxes",
			endpoints: []string{stageHost("flaky/one", 1_000_000, "97.9", `{"p50":900}`)},
			want:      "",
			wantRows:  1,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, _, _ := newRouteServer(t, routeBody(c.endpoints...))
			slugs, rows, err := r.Order(context.Background(), routeTestModel)
			if err != nil {
				t.Fatal(err)
			}
			if !wantSlugs(c.want, slugs) {
				t.Fatalf("order = %v, want %q", slugs, c.want)
			}
			if len(rows) != c.wantRows {
				t.Fatalf("rows = %d, want %d", len(rows), c.wantRows)
			}
		})
	}
}

func TestRouteEligibility(t *testing.T) {
	tps := func(v float64) *float64 { return &v }
	cases := []struct {
		name string
		row  RouteHost
		want bool
	}{
		{"a host on both floors clears", RouteHost{ContextLength: RouteFloorDefault, Throughput: tps(80), Uptime: tps(98)}, true},
		{"one token short of the floor fails", RouteHost{ContextLength: RouteFloorDefault - 1, Throughput: tps(900), Uptime: tps(99)}, false},
		{"a throughput floor short fails", RouteHost{ContextLength: 1_000_000, Throughput: tps(79.9), Uptime: tps(99)}, false},
		{"an unmeasured throughput is never eligible", RouteHost{ContextLength: 1_000_000, Uptime: tps(99)}, false},
		{"an unmeasured uptime passes", RouteHost{ContextLength: 1_000_000, Throughput: tps(120)}, true},
		{"97.9 percent uptime fails", RouteHost{ContextLength: 1_000_000, Throughput: tps(120), Uptime: tps(97.9)}, false},
		{"98 percent uptime passes", RouteHost{ContextLength: 1_000_000, Throughput: tps(120), Uptime: tps(98)}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := eligible(c.row, RouteFloorDefault, RouteMinThroughput); got != c.want {
				t.Fatalf("eligible = %v, want %v", got, c.want)
			}
		})
	}
}

func TestRouteRankLimit(t *testing.T) {
	var rows []RouteHost
	for i := 1; i <= 7; i++ {
		rows = append(rows, routeRow(fmt.Sprintf("host%d", i), float64(i)*1e-7, 120))
	}
	got := slugsOf(Rank(rows, 0, RouteMinThroughput, routeMaxHosts))
	if !wantSlugs("host1,host2,host3,host4,host5", got) {
		t.Fatalf("rank = %v, want the cheapest five", got)
	}
	if got := Rank(rows, 0, RouteMinThroughput, 3); len(got) != 3 {
		t.Fatalf("limit 3 returned %d rows", len(got))
	}
	if got := Rank(rows, 0, RouteMinThroughput, 0); got != nil {
		t.Fatalf("limit 0 returned %v, want none", got)
	}
}

func TestRouteCacheWindow(t *testing.T) {
	r, api, clock := newRouteServer(t, routeBody(hostDeepInfra))
	ctx := context.Background()

	if _, err := r.Hosts(ctx, routeTestModel, false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Hosts(ctx, routeTestModel, false); err != nil {
		t.Fatal(err)
	}
	if got := api.count(); got != 1 {
		t.Fatalf("the second call asked the server: %d requests", got)
	}

	clock.advance(routeCacheTTL - time.Second)
	if _, err := r.Hosts(ctx, routeTestModel, false); err != nil {
		t.Fatal(err)
	}
	if got := api.count(); got != 1 {
		t.Fatalf("a call one second inside the window asked again: %d requests", got)
	}

	clock.advance(2 * time.Second)
	if _, err := r.Hosts(ctx, routeTestModel, false); err != nil {
		t.Fatal(err)
	}
	if got := api.count(); got != 2 {
		t.Fatalf("a call past 15 minutes served the cache: %d requests", got)
	}

	if _, err := r.Hosts(ctx, routeTestModel, true); err != nil {
		t.Fatal(err)
	}
	if got := api.count(); got != 3 {
		t.Fatalf("refresh read the cache: %d requests", got)
	}
}

func TestRouteFailureWindow(t *testing.T) {
	r, api, clock := newRouteServer(t, routeBody(hostDeepInfra))
	ctx := context.Background()
	api.set(http.StatusInternalServerError, "")

	rows, err := r.Hosts(ctx, routeTestModel, false)
	if err == nil {
		t.Fatalf("a 500 was not an error: rows = %+v", rows)
	}
	if rows != nil {
		t.Fatalf("a failed fetch returned rows: %+v", rows)
	}

	// The failure is cached, so an unknown model is not refetched every turn.
	if _, err := r.Hosts(ctx, routeTestModel, false); err == nil {
		t.Fatal("the cached failure came back as a success")
	}
	if got := api.count(); got != 1 {
		t.Fatalf("the cached failure asked again: %d requests", got)
	}

	clock.advance(routeErrorTTL - time.Second)
	if _, err := r.Hosts(ctx, routeTestModel, false); err == nil {
		t.Fatal("the cached failure expired early")
	}
	if got := api.count(); got != 1 {
		t.Fatalf("a call one second inside the error window asked again: %d requests", got)
	}

	api.set(0, routeBody(hostDeepInfra))
	clock.advance(2 * time.Second)
	rows, err = r.Hosts(ctx, routeTestModel, false)
	if err != nil {
		t.Fatalf("the retry after two minutes failed: %v", err)
	}
	if got := api.count(); got != 2 {
		t.Fatalf("the retry made %d requests, want 2", got)
	}
	if len(rows) != 1 {
		t.Fatalf("the retry returned %+v, want one row", rows)
	}
}

func TestRouteConcurrentCallersShareOneFetch(t *testing.T) {
	r, api, _ := newRouteServer(t, routeBody(hostDeepInfra))
	api.hold()
	ctx := context.Background()

	start := make(chan struct{})
	rows := make([][]RouteHost, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range rows {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			rows[i], errs[i] = r.Hosts(ctx, routeTestModel, false)
		}(i)
	}
	// The first caller is inside the handler; give the second time to join the
	// same fetch, then let the answer out.
	close(start)
	waitForRequests(t, api, 1)
	time.Sleep(50 * time.Millisecond)
	api.release()
	wg.Wait()

	if got := api.count(); got != 1 {
		t.Fatalf("concurrent callers made %d requests, want 1", got)
	}
	for i := range rows {
		if errs[i] != nil || len(rows[i]) != 1 {
			t.Fatalf("caller %d: rows=%+v err=%v", i, rows[i], errs[i])
		}
	}
}

// waitForRequests blocks until the fixture has served n requests.
func waitForRequests(t *testing.T, api *routeAPI, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for api.count() < n {
		if time.Now().After(deadline) {
			t.Fatalf("the fixture served %d requests, want %d", api.count(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestRouteBadResponses(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"a 500 is an error", http.StatusInternalServerError, ""},
		{"malformed json is an error", 0, `{"data":{"endpoints":`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, api, _ := newRouteServer(t, c.body)
			api.set(c.status, c.body)
			rows, err := r.Hosts(context.Background(), routeTestModel, false)
			if err == nil {
				t.Fatalf("no error: rows = %+v", rows)
			}
			if rows != nil {
				t.Fatalf("rows = %+v, want none", rows)
			}
		})
	}
}

func TestRouteFormatting(t *testing.T) {
	eighty := 156.4
	free := 0.0
	unlisted := math.Inf(1)
	latency := 1234.0
	cases := []struct {
		name string
		got  string
		want string
	}{
		{"a cheap cache price", PricePerMillion(0.00000004), "$0.040"},
		{"a price under a tenth of a cent", PricePerMillion(0.000000001), "$0.0010"},
		{"a dollar a million", PricePerMillion(0.000001), "$1.00"},
		{"a free endpoint", PricePerMillion(free), "free"},
		{"an unlisted price", PricePerMillion(unlisted), "-"},
		{"throughput rounds", Throughput(&eighty), "156"},
		{"unmeasured throughput", Throughput(nil), "-"},
		{"latency reads in seconds", Latency(&latency), "1.23s"},
		{"unmeasured latency", Latency(nil), "-"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.got != c.want {
				t.Fatalf("%s = %q, want %q", c.name, c.got, c.want)
			}
		})
	}
}

// TestRerouteReadsPastTheCache pins the one difference between the two doors:
// /route serves the cache inside its window, and a reroute asks the API again,
// so a host whose limits moved mid-session is judged on the reading now rather
// than the one fifteen minutes old.
func TestRerouteReadsPastTheCache(t *testing.T) {
	r, api, _ := newRouteServer(t, routeBody(hostDeepInfra))
	ctx := context.Background()

	if _, err := r.Hosts(ctx, routeTestModel, false); err != nil {
		t.Fatal(err)
	}
	if got := r.Route(ctx, routeTestModel); !wantSlugs("deepinfra", got.Order) {
		t.Fatalf("the first read pinned %v, want the one host listed", got.Order)
	}

	// DeepInfra's window drops under the session, which is the case the command
	// is for: the cached list would keep the dead host pinned.
	api.set(0, routeBody(hostShrunk, hostCreek))
	if got := r.Route(ctx, routeTestModel); !wantSlugs("deepinfra", got.Order) {
		t.Fatalf("the plain read saw the shrunk window, so the cache is not what served it: %v", got.Order)
	}
	if got := api.count(); got != 1 {
		t.Fatalf("the plain read asked the server: %d requests", got)
	}

	got := r.Reroute(ctx, routeTestModel)
	if got.Err != nil {
		t.Fatal(got.Err)
	}
	if !wantSlugs("creek", got.Order) {
		t.Fatalf("the reroute pinned %v, want the host that still clears the floor", got.Order)
	}
	if n := api.count(); n != 2 {
		t.Fatalf("the reroute made %d requests in all, want one more", n)
	}

	// The fresh rows are the cache's now, so the next plain read ranks them and
	// makes no request of its own.
	if got := r.Route(ctx, routeTestModel); !wantSlugs("creek", got.Order) {
		t.Fatalf("the plain read after a reroute pinned %v, want the reroute's answer", got.Order)
	}
	if n := api.count(); n != 2 {
		t.Fatalf("the plain read after a reroute asked again: %d requests", n)
	}
}

// TestRerouteKeepsTheLastGoodReadingOnAFailure proves a blip on a reroute costs
// a notice and not the pin: the failed read is reported, and the rows the
// session already had still rank for the next turn.
func TestRerouteKeepsTheLastGoodReadingOnAFailure(t *testing.T) {
	r, api, _ := newRouteServer(t, routeBody(hostDeepInfra))
	ctx := context.Background()

	if _, err := r.Hosts(ctx, routeTestModel, false); err != nil {
		t.Fatal(err)
	}
	api.set(http.StatusInternalServerError, "")

	got := r.Reroute(ctx, routeTestModel)
	if got.Err == nil {
		t.Fatalf("a 500 on a reroute came back as a success: %+v", got)
	}
	if got.Pinned() || len(got.Rows) != 0 {
		t.Fatalf("a failed reroute answered rows: %+v", got)
	}

	// The good reading survived, so the session is still pinned by it.
	after := r.Route(ctx, routeTestModel)
	if after.Err != nil {
		t.Fatalf("the reading before the failure was lost: %v", after.Err)
	}
	if !wantSlugs("deepinfra", after.Order) {
		t.Fatalf("order after a failed reroute = %v, want the pin it had", after.Order)
	}
	if n := api.count(); n != 2 {
		t.Fatalf("the read after the failure asked the server: %d requests", n)
	}
}
