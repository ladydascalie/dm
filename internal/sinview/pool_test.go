package sinview

// The pool's autostart from the view's door: a pane with a session starts the
// session's pool once, a file that selects nothing starts none, and a failed
// start is one note and the frame as usual.

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// lockedBuffer is a writer the view's background ensure and the test share: the
// note is written from a goroutine, so the read must take the same lock.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *lockedBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *lockedBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

// poolViewHome gives one view start a pane's environment: a session, a state
// root with no socket, and an MCP file at the given path.
func poolViewHome(t *testing.T, mcpPath string) {
	t.Helper()
	sinHome(t, "")
	t.Setenv("DM_SESSION", "poolauto")
	t.Setenv("DM_STATE", t.TempDir())
	t.Setenv("SIN_MCP_CONFIG", mcpPath)
}

// poolMCPFile writes one MCP file and returns its path.
func poolMCPFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// replacePoolAuto edits the autostart for one test and restores it after.
func replacePoolAuto(t *testing.T, edit func(*poolAutostart)) {
	t.Helper()
	old := poolAuto
	edit(&poolAuto)
	t.Cleanup(func() { poolAuto = old })
}

// poolCalls records every ensure the view asks for, and answers with err.
func poolCalls(t *testing.T, err error) <-chan string {
	t.Helper()
	calls := make(chan string, 4)
	replacePoolAuto(t, func(p *poolAutostart) {
		p.ensure = func(context.Context, string) error {
			return err
		}
	})
	// A second edit wraps the first, so the channel is fed once per call.
	replacePoolAuto(t, func(p *poolAutostart) {
		inner := p.ensure
		p.ensure = func(ctx context.Context, session string) error {
			calls <- session
			return inner(ctx, session)
		}
	})
	return calls
}

// runToolsView starts one view through the --tools door, which builds the agent
// and needs no key.
func runToolsView(t *testing.T) (int, *lockedBuffer) {
	t.Helper()
	errOut := &lockedBuffer{}
	code := Run(context.Background(), Options{Headless: Headless{Tools: true}, Out: &lockedBuffer{}, ErrOut: errOut})
	return code, errOut
}

// TestSinPoolAutoStartsOnce proves a pane with a session and no socket asks for
// its pool exactly once, and never a second time.
func TestSinPoolAutoStartsOnce(t *testing.T) {
	poolViewHome(t, poolMCPFile(t, `{"mcpServers":{"fake":{"command":"/bin/true"}}}`))
	calls := poolCalls(t, nil)

	code, errOut := runToolsView(t)
	if code != 0 {
		t.Fatalf("the view exited %d: %s", code, errOut.String())
	}
	select {
	case session := <-calls:
		if session != "poolauto" {
			t.Fatalf("the ensure asked for session %q, want poolauto", session)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the view asked for no pool")
	}
	select {
	case session := <-calls:
		t.Fatalf("the view asked a second time for %q", session)
	case <-time.After(100 * time.Millisecond):
	}
	if got := errOut.String(); strings.Contains(got, "sin: pool:") {
		t.Fatalf("a successful ensure printed a note: %q", got)
	}
}

// TestSinPoolAutoSkipsWithNoSelection proves a file that selects no server starts
// nothing: a host with nothing to hold buys nothing.
func TestSinPoolAutoSkipsWithNoSelection(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"no servers", `{"mcpServers":{}}`},
		{"only disabled", `{"mcpServers":{"off":{"command":"/bin/true","enabled":false}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			poolViewHome(t, poolMCPFile(t, tc.body))
			calls := poolCalls(t, nil)
			if code, errOut := runToolsView(t); code != 0 {
				t.Fatalf("the view exited %d: %s", code, errOut.String())
			}
			select {
			case session := <-calls:
				t.Fatalf("the view started a pool for %q with no server selected", session)
			case <-time.After(300 * time.Millisecond):
			}
		})
	}
}

// TestSinPoolAutoSkipsAServedSession proves a session whose host answers is left
// alone.
func TestSinPoolAutoSkipsAServedSession(t *testing.T) {
	poolViewHome(t, poolMCPFile(t, `{"mcpServers":{"fake":{"command":"/bin/true"}}}`))
	replacePoolAuto(t, func(p *poolAutostart) {
		p.served = func(string, string) bool { return true }
	})
	calls := poolCalls(t, nil)

	if code, errOut := runToolsView(t); code != 0 {
		t.Fatalf("the view exited %d: %s", code, errOut.String())
	}
	select {
	case session := <-calls:
		t.Fatalf("the view started a second pool for %q", session)
	case <-time.After(300 * time.Millisecond):
	}
}

// TestSinPoolAutoFailureIsOneNote proves a failed start is one note and the frame
// as usual: the conversation opens, and the note is written once.
func TestSinPoolAutoFailureIsOneNote(t *testing.T) {
	poolViewHome(t, poolMCPFile(t, `{"mcpServers":{"fake":{"command":"/bin/true"}}}`))
	calls := poolCalls(t, errors.New(`dm mcp ensure: exit status 1: mcp: session "poolauto" is not live`))

	code, errOut := runToolsView(t)
	if code != 0 {
		t.Fatalf("a failed pool stopped the view: exit %d, %s", code, errOut.String())
	}
	select {
	case <-calls:
	case <-time.After(5 * time.Second):
		t.Fatal("the view asked for no pool")
	}
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(errOut.String(), "sin: pool:") {
		if time.Now().After(deadline) {
			t.Fatalf("a failed start wrote no note: %q", errOut.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Give a second note its chance, then count.
	time.Sleep(100 * time.Millisecond)
	if got := strings.Count(errOut.String(), "sin: pool:"); got != 1 {
		t.Fatalf("the failed start wrote %d notes, want one: %q", got, errOut.String())
	}
	if !strings.Contains(errOut.String(), "is not live") {
		t.Fatalf("the note does not say why: %q", errOut.String())
	}
}
