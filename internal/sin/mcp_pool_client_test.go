package sin

// The pool client is tested through the registry, because that is the seam it
// serves: a build inside a dm session asks the session's pool, and a build with
// no pool starts exactly one server of its own. Every test reads the helper's
// pid, so the process count is measured and TestMain still fails the run over a
// survivor.

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dm/internal/paths"
)

// poolClientLocalPID names the pid file the registry's own definition would
// leave behind, so a local dial is counted even when the pool served the tools.
func poolClientLocalPID(t *testing.T) (MCPServer, string) {
	t.Helper()
	pidFile := filepath.Join(t.TempDir(), "local.pid")
	s := mcpHelperServer(t, "toolsurface")
	s.Timeout = 5 * time.Second
	s.Env["SIN_MCP_HELPER_PID"] = pidFile
	return s, pidFile
}

// poolClientIsPool reports whether a build reached a server through the pool.
func poolClientIsPool(t *testing.T, r *registry, server string) bool {
	t.Helper()
	client := r.mcpClients[server]
	if client == nil {
		t.Fatalf("the build has no client for %q", server)
	}
	_, ok := client.(*mcpPoolClient)
	return ok
}

// poolClientNotes counts the pool's notes in a build's list.
func poolClientNotes(notes []string) []string {
	var out []string
	for _, n := range notes {
		if strings.Contains(n, "mcp: pool:") {
			out = append(out, n)
		}
	}
	return out
}

// noPoolSocket proves a session has no host: the session directory exists and
// the socket does not.
func noPoolSocket(t *testing.T, root, session string) {
	t.Helper()
	if err := os.MkdirAll(paths.SessionDirAt(root, session), 0o700); err != nil {
		t.Fatalf("session dir: %v", err)
	}
	if _, err := os.Stat(paths.MCPSockAt(root, session)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the test session is served after all: %v", err)
	}
}

// TestMCPPoolTwoBuildsDialThePool is the unit's claim: two registry builds reach
// one pooled process, and neither starts a server of its own.
func TestMCPPoolTwoBuildsDialThePool(t *testing.T) {
	session := "dialer-share"
	servers, pids := mcpPoolServers(t, map[string]string{"fake": "toolsurface"})
	startMCPPool(t, session, servers)
	t.Setenv("DM_SESSION", session)

	def, localPID := poolClientLocalPID(t)

	first, notes := mcpToolsRegistry(t, []MCPServer{def})
	if len(notes) != 0 {
		t.Fatalf("first build notes = %v, want none", notes)
	}
	if !poolClientIsPool(t, first, "fake") {
		t.Fatalf("the first build did not reach the pool: %T", first.mcpClients["fake"])
	}
	if _, err := os.Stat(localPID); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the first build started a local server: %v", err)
	}
	pooled := readMCPHelperPID(t, pids["fake"])

	second, notes := mcpToolsRegistry(t, []MCPServer{def})
	if len(notes) != 0 {
		t.Fatalf("second build notes = %v, want none", notes)
	}
	if !poolClientIsPool(t, second, "fake") {
		t.Fatalf("the second build did not reach the pool: %T", second.mcpClients["fake"])
	}
	if _, err := os.Stat(localPID); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the second build started a local server: %v", err)
	}
	if now := readMCPHelperPID(t, pids["fake"]); now != pooled {
		t.Errorf("pooled server pid %d became %d: the second build started another", pooled, now)
	}

	// Both builds call the one pooled process.
	ctx := context.Background()
	if got := first.run(ctx, "mcp__fake__read_thing", `{"id":"1"}`); got != "read 1" {
		t.Errorf("first build call = %q, want read 1", got)
	}
	if got := second.run(ctx, "mcp__fake__read_thing", `{"id":"2"}`); got != "read 2" {
		t.Errorf("second build call = %q, want read 2", got)
	}
}

// TestMCPDialLocalWhenNoPool proves the fallback is the old path: a session with
// no socket starts exactly one server per build.
func TestMCPDialLocalWhenNoPool(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("DM_SESSION", "dialer-none")
	noPoolSocket(t, root, "dialer-none")

	def, localPID := poolClientLocalPID(t)
	r, notes := mcpToolsRegistry(t, []MCPServer{def})
	if len(notes) != 0 {
		t.Fatalf("notes = %v, want none: a missing pool is not a complaint", notes)
	}
	if poolClientIsPool(t, r, "fake") {
		t.Fatal("the build used a pool that is not served")
	}
	pid := readMCPHelperPID(t, localPID)
	if got := r.run(context.Background(), "mcp__fake__read_thing", `{"id":"7"}`); got != "read 7" {
		t.Errorf("call = %q, want read 7", got)
	}
	// The local dial is one process, held for the build: a second dial would
	// have written a new pid.
	if now := readMCPHelperPID(t, localPID); now != pid {
		t.Errorf("local server pid %d became %d", pid, now)
	}
}

