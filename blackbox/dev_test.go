package blackbox

// The dev registry end to end: the binary runs a command under the registry,
// lists what is running, names a port's holder and drops the records of runs
// that are gone. Every test owns its DM_STATE through the harness, and no test
// needs a server: the registry is files under the state root.

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"dm/internal/dev"
)

// devListRow is the part of one dm dev ls --json row these tests read.
type devListRow struct {
	Live    bool   `json:"live"`
	PID     int    `json:"pid"`
	Task    string `json:"task"`
	Command string `json:"command"`
	Ports   []int  `json:"ports"`
	Pane    string `json:"pane"`
}

// devList runs dm dev ls --json and decodes the array, failing the test on a
// nonzero exit so a broken verb never reads as an empty registry.
func devList(t *testing.T, h *harness, args ...string) []devListRow {
	t.Helper()
	out, err := h.try(append([]string{"dev", "ls", "--json"}, args...)...)
	if err != nil {
		t.Fatalf("dm dev ls --json: %v\n%s", err, out)
	}
	var rows []devListRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("dm dev ls --json printed %q: %v", out, err)
	}
	return rows
}

// devRecordFiles names the record files the registry holds.
func devRecordFiles(t *testing.T, h *harness) []string {
	t.Helper()
	entries, err := os.ReadDir(dev.DirAt(h.stateDir()))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		t.Fatalf("read the registry: %v", err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	return names
}

// TestDevRunRegistersWhileItRuns proves a run is listed as live while the
// command runs and is gone once it exits.
func TestDevRunRegistersWhileItRuns(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	cmd := exec.Command(h.bin, "dev", "sh", "-c", "sleep 1")
	cmd.Env = h.env
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		t.Fatalf("start dm dev: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	var live devListRow
	for time.Now().Before(deadline) {
		if rows := devList(t, h); len(rows) == 1 && rows[0].Live && rows[0].PID > 0 {
			live = rows[0]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if live.PID == 0 {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("no live record while the command ran, logs:\n%s", logs.String())
	}
	if live.Command != "sh -c sleep 1" {
		t.Errorf("record command = %q, want the command line", live.Command)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("dm dev sh -c 'sleep 1': %v\n%s", err, logs.String())
	}
	if rows := devList(t, h); len(rows) != 0 {
		t.Fatalf("after the command exited ls still holds %d record(s): %+v", len(rows), rows)
	}
	if files := devRecordFiles(t, h); len(files) != 0 {
		t.Fatalf("after the command exited the registry still holds %v", files)
	}
}

// TestDevRunReturnsTheExitCode proves a failing command's code reaches the dm
// process and leaves no record behind.
func TestDevRunReturnsTheExitCode(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	out, err := h.try("dev", "sh", "-c", "exit 7")
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("dm dev sh -c 'exit 7' = %v, want an exit code\n%s", err, out)
	}
	if got := exitErr.ExitCode(); got != 7 {
		t.Fatalf("dm dev exited %d, want the command's 7\n%s", got, out)
	}
	if rows := devList(t, h); len(rows) != 0 {
		t.Fatalf("a failed command left %d record(s): %+v", len(rows), rows)
	}
}

// TestDevRunPrunesAStaleRecord proves a start drops the planted record of a run
// that is gone before it writes its own, and that its own record goes when the
// command exits.
func TestDevRunPrunesAStaleRecord(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	dir := dev.DirAt(h.stateDir())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A record written by hand, with no lock held: the run it describes is
	// gone, so Prune owns it.
	planted := dev.RecordName(999999)
	b, err := json.Marshal(dev.Record{PID: 999999, Command: "go run .", Started: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, planted), b, 0o600); err != nil {
		t.Fatal(err)
	}
	out := h.run("dev", "sh", "-c", "exit 0")
	if !strings.Contains(out, "dm: dropped stale record "+planted) {
		t.Errorf("dm dev did not name the dropped record:\n%s", out)
	}
	if files := devRecordFiles(t, h); len(files) != 0 {
		t.Fatalf("after the run the registry still holds %v, want nothing", files)
	}
}

// TestDevStaleRecordShowsAndIsRemoved proves a record with no lock reads as
// stale, --live hides it, and rm --stale drops it.
func TestDevStaleRecordShowsAndIsRemoved(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	dir := dev.DirAt(h.stateDir())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A record written by hand, with no lock held: the run it describes is
	// gone, and only the lock could say otherwise.
	rec := dev.Record{
		PID:      999999,
		Repo:     "/tmp/repo",
		Worktree: "/tmp/repo.worktrees/x",
		Branch:   "x/w1",
		Cwd:      "/tmp/repo.worktrees/x",
		Command:  "go run .",
		Argv:     []string{"go", "run", "."},
		Started:  time.Now().UTC(),
		Session:  "main",
	}
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, dev.RecordName(999999)), b, 0o600); err != nil {
		t.Fatal(err)
	}
	rows := devList(t, h)
	if len(rows) != 1 {
		t.Fatalf("stale record listed as %d rows, want 1", len(rows))
	}
	if rows[0].Live {
		t.Fatal("a record with no lock reads live")
	}
	if rows[0].PID != 999999 {
		t.Fatalf("stale record pid = %d, want 999999", rows[0].PID)
	}
	if live := devList(t, h, "--live"); len(live) != 0 {
		t.Fatalf("--live listed %d stale record(s)", len(live))
	}
	out := h.run("dev", "rm", "--stale")
	if !strings.Contains(out, "removed") {
		t.Errorf("dm dev rm --stale printed %q, want the dropped record named", out)
	}
	if files := devRecordFiles(t, h); len(files) != 0 {
		t.Fatalf("rm --stale left %v", files)
	}
	if rows := devList(t, h); len(rows) != 0 {
		t.Fatalf("rm --stale left %d row(s): %+v", len(rows), rows)
	}
}

// TestDevPortNamesTheRawHolder proves a port this test process listens on is
// named as a raw holder, and --check reports it held.
func TestDevPortNamesTheRawHolder(t *testing.T) {
	t.Parallel()
	if _, known := dev.Ports(os.Getpid()); !known {
		t.Skip("this platform cannot read listening sockets")
	}
	h := newHarness(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	port := ln.Addr().(*net.TCPAddr).Port
	out, err := h.try("dev", "port", strconv.Itoa(port), "--json")
	if err != nil {
		t.Fatalf("dm dev port %d --json: %v\n%s", port, err, out)
	}
	var rows []struct {
		PID        int    `json:"pid"`
		Registered bool   `json:"registered"`
		Cwd        string `json:"cwd"`
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("dm dev port --json printed %q: %v", out, err)
	}
	found := false
	for _, r := range rows {
		if r.PID == os.Getpid() && !r.Registered {
			found = true
		}
	}
	if !found {
		t.Fatalf("dm dev port %d did not name pid %d as a raw holder: %s", port, os.Getpid(), out)
	}
	out, err = h.try("dev", "port", strconv.Itoa(port), "--check")
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		t.Fatalf("dm dev port %d --check = %v, want exit 1\n%s", port, err, out)
	}
}

// TestDevLsEmpty proves ls with no records prints the header and exits 0.
func TestDevLsEmpty(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	out := h.run("dev", "ls")
	for _, want := range []string{"PID", "LIVE", "PORTS", "REPO", "WORKTREE", "BRANCH", "COMMAND"} {
		if !strings.Contains(out, want) {
			t.Errorf("dm dev ls does not carry the %q column:\n%s", want, out)
		}
	}
	if rows := devList(t, h); len(rows) != 0 {
		t.Fatalf("an empty registry listed %d row(s)", len(rows))
	}
}

// TestDevShelfRunsInItsOwnPane proves the shelf run end to end: the verb answers
// with a pane id, the pane runs the command under the registry, and the session
// lists that pane as shelved. The PTY size stays unchecked: a shelved pane has
// no rect until the shelf opens it, so its columns are a default, not a promise.
func TestDevShelfRunsInItsOwnPane(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.run("new", "-s", "shelf")
	pane := h.focus("shelf")

	const mark = "blackbox/shelf-run"
	cmd := exec.Command(h.bin, "dev", "--shelf", "--owner", mark, "sleep", "1")
	cmd.Env = append(append([]string{}, h.env...), "DM_SESSION=shelf", "DM_PANE="+pane)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("dm dev --shelf --owner %s sleep 1: %v\n%s", mark, err, out)
	}
	id := strings.TrimSpace(string(out))
	if id == "" {
		t.Fatalf("dm dev --shelf printed no pane id: %q", out)
	}

	// The pane starts a moment after the split, and its run writes the record
	// with the id it was given. Poll, because the record appears when the
	// pane's own dm dev starts and not when the split answers.
	deadline := time.Now().Add(10 * time.Second)
	var seen devListRow
	for time.Now().Before(deadline) {
		for _, row := range devList(t, h) {
			if row.Live && row.Pane == id {
				seen = row
			}
		}
		if seen.Pane != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if seen.Pane != id {
		t.Fatalf("dm dev ls never named the shelved pane %s as a live run", id)
	}
	if seen.Command != "sleep 1" {
		t.Fatalf("record command = %q, want sleep 1", seen.Command)
	}

	// The pane is on the shelf, so the session's list marks it there. Read it
	// while the command still runs: a pane that exits leaves the shelf.
	raw := h.run("list", "-s", "shelf", "--json")
	if !strings.Contains(raw, `"shelf":true`) {
		t.Fatalf("dm list --json does not mark the pane as shelved: %s", raw)
	}
	if !strings.Contains(raw, `"id":"`+id+`"`) {
		t.Fatalf("dm list --json does not carry the shelved pane %s: %s", id, raw)
	}
	// The owner mark survives the whole path: the flag, the split request and
	// the pane's state, read back through dm list --json. That is what lets the
	// sweep identify this pane later.
	var listReply struct {
		Snapshot struct {
			Panes []struct {
				ID    string `json:"id"`
				Owner string `json:"owner"`
			} `json:"panes"`
		} `json:"snapshot"`
	}
	if err := json.Unmarshal([]byte(raw), &listReply); err != nil {
		t.Fatalf("dm list --json does not parse: %v\n%s", err, raw)
	}
	var gotOwner string
	for _, p := range listReply.Snapshot.Panes {
		if p.ID == id {
			gotOwner = p.Owner
		}
	}
	if gotOwner != mark {
		t.Fatalf("dm list --json reports owner %q for %s, want %q", gotOwner, id, mark)
	}
}

// TestDevFleetOnceNamesTheRun proves `dm dev fleet` reads the registry through
// the real binary and paints one plain frame: the record's command, its repo
// and the pane its preview reads from the live session.
func TestDevFleetOnceNamesTheRun(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.run("new", "-s", "devfleet")
	pane := h.focus("devfleet")

	dir := dev.DirAt(h.stateDir())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A record written by hand, with no lock held: the registry's view does
	// not care whether the run is alive, and its pane is the one the session
	// answers for.
	rec := dev.Record{
		PID: 999999, Repo: "/tmp/dm-fleet-proj",
		Worktree: "/tmp/dm-fleet-proj.worktrees/x", Branch: "x/w1",
		Cwd: "/tmp/dm-fleet-proj.worktrees/x", Command: "go run .",
		Argv: []string{"go", "run", "."}, Started: time.Now().UTC(),
		Session: "devfleet", Pane: pane,
	}
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, dev.RecordName(999999))
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}

	out := h.run("dev", "fleet", "--once", "-s", "devfleet")
	for _, want := range []string{"dm dev fleet", "go run .", "dm-fleet-proj", "pane " + pane} {
		if !strings.Contains(out, want) {
			t.Errorf("dm dev fleet --once does not carry %q:\n%s", want, out)
		}
	}
	// A pipe is not a terminal, so --interval prints one frame and exits, the
	// way dm plan fleet does.
	out = h.run("dev", "fleet", "--interval", "2s", "-s", "devfleet")
	if !strings.Contains(out, "go run .") {
		t.Errorf("dm dev fleet --interval printed no row:\n%s", out)
	}
	// The view writes nothing: the record is the file it was handed.
	if got, err := os.ReadFile(path); err != nil || string(got) != string(b) {
		t.Errorf("dm dev fleet changed its record: %v, %q", err, got)
	}
}

