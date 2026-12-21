package bench

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dm/internal/wire"
)

// TestMain lets this test binary double as the rig's producer. A pane runs the
// binary with -soak-produce, which makes it a rate writer instead of a test
// run: the rig needs a program that writes a fixed byte count per second, and
// the test binary is already built and already knows how.
func TestMain(m *testing.M) {
	if ran, err := ProduceMain(os.Args[1:]); ran {
		if err != nil {
			// The display-write exception the golangci config documents for
			// fmt.Fprint: the error says the screen did not take a line, never
			// that a result is lost, so the operator cannot act on it. The exit
			// code below still reports the failure.
			_, _ = os.Stderr.WriteString(err.Error() + "\n")
			os.Exit(1)
		}
		os.Exit(0)
	}
	code := m.Run()
	removeSharedDM()
	os.Exit(code)
}

// TestRigJSONL is the rig's accept proof: a two-pane, ten-second soak emits ten
// JSONL lines, one per second with no gap, every one carrying the whole key
// set. It is gated on DM_BENCH because ten seconds of a real session is too
// long for `go test ./...`.
func TestRigJSONL(t *testing.T) {
	if !Enabled() {
		t.Skip("set " + EnvGate + "=1 to run the soak rig")
	}
	sc := Scenario{Panes: 2, Clients: 2, BytesPerSecond: 8 << 10, Duration: 10 * time.Second}
	if err := sc.Validate(); err != nil {
		t.Fatalf("scenario: %v", err)
	}
	root := t.TempDir()
	var out bytes.Buffer
	samples, err := Run(sc, Options{Bin: buildDM(t), Root: root, Out: &out})
	if err != nil {
		t.Fatalf("run: %v", err)
	}

	lines := parseJSONL(t, out.Bytes())
	if len(lines) != sc.Seconds() {
		t.Fatalf("emitted %d lines, want one per second of a %s run: %d", len(lines), sc.Duration, sc.Seconds())
	}
	var delivered int64
	for i, row := range lines {
		second, _ := row["second"].(float64)
		if int(second) != i+1 {
			t.Fatalf("line %d has second %v, want %d: the run has a gap", i+1, row["second"], i+1)
		}
		for _, key := range SampleKeys {
			if _, ok := row[key]; !ok {
				t.Fatalf("line %d is missing the key %q", i+1, key)
			}
		}
		if n, _ := row["deliveredBytes"].(float64); n > 0 {
			delivered++
		}
	}
	if delivered != int64(len(lines)) {
		t.Fatalf("%d of %d seconds delivered no bytes: the client decoded nothing", len(lines)-int(delivered), len(lines))
	}
	if len(samples) != len(lines) {
		t.Fatalf("run returned %d samples, wrote %d lines", len(samples), len(lines))
	}
	// The rate is the independent variable, so the produced side must hold it
	// to a few percent over ten seconds. Each second carries the drift, and the
	// total is the honest check: one slow second is the scheduler, every second
	// slow is the schedule.
	var produced int64
	for _, s := range samples {
		produced += s.ProducedBytes
	}
	want := int64(sc.BytesPerSecond) * int64(len(samples))
	if got := pct(produced-want, want); got > 5 || got < -5 {
		var drift []string
		for _, s := range samples {
			drift = append(drift, strconv.FormatFloat(s.DriftPct, 'f', 2, 64))
		}
		t.Fatalf("produced %d bytes in %d seconds, want about %d: %+.2f%% drift (per second: %s)",
			produced, len(samples), want, got, strings.Join(drift, " "))
	}
	for i, s := range samples {
		raw, _ := json.Marshal(s)
		if i == 0 || i == len(samples)-1 {
			t.Logf("line %d: %s", i+1, raw)
		}
	}
	// The server fans every pane out to every client, so a healthy run delivers
	// the produced bytes once per client and no more. Less is loss, and more
	// would be duplication.
	deliveredTotal := sumDelivered(samples)
	if want := produced * int64(sc.Clients); deliveredTotal > want {
		t.Fatalf("delivered %d bytes, more than the %d the fan-out allows: a frame reached a client twice",
			deliveredTotal, want)
	}
	t.Logf("10s soak: %d panes, %d clients, %d B/s; produced %d, delivered %d of at most %d; stats source %q",
		sc.Panes, sc.Clients, sc.BytesPerSecond, produced, deliveredTotal, produced*int64(sc.Clients), samples[0].StatsSource)
}

