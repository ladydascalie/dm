package sinview

// The dm side of the harness, ported from sin's pane.go, ask.go and status.go:
// where a command runs, how a question reaches the reader, and the two
// attention channels. sin talked to dm through its CLI; these adapters do the
// same, because the command surface is the stable contract.

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"dm/internal/cells"
	"dm/internal/sin"
)

// sinShelfGroup is the shelf group sin's panes join, so the sidebar keeps them
// under one subheader and out of the operator's dev runs.
const sinShelfGroup = "sin"

// ownerSep joins the three parts of an owner mark. A session id is
// [A-Za-z0-9._-], so a tab can never be part of one and the split is
// unambiguous.
const ownerSep = "\t"

// owner is who owns a shelf pane: the sin session that made it, the pid of the
// sin process, and the path of that session's log. A sweep reads all three to
// decide whether the owner still runs: the pid must be alive and must still
// hold the log open.
type owner struct {
	session string
	pid     int
	log     string
}

// formatOwner renders an owner mark as
//
//	<session id> TAB <pid> TAB <log path>
//
// That is the value sin puts in a shelf pane's owner field. dm stores the
// string and echoes it, and reads no meaning into it.
func formatOwner(o owner) string {
	return o.session + ownerSep + strconv.Itoa(o.pid) + ownerSep + o.log
}

// parseOwner reads a mark back into its three parts. It answers false for
// anything that is not the shape formatOwner writes, the empty string
// included, so a sweep can tell a mark it wrote from a value some other
// program left in the field.
func parseOwner(s string) (owner, bool) {
	parts := strings.SplitN(s, ownerSep, 3)
	if len(parts) != 3 {
		return owner{}, false
	}
	id, pid, log := parts[0], parts[1], parts[2]
	if !isSessionID(id) || log == "" {
		return owner{}, false
	}
	n, err := strconv.Atoi(pid)
	if err != nil || n <= 0 {
		return owner{}, false
	}
	return owner{session: id, pid: n, log: log}, true
}

