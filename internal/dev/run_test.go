package dev

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"dm/internal/pidsig"
)

// TestRunHelper is the supervisor's own process for startSupervisor: it runs
// Run for the argv the environment names and exits with the command's code. It
// skips when there is no work, so the suite never runs it twice.
func TestRunHelper(t *testing.T) {
	raw := os.Getenv("DM_DEV_RUN_ARGS")
	if raw == "" {
		t.Skip("helper: only the supervisor's child process runs it")
	}
	var argv []string
	if err := json.Unmarshal([]byte(raw), &argv); err != nil {
		t.Fatalf("DM_DEV_RUN_ARGS: %v", err)
	}
	code, err := Run(argv, "", nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	os.Exit(code)
}

// supervisor is one dm dev process a test started. Wait belongs to the watcher
// goroutine, so a test reads ProcessState only after done closes.
type supervisor struct {
	cmd  *exec.Cmd
	done chan struct{}
	log  *os.File
}

// startSupervisor starts a supervisor process over argv with its own registry
// under root.
func startSupervisor(t *testing.T, root string, argv ...string) *supervisor {
	t.Helper()
	raw, err := json.Marshal(argv)
	if err != nil {
		t.Fatal(err)
	}
	// The supervisor's output goes to a file, never a pipe: its command
	// inherits the descriptor, and Wait on a pipe waits for the command too.
	log, err := os.CreateTemp(t.TempDir(), "supervisor-*.log")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestRunHelper$")
	cmd.Env = append(withoutEnv(os.Environ(), "DM_STATE", "DM_DEV_RUN_ARGS"),
		"DM_STATE="+root, "DM_DEV_RUN_ARGS="+string(raw))
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the supervisor: %v", err)
	}
	s := &supervisor{cmd: cmd, done: make(chan struct{}), log: log}
	go func() {
		_ = cmd.Wait()
		close(s.done)
	}()
	t.Cleanup(func() {
		select {
		case <-s.done:
		case <-time.After(200 * time.Millisecond):
			_ = cmd.Process.Kill()
			<-s.done
		}
		if t.Failed() {
			if output, err := os.ReadFile(log.Name()); err == nil && len(output) > 0 {
				t.Logf("supervisor output:\n%s", output)
			}
		}
		_ = log.Close()
	})
	return s
}

// wait blocks until the supervisor has exited and returns its exit code.
func (s *supervisor) wait(t *testing.T) int {
	t.Helper()
	select {
	case <-s.done:
	case <-time.After(10 * time.Second):
		_ = s.cmd.Process.Kill()
		t.Fatalf("the supervisor did not exit")
	}
	return s.cmd.ProcessState.ExitCode()
}

func TestRunListsALiveRecordWhileTheChildRuns(t *testing.T) {
	root := t.TempDir()
	s := startSupervisor(t, root, "sh", "-c", "sleep 60")
	entries := waitForEntries(t, root, func(es []Entry) bool {
		return len(es) == 1 && es[0].Live && es[0].PID > 0
	})
	rec := entries[0].Record
	if rec.Command != "sh -c sleep 60" {
		t.Fatalf("command = %q, want %q", rec.Command, "sh -c sleep 60")
	}
	if len(rec.Argv) != 3 || rec.Argv[0] != "sh" {
		t.Fatalf("argv = %q, want the command as received", rec.Argv)
	}
	if !pidsig.Alive(rec.PID) {
		t.Fatalf("the recorded pid %d is not running", rec.PID)
	}
	t.Cleanup(func() { _ = pidsig.Signal(rec.PID, syscall.SIGKILL) })
	// Kill the supervisor outright: it cannot remove its record, so the file
	// stays and the lock dies with the only process that held it. The command
	// outlives it, which is the stale record this test is about.
	if err := s.cmd.Process.Kill(); err != nil {
		t.Fatalf("kill the supervisor: %v", err)
	}
	if code := s.wait(t); code >= 0 {
		t.Fatalf("exit code of a killed supervisor = %d, want a signal death", code)
	}
	entries = waitForEntries(t, root, func(es []Entry) bool {
		return len(es) == 1 && !es[0].Live
	})
	dropped, err := Prune(root)
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if len(dropped) != 1 || dropped[0].Name != entries[0].Name {
		t.Fatalf("prune dropped %+v, want the stale record", dropped)
	}
}

func TestRunRemovesTheRecordAndReturnsTheChildsExitCode(t *testing.T) {
	root := t.TempDir()
	s := startSupervisor(t, root, "sh", "-c", "exit 7")
	if code := s.wait(t); code != 7 {
		t.Fatalf("exit code = %d, want 7", code)
	}
	entries, err := List(root)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("a finished run left %+v, want no record", entries)
	}
}

