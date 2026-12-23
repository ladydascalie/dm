package sin

// The script bridge: one long-lived program in the session's shelf pane, one
// unix socket, one job at a time. sin serves the socket, the bridge opens it,
// and a request is one JSON line in and one line out. The pane carries no
// terminal parsing: the launcher writes its exit code to a file, so the code is
// exact even when a script dies.

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"dm/internal/pidsig"
)

// bridgeProgram is the script peer, embedded the way the wrapper tools are: a
// parked repo does not delete it.
//
//go:embed code/bridge.mjs
var bridgeProgram []byte

const (
	// bridgeName is the program's file name under <state>/code.
	bridgeName = "bridge.mjs"
	// bridgeStartGrace is how long a start waits for the bridge to announce
	// itself.
	bridgeStartGrace = 10 * time.Second
	// bridgeAbortGrace is how long an abort waits for the bridge to die.
	bridgeAbortGrace = 2 * time.Second
	// bridgeTimeout is how long a job runs when the caller names none.
	bridgeTimeout = 30 * time.Second
	// bridgeFrameCap bounds one frame, so a runaway script cannot exhaust the
	// harness's memory through its own stdout.
	bridgeFrameCap = 1 << 20
)

// bridgeState is what a start leaves behind, so the next sin process can adopt
// the same bridge instead of starting a second one.
type bridgeState struct {
	Pane  string `json:"pane"`
	PID   int    `json:"pid"`
	Nonce string `json:"nonce"`
}

// CodeResult is what one script returned: everything it printed, its resolved
// value and its own error.
type CodeResult struct {
	Stdout string
	Result json.RawMessage
	Err    string
}

