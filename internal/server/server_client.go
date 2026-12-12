package server

import (
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"dm/internal/wire"
)

type client struct {
	c    net.Conn
	mu   sync.Mutex
	cond *sync.Cond // wakes the writer; guards the queue with mu

	cols int
	rows int
	// seq is the order this client attached in, so the sizing client is the
	// highest one attached. Zero before the attach frame.
	seq int64
	// paused holds the queue while the client is being caught up. A paused
	// client queues; the writer does not touch the socket.
	paused bool

	queue  []wire.Msg
	costs  []int  // per-queue-frame price, parallel to queue
	ctrl   []bool // per-queue-frame kind: a picture, priced apart from the stream
	qbytes int    // queued output-stream bytes
	cbytes int    // queued picture bytes
	// stale records that the queue overflowed and queued frames were
	// dropped. The writer resyncs from a picture once the queue drains.
	stale bool
	// armed records that one repair is owed or running. One overflow arms one
	// resync: a client that cannot absorb a repair must not re-dial every pane
	// on every push.
	armed bool
	// resyncing is true while the rebuild hook runs. The pictures that pass
	// queues are the repair itself, so the picture bound does not drop them.
	resyncing bool
	// resync is the server's rebuild hook: one snapshot, then one screen per
	// pane. It is nil until the client attaches.
	resync func()
	// role is the attach frame's role: empty for the sizing client, RoleViewer
	// for a subscription. It fixes what this conn may do for its whole life:
	// a viewer never sizes the session and never claims a pane's pty.
	role string
	// input is the viewer's input rights from the attach frame. A viewer
	// without them is refused keys, mouse, paste and focus. A sizing client
	// always has input, so the flag is only read for a viewer.
	input bool
	// control is the viewer's topology right from the attach frame. A viewer
	// without it may read and, with input, type, but not split, close or
	// select. It never allows a size.
	control bool
	// recs is true once this client asked for the record lane. It then draws
	// from records: no bytes frame and no picture is sent to it, and a queue
	// that cannot take the next record evicts it instead of dropping into a
	// picture resync. Guarded by s.mu.
	recs bool
	// recPanes names the panes this client asked for on the record lane:
	// empty before a subscription, the panes it named after one. A pane is
	// armed only for the clients that want it, and released when the last of
	// them leaves. Guarded by s.mu.
	recPanes map[string]bool
	// covered is the newest picture this viewer holds, per pane: the value is
	// the pane's publish count at the moment the picture was taken. Every byte
	// at or before it is in that picture and is spent; every byte after it is
	// live. buffered holds the frames that arrived while the picture was in
	// flight, whole and in order, until its count sorts them. delivered is the
	// newest byte count the client has been handed, so a picture older than
	// what it already drew is refused. All are guarded by s.mu.
	covered   map[string]uint64
	buffered  map[string][]wire.Msg
	delivered map[string]uint64
	// bufferedBytes bounds what waited: a viewer never queues without bound.
	bufferedBytes int
	// fetching marks the panes whose picture is in flight. Guarded by s.mu.
	fetching map[string]*screenFetch

	// wantsStats is true once this conn's attach frame asked for the stats
	// action with res {"stats": true}. It gates answering only: every counter
	// below is incremented whether or not anyone asked, because an increment
	// costs a few nanoseconds while the reply that would carry it costs a
	// marshal of the whole table on every frame. Guarded by mu.
	wantsStats bool
	// resyncs counts the repairs this client armed, one per armResyncLocked
	// that found the flag clear. Guarded by mu.
	resyncs int64
	// droppedBytes counts the queued output bytes an overflow threw away,
	// priced the way the queue prices them: what dropBytesLocked removed and
	// what the eviction loop after it popped to fit the new frame. Guarded by
	// mu.
	droppedBytes int64
	// droppedPictures counts the queued picture bytes dropPicturesLocked threw
	// away, priced the same way. Guarded by mu.
	droppedPictures int64
	// framesWritten counts the frames this client's writer put on the socket.
	// It is an atomic rather than a mu field: the writer goroutine is its only
	// writer, and the stats action reads it while it holds s.mu, so taking
	// c.mu for an answer nobody asked for would put a lock in the write loop
	// for nothing.
	framesWritten atomic.Int64
	// srv is the server this conn belongs to, so the writer can also raise the
	// session's frame total, which outlives the conn. It is set once before the
	// writer starts and read without a lock. A client a test builds without a
	// server leaves it nil and the total is simply not raised.
	srv *server

	// attached says the conn sent its attach frame. It keeps the toggle and
	// its like off the dm exec surface, so no script flips a switch meant
	// for the operator's hand. It is a convenience gate, not a boundary: an
	// agent attacking the dm socket can send the same frame, as it can
	// already type keys and read panes. The real boundary is sandboxing.
	attached bool
	closed   bool
	// finishing is set when the server is leaving: the writer flushes the
	// frames it is owed, the close frame among them, and returns.
	finishing bool
	// drained closes when the writer returns, so a restart can wait for the
	// last frame before it exits. A client with no goroutine behind it, which
	// a test builds, leaves it nil and waits for nothing.
	drained chan struct{}
	writer  sync.Once
}

