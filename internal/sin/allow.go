package sin

// The tool gate's store: one JSONL file per repository, keyed by the git origin
// upstream. The file holds the toggle and one line per call the operator
// allowed forever, and the match is exact. Nothing here globs, folds case or
// normalizes a value.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// allowDir is the directory under dm's config directory that holds the
// per-repository allowlists. It sits beside sin.kdl: the store is state, not
// config, and needs no git repository of its own.
const allowDir = "sin-allow"

// AllowEntry is one allowed call: the tool name, and the argument JSON in its
// canonical form, which is what the match compares.
type AllowEntry struct {
	Tool string
	Args string
}

// AllowStore is one repository's allowlist as the file states it. Path and Repo
// are empty together, which is a workspace with no origin: the gate still runs
// there, it just has nothing to persist to.
type AllowStore struct {
	Path    string
	Repo    string
	Hash    string
	Gate    bool
	Entries []AllowEntry
	// loadErr is why the file did not load, empty when it did. A store that did
	// not load holds a partial picture of the file, so a write from it would
	// drop the records it could not read.
	loadErr error
}

// ResolveUpstream reads the identity of the repository a workspace stands in:
// the origin remote URL, normalized. It is one git call, and git itself walks
// up to the nearest repository and resolves a worktree through its commondir,
// so the workspace need not be the repository root. A missing repository, a
// missing origin or a broken git is no identity and no store.
func ResolveUpstream(git Git, workspace string) string {
	if git == nil {
		git = GitCommand
	}
	// GitCommand runs git in the directory it is given, which is the -C this
	// needs and keeps the one seam the resume path already injects.
	raw, err := git(workspace, "config", "--get", "remote.origin.url")
	if err != nil {
		return ""
	}
	return NormalizeUpstream(raw)
}

// NormalizeUpstream reduces a remote URL to host plus path. The user and the
// scheme name a login and a protocol, so they go; a trailing ".git" and a
// trailing slash are spelling, so they go; the host is case-insensitive, so it
// is lowercased. The path keeps its case: a path is not case-insensitive.
// Nothing else is normalized.
func NormalizeUpstream(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	host, path := splitUpstream(s)
	if host == "" {
		return trimUpstreamPath(path)
	}
	return strings.ToLower(host) + "/" + trimUpstreamPath(path)
}

// splitUpstream cuts a remote into its host and its path. It reads the two
// shapes git takes from a host: a URL with a scheme, and the scp-like short
// form. A bare filesystem path has no host.
func splitUpstream(s string) (host, path string) {
	if i := strings.Index(s, "://"); i >= 0 {
		rest := s[i+3:]
		slash := strings.Index(rest, "/")
		if slash < 0 {
			return stripUser(rest), ""
		}
		return stripUser(rest[:slash]), rest[slash+1:]
	}
	// The scp form is [user@]host:path, and its colon comes before any slash.
	// Without that test a local path with no colon stays a path.
	colon := strings.Index(s, ":")
	if colon >= 0 && (!strings.Contains(s, "/") || colon < strings.Index(s, "/")) {
		return stripUser(s[:colon]), s[colon+1:]
	}
	return "", s
}

// stripUser drops the login a remote URL may carry: it names a person, not a
// repository.
func stripUser(host string) string {
	if i := strings.LastIndex(host, "@"); i >= 0 {
		return host[i+1:]
	}
	return host
}

// trimUpstreamPath drops the trailing ".git" and the trailing slashes, in
// either order, because both are spelling and neither is part of the name.
func trimUpstreamPath(path string) string {
	path = strings.TrimSuffix(path, "/")
	path = strings.TrimSuffix(path, ".git")
	return strings.TrimSuffix(path, "/")
}

// allowStoreName is the file name of a repository's allowlist: the first 16
// hex characters of the sha256 of the normalized upstream. A name taken from
// the whole identity cannot collide between two repositories, and the repo the
// file states refuses a collision anyway, so the name is a first cut and the
// file is the check.
func allowStoreName(repo string) string {
	sum := sha256.Sum256([]byte(repo))
	return hex.EncodeToString(sum[:])[:16]
}

