package bench

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"dm/internal/wire"
)

// linePrefix opens every payload line the producer writes. The client parses
// it out of the decoded byte stream to measure latency end to end.
const linePrefix = "SOAK "

// lineWidth is the fixed size of one producer line, newline included. A fixed
// width makes the rate exact and the parse cheap.
const lineWidth = 64

// Client is one synthetic wire client: it dials the session socket, attaches
// as a viewer, decodes every frame and draws nothing. It exists so a number
// says how much work the server and the socket do, with no terminal in the
// path.
type Client struct {
	name   string
	conn   net.Conn
	writeM sync.Mutex

	mu        sync.Mutex
	frames    int64
	delivered int64
	lines     int64
	latency   []time.Duration
	tails     map[string][]byte
	// stages holds the wire stamp stages this client measured: what the server
	// queued and wrote, and what this process decoded. A frame with no stamp
	// adds nothing, so an unarmed run pays one nil check per frame.
	stages stageLens
	// stageOffTotal is the cumulative count of out-of-order stamps, kept
	// beside the per-window copy Take hands out: the window resets every
	// second, and a defect has to be readable across the whole run.
	stageOffTotal int64

	reqM    sync.Mutex
	nextID  int
	pending map[int]chan wire.Msg

	done chan struct{}
	err  error
}

// NewClient dials the session socket and attaches with the given role. It does
// not start reading until Stream runs.
func NewClient(name, sock string) (*Client, error) {
	c, err := net.DialTimeout("unix", sock, 2*time.Second)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", sock, err)
	}
	// No deadline is cleared here. DialTimeout drops its own connect deadline
	// before it returns, so the socket already carries none, and a call to set
	// one would only rewrite a value already set. Its error would name nothing
	// an operator could act on.
	return &Client{
		name:    name,
		conn:    c,
		tails:   map[string][]byte{},
		pending: map[int]chan wire.Msg{},
		done:    make(chan struct{}),
	}, nil
}

// optInAsk is the attach frame's res body, per what the client wants counted.
// Every rig client takes the server counters, because they cost a few
// nanoseconds per frame and they are the only way to name a loss. The stage
// stamp is different: it takes a clock read on every publish and a server lock
// on every frame, so it is the measurement's own cost and a run that means to
// price the program must be able to leave it off.
func optInAsk(stamps bool) []byte {
	if stamps {
		return []byte(`{"stats":true}`)
	}
	return []byte(`{"stats":true,"stamp":false}`)
}

// Stamps is the attach option that asks for the stage stamp. Off means the
// server counters still arrive and the stage stamp stays out of the run.
type Stamps bool

// Attach sends the attach frame. Every rig client is a viewer: it reads the
// session and never sizes it, so M clients add no size negotiation to the run.
// The res body asks for the server counters. A server that has no stats action
// refuses the request, not the attach, so an older base still measures.
func (c *Client) Attach() error {
	attach := wire.Msg{
		Type: "attach",
		Role: wire.RoleViewer,
		Res:  []byte(`{"stats":true}`),
	}
	return c.send(attach)
}

// AttachWith sends the attach frame asking for, or not asking for, the stage
// stamp. A client that leaves it out is charged no clock read on the publish
// path, which is what a run that prices the program rather than the measurement
// wants.
func (c *Client) AttachWith(stamps bool) error {
	attach := wire.Msg{
		Type: "attach",
		Role: wire.RoleViewer,
		Res:  optInAsk(stamps),
	}
	return c.send(attach)
}

// Stream reads frames until the connection closes. It returns the read error,
// which is nil for a conn the rig closed on purpose.
func (c *Client) Stream() error {
	defer close(c.done)
	for {
		m, err := wire.ReadMsg(c.conn)
		if err != nil {
			c.mu.Lock()
			c.err = err
			c.mu.Unlock()
			return err
		}
		if m.Type == "resp" {
			c.deliverReply(m)
			continue
		}
		c.count(m)
	}
}

// count folds one frame into the client's numbers. It is the whole of the
// client's work beyond decoding, which is what "never render" means here.
func (c *Client) count(m wire.Msg) {
	var lines []time.Duration
	// The decode stage is taken here, before the locks: it is the moment this
	// process held the frame, and a wait on a mutex is this client's own cost
	// rather than the stage's.
	var decoded int64
	if m.Stamp != nil {
		decoded = time.Now().UnixNano()
	}
	c.mu.Lock()
	c.frames++
	if m.Type == "bytes" && len(m.Data) > 0 {
		c.delivered += int64(len(m.Data))
		lines = c.parseLocked(m.Target, m.Data)
	}
	if m.Stamp != nil {
		c.stages.add(m.Stamp, decoded)
	}
	c.mu.Unlock()
	if len(lines) > 0 {
		c.mu.Lock()
		c.lines += int64(len(lines))
		c.latency = append(c.latency, lines...)
		c.mu.Unlock()
	}
}

