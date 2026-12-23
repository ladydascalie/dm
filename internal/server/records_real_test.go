package server

// The record lane against a real pane: a real daemon process, a real pty, a real
// shell and a real session socket. The other relay tests stand a fake pane behind
// the socket, which is the right shape for the relay's own bookkeeping and blind
// to everything about the pane's emitter: a fake answers record-sub by script. A
// lane that only works against a scripted pane is exactly the failure this file
// exists to catch.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"dm/internal/box"
	"dm/internal/pane"
	"dm/internal/paths"
	"dm/internal/pidsig"
	"dm/internal/session"
	"dm/internal/testutil"
	"dm/internal/viewer"
	"dm/internal/wire"
)

// TestRealPaneDaemonHelper is the child of startRealPane: it runs the pane
// daemon's own process loop for the flags it was handed. It skips when there is
// no work, so the suite never runs it twice.
func TestRealPaneDaemonHelper(t *testing.T) {
	raw := os.Getenv("DM_TEST_PANE_ARGS")
	if raw == "" {
		t.Skip("helper: only the daemon's child process runs it")
	}
	var args []string
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		t.Fatalf("DM_TEST_PANE_ARGS: %v", err)
	}
	if err := pane.Run(args); err != nil {
		t.Fatalf("pane.Run: %v", err)
	}
}

// startRealPane starts one real pane daemon in a child process, running a real
// shell on a real pty, and returns once its socket answers.
func startRealPane(t *testing.T, root, name, id string, cols, rows int) {
	t.Helper()
	args := []string{
		"--id", id, "--session", name, "--cwd", root,
		"--shell", "/bin/sh",
		"--cols", strconv.Itoa(cols), "--rows", strconv.Itoa(rows),
		"--history", "262144",
	}
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestRealPaneDaemonHelper$")
	cmd.Env = append(withoutEnvVar(os.Environ(), "DM_TEST_PANE_ARGS"),
		"DM_STATE="+root, "DM_TEST_PANE_ARGS="+string(raw))
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the pane daemon: %v", err)
	}
	done := make(chan struct{}, 1)
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		// The daemon's own handler closes the pty, which hangs the shell up.
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		if t.Failed() {
			t.Logf("pane daemon output:\n%s", out.String())
		}
	})
	// The socket file appears when the daemon listens, so its presence is the
	// ready signal. Dialling before that would send ensurePane down its spawn
	// path, which is a second daemon for one pane.
	sock := paths.PaneSockAt(root, name, id)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(sock); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the pane daemon never listened on %s, output:\n%s", sock, out.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// withoutEnvVar drops one key from an environment, so a child sees only the
// value the test gives it.
func withoutEnvVar(env []string, key string) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		if strings.HasPrefix(e, key+"=") {
			continue
		}
		out = append(out, e)
	}
	return out
}

// realPaneServer is a server over a real session state with one real pane daemon
// behind the socket, adopted and watched the way a spawned pane is.
func realPaneServer(t *testing.T, name string, cols, rows int) (*server, string) {
	t.Helper()
	// The root is removed by this fixture, not by t.TempDir: the server writes
	// its state file on every change and keeps background goroutines running past
	// the test, so a strict RemoveAll races the last save.
	root, err := os.MkdirTemp("", "dmreal")
	if err != nil {
		t.Fatal(err)
	}
	var (
		srv *server
		id  string
	)
	t.Cleanup(func() {
		if srv != nil && id != "" {
			srv.mu.Lock()
			pc := srv.panes[id]
			srv.mu.Unlock()
			if pc != nil {
				_ = pc.c.Close()
			}
		}
		// Let the last state save land before the directory goes.
		time.Sleep(200 * time.Millisecond)
		_ = os.RemoveAll(root)
	})
	t.Setenv("DM_STATE", root)
	st := session.NewStateAt(root, name)
	pid := testutil.RootPane(st)
	st.Panes[pid].Shell = "/bin/sh"
	st.Panes[pid].Cols, st.Panes[pid].Rows = cols, rows
	startRealPane(t, root, name, pid, cols, rows)

	srv = railServer(st)
	srv.watches = map[boxWatchKey]box.Watch{}
	// A server built without Run holds no lock, so its last pane's exit would end
	// the session by exiting the process. The seam keeps the test alive to read
	// what came before it.
	srv.exit = func(int) {}
	if err := srv.ensurePane(pid); err != nil {
		t.Fatalf("adopt the real pane: %v", err)
	}
	startWatcher(t, srv, pid)
	id = pid
	return srv, pid
}

