package fleet

import (
	"context"
	"dm/internal/plan"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"dm/internal/transport"
	"dm/internal/wire"
)

// paneStatus is one pane as dm's list-panes reports it: the agent name recorded on
// the pane, the pane it lives in, and the status the pane's program reports.
type paneStatus struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

// Client is the dm backend: the only type that speaks dm's socket. dm is a
// durable multiplexer, so its panes carry the agent name in state.json and its
// OSC 7501 status is real, not inferred.
type Client struct {
	session string
}

func New() Client {
	return Client{session: os.Getenv("DM_SESSION")}
}

// sessionName is the session this backend addresses: DM_SESSION, else main,
// which is what dm's own command line falls back to.
func (d Client) sessionName() string {
	if d.session != "" {
		return d.session
	}
	return "main"
}

// call sends one request to the session and decodes its reply. The request
// carries an id and the reply is matched on it, so a status or snapshot frame
// that lands between the two is skipped rather than mistaken for the answer.
//
// It dials per call: a call is one unit of work, and a fresh connection per
// action is what the old subprocess bought. The deadline covers the read, so a
// server that answers nothing fails in the same minute the subprocess did.
func (d Client) call(ctx context.Context, m wire.Msg, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	conn, err := transport.Dial(d.sessionName())
	if err != nil {
		return fmt.Errorf("dm %s: %w", m.Action, err)
	}
	defer func() { _ = conn.Close() }()
	// A spawn can outlast the deadline: dialing owns its own timeouts, so the
	// context is checked once the connection is in hand.
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("dm %s: %w", m.Action, err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return fmt.Errorf("dm %s: %w", m.Action, err)
		}
	}
	m.Type, m.ID = "req", 1
	if err := conn.Send(m); err != nil {
		return fmt.Errorf("dm %s: %w", m.Action, err)
	}
	for {
		got, err := wire.ReadMsg(conn)
		if err != nil {
			return fmt.Errorf("dm %s: %w", m.Action, err)
		}
		if got.Type != "resp" || got.ID != m.ID {
			continue
		}
		if !got.OK {
			if got.Error == "" {
				return fmt.Errorf("dm %s: refused", m.Action)
			}
			return fmt.Errorf("dm %s: %s", m.Action, got.Error)
		}
		if out == nil || len(got.Res) == 0 {
			return nil
		}
		if err := json.Unmarshal(got.Res, out); err != nil {
			return fmt.Errorf("dm %s: %w", m.Action, err)
		}
		return nil
	}
}

// Agents reads every pane that carries a recorded agent name. dm persists the
// name in state.json, so a restarted dungeon still finds a live fleet. It uses
// list-panes, not the visible snapshot: a lane in a background workspace is
// still live.
func (d Client) Agents(ctx context.Context) (map[string]plan.Agent, error) {
	var payload struct {
		Panes []paneStatus `json:"panes"`
	}
	if err := d.call(ctx, wire.Msg{Action: "list-panes"}, &payload); err != nil {
		return nil, err
	}
	agents := map[string]plan.Agent{}
	for _, p := range payload.Panes {
		if p.Name == "" {
			continue
		}
		agents[p.Name] = plan.Agent{Name: p.Name, Pane: p.ID, Status: ParseState(p.Status)}
	}
	return agents, nil
}

// Roots is every repository the session's panes work in: one entry per root, in
// path order. It reads the whole session, not only the panes that carry an agent
// name, because the parent pane is the one in the main checkout.
//
// A root is the repository's toplevel for the pane's working directory, so a
// pane in a lane worktree reports that worktree. The model folds the encounters
// behind them: a lane worktree carries the tracked plan and is not a second plan.
//
// The read is the snapshot's, not list-panes': the pane list carries no root, and
// the snapshot is the answer the rail reads the same fact from. An empty session
// answers an empty, non-nil list, which a caller reads as no plans.
func (d Client) Roots(ctx context.Context) ([]string, error) {
	var payload struct {
		Snapshot wire.Snapshot `json:"snapshot"`
	}
	if err := d.call(ctx, wire.Msg{Action: "list"}, &payload); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	roots := make([]string, 0, len(payload.Snapshot.All))
	for _, p := range payload.Snapshot.All {
		if p.Root == "" || seen[p.Root] {
			continue
		}
		seen[p.Root] = true
		roots = append(roots, p.Root)
	}
	sort.Strings(roots)
	return roots, nil
}

// ParseState maps dm's OSC 7501 states onto the boundary. error and the
// transient "?" an old daemon reported are not a state dungeon may guess at.
func ParseState(s string) plan.AgentState {
	switch plan.AgentState(s) {
	case plan.AgentWorking:
		return plan.AgentWorking
	case plan.AgentIdle:
		return plan.AgentIdle
	case plan.AgentBlocked:
		return plan.AgentBlocked
	case plan.AgentDone:
		return plan.AgentDone
	}
	return plan.AgentUnknown
}

