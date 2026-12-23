package keymap

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// nameMax is the longest command or plugin name the config accepts, in bytes.
const nameMax = 32

// checkName holds a name to letters, digits, _ and -, 1 to nameMax bytes.
// kind names the declaration in the error.
func checkName(kind, name string) error {
	if name == "" {
		return fmt.Errorf("%s name must not be empty", kind)
	}
	if len(name) > nameMax {
		return fmt.Errorf("%s name %q is longer than %d bytes", kind, name, nameMax)
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '_' || r == '-':
		default:
			return fmt.Errorf("%s name %q must match [A-Za-z0-9_-]+", kind, name)
		}
	}
	return nil
}

// checkCommandName holds a command name to the shared name rule.
func checkCommandName(name string) error { return checkName("command", name) }

// checkPluginName holds a plugin name to the shared name rule.
func checkPluginName(name string) error { return checkName("plugin", name) }

// checkExecWord refuses one argv word the pane flag cannot carry back: empty,
// a comma, which is the flag's separator, or a NUL byte.
func checkExecWord(s string) error {
	if s == "" {
		return fmt.Errorf("exec has an empty element")
	}
	if strings.ContainsRune(s, ',') {
		return fmt.Errorf("exec element %q contains a comma", s)
	}
	if strings.ContainsRune(s, '\x00') {
		return fmt.Errorf("exec element contains a NUL byte")
	}
	return nil
}

// checkPluginEnv holds one env entry to KEY=VALUE, refuses a duplicate key,
// and refuses a NUL in the name or the value.
func checkPluginEnv(seen []string, kv string) error {
	name, value, ok := strings.Cut(kv, "=")
	if !ok || name == "" {
		return fmt.Errorf("env %q must be KEY=VALUE", kv)
	}
	if strings.HasPrefix(name, "DM_") {
		return fmt.Errorf("env %q is reserved: dm sets DM_ names", name)
	}
	if strings.ContainsRune(name, '\x00') || strings.ContainsRune(value, '\x00') {
		return fmt.Errorf("env %q contains a NUL byte", name)
	}
	for _, e := range seen {
		if k, _, _ := strings.Cut(e, "="); k == name {
			return fmt.Errorf("duplicate env key %q", name)
		}
	}
	return nil
}

// checkWebAddr holds a web-addr value to a host:port the listener can take: a
// split host and port, with a numeric port. An empty value is the built-in
// default, so it stays valid. An empty host is valid too: it listens on every
// interface, which is what the operator asked for.
func checkWebAddr(v string) error {
	if v == "" {
		return nil
	}
	_, port, err := net.SplitHostPort(v)
	if err != nil {
		return errors.New("must be host:port")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 0 || n > 65535 {
		return errors.New("must be host:port with a numeric port")
	}
	return nil
}

// checkWebToken holds a web-token value to what a URL can carry and a hand can
// retype: at least eight characters of letters, digits, underscore or hyphen.
// A short token is a guessable one, and this token is the only guard a listener
// off loopback has. An empty value keeps the session file's token, so it stays
// valid.
func checkWebToken(v string) error {
	if v == "" {
		return nil
	}
	if len(v) < 8 {
		return errors.New("must be at least 8 characters")
	}
	if len(v) > 128 {
		return errors.New("must be at most 128 characters")
	}
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return errors.New("must be letters, digits, underscore or hyphen")
		}
	}
	return nil
}
