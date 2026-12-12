package cli

// Census reports the real load of the sessions on this machine. It is a read:
// it never starts a server, never writes a state file, and asks a pane only for
// what its socket already answers.
//
// Two sources, and the gap between them is what the verb has to say out loud.
// state.json holds the shape of a session: its panes, windows and workspaces,
// and the program each pane runs. It holds no traffic count and no ring, so a
// rate has to be measured: two reads of a pane's stream over a known window
// give it, exactly while the pane is below its cap.

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"time"

	"dm/internal/keymap"
	"dm/internal/paths"
	"dm/internal/transport"
	"dm/internal/wire"
)

const (
	// censusWindow spaces the two reads of every pane's stream. One second
	// separates an idle pane from a busy one at any rate a terminal produces.
	censusWindow = time.Second
	// censusDial bounds one socket dial. Both sockets are local, so a dial
	// slower than this belongs to a session that is going away.
	censusDial = 300 * time.Millisecond
	// censusRead bounds one probe's read. A pane that cannot answer in this
	// long is unmeasured, never a rate read from a stale frame.
	censusRead = 2 * time.Second
)

// censusFar is an offset past every ring. The request lands outside the range
// the pane holds, and the pane's refusal names that range, which is the only
// read that reveals the pane's produced count.
const censusFar = int(^uint(0) >> 1)

// censusRangeText pulls the range out of a pane's refusal line: "offset N is
// past the ring, which holds bytes [oldest, produced)".
var censusRangeText = regexp.MustCompile(`\[(\d+), (\d+)\)`)

// censusPane is one pane's share of a row: the program it runs, the budget it
// was started with, and what one window measured of its stream.
type censusPane struct {
	ID      string `json:"pane"`
	Program string `json:"program"`
	Budget  int64  `json:"budgetBytes"`
	// Ring is the bytes the pane's ring held at the first read. AtCap says the
	// ring was full, so its length can no longer say how fast the pane runs.
	Ring  int64 `json:"ringBytes"`
	AtCap bool  `json:"ringFull,omitempty"`
	// Rate is the bytes per second the window measured. RateAtCap says the
	// window was not measurable: the pane produced a whole ring inside it, so
	// the reply clamped and named no count.
	Rate      int64  `json:"bytesPerSecond"`
	RateAtCap bool   `json:"rateAtCap,omitempty"`
	Measured  bool   `json:"measured"`
	Note      string `json:"note,omitempty"`
}

// censusRow is one session's row. The total line is one more of them.
type censusRow struct {
	Session    string `json:"session"`
	Live       bool   `json:"live"`
	Panes      int    `json:"panes"`
	Windows    int    `json:"windows"`
	Workspaces int    `json:"workspaces"`
	// Clients is nil on a live session: no server action answers how many
	// clients are attached, and a zero would read as an idle session.
	Clients *int `json:"clients"`
	// AtCap counts panes with a full ring: the ring length alone cannot rate
	// them. RateAtCap counts panes the window could not rate at all.
	AtCap         int          `json:"panesAtCap"`
	RateAtCap     int          `json:"panesRateAtCap"`
	Budget        int64        `json:"budgetBytes"`
	Median        int64        `json:"medianBudgetBytes"`
	Rate          int64        `json:"bytesPerSecond"`
	RatePerPane   int64        `json:"bytesPerSecondPerPane"`
	MeasuredPanes int          `json:"measuredPanes"`
	Detail        []censusPane `json:"detail,omitempty"`
	Error         string       `json:"error,omitempty"`
}

// censusReport is what --json prints, and what the table renders.
type censusReport struct {
	Root   string      `json:"root"`
	Window float64     `json:"windowSeconds"`
	Notes  []string    `json:"notes"`
	Rows   []censusRow `json:"rows"`
	Total  censusRow   `json:"total"`
}

// censusNotes is the limitation the table carries above it. A reader has to
// know which cells are measured and which are a gap, or the figure lies.
func censusNotes(root, budgetSource string) []string {
	return []string{
		"sessions under " + root + ", live or stopped",
		"CLIENTS is - on a live session: no server action answers the attached client count",
		"BUDGET is the ring budget a pane starts with, read from " + budgetSource + "; the bytes a ring actually holds are per pane in --json",
		"AT-CAP counts panes whose ring holds its whole budget, so the ring length alone cannot rate them; the rate comes from the pane's produced count, which survives a full ring",
		"PER PANE is bytes per second over a " + censusWindow.String() + " window; a pane that produced a whole ring inside it reports rate-at-cap instead of a wrong rate",
	}
}

