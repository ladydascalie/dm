package bench

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"syscall"
	"time"

	"dm/internal/wire"
)

// Scenario is the independent variables of a soak run. It is a value so an
// experiment varies it without touching the rig: the panes, the clients, the
// rate the producers write at, and how long the run lasts. Two scenarios are
// comparable only when all four match, so a sample carries the second only and
// the run's shape lives beside it.
type Scenario struct {
	// Panes is how many panes the session holds. Every pane runs one producer,
	// so the rate is spread across them.
	Panes int
	// Clients is how many synthetic wire clients attach and decode.
	Clients int
	// BytesPerSecond is the total the producers write, across every pane.
	BytesPerSecond int
	// Duration is how long the run lasts. A run emits one line per whole
	// second of it.
	Duration time.Duration
}

// Seconds is the number of whole seconds a run of this scenario emits.
func (s Scenario) Seconds() int { return int(s.Duration / time.Second) }

// Validate refuses a scenario the rig cannot run honestly. A rate under one
// line per second per pane cannot be spread over the second, and a run shorter
// than a second emits no sample at all.
func (s Scenario) Validate() error {
	switch {
	case s.Panes < 1:
		return errors.New("bench: a scenario needs at least one pane")
	case s.Clients < 1:
		return errors.New("bench: a scenario needs at least one client")
	case s.BytesPerSecond < lineWidth*s.Panes:
		return fmt.Errorf("bench: %d bytes per second is under one %d byte line per second for each of %d panes",
			s.BytesPerSecond, lineWidth, s.Panes)
	case s.Seconds() < 1:
		return errors.New("bench: a scenario shorter than one second emits no sample")
	}
	return nil
}

// Options is the infrastructure a run needs: the binary under test and the
// directory it owns. It is separate from Scenario because these are the same
// on every run of one experiment.
type Options struct {
	// Bin is the dm executable the rig starts a session with.
	Bin string
	// Root is a directory the rig owns: the state tree, the config tree and
	// the producers' working directory live under it.
	Root string
	// Session is the session name, "soak" when empty.
	Session string
	// Out takes the JSONL samples. os.Stdout when nil.
	Out io.Writer
}

// sessionName is the Options.Session default.
func (o Options) sessionName() string {
	if o.Session != "" {
		return o.Session
	}
	return "soak"
}

func (o Options) out() io.Writer {
	if o.Out != nil {
		return o.Out
	}
	return os.Stdout
}

// Latency is one stage's latency over one second.
type Latency struct {
	Samples int     `json:"samples"`
	P50Ms   float64 `json:"p50Ms"`
	P95Ms   float64 `json:"p95Ms"`
	MaxMs   float64 `json:"maxMs"`
}

// Where a line's server counters came from. "server" means the stats action
// answered; "none" means this base has no such action, so every counter it
// carries is unmeasured rather than zero.
const (
	statsServer = "server"
	statsNone   = "none"
)

// Sample is one JSONL line: one second of the run. The key set is fixed, so a
// consumer reads the same keys whether or not the server answered stats. A
// counter the server could not be asked for reads zero and StatsSource says
// which it was, because a zero that means "not measured" must never read as a
// zero that means "none happened".
type Sample struct {
	Second int `json:"second"`
	// ProducedBytes is what the producers wrote this second and DeliveredBytes
	// what the clients decoded, summed over the clients. A server fans every
	// pane's bytes out to every client, so a run that loses nothing delivers
	// ProducedBytes times Clients, counting the panes each client reads.
	// DeliveredBytes below that product is loss, and the drop counters name
	// where it went.
	ProducedBytes  int64 `json:"producedBytes"`
	ProducedTotal  int64 `json:"producedTotal"`
	DeliveredBytes int64 `json:"deliveredBytes"`
	DeliveredTotal int64 `json:"deliveredTotal"`
	// DriftPct is how far this second's produced bytes ran from the scenario's
	// rate, in percent. The producer holds an absolute schedule, so a few
	// percent is the scheduler's jitter and more is the rate failing. A
	// negative drift is underproduction.
	DriftPct float64 `json:"driftPct"`
	// Latency is per stage. produceToDeliver is measured by the rig, through
	// the stamp in every producer line. produceToForward reads the server's own
	// stage, which needs a per-frame token on the wire; the server counts bytes
	// but stamps no frame, so this stage stays at zero samples and the report
	// says so.
	Latency map[string]Latency `json:"latency"`
	// QueueDepth and QueuedBytes are one entry per client, in attach order.
	QueueDepth  []int `json:"queueDepth"`
	QueuedBytes []int `json:"queuedBytes"`
	// Resyncs, StaleMarks, DroppedBytes and DroppedPictures are the server's
	// own totals for the second.
	Resyncs         int64 `json:"resyncs"`
	StaleMarks      int   `json:"staleMarks"`
	DroppedBytes    int64 `json:"droppedBytes"`
	DroppedPictures int64 `json:"droppedPictures"`
	FramesWritten   int64 `json:"framesWritten"`
	// RSSBytes and Goroutines are the server process's. RSS is read from
	// /proc/<pid>/statm, so it is there whether stats answers or not.
	Goroutines int   `json:"goroutines"`
	RSSBytes   int64 `json:"rssBytes"`
	// StatsSource is "server" when the stats action answered this second and
	// "none" when it did not.
	StatsSource string `json:"statsSource"`
}

