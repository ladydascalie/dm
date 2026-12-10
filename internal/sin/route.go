package sin

// The router reads one model's OpenRouter endpoint list, turns every endpoint
// into a row, and ranks the rows the way the openrouter-discount-guard extension
// does: context and uptime are hard floors, throughput relaxes in stages, and
// the survivors compete on the blended cost this account pays.
//
// It is a port, so the constants and every comparison are the extension's. What
// it does not carry is the extension's fail-open choice: a failed lookup is
// returned to the caller, and the caller decides what that costs a turn.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The floors, verbatim from openrouter-discount-guard.ts.
const (
	// RouteFloorDefault is the context window a host must hold to carry a
	// session.
	RouteFloorDefault = 500_000
	// RouteMinThroughput is the p50 tok/s a host must reach at the first
	// stage.
	RouteMinThroughput = 80

	// routeMaxHosts is how many hosts the pinned order names.
	routeMaxHosts = 5
	// routePriceBand is the multiple of the cheapest blended cost inside which
	// hosts compete on throughput instead of cost.
	routePriceBand = 1.25
	// routeMinUptime is the 30-minute uptime percentage a host must hold. One
	// retry costs more than the discount saves.
	routeMinUptime = 98
	routeCacheTTL  = 15 * time.Minute
	routeErrorTTL  = 2 * time.Minute
	routeTimeout   = 8 * time.Second
)

// routeStages relax the throughput floor when a stage routes nowhere, so a bad
// window costs speed and never control. Context and uptime never relax.
var routeStages = [...]float64{RouteMinThroughput, 50, 0}

// The mix this account measured on 2026-10-18: 96.4% of prompt tokens were
// cache reads and completion tokens were 0.49% of prompt. An agentic session
// re-reads a large context every turn, so the cache-read price decides the host,
// and ranking on the prompt price picks the dearest one. Re-measure both before
// changing them: the openrouter-host-triage skill says how.
const (
	routeCacheReadShare = 0.964
	routeOutputPerInput = 0.0049
)

const routeOpenRouterURL = "https://openrouter.ai"

// RouteHost is one endpoint as a row: what the host charges per token, how much
// context it holds, and how fast it served in the last 30 minutes. A reading the
// API did not carry is nil, and a host with no throughput reading is never
// eligible.
type RouteHost struct {
	// Slug is the provider the request is pinned by.
	Slug string
	// Name is the host as an operator reads it.
	Name          string
	ContextLength int
	// Prompt, CacheRead and Completion are dollars per token.
	Prompt     float64
	CacheRead  float64
	Completion float64
	// Blended is dollars per token at the account's measured mix.
	Blended      float64
	Quantization string
	// Uptime is a percentage, nil when unmeasured.
	Uptime *float64
	// Throughput is p50 tok/s, nil when unmeasured.
	Throughput *float64
	// Latency is p50 milliseconds, nil when unmeasured.
	Latency *float64
}

// Router ranks the hosts of one model. It caches one endpoint list per model,
// 15 minutes after a success and 2 after a failure, and shares one in-flight
// fetch between the callers that arrive while it runs.
type Router struct {
	Key string
	// HTTP is the transport. Nil means http.DefaultClient.
	HTTP *http.Client
	// URL is the API base. Empty means OpenRouter. The endpoint list is read
	// from <URL>/api/v1/models/<model>/endpoints.
	URL string
	// Floor is the minimum context window. Zero imposes none, the extension's
	// `off`; a caller that wants the default sets RouteFloorDefault.
	Floor int

	// now is the clock the cache reads. Nil means time.Now; a test sets it.
	now func() time.Time

	mu    sync.Mutex
	cache map[string]routeCache
	calls map[string]*routeCall
}

// routeCache is one model's endpoint list and when it was read. A failed read
// keeps its error, so a caller that asks again inside the window gets the same
// failure without a request.
type routeCache struct {
	at   time.Time
	rows []RouteHost
	err  error
}

func (e routeCache) ttl() time.Duration {
	if e.err != nil {
		return routeErrorTTL
	}
	return routeCacheTTL
}

// routeCall is one fetch in flight. A caller that arrives while it runs waits
// on done and takes its answer, so one model costs one request.
type routeCall struct {
	done chan struct{}
	rows []RouteHost
	err  error
}

