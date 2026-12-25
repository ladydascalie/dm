package sin

// The custom-provider catalog: the OpenAI-compatible model list a local or
// gateway provider serves at <base>/models. It is cached in its own file keyed
// by the provider URL, so the OpenRouter models.json is never touched, and the
// fetch carries only the provider's own key: a keyless provider sends no
// Authorization header at all.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
)

// customModelsURL is the catalog endpoint for an API base: /models appended,
// the same join the chat endpoint uses.
func customModelsURL(base string) string {
	return strings.TrimRight(base, "/") + "/models"
}

// CustomModelsCachePath is where a custom provider's catalog is cached. The
// file name is keyed by the provider URL, so two providers keep two catalogs
// and neither overwrites the OpenRouter models.json at ModelsCachePath.
func CustomModelsCachePath(providerURL string) string {
	sum := sha256.Sum256([]byte(strings.TrimRight(providerURL, "/")))
	return filepath.Join(cacheHome(), "sin", "models-"+hex.EncodeToString(sum[:6])+".json")
}

// FetchCustomModels asks an OpenAI-compatible provider for the catalog at
// <base>/models. The key is the provider's own, and only when it is set: a
// keyless provider sends no Authorization header, and the OpenRouter key is
// never named here.
func FetchCustomModels(ctx context.Context, base, key string) ([]ModelEntry, error) {
	return fetchCustomModels(ctx, crossOriginRedirect(http.DefaultClient), customModelsURL(base), key)
}

func fetchCustomModels(ctx context.Context, hc *http.Client, url, key string) ([]ModelEntry, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Title", "sin")

	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("custom provider: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("custom provider %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}

	var body struct {
		Data []customModelRow `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&body); err != nil {
		return nil, fmt.Errorf("custom provider catalog: %w", err)
	}
	out := make([]ModelEntry, 0, len(body.Data))
	for _, row := range body.Data {
		if row.ID == "" {
			continue
		}
		name := row.Name
		if name == "" {
			name = row.ID
		}
		out = append(out, ModelEntry{ID: row.ID, Name: name, ContextLength: row.window()})
	}
	return out, nil
}

// customModelRow is one row of an OpenAI-compatible catalog. llama-server names
// the served per-slot window at meta.n_ctx, while a gateway names it at the top
// level of the row, so both are read and the top level wins when it is present.
type customModelRow struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	ContextLength *int   `json:"context_length"`
	Meta          *struct {
		NCtx int `json:"n_ctx"`
	} `json:"meta"`
}

// window is the context window this row names: the top-level context_length
// when the row carries one, else the llama-server meta.n_ctx, else zero.
func (r customModelRow) window() int {
	if r.ContextLength != nil && *r.ContextLength > 0 {
		return *r.ContextLength
	}
	if r.Meta != nil {
		return r.Meta.NCtx
	}
	return 0
}