// collectRecords reads record frames until keep holds or the wait runs out, and
// returns every record frame it read with whether keep ever did.
func collectRecords(t *testing.T, c net.Conn, wait time.Duration, keep func(wire.Msg) bool) ([]wire.Msg, bool) {
	t.Helper()
	var got []wire.Msg
	deadline := time.Now().Add(wait)
	for {
		for _, m := range got {
			if keep(m) {
				return got, true
			}
		}
		if time.Now().After(deadline) {
			return got, false
		}
		_ = c.SetReadDeadline(deadline)
		m, err := wire.ReadMsg(c)
		if err != nil {
			return got, false
		}
		if m.Type == "record" && len(m.Rec) > 0 {
			got = append(got, m)
		}
	}
}

// recType is one record frame's t.
func recType(t *testing.T, m wire.Msg) string {
	t.Helper()
	var head struct {
		T string `json:"t"`
	}
	if err := json.Unmarshal(m.Rec, &head); err != nil {
		t.Fatalf("decode %s: %v", m.Rec, err)
	}
	return head.T
}

// recText is the span text one record frame carries, joined. A record whose s is
// not spans, such as a styles table, carries no text.
func recText(t *testing.T, m wire.Msg) string {
	t.Helper()
	var body struct {
		S json.RawMessage `json:"s"`
	}
	if err := json.Unmarshal(m.Rec, &body); err != nil {
		t.Fatalf("decode %s: %v", m.Rec, err)
	}
	var spans [][2]json.RawMessage
	if err := json.Unmarshal(body.S, &spans); err != nil {
		return ""
	}
	var b strings.Builder
	for _, span := range spans {
		var text string
		if err := json.Unmarshal(span[1], &text); err != nil {
			continue
		}
		b.WriteString(text)
	}
	return b.String()
}

// short cuts a row's text for a failure message.
func short(s string) string {
	if len(s) <= 120 {
		return s
	}
	return s[:117] + "..."
}

// recDigest names what a stream carried, so a timeout says what arrived instead of
// only that something did not: every record's type and pane, then the text of the
// lines it did carry.
func recDigest(t *testing.T, got []wire.Msg) string {
	t.Helper()
	counts := map[string]int{}
	var keys []string
	var rows []string
	for _, m := range got {
		key := fmt.Sprintf("%s(%s)", recType(t, m), m.Target)
		if counts[key] == 0 {
			keys = append(keys, key)
		}
		counts[key]++
		if typ := recType(t, m); typ == "line" || typ == "update" {
			if text := recText(t, m); text != "" {
				rows = append(rows, fmt.Sprintf("%s(%s) %q", typ, m.Target, short(text)))
			}
		}
	}
	sort.Strings(keys)
	var b strings.Builder
	fmt.Fprintf(&b, "%d records received:", len(got))
	for _, k := range keys {
		fmt.Fprintf(&b, " %s x%d", k, counts[k])
	}
	if len(rows) > 0 {
		if len(rows) > 8 {
			rows = rows[len(rows)-8:]
		}
		b.WriteString("\n  last lines:")
		for _, row := range rows {
			b.WriteString("\n  " + row)
		}
	}
	return b.String()
}

