package server

// What a frame costs the server to price, and what one snapshot costs to build.
//
// msgBytes is the server's own price for a queued frame, and enqueueLocked calls
// it once per frame per client while s.mu is held. A snapshot or a screen frame
// carries its payload in Snap or VTSnap, so msgBytes marshals that payload to
// find its size: one marshalled snapshot per client, serialised under the lock.
// That is suspect 2 of the performance draft, and these benchmarks are what
// gives it a number.
//
// snapshotLocked is suspect 3: it builds a whole session view, and the tree it
// holds is a copy, so one call is one walk of every pane plus one clone.

import (
	"encoding/json"
	"testing"

	"dm/internal/layout"
	"dm/internal/session"
	"dm/internal/vt"
	"dm/internal/wire"
)

// benchStateRoot is a path no benchmark creates. A snapshot never saves, so
// nothing opens it; giving the state a root outside the operator's tree means an
// accidental save fails instead of writing the live session file.
const benchStateRoot = "/nonexistent/dm-bench"

// benchPanes builds a session of n panes in one window, tiled as one row, so the
// layout has real rectangles to hand out. It leaves every pane's cwd empty:
// gitFor answers at once for an empty directory, so the fixture spawns no
// goroutine and reads no repository.
func benchPanes(n int) *session.State {
	st := session.NewStateAt(benchStateRoot, "bench")
	w := st.ActiveWindow()
	kids := make([]*layout.Node, 0, n)
	for i := 1; i <= n; i++ {
		id := w.NewPaneID()
		kids = append(kids, &layout.Node{Pane: id})
		st.Panes[id] = &session.PaneState{Cols: 80, Rows: 24, Name: "w1p" + two(i)}
	}
	w.Root = &layout.Node{Dir: "row", Kids: kids}
	w.Focus = kids[n/2].Pane
	return st
}

// two renders a small index as two digits, so pane names and ids do not move
// the fixture's size as the pane count grows.
func two(i int) string {
	if i < 10 {
		return "0" + string(rune('0'+i))
	}
	return string(rune('0'+i/10)) + string(rune('0'+i%10))
}

// benchServer builds the in-process server the snapshots run on, with one live
// pane conn per pane so the snapshot takes the status branch it takes in a real
// session.
func benchServer(n int) *server {
	st := benchPanes(n)
	s := railServer(st)
	for id := range st.Panes {
		s.panes[id] = &paneConn{id: id, st: wire.Status{State: "idle", App: "shell"}}
	}
	return s
}

// benchMsg is a bytes frame as a pane publishes one: 32 KiB of output.
func benchMsgBytesFrame() wire.Msg {
	data := make([]byte, 32<<10)
	for i := range data {
		data[i] = byte('a' + i%26)
	}
	return wire.Msg{Type: "bytes", Target: "w1p1", Seq: 7, Data: data}
}

// benchScreen is a screen frame's payload: one pane's 80x24 terminal, filled
// with the shape a shell leaves behind, so most cells carry a style or a rune
// and the snapshot is not a page of nulls.
func benchScreen() *vt.Snapshot {
	term := vt.NewTerm(80, 24)
	row := []byte("ok  \tdm/internal/server\t0.412s  PASS  see docs/internals/perf.md\r\n")
	for i := 0; i < 24; i++ {
		term.Write(row)
	}
	term.Write([]byte("\x1b[1;32m$\x1b[0m go test ./internal/server/"))
	term.Flush()
	return term.Snapshot()
}

// benchSink keeps the priced frame and the built snapshot live, so the compiler
// cannot drop the work these benchmarks exist to measure.
var (
	benchSinkBytes int
	benchSinkSnap  *wire.Snapshot
)

// BenchmarkMsgBytes prices one frame the way enqueueLocked does, per frame
// kind. A bytes frame is priced from len(Data) with no encode at all, so its
// number is arithmetic; a snapshot and a screen frame are priced by marshalling
// their payload, so their number is a full JSON encode of the picture.
func BenchmarkMsgBytes(b *testing.B) {
	snap := benchServer(30)
	bytesFrame := benchMsgBytesFrame()
	snapshotFrame := wire.Msg{Type: "snapshot", Snap: snap.snapshotLocked()}
	screenFrame := wire.Msg{Type: "screen", Target: "w1p1", VTSnap: benchScreen()}

	for _, c := range []struct {
		name  string
		frame wire.Msg
	}{
		{"bytes", bytesFrame},
		{"snapshot", snapshotFrame},
		{"vtsnap", screenFrame},
	} {
		b.Run(c.name, func(b *testing.B) {
			// What the socket writes for this frame, against what msgBytes
			// charges it: the gap is base64, once per frame on the way out.
			encoded, err := json.Marshal(c.frame)
			if err != nil {
				b.Fatalf("marshal: %v", err)
			}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				benchSinkBytes = msgBytes(c.frame)
			}
			b.StopTimer()
			b.ReportMetric(float64(benchSinkBytes), "wire-B/op")
			b.ReportMetric(float64(len(encoded)), "socket-B/op")
		})
	}
}