// isSessionID reports whether s is a sin session id: one or more of the letters,
// digits and the three punctuation marks a log's file name may hold.
func isSessionID(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

// harnessEnv marks every command sin runs, so the command and every child it
// starts can name the harness they run under. dispatch's harness walk reads the
// same name.
const harnessEnv = "DM_HARNESS"

// dmRunner is sin's Runner over dm's CLI: a command leaves as text written into
// a shelf pane, and the pane owns the shell, the environment and the
// scrollback. sin keeps one shelf pane per session, so the operator can scroll
// it and the shell survives a sin restart.
type dmRunner struct {
	session string
	pane    string
	name    string
	root    string
	// state is sin's state root. The shelf's script lives under it, so the
	// file is regenerable and never a config path.
	state   string
	log     *sin.Session
	reclaim bool
	// shelf is every background run this session started, by pane id, so the
	// close takes the ones whose command outlived the session with it.
	shelf []string
	// group is the shelf group every pane this runner creates joins. The live
	// session sets it, so its shell and the code bridge share one subheader
	// away from the operator's dev runs. Empty is the default group, which the
	// report runner keeps: a report is not the operator's sin.
	group string
	// cli is the dm call this runner reaches. It defaults to dmCLI; a test
	// swaps it to make the transport fail without a fake binary.
	cli func(ctx context.Context, dir string, args ...string) (string, error)
	// sweepSkip is the session id whose shelf panes the sweep leaves alone. It
	// is set from the run's own id before any log opens, so the sweep runs on
	// the one path that has no log yet, and adoption and the sweep cannot
	// disagree about which pane is this run's.
	sweepSkip string
}

// newRunner picks where commands run. Outside a dm pane there is no session to
// split and no shelf to own, so the harness forks locally: a broken tool is
// worse than an absent one.
func newRunner(cfg sin.Config, log *sin.Session) sin.Runner {
	if os.Getenv("DM_SESSION") == "" || os.Getenv("DM_PANE") == "" {
		return sin.LocalRunner{Root: cfg.Workspace}
	}
	r := &dmRunner{
		session: os.Getenv("DM_SESSION"),
		name:    "sin-" + log.ID(),
		root:    cfg.Workspace,
		state:   cfg.State,
		log:     log,
		group:   sinShelfGroup,
	}
	// The pane id lives in the log, because the log is the only state sin has.
	// A live pane is adopted only when its owner mark parses and names this
	// log: a stale note can point at a pane some other run made, and adopting
	// that would interrupt a run that is nobody's to touch. A pane with no
	// mark, or one naming another session, is left alone for the sweep.
	if id := log.LastNote("pane"); id != "" && r.alive(id) && r.ownsPane(id) {
		// The pane outlived a previous sin. Anything still running in it is
		// nobody's: a turn died and left it. Interrupt once on adoption.
		r.pane = id
		r.reclaim = true
	}
	return r
}

// ownerMark is the mark this run stamps on every pane it makes: this session's
// id, this process's pid and this log's path. A runner with no log makes none:
// a report's runner exists to name the tool set, and nothing it starts needs a
// pane to remember.
func (r *dmRunner) ownerMark() string {
	if r.log == nil {
		return ""
	}
	return formatOwner(owner{session: r.log.ID(), pid: os.Getpid(), log: r.log.Path()})
}

// ownsPane reports whether the pane's owner mark parses and names this log. It
// is the adoption test: a pane sin cannot identify as its own is not sin's to
// adopt, and the sweep two units on decides what to do with it.
func (r *dmRunner) ownsPane(id string) bool {
	if r.log == nil {
		return false
	}
	o, ok := parseOwner(r.paneOwnerMark(id))
	if !ok {
		return false
	}
	return o.session == r.log.ID()
}

// paneOwnerMark reads the owner a shelf pane reports. A pane dm does not list,
// or a dm that refuses the call, answers the empty string, which parseOwner
// refuses: an unreadable owner is never an adoptable one.
func (r *dmRunner) paneOwnerMark(id string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	args := []string{"list", "--json"}
	if r.session != "" {
		args = append(args, "-s", r.session)
	}
	out, err := r.call(ctx, "", args...)
	if err != nil {
		return ""
	}
	var rep struct {
		Snapshot struct {
			Panes []struct {
				ID    string `json:"id"`
				Owner string `json:"owner"`
			} `json:"panes"`
			All []struct {
				ID    string `json:"id"`
				Owner string `json:"owner"`
			} `json:"all"`
		} `json:"snapshot"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		return ""
	}
	for _, p := range rep.Snapshot.Panes {
		if p.ID == id {
			return p.Owner
		}
	}
	for _, p := range rep.Snapshot.All {
		if p.ID == id {
			return p.Owner
		}
	}
	return ""
}

// Exec runs one command line in the session's shelf pane and returns its output
// and exit code. The shell writes both to files, so sin reads them without
// parsing a terminal and without a size limit. A write the pane refuses is
// retried once; if the pane is dead, ensure makes a new one first. A second
// failure runs the command locally and says so in the output.
func (r *dmRunner) Exec(ctx context.Context, cmdline string) (string, int, error) {
	if err := r.ensure(ctx); err != nil {
		// The command has not been written anywhere yet, so a pane sin cannot
		// make is a bypass, not a lost command.
		return r.runLocal(ctx, cmdline, paneFailure{cause: err})
	}
	if r.reclaim {
		r.interrupt()
		r.reclaim = false
	}

	dir, err := os.MkdirTemp("", "sin-")
	if err != nil {
		return "", -1, err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	script := filepath.Join(dir, "cmd.sh")
	out := filepath.Join(dir, "out")
	status := filepath.Join(dir, "code")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"+cmdline+"\n"), 0o755); err != nil {
		return "", -1, err
	}

	// The marker rides the child environment. The capture after exec still
	// runs.
	line := fmt.Sprintf("( exec env %s /bin/sh %s > %s 2>&1 ); printf '%%s' $? > %s",
		shellQuote(harnessEnv+"=sin"), shellQuote(script), shellQuote(out), shellQuote(status))
	// A failed write may mean the pane died. Check it: a dead pane is
	// re-created by ensure, and the same line is written once more. One lost
	// pane must not lose the command.
	if err := r.write(ctx, line); err != nil {
		if !r.alive(r.pane) {
			r.pane = ""
			err = r.ensure(ctx)
			if err == nil {
				err = r.write(ctx, line)
			}
		} else {
			err = r.write(ctx, line)
		}
		if err != nil {
			return r.runLocal(ctx, cmdline, paneFailure{cause: err, wrote: true})
		}
	}
	if err := waitFile(ctx, status); err != nil {
		// A timeout is not a fallback: the command may already have side
		// effects, so rerunning it locally would run it twice. Stop the pane
		// and name both the pane and the command.
		r.interrupt()
		return "", -1, fmt.Errorf("pane %s: the command did not finish (%s): %w",
			r.pane, clipLine(cmdline, 200), err)
	}

	code := 0
	if b, err := os.ReadFile(status); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			code = n
		}
	}
	b, err := os.ReadFile(out)
	if err != nil {
		return "", code, err
	}
	return string(b), code, nil
}

// paneFailure is one transport failure: what dm said and whether the command
// had already been written to the pane.
type paneFailure struct {
	cause error
	wrote bool
}

// runLocal runs the command as a child process when the pane could not be made
// or refused the line twice, and prefixes the output with one line naming the
// transport failure and saying the pane was bypassed. A command the pane cannot
// take is still owed its answer.
func (r *dmRunner) runLocal(ctx context.Context, cmdline string, f paneFailure) (string, int, error) {
	what := "pane write failed"
	if !f.wrote {
		what = "pane creation failed"
	}
	// One transport failure is one fail record, so --stats names the outage
	// once even when a retry follows it.
	r.recordFail(fmt.Sprintf("pane %s: %v; the command ran locally: %s",
		r.paneName(), f.cause, clipLine(cmdline, 200)))

	out, code, err := sin.LocalRunner{Root: r.root}.Exec(ctx, cmdline)
	if err != nil {
		return "", -1, fmt.Errorf("%s (%v) and the local fallback failed: %w", what, f.cause, err)
	}
	note := fmt.Sprintf("%s (%s); the pane was bypassed and the command ran locally",
		what, clipLine(f.cause.Error(), 200))
	return note + "\n" + out, code, nil
}

// Shelf starts a command in its own shelved run and returns its pane id at
// once. It registers with dm dev, so the run carries its repo, worktree and
// branch, and `dm dev ls` finds it later.
//
// The command travels as a script path, not as an argv element. A comma in the
// command is legal shell, but dm's own parse refuses it in an argv, and the
// path is under the state directory where the file can be remade.
func (r *dmRunner) Shelf(ctx context.Context, cmdline string) (string, error) {
	script, err := r.shelfScript(cmdline)
	if err != nil {
		return "", err
	}
	// The background pane carries the same owner mark the session pane does, so
	// a sweep can identify it. Without the mark it would be the one pane the
	// sweep must leave alone, and a permanent orphan.
	args := []string{"dev", "--shelf"}
	if mark := r.ownerMark(); mark != "" {
		args = append(args, "--owner", mark)
	}
	if r.group != "" {
		args = append(args, "--group", r.group)
	}
	args = append(args, "sh", script)
	out, err := r.call(ctx, r.root, args...)
	if err != nil {
		return "", fmt.Errorf("shelf: %w", err)
	}
	id := strings.TrimSpace(out)
	if id != "" {
		r.shelf = append(r.shelf, id)
	}
	return id, nil
}

// Release ends the panes this session made on the shelf: the one its commands
// ran in and every background run still going. A closed sin leaves no shell of
// its own behind, and nobody else can close them, because a shelf pane is not in
// a layout and close-pane used to refuse one.
//
// A pane already gone is the goal, not a failure: the exit path took it, and
// the next run starts from a clean shelf either way.
func (r *dmRunner) Release() {
	if r.pane == "" && len(r.shelf) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// The session's own pane first: it is the one that leaks on every run, so a
	// failure there is worth a record. A background run that is already gone is
	// silent.
	if id := r.pane; id != "" {
		if err := r.closePane(ctx, id); err != nil {
			r.recordFail(fmt.Sprintf("pane %s: release: %v", id, err))
		}
		r.pane = ""
	}
	for _, id := range r.shelf {
		_ = r.closePane(ctx, id)
	}
	r.shelf = nil
}

// closePane asks the session to close one pane. A pane on the shelf closes like
// any other, so the row and the shell go together.
func (r *dmRunner) closePane(ctx context.Context, id string) error {
	action := `{"action":"close-pane","target":` + jsonString(id) + `}`
	_, err := r.execAction(ctx, action)
	return err
}

// sweepOnce makes the shelf sweep one pass per process, not one per session.
// The first session a run opens carries the sweep for the whole process, so a
// /new or a switch to another log never re-walks the shelf.
var sweepOnce sync.Once

// resetSweepOnce arms the once again. It exists so a test can prove the call
// site, which otherwise runs once in the whole test binary and would depend on
// which test got there first.
func resetSweepOnce() { sweepOnce = sync.Once{} }

// sweepShelfOnce runs the sweep for this process, once, at the first session
// log opened. It is the single call site for both doors: the view's first
// openFor and a one-shot's own open. It is best effort and returns nothing a
// caller could fail on.
func sweepShelfOnce(cfg sin.Config, log *sin.Session) {
	sweepOnce.Do(func() {
		// Outside a dm pane sin owns no shelf and mints no pane, so it has
		// nothing of its own to reclaim and must not judge another session's.
		if os.Getenv("DM_SESSION") == "" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		r := &dmRunner{
			session: os.Getenv("DM_SESSION"),
			root:    cfg.Workspace, state: cfg.State, group: sinShelfGroup,
			log: log,
		}
		// The session whose log this process just opened is this run's own: its
		// panes belong to adoption, not to the sweep.
		if log != nil {
			r.sweepSkip = log.ID()
		}
		r.Sweep(ctx)
	})
}

// sweepPane is one shelf row the sweep may close: its id and the owner mark it
// reported. The group and shelf filters ran when the rows were read, so a value
// of this type is one the sweep has already decided to judge.
type sweepPane struct {
	id    string
	owner string
}

// Sweep closes the shelf panes in group sin whose owner is dead. It runs once
// per process start, never per session switch, so a /new does not re-walk the
// shelf: a pane this run makes is this run's, and the next start sweeps it.
//
// It is best effort. dm unreachable, or a list that does not parse, closes
// nothing and returns no error: a sweep that cannot read the shelf is not a
// failed sin start, and the next start tries again.
func (r *dmRunner) Sweep(ctx context.Context) {
	panes, err := r.shelfPanes(ctx)
	if err != nil {
		return
	}
	for _, p := range panes {
		// A pane with no owner, or one this code did not write, is left alone.
		// That is the whole safety property: a sweep must never close a pane it
		// cannot identify, because the guarantee that it is dead is the mark.
		o, ok := parseOwner(p.owner)
		if !ok {
			continue
		}
		// This run's own pane is adoption's business: newRunner has already
		// decided whether to take it, so the sweep leaves that session's panes
		// to it.
		if r.sweepSkip != "" && o.session == r.sweepSkip {
			continue
		}
		if ownerAlive(o) {
			continue
		}
		if err := r.closePane(ctx, p.id); err != nil {
			r.recordFailFrom("sweep", fmt.Sprintf("pane %s: %v", p.id, err))
			continue
		}
		r.recordSweep(fmt.Sprintf("pane %s: closed, the owner is dead: %s (pid %d, %s)",
			p.id, o.session, o.pid, o.log))
	}
}

// shelfPanes lists the shelf rows the sweep cares about: a pane dm reports as
// shelved, in this runner's group. A failure is the caller's to swallow.
func (r *dmRunner) shelfPanes(ctx context.Context) ([]sweepPane, error) {
	args := []string{"list", "--json"}
	if r.session != "" {
		args = append(args, "-s", r.session)
	}
	out, err := r.call(ctx, "", args...)
	if err != nil {
		return nil, err
	}
	var rep struct {
		Snapshot struct {
			Panes []sweepRow `json:"panes"`
		} `json:"snapshot"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		return nil, err
	}
	group := r.group
	if group == "" {
		group = sinShelfGroup
	}
	var rows []sweepPane
	for _, p := range rep.Snapshot.Panes {
		if !p.Shelf || p.Group != group {
			continue
		}
		rows = append(rows, sweepPane{id: p.ID, owner: p.Owner})
	}
	return rows, nil
}

// sweepRow is one pane of a dm list reply, as the sweep reads it.
type sweepRow struct {
	ID    string `json:"id"`
	Owner string `json:"owner"`
	Group string `json:"group"`
	Shelf bool   `json:"shelf"`
}

// ownerAlive reports whether an owner still runs: its pid must exist and it must
// still hold the log open. Two conditions, not one, because a recycled pid on a
// long-lived machine would otherwise keep a corpse protected forever.
//
// When the second condition cannot be checked at all, the owner counts as alive
// and the pane is spared. That is the safe direction: a sweep that cannot prove
// an owner is dead must not close its pane. holdsFile answers "cannot check" for
// a host with no fd question to ask, and lsof missing from PATH is one such host.
//
// The existence test is strict on purpose: any error, EPERM included, reads as
// dead. An owner mark names this user's own sin process, so a pid this user may
// not signal is not an owner. pidsig.Alive answers the other way (EPERM means
// alive), which is right for a foreign process and wrong for an owner mark.
func ownerAlive(o owner) bool {
	if o.pid <= 0 {
		return false
	}
	// Signal 0 asks whether the process exists without touching it.
	p, err := os.FindProcess(o.pid)
	if err != nil || p.Signal(syscall.Signal(0)) != nil {
		return false
	}
	held, known := holdsFile(o.pid, o.log)
	if !known {
		return true
	}
	return held
}

// procRoot is where the process filesystem is mounted. It lives here, untagged,
// because a test on either platform compiles this file: the /proc answer is the
// one that reads it, and darwin leaves it alone. A test points it at an empty
// directory, which is what a host with no /proc looks like for every pid.
var procRoot = "/proc"

// holdsFile answers one question about a live pid: does it hold path open, and
// could this host ask at all? The answer is a pair, (held, known), never a bool
// on its own. known=false means the host could not ask, and ownerAlive reads
// that as alive so the sweep spares the pane.
//
// The mechanism is chosen at build time, so only its own build carries it: the
// /proc fd table on linux, lsof on darwin. Each platform's file assigns it in an
// init, so neither function has to exist on the other platform. It is a variable
// so a test can answer for the host, which is how the safe direction stays pinned
// on every platform.
var holdsFile func(pid int, path string) (held, known bool)

// shelfScript writes the command to a script under the session state directory
// and returns its path. The name is a hash, so it carries no comma and cannot
// clash with a sibling session. The file is regenerated from the command on
// every call, so state is disposable.
func (r *dmRunner) shelfScript(cmdline string) (string, error) {
	if r.state == "" {
		return "", fmt.Errorf("shelf: no state directory for the script")
	}
	dir := filepath.Join(r.state, "shelf")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("shelf: %w", err)
	}
	name := fmt.Sprintf("shelf-%s-%s.sh", shortHash(r.session), shortHash(cmdline))
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+cmdline+"\n"), 0o755); err != nil {
		return "", fmt.Errorf("shelf: %w", err)
	}
	return path, nil
}

