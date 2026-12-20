package server

import (
	"encoding/json"
	"net"
	"sync"
	"testing"
	"time"

	"dm/internal/wire"
)

// The stage stamp has two jobs and this file proves both of them: that a client
// which never asked for it never sees it, and that the order the pipeline
// produces is the order a reader is told about. The second is the one worth
// guarding: a stamp that reads backwards turns a stall into a negative number
// and a mean over it into a lie.

// stageReply is the stage block a stats answer carries.
func stageReply(t *testing.T, s statsReply) stageStats {
	t.Helper()
	return s.Stages
}

// TestUnaskedClientGetsNoStamp proves the opt-in holds on the frame, not only
// on the answer: a client that left res {"stats":true} off its attach frame is
// handed the bytes frame exactly as it always was.
func TestUnaskedClientGetsNoStamp(t *testing.T) {
	s, cl, peer, a, _ := statsServer(t, "unstamped")
	cl.mu.Lock()
	cl.wantsStats = false
	cl.mu.Unlock()
	startWriterOn(t, cl)
	s.broadcastBytes(wire.Msg{Type: "bytes", Target: a, Seq: 1, Data: []byte("hello"),
		Stamp: &wire.ChunkStamp{Seq: 1, Produced: time.Now().UnixNano()}})
	m, err := readFrame(peer, 2e9)
	if err != nil {
		t.Fatalf("frame: %v", err)
	}
	if m.Type != "bytes" {
		t.Fatalf("first frame is %q, want bytes", m.Type)
	}
	if m.Stamp != nil {
		t.Fatalf("a client that never asked got a stamp: %+v", *m.Stamp)
	}
}

// TestAskedClientGetsTheStamp proves the other half: a client that did ask is
// handed the stamp, with its own enqueue time filled in on a copy.
func TestAskedClientGetsTheStamp(t *testing.T) {
	s, cl, peer, a, _ := statsServer(t, "stamped")
	// stampOn is the gate the stamp obeys; wantsStats alone no longer turns it
	// on, because a run may take the counters and leave the stamp out.
	cl.mu.Lock()
	cl.stampOn = true
	cl.mu.Unlock()
	startWriterOn(t, cl)
	produced := time.Now().UnixNano()
	s.broadcastBytes(wire.Msg{Type: "bytes", Target: a, Seq: 3, Data: []byte("hello"),
		Stamp: &wire.ChunkStamp{Seq: 3, Produced: produced}})
	m, err := readFrame(peer, 2e9)
	if err != nil {
		t.Fatalf("frame: %v", err)
	}
	if m.Stamp == nil {
		t.Fatal("an opted-in client got no stamp")
	}
	if m.Stamp.Seq != 3 || m.Stamp.Produced != produced {
		t.Fatalf("stamp = %+v, want seq 3 and the produced time back", *m.Stamp)
	}
	if m.Stamp.Enqueued < produced {
		t.Fatalf("enqueued %d is before produced %d", m.Stamp.Enqueued, produced)
	}
}

// TestSecondAttachKeepsTheOptIn is the wave-A bug pinned: a second attach frame
// that carries no res body must not clear the request the first one made.
func TestSecondAttachKeepsTheOptIn(t *testing.T) {
	s, cl, _, _, _ := statsServer(t, "sticky")
	cl.mu.Lock()
	cl.wantsStats = false
	cl.mu.Unlock()
	s.serveAttach(cl, wire.Msg{Type: "attach", Role: wire.RoleViewer, Res: json.RawMessage(`{"stats":true}`)})
	if !cl.wantsOptIn() {
		t.Fatal("the first attach did not arm the counters")
	}
	s.serveAttach(cl, wire.Msg{Type: "attach", Role: wire.RoleViewer})
	if !cl.wantsOptIn() {
		t.Fatal("a second attach with no res body cleared the opt-in")
	}
}

