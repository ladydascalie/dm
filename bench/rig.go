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
	"strings"
	"syscall"
	"time"

	"dm/internal/pidsig"
	"dm/internal/wire"
)

// Scenario is the independent variables of a soak run. It is a value so an
// experiment varies it without touching the rig: the panes, the clients, the
// rate the producers write at, and how long the run lasts. Two scenarios are
// comparable only when all of them match, so a sample carries the second only
// and the run's shape lives beside it.
//
// Which fields the rig acts on today: Panes, Clients, BytesPerSecond, Duration,
// Corpus and Secrets. Mutations, StallAfterSecond, StallSeconds and
// RestartAfterSecond are declared and validated here, and the rig does not act
// on them yet: a scenario that sets one states the shape, and the unit that
// lands the behaviour gives it effect. Update this note in that unit.
type Scenario struct {
	// Panes is how many panes the session holds. Every pane runs one producer,
	// so the rate is spread across them.
	Panes int `json:"panes"`
	// Clients is how many synthetic wire clients attach and decode.
	Clients int `json:"clients"`
	// BytesPerSecond is the total the producers write, across every pane.
	BytesPerSecond int `json:"bytesPerSecond"`
	// Duration is how long the run lasts. A run emits one line per whole
	// second of it.
	Duration time.Duration `json:"duration"`
	// Corpus is the byte shape the producer writes: plain, sgr or osc. Plain
	// is bare text, sgr wraps each line's payload in colour codes and resets,
	// and osc emits an OSC 8 hyperlink and a window title per line. Empty
	// means plain, so a scenario written before this field wrote plain text
	// and still does.
	Corpus string `json:"corpus"`
	// Secrets is how many secret values the session registers. Scrubbing is
	// linear in the needle count, so the count is an independent variable of
	// its own. Zero means none.
	Secrets int `json:"secrets"`
	// Mutations is how many whole-tree mutations per second the rig applies
	// after the run starts: split, close, focus, rename and resize. Zero means
	// none.
	Mutations int `json:"mutations"`
	// StallAfterSecond is the second a designated client stops reading, and
	// StallSeconds is how long it stays stalled. Zero in either means never.
	StallAfterSecond int `json:"stallAfterSecond"`
	StallSeconds     int `json:"stallSeconds"`
	// RestartAfterSecond is the second the session's server is asked to
	// restart, so a run can adopt its panes after one. Zero means never.
	RestartAfterSecond int `json:"restartAfterSecond"`
}

// The corpus names a scenario may ask for. The empty string is PlainCorpus,
// because a scenario that never names one writes plain text.
const (
	PlainCorpus = "plain"
	SGRCorpus   = "sgr"
	OSCCorpus   = "osc"
)

// Seconds is the number of whole seconds a run of this scenario emits.
func (s Scenario) Seconds() int { return int(s.Duration / time.Second) }

// Validate refuses a scenario the rig cannot run honestly. A rate under one
// line per second per pane cannot be spread over the second, and a run shorter
// than a second emits no sample at all. The knobs are checked here too, so a
// scenario the rig cannot express fails before a session starts, and the
// bounds on the stall and the restart are held to the run's own length.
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
	case !s.corpusKnown():
		return fmt.Errorf("bench: corpus %q is not one of %q, %q or %q",
			s.Corpus, PlainCorpus, SGRCorpus, OSCCorpus)
	case s.Secrets < 0:
		return fmt.Errorf("bench: %d secret values is negative", s.Secrets)
	case s.Mutations < 0:
		return fmt.Errorf("bench: %d mutations per second is negative", s.Mutations)
	case s.StallAfterSecond < 0:
		return fmt.Errorf("bench: stall after second %d is negative", s.StallAfterSecond)
	case s.StallSeconds < 0:
		return fmt.Errorf("bench: %d stalled seconds is negative", s.StallSeconds)
	case s.StallAfterSecond > 0 && s.StallAfterSecond > s.Seconds():
		return fmt.Errorf("bench: a stall at second %d is past the run's %d seconds",
			s.StallAfterSecond, s.Seconds())
	case s.RestartAfterSecond < 0:
		return fmt.Errorf("bench: restart after second %d is negative", s.RestartAfterSecond)
	case s.RestartAfterSecond > 0 && s.RestartAfterSecond > s.Seconds():
		return fmt.Errorf("bench: a restart at second %d is past the run's %d seconds",
			s.RestartAfterSecond, s.Seconds())
	}
	return nil
}