// runCensus is the verb's body: read the flags, build the report, print it.
func runCensus(c *cmdFlags) error {
	if err := c.extraArg(0); err != nil {
		return err
	}
	// A bare dm census reports every session. -s restricts it, and only the
	// flag does: the session field defaults to main or DM_SESSION, which is not
	// a request to hide the rest of the machine.
	only := ""
	if c.sessionFlag {
		only = c.session
	}
	rep, err := censusBuild(c.root, only)
	if err != nil {
		return err
	}
	if c.jsonOut {
		b, err := json.Marshal(rep)
		if err != nil {
			return fmt.Errorf("census: %w", err)
		}
		fmt.Println(string(b))
		return nil
	}
	censusPrint(rep)
	return nil
}

// censusBuild measures every session under root, or the one the caller named.
func censusBuild(root, only string) (*censusReport, error) {
	budget, source := censusBudget()
	rep := &censusReport{
		Root:   root,
		Window: censusWindow.Seconds(),
		Notes:  censusNotes(root, source),
		Rows:   []censusRow{},
	}
	sessions, err := transport.ListSessionsAt(root)
	if err != nil {
		return nil, err
	}
	if only != "" && !censusListed(sessions, only) {
		// A named session with no directory is a mistyped name, never a
		// stopped session. A stopped session keeps its state file.
		if _, err := os.Stat(paths.StatePathAt(root, only)); err != nil {
			return nil, fmt.Errorf("census: no session %q under %s", only, root)
		}
		sessions = append(sessions, transport.SessionInfo{Name: only})
	}
	var probes []censusProbe
	for _, s := range sessions {
		if only != "" && s.Name != only {
			continue
		}
		row := censusSessionFor(root, s.Name, s.Live, budget)
		if s.Live {
			for j, p := range row.Detail {
				probes = append(probes, censusProbe{
					row: len(rep.Rows), pane: j,
					sock: paths.PaneSockAt(root, s.Name, p.ID),
				})
			}
		}
		rep.Rows = append(rep.Rows, row)
	}
	// The probes run after every row is built, so one window covers the whole
	// machine instead of one window per session.
	censusMeasure(rep.Rows, probes)
	for i := range rep.Rows {
		censusRowTotals(&rep.Rows[i])
	}
	censusTotal(rep)
	return rep, nil
}

// censusListed reports whether the session list already names this session.
func censusListed(sessions []transport.SessionInfo, name string) bool {
	for _, s := range sessions {
		if s.Name == name {
			return true
		}
	}
	return false
}

// censusState is what census reads from a state file: the shape, and the
// program each pane runs. Decoding into this shape instead of session.State
// keeps the verb read-only, because the session loader repairs and rewrites a
// file it finds stale.
type censusState struct {
	Workspaces []struct {
		Windows []json.RawMessage `json:"windows"`
	} `json:"workspaces"`
	Panes map[string]struct {
		Shell string   `json:"shell"`
		Argv  []string `json:"argv"`
	} `json:"panes"`
}

// censusSessionFor builds one session's row from its state file, and from its
// server when it is live.
func censusSessionFor(root, name string, live bool, budget int64) censusRow {
	r := censusRow{Session: name, Live: live}
	// A stopped session has no clients. A live one has some number that no
	// action answers, so the cell stays a gap instead of a false zero.
	zero := 0
	if !live {
		r.Clients = &zero
	}
	st, err := censusReadState(root, name)
	if err != nil {
		r.Error = err.Error()
	}
	programs := map[string]string{}
	var ids []string
	if st != nil {
		r.Workspaces = len(st.Workspaces)
		for _, ws := range st.Workspaces {
			r.Windows += len(ws.Windows)
		}
		for id, ps := range st.Panes {
			ids = append(ids, id)
			programs[id] = censusProgram(ps.Shell, ps.Argv)
		}
	}
	if live {
		// The server is the live truth: a pane whose daemon died is still in
		// the state file, and only a pane the server serves has a stream.
		if snap, err := censusSnapshot(root, name); err == nil {
			ids = censusSnapshotIDs(snap)
			r.Panes = len(ids)
		} else {
			r.Error = err.Error()
			sort.Strings(ids)
			r.Panes = len(ids)
		}
	} else {
		sort.Strings(ids)
		r.Panes = len(ids)
	}
	for _, id := range ids {
		program := programs[id]
		if program == "" {
			program = "-"
		}
		r.Detail = append(r.Detail, censusPane{
			ID: id, Program: program, Budget: budget,
			// A stopped session produced nothing this window, and that zero is
			// a measurement, not a gap.
			Measured: !live,
		})
	}
	return r
}