// SampleKeys is every key of one JSONL line, in the order Sample declares
// them. A test reads it so an added field cannot go unnoticed.
var SampleKeys = []string{
	"second", "producedBytes", "producedTotal", "deliveredBytes",
	"deliveredTotal", "driftPct", "latency", "queueDepth", "queuedBytes",
	"resyncs", "staleMarks", "droppedBytes", "droppedPictures",
	"framesWritten", "goroutines", "rssBytes", "statsSource",
}

// Rig is one run: the scratch session, the clients and the sample loop.
type Rig struct {
	opts     Options
	sc       Scenario
	env      []string
	dir      string
	sock     string
	pid      int
	statuses []string
	clients  []*Client
}

// Run boots a scratch session for sc, attaches the clients, samples once per
// second into opts.Out and tears the session down. It returns every sample it
// emitted, in order.
func Run(sc Scenario, opts Options) ([]Sample, error) {
	if err := sc.Validate(); err != nil {
		return nil, err
	}
	if opts.Bin == "" {
		return nil, errors.New("bench: no dm binary")
	}
	if opts.Root == "" {
		return nil, errors.New("bench: no state root")
	}
	r := &Rig{opts: opts, sc: sc}
	if err := r.boot(); err != nil {
		_ = r.close()
		return nil, err
	}
	samples, err := r.loop()
	if cerr := r.close(); err == nil {
		err = cerr
	}
	return samples, err
}

// boot writes the state and config trees, starts the session and attaches the
// clients. Every step is one the operator's own commands take, so the rig
// measures the shipped path rather than a test-only one.
func (r *Rig) boot() error {
	state := filepath.Join(r.opts.Root, "state")
	cfg := filepath.Join(r.opts.Root, "config")
	work := filepath.Join(r.opts.Root, "work")
	for _, d := range []string{state, filepath.Join(cfg, "dm", "layouts"), work} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	r.env = withEnv(os.Environ(), "DM_STATE", state)
	r.env = withEnv(r.env, "XDG_CONFIG_HOME", cfg)
	r.env = withEnv(r.env, "TERM", "xterm-256color")
	statuses, err := r.writeLayout(cfg, work)
	if err != nil {
		return err
	}
	r.statuses = statuses
	name := r.opts.sessionName()
	cmd := exec.Command(r.opts.Bin, "new", "-s", name, "-L", layoutName)
	cmd.Env = r.env
	cmd.Dir = work
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("bench: start session: %w: %s", err, out)
	}
	dir := filepath.Join(state, "sessions", name)
	r.dir = dir
	r.sock = filepath.Join(dir, "server.sock")
	if err := waitSocket(r.sock, 15*time.Second); err != nil {
		return err
	}
	r.pid = readPID(filepath.Join(dir, "server.pid"))
	for i := 0; i < r.sc.Clients; i++ {
		c, err := NewClient("c"+strconv.Itoa(i), r.sock)
		if err != nil {
			return err
		}
		if err := c.Attach(); err != nil {
			_ = c.Close()
			return err
		}
		r.clients = append(r.clients, c)
		go func() { _ = c.Stream() }()
	}
	return nil
}

// producerTail is how long a producer keeps writing past the scenario's
// duration, so every sample of the run still has a live pane and a live server
// behind it.
const producerTail = 3 * time.Second

// layoutName is the layout file the session starts from. It lands under the
// rig's own XDG_CONFIG_HOME, so -L resolves it there and never against the
// operator's layouts.
const layoutName = "soak"

