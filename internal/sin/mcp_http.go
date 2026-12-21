package sin

// The streamable HTTP transport: one POST per JSON-RPC message to the server's
// url, with the definition's interpolated headers. A reply is either one JSON
// document or an SSE stream, and sin takes the message whose id it asked for.
// The server may pin a session with Mcp-Session-Id; sin keeps it and resends
// it. A dropped connection marks the server down and the next call starts a
// fresh session, so a dead keep-alive costs one call, not the run.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dm/internal/version"
)

// mcpHTTPRetries is how many times a retryable reply is tried again.
const mcpHTTPRetries = 2

// mcpHTTPBackoff is the first wait between attempts; each retry doubles it.
const mcpHTTPBackoff = 100 * time.Millisecond

// mcpHTTPBodyLimit caps an error body, so a server's page of HTML never lands
// in an error string whole.
const mcpHTTPBodyLimit = 4096

// mcpHTTP is one connection to one streamable HTTP server. It has no process
// to reap: Close closes the idle connections and refuses later calls.
type mcpHTTP struct {
	name    string
	url     string
	headers map[string]string
	timeout time.Duration
	log     mcpLog
	client  *http.Client
	// server is the definition this connection came from, kept whole so a
	// refresh reads its oauth block and its name.
	server MCPServer
	// authMu guards dis, the endpoints discovery resolved, and authFor, the
	// stored credential's issuer and token endpoint that dis was resolved
	// against. Discovery is reused while both stay put; a 401 whose challenge
	// names a different resource metadata URL, or a stored credential for
	// another authorization server, resolves again.
	authMu  sync.Mutex
	dis     resolvedOAuth
	authFor string
	// handshakeMu serialises the handshake, so two calls that find the server
	// down do not both initialise.
	handshakeMu sync.Mutex

	mu      sync.Mutex
	session string
	nextID  int64
	live    bool
	closing bool
}

// The transport is the client interface's second implementation.
var _ MCPClient = (*mcpHTTP)(nil)

// DialMCPHTTP builds the client and completes the handshake. The context is
// the dial's budget, not the connection's lifetime: an HTTP connection has no
// process to close.
func DialMCPHTTP(ctx context.Context, s MCPServer) (MCPClient, error) {
	if s.URL == "" {
		return nil, fmt.Errorf("mcp: server %q has no url", s.Name)
	}
	resolved, err := resolveMCPValues(ctx, s, nil)
	if err != nil {
		return nil, err
	}
	timeout := resolved.Timeout
	if timeout <= 0 {
		timeout = defaultMCPTimeout
	}
	c := &mcpHTTP{
		name:    resolved.Name,
		url:     resolved.URL,
		headers: resolved.Headers,
		timeout: timeout,
		log:     mcpLog{path: filepath.Join(stateHome(), "sin", "mcp.log")},
		// The definition as the file wrote it, not the resolved copy: a refresh
		// resolves its own secret, and resolving an already-resolved value would
		// run a ${VAR} secret that begins with ! as a shell command.
		server: s,
		client: &http.Client{Transport: mcpHTTPTransport()},
	}
	// A server with an oauth block refuses every redirect: a JSON-RPC POST has
	// no redirect reply, and following one could carry the bearer to another
	// host. A server with no oauth block keeps the client's default policy, so
	// its behaviour is the one it had before oauth existed.
	if resolved.OAuth != nil {
		c.client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			return fmt.Errorf("mcp: server %q: a POST was redirected to %s: a JSON-RPC POST has no redirect reply", c.name, req.URL.Redacted())
		}
	}
	// A server with an oauth block proves it can get a token before the dial
	// succeeds, so a server that needs a sign-in fails here with the login
	// prompt rather than on the first call.
	if resolved.OAuth != nil {
		if _, err := c.authToken(ctx); err != nil {
			return nil, err
		}
	}
	connectTimeout := resolved.ConnectTimeout
	if connectTimeout <= 0 {
		connectTimeout = timeout
	}
	hctx, cancelHandshake := context.WithTimeout(ctx, connectTimeout)
	defer cancelHandshake()
	if err := c.connect(hctx); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