// hashBytes is the file's sha256 as hex, the shape the session log's file guard
// already uses.
func hashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// allowLine is one record as the file carries it. Every field is a pointer,
// because a line that names neither shape must be refused rather than read as
// an empty one: an empty line would look like a toggle that is off, and off is
// the safe direction but not the honest one.
type allowLine struct {
	Repo *string         `json:"repo"`
	Gate *string         `json:"gate"`
	Tool *string         `json:"tool"`
	Args json.RawMessage `json:"args"`
}

// LoadAllowStore resolves the repository's store and reads it. A workspace with
// no origin returns an empty store and no error: there is nothing to read and
// nothing to persist, and that is not a fault of the session.
//
// A refusal names the line and lends nothing. The hash is still recorded, so a
// caller that reports the refusal still knows the file the session saw.
func LoadAllowStore(dir, workspace string, git Git) (*AllowStore, error) {
	s := &AllowStore{Repo: ResolveUpstream(git, workspace)}
	if s.Repo == "" {
		return s, nil
	}
	s.Path = filepath.Join(dir, allowDir, allowStoreName(s.Repo)+".jsonl")
	b, err := os.ReadFile(s.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return s, err
	}
	s.Hash = hashBytes(b)
	if err := s.read(b); err != nil {
		// A store the reader refuses grants nothing: the refused records are
		// dropped whole, so a caller that ignores the error cannot allow a call.
		// The refusal is kept on the store too, so a write through this store
		// refuses rather than dropping the records it could not read.
		s.Gate = false
		s.Entries = nil
		s.loadErr = err
		return s, err
	}
	return s, nil
}

// read parses the file's bytes into the store. The first record is the toggle,
// because a file that states no repository cannot refuse a name collision, and
// every other record is one allowed call.
func (s *AllowStore) read(b []byte) error {
	seen := false
	for i, line := range strings.Split(string(b), "\n") {
		n := i + 1
		if strings.TrimSpace(line) == "" {
			// A trailing newline is not a record, and a line tool leaves blanks
			// behind. An empty line grants nothing.
			continue
		}
		var l allowLine
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			return fmt.Errorf("%s line %d: not a JSON record: %v", s.Path, n, err)
		}
		toggle := l.Repo != nil || l.Gate != nil
		entry := l.Tool != nil && l.Args != nil
		if toggle == entry {
			return fmt.Errorf("%s line %d: neither a toggle record nor an allow entry", s.Path, n)
		}
		if toggle {
			if l.Repo == nil || l.Gate == nil {
				return fmt.Errorf("%s line %d: a toggle record needs both repo and gate", s.Path, n)
			}
			if seen {
				return fmt.Errorf("%s line %d: a second toggle record: the file carries one, at the top", s.Path, n)
			}
			if *l.Repo != s.Repo {
				return fmt.Errorf("%s line %d: the file belongs to %q, not %q", s.Path, n, *l.Repo, s.Repo)
			}
			switch *l.Gate {
			case "on":
				s.Gate = true
			case "off":
				s.Gate = false
			default:
				return fmt.Errorf("%s line %d: gate is %q, want on or off", s.Path, n, *l.Gate)
			}
			seen = true
			continue
		}
		if !seen {
			return fmt.Errorf("%s line %d: an allow entry above the toggle, so the file states no repository", s.Path, n)
		}
		if l.Repo != nil || l.Gate != nil {
			return fmt.Errorf("%s line %d: an allow entry carries tool and args only", s.Path, n)
		}
		// The stored args are canonicalized on read too, so a hand edit that
		// spaces the object out or reorders its keys is one entry, not a new one.
		canon, err := CanonicalArgs(l.Args)
		if err != nil {
			return fmt.Errorf("%s line %d: args are not valid JSON: %v", s.Path, n, err)
		}
		s.Entries = append(s.Entries, AllowEntry{Tool: *l.Tool, Args: canon})
	}
	if len(strings.TrimSpace(string(b))) > 0 && !seen {
		return fmt.Errorf("%s line 1: no toggle record, so the file states no repository", s.Path)
	}
	return nil
}

