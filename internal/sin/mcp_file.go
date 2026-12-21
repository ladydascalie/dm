package sin

// sin's MCP file: one JSON document in the shape every MCP client uses, so a
// server block pasted from a client's README works unchanged. sin's own fields
// (exposure, toolExposure, timeout, description) sit beside the standard ones.
// Nothing here connects: a definition is read, resolved and handed to a
// transport.
//
// The parser is strict where the shape is shared and where it is not: an
// unknown key, a repeated key, two transports or an ill-typed value is refused
// with the line it sits on. JSON has no comments, so the reason a value looks
// the way it does lives in the spec, not in this file.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"
)

// readMCPFile parses sin's sin-mcp.json. A missing file is no MCP, not an
// error.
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

// parseMCPFile reads the document. The top level carries mcpServers and
// nothing else; every entry under it is one server, in file order.
func parseMCPFile(src string) ([]MCPServer, error) {
	d := &mcpDoc{src: []byte(src), dec: json.NewDecoder(bytes.NewReader([]byte(src)))}
	d.dec.UseNumber()

	var servers []MCPServer
	named := false
	err := d.object(func(key string) error {
		if key != "mcpServers" {
			return d.refuse("unknown key %q, want mcpServers", key)
		}
		named = true
		return d.object(func(name string) error {
			if name == "" {
				return d.refuse("a server needs a name")
			}
			s, err := d.server(name)
			if err != nil {
				return err
			}
			servers = append(servers, s)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	if !named {
		return nil, d.refuse("missing mcpServers")
	}
	if err := d.end(); err != nil {
		return nil, err
	}
	return servers, nil
}

// mcpDoc is one parse in progress: the source, for the line a refusal sits on,
// and the decoder, for where that is.
type mcpDoc struct {
	src []byte
	dec *json.Decoder
}

// server reads one mcpServers entry. Every field is a key; args, env, headers,
// oauth and toolExposure carry the collections.
func (d *mcpDoc) server(name string) (MCPServer, error) {
	s := MCPServer{Name: name, Enabled: true, Timeout: defaultMCPTimeout, Exposure: defaultExposure}
	var kind string
	err := d.object(func(key string) error {
		var err error
		switch key {
		case "type":
			kind, err = d.str("type")
		case "command":
			s.Command, err = d.str("command")
		case "args":
			s.Args, err = d.strings("args")
		case "env":
			s.Env, err = d.pairs("env")
		case "cwd":
			s.Cwd, err = d.str("cwd")
		case "url":
			s.URL, err = d.str("url")
		case "headers":
			s.Headers, err = d.pairs("header")
		case "oauth":
			s.OAuth, err = d.oauth()
		case "description":
			s.Description, err = d.str("description")
		case "enabled":
			s.Enabled, err = d.boolean("enabled")
		case "exposure":
			var v string
			if v, err = d.str("exposure"); err == nil {
				s.Exposure, err = d.exposure("exposure", v)
			}
		case "toolExposure":
			err = d.overrides(&s)
		case "timeout":
			s.Timeout, err = d.seconds()
		default:
			return d.refuse("server %q: unknown key %q", name, key)
		}
		return inServer(name, err)
	})
	if err != nil {
		return MCPServer{}, err
	}

	if s.Command == "" && s.URL == "" {
		return MCPServer{}, d.refuse("server %q has neither a command nor a url", name)
	}
	if s.Command != "" && s.URL != "" {
		return MCPServer{}, d.refuse("server %q has both a command and a url: keep one transport", name)
	}
	switch kind {
	case "":
	case "stdio":
		if s.Command == "" {
			return MCPServer{}, d.refuse("server %q is stdio and has no command", name)
		}
	case "http", "streamable-http":
		if s.URL == "" {
			return MCPServer{}, d.refuse("server %q is %s and has no url", name, kind)
		}
	case "sse":
		return MCPServer{}, d.refuse("server %q is sse, which sin does not speak: give a streamable http url", name)
	default:
		return MCPServer{}, d.refuse("server %q: type %q is not stdio or http", name, kind)
	}
	if s.OAuth != nil {
		if err := inServer(name, d.checkServerOAuth(s)); err != nil {
			return MCPServer{}, err
		}
	}
	return s, nil
}

// exposure reads one exposure name and refuses an unknown one.
func (d *mcpDoc) exposure(key, v string) (Exposure, error) {
	exposure, ok := parseExposure(v)
	if !ok {
		return "", d.refuse("%s wants %s, got %q", key, exposureNames, v)
	}
	return exposure, nil
}

// overrides reads toolExposure: one pattern per tool, in file order, so an
// exact name and a pattern keep the precedence the operator wrote.
func (d *mcpDoc) overrides(s *MCPServer) error {
	return d.object(func(pattern string) error {
		v, err := d.str("toolExposure " + pattern)
		if err != nil {
			return err
		}
		exposure, err := d.exposure("toolExposure", v)
		if err != nil {
			return err
		}
		s.Overrides = append(s.Overrides, Override{Pattern: pattern, Exposure: exposure})
		return nil
	})
}

// object reads one JSON object, refusing a key it sees twice, and hands each
// member to fn in file order. fn reads that member's value.
func (d *mcpDoc) object(fn func(key string) error) error {
	if err := d.open('{'); err != nil {
		return err
	}
	seen := make(map[string]bool, 4)
	for d.dec.More() {
		t, err := d.dec.Token()
		if err != nil {
			return d.wrap(err)
		}
		key, ok := t.(string)
		if !ok {
			return d.refuse("expected a key, got %v", t)
		}
		if seen[key] {
			return d.refuse("%q is set twice", key)
		}
		seen[key] = true
		if err := fn(key); err != nil {
			return err
		}
	}
	return d.close('}')
}

// pairs reads an object of strings, such as env or headers. A repeated key is
// the object's own refusal.
func (d *mcpDoc) pairs(what string) (map[string]string, error) {
	out := map[string]string{}
	err := d.object(func(key string) error {
		v, err := d.str(what + " " + key)
		if err != nil {
			return err
		}
		out[key] = v
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// strings reads an array of strings, such as args.
func (d *mcpDoc) strings(what string) ([]string, error) {
	if err := d.open('['); err != nil {
		return nil, err
	}
	var out []string
	for d.dec.More() {
		v, err := d.str(what)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if err := d.close(']'); err != nil {
		return nil, err
	}
	return out, nil
}

// str reads one string value.
func (d *mcpDoc) str(what string) (string, error) {
	var v string
	if err := d.dec.Decode(&v); err != nil {
		return "", d.typeRefusal(err, what, "a string")
	}
	return v, nil
}

// boolean reads one true or false.
func (d *mcpDoc) boolean(what string) (bool, error) {
	var v bool
	if err := d.dec.Decode(&v); err != nil {
		return false, d.typeRefusal(err, what, "true or false")
	}
	return v, nil
}

// number reads one number, which the decoder keeps as its written text.
func (d *mcpDoc) number(what string) (json.Number, error) {
	var v json.Number
	if err := d.dec.Decode(&v); err != nil {
		return "", d.typeRefusal(err, what, "a number")
	}
	return v, nil
}

// seconds reads a timeout in whole seconds.
func (d *mcpDoc) seconds() (time.Duration, error) {
	n, err := d.number("timeout")
	if err != nil {
		return 0, err
	}
	v, err := strconv.Atoi(n.String())
	if err != nil || v < 0 {
		return 0, d.refuse("timeout wants a whole number of seconds, got %q", n.String())
	}
	return time.Duration(v) * time.Second, nil
}

// open reads one opening delimiter.
func (d *mcpDoc) open(want json.Delim) error {
	t, err := d.dec.Token()
	if err != nil {
		return d.wrap(err)
	}
	if t != want {
		return d.refuse("expected %q, got %v", want, t)
	}
	return nil
}

// close reads one closing delimiter.
func (d *mcpDoc) close(want json.Delim) error {
	t, err := d.dec.Token()
	if err != nil {
		return d.wrap(err)
	}
	if t != want {
		return d.refuse("expected %q, got %v", want, t)
	}
	return nil
}

// end refuses anything after the document.
func (d *mcpDoc) end() error {
	t, err := d.dec.Token()
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return d.wrap(err)
	}
	return d.refuse("unexpected %v after the document", t)
}

// refuse names one problem on the line the decoder has reached.
func (d *mcpDoc) refuse(format string, args ...any) error {
	return refusal(d.line(), format, args...)
}

// typeRefusal names a wrong value type: the decoder knows the offset, so the
// refusal points at the value rather than at the end of the object.
func (d *mcpDoc) typeRefusal(err error, what, want string) error {
	var typ *json.UnmarshalTypeError
	if errors.As(err, &typ) {
		return refusal(lineAt(d.src, typ.Offset), "%s wants %s, got %s", what, want, typ.Value)
	}
	return d.wrap(err)
}

// wrap turns a decoder error into a refusal naming its line.
func (d *mcpDoc) wrap(err error) error {
	var syn *json.SyntaxError
	if errors.As(err, &syn) {
		return refusal(lineAt(d.src, syn.Offset), "invalid JSON: %v", syn)
	}
	return refusal(d.line(), "%v", err)
}

// line is the line the decoder has reached.
func (d *mcpDoc) line() int {
	return lineAt(d.src, d.dec.InputOffset())
}

// inServer puts the server's name on a refusal that came from its own object,
// so a file with several servers names the one to fix.
func inServer(name string, err error) error {
	if err == nil {
		return nil
	}
	var ce *ConfigError
	if errors.As(err, &ce) {
		e := *ce
		e.Err = fmt.Errorf("server %q: %w", name, e.Err)
		return &e
	}
	return err
}

// lineAt counts the newlines before offset. An offset past the source is the
// last line, which is where a truncated document fails.
func lineAt(src []byte, offset int64) int {
	if offset < 0 {
		offset = 0
	}
	if offset > int64(len(src)) {
		offset = int64(len(src))
	}
	return 1 + bytes.Count(src[:offset], []byte("\n"))
}
