package sin

// sin's MCP file: one `server` node per server, its fields as child nodes. A
// refusal names the file and the line it sits on, so a bad document is a place
// to go and fix rather than a puzzle.

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"dm/internal/kdl"
)

// readMCPFile parses sin's mcp.kdl. A missing file is no MCP, not an error.
func readMCPFile(path string) ([]MCPServer, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	servers, err := parseMCPFile(string(b))
	if err != nil {
		return nil, withPath(err, path)
	}
	return servers, nil
}

// parseMCPFile reads the server nodes. An unknown node, a repeated server, a
// missing transport and a second transport are all refused.
func parseMCPFile(src string) ([]MCPServer, error) {
	nodes, err := mcpNodes(src)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(nodes))
	out := make([]MCPServer, 0, len(nodes))
	for _, n := range nodes {
		if n.Name != "server" {
			return nil, refusal(n.Line, "unknown node %q, want server", n.Name)
		}
		if len(n.Values) != 1 || n.Values[0] == "" {
			return nil, refusal(n.Line, "server wants one name")
		}
		name := n.Values[0]
		if seen[name] {
			return nil, refusal(n.Line, "server %q is defined twice", name)
		}
		seen[name] = true
		s, err := mcpServer(n, name)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

// mcpServer reads one server node. Every field is a child node; args, env,
// header and tool-exposure repeat, and every other field is set once.
func mcpServer(n kdl.Node, name string) (MCPServer, error) {
	s := MCPServer{Name: name, Enabled: true, Timeout: defaultMCPTimeout, Exposure: defaultExposure}
	seen := make(map[string]bool, len(n.Children))
	overrides := make(map[string]bool, len(n.Children))
	var commandLine, urlLine int
	for _, c := range n.Children {
		var err error
		switch c.Name {
		case "args":
			var vals []string
			if vals, err = mcpValues(c, name); err == nil {
				s.Args = append(s.Args, vals...)
			}
		case "env", "header":
			err = mcpSetPair(&s, c, name)
		case "exposure":
			var v string
			if v, err = mcpOnce(c, name, seen); err == nil {
				s.Exposure, err = mcpExposure(c, v)
			}
		case "tool-exposure":
			err = mcpAddOverride(&s, c, name, overrides)
		case "command":
			commandLine = c.Line
			s.Command, err = mcpOnce(c, name, seen)
		case "url":
			urlLine = c.Line
			s.URL, err = mcpOnce(c, name, seen)
		case "cwd":
			s.Cwd, err = mcpOnce(c, name, seen)
		case "description":
			s.Description, err = mcpOnce(c, name, seen)
		case "timeout":
			if err = mcpSingle(c, name, seen); err == nil {
				s.Timeout, err = mcpSeconds(c, name)
			}
		case "enabled":
			if err = mcpSingle(c, name, seen); err == nil {
				s.Enabled, err = mcpSwitch(c, name)
			}
		default:
			err = refusal(c.Line, "unknown node %q in server %q", c.Name, name)
		}
		if err != nil {
			return MCPServer{}, err
		}
	}
	if s.Command == "" && s.URL == "" {
		return MCPServer{}, refusal(n.Line, "server %q has neither a command nor a url", name)
	}
	if s.Command != "" && s.URL != "" {
		line := urlLine
		if commandLine > urlLine {
			line = commandLine
		}
		return MCPServer{}, refusal(line, "server %q has both a command and a url: keep one transport", name)
	}
	return s, nil
}

// mcpSetPair adds one env or header pair. A repeated key is refused, because
// one name has one value.
func mcpSetPair(s *MCPServer, c kdl.Node, server string) error {
	key, value, err := mcpPair(c, server)
	if err != nil {
		return err
	}
	values := &s.Env
	if c.Name == "header" {
		values = &s.Headers
	}
	if *values == nil {
		*values = make(map[string]string, 1)
	}
	if _, set := (*values)[key]; set {
		return refusal(c.Line, "%s %q is set twice in server %q", c.Name, key, server)
	}
	(*values)[key] = value
	return nil
}

// mcpAddOverride adds one tool-exposure child: a pattern and its exposure. A
// repeated pattern is refused, because the first one would be the only one
// that ever matched.
func mcpAddOverride(s *MCPServer, c kdl.Node, server string, seen map[string]bool) error {
	pattern, value, err := mcpPair(c, server)
	if err != nil {
		return err
	}
	if pattern == "" {
		return refusal(c.Line, "tool-exposure wants a pattern, in server %q", server)
	}
	if seen[pattern] {
		return refusal(c.Line, "tool-exposure %q is set twice in server %q", pattern, server)
	}
	seen[pattern] = true
	exposure, err := mcpExposure(c, value)
	if err != nil {
		return err
	}
	s.Overrides = append(s.Overrides, Override{Pattern: pattern, Exposure: exposure})
	return nil
}

// mcpExposure reads one exposure name and refuses an unknown one at its line.
func mcpExposure(c kdl.Node, v string) (Exposure, error) {
	exposure, ok := parseExposure(v)
	if !ok {
		return "", refusal(c.Line, "%s wants %s, got %q", c.Name, exposureNames, v)
	}
	return exposure, nil
}

// mcpOnce reads one single-valued node and records that it is set.
func mcpOnce(c kdl.Node, server string, seen map[string]bool) (string, error) {
	if err := mcpSingle(c, server, seen); err != nil {
		return "", err
	}
	return mcpValue(c, server)
}

// mcpSingle refuses a second occurrence of a node a server may carry once.
func mcpSingle(c kdl.Node, server string, seen map[string]bool) error {
	if seen[c.Name] {
		return refusal(c.Line, "%s is set twice in server %q", c.Name, server)
	}
	seen[c.Name] = true
	return nil
}

// mcpSeconds reads a timeout in whole seconds.
func mcpSeconds(c kdl.Node, server string) (time.Duration, error) {
	v, err := mcpValue(c, server)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, refusal(c.Line, "timeout wants a whole number of seconds, got %q in server %q", v, server)
	}
	return time.Duration(n) * time.Second, nil
}

