package sin

// The MCP pool host: one process per dm session, one client per enabled
// server, one unix socket. Every sin pane in the session asks this host instead
// of starting its own copy of each server, so twelve panes over four servers
// cost four processes, not forty-eight.
//
// The host is served the way the code bridge is: a unix socket under the
// session's state directory, chmod 0600, a nonce the client must carry, and one
// bounded JSON line each way. The wire is transport neutral. A request names a
// server, a method and the params; a reply carries the result or the reason.
// Nothing above the host learns whether the server it reached speaks stdio or
// streamable HTTP.
//
// A server is dialed on first use and held until the host stops. A client that
// disconnects costs the server nothing. A server whose process died is
// re-dialed on the next request, so a death costs one call, never the session.

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"dm/internal/paths"
)

const (
	// mcpPoolFrameCap bounds one frame, so a runaway reply cannot exhaust the
	// host's memory.
	mcpPoolFrameCap = 1 << 20
	// mcpPoolNonceName is the nonce file beside the socket: 0600, readable by
	// the session's own user, and the proof that a request is the session's.
	mcpPoolNonceName = "mcp.nonce"
	// mcpPoolLockPoll is how often the session lock is read.
	mcpPoolLockPoll = 500 * time.Millisecond
	// mcpPoolLockGrace is how long a fresh host tolerates an absent session
	// lock, so a host started a moment before the session takes it survives.
	mcpPoolLockGrace = 10 * time.Second
	// mcpPoolStopGrace bounds the wait for connections to end at shutdown.
	mcpPoolStopGrace = 2 * time.Second
	// mcpPoolProbeTimeout bounds the dial that asks whether a socket already
	// answers.
	mcpPoolProbeTimeout = 200 * time.Millisecond
)

// The methods a pool request may name. Both are MCP's own, because the host
// passes them through rather than inventing a dialect.
const (
	mcpPoolListTools = "tools/list"
	mcpPoolCallTool  = "tools/call"
)