// ListTools reads every page the server lists.
func (c *mcpHTTP) ListTools(ctx context.Context) ([]MCPTool, error) {
	ctx, cancel := c.requestContext(ctx)
	defer cancel()
	var out []MCPTool
	cursor := ""
	for {
		if err := c.ensureConnected(ctx); err != nil {
			return nil, err
		}
		var page mcpToolsPage
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		if err := c.call(ctx, "tools/list", params, &page); err != nil {
			return nil, err
		}
		out = append(out, page.tools()...)
		if page.NextCursor == "" {
			return out, nil
		}
		cursor = page.NextCursor
	}
}

// CallTool sends one arguments object and maps the result. The arguments go
// exactly as given; an empty object is sent when there are none.
func (c *mcpHTTP) CallTool(ctx context.Context, name string, args json.RawMessage) (MCPResult, error) {
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	ctx, cancel := c.requestContext(ctx)
	defer cancel()
	if err := c.ensureConnected(ctx); err != nil {
		return MCPResult{}, err
	}
	var res mcpCallShape
	params := map[string]any{"name": name, "arguments": args}
	if err := c.call(ctx, "tools/call", params, &res); err != nil {
		return MCPResult{}, err
	}
	return res.result(), nil
}

// Close refuses later calls and drops the idle connections. An HTTP session
// ends with the server's own timeout; sin says goodbye by closing the sockets.
func (c *mcpHTTP) Close() error {
	c.mu.Lock()
	c.closing = true
	c.live = false
	c.mu.Unlock()
	c.client.CloseIdleConnections()
	return nil
}

// requestContext bounds one request by the server's timeout and the caller's
// context, whichever ends first.
func (c *mcpHTTP) requestContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, c.timeout)
}

// ensureConnected starts a session when the server has none. A drop marks the
// client down, and the next call comes here and initialises again.
func (c *mcpHTTP) ensureConnected(ctx context.Context) error {
	if c.isLive() {
		return nil
	}
	c.handshakeMu.Lock()
	defer c.handshakeMu.Unlock()
	if c.isLive() {
		return nil
	}
	if c.isClosing() {
		return fmt.Errorf("mcp: server %q: connection closed", c.name)
	}
	return c.connect(ctx)
}

// connect runs the handshake: initialize, then notifications/initialized.
func (c *mcpHTTP) connect(ctx context.Context) error {
	// A new session starts with no id: an old one may already be gone.
	c.setSession("")
	params := map[string]any{
		"protocolVersion": mcpProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    "sin",
			"version": version.Version,
		},
	}
	// The reply's protocol version is not inspected: the calls sin makes are
	// common to every revision a server may answer with.
	if err := c.call(ctx, "initialize", params, nil); err != nil {
		return err
	}
	if err := c.notify(ctx, "notifications/initialized", nil); err != nil {
		return err
	}
	c.mu.Lock()
	c.live = true
	c.mu.Unlock()
	return nil
}

// call sends one request and reads the reply that carries its id.
func (c *mcpHTTP) call(ctx context.Context, method string, params any, out any) error {
	id := c.takeID()
	key := fmt.Sprint(id)
	rawParams, err := marshalMCPParams(params)
	if err != nil {
		return fmt.Errorf("mcp: server %q: %s params: %w", c.name, method, err)
	}
	m := mcpMessage{JSONRPC: "2.0", ID: json.RawMessage(key), Method: method, Params: rawParams}
	raw, err := c.post(ctx, m, key)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("mcp: server %q: %s reply: %w", c.name, method, err)
	}
	return nil
}

// notify sends one notification. The server acknowledges it with 202 and no
// body, so no id is waited for.
func (c *mcpHTTP) notify(ctx context.Context, method string, params any) error {
	rawParams, err := marshalMCPParams(params)
	if err != nil {
		return fmt.Errorf("mcp: server %q: %s params: %w", c.name, method, err)
	}
	_, err = c.post(ctx, mcpMessage{JSONRPC: "2.0", Method: method, Params: rawParams}, "")
	return err
}