func newClient(c net.Conn) *client {
	cl := &client{c: c, drained: make(chan struct{})}
	cl.cond = sync.NewCond(&cl.mu)
	return cl
}

// deliver queues a frame and reports whether it went into the queue. A frame
// for a closed client, or one bigger than the bound its kind carries, is dropped,
// and a caller that owns a cursor must not advance past it. It never writes the
// socket and never waits on it: a stalled client must not block the pane read
// loop.
func (c *client) deliver(m wire.Msg) bool {
	ok, _ := c.enqueue(m)
	return ok
}

// deliverErr queues a frame and reports why it stayed out. A caller that hands
// the client one picture answers this error instead of a false OK.
func (c *client) deliverErr(m wire.Msg) error {
	_, err := c.enqueue(m)
	return err
}

func (c *client) enqueue(m wire.Msg) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.enqueueLocked(m)
}

// enqueueLocked appends m to the queue under the budget of its kind and reports
// whether it queued, with the reason a picture stayed out. Output overflow
// drops the queued "bytes" frames and marks the client stale, so the writer
// resyncs from the pane screens instead of replaying a backlog. A picture is
// priced at its real size, may spend up to wire.MaxFrame, and is never dropped
// to satisfy the output bound. The caller holds c.mu.
func (c *client) enqueueLocked(m wire.Msg) (bool, error) {
	if c.cond == nil {
		c.cond = sync.NewCond(&c.mu)
	}
	if c.closed {
		return false, errClientGone
	}
	if c.recs && m.Type == "screen" {
		// A record client draws the pane's content from the record lane, and a
		// picture is the same content in the pane's own width: it is not sent
		// one, whether it arrives from an attach, a resync or a broadcast.
		return false, nil
	}
	ctrl := controlFrame(m)
	if c.stale && m.Type == "bytes" {
		// The client already owes itself a picture. Queueing more output
		// would only rebuild the backlog the overflow threw away.
		return false, nil
	}
	n := msgBytes(m)
	if ctrl {
		if n > wire.MaxFrame {
			// The wire cannot carry it, so it never ships. The refusal is not
			// an overflow and arms nothing: a resync that queued nothing would
			// arm itself again, which is the loop the writer must not run.
			return false, fmt.Errorf("%w: %d bytes, the wire carries %d", errPictureTooBig, n, wire.MaxFrame)
		}
		if c.cbytes+n > controlBytes && !c.resyncing {
			// The client is not draining its pictures, so they go and the one
			// repair rebuilds the picture it owes from the panes. The frame in
			// hand still queues whole: the client ends on the newest picture.
			c.dropPicturesLocked()
			c.armResyncLocked()
		}
		c.pushLocked(m, n, true)
		return true, nil
	}
	if c.qbytes+n > outboundBytes {
		if c.recs {
			// A record client is a stream, not a picture that can be rebuilt:
			// the pane's own rule applies, evict the client and let it
			// re-subscribe for a fresh screen.
			c.evictLocked()
			return false, errClientGone
		}
		// Every queued output frame is a backlog, and the resync below sends
		// a screen per pane, so the backlog goes.
		c.dropBytesLocked()
		c.armResyncLocked()
		// dropBytesLocked takes the "bytes" frames and this loop takes the rest
		// of the output budget: the small replies that share it. Both are
		// output the client never saw, so both count as dropped output.
		before := c.qbytes
		for c.qbytes+n > outboundBytes && len(c.queue) > 0 && !c.ctrl[0] {
			c.popLocked()
		}
		c.droppedBytes += int64(before - c.qbytes)
		if c.qbytes+n > outboundBytes {
			// What is left is a picture, and a picture never goes to make room
			// for output. The repair rebuilds this client anyway.
			return false, nil
		}
	}
	c.pushLocked(m, n, false)
	return true, nil
}

