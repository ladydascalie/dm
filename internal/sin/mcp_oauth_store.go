package sin

// sin's MCP OAuth credential store: one JSON file, one entry per server, at
// <state>/sin/mcp-auth.json beside mcp.log. It holds the tokens a sign-in
// produced and the pending state of a sign-in in flight.
//
// Every read-modify-write runs under an exclusive flock on the lock file beside
// it, so two processes cannot both spend one rotating refresh token. The writes
// go through a temp file and a rename, at mode 0600, so a crash never leaves a
// half entry and a wider mode is pulled back.
//
// An entry never prints itself. Nothing here logs a value, and an error names
// the path and the fault, never the bytes.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// mcpAuthFile is one server's stored credential: what a sign-in produced and
// what one in flight has written so far. It carries no method that prints it,
// and no field may reach a log line, an error string or the report.
type mcpAuthEntry struct {
	// ClientID and ClientSecret are the client the server granted. A
	// pre-registered client reads them from the definition; a dynamic
	// registration writes them here.
	ClientID     string `json:"client_id,omitempty"`
	ClientSecret string `json:"client_secret,omitempty"`
	// RedirectURI is the callback the client was registered with, so a changed
	// callback port knows to register again.
	RedirectURI string `json:"redirect_uri,omitempty"`
	// Issuer and TokenEndpoint are the authorization server the tokens belong
	// to: a server whose metadata moves starts a new sign-in.
	Issuer        string `json:"issuer,omitempty"`
	TokenEndpoint string `json:"token_endpoint,omitempty"`
	// AccessToken and RefreshToken are the credential itself.
	AccessToken  string `json:"access_token,omitempty"`
	RefreshToken string `json:"refresh_token,omitempty"`
	// ExpiresAt is when AccessToken expires, in Unix seconds. Zero is a token
	// with no stated lifetime.
	ExpiresAt int64 `json:"expires_at,omitempty"`
	// Scope is the scope the server granted, which may be narrower than the one
	// sin asked for.
	Scope string `json:"scope,omitempty"`
	// Pending is a sign-in in flight: the PKCE verifier, the state sin sent and
	// the redirect and issuer it expects back. It is cleared as soon as the
	// login completes or is abandoned.
	Pending *mcpAuthPending `json:"pending,omitempty"`
}

// mcpAuthPending is the state one sign-in in flight has written. Nothing in it
// is a token, but a pending verifier is as good as one to whoever holds it, so
// it prints no more than the entry does.
type mcpAuthPending struct {
	CodeVerifier string `json:"code_verifier,omitempty"`
	State        string `json:"state,omitempty"`
	RedirectURI  string `json:"redirect_uri,omitempty"`
	Issuer       string `json:"issuer,omitempty"`
}

// mcpAuthFile is the whole store as read: one entry per server key. The map is
// keyed the way the file is, so a load and a save see the same keys.
type mcpAuthFile struct {
	// Path is the file the entries came from.
	Path    string
	entries map[string]mcpAuthEntry
}

// mcpAuthKey is the store key for one server: its name and its normalized url,
// so two names for one url sign in separately and one name for a changed url
// starts clean.
func mcpAuthKey(name, serverURL string) string {
	return name + "|" + mcpAuthStoreURL(serverURL)
}

// mcpAuthStoreURL normalizes a server url the way the store keys it: the
// scheme and host in lower case, the default port dropped, and the fragment
// gone, since a fragment is not part of the resource.
func mcpAuthStoreURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Fragment = ""
	u.RawFragment = ""
	host, port := u.Hostname(), u.Port()
	switch {
	case u.Scheme == "https" && port == "443", u.Scheme == "http" && port == "80":
		u.Host = host
	}
	return u.String()
}

// MCPAuthPath is the credential store: <state>/sin/mcp-auth.json, beside
// mcp.log.
func MCPAuthPath() string {
	return filepath.Join(stateHome(), "sin", "mcp-auth.json")
}

// mcpAuthLockPath is the lock file that guards every read-modify-write of the
// store. It stays in place: a release that unlinked it would let a later holder
// lock a fresh inode while an earlier one still owns the old.
func mcpAuthLockPath() string {
	return filepath.Join(stateHome(), "sin", "mcp-auth.lock")
}

// loadMCPAuth reads the store. A missing file is an empty store, not an error.
// A file that does not parse is an error naming the path, never a silent reset:
// losing a refresh token with no message would be worse than refusing. A file
// whose mode was widened is pulled back to 0600, the way push's key file is.
func loadMCPAuth() (mcpAuthFile, error) {
	path := MCPAuthPath()
	f := mcpAuthFile{Path: path, entries: map[string]mcpAuthEntry{}}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return f, nil
		}
		return mcpAuthFile{}, fmt.Errorf("mcp auth: read %s: %w", path, err)
	}
	if err := repairMCPAuthMode(path); err != nil {
		return mcpAuthFile{}, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return f, nil
	}
	if err := json.Unmarshal(raw, &f.entries); err != nil {
		return mcpAuthFile{}, fmt.Errorf("mcp auth: %s does not parse: %w", path, err)
	}
	if f.entries == nil {
		f.entries = map[string]mcpAuthEntry{}
	}
	return f, nil
}

// repairMCPAuthMode pulls a widened mode back to 0600. A file already at 0600,
// or narrower, is left alone.
func repairMCPAuthMode(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("mcp auth: stat %s: %w", path, err)
	}
	if info.Mode().Perm()&^0o600 == 0 {
		return nil
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("mcp auth: mode on %s: %w", path, err)
	}
	return nil
}

