package sin

// The gate on the agent: GateOn, SetGate and AllowCount read and write one
// store keyed by the repository's origin upstream.

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

// agentGateAgent builds an agent over a temp config dir and a temp workspace,
// with the test's git. A nil git is a workspace with no repository.
func agentGateAgent(t *testing.T, dir, workspace string, git Git) *Agent {
	t.Helper()
	log, err := OpenSession(t.TempDir(), "gate")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	prompts := Prompts{System: "test system prompt"}
	cfg := Config{Workspace: workspace, Dir: dir}
	return NewAgent(cfg, log, Options{
		Prompts: &prompts,
		Env:     func(string) string { return "" },
		MCP:     testMCP(),
		Git:     git,
	})
}

// TestSetGateRefusesWithNoUpstream: a workspace with no git origin has no
// identity to key a gate by, so the toggle is refused and nothing is written.
func TestSetGateRefusesWithNoUpstream(t *testing.T) {
	dir, ws := t.TempDir(), t.TempDir()
	a := agentGateAgent(t, dir, ws, allowGit("", errors.New("no repository")))

	err := a.SetGate(true)
	if err == nil {
		t.Fatal("SetGate accepted a workspace with no origin")
	}
	if !strings.Contains(err.Error(), "no git origin upstream") {
		t.Fatalf("err = %v, want the missing origin named", err)
	}
	if a.GateOn() {
		t.Fatal("GateOn is true after a refused toggle")
	}
	if _, err := os.Stat(dir + "/sin-allow"); !os.IsNotExist(err) {
		t.Fatalf("a refused toggle created %s/sin-allow", dir)
	}
}

// TestSetGateWritesTheToggleAndLoadsBack: with a fake git the toggle lands in
// the store, LoadAllowStore reads it back, and GateOn and AllowCount answer.
func TestSetGateWritesTheToggleAndLoadsBack(t *testing.T) {
	dir, ws := t.TempDir(), t.TempDir()
	git := allowGit("git@github.com:b/dm.git", nil)
	a := agentGateAgent(t, dir, ws, git)

	if a.GateOn() {
		t.Fatal("GateOn is true before any toggle")
	}
	if a.AllowCount() != 0 {
		t.Fatalf("AllowCount = %d, want 0", a.AllowCount())
	}
	if err := a.SetGate(true); err != nil {
		t.Fatalf("SetGate(true): %v", err)
	}
	if !a.GateOn() {
		t.Fatal("GateOn is false after SetGate(true)")
	}

	back, err := LoadAllowStore(dir, ws, git)
	if err != nil {
		t.Fatalf("LoadAllowStore: %v", err)
	}
	if !back.Gate {
		t.Fatal("the toggle did not land in the store")
	}
	if back.Repo != "github.com/b/dm" {
		t.Fatalf("Repo = %q, want the normalized upstream", back.Repo)
	}
	if want := dir + "/sin-allow/" + allowStoreName("github.com/b/dm") + ".jsonl"; back.Path != want {
		t.Fatalf("Path = %q, want %q", back.Path, want)
	}

	// An entry the agent's own store appends survives the next toggle, so the
	// round trip through the file keeps every grant.
	if err := a.gate.store.Append("bash", []byte(`{"command":"ls"}`)); err != nil {
		t.Fatal(err)
	}
	if got := a.AllowCount(); got != 1 {
		t.Fatalf("AllowCount = %d, want 1", got)
	}
	if err := a.SetGate(false); err != nil {
		t.Fatalf("SetGate(false): %v", err)
	}
	if a.GateOn() {
		t.Fatal("GateOn is true after SetGate(false)")
	}
	again, err := LoadAllowStore(dir, ws, git)
	if err != nil {
		t.Fatal(err)
	}
	if again.Gate {
		t.Fatal("the off toggle did not land in the store")
	}
	if len(again.Entries) != 1 {
		t.Fatalf("entries = %+v, want the one the store held", again.Entries)
	}
}

// TestAllowCountReadsTheStore: the count is the entries the store holds at this
// moment, so an entry another writer appended shows up.
func TestAllowCountReadsTheStore(t *testing.T) {
	dir, ws := t.TempDir(), t.TempDir()
	git := allowGit("https://github.com/b/dm", nil)
	a := agentGateAgent(t, dir, ws, git)
	if err := a.SetGate(true); err != nil {
		t.Fatal(err)
	}
	if err := a.gate.store.Append("bash", []byte(`{"command":"one"}`)); err != nil {
		t.Fatal(err)
	}
	if err := a.gate.store.Append("read", []byte(`{"path":"a.txt"}`)); err != nil {
		t.Fatal(err)
	}
	if got := a.AllowCount(); got != 2 {
		t.Fatalf("AllowCount = %d, want 2", got)
	}
}

