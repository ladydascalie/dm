//go:build unix

package pidsig

// The unix tests cover the real door: every refusal names the pid and the
// danger, and one refusal is proved not to reach the syscall at all.

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// TestSignalRefusesBadPid is the table of pids Signal must refuse before the
// syscall. A refusal is an error, never a silent no-op, and the -1 row names
// the danger: kill(-1, SIGKILL) is the call that took the operator's session.
func TestSignalRefusesBadPid(t *testing.T) {
	tests := []struct {
		name string
		pid  int
		want string
	}{
		{
			name: "minus one names every process",
			pid:  -1,
			want: "every process this user owns",
		},
		{
			name: "zero names the process group",
			pid:  0,
			want: "every process in this process group",
		},
		{
			name: "a negative pid is not a pid",
			pid:  -1000,
			want: "a pid is a positive number",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Signal(tt.pid, syscall.SIGKILL)
			if err == nil {
				t.Fatalf("Signal(%d, SIGKILL) returned nil, want a refusal", tt.pid)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Signal(%d, SIGKILL) = %q, want the message to name %q", tt.pid, err, tt.want)
			}
			if !strings.Contains(err.Error(), "pidsig: refusing to signal pid") {
				t.Errorf("Signal(%d, SIGKILL) = %q, want the refusal prefix", tt.pid, err)
			}
			if want := strconv.Itoa(tt.pid); !strings.Contains(err.Error(), want) {
				t.Errorf("Signal(%d, SIGKILL) = %q, want the message to name the pid %s", tt.pid, err, want)
			}
		})
	}
}

// TestSignalMinusOneNeverReachesTheSyscall proves the -1 refusal is a guard and
// not a lucky failure. The test process is uid 1000 and may signal itself, so a
// syscall.Kill(-1, SIGKILL) that ran would kill this test binary at once.
func TestSignalMinusOneNeverReachesTheSyscall(t *testing.T) {
	err := Signal(-1, syscall.SIGKILL)
	if err == nil {
		t.Fatal("Signal(-1, SIGKILL) returned nil")
	}
	if !strings.Contains(err.Error(), "every process this user owns") {
		t.Fatalf("Signal(-1, SIGKILL) = %q, want the danger named", err)
	}
	if !Alive(os.Getpid()) {
		t.Fatal("the test process is gone after Signal(-1, SIGKILL)")
	}
}

// TestSignalRefusesSignalZero pins which rule refuses Signal(pid, 0): the
// signal-number rule, not the pid rule. The pid is the test's own, which is
// positive and valid, so only the signal guard can refuse it.
func TestSignalRefusesSignalZero(t *testing.T) {
	pid := os.Getpid()
	err := Signal(pid, 0)
	if err == nil {
		t.Fatalf("Signal(%d, 0) returned nil, want a refusal", pid)
	}
	if !strings.Contains(err.Error(), "refusing signal 0") {
		t.Errorf("Signal(%d, 0) = %q, want the signal-number rule to refuse it", pid, err)
	}
	if !strings.Contains(err.Error(), "use Alive") {
		t.Errorf("Signal(%d, 0) = %q, want the message to point at Alive", pid, err)
	}
	if strings.Contains(err.Error(), "refusing to signal pid") {
		t.Errorf("Signal(%d, 0) = %q, refused by the pid rule, want the signal rule", pid, err)
	}
	if !Alive(pid) {
		t.Errorf("Alive(%d) = false, want true for this test process", pid)
	}
}

// TestSignalGroupRefusesBadGroup is the table of group ids SignalGroup must
// refuse. It negates its argument, so a negative group id would turn into a
// positive pid and signal a process nobody named.
func TestSignalGroupRefusesBadGroup(t *testing.T) {
	tests := []struct {
		name string
		pgid int
		want string
	}{
		{name: "one negates to pid minus one", pgid: 1, want: "every process this user owns"},
		{name: "zero names this process group", pgid: 0, want: "every process in this process group"},
		{name: "minus one would become pid 1", pgid: -1, want: "would signal pid 1"},
		{name: "a negative group id is not a group id", pgid: -1000, want: "a group id is a positive number"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := SignalGroup(tt.pgid, syscall.SIGKILL)
			if err == nil {
				t.Fatalf("SignalGroup(%d, SIGKILL) returned nil, want a refusal", tt.pgid)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("SignalGroup(%d, SIGKILL) = %q, want the message to name %q", tt.pgid, err, tt.want)
			}
			if !strings.Contains(err.Error(), "pidsig: refusing to signal process group") {
				t.Errorf("SignalGroup(%d, SIGKILL) = %q, want the refusal prefix", tt.pgid, err)
			}
		})
	}
}

