package cli

// The record lane as an operator uses it: two processes, the real binary, a real
// session, a real pane. This is the gate the record stream has to pass, and it
// exists because the lane's other tests drive fixtures: a fake pane, an
// in-process viewer, or a write made by the test through the session socket.
// Each of those hides the shape below, where dm watch and dm write-to are two
// separate client connections to a session that dm new spawned.

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// liveEnv is the environment one dm process gets: a private state root and a
// plain shell, so the pane behaves the same on every host.
func liveEnv(root string) []string {
	env := make([]string, 0, len(os.Environ())+2)
	for _, e := range os.Environ() {
		switch {
		case strings.HasPrefix(e, "DM_STATE="), strings.HasPrefix(e, "SHELL="), strings.HasPrefix(e, "XDG_STATE_HOME="):
			continue
		}
		env = append(env, e)
	}
	return append(env, "DM_STATE="+root, "SHELL=/bin/sh")
}

// buildCount counts every `go build` this test binary runs, so a test can
// prove a second caller adds none.
var buildCount atomic.Int64

// The shared build: one build per test binary, in one directory under the
// system temp root, linked into each caller's own temp dir.
var (
	sharedDMMu   sync.Mutex
	sharedDMDir  string // created on the first build, removed by TestMain
	sharedDMPath string // the one built binary, empty until built
)

// sharedDM builds this module's binary once and returns the path of that one
// build, so the test drives what an operator runs.
func sharedDM() (string, error) {
	sharedDMMu.Lock()
	defer sharedDMMu.Unlock()
	if sharedDMPath != "" {
		return sharedDMPath, nil
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "dmbuild-cli-")
	if err != nil {
		return "", err
	}
	sharedDMDir = dir
	bin := filepath.Join(dir, "dm")
	cmd := exec.Command("go", "build", "-o", bin, ".")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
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

// buildDM builds this module's binary, so the test drives what an operator
// runs. The build runs once per test binary; this returns a link to it in the
// test's own temp dir.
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

// TestWatchStreamsALineFromASeparateWrite is the gate: watch subscribes, an
// operator types from another process, and the typed line arrives as a record.
func TestWatchStreamsALineFromASeparateWrite(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a session and two dm processes")
	}
	bin := buildDM(t)
	root := t.TempDir()
	env := liveEnv(root)
	const sess = "watchlive"
	const marker = "MARKER-LIVE"

	start := exec.Command(bin, "new", "-s", sess)
	start.Env = env
	if out, err := start.CombinedOutput(); err != nil {
		t.Fatalf("dm new: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		kill := exec.Command(bin, "kill", "-s", sess)
		kill.Env = env
		_ = kill.Run()
	})

	watch := exec.Command(bin, "watch", "-s", sess)
	watch.Env = env
	stdout, err := watch.StdoutPipe()
	if err != nil {
		t.Fatalf("watch stdout: %v", err)
	}
	if err := watch.Start(); err != nil {
		t.Fatalf("watch start: %v", err)
	}
	t.Cleanup(func() {
		_ = watch.Process.Kill()
		_ = watch.Wait()
	})

	subscribed := make(chan struct{})
	found := make(chan string, 1)
	go func() {
		var once bool
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
		for sc.Scan() {
			line := sc.Text()
			if !once && strings.Contains(line, `"t":"snapshot"`) {
				once = true
				close(subscribed)
			}
			if strings.Contains(line, `"t":"line"`) && strings.Contains(line, marker) {
				select {
				case found <- line:
				default:
				}
			}
		}
	}()

	select {
	case <-subscribed:
	case <-time.After(20 * time.Second):
		t.Fatal("dm watch never reached a subscribed stream")
	}
	// A quiet moment, so the write lands after the burst and not inside it.
	time.Sleep(2 * time.Second)

	write := exec.Command(bin, "write-to", "w1p1", "-s", sess, "--msg", "echo "+marker, "--enter")
	write.Env = env
	if out, err := write.CombinedOutput(); err != nil {
		t.Fatalf("dm write-to: %v\n%s", err, out)
	}

	select {
	case line := <-found:
		t.Logf("the record arrived: %s", line)
	case <-time.After(15 * time.Second):
		t.Fatalf("dm watch received no line record carrying %q: the lane is not live for a separate write", marker)
	}
}

// TestBuildOnce is the regression the shared build answers: a second caller
// builds nothing. It is sequential on purpose, so no other test moves
// buildCount while this one reads it.
func TestBuildOnce(t *testing.T) {
	a := buildDM(t)
	first := buildCount.Load()
	if first < 1 {
		t.Fatal("buildDM did not build: the count is 0")
	}
	b := buildDM(t)
	if got := buildCount.Load(); got != first {
		t.Fatalf("a second buildDM moved the count from %d to %d: it must build once per test binary", first, got)
	}
	shared, err := sharedDM()
	if err != nil {
		t.Fatalf("shared build: %v", err)
	}
	fa, err := os.Stat(a)
	if err != nil {
		t.Fatalf("stat %s: %v", a, err)
	}
	fb, err := os.Stat(b)
	if err != nil {
		t.Fatalf("stat %s: %v", b, err)
	}
	fs, err := os.Stat(shared)
	if err != nil {
		t.Fatalf("stat %s: %v", shared, err)
	}
	if !os.SameFile(fa, fs) || !os.SameFile(fb, fs) {
		t.Fatal("the caller's binary is not a link to the shared build")
	}
	if a == b {
		t.Fatalf("two callers share one path %s", a)
	}
}
