package pane

import (
	"bytes"
	"encoding/json"
	"net"
	"testing"
	"time"

	"dm/internal/vt"
	"dm/internal/wire"
)

// These tests drive the record lane over the pane's own socket, with no pty: the
// subscriber asks for records and the pane publishes the way its read loop does.
// What a test sees is what a client sees.

// recordPane is a pane with no pty: the record lane needs the VT, the ring, the
// subscriber set and an id for the frames it targets.
func recordPane(t *testing.T, cols, rows int) *paneProc {
	t.Helper()
	return &paneProc{
		id: "w1p1", vt: vt.NewTerm(cols, rows), ring: NewRing(ringDefault),
		subs: map[*subConn]bool{}, st: wire.Status{State: "idle"},
	}
}

// dialRecords attaches one conn, asks for records, and returns the conn's frames
// and the frames the subscription itself produced, up to and including the
// reply. The pane registers the subscriber under its lock before it replies, so
// a publish after this call is streamed.
func dialRecords(t *testing.T, p *paneProc) (chan wire.Msg, []wire.Msg) {
	t.Helper()
	return dialRecordsOn(t, p, 1)
}

// dialRecordsOn is dialRecords with the request id the caller wants, so a
// re-subscription on a fresh conn is told apart.
func dialRecordsOn(t *testing.T, p *paneProc, id int) (chan wire.Msg, []wire.Msg) {
	t.Helper()
	serve, cli := net.Pipe()
	t.Cleanup(func() { _ = cli.Close() })
	go p.serve(serve)
	msgs := pump(cli)
	if err := wire.WriteMsg(cli, wire.Msg{Type: "req", Action: "record-sub", ID: id}); err != nil {
		t.Fatalf("send record-sub: %v", err)
	}
	var first []wire.Msg
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m, ok := <-msgs:
			if !ok {
				t.Fatal("the conn closed before the record-sub reply")
			}
			first = append(first, m)
			if m.Type == "resp" && m.ID == id {
				if !m.OK {
					t.Fatalf("record-sub refused: %s", m.Error)
				}
				return msgs, first
			}
		case <-deadline:
			t.Fatal("no record-sub reply within 5s")
		}
	}
}

// recordTypes lists the record types of a set of frames, in order.
func recordTypes(t *testing.T, msgs []wire.Msg) []string {
	t.Helper()
	var out []string
	for _, m := range msgs {
		if m.Type != "record" {
			continue
		}
		out = append(out, recordTypeOf(t, m))
	}
	return out
}

// recordTypeOf reads one frame's record type.
func recordTypeOf(t *testing.T, m wire.Msg) string {
	t.Helper()
	var head struct {
		T string `json:"t"`
	}
	if err := json.Unmarshal(m.Rec, &head); err != nil {
		t.Fatalf("record %s: %v", m.Rec, err)
	}
	return head.T
}

// nextRecords gathers record frames until stop says it has seen enough.
func nextRecords(t *testing.T, msgs chan wire.Msg, what string, stop func([]wire.Msg) bool) []wire.Msg {
	t.Helper()
	var got []wire.Msg
	deadline := time.After(5 * time.Second)
	for !stop(got) {
		select {
		case m, ok := <-msgs:
			if !ok {
				t.Fatalf("%s: the conn closed after %d frames", what, len(got))
			}
			if m.Type == "record" {
				got = append(got, m)
			}
		case <-deadline:
			t.Fatalf("%s: %d record frames in 5s, want more", what, len(got))
		}
	}
	return got
}

// recordFrameText is the text a line record carries.
func recordFrameText(t *testing.T, m wire.Msg) string {
	t.Helper()
	var body struct {
		S []Span `json:"s"`
	}
	if err := json.Unmarshal(m.Rec, &body); err != nil {
		t.Fatalf("record %s: %v", m.Rec, err)
	}
	var b bytes.Buffer
	for _, s := range body.S {
		b.WriteString(s.Text)
	}
	return b.String()
}

// recordFrameSeq reads one frame's sequence number.
func recordFrameSeq(t *testing.T, m wire.Msg) uint64 {
	t.Helper()
	var head struct {
		Seq uint64 `json:"seq"`
	}
	if err := json.Unmarshal(m.Rec, &head); err != nil {
		t.Fatalf("record %s: %v", m.Rec, err)
	}
	return head.Seq
}

