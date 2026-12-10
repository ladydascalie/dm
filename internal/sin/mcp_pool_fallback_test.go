package sin

// The fallback's trigger: a pool that cannot serve hands the pane to a local
// dial, and a pool that answered keeps it. The difference is measured as
// processes, because a local dial for a timed-out tool is a second server the
// pool exists to share.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fallbackServers is one fake server block with the given mode and per-call
// timeout, and the pid file the pool's own copy writes.
func fallbackServers(t *testing.T, name, mode string, timeout time.Duration) (map[string]map[string]any, string) {
	t.Helper()
	pid := filepath.Join(t.TempDir(), name+".pid")
	block := map[string]any{
		"command": os.Args[0],
		"args":    []string{"-test.run=^TestMCPStdioHelper$"},
		"env": map[string]string{
			"SIN_MCP_HELPER":      "1",
			"SIN_MCP_HELPER_MODE": mode,
			"SIN_MCP_HELPER_PID":  pid,
		},
		"timeout": int(timeout / time.Second),
	}
	return map[string]map[string]any{name: block}, pid
}

// TestMCPFallbackKeepsThePoolOnATimeout proves a timed-out tool is a result for
// the model: the host answers the timeout on a healthy connection, so the pane
// stays with the pool and starts no server of its own.
func TestMCPFallbackKeepsThePoolOnATimeout(t *testing.T) {
	session := "fallback-timeout"
	servers, poolPID := fallbackServers(t, "fake", "timeout", time.Second)
	h := startMCPPool(t, session, servers)
	t.Setenv("DM_SESSION", session)

	// The registry's own definition names a different pid file, so a local dial
	// would leave a trace the test can count.
	localPID := filepath.Join(t.TempDir(), "local.pid")
	def := mcpHelperServer(t, "timeout")
	def.Timeout = time.Second
	def.Env["SIN_MCP_HELPER_PID"] = localPID

	r, notes := mcpToolsRegistry(t, []MCPServer{def})
	if len(notes) != 0 {
		t.Fatalf("notes = %v, want none", notes)
	}
	if !poolClientIsPool(t, r, "fake") {
		t.Fatalf("the build did not reach the pool: %T", r.mcpClients["fake"])
	}
	pooled := readMCPHelperPID(t, poolPID)

	ctx := context.Background()
	got := r.run(ctx, "mcp__fake__slow", `{}`)
	if !strings.Contains(got, "timed out") {
		t.Fatalf("the slow call = %q, want the timeout as its result", got)
	}
	t.Logf("the timed-out call's result: %s", got)
	if b, err := os.ReadFile(localPID); err == nil {
		t.Fatalf("a timed-out call started a local server, pid %s: the pool's is %d", strings.TrimSpace(string(b)), pooled)
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("local pid file: %v", err)
	}
	if !poolClientIsPool(t, r, "fake") {
		t.Fatalf("a timed-out call left the pool: %T", r.mcpClients["fake"])
	}
	t.Logf("after a timed-out call: pool helper pid %d, no local pid file", pooled)
	if notes := poolClientNotes(r.notes); len(notes) != 0 {
		t.Fatalf("a timed-out call wrote a pool note: %v", notes)
	}
	// The connection is still the session's one connection: the next call
	// answers on the pool, and the pooled process is still the only one.
	if got := r.run(ctx, "mcp__fake__echo", `{"text":"still pooled"}`); got != "still pooled" {
		t.Fatalf("the call after the timeout = %q, want the pool's answer", got)
	}
	if now := readMCPHelperPID(t, poolPID); now != pooled {
		t.Fatalf("pooled server pid %d became %d: the pane dialed its own", pooled, now)
	}
	_ = h
}

// TestMCPFallbackOnABrokenCall proves the other half: a pool connection that
// broke under the call costs one local dial, one note, and the call still ends
// with an answer.
func TestMCPFallbackOnABrokenCall(t *testing.T) {
	session := "fallback-broken"
	servers, poolPID := fallbackServers(t, "fake", "toolsurface", 5*time.Second)
	h := startMCPPool(t, session, servers)
	t.Setenv("DM_SESSION", session)

	localPID := filepath.Join(t.TempDir(), "local.pid")
	def := mcpHelperServer(t, "toolsurface")
	def.Timeout = 5 * time.Second
	def.Env["SIN_MCP_HELPER_PID"] = localPID

	r, notes := mcpToolsRegistry(t, []MCPServer{def})
	if len(notes) != 0 {
		t.Fatalf("notes = %v, want none", notes)
	}
	if !poolClientIsPool(t, r, "fake") {
		t.Fatalf("the build did not reach the pool: %T", r.mcpClients["fake"])
	}
	readMCPHelperPID(t, poolPID)

	// A tool that answers with isError is a result for the model, so the pool
	// stays in use.
	if got := r.run(context.Background(), "mcp__fake__fail", `{}`); got != "error: the tool refused" {
		t.Fatalf("fail = %q, want the tool's own refusal", got)
	}
	if !poolClientIsPool(t, r, "fake") {
		t.Fatalf("an isError result left the pool: %T", r.mcpClients["fake"])
	}

	// The pool goes away, so the pane's connection breaks under the call.
	if err := h.stop(); err != nil {
		t.Fatalf("pool run: %v", err)
	}
	ctx := context.Background()
	if got := r.run(ctx, "mcp__fake__read_thing", `{"id":"7"}`); got != "read 7" {
		t.Fatalf("the call after the pool went = %q, want the local answer", got)
	}
	if poolClientIsPool(t, r, "fake") {
		t.Fatal("a broken pool connection stayed in use")
	}
	local := readMCPHelperPID(t, localPID)
	if notes := poolClientNotes(r.notes); len(notes) != 1 {
		t.Fatalf("notes = %v, want one naming why the pool was left", notes)
	} else if !strings.Contains(notes[0], "using a local dial") {
		t.Fatalf("note = %q, want the local dial named", notes[0])
	}
	// One local dial, held for the rest of the session.
	if got := r.run(ctx, "mcp__fake__read_thing", `{"id":"8"}`); got != "read 8" {
		t.Fatalf("second call = %q", got)
	}
	if now := readMCPHelperPID(t, localPID); now != local {
		t.Fatalf("local server pid %d became %d: the fallback dialed twice", local, now)
	}
}
