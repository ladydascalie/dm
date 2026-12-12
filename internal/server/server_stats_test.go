package server

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"dm/internal/box"
	"dm/internal/layout"
	"dm/internal/session"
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
	s.setListener(ln)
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

// TestStatsReadsProcOffTheLock proves the process half of the answer, the one
// part that reads /proc, runs with no lock held: a slow read must not hold a
// pane forward. The review measured 230 ms of forward stall when this read sat
// inside the s.mu section, so the seam here is the read itself and the forward
// is the thing that must not wait for it.
func TestStatsReadsProcOffTheLock(t *testing.T) {
	t.Parallel()
	s, cl, peer, a, _ := statsServer(t, "statsproclock")

	// The stand-in holds the read open until the test releases it, so the order
	// of the two events is the test's to decide, never the scheduler's.
	release := make(chan struct{})
	entered := make(chan struct{})
	var once sync.Once
	s.readProc = func(p processStats) processStats {
		once.Do(func() { close(entered) })
		<-release
		p.RSS = 4096
		return p
	}

	answered := make(chan statsReply, 1)
	go func() { answered <- askStats(t, s, cl, peer) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the process read never ran")
	}

	// The read is parked. If it were inside s.mu this forward would block on the
	// lock; it must return at once and count the pane's bytes.
	forwarded := make(chan struct{})
	go func() {
		defer close(forwarded)
		s.broadcastBytes(wire.Msg{Type: "bytes", Target: a, Data: []byte("x")})
	}()
	select {
	case <-forwarded:
	case <-time.After(2 * time.Second):
		t.Fatal("a pane forward waited on the process read: the read is inside s.mu")
	}
	close(release)

	body := <-answered
	if body.Process.RSS != 4096 {
		t.Fatalf("process.rss = %d, want the stand-in's 4096", body.Process.RSS)
	}
	if body.Totals.Produced == 0 {
		t.Fatal("the forward made while the read was parked counted no bytes")
	}
}