// shortHash is the first four bytes of a SHA-256, as hex. It names a generated
// file without any character a shell or dm's argv parse could refuse.
func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:4])
}

// recordFail writes one fail record through the session log, source exec. A
// runner with no log records nothing.
func (r *dmRunner) recordFail(text string) { r.recordFailFrom("exec", text) }

// recordFailFrom writes one fail record under a named source, so the timetable
// can say which part of the harness failed. The sweep names itself; everything
// on the command path stays exec.
func (r *dmRunner) recordFailFrom(source, text string) {
	if r.log == nil {
		return
	}
	_ = r.log.Fail(source, text)
}

// recordSweep writes one sweep record for a pane the sweep closed. A close is
// the sweep working, not a failure, so it takes its own kind: the transcript
// paints it dim and the failure count never sees it. A runner with no log
// records nothing.
func (r *dmRunner) recordSweep(text string) {
	if r.log == nil {
		return
	}
	_ = r.log.Sweep(text)
}

// paneName names the pane in a failure, even when the failure is that no pane
// was made: the name sin would have given it is the useful one there.
func (r *dmRunner) paneName() string {
	if r.pane != "" {
		return r.pane
	}
	return r.name
}

// ensure finds the session pane or makes one. The pane is created on the shelf,
// so it never takes room in the layout and never takes focus.
//
// The ladder exists because sin may itself run in a shelf pane, which no tree
// names, so it cannot be the split target. A taken name is a label clash, not a
// failure. Every attempt is a shelf split, so a failed one leaves nothing.
func (r *dmRunner) ensure(ctx context.Context) error {
	if r.pane != "" {
		return nil
	}
	var last error
	for _, target := range []string{os.Getenv("DM_PANE"), ""} {
		for _, name := range []string{r.name, ""} {
			req := map[string]any{
				"action": "split",
				"dir":    "right",
				"shelf":  true,
				"cwd":    r.root,
			}
			if r.group != "" {
				req["group"] = r.group
			}
			// The owner rides every attempt in the ladder, so a pane made by a
			// retry is as identifiable as one made on the first try.
			if mark := r.ownerMark(); mark != "" {
				req["owner"] = mark
			}
			if target != "" {
				req["target"] = target
			}
			if name != "" {
				req["name"] = name
			}
			b, _ := json.Marshal(req)
			reply, err := r.execAction(ctx, string(b))
			if err != nil {
				last = err
				continue
			}
			var res struct {
				Pane string `json:"pane"`
			}
			if err := json.Unmarshal([]byte(reply), &res); err != nil || res.Pane == "" {
				last = fmt.Errorf("create pane: %s", strings.TrimSpace(reply))
				continue
			}
			r.pane = res.Pane
			// A report's runner has no log: it exists to name the tool set,
			// and nothing it starts needs a pane to remember.
			if r.log != nil {
				_ = r.log.Note("pane", r.pane)
			}
			return nil
		}
	}
	return last
}

