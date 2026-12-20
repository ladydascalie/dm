package server

import (
	"encoding/json"
	"net"
	"sync"
	"testing"

	"dm/internal/wire"
)

// The stamp's design constraint is that it must cost nothing when the opt-in is
// off. These benchmarks price the two halves of the off path: the client's
// enqueue, which decides per frame whether to stamp, and the wire marshal of an
// unstamped bytes frame. The assertion is on allocations, not on nanoseconds: a
// wall clock figure on this host is noise, and the regression this guards
// against is an allocation, which is not.

// TestOffPathAllocatesNothing is the assertion the brief asks for, written as a
// test so it fails rather than being read: zero allocations per frame on the
// path a client that never opted in takes.
//
// It measures enqueue, not enqueueLocked, because enqueue is the function that
// carries the stamp branch this unit added: the nil check on m.Stamp, the strip
// for a client that did not ask, and the per-client copy. A test on
// enqueueLocked cannot see any of that, and an earlier version of this file
// measured exactly the wrong one and could not fail on the defect it names.
//
// The test was proved able to fail: a heap allocation injected into enqueue,
// right after its c.mu.Lock and before the stamp branch, turned it red with 1
// alloc per frame, and passed again once the injection was removed.
func TestOffPathAllocatesNothing(t *testing.T) {
	srv, cli := net.Pipe()
	// net.Pipe's Close always returns nil (stdlib net/pipe.go: the once.Do
	// closes localDone and the function returns nil), so there is no error to
	// report from closing either end. The discards in the second test and in
	// both benchmarks are the same nil. A t.Errorf check would never fire.
	t.Cleanup(func() { _ = srv.Close() })
	t.Cleanup(func() { _ = cli.Close() })
	cl := newClient(srv)
	cl.closed = false
	cl.cond = sync.NewCond(&cl.mu)
	// A frame exactly as the pane publishes it when nobody asked for a stamp.
	m := wire.Msg{Type: "bytes", Target: "w1p1", Seq: 1, Data: []byte("a chunk of pane output")}
	got := testing.AllocsPerRun(1000, func() {
		// Enqueue then drain, so the queue never grows across the runs: the
		// measurement is the per-frame decision, not the memory the queue
		// holds. enqueue takes c.mu itself, which is what the real caller does.
		_, _ = cl.enqueue(m)
		cl.mu.Lock()
		cl.queue = cl.queue[:0]
		cl.costs = cl.costs[:0]
		cl.ctrl = cl.ctrl[:0]
		cl.mu.Unlock()
	})
	if got != 0 {
		t.Fatalf("the unstamped enqueue allocated %v per frame, want 0", got)
	}
}

// TestStampedStripAllocatesNothing is the same assertion for the frame that
// carries a stamp and arrives at a client that did not ask: the strip sets the
// pointer to nil on a copy, and a copy of a struct holding a pointer must not
// allocate on the path it takes.
func TestStampedStripAllocatesNothing(t *testing.T) {
	srv, cli := net.Pipe()
	t.Cleanup(func() { _ = srv.Close() })
	t.Cleanup(func() { _ = cli.Close() })
	cl := newClient(srv)
	cl.closed = false
	cl.cond = sync.NewCond(&cl.mu)
	stamp := &wire.ChunkStamp{Seq: 1, Produced: 1}
	m := wire.Msg{Type: "bytes", Target: "w1p1", Seq: 1, Data: []byte("a chunk of pane output"), Stamp: stamp}
	got := testing.AllocsPerRun(1000, func() {
		_, _ = cl.enqueue(m)
		cl.mu.Lock()
		cl.queue = cl.queue[:0]
		cl.costs = cl.costs[:0]
		cl.ctrl = cl.ctrl[:0]
		cl.mu.Unlock()
	})
	if got != 0 {
		t.Fatalf("the strip for an unasked client allocated %v per frame, want 0", got)
	}
}

// BenchmarkUnstampedEnqueue prices the per-frame decision a client that never
// opted in pays: a nil check and the queue push it always did.
func BenchmarkUnstampedEnqueue(b *testing.B) {
	srv, cli := net.Pipe()
	b.Cleanup(func() { _ = srv.Close() })
	b.Cleanup(func() { _ = cli.Close() })
	cl := newClient(srv)
	cl.cond = sync.NewCond(&cl.mu)
	m := wire.Msg{Type: "bytes", Target: "w1p1", Seq: 1, Data: []byte("a chunk of pane output")}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = cl.enqueue(m)
		cl.mu.Lock()
		cl.queue = cl.queue[:0]
		cl.costs = cl.costs[:0]
		cl.ctrl = cl.ctrl[:0]
		cl.mu.Unlock()
	}
}

// BenchmarkStampedEnqueue prices the same push with the opt-in on, so the cost
// the measurement itself adds is a number rather than a claim.
func BenchmarkStampedEnqueue(b *testing.B) {
	srv, cli := net.Pipe()
	b.Cleanup(func() { _ = srv.Close() })
	b.Cleanup(func() { _ = cli.Close() })
	cl := newClient(srv)
	cl.cond = sync.NewCond(&cl.mu)
	cl.wantsStats = true
	cl.stampOn = true
	m := wire.Msg{Type: "bytes", Target: "w1p1", Seq: 1, Data: []byte("a chunk of pane output"),
		Stamp: &wire.ChunkStamp{Seq: 1, Produced: 1}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = cl.enqueue(m)
		cl.mu.Lock()
		cl.queue = cl.queue[:0]
		cl.costs = cl.costs[:0]
		cl.ctrl = cl.ctrl[:0]
		cl.mu.Unlock()
	}
}

// TestUnstampedMarshalIsTheSameShape is the wire half of the off path proved by
// size rather than by eye: a bytes frame with no stamp encodes to exactly the
// bytes it did before the field existed. The literal is written out on purpose;
// comparing against a marshal of the same struct would agree with whatever the
// struct did.
func TestUnstampedMarshalIsTheSameShape(t *testing.T) {
	b, err := json.Marshal(wire.Msg{Type: "bytes", Target: "w1p1", Seq: 3, Data: []byte("xy")})
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"type":"bytes","target":"w1p1","data":"eHk=","seq":3}`
	if string(b) != want {
		t.Fatalf("unstamped frame = %s,\nwant %s", b, want)
	}
}

// BenchmarkUnstampedMarshal prices the hot path's encode with no stamp, and
// BenchmarkStampedMarshal the same frame with one, so the measurement's own
// encode cost is a number rather than a claim. Neither asserts an allocation:
// json.Marshal allocates its output buffer, and that cost is the same before and
// after this unit. The assertion on allocations is TestOffPathAllocatesNothing,
// which is about the per-frame decision rather than the encode.
func BenchmarkUnstampedMarshal(b *testing.B) {
	m := wire.Msg{Type: "bytes", Target: "w1p1", Seq: 3, Data: []byte("a chunk of pane output")}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := json.Marshal(m); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkStampedMarshal is the same frame carrying a stamp.
func BenchmarkStampedMarshal(b *testing.B) {
	m := wire.Msg{Type: "bytes", Target: "w1p1", Seq: 3, Data: []byte("a chunk of pane output"),
		Stamp: &wire.ChunkStamp{Seq: 3, Produced: 1, Enqueued: 2}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := json.Marshal(m); err != nil {
			b.Fatal(err)
		}
	}
}
