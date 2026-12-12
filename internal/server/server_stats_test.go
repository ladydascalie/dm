package server

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"dm/internal/wire"
)

// The stats seam's counters are only worth reporting if they move where the
// event happens. These tests drive the events directly, on a server a test
// builds, so each counter has one proof of its own: an overflow, a picture
// overflow, a written frame, a forwarded byte, and the opt-in gate.

// statsBody decodes the body a stats reply carries.
func statsBody(t *testing.T, m wire.Msg) statsReply {
	t.Helper()
	if !m.OK {
		t.Fatalf("stats refused: %s", m.Error)
	}
	var out statsReply
	if err := json.Unmarshal(m.Res, &out); err != nil {
		t.Fatalf("stats body: %v", err)
	}
	return out
}

// askStats runs the action on a client and returns its body. The peer is the
// test's own end of the pipe, because that is where the writer's frames
// arrive: a frame written to the client's end appears at the test's. Frames the
// queue still holds arrive first, so every frame that is not this reply is
// skipped, the rule the blackbox client follows.
func askStats(t *testing.T, s *server, cl *client, peer net.Conn) statsReply {
	t.Helper()
	const id = 1
	s.handleReq(cl, wire.Msg{Type: "req", Action: "stats", ID: id})
	for {
		m, err := readFrame(peer, 30e9)
		if err != nil {
			t.Fatalf("stats reply: %v", err)
		}
		if m.Type == "resp" && m.ID == id {
			return statsBody(t, m)
		}
	}
}

// statsServer is a server with two fake panes and one client that asked for
// the counters, wired to a pipe the test reads.
func statsServer(t *testing.T, name string) (*server, *client, net.Conn, string, string) {
	t.Helper()
	s, a, b := queueServer(t, name)
	srv, cli := net.Pipe()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = cli.Close()
	})
	cl := newClient(srv)
	cl.srv = s
	cl.wantsStats = true
	s.mu.Lock()
	s.clients[cl] = true
	s.mu.Unlock()
	t.Cleanup(func() {
		s.mu.Lock()
		delete(s.clients, cl)
		s.mu.Unlock()
		cl.shutdown()
	})
	return s, cl, cli, a, b
}

// TestStatsCountsAnOverflow proves a stalled client's overflow raises the
// resync and drop counters that recorded it, and that the answer stays under
// the output bound.
func TestStatsCountsAnOverflow(t *testing.T) {
	t.Parallel()
	s, cl, peer, a, _ := statsServer(t, "statsover")
	// Nobody reads the pipe, so the writer blocks on the first frame and the
	// queue overflows exactly as a stalled client does in the field.
	data := make([]byte, 8<<10)
	for i := 0; i < 300; i++ {
		s.broadcastBytes(wire.Msg{Type: "bytes", Target: a, Data: data})
	}
	cl.mu.Lock()
	stale, armed, resyncs, dropped, qbytes := cl.stale, cl.armed, cl.resyncs, cl.droppedBytes, cl.qbytes
	cl.mu.Unlock()
	if !stale || !armed {
		t.Fatalf("an overflow left stale=%v armed=%v, want both set", stale, armed)
	}
	if resyncs != 1 {
		t.Fatalf("resyncs = %d after one overflow, want 1: one overflow arms one repair", resyncs)
	}
	if dropped == 0 {
		t.Fatal("droppedBytes = 0 after an overflow that threw the backlog away")
	}
	if qbytes > outboundBytes {
		t.Fatalf("queued %d output bytes, bound is %d", qbytes, outboundBytes)
	}
	// Priced the way the queue prices it: no byte counted twice, so the drop
	// can never exceed what was ever carried.
	var carried int64
	for i := 0; i < 300; i++ {
		carried += int64(len(data))
	}
	if dropped > carried {
		t.Fatalf("droppedBytes %d exceeds the %d bytes ever offered", dropped, carried)
	}

	// The forwarded count follows the same frames, whatever the client did
	// with them: a drop is the client's queue, not the pane's production.
	s.mu.Lock()
	produced := s.produced[a]
	s.mu.Unlock()
	if want := carried; produced != want {
		t.Fatalf("pane produced %d, want %d: every forwarded byte counts", produced, want)
	}

	// The answer names the stale client and its drops, and its queues stay
	// inside the bound the answer carries.
	body := askStats(t, s, cl, peer)
	if body.Limits.OutboundBytes != outboundBytes {
		t.Fatalf("limits.outboundBytes = %d, want %d", body.Limits.OutboundBytes, outboundBytes)
	}
	if len(body.Clients) != 1 {
		t.Fatalf("clients = %d rows, want 1", len(body.Clients))
	}
	row := body.Clients[0]
	if !row.Stale || !row.Armed || row.Resyncs != 1 || row.DroppedBytes == 0 {
		t.Fatalf("client row %+v does not carry the overflow it had", row)
	}
	if row.QueuedBytes > body.Limits.OutboundBytes || row.QueuedPictures > body.Limits.ControlBytes {
		t.Fatalf("client row queues %d output / %d pictures, bounds are %d / %d",
			row.QueuedBytes, row.QueuedPictures, body.Limits.OutboundBytes, body.Limits.ControlBytes)
	}
	if body.Totals.Produced != produced {
		t.Fatalf("totals.produced = %d, want the pane's %d", body.Totals.Produced, produced)
	}
}