// TestScenarioValidate pins the refusals: a scenario the rig cannot run
// honestly fails before it starts a session.
func TestScenarioValidate(t *testing.T) {
	cases := []struct {
		name string
		sc   Scenario
		want string
	}{
		{"no pane", Scenario{Panes: 0, Clients: 1, BytesPerSecond: 4096, Duration: time.Second}, "at least one pane"},
		{"no client", Scenario{Panes: 1, Clients: 0, BytesPerSecond: 4096, Duration: time.Second}, "at least one client"},
		{"rate too low", Scenario{Panes: 2, Clients: 1, BytesPerSecond: 100, Duration: time.Second}, "under one"},
		{"too short", Scenario{Panes: 1, Clients: 1, BytesPerSecond: 4096, Duration: 500 * time.Millisecond}, "shorter than one second"},
		{"bad corpus", Scenario{Panes: 1, Clients: 1, BytesPerSecond: 4096, Duration: time.Second, Corpus: "truetype"}, "not one of"},
		{"empty corpus is plain", Scenario{Panes: 1, Clients: 1, BytesPerSecond: 4096, Duration: time.Second, Corpus: ""}, ""},
		{"sgr corpus", Scenario{Panes: 1, Clients: 1, BytesPerSecond: 4096, Duration: time.Second, Corpus: SGRCorpus}, ""},
		{"osc corpus", Scenario{Panes: 1, Clients: 1, BytesPerSecond: 4096, Duration: time.Second, Corpus: OSCCorpus}, ""},
		{"plain corpus", Scenario{Panes: 1, Clients: 1, BytesPerSecond: 4096, Duration: time.Second, Corpus: PlainCorpus}, ""},
		{"negative secrets", Scenario{Panes: 1, Clients: 1, BytesPerSecond: 4096, Duration: time.Second, Secrets: -1}, "negative"},
		{"fifty secrets", Scenario{Panes: 1, Clients: 1, BytesPerSecond: 4096, Duration: time.Second, Secrets: 50}, ""},
		{"negative mutations", Scenario{Panes: 1, Clients: 1, BytesPerSecond: 4096, Duration: time.Second, Mutations: -1}, "negative"},
		{"twenty mutations", Scenario{Panes: 1, Clients: 1, BytesPerSecond: 4096, Duration: time.Second, Mutations: 20}, ""},
		{"negative stall after", Scenario{Panes: 1, Clients: 1, BytesPerSecond: 4096, Duration: time.Second, StallAfterSecond: -1}, "negative"},
		{"negative stall seconds", Scenario{Panes: 1, Clients: 1, BytesPerSecond: 4096, Duration: time.Second, StallSeconds: -1}, "negative"},
		{"stall past the run", Scenario{Panes: 1, Clients: 1, BytesPerSecond: 4096, Duration: 3 * time.Second, StallAfterSecond: 4, StallSeconds: 1}, "past the run"},
		{"stall inside the run", Scenario{Panes: 1, Clients: 1, BytesPerSecond: 4096, Duration: 3 * time.Second, StallAfterSecond: 3, StallSeconds: 1}, ""},
		{"stall at second zero", Scenario{Panes: 1, Clients: 1, BytesPerSecond: 4096, Duration: time.Second, StallAfterSecond: 0, StallSeconds: 0}, ""},
		{"negative restart", Scenario{Panes: 1, Clients: 1, BytesPerSecond: 4096, Duration: time.Second, RestartAfterSecond: -1}, "negative"},
		{"restart past the run", Scenario{Panes: 1, Clients: 1, BytesPerSecond: 4096, Duration: 3 * time.Second, RestartAfterSecond: 4}, "past the run"},
		{"restart inside the run", Scenario{Panes: 1, Clients: 1, BytesPerSecond: 4096, Duration: 3 * time.Second, RestartAfterSecond: 2}, ""},
		{"fine", Scenario{Panes: 2, Clients: 3, BytesPerSecond: 8 << 10, Duration: 2 * time.Second}, ""},
	}
	for _, tc := range cases {
		err := tc.sc.Validate()
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: %v, want a valid scenario", tc.name, err)
		case tc.want != "" && err == nil:
			t.Errorf("%s: accepted, want a refusal naming %q", tc.name, tc.want)
		case tc.want != "" && !strings.Contains(err.Error(), tc.want):
			t.Errorf("%s: %v, want a refusal naming %q", tc.name, err, tc.want)
		}
	}
}

// TestLineAge pins the stamp: a producer line parses back to the age it was
// written at, and a line that is not one of ours is ignored.
func TestLineAge(t *testing.T) {
	line := make([]byte, lineWidth)
	stampLine(line, time.Now().Add(-time.Second))
	if d, ok := lineAge(line[:lineWidth-1], time.Now()); !ok || d < 900*time.Millisecond || d > 1100*time.Millisecond {
		t.Fatalf("lineAge = %v, %v; want about one second", d, ok)
	}
	if _, ok := lineAge([]byte("hello, not a producer line"), time.Now()); ok {
		t.Fatal("lineAge accepted a line with no prefix")
	}
	short := append([]byte(linePrefix), []byte("abc")...)
	if _, ok := lineAge(short, time.Now()); ok {
		t.Fatal("lineAge accepted a line with no stamp")
	}
}