// TestStatsRowOrderTakesNoClientLock proves the row order is fixed from the
// copies, so the sort never touches c.mu. The review measured 80 ms of delay
// from one client holding c.mu while the comparator asked it for seq, once per
// comparison. The stand-in here holds every client's c.mu and the answer must
// still come back.
func TestStatsRowOrderTakesNoClientLock(t *testing.T) {
	t.Parallel()
	s, cl, peer, a, b := statsServer(t, "statsorder")
	// Eight more clients, so the sort has real work and a lock per comparison
	// would show. They are registered and given an attach order by hand.
	for i := 0; i < 8; i++ {
		srv, cli := net.Pipe()
		t.Cleanup(func() {
			_ = srv.Close()
			_ = cli.Close()
		})
		other := newClient(srv)
		other.srv = s
		other.seq = int64(10 - i)
		other.wantsStats = true
		s.mu.Lock()
		s.clients[other] = true
		s.mu.Unlock()
	}
	_ = a
	_ = b

	// One client holds c.mu for the whole answer. The query's own client is one
	// of them, so the delay is only avoidable if the sort reads copies.
	s.mu.Lock()
	held := make([]*client, 0, len(s.clients))
	for c := range s.clients {
		held = append(held, c)
	}
	s.mu.Unlock()
	locked := make(chan struct{})
	unlock := make(chan struct{})
	var heldCount int
	go func() {
		for _, c := range held {
			c.mu.Lock()
			heldCount++
		}
		close(locked)
		<-unlock
		for _, c := range held {
			c.mu.Unlock()
		}
	}()
	<-locked
	if heldCount != len(held) {
		t.Fatalf("held %d of %d clients", heldCount, len(held))
	}

	// With every c.mu held, the row order must still be built. statsReply takes
	// c.mu legitimately for the row fields, so this drives the production sorter
	// on its own: a lock in it would block here forever.
	done := make(chan struct{})
	go func() {
		defer close(done)
		rows := make([]clientStats, len(held))
		for i := range rows {
			rows[i].Seq = int64(len(held) - i)
		}
		orderClientRows(rows)
		for i := 1; i < len(rows); i++ {
			if rows[i-1].Seq > rows[i].Seq {
				t.Errorf("row order unsorted at %d: %d then %d", i, rows[i-1].Seq, rows[i].Seq)
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the row sort waited on a client lock")
	}
	close(unlock)

	// And the answer itself still arrives once the clients let go.
	body := askStats(t, s, cl, peer)
	if len(body.Clients) != len(held) {
		t.Fatalf("clients = %d rows, want %d", len(body.Clients), len(held))
	}
	for i := 1; i < len(body.Clients); i++ {
		if body.Clients[i-1].Seq > body.Clients[i].Seq {
			t.Fatalf("stats rows are out of attach order at %d: %d then %d",
				i, body.Clients[i-1].Seq, body.Clients[i].Seq)
		}
	}
}

// TestStatsRacingAttaches proves the answer and a storm of attach frames share
// one owner lock per field, so -race finds no window. The review reproduced a
// real race here: 60 attach frames against a stats loop, with cl.seq written
// under s.mu and read under c.mu. This drives the same shape through the real
// serveAttach path.
func TestStatsRacingAttaches(t *testing.T) {
	t.Parallel()
	s, cl, peer, _, _ := statsServer(t, "statsrace")

	// One reader: the stats loop, which walks every registered client's row.
	stop := make(chan struct{})
	var readers sync.WaitGroup
	readers.Add(1)
	go func() {
		defer readers.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = s.statsReply()
		}
	}()

	// Sixty attaches, each on its own conn, all registering into the same map.
	var writers sync.WaitGroup
	for i := 0; i < 60; i++ {
		writers.Add(1)
		go func(i int) {
			defer writers.Done()
			srv, cli := net.Pipe()
			defer func() {
				_ = srv.Close()
				_ = cli.Close()
			}()
			c := newClient(srv)
			c.srv = s
			// The attach frame the client would send, with the opt-in, so the
			// conn takes the same path a real one does.
			s.serveAttach(c, wire.Msg{Type: "attach", Cols: 120, Rows: 40,
				Res: json.RawMessage(`{"stats":true}`)})
			if !c.wantsOptIn() {
				t.Errorf("attach %d did not arm the opt-in", i)
			}
			// Leave it registered for the next round of reads, then drain it:
			// a conn left in the map with a live writer would outlive the test.
			s.dropConn(c, srv, true)
			c.shutdown()
		}(i)
	}
	writers.Wait()
	close(stop)
	readers.Wait()

	// The answer still works after the storm.
	_ = askStats(t, s, cl, peer)
}

// TestStatsOptInSurvivesASecondAttach proves the opt-in is sticky: a re-attach
// frame with no res body must not clear what the first one asked for. The
// review found the assignment cleared it, so a conn that moved its size
// re-attached into a refusal.
func TestStatsOptInSurvivesASecondAttach(t *testing.T) {
	t.Parallel()
	s, cl, peer, _, _ := statsServer(t, "statssticky")
	// This conn is not in the map's attach path yet, so send the first frame and
	// let the test assert the armed answer.
	if !cl.wantsOptIn() {
		t.Fatal("the fixture's client is not armed")
	}
	// A second frame with no res body, the shape a re-attach sends.
	s.serveAttach(cl, wire.Msg{Type: "attach", Cols: 100, Rows: 30})
	if !cl.wantsOptIn() {
		t.Fatal("a re-attach with no res body cleared the opt-in")
	}
	if body := askStats(t, s, cl, peer); body.Session != "statssticky" {
		t.Fatalf("stats after a second attach = %q, want statssticky", body.Session)
	}
	// A first frame that asks still arms it, so the stickiness is not a blanket
	// ignore.
	srv, cli := net.Pipe()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = cli.Close()
	})
	fresh := newClient(srv)
	fresh.srv = s
	if fresh.wantsOptIn() {
		t.Fatal("a fresh conn started armed")
	}
	s.serveAttach(fresh, wire.Msg{Type: "attach", Res: json.RawMessage(`{"stats":true}`)})
	if !fresh.wantsOptIn() {
		t.Fatal("an attach frame that asks did not arm the opt-in")
	}
	s.dropConn(fresh, srv, true)
}