// TestStatsCountsAPictureOverflow proves the picture bound has its own counter,
// so a client that stops painting is told apart from one that stops reading.
func TestStatsCountsAPictureOverflow(t *testing.T) {
	t.Parallel()
	s, cl, peer, a, _ := statsServer(t, "statspic")
	// A replay frame is a picture too, priced by its data, so one MiB of it is
	// one MiB against the picture bound.
	big := wire.Msg{Type: "replay", Target: a, Data: make([]byte, 1<<20)}
	cl.pause()
	for i := 0; i < 40; i++ {
		cl.deliver(big)
	}
	cl.mu.Lock()
	droppedPictures, cbytes, resyncs := cl.droppedPictures, cl.cbytes, cl.resyncs
	cl.mu.Unlock()
	if droppedPictures == 0 {
		t.Fatal("droppedPictures = 0 after the picture bound threw pictures away")
	}
	if cbytes > controlBytes {
		t.Fatalf("queued %d picture bytes, bound is %d", cbytes, controlBytes)
	}
	if resyncs == 0 {
		t.Fatal("a picture overflow armed no repair")
	}
	// Let the writer drain so the reply can reach the pipe: a paused client
	// holds every frame, and the counters do not move while it drains.
	cl.resume()
	body := askStats(t, s, cl, peer)
	if row := body.Clients[0]; row.DroppedPictures != droppedPictures {
		t.Fatalf("stats droppedPictures = %d, want %d", row.DroppedPictures, droppedPictures)
	}
}

// TestStatsCountsWrittenFrames proves the writer's counter rises per frame it
// puts on the socket, and that the session total covers every conn.
func TestStatsCountsWrittenFrames(t *testing.T) {
	t.Parallel()
	s, cl, cli, a, _ := statsServer(t, "statsframes")
	before := s.framesOut.Load()

	// Three requests, three replies, each written by the writer.
	for i := 1; i <= 3; i++ {
		s.handleReq(cl, wire.Msg{Type: "req", Action: "ping", ID: i})
	}
	for i := 1; i <= 3; i++ {
		m, err := readFrame(cli, 5e9)
		if err != nil {
			t.Fatalf("reply %d: %v", i, err)
		}
		if m.Type != "resp" {
			t.Fatalf("frame %d is %q, want a resp", i, m.Type)
		}
	}
	// The writer pops then writes, so wait for the frame counter to catch up
	// with the three the test has already read.
	deadline := s.framesOut.Load()
	for i := 0; i < 2000 && deadline < before+3; i++ {
		runtime.Gosched()
		deadline = s.framesOut.Load()
	}
	if got := s.framesOut.Load(); got < before+3 {
		t.Fatalf("session frames written %d, want at least %d", got, before+3)
	}
	if got := cl.framesWritten.Load(); got < 3 {
		t.Fatalf("client frames written %d, want at least the three replies", got)
	}
	_ = a
}

