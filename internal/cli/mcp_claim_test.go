package cli

// The pid claim: the host records itself only once its socket answers, and a
// release must not race a write into existence. The claim runs beside the host,
// so serve never waits for it, but the release joins it, so a pid can never
// land after the release and name a host that is gone.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"dm/internal/paths"
)

// mcpClaimNonce is the nonce a stand-in host publishes, and mcpClaimNonceName
// is the file the claim reads it from.
const (
	mcpClaimNonce     = "0123456789abcdef0123456789abcdef"
	mcpClaimNonceName = "mcp.nonce"
)

// mcpClaimSession makes one session's directory for a claim test.
func mcpClaimSession(t *testing.T) (root, dir string) {
	t.Helper()
	root = t.TempDir()
	dir = paths.SessionDirAt(root, "main")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("session dir: %v", err)
	}
	return root, dir
}

// mcpClaimNonceFile writes the nonce a serving host publishes, so the claim
// takes this session for its own.
func mcpClaimNonceFile(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, mcpClaimNonceName)
	if err := os.WriteFile(path, []byte(mcpClaimNonce), 0o600); err != nil {
		t.Fatalf("nonce: %v", err)
	}
	return path
}

// mcpClaimStandIn starts a process that stays alive for the test, so a pid file
// naming it is another host's. It is killed and reaped on cleanup.
func mcpClaimStandIn(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the stand-in host: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})
	return cmd.Process.Pid
}

// TestMCPClaimReleaseLeavesNoPID proves a release right after a claim leaves no
// pid file: the claim gives up on the release's stop, and the release reads a
// file that cannot gain a pid afterwards.
func TestMCPClaimReleaseLeavesNoPID(t *testing.T) {
	root, dir := mcpClaimSession(t)
	mcpClaimNonceFile(t, dir)
	pidPath := filepath.Join(dir, mcpPIDName)

	release := mcpClaimPID(root, "main")
	release()

	if _, err := os.Stat(pidPath); !os.IsNotExist(err) {
		t.Fatalf("a release left the pid file behind: %v", err)
	}
}

// TestMCPClaimWaitsForTheWrite is the regression test. A named pipe stands in
// for the nonce, so the claim blocks inside the read and the release runs while
// the claim is still unsettled. The release must not return until that claim
// has written or given up. A release that does not join it returns first, the
// claim then writes, and a pid file names a host that is gone.
func TestMCPClaimWaitsForTheWrite(t *testing.T) {
	root, dir := mcpClaimSession(t)
	noncePath := filepath.Join(dir, mcpClaimNonceName)
	if err := syscall.Mkfifo(noncePath, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	pidPath := filepath.Join(dir, mcpPIDName)

	release := mcpClaimPID(root, "main")
	// The claim ticks every mcpClaimPoll. Give it several ticks to block in the
	// nonce read, so the release below meets a claim that is still unsettled.
	time.Sleep(10 * mcpClaimPoll)

	released := make(chan struct{})
	go func() {
		release()
		close(released)
	}()
	// A release that does not join the claim returns here. One that joins is
	// still waiting, which is the whole point.
	time.Sleep(50 * time.Millisecond)

	// The nonce lands now. The claim reads it, finds no live pid, and writes.
	// The write end rendezvous with the reader the claim holds open, so a claim
	// that never reached the read would block here; the timeout says so instead
	// of hanging the suite.
	wrote := make(chan error, 1)
	go func() {
		f, err := os.OpenFile(noncePath, os.O_WRONLY, 0)
		if err != nil {
			wrote <- err
			return
		}
		_, err = f.WriteString(mcpClaimNonce)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		wrote <- err
	}()
	select {
	case err := <-wrote:
		if err != nil {
			t.Fatalf("write the nonce: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the claim never opened the nonce pipe")
	}

	<-released
	// A release that joins the claim has settled it: nothing can write after
	// this. A release that does not join it leaves the claim free to land its
	// pid in this window, which is the bug the test names.
	time.Sleep(100 * time.Millisecond)
	if _, err := os.Stat(pidPath); !os.IsNotExist(err) {
		t.Fatalf("a pid file appeared after the release: %v", err)
	}
}

// TestMCPClaimLeavesALivePIDAlone proves a claim against a session another host
// already records gives up without writing: the pid file still names that host.
func TestMCPClaimLeavesALivePIDAlone(t *testing.T) {
	root, dir := mcpClaimSession(t)
	mcpClaimNonceFile(t, dir)
	pidPath := filepath.Join(dir, mcpPIDName)
	first := mcpClaimStandIn(t)
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(first)), 0o600); err != nil {
		t.Fatalf("pid file: %v", err)
	}

	release := mcpClaimPID(root, "main")
	// Let the claim read the live pid and give up before the release.
	time.Sleep(3 * mcpClaimPoll)
	release()

	have, err := readPID(pidPath)
	if err != nil {
		t.Fatalf("the claim removed the live pid: %v", err)
	}
	if have == os.Getpid() {
		t.Fatalf("the claim recorded itself over the live host %d", first)
	}
	if have != first {
		t.Fatalf("the pid file names %d, want the live host %d", have, first)
	}
}

// TestMCPServeRefusesAnAlreadyServedSession proves a second host refuses
// instead of overwriting a live pid: the verb errors on the answered socket and
// the pid file keeps naming the first host.
func TestMCPServeRefusesAnAlreadyServedSession(t *testing.T) {
	host := startFakeMCPHost(t, "main", nil)
	writeMCPFile(t, `{"mcpServers":{}}`)
	dir := paths.SessionDirAt(host.root, "main")
	holdSessionLock(t, dir)
	pidPath := filepath.Join(dir, mcpPIDName)
	first := mcpClaimStandIn(t)
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(first)), 0o600); err != nil {
		t.Fatalf("pid file: %v", err)
	}

	err := Run([]string{"mcp", "serve", "-s", "main"})
	if err == nil || !strings.Contains(err.Error(), "already served") {
		t.Fatalf("a second serve = %v, want an already-served refusal", err)
	}
	have, readErr := readPID(pidPath)
	if readErr != nil {
		t.Fatalf("the refused host removed the live pid: %v", readErr)
	}
	if have != first {
		t.Fatalf("the refused host left pid %d, want the first host %d", have, first)
	}
}
