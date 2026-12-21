package sin

// The MCP OAuth credential store: one 0600 JSON file, one entry per server, a
// lock that makes a refresh safe from two processes at once, and no way for an
// entry to print itself. Every test points the state directory at a temp dir,
// so no test reads or writes the operator's own credential file.

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// mcpAuthHome points the state directory at a temp dir and returns the store's
// path under it, so a test reads only the file it writes.
func mcpAuthHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	return MCPAuthPath()
}

// mcpAuthSample is an entry with every field set.
func mcpAuthSample() mcpAuthEntry {
	return mcpAuthEntry{
		ClientID:      "ci_abc",
		ClientSecret:  "cl_secret",
		RedirectURI:   "http://127.0.0.1:4321/callback",
		Issuer:        "https://access.stripe.com/mcp",
		TokenEndpoint: "https://access.stripe.com/mcp/oauth2/token",
		AccessToken:   "at_1",
		RefreshToken:  "rt_1",
		ExpiresAt:     1_800_000_000,
		Scope:         "mcp.read mcp.write",
	}
}

// TestMCPOAuthStoreRoundTrip proves an entry survives a save and a load, and
// that the file lands at 0600.
func TestMCPOAuthStoreRoundTrip(t *testing.T) {
	path := mcpAuthHome(t)
	want := mcpAuthSample()

	if err := saveMCPAuthEntry("stripe", "https://mcp.stripe.com/mcp", want); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("mode = %o, want 600", mode)
	}

	f, err := loadMCPAuth()
	if err != nil {
		t.Fatal(err)
	}
	if f.Path != path {
		t.Errorf("path = %q, want %q", f.Path, path)
	}
	got, ok := f.entry("stripe", "https://mcp.stripe.com/mcp")
	if !ok {
		t.Fatal("entry missing after the round trip")
	}
	if got != want {
		t.Errorf("entry = %+v, want %+v", got, want)
	}
	// The file is JSON of the entries, keyed by name|url, so a reader can see
	// what a server holds without the store code.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var shape map[string]mcpAuthEntry
	if err := json.Unmarshal(raw, &shape); err != nil {
		t.Fatalf("the file is not a JSON object of entries: %v", err)
	}
	if _, ok := shape["stripe|https://mcp.stripe.com/mcp"]; !ok {
		t.Errorf("keys = %v, want name|url", keysOf(shape))
	}
}

// keysOf names a map's keys, so a failure says what the file held.
func keysOf(m map[string]mcpAuthEntry) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestMCPOAuthStoreModeRepaired proves a widened file is pulled back to 0600 on
// the next load, and a save lands at 0600 again.
func TestMCPOAuthStoreModeRepaired(t *testing.T) {
	path := mcpAuthHome(t)
	if err := saveMCPAuthEntry("stripe", "https://mcp.stripe.com/mcp", mcpAuthSample()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadMCPAuth(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("mode after load = %o, want 600", mode)
	}

	// A save writes through a fresh temp file, so a widened file cannot survive
	// a write either.
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := saveMCPAuthEntry("sentry", "https://mcp.sentry.dev/mcp", mcpAuthSample()); err != nil {
		t.Fatal(err)
	}
	info, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("mode after save = %o, want 600", mode)
	}
}

// TestMCPOAuthStoreTwoNamesOneURL proves two server names for one url sign in
// separately: the store keys on the name as well as the url.
func TestMCPOAuthStoreTwoNamesOneURL(t *testing.T) {
	mcpAuthHome(t)
	work := mcpAuthSample()
	work.AccessToken = "at_work"
	personal := mcpAuthSample()
	personal.AccessToken = "at_personal"

	if err := saveMCPAuthEntry("work", "https://mcp.stripe.com/mcp", work); err != nil {
		t.Fatal(err)
	}
	if err := saveMCPAuthEntry("personal", "https://mcp.stripe.com/mcp", personal); err != nil {
		t.Fatal(err)
	}
	f, err := loadMCPAuth()
	if err != nil {
		t.Fatal(err)
	}
	gotWork, ok := f.entry("work", "https://mcp.stripe.com/mcp")
	if !ok || gotWork.AccessToken != "at_work" {
		t.Errorf("work = %+v, want its own token", gotWork)
	}
	gotPersonal, ok := f.entry("personal", "https://mcp.stripe.com/mcp")
	if !ok || gotPersonal.AccessToken != "at_personal" {
		t.Errorf("personal = %+v, want its own token", gotPersonal)
	}
	// Saving one name must not touch the other.
	if err := deleteMCPAuthEntry("work", "https://mcp.stripe.com/mcp"); err != nil {
		t.Fatal(err)
	}
	f, err = loadMCPAuth()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := f.entry("work", "https://mcp.stripe.com/mcp"); ok {
		t.Error("work survived its delete")
	}
	if _, ok := f.entry("personal", "https://mcp.stripe.com/mcp"); !ok {
		t.Error("personal went with work's delete")
	}
}