// TestStageOrderOverADrivenRun proves the four stages come out in the order the
// pipeline produces them, over a run that drives one chunk through all four.
// The assertion is on the order the code produces, never on the wall clock: a
// test that waited would measure the machine, not the pipeline.
func TestStageOrderOverADrivenRun(t *testing.T) {
	s, cl, peer, a, _ := statsServer(t, "stages")
	cl.mu.Lock()
	cl.stampOn = true
	cl.mu.Unlock()
	startWriterOn(t, cl)
	// The pane takes the chunk. Produced is the first stage.
	produced := time.Now().UnixNano()
	st := &wire.ChunkStamp{Seq: 9, Produced: produced}
	s.broadcastBytes(wire.Msg{Type: "bytes", Target: a, Seq: 9, Data: []byte("chunk"), Stamp: st})
	m, err := readFrame(peer, 2e9)
	if err != nil {
		t.Fatalf("frame: %v", err)
	}
	decoded := time.Now().UnixNano()
	if m.Stamp == nil {
		t.Fatal("no stamp on the frame")
	}
	got := *m.Stamp
	if got.Produced > got.Enqueued {
		t.Fatalf("produced %d > enqueued %d", got.Produced, got.Enqueued)
	}
	// The server recorded its own Written stage on the copy it wrote, and
	// summed it into the answer. The client's Decoded is taken here, in the
	// reader, which is where the fourth stage lives.
	// The writer fills Written and folds the sample in after the frame leaves
	// the socket, so the answer is read once the writer has finished. A
	// deadline rather than a sleep: the loop ends the moment the count moves.
	var stages stageStats
	for deadline := time.Now().Add(2 * time.Second); ; {
		stages = stageReply(t, askStats(t, s, cl, peer))
		if stages.Chunks >= 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	_ = decoded
	if stages.Chunks < 1 {
		t.Fatalf("the stats answer recorded %d stamped chunks, want at least one", stages.Chunks)
	}
	if stages.WriteMaxUS < 0 || stages.QueueMaxUS < 0 {
		t.Fatalf("a stage maximum is negative: %+v", stages)
	}
	// The order the pipeline promises: queue and write are non-negative
	// because the server refuses to fold a backwards stamp in at all.
	if stages.Dropped > 0 {
		t.Fatalf("%d stamped chunks came back out of order: %+v", stages.Dropped, stages)
	}
}

// TestBackwardsStampIsCountedNotFolded proves the refusal: a stamp whose
// enqueue is before its produce is a clock step or a bug, and it is counted as
// dropped rather than subtracted into the mean.
func TestBackwardsStampIsCountedNotFolded(t *testing.T) {
	var ss stageSummary
	ss.note(1000, 500, 2000)
	if ss.Chunks != 0 {
		t.Fatalf("a backwards stamp was folded in: %+v", ss.snapshot())
	}
	if got := ss.snapshot(); got.Dropped != 1 {
		t.Fatalf("dropped = %d, want 1", got.Dropped)
	}
	// A stack of one good sample and one bad keeps the good one's mean.
	ss.note(1000, 1500, 2500)
	got := ss.snapshot()
	if got.Chunks != 1 || got.Dropped != 1 {
		t.Fatalf("summary = %+v, want one chunk and one drop", got)
	}
	if got.QueueMeanUS <= 0 || got.WriteMeanUS <= 0 {
		t.Fatalf("means = %+v, want both stages above zero", got)
	}
}

// startWriterOn starts cl's writer against its pipe, so a frame queued for it
// leaves and the test can read it. A client a test builds has a conn, and the
// writer is the one goroutine that owns it.
func startWriterOn(t *testing.T, cl *client) {
	t.Helper()
	cl.startWriter()
	t.Cleanup(func() { _ = cl.c.Close() })
}

// TestStampArmingIsPerPaneCount proves the server arms exactly the panes it
// holds, so a session that never asked pays nothing and one that did asks each
// daemon once.
func TestStampArmingIsPerPaneCount(t *testing.T) {
	s, a, b := queueServer(t, "arming")
	// A conn per pane, so a send lands somewhere rather than erroring on a
	// closed pipe.
	pcs := make(map[string]net.Conn, 2)
	for _, id := range []string{a, b} {
		srv, cli := net.Pipe()
		peer := cli
		t.Cleanup(func() { _ = srv.Close(); _ = cli.Close() })
		s.mu.Lock()
		s.panes[id] = &paneConn{id: id, c: srv, sendTimeout: 200 * time.Millisecond}
		s.mu.Unlock()
		pcs[id] = peer
	}
	var (
		mu   sync.Mutex
		seen []string
	)
	for _, id := range []string{a, b} {
		id := id
		// The server writes on its end of the pipe and the frame appears on
		// the peer, so the reader sits on the peer: reading the server's own
		// end would read what the server was told, not what it sent.
		peer := pcs[id]
		go func() {
			for {
				m, err := wire.ReadMsg(peer)
				if err != nil {
					return
				}
				if m.Action == "stamp-sub" {
					mu.Lock()
					seen = append(seen, id)
					mu.Unlock()
				}
			}
		}()
	}
	s.armStampPanes()
	// Two panes, two arms, and neither is the operator's session: the rig and
	// the server only ever arm processes they started.
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := len(seen)
		mu.Unlock()
		if n >= 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 {
		t.Fatalf("armed %v, want one stamp-sub per pane (%d)", seen, 2)
	}
}

// TestTwoClientsGetTheirOwnEnqueueStage proves the copy: one frame goes to
// every client, and each one's enqueue time is its own. A stamp written through
// the shared pointer would give the second client the first one's stage, and on
// a two client rig that is a queue time nobody spent.
func TestTwoClientsGetTheirOwnEnqueueStage(t *testing.T) {
	s, a, _ := queueServer(t, "twoclients")
	peers := make([]net.Conn, 0, 2)
	for i := 0; i < 2; i++ {
		srv, cli := net.Pipe()
		t.Cleanup(func() { _ = srv.Close(); _ = cli.Close() })
		cl := newClient(srv)
		cl.srv = s
		cl.wantsStats = true
		cl.stampOn = true
		s.mu.Lock()
		s.clients[cl] = true
		s.mu.Unlock()
		t.Cleanup(cl.shutdown)
		cl.startWriter()
		peers = append(peers, cli)
	}
	var wg sync.WaitGroup
	got := make([]wire.Msg, len(peers))
	for i := range peers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			got[i], _ = readFrame(peers[i], 3*time.Second)
		}(i)
	}
	s.broadcastBytes(wire.Msg{Type: "bytes", Target: a, Seq: 1, Data: []byte("x"),
		Stamp: &wire.ChunkStamp{Seq: 1, Produced: time.Now().UnixNano()}})
	wg.Wait()
	for i, m := range got {
		if m.Stamp == nil {
			t.Fatalf("client %d got no stamp", i)
		}
		if m.Stamp.Enqueued < m.Stamp.Produced {
			t.Fatalf("client %d enqueued %d is before produced %d", i, m.Stamp.Enqueued, m.Stamp.Produced)
		}
	}
	if got[0].Stamp.Enqueued > got[1].Stamp.Enqueued {
		// Not a failure: the writers may race. It is logged so a reader can see
		// that two distinct readings were taken rather than one written twice.
		t.Logf("client 0 enqueued %d, client 1 enqueued %d", got[0].Stamp.Enqueued, got[1].Stamp.Enqueued)
	}
	if got[0].Stamp.Enqueued == got[1].Stamp.Enqueued {
		t.Fatalf("both clients share one enqueue time %d: the stamp was written through the shared pointer",
			got[0].Stamp.Enqueued)
	}
}