// corpusKnown reports whether Corpus names a byte shape the producer can write.
// The empty string is plain, so a scenario written before the field existed
// stays valid and means what it always did.
func (s Scenario) corpusKnown() bool {
	switch s.Corpus {
	case "", PlainCorpus, SGRCorpus, OSCCorpus:
		return true
	}
	return false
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
	// Stamps asks the session to carry the stage stamp on its bytes frames. It
	// is off by default because the stamp is the measurement's own cost: one
	// clock read per publish and one server lock per frame, on the path a CPU
	// figure is read from. A run that means to price the program leaves it off;
	// a run that means to price a stage turns it on.
	Stamps bool
	// PinCPU is the CPU list the run is pinned to, as taskset -c spells it.
	// Empty leaves the run unpinned. It is here rather than on Scenario
	// because it is the same for every run of one experiment: a scenario
	// varies the load, not the machine.
	PinCPU string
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

// Where a line's process counters came from. proc means /proc answered for
// every process the sample accounts for, partial means some pids had gone and
// none means the rig could read nothing at all. An individual reading the rig
// could not take carries Unmeasured rather than a zero, because a zero here
// means "none happened" and that is a different fact.
const (
	procSource  = "proc"
	procPartial = "partial"
	procNone    = "none"
)

// Unmeasured is the marker for a reading the rig could not take: a pid that had
// gone, or one it never saw. It is negative on purpose, so it can never read as
// a measurement of zero.
const Unmeasured = -1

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
	// the stamp in every producer line, and crosses the pane, the server and
	// the client. produceToEnqueue and enqueueToDecode come from the wire's own
	// chunk stamp and split that figure: the first is the pane's publish to the
	// server's queue, the second spans the socket write, the kernel and this
	// client's read. Both read zero samples unless a client armed the stamp,
	// which a rig client does.
	Latency map[string]Latency `json:"latency"`
	// QueueDepth and QueuedBytes are one entry per client, in attach order.
	QueueDepth  []int `json:"queueDepth"`
	QueuedBytes []int `json:"queuedBytes"`
	// Resyncs, StaleMarks, DroppedBytes and DroppedPictures are the server's
	// own totals for the second. Resyncs and DroppedBytes are the sum of the
	// per-client counters below, and those are CUMULATIVE for the life of the
	// connection, so this field climbs over a run rather than reading per
	// second. ClientRows is where a reader differences or takes the last value;
	// the total here is kept because existing consumers read it.
	Resyncs         int64 `json:"resyncs"`
	StaleMarks      int   `json:"staleMarks"`
	DroppedBytes    int64 `json:"droppedBytes"`
	DroppedPictures int64 `json:"droppedPictures"`
	// ClientRows is one entry per client, in attach order, and is what a
	// per-client figure must be computed from. Stale and resyncs are per
	// connection: a total over four clients and a total over one are not
	// comparable, so the rows are kept apart rather than only summed.
	ClientRows    []ClientRow `json:"clientRows"`
	FramesWritten int64       `json:"framesWritten"`
	// FramesTotal is the cumulative count of frames every client's writer has
	// put on the socket since the server started, so the last sample of a run
	// carries the run's own frame total. It is the server's count, not the
	// producer's line count, and the two differ: at the pass line the server
	// coalesces about two lines per frame.
	FramesTotal int64 `json:"framesTotal"`
	// WindowSeconds is the wall time this sample's CPU difference actually
	// spans, which is a few milliseconds more than the one second the ticker
	// asked for. The E1 verdict divides by the sum of these, not by the tick
	// count, so the divisor is the time spent rather than the time requested.
	WindowSeconds float64 `json:"windowSeconds"`
	// StagesOff counts the stamped frames a client received whose stages did
	// not come back in order: a clock step, a restart, or a bug. It is taken
	// before the stages are folded into a mean, so a run that interleaved two
	// panes and read one backwards says so instead of averaging the defect
	// away. It is zero on a run that did not ask for the stamp.
	StagesOff int64 `json:"stagesOff"`
	// Stages is the server's per-stage summary of the stamped chunks, carried
	// so the one stage a client cannot see, Written, reaches the record. It is
	// zero on a run that did not ask for the stamp.
	Stages StageStats `json:"stages"`
	// RSSBytes and Goroutines are the server process's. RSS is read from
	// /proc/<pid>/statm, so it is there whether stats answers or not.
	Goroutines int   `json:"goroutines"`
	RSSBytes   int64 `json:"rssBytes"`
	// ServerCPU is the server's CPU time over this second, in seconds, read
	// as utime plus stime from /proc/<pid>/stat at the start and the end of
	// the second. PaneCPU is the same figure summed over the pane daemons,
	// and PaneCPUs is one entry per pane in panes order, because E7 asks
	// whether the cost is linear in panes and one total cannot answer that.
	// A reading the rig could not take is Unmeasured, never zero.
	ServerCPU float64   `json:"serverCpu"`
	PaneCPU   float64   `json:"paneCpu"`
	PaneCPUs  []float64 `json:"paneCpus"`
	// FloorReadings counts the CPU readings in this second that sit below one
	// clock tick, which is the resolution /proc counts at. A reading there is a
	// valid zero at the measurement's floor, not an exact figure, and a run
	// whose total is built mostly of floors says so rather than publishing a
	// silent zero. A reading that is Unmeasured is not a floor: that process did
	// not answer at all.
	FloorReadings int `json:"floorReadings"`
	// PaneRSS is one entry per pane daemon in panes order, and PaneRSSMax is
	// the largest of them: a sum divided by a count hides the one daemon over
	// its limit. A daemon the rig could not read is Unmeasured.
	PaneRSS    []int64 `json:"paneRss"`
	PaneRSSMax int64   `json:"paneRssMax"`
	// ProcSource says how the process readings above came out: "proc" when
	// every pid answered, "partial" when some had gone and "none" when the rig
	// could read no process at all.
	ProcSource string `json:"procSource"`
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
	"framesWritten", "framesTotal", "windowSeconds", "stagesOff", "stages",
	"goroutines", "rssBytes", "serverCpu", "paneCpu",
	"paneCpus", "floorReadings", "paneRss", "paneRssMax", "procSource", "statsSource",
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
	// prev is the CPU counter set taken at the start of the second being
	// sampled. CPU is a difference, so a sample carries what the process
	// spent in that second rather than since it started.
	prev cpuSet
}