// TestSignalGroupRefusesSignalZero pins that the group door uses the same
// signal-number rule as Signal. The pgid is this test's own pid, which the
// group rule accepts, so only the signal rule can refuse it.
func TestSignalGroupRefusesSignalZero(t *testing.T) {
	err := SignalGroup(os.Getpid(), 0)
	if err == nil {
		t.Fatal("SignalGroup(1, 0) returned nil, want a refusal")
	}
	if !strings.Contains(err.Error(), "refusing signal 0") {
		t.Errorf("SignalGroup(pgid, 0) = %q, want the signal-number rule to refuse it", err)
	}
	if strings.Contains(err.Error(), "refusing to signal process group") {
		t.Errorf("SignalGroup(pgid, 0) = %q, refused by the group rule, want the signal rule", err)
	}
}

// TestSignalGroupOneNeverReachesTheSyscall proves the pgid-1 refusal is a guard
// and not a lucky failure. SignalGroup negates its argument, so pgid 1 would
// call syscall.Kill(-1, sig), which signals every process this user owns. The
// test process is uid 1000 and may signal itself, so that call would kill this
// test binary at once.
func TestSignalGroupOneNeverReachesTheSyscall(t *testing.T) {
	err := SignalGroup(1, syscall.SIGKILL)
	if err == nil {
		t.Fatal("SignalGroup(1, SIGKILL) returned nil, want a refusal")
	}
	if !strings.Contains(err.Error(), "every process this user owns") {
		t.Fatalf("SignalGroup(1, SIGKILL) = %q, want the danger named", err)
	}
	if !Alive(os.Getpid()) {
		t.Fatal("the test process is gone after SignalGroup(1, SIGKILL)")
	}
}

// TestSignalRefusesNegativeSignal pins which rule refuses a negative signal
// and the message it gives: a negative number is not a signal, so the message
// must not tell the caller to call Alive.
func TestSignalRefusesNegativeSignal(t *testing.T) {
	pid := os.Getpid()
	err := Signal(pid, -9)
	if err == nil {
		t.Fatalf("Signal(%d, -9) returned nil, want a refusal", pid)
	}
	if !strings.Contains(err.Error(), "a signal number is a positive integer") {
		t.Errorf("Signal(%d, -9) = %q, want the negative-signal message", pid, err)
	}
	if strings.Contains(err.Error(), "use Alive") {
		t.Errorf("Signal(%d, -9) = %q, a negative signal is not an existence test", pid, err)
	}
	if strings.Contains(err.Error(), "refusing to signal pid") {
		t.Errorf("Signal(%d, -9) = %q, refused by the pid rule, want the signal rule", pid, err)
	}
}

// TestAlive covers the four states Alive must tell apart.
func TestAlive(t *testing.T) {
	self := os.Getpid()
	if !Alive(self) {
		t.Errorf("Alive(%d) = false, want true for this test process", self)
	}
	if Alive(0) {
		t.Error("Alive(0) = true, want false: 0 is not a pid")
	}
	if Alive(-1) {
		t.Error("Alive(-1) = true, want false: -1 is not a pid")
	}

	// A pid that has exited and been reaped names no process.
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the child: %v", err)
	}
	// The pid is read before Wait, never from the Process afterwards: Release
	// sets it to -1.
	pid := cmd.Process.Pid
	if err := cmd.Wait(); err != nil {
		t.Fatalf("wait for the child: %v", err)
	}
	if Alive(pid) {
		t.Errorf("Alive(%d) = true for a reaped child, want false", pid)
	}
}

// TestSignalESRCHIsWrapped proves the syscall's ESRCH reaches the caller
// wrapped, so a caller that does not care says so with errors.Is.
func TestSignalESRCHIsWrapped(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the child: %v", err)
	}
	pid := cmd.Process.Pid
	if err := cmd.Wait(); err != nil {
		t.Fatalf("wait for the child: %v", err)
	}
	err := Signal(pid, syscall.SIGTERM)
	if err == nil {
		t.Fatalf("Signal(%d, SIGTERM) returned nil for a reaped child", pid)
	}
	if !errors.Is(err, syscall.ESRCH) {
		t.Errorf("Signal(%d, SIGTERM) = %v, want errors.Is(err, syscall.ESRCH)", pid, err)
	}
}