// TestRecordSubSendsTheScreenThenStreams proves a record subscription takes the
// style table, the modes, the visible screen and the cursor before it replies,
// and that the pane then streams lines in order with one sequence number each.
func TestRecordSubSendsTheScreenThenStreams(t *testing.T) {
	t.Parallel()
	p := recordPane(t, 40, 6)

	msgs, first := dialRecords(t, p)
	types := recordTypes(t, first)
	want := []string{RecStyles, RecMode, RecLines, RecCursor}
	if len(types) != len(want) {
		t.Fatalf("the subscription sent %v, want %v", types, want)
	}
	for i := range want {
		if types[i] != want[i] {
			t.Fatalf("the subscription sent %v, want %v", types, want)
		}
	}
	var last uint64
	for i, m := range first {
		if m.Type != "record" {
			continue
		}
		seq := recordFrameSeq(t, m)
		if i > 0 && seq != last+1 {
			t.Fatalf("record %d carries seq %d after %d, want the next number", i, seq, last)
		}
		last = seq
		if m.Target != p.id {
			t.Errorf("record frame targets %q, want the pane id", m.Target)
		}
	}

	p.mu.Lock()
	p.publishLocked([]byte("$ echo hi\r\nhi\r\n"))
	p.mu.Unlock()

	streamed := nextRecords(t, msgs, "the transcript", func(got []wire.Msg) bool {
		for _, m := range got {
			if recordTypeOf(t, m) == RecLine && recordFrameText(t, m) == "hi" {
				return true
			}
		}
		return false
	})
	seq := last
	for _, m := range streamed {
		got := recordFrameSeq(t, m)
		if got <= seq {
			t.Fatalf("record seq %d does not follow %d", got, seq)
		}
		seq = got
	}
	var lines []string
	for _, m := range streamed {
		if recordTypeOf(t, m) == RecLine {
			lines = append(lines, recordFrameText(t, m))
		}
	}
	if len(lines) < 2 || lines[0] != "$ echo hi" || lines[1] != "hi" {
		t.Fatalf("the streamed lines are %q, want the transcript's lines in order", lines)
	}
}

// TestRecordLaneKeepsTheTUIBytesIdentical proves the lane is additive: a pane
// with a record subscriber hands a bytes subscriber the same frames, and answers
// the same screen, as a pane with none.
func TestRecordLaneKeepsTheTUIBytesIdentical(t *testing.T) {
	t.Parallel()
	plain := recordPane(t, 30, 4)
	watched := recordPane(t, 30, 4)

	plainBytes, plainEnd := subPipe(t, plain, 0)
	plainMsgs := pump(plainEnd)
	watchedBytes, watchedEnd := subPipe(t, watched, 0)
	watchedMsgs := pump(watchedEnd)
	dialRecords(t, watched)

	payloads := []string{"$ ls\r\n", "README.md  go.mod\r\n", "second line\r\n"}
	for _, s := range payloads {
		plain.mu.Lock()
		plain.publishLocked([]byte(s))
		plain.mu.Unlock()
		watched.mu.Lock()
		watched.publishLocked([]byte(s))
		watched.mu.Unlock()
	}
	want := []byte(joinStrings(payloads))
	if got := readBytes(t, plainMsgs, len(want), "the plain pane"); !bytes.Equal(got, want) {
		t.Fatalf("the plain pane's bytes are %q, want the output", got)
	}
	if got := readBytes(t, watchedMsgs, len(want), "the watched pane"); !bytes.Equal(got, want) {
		t.Fatalf("the watched pane's bytes are %q, want the plain pane's", got)
	}

	plainScreen := askScreen(t, plain)
	watchedScreen := askScreen(t, watched)
	if plainScreen != watchedScreen {
		t.Fatalf("the watched pane's screen differs from the plain pane's:\n%s\n%s", watchedScreen, plainScreen)
	}
	_ = plainBytes
	_ = watchedBytes
}

// joinStrings concatenates what a test writes, as one payload.
func joinStrings(parts []string) string {
	var b bytes.Buffer
	for _, s := range parts {
		b.WriteString(s)
	}
	return b.String()
}

