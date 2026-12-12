package bench

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestMain lets this test binary double as the rig's producer. A pane runs the
// binary with -soak-produce, which makes it a rate writer instead of a test
// run: the rig needs a program that writes a fixed byte count per second, and
// the test binary is already built and already knows how.
func TestMain(m *testing.M) {
	if ran, err := ProduceMain(os.Args[1:]); ran {
		if err != nil {
			os.Stderr.WriteString(err.Error() + "\n")
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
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

// buildDM builds the dm binary the rig starts its session with. The test runs
// in bench/, so the module root is one level up.
func buildDM(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "dm")
	cmd := exec.Command("go", "build", "-o", bin, ".")
	cmd.Dir = ".."
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build dm: %v\n%s", err, out)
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