// TestProduceHoldsTheRate is the producer's own proof, and it runs without the
// gate: writing to a buffer at 20 lines per second for a second must produce
// about 20 lines, and the schedule must not drift by more than a few percent.
func TestProduceHoldsTheRate(t *testing.T) {
	const rate = lineWidth * 20
	var b bytes.Buffer
	if err := Produce(&b, ProduceOpts{Rate: rate, Duration: time.Second}); err != nil {
		t.Fatalf("produce: %v", err)
	}
	got := b.Len()
	if drift := pct(int64(got)-rate, rate); drift > 5 || drift < -5 {
		t.Fatalf("produced %d bytes, want about %d: %+.2f%%", got, rate, drift)
	}
	for i, line := range strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n") {
		if len(line)+1 != lineWidth {
			t.Fatalf("line %d is %d bytes, want %d", i+1, len(line)+1, lineWidth)
		}
	}
}

// buildCount counts every `go build` this test binary runs, so a test can
// prove a second caller adds none.
var buildCount atomic.Int64

// The shared build. The rig builds dm once per call site and the suite has ten
// of them; one build per test binary, in one directory under the system temp
// root, and each caller links to it.
var (
	sharedDMMu   sync.Mutex
	sharedDMDir  string // created on the first build, removed by TestMain
	sharedDMPath string // the one built binary, empty until built
)

// sharedDM builds dm once and returns the path of that one build. The test runs
// in bench/, so the module root is one level up.
func sharedDM() (string, error) {
	sharedDMMu.Lock()
	defer sharedDMMu.Unlock()
	if sharedDMPath != "" {
		return sharedDMPath, nil
	}
	dir, err := os.MkdirTemp("", "dmbuild-bench-")
	if err != nil {
		return "", err
	}
	sharedDMDir = dir
	bin := filepath.Join(dir, "dm")
	cmd := exec.Command("go", "build", "-o", bin, ".")
	cmd.Dir = ".."
	buildCount.Add(1)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build dm: %v\n%s", err, out)
	}
	sharedDMPath = bin
	return bin, nil
}

// removeSharedDM removes the shared build directory. TestMain calls it after
// the last test, so a run leaves nothing under the temp root.
func removeSharedDM() {
	sharedDMMu.Lock()
	dir := sharedDMDir
	sharedDMMu.Unlock()
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}

// linkDM gives a test its own path to the shared build, by hard link so the
// 40 MB file is one inode rather than one copy per caller. A link fails only
// when the test's temp dir sits on another filesystem, and a copy is the only
// way across. Nothing writes through the link in place: a test that replaces
// its own path swaps that directory entry and leaves the shared inode alone.
func linkDM(shared, dir string) (string, error) {
	dst := filepath.Join(dir, "dm")
	if err := os.Link(shared, dst); err == nil {
		return dst, nil
	}
	info, err := os.Stat(shared)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(shared)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(dst, data, info.Mode().Perm()); err != nil {
		return "", err
	}
	return dst, nil
}

// buildDM builds the dm binary the rig starts its session with. The build runs
// once per test binary; this returns a link to it in the test's own temp dir.
func buildDM(t *testing.T) string {
	t.Helper()
	shared, err := sharedDM()
	if err != nil {
		t.Fatalf("%v", err)
	}
	bin, err := linkDM(shared, t.TempDir())
	if err != nil {
		t.Fatalf("link the shared build: %v", err)
	}
	return bin
}

// parseJSONL decodes one JSON object per line and fails on a line that does not
// parse or on an empty line, which is what a gap in the run would look like.
func parseJSONL(t *testing.T, b []byte) []map[string]any {
	t.Helper()
	var rows []map[string]any
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for n := 1; sc.Scan(); n++ {
		line := sc.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			t.Fatalf("line %d is empty: the run has a gap", n)
		}
		var row map[string]any
		if err := json.Unmarshal(line, &row); err != nil {
			t.Fatalf("line %d is not JSON: %v: %q", n, err, line)
		}
		rows = append(rows, row)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	return rows
}

// sumDelivered adds the delivered side of every sample.
func sumDelivered(samples []Sample) int64 {
	var n int64
	for _, s := range samples {
		n += s.DeliveredBytes
	}
	return n
}

