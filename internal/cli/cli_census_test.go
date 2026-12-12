package cli

// The census verb against a fake pane socket: the measured rate, the at-cap
// report, the stopped row and the empty table. Each test builds its own
// DM_STATE, because the verb resolves the session tree per call the way every
// other verb does.

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"dm/internal/clidoc"
	"dm/internal/paths"
	"dm/internal/wire"
)

// censusPaneSet is a fake pane daemon set: one unix socket per pane id,
// answering replay the way a real pane does, so the verb is proved against the
// wire contract and not against a mock of itself.
type censusPaneSet struct {
	mu sync.Mutex
	// produced is the pane's stream length, which the refusal names.
	produced map[string]int64
	// held is the newest bytes the ring keeps, at most the ring's budget.
	held map[string][]byte
	// grow is the bytes each pane produces per read, so the second read sees a
	// real difference instead of a constant.
	grow  map[string]int
	reads map[string]int
}

func newCensusPaneSet(t *testing.T, root, session string, ids []string) *censusPaneSet {
	t.Helper()
	cs := &censusPaneSet{
		produced: map[string]int64{}, held: map[string][]byte{},
		grow: map[string]int{}, reads: map[string]int{},
	}
	dir := filepath.Dir(paths.PaneSockAt(root, session, ids[0]))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		sock := paths.PaneSockAt(root, session, id)
		_ = os.Remove(sock)
		ln, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go cs.serve(ln, id)
	}
	return cs
}

// serve answers one pane's replay requests. A request past the ring is refused
// with the range line a real pane writes. A request inside the range answers
// the bytes from that offset, and clamps when the offset is older than the
// oldest byte the ring still holds.
func (cs *censusPaneSet) serve(ln net.Listener, id string) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			defer func() { _ = c.Close() }()
			for {
				m, err := wire.ReadMsg(c)
				if err != nil {
					return
				}
				if m.Action != "replay" {
					continue
				}
				cs.mu.Lock()
				// Every read after the first grows the stream, so a measured
				// window sees a real rate.
				cs.reads[id]++
				if cs.reads[id] > 1 && cs.grow[id] > 0 {
					cs.produced[id] += int64(cs.grow[id])
					cs.held[id] = append(cs.held[id], make([]byte, cs.grow[id])...)
				}
				produced := cs.produced[id]
				ring := cs.held[id]
				cs.mu.Unlock()
				oldest := produced - int64(len(ring))
				if m.Offset == nil {
					_ = wire.WriteMsg(c, wire.Msg{Type: "replay", Data: ring})
					continue
				}
				if int64(*m.Offset) > produced {
					_ = wire.WriteMsg(c, wire.Msg{Type: "resp", ID: m.ID,
						Error: censusRefusal(*m.Offset, oldest, produced)})
					continue
				}
				from := int64(*m.Offset)
				clamped := from < oldest
				if clamped {
					from = oldest
				}
				data := ring[from-oldest:]
				_ = wire.WriteMsg(c, wire.Msg{Type: "replay", ID: m.ID, Data: data,
					Range: &wire.ReplayRange{Offset: int(from), Bytes: len(data), Clamped: clamped}})
			}
		}(c)
	}
}

// censusRefusal is the line a real pane writes for an offset past its ring.
func censusRefusal(offset int, oldest, produced int64) string {
	return "offset " + strconv.Itoa(offset) + " is past the ring, which holds bytes [" +
		strconv.FormatInt(oldest, 10) + ", " + strconv.FormatInt(produced, 10) + ")"
}

// censusStateFile writes a session's state.json in the shape census reads.
func censusStateFile(t *testing.T, root, session string, panes map[string]string, workspaces, windows int) {
	t.Helper()
	if err := os.MkdirAll(paths.SessionDirAt(root, session), 0o700); err != nil {
		t.Fatal(err)
	}
	wsList := make([]map[string]any, 0, workspaces)
	for i := 0; i < workspaces; i++ {
		win := []map[string]any{}
		if i == 0 {
			for j := 0; j < windows; j++ {
				win = append(win, map[string]any{"id": "w" + strconv.Itoa(j+1)})
			}
		}
		wsList = append(wsList, map[string]any{"id": "s" + strconv.Itoa(i+1), "windows": win})
	}
	panesJSON := map[string]any{}
	for id, shell := range panes {
		panesJSON[id] = map[string]any{"shell": shell}
	}
	b, err := json.Marshal(map[string]any{"name": session, "workspaces": wsList, "panes": panesJSON})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.StatePathAt(root, session), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// censusRun runs the verb and returns what it printed.
func censusRun(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var err error
	out := captureStdout(t, func() { err = Run(append([]string{"census"}, args...)) })
	return out, err
}

// censusRowLine is the table line that starts with the name.
func censusRowLine(out, name string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, name+" ") {
			return line
		}
	}
	return ""
}

