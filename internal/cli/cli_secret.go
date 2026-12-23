package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dm/internal/clidoc"
	"dm/internal/transport"
	"dm/internal/wire"
)

// The secret verbs. A fetched value never touches this process: the server
// fetches, redacts, hydrates and types, and the replies name the secret, the
// path or the endpoint, never the value.

// runSecret dispatches the secret subverbs.
func runSecret(c *cmdFlags) error {
	if len(c.args) == 0 {
		fmt.Print(clidoc.SecretSubcommands())
		return nil
	}
	switch c.args[0] {
	case "register":
		return secretRegisterVerb(c)
	case "list":
		if len(c.args) > 1 {
			return fmt.Errorf("secret list: unexpected argument %q", c.args[1])
		}
		return secretListVerb(c)
	case "revoke":
		return secretNameVerb(c, "secret-revoke")
	case "use":
		return secretUseVerb(c)
	case "hydrate":
		return secretHydrateVerb(c)
	case "type":
		return secretTypeVerb(c)
	case "sync":
		return secretSyncVerb(c)
	}
	return fmt.Errorf("secret: unknown verb %q: want register, list, revoke, use, hydrate, type or sync", c.args[0])
}

// secretName is the registry name: the first positional after the subverb.
func secretName(c *cmdFlags) string {
	return c.args[1]
}

// secretRegisterVerb registers one secret in the session's registry.
func secretRegisterVerb(c *cmdFlags) error {
	if len(c.args) < 2 {
		return fmt.Errorf("secret register needs a name")
	}
	if c.tool == "" {
		return fmt.Errorf("secret register needs --tool")
	}
	if c.tool != "op" && c.tool != "pass" {
		return fmt.Errorf("secret register: unknown tool %q: want op or pass", c.tool)
	}
	if c.ref == "" {
		return fmt.Errorf("secret register needs --ref")
	}
	if len(c.args) > 2 {
		return fmt.Errorf("secret register: unexpected argument %q", c.args[2])
	}
	name := secretName(c)
	return printRPC(c.session, wire.Msg{
		Action: "secret-register", Name: name,
		Tool: c.tool, Ref: c.ref, Upstream: c.upstream, Header: c.header,
		Env: c.envs,
	})
}

// secretListVerb prints names and references only.
func secretListVerb(c *cmdFlags) error {
	m, err := transport.RPC(c.session, wire.Msg{Action: "secret-list"})
	if err != nil {
		return err
	}
	if !m.OK {
		return fmt.Errorf("%s", m.Error)
	}
	var res struct {
		Secrets []struct {
			Name      string `json:"name"`
			Reference string `json:"reference"`
		} `json:"secrets"`
	}
	_ = json.Unmarshal(m.Res, &res)
	for _, r := range res.Secrets {
		fmt.Printf("%s\t%s\n", r.Name, r.Reference)
	}
	return nil
}

// secretNameVerb runs one action that takes only the secret name.
func secretNameVerb(c *cmdFlags, action string) error {
	if len(c.args) < 2 {
		return fmt.Errorf("secret %s needs a name", c.args[0])
	}
	if len(c.args) > 2 {
		return fmt.Errorf("secret %s: unexpected argument %q", c.args[0], c.args[2])
	}
	name := secretName(c)
	return printRPC(c.session, wire.Msg{Action: action, Name: name})
}

// secretUseVerb prints only the endpoint URL: the value never reaches stdout.
func secretUseVerb(c *cmdFlags) error {
	if len(c.args) < 2 {
		return fmt.Errorf("secret use needs a name")
	}
	if len(c.args) > 2 {
		return fmt.Errorf("secret use: unexpected argument %q", c.args[2])
	}
	name := secretName(c)
	m, err := transport.RPC(c.session, wire.Msg{Action: "secret-use", Name: name})
	if err != nil {
		return err
	}
	if !m.OK {
		return fmt.Errorf("%s", m.Error)
	}
	var res struct {
		Endpoint  string   `json:"endpoint"`
		Warning   string   `json:"warning"`
		Uncovered []string `json:"uncovered"`
	}
	_ = json.Unmarshal(m.Res, &res)
	if res.Endpoint != "" {
		fmt.Println(res.Endpoint)
	} else {
		fmt.Fprintf(os.Stderr, "dm: secret %s rides no proxy; the panes redact it and no endpoint serves it\n", name)
	}
	if len(res.Uncovered) > 0 {
		fmt.Fprintf(os.Stderr, "dm: panes %s did not take the redaction set; run dm secret use %s again\n", strings.Join(res.Uncovered, ", "), name)
	}
	if res.Warning != "" {
		fmt.Fprintln(os.Stderr, "dm: "+res.Warning)
	}
	return nil
}

