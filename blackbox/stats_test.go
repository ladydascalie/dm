package blackbox

// The stats seam through the binary: a client that asked for it in its attach
// frame reads what the daemon holds right now. The proof drives real work
// (pane output and a layout mutation) over the wire and reads the counters
// back, because a table of field names proves nothing about a running server.

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dm/internal/wire"
)

// statsConn is one raw connection to a session that has already attached and
// asked for the stats counters.
type statsConn struct {
	t    *testing.T
	conn net.Conn
	next int
}

// attachStats dials the session's socket, sends an attach frame that opts in,
// and waits for the snapshot that proves the client registered.
func attachStats(t *testing.T, h *harness, session string) *statsConn {
	t.Helper()
	sock := filepath.Join(h.stateDir(), "sessions", session, "server.sock")
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("dial %s: %v", sock, err)
	}
	sc := &statsConn{t: t, conn: c, next: 0}
	t.Cleanup(func() { _ = c.Close() })
	sc.send(wire.Msg{Type: "attach", Cols: 120, Rows: 40, Res: json.RawMessage(`{"stats":true}`)})
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		m, err := wire.ReadMsg(c)
		if err != nil {
			t.Fatalf("attach reply: %v", err)
		}
		if m.Type == "snapshot" {
			break
		}
	}
	_ = c.SetReadDeadline(time.Time{})
	return sc
}

// send writes one frame.
func (sc *statsConn) send(m wire.Msg) {
	sc.t.Helper()
	if err := wire.WriteMsg(sc.conn, m); err != nil {
		sc.t.Fatalf("send %q: %v", m.Type, err)
	}
}

// ask sends one stats request and returns its answer body. Frames the session
// pushes meanwhile are skipped: the reply is the only frame this call wants,
// the same rule the replay test follows.
func (sc *statsConn) ask() map[string]any {
	sc.t.Helper()
	sc.next++
	id := sc.next
	sc.send(wire.Msg{Type: "req", Action: "stats", ID: id})
	_ = sc.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	defer func() { _ = sc.conn.SetReadDeadline(time.Time{}) }()
	for {
		m, err := wire.ReadMsg(sc.conn)
		if err != nil {
			sc.t.Fatalf("stats reply: %v", err)
		}
		if m.Type != "resp" || m.ID != id {
			continue
		}
		if !m.OK {
			sc.t.Fatalf("stats refused: %s", m.Error)
		}
		var body map[string]any
		if err := json.Unmarshal(m.Res, &body); err != nil {
			sc.t.Fatalf("stats body %q: %v", m.Res, err)
		}
		return body
	}
}

// object is one nested JSON object of a stats body.
func object(t *testing.T, m map[string]any, key string) map[string]any {
	t.Helper()
	v, ok := m[key].(map[string]any)
	if !ok {
		t.Fatalf("stats body has no %q object: %v", key, m[key])
	}
	return v
}

// rows is one nested JSON array of objects of a stats body.
func rows(t *testing.T, m map[string]any, key string) []map[string]any {
	t.Helper()
	raw, ok := m[key].([]any)
	if !ok {
		t.Fatalf("stats body has no %q array: %v", key, m[key])
	}
	out := make([]map[string]any, 0, len(raw))
	for _, v := range raw {
		r, ok := v.(map[string]any)
		if !ok {
			t.Fatalf("stats %q holds %T, want an object", key, v)
		}
		out = append(out, r)
	}
	return out
}

// count is one numeric field, which JSON delivered as a float64.
func count(t *testing.T, m map[string]any, key string) int64 {
	t.Helper()
	v, ok := m[key].(float64)
	if !ok {
		t.Fatalf("stats field %q is %T, want a number: %v", key, m[key], m[key])
	}
	return int64(v)
}

// flag is one boolean field.
func flag(t *testing.T, m map[string]any, key string) bool {
	t.Helper()
	v, ok := m[key].(bool)
	if !ok {
		t.Fatalf("stats field %q is %T, want a bool: %v", key, m[key], m[key])
	}
	return v
}