// TestMCPOAuthStoreChangedURL proves one name for a changed url starts clean:
// the old entry is not found under the new url, and the two do not collide.
func TestMCPOAuthStoreChangedURL(t *testing.T) {
	mcpAuthHome(t)
	old := mcpAuthSample()
	old.AccessToken = "at_old"
	if err := saveMCPAuthEntry("stripe", "https://mcp.stripe.com/mcp", old); err != nil {
		t.Fatal(err)
	}
	f, err := loadMCPAuth()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := f.entry("stripe", "https://mcp.stripe.com/v2"); ok {
		t.Error("a changed url found the old entry, want a clean start")
	}
	next := mcpAuthSample()
	next.AccessToken = "at_new"
	if err := saveMCPAuthEntry("stripe", "https://mcp.stripe.com/v2", next); err != nil {
		t.Fatal(err)
	}
	f, err = loadMCPAuth()
	if err != nil {
		t.Fatal(err)
	}
	gotOld, ok := f.entry("stripe", "https://mcp.stripe.com/mcp")
	if !ok || gotOld.AccessToken != "at_old" {
		t.Errorf("old entry = %+v, want it left alone", gotOld)
	}
	gotNew, ok := f.entry("stripe", "https://mcp.stripe.com/v2")
	if !ok || gotNew.AccessToken != "at_new" {
		t.Errorf("new entry = %+v, want the new token", gotNew)
	}
}

// TestMCPOAuthStoreURLNormalized proves two spellings of one url are one key:
// the host's case, the default port and the fragment do not make a new entry.
func TestMCPOAuthStoreURLNormalized(t *testing.T) {
	cases := []struct {
		name string
		a, b string
	}{
		{"host case", "https://MCP.Stripe.com/mcp", "https://mcp.stripe.com/mcp"},
		{"default https port", "https://mcp.stripe.com:443/mcp", "https://mcp.stripe.com/mcp"},
		{"default http port", "http://127.0.0.1:80/mcp", "http://127.0.0.1/mcp"},
		{"a fragment", "https://mcp.stripe.com/mcp#frag", "https://mcp.stripe.com/mcp"},
		{"scheme case", "HTTPS://mcp.stripe.com/mcp", "https://mcp.stripe.com/mcp"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if mcpAuthKey("s", tc.a) != mcpAuthKey("s", tc.b) {
				t.Errorf("%q and %q are different keys: %q vs %q",
					tc.a, tc.b, mcpAuthStoreURL(tc.a), mcpAuthStoreURL(tc.b))
			}
		})
	}
	// A non-default port and a different path stay apart.
	if mcpAuthKey("s", "https://mcp.stripe.com:8443/mcp") == mcpAuthKey("s", "https://mcp.stripe.com/mcp") {
		t.Error("a non-default port collapsed into the default key")
	}
	if mcpAuthKey("s", "https://mcp.stripe.com/mcp") == mcpAuthKey("s", "https://mcp.stripe.com/v2") {
		t.Error("two paths collapsed into one key")
	}
}