// censusCell is one cell of a printed row, split on the table's two-space gap.
func censusCell(line string, i int) string {
	parts := strings.Split(strings.TrimSpace(line), "  ")
	parts = censusSqueeze(parts)
	if i >= len(parts) {
		return ""
	}
	return strings.TrimSpace(parts[i])
}

// censusSqueeze drops the empty parts a wider gap between two short cells
// leaves behind, so a cell index survives a column that grew.
func censusSqueeze(in []string) []string {
	out := in[:0]
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// TestCensusStoppedSessionIsARow proves a stopped session answers a row and
// never an error, and that its counts come from its state file.
func TestCensusStoppedSessionIsARow(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	censusStateFile(t, root, "gone", map[string]string{"w1p1": "/bin/zsh", "w1p2": "/bin/zsh"}, 2, 3)
	out, err := censusRun(t)
	if err != nil {
		t.Fatalf("dm census = %v", err)
	}
	row := censusRowLine(out, "gone")
	if row == "" {
		t.Fatalf("the table carries no gone row:\n%s", out)
	}
	if got := censusCell(row, 1); got != "stopped" {
		t.Errorf("state = %q, want stopped", got)
	}
	if got := censusCell(row, 2); got != "2" {
		t.Errorf("panes = %q, want 2", got)
	}
	if got := censusCell(row, 3); got != "3" {
		t.Errorf("windows = %q, want 3", got)
	}
	if got := censusCell(row, 4); got != "2" {
		t.Errorf("workspaces = %q, want 2", got)
	}
	if got := censusCell(row, 5); got != "0" {
		t.Errorf("clients = %q, want 0 for a stopped session", got)
	}
}

// TestCensusNoStateDirectoryIsAnEmptyTable proves a missing state tree answers
// "no sessions" and a nil error, which is the exit-0 case the brief names.
func TestCensusNoStateDirectoryIsAnEmptyTable(t *testing.T) {
	t.Setenv("DM_STATE", filepath.Join(t.TempDir(), "absent"))
	out, err := censusRun(t)
	if err != nil {
		t.Fatalf("dm census = %v, want no error", err)
	}
	if !strings.Contains(out, "no sessions") {
		t.Fatalf("an empty tree printed:\n%s", out)
	}
	raw, err := censusRun(t, "--json")
	if err != nil {
		t.Fatalf("dm census --json = %v", err)
	}
	var rep censusReport
	if err := json.Unmarshal([]byte(raw), &rep); err != nil {
		t.Fatalf("--json does not parse: %v\n%s", err, raw)
	}
	if len(rep.Rows) != 0 {
		t.Errorf("an empty tree answered %d rows", len(rep.Rows))
	}
}

// TestCensusSpanIsTheMeasuredCount proves the span read: the reply carries the
// bytes produced since the stored offset, so its length is the count.
func TestCensusSpanIsTheMeasuredCount(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	set := newCensusPaneSet(t, root, "s", []string{"w1p1"})
	// The pane has run to 2148 bytes and its ring holds all of them.
	set.produced["w1p1"] = 2148
	set.held["w1p1"] = make([]byte, 2148)

	sock := paths.PaneSockAt(root, "s", "w1p1")
	bytes, clamped, err := censusSpan(sock, 100)
	if err != nil {
		t.Fatalf("censusSpan = %v", err)
	}
	if clamped {
		t.Fatal("a start inside the ring reported a clamp")
	}
	if bytes != 2048 {
		t.Fatalf("censusSpan = %d bytes, want 2048", bytes)
	}
}

// TestCensusSpanReportsAtCap proves a pane that produced more than its whole
// ring inside the window reports at-cap instead of a wrong rate: the pane
// clamps the stored start, and the clamp is the report.
func TestCensusSpanReportsAtCap(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	set := newCensusPaneSet(t, root, "s", []string{"w1p1"})
	// The pane has run to 1 MiB but keeps only 64 bytes of it.
	set.produced["w1p1"] = 1 << 20
	set.held["w1p1"] = make([]byte, 64)
	set.grow["w1p1"] = 4096

	sock := paths.PaneSockAt(root, "s", "w1p1")
	_, clamped, err := censusSpan(sock, 1<<19)
	if err != nil {
		t.Fatalf("censusSpan = %v", err)
	}
	if !clamped {
		t.Fatal("a start older than the ring did not report a clamp")
	}
}

// TestCensusEndReadsTheProducedCount proves the endpoint read: a request past
// the ring is refused, and the refusal's range is where the stream ends.
func TestCensusEndReadsTheProducedCount(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	set := newCensusPaneSet(t, root, "s", []string{"w1p1"})
	set.produced["w1p1"] = 4096
	set.held["w1p1"] = make([]byte, 512)
	end, oldest, err := censusEnd(paths.PaneSockAt(root, "s", "w1p1"))
	if err != nil {
		t.Fatalf("censusEnd = %v", err)
	}
	if end != 4096 {
		t.Fatalf("censusEnd end = %d, want 4096", end)
	}
	if oldest != 3584 {
		t.Fatalf("censusEnd oldest = %d, want 3584", oldest)
	}
}

// TestCensusRateIsMeasuredOverTheWindow proves the verb's own path: a live
// session's pane produces a known number of bytes inside the window, and the
// row reports a rate from that difference.
func TestCensusRateIsMeasuredOverTheWindow(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	censusStateFile(t, root, "live", map[string]string{"w1p1": "/bin/zsh"}, 1, 1)
	set := newCensusPaneSet(t, root, "live", []string{"w1p1"})
	set.grow["w1p1"] = 2048
	// A live session answers its server socket with the snapshot that names
	// its panes.
	fakeListServer(t, root, "live", []string{"w1p1"})

	raw, err := censusRun(t, "--json")
	if err != nil {
		t.Fatalf("dm census --json = %v", err)
	}
	var rep censusReport
	if err := json.Unmarshal([]byte(raw), &rep); err != nil {
		t.Fatalf("--json does not parse: %v\n%s", err, raw)
	}
	if len(rep.Rows) != 1 {
		t.Fatalf("the report carries %d rows, want 1", len(rep.Rows))
	}
	row := rep.Rows[0]
	if row.MeasuredPanes != 1 || len(row.Detail) != 1 {
		t.Fatalf("measured %d of %d panes", row.MeasuredPanes, len(row.Detail))
	}
	p := row.Detail[0]
	if !p.Measured || p.RateAtCap {
		t.Fatalf("the pane answered measured=%v rate-at-cap=%v", p.Measured, p.RateAtCap)
	}
	// The window is one second, so the rate is the byte count over roughly one
	// second: wide bounds keep the assertion honest about scheduling.
	if p.Rate < 1024 || p.Rate > 4096 {
		t.Fatalf("the pane answered %d B/s for 2048 bytes in a one second window", p.Rate)
	}
	if row.RatePerPane != p.Rate {
		t.Errorf("the row's per-pane rate %d does not match the pane's %d", row.RatePerPane, p.Rate)
	}
}

// fakeListServer answers the session socket's list action with the snapshot
// that names these panes, so the verb sees a live session.
func fakeListServer(t *testing.T, root, session string, ids []string) {
	t.Helper()
	sock := paths.ServerSockAt(root, session)
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	res := map[string]any{"snapshot": map[string]any{"session": session, "panes": []any{}, "all": censusAllPanes(ids)}}
	body, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				m, err := wire.ReadMsg(c)
				if err != nil {
					return
				}
				_ = wire.WriteMsg(c, wire.Msg{Type: "resp", ID: m.ID, OK: true, Res: body})
			}(c)
		}
	}()
}