func (r *dmRunner) write(ctx context.Context, line string) error {
	action := `{"action":"write-to","target":` + jsonString(r.pane) + `,"msg":` + jsonString(line) + `,"enter":true}`
	_, err := r.execAction(ctx, action)
	return err
}

func (r *dmRunner) interrupt() {
	_ = r.Interrupt(context.Background())
}

// Pane is the session's pane id, made on first use. The id it adopts came from
// the log, so a restarted sin finds the shell it left behind.
func (r *dmRunner) Pane(ctx context.Context) (string, error) {
	if err := r.ensure(ctx); err != nil {
		return "", err
	}
	return r.pane, nil
}

// Write sends one line, with its Enter, into the pane and does not wait. The
// line runs in the pane's shell: the caller sends a script path, not a script.
func (r *dmRunner) Write(ctx context.Context, line string) error {
	return r.write(ctx, line)
}

// Interrupt sends ctrl-c into the pane.
func (r *dmRunner) Interrupt(ctx context.Context) error {
	writeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// keys is a byte slice on the wire, so ctrl-c goes as base64.
	action := `{"action":"keys","target":` + jsonString(r.pane) + `,"keys":"` + base64.StdEncoding.EncodeToString([]byte{3}) + `"}`
	_, err := r.execAction(writeCtx, action)
	return err
}

