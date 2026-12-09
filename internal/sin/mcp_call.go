package sin

// The debug door: one tool call through one server, with no model and no key.
// It exists so an operator or a lane can prove a server from a shell and trust
// the exit code.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// mcpCallConnectTimeout bounds the handshake of a debug call.
const mcpCallConnectTimeout = 10 * time.Second

// MCPCall connects one server, calls one tool and writes what it returned. The
// server must be defined and enabled, and it need not declare the tool: the
// door's point is to prove a server before declaring it. An isError answer is
// printed and then returned as an error, so a shell test can trust the exit
// code.
func MCPCall(ctx context.Context, w io.Writer, m MCPConfig, server, tool, args string) error {
	if tool == "" {
		return fmt.Errorf("mcp: server %q: no tool named", server)
	}
	s, ok := findMCPServer(m.Servers, server)
	if !ok {
		return fmt.Errorf("mcp: server %q: not in %s", server, m.File)
	}
	// Hidden is the one exposure no door reaches. The file is enough to know
	// it, so the refusal comes before anything is started.
	if s.exposureFor(tool) == ExposureHidden {
		return fmt.Errorf("mcp: server %q tool %q is hidden: no door reaches it", server, tool)
	}
	// The shape is the caller's mistake, so it is refused before the server's
	// state: a bad argument object is not a reason to start anything.
	if args == "" {
		args = "{}"
	}
	if !json.Valid([]byte(args)) {
		return fmt.Errorf("mcp: server %q: arguments are not valid JSON", server)
	}
	if !s.Enabled {
		return fmt.Errorf("mcp: server %q is disabled", server)
	}
	s.ConnectTimeout = mcpCallConnectTimeout
	client, err := dialMCPForTools(ctx, s)
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()

	res, err := client.CallTool(ctx, tool, json.RawMessage(args))
	if err != nil {
		return fmt.Errorf("mcp: server %q tool %q: %w", server, tool, err)
	}
	body := mcpContentText(res.Content)
	if body != "" {
		fmt.Fprintln(w, body)
	}
	if res.IsError {
		return fmt.Errorf("mcp: server %q tool %q: isError", server, tool)
	}
	return nil
}
