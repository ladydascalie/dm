package sin

// The script bridge is tested at its socket, because that is its whole
// contract: one JSON line in, one line out, and a tool pair inside the job. A
// fake pane plays the shelf, so no test needs a real terminal.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakePane is a PaneRunner with no terminal: it records what sin writes and
// calls the test's hook, so a test can play the launcher.
type fakePane struct {
	local      LocalRunner
	pane       string
	writes     []string
	interrupts int
	onWrite    func(line string)
}

func (f *fakePane) Exec(ctx context.Context, cmdline string) (string, int, error) {
	return f.local.Exec(ctx, cmdline)
}

func (f *fakePane) Pane(context.Context) (string, error) {
	if f.pane == "" {
		f.pane = "pane-1"
	}
	return f.pane, nil
}

func (f *fakePane) Write(_ context.Context, line string) error {
	f.writes = append(f.writes, line)
	if f.onWrite != nil {
		f.onWrite(line)
	}
	return nil
}

func (f *fakePane) Interrupt(context.Context) error {
	f.interrupts++
	return nil
}

// sleepPID is a live process the tests may signal: aborting a bridge must never
// signal the test binary itself.
func sleepPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd.Process.Pid
}

// newTestBridge wires a bridge over a fake pane, and plays the launcher: each
// pane write leaves the ready and pid files a real launcher leaves.
func newTestBridge(t *testing.T, pid int) (*CodeBridge, *fakePane) {
	t.Helper()
	pane := &fakePane{local: LocalRunner{Root: t.TempDir()}}
	log, err := OpenSession(t.TempDir(), "s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	b, err := NewCodeBridge(pane, log, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if b == nil {
		t.Fatal("NewCodeBridge = nil, want a bridge over a pane runner")
	}
	pane.onWrite = func(string) {
		if err := os.MkdirAll(b.work, 0o700); err != nil {
			t.Error(err)
			return
		}
		if err := os.WriteFile(b.readyPath(), []byte("ready"), 0o600); err != nil {
			t.Error(err)
		}
		if err := os.WriteFile(b.pidPath(), []byte(strconv.Itoa(pid)), 0o600); err != nil {
			t.Error(err)
		}
	}
	return b, pane
}

// peer is the bridge's side of the socket.
type peer struct {
	conn net.Conn
	r    *bufio.Reader
}

// dialPeer connects to the socket sin serves, retrying while the listener comes
// up.
func dialPeer(t *testing.T, sock string) *peer {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		conn, err := net.Dial("unix", sock)
		if err == nil {
			return &peer{conn: conn, r: bufio.NewReader(conn)}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no socket at %s: %v", sock, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (p *peer) read(t *testing.T) bridgeFrame {
	t.Helper()
	_ = p.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	frame, err := readBridgeFrame(p.r)
	if err != nil {
		t.Fatalf("peer read: %v", err)
	}
	return frame
}

func (p *peer) write(t *testing.T, frame bridgeFrame) {
	t.Helper()
	_ = p.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := writeJSONLine(p.conn, frame); err != nil {
		t.Fatalf("peer write: %v", err)
	}
}

func (p *peer) close() { _ = p.conn.Close() }

// jobResult carries one Job call out of its goroutine.
type jobResult struct {
	res CodeResult
	err error
}

// startJob runs one job in the background, so the test can play the peer.
func startJob(ctx context.Context, b *CodeBridge, script string, timeout time.Duration) chan jobResult {
	out := make(chan jobResult, 1)
	go func() {
		res, err := b.Job(ctx, script, timeout)
		out <- jobResult{res: res, err: err}
	}()
	return out
}

// okFrame is a successful job reply.
func okFrame(stdout, result string) bridgeFrame {
	yes := true
	return bridgeFrame{OK: &yes, Stdout: stdout, Result: json.RawMessage(result)}
}

// TestCodeBridgeInstall proves the program is materialized from the binary and
// not rewritten when it is already there.
func TestCodeBridgeInstall(t *testing.T) {
	dir := t.TempDir()
	if err := InstallBridge(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, bridgeName)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b, bridgeProgram) {
		t.Error("the installed program is not the embedded one")
	}
	// A second build writes nothing, so the mtime stays.
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if err := InstallBridge(dir); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(old) {
		t.Error("a second install rewrote the program")
	}
}