// askScreen asks a pane for its visible screen over its own socket and returns
// the snapshot as JSON, so two panes are compared frame for frame.
func askScreen(t *testing.T, p *paneProc) string {
	t.Helper()
	serve, cli := net.Pipe()
	t.Cleanup(func() { _ = cli.Close() })
	go p.serve(serve)
	if err := wire.WriteMsg(cli, wire.Msg{Type: "req", Action: "screen", ID: 9}); err != nil {
		t.Fatalf("send screen: %v", err)
	}
	msgs := pump(cli)
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m, ok := <-msgs:
			if !ok {
				t.Fatal("the conn closed before the screen reply")
			}
			if m.Type == "screen" && m.VTSnap != nil {
				b, err := m.VTSnap.Encode()
				if err != nil {
					t.Fatalf("encode the screen: %v", err)
				}
				return string(b)
			}
		case <-deadline:
			t.Fatal("no screen reply within 5s")
		}
	}
}

// TestNoRecordSubscriberDoesNoRecordWork proves the gate: with no record
// subscriber the pane builds no record at all, and the first record-sub is what
// attaches the emitter.
func TestNoRecordSubscriberDoesNoRecordWork(t *testing.T) {
	t.Parallel()
	p := recordPane(t, 40, 6)
	_, cli := subPipe(t, p, 0)
	msgs := pump(cli)

	const chunk = "a line of output\r\nsecond line\r\n"
	for i := 0; i < 20; i++ {
		p.mu.Lock()
		p.publishLocked([]byte(chunk))
		p.mu.Unlock()
	}
	p.mu.Lock()
	rec := p.rec
	p.mu.Unlock()
	if rec != nil {
		t.Fatal("the pane built a record emitter with no record subscriber")
	}

	// Nothing on the wire is a record frame, and the bytes still arrive.
	got := readBytes(t, msgs, len(chunk)*20, "the bytes subscriber")
	if len(got) == 0 {
		t.Fatal("the bytes subscriber received nothing")
	}
	for _, m := range drainFrames(t, msgs, 100*time.Millisecond) {
		if m.Type == "record" {
			t.Fatalf("a record frame was written with no record subscriber: %s", m.Rec)
		}
	}

	// The first subscriber attaches the emitter and takes the content.
	msgs2, first := dialRecords(t, p)
	if n := len(recordTypes(t, first)); n == 0 {
		t.Fatal("the subscription sent no records")
	}
	p.mu.Lock()
	attached := p.rec != nil
	p.mu.Unlock()
	if !attached {
		t.Fatal("the emitter was not attached by the record subscription")
	}
	p.mu.Lock()
	p.publishLocked([]byte("after the first subscriber\r\n"))
	p.mu.Unlock()
	nextRecords(t, msgs2, "the content after the first subscription", func(got []wire.Msg) bool {
		for _, m := range got {
			if recordTypeOf(t, m) == RecLine && recordFrameText(t, m) == "after the first subscriber" {
				return true
			}
		}
		return false
	})
}

// drainFrames reads what a conn sent in the window and stops.
func drainFrames(t *testing.T, msgs chan wire.Msg, window time.Duration) []wire.Msg {
	t.Helper()
	deadline := time.After(window)
	var out []wire.Msg
	for {
		select {
		case m, ok := <-msgs:
			if !ok {
				return out
			}
			out = append(out, m)
		case <-deadline:
			return out
		}
	}
}

// TestRecordSubscriberGetsNoBytes proves one content mode per subscriber: a
// record subscriber is handed records and never the byte stream, and a byte
// subscriber beside it is untouched.
func TestRecordSubscriberGetsNoBytes(t *testing.T) {
	t.Parallel()
	p := recordPane(t, 40, 6)
	records, _ := dialRecords(t, p)
	_, bytesEnd := subPipe(t, p, 0)
	bytesMsgs := pump(bytesEnd)

	p.mu.Lock()
	p.publishLocked([]byte("hello records\r\n"))
	p.mu.Unlock()

	if got := readBytes(t, bytesMsgs, 15, "the bytes subscriber"); string(got) != "hello records\r\n" {
		t.Fatalf("the bytes subscriber got %q", got)
	}
	for _, m := range nextRecords(t, records, "the records", func(got []wire.Msg) bool { return len(got) > 0 }) {
		if m.Type != "record" {
			t.Fatalf("a record subscriber was handed a %q frame", m.Type)
		}
	}
	for _, m := range drainFrames(t, records, 50*time.Millisecond) {
		if m.Type == "bytes" {
			t.Fatalf("a record subscriber was handed a bytes frame")
		}
	}
}