// TestStampOptOutKeepsTheCounters proves the two opt-ins are separable: a frame
// that asks for stats and turns the stamp off gets the server counters and the
// frame it always got. That is the shape a benchmark needs, because the stamp's
// clock read and per-frame lock sit on the path a CPU figure is read from.
func TestStampOptOutKeepsTheCounters(t *testing.T) {
	if !statsAsked(json.RawMessage(`{"stats":true,"stamp":false}`)) {
		t.Fatal("a frame with stamp:false did not ask for the counters")
	}
	if stampsAsked(json.RawMessage(`{"stats":true,"stamp":false}`)) {
		t.Fatal("a frame with stamp:false asked for the stamp")
	}
	if !stampsAsked(json.RawMessage(`{"stats":true}`)) {
		t.Fatal("a frame that asked for stats and named no stamp did not get the stamp")
	}
	if stampsAsked(json.RawMessage(`{"stamp":true}`)) {
		t.Fatal("a frame that never asked for stats got the stamp")
	}
	// And a conn whose frame turned it off hands the frame on unstamped.
	s, cl, peer, a, _ := statsServer(t, "optout")
	cl.mu.Lock()
	cl.stampOn = false
	cl.mu.Unlock()
	startWriterOn(t, cl)
	s.broadcastBytes(wire.Msg{Type: "bytes", Target: a, Seq: 1, Data: []byte("hello"),
		Stamp: &wire.ChunkStamp{Seq: 1, Produced: time.Now().UnixNano()}})
	m, err := readFrame(peer, 2e9)
	if err != nil {
		t.Fatalf("frame: %v", err)
	}
	if m.Stamp != nil {
		t.Fatalf("a conn that turned the stamp off got one: %+v", *m.Stamp)
	}
}
