package sin

// The stdio transport: one child process, JSON-RPC 2.0 over its stdin and
// stdout, one message per line. The child runs in its own process group, so a
// close reaches everything it started, including what npx or uvx forked.
//
// The connection starts with initialize and notifications/initialized. A
// request carries a per-request timeout, so a slow tool fails alone and the
// connection lives on. A child that dies fails every pending request with its
// stderr tail and is never spoken to again. Close closes stdin, sends SIGTERM
// to the group, waits two seconds, then sends SIGKILL, so no process outlives
// an aborted turn.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"dm/internal/version"
)

// mcpProtocolVersion is the revision sin asks for. A server that speaks an
// older one answers with its own, and the connection carries on: the three
// calls sin makes are common to every revision since 2024-11-05.
const mcpProtocolVersion = "2025-06-18"

// The close contract: stdin, then SIGTERM, then this grace, then SIGKILL.
const mcpCloseGrace = 2 * time.Second

// stderrTailLines is how many stderr lines a death report carries.
const stderrTailLines = 20

// mcpLogLimit is where sin's MCP log moves to .1, the way pi's does.
const mcpLogLimit = 5 << 20

// mcpStdio is one connection to one stdio server.
type mcpStdio struct {
	name    string
	timeout time.Duration
	log     mcpLog

	cmd   *exec.Cmd
	stdin io.WriteCloser
	// writeMu keeps two requests from interleaving their lines.
	writeMu sync.Mutex

	mu      sync.Mutex
	pending map[string]chan mcpReply
	nextID  int64
	// deadErr is the death a read loop found, handed to every request that
	// arrived before the process went. Later requests get closedErr, so the
	// stderr tail is reported once, not on every call.
	deadErr error
	closing bool

	tail *stderrTail

	closingOnce sync.Once
	closeOnce   sync.Once
	failOnce    sync.Once
	// closed releases the context watcher and tells the read loop this was a
	// close, not a crash.
	closed chan struct{}
	// exited closes when the child is reaped.
	exited chan struct{}
	// waitErr is the child's own verdict, read after exited closes.
	waitErr error
}

// The transport is the client interface's first implementation.
var _ MCPClient = (*mcpStdio)(nil)

// mcpReply is what one request is answered with: a result, or the reason it
// did not get one.
type mcpReply struct {
	result json.RawMessage
	err    error
}

// mcpMessage is one JSON-RPC message in either direction.
type mcpMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *mcpError       `json:"error,omitempty"`
}