// paneRow finds one pane's row by id.
func paneRow(t *testing.T, body map[string]any, id string) map[string]any {
	t.Helper()
	for _, r := range rows(t, body, "panes") {
		if r["id"] == id {
			return r
		}
	}
	t.Fatalf("stats has no row for pane %q: %v", id, body["panes"])
	return nil
}

// TestStatsAction proves the stats action end to end: only a client that asked
// in its attach frame reads it, a real pane's output raises that pane's
// produced count, a layout mutation raises the frame total, the queue bounds
// hold, and a session whose server has gone answers an error naming the server
// instead of a table of zeros.
func TestStatsAction(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	const s = "stat"
	h.run("new", "-s", s)
	root := h.focus(s)

	sc := attachStats(t, h, s)
	base := sc.ask()

	// The shape, field by field, before any work moves it.
	if got, _ := base["session"].(string); got != s {
		t.Fatalf("stats session = %q, want %q", got, s)
	}
	if pid := count(t, base, "pid"); pid <= 0 {
		t.Fatalf("stats pid = %d, want the daemon's own pid", pid)
	}
	limits := object(t, base, "limits")
	bound := count(t, limits, "outboundBytes")
	if bound <= 0 {
		t.Fatalf("stats limits.outboundBytes = %d, want the queue bound", bound)
	}
	proc := object(t, base, "process")
	if n := count(t, proc, "goroutines"); n <= 0 {
		t.Fatalf("stats process.goroutines = %d, want the daemon's goroutines", n)
	}
	if rss := count(t, proc, "rss"); rss <= 0 {
		t.Fatalf("stats process.rss = %d, want a resident set size in bytes", rss)
	}
	basePanes := rows(t, base, "panes")
	if len(basePanes) == 0 {
		t.Fatal("stats reports no panes for a session with one")
	}
	baseClient := rows(t, base, "clients")
	if len(baseClient) != 1 {
		t.Fatalf("stats clients = %d rows, want the one attached conn", len(baseClient))
	}
	me := baseClient[0]
	if seq := count(t, me, "seq"); seq <= 0 {
		t.Fatalf("stats client seq = %d, want the attach order", seq)
	}
	// A quiet conn that reads its socket as it goes owes little and has
	// overflowed nothing: both queues are inside their bounds and no repair
	// has been armed.
	for _, key := range []string{"queuedBytes", "queuedPictures"} {
		if q := count(t, me, key); q < 0 || q > bound {
			t.Fatalf("stats client %s = %d, want 0..%d", key, q, bound)
		}
	}
	if d := count(t, me, "queueDepth"); d < 0 {
		t.Fatalf("stats client queueDepth = %d", d)
	}
	if flag(t, me, "stale") || flag(t, me, "armed") || flag(t, me, "resyncing") {
		t.Fatalf("a conn reading its socket is stale=%v armed=%v resyncing=%v, want all false",
			flag(t, me, "stale"), flag(t, me, "armed"), flag(t, me, "resyncing"))
	}
	if n := count(t, me, "resyncs"); n != 0 {
		t.Fatalf("stats client resyncs = %d on a conn that never lagged", n)
	}
	if n := count(t, me, "droppedBytes"); n != 0 {
		t.Fatalf("stats client droppedBytes = %d on a conn that never overflowed", n)
	}
	if n := count(t, me, "framesWritten"); n <= 0 {
		t.Fatalf("stats client framesWritten = %d, want the attach's own frames", n)
	}
	baseProduced := count(t, paneRow(t, base, root), "produced")
	baseTotals := object(t, base, "totals")
	if n := count(t, baseTotals, "panes"); n != int64(len(basePanes)) {
		t.Fatalf("stats totals.panes = %d, want %d", n, len(basePanes))
	}
	if n := count(t, baseTotals, "clients"); n != 1 {
		t.Fatalf("stats totals.clients = %d, want 1", n)
	}

	// Drive real bytes: the pane's shell echoes a marker, the daemon forwards
	// it, and the server counts it as it forwards.
	h.run("write-to", root, "-s", s, "--msg", "echo STATS-BYTES", "--enter")
	h.waitFor(s, root, "STATS-BYTES")
	after := sc.ask()
	afterPanes := rows(t, after, "panes")
	afterRow := paneRow(t, after, root)
	if got := count(t, afterRow, "produced"); got <= baseProduced {
		t.Fatalf("pane %s produced %d, want more than the %d before its output", root, got, baseProduced)
	}
	afterClient := rows(t, after, "clients")[0]
	baseFrames := count(t, me, "framesWritten")
	if got := count(t, afterClient, "framesWritten"); got <= baseFrames {
		t.Fatalf("client framesWritten %d, want more than the %d before the output", got, baseFrames)
	}
	for _, key := range []string{"queuedBytes", "queuedPictures"} {
		if q := count(t, afterClient, key); q < 0 || q > bound {
			t.Fatalf("after output the client %s = %d, want 0..%d", key, q, bound)
		}
	}
	afterTotals := object(t, after, "totals")
	if got := count(t, afterTotals, "produced"); got < count(t, afterRow, "produced") {
		t.Fatalf("totals.produced %d is under pane %s's %d", got, root, count(t, afterRow, "produced"))
	}

	// A layout mutation: the session gains a pane, every attached client takes
	// a snapshot, and the pane list grows by one row with nothing produced on
	// it yet.
	before := len(afterPanes)
	p2 := h.split(s, root, "right")
	h.waitPanes(s, before+1)
	last := sc.ask()
	lastPanes := rows(t, last, "panes")
	if len(lastPanes) != before+1 {
		t.Fatalf("after a split stats holds %d pane rows, want %d", len(lastPanes), before+1)
	}
	if got := count(t, paneRow(t, last, p2), "produced"); got != 0 {
		t.Fatalf("the new pane %s reports produced %d, want 0", p2, got)
	}
	lastTotals := object(t, last, "totals")
	if got := count(t, lastTotals, "panes"); got != int64(before+1) {
		t.Fatalf("after a split totals.panes = %d, want %d", got, before+1)
	}
	framesBefore := count(t, afterTotals, "framesWritten")
	if got := count(t, lastTotals, "framesWritten"); got <= framesBefore {
		t.Fatalf("the session wrote %d frames, want more than the %d before the split", got, framesBefore)
	}
	// The session total never drops under the sum of the rows it reports, even
	// though conns that already left contributed to it.
	var sumFrames int64
	for _, r := range rows(t, last, "clients") {
		sumFrames += count(t, r, "framesWritten")
	}
	if got := count(t, lastTotals, "framesWritten"); got < sumFrames {
		t.Fatalf("totals.framesWritten %d is under the %d its client rows report", got, sumFrames)
	}

	// A conn that never asked is refused, with the opt-in line rather than a
	// table: the answer is per conn, and asking is what arms it.
	plain, err := net.Dial("unix", filepath.Join(h.stateDir(), "sessions", s, "server.sock"))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = plain.Close() }()
	if err := wire.WriteMsg(plain, wire.Msg{Type: "req", Action: "stats", ID: 1}); err != nil {
		t.Fatalf("stats on an unarmed conn: %v", err)
	}
	_ = plain.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		m, err := wire.ReadMsg(plain)
		if err != nil {
			t.Fatalf("stats refusal: %v", err)
		}
		if m.Type != "resp" {
			continue
		}
		if m.OK {
			t.Fatalf("stats answered a conn that never opted in: %v", m.Res)
		}
		if !strings.Contains(m.Error, "stats") || !strings.Contains(m.Error, "attach") {
			t.Fatalf("stats refusal %q does not name the opt-in", m.Error)
		}
		break
	}

	// A session whose server is gone answers an error naming the missing
	// server. The socket is what a stopped session leaves missing, so removing
	// it is the state a stopped one is in.
	sock := filepath.Join(h.stateDir(), "sessions", s, "server.sock")
	if err := os.Remove(sock); err != nil {
		t.Fatalf("remove %s: %v", sock, err)
	}
	sc.next++
	id := sc.next
	sc.send(wire.Msg{Type: "req", Action: "stats", ID: id})
	_ = sc.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		m, err := wire.ReadMsg(sc.conn)
		if err != nil {
			t.Fatalf("stats on a stopped session: %v", err)
		}
		if m.Type != "resp" || m.ID != id {
			continue
		}
		if m.OK {
			t.Fatalf("a session with no server answered a table: %v", m.Res)
		}
		if !strings.Contains(m.Error, "no server") || !strings.Contains(m.Error, s) {
			t.Fatalf("stats on a stopped session said %q, want it to name the missing server", m.Error)
		}
		break
	}
}

