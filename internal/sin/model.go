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
	modelsURL = routeOpenRouterURL + "/api/v1/models"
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

// ModelsCachePath is where the OpenRouter catalog is cached.
func ModelsCachePath() string {
	return filepath.Join(cacheHome(), "sin", "models.json")
}

// CatalogPath is the catalog cache file for a provider base: the OpenRouter
// models.json when provider-url is unset, and the separate file keyed by the
// provider URL otherwise, so a custom provider never overwrites the OpenRouter
// cache.
func CatalogPath(providerURL string) string {
	if providerURL == "" {
		return ModelsCachePath()
	}
	return CustomModelsCachePath(providerURL)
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

// ContextWindow is the window the catalog names for one model, or zero when
// it names none. A model a provider no longer lists reads as zero, which is
// the flat default rather than a guess.
func ContextWindow(models []ModelEntry, id string) int {
	for _, m := range models {
		if m.ID == id {
			return m.ContextLength
		}
	}
	return 0
}

// CatWindow is the window the catalog cache at path names for a model, or
// zero. It reads the file and never the network, so a caller on the key path
// resolves a window without a request. A window nobody can name stays zero,
// which is the honest flat default rather than a guess.
func CatWindow(path, model string) int {
	models, err := readModels(path)
	if err != nil {
		return 0
	}
	return ContextWindow(models, model)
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

// SessionCached is how many prompt tokens the session's last call took from the
// provider's cache, and how many its prompt held. Both come from the same
// record, so the two numbers are one measurement and the rate they make is the
// last call's hit rate, not a sum over calls that asked different questions.
// The first call usually writes the cache, so an early rate reads low; that is
// what the provider measured.
func SessionCached(recs []Record) (cached, prompt int) {
	for i := len(recs) - 1; i >= 0; i-- {
		r := recs[i]
		if r.Kind != "usage" || r.Usage == nil {
			continue
		}
		return r.Usage.CachedOf(), r.Usage.PromptTokens
	}
	return 0, 0
}

// cacheRate is the session's cache hit rate: cached tokens as a percentage of
// the last prompt. It is a rate only when both halves are measured and they
// agree: a session with no cached tokens, no measured prompt, or a cached count
// larger than the prompt it came from states none rather than a number. The
// counts arrive from the wire and are untrusted, so a rate over 100 is a
// provider's bad arithmetic and not a fact to print.
func cacheRate(recs []Record) (pct int, ok bool) {
	cached, prompt := SessionCached(recs)
	if cached <= 0 || prompt <= 0 || cached > prompt {
		return 0, false
	}
	return cached * 100 / prompt, true
}

// MeterLine is the line printed after a turn: the last prompt, the session's
// bill so far, and the share of the model's window that prompt used.
func MeterLine(recs []Record, window int) string {
	head, share, ok := meterParts(recs, window)
	if !ok {
		return ""
	}
	// Compact enough that the whole status fits one row in a narrow pane:
	// the last prompt, the session cost, the share of the window.
	return head + " · " + share
}

// PromptShare is the last prompt as a percentage of the model's window, and
// whether it can be measured at all. The percentage is the provider's number
// over the window the catalog reports, so the meter says what the bill says.
func PromptShare(recs []Record, window int) (pct int, ok bool) {
	last, _, calls := SessionUsage(recs)
	if calls == 0 || window <= 0 {
		return 0, false
	}
	return last * 100 / window, true
}

// meterParts is the bill's two halves: the last prompt with the session cost,
// and the share of the window that prompt used. A log with no usage has
// neither. The cache hit rate rides the prompt it measured: it is the same
// call's numbers, so it belongs beside the context figure and not beside the
// cost, which sums every call the session made.
func meterParts(recs []Record, window int) (head, share string, ok bool) {
	last, cost, calls := SessionUsage(recs)
	if calls == 0 {
		return "", "", false
	}
	share = "no window"
	if pct, known := PromptShare(recs, window); known {
		// Short enough not to wrap in a narrow pane: the meter is a glance.
		share = fmt.Sprintf("%d%% of %s", pct, ContextSize(window))
	}
	ctx := fmt.Sprintf("%s ctx", compact(last))
	if pct, known := cacheRate(recs); known {
		ctx += fmt.Sprintf(" (%d%% cached)", pct)
	}
	return fmt.Sprintf("%s · %s", ctx, costLabel(recs, cost)), share, true
}

// hasUsage reports whether the slice holds any usage record.
func hasUsage(recs []Record) bool {
	for _, r := range recs {
		if r.Kind == "usage" && r.Usage != nil {
			return true
		}
	}
	return false
}

// costUnknown reports whether any usage record lacks a provider price, or a
// custom call reported no cost at all.
func costUnknown(recs []Record) bool {
	for _, r := range recs {
		if r.Kind == "usage-unknown" {
			return true
		}
		if r.Kind == "usage" && r.Usage != nil && r.Usage.CostUnknown {
			return true
		}
	}
	return false
}

func costLabel(recs []Record, cost float64) string {
	if costUnknown(recs) {
		return "cost not reported"
	}
	return fmt.Sprintf("$%.5f", cost)
}

// TurnMeter is the bill with the open turn folded in: the turn's own cost, the
// tool rounds it has run, and the session's share of the window. The turn
// starts at the last operator line, so an earlier turn's spend stays in the
// session's bill and out of the turn's segment. A log with no operator line has
// no open turn, and the row is the plain bill.
//
// The row folds rather than grows, because it is pinned on the header and a
// narrow pane clips what does not fit. The round count goes first, then the
// turn's cost, then the share of the window: the session bill is the last thing
// to go. Width zero means no fold, for a caller that has no pane.
func TurnMeter(recs []Record, window, width int) string {
	head, share, ok := meterParts(recs, window)
	if !ok {
		return ""
	}
	bill := head + " · " + share

	start := lastOperatorLine(recs)
	if start < 0 {
		return bill
	}
	cost, rounds, spent := turnSpend(recs[start:])
	if !spent {
		// The turn has not called the model yet, so a zero turn cost would be
		// noise: the session bill is the whole truth until it spends.
		return bill
	}

	row := head + " · turn " + costLabel(recs[start:], cost)
	if rounds > 0 {
		row += fmt.Sprintf(" · r%d", rounds)
	}
	row += " · " + share
	if width <= 0 || len(row) <= width {
		return row
	}
	// Drop the round count first: it is the turn's shape, not its bill.
	if rounds > 0 {
		if row = head + " · turn " + costLabel(recs[start:], cost) + " · " + share; len(row) <= width {
			return row
		}
	}
	if len(bill) <= width {
		return bill
	}
	// Narrower than the bill: the prompt and the measured cost are the last
	// thing the row can say, and the pane clips it beyond that.
	return head
}

// lastOperatorLine is where the open turn starts: the index of the last
// operator line, or -1 when the log holds none. A "!" command is the operator's
// but not a turn's: it writes a cmd record with a message inside it, and the
// turn it would otherwise open never happens, so it opens no turn here either.
func lastOperatorLine(recs []Record) int {
	for i := len(recs) - 1; i >= 0; i-- {
		if r := recs[i]; r.Kind == "msg" && r.Msg != nil && r.Msg.Role == "user" {
			return i
		}
	}
	return -1
}

// turnSpend is what one turn has spent so far: the cost of its usage records,
// the assistant records that asked for tools, and whether it has called the
// model at all. A round is one assistant record that asked for tools, so a
// plain answer or a handoff adds cost without adding a round.
func turnSpend(recs []Record) (cost float64, rounds int, spent bool) {
	for _, r := range recs {
		switch r.Kind {
		case "usage":
			if r.Usage == nil {
				continue
			}
			cost += r.Usage.Cost
			spent = true
		case "usage-unknown":
			spent = true
		case "msg":
			if r.Msg != nil && r.Msg.Role == "assistant" && len(r.Msg.ToolCalls) > 0 {
				rounds++
			}
		}
	}
	return cost, rounds, spent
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