// writeLayout writes the layout file the session starts from: one window of
// Panes panes in a row, each running one producer at its share of the rate. It
// returns one status file per pane.
func (r *Rig) writeLayout(cfg, work string) ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	share := r.sc.BytesPerSecond / r.sc.Panes
	kids := make([]map[string]any, 0, r.sc.Panes)
	panes := map[string]any{}
	statuses := make([]string, 0, r.sc.Panes)
	for i := 1; i <= r.sc.Panes; i++ {
		id := "p" + strconv.Itoa(i)
		rate := share
		if i == 1 {
			// The remainder lands on the first pane, so the shares add to the
			// scenario's rate exactly.
			rate += r.sc.BytesPerSecond - share*r.sc.Panes
		}
		status := filepath.Join(work, "producer-"+id+".jsonl")
		statuses = append(statuses, status)
		kids = append(kids, map[string]any{"pane": id})
		panes[id] = map[string]any{
			"cwd": work,
			"argv": []string{
				exe, "-" + ProducerFlag, strconv.Itoa(rate),
				"-soak-out", status,
				// The producer outlives the run. A pane whose program exits
				// takes the pane with it, the server then ends the session, and
				// the last sample would read a server that is already gone.
				"-soak-ns", strconv.FormatInt(int64(r.sc.Duration+producerTail), 10),
			},
		}
	}
	doc := map[string]any{
		"version": 1,
		"name":    "soak",
		"workspaces": []map[string]any{{
			"name":   "soak",
			"active": 0,
			"windows": []map[string]any{{
				"name": "soak", "focus": "p1",
				"root": map[string]any{"dir": "row", "kids": kids},
			}},
		}},
		"panes": panes,
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	path := filepath.Join(cfg, "dm", "layouts", layoutName+".json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return nil, err
	}
	return statuses, nil
}

// loop emits one sample per second until the scenario's duration is spent. Each
// line is written and flushed as it is taken, so a reader watching the run sees
// it live rather than at the end.
func (r *Rig) loop() ([]Sample, error) {
	out := bufio.NewWriter(r.opts.out())
	defer out.Flush()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var samples []Sample
	var deliveredTotal int64
	prevProduced := int64(0)
	for i := 1; i <= r.sc.Seconds(); i++ {
		<-tick.C
		s := r.sample(i)
		cumulative := readProduced(r.statuses)
		s.ProducedBytes = cumulative - prevProduced
		prevProduced = cumulative
		s.ProducedTotal = cumulative
		deliveredTotal += s.DeliveredBytes
		s.DeliveredTotal = deliveredTotal
		// Drift is read against the rate the scenario asked for, not against
		// the line before, so an early stall cannot hide in a later average.
		s.DriftPct = pct(s.ProducedBytes-int64(r.sc.BytesPerSecond), int64(r.sc.BytesPerSecond))
		samples = append(samples, s)
		line, err := json.Marshal(s)
		if err != nil {
			return samples, err
		}
		if _, err := out.Write(append(line, '\n')); err != nil {
			return samples, err
		}
		if err := out.Flush(); err != nil {
			return samples, err
		}
	}
	return samples, nil
}

// sample gathers one second's numbers.
func (r *Rig) sample(second int) Sample {
	// The two slices are empty, never nil, so a consumer reads the same JSON
	// type whether or not the server answered: an absent reading must not parse
	// as null in one line and a list in the next.
	s := Sample{
		Second:      second,
		StatsSource: statsNone,
		Latency: map[string]Latency{
			"produceToDeliver": {},
			"produceToForward": {},
		},
		QueueDepth:  []int{},
		QueuedBytes: []int{},
	}
	var lat []time.Duration
	for _, c := range r.clients {
		k := c.Take()
		s.DeliveredBytes += k.Delivered
		lat = append(lat, k.Latency...)
	}
	s.Latency["produceToDeliver"] = summarize(lat)
	if st, ok := r.serverStats(); ok {
		s.StatsSource = statsServer
		for _, row := range st.Clients {
			s.QueueDepth = append(s.QueueDepth, row.QueueDepth)
			s.QueuedBytes = append(s.QueuedBytes, row.QueuedBytes)
			s.Resyncs += row.Resyncs
			s.DroppedBytes += row.DroppedBytes
			s.DroppedPictures += row.DroppedPictures
			if row.Stale {
				s.StaleMarks++
			}
		}
		s.FramesWritten = st.Totals.FramesWritten
		s.Goroutines = st.Process.Goroutines
		s.RSSBytes = st.Process.RSS
	}
	if s.RSSBytes == 0 {
		// Goroutines cannot be read from /proc and RSS can, so a base with no
		// stats action still reports the server's memory. The pid is read again
		// each second: a session whose server was restarted under it keeps
		// answering, and a pid cached from boot would read a dead process as a
		// shrinking server.
		if pid := readPID(filepath.Join(r.dir, "server.pid")); pid > 0 {
			r.pid = pid
		}
		s.RSSBytes = readRSS(r.pid)
	}
	return s
}

// serverStats asks one client for the stats action. A base with no such action
// refuses it, and the run reports that rather than failing.
func (r *Rig) serverStats() (serverStats, bool) {
	if len(r.clients) == 0 {
		return serverStats{}, false
	}
	reply, err := r.clients[0].Request(wire.Msg{Action: "stats"}, 2*time.Second)
	if err != nil || !reply.OK {
		return serverStats{}, false
	}
	var st serverStats
	if err := json.Unmarshal(reply.Res, &st); err != nil {
		return serverStats{}, false
	}
	return st, true
}