// TestSetGateWithoutAConfigDir: an agent built with no config directory has no
// store to write, so the toggle is refused rather than written nowhere.
func TestSetGateWithoutAConfigDir(t *testing.T) {
	a := agentGateAgent(t, "", t.TempDir(), allowGit("git@github.com:b/dm.git", nil))
	if a.gate != nil {
		t.Fatal("an agent with no config dir built a gate")
	}
	if err := a.SetGate(true); err == nil {
		t.Fatal("SetGate wrote a gate with no config directory")
	}
	if a.GateOn() {
		t.Fatal("GateOn is true after a refused toggle")
	}
}

// TestAgentGateIsOffByDefault: a config with no gate leaves every call ungated,
// which is what every existing test relies on.
func TestAgentGateIsOffByDefault(t *testing.T) {
	a := agentGateAgent(t, t.TempDir(), t.TempDir(), allowGit("git@github.com:b/dm.git", nil))
	if a.GateOn() {
		t.Fatal("a fresh agent has its gate on")
	}
	if a.gate == nil {
		t.Fatal("a prepared agent built no gate for its config dir")
	}
	// The gate is off, so a call the store does not hold runs with no ask. A
	// real context, because the gate off returns on the state read alone: a
	// nil one would prove nothing and hide a path that used it.
	if err := a.gate.check(context.Background(), "bash", []byte(`{"command":"ls"}`)); err != nil {
		t.Fatalf("a call ran through a gate that is off: %v", err)
	}
}

// TestGateRepoAnswersTheIdentity: GateRepo is the repository identity the
// allowlist is keyed to, normalized, which is what the view's /gate notice
// names. A workspace with no origin has none, so it answers an empty string.
func TestGateRepoAnswersTheIdentity(t *testing.T) {
	cases := []struct {
		name string
		url  string
		want string
	}{
		{"scp", "git@github.com:b/dm.git", "github.com/b/dm"},
		{"https with a login and a slash", "https://user@github.com/b/dm/", "github.com/b/dm"},
		{"host lowercased, path kept", "git@GitHub.COM:B/Dm.git", "github.com/B/Dm"},
		{"no origin", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			git := allowGit(c.url, nil)
			if c.url == "" {
				git = allowGit("", errors.New("no repository"))
			}
			a := agentGateAgent(t, t.TempDir(), t.TempDir(), git)
			if got := a.GateRepo(); got != c.want {
				t.Fatalf("GateRepo = %q, want %q", got, c.want)
			}
		})
	}
}

// TestGateRepoSatisfiesTheViewInterface: the view asserts for GateRepo on a
// gater, so *Agent has to satisfy both halves of the contract.
func TestGateRepoSatisfiesTheViewInterface(t *testing.T) {
	a := agentGateAgent(t, t.TempDir(), t.TempDir(), allowGit("git@github.com:b/dm.git", nil))
	var g interface {
		GateOn() bool
		SetGate(bool) error
		AllowCount() int
		GateRepo() string
	} = a
	if g.GateRepo() != "github.com/b/dm" {
		t.Fatalf("GateRepo = %q", g.GateRepo())
	}
}

// TestGateRemainsTheStoresRepositoryAfterAnOriginMove: GateRepo names the
// repository the grants on disk belong to, so it keeps answering the store's
// identity after the origin moved under the session. The store, not the new
// origin, is what the operator's allowlist holds.
func TestGateRemainsTheStoresRepositoryAfterAnOriginMove(t *testing.T) {
	dir, ws := t.TempDir(), t.TempDir()
	a := agentGateAgent(t, dir, ws, allowGit("git@github.com:b/dm.git", nil))
	if err := a.SetGate(true); err != nil {
		t.Fatal(err)
	}
	a.git = func(string, ...string) (string, error) { return "git@github.com:scratch/sandbox.git", nil }
	a.gate.git = a.git
	if got := a.GateRepo(); got != "github.com/b/dm" {
		t.Fatalf("GateRepo = %q, want the store's repository", got)
	}
}