// cpuSet is one reading of every process's CPU counter, in clock ticks. A
// process that had gone is absent from the map, which is what makes a
// difference Unmeasured instead of zero.
type cpuSet struct {
	server int64
	panes  map[string]int64
	// at is when this reading was taken, so the next difference divides by the
	// real span rather than by the one second the ticker asked for. The ticker
	// overshoots by a few milliseconds a second, and a CPU share divided by the
	// nominal second is flattered by exactly that.
	at time.Time
}

// cpuTicks reads the utime plus stime of one pid from /proc/<pid>/stat, in
// clock ticks. It reports false when the pid has gone or the file cannot be
// read, so a caller never mistakes a dead process for an idle one.
func cpuTicks(pid int) (int64, bool) {
	if pid <= 0 {
		return 0, false
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	// utime and stime are the 14th and 15th fields, counted from one. The
	// command name is field 2 and may hold spaces and parentheses, so the
	// split starts after its closing bracket.
	i := bytes.LastIndexByte(b, ')')
	if i < 0 || i+2 > len(b) {
		return 0, false
	}
	fields := bytes.Fields(b[i+1:])
	// After the command name the fields are state (3), and utime is 14, so
	// it is fields[11] here.
	if len(fields) < 13 {
		return 0, false
	}
	var total int64
	for _, raw := range fields[11:13] {
		n, err := strconv.ParseInt(string(raw), 10, 64)
		if err != nil {
			return 0, false
		}
		total += n
	}
	return total, true
}

// clockTicks is the kernel's USER_HZ: the divisor that turns a CPU counter in
// clock ticks into seconds. Linux reports it through AT_CLKTCK, which is 100 on
// every architecture dm builds for, and it is not settable from userspace.
const clockTicks = 100

// ReadFloorSeconds is the smallest CPU figure a /proc reading can distinguish
// from zero: one clock tick. Everything below it is reported as a floor, not as
// an exact number, because /proc counts whole ticks and a live process that
// spent less than one in a second is indistinguishable from one that spent
// none.
const ReadFloorSeconds = 1.0 / clockTicks

// readCPU takes one CPU reading for the server and for every pane daemon. A
// pane id whose daemon has gone is left out of the map, so the difference a
// later reading takes reads Unmeasured for that pane.
func (r *Rig) readCPU() cpuSet {
	// The pid is read again every time: a session whose server was restarted
	// under it keeps answering, and a pid cached from boot would read a dead
	// process as a server that suddenly spends nothing.
	if pid := readPID(filepath.Join(r.dir, "server.pid")); pid > 0 {
		r.pid = pid
	}
	set := cpuSet{panes: make(map[string]int64, r.sc.Panes), at: time.Now()}
	if ticks, ok := cpuTicks(r.pid); ok {
		set.server = ticks
	} else {
		set.server = Unmeasured
	}
	for _, pane := range r.paneIDs() {
		pid := readPID(filepath.Join(r.dir, "panes", pane+".sock.pid"))
		if ticks, ok := cpuTicks(pid); ok {
			set.panes[pane] = ticks
		}
	}
	return set
}

// paneIDs is the pane ids the session holds, read from the pid files the pane
// daemons leave in the session directory. It is read from the session rather
// than from the scenario because the layout document renumbers every pane it
// builds, so the id a scenario asks for is not the id the daemon runs under.
// Reading the directory also survives a restart, which rewrites nothing the
// rig knows by name.
//
// The order is natural, so pane w1p2 comes before w1p10: a lexical sort would
// put the tenth pane second and shift every entry after it.
func (r *Rig) paneIDs() []string {
	entries, err := os.ReadDir(filepath.Join(r.dir, "panes"))
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".sock.pid") {
			continue
		}
		ids = append(ids, strings.TrimSuffix(name, ".sock.pid"))
	}
	sort.Slice(ids, func(i, j int) bool { return lessPaneID(ids[i], ids[j]) })
	return ids
}

