package dispatch

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"dm/internal/plan"
)

// The harness a plan defaults to comes from the process that runs it, not from
// an environment variable: a sin pane carries DM_PANE and DM_SESSION but no
// harness marker, while pi's own shell env carries variables sin never sets.

// harnessWalkLimit bounds the walk. A process tree is shallow, and a broken
// trace that names itself as its own parent must not spin.
const harnessWalkLimit = 64

// Process is one node of the walk: its argv and its parent.
type Process struct {
	Argv []string
	PPID int
}

// detectHarness walks up from pid and answers the nearest harness process: pi,
// sin, or "" when the tree names neither. at reads one process, so a test hands
// it a fake tree instead of building one.
func detectHarness(pid int, at func(int) (Process, bool)) string {
	for i := 0; i < harnessWalkLimit && pid > 0; i++ {
		p, ok := at(pid)
		if !ok {
			return ""
		}
		if h := harnessOf(p.Argv); h != "" {
			return h
		}
		pid = p.PPID
	}
	return ""
}

// harnessOf classifies one command line. pi runs as itself. sin runs either as
// itself or as `dm sin`, the view dm compiles in.
func harnessOf(argv []string) string {
	if len(argv) == 0 || argv[0] == "" {
		return ""
	}
	switch filepath.Base(argv[0]) {
	case plan.HarnessPi:
		return plan.HarnessPi
	case plan.HarnessSin:
		return plan.HarnessSin
	case "dm":
		if len(argv) > 1 && argv[1] == "sin" {
			return plan.HarnessSin
		}
	}
	return ""
}

// runHarness is the harness a run uses: the field the plan names wins, then the
// harness this process was started in, then pi.
func runHarness(p plan.Plan, detected string) string {
	if p.Harness != "" {
		return p.Harness
	}
	if detected != "" {
		return detected
	}
	// The field is empty here, so the plan default is pi.
	return p.HarnessOrDefault()
}

// detectedNote is the one line an operator reads when detection moved the
// harness, and "" when it moved nothing. A plan that names its harness needs no
// note, and a pi result is the default, so neither surprises anyone.
func detectedNote(p plan.Plan, harness string) string {
	if p.Harness != "" || harness == plan.HarnessPi {
		return ""
	}
	return fmt.Sprintf("%s: harness %s, detected from this process\n", p.Encounter, harness)
}

// procAt reads one process from /proc: its argv and its parent.
func procAt(pid int) (Process, bool) {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil || len(raw) == 0 {
		return Process{}, false
	}
	fields := strings.Split(string(raw), "\x00")
	if len(fields) > 0 && fields[len(fields)-1] == "" {
		fields = fields[:len(fields)-1]
	}
	status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return Process{}, false
	}
	ppid, ok := parentPID(string(status))
	if !ok {
		return Process{}, false
	}
	return Process{Argv: fields, PPID: ppid}, true
}

// parentPID reads the PPid line of /proc/<pid>/status.
func parentPID(status string) (int, bool) {
	for _, line := range strings.Split(status, "\n") {
		rest, ok := strings.CutPrefix(line, "PPid:")
		if !ok {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(rest))
		if err != nil {
			return 0, false
		}
		return pid, true
	}
	return 0, false
}