func (d Client) SelfPane(ctx context.Context) string {
	return os.Getenv("DM_PANE")
}

func (d Client) Workspaces(ctx context.Context) []Workspace {
	// The action answers a bare array.
	var list []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := d.call(ctx, wire.Msg{Action: "list-workspaces"}, &list); err != nil {
		return nil
	}
	out := make([]Workspace, 0, len(list))
	for _, ws := range list {
		out = append(out, Workspace{ID: ws.ID, Label: ws.Name})
	}
	return out
}

func (d Client) CreateWorkspace(ctx context.Context, label, tabLabel, cwd string) (wsID, tabID, rootPane string, err error) {
	var res struct {
		Workspace string `json:"workspace"`
		Window    string `json:"window"`
		Pane      string `json:"pane"`
	}
	err = d.call(ctx, wire.Msg{
		Action: "new-workspace", Name: label, Window: tabLabel,
		Cwd: cwd, NoFocus: true,
	}, &res)
	return res.Workspace, res.Window, res.Pane, err
}

// SetProject puts a workspace in a project group. dm keeps the workspace, its
// tabs and its panes, and moves the row into that group's block.
func (d Client) SetProject(ctx context.Context, ws, project string) error {
	return d.call(ctx, wire.Msg{Action: "set-project", Target: ws, Name: project}, nil)
}

func (d Client) CreateTab(ctx context.Context, ws, label, cwd string) (tabID, rootPane string, err error) {
	var res struct {
		Window string `json:"window"`
		Pane   string `json:"pane"`
	}
	err = d.call(ctx, wire.Msg{
		Action: "new-window", Target: ws, Name: label, Cwd: cwd, NoFocus: true,
	}, &res)
	return res.Window, res.Pane, err
}

func (d Client) SplitPane(ctx context.Context, target, direction, cwd string, ratio float64) (string, error) {
	var res struct {
		Pane string `json:"pane"`
	}
	err := d.call(ctx, wire.Msg{
		Action: "split", Target: target, Dir: direction,
		Cwd: cwd, Ratio: ratio, NoFocus: true,
	}, &res)
	if err != nil {
		return "", err
	}
	if res.Pane == "" {
		return "", fmt.Errorf("dm split returned no pane")
	}
	return res.Pane, nil
}

func (d Client) Pane(ctx context.Context, id string) (Pane, error) {
	var res struct {
		ID        string `json:"id"`
		Workspace string `json:"workspace"`
		Window    string `json:"window"`
	}
	err := d.call(ctx, wire.Msg{Action: "pane", Target: id}, &res)
	if err != nil {
		return Pane{}, err
	}
	if res.ID == "" {
		res.ID = id
	}
	return Pane{ID: res.ID, Tab: res.Window, Workspace: res.Workspace}, nil
}

func (d Client) Read(ctx context.Context, id string) (string, error) {
	var res struct {
		Lines []string `json:"lines"`
	}
	if err := d.call(ctx, wire.Msg{Action: "read", Target: id}, &res); err != nil {
		return "", err
	}
	return strings.Join(res.Lines, "\n"), nil
}

// Launch is one agent start: its name, the harness it runs, its pane, and the
// facts a harness spells into argv. The environment carries the lane marker, so
// every shell the lane starts knows it is a lane.
type Launch struct {
	Name       string
	Harness    string // pi, sin; empty is pi
	Pane       string
	Env        []string
	Role       string
	Tools      string
	SessionDir string
}