// lessPaneID orders two pane ids so the pane number compares as a number. Each
// id splits at its last run of digits: the text before it compares as text and
// the digits compare as an integer, which puts w1p2 before w1p10 instead of
// after it. An id with no trailing digits sorts by its whole text.
func lessPaneID(a, b string) bool {
	ap, an, aok := splitPaneID(a)
	bp, bn, bok := splitPaneID(b)
	if ap != bp || !aok || !bok {
		return a < b
	}
	return an < bn
}

// splitPaneID splits an id into the text before its last run of digits and the
// number those digits spell. The flag is false when the id ends in no digit.
func splitPaneID(id string) (string, int, bool) {
	i := len(id)
	for i > 0 && id[i-1] >= '0' && id[i-1] <= '9' {
		i--
	}
	if i == len(id) {
		return id, 0, false
	}
	n, err := strconv.Atoi(id[i:])
	if err != nil {
		return id, 0, false
	}
	return id[:i], n, true
}

// cpuSeconds turns a difference in clock ticks into seconds. A difference the
// rig could not take is Unmeasured.
//
// A counter that went backwards is also Unmeasured, not a negative figure. The
// restart path is exactly where it happens: the server dies and its successor
// starts near zero, so a reading taken across the restart has now < before. A
// negative "CPU seconds" subtracted from a total would flatter the run by
// whatever the old process had spent, which is the shape of a measurement that
// lies in the direction of a pass.
func cpuSeconds(now, before int64) float64 {
	if now < 0 || before < 0 || now < before {
		return Unmeasured
	}
	return float64(now-before) / clockTicks
}

// CPUSample is one process's CPU over one window, with the fact that makes the
// figure mean something kept beside it.
//
// The invariant, stated once here because this is the type every reading passes
// through: a CPU reading is valid exactly when the process answered /proc at
// BOTH ends of the window. That is the whole rule. It follows from it that:
//
//   - A reading of zero from a live process is VALID. /proc counts whole clock
//     ticks, so a process that spent under one tick in the second reports the
//     same counter at both ends. That is a real measurement of a sub-tick cost,
//     not a broken one. A pane at 1 KB/s does it most seconds.
//   - A reading below one tick cannot be told from zero, so it is a valid zero
//     with Floor set, and the floor is recorded rather than rounded away
//     silently.
//   - A process that did not answer at either end is Unmeasured, which is a
//     different fact from zero and is never folded into a total.
//   - Whether bytes were produced in the second is not part of the rule. Output
//     is not evidence about a process's CPU: a quiet pane still spends ticks,
//     and a busy one can round to zero. A second with no output must neither
//     pass nor refuse a run on that ground alone.
//
// The count of sub-floor readings is carried up to the verdict so a run whose
// total is built mostly of floors can say so instead of publishing a zero as if
// it were exact.
type CPUSample struct {
	// Seconds is the difference over the window, or Unmeasured.
	Seconds float64
	// Floor is true when Seconds is below ReadFloorSeconds: the reading is a
	// valid zero at the measurement's resolution, not an exact one.
	Floor bool
}