// waitLines waits until every pane in panes has sent its own lines record, so a
// command typed after this point can only come back in the log and never
// inside a screen snapshot.
func waitLines(t *testing.T, c net.Conn, panes []string, wait time.Duration) []wire.Msg {
	t.Helper()
	seen := map[string]bool{}
	got, ok := collectRecords(t, c, wait, func(m wire.Msg) bool {
		if recType(t, m) == "lines" && m.Target != "" {
			seen[m.Target] = true
		}
		for _, pane := range panes {
			if !seen[pane] {
				return false
			}
		}
		return true
	})
	if !ok {
		var missing []string
		for _, pane := range panes {
			if !seen[pane] {
				missing = append(missing, pane)
			}
		}
		t.Fatalf("no lines record from pane(s) %v in %s. %s", missing, wait, recDigest(t, got))
	}
	return got
}

// recCarriesMarker reports whether a record the log carries has the marker in
// its text. A line record and an update both count: the pty cuts its output
// wherever it likes, so a row the log first saw as "MARKER-SLO" grows into
// "MARKER-SLOW" by an update, and the row's text in the log is the update's.
func recCarriesMarker(t *testing.T, m wire.Msg, marker string) bool {
	t.Helper()
	if typ := recType(t, m); typ != "line" && typ != "update" {
		return false
	}
	return strings.Contains(recText(t, m), marker)
}

// requireLine waits for the log to carry marker, in a line record or an update
// of one, and fails naming what did arrive when none does. There is no retype: a
// command the lane lost is a failure, not something to type again.
func requireLine(t *testing.T, c net.Conn, got []wire.Msg, marker string, wait time.Duration) []wire.Msg {
	t.Helper()
	more, ok := collectRecords(t, c, wait, func(m wire.Msg) bool {
		return recCarriesMarker(t, m, marker)
	})
	got = append(got, more...)
	if !ok {
		t.Fatalf("no line or update record carrying %q in %s. %s", marker, wait, recDigest(t, got))
	}
	return got
}

// TestRecordLaneAgainstARealPane proves the lane end to end: a real pane daemon
// with a real shell on a real pty, a record subscription over the session socket,
// a quiet gap, then a typed command whose output must arrive in the log.
//
// The gap is the part a fake pane cannot test. A shell says nothing for two
// seconds between its prompt and the next command, and a bound left on the stream
// conn ends the lane in that silence while every fake-pane test stays green.
func TestRecordLaneAgainstARealPane(t *testing.T) {
	s, id := realPaneServer(t, "realrecs", 100, 30)

	srv, cli := unixPair(t)
	go s.serve(srv)
	t.Cleanup(func() { _ = cli.Close() })
	// A viewer with input rights: this client subscribes to records and types the
	// command, which is what dm watch's consumer does beside dm write-to.
	if err := wire.WriteMsg(cli, wire.Msg{Type: "attach", Cols: 100, Rows: 30, Role: wire.RoleViewer, Input: true}); err != nil {
		t.Fatalf("attach: %v", err)
	}
	// The attach picture names the session's panes, then the record subscription
	// arrives.
	panes := readSnapshot(t, cli)
	if err := wire.WriteMsg(cli, wire.Msg{Type: "req", Action: "record-sub", ID: 1}); err != nil {
		t.Fatalf("record-sub: %v", err)
	}
	// Strict by order, not patient by retry: every pane's own lines record arrives
	// before the command is typed, so the marker can only come back as a line
	// record and never inside a screen snapshot.
	got := waitLines(t, cli, panes, 60*time.Second)

	// The pane is quiet now, the way a shell at a prompt is. A bound left on the
	// stream conn ends the lane here.
	time.Sleep(2 * time.Second)

	if err := wire.WriteMsg(cli, wire.Msg{Type: "req", Action: "write-to", Target: id, Msg: "echo MARKER-REAL", Enter: true, ID: 2}); err != nil {
		t.Fatalf("write-to: %v", err)
	}
	waitReply(t, cli, 2)
	got = requireLine(t, cli, got, "MARKER-REAL", 60*time.Second)
	for _, m := range got {
		if m.Target != id {
			t.Errorf("a record names pane %q, want %q", m.Target, id)
		}
	}
	t.Logf("the lane delivered %d records, the marker in the log", len(got))

	// A spurious pane exit: the server loses the pane's control conn from its
	// books, and the record conn dies under it while the daemon keeps running. The
	// lane must re-dial the daemon and subscribe again, because the record conn is
	// the server's own subscription to the daemon's socket. A lane that waits on
	// the control conn goes silent here for good.
	s.mu.Lock()
	delete(s.panes, id)
	rc := s.recPanes[id]
	var drop net.Conn
	if rc != nil {
		drop = rc.c
	}
	s.mu.Unlock()
	if drop != nil {
		_ = drop.Close()
	}
	// The re-subscription's lines record for every pane, before the next write.
	got = waitLines(t, cli, panes, 60*time.Second)

	// The next command re-adopts the pane and lands in the same shell, and its
	// output reaches the client over the re-subscribed conn.
	if err := wire.WriteMsg(cli, wire.Msg{Type: "req", Action: "write-to", Target: id, Msg: "echo MARKER-AFTER", Enter: true, ID: 3}); err != nil {
		t.Fatalf("write-to after the pane was forgotten: %v", err)
	}
	waitReply(t, cli, 3)
	requireLine(t, cli, got, "MARKER-AFTER", 60*time.Second)
}