// pushLocked appends a frame and its price to the queue. The caller holds c.mu.
func (c *client) pushLocked(m wire.Msg, n int, ctrl bool) {
	c.queue = append(c.queue, m)
	c.costs = append(c.costs, n)
	c.ctrl = append(c.ctrl, ctrl)
	if ctrl {
		c.cbytes += n
	} else {
		c.qbytes += n
	}
	c.startWriter()
	c.cond.Broadcast()
}

// armResyncLocked marks the client stale so the writer rebuilds its picture
// once the queue drains. One overflow arms one repair: a repair already owed or
// running is not armed again, so no overflow can turn into a resync loop. The
// resyncs counter moves only when a repair is really armed, so it counts
// repairs rather than overflows. The caller holds c.mu.
func (c *client) armResyncLocked() {
	if c.armed {
		return
	}
	c.armed = true
	c.stale = true
	c.resyncs++
}

// dropBytesLocked removes every queued "bytes" frame. The caller holds c.mu.
// The bytes it throws away are added to droppedBytes, because a drop is what a
// stall looks like from the inside: the queue overflowed and the backlog went.
func (c *client) dropBytesLocked() {
	kept := c.queue[:0]
	keptCosts := c.costs[:0]
	keptCtrl := c.ctrl[:0]
	for i, m := range c.queue {
		if m.Type == "bytes" {
			c.qbytes -= c.costs[i]
			c.droppedBytes += int64(c.costs[i])
			continue
		}
		kept = append(kept, m)
		keptCosts = append(keptCosts, c.costs[i])
		keptCtrl = append(keptCtrl, c.ctrl[i])
	}
	c.queue, c.costs, c.ctrl = kept, keptCosts, keptCtrl
}

// dropPicturesLocked removes every queued picture, so the newest one is what
// the client ends on. The picture bytes it throws away are added to
// droppedPictures, the picture twin of droppedBytes. The caller holds c.mu.
func (c *client) dropPicturesLocked() {
	kept := c.queue[:0]
	keptCosts := c.costs[:0]
	keptCtrl := c.ctrl[:0]
	for i, m := range c.queue {
		if c.ctrl[i] {
			c.cbytes -= c.costs[i]
			c.droppedPictures += int64(c.costs[i])
			continue
		}
		kept = append(kept, m)
		keptCosts = append(keptCosts, c.costs[i])
		keptCtrl = append(keptCtrl, false)
	}
	c.queue, c.costs, c.ctrl = kept, keptCosts, keptCtrl
}

// popLocked removes the head frame and clears its slot, so a lagging client
// does not pin the buffers of frames it already sent. The caller holds c.mu.
func (c *client) popLocked() wire.Msg {
	m := c.queue[0]
	ctrl, n := c.ctrl[0], c.costs[0]
	c.queue[0] = wire.Msg{}
	c.queue = c.queue[1:]
	c.costs = c.costs[1:]
	c.ctrl = c.ctrl[1:]
	if ctrl {
		c.cbytes -= n
	} else {
		c.qbytes -= n
	}
	return m
}

// finish tells the writer that the server is leaving: it flushes the frames it
// is owed and returns, so the last frame of a leaving server still lands. A
// writer that already stopped, or a client with none behind it, is left alone.
func (c *client) finish() {
	c.mu.Lock()
	c.finishing = true
	if c.cond != nil {
		c.cond.Broadcast()
	}
	c.mu.Unlock()
}

// waitDrained blocks until the writer has returned, or d passes, so a client
// that stopped reading never holds a leaving server forever.
func (c *client) waitDrained(d time.Duration) {
	if c.drained == nil {
		return
	}
	select {
	case <-c.drained:
	case <-time.After(d):
	}
}

// startWriter runs the one goroutine that owns the socket. Every client frame,
// including replies, leaves through it.
func (c *client) startWriter() {
	c.writer.Do(func() { go c.writeLoop() })
}

func (c *client) writeLoop() {
	defer func() {
		if c.drained != nil {
			close(c.drained)
		}
	}()
	for {
		m, ok := c.next()
		if !ok {
			return
		}
		if err := wire.WriteMsg(c.c, m); err != nil {
			c.shutdown()
			return
		}
		// One frame left the socket. The per-client atomic is the rig's view of
		// one conn; the server total survives this conn detaching, so an
		// answer taken later still counts the work it did.
		c.framesWritten.Add(1)
		if c.srv != nil {
			c.srv.framesOut.Add(1)
		}
		if fn := c.takeResync(); fn != nil {
			fn()
		}
	}
}