// TestStatsRefusesAConnThatDidNotAsk proves the action is opt-in per conn: a
// client that never sent the attach opt-in gets the refusal line, not a table.
func TestStatsRefusesAConnThatDidNotAsk(t *testing.T) {
	t.Parallel()
	s, cl, cli, _, _ := statsServer(t, "statsgate")
	cl.mu.Lock()
	cl.wantsStats = false
	cl.mu.Unlock()
	s.handleReq(cl, wire.Msg{Type: "req", Action: "stats", ID: 1})
	m, err := readFrame(cli, 5e9)
	if err != nil {
		t.Fatalf("stats refusal: %v", err)
	}
	if m.OK {
		t.Fatalf("an unasked conn was answered: %s", m.Res)
	}
	if !strings.Contains(m.Error, "attach") {
		t.Fatalf("refusal %q does not name the opt-in", m.Error)
	}

	// The attach frame's res body is what arms it.
	if !statsAsked(json.RawMessage(`{"stats":true}`)) {
		t.Fatal("the attach opt-in body did not arm the counters")
	}
	for _, body := range []string{``, `{}`, `{"stats":false}`, `not json`} {
		if statsAsked(json.RawMessage(body)) {
			t.Fatalf("attach body %q armed the counters", body)
		}
	}
}

// TestStatsOnAStoppedSessionNamesTheServer proves a session whose socket is
// gone answers an error naming the missing server, never a table of zeros: a
// zero table would read as a healthy idle session.
func TestStatsOnAStoppedSessionNamesTheServer(t *testing.T) {
	t.Parallel()
	s, cl, cli, _, _ := statsServer(t, "statsstopped")
	peer := cli
	// A real listener and a socket path are what "has a server" means, so the
	// test gives the server both and then removes the file.
	sock := s.st.ServerSock()
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen %s: %v", sock, err)
	}
	s.ln = ln
	t.Cleanup(func() {
		_ = ln.Close()
		_ = os.Remove(sock)
	})
	// With the socket in place the answer is a table.
	if body := askStats(t, s, cl, peer); body.Session != "statsstopped" {
		t.Fatalf("stats session = %q, want statsstopped", body.Session)
	}
	if err := os.Remove(sock); err != nil {
		t.Fatal(err)
	}
	s.handleReq(cl, wire.Msg{Type: "req", Action: "stats", ID: 2})
	m, err := readFrame(cli, 5e9)
	if err != nil {
		t.Fatalf("stats on a stopped session: %v", err)
	}
	if m.OK {
		t.Fatalf("a session with no server answered a table: %s", m.Res)
	}
	if !strings.Contains(m.Error, "no server") || !strings.Contains(m.Error, "statsstopped") {
		t.Fatalf("stats said %q, want it to name the missing server", m.Error)
	}
}

// TestStatsRefusesAnUnknownAction proves an unknown action still refuses, so
// the registry entry is the only way in.
func TestStatsRefusesAnUnknownAction(t *testing.T) {
	t.Parallel()
	s, cl, cli, _, _ := statsServer(t, "statsunknown")
	s.handleReq(cl, wire.Msg{Type: "req", Action: "stats-nope", ID: 1})
	m, err := readFrame(cli, 5e9)
	if err != nil {
		t.Fatalf("unknown action reply: %v", err)
	}
	if m.OK || !strings.Contains(m.Error, "unknown action") {
		t.Fatalf("unknown action answered %+v", m)
	}
}