// BenchmarkSnapshotLocked prices one session view, built under s.mu.
func BenchmarkSnapshotLocked(b *testing.B) {
	for _, n := range []int{1, 8, 32, 64} {
		b.Run(two(n)+"panes", func(b *testing.B) {
			s := benchServer(n)
			// Warm once outside the timer: the first call fills the git and
			// status caches a steady session already holds.
			snap := snapshot(s)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				s.mu.Lock()
				snap = s.snapshotLocked()
				s.mu.Unlock()
			}
			b.StopTimer()
			benchSinkSnap = snap
			// What one client's enqueue then marshals to price this same
			// snapshot: the per-client tax suspect 2 names.
			b.ReportMetric(float64(msgBytes(wire.Msg{Type: "snapshot", Snap: snap})),
				"wire-B/op")
		})
	}
}

// screenBytes is what a frame rides on the socket.
func screenBytes(t *testing.T, m wire.Msg) int {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return len(b)
}

// TestBenchSnapshotShape guards the fixtures both benchmarks rest on: a session
// of n panes builds a snapshot that lists every one of them, the pricing of a
// bytes frame is the raw length plus the envelope's constant, and the snapshot
// frame's price is larger than its payload alone.
func TestBenchSnapshotShape(t *testing.T) {
	for _, n := range []int{1, 8, 32, 64} {
		s := benchServer(n)
		snap := snapshot(s)
		if len(snap.Panes) != n {
			t.Fatalf("%d panes built a snapshot of %d", n, len(snap.Panes))
		}
		if len(snap.All) != n {
			t.Fatalf("%d panes built an All list of %d", n, len(snap.All))
		}
		if snap.Root == nil {
			t.Fatalf("%d panes built a snapshot with no tree", n)
		}
		if snap.Root == s.st.ActiveWindow().Root {
			t.Fatalf("%d panes built a snapshot that shares the live tree", n)
		}
		// The fixture must stay hermetic. gitFor starts a goroutine that shells
		// out to git the first time it sees a directory, so an empty cwd is the
		// whole reason this benchmark leaves nothing running behind it.
		s.branchMu.Lock()
		branches := len(s.branches)
		s.branchMu.Unlock()
		if branches != 0 {
			t.Fatalf("%d panes put %d directories on the git cache: the fixture spawned a probe",
				n, branches)
		}
	}

	frame := benchMsgBytesFrame()
	got := msgBytes(frame)
	if want := 64 + len(frame.Data); got != want {
		t.Fatalf("a %d byte bytes frame prices at %d, want %d: the pricing changed shape",
			len(frame.Data), got, want)
	}
	// The raw length is the price, and the socket writes base64: the same frame
	// costs a third more on the wire than the output bound was charged for. That
	// gap is what BenchmarkMsgBytes/socket-B/op reports.
	screen := wire.Msg{Type: "screen", Target: "w1p1", VTSnap: benchScreen()}
	if n := msgBytes(screen); n <= 64 {
		t.Fatalf("an 80x24 screen prices at %d, want a marshalled picture", n)
	}
	// A snapshot and a screen frame carry their payload as a JSON object, so
	// their price is the socket's size and there is no gap to report. Only a
	// bytes frame is mispriced, because only its payload is a []byte.
	encoded, err := json.Marshal(wire.Msg{Type: "bytes", Data: frame.Data})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if len(encoded) <= got {
		t.Fatalf("a bytes frame rides %d bytes and prices at %d: the base64 gap is gone",
			len(encoded), got)
	}
	t.Logf("bytes frame %d prices at %d and rides %d; screen frame prices at %d and rides %d",
		len(frame.Data), got, len(encoded), msgBytes(screen), screenBytes(t, screen))
}
