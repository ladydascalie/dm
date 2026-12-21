package cli

// The MCP pool verb: one host per dm session, shared by every sin pane in it.
// `dm mcp serve` runs the host in the foreground, `ensure` starts it detached,
// `status` reports what it holds and `stop` signals it.
//
// The host lives in internal/sin (NewMCPPool, Run, MCPPoolServed,
// MCPPoolNonceAt). Its wire is defined there as well: one JSON line each way,
// a nonce, a server name and a method. The status verb reads the tool counts
// over that socket and never dials a server itself, because a fresh local dial
// is exactly the cost the pool exists to remove.
//
// A pid file beside the socket names the host, so stop can signal it. The
// detached start writes it, and a foreground start writes it too.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"dm/internal/browser"
	"dm/internal/clidoc"
	"dm/internal/paths"
	"dm/internal/sin"
)

const (
	// mcpPIDName names the host's pid beside its socket, so stop can signal it.
	mcpPIDName = "mcp.pid"
	// mcpLogName takes the detached host's stdout and stderr, so a start that
	// fails says why after the pane that asked is gone.
	mcpLogName = "mcp.log"
	// mcpEnsureWait bounds how long ensure waits for the host to answer. A
	// second ensure must find it answering, or it would start a second host.
	mcpEnsureWait = 10 * time.Second
	// mcpStopWait bounds how long stop waits for a signalled host before it is
	// killed.
	mcpStopWait = 5 * time.Second
	// mcpDialWait bounds the connect to the host's socket. A unix connect is
	// local: it finds the listener now or never, so waiting longer cannot make
	// a dead socket answer.
	mcpDialWait = 1 * time.Second
	// mcpAnswerWait bounds the wait for the host's answer after the connection
	// is made. The host may dial a server it has not opened yet, and that
	// server has its own timeout, so this bound is the long one.
	mcpAnswerWait = 60 * time.Second
	// mcpFrameCap bounds one reply line, so a runaway reply cannot exhaust the
	// verb's memory.
	mcpFrameCap = 1 << 20
	// mcpMethodToolsList is the one method status asks. The wire is the host's;
	// internal/sin/mcp_pool.go owns the names.
	mcpMethodToolsList = "tools/list"
	// mcpClaimPoll is how often the claim looks for the host's nonce.
	mcpClaimPoll = 20 * time.Millisecond
	// mcpClaimWait bounds the claim. The host writes its nonce right after it
	// listens, so a claim that has not seen one by now has no socket to record
	// and gives up without a pid file. The bound is the claim's own, so a
	// release never waits on a nonce that never comes.
	mcpClaimWait = 2 * time.Second
)

// runMCPVerb is the mcp group's front door. The first word is a subverb; the
// bare group prints its subcommands, the way dm dev and dm secret do.
func runMCPVerb(root string, args []string) error {
	if len(args) == 0 {
		fmt.Print(clidoc.MCPSubcommands())
		return nil
	}
	first := args[0]
	if first == "help" || first == "-h" || first == "--help" {
		fmt.Print(clidoc.MCPSubcommands())
		return nil
	}
	if clidoc.VerbFlags("mcp "+first) == nil {
		return fmt.Errorf("mcp: unknown verb %q", first)
	}
	c := newFlagsAt(root, "mcp")
	if err := c.parse(args); err != nil {
		return err
	}
	return mcpVerb(c)
}

// mcpVerb dispatches one subverb. The parse has already resolved the session.
func mcpVerb(c *cmdFlags) error {
	switch c.args[0] {
	case "serve":
		return mcpServe(c)
	case "ensure":
		return mcpEnsure(c)
	case "status":
		return mcpStatus(c)
	case "stop":
		return mcpStop(c)
	case "login":
		return mcpLogin(c)
	case "logout":
		return mcpLogout(c)
	}
	return fmt.Errorf("mcp: unknown verb %q", c.args[0])
}

