package sin

// The allow store: the repository identity, the JSONL file and the exact match.
// Every test injects its git and uses a temp config dir, so no repository and
// no operator config is needed.

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// allowGit answers the one command the identity reads. An empty url is a
// repository with no origin; an error is a workspace with no repository.
func allowGit(url string, err error) Git {
	return func(dir string, args ...string) (string, error) {
		if err != nil {
			return "", err
		}
		if len(args) != 3 || args[0] != "config" || args[1] != "--get" || args[2] != "remote.origin.url" {
			return "", errors.New("unexpected git " + strings.Join(args, " "))
		}
		return url, nil
	}
}

// TestResolveUpstreamReadsOrigin: the identity is the origin URL git prints,
// normalized, and the fake proves the call is the one config read.
func TestResolveUpstreamReadsOrigin(t *testing.T) {
	cases := []struct {
		name string
		url  string
		want string
	}{
		{"scp", "git@github.com:b/dm.git", "github.com/b/dm"},
		{"https", "https://github.com/b/dm", "github.com/b/dm"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ResolveUpstream(allowGit(c.url, nil), t.TempDir()); got != c.want {
				t.Fatalf("ResolveUpstream(%q) = %q, want %q", c.url, got, c.want)
			}
		})
	}
}

// TestResolveUpstreamEmptyIsNoIdentity: an empty origin and a failing git are
// both no identity, which is no store.
func TestResolveUpstreamEmptyIsNoIdentity(t *testing.T) {
	if got := ResolveUpstream(allowGit("", nil), t.TempDir()); got != "" {
		t.Fatalf("an empty origin gave %q, want %q", got, "")
	}
	if got := ResolveUpstream(allowGit("", errors.New("no repository")), t.TempDir()); got != "" {
		t.Fatalf("a failing git gave %q, want %q", got, "")
	}
}

// TestNormalizeUpstreamOneValue: an scp URL, an https URL and an https URL with
// a login and a trailing slash are one repository and one identity.
func TestNormalizeUpstreamOneValue(t *testing.T) {
	want := "github.com/b/dm"
	for _, raw := range []string{
		"git@github.com:b/dm.git",
		"https://github.com/b/dm",
		"https://user@github.com/b/dm/",
		"https://github.com/b/dm.git",
	} {
		if got := NormalizeUpstream(raw); got != want {
			t.Errorf("NormalizeUpstream(%q) = %q, want %q", raw, got, want)
		}
	}
}

// TestNormalizeUpstreamKeepsPathCase: the host is case-insensitive, the path is
// not. Only the host is lowercased.
func TestNormalizeUpstreamKeepsPathCase(t *testing.T) {
	got := NormalizeUpstream("git@GitHub.COM:B/Dm.git")
	want := "github.com/B/Dm"
	if got != want {
		t.Fatalf("NormalizeUpstream = %q, want %q", got, want)
	}
}

// TestNormalizeUpstreamStripsSuffixAndSlash: a trailing slash and a trailing
// .git both go, in either order, and nothing else is touched.
func TestNormalizeUpstreamStripsSuffixAndSlash(t *testing.T) {
	cases := map[string]string{
		"https://github.com/b/dm.git/": "github.com/b/dm",
		"https://github.com/b/dm/":     "github.com/b/dm",
		"https://github.com/b/dm.git":  "github.com/b/dm",
	}
	for raw, want := range cases {
		if got := NormalizeUpstream(raw); got != want {
			t.Errorf("NormalizeUpstream(%q) = %q, want %q", raw, got, want)
		}
	}
}

// allowStoreAt loads a store for one workspace and one config dir, so every
// store test names its own.
func allowStoreAt(t *testing.T, dir, url string) *AllowStore {
	t.Helper()
	s, err := LoadAllowStore(dir, t.TempDir(), allowGit(url, nil))
	if err != nil {
		t.Fatalf("LoadAllowStore: %v", err)
	}
	return s
}