// mcpSwitch reads a boolean as kdl writes it: a bare true or false.
func mcpSwitch(c kdl.Node, server string) (bool, error) {
	v, err := mcpValue(c, server)
	if err != nil {
		return false, err
	}
	switch v {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, refusal(c.Line, "enabled wants true or false, got %q in server %q", v, server)
}

// mcpValues reads a node's values: at least one, and no block.
func mcpValues(c kdl.Node, server string) ([]string, error) {
	if len(c.Children) != 0 {
		return nil, refusal(c.Line, "%s takes no block, in server %q", c.Name, server)
	}
	if len(c.Values) == 0 {
		return nil, refusal(c.Line, "%s wants a value, in server %q", c.Name, server)
	}
	return c.Values, nil
}

// mcpValue reads one node's single value.
func mcpValue(c kdl.Node, server string) (string, error) {
	vals, err := mcpValues(c, server)
	if err != nil {
		return "", err
	}
	if len(vals) != 1 {
		return "", refusal(c.Line, "%s wants one value, in server %q", c.Name, server)
	}
	return vals[0], nil
}

// mcpPair reads a node's name and value.
func mcpPair(c kdl.Node, server string) (string, string, error) {
	vals, err := mcpValues(c, server)
	if err != nil {
		return "", "", err
	}
	if len(vals) != 2 {
		return "", "", refusal(c.Line, "%s wants a name and a value, in server %q", c.Name, server)
	}
	return vals[0], vals[1], nil
}

// mcpNodes reads src into its nodes. internal/kdl's reader refuses the ';'
// node terminator, and this file accepts it: the shape is written either one
// node per line or separated by semicolons.
func mcpNodes(src string) ([]kdl.Node, error) {
	toks, err := kdl.Scan(src)
	if err != nil {
		return nil, scanRefusal(err)
	}
	p := mcpReader{toks: toks}
	return p.block(0)
}

// mcpReader is mcpNodes' place in the token list.
type mcpReader struct {
	toks []kdl.Token
	i    int
}

// block reads sibling nodes up to EOF, or up to the brace that closes the
// block opened on line open. open is zero at the top level.
func (p *mcpReader) block(open int) ([]kdl.Node, error) {
	var out []kdl.Node
	for {
		t := p.toks[p.i]
		switch {
		case t.Kind == kdl.EOF:
			if open > 0 {
				return nil, refusal(open, "unclosed block")
			}
			return out, nil
		case t.Kind == kdl.RBrace:
			if open == 0 {
				return nil, refusal(t.Line, "unexpected %q", t.Value)
			}
			p.i++
			return out, nil
		case t.Kind == kdl.Ident && t.Value == ";":
			// An empty terminator separates nothing.
			p.i++
		case t.Kind != kdl.Ident:
			return nil, refusal(t.Line, "expected a node name, got %q", t.Value)
		default:
			n, err := p.node()
			if err != nil {
				return nil, err
			}
			out = append(out, n)
		}
	}
}

// node reads the node whose name sits at p.i.
func (p *mcpReader) node() (kdl.Node, error) {
	name := p.toks[p.i]
	n := kdl.Node{Name: name.Value, Line: name.Line, Start: name.Offset, End: name.End}
	p.i++
	for {
		t := p.toks[p.i]
		if t.Kind == kdl.EOF || t.Kind == kdl.LBrace || t.Kind == kdl.RBrace || t.Bol {
			break
		}
		// A terminator sticks to a bare value, because the scanner treats
		// 5; as one word. A quoted value keeps it as its own token.
		if t.Kind == kdl.Ident && strings.HasSuffix(t.Value, ";") {
			if v := strings.TrimSuffix(t.Value, ";"); v != "" {
				n.Values = append(n.Values, v)
				n.End = t.End
			}
			p.i++
			return n, nil
		}
		n.Values = append(n.Values, t.Value)
		n.End = t.End
		p.i++
	}
	if p.toks[p.i].Kind != kdl.LBrace {
		return n, nil
	}
	open := p.toks[p.i]
	p.i++
	children, err := p.block(open.Line)
	if err != nil {
		return kdl.Node{}, err
	}
	n.Children = children
	n.End = p.toks[p.i-1].End
	if t := p.toks[p.i]; t.Kind == kdl.Ident && t.Value == ";" && !t.Bol {
		p.i++
	}
	return n, nil
}
