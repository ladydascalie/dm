package server

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"dm/internal/wire"
)

// The stats action answers what this daemon holds right now: bytes it forwarded
// per pane, what each client still owes the wire, and the process's own cost.
// It exists so a benchmark rig and an operator can see a stall name itself,
// rather than reading `ps` and guessing which stage lost the time.
//
// It is opt-in in the way the performance draft means: a conn asks for it in
// its attach frame, with res {"stats": true}. A conn that never asked is
// refused. The opt-in gates the answer, not the counting. Every counter below
// is a plain int64 increment inside a lock the caller already holds, or one
// atomic add, so leaving them on costs a session that nobody measures a few
// nanoseconds per frame. A per-frame stats frame would cost a JSON marshal of
// this whole table per client per frame, which is two orders of magnitude more,
// on exactly the path the seam exists to measure. So the cheap half is always
// on and the expensive half waits to be asked.
//
// Nothing here dials a socket or writes one. A dial under s.mu is the stall
// this seam exists to expose, so the answer is built from counters the server
// already keeps and from /proc, and it is delivered through the client's
// ordinary queue. The one /proc read and the goroutine count run before s.mu is
// taken, so a forward never waits on them; the review measured 230 ms of forward
// stall when that read sat inside the lock.

// errStatsNotAsked refuses a conn that never opted in. A silent table for a
// caller that did not ask would be a measurement nobody armed.
var errStatsNotAsked = fmt.Errorf(
	"stats: this connection did not ask for metrics: attach with res {\"stats\": true} to have them counted for it")

// paneStats is one pane's forwarded output.
type paneStats struct {
	ID string `json:"id"`
	// Produced is what the server forwarded from this pane's bytes frames
	// since the daemon was installed. It is the server's count, never the
	// pane's ring: reading the ring would mean dialling the pane.
	Produced int64 `json:"produced"`
}

// clientStats is what one attached conn owes the wire and what it has cost.
// The queue fields are the ones enqueueLocked and the writer keep, so a
// non-zero stale or a rising resync count is the overflow itself, not a
// derivative of it.
type clientStats struct {
	// Seq is the order the conn attached in, the same number the sizing rule
	// uses, so two readings of the same session line up.
	// Role is empty for the sizing client and viewer for a subscription, the
	// same value the attach frame gave it.
	Seq  int64  `json:"seq"`
	Role string `json:"role,omitempty"`
	// QueuedBytes is the output stream waiting for the socket, QueuedPictures
	// the queued pictures. They are priced apart because they are dropped
	// apart.
	QueuedBytes    int  `json:"queuedBytes"`
	QueuedPictures int  `json:"queuedPictures"`
	QueueDepth     int  `json:"queueDepth"`
	Stale          bool `json:"stale"`
	Armed          bool `json:"armed"`
	Resyncing      bool `json:"resyncing"`
	// Resyncs counts the repairs armed on this conn, drops the frames the two
	// queue bounds threw away, and FramesWritten what its writer put on the
	// socket.
	Resyncs         int64 `json:"resyncs"`
	DroppedBytes    int64 `json:"droppedBytes"`
	DroppedPictures int64 `json:"droppedPictures"`
	FramesWritten   int64 `json:"framesWritten"`
}

// processStats is the daemon's own cost, so a number can be attributed to the
// server rather than to the panes it serves.
type processStats struct {
	Goroutines int `json:"goroutines"`
	// RSS is the resident set size in bytes, read from /proc/self/statm. It is
	// zero only where that file does not exist, which means a non-Linux host: a
	// running process never holds zero pages.
	RSS int64 `json:"rss"`
}

// statsTotals is the session's line. FramesWritten is every frame any conn's
// writer put on the socket since the server started, so it survives a client
// detaching; the per-client counts are in Clients.
type statsTotals struct {
	Panes           int   `json:"panes"`
	Clients         int   `json:"clients"`
	Produced        int64 `json:"produced"`
	QueuedBytes     int   `json:"queuedBytes"`
	QueuedPictures  int   `json:"queuedPictures"`
	Resyncs         int64 `json:"resyncs"`
	DroppedBytes    int64 `json:"droppedBytes"`
	DroppedPictures int64 `json:"droppedPictures"`
	FramesWritten   int64 `json:"framesWritten"`
}