// waitReply reads frames until the reply to id arrives and fails on a refusal.
func waitReply(t *testing.T, c net.Conn, id int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		_ = c.SetReadDeadline(deadline)
		m, err := wire.ReadMsg(c)
		if err != nil {
			t.Fatalf("the reply to %d: %v", id, err)
		}
		if m.Type == "resp" && m.ID == id {
			if !m.OK {
				t.Fatalf("the request %d was refused: %s", id, m.Error)
			}
			return
		}
	}
}

// readSnapshot waits for the attach picture and returns every pane the session
// names, so a test waits for the session it was given and not for the fixture it
// built.
func readSnapshot(t *testing.T, c net.Conn) []string {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		_ = c.SetReadDeadline(deadline)
		m, err := wire.ReadMsg(c)
		if err != nil {
			t.Fatalf("the attach picture: %v", err)
		}
		if m.Type != "snapshot" || m.Snap == nil {
			continue
		}
		var panes []string
		seen := map[string]bool{}
		add := func(id string) {
			if id != "" && !seen[id] {
				seen[id] = true
				panes = append(panes, id)
			}
		}
		for _, p := range m.Snap.Panes {
			add(p.ID)
		}
		for _, p := range m.Snap.All {
			add(p.ID)
		}
		if len(panes) == 0 {
			t.Fatal("the session snapshot names no pane")
		}
		return panes
	}
}

// TestRecordLaneThroughTheViewer is the gate at the consumer: the real viewer, over
// a real session socket, with a real pane daemon and a real shell. It is strict by
// order: every pane's own lines record arrives before the command is typed, so the
// marker can only come back in the log, and the command is typed once.
func TestRecordLaneThroughTheViewer(t *testing.T) {
	name := "realviewer"
	s, id := realPaneServer(t, name, 100, 30)

	// A real listener on the session socket, served by the real serve loop.
	sock := s.st.ServerSock()
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen %s: %v", sock, err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()

	rv := startRecViewer(t, sock, nil)
	panes := rv.sessionPanes(60 * time.Second)
	rv.waitLines(1, panes, 60*time.Second)

	// The shell is quiet for two seconds, the way a prompt is.
	time.Sleep(2 * time.Second)

	// One write through the session socket, the way dm write-to does, and the
	// marker must arrive in the log.
	writeSession(t, sock, wire.Msg{Type: "req", Action: "write-to", Target: id, Msg: "echo MARKER-VIEW", Enter: true, ID: 9}, 9)
	rv.requireLine("MARKER-VIEW", 60*time.Second)
}