// serverStats is the shape of the stats reply the rig reads. It is declared
// here rather than imported: the rig is a wire client and reads the wire's
// JSON, so a server that renames a field is a reading the rig sees as a zero,
// never a build failure.
type serverStats struct {
	Clients []struct {
		Seq             int64  `json:"seq"`
		Role            string `json:"role"`
		QueuedBytes     int    `json:"queuedBytes"`
		QueueDepth      int    `json:"queueDepth"`
		Stale           bool   `json:"stale"`
		Resyncs         int64  `json:"resyncs"`
		DroppedBytes    int64  `json:"droppedBytes"`
		DroppedPictures int64  `json:"droppedPictures"`
	} `json:"clients"`
	Process struct {
		Goroutines int   `json:"goroutines"`
		RSS        int64 `json:"rss"`
	} `json:"process"`
	Totals struct {
		FramesWritten int64 `json:"framesWritten"`
	} `json:"totals"`
}

// close ends the run: stop the session, reap its panes and leave the tree for
// the caller's TempDir cleanup.
func (r *Rig) close() error {
	for _, c := range r.clients {
		_ = c.Close()
	}
	name := r.opts.sessionName()
	cmd := exec.Command(r.opts.Bin, "reset", "--force", "-s", name)
	cmd.Env = r.env
	_ = cmd.Run()
	// A pane daemon outlives its server on purpose, so anything reset could not
	// reach is killed through the pid file it left behind.
	killPIDs(filepath.Join(r.opts.Root, "state", "sessions", name))
	return nil
}

// readProduced sums what the producers wrote, from the status file each one
// appends a row to. It is the producers' own count of bytes written, so the
// produced side of the line never depends on the server.
func readProduced(paths []string) int64 {
	var total int64
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for _, line := range bytes.Split(b, []byte("\n")) {
			if len(line) == 0 {
				continue
			}
			var row struct {
				T     int64 `json:"t"`
				Bytes int64 `json:"bytes"`
			}
			if json.Unmarshal(line, &row) != nil {
				continue
			}
			total += row.Bytes
		}
	}
	return total
}

// summarize turns one second of latencies into the line's percentile block.
func summarize(lat []time.Duration) Latency {
	if len(lat) == 0 {
		return Latency{}
	}
	sorted := append([]time.Duration(nil), lat...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	at := func(q float64) float64 {
		i := int(q * float64(len(sorted)-1))
		return float64(sorted[i].Microseconds()) / 1000
	}
	return Latency{
		Samples: len(sorted),
		P50Ms:   at(0.5),
		P95Ms:   at(0.95),
		MaxMs:   at(1),
	}
}

// pct is delta as a percentage of base, zero for a zero base.
func pct(delta, base int64) float64 {
	if base == 0 {
		return 0
	}
	return float64(delta) / float64(base) * 100
}

// withEnv returns env with name set to value, replacing any earlier value so a
// duplicate key cannot decide which root wins.
func withEnv(env []string, name, value string) []string {
	out := make([]string, 0, len(env)+1)
	prefix := name + "="
	for _, e := range env {
		if len(e) >= len(prefix) && e[:len(prefix)] == prefix {
			continue
		}
		out = append(out, e)
	}
	return append(out, prefix+value)
}

// waitSocket waits for the session's socket to answer a dial.
func waitSocket(sock string, budget time.Duration) error {
	deadline := time.Now().Add(budget)
	for {
		c, err := net.DialTimeout("unix", sock, 200*time.Millisecond)
		if err == nil {
			_ = c.Close()
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("bench: %s never answered: %w", sock, err)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// readPID reads a pid file: zero when it is missing or unreadable.
func readPID(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(string(bytes.TrimSpace(b)))
	if err != nil {
		return 0
	}
	return pid
}

// readRSS is one process's resident set size in bytes, from /proc.
func readRSS(pid int) int64 {
	if pid <= 0 {
		return 0
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/statm")
	if err != nil {
		return 0
	}
	fields := bytes.Fields(b)
	if len(fields) < 2 {
		return 0
	}
	pages, err := strconv.ParseInt(string(fields[1]), 10, 64)
	if err != nil {
		return 0
	}
	return pages * int64(os.Getpagesize())
}

// killPIDs kills every process a pid file under dir names.
func killPIDs(dir string) {
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		name := info.Name()
		if name != "server.pid" && !(len(name) > 9 && name[len(name)-9:] == ".sock.pid") {
			return nil
		}
		if pid := readPID(p); pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		return nil
	})
}
