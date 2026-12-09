package sinview

// The dm side of the harness, ported from sin's pane.go, ask.go and status.go:
// where a command runs, how a question reaches the reader, and the two
// attention channels. sin talked to dm through its CLI; these adapters do the
// same, because the command surface is the stable contract.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"dm/internal/cells"
	"dm/internal/sin"
)

// sinShelfGroup is the shelf group sin's panes join, so the sidebar keeps them
// under one subheader and out of the operator's dev runs.
const sinShelfGroup = "sin"

// dmRunner is sin's Runner over dm's CLI: a command leaves as text written into
// a shelf pane, and the pane owns the shell, the environment and the
// scrollback. sin keeps one shelf pane per session, so the operator can scroll
// it and the shell survives a sin restart.
type dmRunner struct {
	session string
	pane    string
	name    string
	root    string
	log     *sin.Session
	reclaim bool
	// group is the shelf group every pane this runner creates joins. The live
	// session sets it, so its shell and the code bridge share one subheader
	// away from the operator's dev runs. Empty is the default group, which the
	// report runner keeps: a report is not the operator's sin.
	group string
	// cli is the dm call this runner reaches. It defaults to dmCLI; a test
	// swaps it to make the transport fail without a fake binary.
	cli func(ctx context.Context, dir string, args ...string) (string, error)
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
		log:     log,
		group:   sinShelfGroup,
	}
	// The pane id lives in the log, because the log is the only state sin has.
	if id := log.LastNote("pane"); id != "" && r.alive(id) {
		// The pane outlived a previous sin. Anything still running in it is
		// nobody's: a turn died and left it. Interrupt once on adoption.
		r.pane = id
		r.reclaim = true
	}
	return r
}

// Exec runs one command line in the session's shelf pane and returns its output
// and exit code. The shell writes both to files, so sin reads them without
// parsing a terminal and without a size limit. A write the pane refuses is
// retried once; if the pane is dead, ensure makes a new one first. A second
// failure runs the command locally and says so in the output.
func (r *dmRunner) Exec(ctx context.Context, cmdline string) (string, int, error) {
	if err := r.ensure(ctx); err != nil {
		return "", -1, err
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

	line := fmt.Sprintf("/bin/sh %s > %s 2>&1; printf '%%s' $? > %s",
		shellQuote(script), shellQuote(out), shellQuote(status))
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
			return r.runLocal(ctx, cmdline, err)
		}
	}
	if err := waitFile(ctx, status); err != nil {
		r.interrupt()
		return "", -1, err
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

// runLocal runs the command as a child process when the pane refused the line
// twice, and prefixes the output with one line naming the transport failure and
// saying the pane was bypassed. A command the pane cannot take is still owed its
// answer.
func (r *dmRunner) runLocal(ctx context.Context, cmdline string, cause error) (string, int, error) {
	out, code, err := sin.LocalRunner{Root: r.root}.Exec(ctx, cmdline)
	if err != nil {
		return "", -1, fmt.Errorf("pane write failed (%v) and the local fallback failed: %w", cause, err)
	}
	note := fmt.Sprintf("pane write failed (%s); the pane was bypassed and the command ran locally",
		clipLine(cause.Error(), 200))
	return note + "\n" + out, code, nil
}

// Shelf starts a command in its own shelved run and returns its pane id at
// once. It registers with dm dev, so the run carries its repo, worktree and
// branch, and `dm dev ls` finds it later.
func (r *dmRunner) Shelf(ctx context.Context, cmdline string) (string, error) {
	args := []string{"dev", "--shelf"}
	if r.group != "" {
		args = append(args, "--group", r.group)
	}
	args = append(args, "sh", "-lc", cmdline)
	out, err := r.call(ctx, r.root, args...)
	if err != nil {
		return "", fmt.Errorf("shelf: %w", err)
	}
	return strings.TrimSpace(out), nil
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
		for i, label := range q.Options {
			opt := dmOption{Label: label}
			// A description sits beside its label at the same index, so a
			// choice can say what it buys without the label carrying the
			// explanation.
			if i < len(q.OptionDescriptions) {
				opt.Description = q.OptionDescriptions[i]
			}
			dm.Options = append(dm.Options, opt)
		}
		out = append(out, dm)
	}
	return json.Marshal(map[string]any{"questions": out})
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
		fmt.Fprintf(&b, "Q: %s\n", q)

		var picked []string
		for _, idx := range item.OptionIndexes {
			if item.QuestionIndex >= 0 && item.QuestionIndex < len(questions) {
				opts := questions[item.QuestionIndex].Options
				if idx >= 0 && idx < len(opts) {
					picked = append(picked, opts[idx])
					continue
				}
			}
			picked = append(picked, fmt.Sprintf("#%d", idx))
		}
		if len(picked) > 0 {
			fmt.Fprintf(&b, "  picked: %s\n", strings.Join(picked, ", "))
		}
		if item.Text != "" {
			fmt.Fprintf(&b, "  text: %s\n", item.Text)
		}
		if item.Notes != "" {
			fmt.Fprintf(&b, "  note: %s\n", item.Notes)
		}
	}
	if reply.Answer.Note != "" {
		fmt.Fprintf(&b, "note: %s\n", reply.Answer.Note)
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
}

func newHooks(out io.Writer, mu *sync.Mutex) sin.Hooks {
	if mu == nil {
		mu = &sync.Mutex{}
	}
	return dmHooks{out: out, mu: mu}
}

// Status tells dm what this pane is doing over OSC 7501, which dm strips from
// the PTY stream before the screen sees it. The view's writer is the terminal,
// and the lock is shared with its painter.
func (h dmHooks) Status(state, msg string) {
	if os.Getenv("DM_SESSION") == "" || h.out == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	fmt.Fprint(h.out, statusSequence(state, msg))
}

// Post records one event on the box key for this session. The operator finds
// it wherever they are, which a transcript in an unwatched pane cannot do.
func (h dmHooks) Post(state, msg, session string) {
	if os.Getenv("DM_SESSION") == "" || os.Getenv("SIN_BOX") == "0" {
		return
	}
	cmd := exec.Command("dm", boxArgs(state, msg, session)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "sin: box: %s %v\n", strings.TrimSpace(string(out)), err)
	}
}

// statusSequence is the OSC 7501 frame. The message is base64 so free text
// cannot forge the frame.
func statusSequence(state, msg string) string {
	payload := "state=" + state + ":app=sin"
	if msg != "" {
		payload += ":msg=" + base64.StdEncoding.EncodeToString([]byte(clipLine(msg, 120)))
	}
	return "\x1b]7501;" + payload + "\x07"
}

// boxArgs is one box post. The key is the session's, so an operator watching
// sin finds every session's news in one place.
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
	cmd := exec.CommandContext(ctx, "dm", args...)
	if dir != "" {
		cmd.Dir = dir
	}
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
	cmd := exec.CommandContext(ctx, "dm", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Stdin = strings.NewReader(string(body))
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), cliError("dm "+args[0], err, string(out))
	}
	return string(out), nil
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