// devDeclRepo writes one .dm/dev.kdl into a temp repo and returns its directory:
// the declaration `dm dev up` reads from the working directory.
func devDeclRepo(t *testing.T, src string) string {
	t.Helper()
	repo := t.TempDir()
	dm := filepath.Join(repo, ".dm")
	if err := os.MkdirAll(dm, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dm, "dev.kdl"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return repo
}

// devFromRepo runs one dm dev verb from inside repo, in the caller's pane of a
// real session: the two names the shelf split needs.
func devFromRepo(t *testing.T, h *harness, repo, session, pane string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(h.bin, args...)
	cmd.Dir = repo
	cmd.Env = append(append([]string{}, h.env...), "DM_SESSION="+session, "DM_PANE="+pane)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestDevUpStartsADeclaredTask proves the declaration end to end: up picks the
// default task, prints the pane id and what answered, the record the pane writes
// carries the task, and down stops that run and frees its lock.
func TestDevUpStartsADeclaredTask(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.run("new", "-s", "devenv")
	pane := h.focus("devenv")

	repo := devDeclRepo(t, `default-task "tick"

task "tick" {
    cmd "sleep 2; true"
    ready { delay "300ms" }
}
`)
	out, err := devFromRepo(t, h, repo, "devenv", pane, "dev", "up")
	if err != nil {
		t.Fatalf("dm dev up: %v\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	id := strings.TrimSpace(lines[0])
	if id == "" || id == "ready:" {
		t.Fatalf("dm dev up printed no pane id: %q", out)
	}
	if len(lines) < 2 || !strings.Contains(lines[1], "ready: delay 300ms") {
		t.Fatalf("dm dev up did not print what answered: %q", out)
	}

	// The pane's own dm dev writes the record with the task the pane's argv
	// carried, so the registry matches this run by name.
	deadline := time.Now().Add(10 * time.Second)
	var seen devListRow
	for time.Now().Before(deadline) {
		for _, row := range devList(t, h) {
			if row.Live && row.Pane == id {
				seen = row
			}
		}
		if seen.Pane != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if seen.Pane != id {
		t.Fatalf("dm dev ls never named the task's pane %s as a live run", id)
	}
	if seen.Task != "tick" {
		t.Fatalf("the record task = %q, want the declared tick", seen.Task)
	}
	if seen.Command != "sh -c sleep 2; true" {
		t.Fatalf("the record command = %q, want the task's shell argv", seen.Command)
	}

	// A second up for the same task is refused while the first runs.
	if out, err := devFromRepo(t, h, repo, "devenv", pane, "dev", "up"); err == nil {
		t.Fatalf("a second dm dev up was accepted:\n%s", out)
	} else if !strings.Contains(out, "already running") || !strings.Contains(out, id) {
		t.Fatalf("the second up did not name the live pane:\n%s", out)
	}

	out, err = devFromRepo(t, h, repo, "devenv", pane, "dev", "down")
	if err != nil {
		t.Fatalf("dm dev down: %v\n%s", err, out)
	}
	if !strings.Contains(out, "stopped tick") {
		t.Fatalf("dm dev down printed %q, want the stopped task named", out)
	}
	// The lock is free, so nothing reads live any more. The file may stay for
	// the next run to prune, so the live bands are what the test reads.
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if live := devList(t, h, "--live"); len(live) == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if live := devList(t, h, "--live"); len(live) != 0 {
		t.Fatalf("dm dev down left %d live record(s): %+v", len(live), live)
	}
}