// mcpError is a JSON-RPC error object.
type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// DialMCPStdio starts one server and completes the handshake. The context is
// the connection's lifetime: cancelling it closes the process group, so an
// aborted turn leaves no orphan.
func DialMCPStdio(ctx context.Context, s MCPServer) (MCPClient, error) {
	if s.Command == "" {
		return nil, fmt.Errorf("mcp: server %q has no command", s.Name)
	}
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = mcpTimeout
	}
	cmd := exec.Command(s.Command, s.Args...)
	cmd.Dir = s.Cwd
	cmd.Env = mergeMCPEnv(os.Environ(), s.Env)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("mcp: server %q: %w", s.Name, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("mcp: server %q: %w", s.Name, err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("mcp: server %q: %w", s.Name, err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("mcp: server %q: start %s: %w", s.Name, s.Command, err)
	}

	c := &mcpStdio{
		name:    s.Name,
		timeout: timeout,
		log:     mcpLog{path: filepath.Join(stateHome(), "sin", "mcp.log")},
		cmd:     cmd,
		stdin:   stdin,
		pending: map[string]chan mcpReply{},
		tail:    &stderrTail{},
		closed:  make(chan struct{}),
		exited:  make(chan struct{}),
	}
	go c.readReplies(stdout)
	go c.readStderr(stderr)
	go c.reap()
	go c.watchContext(ctx)

	params := map[string]any{
		"protocolVersion": mcpProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    "sin",
			"version": version.Version,
		},
	}
	// The reply's own protocol version is not inspected: the calls sin makes
	// are common to every revision the server may answer with.
	if err := c.call(ctx, "initialize", params, nil); err != nil {
		// A handshake that never answered must not leave the child behind.
		_ = c.Close()
		return nil, err
	}
	if err := c.notify("notifications/initialized", nil); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

// ListTools reads every page the server lists.
func (c *mcpStdio) ListTools(ctx context.Context) ([]MCPTool, error) {
	var out []MCPTool
	cursor := ""
	for {
		var page struct {
			Tools []struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				InputSchema json.RawMessage `json:"inputSchema"`
			} `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		if err := c.call(ctx, "tools/list", params, &page); err != nil {
			return nil, err
		}
		for _, t := range page.Tools {
			out = append(out, MCPTool{Name: t.Name, Description: t.Description, Schema: t.InputSchema})
		}
		if page.NextCursor == "" {
			return out, nil
		}
		cursor = page.NextCursor
	}
}

// CallTool sends one arguments object and maps the result. The arguments go
// exactly as given; an empty object is sent when there are none.
func (c *mcpStdio) CallTool(ctx context.Context, name string, args json.RawMessage) (MCPResult, error) {
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	var res struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			MIMEType string `json:"mimeType"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	params := map[string]any{"name": name, "arguments": args}
	if err := c.call(ctx, "tools/call", params, &res); err != nil {
		return MCPResult{}, err
	}
	out := MCPResult{IsError: res.IsError}
	for _, item := range res.Content {
		out.Content = append(out.Content, MCPContent{Type: item.Type, Text: item.Text, MIME: item.MIMEType})
	}
	return out, nil
}

// Close closes stdin, then the process group. The first two steps are a
// request: a child that ignores them is killed, and Close does not return
// until the child is reaped.
func (c *mcpStdio) Close() error {
	c.closeOnce.Do(func() {
		c.markClosing()
		c.fail(errors.New("mcp: connection closed"))
		_ = c.stdin.Close()
		if c.cmd.Process == nil {
			return
		}
		pid := c.cmd.Process.Pid
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		select {
		case <-c.exited:
			return
		case <-time.After(mcpCloseGrace):
		}
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		<-c.exited
	})
	return nil
}

// call sends one request and waits for its own reply, its timeout, or the
// caller's context. A timeout fails this request alone: the connection and its
// pending siblings are untouched.
func (c *mcpStdio) call(ctx context.Context, method string, params any, out any) error {
	id := c.newID()
	key := strconv.FormatInt(id, 10)
	ch := make(chan mcpReply, 1)
	if err := c.expect(key, ch); err != nil {
		return err
	}
	raw, err := marshalMCPParams(params)
	if err != nil {
		c.forget(key)
		return fmt.Errorf("mcp: server %q: %s params: %w", c.name, method, err)
	}
	if err := c.send(mcpMessage{JSONRPC: "2.0", ID: json.RawMessage(key), Method: method, Params: raw}); err != nil {
		c.forget(key)
		return err
	}
	timer := time.NewTimer(c.timeout)
	defer timer.Stop()
	select {
	case reply := <-ch:
		if reply.err != nil {
			return reply.err
		}
		if out == nil {
			return nil
		}
		if err := json.Unmarshal(reply.result, out); err != nil {
			return fmt.Errorf("mcp: server %q: %s reply: %w", c.name, method, err)
		}
		return nil
	case <-timer.C:
		c.forget(key)
		return fmt.Errorf("mcp: server %q: %s timed out after %s", c.name, method, c.timeout)
	case <-ctx.Done():
		c.forget(key)
		return fmt.Errorf("mcp: server %q: %s: %w", c.name, method, ctx.Err())
	}
}

// notify sends one notification: no id, no reply.
func (c *mcpStdio) notify(method string, params any) error {
	raw, err := marshalMCPParams(params)
	if err != nil {
		return fmt.Errorf("mcp: server %q: %s params: %w", c.name, method, err)
	}
	return c.send(mcpMessage{JSONRPC: "2.0", Method: method, Params: raw})
}

// send writes one message as one line. The write is serialised, so two
// requests never share a line.
func (c *mcpStdio) send(m mcpMessage) error {
	b, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("mcp: server %q: encode: %w", c.name, err)
	}
	b = append(b, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := c.stdin.Write(b); err != nil {
		return fmt.Errorf("mcp: server %q: write: %w", c.name, err)
	}
	return nil
}

// readReplies is the line reader: a reply settles its request, a notification
// is logged, and a request the server sends is answered with an error sin does
// not support. When the pipe ends, every pending request fails with the death.
func (c *mcpStdio) readReplies(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var m mcpMessage
		if err := json.Unmarshal(line, &m); err != nil {
			c.log.line(c.name, "unreadable message: "+err.Error())
			continue
		}
		c.dispatch(m)
	}
	c.fail(c.deathError(sc.Err()))
}

// dispatch settles one message.
func (c *mcpStdio) dispatch(m mcpMessage) {
	switch {
	case m.Method != "" && len(m.ID) == 0:
		// A notification: one log line, nothing else. Its params may carry a
		// secret a server echoed, so the method is all that is kept.
		c.log.line(c.name, "notification "+m.Method)
	case m.Method != "":
		// A request from the server: sin answers none of them.
		_ = c.send(mcpMessage{
			JSONRPC: "2.0",
			ID:      m.ID,
			Error:   &mcpError{Code: -32601, Message: "method not supported"},
		})
	default:
		c.settle(string(m.ID), m)
	}
}

// settle hands one reply to the request that waits for it. A reply nobody
// waits for is a late answer to a timed-out request, and is dropped.
func (c *mcpStdio) settle(key string, m mcpMessage) {
	c.mu.Lock()
	ch, ok := c.pending[key]
	delete(c.pending, key)
	c.mu.Unlock()
	if !ok {
		return
	}
	if m.Error != nil {
		ch <- mcpReply{err: fmt.Errorf("mcp: server %q: error %d: %s", c.name, m.Error.Code, m.Error.Message)}
		return
	}
	ch <- mcpReply{result: m.Result}
}

// readStderr copies the child's stderr to sin's MCP log, one line per line,
// and keeps the tail for a death report. Nothing here reaches the UI.
func (c *mcpStdio) readStderr(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 16*1024), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		c.tail.add(line)
		c.log.line(c.name, line)
	}
}