func (r *dmRunner) alive(id string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	action := `{"action":"read","target":` + jsonString(id) + `,"count":1}`
	_, err := r.execAction(ctx, action)
	return err == nil
}

// execAction sends one action to the session sin runs in.
func (r *dmRunner) execAction(ctx context.Context, action string) (string, error) {
	args := []string{"exec", action}
	if r.session != "" {
		args = append(args, "-s", r.session)
	}
	return r.call(ctx, "", args...)
}

// call reaches dm through the runner's seam, so a test can inject a transport
// failure without a fake binary.
func (r *dmRunner) call(ctx context.Context, dir string, args ...string) (string, error) {
	if r.cli != nil {
		return r.cli(ctx, dir, args...)
	}
	return dmCLI(ctx, dir, args...)
}

// dmDoor is sin's door to dm's own verbs: one argv in, one reply out. The door
// owns the two things the harness must not know, the session flag and the
// working directory, and it fills the one name the harness cannot carry: a pane
// action with no target sends an empty argument where the pane id belongs, and
// the door puts this session's own pane there.
type dmDoor struct {
	session string
	root    string
	pane    string
}

// newDoor builds the door once per registry. It exists even outside a pane: dm
// answers for its default session, so a sin run from a bare shell can still
// list panes and read the box.
func newDoor(cfg sin.Config) sin.DM {
	return dmDoor{session: os.Getenv("DM_SESSION"), root: cfg.Workspace, pane: os.Getenv("DM_PANE")}
}