// TestCodeBridgePaneStart proves the start line names the launcher, and that
// the launcher names the program, the socket and the nonce the job carries.
func TestCodeBridgePaneStart(t *testing.T) {
	b, pane := newTestBridge(t, sleepPID(t))
	done := startJob(context.Background(), b, "return 1+1", 5*time.Second)

	p := dialPeer(t, b.sockPath())
	defer p.close()
	job := p.read(t)
	if job.Script != "return 1+1" {
		t.Errorf("script = %q", job.Script)
	}
	if len(job.Nonce) != 32 {
		t.Errorf("nonce = %q, want 32 hex characters", job.Nonce)
	}
	if info, err := os.Stat(b.sockPath()); err != nil {
		t.Error(err)
	} else if info.Mode().Perm() != 0o600 {
		t.Errorf("socket mode = %v, want 0600", info.Mode().Perm())
	}
	p.write(t, okFrame("", "2"))

	res := <-done
	if res.err != nil {
		t.Fatal(res.err)
	}
	if string(res.res.Result) != "2" || res.res.Err != "" {
		t.Errorf("result = %s, err = %q", res.res.Result, res.res.Err)
	}

	// The pane got one line: the launcher, in the background, so the pane's
	// shell keeps its prompt.
	if len(pane.writes) != 1 {
		t.Fatalf("pane writes = %v, want one", pane.writes)
	}
	line := pane.writes[0]
	if !strings.HasSuffix(line, " &") || !strings.Contains(line, b.scriptPath()) {
		t.Errorf("pane line = %q, want the launcher script in the background", line)
	}
	launcher, err := os.ReadFile(b.scriptPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{b.program, b.sockPath(), job.Nonce, "wait", b.codePath()} {
		if !strings.Contains(string(launcher), want) {
			t.Errorf("launcher does not name %q:\n%s", want, launcher)
		}
	}
	t.Logf("pane line: %s\nlauncher:\n%s", line, launcher)
}

// TestCodeBridgeProtocol proves the tool pair: the bridge asks, sin answers on
// the same socket, and the job reply still arrives.
func TestCodeBridgeProtocol(t *testing.T) {
	b, _ := newTestBridge(t, sleepPID(t))
	b.OnCall(func(_ context.Context, frame bridgeFrame) (string, error) {
		if frame.Tool != "read" {
			t.Errorf("tool = %q, want read", frame.Tool)
		}
		if string(frame.Args) != `{"path":"x"}` {
			t.Errorf("args = %s", frame.Args)
		}
		return "file body", nil
	})
	done := startJob(context.Background(), b, "return tools.read({path:'x'})", 5*time.Second)

	p := dialPeer(t, b.sockPath())
	defer p.close()
	_ = p.read(t) // the job
	p.write(t, bridgeFrame{ID: 7, Tool: "read", Args: json.RawMessage(`{"path":"x"}`)})
	reply := p.read(t)
	if reply.ID != 7 {
		t.Errorf("tool reply id = %d, want 7", reply.ID)
	}
	if reply.Content != "file body" || reply.Error != "" {
		t.Errorf("tool reply = %+v", reply)
	}
	p.write(t, okFrame("printed", `"file body"`))

	res := <-done
	if res.err != nil {
		t.Fatal(res.err)
	}
	if res.res.Stdout != "printed" || string(res.res.Result) != `"file body"` {
		t.Errorf("result = %+v", res.res)
	}
}

// TestCodeBridgeAdopt proves a restart finds the bridge the log's pane names:
// no start, no new nonce, and the job still runs.
func TestCodeBridgeAdopt(t *testing.T) {
	pid := sleepPID(t)
	b, pane := newTestBridge(t, pid)
	// The launcher's own files, as a previous sin left them.
	if err := os.MkdirAll(b.work, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.readyPath(), []byte("ready"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.pidPath(), []byte(strconv.Itoa(pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := b.writeState(bridgeState{Pane: "pane-1", PID: pid, Nonce: "a1b2c3"}); err != nil {
		t.Fatal(err)
	}

	done := startJob(context.Background(), b, "1+1", 5*time.Second)
	p := dialPeer(t, b.sockPath())
	defer p.close()
	job := p.read(t)
	if job.Nonce != "a1b2c3" {
		t.Errorf("nonce = %q, want the adopted one", job.Nonce)
	}
	p.write(t, okFrame("", "2"))
	if res := <-done; res.err != nil {
		t.Fatal(res.err)
	}
	if len(pane.writes) != 0 {
		t.Errorf("an adopted bridge was started again: %v", pane.writes)
	}
}

// TestCodeBridgeNonceDiffers proves the nonce is random per start, not a
// constant.
func TestCodeBridgeNonceDiffers(t *testing.T) {
	first, err := randomNonce("bridge")
	if err != nil {
		t.Fatal(err)
	}
	second, err := randomNonce("bridge")
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 32 || first == second {
		t.Errorf("nonces = %q and %q, want two 32-character values", first, second)
	}
}

// TestCodeBridgeTimeout proves the script's own timeout: the peer stays silent,
// the job names the timeout, ctrl-c goes to the pane, and the bridge is started
// again for the next job.
func TestCodeBridgeTimeout(t *testing.T) {
	b, pane := newTestBridge(t, sleepPID(t))
	done := startJob(context.Background(), b, "return 1", 150*time.Millisecond)

	p := dialPeer(t, b.sockPath())
	defer p.close()
	_ = p.read(t) // the job, and then no reply

	res := <-done
	if res.err == nil || !strings.Contains(res.err.Error(), "timed out") {
		t.Fatalf("err = %v, want the timeout named", res.err)
	}
	if pane.interrupts == 0 {
		t.Error("no ctrl-c went into the pane")
	}
	// The next job gets a fresh bridge: the failed one is not reused.
	if len(pane.writes) != 2 {
		t.Errorf("pane writes = %d, want the restart", len(pane.writes))
	}
}

// TestCodeBridgeAbort proves a cancelled turn stops the bridge and does not
// start another one.
func TestCodeBridgeAbort(t *testing.T) {
	b, pane := newTestBridge(t, sleepPID(t))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := startJob(ctx, b, "return 1", 5*time.Second)

	p := dialPeer(t, b.sockPath())
	defer p.close()
	_ = p.read(t)
	cancel()

	res := <-done
	if res.err == nil || !strings.Contains(res.err.Error(), "cancelled") {
		t.Fatalf("err = %v, want the cancellation named", res.err)
	}
	if pane.interrupts == 0 {
		t.Error("no ctrl-c went into the pane")
	}
	if len(pane.writes) != 1 {
		t.Errorf("pane writes = %d, want no restart after a cancelled turn", len(pane.writes))
	}
}

// TestCodeBridgeRestartAfterNewPane proves a bridge whose pane is gone starts
// again in the pane the runner hands back.
func TestCodeBridgeRestartAfterNewPane(t *testing.T) {
	pid := sleepPID(t)
	b, pane := newTestBridge(t, pid)
	if err := os.MkdirAll(b.work, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.readyPath(), []byte("ready"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.pidPath(), []byte(strconv.Itoa(pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	// The log named a pane that no longer exists, and the runner made another.
	if err := b.writeState(bridgeState{Pane: "pane-old", PID: pid, Nonce: "a1b2c3"}); err != nil {
		t.Fatal(err)
	}

	done := startJob(context.Background(), b, "1+1", 5*time.Second)
	p := dialPeer(t, b.sockPath())
	defer p.close()
	job := p.read(t)
	if job.Nonce == "a1b2c3" || len(job.Nonce) != 32 {
		t.Errorf("nonce = %q, want a fresh one", job.Nonce)
	}
	p.write(t, okFrame("", "2"))
	if res := <-done; res.err != nil {
		t.Fatal(res.err)
	}
	if len(pane.writes) != 1 {
		t.Errorf("pane writes = %d, want one start", len(pane.writes))
	}
}

// TestCodeBridgeNoPane proves a host that owns no pane gets no bridge.
func TestCodeBridgeNoPane(t *testing.T) {
	b, err := NewCodeBridge(LocalRunner{Root: t.TempDir()}, nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if b != nil {
		t.Fatal("a runner with no pane got a bridge")
	}
}

// TestCodeBridgeRefusesAHiddenTool proves the script door is the same execution
// path as the model's: a hidden tool is refused with its name, and the refusal
// reaches the script as an error frame.
func TestCodeBridgeRefusesAHiddenTool(t *testing.T) {
	server := mcpFakeSurface(t)
	server.Exposure = ExposureDirect
	server.Overrides = []Override{{Pattern: "read_thing", Exposure: ExposureHidden}}
	mcpStdioHome(t)
	pane := &fakePane{local: LocalRunner{Root: t.TempDir()}}
	pid := sleepPID(t)
	r := newRegistry(toolsConfig{
		root:     t.TempDir(),
		sh:       pane,
		mcp:      &MCPConfig{File: "mcp.json", Servers: []MCPServer{server}},
		stateDir: t.TempDir(),
	})
	t.Cleanup(r.closeMCP)
	if r.code == nil {
		t.Fatal("a pane runner and a state dir must build a bridge")
	}
	pane.onWrite = func(string) {
		if err := os.MkdirAll(r.code.work, 0o700); err != nil {
			t.Error(err)
		}
		_ = os.WriteFile(r.code.readyPath(), []byte("ready"), 0o600)
		_ = os.WriteFile(r.code.pidPath(), []byte(strconv.Itoa(pid)), 0o600)
	}

	done := startJob(context.Background(), r.code, "return tools['mcp__fake__read_thing']({})", 5*time.Second)
	p := dialPeer(t, r.code.sockPath())
	defer p.close()
	_ = p.read(t) // the job
	p.write(t, bridgeFrame{ID: 3, Tool: "mcp__fake__read_thing", Args: json.RawMessage(`{}`)})
	reply := p.read(t)
	if !strings.Contains(reply.Error, "hidden") || !strings.Contains(reply.Error, "read_thing") {
		t.Errorf("tool refusal = %q, want the hidden tool named", reply.Error)
	}
	p.write(t, okFrame("", "null"))
	if res := <-done; res.err != nil {
		t.Fatal(res.err)
	}
}

// TestCodeBridgeProgram proves the embedded program itself, node talking to a
// socket sin serves: the job runs, console.log is the stdout, the value is the
// result, and the bridge reconnects for a second job.
func TestCodeBridgeProgram(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on PATH")
	}
	b, _ := newTestBridge(t, 0)
	// The program asks the catalogue before it runs; this test has no registry,
	// so the list is empty and no tool is reachable.
	b.OnCall(func(_ context.Context, frame bridgeFrame) (string, error) {
		if frame.Catalog != "" {
			return "[]", nil
		}
		return "", fmt.Errorf("no tool named %q", frame.Tool)
	})
	if err := os.MkdirAll(b.work, 0o700); err != nil {
		t.Fatal(err)
	}
	nonce := "probe-nonce"
	side := &bytes.Buffer{}
	child := exec.Command(node, b.program, "--socket", b.sockPath(), "--nonce", nonce, "--ready", b.readyPath())
	child.Stdout, child.Stderr = side, side
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = child.Process.Kill()
		_ = child.Wait()
	})
	// The program announces itself, and the adoption record names it.
	for start := time.Now(); !fileExists(b.readyPath()); {
		if time.Since(start) > 10*time.Second {
			t.Fatalf("the program said nothing: %s", side.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := b.writeState(bridgeState{Pane: "pane-1", PID: child.Process.Pid, Nonce: nonce}); err != nil {
		t.Fatal(err)
	}

	res := <-startJob(context.Background(), b, "return 1+1", 20*time.Second)
	if res.err != nil {
		t.Fatalf("%v: %s", res.err, side.String())
	}
	if string(res.res.Result) != "2" || res.res.Err != "" {
		t.Errorf("result = %s, err = %q", res.res.Result, res.res.Err)
	}

	res = <-startJob(context.Background(), b, "console.log('hi'); return 7", 20*time.Second)
	if res.err != nil {
		t.Fatalf("%v: %s", res.err, side.String())
	}
	if res.res.Stdout != "hi" || string(res.res.Result) != "7" {
		t.Errorf("second job = %+v", res.res)
	}
}

// TestCodeBridgeProgramRefusesANonce proves the program runs nothing for a job
// whose nonce is not its own.
func TestCodeBridgeProgramRefusesANonce(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on PATH")
	}
	b, _ := newTestBridge(t, sleepPID(t))
	if err := os.MkdirAll(b.work, 0o700); err != nil {
		t.Fatal(err)
	}
	side := &bytes.Buffer{}
	child := exec.Command(node, b.program, "--socket", b.sockPath(), "--nonce", "right-nonce", "--ready", b.readyPath())
	child.Stdout, child.Stderr = side, side
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = child.Process.Kill()
		_ = child.Wait()
	})
	for start := time.Now(); !fileExists(b.readyPath()); {
		if time.Since(start) > 10*time.Second {
			t.Fatalf("the program said nothing: %s", side.String())
		}
		time.Sleep(10 * time.Millisecond)
	}

	// The manager starts a bridge of its own, with a fresh nonce, so the job it
	// sends is a stranger's to the program above.
	res := <-startJob(context.Background(), b, "return 1", 10*time.Second)
	if res.err != nil {
		t.Fatalf("%v: %s", res.err, side.String())
	}
	if res.res.Err != "nonce" {
		t.Errorf("err = %q, want the nonce refused", res.res.Err)
	}
	if string(res.res.Result) != "null" {
		t.Errorf("result = %s, want nothing run", res.res.Result)
	}
}