// mcpServe runs the host in the foreground, so a pane can carry it. The socket
// appears as soon as the host listens, and the host leaves when its session's
// lock goes.
func mcpServe(c *cmdFlags) error {
	if err := c.extraArg(1); err != nil {
		return err
	}
	if err := mcpSessionLive(c.root, c.session); err != nil {
		return err
	}
	pool, err := sin.NewMCPPool(c.session)
	if err != nil {
		return err
	}
	dir := paths.SessionDirAt(c.root, c.session)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("mcp serve: %w", err)
	}
	// The pid is recorded once this run's socket answers, and removed on the
	// way out, so stop never signals a process that is gone.
	release := mcpClaimPID(c.root, c.session)
	defer release()
	return pool.Run(context.Background())
}

// mcpEnsure starts the host detached, and only when the socket is absent or
// dead. It waits for the socket to answer before it returns, so a second ensure
// is a no-op and the operator learns at once when the start failed.
func mcpEnsure(c *cmdFlags) error {
	if err := c.extraArg(1); err != nil {
		return err
	}
	root, session := c.root, c.session
	sock := paths.MCPSockAt(root, session)
	dir := paths.SessionDirAt(root, session)
	logPath := filepath.Join(dir, mcpLogName)
	// A host that answers and is recorded needs nothing, so the second ensure
	// is a no-op.
	if mcpServing(root, session) {
		fmt.Println(sock)
		return nil
	}
	// waited stays nil when nothing was started: a nil channel never fires.
	var waited <-chan error
	if !sin.MCPPoolServed(root, session) {
		if err := mcpSessionLive(root, session); err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("mcp ensure: %w", err)
		}
		exe, err := os.Executable()
		if err != nil {
			return fmt.Errorf("mcp ensure: %w", err)
		}
		logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return fmt.Errorf("mcp ensure: %w", err)
		}
		defer func() { _ = logf.Close() }()
		// Detached: its own session, no terminal, and its output to a file under
		// the session dir. Nobody waits for it, so it outlives this command.
		cmd := exec.Command(exe, "mcp", "serve", "-s", session)
		cmd.Env = os.Environ()
		cmd.Stdout = logf
		cmd.Stderr = logf
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("mcp ensure: %w", err)
		}
		exit := make(chan error, 1)
		go func() { exit <- cmd.Wait() }()
		waited = exit
	}
	// The host is up when its socket answers and its pid is recorded. Waiting
	// for both makes the next ensure a no-op and gives stop a pid to signal.
	deadline := time.Now().Add(mcpEnsureWait)
	for {
		if mcpServing(root, session) {
			fmt.Println(sock)
			return nil
		}
		select {
		case err := <-waited:
			return fmt.Errorf("mcp ensure: the host exited: %v%s", errorOrExit(err), mcpLogNote(logPath))
		default:
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("mcp ensure: the host did not answer %s within %s%s", sock, mcpEnsureWait, mcpLogNote(logPath))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// mcpServing reports whether the session's host answers and has recorded its
// pid, which is the state ensure leaves and stop needs.
func mcpServing(root, session string) bool {
	if !sin.MCPPoolServed(root, session) {
		return false
	}
	return pidAlive(filepath.Join(paths.SessionDirAt(root, session), mcpPIDName))
}

// mcpStop signals the host, waits for it to go, and removes what a hard stop
// left behind. A session nobody serves is said plainly, not as an error.
func mcpStop(c *cmdFlags) error {
	if err := c.extraArg(1); err != nil {
		return err
	}
	root, session := c.root, c.session
	sock := paths.MCPSockAt(root, session)
	pidPath := filepath.Join(paths.SessionDirAt(root, session), mcpPIDName)
	if !sin.MCPPoolServed(root, session) {
		// A killed host leaves its socket and pid files. Removing them is the
		// same clean-up a stop does, so the next ensure starts from nothing.
		_ = os.Remove(sock)
		_ = os.Remove(pidPath)
		fmt.Printf("no MCP pool is serving session %q; nothing to stop\n", session)
		return nil
	}
	pid, err := readPID(pidPath)
	if err != nil || !pidAlive(pidPath) {
		return fmt.Errorf("mcp stop: session %q is served at %s but no live pid is recorded in %s", session, sock, pidPath)
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		return fmt.Errorf("mcp stop: %w", err)
	}
	if !mcpGoneWithin(pid, mcpStopWait) {
		// The polite stop was ignored, so the process goes anyway.
		_ = syscall.Kill(pid, syscall.SIGKILL)
		if !mcpGoneWithin(pid, mcpStopWait) {
			return fmt.Errorf("mcp stop: pid %d survived SIGKILL", pid)
		}
	}
	// A host that stopped on SIGTERM removed these itself. This clears what a
	// hard kill left, and costs nothing when it is already gone.
	_ = os.Remove(sock)
	_ = os.Remove(pidPath)
	fmt.Printf("stopped the MCP pool for session %q (pid %d)\n", session, pid)
	return nil
}

// mcpStatusReport is what status prints, and what --json carries.
type mcpStatusReport struct {
	Session string            `json:"session"`
	Socket  string            `json:"socket"`
	Served  bool              `json:"served"`
	PID     int               `json:"pid,omitempty"`
	Servers []mcpServerStatus `json:"servers"`
	Error   string            `json:"error,omitempty"`
}

// mcpServerStatus is one server and the tool count the host reported for it.
type mcpServerStatus struct {
	Name  string `json:"name"`
	Tools int    `json:"tools"`
	Error string `json:"error,omitempty"`
}

// mcpStatus prints the session, the socket, whether it is served, and each
// enabled server with the tool count the host lists. No local dial happens
// here: a count that needs a new server process would defeat the pool.
func mcpStatus(c *cmdFlags) error {
	if err := c.extraArg(1); err != nil {
		return err
	}
	root, session := c.root, c.session
	rep := mcpStatusReport{Session: session, Socket: paths.MCPSockAt(root, session)}
	rep.Served = sin.MCPPoolServed(root, session)
	cfg, err := sin.LoadMCP()
	if err != nil {
		return fmt.Errorf("mcp status: %w", err)
	}
	for _, s := range cfg.Servers {
		if !s.Enabled {
			continue
		}
		rep.Servers = append(rep.Servers, mcpServerStatus{Name: s.Name})
	}
	if rep.Served {
		if pid, pidErr := readPID(filepath.Join(paths.SessionDirAt(root, session), mcpPIDName)); pidErr == nil {
			rep.PID = pid
		}
		if probeErr := mcpProbeTools(root, session, rep.Servers); probeErr != nil {
			rep.Error = probeErr.Error()
		}
	}
	if c.jsonOut {
		b, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(b))
		return nil
	}
	out := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(out, "session\t%s\n", rep.Session)
	fmt.Fprintf(out, "socket\t%s\n", rep.Socket)
	fmt.Fprintf(out, "served\t%s\n", yn(rep.Served))
	if rep.PID > 0 && rep.Served {
		fmt.Fprintf(out, "pid\t%d\n", rep.PID)
	}
	if rep.Error != "" {
		fmt.Fprintf(out, "probe\t%s\n", rep.Error)
	}
	if len(rep.Servers) == 0 {
		fmt.Fprintf(out, "\nno MCP server is enabled in %s\n", cfg.File)
		return out.Flush()
	}
	fmt.Fprintf(out, "\nserver\ttools\n")
	for _, s := range rep.Servers {
		switch {
		case s.Error != "":
			fmt.Fprintf(out, "%s\t-\t%s\n", s.Name, s.Error)
		case rep.Served:
			fmt.Fprintf(out, "%s\t%d\n", s.Name, s.Tools)
		default:
			fmt.Fprintf(out, "%s\t-\n", s.Name)
		}
	}
	return out.Flush()
}

// mcpProbeTools fills each server's tool count from the host. One connection
// carries every request, because the host answers one at a time on it.
func mcpProbeTools(root, session string, servers []mcpServerStatus) error {
	conn, err := dialMCPHost(root, session)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	for i := range servers {
		tools, err := conn.tools(servers[i].Name)
		if err != nil {
			servers[i].Error = err.Error()
			continue
		}
		servers[i].Tools = tools
	}
	return nil
}

// mcpHostConn is the verb's side of the pool wire: one connection, one request
// line and one reply line at a time, the shape internal/sin/mcp_pool.go serves.
type mcpHostConn struct {
	conn   net.Conn
	reader *bufio.Reader
	nonce  string
}

// dialMCPHost opens the session's pool for a probe. A missing nonce means no
// host published itself, so the error names the session rather than the file.
func dialMCPHost(root, session string) (*mcpHostConn, error) {
	nonce, err := sin.MCPPoolNonceAt(root, session)
	if err != nil {
		return nil, fmt.Errorf("mcp status: session %q published no nonce", session)
	}
	conn, err := net.DialTimeout("unix", paths.MCPSockAt(root, session), mcpDialWait)
	if err != nil {
		return nil, fmt.Errorf("mcp status: %w", err)
	}
	return &mcpHostConn{conn: conn, reader: bufio.NewReader(conn), nonce: nonce}, nil
}

// Close closes the probe's connection. The host and its servers stay.
func (h *mcpHostConn) Close() error { return h.conn.Close() }

// tools asks the host for one server's tools and counts them.
func (h *mcpHostConn) tools(server string) (int, error) {
	line, err := json.Marshal(map[string]any{
		"nonce":  h.nonce,
		"server": server,
		"method": mcpMethodToolsList,
	})
	if err != nil {
		return 0, err
	}
	if err := h.conn.SetDeadline(time.Now().Add(mcpAnswerWait)); err != nil {
		return 0, err
	}
	if _, err := h.conn.Write(append(line, '\n')); err != nil {
		return 0, fmt.Errorf("mcp status: %s: %w", server, err)
	}
	replyLine, err := h.readLine()
	if err != nil {
		return 0, fmt.Errorf("mcp status: %s: %w", server, err)
	}
	var reply struct {
		Result struct {
			Tools []json.RawMessage `json:"tools"`
		} `json:"result"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(replyLine, &reply); err != nil {
		return 0, fmt.Errorf("mcp status: %s: %w", server, err)
	}
	if reply.Error != "" {
		return 0, errors.New(reply.Error)
	}
	return len(reply.Result.Tools), nil
}

// readLine reads one bounded reply line.
func (h *mcpHostConn) readLine() ([]byte, error) {
	line, err := h.reader.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return nil, err
	}
	if len(line) > mcpFrameCap {
		return nil, fmt.Errorf("reply of over %d bytes", mcpFrameCap)
	}
	return line, nil
}

// mcpClaimPID records this process as the session's host once its socket
// answers, and hands back the release that removes the record. The claim runs
// beside the host, so serve never waits for it, but the release joins it: the
// write has landed or been given up before the release reads the file, so a
// release can never race a write into existence. A pid file that names a live
// process is another host's and is left alone.
func mcpClaimPID(root, session string) func() {
	path := filepath.Join(paths.SessionDirAt(root, session), mcpPIDName)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(mcpClaimPoll)
		defer tick.Stop()
		deadline := time.Now().Add(mcpClaimWait)
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			// Stop is read again after a tick, so a release does not wait a
			// whole poll for a claim with nothing to do.
			select {
			case <-stop:
				return
			default:
			}
			if time.Now().After(deadline) {
				return
			}
			// The nonce is written after the listener, so it is the proof that
			// this run is the one serving.
			if _, err := sin.MCPPoolNonceAt(root, session); err != nil {
				continue
			}
			if have, err := readPID(path); err == nil && mcpProcessAlive(have) {
				return
			}
			_ = os.WriteFile(path, []byte(strconv.Itoa(os.Getpid())), 0o600)
			return
		}
	}()
	return func() {
		// Closing stop makes a claim still waiting for the nonce give up, and
		// done makes a claim already writing finish, before the read below. A
		// write that is in flight lands on the file this release then reads,
		// never after it.
		close(stop)
		<-done
		if pid, err := readPID(path); err == nil && pid == os.Getpid() {
			_ = os.Remove(path)
		}
	}
}

// mcpSessionLive refuses a session nobody holds: the host leaves when its
// session's lock goes, so a host started for a dead session would answer once
// and vanish.
func mcpSessionLive(root, session string) error {
	held, err := paths.SessionLockHeld(root, session)
	if err != nil {
		return fmt.Errorf("mcp: session %q: %w", session, err)
	}
	if !held {
		return fmt.Errorf("mcp: session %q is not live: start it with dm new, or attach to it", session)
	}
	return nil
}

// mcpGoneWithin polls a pid until it is gone or wait runs out.
func mcpGoneWithin(pid int, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for {
		if !mcpProcessAlive(pid) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// mcpProcessAlive reports whether a pid exists. Only ESRCH settles it, so a
// pid this process may not signal still counts as alive.
func mcpProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// mcpLogNote names the start's log and repeats its last lines, so a failure
// says what the host said instead of only that it died.
func mcpLogNote(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "; see " + path
	}
	rows := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(rows) > 3 {
		rows = rows[len(rows)-3:]
	}
	tail := strings.TrimSpace(strings.Join(rows, "\n"))
	if tail == "" {
		return "; see " + path
	}
	return "; see " + path + ": " + tail
}

// errorOrExit returns the wait error or the exit code's own name, so a host
// that exited without an error still reads as a start that failed.
func errorOrExit(err error) error {
	if err != nil {
		return err
	}
	return errors.New("exit 0 without a socket")
}

// yn prints a yes or a no, so a report line reads as a sentence.
func yn(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

// mcpLogin signs one server in: it loads sin's MCP file, finds the server, and
// runs the authorization code flow against its authorization server. A server
// with no oauth block and a stdio server are refused by name. The browser is
// opened unless --no-browser is given; the printed URL is the fallback either
// way.
func mcpLogin(c *cmdFlags) error {
	if len(c.args) < 2 {
		return errors.New("mcp login: a server name is required")
	}
	if err := c.extraArg(2); err != nil {
		return err
	}
	name := c.args[1]
	s, err := mcpServerNamed(name)
	if err != nil {
		return err
	}
	opts := sin.MCPLoginOptions{Out: os.Stdout, Timeout: c.timeout}
	if !c.noBrowser {
		opts.OpenBrowser = browser.Open
	}
	if err := sin.MCPOAuthLogin(context.Background(), s, opts); err != nil {
		return err
	}
	return nil
}

// mcpLogout drops one server's stored credential and says so. A server with no
// credential is a success with a message: a logout has nothing to undo.
func mcpLogout(c *cmdFlags) error {
	if len(c.args) < 2 {
		return errors.New("mcp logout: a server name is required")
	}
	if err := c.extraArg(2); err != nil {
		return err
	}
	name := c.args[1]
	s, err := mcpServerNamed(name)
	if err != nil {
		return err
	}
	had := sin.MCPOAuthSignedIn(s)
	if err := sin.MCPOAuthLogout(s); err != nil {
		return err
	}
	if had {
		fmt.Printf("signed out of %s\n", name)
		return nil
	}
	fmt.Printf("no stored sign-in for %s; nothing to remove\n", name)
	return nil
}

// mcpServerNamed reads sin's MCP file and returns one server by name, with the
// refusals a sign-in door owes: an unknown name, a stdio server and a server
// with no oauth block are each said plainly.
func mcpServerNamed(name string) (sin.MCPServer, error) {
	cfg, err := sin.LoadMCP()
	if err != nil {
		return sin.MCPServer{}, fmt.Errorf("mcp: %w", err)
	}
	s, ok := sin.FindMCPServer(cfg, name)
	if !ok {
		return sin.MCPServer{}, fmt.Errorf("mcp: no server %q in %s", name, cfg.File)
	}
	if s.Command != "" || s.URL == "" {
		return sin.MCPServer{}, fmt.Errorf("mcp: server %q speaks stdio: oauth is HTTP only", name)
	}
	if s.OAuth == nil {
		return sin.MCPServer{}, fmt.Errorf("mcp: server %q has no oauth block: add one to %s", name, cfg.File)
	}
	return s, nil
}
