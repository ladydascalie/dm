package sin

// MCP tools on sin's tool surface. A registry build connects every enabled
// server, in parallel and under one timeout each, so the declarations exist
// before the model's first request. A server that will not start is a note; the
// session still runs.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// mcpConnectTimeout bounds one server's start, handshake and tool listing.
const mcpConnectTimeout = 10 * time.Second

// mcpNotePrefix names an MCP problem in the tool notes, so a startup line says
// which subsystem complained.
const mcpNotePrefix = "mcp: server "

// mcpToolName is the name sin declares: mcp__<server>__<tool>, with every byte
// outside [A-Za-z0-9_] replaced by _.
func mcpToolName(server, tool string) string {
	return "mcp__" + mcpIdent(server) + "__" + mcpIdent(tool)
}

// mcpIdent replaces every character the function-call name cannot carry.
func mcpIdent(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// startMCP puts the handshakes in the background. An agent calls it after
// discovery, so the frame paints and takes typing while the servers answer;
// ensureMCP is what every surface read waits on.
func (r *registry) startMCP() {
	if r.mcpDef == nil || r.mcpDone == nil {
		return
	}
	r.mcpStarted.Store(true)
	go r.ensureMCP()
}

// ensureMCP is the one gate between a caller and the MCP tools: the first one
// connects, or waits for the background connect, and the rest pass through. It
// is a no-op for a registry that connected synchronously or has no MCP.
func (r *registry) ensureMCP() {
	if r.mcpDone == nil {
		return
	}
	r.mcpOnce.Do(func() {
		r.connectMCP(*r.mcpDef)
		close(r.mcpDone)
	})
}

// connectMCP dials every enabled server and registers its tools. A server that
// fails is dropped and noted; the others still arrive, because one broken
// command must not take the tool surface with it.
func (r *registry) connectMCP(m MCPConfig) {
	var targets []MCPServer
	for _, s := range m.Servers {
		if !s.Enabled {
			r.notes = append(r.notes, mcpNotePrefix+fmt.Sprintf("%q is disabled", s.Name))
			continue
		}
		targets = append(targets, s)
	}

	// One goroutine per server, so a slow handshake delays only its own tools.
	// The results are collected by index, so the file's order survives.
	type result struct {
		client MCPClient
		tools  []MCPTool
		err    error
	}
	results := make([]result, len(targets))
	var wg sync.WaitGroup
	for i, s := range targets {
		wg.Add(1)
		go func(i int, server MCPServer) {
			defer wg.Done()
			server.ConnectTimeout = mcpConnectTimeout
			client, tools, err := r.connectServer(server)
			results[i] = result{client: client, tools: tools, err: err}
		}(i, s)
	}
	wg.Wait()

	for i, s := range targets {
		res := results[i]
		if res.err != nil {
			r.notes = append(r.notes, res.err.Error())
			// Named once in a search answer: the catalog cannot offer a
			// server that never started.
			r.mcpFailed = append(r.mcpFailed, s.Name)
			continue
		}
		r.mcpClients[s.Name] = res.client
		r.addMCPTools(s, res.tools)
	}
}

// connectServer dials one server and lists its tools under one connect budget.
// The builder's context outlives the connect, because a stdio connection closes
// when its context does. A pool connection that fails is replaced by a local
// dial under a fresh budget and noted once, because a pool that died must not
// cost the session its tools.
func (r *registry) connectServer(server MCPServer) (MCPClient, []MCPTool, error) {
	start := time.Now()
	client, err := dialMCPForTools(r.mcpCtx, server)
	if err != nil {
		return nil, nil, err
	}
	tools, err := mcpListTools(r.mcpCtx, server, client, start)
	if err == nil {
		return client, tools, nil
	}
	local, ok := r.poolFallback(r.mcpCtx, server.Name, client, err)
	if !ok {
		_ = client.Close()
		return nil, nil, err
	}
	tools, err = mcpListTools(r.mcpCtx, server, local, time.Now())
	if err != nil {
		_ = local.Close()
		return nil, nil, err
	}
	return local, tools, nil
}

// mcpListTools lists one server's tools under what is left of the connect
// budget, so a slow server delays only its own tools.
func mcpListTools(ctx context.Context, s MCPServer, client MCPClient, start time.Time) ([]MCPTool, error) {
	remaining := mcpConnectTimeout - time.Since(start)
	if remaining <= 0 {
		return nil, fmt.Errorf("mcp: server %q: connect took over %s", s.Name, mcpConnectTimeout)
	}
	ctx, cancel := context.WithTimeout(ctx, remaining)
	defer cancel()
	return client.ListTools(ctx)
}

// poolCallFallback replaces a pool connection that broke under one call with a
// local dial. A host error reply on a healthy connection is not a fallback: the
// error is the call's result, and the pool stays in use.
func (r *registry) poolCallFallback(ctx context.Context, server string, client MCPClient, cause error) (MCPClient, bool) {
	pc, ok := client.(*mcpPoolClient)
	if !ok || !pc.unusable() {
		return nil, false
	}
	// A cancelled turn has nobody left to answer, so no second server is
	// started for it.
	if ctx.Err() != nil {
		return nil, false
	}
	return r.poolFallback(ctx, server, client, cause)
}

// poolFallback is what a pool that could not serve costs: one note for the
// session, and a local connection to the same server. It reports the local
// client when the failed one was the pool's and the file still defines the
// server. The build path calls it for any failure, because a pool that will not
// list a server's tools cannot serve that server; the call path calls it only
// through poolCallFallback.
func (r *registry) poolFallback(ctx context.Context, name string, client MCPClient, cause error) (MCPClient, bool) {
	if _, ok := client.(*mcpPoolClient); !ok {
		return nil, false
	}
	_ = client.Close()
	if r.mcpDef == nil {
		return nil, false
	}
	s, ok := findMCPServer(r.mcpDef.Servers, name)
	if !ok || !s.Enabled {
		return nil, false
	}
	r.poolNote.Do(func() {
		r.notes = append(r.notes, "mcp: pool: "+cause.Error()+"; using a local dial")
	})
	local, err := dialMCPLocal(ctx, s)
	if err != nil {
		return nil, false
	}
	return local, true
}

// dialMCPForTools tries the session's pool first, and falls back to the
// transport the definition names. No pool, a refused connect or a pool that
// does not answer is the local dial's cue, never an error to show.
func dialMCPForTools(ctx context.Context, s MCPServer) (MCPClient, error) {
	client, err := openMCPPoolClient(ctx, s)
	if err != nil {
		return nil, err
	}
	if client != nil {
		return client, nil
	}
	return dialMCPLocal(ctx, s)
}

// dialMCPLocal picks the transport the definition names.
func dialMCPLocal(ctx context.Context, s MCPServer) (MCPClient, error) {
	switch s.Transport() {
	case "stdio":
		return DialMCPStdio(ctx, s)
	case "http":
		return DialMCPHTTP(ctx, s)
	}
	return nil, fmt.Errorf("mcp: server %q has neither a command nor a url", s.Name)
}

// addMCPTools registers every tool the server lists with the exposure its
// definition gives it. The schema is the server's own, copied whole; the
// description carries the server's sentence when it has one. Only a direct
// tool is declared; decls reads that from the exposure.
func (r *registry) addMCPTools(s MCPServer, tools []MCPTool) {
	for _, t := range tools {
		if t.Name == "" {
			r.notes = append(r.notes, fmt.Sprintf("%s%q: a tool with no name", mcpNotePrefix, s.Name))
			continue
		}
		var schema map[string]any
		if len(t.Schema) > 0 {
			if err := json.Unmarshal(t.Schema, &schema); err != nil {
				r.notes = append(r.notes, fmt.Sprintf("%s%q tool %q: inputSchema: %v", mcpNotePrefix, s.Name, t.Name, err))
				continue
			}
		}
		if schema == nil {
			schema = map[string]any{"type": "object"}
		}
		name := mcpToolName(s.Name, t.Name)
		r.fns[name] = toolSpec{
			origin:   "mcp:" + s.Name,
			exposure: s.exposureFor(t.Name),
			about:    t.Description,
			decl: ToolDecl{Type: "function", Function: FuncDecl{
				Name:        name,
				Description: mcpToolDescription(s, t),
				Parameters:  schema,
			}},
			run: func(ctx context.Context, args json.RawMessage) string {
				return r.callMCP(ctx, s.Name, t.Name, args)
			},
		}
	}
}

// mcpToolDescription puts the server's sentence ahead of the tool's own.
func mcpToolDescription(s MCPServer, t MCPTool) string {
	switch {
	case s.Description == "":
		return t.Description
	case t.Description == "":
		return s.Description
	}
	return s.Description + "\n\n" + t.Description
}

// callMCP runs one MCP tool and returns what the model reads. A transport
// failure is a readable error, never a panic and never silence.
func (r *registry) callMCP(ctx context.Context, server, tool string, args json.RawMessage) string {
	client := r.mcpClients[server]
	if client == nil {
		return fmt.Sprintf("error: mcp server %q is not connected", server)
	}
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	res, err := client.CallTool(ctx, tool, args)
	if err != nil {
		// A pool connection that died costs one fallback, not the session's
		// tools. A pool that answered an error keeps the call: its answer is the
		// model's tool result, and dialing a second server for a timed-out or
		// refused tool is the duplication the pool exists to remove.
		if local, ok := r.poolCallFallback(ctx, server, client, err); ok {
			r.mcpClients[server] = local
			res, err = local.CallTool(ctx, tool, args)
		}
	}
	if err != nil {
		return fmt.Sprintf("error: mcp %s %s: %v", server, tool, err)
	}
	body := mcpContentText(res.Content)
	if body == "" && !res.IsError {
		return "ok"
	}
	if res.IsError {
		return "error: " + body
	}
	return body
}

// mcpContentText joins the text items and names every other item in one line,
// so an image is never dropped without a trace.
func mcpContentText(items []MCPContent) string {
	var parts []string
	for _, item := range items {
		switch item.Type {
		case "text":
			parts = append(parts, item.Text)
		case "image":
			if item.MIME != "" {
				parts = append(parts, fmt.Sprintf("[image: %s]", item.MIME))
			} else {
				parts = append(parts, "[image]")
			}
		default:
			parts = append(parts, "["+item.Type+"]")
		}
	}
	return strings.Join(parts, "\n")
}

// closeMCP releases every connection the build opened. A finished session
// leaves no server process behind. A background connect is cancelled first and
// joined, so it cannot write the client map after the close has cleared it.
func (r *registry) closeMCP() {
	if r.mcpCancel != nil {
		r.mcpCancel()
	}
	if r.mcpStarted.Load() {
		<-r.mcpDone
	}
	for _, c := range r.mcpClients {
		_ = c.Close()
	}
	r.mcpClients = nil
}

// mcpForBuild reads the two MCP files for one registry build. A refused file is
// a note and no MCP: a typo in mcp.json must not stop a session from starting.
func mcpForBuild(override *MCPConfig) (*MCPConfig, string) {
	if override != nil {
		return override, ""
	}
	m, err := LoadMCP()
	if err != nil {
		return nil, "mcp: " + err.Error()
	}
	if len(m.Servers) == 0 {
		return nil, ""
	}
	return &m, ""
}