// bridgeFrame is every line the two sides exchange: one struct, one field per
// direction, so a reader can tell a job from a reply by which field is set.
type bridgeFrame struct {
	// job, sin to the bridge
	Script string `json:"script,omitempty"`
	Nonce  string `json:"nonce,omitempty"`
	// job reply, the bridge to sin
	OK     *bool           `json:"ok,omitempty"`
	Stdout string          `json:"stdout,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
	// a script's call, the bridge to sin: one tool by name, or one catalogue
	// read (search, describe, all).
	Tool    string          `json:"tool,omitempty"`
	Args    json.RawMessage `json:"args,omitempty"`
	Catalog string          `json:"catalog,omitempty"`
	Query   string          `json:"query,omitempty"`
	Limit   int             `json:"limit,omitempty"`
	// the call's reply, sin to the bridge
	ID      int    `json:"id,omitempty"`
	Content string `json:"content,omitempty"`
}

// call reports whether the frame is a script asking sin for something.
func (f bridgeFrame) call() bool { return f.Tool != "" || f.Catalog != "" }

// CodeBridge is one session's script peer. It is built at a registry build and
// starts its program on the first job, so a session that never runs a script
// pays nothing.
type CodeBridge struct {
	panes PaneRunner
	// work is <state>/code/<session>: the socket, the launcher's files and the
	// adoption record.
	work    string
	program string
	// call answers one of a script's frames: a tool call or a catalogue read.
	// Nil refuses every call, which is what a build with no tool surface
	// wants.
	call func(ctx context.Context, frame bridgeFrame) (string, error)

	mu    sync.Mutex
	nonce string
}

// NewCodeBridge wires one session's bridge over a runner that owns a pane. A
// runner with no pane, or a config with no state directory, gets no bridge: the
// program has to live somewhere regenerable. The program is materialized now,
// so the first job has nothing to install.
func NewCodeBridge(runner Runner, log *Session, state string) (*CodeBridge, error) {
	panes, ok := runner.(PaneRunner)
	if !ok || state == "" {
		return nil, nil
	}
	dir := filepath.Join(state, "code")
	if err := InstallBridge(dir); err != nil {
		return nil, err
	}
	session := "session"
	if log != nil {
		session = bridgeSession(log.ID())
	}
	return &CodeBridge{
		panes:   panes,
		work:    filepath.Join(dir, session),
		program: filepath.Join(dir, bridgeName),
	}, nil
}

// InstallBridge materializes the embedded program into dir. The file is
// rewritten only when its bytes differ, so a second build writes nothing.
func InstallBridge(dir string) error {
	if dir == "" {
		return errors.New("bridge: no install directory")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("bridge: %w", err)
	}
	path := filepath.Join(dir, bridgeName)
	if have, err := os.ReadFile(path); err == nil && string(have) == string(bridgeProgram) {
		return nil
	}
	if err := os.WriteFile(path, bridgeProgram, 0o644); err != nil {
		return fmt.Errorf("bridge: %w", err)
	}
	return nil
}

// Session records where the bridge's program lives, for a report.
func (b *CodeBridge) Program() string { return b.program }

// OnCall sets the door a script reaches: tools.<name>(args), searchTools,
// describeTool and ALL_TOOLS all arrive here. The registry wires it to its own
// execution path, so a script calls the same tools the model does.
func (b *CodeBridge) OnCall(call func(ctx context.Context, frame bridgeFrame) (string, error)) {
	b.call = call
}

// Job runs one script and returns its result. A bridge that does not answer is
// interrupted and started once more, because one dead process must not cost the
// rest of the session.
func (b *CodeBridge) Job(ctx context.Context, script string, timeout time.Duration) (CodeResult, error) {
	if strings.TrimSpace(script) == "" {
		return CodeResult{}, errors.New("bridge: script is empty")
	}
	if timeout <= 0 {
		timeout = bridgeTimeout
	}
	// One job at a time: the bridge serves one, and a second reply on the same
	// socket would be read as the first job's.
	b.mu.Lock()
	defer b.mu.Unlock()

	res, err := b.attempt(ctx, script, timeout)
	if err == nil {
		return res, nil
	}
	// A cancelled turn takes its bridge with it, and starts nothing: nobody is
	// waiting for the next job. Anything else is a bridge that did not answer,
	// so it is interrupted and one more is started for the next job. The failed
	// job keeps its own error: a job does not succeed because its bridge did.
	b.abort()
	if ctx.Err() == nil {
		_ = b.ensure(ctx)
	}
	return CodeResult{}, err
}

// attempt is one job over one listening socket. The bridge connects when sin
// serves, so the socket exists only for the length of the job.
func (b *CodeBridge) attempt(ctx context.Context, script string, timeout time.Duration) (CodeResult, error) {
	if err := b.ensure(ctx); err != nil {
		return CodeResult{}, err
	}
	jobCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	deadline, _ := jobCtx.Deadline()

	if err := os.MkdirAll(b.work, 0o700); err != nil {
		return CodeResult{}, fmt.Errorf("bridge: %w", err)
	}
	sock := b.sockPath()
	if err := os.Remove(sock); err != nil && !errors.Is(err, os.ErrNotExist) {
		return CodeResult{}, fmt.Errorf("bridge: %w", err)
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return CodeResult{}, fmt.Errorf("bridge: listen: %w", err)
	}
	defer func() {
		_ = ln.Close()
		_ = os.Remove(sock)
	}()
	// The nonce and the socket's own mode are the two things that keep another
	// local process from asking for a job as this session's bridge.
	if err := os.Chmod(sock, 0o600); err != nil {
		return CodeResult{}, fmt.Errorf("bridge: chmod: %w", err)
	}
	if unix, ok := ln.(*net.UnixListener); ok {
		_ = unix.SetDeadline(deadline)
	}

	// Accept in its own goroutine so a cancelled turn does not wait for a
	// bridge that will never connect. The channel is buffered, so the goroutine
	// cannot outlive this call.
	type accepted struct {
		conn net.Conn
		err  error
	}
	ready := make(chan accepted, 1)
	go func() {
		conn, err := ln.Accept()
		ready <- accepted{conn: conn, err: err}
	}()
	var conn net.Conn
	select {
	case res := <-ready:
		if res.err != nil {
			if ctx.Err() != nil {
				return CodeResult{}, b.jobError(ctx, timeout)
			}
			if timedOut(res.err) {
				return CodeResult{}, fmt.Errorf("bridge: the bridge did not connect within %s", timeout)
			}
			return CodeResult{}, fmt.Errorf("bridge: no connection: %w", res.err)
		}
		conn = res.conn
	case <-jobCtx.Done():
		_ = ln.Close()
		if res := <-ready; res.conn != nil {
			_ = res.conn.Close()
		}
		return CodeResult{}, b.jobError(ctx, timeout)
	}
	defer func() {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			fmt.Fprintf(os.Stderr, "sin: code bridge: close: %v\n", err)
		}
	}()
	_ = conn.SetDeadline(deadline)
	// A cancelled turn has nobody left to answer, so closing the socket is how
	// the blocked read learns it. The goroutine ends with the call.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-jobCtx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()

	if err := writeJSONLine(conn, bridgeFrame{Script: script, Nonce: b.nonce}); err != nil {
		return CodeResult{}, fmt.Errorf("bridge: request: %w", err)
	}
	reader := bufio.NewReader(conn)
	for {
		frame, err := readBridgeFrame(reader)
		if err != nil {
			if jobCtx.Err() != nil || timedOut(err) {
				return CodeResult{}, b.jobError(ctx, timeout)
			}
			return CodeResult{}, fmt.Errorf("bridge: reply: %w", err)
		}
		if frame.call() {
			reply := bridgeFrame{ID: frame.ID}
			if b.call == nil {
				reply.Error = "no tool surface"
			} else if content, err := b.call(ctx, frame); err != nil {
				reply.Error = err.Error()
			} else {
				reply.Content = content
			}
			if err := writeJSONLine(conn, reply); err != nil {
				return CodeResult{}, fmt.Errorf("bridge: tool reply: %w", err)
			}
			continue
		}
		if frame.OK == nil {
			return CodeResult{}, fmt.Errorf("bridge: a reply with no ok")
		}
		return CodeResult{Stdout: frame.Stdout, Result: frame.Result, Err: frame.Error}, nil
	}
}

// jobError names why a job stopped: the caller's cancellation or the script's
// own timeout, never both.
func (b *CodeBridge) jobError(ctx context.Context, timeout time.Duration) error {
	if ctx.Err() != nil {
		return fmt.Errorf("bridge: job cancelled: %w", ctx.Err())
	}
	return fmt.Errorf("bridge: the script timed out after %s", timeout)
}

// timedOut reports whether an error is a deadline: the socket's or the job's.
func timedOut(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// ensure adopts the bridge this session already has or starts one. The pane id
// comes from the runner, which keeps it in the log, so a restart finds the same
// pane and the same bridge.
func (b *CodeBridge) ensure(ctx context.Context) error {
	pane, err := b.panes.Pane(ctx)
	if err != nil {
		return fmt.Errorf("bridge: %w", err)
	}
	if st, ok := b.readState(); ok && st.Pane == pane && b.alive(st.PID) && fileExists(b.readyPath()) {
		b.nonce = st.Nonce
		return nil
	}
	return b.start(ctx, pane)
}

// start writes the launcher into the pane and waits for the bridge to announce
// itself. The launcher is the same script + out + code shape the runner uses,
// so the exit code is exact and nothing is parsed off the terminal.
func (b *CodeBridge) start(ctx context.Context, pane string) error {
	path, args, err := bridgeRuntime(exec.LookPath)
	if err != nil {
		return err
	}
	nonce, err := randomNonce("bridge")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(b.work, 0o700); err != nil {
		return fmt.Errorf("bridge: %w", err)
	}
	// A previous start's files say nothing about this one.
	_ = os.Remove(b.readyPath())
	_ = os.Remove(b.pidPath())
	_ = os.Remove(b.codePath())
	_ = os.Remove(b.statePath())

	launcher := b.launcher(path, args, nonce)
	if err := os.WriteFile(b.scriptPath(), []byte(launcher), 0o700); err != nil {
		return fmt.Errorf("bridge: %w", err)
	}
	// The pane's shell keeps its prompt: the launcher runs as a background job,
	// so the bash door still has a shell to write to. The launcher waits for the
	// program itself and writes its exit code, so nothing is lost either way.
	if err := b.panes.Write(ctx, "/bin/sh "+shellQuote(b.scriptPath())+" &"); err != nil {
		return fmt.Errorf("bridge: start: %w", err)
	}
	if err := b.waitReady(ctx); err != nil {
		b.abort()
		return err
	}
	pid, err := readPID(b.pidPath())
	if err != nil {
		b.abort()
		return err
	}
	b.nonce = nonce
	return b.writeState(bridgeState{Pane: pane, PID: pid, Nonce: nonce})
}

// launcher is the pane's script: it starts the program with its stdout and
// stderr in the out file, records the pid, waits, and writes the exit code.
func (b *CodeBridge) launcher(interpreter string, args []string, nonce string) string {
	argv := []string{interpreter}
	argv = append(argv, args...)
	argv = append(argv, b.program, "--socket", b.sockPath(), "--nonce", nonce, "--ready", b.readyPath())
	quoted := make([]string, len(argv))
	for i, s := range argv {
		quoted[i] = shellQuote(s)
	}
	return "#!/bin/sh\nset +e\n" + strings.Join(quoted, " ") + " > " + shellQuote(b.outPath()) + " 2>&1 &\n" +
		"child=$!\n" +
		"printf '%s' \"$child\" > " + shellQuote(b.pidPath()) + "\n" +
		"wait \"$child\"\n" +
		"printf '%s' $? > " + shellQuote(b.codePath()) + "\n"
}

// waitReady waits for the bridge's ready file, and fails with the program's own
// words when it exits first.
func (b *CodeBridge) waitReady(ctx context.Context) error {
	deadline := time.Now().Add(bridgeStartGrace)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		if fileExists(b.readyPath()) {
			return nil
		}
		if fileExists(b.codePath()) {
			code, _ := os.ReadFile(b.codePath())
			out, _ := os.ReadFile(b.outPath())
			return fmt.Errorf("bridge: the program exited (%s): %s",
				strings.TrimSpace(string(code)), strings.TrimSpace(clip(string(out), 400)))
		}
		if ctx.Err() != nil {
			return fmt.Errorf("bridge: start: %w", ctx.Err())
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("bridge: the program said nothing within %s", bridgeStartGrace)
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

// abort sends ctrl-c into the pane, stops the program and forgets the adoption,
// so the next job starts a fresh bridge.
//
// The program is a background job of the pane's shell, so the pane's ctrl-c
// does not reach it. The pid the launcher recorded is the one that does.
func (b *CodeBridge) abort() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = b.panes.Interrupt(ctx)

	if st, ok := b.readState(); ok && b.alive(st.PID) {
		_ = pidsig.Signal(st.PID, syscall.SIGINT)
		for start := time.Now(); time.Since(start) < bridgeAbortGrace; {
			if !b.alive(st.PID) {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if b.alive(st.PID) {
			_ = pidsig.Signal(st.PID, syscall.SIGKILL)
		}
	}
	_ = os.Remove(b.statePath())
	_ = os.Remove(b.readyPath())
}

// alive reports whether a process exists.
func (b *CodeBridge) alive(pid int) bool {
	return pidsig.Alive(pid)
}

// bridgeRuntime resolves the interpreter for the program: node first, then
// deno, which is the same JS runtime the run tool already drives.
func bridgeRuntime(look func(string) (string, error)) (string, []string, error) {
	if path, err := look("node"); err == nil {
		return path, nil, nil
	}
	if path, err := look("deno"); err == nil {
		return path, []string{"run"}, nil
	}
	return "", nil, errors.New("bridge: no node or deno on PATH")
}

// bridgeSession names the session's work directory. A socket path is bounded by
// the kernel, so a long session name keeps a short hash of itself.
func bridgeSession(id string) string {
	name := mcpIdent(id)
	if len(name) <= 32 {
		return name
	}
	sum := sha256.Sum256([]byte(id))
	return name[:24] + "-" + hex.EncodeToString(sum[:4])
}

// randomNonce is 16 random bytes in hex: the job's proof that sin is asking,
// and the run's proof that a request comes from the session's own user. The
// prefix names the caller in the error.
func randomNonce(prefix string) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("%s: nonce: %w", prefix, err)
	}
	return hex.EncodeToString(b), nil
}

// readBridgeFrame reads one JSON line, bounded: a runaway script cannot grow
// the harness's memory through its own frame.
func readBridgeFrame(r *bufio.Reader) (bridgeFrame, error) {
	var frame bridgeFrame
	line, err := readBoundedLine(r, bridgeFrameCap)
	if err != nil {
		return frame, err
	}
	if err := json.Unmarshal(line, &frame); err != nil {
		return frame, fmt.Errorf("unreadable frame: %w", err)
	}
	return frame, nil
}

// readBoundedLine reads up to the newline, refusing a line past the cap before
// it is buffered whole. The bridge and the pool each name their own cap.
func readBoundedLine(r *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		line = append(line, chunk...)
		if len(line) > limit {
			return nil, fmt.Errorf("frame of over %d bytes", limit)
		}
		switch {
		case err == bufio.ErrBufferFull:
			continue
		case err != nil:
			return nil, err
		}
		return line, nil
	}
}

// writeJSONLine writes one value as one JSON line. The bridge frame and the
// pool reply are both one line each way.
func writeJSONLine(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// Session-recorded paths. They all live in the session's work directory, which
// is regenerable state.

func (b *CodeBridge) sockPath() string   { return filepath.Join(b.work, "bridge.sock") }
func (b *CodeBridge) readyPath() string  { return filepath.Join(b.work, "ready") }
func (b *CodeBridge) pidPath() string    { return filepath.Join(b.work, "pid") }
func (b *CodeBridge) outPath() string    { return filepath.Join(b.work, "out") }
func (b *CodeBridge) codePath() string   { return filepath.Join(b.work, "code") }
func (b *CodeBridge) statePath() string  { return filepath.Join(b.work, "state.json") }
func (b *CodeBridge) scriptPath() string { return filepath.Join(b.work, "start.sh") }

// readState reads the adoption record.
func (b *CodeBridge) readState() (bridgeState, bool) {
	var st bridgeState
	raw, err := os.ReadFile(b.statePath())
	if err != nil || json.Unmarshal(raw, &st) != nil {
		return st, false
	}
	return st, true
}

// writeState records the adoption, so the next sin process adopts this bridge.
func (b *CodeBridge) writeState(st bridgeState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := os.WriteFile(b.statePath(), raw, 0o600); err != nil {
		return fmt.Errorf("bridge: %w", err)
	}
	return nil
}

// readPID reads the launcher's pid file.
func readPID(path string) (int, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("bridge: %w", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("bridge: the pid file says %q", strings.TrimSpace(string(raw)))
	}
	return pid, nil
}