// TestRecordLaneRecoversFromAnEvictedViewer proves the lane heals after the server
// closes the subscribing client's conn. The consumer is slow while the pane floods,
// which forces the eviction, and fast afterwards so the marker cannot be evicted
// while it is being typed. The re-subscription's lines record for every pane arrives
// before the marker is typed, so the marker can only come back in the log.
func TestRecordLaneRecoversFromAnEvictedViewer(t *testing.T) {
	name := "realrecslow"
	s, id := realPaneServer(t, name, 100, 30)
	sock := s.st.ServerSock()
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen %s: %v", sock, err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()

	var slowMu sync.Mutex
	slow := 0
	rv := startRecViewer(t, sock, func(string) {
		slowMu.Lock()
		n := slow
		slow++
		slowMu.Unlock()
		if n < 300 {
			time.Sleep(2 * time.Millisecond)
		}
	})
	panes := rv.sessionPanes(60 * time.Second)
	rv.waitLines(1, panes, 60*time.Second)

	// A flood nobody can take at full speed: the client's queue bound ends its
	// conn, and the viewer reconnects. The reconnect is asserted, not assumed.
	writeSession(t, sock, wire.Msg{Type: "req", Action: "write-to", Target: id, Msg: "seq 1 20000", Enter: true, ID: 21}, 21)
	reconnect := time.Now().Add(60 * time.Second)
	for rv.dialCount() < 2 {
		if time.Now().After(reconnect) {
			t.Fatalf("the viewer never reconnected. %s", rv.digest())
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The lane must be live again before the marker is typed.
	rv.waitLines(rv.dialCount(), panes, 60*time.Second)
	writeSession(t, sock, wire.Msg{Type: "req", Action: "write-to", Target: id, Msg: "echo MARKER-SLOW", Enter: true, ID: 22}, 22)
	rv.requireLine("MARKER-SLOW", 60*time.Second)
}

// writeSession sends one request on a fresh session conn and waits for its reply.
func writeSession(t *testing.T, sock string, m wire.Msg, id int) {
	t.Helper()
	c, err := net.DialTimeout("unix", sock, 2*time.Second)
	if err != nil {
		t.Fatalf("dial the session: %v", err)
	}
	defer func() { _ = c.Close() }()
	if err := wire.WriteMsg(c, m); err != nil {
		t.Fatalf("send %d: %v", id, err)
	}
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		got, err := wire.ReadMsg(c)
		if err != nil {
			t.Fatalf("the reply to %d: %v", id, err)
		}
		if got.Type == "resp" && got.ID == id {
			if !got.OK {
				t.Fatalf("the request %d was refused: %s", id, got.Error)
			}
			return
		}
	}
}

// seenRec is one record the viewer's callback took.
type seenRec struct {
	pane, typ, text string
	// dial is the connection the record arrived on, so a test can tell the
	// subscription's lines record from the one a reconnect brings.
	dial int
}

// recViewer is a real viewer over a real session socket, with every record it saw.
type recViewer struct {
	t  *testing.T
	v  *viewer.Viewer
	mu sync.Mutex
	// records is every record the callback took, in order, with its type, pane and
	// span text, so a test can be strict about which record carried what.
	records []seenRec
	// panes is the session the first snapshot named.
	panes []string
	// dials counts the viewer's connections, so a reconnect is visible.
	dials int
	// onRecord runs for each record, so a test can slow the consumer.
	onRecord func(rec string)
}

// startRecViewer runs the real consumer over the session socket with records on.
func startRecViewer(t *testing.T, sock string, onRecord func(string)) *recViewer {
	t.Helper()
	rv := &recViewer{t: t, onRecord: onRecord}
	v, err := viewer.New(viewer.Config{
		Dial: func() (net.Conn, error) {
			rv.mu.Lock()
			rv.dials++
			rv.mu.Unlock()
			return net.DialTimeout("unix", sock, 2*time.Second)
		},
		Records: true,
		OnEvent: func(ev viewer.Event) error {
			switch ev.Type {
			case viewer.EventRecord:
				rec := parseSeen(t, ev.Rec)
				rv.mu.Lock()
				rec.pane = ev.Pane
				rec.dial = rv.dials
				rv.records = append(rv.records, rec)
				rv.mu.Unlock()
				if rv.onRecord != nil {
					rv.onRecord(string(ev.Rec))
				}
			case viewer.EventSnapshot:
				if ev.Snap == nil {
					return nil
				}
				var panes []string
				for _, p := range ev.Snap.Panes {
					panes = append(panes, p.ID)
				}
				for _, p := range ev.Snap.All {
					panes = append(panes, p.ID)
				}
				rv.mu.Lock()
				rv.panes = panes
				rv.mu.Unlock()
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("viewer.New: %v", err)
	}
	rv.v = v
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- v.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("the viewer stopped with: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("the viewer did not stop")
		}
	})
	return rv
}

// parseSeen reads one record's type and span text. The callback cannot fail the
// test, so a record it cannot read becomes a type of its own and shows up in a
// digest.
func parseSeen(t *testing.T, rec []byte) seenRec {
	var body struct {
		T string          `json:"t"`
		S json.RawMessage `json:"s"`
	}
	if err := json.Unmarshal(rec, &body); err != nil {
		return seenRec{typ: "unreadable"}
	}
	var spans [][2]json.RawMessage
	if err := json.Unmarshal(body.S, &spans); err != nil {
		return seenRec{typ: body.T}
	}
	var b strings.Builder
	for _, span := range spans {
		var text string
		if err := json.Unmarshal(span[1], &text); err == nil {
			b.WriteString(text)
		}
	}
	return seenRec{typ: body.T, text: b.String()}
}

// dialCount reports how many connections the viewer made.
func (rv *recViewer) dialCount() int {
	rv.mu.Lock()
	defer rv.mu.Unlock()
	return rv.dials
}

// sessionPanes waits for the state lane and returns the panes it names.
func (rv *recViewer) sessionPanes(wait time.Duration) []string {
	rv.t.Helper()
	deadline := time.Now().Add(wait)
	for {
		rv.mu.Lock()
		panes := append([]string(nil), rv.panes...)
		rv.mu.Unlock()
		if len(panes) > 0 {
			return panes
		}
		if time.Now().After(deadline) {
			rv.t.Fatalf("the viewer saw no session snapshot in %s. %s", wait, rv.digest())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// linesPanesLocked reports which panes have sent a lines record on connection
// dial or later. The caller holds rv.mu.
func (rv *recViewer) linesPanesLocked(dial int) map[string]bool {
	seen := map[string]bool{}
	for _, rec := range rv.records {
		if rec.dial < dial || rec.typ != "lines" {
			continue
		}
		seen[rec.pane] = true
	}
	return seen
}

// waitLines waits until every pane in panes has sent its own lines record on
// connection dial or later, so a command typed after this point can only come back
// in the log and never inside a screen snapshot.
func (rv *recViewer) waitLines(dial int, panes []string, wait time.Duration) {
	rv.t.Helper()
	deadline := time.Now().Add(wait)
	for {
		rv.mu.Lock()
		seen := rv.linesPanesLocked(dial)
		rv.mu.Unlock()
		missing := 0
		for _, pane := range panes {
			if !seen[pane] {
				missing++
			}
		}
		if missing == 0 {
			return
		}
		if time.Now().After(deadline) {
			rv.t.Fatalf("%d of %d pane(s) sent no lines record in %s. %s", missing, len(panes), wait, rv.digest())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// requireLine waits for the log to carry marker, in a line record or an update
// of one, and fails naming what did arrive. There is no retype: a command the
// lane lost is a failure.
func (rv *recViewer) requireLine(marker string, wait time.Duration) {
	rv.t.Helper()
	deadline := time.Now().Add(wait)
	for {
		rv.mu.Lock()
		found := false
		for _, rec := range rv.records {
			if (rec.typ == "line" || rec.typ == "update") && strings.Contains(rec.text, marker) {
				found = true
			}
		}
		rv.mu.Unlock()
		if found {
			return
		}
		if time.Now().After(deadline) {
			rv.t.Fatalf("no line or update record carrying %q in %s. %s", marker, wait, rv.digest())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// digest names the records the viewer took, so a failure says what arrived.
func (rv *recViewer) digest() string {
	rv.mu.Lock()
	defer rv.mu.Unlock()
	counts := map[string]int{}
	var keys []string
	var rows []string
	for _, rec := range rv.records {
		key := fmt.Sprintf("%s(%s)", rec.typ, rec.pane)
		if counts[key] == 0 {
			keys = append(keys, key)
		}
		counts[key]++
		if rec.typ == "line" || rec.typ == "update" {
			if rec.text != "" {
				rows = append(rows, fmt.Sprintf("%s(%s) %q", rec.typ, rec.pane, short(rec.text)))
			}
		}
	}
	sort.Strings(keys)
	var b strings.Builder
	fmt.Fprintf(&b, "%d records received:", len(rv.records))
	for _, k := range keys {
		fmt.Fprintf(&b, " %s x%d", k, counts[k])
	}
	if len(rows) > 0 {
		if len(rows) > 8 {
			rows = rows[len(rows)-8:]
		}
		b.WriteString("\n  last lines:")
		for _, row := range rows {
			b.WriteString("\n  " + row)
		}
	}
	return b.String()
}

// buildCount counts every `go build` this test binary runs, so a test can
// prove a second caller adds none.
var buildCount atomic.Int64

// The shared build: one build per test binary, in one directory under the
// system temp root, linked into each caller's own temp dir.
var (
	sharedDMMu   sync.Mutex
	sharedDMDir  string // created on the first build, removed by TestMain
	sharedDMPath string // the one built binary, empty until built
)

// sharedDM builds this module's binary once and returns the path of that one
// build. The package's tests run two directories below the module root.
func sharedDM() (string, error) {
	sharedDMMu.Lock()
	defer sharedDMMu.Unlock()
	if sharedDMPath != "" {
		return sharedDMPath, nil
	}
	dir, err := os.MkdirTemp("", "dmbuild-server-")
	if err != nil {
		return "", err
	}
	sharedDMDir = dir
	bin := filepath.Join(dir, "dm")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = "../.."
	buildCount.Add(1)
	if out, err := build.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build dm: %v\n%s", err, out)
	}
	sharedDMPath = bin
	return bin, nil
}

// removeSharedDM removes the shared build directory. TestMain calls it after
// the last test, so a run leaves nothing under the temp root.
func removeSharedDM() {
	sharedDMMu.Lock()
	dir := sharedDMDir
	sharedDMMu.Unlock()
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}

// linkDM gives a test its own path to the shared build, by hard link so the
// 40 MB file is one inode rather than one copy per caller. A link fails only
// when the test's temp dir sits on another filesystem, and a copy is the only
// way across. Nothing writes through the link in place: a test that replaces
// its own path swaps that directory entry and leaves the shared inode alone.
func linkDM(shared, dir string) (string, error) {
	dst := filepath.Join(dir, "dm")
	if err := os.Link(shared, dst); err == nil {
		return dst, nil
	}
	info, err := os.Stat(shared)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(shared)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(dst, data, info.Mode().Perm()); err != nil {
		return "", err
	}
	return dst, nil
}

// buildDM builds this module's binary. The build runs once per test binary;
// this returns a link to it in the test's own temp dir.
func buildDM(t *testing.T) string {
	t.Helper()
	shared, err := sharedDM()
	if err != nil {
		t.Fatalf("%v", err)
	}
	bin, err := linkDM(shared, t.TempDir())
	if err != nil {
		t.Fatalf("link the shared build: %v", err)
	}
	return bin
}

// TestBuildOnce is the regression the shared build answers: a second caller
// builds nothing. It is sequential on purpose, so no other test moves
// buildCount while this one reads it.
func TestBuildOnce(t *testing.T) {
	a := buildDM(t)
	first := buildCount.Load()
	if first < 1 {
		t.Fatal("buildDM did not build: the count is 0")
	}
	b := buildDM(t)
	if got := buildCount.Load(); got != first {
		t.Fatalf("a second buildDM moved the count from %d to %d: it must build once per test binary", first, got)
	}
	shared, err := sharedDM()
	if err != nil {
		t.Fatalf("shared build: %v", err)
	}
	fa, err := os.Stat(a)
	if err != nil {
		t.Fatalf("stat %s: %v", a, err)
	}
	fb, err := os.Stat(b)
	if err != nil {
		t.Fatalf("stat %s: %v", b, err)
	}
	fs, err := os.Stat(shared)
	if err != nil {
		t.Fatalf("stat %s: %v", shared, err)
	}
	if !os.SameFile(fa, fs) || !os.SameFile(fb, fs) {
		t.Fatal("the caller's binary is not a link to the shared build")
	}
	if a == b {
		t.Fatalf("two callers share one path %s", a)
	}
}

// dmNewSession builds the real dm binary and creates a session through `dm new`,
// which is the launch path an operator uses: the server spawns the pane daemon
// from its own executable, with the flags the server passes. It returns the
// binary, the state root, the session name and the pane id, and tears the
// session down the way the operator does.
func dmNewSession(t *testing.T, sess string) (bin, root, paneID string) {
	t.Helper()
	root = t.TempDir()
	binPath := buildDM(t)
	env := append(withoutEnvVar(os.Environ(), "DM_STATE"), "DM_STATE="+root, "SHELL=/bin/sh")
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(binPath, args...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("dm %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	t.Cleanup(func() {
		kill := exec.Command(binPath, "kill", "-s", sess)
		kill.Env = env
		_ = kill.Run()
		// A session that outlived the kill would hold the temp dir open.
		time.Sleep(100 * time.Millisecond)
		_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() || !strings.HasSuffix(p, ".pid") {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			var pid int
			_, _ = fmt.Sscanf(string(b), "%d", &pid)
			if pid > 0 {
				_ = pidsig.Signal(pid, syscall.SIGKILL)
			}
			return nil
		})
	})
	run("new", "-s", sess)
	var listed struct {
		Snapshot struct {
			Panes []struct {
				ID string `json:"id"`
			} `json:"panes"`
		} `json:"snapshot"`
	}
	if err := json.Unmarshal([]byte(run("exec", `{"action":"list"}`, "-s", sess)), &listed); err != nil {
		t.Fatalf("dm list: %v", err)
	}
	if len(listed.Snapshot.Panes) == 0 {
		t.Fatal("dm new created a session with no panes")
	}
	return binPath, root, listed.Snapshot.Panes[0].ID
}

// TestRecordLaneThroughDmNew is the operator's gate: the session comes from
// `dm new`, so the pane daemon is the one the server spawns from its own
// executable, with the flags, the colours and the history budget the server
// passes. The consumer is internal/viewer with Config.Records, the socket is the
// session socket, the command is typed by the real binary, and the marker must
// arrive in the log. Strict by order: every pane's lines record arrives
// before the command is typed, and the command is typed once.
func TestRecordLaneThroughDmNew(t *testing.T) {
	const sess = "dmnewrecs"
	bin, root, paneID := dmNewSession(t, sess)
	sock := paths.ServerSockAt(root, sess)

	rv := startRecViewer(t, sock, nil)
	panes := rv.sessionPanes(60 * time.Second)
	rv.waitLines(1, panes, 60*time.Second)

	// Two seconds of shell silence, the way a prompt is.
	time.Sleep(2 * time.Second)

	// The operator types through the binary, once.
	write := exec.Command(bin, "write-to", paneID, "-s", sess, "--msg", "echo MARKER-NEW", "--enter")
	write.Env = append(withoutEnvVar(os.Environ(), "DM_STATE"), "DM_STATE="+root, "SHELL=/bin/sh")
	if out, err := write.CombinedOutput(); err != nil {
		t.Fatalf("dm write-to: %v\n%s", err, out)
	}
	rv.requireLine("MARKER-NEW", 60*time.Second)
}