// Run runs one dm verb in the workspace, under this session, and returns what
// dm said.
func (d dmDoor) Run(ctx context.Context, args ...string) (string, error) {
	if len(args) == 0 {
		return "", fmt.Errorf("dm: no verb")
	}
	// The empty slot is the harness asking for this session's own pane.
	if len(args) > 1 && args[1] == "" {
		if d.pane == "" {
			return "", fmt.Errorf("dm %s: no target, and this session owns no pane", args[0])
		}
		args = append([]string{args[0], d.pane}, args[2:]...)
	}
	return dmCLI(ctx, d.root, dmArgs(d.session, args...)...)
}

// dmAsker puts the model's questions to the operator through dm's ask store.
// dm draws them wherever the operator is attached, so a question does not wait
// in a pane nobody is watching. The answer comes back as the tool result.
type dmAsker struct {
	session string
	root    string
	pane    string
}

func newAsker(cfg sin.Config) sin.Asker {
	return dmAsker{session: os.Getenv("DM_SESSION"), root: cfg.Workspace, pane: dmPane()}
}

// awaitSlice is how long one ask-await call parks. dm bounds the wait at 25s,
// so a longer ask is a loop of waits, not one call past the bound.
const awaitSlice = 25 * time.Second

// Ask opens one ask, waits for the answer, and renders it as prose the model
// can act on.
func (a dmAsker) Ask(ctx context.Context, req sin.AskRequest) (string, error) {
	body, err := askPayload(req.Questions)
	if err != nil {
		return "", err
	}
	openCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	id, err := dmCLIStdin(openCtx, a.root, body, dmArgs(a.session,
		"ask", "open", "--pane", a.pane, "--tool-call", req.CallID)...)
	if err != nil {
		return "", err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return "", fmt.Errorf("dm ask open returned no id")
	}

	// A gate is the turn's boundary, so announce it where a parent lane reads.
	// The ask is open either way: a box that is down must not fail it.
	if req.Gate {
		a.announceGate(ctx, id, req)
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 300 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return formatAnswer(req.Questions, dmAwaitReply{Pending: true}), nil
		}
		wait := min(awaitSlice, remaining)
		waitCtx, stop := context.WithTimeout(ctx, wait+time.Minute)
		reply, err := dmCLI(waitCtx, a.root, dmArgs(a.session,
			"ask", "await", id, "--timeout", wait.String(), "--json")...)
		stop()
		if ctx.Err() != nil {
			// A turn that dies must not leave a question hanging in dm's store.
			a.closeAsk(id)
			return "cancelled: the ask was withdrawn", nil
		}
		if err != nil {
			a.closeAsk(id)
			return "", err
		}
		var rep dmAwaitReply
		if err := json.Unmarshal([]byte(reply), &rep); err != nil {
			return strings.TrimSpace(reply), nil
		}
		if !rep.Pending {
			return formatAnswer(req.Questions, rep), nil
		}
	}
}

// announceGate posts one box line about an open gate ask, under the lane's key
// when the pane carries one and the session's otherwise. The line names the ask
// id and the decision; the body carries the pane and the numbers, one per line,
// so a parent script can parse it. It never fails the ask.
func (a dmAsker) announceGate(ctx context.Context, id string, req sin.AskRequest) {
	if os.Getenv("DM_SESSION") == "" || os.Getenv("SIN_BOX") == "0" {
		return
	}
	line := req.Boundary.Line
	if line == "" && len(req.Questions) > 0 {
		line = req.Questions[0].Question
	}
	msg := id
	if line != "" {
		msg = id + ": " + line
	}
	body := fmt.Sprintf("pane: %s\nrounds: %d\nallowance: %d", a.pane, req.Boundary.Rounds, req.Boundary.Allowance)
	if req.Boundary.Cost != "" {
		body += "\ncost: " + req.Boundary.Cost
	}

	// The post is short and bounded: a box that hangs must not hold the ask.
	postCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	args := []string{
		"msg", "post", "--state", sin.StateBlocked, "--key", gateKey(a.session),
		"--msg", clipLine(msg, 200), "--body", body,
	}
	if out, err := dmCLI(postCtx, a.root, args...); err != nil {
		// Loud enough to find in the log, quiet enough to leave the ask open.
		fmt.Fprintf(os.Stderr, "sin: gate box: %s %v\n", strings.TrimSpace(out), err)
	}
}

// gateKey is where a gate's announcement lands: the lane's own key when the
// pane carries the encounter and the minion, so a parent reads its minion's
// gate beside its other news; the sin session's key otherwise.
func gateKey(session string) string {
	encounter, minion := os.Getenv("DM_ENCOUNTER"), os.Getenv("DM_MINION")
	if encounter != "" && minion != "" {
		return "gate/" + encounter + "/" + minion
	}
	return "gate/" + session
}