// post sends one message and returns the result of the reply whose id is key.
// A notification passes the empty key and ignores the result. Only 408, 429
// and 5xx are tried again, twice.
func (c *mcpHTTP) post(ctx context.Context, m mcpMessage, key string) (json.RawMessage, error) {
	if c.isClosing() {
		return nil, fmt.Errorf("mcp: server %q: connection closed", c.name)
	}
	body, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("mcp: server %q: encode: %w", c.name, err)
	}
	var last error
	// One refresh per request: a retried attempt that meets another 401 refreshes
	// no second time, and returns the login prompt instead.
	refreshed := false
	for attempt := 0; attempt <= mcpHTTPRetries; attempt++ {
		if attempt > 0 {
			if err := sleepContext(ctx, mcpHTTPBackoff<<attempt); err != nil {
				return nil, err
			}
		}
		raw, retry, did, err := c.attempt(ctx, body, m.Method, key, !refreshed)
		if did {
			refreshed = true
		}
		if err == nil {
			return raw, nil
		}
		last = err
		if !retry {
			return nil, err
		}
	}
	return nil, last
}

// attempt is one POST. retry reports a reply sin may try again, and did reports
// that this attempt spent the request's one refresh, so the caller can refuse a
// second.
func (c *mcpHTTP) attempt(ctx context.Context, body []byte, method, key string, canRefresh bool) (json.RawMessage, bool, bool, error) {
	token, err := c.authToken(ctx)
	if err != nil {
		return nil, false, false, err
	}
	raw, retry, unauthorized, err := c.post1(ctx, body, method, key, token)
	if err != nil || !unauthorized {
		return raw, retry, false, err
	}
	if !canRefresh {
		// The request already refreshed once and met another 401: the stored
		// credential is no good, and a second refresh cannot change that.
		return nil, false, false, mcpOAuthNeedsLogin(c.name, "the server refused the refreshed token")
	}
	// A 401 on an oauth server: refresh once and retry this request once. The
	// refresh is told which token was refused, so a token another process
	// already replaced is reused instead of spending the refresh token again.
	refreshed, err := c.refreshToken(ctx, token)
	if err != nil {
		return nil, false, true, err
	}
	raw, retry, unauthorized, err = c.post1(ctx, body, method, key, refreshed)
	if err != nil {
		return raw, retry, true, err
	}
	if unauthorized {
		return nil, false, true, mcpOAuthNeedsLogin(c.name, "the server refused the token twice")
	}
	return raw, retry, true, nil
}

// post1 sends one POST with the bearer token, and reports a 401 separately so
// the caller can refresh and retry. A server with no oauth block sends no
// Authorization header and never takes the refresh path.
func (c *mcpHTTP) post1(ctx context.Context, body []byte, method, key, token string) (raw json.RawMessage, retry, unauthorized bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, false, false, fmt.Errorf("mcp: server %q: %s: %w", c.name, method, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	// The parser refused an oauth block beside an Authorization header, so a
	// token never overwrites one the definition set. It is set here and not in
	// the shared map, so a refresh replaces it on the next request.
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	// The session this request left with decides whether a 404 is a forgotten
	// session or an address that never answered.
	session := c.sessionID()
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}

	res, err := c.client.Do(req)
	if err != nil {
		return nil, false, false, c.transportError(ctx, method, err)
	}
	defer func() { _ = res.Body.Close() }()
	if id := res.Header.Get("Mcp-Session-Id"); id != "" {
		c.setSession(id)
	}
	switch {
	case res.StatusCode == http.StatusUnauthorized && c.server.OAuth != nil:
		// The caller refreshes and tries once more. Nothing of the body is read
		// here: the retry is the whole answer.
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, mcpHTTPBodyLimit))
		return nil, false, true, nil
	case res.StatusCode == http.StatusUnauthorized:
		return nil, false, false, c.statusError(res, method)
	case res.StatusCode == http.StatusForbidden && c.server.OAuth != nil:
		// A 403 whose challenge names a scope is the server saying the token is
		// good but too narrow. sin reports the scope; it never starts a second
		// flow on its own.
		return nil, false, false, c.forbiddenScopeError(res, method)
	case res.StatusCode == http.StatusRequestTimeout,
		res.StatusCode == http.StatusTooManyRequests,
		res.StatusCode >= 500:
		return nil, true, false, c.statusError(res, method)
	case res.StatusCode == http.StatusNotFound && session != "":
		// The server forgot the session. The next call initialises again.
		c.markDown()
		return nil, false, false, c.statusError(res, method)
	case res.StatusCode >= 400:
		return nil, false, false, c.statusError(res, method)
	}
	if key == "" {
		// A notification's acknowledgement. Its body says nothing sin reads.
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, mcpHTTPBodyLimit))
		return nil, false, false, nil
	}
	if strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		raw, err := readMCPStream(res.Body, key, c)
		if err != nil {
			return nil, false, false, fmt.Errorf("mcp: server %q: %s: %w", c.name, method, err)
		}
		return raw, false, false, nil
	}
	var m mcpMessage
	if err := json.NewDecoder(res.Body).Decode(&m); err != nil {
		return nil, false, false, fmt.Errorf("mcp: server %q: %s reply: %w", c.name, method, err)
	}
	if string(m.ID) != key {
		return nil, false, false, fmt.Errorf("mcp: server %q: %s reply id %s, want %s", c.name, method, m.ID, key)
	}
	raw, retry, err = c.reply(m, method)
	return raw, retry, false, err
}

