package box_test

// What one post costs a box that K readers are waiting on.
//
// The box's own share of a post is the append, the trim measure and the trim
// itself, and the readers' share is one scan of the log each. The log sits at
// its entry cap, because that is the steady state of a session that posts: the
// trim runs on every post, and every parked reader walks the log looking for
// what it has not seen.
//
// This is an external test package on purpose. session imports box, so a
// benchmark inside package box cannot reach session.TrimBox, and the trim is the
// costliest thing a post does inside the box: it marshals the whole log to
// measure it. What stays out of reach is the server's own share, listed here so
// the number is read honestly: boxStoreLocked runs secrets.RedactText over the
// message and the body, boxWakeLocked nudges the K waiters, State.Save marshals
// the whole state and fsyncs it, and broadcastLocked queues a frame per attached
// client. None of that is priced below.

import (
	"encoding/json"
	"testing"
	"time"

	"dm/internal/box"
	"dm/internal/session"
)

// benchKey is one reader's filter: an exact topic, so Match has a string
// compare to run per entry.
func benchKey(i int) string { return "lane/perf/w" + num(i) }

// num renders a small index without importing strconv into a hot loop.
func num(i int) string {
	if i < 10 {
		return string(rune('0' + i))
	}
	return string(rune('0'+i/10)) + string(rune('0'+i%10))
}

// benchLog is a box at the entry cap, filled the way a busy fleet fills one:
// short notes spread over fifty topics.
func benchLog() []box.Entry {
	at := time.Unix(1_700_000_000, 0).UTC()
	log := make([]box.Entry, 0, box.MaxEntries)
	for i := 0; i < box.MaxEntries; i++ {
		log = append(log, box.Entry{
			Seq: i + 1, At: at, From: "w1p1",
			Key:   benchKey(i % 50),
			State: box.StateNote, Msg: "built the corpus and ran the benchmark",
		})
	}
	return log
}

// benchState wraps the log in the session state TrimBox reads, so the trim runs
// against the real type. The root stays empty: nothing in this benchmark saves,
// so there is no directory to reach.
func benchState(log []box.Entry) *session.State {
	st := &session.State{Name: "bench"}
	st.Box = log
	return st
}

// benchReader is one reader's place in the log: its filter and the highest seq
// it has been served. That is box.Watch minus the time and the parked flag,
// which no scan reads.
type benchReader struct {
	key string
	seq int
}

// next runs the scan a parked reader runs when a post wakes it: the oldest entry
// past its cursor that matches its filter. It is the loop boxFindLocked runs in
// the server, and it reports how many entries it walked, so the benchmark can
// state what one post charged one reader.
func (r *benchReader) next(log []box.Entry) int {
	walked := 0
	for i := range log {
		walked++
		if !box.Match(log[i], r.key, "", &r.seq) {
			continue
		}
		r.seq = log[i].Seq
		return walked
	}
	return walked
}

// benchKept pins what the run produced, so the compiler cannot drop the work and
// a test can read what the benchmark did.
var (
	benchKept   int
	benchWalked int
	benchBoxB   int
)

// BenchmarkBoxFanout prices one post against K waiting readers. Each iteration
// appends an entry, runs the trim a post runs, then scans for every reader. The
// scan starts at the head of the log, so the cost is the log's length per reader
// per post: that product is what this benchmark exists to show.
func BenchmarkBoxFanout(b *testing.B) {
	for _, k := range []int{1, 10, 50} {
		b.Run(num(k)+"readers", func(b *testing.B) {
			log := benchLog()
			st := benchState(log)
			readers := make([]benchReader, k)
			for i := range readers {
				readers[i] = benchReader{key: benchKey(i), seq: box.MaxEntries}
			}
			at := time.Unix(1_700_000_000, 0).UTC()
			seq := box.MaxEntries
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				seq++
				st.Box = append(st.Box, box.Entry{
					Seq: seq, At: at, From: "w1p1",
					Key: benchKey(i % k), State: box.StateNote,
					Msg: "built the corpus and ran the benchmark",
				})
				st.TrimBox()
				walked := 0
				for j := range readers {
					walked += readers[j].next(st.Box)
				}
				benchWalked = walked
			}
			b.StopTimer()
			benchKept = len(st.Box)
			if b, err := json.Marshal(st.Box); err == nil {
				benchBoxB = len(b)
			}
			b.ReportMetric(float64(benchWalked), "entries-walked/op")
			b.ReportMetric(float64(benchBoxB), "box-B")
		})
	}
}

// TestBoxFanoutFixture pins what the benchmark assumes: the log sits at the
// entry cap, one trim measure is the whole log, every reader is served by a post
// whose topic it filters, and a scan of the newest entry walks the whole log.
// That last number is the finding the benchmark reports, so a change to Match or
// to the scan order that fixed it would fail here.
func TestBoxFanoutFixture(t *testing.T) {
	st := benchState(benchLog())
	if len(st.Box) != box.MaxEntries {
		t.Fatalf("the fixture holds %d entries, want the cap %d", len(st.Box), box.MaxEntries)
	}

	// One post and one trim, the way the benchmark runs an iteration.
	st.Box = append(st.Box, box.Entry{
		Seq: box.MaxEntries + 1, At: time.Unix(1_700_000_001, 0).UTC(),
		From: "w1p1", Key: benchKey(0), State: box.StateNote, Msg: "one more post",
	})
	st.TrimBox()
	if len(st.Box) > box.MaxEntries {
		t.Fatalf("the trim left %d entries, above the cap %d", len(st.Box), box.MaxEntries)
	}
	last := st.Box[len(st.Box)-1]
	if last.Seq != box.MaxEntries+1 {
		t.Fatalf("the trim dropped the post it was given: newest seq is %d", last.Seq)
	}

	// A reader that has seen the whole log is served by the next post, and the
	// scan for it walks the log.
	r := benchReader{key: benchKey(0), seq: last.Seq - 1}
	if walked := r.next(st.Box); walked != len(st.Box) {
		t.Fatalf("the scan walked %d entries to serve the newest of %d: the walk is no longer the whole log",
			walked, len(st.Box))
	}
	if r.seq != last.Seq {
		t.Fatalf("the reader settled on seq %d, want %d", r.seq, last.Seq)
	}

	// A reader whose filter matched nothing walks the log and stops.
	// box.Entry is always fully present on the wire, so an empty key is a key
	// no post carries.
	r = benchReader{key: "nothing/matches/this", seq: 0}
	if walked := r.next(st.Box); walked != len(st.Box) {
		t.Fatalf("the unmatched scan walked %d entries of %d", walked, len(st.Box))
	}
	if r.seq != 0 {
		t.Fatalf("an unmatched scan advanced the cursor to %d", r.seq)
	}
}