// TestRecordSubSwitchesPicturesOff proves the content modes are exclusive: a
// picture subscriber that asks for records becomes a record subscriber, and the
// pane stops pushing it screens.
func TestRecordSubSwitchesPicturesOff(t *testing.T) {
	t.Parallel()
	p := recordPane(t, 40, 6)

	serve, cli := net.Pipe()
	t.Cleanup(func() { _ = cli.Close() })
	go p.serve(serve)
	msgs := pump(cli)
	if err := wire.WriteMsg(cli, wire.Msg{Type: "req", Action: "screen-sub", ID: 1}); err != nil {
		t.Fatalf("send screen-sub: %v", err)
	}
	waitFor(t, 5*time.Second, func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return len(p.picSubsLocked()) == 1
	}, "the picture subscription")
	// The subscription's own picture, before the switch.
	drainFrames(t, msgs, 100*time.Millisecond)
	if err := wire.WriteMsg(cli, wire.Msg{Type: "req", Action: "record-sub", ID: 2}); err != nil {
		t.Fatalf("send record-sub: %v", err)
	}
	waitFor(t, 5*time.Second, func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return len(p.recordSubsLocked()) == 1 && len(p.picSubsLocked()) == 0
	}, "the conn to become a record subscriber alone")

	// The picture lane no longer pushes to this conn.
	p.mu.Lock()
	p.schedulePicsLocked()
	p.mu.Unlock()
	for _, m := range drainFrames(t, msgs, 250*time.Millisecond) {
		if m.Type == "screen" {
			t.Fatal("a record subscriber was handed a screen frame")
		}
	}
}

// TestSlowRecordSubscriberEvictedAndRecovers proves the existing bound still
// applies: a record subscriber that stops reading is evicted, the pane detaches
// the emitter, and a fresh subscription takes the visible screen and the stream
// again.
func TestSlowRecordSubscriberEvictedAndRecovers(t *testing.T) {
	t.Parallel()
	p := recordPane(t, 200, 40)
	stuck, stuckEnd := subPipe(t, p, time.Second)
	p.mu.Lock()
	p.recorderLocked()
	stuck.recs = true
	p.mu.Unlock()

	// Far more records than the subscriber's queue bound: every row of output
	// is a line record, and the queue is one MiB.
	line := bytes.Repeat([]byte("x"), 200)
	for i := 0; i < 8000; i++ {
		p.mu.Lock()
		p.publishLocked(append(line, '\r', '\n'))
		p.mu.Unlock()
	}

	waitFor(t, 10*time.Second, func() bool { return p.subEvictions() >= 1 }, "the eviction")
	p.mu.Lock()
	_, still := p.subs[stuck]
	detached := p.rec != nil && len(p.rec.Take()) == 0 && len(p.rec.Take()) == 0
	p.mu.Unlock()
	if still {
		t.Fatal("the stuck record subscriber is still in the pane's map")
	}
	if !detached {
		t.Fatal("the emitter kept its queue after the last record subscriber was evicted")
	}
	closedSoon(t, stuckEnd, time.Second, "the stuck record subscriber")

	// The evicted client reconnects: it starts from the visible screen, and the
	// stream continues from there.
	msgs, first := dialRecordsOn(t, p, 2)
	types := recordTypes(t, first)
	if len(types) < 3 || types[0] != RecStyles || types[len(types)-1] != RecCursor {
		t.Fatalf("the re-subscription sent %v, want a table, the content and the cursor", types)
	}
	p.mu.Lock()
	p.publishLocked([]byte("after the eviction\r\n"))
	p.mu.Unlock()
	streamed := nextRecords(t, msgs, "the stream after an eviction", func(got []wire.Msg) bool {
		for _, m := range got {
			if recordTypeOf(t, m) == RecLine && recordFrameText(t, m) == "after the eviction" {
				return true
			}
		}
		return false
	})
	if len(streamed) == 0 {
		t.Fatal("the re-subscribed client received no records")
	}
}