// TestLoadMissingFileIsOff: a repository with no store file loads Gate false
// and no entries, and names the path it would write.
func TestLoadMissingFileIsOff(t *testing.T) {
	dir := t.TempDir()
	s := allowStoreAt(t, dir, "git@github.com:b/dm.git")
	if s.Gate {
		t.Fatal("a missing file loaded Gate true")
	}
	if len(s.Entries) != 0 {
		t.Fatalf("a missing file loaded %d entries", len(s.Entries))
	}
	if s.Hash != "" {
		t.Fatalf("a missing file recorded hash %q", s.Hash)
	}
	if s.Repo != "github.com/b/dm" {
		t.Fatalf("Repo = %q", s.Repo)
	}
	if want := filepath.Join(dir, "sin-allow", allowStoreName("github.com/b/dm")+".jsonl"); s.Path != want {
		t.Fatalf("Path = %q, want %q", s.Path, want)
	}
}

// TestAllowStoreNameIsSixteenHexOfTheHash: the file name is the first 16 hex
// characters of the sha256 of the normalized upstream, so two repositories
// cannot share a name.
func TestAllowStoreNameIsSixteenHexOfTheHash(t *testing.T) {
	full := hashBytes([]byte("github.com/b/dm"))
	if got := allowStoreName("github.com/b/dm"); got != full[:16] {
		t.Fatalf("allowStoreName = %q, want %q", got, full[:16])
	}
	if len(allowStoreName("github.com/b/dm")) != 16 {
		t.Fatalf("the name is %d characters, want 16", len(allowStoreName("github.com/b/dm")))
	}
	if allowStoreName("github.com/b/dm") == allowStoreName("github.com/b/other") {
		t.Fatal("two repositories took one file name")
	}
}

// TestAppendThenLoadRoundTrips: one appended entry reads back as the same call,
// and the arguments land in the file as the argument value, not a quoted string.
func TestAppendThenLoadRoundTrips(t *testing.T) {
	dir, ws := t.TempDir(), t.TempDir()
	git := allowGit("git@github.com:b/dm.git", nil)
	s, err := LoadAllowStore(dir, ws, git)
	if err != nil {
		t.Fatal(err)
	}
	args := json.RawMessage(`{"command":"mise run list-something"}`)
	if err := s.Append("bash", args); err != nil {
		t.Fatalf("Append: %v", err)
	}
	back, err := LoadAllowStore(dir, ws, git)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if len(back.Entries) != 1 || back.Entries[0].Tool != "bash" {
		t.Fatalf("reload gave %+v", back.Entries)
	}
	if !back.Allows("bash", args) {
		t.Fatalf("reloaded store does not allow the call it stored: %+v", back.Entries)
	}
	b, err := os.ReadFile(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `{"tool":"bash","args":{"command":"mise run list-something"}}`) {
		t.Fatalf("file does not hold the args as a value:\n%s", b)
	}
}