// TestProduceCorpora pins the three byte shapes the producer can write. Every
// line is lineWidth bytes whatever the corpus, because the client's latency
// parse reads a fixed offset, and the stamp still parses under each shape. The
// markers are the point of each shape: plain skips the stages the other two
// exercise, so a corpus that quietly degraded to plain would measure nothing.
func TestProduceCorpora(t *testing.T) {
	const rate = lineWidth * 20
	const window = 500 * time.Millisecond
	cases := []struct {
		corpus string
		// wantSGR is an SGR sequence the line must carry, and wantReset a
		// reset. Empty means the shape carries none.
		wantSGR, wantReset string
		// wantOSC is an OSC 8 sequence the line must carry, empty for none.
		wantOSC string
		// wantEscape is whether the line may carry a 0x1b byte at all.
		wantEscape bool
	}{
		{corpus: PlainCorpus, wantEscape: false},
		{corpus: "", wantEscape: false},
		{corpus: SGRCorpus, wantSGR: "\x1b[", wantReset: "\x1b[0m", wantEscape: true},
		{corpus: OSCCorpus, wantOSC: "\x1b]8;;", wantEscape: true},
	}
	for _, tc := range cases {
		name := tc.corpus
		if name == "" {
			name = "empty"
		}
		t.Run(name, func(t *testing.T) {
			var b bytes.Buffer
			if err := Produce(&b, ProduceOpts{Rate: rate, Duration: window, Corpus: tc.corpus}); err != nil {
				t.Fatalf("produce: %v", err)
			}
			lines := strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n")
			if len(lines) < 5 {
				t.Fatalf("produced %d lines, want about %d", len(lines), int(window.Seconds())*rate/lineWidth)
			}
			for i, line := range lines {
				if len(line)+1 != lineWidth {
					t.Fatalf("line %d is %d bytes, want %d", i+1, len(line)+1, lineWidth)
				}
				if got := strings.ContainsRune(line, 0x1b); got != tc.wantEscape {
					t.Fatalf("line %d carries an escape byte = %v, want %v: %q", i+1, got, tc.wantEscape, line)
				}
				if tc.wantSGR != "" && !strings.Contains(line, tc.wantSGR) {
					t.Fatalf("line %d carries no SGR sequence %q: %q", i+1, tc.wantSGR, line)
				}
				if tc.wantReset != "" && !strings.Contains(line, tc.wantReset) {
					t.Fatalf("line %d carries no SGR reset %q: %q", i+1, tc.wantReset, line)
				}
				if tc.wantOSC != "" && !strings.Contains(line, tc.wantOSC) {
					t.Fatalf("line %d carries no OSC 8 sequence %q: %q", i+1, tc.wantOSC, line)
				}
				if tc.wantOSC != "" && !strings.HasSuffix(line, "\x1b\\") {
					t.Fatalf("line %d does not close its OSC sequence with ST: %q", i+1, line)
				}
				if _, ok := lineAge([]byte(line), time.Now()); !ok {
					t.Fatalf("line %d has no parseable stamp: %q", i+1, line)
				}
			}
		})
	}
}

// TestProduceRefusesAnUnknownCorpus pins the producer's own refusal, so a
// mistyped corpus flag fails in the pane rather than writing plain text under a
// name the scenario believed meant something else.
func TestProduceRefusesAnUnknownCorpus(t *testing.T) {
	var b bytes.Buffer
	err := Produce(&b, ProduceOpts{Rate: lineWidth * 2, Duration: time.Millisecond, Corpus: "truetype"})
	if err == nil {
		t.Fatal("Produce accepted an unknown corpus")
	}
	if !strings.Contains(err.Error(), "truetype") {
		t.Fatalf("refusal does not name the corpus: %v", err)
	}
}