// secretHydrateVerb writes the value to a file out of band.
func secretHydrateVerb(c *cmdFlags) error {
	if len(c.args) < 2 {
		return fmt.Errorf("secret hydrate needs a name")
	}
	if len(c.args) > 2 {
		return fmt.Errorf("secret hydrate: unexpected argument %q", c.args[2])
	}
	if c.to == "" {
		return fmt.Errorf("secret hydrate needs --to")
	}
	name := secretName(c)
	return printSecretRPC(c.session, wire.Msg{Action: "secret-hydrate", Name: name, Path: c.to})
}

// secretTypeVerb types the value into a pane.
func secretTypeVerb(c *cmdFlags) error {
	if len(c.args) < 2 {
		return fmt.Errorf("secret type needs a name")
	}
	if len(c.args) > 2 {
		return fmt.Errorf("secret type: unexpected argument %q", c.args[2])
	}
	if c.to == "" {
		return fmt.Errorf("secret type needs --to")
	}
	name := secretName(c)
	return printSecretRPC(c.session, wire.Msg{Action: "secret-type", Name: name, Target: c.to})
}

// secretSyncVerb applies a .dm-secrets.kdl mapping. With no --from the
// mapping is the working directory's .dm-secrets.kdl. The client sends an
// absolute mapping path, so the file paths inside it resolve against the
// mapping's own directory no matter where the server was started.
//
// The client also sends its trust verdict. A mapping under the operator's
// config directory is trusted; any other mapping is trusted only with
// --trust, which the operator types. The verdict is explicit, so the server
// never has to guess on this route. The server enforces it, so a repo-local
// mapping cannot register an upstream or read a file outside its own
// directory unless the operator said so.
func secretSyncVerb(c *cmdFlags) error {
	if len(c.args) > 1 {
		return fmt.Errorf("secret sync: unexpected argument %q", c.args[1])
	}
	path := c.from
	if path == "" {
		path = ".dm-secrets.kdl"
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("secret sync: %w", err)
	}
	trusted := c.trust || mappingTrusted(abs)
	return printSecretRPC(c.session, wire.Msg{Action: "secret-sync", Path: abs, Trust: &trusted})
}

// configDir is the operator's dm config directory: $XDG_CONFIG_HOME/dm, or
// ~/.config/dm when XDG_CONFIG_HOME is unset. Empty when the home directory
// is unknown.
func configDir() string {
	home, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "dm")
}

// mappingTrusted reports whether the mapping lives under the operator's
// config directory. Symlinks resolve on both sides: a mapping in the config
// tree that links out to a repo is not trusted, and a repo link that lands
// in the config tree is, because the text the server reads is the config
// tree's.
func mappingTrusted(path string) bool {
	dir := configDir()
	if dir == "" {
		return false
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		realDir = filepath.Clean(dir)
	}
	realPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		realPath = filepath.Clean(path)
	}
	rel, err := filepath.Rel(realDir, realPath)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func printRPC(name string, req wire.Msg) error {
	_, err := printRPCResponse(name, req)
	return err
}

// printRPCResponse runs one request and prints a successful JSON response.
func printRPCResponse(name string, req wire.Msg) (wire.Msg, error) {
	m, err := transport.RPC(name, req)
	if err != nil {
		return wire.Msg{}, err
	}
	if !m.OK {
		return wire.Msg{}, fmt.Errorf("%s", m.Error)
	}
	if len(m.Res) > 0 {
		var pretty any
		_ = json.Unmarshal(m.Res, &pretty)
		b, _ := json.MarshalIndent(pretty, "", "  ")
		fmt.Println(string(b))
	}
	return m, nil
}

// printSecretRPC runs one secret request the way printRPC does, and
// surfaces the scrub warning on stderr beside the JSON. The warning names
// the secret and its length, never the value, so both streams stay inside
// the boundary.
func printSecretRPC(name string, req wire.Msg) error {
	m, err := printRPCResponse(name, req)
	if err != nil {
		return err
	}
	var res struct {
		Warning string `json:"warning"`
	}
	_ = json.Unmarshal(m.Res, &res)
	if res.Warning != "" {
		fmt.Fprintln(os.Stderr, "dm: "+res.Warning)
	}
	return nil
}
