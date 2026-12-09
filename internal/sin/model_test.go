package sin

import (
	"context"
	"encoding/json"
	"errors"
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

	got := MeterLine(recs, 32000)
	for _, want := range []string{"12k ctx", "$0.00300", "37% of 32k"} {
		if !strings.Contains(got, want) {
			t.Fatalf("meter = %q, missing %q", got, want)
		}
	}

	if got := MeterLine(nil, 32000); got != "" {
		t.Fatalf("no usage rendered %q", got)
	}
	if got := MeterLine(recs, 0); !strings.Contains(got, "no budget") {
		t.Fatalf("budget 0 rendered %q", got)
	}

	last, cost, calls := SessionUsage(recs)
	if last != 12000 || cost != 0.003 || calls != 2 {
		t.Fatalf("sessionUsage = %d %v %d", last, cost, calls)
	}
}
