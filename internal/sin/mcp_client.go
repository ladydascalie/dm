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