// closeAsk drops an ask the turn no longer waits on. A dm that cannot be
// reached leaves the ask open, which the operator can still answer or close.
func (a dmAsker) closeAsk(id string) {
	if _, err := dmCLI(context.Background(), a.root, dmArgs(a.session, "ask", "close", id)...); err != nil {
		fmt.Fprintf(os.Stderr, "sin: closing ask %s: %v\n", id, err)
	}
}

// dmQuestion is dm's shape: an option is a label, not a bare string.
type dmQuestion struct {
	Question    string     `json:"question"`
	Header      string     `json:"header,omitempty"`
	MultiSelect bool       `json:"multiSelect,omitempty"`
	Options     []dmOption `json:"options,omitempty"`
}

type dmOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type dmAnswer struct {
	At     time.Time `json:"at"`
	Cancel bool      `json:"cancel,omitempty"`
	Items  []struct {
		QuestionIndex int    `json:"questionIndex"`
		OptionIndexes []int  `json:"optionIndexes,omitempty"`
		Text          string `json:"text,omitempty"`
		Notes         string `json:"notes,omitempty"`
	} `json:"items,omitempty"`
	Note string `json:"globalNote,omitempty"`
}

type dmAwaitReply struct {
	Pending bool      `json:"pending,omitempty"`
	Answer  *dmAnswer `json:"answer,omitempty"`
}

// askPayload is the body dm ask open reads on stdin.
func askPayload(questions []sin.Question) ([]byte, error) {
	out := make([]dmQuestion, 0, len(questions))
	for _, q := range questions {
		dm := dmQuestion{Question: q.Question, Header: q.Header, MultiSelect: q.MultiSelect}
		for _, o := range q.Options {
			dm.Options = append(dm.Options, dmOption{Label: o.Label, Description: o.Description})
		}
		out = append(out, dm)
	}
	return json.Marshal(map[string]any{"questions": out})
}

// oneLine folds a block of answer text onto one line. The answer is prose the
// gate and the model both read, and a pick is one line: the gate reads a pick
// from a line whose trimmed text is the marker and a label exactly. So a
// newline inside any echoed field would draw a second answer line, and the
// fields that reach here are not all the operator's: the question carries the
// model's own argument JSON, and the model can post an answer itself through
// `dm ask answer`, which the daemon accepts with a newline in the text or the
// note. A line break or a tab becomes one space and every other control rune
// goes, the way the client's own prompt paste folds a pasted block. Nothing a
// reader needs is lost: the words stay, on one line.
func oneLine(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	gap := false
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' {
			gap = true
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		if gap && b.Len() > 0 {
			b.WriteByte(' ')
		}
		gap = false
		b.WriteRune(r)
	}
	return b.String()
}

// formatAnswer renders the reply as prose the model can act on, naming the
// label rather than the index the store carries.
func formatAnswer(questions []sin.Question, reply dmAwaitReply) string {
	if reply.Pending || reply.Answer == nil {
		return "pending: the operator has not answered. Continue without this answer or ask again later."
	}
	if reply.Answer.Cancel {
		return "declined: the operator cancelled the ask."
	}

	var b strings.Builder
	for _, item := range reply.Answer.Items {
		q := ""
		if item.QuestionIndex >= 0 && item.QuestionIndex < len(questions) {
			q = questions[item.QuestionIndex].Question
		}
		// The question is folded for the reason the free-text fields are: the
		// gate's question carries the model's own argument JSON, and a line break
		// in it would draw a second answer line. The canonical call text already
		// escapes one, so this keeps the host's promise for every ask and not
		// only a gated one.
		fmt.Fprintf(&b, "Q: %s\n", oneLine(q))

		var picked []string
		for _, idx := range item.OptionIndexes {
			if item.QuestionIndex >= 0 && item.QuestionIndex < len(questions) {
				opts := questions[item.QuestionIndex].Options
				if idx >= 0 && idx < len(opts) {
					picked = append(picked, opts[idx].Label)
					continue
				}
			}
			picked = append(picked, fmt.Sprintf("#%d", idx))
		}
		if len(picked) > 0 {
			fmt.Fprintf(&b, "  picked: %s\n", strings.Join(picked, ", "))
		}
		if item.Text != "" {
			fmt.Fprintf(&b, "  text: %s\n", oneLine(item.Text))
		}
		if item.Notes != "" {
			fmt.Fprintf(&b, "  note: %s\n", oneLine(item.Notes))
		}
	}
	if reply.Answer.Note != "" {
		fmt.Fprintf(&b, "note: %s\n", oneLine(reply.Answer.Note))
	}
	if b.Len() == 0 {
		return "answered: the operator replied with nothing."
	}
	return strings.TrimRight(b.String(), "\n")
}

// dmHooks is dm's two attention channels. Neither changes what sin does; both
// change what the operator can see without watching a pane.
type dmHooks struct {
	out io.Writer
	mu  *sync.Mutex
	// kind is the pane's kind word for the OSC 7501 frame: gate while the tool
	// gate is on, empty while it is off, and nil for a run with no gate to read.
	// watchGate sets it once, before the first report and before any turn, so
	// Status reads it without a lock.
	kind func() string
}