// mcpPoolRequest is one request line: the nonce, the server it names, the
// method and the params. A tools/call's params carry "name" and "arguments",
// exactly as an MCP server expects them.
type mcpPoolRequest struct {
	Nonce  string          `json:"nonce"`
	Server string          `json:"server"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// mcpPoolReply is one reply line: the result or the reason, never both.
type mcpPoolReply struct {
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// mcpPoolTools is a tools/list result. The field names are the ones an MCP
// server's own page carries, so a client decodes it with mcpToolsPage.
type mcpPoolTools struct {
	Tools []mcpPoolTool `json:"tools"`
}

// mcpPoolTool is one listed tool.
type mcpPoolTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// mcpPoolCall is a tools/call result. The field names are the ones an MCP
// server's own result carries, so a client decodes it with mcpCallShape.
type mcpPoolCall struct {
	Content []mcpPoolContent `json:"content"`
	IsError bool             `json:"isError"`
}

// mcpPoolContent is one item of a call's result.
type mcpPoolContent struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	MIMEType string `json:"mimeType,omitempty"`
}

// MCPPool is one session's pool host. It loads sin's MCP file, holds exactly
// one client per enabled server, and serves the session's socket. A definition
// is dialed on first use, so a server nobody asks for costs no process.
type MCPPool struct {
	session string
	// root is the state root the socket and the session lock live under.
	root string
	// config is sin's MCP file as the host loaded it.
	config MCPConfig
	// servers is every enabled server, by name.
	servers map[string]*poolServer
	// disabled is every name the file defines and does not enable, so a
	// request for one says why instead of "no such server".
	disabled map[string]bool
	// dial opens one client onto one server.
	dial func(ctx context.Context, s MCPServer) (MCPClient, error)
	// held reports whether the dm session still holds its lock.
	held func(session string) bool
	// poll is how often the lock is read, and grace how long an absent lock is
	// tolerated before it has ever been seen held.
	poll, grace time.Duration
	// nonce is the run's proof of identity. It is written before the accept
	// loop starts, so a serving request only ever reads it.
	nonce string
	// mu guards lanes, and pages is the page id space one browser is shared by.
	mu    sync.Mutex
	lanes int
	pages poolPages
}

// poolServer is one enabled server's held connection. It is dialed on first
// use and kept; a client whose transport is gone is dropped, so the next
// request dials a new one.
type poolServer struct {
	def MCPServer

	mu     sync.Mutex
	client MCPClient
	dials  int
	// pages is true once the server's surface names a page list, so its calls
	// and results carry the lane's page id space. pageMu serialises new_page,
	// so two lanes cannot be credited with one new page. redials counts the dead
	// clients dropped here, which is where a browser's pages go with it.
	pages   bool
	pageMu  sync.Mutex
	redials int
}

// redialCount is how many dead clients this server has lost.
func (s *poolServer) redialCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.redials
}

// markPages records that the server bears pages.
func (s *poolServer) markPages() {
	s.mu.Lock()
	s.pages = true
	s.mu.Unlock()
}

// pageBearing reports whether the server has a page surface.
func (s *poolServer) pageBearing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pages
}

// NewMCPPool builds one session's host from sin's MCP file. The file is read
// now, so a broken definition is reported before a socket exists. Nothing is
// dialed here: the first request opens the server it names.
func NewMCPPool(session string) (*MCPPool, error) {
	if !paths.ValidSessionName(session) {
		return nil, fmt.Errorf("mcp pool: %q is not a session name", session)
	}
	cfg, err := LoadMCP()
	if err != nil {
		return nil, err
	}
	p := &MCPPool{
		session:  session,
		root:     paths.StateDir(),
		config:   cfg,
		servers:  map[string]*poolServer{},
		disabled: map[string]bool{},
		dial:     dialMCPPool,
		held:     mcpSessionHeld,
		poll:     mcpPoolLockPoll,
		grace:    mcpPoolLockGrace,
		pages:    newPoolPages(),
	}
	for _, s := range cfg.Servers {
		if !s.Enabled {
			p.disabled[s.Name] = true
			continue
		}
		p.servers[s.Name] = &poolServer{def: s}
	}
	return p, nil
}

// Socket is the unix socket this host serves.
func (p *MCPPool) Socket() string { return paths.MCPSockAt(p.root, p.session) }

// Session is the session this host serves.
func (p *MCPPool) Session() string { return p.session }

// Servers is every enabled server's name, in file order. A report reads it to
// name the servers the host holds without asking the host itself.
func (p *MCPPool) Servers() []string {
	out := make([]string, 0, len(p.config.Servers))
	for _, s := range p.config.Servers {
		if s.Enabled {
			out = append(out, s.Name)
		}
	}
	return out
}

// Run serves the pool until ctx ends, SIGINT or SIGTERM arrives, or the dm
// session stops holding its lock. Every path closes the held servers, removes
// the socket and the nonce, and returns nil. A start that cannot serve returns
// the reason and leaves nothing behind.
func (p *MCPPool) Run(ctx context.Context) error {
	dir := paths.SessionDirAt(p.root, p.session)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("mcp pool: %w", err)
	}
	sock := p.Socket()
	// A socket another host is serving must be refused, not stolen: removing a
	// live one would leave that host listening on a path nobody can reach.
	if MCPPoolServed(p.root, p.session) {
		return fmt.Errorf("mcp pool: session %q is already served at %s", p.session, sock)
	}
	if err := os.Remove(sock); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("mcp pool: %w", err)
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return fmt.Errorf("mcp pool: listen %s: %w", sock, err)
	}
	defer func() {
		_ = ln.Close()
		_ = os.Remove(sock)
	}()
	// The socket's mode and the nonce are the two things that keep another
	// local process from asking as this session's pool.
	if err := os.Chmod(sock, 0o600); err != nil {
		return fmt.Errorf("mcp pool: chmod %s: %w", sock, err)
	}
	nonce, err := mcpPoolNonce()
	if err != nil {
		return err
	}
	noncePath := filepath.Join(dir, mcpPoolNonceName)
	if err := os.WriteFile(noncePath, []byte(nonce), 0o600); err != nil {
		return fmt.Errorf("mcp pool: %w", err)
	}
	defer func() { _ = os.Remove(noncePath) }()
	p.nonce = nonce

	// The dialed clients live no longer than this run, so one cancellation
	// closes every child the host started.
	run, stop := context.WithCancel(ctx)
	defer stop()

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigs)

	// stopped is the one stop word: the caller's context, a signal and the
	// session's death all close it once.
	stopped := make(chan struct{})
	var haltOnce sync.Once
	halt := func() { haltOnce.Do(func() { close(stopped) }) }
	go func() {
		select {
		case <-ctx.Done():
			halt()
		case <-stopped:
		}
	}()
	go p.watch(run, sigs, halt)

	serveDone := make(chan struct{})
	defer close(serveDone)
	go func() {
		select {
		case <-stopped:
			_ = ln.Close()
		case <-serveDone:
		}
	}()

	var conns sync.WaitGroup
	var acceptErr error
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-stopped:
			default:
				acceptErr = err
				halt()
			}
			break
		}
		conns.Add(1)
		go func() {
			defer conns.Done()
			p.serveConn(run, conn)
		}()
	}

	stop()
	waitConns(&conns, mcpPoolStopGrace)
	p.closeServers()
	if acceptErr != nil {
		return fmt.Errorf("mcp pool: accept: %w", acceptErr)
	}
	return nil
}

// watch stops the host when a stop signal arrives or the session's lock goes
// away. The lock may not be taken yet when the host starts, so an absent one is
// tolerated for the grace; once it has been held, its loss is the session's
// death.
func (p *MCPPool) watch(ctx context.Context, sigs <-chan os.Signal, halt func()) {
	start := time.Now()
	tick := time.NewTicker(p.poll)
	defer tick.Stop()
	seen := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-sigs:
			halt()
			return
		case <-tick.C:
			if p.held(p.session) {
				seen = true
				continue
			}
			if !seen && p.grace > 0 && time.Since(start) < p.grace {
				continue
			}
			halt()
			return
		}
	}
}

// serveConn reads one request line at a time and answers it. A connection that
// ends leaves every server held: that is the whole point of the pool.
func (p *MCPPool) serveConn(ctx context.Context, conn net.Conn) {
	defer func() { _ = conn.Close() }()
	// One lane per connection, kept for its life and released when it ends, so
	// a later connection can never drive this one's pages.
	lane := p.nextLane()
	defer p.pages.release(lane)
	// A stopped host is a closed connection, so a read never outlives the run.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()
	reader := bufio.NewReader(conn)
	for {
		line, err := readBoundedLine(reader, mcpPoolFrameCap)
		if err != nil {
			return
		}
		reply := mcpPoolReply{Error: "mcp pool: unreadable frame"}
		var req mcpPoolRequest
		if err := json.Unmarshal(line, &req); err == nil {
			reply = p.answer(ctx, lane, req)
		} else {
			reply.Error = "mcp pool: unreadable frame: " + err.Error()
		}
		if err := writePoolReply(conn, reply); err != nil {
			return
		}
	}
}

// nextLane issues one id per socket connection, so each pane's pages are its own
// for the connection's life.
func (p *MCPPool) nextLane() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lanes++
	return p.lanes
}

// answer runs one request against the server it names, on the lane's behalf.
func (p *MCPPool) answer(ctx context.Context, lane int, req mcpPoolRequest) mcpPoolReply {
	if req.Nonce != p.nonce {
		return mcpPoolReply{Error: "mcp pool: wrong nonce"}
	}
	s, err := p.server(req.Server)
	if err != nil {
		return mcpPoolReply{Error: err.Error()}
	}
	client, err := p.openServer(ctx, s)
	if err != nil {
		return mcpPoolReply{Error: err.Error()}
	}
	switch req.Method {
	case mcpPoolListTools:
		tools, err := client.ListTools(ctx)
		if err != nil {
			p.failed(s, client)
			return mcpPoolReply{Error: err.Error()}
		}
		// The listing is what makes a server page-bearing, so the partition
		// starts before the first call and a server without pages never meets it.
		if pageSurface(tools) {
			s.markPages()
		}
		out := mcpPoolTools{Tools: make([]mcpPoolTool, 0, len(tools))}
		for _, t := range tools {
			out.Tools = append(out.Tools, mcpPoolTool{Name: t.Name, Description: t.Description, InputSchema: t.Schema})
		}
		return poolResult(out)
	case mcpPoolCallTool:
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if len(req.Params) == 0 {
			return mcpPoolReply{Error: "mcp pool: tools/call wants a tool name"}
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return mcpPoolReply{Error: "mcp pool: tools/call params: " + err.Error()}
		}
		if params.Name == "" {
			return mcpPoolReply{Error: "mcp pool: tools/call wants a tool name"}
		}
		res, err := p.callTool(ctx, s, client, lane, params.Name, params.Arguments)
		if err != nil {
			p.failed(s, client)
			return mcpPoolReply{Error: err.Error()}
		}
		out := mcpPoolCall{Content: make([]mcpPoolContent, 0, len(res.Content)), IsError: res.IsError}
		for _, item := range res.Content {
			out.Content = append(out.Content, mcpPoolContent{Type: item.Type, Text: item.Text, MIMEType: item.MIME})
		}
		return poolResult(out)
	}
	return mcpPoolReply{Error: fmt.Sprintf("mcp pool: method %q is not served", req.Method)}
}

// openServer returns the client one request answers with. A server that had to
// be dialed again has lost every page it held, because a fresh browser numbers
// its pages from the start, so the id space forgets them before a lane can name
// a stale one.
func (p *MCPPool) openServer(ctx context.Context, s *poolServer) (MCPClient, error) {
	before := s.redialCount()
	client, err := s.open(ctx, p.dial)
	if s.redialCount() != before {
		p.pages.releaseServer(s.def.Name)
	}
	return client, err
}

// failed drops a client whose transport died, so the next request dials a new
// one. A call that failed while its connection lives keeps the connection: a
// tool's own timeout must not cost a working server.
func (p *MCPPool) failed(s *poolServer, client MCPClient) {
	if mcpClientDead(client) {
		s.forget(client)
		p.pages.releaseServer(s.def.Name)
	}
}

// server returns the enabled server a request names, or why it cannot.
func (p *MCPPool) server(name string) (*poolServer, error) {
	if name == "" {
		return nil, errors.New("mcp pool: a request needs a server name")
	}
	if s, ok := p.servers[name]; ok {
		return s, nil
	}
	if p.disabled[name] {
		return nil, fmt.Errorf("mcp pool: server %q is disabled", name)
	}
	return nil, fmt.Errorf("mcp pool: no server %q", name)
}

// closeServers closes every held client, so no child outlives the host.
func (p *MCPPool) closeServers() {
	for _, s := range p.servers {
		s.mu.Lock()
		client := s.client
		s.client = nil
		s.mu.Unlock()
		if client != nil {
			_ = client.Close()
		}
	}
}

// open returns the held client, dialing one when there is none or when the held
// one is dead. The dial is serialised, so two requests that arrive together do
// not start two processes.
func (s *poolServer) open(ctx context.Context, dial func(context.Context, MCPServer) (MCPClient, error)) (MCPClient, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != nil && mcpClientDead(s.client) {
		_ = s.client.Close()
		s.client = nil
		s.redials++
	}
	if s.client != nil {
		return s.client, nil
	}
	client, err := dial(ctx, s.def)
	if err != nil {
		// A failed dial is not remembered: the next request tries again, so a
		// server that was down for a moment is not wedged for the session.
		return nil, err
	}
	s.client = client
	s.dials++
	return client, nil
}

// forget drops one client, and only the one it was given: a request that failed
// on a client another request already replaced must not close the new one.
func (s *poolServer) forget(client MCPClient) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != client {
		return
	}
	s.client = nil
	_ = client.Close()
}

// mcpClientDead reports whether a held client's transport is gone. A stdio
// client dies with its child: the reap closes exited and the read loop records
// the reason. An HTTP client has no process and reconnects itself, so it is
// never dead here.
func mcpClientDead(client MCPClient) bool {
	s, ok := client.(*mcpStdio)
	if !ok {
		return false
	}
	select {
	case <-s.exited:
		return true
	default:
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deadErr != nil
}

// dialMCPPool picks the transport the definition names. It is the host's own
// dial: the registry dial is what the pool exists to replace.
func dialMCPPool(ctx context.Context, s MCPServer) (MCPClient, error) {
	switch s.Transport() {
	case "stdio":
		return DialMCPStdio(ctx, s)
	case "http":
		return DialMCPHTTP(ctx, s)
	}
	return nil, fmt.Errorf("mcp pool: server %q has neither a command nor a url", s.Name)
}

// mcpSessionHeld reports whether the dm session still holds its lock. A probe
// that cannot answer counts as held: a host that cannot tell must not stop a
// live session's servers.
func mcpSessionHeld(session string) bool {
	held, err := paths.SessionLockHeld(paths.StateDir(), session)
	if err != nil {
		return true
	}
	return held
}

// MCPPoolServed reports whether the socket at root/session already answers, so
// a second host refuses to replace a live one and a caller can tell whether to
// ensure a host at all.
func MCPPoolServed(root, session string) bool {
	conn, err := net.DialTimeout("unix", paths.MCPSockAt(root, session), mcpPoolProbeTimeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// MCPPoolNonceAt reads the nonce the host at root/session published, so a
// client's first request can prove it is the session's own.
func MCPPoolNonceAt(root, session string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(paths.SessionDirAt(root, session), mcpPoolNonceName))
	if err != nil {
		return "", fmt.Errorf("mcp pool: nonce: %w", err)
	}
	return strings.TrimSpace(string(raw)), nil
}

// mcpPoolNonce is 16 random bytes in hex: the run's proof that a request comes
// from the session's own user.
func mcpPoolNonce() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("mcp pool: nonce: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// poolResult encodes one result.
func poolResult(v any) mcpPoolReply {
	raw, err := json.Marshal(v)
	if err != nil {
		return mcpPoolReply{Error: "mcp pool: result: " + err.Error()}
	}
	return mcpPoolReply{Result: raw}
}

// writePoolReply writes one reply as one JSON line.
func writePoolReply(w io.Writer, reply mcpPoolReply) error {
	b, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// waitConns waits for every connection goroutine to end, and gives up after the
// grace rather than hanging the host on one straggler.
func waitConns(w *sync.WaitGroup, grace time.Duration) bool {
	done := make(chan struct{})
	go func() {
		w.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(grace):
		return false
	}
}