// TestMCPDialHungPoolFallsBack proves a pool that answers nothing is bounded by
// the server's timeout and costs one fallback, so a wedged host delays only its
// own tools.
func TestMCPDialHungPoolFallsBack(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	session := "dialer-hung"
	t.Setenv("DM_SESSION", session)
	dir := paths.SessionDirAt(root, session)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("session dir: %v", err)
	}
	// A socket that accepts and never answers, which is a wedged host.
	ln, err := net.Listen("unix", paths.MCPSockAt(root, session))
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	hold := make(chan struct{})
	held := make(chan net.Conn, 1)
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		held <- conn
		<-hold
		_ = conn.Close()
	}()
	t.Cleanup(func() {
		close(hold)
		_ = ln.Close()
	})
	if err := os.WriteFile(filepath.Join(dir, "mcp.nonce"), []byte("0123456789abcdef"), 0o600); err != nil {
		t.Fatalf("nonce: %v", err)
	}

	def, localPID := poolClientLocalPID(t)
	def.Timeout = 200 * time.Millisecond
	start := time.Now()
	r, notes := mcpToolsRegistry(t, []MCPServer{def})
	took := time.Since(start)
	if took > 5*time.Second {
		t.Errorf("the build took %s, want the server's 200ms timeout", took)
	}
	if len(poolClientNotes(notes)) != 1 {
		t.Fatalf("pool notes = %v, want one", notes)
	}
	if poolClientIsPool(t, r, "fake") {
		t.Fatal("the wedged pool kept the build")
	}
	readMCPHelperPID(t, localPID)
	select {
	case conn := <-held:
		_ = conn.Close()
	default:
	}
	if _, ok := r.fns["mcp__fake__read_thing"]; !ok {
		t.Fatalf("the fallback declared no tools; have %v", r.names())
	}
}

// TestMCPPoolRefusalFallsBack proves a pool that answers and cannot serve the
// server is a fallback and exactly one note, however many servers it refused.
func TestMCPPoolRefusalFallsBack(t *testing.T) {
	session := "dialer-refusal"
	// The pool serves a different server than the builds below ask for.
	servers, _ := mcpPoolServers(t, map[string]string{"other": "toolsurface"})
	startMCPPool(t, session, servers)
	t.Setenv("DM_SESSION", session)

	// Two servers are refused, so one note over two refusals is the once rule.
	first, firstPID := poolClientLocalPID(t)
	second, secondPID := poolClientLocalPID(t)
	second.Name = "fake2"
	r, notes := mcpToolsRegistry(t, []MCPServer{first, second})

	poolNotes := poolClientNotes(notes)
	if len(poolNotes) != 1 {
		t.Fatalf("pool notes = %v, want one over two refusals", poolNotes)
	}
	if !strings.Contains(poolNotes[0], "using a local dial") {
		t.Errorf("note = %q, want the local dial named", poolNotes[0])
	}
	if poolClientIsPool(t, r, "fake") || poolClientIsPool(t, r, "fake2") {
		t.Fatal("a refused server kept its pool connection")
	}
	readMCPHelperPID(t, firstPID)
	readMCPHelperPID(t, secondPID)
	if got := r.run(context.Background(), "mcp__fake__read_thing", `{"id":"9"}`); got != "read 9" {
		t.Errorf("call = %q, want read 9", got)
	}
}

// TestMCPPoolDiesMidSession proves a pane keeps its tools when the pool goes
// away: the call falls back to a local dial, and the note is written once.
func TestMCPPoolDiesMidSession(t *testing.T) {
	session := "dialer-mid"
	servers, pids := mcpPoolServers(t, map[string]string{"fake": "toolsurface"})
	h := startMCPPool(t, session, servers)
	t.Setenv("DM_SESSION", session)

	def, localPID := poolClientLocalPID(t)
	r, notes := mcpToolsRegistry(t, []MCPServer{def})
	if len(notes) != 0 {
		t.Fatalf("notes = %v, want none while the pool serves", notes)
	}
	if !poolClientIsPool(t, r, "fake") {
		t.Fatalf("the build did not reach the pool: %T", r.mcpClients["fake"])
	}
	pooled := readMCPHelperPID(t, pids["fake"])

	ctx := context.Background()
	if got := r.run(ctx, "mcp__fake__read_thing", `{"id":"1"}`); got != "read 1" {
		t.Fatalf("call over the pool = %q, want read 1", got)
	}

	// The session's pool stops. The pane's tools must not go with it.
	if err := h.stop(); err != nil {
		t.Fatalf("pool run: %v", err)
	}
	if err := mcpHelperGoneWithin(pooled, 5*time.Second); err != nil {
		t.Errorf("the pooled server outlived its host: %v", err)
	}
	if got := r.run(ctx, "mcp__fake__read_thing", `{"id":"2"}`); got != "read 2" {
		t.Fatalf("call after the pool went = %q, want a local dial", got)
	}
	local := readMCPHelperPID(t, localPID)
	if local == pooled {
		t.Errorf("local pid is the pooled one (%d)", local)
	}
	if got := r.run(ctx, "mcp__fake__read_thing", `{"id":"3"}`); got != "read 3" {
		t.Errorf("second call on the local dial = %q, want read 3", got)
	}
	if now := readMCPHelperPID(t, localPID); now != local {
		t.Errorf("local server pid %d became %d: the fallback dialed twice", local, now)
	}

	if got := poolClientNotes(r.notes); len(got) != 1 {
		t.Fatalf("pool notes = %v, want one", got)
	}
}