// TestRunPrunesAStaleSiblingBeforeItWrites proves a start drops the record of a
// supervisor that died, names it on stderr, and leaves nothing of its own once
// the command exits.
func TestRunPrunesAStaleSiblingBeforeItWrites(t *testing.T) {
	root := t.TempDir()
	plantStale(t, root, "999999.json")
	s := startSupervisor(t, root, "sh", "-c", "exit 0")
	if code := s.wait(t); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	output, err := os.ReadFile(s.log.Name())
	if err != nil {
		t.Fatalf("read the supervisor's output: %v", err)
	}
	if !strings.Contains(string(output), "dm: dropped stale record 999999.json") {
		t.Fatalf("the supervisor did not name the dropped record:\n%s", output)
	}
	entries, err := List(root)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("after the run the registry holds %+v, want nothing", entries)
	}
}

// TestRunKeepsALiveSibling proves a start never drops a record whose lock is
// held: the run it describes is alive.
func TestRunKeepsALiveSibling(t *testing.T) {
	root := t.TempDir()
	lk, err := Create(root, "100.json", Record{PID: 100, Repo: "/r", Command: "go run .", Started: time.Now().UTC()})
	if err != nil {
		t.Fatalf("create the live sibling: %v", err)
	}
	defer func() { _ = lk.Release() }()
	s := startSupervisor(t, root, "sh", "-c", "exit 0")
	if code := s.wait(t); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	entries, err := List(root)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "100.json" || !entries[0].Live {
		t.Fatalf("the registry holds %+v, want the live 100.json alone", entries)
	}
	output, err := os.ReadFile(s.log.Name())
	if err != nil {
		t.Fatalf("read the supervisor's output: %v", err)
	}
	if strings.Contains(string(output), "dropped stale record 100.json") {
		t.Fatalf("a live record was dropped:\n%s", output)
	}
}

// TestRunStartFailureDropsTheRecordItWrote proves a command the kernel refuses
// after LookPath accepted it leaves no pid 0 file behind for Prune to find.
func TestRunStartFailureDropsTheRecordItWrote(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	prog := filepath.Join(t.TempDir(), "no-interpreter")
	if err := os.WriteFile(prog, []byte("#!/nonexistent-dm-dev-interpreter\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// LookPath accepts the executable bit; the kernel refuses the missing
	// interpreter at Start, which is the one failure after Create.
	code, err := Run([]string{prog}, "", nil)
	if err == nil || code != 1 {
		t.Fatalf("Run(%s) = %d, %v; want 1 and an error", prog, code, err)
	}
	entries, listErr := List(root)
	if listErr != nil {
		t.Fatalf("list: %v", listErr)
	}
	if len(entries) != 0 {
		t.Fatalf("a failed Start left %+v, want no record", entries)
	}
}

func TestRunRefusesAnUnknownCommand(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	code, err := Run([]string{"/nonexistent-dm-dev-command"}, "", nil)
	if err == nil {
		t.Fatal("Run started a command that does not exist")
	}
	if code != 1 {
		t.Fatalf("code = %d, want 1", code)
	}
	if _, err := os.Stat(DirAt(root)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the refusal wrote the registry: %v", err)
	}
}

func TestRunRefusesAnEmptyArgv(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	for _, argv := range [][]string{nil, {""}} {
		if code, err := Run(argv, "", nil); err == nil || code != 1 {
			t.Fatalf("Run(%q) = %d, %v; want 1 and an error", argv, code, err)
		}
	}
}

// plantStale writes a record file under name with no lock held, so the run it
// describes reads stale: the shape a killed supervisor leaves.
func plantStale(t *testing.T, root, name string) {
	t.Helper()
	if err := os.MkdirAll(DirAt(root), 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(Record{PID: 999999, Repo: "/r", Command: "go run .", Started: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(DirAt(root), name), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// waitForEntries polls the registry until cond holds, then returns that
// listing.
func waitForEntries(t *testing.T, root string, cond func([]Entry) bool) []Entry {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		entries, err := List(root)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if cond(entries) {
			return entries
		}
		if time.Now().After(deadline) {
			t.Fatalf("the registry never reached the wanted state: %+v", entries)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// withoutEnv drops keys from an environment, so a child sees only the values
// the test gives it.
func withoutEnv(env []string, keys ...string) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		drop := false
		for _, key := range keys {
			if strings.HasPrefix(e, key+"=") {
				drop = true
				break
			}
		}
		if !drop {
			out = append(out, e)
		}
	}
	return out
}