// censusAllPanes is the snapshot's All list for these pane ids.
func censusAllPanes(ids []string) []any {
	out := make([]any, 0, len(ids))
	for _, id := range ids {
		out = append(out, map[string]any{"id": id})
	}
	return out
}

// TestCensusFullRingStillRates proves a pane whose ring holds its whole budget
// is still rated, because the produced count survives a full ring. Only a
// window that produced more than a whole ring is unmeasurable.
func TestCensusFullRingStillRates(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	censusStateFile(t, root, "live", map[string]string{"w1p1": "/bin/zsh"}, 1, 1)
	set := newCensusPaneSet(t, root, "live", []string{"w1p1"})
	// The ring holds its whole budget before the window opens. The budget is the
	// one the verb reports, so the test uses that number instead of guessing it.
	budget, _ := censusBudget()
	set.produced["w1p1"] = budget
	set.held["w1p1"] = make([]byte, budget)
	set.grow["w1p1"] = 1024
	fakeListServer(t, root, "live", []string{"w1p1"})

	raw, err := censusRun(t, "--json")
	if err != nil {
		t.Fatalf("dm census --json = %v", err)
	}
	var rep censusReport
	if err := json.Unmarshal([]byte(raw), &rep); err != nil {
		t.Fatalf("--json does not parse: %v\n%s", err, raw)
	}
	row := rep.Rows[0]
	p := row.Detail[0]
	if !p.AtCap {
		t.Fatalf("a ring holding its %d byte budget was not counted at-cap", budget)
	}
	if row.AtCap != 1 {
		t.Errorf("the row counts %d panes at-cap, want 1", row.AtCap)
	}
	if p.RateAtCap {
		t.Fatal("a full ring that still answered a count reported rate-at-cap")
	}
	if !p.Measured || p.Rate < 512 || p.Rate > 2048 {
		t.Fatalf("a full ring answered measured=%v rate=%d for 1024 bytes in a one second window", p.Measured, p.Rate)
	}
}