// TestRecordStreamEndsWithTheExitRecord proves the stream names its own end: the
// pty's last bytes become records, then the exit record, and only then the exit
// frame a client already knows. A record client waits on the stream, so a stream
// that stops without a word is the silence the spec forbids.
func TestRecordStreamEndsWithTheExitRecord(t *testing.T) {
	t.Parallel()
	r, w := ptyPipe(t)
	p := &paneProc{
		id: "w1p1", vt: vt.NewTerm(20, 5), ring: NewRing(ringDefault),
		subs: map[*subConn]bool{}, st: wire.Status{State: "idle"}, ptmx: testPty{r},
	}
	msgs, _ := dialRecords(t, p)
	go p.readLoop()

	if _, err := w.Write([]byte("bye\r\n")); err != nil {
		t.Fatal(err)
	}
	nextRecords(t, msgs, "the last line", func(got []wire.Msg) bool {
		for _, m := range got {
			if recordTypeOf(t, m) == RecLine && recordFrameText(t, m) == "bye" {
				return true
			}
		}
		return false
	})

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m, ok := <-msgs:
			if !ok {
				t.Fatal("the conn closed before the exit record")
			}
			if m.Type == "exit" {
				t.Fatal("the exit frame arrived before the exit record")
			}
			if m.Type != "record" || recordTypeOf(t, m) != "exit" {
				continue
			}
			var body struct {
				Pane string `json:"pane"`
				Seq  uint64 `json:"seq"`
			}
			if err := json.Unmarshal(m.Rec, &body); err != nil {
				t.Fatalf("the exit record: %v", err)
			}
			if body.Pane != p.id {
				t.Errorf("the exit record names %q, want the pane id", body.Pane)
			}
			if body.Seq != 0 {
				t.Errorf("the exit record carries seq %d, want none: it is not part of the numbered stream", body.Seq)
			}
			return
		case <-deadline:
			t.Fatal("no exit record within 5s")
		}
	}
}

// TestRecordLaneDeliversALargeBurstInOrder proves the stream stays whole under a
// burst: one publish commits thousands of lines, every one arrives, the sequence
// numbers run one apart with no gap, and the text is in the order the program
// wrote it. The emitter's queue bound is a stop on a bug, so a burst inside one
// read chunk must never trip it.
func TestRecordLaneDeliversALargeBurstInOrder(t *testing.T) {
	t.Parallel()
	p := recordPane(t, 200, 40)
	msgs, _ := dialRecords(t, p)

	const lines = 8000
	var payload bytes.Buffer
	for i := 0; i < lines; i++ {
		payload.WriteString("line ")
		payload.WriteString(itoa(i))
		payload.WriteString("\r\n")
	}
	// Published in read-sized chunks, the way the pty reader hands it over: one
	// chunk is one pass, and a subscriber's writer drains between passes.
	const chunk = 32 << 10
	full := payload.Bytes()
	for from := 0; from < len(full); from += chunk {
		to := min(from+chunk, len(full))
		p.mu.Lock()
		p.publishLocked(full[from:to])
		p.mu.Unlock()
	}

	var got []string
	at := map[uint64]int{}
	var last uint64
	apply := func(m wire.Msg) {
		// Every record is numbered, whatever its type, so the stream is checked
		// whole: a gap would be a record the pane lost.
		if seq := recordFrameSeq(t, m); last > 0 && seq != last+1 {
			t.Fatalf("record seq %d follows %d: a gap nothing named", seq, last)
		} else {
			last = seq
		}
		typ := recordTypeOf(t, m)
		switch typ {
		case RecDrop:
			t.Fatalf("the burst was cut: %s", m.Rec)
		case RecLine:
			at[recordFrameSeq(t, m)] = len(got)
			got = append(got, recordFrameText(t, m))
		case RecUpdate:
			// A read chunk that ends mid-line emits the row as it stood and
			// completes it with an update: a client folds the two.
			var body struct {
				Of uint64 `json:"of"`
			}
			if err := json.Unmarshal(m.Rec, &body); err != nil {
				t.Fatalf("update %s: %v", m.Rec, err)
			}
			if i, ok := at[body.Of]; ok {
				got[i] = recordFrameText(t, m)
			}
		}
	}
	deadline := time.After(10 * time.Second)
	for len(got) < lines {
		select {
		case m, ok := <-msgs:
			if !ok {
				t.Fatalf("the conn closed after %d of %d lines", len(got), lines)
			}
			if m.Type == "record" {
				apply(m)
			}
		case <-deadline:
			t.Fatalf("%d of %d lines in 10s", len(got), lines)
		}
	}
	// The tail of the last lines may still be on its way as updates, and the
	// cursor heartbeat follows the burst.
	for _, m := range drainFrames(t, msgs, 200*time.Millisecond) {
		if m.Type == "record" {
			apply(m)
		}
	}
	for i, text := range got {
		if want := "line " + itoa(i); text != want {
			t.Fatalf("line %d is %q, want %q", i, text, want)
		}
	}
}