// reply turns one decoded message into a result or an error.
func (c *mcpHTTP) reply(m mcpMessage, method string) (json.RawMessage, bool, error) {
	if m.Error != nil {
		return nil, false, fmt.Errorf("mcp: server %q: error %d: %s", c.name, m.Error.Code, m.Error.Message)
	}
	if len(m.Result) == 0 {
		return nil, false, fmt.Errorf("mcp: server %q: %s reply carries no result", c.name, method)
	}
	return m.Result, false, nil
}

// readMCPStream reads an SSE stream and returns the result whose id is key. A
// notification on the stream is logged and skipped: it is not the answer.
func readMCPStream(r io.Reader, key string, c *mcpHTTP) (json.RawMessage, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16<<20)
	for sc.Scan() {
		line := sc.Text()
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "" {
			continue
		}
		var m mcpMessage
		if err := json.Unmarshal([]byte(data), &m); err != nil {
			return nil, fmt.Errorf("stream message: %w", err)
		}
		switch {
		case m.Method != "" && len(m.ID) == 0:
			c.log.line(c.name, "notification "+m.Method)
			continue
		case m.Method != "":
			// A request on the stream: sin implements no server method.
			c.log.line(c.name, "unsupported request "+m.Method)
			continue
		case string(m.ID) != key:
			// Another request's answer. sin sent one request per stream, so
			// this is not sin's.
			continue
		}
		raw, _, err := c.reply(m, "stream")
		return raw, err
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("stream: %w", err)
	}
	return nil, fmt.Errorf("stream ended without a reply for id %s", key)
}

// transportError names a failed POST. A context that ended is a timeout or an
// aborted call, not a dropped connection, so the session is kept; anything
// else is a drop, and the next call initialises again.
func (c *mcpHTTP) transportError(ctx context.Context, method string, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("mcp: server %q: %s: %w", c.name, method, ctxErr)
	}
	c.markDown()
	return fmt.Errorf("mcp: server %q: %s: %w", c.name, method, err)
}

// statusError names the status and carries the head of the body. The body is
// the server's own words about the refusal.
func (c *mcpHTTP) statusError(res *http.Response, method string) error {
	b, _ := io.ReadAll(io.LimitReader(res.Body, mcpHTTPBodyLimit))
	body := strings.TrimSpace(string(b))
	if body == "" {
		return fmt.Errorf("mcp: server %q: %s: %s", c.name, method, res.Status)
	}
	return fmt.Errorf("mcp: server %q: %s: %s: %s", c.name, method, res.Status, body)
}

// markDown forgets the session, so the next call starts a new one.
func (c *mcpHTTP) markDown() {
	c.mu.Lock()
	c.live = false
	c.session = ""
	c.mu.Unlock()
}

// setSession records the id the server pinned.
func (c *mcpHTTP) setSession(id string) {
	c.mu.Lock()
	c.session = id
	c.mu.Unlock()
}

// sessionID returns the pinned session, if any.
func (c *mcpHTTP) sessionID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.session
}

// isLive reports whether a session is up.
func (c *mcpHTTP) isLive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.live
}

// isClosing reports whether Close was called.
func (c *mcpHTTP) isClosing() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closing
}

// takeID returns the next request id.
func (c *mcpHTTP) takeID() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextID++
	return c.nextID
}

// sleepContext waits, or returns why the wait ended.
func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
