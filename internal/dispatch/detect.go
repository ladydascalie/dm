package dispatch

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"dm/internal/keymap"
	"dm/internal/plan"
)

// The harness a plan defaults to comes from the config.kdl plan-harness node,
// then from the process that runs it, not from an environment variable: a sin
// pane carries DM_PANE and DM_SESSION but no harness marker, while pi's own
// shell env carries variables sin never sets.

// harnessEnv is the marker a harness puts on every command it runs. sin writes
// it into its shelf-pane line; the walk reads it before anything else, because
// sin is a sibling of the command, not an ancestor.
const harnessEnv = "DM_HARNESS"

// loadDefaultConfig reads the config a plan-harness default comes from. It is a
// seam so a test hands SpawnMinions a config instead of writing one to disk.
var loadDefaultConfig = readDefaultConfig

// readDefaultConfig reads the config file's text and parses it. It writes
// nothing: keymap.LoadPath saves config.kdl.good on a clean parse, so a lane
// spawn would rewrite the config state files as a side effect. A missing or
// unreadable file, and any parse error, give the empty node, because a config
// must never stop a spawn.
func readDefaultConfig() *keymap.Config {
	path, err := keymap.DefaultPath()
	if err != nil {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	cfg, err := keymap.ParseConfig(string(data))
	if err != nil {
		return nil
	}
	return cfg
}

// planHarnessDefault is the plan-harness node the config carries, or "" when
// the file is missing, unreadable or names no node. A config that cannot be
// read is the empty node: it must never stop a spawn.
func planHarnessDefault() string {
	return loadDefaultConfig().PlanHarness()
}

// planHarnessForRun resolves the harness one up spawns, and the note that says
// detection moved it. Detection runs only when the plan names no harness and
// the config names no node, so the note stays silent when the config node
// chose: the operator set that node, so nothing surprised them.
func planHarnessForRun(p plan.Plan, configDefault string, detect func() string) (string, string) {
	detected := ""
	if p.Harness == "" && configDefault == "" {
		detected = detect()
	}
	name := runHarness(p, configDefault, detected)
	if configDefault != "" {
		return name, ""
	}
	return name, detectedNote(p, name)
}

// harnessWalkLimit bounds the walk. A process tree is shallow, and a broken
// trace that names itself as its own parent must not spin.
const harnessWalkLimit = 64

// Process is one node of the walk: its argv and its parent.
type Process struct {
	Argv []string
	PPID int
}

// detectHarness answers the harness this process runs under: the marker a
// harness put in its environment, then the nearest harness ancestor, then ""
// when neither names one. at and env are parameters, so a test hands it a fake
// tree and a fake environment instead of building either.
func detectHarness(pid int, at func(int) (Process, bool), env func(string) string) string {
	if env != nil {
		if h := markerHarness(env(harnessEnv)); h != "" {
			return h
		}
	}
	return walkHarness(pid, at)
}

// markerHarness accepts only the two harness names. A stray variable is not a
// refusal: an unknown value falls through to the walk, because a bad export
// must not stop a plan.
func markerHarness(v string) string {
	switch v {
	case plan.HarnessPi, plan.HarnessSin:
		return v
	}
	return ""
}

// walkHarness walks up from pid and answers the nearest harness process: pi,
// sin, or "" when the tree names neither.
func walkHarness(pid int, at func(int) (Process, bool)) string {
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
// plan-harness node the config carries, then the harness this process was
// started in, then pi. configDefault is "" when the config named no node.
func runHarness(p plan.Plan, configDefault, detected string) string {
	if p.Harness != "" {
		return p.Harness
	}
	if configDefault != "" {
		return configDefault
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