// TestSetGateKeepsEntries: the toggle rewrites the file and every entry stays,
// in order, with the toggle record first.
func TestSetGateKeepsEntries(t *testing.T) {
	dir, ws := t.TempDir(), t.TempDir()
	git := allowGit("https://github.com/b/dm", nil)
	s, err := LoadAllowStore(dir, ws, git)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetGate(true); err != nil {
		t.Fatal(err)
	}
	if err := s.Append("bash", json.RawMessage(`{"command":"one"}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.Append("bash", json.RawMessage(`{"command":"two"}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetGate(false); err != nil {
		t.Fatal(err)
	}
	back, err := LoadAllowStore(dir, ws, git)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if back.Gate {
		t.Fatal("SetGate(false) loaded Gate true")
	}
	if len(back.Entries) != 2 {
		t.Fatalf("SetGate kept %d entries, want 2", len(back.Entries))
	}
	if !back.Allows("bash", json.RawMessage(`{"command":"one"}`)) ||
		!back.Allows("bash", json.RawMessage(`{"command":"two"}`)) {
		t.Fatalf("entries lost or reordered: %+v", back.Entries)
	}
	b, err := os.ReadFile(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 3 {
		t.Fatalf("file has %d lines, want 3:\n%s", len(lines), b)
	}
	if !strings.Contains(lines[0], `"gate":"off"`) || !strings.Contains(lines[0], `"repo":"github.com/b/dm"`) {
		t.Fatalf("first line is not the toggle: %s", lines[0])
	}
	if !strings.Contains(lines[1], `"one"`) || !strings.Contains(lines[2], `"two"`) {
		t.Fatalf("entry order changed:\n%s", b)
	}
}

// writeAllowFile writes a store file for one repository by hand, so a test can
// state records the writer would never produce.
func writeAllowFile(t *testing.T, dir, repo, body string) string {
	t.Helper()
	path := filepath.Join(dir, "sin-allow", allowStoreName(repo)+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestLoadRefusesRepoMismatch: the file states the repository it belongs to, and
// a file that states another one is a refusal naming the line, never a shared
// allowlist. The refused store grants nothing.
func TestLoadRefusesRepoMismatch(t *testing.T) {
	dir, ws := t.TempDir(), t.TempDir()
	repo := "github.com/b/dm"
	writeAllowFile(t, dir, repo, `{"repo":"github.com/b/other","gate":"on"}`+"\n"+`{"tool":"bash","args":{"command":"x"}}`+"\n")
	s, err := LoadAllowStore(dir, ws, allowGit("https://github.com/b/dm", nil))
	if err == nil {
		t.Fatal("a repo mismatch loaded without an error")
	}
	if !strings.Contains(err.Error(), "line 1") {
		t.Fatalf("error does not name the line: %v", err)
	}
	if s.Gate || len(s.Entries) != 0 {
		t.Fatalf("a refused store granted: %+v", s)
	}
}

// TestLoadRefusesMalformedLine: a line that is not JSON, and a line that is
// neither record shape, are each a refusal naming the line.
func TestLoadRefusesMalformedLine(t *testing.T) {
	dir, ws := t.TempDir(), t.TempDir()
	repo := "github.com/b/dm"
	git := allowGit("https://github.com/b/dm", nil)
	cases := map[string]string{
		"not json":      `{"repo":"github.com/b/dm","gate":"on"}` + "\n" + `{"tool":"bash",` + "\n",
		"neither shape": `{"repo":"github.com/b/dm","gate":"on"}` + "\n" + `{"hello":"world"}` + "\n",
		"bad gate word": `{"repo":"github.com/b/dm","gate":"maybe"}` + "\n",
		"entry above":   `{"tool":"bash","args":{"command":"x"}}` + "\n",
		"second toggle": `{"repo":"github.com/b/dm","gate":"on"}` + "\n" + `{"repo":"github.com/b/dm","gate":"off"}` + "\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			writeAllowFile(t, dir, repo, body)
			s, err := LoadAllowStore(dir, ws, git)
			if err == nil {
				t.Fatalf("loaded without an error:\n%s", body)
			}
			if !strings.Contains(err.Error(), "line ") {
				t.Fatalf("error does not name the line: %v", err)
			}
			if s.Gate || len(s.Entries) != 0 {
				t.Fatalf("a refused store granted: %+v", s)
			}
		})
	}
}

// TestStoreModes: the directory is 0700 and the file 0600, the modes the rest of
// the config uses.
func TestStoreModes(t *testing.T) {
	dir, ws := t.TempDir(), t.TempDir()
	git := allowGit("https://github.com/b/dm", nil)
	s, err := LoadAllowStore(dir, ws, git)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Append("bash", json.RawMessage(`{"command":"x"}`)); err != nil {
		t.Fatal(err)
	}
	di, err := os.Stat(filepath.Dir(s.Path))
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm() != 0o700 {
		t.Fatalf("directory mode is %v, want 0700", di.Mode().Perm())
	}
	fi, err := os.Stat(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode is %v, want 0600", fi.Mode().Perm())
	}
	// A rewrite keeps the mode too.
	if err := s.SetGate(true); err != nil {
		t.Fatal(err)
	}
	fi, err = os.Stat(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode after SetGate is %v, want 0600", fi.Mode().Perm())
	}
}

// allowStoreWith is a loaded store holding one entry for bash, so the match
// tests all read the same table.
func allowStoreWith(t *testing.T, stored string) (*AllowStore, string) {
	t.Helper()
	dir, ws := t.TempDir(), t.TempDir()
	git := allowGit("https://github.com/b/dm", nil)
	s, err := LoadAllowStore(dir, ws, git)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Append("bash", json.RawMessage(stored)); err != nil {
		t.Fatal(err)
	}
	back, err := LoadAllowStore(dir, ws, git)
	if err != nil {
		t.Fatal(err)
	}
	return back, back.Entries[0].Args
}

// TestMatchExactEquality: the stored call is allowed, and the same call written
// in another key order or with other spacing is the same call.
func TestMatchExactEquality(t *testing.T) {
	s, canon := allowStoreWith(t, `{"a":1,"b":2}`)
	if canon != `{"a":1,"b":2}` {
		t.Fatalf("stored args = %q", canon)
	}
	if !s.Allows("bash", json.RawMessage(`{"a":1,"b":2}`)) {
		t.Fatal("the stored call is not allowed")
	}
	if !s.Allows("bash", json.RawMessage(`{ "b": 2, "a": 1 }`)) {
		t.Fatal("the same call in another key order and spacing is not allowed")
	}
	if s.Allows("read", json.RawMessage(`{"a":1,"b":2}`)) {
		t.Fatal("another tool name is allowed")
	}
}

// TestMatchNormalizesNothing: one byte of difference in a value, an extra key, a
// missing key, a value of another type and a leading ./ are each a different
// call. No glob, no prefix, no folding.
func TestMatchNormalizesNothing(t *testing.T) {
	s, _ := allowStoreWith(t, `{"command":"cat a","path":"a"}`)
	cases := []struct {
		name string
		args string
	}{
		{"extra key", `{"command":"cat a","path":"a","x":1}`},
		{"missing key", `{"command":"cat a"}`},
		{"whitespace", `{"command":"cat  a","path":"a"}`},
		{"dot slash", `{"command":"cat a","path":"./a"}`},
		{"prefix", `{"command":"cat","path":"a"}`},
		{"case", `{"command":"CAT a","path":"a"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if s.Allows("bash", json.RawMessage(c.args)) {
				t.Fatalf("%s was allowed: %s", c.name, c.args)
			}
		})
	}
}

// TestMatchTrueIsNotTheStringTrue: a JSON boolean and the string that spells it
// are different values, and no value is normalized.
func TestMatchTrueIsNotTheStringTrue(t *testing.T) {
	s, _ := allowStoreWith(t, `{"flag":true}`)
	if s.Allows("bash", json.RawMessage(`{"flag":"true"}`)) {
		t.Fatal(`"true" matched true`)
	}
	s2, _ := allowStoreWith(t, `{"flag":"true"}`)
	if s2.Allows("bash", json.RawMessage(`{"flag":true}`)) {
		t.Fatal(`true matched "true"`)
	}
}

// TestMatchInvalidJSONIsNotAnAllow: an argument string that is not JSON is not a
// call the store can hold, so it is refused.
func TestMatchInvalidJSONIsNotAnAllow(t *testing.T) {
	s, _ := allowStoreWith(t, `{"command":"x"}`)
	for _, bad := range []string{``, `{`, `{"command":}`, `{"command":"x"} {"command":"x"}`} {
		if s.Allows("bash", json.RawMessage(bad)) {
			t.Fatalf("invalid args %q were allowed", bad)
		}
	}
}

// TestHashChangesWhenRewritten: the hash is the file's bytes, so a rewrite moves
// it and a read that writes nothing keeps it. Changed names the same fact.
func TestHashChangesWhenRewritten(t *testing.T) {
	dir, ws := t.TempDir(), t.TempDir()
	git := allowGit("https://github.com/b/dm", nil)
	s, err := LoadAllowStore(dir, ws, git)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetGate(true); err != nil {
		t.Fatal(err)
	}
	first, err := LoadAllowStore(dir, ws, git)
	if err != nil {
		t.Fatal(err)
	}
	again, err := LoadAllowStore(dir, ws, git)
	if err != nil {
		t.Fatal(err)
	}
	if first.Hash == "" {
		t.Fatal("a file that exists recorded no hash")
	}
	if first.Hash != again.Hash {
		t.Fatalf("an unchanged file moved the hash: %q then %q", first.Hash, again.Hash)
	}
	if first.Changed() {
		t.Fatal("Changed reports true for a file nobody wrote")
	}
	if err := first.Append("bash", json.RawMessage(`{"command":"x"}`)); err != nil {
		t.Fatal(err)
	}
	if first.Hash == again.Hash {
		t.Fatal("Append left the hash behind")
	}
	// A write the session did not make here is what the gate's recheck catches:
	// a reader that loaded the file before another writer appended sees the
	// change, and the session that made the write does not accuse itself.
	observer, err := LoadAllowStore(dir, ws, git)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Append("bash", json.RawMessage(`{"command":"y"}`)); err != nil {
		t.Fatal(err)
	}
	if !observer.Changed() {
		t.Fatal("Changed reports false after another writer appended")
	}
	third, err := LoadAllowStore(dir, ws, git)
	if err != nil {
		t.Fatal(err)
	}
	if third.Hash == observer.Hash {
		t.Fatal("rewriting the file did not move the hash")
	}
	if third.Changed() {
		t.Fatal("Changed reports true for a file the session just read")
	}
}

// TestNoUpstreamHasNoStore: a workspace with no origin has no identity, loads
// nothing and refuses to write. The gate still runs there; it just cannot
// persist.
func TestNoUpstreamHasNoStore(t *testing.T) {
	dir := t.TempDir()
	s, err := LoadAllowStore(dir, t.TempDir(), allowGit("", errors.New("no repository")))
	if err != nil {
		t.Fatalf("no upstream is not an error: %v", err)
	}
	if s.Repo != "" || s.Path != "" || s.Gate || len(s.Entries) != 0 {
		t.Fatalf("no upstream gave %+v", s)
	}
	if err := s.Append("bash", json.RawMessage(`{"command":"x"}`)); err == nil {
		t.Fatal("Append wrote a store with no repository behind it")
	}
	if err := s.SetGate(true); err == nil {
		t.Fatal("SetGate wrote a store with no repository behind it")
	}
	if s.Allows("bash", json.RawMessage(`{"command":"x"}`)) {
		t.Fatal("a store with no upstream allowed a call")
	}
}

// TestStoreThatDidNotLoadTakesNoWrite: a file with an unparseable line leaves
// the store unable to state what it holds, so a write through it refuses rather
// than dropping the records the reader could not parse. Append and SetGate both
// refuse, and the file's bytes stay as they were.
func TestStoreThatDidNotLoadTakesNoWrite(t *testing.T) {
	dir, ws := t.TempDir(), t.TempDir()
	git := allowGit("https://github.com/b/dm", nil)
	body := `{"repo":"github.com/b/dm","gate":"on"}` + "\n" +
		`{"tool":"bash","args":{"command":"one"}}` + "\n" +
		"{not json\n"
	path := writeAllowFile(t, dir, "github.com/b/dm", body)

	s, err := LoadAllowStore(dir, ws, git)
	if err == nil {
		t.Fatal("a store with an unparseable line loaded")
	}
	if s.Path != path {
		t.Fatalf("Path = %q, want %q", s.Path, path)
	}
	if err := s.Append("bash", json.RawMessage(`{"command":"two"}`)); err == nil {
		t.Fatal("Append wrote through a store that did not load")
	} else if !strings.Contains(err.Error(), "did not load") {
		t.Fatalf("Append err = %v, want the reason named", err)
	}
	if err := s.SetGate(false); err == nil {
		t.Fatal("SetGate wrote through a store that did not load")
	} else if !strings.Contains(err.Error(), "did not load") {
		t.Fatalf("SetGate err = %v, want the reason named", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != body {
		t.Fatalf("the refused writes rewrote the file:\nwant %s\ngot %s", body, after)
	}
}

// TestEscapedEntryLoadsAndMatchesTheRawCommand: a store written by the older
// encoder carries \u0026\u0026 for &&. Load re-canonicalizes on read, so that
// entry is the same grant as a call carrying the raw command, and both
// canonicalize to one string.
func TestEscapedEntryLoadsAndMatchesTheRawCommand(t *testing.T) {
	dir, ws := t.TempDir(), t.TempDir()
	repo := "github.com/b/dm"
	// The escaped form: what json.Marshal wrote before the encoder changed.
	writeAllowFile(t, dir, repo, `{"repo":"github.com/b/dm","gate":"on"}`+"\n"+
		`{"tool":"bash","args":{"command":"uname -a \u0026\u0026 echo \"---\" \u0026\u0026 date"}}`+"\n")

	s, err := LoadAllowStore(dir, ws, allowGit("https://github.com/b/dm", nil))
	if err != nil {
		t.Fatalf("an escaped store did not load: %v", err)
	}
	if len(s.Entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(s.Entries))
	}
	want := `{"command":"uname -a && echo \"---\" && date"}`
	if s.Entries[0].Args != want {
		t.Fatalf("stored args = %q, want %q", s.Entries[0].Args, want)
	}
	if !s.Allows("bash", json.RawMessage(`{"command":"uname -a && echo \"---\" && date"}`)) {
		t.Fatal("an escaped entry does not match the raw call")
	}
	// And the raw spelling of the same call canonicalizes to the same string, so
	// the match is not a second grant.
	canon, err := CanonicalArgs(json.RawMessage(`{"command":"uname -a && echo \"---\" && date"}`))
	if err != nil {
		t.Fatal(err)
	}
	if canon != s.Entries[0].Args {
		t.Fatalf("CanonicalArgs = %q, want %q", canon, s.Entries[0].Args)
	}
}

// TestCanonicalArgsKeepsAmpersandsAndStillNormalizesNothing: the encoder change
// is encoding only. && prints as &&, and the value rules are untouched.
func TestCanonicalArgsKeepsAmpersandsAndStillNormalizesNothing(t *testing.T) {
	cases := []struct {
		args string
		want string
	}{
		{`{"command":"a && b"}`, `{"command":"a && b"}`},
		{`{"command":"a < b > c"}`, `{"command":"a < b > c"}`},
		{`{"b":2,"a":1}`, `{"a":1,"b":2}`},
		{`{"path":"./a"}`, `{"path":"./a"}`},
		{`{"path":"a"}`, `{"path":"a"}`},
		{`{"flag":true}`, `{"flag":true}`},
		{`{"flag":"true"}`, `{"flag":"true"}`},
		{`{"n":1.50}`, `{"n":1.50}`},
	}
	for _, c := range cases {
		got, err := CanonicalArgs(json.RawMessage(c.args))
		if err != nil {
			t.Fatalf("CanonicalArgs(%q) = %v", c.args, err)
		}
		if got != c.want {
			t.Errorf("CanonicalArgs(%q) = %q, want %q", c.args, got, c.want)
		}
	}
	// "./a" and "a" are still two values, and a bool is still not a string.
	if a, b := mustCanon(t, `{"path":"./a"}`), mustCanon(t, `{"path":"a"}`); a == b {
		t.Fatalf("./a and a canonicalized to one value: %q", a)
	}
	if a, b := mustCanon(t, `{"flag":true}`), mustCanon(t, `{"flag":"true"}`); a == b {
		t.Fatalf("true and the string true canonicalized to one value: %q", a)
	}
}

// mustCanon is CanonicalArgs for a test that has already decided the arguments
// are valid.
func mustCanon(t *testing.T, args string) string {
	t.Helper()
	got, err := CanonicalArgs(json.RawMessage(args))
	if err != nil {
		t.Fatalf("CanonicalArgs(%q) = %v", args, err)
	}
	return got
}

// TestStoreFileCarriesNoHTMLEscape: the file records the command the way the
// operator wrote it, so a hand read of the allowlist shows && and not \u0026.
func TestStoreFileCarriesNoHTMLEscape(t *testing.T) {
	dir, ws := t.TempDir(), t.TempDir()
	git := allowGit("https://github.com/b/dm", nil)
	s, err := LoadAllowStore(dir, ws, git)
	if err != nil {
		t.Fatal(err)
	}
	args := json.RawMessage(`{"command":"uname -a && echo \"---\" && date"}`)
	if err := s.Append("bash", args); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	body := string(b)
	if !strings.Contains(body, `"command":"uname -a && echo \"---\" && date"`) {
		t.Fatalf("the file does not hold the command as written:\n%s", body)
	}
	if strings.Contains(body, `\u0026`) {
		t.Fatalf("the file still html-escapes the command:\n%s", body)
	}
	// A rewrite keeps it that way.
	if err := s.SetGate(false); err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `\u0026`) {
		t.Fatalf("the rewritten file html-escapes the command:\n%s", b)
	}
	if !strings.Contains(string(b), `"command":"uname -a && echo \"---\" && date"`) {
		t.Fatalf("the rewritten file lost the command:\n%s", b)
	}
}