// cpuSample turns two ticks into a CPUSample under the invariant above.
func cpuSample(now, before int64) CPUSample {
	sec := cpuSeconds(now, before)
	if sec == Unmeasured {
		return CPUSample{Seconds: Unmeasured}
	}
	return CPUSample{Seconds: sec, Floor: sec < ReadFloorSeconds}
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
	// Pin wraps the command the rig runs, never a process it did not start:
	// the session's server is spawned by `dm new` and inherits the mask. A pin
	// that was asked for and cannot be applied fails the run here rather than
	// producing an unpinned result under a pinned label.
	if cmd, err = Pin(cmd, r.opts.PinCPU); err != nil {
		return err
	}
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
		if err := c.AttachWith(r.opts.Stamps); err != nil {
			_ = c.Close()
			return err
		}
		r.clients = append(r.clients, c)
		go func() { _ = c.Stream() }()
	}
	if r.sc.Secrets > 0 {
		if err := r.registerSecrets(work); err != nil {
			return err
		}
	}
	return nil
}

// registerSecrets gives the session the scenario's secret count. It goes
// through secret-sync, which is the operator's own verb for donating values: a
// file block registers one redaction value per line, with no fetch tool and no
// value in argv, the state file or a log.
//
// The mapping is written under the rig's own config tree, so it is trusted by
// where it lives rather than by a flag, and nothing here can read outside the
// tree the rig owns. The values are distinct and long enough to clear the
// redaction floor, because a value the pane drops is a needle the scrub stage
// never walks.
func (r *Rig) registerSecrets(work string) error {
	if len(r.clients) == 0 {
		return errors.New("bench: secrets need a client to ask with")
	}
	secretsPath := filepath.Join(work, "secrets.txt")
	var values bytes.Buffer
	for i := 0; i < r.sc.Secrets; i++ {
		fmt.Fprintf(&values, "SOAK_SECRET_%02d=s3cr3t-value-%03d\n", i, i)
	}
	if err := os.WriteFile(secretsPath, values.Bytes(), 0o600); err != nil {
		return err
	}
	mapping := filepath.Join(work, "secrets.kdl")
	if err := os.WriteFile(mapping, []byte("file {\n    path \""+secretsPath+"\"\n}\n"), 0o600); err != nil {
		return err
	}
	// The sync rides a plain RPC dial, not the rig's viewer client: a viewer
	// may not change the session's secret set, and widening that role to let a
	// benchmark do it would be a hole opened for a measurement. A bare req
	// conn is the sizing client's role, which is the surface the CLI uses.
	trust := true
	reply, err := rpcOnce(r.sock, wire.Msg{
		Action: "secret-sync", Path: mapping, Trust: &trust,
	})
	if err != nil {
		return fmt.Errorf("bench: secret sync: %w", err)
	}
	if !reply.OK {
		return fmt.Errorf("bench: secret sync refused: %s", reply.Error)
	}
	// The count comes back in the reply: a file block reports the values it
	// took. A run that asked for 50 and registered 12 would measure a needle
	// list nobody asked for, so the number is checked rather than assumed.
	var res struct {
		Files []struct {
			Values int    `json:"values"`
			Error  string `json:"error"`
		} `json:"files"`
	}
	if err := json.Unmarshal(reply.Res, &res); err != nil {
		return fmt.Errorf("bench: secret sync reply: %w", err)
	}
	got := 0
	for _, f := range res.Files {
		if f.Error != "" {
			return fmt.Errorf("bench: secret file: %s", f.Error)
		}
		got += f.Values
	}
	if got != r.sc.Secrets {
		return fmt.Errorf("bench: %d secret values registered, want %d", got, r.sc.Secrets)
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
		argv := []string{
			exe, "-" + ProducerFlag, strconv.Itoa(rate),
			"-soak-out", status,
			// The producer outlives the run. A pane whose program exits
			// takes the pane with it, the server then ends the session, and
			// the last sample would read a server that is already gone.
			"-soak-ns", strconv.FormatInt(int64(r.sc.Duration+producerTail), 10),
		}
		if r.sc.Corpus != "" {
			// Only when the scenario names one: a producer started without
			// the flag writes plain, which is the same shape an empty Corpus
			// means.
			argv = append(argv, "-soak-corpus", r.sc.Corpus)
		}
		panes[id] = map[string]any{
			"cwd":  work,
			"argv": argv,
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
func (r *Rig) loop() (samples []Sample, err error) {
	out := bufio.NewWriter(r.opts.out())
	// Every line is flushed as it is taken, so the buffer is empty at each
	// return below unless a write landed unflushed. A deferred Flush cannot
	// change the return value on its own, so it feeds the error back through
	// the named result instead of dropping it.
	defer func() {
		if ferr := out.Flush(); ferr != nil && err == nil {
			err = fmt.Errorf("bench: flush sample output: %w", ferr)
		}
	}()
	// The two baselines are taken BEFORE the ticker starts, not after. The
	// producer baseline parses every status file, which costs hundreds of
	// milliseconds on a grown file; a ticker started first would spend that
	// read inside the first sample's window and every later sample would be
	// divided by a window short by the read. That is the rig's own cost counted
	// as the program's, which is the defect class this plan exists to prevent.
	//
	// The baseline also charges every byte the producers wrote while the
	// session was booting to nobody rather than to second one, so the byte
	// total the verdict divides by is the run's own output.
	produced := &producedReader{}
	prevProduced := produced.add(r.statuses)
	// The CPU reading is a difference over the second, so the first one is
	// taken here too, before the first tick opens the window.
	r.prev = r.readCPU()

	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var deliveredTotal int64
	for i := 1; i <= r.sc.Seconds(); i++ {
		<-tick.C
		s := r.sample(i)
		cumulative := produced.add(r.statuses)
		s.ProducedBytes = cumulative - prevProduced
		prevProduced = cumulative
		s.ProducedTotal = cumulative
		deliveredTotal += s.DeliveredBytes
		s.DeliveredTotal = deliveredTotal
		// Drift is read against the rate the scenario asked for, not against
		// the line before, so an early stall cannot hide in a later average.
		s.DriftPct = pct(s.ProducedBytes-int64(r.sc.BytesPerSecond), int64(r.sc.BytesPerSecond))
		samples = append(samples, s)
		line, merr := json.Marshal(s)
		if merr != nil {
			return samples, merr
		}
		if _, werr := out.Write(append(line, '\n')); werr != nil {
			return samples, werr
		}
		if ferr := out.Flush(); ferr != nil {
			return samples, ferr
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
		ProcSource:  procNone,
		Latency: map[string]Latency{
			"produceToDeliver": {},
			"produceToEnqueue": {},
			"enqueueToDecode":  {},
		},
		QueueDepth:  []int{},
		QueuedBytes: []int{},
		ClientRows:  []ClientRow{},
		// One entry per pane, in panes order, and each starts unmeasured: a
		// pane whose daemon has gone keeps its place and reads Unmeasured
		// rather than being silently dropped from the list.
		PaneCPUs: make([]float64, 0, r.sc.Panes),
		PaneRSS:  make([]int64, 0, r.sc.Panes),
	}
	r.takeProcess(&s)
	var lat []time.Duration
	var queue, read []int64
	for _, c := range r.clients {
		k := c.Take()
		s.DeliveredBytes += k.Delivered
		lat = append(lat, k.Latency...)
		queue = append(queue, k.Stages.Queue...)
		read = append(read, k.Stages.Read...)
	}
	s.Latency["produceToDeliver"] = summarize(lat)
	// The wire stages are separate from the producer's end-to-end figure on
	// purpose: produceToDeliver crosses the pane, the server and this client,
	// while these three name which leg lost the time. An unarmed run leaves
	// every one of them at zero samples, which is what the map's Samples says.
	s.Latency["produceToEnqueue"] = summarizeNanos(queue)
	s.Latency["enqueueToDecode"] = summarizeNanos(read)
	// The backwards-stamp count reaches the record. A stamp that reads out of
	// order is a stepped clock or a bug, and it must be visible in a sample
	// rather than incremented into a field no reader opens.
	for _, c := range r.clients {
		s.StagesOff += c.StagesOff()
	}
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
			s.ClientRows = append(s.ClientRows, ClientRow{
				Seq: row.Seq, Role: row.Role, QueueDepth: row.QueueDepth,
				QueuedBytes: row.QueuedBytes, Stale: row.Stale,
				Resyncs: row.Resyncs, DroppedBytes: row.DroppedBytes,
				FramesWritten: row.FramesWritten,
			})
		}
		s.FramesWritten = st.Totals.FramesWritten
		s.FramesTotal = st.Totals.FramesWritten
		s.Stages = st.Stages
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

// takeProcess fills the process side of one sample: CPU over the second for the
// server and for every pane daemon, and each pane daemon's RSS.
//
// CPU is a difference, so it needs the reading taken at the start of the second.
// A pid that has gone is Unmeasured on both sides of the difference: a process
// the rig never saw and a process that died mid-second are both "not measured",
// and neither may read as zero CPU.
//
// The readings are per second, never per frame: this runs once per tick.
func (r *Rig) takeProcess(s *Sample) {
	now := r.readCPU()
	if !r.prev.at.IsZero() {
		// The window this sample's CPU difference spans: from the reading taken
		// at the start of the second to this one. It is the divisor the verdict
		// uses, and it is longer than the tick count by the ticker's overshoot.
		s.WindowSeconds = now.at.Sub(r.prev.at).Seconds()
	}
	measured := 0
	asked := 1 // the server
	srv := cpuSample(now.server, r.prev.server)
	s.ServerCPU = srv.Seconds
	if srv.Floor {
		s.FloorReadings++
	}
	if srv.Seconds >= 0 {
		measured++
	}

	for _, pane := range r.paneIDs() {
		asked++
		pid := readPID(filepath.Join(r.dir, "panes", pane+".sock.pid"))
		cpu := float64(Unmeasured)
		var cs CPUSample
		if cur, ok := now.panes[pane]; ok {
			if before, seen := r.prev.panes[pane]; seen {
				cs = cpuSample(cur, before)
				cpu = cs.Seconds
				if cs.Floor {
					s.FloorReadings++
				}
			}
		}
		if cpu >= 0 {
			measured++
		}
		s.PaneCPUs = append(s.PaneCPUs, cpu)
		s.PaneRSS = append(s.PaneRSS, rssOrUnmeasured(pid))
	}
	r.prev = now

	// The sum is only a figure when every pane was measured: a total over a
	// part of the panes is not the session's cost, so it reads Unmeasured.
	s.PaneCPU = Unmeasured
	sum := 0.0
	full := true
	for _, cpu := range s.PaneCPUs {
		if cpu < 0 {
			full = false
			break
		}
		sum += cpu
	}
	if full {
		s.PaneCPU = sum
	}
	// The maximum ignores the unmeasured entries rather than letting -1 win
	// the comparison: an unread daemon is not a zero and is not a maximum.
	s.PaneRSSMax = 0
	anyRSS := false
	for _, rss := range s.PaneRSS {
		if rss == Unmeasured {
			continue
		}
		if !anyRSS || rss > s.PaneRSSMax {
			s.PaneRSSMax = rss
			anyRSS = true
		}
	}
	if !anyRSS {
		s.PaneRSSMax = Unmeasured
	}
	switch measured {
	case asked:
		s.ProcSource = procSource
	case 0:
		s.ProcSource = procNone
	default:
		s.ProcSource = procPartial
	}
}

// rssOrUnmeasured is one process's resident set size, or Unmeasured when the
// pid has gone. readRSS answers zero for a dead pid, and a zero here would read
// as a process holding no memory rather than one the rig could not read.
func rssOrUnmeasured(pid int) int64 {
	if pid <= 0 {
		return Unmeasured
	}
	if _, ok := cpuTicks(pid); !ok {
		return Unmeasured
	}
	return readRSS(pid)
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
		FramesWritten   int64  `json:"framesWritten"`
	} `json:"clients"`
	Process struct {
		Goroutines int   `json:"goroutines"`
		RSS        int64 `json:"rss"`
	} `json:"process"`
	Totals struct {
		FramesWritten int64 `json:"framesWritten"`
	} `json:"totals"`
	Stages StageStats `json:"stages"`
}

// StageStats is the server's per-stage summary of the stamped chunks, as the
// stats reply carries it. It is declared here for the same reason serverStats
// is: the rig reads the wire's JSON, so a renamed field is a reading it sees as
// a zero rather than a build failure.
//
// It is the one place Written is readable. A client cannot see its own frame's
// write time, because the frame was marshalled before that write returned, so
// the server's half of the pipeline arrives here and nowhere else.
type StageStats struct {
	Chunks      int64   `json:"chunks"`
	QueueMeanUS float64 `json:"queueMeanUs"`
	WriteMeanUS float64 `json:"writeMeanUs"`
	QueueMaxUS  float64 `json:"queueMaxUs"`
	WriteMaxUS  float64 `json:"writeMaxUs"`
	Dropped     int64   `json:"dropped"`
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

// producedReader sums what the producers wrote, from the status file each one
// appends a row to. It is the producers' own count of bytes written, so the
// produced side of the line never depends on the server.
//
// It reads only the bytes appended since the last call. A full rescan per
// second is a cost inside the window being measured, and it grows with run
// length: thirty files holding seventeen megabytes cost about 325 ms a second
// by the end of a ten second run, and a sixty second run would pay seconds per
// sample. Keeping the offset makes the rig's own cost flat in run length.
type producedReader struct {
	// total is everything summed so far, and offsets is where each file was
	// last read to.
	total   int64
	offsets map[string]int64
}

// add reads what each status file has gained since the last call and returns
// the running total.
//
// A file that shrank, which is a producer restarted over its own status file,
// is read from the start again and its previous contribution is not subtracted:
// the total is the producers' count of bytes written and a restart does not
// unwrite them. That is measured rather than assumed, because a truncation is
// the one case where an offset would otherwise lose bytes.
func (p *producedReader) add(paths []string) int64 {
	if p.offsets == nil {
		p.offsets = make(map[string]int64, len(paths))
	}
	for _, path := range paths {
		from := p.offsets[path]
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		if fi, err := f.Stat(); err == nil && fi.Size() < from {
			// The file was truncated or replaced: read it whole again.
			from = 0
		}
		if from > 0 {
			if _, err := f.Seek(from, io.SeekStart); err != nil {
				_ = f.Close()
				continue
			}
		}
		b, err := io.ReadAll(f)
		_ = f.Close()
		if err != nil || len(b) == 0 {
			continue
		}
		// A partial last line is left for the next call: the producer flushes a
		// whole row at a time, but the reader can catch it mid-write, and
		// counting half a row and then reading the rest again would
		// double-count. The offset stops at the last newline actually seen.
		end := bytes.LastIndexByte(b, '\n')
		if end < 0 {
			continue
		}
		chunk := b[:end+1]
		for _, line := range bytes.Split(chunk, []byte("\n")) {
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
			p.total += row.Bytes
		}
		p.offsets[path] = from + int64(end) + 1
	}
	return p.total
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
		if name != "server.pid" && !strings.HasSuffix(name, ".sock.pid") {
			return nil
		}
		if pid := readPID(p); pid > 0 {
			_ = pidsig.Signal(pid, syscall.SIGKILL)
		}
		return nil
	})
}

// summarizeNanos turns one second of nanosecond stage samples into the line's
// percentile block. It shares summarize's shape so a reader compares a wire
// stage to the end-to-end figure without converting anything.
func summarizeNanos(ns []int64) Latency {
	if len(ns) == 0 {
		return Latency{}
	}
	sorted := append([]int64(nil), ns...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	at := func(q float64) float64 {
		i := int(q * float64(len(sorted)-1))
		return float64(sorted[i]) / 1e6
	}
	return Latency{Samples: len(sorted), P50Ms: at(0.5), P95Ms: at(0.95), MaxMs: at(1)}
}

// rpcOnce dials a session socket, sends one request and reads one reply. It is
// the same exchange a CLI verb makes, kept here rather than imported from
// internal/transport so the rig's own dependency stays the wire: a benchmark
// that reached into the transport package would put a second client in the path
// it measures.
func rpcOnce(sock string, m wire.Msg) (wire.Msg, error) {
	c, err := net.DialTimeout("unix", sock, 2*time.Second)
	if err != nil {
		return wire.Msg{}, err
	}
	defer func() { _ = c.Close() }()
	m.Type = "req"
	m.ID = 1
	if err := wire.WriteMsg(c, m); err != nil {
		return wire.Msg{}, err
	}
	_ = c.SetReadDeadline(time.Now().Add(15 * time.Second))
	for {
		got, err := wire.ReadMsg(c)
		if err != nil {
			return wire.Msg{}, err
		}
		if got.Type == "resp" {
			return got, nil
		}
	}
}

// ClientRow is one conn's counters as the server reported them this second.
// Resyncs and DroppedBytes are cumulative for the life of the connection, so a
// run's total is the last reading and a per-second count is a difference of
// two readings. Stale is the flag at the moment of the reading, not a mark that
// happened this second.
type ClientRow struct {
	Seq           int64  `json:"seq"`
	Role          string `json:"role,omitempty"`
	QueueDepth    int    `json:"queueDepth"`
	QueuedBytes   int    `json:"queuedBytes"`
	Stale         bool   `json:"stale"`
	Resyncs       int64  `json:"resyncs"`
	DroppedBytes  int64  `json:"droppedBytes"`
	FramesWritten int64  `json:"framesWritten"`
}
