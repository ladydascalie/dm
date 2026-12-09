package sin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The model catalog is a cache of what OpenRouter offers, so switching models
// costs no request in the common case and one request a week otherwise.
const (
	modelsURL = "https://openrouter.ai/api/v1/models"
	modelsTTL = 7 * 24 * time.Hour
)

// ModelEntry is one row of the catalog, and one line of the cache file.
type ModelEntry struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	ContextLength int    `json:"context_length"`
}

// ModelFetcher asks a provider for the catalog. A test supplies its own.
type ModelFetcher func(context.Context) ([]ModelEntry, error)

func cacheHome() string {
	if v := os.Getenv("XDG_CACHE_HOME"); v != "" {
		return v
	}
	return filepath.Join(homeDir(), ".cache")
}

// ModelsCachePath is where the catalog is cached.
func ModelsCachePath() string {
	return filepath.Join(cacheHome(), "sin", "models.json")
}

// readModels reads the cached catalog. A bad cache is an error the caller may
// choose to ignore in favour of a fetch.
func readModels(path string) ([]ModelEntry, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var models []ModelEntry
	if err := json.Unmarshal(b, &models); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return models, nil
}

// writeModels replaces the cache in one rename, so a crash mid-write cannot
// leave a half catalog behind.
func writeModels(path string, models []ModelEntry) error {
	b, err := json.Marshal(models)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// cacheFresh reports whether the cache exists and is younger than the TTL.
func cacheFresh(path string, now time.Time, ttl time.Duration) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	return now.Sub(fi.ModTime()) < ttl
}

// LoadModels returns the catalog from a fresh cache, else from one fetch. A
// stale cache beats a failed fetch; a fetch that cannot be cached still fills
// the picker.
func LoadModels(ctx context.Context, path string, now time.Time, fetch ModelFetcher) ([]ModelEntry, error) {
	if cacheFresh(path, now, modelsTTL) {
		if models, err := readModels(path); err == nil && len(models) > 0 {
			return models, nil
		}
	}

	models, err := fetch(ctx)
	if err != nil {
		if cached, cerr := readModels(path); cerr == nil && len(cached) > 0 {
			return cached, nil
		}
		return nil, err
	}
	if len(models) == 0 {
		return nil, errors.New("the model catalog is empty")
	}
	// A cache that cannot be written costs one fetch, not the picker.
	_ = writeModels(path, models)
	return models, nil
}

// FetchModels asks OpenRouter once for the catalog. The key is sent because the
// rest of the session already uses it, and OpenRouter counts the request under
// the same title.
func FetchModels(ctx context.Context, key string) ([]ModelEntry, error) {
	return getModels(ctx, http.DefaultClient, modelsURL, key)
}

func getModels(ctx context.Context, hc *http.Client, url, key string) ([]ModelEntry, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Title", "sin")

	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("openrouter %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}

	var body struct {
		Data []ModelEntry `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&body); err != nil {
		return nil, fmt.Errorf("model catalog: %w", err)
	}
	return body.Data, nil
}

// ContextSize is a context window short enough for a picker row and a status
// line: 200k, 1M.
func ContextSize(n int) string {
	switch {
	case n <= 0:
		return ""
	case n >= 1_000_000:
		return fmt.Sprintf("%dM", n/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%dk", n/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// SessionUsage reads the meter's numbers from the log's usage records. The
// provider measured these, so the meter does not estimate anything.
func SessionUsage(recs []Record) (lastPrompt int, cost float64, calls int) {
	for _, r := range recs {
		if r.Kind != "usage" || r.Usage == nil {
			continue
		}
		lastPrompt = r.Usage.PromptTokens
		cost += r.Usage.Cost
		calls++
	}
	return lastPrompt, cost, calls
}

// MeterLine is the line printed after a turn: the last prompt, the session's
// bill so far, and the share of the budget that prompt used.
func MeterLine(recs []Record, budget int) string {
	last, cost, calls := SessionUsage(recs)
	if calls == 0 {
		return ""
	}
	share := "no budget"
	if budget > 0 {
		// Short enough not to wrap in a narrow pane: the meter is a glance.
		share = fmt.Sprintf("%d%% of %s", last*100/budget, ContextSize(budget))
	}
	// Compact enough that the whole status fits one row in a narrow pane:
	// the last prompt, the session cost, the share of the budget.
	return fmt.Sprintf("%s ctx · $%.5f · %s", compact(last), cost, share)
}

// compact is a token count short enough for a status row: 812, 4.9k, 1.2M.
func compact(n int) string {
	switch {
	case n < 1000:
		return fmt.Sprint(n)
	case n < 10000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	case n < 1000000:
		return fmt.Sprintf("%.0fk", float64(n)/1000)
	default:
		return fmt.Sprintf("%.1fM", float64(n)/1000000)
	}
}