// empty reports whether the entry holds nothing: a login that left only a
// pending state, or a registration with no tokens, is not a sign-in.
func (e mcpAuthEntry) empty() bool {
	return e.ClientID == "" && e.ClientSecret == "" && e.AccessToken == "" &&
		e.RefreshToken == "" && e.Pending == nil && e.Issuer == "" && e.TokenEndpoint == ""
}

// entry returns a copy of one server's entry and whether the store holds one.
// It is a copy: a caller that means to change the entry writes it back, and
// updateMCPAuthEntry is the door that does so under the lock.
func (f mcpAuthFile) entry(name, serverURL string) (mcpAuthEntry, bool) {
	e, ok := f.entries[mcpAuthKey(name, serverURL)]
	return e, ok
}

// updateMCPAuthEntry is the read-modify-write the store exists for: it takes
// the lock, re-reads the file, hands fn the entry as the file holds it, and
// writes the result back. A caller that means to refresh a token does its work
// inside fn, so the reload under the lock is what decides whether there is
// anything left to do: two processes that refresh at once cannot both spend one
// rotating refresh token, because the second sees what the first wrote.
func updateMCPAuthEntry(name, serverURL string, fn func(e *mcpAuthEntry) error) error {
	return withMCPAuthLock(func() error {
		f, err := loadMCPAuth()
		if err != nil {
			return err
		}
		key := mcpAuthKey(name, serverURL)
		e := f.entries[key]
		if err := fn(&e); err != nil {
			return err
		}
		f.entries[key] = e
		return writeMCPAuth(f)
	})
}

// saveMCPAuthEntry writes one server's entry and leaves every other entry as it
// was. It takes the lock, re-reads the file, replaces its own entry and writes
// the whole store through a temp file and a rename at 0600.
func saveMCPAuthEntry(name, url string, e mcpAuthEntry) error {
	return withMCPAuthLock(func() error {
		f, err := loadMCPAuth()
		if err != nil {
			return err
		}
		f.entries[mcpAuthKey(name, url)] = e
		return writeMCPAuth(f)
	})
}

// deleteMCPAuthEntry removes one server's entry and leaves the rest. Deleting
// one that is not there reports nothing: a logout that finds no credential has
// nothing to undo.
func deleteMCPAuthEntry(name, url string) error {
	return withMCPAuthLock(func() error {
		f, err := loadMCPAuth()
		if err != nil {
			return err
		}
		key := mcpAuthKey(name, url)
		if _, ok := f.entries[key]; !ok {
			return nil
		}
		delete(f.entries, key)
		return writeMCPAuth(f)
	})
}

// writeMCPAuth writes the whole store through a temp file in the same
// directory and a rename, at mode 0600. A crash leaves either the old file or
// the new one, never half an entry.
func writeMCPAuth(f mcpAuthFile) error {
	dir := filepath.Dir(f.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("mcp auth: create %s: %w", dir, err)
	}
	raw, err := json.MarshalIndent(f.entries, "", "  ")
	if err != nil {
		return fmt.Errorf("mcp auth: encode: %w", err)
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(dir, ".mcp-auth-")
	if err != nil {
		return fmt.Errorf("mcp auth: temp file in %s: %w", dir, err)
	}
	name := tmp.Name()
	// The temp file goes on every path: after a successful rename it is already
	// gone, and on a failure it must not be left for the next load to read.
	defer func() { _ = os.Remove(name) }()
	// CreateTemp makes the file 0600 already; the chmod states it, so a later
	// umask change cannot widen what a credential file lands with.
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("mcp auth: mode on %s: %w", name, err)
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("mcp auth: write %s: %w", name, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("mcp auth: sync %s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("mcp auth: close %s: %w", name, err)
	}
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("mcp auth: open %s: %w", dir, err)
	}
	defer func() { _ = d.Close() }()
	if err := os.Rename(name, f.Path); err != nil {
		return fmt.Errorf("mcp auth: rename %s: %w", name, err)
	}
	// The rename itself has to reach the disk, or a power loss can leave the
	// old file, or none, where a refresh token was.
	if err := d.Sync(); err != nil {
		return fmt.Errorf("mcp auth: sync directory %s: %w", dir, err)
	}
	return nil
}

// withMCPAuthLock runs fn holding the store's exclusive lock. The caller holds
// it across the whole read-modify-write, so the reload inside the lock sees
// every entry the previous holder wrote, and two processes cannot both spend
// one rotating refresh token.
func withMCPAuthLock(fn func() error) error {
	lock, err := lockMCPAuth()
	if err != nil {
		return err
	}
	defer lock.release()
	return fn()
}

// FindMCPServer returns one named server and whether sin's file defines it, so a
// door outside this package can name one.
func FindMCPServer(cfg MCPConfig, name string) (MCPServer, bool) {
	return findMCPServer(cfg.Servers, name)
}

// MCPOAuthSignedIn reports whether the store holds a stored sign-in for one
// server. It says nothing about whether the token is still good: a logout
// removes what is there, valid or not.
func MCPOAuthSignedIn(s MCPServer) bool { return !mcpAuthSignedOut(s) }

// mcpAuthEntryFor returns one server's stored entry and whether the store holds
// one. A store that does not parse is no answer: a report prints the signed-out
// row rather than refusing the listing over a damaged credential file.
func mcpAuthEntryFor(s MCPServer) (mcpAuthEntry, bool) {
	if s.URL == "" {
		return mcpAuthEntry{}, false
	}
	f, err := loadMCPAuth()
	if err != nil {
		return mcpAuthEntry{}, false
	}
	return f.entry(s.Name, s.URL)
}

// mcpAuthSignedOut reports whether the store holds no sign-in for one server.
func mcpAuthSignedOut(s MCPServer) bool {
	e, ok := mcpAuthEntryFor(s)
	return !ok || e.AccessToken == "" && e.RefreshToken == ""
}
