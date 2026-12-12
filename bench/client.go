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
	c.SetDeadline(time.Time{})
	return &Client{
		name:    name,
		conn:    c,
		tails:   map[string][]byte{},
		pending: map[int]chan wire.Msg{},
		done:    make(chan struct{}),
	}, nil
}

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
	c.mu.Lock()
	c.frames++
	if m.Type == "bytes" && len(m.Data) > 0 {
		c.delivered += int64(len(m.Data))
		lines = c.parseLocked(m.Target, m.Data)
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

// Counters is one client's totals at the moment it is read, plus the latencies
// it measured. The caller owns the returned slice.
type Counters struct {
	Name      string
	Frames    int64
	Delivered int64
	Lines     int64
	Latency   []time.Duration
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
	}
	c.frames, c.delivered, c.lines, c.latency = 0, 0, 0, nil
	return out
}

// Close shuts the socket, which ends Stream.
func (c *Client) Close() error { return c.conn.Close() }