// censusReadState reads a session's state file. A file that is not there
// answers nil, so a stopped session with no file is a row of zeros.
func censusReadState(root, name string) (*censusState, error) {
	b, err := os.ReadFile(paths.StatePathAt(root, name))
	if err != nil {
		return nil, err
	}
	var st censusState
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("state file does not parse: %w", err)
	}
	return &st, nil
}

// censusSnapshotIDs is every pane the live server holds, shelved ones
// included, without a repeat.
func censusSnapshotIDs(snap *wire.Snapshot) []string {
	if snap == nil {
		return nil
	}
	seen := map[string]bool{}
	var ids []string
	add := func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		ids = append(ids, id)
	}
	for _, p := range snap.All {
		add(p.ID)
	}
	for _, p := range snap.Panes {
		add(p.ID)
	}
	sort.Strings(ids)
	return ids
}

// censusProgram names the program a pane runs: the head of its argv, else the
// shell it was started with, else the shell a pane with neither holds.
func censusProgram(shell string, argv []string) string {
	if len(argv) > 0 && argv[0] != "" {
		return argv[0]
	}
	if shell != "" {
		return filepath.Base(shell)
	}
	return "shell"
}

// censusProbe is one pane watched across the window: where its row sits, the
// socket to dial, and the stream end the first read found.
type censusProbe struct {
	row, pane int
	sock      string
	start     int64
	opened    time.Time
	ok        bool
}

// censusMeasure watches every live pane's stream across one window. Each pane
// keeps its own interval, so a slow dial on one never shortens another's.
//
// The first read learns where the pane's stream ends and how much of it the
// ring still holds. A ring that holds its whole budget is at-cap: its length
// says nothing about the rate. The rate comes from the produced count instead,
// so a full ring still measures, and only a window that produced more than a
// whole ring is unmeasurable, which the clamp on the second read reports.
func censusMeasure(rows []censusRow, probes []censusProbe) {
	for i := range probes {
		pr := &probes[i]
		pane := &rows[pr.row].Detail[pr.pane]
		pr.opened = time.Now()
		end, oldest, err := censusEnd(pr.sock)
		if err != nil {
			pane.Note = err.Error()
			continue
		}
		pr.start, pr.ok = end, true
		pane.Ring = end - oldest
		pane.AtCap = pane.Budget > 0 && pane.Ring >= pane.Budget
	}
	for i := range probes {
		pr := &probes[i]
		pane := &rows[pr.row].Detail[pr.pane]
		if !pr.ok {
			continue
		}
		if wait := time.Until(pr.opened.Add(censusWindow)); wait > 0 {
			time.Sleep(wait)
		}
		elapsed := time.Since(pr.opened).Seconds()
		bytes, clamped, err := censusSpan(pr.sock, pr.start)
		if err != nil {
			pane.Note = err.Error()
			continue
		}
		if clamped {
			pane.RateAtCap = true
			continue
		}
		pane.Measured = true
		pane.Rate = censusPerSecond(bytes, elapsed)
	}
}

// censusPerSecond is bytes over an interval, rounded down to a whole byte per
// second.
func censusPerSecond(bytes int64, secs float64) int64 {
	if secs <= 0 {
		return 0
	}
	return int64(float64(bytes) / secs)
}

// censusRowTotals fills one row's budget, median and rate columns from its
// panes.
func censusRowTotals(r *censusRow) {
	budgets := make([]int64, 0, len(r.Detail))
	measured := 0
	for _, p := range r.Detail {
		budgets = append(budgets, p.Budget)
		r.Budget += p.Budget
		r.Rate += p.Rate
		if p.AtCap {
			r.AtCap++
		}
		if p.RateAtCap {
			r.RateAtCap++
		}
		if p.Measured {
			measured++
		}
	}
	r.MeasuredPanes = measured
	r.Median = censusMedian(budgets)
	if measured > 0 {
		r.RatePerPane = r.Rate / int64(measured)
	}
}