// The wire shape. Only the fields the ranking reads are declared.
type routeEndpointsResponse struct {
	Data *struct {
		Endpoints []routeEndpoint `json:"endpoints"`
	} `json:"data"`
}

type routePercentiles struct {
	P50 *float64 `json:"p50"`
}

type routeWorkload struct {
	Throughput *routePercentiles `json:"throughput"`
	Latency    *routePercentiles `json:"latency"`
}

type routePricing struct {
	Prompt         *routePrice `json:"prompt"`
	Completion     *routePrice `json:"completion"`
	InputCacheRead *routePrice `json:"input_cache_read"`
}

type routeEndpoint struct {
	Tag                   string                    `json:"tag"`
	ProviderName          string                    `json:"provider_name"`
	Name                  string                    `json:"name"`
	ContextLength         *int                      `json:"context_length"`
	Quantization          string                    `json:"quantization"`
	UptimeLast30m         *float64                  `json:"uptime_last_30m"`
	ThroughputLast30m     *routePercentiles         `json:"throughput_last_30m"`
	LatencyLast30m        *routePercentiles         `json:"latency_last_30m"`
	PerfLast30mByWorkload map[string]*routeWorkload `json:"perf_last_30m_by_workload"`
	Pricing               *routePricing             `json:"pricing"`
}

// routePrice is a price the endpoint list sends as a decimal string, and
// sometimes as a number. An absent, null or unreadable price is infinity, so a
// host that lists none never wins the blend.
type routePrice float64

func (p *routePrice) UnmarshalJSON(b []byte) error {
	*p = routePrice(math.Inf(1))
	text := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if text == "" || text == "null" {
		return nil
	}
	v, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return nil
	}
	*p = routePrice(v)
	return nil
}

// routeSlugTrim is what a provider slug cannot carry. The fallback slug drops
// every such run.
var routeSlugTrim = regexp.MustCompile(`[^a-z0-9]+`)