// TestMCPOAuthStoreCorruptFile proves a file that does not parse is an error
// naming the path, never a silent reset: the bytes stay on disk exactly as
// they were.
func TestMCPOAuthStoreCorruptFile(t *testing.T) {
	path := mcpAuthHome(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	damaged := `{"stripe|https://mcp.stripe.com/mcp": {"refresh_token": `
	if err := os.WriteFile(path, []byte(damaged), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := loadMCPAuth()
	if err == nil {
		t.Fatal("load = nil, want a refusal")
	}
	if !strings.Contains(err.Error(), path) {
		t.Errorf("refusal %q does not name the path", err)
	}
	if !strings.Contains(err.Error(), "does not parse") {
		t.Errorf("refusal %q does not say the file does not parse", err)
	}
	// The refusal carries no bytes of the file: the file holds tokens.
	if strings.Contains(err.Error(), "refresh_token") {
		t.Errorf("refusal carries the file's bytes: %q", err)
	}
	raw, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(raw) != damaged {
		t.Error("the damaged file was rewritten, want it left exactly as it was")
	}
	// A save must refuse rather than overwrite it: a corrupt file may still hold
	// a refresh token someone can recover by hand.
	if err := saveMCPAuthEntry("stripe", "https://mcp.stripe.com/mcp", mcpAuthSample()); err == nil {
		t.Error("save over a corrupt file = nil, want a refusal")
	}
	raw, readErr = os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(raw) != damaged {
		t.Error("a refused save rewrote the damaged file")
	}
}

// TestMCPOAuthStoreDeleteLeavesTheRest proves a delete removes one entry and
// leaves every other one, and that a delete of an absent entry is a success.
func TestMCPOAuthStoreDeleteLeavesTheRest(t *testing.T) {
	mcpAuthHome(t)
	for name, url := range map[string]string{
		"stripe": "https://mcp.stripe.com/mcp",
		"sentry": "https://mcp.sentry.dev/mcp",
		"linear": "https://mcp.linear.app/mcp",
	} {
		if err := saveMCPAuthEntry(name, url, mcpAuthSample()); err != nil {
			t.Fatal(err)
		}
	}
	if err := deleteMCPAuthEntry("sentry", "https://mcp.sentry.dev/mcp"); err != nil {
		t.Fatal(err)
	}
	f, err := loadMCPAuth()
	if err != nil {
		t.Fatal(err)
	}
	if len(f.entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(f.entries))
	}
	if _, ok := f.entry("sentry", "https://mcp.sentry.dev/mcp"); ok {
		t.Error("sentry survived its delete")
	}
	for _, keep := range [][2]string{
		{"stripe", "https://mcp.stripe.com/mcp"},
		{"linear", "https://mcp.linear.app/mcp"},
	} {
		if _, ok := f.entry(keep[0], keep[1]); !ok {
			t.Errorf("%s went with sentry's delete", keep[0])
		}
	}
	// Deleting what is not there is a success: a logout with no credential has
	// nothing to undo.
	if err := deleteMCPAuthEntry("never", "https://never.test/mcp"); err != nil {
		t.Errorf("delete of an absent entry = %v, want nil", err)
	}
}

// TestMCPOAuthStoreMissingFile proves a store that does not exist is an empty
// store, not an error, and that the first save creates the directory.
func TestMCPOAuthStoreMissingFile(t *testing.T) {
	path := mcpAuthHome(t)
	f, err := loadMCPAuth()
	if err != nil {
		t.Fatalf("load of a missing file = %v, want an empty store", err)
	}
	if len(f.entries) != 0 {
		t.Errorf("entries = %v, want none", f.entries)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("a load created the file, want it absent until a save")
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Error("a load created the state directory, want it absent until a save")
	}
	if err := saveMCPAuthEntry("stripe", "https://mcp.stripe.com/mcp", mcpAuthSample()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the first save did not create the file: %v", err)
	}
}

// TestMCPOAuthStorePendingState proves a sign-in in flight is stored beside the
// entry's client and tokens, and that clearing it leaves the rest alone.
func TestMCPOAuthStorePendingState(t *testing.T) {
	mcpAuthHome(t)
	base := mcpAuthSample()
	if err := saveMCPAuthEntry("stripe", "https://mcp.stripe.com/mcp", base); err != nil {
		t.Fatal(err)
	}
	pending := mcpAuthPending{
		CodeVerifier: "verifier_1",
		State:        "state_1",
		RedirectURI:  "http://127.0.0.1:4321/callback",
		Issuer:       "https://access.stripe.com/mcp",
	}
	if err := updateMCPAuthEntry("stripe", "https://mcp.stripe.com/mcp", func(e *mcpAuthEntry) error {
		next := pending
		e.Pending = &next
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f, err := loadMCPAuth()
	if err != nil {
		t.Fatal(err)
	}
	got, ok := f.entry("stripe", "https://mcp.stripe.com/mcp")
	if !ok {
		t.Fatal("entry missing")
	}
	if got.Pending == nil || *got.Pending != pending {
		t.Errorf("pending = %+v, want %+v", got.Pending, pending)
	}
	// The client and tokens the entry already held are untouched.
	if got.AccessToken != base.AccessToken || got.ClientID != base.ClientID {
		t.Errorf("pending write changed the entry's credential: %+v", got)
	}

	clearPending := func() error {
		return updateMCPAuthEntry("stripe", "https://mcp.stripe.com/mcp", func(e *mcpAuthEntry) error {
			e.Pending = nil
			return nil
		})
	}
	if err := clearPending(); err != nil {
		t.Fatal(err)
	}
	f, err = loadMCPAuth()
	if err != nil {
		t.Fatal(err)
	}
	got, _ = f.entry("stripe", "https://mcp.stripe.com/mcp")
	if got.Pending != nil {
		t.Errorf("pending = %+v, want it cleared", got.Pending)
	}
	if got.AccessToken != base.AccessToken {
		t.Errorf("clearing pending lost the access token: %+v", got)
	}
	// Clearing again is a success: every exit path of a login may call it.
	if err := clearPending(); err != nil {
		t.Errorf("a second clear = %v, want nil", err)
	}
	// A pending block reaches the file, so a second process can see a login in
	// flight, and it is gone from the file once cleared.
	raw, err := os.ReadFile(MCPAuthPath())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "verifier_1") {
		t.Errorf("the cleared pending state is still on disk: %s", raw)
	}
}

// TestMCPOAuthStoreRefreshOnce proves two goroutines that refresh at once call
// the refresh function once: the second finds, under the lock, the token the
// first wrote and reuses it rather than spending the same rotating refresh token
// twice. updateMCPAuthEntry is the shape the flow uses.
func TestMCPOAuthStoreRefreshOnce(t *testing.T) {
	mcpAuthHome(t)
	const name, url = "stripe", "https://mcp.stripe.com/mcp"
	base := mcpAuthSample()
	base.AccessToken = "at_stale"
	base.RefreshToken = "rt_1"
	if err := saveMCPAuthEntry(name, url, base); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	refresh := func() error {
		return updateMCPAuthEntry(name, url, func(e *mcpAuthEntry) error {
			if e.AccessToken != "at_stale" {
				// Another holder already refreshed it. Spend nothing.
				return nil
			}
			calls.Add(1)
			e.AccessToken = "at_fresh"
			e.RefreshToken = "rt_2"
			return nil
		})
	}

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = refresh()
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("goroutine %d: %v", i, err)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("refresh ran %d times, want 1", got)
	}
	f, err := loadMCPAuth()
	if err != nil {
		t.Fatal(err)
	}
	e, _ := f.entry(name, url)
	if e.AccessToken != "at_fresh" || e.RefreshToken != "rt_2" {
		t.Errorf("entry = %+v, want the refreshed token stored once", e)
	}
}

// TestMCPOAuthStoreEntryUpdateAdvances proves updateMCPAuthEntry writes the
// entry's change back: the failure it guards against is a value copy that
// silently discards a refresh.
func TestMCPOAuthStoreEntryUpdateAdvances(t *testing.T) {
	mcpAuthHome(t)
	const name, url = "stripe", "https://mcp.stripe.com/mcp"
	base := mcpAuthSample()
	base.AccessToken = "at_1"
	if err := saveMCPAuthEntry(name, url, base); err != nil {
		t.Fatal(err)
	}
	called := false
	if err := updateMCPAuthEntry(name, url, func(e *mcpAuthEntry) error {
		called = true
		e.AccessToken = "at_2"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Error("the update function never ran")
	}
	f, err := loadMCPAuth()
	if err != nil {
		t.Fatal(err)
	}
	e, _ := f.entry(name, url)
	if e.AccessToken != "at_2" {
		t.Errorf("access token = %q, want the update written back", e.AccessToken)
	}
	// A failed update stores nothing: a refused refresh must not look like one
	// that ran.
	if err := updateMCPAuthEntry(name, url, func(e *mcpAuthEntry) error {
		e.AccessToken = "at_3"
		return errors.New("refresh refused")
	}); err == nil {
		t.Fatal("a refused update = nil, want its own error")
	}
	f, err = loadMCPAuth()
	if err != nil {
		t.Fatal(err)
	}
	e, _ = f.entry(name, url)
	if e.AccessToken != "at_2" {
		t.Errorf("a refused update wrote its change: %q", e.AccessToken)
	}
}

// TestMCPOAuthStoreLockIsExclusive proves a second holder waits for the first
// and then goes on, because the lock is what guards the read-modify-write.
func TestMCPOAuthStoreLockIsExclusive(t *testing.T) {
	mcpAuthHome(t)
	var order []string
	var mu sync.Mutex
	record := func(what string) {
		mu.Lock()
		order = append(order, what)
		mu.Unlock()
	}
	snapshot := func() string {
		mu.Lock()
		defer mu.Unlock()
		return strings.Join(order, " ")
	}

	first := make(chan struct{})
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- withMCPAuthLock(func() error {
			record("first-enter")
			<-first
			record("first-exit")
			return nil
		})
	}()
	// Wait until the first holder is inside the lock before the second tries.
	for i := 0; snapshot() == ""; i++ {
		if i > 20000 {
			t.Fatal("the first holder never entered the lock")
		}
		runtime.Gosched()
	}

	about := make(chan struct{})
	secondDone := make(chan error, 1)
	go func() {
		close(about)
		secondDone <- withMCPAuthLock(func() error {
			record("second-enter")
			return nil
		})
	}()
	<-about
	// The second goroutine has been trying for a while. A lock that did not
	// serialise would have let it in by now, so the only entry is the first's.
	deadline := time.Now().Add(50 * time.Millisecond)
	for time.Now().Before(deadline) {
		if snapshot() != "first-enter" {
			t.Fatalf("the second holder entered while the first held the lock: %q", snapshot())
		}
		time.Sleep(time.Millisecond)
	}
	close(first)
	if err := <-firstDone; err != nil {
		t.Fatal(err)
	}
	if err := <-secondDone; err != nil {
		t.Fatal(err)
	}
	if got := snapshot(); got != "first-enter first-exit second-enter" {
		t.Errorf("order = %q, want the second holder to enter after the first exits", got)
	}
}

// TestMCPOAuthStoreLockBoundedWait proves the lock gives up after its bound
// instead of hanging a pane: a lock already held by this process is an error
// naming the lock file when no separate holder can be waited for.
func TestMCPOAuthStoreLockBoundedWait(t *testing.T) {
	mcpAuthHome(t)
	// The bound is a variable, so the test proves the wait it enforces without
	// sitting out the shipped five seconds.
	shipped := mcpAuthLockWait
	mcpAuthLockWait = 50 * time.Millisecond
	t.Cleanup(func() { mcpAuthLockWait = shipped })
	// A flock is held per open file description, so a second open of the same
	// lock file from this process contends exactly as another process would.
	if err := withMCPAuthLock(func() error {
		start := time.Now()
		err := withMCPAuthLock(func() error { return nil })
		if err == nil {
			t.Fatal("a second lock inside the first = nil, want a refusal")
		}
		if !strings.Contains(err.Error(), "mcp-auth.lock") {
			t.Errorf("refusal %q does not name the lock file", err)
		}
		if !strings.Contains(err.Error(), "held by another process") {
			t.Errorf("refusal %q does not say the lock is held", err)
		}
		if waited := time.Since(start); waited < mcpAuthLockWait {
			t.Errorf("waited %s, want at least the %s bound", waited, mcpAuthLockWait)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