// TestStatsCountsTheBoxSave proves the save counter and its duration move with
// box posts and stay flat without them. A box post is one full state marshal
// plus one fsync under s.mu, and no other field in the table moves with that
// hold, so this pair is what lets a stalled frame name the stage it stalled in.
func TestStatsCountsTheBoxSave(t *testing.T) {
	t.Parallel()
	s, cl, peer, _, _ := statsServer(t, "statssave")

	// Without a post, both stay at zero however many answers are taken.
	base := askStats(t, s, cl, peer)
	if base.BoxSaves != 0 || base.BoxSaveNanos != 0 {
		t.Fatalf("a quiet server reports boxSaves=%d boxSaveNanos=%d, want 0 and 0",
			base.BoxSaves, base.BoxSaveNanos)
	}
	if again := askStats(t, s, cl, peer); again.BoxSaves != 0 {
		t.Fatalf("a second quiet answer reports boxSaves=%d, want 0", again.BoxSaves)
	}

	// A post runs the box path, which saves state under s.mu.
	post := func(key string) {
		t.Helper()
		if _, err := s.boxPost(&box.PostReq{Key: key, State: "note", Msg: "x"}); err != nil {
			t.Fatalf("post %s: %v", key, err)
		}
	}
	post("lane/save/a")
	after := askStats(t, s, cl, peer)
	if after.BoxSaves != 1 {
		t.Fatalf("after one post boxSaves = %d, want 1", after.BoxSaves)
	}
	if after.BoxSaveNanos <= 0 {
		t.Fatalf("after one post boxSaveNanos = %d, want the save's duration", after.BoxSaveNanos)
	}
	// A save is a real write, so its duration must dominate nothing else in the
	// answer: it is a submicrosecond to millisecond number, and a negative or
	// absurd one means the clock readings are swapped.
	if after.BoxSaveNanos > int64(time.Minute) {
		t.Fatalf("boxSaveNanos = %d ns for one save, which is not a save's cost", after.BoxSaveNanos)
	}

	post("lane/save/b")
	post("lane/save/c")
	third := askStats(t, s, cl, peer)
	if third.BoxSaves != 3 {
		t.Fatalf("after three posts boxSaves = %d, want 3", third.BoxSaves)
	}
	if third.BoxSaveNanos < after.BoxSaveNanos {
		t.Fatalf("the save total fell from %d to %d ns", after.BoxSaveNanos, third.BoxSaveNanos)
	}

	// A clear saves too, so the counter follows every write the box makes, not
	// only the appends.
	if _, err := s.boxClear(&box.ClearReq{Key: "lane/save/a"}); err != nil {
		t.Fatalf("clear: %v", err)
	}
	fourth := askStats(t, s, cl, peer)
	if fourth.BoxSaves != 4 {
		t.Fatalf("after a clear boxSaves = %d, want 4", fourth.BoxSaves)
	}
}

// TestStatsListenerWriteIsLocked proves the listener the answer reads and the
// listener serveListener writes share one mutex, so -race finds no window. The
// review's F4 counter-example was exactly this pair: a write in server_core.go
// with no lock against a read in server_stats.go under s.mu.
func TestStatsListenerWriteIsLocked(t *testing.T) {
	t.Parallel()
	s, cl, peer, _, _ := statsServer(t, "statstln")
	stop := make(chan struct{})
	var readers sync.WaitGroup
	readers.Add(1)
	go func() {
		defer readers.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = s.leaving()
		}
	}()

	// Bind and install real listeners over and over: every install is a write to
	// the field leaving reads. The last one stays bound and is installed on the
	// server's own socket path, so the server ends the test still serving and the
	// answer below is a table rather than the stopped-session refusal.
	sock := s.st.ServerSock()
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40; i++ {
		_ = os.Remove(sock)
		ln, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatalf("listen %s: %v", sock, err)
		}
		s.setListener(ln)
		if i < 39 {
			_ = ln.Close()
		} else {
			t.Cleanup(func() {
				_ = ln.Close()
				_ = os.Remove(sock)
			})
		}
	}
	close(stop)
	readers.Wait()
	// A server with a live listener and its socket in place answers a table.
	body := askStats(t, s, cl, peer)
	if body.Session != "statstln" {
		t.Fatalf("stats session = %q, want statstln", body.Session)
	}
}

// BenchmarkStatsReplyWithClients measures one answer with clients attached and
// panes producing, so a regression in the lock discipline or the row order shows
// up as a number rather than as a shape someone has to notice in a diff.
func BenchmarkStatsReplyWithClients(b *testing.B) {
	// queueServer takes a *testing.T, so the bench builds the same two-pane
	// server directly rather than refactoring the shared helper.
	st := session.NewStateAt(b.TempDir(), "statsbench")
	w := st.ActiveWindow()
	a := w.NewPaneID()
	bb := w.NewPaneID()
	w.Root = &layout.Node{Dir: "row", Kids: []*layout.Node{{Pane: a}, {Pane: bb}}}
	w.Focus = a
	st.Panes[a] = &session.PaneState{}
	st.Panes[bb] = &session.PaneState{}
	s := railServer(st)
	for i := 0; i < 100; i++ {
		srv, cli := net.Pipe()
		_ = cli.Close()
		c := newClient(srv)
		c.srv = s
		c.seq = int64(i + 1)
		s.mu.Lock()
		s.clients[c] = true
		s.mu.Unlock()
		b.Cleanup(func() {
			s.mu.Lock()
			delete(s.clients, c)
			s.mu.Unlock()
			_ = srv.Close()
		})
	}
	data := make([]byte, 4<<10)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.broadcastBytes(wire.Msg{Type: "bytes", Target: a, Data: data})
		s.broadcastBytes(wire.Msg{Type: "bytes", Target: bb, Data: data})
		_ = s.statsReply()
	}
}