// StartAgent records the agent name in dm, then runs the command line in the
// pane. It waits until the pane reports a status, which is the signal that the
// program is up and the feature query was answered.
func (d Client) StartAgent(ctx context.Context, l Launch) error {
	// The harness is resolved before the pane is named or typed into, so an
	// unknown one is refused with nothing touched.
	h, err := HarnessFor(l.Harness)
	if err != nil {
		return err
	}
	if err := d.call(ctx, wire.Msg{Action: "set-pane-name", Target: l.Pane, Name: l.Name}, nil); err != nil {
		return err
	}
	started := false
	defer func() {
		if started {
			return
		}
		// A failed start must not leave a name on a pane with no agent, or a
		// later up sees a live minion that does not exist.
		unset, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = d.call(unset, wire.Msg{Action: "set-pane-name", Target: l.Pane, Name: ""}, nil)
	}()
	line := launchLine(h.Args(l.Env, l.Role, l.Tools, l.SessionDir))
	if err := d.call(ctx, wire.Msg{Action: "write-to", Target: l.Pane, Msg: line, Enter: true}, nil); err != nil {
		return err
	}
	// dm answers OSC 7501, so a program that reports a status is up once the
	// status arrives. An unknown status after the deadline means the program
	// never came up. A program with no status protocol cannot answer the poll:
	// its start is the line landing, so the poll settles on the first pass
	// instead of failing a lane that is merely quiet.
	deadline := h.readyDeadline(time.Now())
	for {
		var st struct {
			State string `json:"state"`
		}
		if err := d.call(ctx, wire.Msg{Action: "status", Target: l.Pane}, &st); err == nil {
			if st.State != "" && st.State != "unknown" {
				started = true
				return nil
			}
		}
		if time.Now().After(deadline) {
			if !h.ReportsStatus() {
				started = true
				return nil
			}
			return fmt.Errorf("dm: agent %s in pane %s did not report ready", l.Name, l.Pane)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func (d Client) Prompt(ctx context.Context, name, text string) error {
	p, err := d.agentPane(ctx, name)
	if err != nil {
		return err
	}
	return d.call(ctx, wire.Msg{Action: "write-to", Target: p, Msg: text, Enter: true}, nil)
}

func (d Client) SendKeys(ctx context.Context, name string, keys ...string) error {
	p, err := d.agentPane(ctx, name)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if err := d.call(ctx, wire.Msg{Action: "keys", Target: p, Keys: []byte(key)}, nil); err != nil {
			return err
		}
	}
	return nil
}

// PingCommand is the line a lane runs in its own shell. dm's own quoting is not
// exposed, so this file owns it.
func (d Client) PingCommand(pane, message string) string {
	// The line is typed and then Enter is sent; a typed but unsubmitted line
	// does not wake an agent reading its own input.
	args := []string{"dm", "write-to", pane, "--msg", shellQuote(message), "--enter"}
	if d.session != "" {
		args = append(args, "-s", d.session)
	}
	return strings.Join(args, " ")
}

// BoxPing is the line a lane runs to post its finish to the session box. The
// parent reads the box; no pane is typed into. The key names the lane, so the
// parent can filter with --prefix lane/ and map the entry back to a minion.
func (d Client) BoxPing(key, message string) string {
	args := []string{"dm", "msg", "post", "--key", key, "--state", "done", "--msg", shellQuote(message)}
	if d.session != "" {
		args = append(args, "-s", d.session)
	}
	return strings.Join(args, " ")
}

func (d Client) FocusAgent(ctx context.Context, name string) error {
	p, err := d.agentPane(ctx, name)
	if err != nil {
		return err
	}
	return d.call(ctx, wire.Msg{Action: "focus", Target: p}, nil)
}

func (d Client) FocusTab(ctx context.Context, tab string) error {
	return d.call(ctx, wire.Msg{Action: "focus-window", Target: tab}, nil)
}

func (d Client) ClosePane(ctx context.Context, pane string) error {
	return ignoreGone(d.call(ctx, wire.Msg{Action: "close-pane", Target: pane}, nil), "no pane")
}

func (d Client) CloseWorkspace(ctx context.Context, ws string) error {
	return ignoreGone(d.call(ctx, wire.Msg{Action: "close-workspace", Target: ws}, nil), "no workspace")
}

// MarkReadyToReap posts a done message under the lane's box key, so a parent
// watching the lane/ prefix sees a lane it no longer needs, and the
// multiplexer can reap the pane.
func (d Client) MarkReadyToReap(ctx context.Context, key string) error {
	res, err := json.Marshal(map[string]string{
		"key":   key,
		"state": "done",
		"msg":   "lane done, ready to be reaped",
	})
	if err != nil {
		return err
	}
	return d.call(ctx, wire.Msg{Action: "msg-post", Res: res}, nil)
}

// ignoreGone treats closing something already closed as success. `down` may
// close a workspace's panes and then each minion's pane; the second call is not
// an error.
func ignoreGone(err error, marker string) error {
	if err != nil && strings.Contains(err.Error(), marker) {
		return nil
	}
	return err
}

// agentPane resolves the agent name through dm, never through a local map, so
// a restarted dungeon addresses the pane that exists now.
func (d Client) agentPane(ctx context.Context, name string) (string, error) {
	agents, err := d.Agents(ctx)
	if err != nil {
		return "", err
	}
	a, ok := agents[name]
	if !ok {
		return "", fmt.Errorf("dm: no agent %q", name)
	}
	return a.Pane, nil
}

// shellQuote wraps s in single quotes, where a POSIX shell expands nothing. An
// embedded quote is closed, escaped and reopened, so $, a backtick or a newline
// arrives at the pane as written.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// launchLine is the shell line a pane runs: the argv the harness built. The
// argv begins with the lane's environment assignments, so the program and every
// shell under it inherit the lane marker.
func launchLine(argv []string) string {
	// exec and env stay bare: the line begins with "exec ", which is how the
	// pane tells a program start from a prompt.
	return "exec env " + shellJoin(argv)
}

// shellJoin quotes argv for a POSIX shell.
func shellJoin(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = shellQuote(a)
	}
	return strings.Join(quoted, " ")
}
