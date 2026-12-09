package sin

// MCP tools on sin's tool surface. A registry build connects every selected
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

// connectMCP dials every selected server and registers its tools. A server that
// fails is dropped and noted; the others still arrive, because one broken
// command must not take the tool surface with it.
func (r *registry) connectMCP(m MCPConfig) {
	// One context for every connection this build opens: closing it closes the
	// stdio children, and the explicit close below reaps them.
	r.mcpCtx, r.mcpCancel = context.WithCancel(context.Background())
	type target struct {
		server MCPServer
		pick   MCPSelect
	}
	var targets []target
	for _, pick := range m.Selected {
		s, ok := findMCPServer(m.Servers, pick.Server)
		if !ok {
			r.notes = append(r.notes, mcpNotePrefix+fmt.Sprintf("%q: not in %s", pick.Server, m.File))
			continue
		}
		if !s.Enabled {
			r.notes = append(r.notes, mcpNotePrefix+fmt.Sprintf("%q is disabled", s.Name))
			continue
		}
		targets = append(targets, target{server: s, pick: pick})
	}

	// One goroutine per server, so a slow handshake delays only its own tools.
	// The results are collected by index, so the selection's order survives.
	type result struct {
		client MCPClient
		tools  []MCPTool
		err    error
	}
	results := make([]result, len(targets))
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Add(1)
		go func(i int, t target) {
			defer wg.Done()
			// The builder's context outlives the connect, because a stdio
			// connection closes when its context does. The handshake and the
			// listing share one 10s budget, so a slow server delays only its
			// own tools.
			start := time.Now()
			server := t.server
			server.ConnectTimeout = mcpConnectTimeout
			client, err := dialMCPForTools(r.mcpCtx, server)
			if err != nil {
				results[i] = result{err: err}
				return
			}
			remaining := mcpConnectTimeout - time.Since(start)
			if remaining <= 0 {
				_ = client.Close()
				results[i] = result{err: fmt.Errorf("mcp: server %q: connect took over %s", server.Name, mcpConnectTimeout)}
				return
			}
			ctx, cancel := context.WithTimeout(r.mcpCtx, remaining)
			defer cancel()
			tools, err := client.ListTools(ctx)
			if err != nil {
				_ = client.Close()
				results[i] = result{err: err}
				return
			}
			results[i] = result{client: client, tools: tools}
		}(i, t)
	}
	wg.Wait()

	for i, t := range targets {
		res := results[i]
		if res.err != nil {
			r.notes = append(r.notes, res.err.Error())
			continue
		}
		r.mcpClients[t.server.Name] = res.client
		r.addMCPTools(t.server, t.pick, res.tools)
	}
}

// dialMCPForTools picks the transport the definition names.
func dialMCPForTools(ctx context.Context, s MCPServer) (MCPClient, error) {
	switch s.Transport() {
	case "stdio":
		return DialMCPStdio(ctx, s)
	case "http":
		return DialMCPHTTP(ctx, s)
	}
	return nil, fmt.Errorf("mcp: server %q has neither a command nor a url", s.Name)
}

// addMCPTools declares the selected tools of one server. The schema is the
// server's own, copied whole; the description carries the server's sentence
// when it has one.
func (r *registry) addMCPTools(s MCPServer, pick MCPSelect, tools []MCPTool) {
	wanted := map[string]bool{}
	for _, name := range pick.Tools {
		wanted[name] = true
	}
	seen := map[string]bool{}
	for _, t := range tools {
		if t.Name == "" {
			r.notes = append(r.notes, fmt.Sprintf("%s%q: a tool with no name", mcpNotePrefix, s.Name))
			continue
		}
		if len(pick.Tools) > 0 && !wanted[t.Name] {
			continue
		}
		seen[t.Name] = true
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
			origin: "mcp:" + s.Name,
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
	for _, name := range pick.Tools {
		if !seen[name] {
			r.notes = append(r.notes, fmt.Sprintf("%s%q: no tool named %q", mcpNotePrefix, s.Name, name))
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
// leaves no server process behind.
func (r *registry) closeMCP() {
	if r.mcpCancel != nil {
		r.mcpCancel()
	}
	for _, c := range r.mcpClients {
		_ = c.Close()
	}
	r.mcpClients = nil
}

// mcpForBuild reads the two MCP files for one registry build. A refused file is
// a note and no MCP: a typo in mcp.kdl must not stop a session from starting.
func mcpForBuild(override *MCPConfig) (*MCPConfig, string) {
	if override != nil {
		return override, ""
	}
	m, err := LoadMCP()
	if err != nil {
		return nil, "mcp: " + err.Error()
	}
	if len(m.Selected) == 0 {
		return nil, ""
	}
	return &m, ""
}