// Hosts is the model's endpoint list as rows. A cached list inside its window
// serves the call without a request, and refresh reads past the cache. A failed
// read is returned and cached for its short window, never turned into an empty
// success.
//
// The rows are the cache's own slice. A caller that sorts them sorts a copy;
// Rank and Order return fresh slices.
func (r *Router) Hosts(ctx context.Context, model string, refresh bool) ([]RouteHost, error) {
	r.mu.Lock()
	if !refresh {
		if e, ok := r.cache[model]; ok && r.clock().Sub(e.at) < e.ttl() {
			r.mu.Unlock()
			return e.rows, e.err
		}
	}
	if call, ok := r.calls[model]; ok {
		r.mu.Unlock()
		select {
		case <-call.done:
			return call.rows, call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if r.cache == nil {
		r.cache = make(map[string]routeCache)
	}
	if r.calls == nil {
		r.calls = make(map[string]*routeCall)
	}
	call := &routeCall{done: make(chan struct{})}
	r.calls[model] = call
	r.mu.Unlock()

	rows, err := r.fetch(ctx, model)

	r.mu.Lock()
	call.rows, call.err = rows, err
	delete(r.calls, model)
	r.cache[model] = routeCache{at: r.clock(), rows: rows, err: err}
	close(call.done)
	r.mu.Unlock()
	return rows, err
}

// Order is the slugs to pin, in order, and every row the lookup found. A stage
// that routes nowhere hands its turn to the next one. When every stage is empty
// the order is empty, and the caller leaves routing to OpenRouter.
func (r *Router) Order(ctx context.Context, model string) (slugs []string, rows []RouteHost, err error) {
	rows, err = r.Hosts(ctx, model, false)
	if err != nil {
		return nil, nil, err
	}
	for _, minTPS := range routeStages {
		ranked := Rank(rows, r.Floor, minTPS, routeMaxHosts)
		if len(ranked) > 0 {
			return slugsOf(ranked), rows, nil
		}
	}
	return nil, rows, nil
}

// Rank is the ranking as arithmetic, and nothing else. One row per slug, the
// cheapest eligible row of each; the rows within the price band compete on
// throughput, the rest on cost; the first limit rows are the answer. It is pure,
// so a test states a ranking without a server.
func Rank(rows []RouteHost, floor int, minTPS float64, limit int) []RouteHost {
	if limit <= 0 {
		return nil
	}
	cheapest := make(map[string]RouteHost)
	for _, row := range rows {
		if !eligible(row, floor, minTPS) {
			continue
		}
		if current, ok := cheapest[row.Slug]; !ok || row.Blended < current.Blended {
			cheapest[row.Slug] = row
		}
	}
	if len(cheapest) == 0 {
		return nil
	}

	candidates := make([]RouteHost, 0, len(cheapest))
	best := math.Inf(1)
	for _, row := range cheapest {
		candidates = append(candidates, row)
		best = min(best, row.Blended)
	}
	// No host that listed a price means the band is every row, and they compete
	// on throughput. That is the extension's reading of an infinite cheapest.
	band := best * routePriceBand
	var inBand, outOfBand []RouteHost
	for _, row := range candidates {
		if row.Blended <= band {
			inBand = append(inBand, row)
		} else {
			outOfBand = append(outOfBand, row)
		}
	}

	sort.Slice(inBand, func(i, j int) bool {
		a, b := inBand[i], inBand[j]
		return cmp.Or(
			cmp.Compare(throughputOf(b), throughputOf(a)),
			cmp.Compare(a.Blended, b.Blended),
			strings.Compare(a.Name, b.Name),
		) < 0
	})
	sort.Slice(outOfBand, func(i, j int) bool {
		a, b := outOfBand[i], outOfBand[j]
		return cmp.Or(
			cmp.Compare(a.Blended, b.Blended),
			cmp.Compare(throughputOf(b), throughputOf(a)),
			strings.Compare(a.Name, b.Name),
		) < 0
	})

	ranked := append(inBand, outOfBand...)
	if len(ranked) > limit {
		ranked = ranked[:limit]
	}
	return ranked
}

// eligible is the one test: context and uptime are hard floors, and throughput
// must be measured and reach the stage's floor. An unmeasured uptime passes, as
// it does in the extension.
func eligible(row RouteHost, floor int, minTPS float64) bool {
	if row.ContextLength < floor {
		return false
	}
	if row.Throughput == nil || *row.Throughput < minTPS {
		return false
	}
	return row.Uptime == nil || *row.Uptime >= routeMinUptime
}

// throughputOf is the sort key. An unmeasured reading sorts last, and never
// reaches a ranking because it is not eligible.
func throughputOf(row RouteHost) float64 {
	if row.Throughput == nil {
		return -1
	}
	return *row.Throughput
}

func slugsOf(rows []RouteHost) []string {
	slugs := make([]string, 0, len(rows))
	for _, row := range rows {
		slugs = append(slugs, row.Slug)
	}
	return slugs
}

// blend is what one token of the account's measured mix costs this host: the
// fresh prompt, the cache reads and the completion, all in dollars per token.
func blend(prompt, cacheRead, completion float64) float64 {
	return (1-routeCacheReadShare)*prompt + routeCacheReadShare*cacheRead + routeOutputPerInput*completion
}

// fetch reads the endpoint list once and builds its rows.
func (r *Router) fetch(ctx context.Context, model string) ([]RouteHost, error) {
	base := r.URL
	if base == "" {
		base = routeOpenRouterURL
	}
	url := strings.TrimSuffix(base, "/") + "/api/v1/models/" + encodeURI(model) + "/endpoints"

	callCtx, cancel := context.WithTimeout(ctx, routeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.Key)

	hc := r.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("openrouter endpoints %s: %w", model, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("openrouter endpoints %s: HTTP %d", model, resp.StatusCode)
	}
	var body routeEndpointsResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&body); err != nil {
		return nil, fmt.Errorf("openrouter endpoints %s: %w", model, err)
	}
	return routeRows(body), nil
}

// routeRows turns the endpoint list into one row per endpoint. An endpoint with
// no slug or no context window has nothing to rank, so it is dropped.
func routeRows(body routeEndpointsResponse) []RouteHost {
	if body.Data == nil {
		return nil
	}
	rows := make([]RouteHost, 0, len(body.Data.Endpoints))
	for _, e := range body.Data.Endpoints {
		if e.ContextLength == nil {
			continue
		}
		slug := e.slug()
		if slug == "" {
			continue
		}
		// The workload slice is the text-generation p50; the top-level fields
		// mirror it. Either is null when stats are unavailable.
		perf := e.PerfLast30mByWorkload["text_generation"]
		var workloadThroughput, workloadLatency *routePercentiles
		if perf != nil {
			workloadThroughput, workloadLatency = perf.Throughput, perf.Latency
		}

		prompt, completion, cacheRead := e.prices()
		// A host that lists no cache price bills every re-read at full price.
		if math.IsInf(cacheRead, 1) {
			cacheRead = prompt
		}

		name := e.label()
		if name == "" {
			name = slug
		}
		rows = append(rows, RouteHost{
			Slug:          slug,
			Name:          name,
			ContextLength: *e.ContextLength,
			Prompt:        prompt,
			CacheRead:     cacheRead,
			Completion:    completion,
			Blended:       blend(prompt, cacheRead, completion),
			Quantization:  e.Quantization,
			Uptime:        e.UptimeLast30m,
			Throughput:    p50(workloadThroughput, e.ThroughputLast30m),
			Latency:       p50(workloadLatency, e.LatencyLast30m),
		})
	}
	return rows
}

// slug is the provider the request is pinned by: the tag's first segment
// (deepinfra/turbo gives deepinfra), else the label with every non-alphanumeric
// run removed.
func (e routeEndpoint) slug() string {
	if first, _, _ := strings.Cut(e.Tag, "/"); strings.TrimSpace(first) != "" {
		return strings.TrimSpace(first)
	}
	return routeSlugTrim.ReplaceAllString(strings.ToLower(e.label()), "")
}

// label is the host's name as the API states it: provider_name, else what the
// endpoint name says before the pipe.
func (e routeEndpoint) label() string {
	if strings.TrimSpace(e.ProviderName) != "" {
		return strings.TrimSpace(e.ProviderName)
	}
	head, _, _ := strings.Cut(e.Name, "|")
	return strings.TrimSpace(head)
}

// prices is what the endpoint charges per token. An absent or unreadable price
// is infinity, so a host that lists none cannot win the blend.
func (e routeEndpoint) prices() (prompt, completion, cacheRead float64) {
	if e.Pricing == nil {
		return math.Inf(1), math.Inf(1), math.Inf(1)
	}
	return dollars(e.Pricing.Prompt), dollars(e.Pricing.Completion), dollars(e.Pricing.InputCacheRead)
}

func dollars(p *routePrice) float64 {
	if p == nil {
		return math.Inf(1)
	}
	return float64(*p)
}

// p50 prefers the text-generation workload reading and falls back to the
// top-level one. Both null is unknown.
func p50(workload, top *routePercentiles) *float64 {
	if workload != nil && workload.P50 != nil {
		return workload.P50
	}
	if top != nil {
		return top.P50
	}
	return nil
}

// encodeURI escapes the model the way the extension's encodeURI does: the
// namespace slash and a `:free` variant stay as they are, so
// deepseek/deepseek-chat:free reaches the endpoint list it names.
func encodeURI(s string) string {
	const keep = "!#$&'()*+,-./:;=?@_~"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
			b.WriteByte(c)
		case strings.IndexByte(keep, c) >= 0:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func (r *Router) clock() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

// PricePerMillion is a per-token price as the tables read it: dollars per
// million tokens. A host that lists no price reads as a dash, and a free
// endpoint says so.
func PricePerMillion(perToken float64) string {
	if math.IsInf(perToken, 0) || math.IsNaN(perToken) {
		return "-"
	}
	perMillion := perToken * 1_000_000
	switch {
	case perMillion == 0:
		return "free"
	case perMillion < 0.01:
		return fmt.Sprintf("$%.4f", perMillion)
	case perMillion < 1:
		return fmt.Sprintf("$%.3f", perMillion)
	default:
		return fmt.Sprintf("$%.2f", perMillion)
	}
}

// Throughput is one row's p50 tok/s, rounded, or a dash when unmeasured.
func Throughput(tps *float64) string {
	if tps == nil {
		return "-"
	}
	return fmt.Sprintf("%.0f", math.Round(*tps))
}

// Latency is one row's p50 latency in seconds, because the API reports
// milliseconds and the tables read in seconds. An unmeasured latency is a dash.
func Latency(ms *float64) string {
	if ms == nil {
		return "-"
	}
	return fmt.Sprintf("%.2fs", *ms/1000)
}
