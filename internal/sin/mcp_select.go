package sin

// sin's selection file: which servers of pi's set sin connects to, and which
// of their tools it declares. A server node names one server; each tool child
// names one tool. A server with no tool children declares every tool it lists.

import (
	"os"

	"dm/internal/kdl"
)

// readMCPSelection parses sin's mcp.kdl. A missing file is no MCP, not an
// error. Every refusal carries the path and the line, so a bad file names its
// own place.
func readMCPSelection(path string, servers []MCPServer) ([]MCPSelect, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, withPath(err, path)
	}
	selected, err := parseMCPSelection(string(b), servers)
	if err != nil {
		return nil, withPath(err, path)
	}
	return selected, nil
}

// parseMCPSelection reads the selection shape. A node sin does not know, a
// server pi does not define, a repeat and a tool with no name are all refused
// with the line they sit on.
func parseMCPSelection(src string, servers []MCPServer) ([]MCPSelect, error) {
	nodes, err := kdl.Parse(src)
	if err != nil {
		return nil, scanRefusal(err)
	}
	seen := make(map[string]bool, len(nodes))
	out := make([]MCPSelect, 0, len(nodes))
	for _, n := range nodes {
		if n.Name != "server" {
			return nil, refusal(n.Line, "unknown node %q, want server", n.Name)
		}
		name, err := selectionName(n, "server")
		if err != nil {
			return nil, err
		}
		if _, ok := findMCPServer(servers, name); !ok {
			return nil, refusal(n.Line, "server %q is not in pi's mcp.json", name)
		}
		if seen[name] {
			return nil, refusal(n.Line, "server %q is selected twice", name)
		}
		seen[name] = true
		pick, err := selectionTools(n, name)
		if err != nil {
			return nil, err
		}
		out = append(out, pick)
	}
	return out, nil
}

// selectionName reads one node's single value: the server it names.
func selectionName(n kdl.Node, what string) (string, error) {
	if len(n.Values) != 1 || n.Values[0] == "" {
		return "", refusal(n.Line, "%s wants one name", what)
	}
	return n.Values[0], nil
}

// selectionTools reads a server node's tool children. No child declares every
// tool of that server.
func selectionTools(n kdl.Node, server string) (MCPSelect, error) {
	pick := MCPSelect{Server: server}
	seen := make(map[string]bool, len(n.Children))
	for _, c := range n.Children {
		if c.Name != "tool" {
			return MCPSelect{}, refusal(c.Line, "unknown node %q in server %q, want tool", c.Name, server)
		}
		name, err := selectionName(c, "tool")
		if err != nil {
			return MCPSelect{}, err
		}
		if len(c.Children) != 0 {
			return MCPSelect{}, refusal(c.Line, "tool %q takes no block", name)
		}
		if seen[name] {
			return MCPSelect{}, refusal(c.Line, "tool %q is selected twice in server %q", name, server)
		}
		seen[name] = true
		pick.Tools = append(pick.Tools, name)
	}
	return pick, nil
}