// gateKind is the kind word a gated pane reports, so dm paints its border and
// its rail badge. It is the one word the OSC 7501 kind= field carries from sin.
const gateKind = "gate"

func newHooks(out io.Writer, mu *sync.Mutex) *dmHooks {
	if mu == nil {
		mu = &sync.Mutex{}
	}
	return &dmHooks{out: out, mu: mu}
}

// watchGate makes every later status frame carry the pane's kind: the gate word
// while the tool gate is on and nothing while it is off. The loop and the view
// write through this one value, so a turn's report, the ready report and the
// gate's own reports all take the kind from the gate as it stands when the frame
// is written. A toggle that lands between two reports is the next frame's kind.
func (h *dmHooks) watchGate(g gater) {
	if g == nil {
		h.kind = nil
		return
	}
	h.kind = func() string {
		if g.GateOn() {
			return gateKind
		}
		return ""
	}
}

// kindWord is the kind the next frame carries: the bound gate's word, or empty
// for a run that bound none.
func (h *dmHooks) kindWord() string {
	if h.kind == nil {
		return ""
	}
	return h.kind()
}

// Status tells dm what this pane is doing over OSC 7501, which dm strips from
// the PTY stream before the screen sees it. The view's writer is the terminal,
// and the lock is shared with its painter.
func (h *dmHooks) Status(state, msg string) {
	if os.Getenv("DM_SESSION") == "" || h.out == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	fmt.Fprint(h.out, statusSequence(state, msg, h.kindWord()))
}

// Post records one event on the box key for this session. The operator finds
// it wherever they are, which a transcript in an unwatched pane cannot do.
func (h *dmHooks) Post(state, msg, session string) {
	if os.Getenv("DM_SESSION") == "" || os.Getenv("SIN_BOX") == "0" {
		return
	}
	cmd := exec.Command("dm", boxArgs(state, msg, session)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "sin: box: %s %v\n", strings.TrimSpace(string(out)), err)
	}
}

// statusSequence is the OSC 7501 frame. The message is base64 so free text
// cannot forge the frame. kind is the pane's wire word for the optional kind=
// field: the frame carries it when it is non-empty and is byte for byte the
// frame it always was when it is empty, so a pane with no gate reports exactly
// what it reported before.
func statusSequence(state, msg, kind string) string {
	payload := "state=" + state + ":app=sin"
	if kind != "" {
		payload += ":kind=" + kind
	}
	if msg != "" {
		payload += ":msg=" + base64.StdEncoding.EncodeToString([]byte(clipLine(msg, 120)))
	}
	return "\x1b]7501;" + payload + "\x07"
}

// boxArgs is one box post. The key names the log the news came from, never the
// entry point or the program: `dm sin` starts a fresh log by default, so a key
// pinned to anything stable would either merge two conversations or need a name
// the log does not have. One conversation is one key, and a reader who wants
// every log's news reads the `sin/` prefix instead.
func boxArgs(state, msg, session string) []string {
	return []string{"msg", "post", "--state", state, "--key", "sin/" + session, "--msg", clipLine(msg, 200)}
}

// clipLine folds whitespace and cuts a message to one line.
func clipLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	return cells.Elide(s, n)
}

// dmPane names the pane an ask belongs to. Outside a pane the ask store has
// nowhere to draw it, and dm says so.
func dmPane() string {
	if p := os.Getenv("DM_PANE"); p != "" {
		return p
	}
	return "?"
}

// dmArgs appends the session sin reached dm through, when there is one.
func dmArgs(session string, args ...string) []string {
	if session == "" {
		return args
	}
	return append(args, "-s", session)
}

// dmCLI calls the dm binary. sin talks to dm through its CLI on purpose: the
// command surface is the stable contract, and sin is not a second client.
func dmCLI(ctx context.Context, dir string, args ...string) (string, error) {
	return runDM(ctx, dir, nil, args...)
}

// runDM runs one dm call, with an optional body on stdin.
func runDM(ctx context.Context, dir string, stdin io.Reader, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "dm", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Stdin = stdin
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), cliError("dm "+args[0], err, string(out))
	}
	return string(out), nil
}

// cliError names the call, the failure, and what dm said, so a failure reads
// `dm exec: exit status 1: write-to: pane not found` and not a bare exit
// status that leaves the operator guessing.
func cliError(what string, err error, out string) error {
	if msg := strings.TrimSpace(out); msg != "" {
		return fmt.Errorf("%s: %w: %s", what, err, msg)
	}
	return fmt.Errorf("%s: %w", what, err)
}

// dmCLIStdin runs a dm verb with a body on stdin, for the verbs that take one.
func dmCLIStdin(ctx context.Context, dir string, body []byte, args ...string) (string, error) {
	return runDM(ctx, dir, strings.NewReader(string(body)), args...)
}

// waitFile blocks until path exists or the context ends.
func waitFile(ctx context.Context, path string) error {
	tick := time.NewTicker(40 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

// shellQuote wraps one argument for /bin/sh.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