// parseLocked splits complete producer lines out of one frame's bytes and
// returns the age of each line's stamp. A line can split across frames, so the
// tail of every pane keeps its unterminated remainder. The caller holds c.mu.
func (c *Client) parseLocked(target string, data []byte) []time.Duration {
	buf := append(c.tails[target], data...)
	var out []time.Duration
	now := time.Now()
	for {
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			break
		}
		if d, ok := lineAge(buf[:i], now); ok {
			out = append(out, d)
		}
		buf = buf[i+1:]
	}
	c.tails[target] = append([]byte(nil), buf...)
	return out
}

// lineAge reads one producer line and returns how long ago it was stamped. A
// line that does not carry the prefix and a hex stamp is not one of ours and is
// ignored, so stray output from a pane never counts as latency.
func lineAge(line []byte, now time.Time) (time.Duration, bool) {
	if !bytes.HasPrefix(line, []byte(linePrefix)) {
		return 0, false
	}
	field := line[len(linePrefix):]
	if len(field) < 16 {
		return 0, false
	}
	raw, err := hex.DecodeString(string(field[:16]))
	if err != nil || len(raw) != 8 {
		return 0, false
	}
	var ns int64
	for _, b := range raw {
		ns = ns<<8 | int64(b)
	}
	return now.Sub(time.Unix(0, ns)), true
}

// deliverReply hands a response to the goroutine waiting for its id, if one is
// waiting.
func (c *Client) deliverReply(m wire.Msg) {
	c.reqM.Lock()
	ch := c.pending[m.ID]
	delete(c.pending, m.ID)
	c.reqM.Unlock()
	if ch != nil {
		ch <- m
	}
}

// send writes one frame under the conn's write lock.
func (c *Client) send(m wire.Msg) error {
	c.writeM.Lock()
	defer c.writeM.Unlock()
	return wire.WriteMsg(c.conn, m)
}

// Request sends one request and waits for its reply. The id is the client's
// own, so a reply cannot be mistaken for another request's.
func (c *Client) Request(m wire.Msg, wait time.Duration) (wire.Msg, error) {
	c.reqM.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan wire.Msg, 1)
	c.pending[id] = ch
	c.reqM.Unlock()
	defer func() {
		c.reqM.Lock()
		delete(c.pending, id)
		c.reqM.Unlock()
	}()
	m.Type = "req"
	m.ID = id
	if err := c.send(m); err != nil {
		return wire.Msg{}, err
	}
	select {
	case got := <-ch:
		return got, nil
	case <-time.After(wait):
		return wire.Msg{}, errors.New("no reply to " + m.Action)
	}
}

// stageLens is the wire stamps one client measured, as duration slices in
// nanoseconds. Queue is enqueued minus produced, and Read is decoded minus
// enqueued: the second leg spans the socket write, the kernel and this
// process's own read, which is why it cannot be split here. The server's
// Written stage is known only after the frame left, so it rides the stats reply
// rather than the frame itself; a client cannot see its own frame's write time
// because the frame was marshalled before that write happened.
type stageLens struct {
	Queue []int64
	Read  []int64
	// Off counts the stamps whose stages did not come back in order, so a clock
	// step or a bug is visible rather than folded into a negative sample.
	Off int64
}

// add folds one frame's stamp into the client's stage samples. It asks
// wire.ChunkStamp.TakesThrough, which is Takes plus the reader's own decode leg,
// rather than restating either rule here: the wire package is the one place that
// says what a whole stamp looks like, so this client and the server cannot drift
// apart on it.
func (s *stageLens) add(st *wire.ChunkStamp, decoded int64) {
	if !st.TakesThrough(decoded) {
		s.Off++
		return
	}
	s.Queue = append(s.Queue, st.Enqueued-st.Produced)
	s.Read = append(s.Read, decoded-st.Enqueued)
}

// Counters is one client's totals at the moment it is read, plus the latencies
// it measured. The caller owns the returned slice.
type Counters struct {
	Name      string
	Frames    int64
	Delivered int64
	Lines     int64
	Latency   []time.Duration
	// Stages is the wire-stamp samples this client took since the last call.
	// Empty on a client that never armed the stamp. Stages.Off counts the
	// stamps that did not come back in order, so the rig can report a stepped
	// clock instead of folding it into a mean.
	Stages stageLens
}

// Take returns what the client saw since the last call and starts a new
// window. Every field is a difference, so one call per second reports one
// second: a cumulative count here would read as bytes per second and climb the
// whole run.
func (c *Client) Take() Counters {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := Counters{
		Name:      c.name,
		Frames:    c.frames,
		Delivered: c.delivered,
		Lines:     c.lines,
		Latency:   c.latency,
		Stages:    c.stages,
	}
	c.stageOffTotal += c.stages.Off
	c.frames, c.delivered, c.lines, c.latency = 0, 0, 0, nil
	c.stages = stageLens{}
	return out
}

// Close shuts the socket, which ends Stream.
func (c *Client) Close() error { return c.conn.Close() }

// StagesOff reports how many stamps this client has received whose stages did
// not read in order, over the whole run. It is cumulative rather than per
// window: a clock step is one event, and a per-second count would hide it in
// whichever second it did not happen in.
func (c *Client) StagesOff() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stageOffTotal
}
