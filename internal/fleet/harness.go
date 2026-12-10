package fleet

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"dm/internal/plan"
)

// Harness is one agent binary a lane can run. The table below is the only
// place a harness is spelled: a caller names it, and this type owns the binary,
// the argv builder and the way its program announces that it is up.
type Harness struct {
	name    string
	binary  string
	reports bool
	argv    argvFunc
}

// argvFunc spells one harness's part of a lane's line: the assignments only it
// needs, the program and its flags. It receives the row so the program comes
// from the row's binary field instead of a second literal.
type argvFunc func(h Harness, env []string, role, tools, sessionDir string) []string

// ReadyTimeout is how long a launch waits for a program that reports OSC 7501
// to answer.
const ReadyTimeout = 30 * time.Second

// harnesses is the launch table. Every row carries its own argv builder, so a
// row that names none is refused by HarnessFor instead of launching another
// harness's flags. pi is the default, so a plan that never names a harness gets
// the bytes it always got.
var harnesses = map[string]Harness{
	plan.HarnessPi:  {name: plan.HarnessPi, binary: "pi", reports: true, argv: piArgv},
	plan.HarnessSin: {name: plan.HarnessSin, binary: "dm", reports: true, argv: sinArgv},
}

// HarnessFor resolves the name a plan carries. Empty is pi, because that is
// what a plan with no harness field runs.
func HarnessFor(name string) (Harness, error) {
	if name == "" {
		name = plan.HarnessPi
	}
	h, ok := harnesses[name]
	if !ok {
		return Harness{}, fmt.Errorf("unknown harness %q, want pi or sin", name)
	}
	// A row with no builder would launch the wrong program with another
	// harness's flags, so the table refuses it here.
	if h.argv == nil {
		return Harness{}, fmt.Errorf("harness %q has no argv builder", name)
	}
	return h, nil
}

// Name is the harness as a plan names it.
func (h Harness) Name() string { return h.name }

// Binary is the program the shell line runs.
func (h Harness) Binary() string { return h.binary }

// ReportsStatus reports whether the program answers OSC 7501 when it starts.
// A program that never reports cannot answer the ready poll, and its ready
// sign is the line landing.
//
// sin answers it from its first painted frame, after its terminal is raw, so a
// sin lane keeps the full ReadyTimeout and a brief typed into it is sent rather
// than inserted as a newline.
func (h Harness) ReportsStatus() bool { return h.reports }

// readyDeadline is when the launch poll gives up on a status: ReadyTimeout from
// now for a program that reports one, and now for one that never will. The
// quiet harness settles on the first pass, and a reporting harness keeps the
// wait it always had.
func (h Harness) readyDeadline(now time.Time) time.Time {
	if !h.reports {
		return now
	}
	return now.Add(ReadyTimeout)
}

// Args is the full argv a pane runs after exec env: the lane's environment
// assignments, then the harness's own part. The assignments precede the program
// so the program and every shell under it inherit the lane marker. The row's
// builder spells the rest, so Args names no harness and has no fallthrough. A
// caller holds a Harness from HarnessFor, which refuses a row with no builder.
func (h Harness) Args(env []string, role, tools, sessionDir string) []string {
	argv := make([]string, 0, len(env)+8)
	argv = append(argv, env...)
	return append(argv, h.argv(h, env, role, tools, sessionDir)...)
}

// piArgv is pi's part of the line: no skills, no MCP, a tool allowlist and a
// session directory inside the encounter.
func piArgv(h Harness, _ []string, role, tools, sessionDir string) []string {
	return []string{
		h.binary,
		"--no-skills", "--no-mcp",
		"--tools", toolsOrDefault(role, tools),
		"--session-dir", sessionDir,
	}
}

// sinArgv is sin's part of the line. dm sin has no flag that takes an
// allowlist: --tools is its report switch and refuses a value, so the list
// rides the environment untouched until sin enforces it. -s opens the lane's
// session by name, so the brief lands in the agent. --resume is the startup
// picker: it empties the session id and lists sessions, which discards -s and
// leaves the brief in a fuzzy filter.
func sinArgv(h Harness, env []string, role, tools, sessionDir string) []string {
	return []string{
		"DM_TOOLS=" + toolsOrDefault(role, tools),
		h.binary, "sin", "-s", laneSession(env, sessionDir),
	}
}

// toolsOrDefault is the allowlist a lane gets when the plan names none: the
// role decides whether the lane may edit.
func toolsOrDefault(role, tools string) string {
	if tools != "" {
		return tools
	}
	if plan.Writes(role) {
		return "read,bash,edit,write"
	}
	return "read,bash"
}

// laneSession is the sin session a lane opens: the encounter and the minion,
// so two encounters whose lanes share a workspace never share a log. The
// session directory is the fallback, and main is the last resort, which is
// what dm sin itself defaults to.
func laneSession(env []string, sessionDir string) string {
	var encounter, minion string
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "DM_ENCOUNTER="); ok {
			encounter = v
		}
		if v, ok := strings.CutPrefix(e, "DM_MINION="); ok {
			minion = v
		}
	}
	switch {
	case encounter != "" && minion != "":
		return encounter + "-" + minion
	case minion != "":
		return minion
	}
	if base := filepath.Base(sessionDir); base != "" && base != "." && base != string(filepath.Separator) {
		return base
	}
	return "main"
}