// TestStatsOptInSurvivesASecondAttach proves the opt-in is sticky through the
// binary: a conn that re-attaches with no res body keeps the counters it asked
// for, so the answer is a table and never a refusal.
func TestStatsOptInSurvivesASecondAttach(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	const s = "sticky"
	h.run("new", "-s", s)
	sc := attachStats(t, h, s)

	// A second attach frame on the same conn, with no res body, the shape a
	// client sends when it only moves its size.
	sc.send(wire.Msg{Type: "attach", Cols: 100, Rows: 30})
	// Let the session settle, then ask. A refusal here is the defect.
	time.Sleep(100 * time.Millisecond)
	body := sc.ask()
	if got, _ := body["session"].(string); got != s {
		t.Fatalf("stats session after a second attach = %q, want %q", got, s)
	}
	if _, ok := body["process"]; !ok {
		t.Fatalf("the answer after a second attach carries no process block: %v", body)
	}
}

// TestStatsCountsTheBoxSave proves the save counter moves with box posts through
// the binary, and stays flat without them. A box post is one full state marshal
// plus one fsync under the global lock, so without this pair a stalled frame
// would name the wrong stage.
func TestStatsCountsTheBoxSave(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	const s = "savebox"
	h.run("new", "-s", s)
	sc := attachStats(t, h, s)

	base := sc.ask()
	if n := count(t, base, "boxSaves"); n != 0 {
		t.Fatalf("a quiet session reports boxSaves = %d, want 0", n)
	}
	if n := count(t, base, "boxSaveNanos"); n != 0 {
		t.Fatalf("a quiet session reports boxSaveNanos = %d, want 0", n)
	}

	// A post runs the box path, which saves state under the lock.
	h.run("msg", "post", "--key", "lane/save/a", "--state", "note", "--msg", "x", "-s", s)
	after := sc.ask()
	if n := count(t, after, "boxSaves"); n != 1 {
		t.Fatalf("after one post boxSaves = %d, want 1", n)
	}
	if n := count(t, after, "boxSaveNanos"); n <= 0 {
		t.Fatalf("after one post boxSaveNanos = %d, want the save's duration", n)
	}

	h.run("msg", "post", "--key", "lane/save/b", "--state", "note", "--msg", "y", "-s", s)
	third := sc.ask()
	if n := count(t, third, "boxSaves"); n != 2 {
		t.Fatalf("after two posts boxSaves = %d, want 2", n)
	}
	if count(t, third, "boxSaveNanos") < count(t, after, "boxSaveNanos") {
		t.Fatalf("the save total fell between two readings: %d then %d",
			count(t, after, "boxSaveNanos"), count(t, third, "boxSaveNanos"))
	}
	// The session frame total only rises, and it is not what the posts moved:
	// that is the point of the pair. A save counter of zero beside a rising
	// frame total would be a stall with no owner, so both are read here.
	totals := object(t, third, "totals")
	if n := count(t, totals, "framesWritten"); n <= 0 {
		t.Fatalf("totals.framesWritten = %d, want the session's frames", n)
	}
}
