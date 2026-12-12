package sinview

// The lsof fd answer, shared rather than darwin-only on purpose. The parsing is
// the part that decides whether a pane is spared or closed, and it is pure
// string work; keeping it out of a build tag is what lets a linux host exercise
// it against a real lsof. Only the binding of holdsFile is darwin-specific, in
// lsof_darwin.go.
//
// Why lsof and not an owner-side lock: lsof is already on macOS at /usr/bin/lsof,
// it answers the exact question the /proc read answers, and it needs no change to
// the owner mark or to sin. The escape hatch survives either way: when lsof
// cannot answer, holdsFile says known=false and ownerAlive spares the pane.

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// lsofPath is where a sweep looks for lsof. It is a variable so the darwin tests
// can point it at a directory with no lsof in it, which is how a host without
// lsof looks to every pid.
var lsofPath = "lsof"

// holdsFileViaLsof answers off lsof's field output for one pid. The argv is
// fixed and exec'd without a shell, so no flag is re-read by anything:
//
//	lsof -n -P -F pn -a -p <pid>
//
// -n and -P stop lsof resolving host names and port names, -F pn asks for the
// pid line and one n<path> line per open file, -a ANDs the selections, and -p
// picks the pid. The p field is asked for by name rather than assumed: the pid
// line is how this code tells "this process holds nothing" from "lsof could not
// inspect this process", and lsof omits fields a caller did not request.
//
// No `-d 0-1024`. That flag trims the scan to file descriptors under 1024, and a
// process whose limit sits above that can hold the log on a higher fd: the trim
// would then report not-held for a file the owner holds, and the sweep would
// close a live pane. Leaving -d off lists the cwd and text objects too, which
// can only add a matching name and spare a pane. The two forms err in opposite
// directions and only one of them is safe.
//
// The path form (`lsof ... -- <path>`) is not used either. It refuses a path that
// no longer exists, so a log deleted while still held would read as not held.
// The fd scan prints that case as n<path> (deleted), which the trim below keeps.
//
// This runs one process per candidate pane. The sweep is a start-up pass over
// the shelf, so one lsof per pane is acceptable; a hot path would need a single
// lsof over all pids instead.
func holdsFileViaLsof(pid int, path string) (held, known bool) {
	bin, err := exec.LookPath(lsofPath)
	if err != nil {
		// No lsof: the question cannot be asked here, so the pane is spared.
		return false, false
	}
	argv := []string{"-n", "-P", "-F", "pn", "-a", "-p", strconv.Itoa(pid)}
	out, err := exec.Command(bin, argv...).Output()
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			// lsof could not be run at all: unanswerable, not a no.
			return false, false
		}
		// Exit 1 is lsof's "nothing matched". Whether the process was visible
		// at all is decided below, off its p line.
	}
	want := resolveMatchPath(path)
	seenPid, held := false, false
	for _, line := range strings.Split(string(out), "\n") {
		if line == "" {
			continue
		}
		switch line[0] {
		case 'p':
			if line[1:] == strconv.Itoa(pid) {
				seenPid = true
			}
		case 'n':
			// lsof writes " (deleted)" after a path whose file is gone; the log
			// an owner holds is a live file, so strip it before comparing.
			if resolveMatchPath(strings.TrimSuffix(line[1:], " (deleted)")) == want {
				held = true
			}
		}
	}
	if !seenPid {
		// lsof printed no line for this pid. That is a process it could not
		// inspect, not a process holding nothing, so the question is
		// unanswerable and the pane is spared.
		return false, false
	}
	return held, true
}

// resolveMatchPath puts a path into the form lsof prints, so the two can be
// compared. lsof reports the real path: on macOS /var and /tmp are symlinks into
// /private, and t.TempDir() hands out the unresolved form, so a raw string
// compare reports "not held" for a file the owner really holds. That is the
// unsafe direction, because the sweep would then close a live pane. A path that
// cannot be resolved is used as given, which keeps the comparison exact for the
// ordinary case.
func resolveMatchPath(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		p = real
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return p
}