// statsLimits carries the two queue bounds so a reader can tell queued bytes
// under the bound from queued bytes that should never happen, without pinning
// the constants in a script.
type statsLimits struct {
	OutboundBytes int `json:"outboundBytes"`
	ControlBytes  int `json:"controlBytes"`
}

// statsReply is the stats action's answer.
type statsReply struct {
	Session  string        `json:"session"`
	PID      int           `json:"pid"`
	UptimeMS int64         `json:"uptimeMs"`
	Panes    []paneStats   `json:"panes"`
	Clients  []clientStats `json:"clients"`
	Process  processStats  `json:"process"`
	Totals   statsTotals   `json:"totals"`
	Limits   statsLimits   `json:"limits"`
	// BoxSaves counts the state.json writes the box made, and BoxSaveNanos the
	// wall time they held s.mu for. A box post is one full state marshal plus one
	// fsync under the global lock, and every other counter in this table is flat
	// across it, so without these two a reader would blame the wrong stage. They
	// cover the box path only: the session's other saves are not counted, and a
	// reader must not read a flat pair as "no save happened".
	BoxSaves     int64 `json:"boxSaves"`
	BoxSaveNanos int64 `json:"boxSaveNanos"`
}

// reqStats answers the stats action.
func (s *server) reqStats(cl *client, m wire.Msg) {
	if !cl.wantsOptIn() {
		s.reply(cl, m, nil, errStatsNotAsked)
		return
	}
	// A server on its way out has already dropped its socket, so it serves
	// nobody: a table from it would read as a healthy idle session. Name the
	// missing server instead. A test-built server holds no listener and so
	// owns no socket to lose.
	if s.leaving() {
		s.mu.Lock()
		name := s.st.Name
		sock := s.st.ServerSock()
		s.mu.Unlock()
		s.reply(cl, m, nil, fmt.Errorf(
			"stats: session %q has no server: %s is gone, so this table would be zeros for a session nobody serves",
			name, sock))
		return
	}
	s.reply(cl, m, s.statsReply(), nil)
}

// wantsOptIn reports whether this conn asked for the stats counters, under the
// mutex that guards the field: the attach frame writes it from the conn's read
// goroutine and this reads it from the same one, but the field is shared with
// every future reader, so it keeps one owner lock.
func (c *client) wantsOptIn() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.wantsStats
}

// leaving reports whether this daemon has given up the session: a server that
// has begun leaving, or one whose socket file was removed under it.
//
// ending and ln are both read under s.mu, and ln is now written under it too, in
// serveListener. Taking the lock at the write rather than only correcting an
// earlier comment here is the honest choice: the read was always under s.mu, and
// leaving the write outside it would have left one field trusted by two
// disciplines, which is what the review's F4 counter-example caught.
// A server with no listener is one a test built, which owns no socket and so has
// nothing to lose. The stat is what covers a real server that has dropped its
// socket on the way out.
func (s *server) leaving() bool {
	s.mu.Lock()
	ending := s.ending
	listening := s.ln != nil
	sock := s.st.ServerSock()
	s.mu.Unlock()
	if ending {
		return true
	}
	if !listening {
		return false
	}
	_, err := os.Stat(sock)
	return err != nil
}