// itoa is the decimal a test line carries.
func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var b []byte
	for v > 0 {
		b = append([]byte{byte('0' + v%10)}, b...)
		v /= 10
	}
	return string(b)
}

// TestRecordSubIsLiveOnTheFirstSubscriber proves the pane's emitter is on the
// grid from the first subscription: a write after the reply that pushes rows off
// the screen arrives as the lines that left. Only a tap on the grid reports a
// row that left, so a recorder that answered Subscribe and then stopped cannot
// pass this. The test makes one subscription and none other, so a repair that
// only lands when a second subscriber arrives is no repair.
func TestRecordSubIsLiveOnTheFirstSubscriber(t *testing.T) {
	t.Parallel()
	// Four rows: six lines of output push two of them off the grid.
	p := recordPane(t, 20, 4)

	msgs, first := dialRecords(t, p)
	// The subscription itself carried the content and nothing live.
	for _, m := range first {
		if m.Type != "record" {
			continue
		}
		if typ := recordTypeOf(t, m); typ != RecStyles && typ != RecMode && typ != RecLines && typ != RecCursor {
			t.Fatalf("the subscription carried a %q record before any output", typ)
		}
	}

	p.mu.Lock()
	p.publishLocked([]byte("one\r\ntwo\r\nthree\r\nfour\r\nfive\r\nsix\r\n"))
	p.mu.Unlock()

	// Every line the pane wrote must reach the stream, including the two that
	// left the grid. Those two are the proof the tap ran.
	want := []string{"one", "two", "three", "four", "five", "six"}
	streamed := nextRecords(t, msgs, "every line the pane wrote", func(got []wire.Msg) bool {
		seen := map[string]bool{}
		for _, m := range got {
			if recordTypeOf(t, m) == RecLine {
				seen[recordFrameText(t, m)] = true
			}
		}
		for _, line := range want {
			if !seen[line] {
				return false
			}
		}
		return true
	})
	var lines []string
	for _, m := range streamed {
		switch recordTypeOf(t, m) {
		case RecLine:
			lines = append(lines, recordFrameText(t, m))
		case RecLines:
			t.Fatalf("a second lines record arrived at seq %d: the stream restarted instead of running on", recordFrameSeq(t, m))
		}
	}
	for _, line := range want {
		found := false
		for _, got := range lines {
			if got == line {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("the stream carried %q, want the line %q, which the pane wrote and the grid dropped", lines, line)
		}
	}
}

// TestRecordHeartbeatRunsAtRecWindow proves the record lane's coalesced
// heartbeat runs on recWindow, not on the picture lane's picWindow. An echo on
// the alternate screen reaches a record subscriber in one recWindow; at the
// old shared window it took a tenth of a second, which a person typing feels.
func TestRecordHeartbeatRunsAtRecWindow(t *testing.T) {
	t.Parallel()
	if recWindow >= picWindow {
		t.Fatalf("recWindow %v is not shorter than picWindow %v", recWindow, picWindow)
	}
	p := recordPane(t, 20, 5)
	msgs, _ := dialRecords(t, p)
	// Enter the alternate screen, where the picture path is active and Sync
	// sends no rows: the heartbeat is the only way the grid reaches a client.
	p.mu.Lock()
	p.publishLocked([]byte("\x1b[?1049h\x1b[H"))
	p.mu.Unlock()
	// Let the subscription's own records settle.
	drainFrames(t, msgs, 3*recWindow)

	start := time.Now()
	p.mu.Lock()
	p.publishLocked([]byte("\x1b[2;3H"))
	p.mu.Unlock()
	nextRecords(t, msgs, "the coalesced heartbeat's cursor record", func(got []wire.Msg) bool {
		for _, m := range got {
			if recordTypeOf(t, m) == RecCursor {
				return true
			}
		}
		return false
	})
	elapsed := time.Since(start)
	// The bound is recWindow with slack, well inside picWindow: a heartbeat
	// still on picWindow takes the full 100 ms for the same record and fails
	// here.
	if elapsed >= picWindow/2 {
		t.Fatalf("the cursor record took %v, want about recWindow %v, well under half of picWindow %v", elapsed, recWindow, picWindow)
	}
}
