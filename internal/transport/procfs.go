package transport

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dm/internal/pidsig"
)

// lockHolderPIDs returns the pids that have the session's lock file open. It
// reads procfs fd tables rather than /proc/locks so a holder whose lock file
// was already unlinked is still named: the fd link carries the path it was
// opened under, with a " (deleted)" suffix once the inode is gone.
func lockHolderPIDs(dir string) []int {
	lock, err := filepath.Abs(filepath.Join(dir, "server.lock"))
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var out []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		fds, err := os.ReadDir(filepath.Join("/proc", e.Name(), "fd"))
		if err != nil {
			continue
		}
		for _, fd := range fds {
			target, err := os.Readlink(filepath.Join("/proc", e.Name(), "fd", fd.Name()))
			if err != nil {
				continue
			}
			if target == lock || strings.HasPrefix(target, lock+" ") {
				out = append(out, pid)
				break
			}
		}
	}
	return out
}

// serverForSession reports whether pid's command line names this session. A dm
// server is "__server -s <name>", and the name is what keeps one session's reset
// from signalling another's server.
func serverForSession(pid int, name string) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return false
	}
	args := strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-s" {
			return args[i+1] == name
		}
	}
	return false
}

// childPIDs returns the direct children of pid from procfs. A missing file
// means the process is gone or has no children.
func childPIDs(pid int) []int {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/children", pid, pid))
	if err != nil {
		return nil
	}
	var out []int
	for _, f := range strings.Fields(string(b)) {
		if n, err := strconv.Atoi(f); err == nil && n > 0 {
			out = append(out, n)
		}
	}
	return out
}

// readPID reads a pid file. A missing or malformed file is not a pid, and
// neither is a value above math.MaxInt32: the kernel reads a pid as a 32-bit
// signed int, so 4294967295 would wrap to -1.
func readPID(path string) (int, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 || pid > math.MaxInt32 {
		return 0, false
	}
	return pid, true
}

// processAlive reports whether pid names a running process. A process owned by
// another user answers EPERM, which still means it is alive. A zombie has
// exited and only waits to be reaped, so it is not alive.
func processAlive(pid int) bool {
	if !pidsig.Alive(pid) {
		return false
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return true
	}
	// The state is the field after the parenthesised command name.
	if i := strings.LastIndexByte(string(b), ')'); i >= 0 && i+2 < len(b) {
		return b[i+2] != 'Z'
	}
	return true
}

// waitGone waits up to d for pid to exit and reports whether it did.
func waitGone(pid int, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		if !processAlive(pid) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
}
