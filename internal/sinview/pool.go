package sinview

// The pool's autostart: a pane that starts sin starts its session's MCP pool
// once, so the first registry build dials a host that is already coming up
// instead of starting its own copy of every server.
//
// The start is off the frame's path. The check is instant, the ensure runs in
// the background, and a failure is one line on stderr and the local dial the
// pane already had: a pool that will not start never stops a conversation.

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"

	"dm/internal/paths"
	"dm/internal/sin"
)

// poolAutostart is one autostart: whether the session is served, whether sin's
// MCP file selects a server, and the one ensure that starts the host. A test
// replaces the value, so no view test needs a dm binary or a real socket.
type poolAutostart struct {
	served   func(root, session string) bool
	selected func() bool
	ensure   func(ctx context.Context, session string) error
}

// poolAuto is the autostart every run uses.
var poolAuto = poolAutostart{
	served:   sin.MCPPoolServed,
	selected: poolSelection,
	ensure:   ensurePool,
}

// start requests the session's pool, once, when a pane has a session, sin's MCP
// file selects a server, and the session is not served. It never blocks the
// caller and never retries: the ensure runs in the background, and its failure
// is one line on stderr that the next repaint covers.
func (p poolAutostart) start(errOut io.Writer, mu *sync.Mutex, session string) {
	if session == "" || !paths.ValidSessionName(session) {
		return
	}
	// A host that answers is the session's, so it is left alone.
	if p.served(paths.StateDir(), session) {
		return
	}
	// No server in sin's MCP file means no pool: a host with nothing to hold is
	// a process that buys nothing.
	if !p.selected() {
		return
	}
	go func() {
		err := p.ensure(context.Background(), session)
		if err == nil {
			return
		}
		if mu != nil {
			mu.Lock()
			defer mu.Unlock()
		}
		fmt.Fprintf(errOut, "sin: pool: %v\n", err)
	}()
}

// poolSelection reports whether sin's MCP file names an enabled server. A file
// that will not load selects nothing: the build reports that itself, so the
// autostart stays quiet about it.
func poolSelection() bool {
	m, err := sin.LoadMCP()
	if err != nil {
		return false
	}
	for _, s := range m.Servers {
		if s.Enabled {
			return true
		}
	}
	return false
}

// ensurePool runs dm mcp ensure for one session in this binary and this state
// root: the pane carries both in its environment, so the child starts the same
// session's host in the same tree.
func ensurePool(ctx context.Context, session string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, exe, "mcp", "ensure", "-s", session)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		if said := strings.TrimSpace(out.String()); said != "" {
			return fmt.Errorf("dm mcp ensure: %v: %s", err, said)
		}
		return fmt.Errorf("dm mcp ensure: %w", err)
	}
	return nil
}