// next waits for a frame the writer may send. A paused client holds its
// frames, so the writer waits instead of writing.
func (c *client) next() (wire.Msg, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		if c.closed {
			return wire.Msg{}, false
		}
		if !c.paused && len(c.queue) > 0 {
			return c.popLocked(), true
		}
		if c.finishing && !c.paused {
			// The server is leaving and this client is owed no more frames:
			// the writer stops here, after the close frame it just flushed.
			c.closed = true
			return wire.Msg{}, false
		}
		c.cond.Wait()
	}
}

// takeResync reports the server hook to run once a stale queue has drained,
// wrapped so one run owns the resyncing flag. The caller runs it off c.mu,
// because it queues frames again. The run pays the armed flag: one overflow
// buys one repair, and a later overflow is free to arm a fresh one.
func (c *client) takeResync() func() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.stale || c.paused || len(c.queue) > 0 || c.resync == nil {
		return nil
	}
	c.stale = false
	c.resyncing = true
	fn := c.resync
	return func() {
		fn()
		c.mu.Lock()
		c.resyncing = false
		c.armed = false
		c.mu.Unlock()
	}
}

// setResync installs the rebuild hook the writer runs after an overflow.
func (c *client) setResync(fn func()) {
	c.mu.Lock()
	c.resync = fn
	c.mu.Unlock()
}

// pause stops pane output from reaching the socket while the client is being
// caught up. It takes c.mu, like deliver, so the flag has one owner.
func (c *client) pause() {
	c.mu.Lock()
	c.paused = true
	c.mu.Unlock()
}

func (c *client) resume() {
	c.mu.Lock()
	c.paused = false
	if c.cond != nil {
		c.cond.Broadcast()
	}
	c.mu.Unlock()
}

// evictLocked closes a client the server cannot keep up with: the queue goes,
// the writer stops, and the socket closes so the client reconnects and
// re-subscribes for a fresh screen. The caller holds c.mu.
func (c *client) evictLocked() {
	c.closed = true
	c.queue = nil
	c.costs = nil
	c.ctrl = nil
	c.qbytes = 0
	c.cbytes = 0
	if c.cond != nil {
		c.cond.Broadcast()
	}
	if c.c != nil {
		_ = c.c.Close()
	}
}

// shutdown stops the writer. A frame already on the wire finishes or fails on
// the closed connection.
func (c *client) shutdown() {
	c.mu.Lock()
	c.closed = true
	c.queue = nil
	c.costs = nil
	c.ctrl = nil
	c.qbytes = 0
	c.cbytes = 0
	if c.cond != nil {
		c.cond.Broadcast()
	}
	c.mu.Unlock()
}

// queuedBytes reports what the client still owes the wire, stream and pictures.
func (c *client) queuedBytes() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.qbytes + c.cbytes
}

// queuedFrames reports how many frames are waiting on the writer.
func (c *client) queuedFrames() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.queue)
}

// controlFrame reports whether m carries one bounded picture rather than a
// slice of the output stream: a snapshot (the resync picture is one of these),
// a pane screen, the scrub repaint and the replay ring. A picture spends the
// picture budget and may reach wire.MaxFrame; everything else spends the output
// budget and is replaced by the resync when it overflows.
func controlFrame(m wire.Msg) bool {
	return m.Type == "replay" || m.Snap != nil || m.VTSnap != nil
}

// msgBytes counts what a frame costs on the wire, near enough to bound it.
// A snapshot or screen frame carries its payload in Snap or VTSnap, so both
// are marshalled here to price them: an unpriced snapshot would queue at 64
// bytes against its bound no matter how big it sends as. A picture is priced
// the same way and by the same function; the split is in what the price
// spends, not in how it is counted.
func msgBytes(m wire.Msg) int {
	n := 64 + len(m.Data) + len(m.Keys) + len(m.Msg) + len(m.Name) + len(m.Res) + len(m.Rec)
	if m.Snap != nil {
		if b, err := json.Marshal(m.Snap); err == nil {
			n += len(b)
		}
	}
	if m.VTSnap != nil {
		if b, err := json.Marshal(m.VTSnap); err == nil {
			n += len(b)
		}
	}
	return n
}