// censusTotal fills the report's total line from its rows. The total is not a
// session, so it carries Live false with no clients cell and a rate of its own
// rather than a stopped session's zero.
func censusTotal(rep *censusReport) {
	t := censusRow{Session: "total"}
	var budgets []int64
	knownClients := 0
	anyUnknownClients := false
	for _, r := range rep.Rows {
		// The total median is the machine's: one entry per pane, so the total
		// line answers the same question the session rows do.
		for _, p := range r.Detail {
			budgets = append(budgets, p.Budget)
		}
		t.Panes += r.Panes
		t.Windows += r.Windows
		t.Workspaces += r.Workspaces
		t.AtCap += r.AtCap
		t.RateAtCap += r.RateAtCap
		t.Budget += r.Budget
		t.Rate += r.Rate
		t.MeasuredPanes += r.MeasuredPanes
		if r.Clients == nil {
			anyUnknownClients = true
		} else {
			knownClients += *r.Clients
		}
	}
	t.Median = censusMedian(budgets)
	if !anyUnknownClients {
		t.Clients = &knownClients
	}
	if t.MeasuredPanes > 0 {
		t.RatePerPane = t.Rate / int64(t.MeasuredPanes)
	}
	rep.Total = t
}

// censusMedian is the middle value of a sorted copy, and the mean of the two
// middle values when the count is even. An empty set is zero.
func censusMedian(v []int64) int64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]int64(nil), v...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

// censusEnd learns where a pane's stream ends and where its ring starts: the
// produced count and the oldest byte it still holds. Neither is an action of
// its own. The request lands past the ring on purpose, so the refusal names the
// range the ring holds, and that range is both numbers.
func censusEnd(sock string) (produced, oldest int64, err error) {
	m, err := censusProbeAt(sock, censusFar)
	if err != nil {
		return 0, 0, err
	}
	if m.Range != nil {
		return int64(m.Range.Offset) + int64(m.Range.Bytes), int64(m.Range.Offset), nil
	}
	sub := censusRangeText.FindStringSubmatch(m.Error)
	if sub == nil {
		return 0, 0, fmt.Errorf("pane named no ring range: %q", m.Error)
	}
	if oldest, err = strconv.ParseInt(sub[1], 10, 64); err != nil {
		return 0, 0, fmt.Errorf("pane named an unreadable range: %w", err)
	}
	if produced, err = strconv.ParseInt(sub[2], 10, 64); err != nil {
		return 0, 0, fmt.Errorf("pane named an unreadable range: %w", err)
	}
	return produced, oldest, nil
}

// censusSpan asks for the bytes a pane produced since start. The reply carries
// them, so its length is the count. A pane that produced more than a whole ring
// in the window can no longer answer from start: it clamps the request to the
// oldest byte it holds, and that clamp is the at-cap report, not a rate.
func censusSpan(sock string, start int64) (bytes int64, clamped bool, err error) {
	m, err := censusProbeAt(sock, int(start))
	if err != nil {
		return 0, false, err
	}
	if m.Error != "" {
		return 0, false, fmt.Errorf("%s", m.Error)
	}
	if m.Range != nil && m.Range.Clamped {
		return 0, true, nil
	}
	return int64(len(m.Data)), false, nil
}

// censusProbeAt sends one replay request for an absolute stream offset and
// returns the first answer the pane sends: a replay frame, or a resp carrying
// its refusal.
func censusProbeAt(sock string, offset int) (wire.Msg, error) {
	conn, err := net.DialTimeout("unix", sock, censusDial)
	if err != nil {
		return wire.Msg{}, err
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(censusRead))
	if err := wire.WriteMsg(conn, wire.Msg{Type: "req", Action: "replay", ID: 1, Offset: &offset}); err != nil {
		return wire.Msg{}, err
	}
	for {
		m, err := wire.ReadMsg(conn)
		if err != nil {
			return wire.Msg{}, err
		}
		// A pane broadcasts bytes while the request is in flight. The replay
		// and its refusal are the only frames this call wants.
		if m.Type == "replay" || m.Type == "resp" {
			return m, nil
		}
	}
}

