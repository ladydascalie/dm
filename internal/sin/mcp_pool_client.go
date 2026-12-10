package sin

// The pool client: one socket connection to the session's pool host, spoken as
// MCPClient. A registry build inside a dm session asks the pool instead of
// starting its own copy of each server, so twelve panes over four servers cost
// four processes, not forty-eight.
//
// The wire is one JSON line each way (internal/sin/mcp_pool.go). The host
// answers one request at a time on a connection, so a client serialises its
// calls. A pool that is not there is not an error: it is the local dial's cue.
// Closing a pool client closes the socket and nothing else, because the servers
// belong to the session, not to the pane that asked.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"dm/internal/paths"
)

// mcpPoolGrace is the margin a pool request adds over the server's own timeout.
// The host bounds the same call by that timeout and answers on a healthy
// connection, so the pane must outlast it: a client that gave up first would
// poison a working connection and dial a second server for an answer the pool
// already had.
const mcpPoolGrace = 2

// mcpPoolClient is one socket connection to the session's pool. broken is the
// first exchange that failed: a half-read reply must never be taken for the
// next answer, so a broken connection refuses every later request, and the
// registry falls back to a local dial. A host error reply leaves the connection
// healthy, so the pool stays in use and its answer is the model's result.
type mcpPoolClient struct {
	server  string
	timeout time.Duration
	nonce   string
	conn    net.Conn
	reader  *bufio.Reader

	mu     sync.Mutex
	broken error
	closed bool
}

// The pool connection is the client interface's third implementation.
var _ MCPClient = (*mcpPoolClient)(nil)

// openMCPPoolClient connects this process to the session's pool. It returns nil
// and no error when there is no pool to use: no DM_SESSION, no nonce file, no
// socket, or a refused connect. That is the local dial's cue, not a report.
func openMCPPoolClient(ctx context.Context, s MCPServer) (*mcpPoolClient, error) {
	session := os.Getenv("DM_SESSION")
	if !paths.ValidSessionName(session) {
		return nil, nil
	}
	root := paths.StateDir()
	// The nonce is read before the dial, so a socket with no host behind it is
	// no pool at all.
	nonce, err := MCPPoolNonceAt(root, session)
	if err != nil {
		return nil, nil
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", paths.MCPSockAt(root, session))
	if err != nil {
		return nil, nil
	}
	// The host times the same call out at the server's own timeout and answers
	// first; the margin makes that the normal path. Only a host that answers
	// nothing at all reaches this deadline.
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = defaultMCPTimeout
	}
	timeout *= mcpPoolGrace
	return &mcpPoolClient{
		server:  s.Name,
		timeout: timeout,
		nonce:   nonce,
		conn:    conn,
		reader:  bufio.NewReader(conn),
	}, nil
}

// ListTools reads every tool the pool's server lists. The host follows paging
// itself, so one reply carries the whole surface.
func (c *mcpPoolClient) ListTools(ctx context.Context) ([]MCPTool, error) {
	raw, err := c.ask(ctx, mcpPoolListTools, nil)
	if err != nil {
		return nil, err
	}
	var page mcpToolsPage
	if err := json.Unmarshal(raw, &page); err != nil {
		return nil, fmt.Errorf("mcp pool: server %q: tools/list reply: %w", c.server, err)
	}
	return page.tools(), nil
}

// CallTool sends one arguments object and maps the result. The arguments go
// exactly as given; an empty object is sent when there are none.
func (c *mcpPoolClient) CallTool(ctx context.Context, name string, args json.RawMessage) (MCPResult, error) {
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	raw, err := c.ask(ctx, mcpPoolCallTool, map[string]any{"name": name, "arguments": args})
	if err != nil {
		return MCPResult{}, err
	}
	var res mcpCallShape
	if err := json.Unmarshal(raw, &res); err != nil {
		return MCPResult{}, fmt.Errorf("mcp pool: server %q: tools/call %s reply: %w", c.server, name, err)
	}
	return res.result(), nil
}

// unusable reports whether the connection cannot answer again: it broke
// mid-exchange, or it was closed. A host error reply leaves it healthy, which is
// what keeps a refused or timed-out call on the pool instead of on a local dial.
func (c *mcpPoolClient) unusable() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.broken != nil || c.closed
}

// Close closes the socket. It never stops a pooled server: keeping the servers
// alive is the whole point of the pool.
func (c *mcpPoolClient) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	return c.conn.Close()
}

// ask sends one request and returns its result. The write and the read take the
// same lock, because the host answers one request at a time on one connection.
// The exchange is bounded by the server's timeout and the caller's context.
func (c *mcpPoolClient) ask(ctx context.Context, method string, params any) (json.RawMessage, error) {
	raw, err := marshalMCPParams(params)
	if err != nil {
		return nil, fmt.Errorf("mcp pool: server %q: %s params: %w", c.server, method, err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, fmt.Errorf("mcp pool: server %q: connection closed", c.server)
	}
	if c.broken != nil {
		return nil, fmt.Errorf("mcp pool: server %q: %w", c.server, c.broken)
	}
	line, err := json.Marshal(mcpPoolRequest{Nonce: c.nonce, Server: c.server, Method: method, Params: raw})
	if err != nil {
		return nil, fmt.Errorf("mcp pool: server %q: %s: %w", c.server, method, err)
	}
	deadline := time.Now().Add(c.timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := c.conn.SetDeadline(deadline); err != nil {
		return nil, c.fail(method, err)
	}
	defer func() { _ = c.conn.SetDeadline(time.Time{}) }()
	// A cancelled turn interrupts the exchange by moving the deadline into the
	// past, which keeps a half-read reply out of the next answer.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = c.conn.SetDeadline(time.Now())
		case <-done:
		}
	}()
	if _, err := c.conn.Write(append(line, '\n')); err != nil {
		return nil, c.fail(method, err)
	}
	replyLine, err := readBoundedLine(c.reader, mcpPoolFrameCap)
	if err != nil {
		return nil, c.fail(method, err)
	}
	var reply mcpPoolReply
	if err := json.Unmarshal(replyLine, &reply); err != nil {
		return nil, c.fail(method, fmt.Errorf("unreadable reply: %w", err))
	}
	if reply.Error != "" {
		// The host's own refusal: the connection is sound and stays.
		return nil, fmt.Errorf("mcp pool: server %q: %s: %s", c.server, method, reply.Error)
	}
	if len(reply.Result) == 0 {
		return nil, c.fail(method, errors.New("reply carries no result"))
	}
	return reply.Result, nil
}

// fail marks the connection broken and returns the error. A stream that failed
// mid-exchange cannot be trusted for the next answer.
func (c *mcpPoolClient) fail(method string, cause error) error {
	c.broken = cause
	return fmt.Errorf("mcp pool: server %q: %s: %w", c.server, method, cause)
}
