package sin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testModels() []ModelEntry {
	return []ModelEntry{
		{ID: "anthropic/claude-x", Name: "Anthropic: Claude X", ContextLength: 200000},
		{ID: "deepseek/deepseek-v4", Name: "DeepSeek V4", ContextLength: 64000},
		{ID: "openai/gpt-4o", Name: "OpenAI: GPT-4o", ContextLength: 128000},
	}
}

func stubFetcher(models []ModelEntry, err error, calls *int) ModelFetcher {
	return func(context.Context) ([]ModelEntry, error) {
		*calls++
		return models, err
	}
}

func TestModelsCacheRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sin", "models.json")
	if err := writeModels(path, testModels()); err != nil {
		t.Fatal(err)
	}

	got, err := readModels(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].ID != "anthropic/claude-x" || got[2].ContextLength != 128000 {
		t.Fatalf("read = %+v", got)
	}

	// The file is the shape the brief names: an array of id, name, context.
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var raw []map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw[0]["id"]; !ok {
		t.Fatalf("cache rows have no id: %s", b)
	}
	if _, ok := raw[0]["context_length"]; !ok {
		t.Fatalf("cache rows have no context_length: %s", b)
	}
}

func TestCacheFresh(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	now := time.Now()

	if cacheFresh(path, now, modelsTTL) {
		t.Fatal("a missing cache is not fresh")
	}
	if err := writeModels(path, testModels()); err != nil {
		t.Fatal(err)
	}
	if !cacheFresh(path, now, modelsTTL) {
		t.Fatal("a cache just written is fresh")
	}
	old := now.Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if cacheFresh(path, now, modelsTTL) {
		t.Fatal("an eight-day-old cache is stale")
	}
}

func TestLoadModelsUsesFreshCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	if err := writeModels(path, testModels()); err != nil {
		t.Fatal(err)
	}

	calls := 0
	got, err := LoadModels(context.Background(), path, time.Now(), stubFetcher(nil, errors.New("no network"), &calls))
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("a fresh cache fetched %d times", calls)
	}
	if len(got) != 3 {
		t.Fatalf("load = %+v", got)
	}
}

func TestLoadModelsFetchesAndCaches(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sin", "models.json")
	calls := 0
	got, err := LoadModels(context.Background(), path, time.Now(), stubFetcher(testModels(), nil, &calls))
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || len(got) != 3 {
		t.Fatalf("calls = %d, load = %+v", calls, got)
	}

	cached, err := readModels(path)
	if err != nil {
		t.Fatalf("the fetch was not cached: %v", err)
	}
	if len(cached) != 3 || cached[1].ID != "deepseek/deepseek-v4" {
		t.Fatalf("cached = %+v", cached)
	}

	// A second load inside the TTL reads the cache and fetches nothing.
	again := 0
	if _, err := LoadModels(context.Background(), path, time.Now(), stubFetcher(nil, errors.New("no network"), &again)); err != nil {
		t.Fatal(err)
	}
	if again != 0 {
		t.Fatalf("the fresh cache fetched %d times", again)
	}
}

func TestLoadModelsKeepsStaleCacheOnFetchFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	if err := writeModels(path, testModels()); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}

	calls := 0
	got, err := LoadModels(context.Background(), path, time.Now(), stubFetcher(nil, errors.New("offline"), &calls))
	if err != nil {
		t.Fatalf("a stale cache should survive a failed fetch: %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
	if len(got) != 3 {
		t.Fatalf("load = %+v", got)
	}
}

func TestLoadModelsReportsFetchFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	calls := 0
	want := errors.New("offline")
	if _, err := LoadModels(context.Background(), path, time.Now(), stubFetcher(nil, want, &calls)); !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
	if cacheFresh(path, time.Now(), modelsTTL) {
		t.Fatal("a failed fetch wrote a cache")
	}
}

func TestGetModelsParsesTheCatalog(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.Method != http.MethodGet {
			t.Errorf("method = %s", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"id": "openai/gpt-4o", "name": "OpenAI: GPT-4o", "context_length": 128000, "pricing": map[string]any{"prompt": "0"}},
				{"id": "deepseek/deepseek-v4", "name": "DeepSeek V4", "context_length": 64000},
			},
		})
	}))
	defer srv.Close()

	got, err := getModels(context.Background(), srv.Client(), srv.URL, "sk-test")
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer sk-test" {
		t.Fatalf("authorization = %q", gotAuth)
	}
	if len(got) != 2 || got[0].ID != "openai/gpt-4o" || got[1].ContextLength != 64000 {
		t.Fatalf("catalog = %+v", got)
	}
}

func TestGetModelsReportsHTTPFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no key", http.StatusUnauthorized)
	}))
	defer srv.Close()

	if _, err := getModels(context.Background(), srv.Client(), srv.URL, ""); err == nil {
		t.Fatal("401 was accepted")
	}
}

func TestContextSize(t *testing.T) {
	for n, want := range map[int]string{0: "", 900: "900", 64000: "64k", 200000: "200k", 1000000: "1M"} {
		if got := ContextSize(n); got != want {
			t.Fatalf("ContextSize(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestMeterLineReadsUsageRecords(t *testing.T) {
	recs := []Record{
		{Kind: "msg", Msg: &Message{Role: "user", Content: "hello"}},
		{Kind: "usage", Usage: &Usage{PromptTokens: 4000, CompletionTokens: 100, Cost: 0.001}},
		{Kind: "usage", Usage: &Usage{PromptTokens: 12000, CompletionTokens: 200, Cost: 0.002}},
		{Kind: "cmd", Note: "tree", Body: "a\n"},
	}

	got := MeterLine(recs, 32768)
	for _, want := range []string{"12k ctx", "$0.00300", "36% of 32k"} {
		if !strings.Contains(got, want) {
			t.Fatalf("meter = %q, missing %q", got, want)
		}
	}

	if got := MeterLine(nil, 32768); got != "" {
		t.Fatalf("no usage rendered %q", got)
	}
	if got := MeterLine(recs, 0); !strings.Contains(got, "no window") {
		t.Fatalf("no window rendered %q", got)
	}

	last, cost, calls := SessionUsage(recs)
	if last != 12000 || cost != 0.003 || calls != 2 {
		t.Fatalf("sessionUsage = %d %v %d", last, cost, calls)
	}
}

// TestMeterLineCarriesTheCacheRate pins the clause the bill gained: the hit
// rate sits between the context figure and the cost, and a session that cached
// nothing reads exactly as it did before the clause existed.
func TestMeterLineCarriesTheCacheRate(t *testing.T) {
	plain := []Record{
		{Kind: "msg", Msg: &Message{Role: "user", Content: "hello"}},
		{Kind: "usage", Usage: &Usage{PromptTokens: 12000, CompletionTokens: 200, Cost: 0.003}},
	}
	if got, want := MeterLine(plain, 32768), "12k ctx · $0.00300 · 36% of 32k"; got != want {
		t.Fatalf("meter = %q, want %q", got, want)
	}
	if cached, prompt := SessionCached(plain); cached != 0 || prompt != 12000 {
		t.Fatalf("SessionCached = %d %d, want 0 12000", cached, prompt)
	}

	// The nested shape is the one OpenRouter sends.
	cached := []Record{
		{Kind: "msg", Msg: &Message{Role: "user", Content: "hello"}},
		{Kind: "usage", Usage: &Usage{PromptTokens: 12000, CompletionTokens: 200, Cost: 0.003,
			PromptTokensDetails: &PromptTokenDetail{CachedTokens: 8520}}},
	}
	if got, want := MeterLine(cached, 32768), "12k ctx (71% cached) · $0.00300 · 36% of 32k"; got != want {
		t.Fatalf("meter = %q, want %q", got, want)
	}
	if got, prompt := SessionCached(cached); got != 8520 || prompt != 12000 {
		t.Fatalf("SessionCached = %d %d, want 8520 12000", got, prompt)
	}

	// The rate is the last call's, so an earlier call's shape never decides it.
	mixed := []Record{
		{Kind: "usage", Usage: &Usage{PromptTokens: 4000, Cost: 0.001, CachedTokens: 4000}},
		{Kind: "usage", Usage: &Usage{PromptTokens: 12000, Cost: 0.002}},
	}
	if got, want := MeterLine(mixed, 32768), "12k ctx · $0.00300 · 36% of 32k"; got != want {
		t.Fatalf("meter = %q, want %q", got, want)
	}

	// A cached count with no measured prompt is not a rate.
	if pct, ok := cacheRate([]Record{{Kind: "usage", Usage: &Usage{CachedTokens: 400}}}); ok {
		t.Fatalf("a rate without a prompt = %d%%, want none", pct)
	}

	// A cached count larger than the prompt it came from is the provider's bad
	// arithmetic: the counts are untrusted wire values, so a rate over 100 is
	// not a fact to print. The bill reads as it does with no cache at all.
	impossible := []Record{
		{Kind: "msg", Msg: &Message{Role: "user", Content: "hello"}},
		{Kind: "usage", Usage: &Usage{PromptTokens: 1000, CompletionTokens: 5, Cost: 0.01, CachedTokens: 5000}},
	}
	if got, want := MeterLine(impossible, 1048576), "1.0k ctx · $0.01000 · 0% of 1M"; got != want {
		t.Fatalf("meter = %q, want %q", got, want)
	}
	if pct, ok := cacheRate(impossible); ok {
		t.Fatalf("a cached count over the prompt = %d%%, want none", pct)
	}
	// Exactly the whole prompt is measured, not impossible.
	full := []Record{{Kind: "usage", Usage: &Usage{PromptTokens: 1000, CachedTokens: 1000}}}
	if pct, ok := cacheRate(full); !ok || pct != 100 {
		t.Fatalf("a fully cached prompt = %d%% ok=%v, want 100%%", pct, ok)
	}
}

// toolRound is one assistant record that asked for a tool, which is the unit
// the loop counts as a round.
func toolRound(id string) Record {
	return Record{Kind: "msg", Msg: &Message{
		Role:      "assistant",
		ToolCalls: []ToolCall{{ID: id, Function: FunctionCall{Name: "read", Arguments: "{}"}}},
	}}
}

// twoTurnLog is a transcript with two turns: the older one cost a cent across
// three tool rounds, and the open one has spent 0.00410 across seven. The open
// turn's call took 9600 of its 13440 prompt tokens from the cache, so the bill
// reads a 71 percent hit rate beside the context figure.
func twoTurnLog() []Record {
	recs := []Record{
		{Kind: "msg", Msg: &Message{Role: "user", Content: "first"}},
		toolRound("1"),
		toolRound("2"),
		toolRound("3"),
		{Kind: "usage", Usage: &Usage{PromptTokens: 8000, CompletionTokens: 100, Cost: 0.01379}},
		{Kind: "msg", Msg: &Message{Role: "user", Content: "second"}},
	}
	for i := range 7 {
		recs = append(recs, toolRound(fmt.Sprintf("open-%d", i)))
	}
	// A plain answer and a handoff spend tokens without asking for a tool, so
	// neither is a round.
	recs = append(recs,
		Record{Kind: "msg", Msg: &Message{Role: "assistant", Content: "the answer"}},
		Record{Kind: "usage", Usage: &Usage{PromptTokens: 13440, CompletionTokens: 200, Cost: 0.00410, CachedTokens: 9600}},
	)
	return recs
}

// TestTurnMeterReadsTheOpenTurn proves the meter counts the turn after the last
// operator line alone: the session bill keeps every turn, the turn segment takes
// the open one, and only assistant records that asked for a tool are rounds.
func TestTurnMeterReadsTheOpenTurn(t *testing.T) {
	recs := twoTurnLog()

	full := "13k ctx (71% cached) · $0.01789 · turn $0.00410 · r7 · 41% of 32k"
	got := TurnMeter(recs, 32768, 80)
	if got != full {
		t.Fatalf("meter = %q, want %q", got, full)
	}
	if strings.Contains(got, "0.01379") {
		t.Fatalf("meter = %q, want only the open turn's cost", got)
	}

	// The row folds, it does not grow: 55 columns drops the turn segment before
	// the cost or the share, and one column short of the full row drops the
	// round count before the turn cost. The cache rate rides the head, so it
	// goes with the head only, never on its own.
	narrow := TurnMeter(recs, 32768, 55)
	if want := MeterLine(recs, 32768); narrow != want {
		t.Fatalf("meter at 55 = %q, want the plain bill %q", narrow, want)
	}
	short := len(full) - len(" · r7")
	noRounds := TurnMeter(recs, 32768, short)
	if want := "13k ctx (71% cached) · $0.01789 · turn $0.00410 · 41% of 32k"; noRounds != want {
		t.Fatalf("meter at %d = %q, want %q", short, noRounds, want)
	}
	for _, w := range []int{55, 80} {
		if row := TurnMeter(recs, 32768, w); len(row) > w {
			t.Fatalf("meter at %d is %d cells: %q", w, len(row), row)
		}
	}
	// Width zero is no fold, for a caller with no pane.
	if got := TurnMeter(recs, 32768, 0); got != full {
		t.Fatalf("meter with no width = %q, want %q", got, full)
	}
}

// TestTurnMeterWithoutSpendShowsTheBill proves an open turn that has not called
// the model says nothing of its own: the session bill is the whole truth, not a
// zero turn cost.
func TestTurnMeterWithoutSpendShowsTheBill(t *testing.T) {
	recs := []Record{
		{Kind: "msg", Msg: &Message{Role: "user", Content: "first"}},
		{Kind: "usage", Usage: &Usage{PromptTokens: 12000, CompletionTokens: 100, Cost: 0.002}},
		{Kind: "msg", Msg: &Message{Role: "user", Content: "second"}},
	}
	got := TurnMeter(recs, 32768, 80)
	if want := MeterLine(recs, 32768); got != want {
		t.Fatalf("meter = %q, want the plain bill %q", got, want)
	}
	if strings.Contains(got, "turn ") {
		t.Fatalf("meter = %q, want no turn segment before the turn spends", got)
	}
}

// TestTurnMeterWithoutAnOperatorLine proves a log with no prompt has no open
// turn: the meter is the bill MeterLine prints.
func TestTurnMeterWithoutAnOperatorLine(t *testing.T) {
	recs := []Record{
		{Kind: "usage", Usage: &Usage{PromptTokens: 900, CompletionTokens: 10, Cost: 0.001}},
	}
	if got, want := TurnMeter(recs, 32768, 80), MeterLine(recs, 32768); got != want {
		t.Fatalf("meter = %q, want %q", got, want)
	}
	if got := TurnMeter(nil, 32768, 80); got != "" {
		t.Fatalf("no usage rendered %q", got)
	}
}

func TestContextWindow(t *testing.T) {
	models := testModels()
	tests := []struct {
		name string
		id   string
		want int
	}{
		{"a model the catalog names", "openai/gpt-4o", 128000},
		{"a model it does not name", "someone/else", 0},
		{"an empty id", "", 0},
	}
	for _, tt := range tests {
		if got := ContextWindow(models, tt.id); got != tt.want {
			t.Fatalf("%s: ContextWindow(%q) = %d, want %d", tt.name, tt.id, got, tt.want)
		}
	}
	if got := ContextWindow(nil, "openai/gpt-4o"); got != 0 {
		t.Fatalf("an empty catalog named a window: %d", got)
	}
}

// TestPromptShare pins the warning's number: the provider's prompt over the
// window the catalog reports, and no number at all when there is no window.
func TestPromptShare(t *testing.T) {
	recs := []Record{
		{Kind: "msg", Msg: &Message{Role: "user", Content: "hello"}},
		{Kind: "usage", Usage: &Usage{PromptTokens: 4000, Cost: 0.001}},
		{Kind: "usage", Usage: &Usage{PromptTokens: 786432, Cost: 0.002}},
	}
	if pct, ok := PromptShare(recs, 1048576); !ok || pct != 75 {
		t.Fatalf("share = %d%% (%v), want 75%% of 1M", pct, ok)
	}
	if _, ok := PromptShare(recs, 0); ok {
		t.Fatal("a session with no window measured a share")
	}
	if _, ok := PromptShare(recs[:1], 1048576); ok {
		t.Fatal("a log with no usage measured a share")
	}
}

// TestCatWindowReadsThePathItIsGiven pins the window reader the view resolves a
// switched model with: it reads the cache at the path it is handed, never the
// operator's own, and a model the cache does not name reads as zero.
func TestCatWindowReadsThePathItIsGiven(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "models.json")
	if err := writeModels(path, testModels()); err != nil {
		t.Fatal(err)
	}
	if got := CatWindow(path, "openai/gpt-4o"); got != 128000 {
		t.Fatalf("CatWindow = %d, want the cache's 128000", got)
	}
	if got := CatWindow(path, "nobody/models-this"); got != 0 {
		t.Fatalf("CatWindow for an unlisted model = %d, want zero", got)
	}
	if got := CatWindow(filepath.Join(dir, "missing.json"), "openai/gpt-4o"); got != 0 {
		t.Fatalf("CatWindow with no cache = %d, want zero", got)
	}
}