// statsReply builds the answer. Everything that costs a syscall or a sort runs
// before s.mu is taken, so a session's pane forwards never wait on /proc or on
// a comparison. The session-side fields are read under s.mu, and s.mu is
// released before any c.mu is taken for a client row: the answer never nests the
// two locks, and it never holds either across a socket write. So one stalled
// client's own lock can delay only its own row, never the reply.
func (s *server) statsReply() statsReply {
	// Off the lock on purpose: a file read and a goroutine count are cheap, but
	// they are not free, and s.mu is the lock every pane forward takes. A reader
	// of this file must not put them back inside. readProc is a field only so a
	// test can make it slow and prove no forward waits for it; nil means the
	// real /proc read.
	proc := processStats{Goroutines: runtime.NumGoroutine()}
	if s.readProc != nil {
		proc = s.readProc(proc)
	} else {
		proc.RSS = rssBytes()
	}

	s.mu.Lock()
	out := statsReply{
		Session: s.st.Name,
		PID:     os.Getpid(),
		Panes:   make([]paneStats, 0, len(s.st.Panes)),
		Clients: make([]clientStats, 0, len(s.clients)),
		Limits:  statsLimits{OutboundBytes: outboundBytes, ControlBytes: controlBytes},
	}
	if !s.startedAt.IsZero() {
		out.UptimeMS = time.Since(s.startedAt).Milliseconds()
	}
	out.BoxSaves = s.boxSaves
	out.BoxSaveNanos = s.boxSaveNanos
	ids := make([]string, 0, len(s.st.Panes))
	for id := range s.st.Panes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		// A pane the session knows but the server never adopted yet counts the
		// bytes it forwarded, which is zero: the row still names the pane, so a
		// missing id is never mistaken for a quiet one.
		n := s.produced[id]
		out.Panes = append(out.Panes, paneStats{ID: id, Produced: n})
		out.Totals.Produced += n
	}
	out.Totals.Panes = len(out.Panes)
	clients := make([]*client, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	sessionFrames := s.framesOut.Load()
	s.mu.Unlock()

	for _, c := range clients {
		row := c.statsOf()
		row.FramesWritten = c.framesWritten.Load()
		out.Clients = append(out.Clients, row)
		out.Totals.QueuedBytes += row.QueuedBytes
		out.Totals.QueuedPictures += row.QueuedPictures
		out.Totals.Resyncs += row.Resyncs
		out.Totals.DroppedBytes += row.DroppedBytes
		out.Totals.DroppedPictures += row.DroppedPictures
	}
	orderClientRows(out.Clients)
	out.Totals.Clients = len(out.Clients)
	// The session total counts frames from conns that already left, so it is
	// never smaller than the sum of the rows below it.
	out.Totals.FramesWritten = sessionFrames
	out.Process = proc
	return out
}

// orderClientRows sorts the copied rows by attach order. It takes no lock: the
// rows are copies, and sorting the clients themselves would take c.mu once per
// comparison, which is the mutex the write loop holds on every frame. The review
// measured an 80 ms delay from exactly that when one client held its own lock.
func orderClientRows(rows []clientStats) {
	sort.Slice(rows, func(i, j int) bool { return rows[i].Seq < rows[j].Seq })
}

// statsOf takes one client's queue and counter fields under c.mu. Seq and Role
// are read here too, under the same mutex every write to them takes: serveAttach
// and attach write both fields while holding s.mu and c.mu, so s.mu keeps the
// sizing rule's reader excluded and c.mu excludes this one. Two mutexes are not
// mutual exclusion, so a field with two readers gets both locks at the write.
func (c *client) statsOf() clientStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return clientStats{
		Seq:             c.seq,
		Role:            c.role,
		QueuedBytes:     c.qbytes,
		QueuedPictures:  c.cbytes,
		QueueDepth:      len(c.queue),
		Stale:           c.stale,
		Armed:           c.armed,
		Resyncing:       c.resyncing,
		Resyncs:         c.resyncs,
		DroppedBytes:    c.droppedBytes,
		DroppedPictures: c.droppedPictures,
	}
}

// statsOptIn is the attach frame's res body for the stats action.
type statsOptIn struct {
	Stats bool `json:"stats"`
}

// statsAsked reports whether an attach frame asked for the stats counters.
func statsAsked(res json.RawMessage) bool {
	if len(res) == 0 {
		return false
	}
	var o statsOptIn
	if err := json.Unmarshal(res, &o); err != nil {
		return false
	}
	return o.Stats
}

// noteProducedLocked adds one forwarded bytes frame to its pane's count. The
// caller holds s.mu. It is the only write to produced on the hot path, and it
// is why the per-pane number costs a map lookup and an add rather than a dial:
// the forward already holds the lock and already knows the pane.
//
// The count is per pane id for the life of this server, so a daemon replaced by
// a restart keeps the total its predecessor earned: the id is the same pane and
// the bytes really were forwarded. It is dropped when the pane leaves, so a row
// is never left naming an id that is gone.
func (s *server) noteProducedLocked(m wire.Msg) {
	if m.Type != "bytes" || m.Target == "" {
		return
	}
	if s.produced == nil {
		s.produced = map[string]int64{}
	}
	s.produced[m.Target] += int64(len(m.Data))
}

// rssBytes reads this process's resident set size in bytes from
// /proc/self/statm. The second field is resident pages; the page size turns it
// into bytes. It reports zero where the file cannot be read, which on this
// platform means the process is gone or /proc is unmounted.
func rssBytes() int64 {
	b, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(b))
	if len(fields) < 2 {
		return 0
	}
	pages, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return 0
	}
	return pages * int64(os.Getpagesize())
}
