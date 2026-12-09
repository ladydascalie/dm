package sin

// The MCP client seam. A connection can list the tools a server offers, call
// one of them and close. The stdio and the streamable HTTP transports both
// implement MCPClient, and nothing above them knows which one it holds.

import (
	"context"
	"encoding/json"
)

// MCPTool is one tool a server lists: its name, what it does, and the schema
// its arguments must satisfy.
type MCPTool struct {
	Name        string
	Description string
	// Schema is the tool's inputSchema as the server sent it, unparsed.
	Schema json.RawMessage
}

// MCPContent is one item of a call's result. Type is the server's own word,
// "text" or "image"; Text carries a text item and MIME an image's type.
type MCPContent struct {
	Type string
	Text string
	MIME string
}

// MCPResult is one call as the server answered it. IsError is the tool's own
// verdict: the connection worked and the tool refused the call.
type MCPResult struct {
	Content []MCPContent
	IsError bool
}

// mcpToolsPage is the wire shape of one tools/list reply. Both transports
// decode into it, so a tool fact is read in one place.
type mcpToolsPage struct {
	Tools []struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		InputSchema json.RawMessage `json:"inputSchema"`
	} `json:"tools"`
	NextCursor string `json:"nextCursor"`
}

// tools maps one page onto the client's tool type.
func (p mcpToolsPage) tools() []MCPTool {
	out := make([]MCPTool, 0, len(p.Tools))
	for _, t := range p.Tools {
		out = append(out, MCPTool{Name: t.Name, Description: t.Description, Schema: t.InputSchema})
	}
	return out
}

// mcpCallShape is the wire shape of one tools/call reply.
type mcpCallShape struct {
	Content []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		MIMEType string `json:"mimeType"`
	} `json:"content"`
	IsError bool `json:"isError"`
}

// result maps one call reply onto the client's result type.
func (r mcpCallShape) result() MCPResult {
	out := MCPResult{IsError: r.IsError}
	for _, item := range r.Content {
		out.Content = append(out.Content, MCPContent{Type: item.Type, Text: item.Text, MIME: item.MIMEType})
	}
	return out
}

// MCPClient is one connection to one server. ListTools returns every tool the
// server lists and follows paging itself. CallTool passes the arguments object
// as given. Close releases the connection and every resource it started, so a
// finished session leaves no process behind.
type MCPClient interface {
	ListTools(ctx context.Context) ([]MCPTool, error)
	CallTool(ctx context.Context, name string, args json.RawMessage) (MCPResult, error)
	Close() error
}

// MCPDialer opens one client onto one resolved server. A transport implements
// this seam, so a server's command selects stdio and its url selects HTTP.
type MCPDialer interface {
	Dial(ctx context.Context, s MCPServer) (MCPClient, error)
}
