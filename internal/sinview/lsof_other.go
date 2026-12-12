//go:build !darwin

package sinview

// The fd answer off a process filesystem, for every build that is not darwin.
// The build tag pairs this file with lsof_unix.go, which carries darwin's
// answer: the two are one seam and the tag is what selects them, the way
// internal/pane splits hup_unix.go from hup_js.go.
//
// Linux is the platform that matters, because /proc is its fd table. A host
// with no /proc lands on the unreadable branch below, which answers unanswerable
// and spares the pane.

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// holdsFileOnHost reads /proc/<pid>/fd and looks for path among the targets.
// An unreadable fd directory means the question could not be asked here, which
// is the third answer and not a silent no.
func holdsFileOnHost(pid int, path string) (held, known bool) {
	fdDir := filepath.Join(procRoot, strconv.Itoa(pid), "fd")
	entries, err := os.ReadDir(fdDir)
	if err != nil {
		// No /proc, or a process whose fds this user may not read: the question
		// is unanswerable here, and an unanswerable question spares the pane.
		return false, false
	}
	want := path
	if abs, err := filepath.Abs(want); err == nil {
		want = abs
	}
	for _, e := range entries {
		target, err := os.Readlink(filepath.Join(fdDir, e.Name()))
		if err != nil {
			continue
		}
		// readlink writes the word deleted after a path whose file is gone; the
		// log an owner holds is a live file, so strip it before comparing.
		target = strings.TrimSuffix(target, " (deleted)")
		if target == want {
			return true, true
		}
	}
	return false, true
}

// holdsFile is bound here on every platform that is not darwin.
func init() { holdsFile = holdsFileOnHost }