// CanonicalArgs puts the argument JSON into the one form the match compares:
// the object's keys sorted and the whitespace gone. Decoding into interface{}
// with UseNumber keeps every number exactly as written, and encoding/json sorts
// map keys and emits no spaces, so one decode and one encode does both. No
// value is touched.
//
// The encoder runs with HTML escaping off. The default turns `&`, `<` and `>`
// into \u0026, \u003c and \u003e, which is neither how a command reads nor how
// the operator wrote it, and this string is both what the match compares and
// what the question shows.
func CanonicalArgs(args json.RawMessage) (string, error) {
	v, err := decodeArgs(args)
	if err != nil {
		return "", err
	}
	return encodeNoEscape(v)
}

// decodeArgs reads argument JSON into a value, keeping every number exactly as
// written. Two values in one argument string is not an argument string.
func decodeArgs(args json.RawMessage) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("arguments carry more than one JSON value")
	}
	return v, nil
}

// encodeNoEscape renders one value as compact JSON with no HTML escaping. The
// encoder's trailing newline is trimmed, so the caller gets the value alone.
func encodeNoEscape(v any) (string, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// Allows reports whether the store holds this exact call. The tool name must be
// equal, and the canonical argument JSON must equal the stored entry byte for
// byte. Nothing is inferred: no glob, no prefix, no case folding, and an
// argument string that is not JSON is not an allow.
func (s *AllowStore) Allows(tool string, args json.RawMessage) bool {
	if s == nil {
		return false
	}
	canon, err := CanonicalArgs(args)
	if err != nil {
		return false
	}
	for _, e := range s.Entries {
		if e.Tool == tool && e.Args == canon {
			return true
		}
	}
	return false
}

// Changed reports whether the file on disk differs from the bytes this session
// last read or wrote. A store that changed under a running session is one the
// model may have written, so the caller refuses its entries at the gate and
// asks. A file that is gone counts as changed: the grants it held are no longer
// there to trust.
func (s *AllowStore) Changed() bool {
	if s == nil || s.Path == "" {
		return false
	}
	b, err := os.ReadFile(s.Path)
	if err != nil {
		return s.Hash != ""
	}
	return hashBytes(b) != s.Hash
}

// writable refuses a write to a store that has no repository behind it, or to
// one whose file did not load. The gate is keyed by the origin upstream, so a
// workspace with none cannot grant. A store that did not load holds a partial
// picture of the file, so a write from it would drop the records the reader
// could not parse: the file the operator can fix is worth more than the toggle.
func (s *AllowStore) writable() error {
	if s.Repo == "" {
		return errors.New("no git origin upstream: the gate is keyed by the repository's origin, so there is no allowlist to write")
	}
	if s.Path == "" {
		return errors.New("allow store has no path")
	}
	if s.loadErr != nil {
		return fmt.Errorf("the allow store did not load, so nothing is written to %s: %w", s.Path, s.loadErr)
	}
	return nil
}

// Append writes one allow entry as one compact line and keeps the rest of the
// file as it stands. The line carries the canonical arguments, so what a later
// load reads is what the match compares. A fresh file gets the toggle first,
// because a file that states no repository cannot refuse a name collision.
func (s *AllowStore) Append(tool string, args json.RawMessage) error {
	if err := s.writable(); err != nil {
		return err
	}
	if tool == "" {
		return errors.New("an allow entry needs a tool name")
	}
	canon, err := CanonicalArgs(args)
	if err != nil {
		return fmt.Errorf("args are not valid JSON: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		return err
	}
	// A hand edit may leave the file without its final newline, and appending
	// straight onto that line would glue two records into one unreadable one.
	// One read settles it, and the store is a few short lines.
	lead := ""
	if b, err := os.ReadFile(s.Path); err == nil && len(b) > 0 && !bytes.HasSuffix(b, []byte("\n")) {
		lead = "\n"
	}
	f, err := os.OpenFile(s.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		if cerr := f.Close(); cerr != nil {
			fmt.Fprintf(os.Stderr, "sin: allow: close after stat: %v\n", cerr)
		}
		return err
	}
	if info.Size() == 0 {
		toggle, err := recordLine(allowEntryLine{Repo: s.Repo, Gate: gateWord(s.Gate)})
		if err != nil {
			if cerr := f.Close(); cerr != nil {
				fmt.Fprintf(os.Stderr, "sin: allow: close after toggle record: %v\n", cerr)
			}
			return err
		}
		if _, err := f.WriteString(toggle); err != nil {
			if cerr := f.Close(); cerr != nil {
				fmt.Fprintf(os.Stderr, "sin: allow: close after toggle write: %v\n", cerr)
			}
			return err
		}
	}
	entry, err := recordLine(allowEntryLine{Tool: tool, Args: json.RawMessage(canon)})
	if err != nil {
		if cerr := f.Close(); cerr != nil {
			fmt.Fprintf(os.Stderr, "sin: allow: close after entry record: %v\n", cerr)
		}
		return err
	}
	if _, err := f.WriteString(lead + entry); err != nil {
		if cerr := f.Close(); cerr != nil {
			fmt.Fprintf(os.Stderr, "sin: allow: close after entry write: %v\n", cerr)
		}
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	s.Entries = append(s.Entries, AllowEntry{Tool: tool, Args: canon})
	// The recorded hash follows what this session just wrote, so the gate's
	// next recheck does not accuse the session of its own grant.
	if b, err := os.ReadFile(s.Path); err == nil {
		s.Hash = hashBytes(b)
	}
	return nil
}

// SetGate writes the toggle and keeps every entry. The file is written whole to
// a temporary file in the same directory and then renamed, so a reader never
// sees half a store. The toggle goes first and the entries keep their order.
func (s *AllowStore) SetGate(on bool) error {
	if err := s.writable(); err != nil {
		return err
	}
	dir := filepath.Dir(s.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var b strings.Builder
	toggle, err := recordLine(allowEntryLine{Repo: s.Repo, Gate: gateWord(on)})
	if err != nil {
		return err
	}
	b.WriteString(toggle)
	for _, e := range s.Entries {
		line, err := recordLine(allowEntryLine{Tool: e.Tool, Args: json.RawMessage(e.Args)})
		if err != nil {
			return err
		}
		b.WriteString(line)
	}
	next := []byte(b.String())
	tmp, err := os.CreateTemp(dir, ".sin-allow-")
	if err != nil {
		return err
	}
	name := tmp.Name()
	// CreateTemp already makes the file 0600, and a failure leaves no temp
	// behind for the next load to read.
	if _, err := tmp.Write(next); err != nil {
		if cerr := tmp.Close(); cerr != nil {
			fmt.Fprintf(os.Stderr, "sin: allow: close temp after write: %v\n", cerr)
		}
		if rerr := os.Remove(name); rerr != nil {
			fmt.Fprintf(os.Stderr, "sin: allow: remove temp after write: %v\n", rerr)
		}
		return err
	}
	if err := tmp.Close(); err != nil {
		if rerr := os.Remove(name); rerr != nil {
			fmt.Fprintf(os.Stderr, "sin: allow: remove temp after close: %v\n", rerr)
		}
		return err
	}
	if err := os.Rename(name, s.Path); err != nil {
		if rerr := os.Remove(name); rerr != nil {
			fmt.Fprintf(os.Stderr, "sin: allow: remove temp after rename: %v\n", rerr)
		}
		return err
	}
	s.Gate = on
	s.Hash = hashBytes(next)
	return nil
}

// allowEntryLine is either record as the writer spells it: a toggle when it
// names repo and gate, an allow entry when it names tool and args. One type for
// both keeps the field order and the compact form in one place.
type allowEntryLine struct {
	Repo string          `json:"repo,omitempty"`
	Gate string          `json:"gate,omitempty"`
	Tool string          `json:"tool,omitempty"`
	Args json.RawMessage `json:"args,omitempty"`
}

// recordLine renders one record as one compact JSON line, newline included.
// Args goes down as the argument value itself, never as a string holding JSON,
// and with no HTML escaping, so the file reads the way the operator wrote the
// command.
func recordLine(r allowEntryLine) (string, error) {
	line, err := encodeNoEscape(r)
	if err != nil {
		return "", err
	}
	return line + "\n", nil
}

func gateWord(on bool) string {
	if on {
		return "on"
	}
	return "off"
}
