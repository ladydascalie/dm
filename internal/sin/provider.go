package sin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const defaultEndpoint = routeOpenRouterURL + "/api/v1/chat/completions"

// retryDelays bounds a bad minute: three attempts in all, the first and one
// after each delay. The total wait is one second, so a turn never stalls on a
// provider that is merely blinking.
var retryDelays = []time.Duration{200 * time.Millisecond, 800 * time.Millisecond}

// Message is one wire message. It is also the unit the session log stores, so
// replaying a session is replaying a log of these.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	// Images are local paths attached to a user turn. The log keeps them; the
	// wire turns them into content parts, because the provider has no place for
	// a path.
	Images []string `json:"images,omitempty"`
	// Files are the local paths an @mention attached to a user turn. The log
	// keeps the paths and never the bytes, so a replay stays small and the
	// record still says which file the turn read.
	Files []string `json:"files,omitempty"`
	// Reasoning is the model's thinking. It never goes back on the wire, so the
	// log carries it in its own record instead.
	Reasoning  string     `json:"-"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

// ToolCall is one call the model asked for.
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

// FunctionCall is the name and the raw arguments of one tool call.
type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// Usage is what the provider measured for one call.
type Usage struct {
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	TotalTokens      int     `json:"total_tokens"`
	Cost             float64 `json:"cost"`
	// CostUnknown marks a custom provider that reported no price. Persisting it
	// keep the meter from billing an unknown amount as $0.
	CostUnknown         bool               `json:"cost_unknown,omitempty"`
	CachedTokens        int                `json:"cached_tokens,omitempty"`
	PromptTokensDetails *PromptTokenDetail `json:"prompt_tokens_details,omitempty"`
	// costPresent records whether the wire object carried a cost key at all, so
	// an explicit zero stays a known zero while an absent cost is unknown.
	costPresent bool
}

// UnmarshalJSON reads the usage object and remembers whether the wire carried a
// cost key. A provider that reports "cost": 0 said zero; one that omits cost
// said nothing.
func (u *Usage) UnmarshalJSON(b []byte) error {
	type plain Usage
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*u = Usage(p)
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(b, &keys); err == nil {
		_, u.costPresent = keys["cost"]
	}
	return nil
}

// PromptTokenDetail is the part of a prompt the provider served from its cache.
// OpenRouter sends the count here, and a flattened cached_tokens beside it, so
// a caller reads CachedOf and does not care which shape arrived.
type PromptTokenDetail struct {
	CachedTokens int `json:"cached_tokens"`
}

// CachedOf is how many prompt tokens came from the cache, whichever wire shape
// carried the number. A provider that reports neither says zero.
func (u *Usage) CachedOf() int {
	if u == nil {
		return 0
	}
	if u.CachedTokens > 0 {
		return u.CachedTokens
	}
	if u.PromptTokensDetails != nil {
		return u.PromptTokensDetails.CachedTokens
	}
	return 0
}

// ToolDecl is one tool as the provider reads it.
type ToolDecl struct {
	Type     string   `json:"type"`
	Function FuncDecl `json:"function"`
}

// FuncDecl is a tool's name, description and JSON schema.
type FuncDecl struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// HostOrder is what the client asks for the order to pin: the slugs, in order.
// *Router is what sin ships. The seam exists so a test can count the asks; a
// caller that ranks its own hosts supplies its own.
type HostOrder interface {
	Order(ctx context.Context, model string) (slugs []string, rows []RouteHost, err error)
}

// Client speaks one provider: chat completions over SSE.
type Client struct {
	// Key is the provider key. A session reads it through KeyOf and writes it
	// through SetKeyId, because a turn goroutine reads it while the key path can
	// switch it. The field stays exported so a literal client in a test needs no
	// constructor.
	Key string
	// Model is read through ModelOf and written through SetModel, because a
	// turn goroutine reads it while the key path can switch it.
	Model string
	// mu guards Model and Key. It is a pointer so a client copied by value still
	// shares the one lock its fields are guarded by.
	mu *sync.RWMutex
	// HTTP is the transport. Nil means http.DefaultClient.
	HTTP *http.Client
	// URL is the endpoint. Empty means OpenRouter's.
	URL string
	// Router pins each request to the hosts it ranks. Nil leaves the order to
	// OpenRouter, which is also what a failed lookup does: routing costs money,
	// never a turn.
	Router HostOrder
	// custom selects the native-provider path. It never inherits Config.Key.
	custom bool
	// base is the custom provider's API base, empty for OpenRouter. The catalog
	// URL and the view's separate cache path both read it.
	base string
}

// NewClient builds a client from the resolved config.
func NewClient(cfg Config) *Client {
	c := &Client{Key: cfg.Key, Model: cfg.Model, mu: &sync.RWMutex{}, HTTP: &http.Client{}, URL: defaultEndpoint}
	if cfg.ProviderURL != "" {
		c.Key = cfg.ProviderKey
		c.URL = providerChatEndpoint(cfg.ProviderURL)
		c.custom = true
		c.base = cfg.ProviderURL
	}
	return c
}

// ProviderBase is the custom provider's API base, or empty for OpenRouter. The
// catalog path, the catalog fetch and the config report all key off it.
func (c *Client) ProviderBase() string { return c.base }

// providerChatEndpoint appends the chat route to an API base. Empty is the
// existing OpenRouter endpoint, byte for byte.
func providerChatEndpoint(base string) string {
	if base == "" {
		return defaultEndpoint
	}
	return strings.TrimRight(base, "/") + "/chat/completions"
}

func (c *Client) providerName() string {
	if c.custom {
		return "custom provider"
	}
	return "openrouter"
}

// httpClient is the transport one call uses. A custom provider follows a
// redirect without carrying its bearer credential to another origin: the
// standard library keeps Authorization across a same-host redirect even when
// the port or scheme changes, so this strips it whenever the origin moves.
// OpenRouter keeps the default policy unchanged.
func (c *Client) httpClient() *http.Client {
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	if !c.custom {
		return hc
	}
	return crossOriginRedirect(hc)
}

// crossOriginRedirect wraps a client so a redirect to another origin drops the
// Authorization header. The standard library carries the header across a
// same-host redirect even when the port or the scheme changes, so the origin is
// checked here and the credential stays with the origin it was configured for.
// Both the chat client and the custom catalog fetch use this one rule.
func crossOriginRedirect(hc *http.Client) *http.Client {
	cc := *hc
	prev := hc.CheckRedirect
	cc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 0 && !sameOrigin(via[0].URL, req.URL) {
			req.Header.Del("Authorization")
		}
		if prev != nil {
			return prev(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &cc
}

// sameOrigin reports whether two URLs share a scheme, host and port. A
// credential belongs to the origin it was configured for and no other.
func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

// literalModelMu guards the model and the key of a client built as a literal: a
// test that writes the fields directly still meets the lock a turn takes. A
// client from NewClient carries its own and never reaches this one, and nothing
// writes mu after the client is published.
var literalModelMu sync.RWMutex

// lock is the lock this client's model and key are guarded by.
func (c *Client) lock() *sync.RWMutex {
	if c.mu != nil {
		return c.mu
	}
	return &literalModelMu
}

// ModelOf is the model id the next request names.
func (c *Client) ModelOf() string {
	c.lock().RLock()
	defer c.lock().RUnlock()
	return c.Model
}

// SetModelId switches the model for the rest of the session. The key path and
// the turn goroutine meet at this field, so both go through the lock.
func (c *Client) SetModelId(id string) {
	c.lock().Lock()
	c.Model = id
	c.lock().Unlock()
}

// KeyOf is the provider key the next request carries. A named key switch moves
// this field while a turn is running, so the read takes the same lock the write
// does.
func (c *Client) KeyOf() string {
	c.lock().RLock()
	defer c.lock().RUnlock()
	return c.Key
}

// SetKeyId switches the provider key for the rest of the session. Nothing is
// written to a config: the switch lasts as long as the session does.
func (c *Client) SetKeyId(key string) {
	c.lock().Lock()
	c.Key = key
	c.lock().Unlock()
}

// StreamSink receives the two streams a reasoning model sends: the thinking,
// then the answer. Either callback may be nil.
type StreamSink struct {
	Text  func(string)
	Think func(string)
}

// Chat streams one completion. The sink fires per delta; the return value is
// the assembled assistant message, tool calls and reasoning included.
//
// A failure is retried only while nothing has reached the operator yet: a
// second attempt would otherwise print the start of the answer twice. What is
// worth retrying is the provider asking for time or the transport dropping the
// request, never a request the provider rejected on its merits.
func (c *Client) Chat(ctx context.Context, msgs []Message, tools []ToolDecl, sink StreamSink) (*Message, *Usage, error) {
	var streamed bool
	relay := StreamSink{
		Text: func(s string) {
			streamed = true
			if sink.Text != nil {
				sink.Text(s)
			}
		},
		Think: func(s string) {
			// Thinking is output too: a retry would print it twice.
			streamed = true
			if sink.Think != nil {
				sink.Think(s)
			}
		},
	}
	for attempt := 0; ; attempt++ {
		msg, usage, err := c.once(ctx, msgs, tools, relay)
		if err == nil {
			return msg, usage, nil
		}
		if streamed || !retryable(err) || attempt >= len(retryDelays) {
			return nil, nil, err
		}
		select {
		case <-ctx.Done():
			return nil, nil, err
		case <-time.After(retryDelays[attempt]):
		}
	}
}

// once sends the request and reads one stream. It reports the failure as a
// typed error so Chat can decide whether the same request is worth sending
// again without reading a message.
func (c *Client) once(ctx context.Context, msgs []Message, tools []ToolDecl, sink StreamSink) (*Message, *Usage, error) {
	body, err := json.Marshal(c.request(ctx, msgs, tools))
	if err != nil {
		return nil, nil, err
	}

	url := c.URL
	if url == "" {
		url = defaultEndpoint
	}
	hc := c.httpClient()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	if !c.custom || c.KeyOf() != "" {
		req.Header.Set("Authorization", "Bearer "+c.KeyOf())
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("X-Title", "sin")

	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, &netError{provider: c.providerName(), err: err}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, nil, &httpError{provider: c.providerName(), status: resp.StatusCode, body: strings.TrimSpace(string(b))}
	}

	msg, usage, err := readProviderStream(resp.Body, sink, c.providerName())
	if err != nil && c.custom && !strings.HasPrefix(err.Error(), "custom provider:") {
		return nil, nil, fmt.Errorf("custom provider: %w", err)
	}
	return msg, usage, err
}

// httpError is a non-200 answer: the provider heard the request and refused it.
type httpError struct {
	provider string
	status   int
	body     string
}

func (e *httpError) Error() string {
	provider := e.provider
	if provider == "" {
		provider = "openrouter"
	}
	return fmt.Sprintf("%s %d: %s", provider, e.status, e.body)
}

// netError is a request that never got an answer: the transport failed.
type netError struct {
	provider string
	err      error
}

func (e *netError) Error() string {
	provider := e.provider
	if provider == "" {
		provider = "openrouter"
	}
	return provider + ": " + e.err.Error()
}
func (e *netError) Unwrap() error { return e.err }

// retryable says whether the same request may be sent again. 429 and 5xx are
// the provider asking for time; another 4xx is a verdict and will be repeated
// verbatim.
func retryable(err error) bool {
	var he *httpError
	if errors.As(err, &he) {
		return he.status == http.StatusTooManyRequests || he.status >= 500
	}
	var ne *netError
	return errors.As(err, &ne)
}

// overflow says whether the provider refused the request because it was too
// large for the model's context window. The status alone is not enough: a 400
// is also how a bad model id arrives.
func overflow(err error) bool {
	var he *httpError
	if !errors.As(err, &he) || he.status != http.StatusBadRequest {
		return false
	}
	b := strings.ToLower(he.body)
	return strings.Contains(b, "context length") || strings.Contains(b, "maximum context")
}

func (c *Client) request(ctx context.Context, msgs []Message, tools []ToolDecl) map[string]any {
	wire := make([]map[string]any, len(msgs))
	for i, msg := range msgs {
		wire[i] = wireMessage(msg)
	}
	req := map[string]any{
		"model":          c.ModelOf(),
		"messages":       wire,
		"stream":         true,
		"stream_options": map[string]bool{"include_usage": true},
	}
	if len(tools) > 0 {
		req["tools"] = tools
	}
	if provider := c.routeOrder(ctx); provider != nil {
		req["provider"] = provider
	}
	return req
}

// routeOrder is the pin the request carries, or nil when nothing is pinned.
//
// A lookup that fails and an order that comes back empty both leave the body
// alone: the guard fails open, so a routing failure costs money, not a turn.
//
// The shipped Router ranks OpenRouter's own endpoint list, so it is asked only
// for a request that goes to OpenRouter. Its slugs name OpenRouter's hosts and
// mean nothing at another base: a stub, a gateway, a test server. A caller that
// supplies its own HostOrder decides that for itself, and is asked either way.
//
// min_context is never sent: OpenRouter refuses it as an unknown key under
// provider with HTTP 400, which is why the guard filters endpoints and pins the
// order instead.
func (c *Client) routeOrder(ctx context.Context) map[string]any {
	if c.custom || c.Router == nil {
		return nil
	}
	if _, shipped := c.Router.(*Router); shipped && c.URL != "" && c.URL != defaultEndpoint {
		return nil
	}
	order, _, err := c.Router.Order(ctx, c.ModelOf())
	if err != nil || len(order) == 0 {
		return nil
	}
	return map[string]any{"order": order, "allow_fallbacks": false}
}

// wireMessage is one message as the provider reads it. Images become content
// parts carrying a data URL, because the wire has no place for a local path, and
// an attached file becomes one text part carrying its path and its content.
//
// The bound is attachFileCap per file and attachTurnCap for the whole turn: a
// cut part carries a truncation line naming the file's real size, a file that is
// not valid UTF-8 or that the bound cannot honour carries a skip line naming the
// path, and neither ever drops a path. A message with files and no images still
// sends content parts, and a message with neither sends the plain string exactly
// as before.
func wireMessage(m Message) map[string]any {
	out := map[string]any{"role": m.Role}
	if len(m.Files) == 0 && len(m.Images) == 0 {
		out["content"] = m.Content
	} else {
		parts := make([]map[string]any, 0, len(m.Files)+len(m.Images)+1)
		if m.Content != "" {
			parts = append(parts, map[string]any{"type": "text", "text": m.Content})
		}
		for _, part := range fileParts(m.Files) {
			parts = append(parts, map[string]any{"type": "text", "text": part})
		}
		for _, path := range m.Images {
			url, err := imageDataURL(path)
			if err != nil {
				parts = append(parts, map[string]any{"type": "text", "text": "[missing image: " + filepath.Base(path) + "]"})
				continue
			}
			parts = append(parts, map[string]any{
				"type":      "image_url",
				"image_url": map[string]any{"url": url},
			})
		}
		out["content"] = parts
	}
	if len(m.ToolCalls) > 0 {
		out["tool_calls"] = m.ToolCalls
	}
	if m.ToolCallID != "" {
		out["tool_call_id"] = m.ToolCallID
	}
	return out
}

// fileParts is one text part per attached file: the path, then its content or
// the line that says why there is none. The path leads the part because a model
// reads a path before it reads code, and a part whose content was cut still says
// which file it came from.
//
// The file is read here on every request, because the log keeps the path and
// never the bytes. Reading stops at the bound, so a turn that attached 200 KB of
// source costs 200 KB of reading per round and not the whole tree.
func fileParts(files []string) []string {
	shares := attachShares(files)
	out := make([]string, len(files))
	for i, path := range files {
		got := attachText(path, shares[i])
		body := got.Content
		if body == "" {
			body = got.Skip
		}
		out[i] = path + "\n" + body
	}
	return out
}

// imageDataURL is a local image as the provider wants it. The type follows the
// extension the image saver chose.
func imageDataURL(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	mime := "image/png"
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg":
		mime = "image/jpeg"
	case ".webp":
		mime = "image/webp"
	case ".gif":
		mime = "image/gif"
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(b), nil
}

type chunk struct {
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			Reasoning        string `json:"reasoning"`
			ReasoningContent string `json:"reasoning_content"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *Usage `json:"usage"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func readStream(r io.Reader, sink StreamSink) (*Message, *Usage, error) {
	return readProviderStream(r, sink, "openrouter")
}

func readProviderStream(r io.Reader, sink StreamSink, provider string) (*Message, *Usage, error) {
	out := &Message{Role: "assistant"}
	calls := map[int]*ToolCall{}
	var usage *Usage

	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		payload, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		payload = strings.TrimSpace(payload)
		if payload == "[DONE]" {
			break
		}

		var ch chunk
		if err := json.Unmarshal([]byte(payload), &ch); err != nil {
			return nil, nil, fmt.Errorf("bad stream chunk: %w", err)
		}
		if ch.Error != nil {
			return nil, nil, fmt.Errorf("%s: %s", provider, ch.Error.Message)
		}
		if ch.Usage != nil {
			usage = ch.Usage
			if provider != "openrouter" && !usage.costPresent {
				usage.CostUnknown = true
			}
		}
		if len(ch.Choices) == 0 {
			continue
		}

		d := ch.Choices[0].Delta
		reasoning := d.Reasoning
		if provider == "custom provider" && reasoning == "" {
			reasoning = d.ReasoningContent
		}
		if reasoning != "" {
			out.Reasoning += reasoning
			if sink.Think != nil {
				sink.Think(reasoning)
			}
		}
		if d.Content != "" {
			out.Content += d.Content
			if sink.Text != nil {
				sink.Text(d.Content)
			}
		}
		for _, tc := range d.ToolCalls {
			call, ok := calls[tc.Index]
			if !ok {
				call = &ToolCall{Type: "function"}
				calls[tc.Index] = call
			}
			if tc.ID != "" {
				call.ID = tc.ID
			}
			if tc.Function.Name != "" {
				call.Function.Name += tc.Function.Name
			}
			call.Function.Arguments += tc.Function.Arguments
		}
	}
	if err := sc.Err(); err != nil {
		return nil, nil, err
	}

	for _, idx := range sortedKeys(calls) {
		out.ToolCalls = append(out.ToolCalls, *calls[idx])
	}
	if out.Content == "" && len(out.ToolCalls) == 0 && usage == nil {
		return nil, nil, errors.New("empty completion")
	}
	return out, usage, nil
}

func sortedKeys(m map[int]*ToolCall) []int {
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	return keys
}