// reap waits for the child once, so no zombie is left and Close can block on
// the process rather than poll it.
func (c *mcpStdio) reap() {
	c.waitErr = c.cmd.Wait()
	close(c.exited)
}

// watchContext closes the connection when its context ends.
func (c *mcpStdio) watchContext(ctx context.Context) {
	select {
	case <-ctx.Done():
		_ = c.Close()
	case <-c.closed:
	}
}

// deathError names the server and carries its stderr tail, so one failure
// says what the child said before it went.
func (c *mcpStdio) deathError(cause error) error {
	if cause == nil {
		cause = io.ErrUnexpectedEOF
	}
	if tail := c.tail.text(); tail != "" {
		return fmt.Errorf("mcp: server %q exited: %v\nstderr tail:\n%s", c.name, cause, tail)
	}
	return fmt.Errorf("mcp: server %q exited: %v", c.name, cause)
}

// fail marks the connection dead once, fails every pending request with the
// reason, and logs it once. A close is not a crash, so it logs nothing.
func (c *mcpStdio) fail(err error) {
	c.failOnce.Do(func() {
		c.mu.Lock()
		c.deadErr = err
		pending := c.pending
		c.pending = map[string]chan mcpReply{}
		closing := c.closing
		c.mu.Unlock()
		if !closing {
			// One line per death: the head, never the multi-line tail, so the
			// log stays one entry per line.
			head, _, _ := strings.Cut(err.Error(), "\n")
			c.log.line(c.name, head)
		}
		for _, ch := range pending {
			ch <- mcpReply{err: err}
		}
	})
}

// markClosing records that Close began, so an exit found by the read loop is
// not reported as a crash.
func (c *mcpStdio) markClosing() {
	c.closingOnce.Do(func() {
		c.mu.Lock()
		c.closing = true
		c.mu.Unlock()
		close(c.closed)
	})
}

// expect registers one request's reply channel, or reports why it cannot.
func (c *mcpStdio) expect(key string, ch chan mcpReply) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closing {
		return fmt.Errorf("mcp: server %q: connection closed", c.name)
	}
	if c.deadErr != nil {
		// The tail was reported to the requests that were pending. A later
		// call says only that the server is gone.
		return fmt.Errorf("mcp: server %q: connection closed", c.name)
	}
	c.pending[key] = ch
	return nil
}

// forget drops one request's channel. A reply that arrives later is settled
// against nothing and dropped.
func (c *mcpStdio) forget(key string) {
	c.mu.Lock()
	delete(c.pending, key)
	c.mu.Unlock()
}

// newID returns the next request id.
func (c *mcpStdio) newID() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextID++
	return c.nextID
}

// marshalMCPParams encodes one request's params. nil encodes as an absent
// field. The arguments object is the model's own bytes, so an encode error is
// a refusal to send, never a panic.
func marshalMCPParams(v any) (json.RawMessage, error) {
	if v == nil {
		return nil, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return b, nil
}

// mergeMCPEnv puts the server's env over this process's, so a child inherits
// PATH and HOME and the definition wins where the two collide. The result is
// sorted, so a child sees one order every run.
func mergeMCPEnv(base []string, extra map[string]string) []string {
	merged := make(map[string]string, len(base)+len(extra))
	for _, kv := range base {
		if k, v, ok := strings.Cut(kv, "="); ok {
			merged[k] = v
		}
	}
	for k, v := range extra {
		merged[k] = v
	}
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+merged[k])
	}
	return out
}

// stderrTail keeps the last lines a child wrote to stderr.
type stderrTail struct {
	mu    sync.Mutex
	lines []string
}

// add records one line, dropping the oldest past the tail size.
func (t *stderrTail) add(line string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lines = append(t.lines, line)
	if len(t.lines) > stderrTailLines {
		t.lines = t.lines[len(t.lines)-stderrTailLines:]
	}
}

// text returns the tail as a block, or empty when the child said nothing.
func (t *stderrTail) text() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := ""
	for _, line := range t.lines {
		out += line + "\n"
	}
	return out
}

// mcpLog is sin's MCP log: a server's stderr and its notifications, one line
// each. It is a file, never the UI, and it rotates at the size pi's does.
type mcpLog struct {
	path string
}

// line appends one timestamped line under the server's name. A log that cannot
// be written is dropped: a full disk must not take a turn down with it.
func (l mcpLog) line(server, text string) {
	if l.path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return
	}
	if fi, err := os.Stat(l.path); err == nil && fi.Size() > mcpLogLimit {
		_ = os.Rename(l.path, l.path+".1")
	}
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	fmt.Fprintf(f, "%s [%s] %s\n", time.Now().Format(time.RFC3339), server, text)
}