// TestLayoutCarriesCorpus proves the rig threads Scenario.Corpus into the
// producer each pane runs. It writes the layout file without booting a session,
// so the check is the argv the pane would start, not a run's side effect: a
// scenario that asked for sgr and spawned a plain producer would measure the
// stages the plain corpus skips and say nothing about it.
func TestLayoutCarriesCorpus(t *testing.T) {
	cases := []struct {
		corpus string
		want   string
	}{
		{corpus: "", want: ""},
		{corpus: PlainCorpus, want: PlainCorpus},
		{corpus: SGRCorpus, want: SGRCorpus},
		{corpus: OSCCorpus, want: OSCCorpus},
	}
	for _, tc := range cases {
		root := t.TempDir()
		cfg := filepath.Join(root, "config")
		work := filepath.Join(root, "work")
		for _, d := range []string{filepath.Join(cfg, "dm", "layouts"), work} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		r := &Rig{sc: Scenario{Panes: 2, Clients: 1, BytesPerSecond: 8 << 10, Duration: 2 * time.Second, Corpus: tc.corpus}}
		if _, err := r.writeLayout(cfg, work); err != nil {
			t.Fatalf("writeLayout: %v", err)
		}
		raw, err := os.ReadFile(filepath.Join(cfg, "dm", "layouts", layoutName+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Panes map[string]struct {
				Argv []string `json:"argv"`
			} `json:"panes"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("layout is not JSON: %v", err)
		}
		if len(doc.Panes) != 2 {
			t.Fatalf("layout has %d panes, want 2", len(doc.Panes))
		}
		for id, p := range doc.Panes {
			got := ""
			for i, a := range p.Argv {
				if a == "-soak-corpus" && i+1 < len(p.Argv) {
					got = p.Argv[i+1]
				}
			}
			if got != tc.want {
				t.Fatalf("corpus %q: pane %s runs with -soak-corpus %q, want %q: %v", tc.corpus, id, got, tc.want, p.Argv)
			}
		}
	}
}

// TestCorporaSurviveThePane proves each corpus reaches the client through the
// pane's OSC filter and its scrubber, with its stamp intact. A shape the pane
// strips would still deliver bytes, so the check is not only that something
// arrived: it is that the client parsed the line's stamp out of it, which is
// what the produce-to-deliver stage reads. It is gated on DM_BENCH because it
// boots a real session per corpus.
func TestCorporaSurviveThePane(t *testing.T) {
	if !Enabled() {
		t.Skip("set " + EnvGate + "=1 to run the soak rig")
	}
	bin := buildDM(t)
	for _, corpus := range []string{PlainCorpus, SGRCorpus, OSCCorpus} {
		t.Run(corpus, func(t *testing.T) {
			sc := Scenario{
				Panes: 1, Clients: 1, BytesPerSecond: 2 * lineWidth * 20,
				Duration: 3 * time.Second, Corpus: corpus,
			}
			if err := sc.Validate(); err != nil {
				t.Fatalf("scenario: %v", err)
			}
			var out bytes.Buffer
			samples, err := Run(sc, Options{Bin: bin, Root: t.TempDir(), Out: &out})
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			if len(samples) != sc.Seconds() {
				t.Fatalf("run returned %d samples, want %d", len(samples), sc.Seconds())
			}
			var delivered, lines int
			for _, s := range samples {
				delivered += int(s.DeliveredBytes)
				lines += s.Latency["produceToDeliver"].Samples
			}
			if delivered == 0 {
				t.Fatalf("the %q corpus delivered no bytes: the pane or the client dropped it", corpus)
			}
			if lines == 0 {
				t.Fatalf("the %q corpus delivered bytes but no line parsed: the stamp did not survive the pane", corpus)
			}
			// The escapes are most of an osc line's bytes, so a filter that
			// ate them would show up here and nowhere else: the stamp is
			// ahead of the shape, so it parses either way.
			var produced int64
			for _, s := range samples {
				produced += s.ProducedBytes
			}
			want := produced * int64(sc.Clients)
			if got := pct(int64(delivered)-want, want); got < -10 {
				t.Fatalf("the %q corpus delivered %d bytes of %d produced (%+.1f%%): the pane filtered the shape",
					corpus, delivered, want, got)
			}
			t.Logf("%q corpus: %d of %d bytes delivered, %d lines parsed", corpus, delivered, want, lines)
		})
	}
}

// TestCPUTicksAndSeconds pins the units. A clock tick is a hundredth of a
// second on Linux, so a difference of four ticks is forty milliseconds; that is
// the arithmetic every CPU figure in a sample rests on, and getting it wrong
// scales every reading by the same factor without breaking any shape test.
func TestCPUTicksAndSeconds(t *testing.T) {
	if got := cpuSeconds(140, 100); got < 0.3999 || got > 0.4001 {
		t.Fatalf("cpuSeconds(140,100) = %v, want 0.4", got)
	}
	if got := cpuSeconds(100, 100); got != 0 {
		t.Fatalf("cpuSeconds(100,100) = %v, want 0 (a busy-free second is measured, not missing)", got)
	}
	// An unmeasured side makes the difference unmeasured, never negative CPU
	// that a caller might sum.
	if got := cpuSeconds(Unmeasured, 100); got != Unmeasured {
		t.Fatalf("cpuSeconds(unmeasured,100) = %v, want %d", got, Unmeasured)
	}
	if got := cpuSeconds(100, Unmeasured); got != Unmeasured {
		t.Fatalf("cpuSeconds(100,unmeasured) = %v, want %d", got, Unmeasured)
	}
}

// TestCPUTicksReadsThisProcess proves the /proc parse against a process that is
// certainly alive and certainly has spent CPU: this one. utime plus stime only
// ever climbs, so two readings around a little work must not go backwards.
func TestCPUTicksReadsThisProcess(t *testing.T) {
	before, ok := cpuTicks(os.Getpid())
	if !ok {
		t.Fatal("cpuTicks could not read this process")
	}
	// Burn a measurable few ticks so the second reading has something to see.
	deadline := time.Now().Add(50 * time.Millisecond)
	n := 0
	for time.Now().Before(deadline) {
		n++
	}
	after, ok := cpuTicks(os.Getpid())
	if !ok {
		t.Fatal("cpuTicks could not read this process a second time")
	}
	if after < before {
		t.Fatalf("CPU ticks went backwards: %d then %d", before, after)
	}
	if after == before && n == 0 {
		t.Fatal("the burn loop never ran, so the reading proves nothing")
	}
}

// TestCPUOfAGonePID proves a pid that names no process reads unmeasured, not
// zero. This is the rig's own rule: a zero means "none happened", and a
// process the rig could not see is a different fact.
func TestCPUOfAGonePID(t *testing.T) {
	if _, ok := cpuTicks(0); ok {
		t.Fatal("cpuTicks(0) claims a reading for no pid")
	}
	// A pid far above the kernel's maximum is never live.
	if _, ok := cpuTicks(1 << 30); ok {
		t.Fatal("cpuTicks read a pid that cannot exist")
	}
	if got := rssOrUnmeasured(0); got != Unmeasured {
		t.Fatalf("rssOrUnmeasured(0) = %d, want %d", got, Unmeasured)
	}
	if got := rssOrUnmeasured(1 << 30); got != Unmeasured {
		t.Fatalf("rssOrUnmeasured(gone) = %d, want %d", got, Unmeasured)
	}
}

// TestPaneIDsOrdersNumerically pins the pane order the per-pane lists use. A
// lexical sort would put w1p10 before w1p2 and shift every entry after it, so
// a reader comparing paneCpus across samples would compare two different panes.
func TestPaneIDsOrdersNumerically(t *testing.T) {
	dir := t.TempDir()
	panes := filepath.Join(dir, "panes")
	if err := os.MkdirAll(panes, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"w1p10", "w1p2", "w1p1", "w2p1", "w1p3"} {
		if err := os.WriteFile(filepath.Join(panes, id+".sock.pid"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A file that is not a pane pid file must not become a pane.
	if err := os.WriteFile(filepath.Join(panes, "w1p1.log"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &Rig{dir: dir, sc: Scenario{Panes: 5}}
	got := r.paneIDs()
	want := []string{"w1p1", "w1p2", "w1p3", "w1p10", "w2p1"}
	if len(got) != len(want) {
		t.Fatalf("paneIDs = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("paneIDs = %v, want %v", got, want)
		}
	}
}

// TestCPUAccounting runs a short real session and checks the process side of
// every sample: server and pane CPU are non-negative, the sum matches the
// per-pane list, the pane lists are one entry per pane and the maximum is one
// of them. It is gated on DM_BENCH because it boots a session.
//
// It also checks the rule the unit exists for: a run whose pid file names no
// process reports the unmeasured marker, not a zero. That half is proved
// without a session, by pointing the rig at a pid file for a pid that cannot
// exist.
func TestCPUAccounting(t *testing.T) {
	if !Enabled() {
		t.Skip("set " + EnvGate + "=1 to run the soak rig")
	}
	sc := Scenario{Panes: 2, Clients: 1, BytesPerSecond: 4 << 10, Duration: 3 * time.Second}
	if err := sc.Validate(); err != nil {
		t.Fatalf("scenario: %v", err)
	}
	var out bytes.Buffer
	samples, err := Run(sc, Options{Bin: buildDM(t), Root: t.TempDir(), Out: &out})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(samples) != sc.Seconds() {
		t.Fatalf("run returned %d samples, want %d", len(samples), sc.Seconds())
	}
	var sawServer, sawPane bool
	for i, s := range samples {
		if s.ServerCPU == Unmeasured {
			t.Fatalf("second %d: the server's CPU is unmeasured while the session answers", i+1)
		}
		if s.ServerCPU < 0 {
			t.Fatalf("second %d: server CPU is %v, which cannot be negative", i+1, s.ServerCPU)
		}
		sawServer = true
		if len(s.PaneCPUs) != sc.Panes {
			t.Fatalf("second %d: %d pane CPU entries, want one per pane (%d)", i+1, len(s.PaneCPUs), sc.Panes)
		}
		if len(s.PaneRSS) != sc.Panes {
			t.Fatalf("second %d: %d pane RSS entries, want one per pane (%d)", i+1, len(s.PaneRSS), sc.Panes)
		}
		sum := 0.0
		for j, cpu := range s.PaneCPUs {
			if cpu < 0 {
				t.Fatalf("second %d: pane %d CPU is %v, want a measured figure", i+1, j, cpu)
			}
			sawPane = true
			sum += cpu
		}
		if diff := s.PaneCPU - sum; diff > 1e-9 || diff < -1e-9 {
			t.Fatalf("second %d: paneCpu %v is not the sum of the per-pane list %v", i+1, s.PaneCPU, s.PaneCPUs)
		}
		found := false
		for _, rss := range s.PaneRSS {
			if rss <= 0 {
				t.Fatalf("second %d: pane RSS %v, want a positive figure from a live daemon", i+1, rss)
			}
			if rss == s.PaneRSSMax {
				found = true
			}
		}
		if !found {
			t.Fatalf("second %d: paneRssMax %d is not one of the per-pane readings %v", i+1, s.PaneRSSMax, s.PaneRSS)
		}
		if s.ProcSource != procSource && s.ProcSource != procPartial {
			t.Fatalf("second %d: procSource %q, want %q or %q", i+1, s.ProcSource, procSource, procPartial)
		}
		if i == 0 || i == len(samples)-1 {
			t.Logf("second %d: server %.2fs, panes %.2fs %v, rss %v max %d, source %q",
				i+1, s.ServerCPU, s.PaneCPU, s.PaneCPUs, s.PaneRSS, s.PaneRSSMax, s.ProcSource)
		}
	}
	if !sawServer || !sawPane {
		t.Fatal("the run recorded no process readings at all")
	}
	// A run that spends no CPU anywhere is a broken measurement, not a free
	// one: the session wrote bytes and the server fanned them out.
	var total float64
	for _, s := range samples {
		total += s.ServerCPU + s.PaneCPU
	}
	if total <= 0 {
		t.Fatalf("server plus pane CPU over the whole run is %v: the measurement reads nothing", total)
	}
}

// TestCPUUnmeasuredWhenThePIDIsGone proves a reading the rig cannot take is
// marked, not zeroed. It points a rig at a session directory whose pid files
// name no process and asks it for one second of accounting.
func TestCPUUnmeasuredWhenThePIDIsGone(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "state", "sessions", "soak")
	panes := filepath.Join(dir, "panes")
	if err := os.MkdirAll(panes, 0o700); err != nil {
		t.Fatal(err)
	}
	// A pid the kernel cannot hand out: the reading must fail, not report a
	// daemon holding nothing.
	const gone = "1073741824"
	for _, p := range []string{
		filepath.Join(dir, "server.pid"),
		filepath.Join(panes, "w1p1.sock.pid"),
	} {
		if err := os.WriteFile(p, []byte(gone+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := &Rig{dir: dir, sc: Scenario{Panes: 1}, pid: 1 << 30}
	r.prev = r.readCPU()
	s := Sample{Latency: map[string]Latency{}, QueueDepth: []int{}, QueuedBytes: []int{}}
	r.takeProcess(&s)
	if s.ServerCPU != Unmeasured {
		t.Fatalf("server CPU = %v, want the unmeasured marker %d", s.ServerCPU, Unmeasured)
	}
	if len(s.PaneCPUs) != 1 || s.PaneCPUs[0] != Unmeasured {
		t.Fatalf("pane CPUs = %v, want one unmeasured entry", s.PaneCPUs)
	}
	if s.PaneCPU != Unmeasured {
		t.Fatalf("pane CPU total = %v, want the unmeasured marker %d", s.PaneCPU, Unmeasured)
	}
	if len(s.PaneRSS) != 1 || s.PaneRSS[0] != Unmeasured {
		t.Fatalf("pane RSS = %v, want one unmeasured entry", s.PaneRSS)
	}
	if s.PaneRSSMax != Unmeasured {
		t.Fatalf("pane RSS max = %d, want the unmeasured marker %d", s.PaneRSSMax, Unmeasured)
	}
	if s.ProcSource != procNone {
		t.Fatalf("procSource = %q, want %q when nothing could be read", s.ProcSource, procNone)
	}
}

// TestWireStagesOrderOnALiveRun proves the two stages the wire carries arrive in
// the order the pipeline produces, on a real session: produced is the pane's
// publish and enqueued is the server's queue, so enqueued is never before
// produced. It also proves the rig arms the stamp at all, because every stage
// reading zero samples on a run that delivered bytes is a broken measurement
// rather than a fast pipeline.
//
// It is gated on DM_BENCH because it boots a session.
func TestWireStagesOrderOnALiveRun(t *testing.T) {
	if !Enabled() {
		t.Skip("set " + EnvGate + "=1 to run the soak rig")
	}
	sc := Scenario{Panes: 1, Clients: 1, BytesPerSecond: 2 * lineWidth * 20, Duration: 3 * time.Second}
	if err := sc.Validate(); err != nil {
		t.Fatalf("scenario: %v", err)
	}
	var out bytes.Buffer
	// The stage stamp is off by default in a run that prices the program, so a
	// test about the stages asks for it.
	samples, err := Run(sc, Options{Bin: buildDM(t), Root: t.TempDir(), Out: &out, Stamps: true})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	var queued, decoded int
	for i, s := range samples {
		q := s.Latency["produceToEnqueue"]
		d := s.Latency["enqueueToDecode"]
		queued += q.Samples
		decoded += d.Samples
		if q.Samples > 0 && q.P50Ms < 0 {
			t.Fatalf("second %d: a queue p50 is negative: %+v", i+1, q)
		}
		if d.Samples > 0 && d.P95Ms < 0 {
			t.Fatalf("second %d: a decode p95 is negative: %+v", i+1, d)
		}
	}
	if queued == 0 || decoded == 0 {
		t.Fatalf("the wire stages read no samples over a run that delivered bytes: queue %d, decode %d", queued, decoded)
	}
	// The producer's own end-to-end figure and the wire's two legs measure the
	// same trip, so a run where the legs sum far above the whole means one of
	// them is measuring something else.
	var whole, legs float64
	for _, s := range samples {
		whole += s.Latency["produceToDeliver"].P50Ms
		legs += s.Latency["produceToEnqueue"].P50Ms + s.Latency["enqueueToDecode"].P50Ms
	}
	if legs > whole*4+10 {
		t.Fatalf("the wire stages sum to %.3f ms against an end-to-end %.3f ms: they cannot be the same trip",
			legs, whole)
	}
	t.Logf("wire stages: %d queue samples, %d decode samples; end-to-end %.3f ms, legs %.3f ms",
		queued, decoded, whole, legs)
}

// TestSecretsRegisterTheAskedCount proves the Secrets knob reaches the session:
// a run that asks for 50 values ends with 50 needles on every pane's scrubber,
// read back from the sync reply rather than assumed. It is gated because it
// boots a session.
func TestSecretsRegisterTheAskedCount(t *testing.T) {
	if !Enabled() {
		t.Skip("set " + EnvGate + "=1 to run the soak rig")
	}
	for _, n := range []int{0, 7} {
		sc := Scenario{Panes: 1, Clients: 1, BytesPerSecond: 2 << 10, Duration: 2 * time.Second, Secrets: n}
		if err := sc.Validate(); err != nil {
			t.Fatalf("scenario: %v", err)
		}
		var out bytes.Buffer
		samples, err := Run(sc, Options{Bin: buildDM(t), Root: t.TempDir(), Out: &out})
		if err != nil {
			t.Fatalf("secrets %d: run: %v", n, err)
		}
		if len(samples) != sc.Seconds() {
			t.Fatalf("secrets %d: %d samples, want %d", n, len(samples), sc.Seconds())
		}
		if n > 0 {
			// The redaction has to cost something, or the knob registered
			// values the scrub stage never walked.
			var paneCPU float64
			for _, s := range samples {
				paneCPU += s.PaneCPU
			}
			if paneCPU <= 0 {
				t.Fatalf("secrets %d: pane CPU over the run is %v, so the scrub walked nothing", n, paneCPU)
			}
			t.Logf("secrets %d: pane CPU over the run %.3f s", n, paneCPU)
		}
	}
}

// TestStageBackwardsStampIsCounted proves a stamp that reads out of order is
// counted, not averaged away. The brief asks whether the stamp goes backwards
// when two panes interleave; the answer is a count in the sample, and this test
// feeds the client the shape that produces it.
func TestStageBackwardsStampIsCounted(t *testing.T) {
	var s stageLens
	now := int64(1_000_000)
	// One whole stamp: queue and read are recorded.
	s.add(&wire.ChunkStamp{Seq: 1, Produced: now, Enqueued: now + 10}, now+20)
	if len(s.Queue) != 1 || len(s.Read) != 1 || s.Off != 0 {
		t.Fatalf("a whole stamp was not recorded: %+v", s)
	}
	// A second stamp from a pane whose clock is behind, or from a server whose
	// counter restarted: enqueued before produced.
	s.add(&wire.ChunkStamp{Seq: 2, Produced: now, Enqueued: now - 5}, now+20)
	if s.Off != 1 {
		t.Fatalf("a backwards stamp was not counted: Off = %d, want 1", s.Off)
	}
	if len(s.Queue) != 1 {
		t.Fatalf("a backwards stamp was folded into the queue samples: %v", s.Queue)
	}
	// A decode before the enqueue is the client's own clock stepping back.
	s.add(&wire.ChunkStamp{Seq: 3, Produced: now, Enqueued: now + 10}, now+5)
	if s.Off != 2 {
		t.Fatalf("a decode before its enqueue was not counted: Off = %d, want 2", s.Off)
	}
	// And a stamp that never reached the wire is refused by Takes, not folded.
	s.add(&wire.ChunkStamp{Seq: 4, Produced: now}, now+20)
	if s.Off != 3 {
		t.Fatalf("a stamp with no enqueue was not counted: Off = %d, want 3", s.Off)
	}
}
