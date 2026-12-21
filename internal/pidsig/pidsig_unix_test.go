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
		{
			name: "pid 2^32-1 wraps to -1 and signals every process",
			pid:  4294967295,
			want: "would wrap it to a negative pid",
		},
		{
			name: "pid 2^32 wraps to 0 and signals this process group",
			pid:  4294967296,
			want: "would wrap it to a negative pid",
		},
		{
			name: "pid 2^32+1 wraps to 1 and signals init",
			pid:  4294967297,
			want: "would wrap it to a negative pid",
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
		{name: "group 2^32-1 wraps to pid -1", pgid: 4294967295, want: "its negation wraps to a negative pid"},
		{name: "group 2^32 wraps to pid 0", pgid: 4294967296, want: "its negation wraps to a negative pid"},
		{name: "group 2^32+1 wraps to pid 1", pgid: 4294967297, want: "its negation wraps to a negative pid"},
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
		t.Fatal("SignalGroup(pgid, 0) returned nil, want a refusal")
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

// TestSignalWrapNeverReachesTheSyscall proves the pid bound is a guard and not
// a lucky failure. The kernel reads the pid argument as a 32-bit signed int, so
// 4294967295 wraps to -1 and 4294967296 to 0. Both refusals must run before the
// syscall. The probe signal is SIGCONT, which only resumes a stopped process,
// so a broken guard would harm nothing here.
func TestSignalWrapNeverReachesTheSyscall(t *testing.T) {
	for _, pid := range []int{4294967295, 4294967296, 4294967297} {
		err := Signal(pid, syscall.SIGCONT)
		if err == nil {
			t.Fatalf("Signal(%d, SIGCONT) returned nil, want a refusal", pid)
		}
		if !strings.Contains(err.Error(), "would wrap it to a negative pid") {
			t.Errorf("Signal(%d, SIGCONT) = %q, want the wrap named", pid, err)
		}
		if !strings.Contains(err.Error(), "every process this user owns") {
			t.Errorf("Signal(%d, SIGCONT) = %q, want the danger named", pid, err)
		}
	}
	if !Alive(os.Getpid()) {
		t.Fatal("the test process is gone after the wrap refusals")
	}
}

// TestSignalGroupWrapNeverReachesTheSyscall proves the group bound the same
// way. pgid 4294967297 negates to -4294967297, whose low 32 bits are -1, so an
// unguarded door would send kill(-1, SIGCONT).
func TestSignalGroupWrapNeverReachesTheSyscall(t *testing.T) {
	for _, pgid := range []int{4294967295, 4294967296, 4294967297} {
		err := SignalGroup(pgid, syscall.SIGCONT)
		if err == nil {
			t.Fatalf("SignalGroup(%d, SIGCONT) returned nil, want a refusal", pgid)
		}
		if !strings.Contains(err.Error(), "its negation wraps to a negative pid") {
			t.Errorf("SignalGroup(%d, SIGCONT) = %q, want the wrap named", pgid, err)
		}
	}
	if !Alive(os.Getpid()) {
		t.Fatal("the test process is gone after the wrap refusals")
	}
}

// TestSignalRefusesSignalAboveTheKernelRange pins the upper signal bound. A
// value like 1<<32+9 is read by the kernel as 9, which is SIGKILL, so the door
// must refuse it before the syscall. No signal is sent here: the refusal is the
// whole assertion.
func TestSignalRefusesSignalAboveTheKernelRange(t *testing.T) {
	pid := os.Getpid()
	err := Signal(pid, syscall.Signal(1<<32+9))
	if err == nil {
		t.Fatalf("Signal(%d, 1<<32+9) returned nil, want a refusal", pid)
	}
	if !strings.Contains(err.Error(), "above 64") {
		t.Errorf("Signal(%d, 1<<32+9) = %q, want the range named", pid, err)
	}
	if strings.Contains(err.Error(), "use Alive") {
		t.Errorf("Signal(%d, 1<<32+9) = %q, a signal above the range is not an existence test", pid, err)
	}
	// The bound is inclusive: 64 is the highest signal the kernel names.
	if err := checkSignal(pid, 64, false); err != nil {
		t.Errorf("checkSignal(pid, 64) = %v, want the top of the range accepted", err)
	}
	if err := checkSignal(pid, 65, false); err == nil {
		t.Error("checkSignal(pid, 65) = nil, want a refusal")
	}
}

// TestAliveOutOfRangeIsFalse proves Alive never asks the kernel about a pid it
// cannot name. 4294967296 wraps to pid_t 0, which answers the existence test
// with nil, so Alive would report a live process that names nothing.
func TestAliveOutOfRangeIsFalse(t *testing.T) {
	for _, pid := range []int{4294967296, 1099511627776} {
		if Alive(pid) {
			t.Errorf("Alive(%d) = true, want false: the pid is out of the kernel's range", pid)
		}
	}
}

// TestSignalBelowTheBoundStillWorks proves the bound did not close the door on
// a real process. The target is a child this test starts, signalled with
// SIGCONT, which only resumes a stopped process.
func TestSignalBelowTheBoundStillWorks(t *testing.T) {
	cmd := exec.Command("/bin/sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the child: %v", err)
	}
	// The pid is read at Start time, never from the Process afterwards: Release
	// sets it to -1.
	pid := cmd.Process.Pid
	t.Cleanup(func() {
		_ = Signal(pid, syscall.SIGKILL)
		_, _ = cmd.Process.Wait()
	})
	if err := Signal(pid, syscall.SIGCONT); err != nil {
		t.Fatalf("Signal(%d, SIGCONT) = %v, want the door to deliver to a live child", pid, err)
	}
	if !Alive(pid) {
		t.Errorf("Alive(%d) = false for a child this test started", pid)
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