// censusSnapshot asks a live session's server what it holds. It dials the
// session socket itself and never goes through transport: a census must not
// start a server, and one bare request is all it needs.
func censusSnapshot(root, name string) (*wire.Snapshot, error) {
	conn, err := net.DialTimeout("unix", paths.ServerSockAt(root, name), censusDial)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(censusRead))
	if err := wire.WriteMsg(conn, wire.Msg{Type: "req", Action: "list", ID: 1}); err != nil {
		return nil, err
	}
	for {
		m, err := wire.ReadMsg(conn)
		if err != nil {
			return nil, err
		}
		if m.Type != "resp" {
			continue
		}
		if !m.OK {
			return nil, fmt.Errorf("list: %s", m.Error)
		}
		var res struct {
			Snapshot *wire.Snapshot `json:"snapshot"`
		}
		if err := json.Unmarshal(m.Res, &res); err != nil {
			return nil, err
		}
		if res.Snapshot == nil {
			return nil, fmt.Errorf("list answered no snapshot")
		}
		return res.Snapshot, nil
	}
}

// censusBudget is the ring budget a pane is started with, and where it came
// from. The config decides it, so the operator's file is read when it parses
// and the built-in default answers when it does not. The read is a parse only:
// census writes no config and no good copy beside it.
func censusBudget() (int64, string) {
	if path, err := keymap.DefaultPath(); err == nil {
		if b, err := os.ReadFile(path); err == nil {
			if cfg, err := keymap.ParseConfig(string(b)); err == nil {
				return int64(cfg.HistoryBytes()), path
			}
		}
	}
	return int64(keymap.LoadDefault().HistoryBytes()), "the built-in default"
}

// censusPrint writes the notes, the table and the total line.
func censusPrint(rep *censusReport) {
	for _, note := range rep.Notes {
		fmt.Println(note)
	}
	fmt.Println()
	if len(rep.Rows) == 0 {
		// No state directory is no sessions, and that is a successful read: a
		// total line of zeros would claim a machine the census could not see.
		fmt.Println("no sessions")
		return
	}
	header := []string{"SESSION", "STATE", "PANES", "WINDOWS", "WORKSPACES", "CLIENTS", "AT-CAP", "BUDGET", "MEDIAN", "PER PANE"}
	rows := make([][]string, 0, len(rep.Rows)+1)
	for _, r := range rep.Rows {
		rows = append(rows, censusCells(r, false))
	}
	rows = append(rows, censusCells(rep.Total, true))
	printTable(header, rows)
}

// censusCells renders one row. Every row carries exactly one cell per column,
// so a one-row table pads the same way a long one does. The total line carries
// no state of its own: it is neither live nor stopped.
func censusCells(r censusRow, total bool) []string {
	state := "stopped"
	switch {
	case total:
		state = "-"
	case r.Live:
		state = "live"
	}
	clients := "-"
	if r.Clients != nil {
		clients = strconv.Itoa(*r.Clients)
	}
	rate := censusRate(0)
	switch {
	case r.Live:
		rate = "-"
		if r.MeasuredPanes > 0 {
			rate = censusRate(r.RatePerPane)
		}
	case total && r.MeasuredPanes > 0:
		// The machine's own rate: the total of every measured pane.
		rate = censusRate(r.RatePerPane)
	}
	return []string{
		r.Session,
		state,
		strconv.Itoa(r.Panes),
		strconv.Itoa(r.Windows),
		strconv.Itoa(r.Workspaces),
		clients,
		strconv.Itoa(r.AtCap),
		censusMiB(r.Budget),
		censusMiB(r.Median),
		rate,
	}
}

// censusMiB prints a byte count in MiB with one decimal, so a 512 KiB ring
// reads as 0.5 MiB instead of a bare byte count beside a MiB figure.
func censusMiB(b int64) string {
	return fmt.Sprintf("%.1f MiB", float64(b)/(1<<20))
}

// censusRate prints a byte rate with its unit. Zero is bytes, never KiB, so a
// quiet pane reads as quiet.
func censusRate(b int64) string {
	switch {
	case b < 1<<10:
		return fmt.Sprintf("%d B/s", b)
	case b < 1<<20:
		return fmt.Sprintf("%.1f KiB/s", float64(b)/(1<<10))
	case b < 1<<30:
		return fmt.Sprintf("%.1f MiB/s", float64(b)/(1<<20))
	default:
		return fmt.Sprintf("%.1f GiB/s", float64(b)/(1<<30))
	}
}