// TestCensusTotalLineNamesNoState proves the total line carries no state of its
// own, and that a table of one session pads every column.
func TestCensusTotalLineNamesNoState(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	censusStateFile(t, root, "only", map[string]string{"w1p1": "/bin/zsh"}, 1, 1)
	out, err := censusRun(t)
	if err != nil {
		t.Fatalf("dm census = %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	header := lines[len(lines)-3]
	if !strings.HasPrefix(header, "SESSION") || !strings.HasSuffix(header, "PER PANE") {
		t.Fatalf("the header reads %q", header)
	}
	total := lines[len(lines)-1]
	if got := censusCell(total, 1); got != "-" {
		t.Errorf("the total line's state = %q, want -", got)
	}
}

// TestCensusSessionFlagRestricts proves -s reports one session and leaves the
// rest out, and that a name with no session is a mistake.
func TestCensusSessionFlagRestricts(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	for _, name := range []string{"alpha", "beta"} {
		censusStateFile(t, root, name, map[string]string{"w1p1": "/bin/zsh"}, 1, 1)
	}
	out, err := censusRun(t, "-s", "beta")
	if err != nil {
		t.Fatalf("dm census -s beta = %v", err)
	}
	if strings.Contains(out, "alpha") {
		t.Errorf("-s beta named alpha:\n%s", out)
	}
	if !strings.Contains(out, "beta") {
		t.Errorf("-s beta does not name beta:\n%s", out)
	}
	if _, err := censusRun(t, "-s", "nosuch"); err == nil {
		t.Fatal("a missing session name answered no error")
	}
}

// TestCensusNotesNameTheLimitation proves the table's header names the two
// gaps, so a reader never takes an unmeasured cell for a zero.
func TestCensusNotesNameTheLimitation(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	censusStateFile(t, root, "one", map[string]string{"w1p1": "/bin/zsh"}, 1, 1)
	out, err := censusRun(t)
	if err != nil {
		t.Fatalf("dm census = %v", err)
	}
	for _, want := range []string{"at-cap", "no server action answers", "the bytes a ring actually holds are per pane"} {
		if !strings.Contains(out, want) {
			t.Errorf("the notes do not carry %q:\n%s", want, out)
		}
	}
}

// TestCensusDoesNotStartAServer proves the verb dials and never spawns: a
// stopped session stays stopped after a census.
func TestCensusDoesNotStartAServer(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	censusStateFile(t, root, "quiet", map[string]string{"w1p1": "/bin/zsh"}, 1, 1)
	if _, err := censusRun(t); err != nil {
		t.Fatalf("dm census = %v", err)
	}
	if _, err := os.Stat(paths.ServerSockAt(root, "quiet")); err == nil {
		t.Fatal("census started a server on a stopped session")
	}
}

// TestCensusIsInTheUsageText proves the verb is part of the surface the help
// and the three snapshots render.
func TestCensusIsInTheUsageText(t *testing.T) {
	t.Parallel()
	if !strings.Contains(clidoc.UsageText(), "dm census [-s name] [--json]") {
		t.Fatal("the usage text does not carry dm census")
	}
}
