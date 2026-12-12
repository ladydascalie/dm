package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"dm/internal/clidoc"
	"dm/internal/dev"
	"dm/internal/devview"
	"dm/internal/paths"
	"dm/internal/transport"
	"dm/internal/wire"
)

// runDevVerb is the dev group's front door: the registry of running dev
// commands. The first word is a subverb when the table carries a row for it.
// Anything else is the command itself, handed to the registry verbatim, so a
// flag meant for the command never reaches dm's own flag parser: `dm dev go
// run . -v` must reach go unchanged.
func runDevVerb(root string, args []string) error {
	// A declared task's pane runs this same group with the task named ahead of
	// the command: `dm dev --task <name> <cmd...>`. The word comes before the
	// subverb check, because the rest of the argv is the command, not dm's.
	if len(args) > 0 && args[0] == devTaskFlag {
		if len(args) < 3 {
			return fmt.Errorf("dev --task needs a task name and a command")
		}
		return devRun(args[2:], args[1])
	}
	// The shelf flag comes before the subverb check, because it takes the
	// whole group: `dm dev --shelf <command>` is one split request, not a
	// command dm runs itself.
	if len(args) > 0 && args[0] == devShelfFlag {
		return devShelf(root, args[1:])
	}
	// The fleet view is a row of its own, so it parses before the group's
	// table is read: its flags are the view's and the bare group has none.
	if len(args) > 0 && args[0] == "fleet" {
		return devFleet(root, args[1:])
	}
	if len(args) == 0 {
		fmt.Print(clidoc.DevSubcommands())
		return nil
	}
	first := args[0]
	if first == "help" || first == "-h" || first == "--help" {
		fmt.Print(clidoc.DevSubcommands())
		return nil
	}
	// An explicit -- strips the escape and runs the rest as the command, so a
	// command whose first word is a dm subverb can still be started.
	if first == "--" {
		return devRun(args[1:], "")
	}
	if clidoc.VerbFlags("dev "+first) == nil {
		return devRun(args, "")
	}
	c := newFlagsAt(root, "dev")
	if err := c.parse(args); err != nil {
		return err
	}
	return devVerb(c)
}

// devShelfFlag is the word that runs the command in its own shelved pane.
const devShelfFlag = "--shelf"

// devGroupFlag puts the shelved pane in a named shelf group, so the sidebar
// draws it under that group's own subheader. Absent means the default group.
const devGroupFlag = "--group"

// devOwnerFlag puts an owner mark on the shelved pane. dm stores the string and
// echoes it: the vocabulary is sin's, and dm reads no meaning into it. Absent
// sends no mark, which is a pane a sweep must leave alone.
const devOwnerFlag = "--owner"

// devTaskFlag is the word a declared task's pane carries ahead of its command.
const devTaskFlag = "--task"

// devShelf opens one pane on the shelf and starts the command in it. The
// request carries the pane to split, the program to run and the name the pane
// carries, and the server prunes the new pane out of the window's tree before
// its PTY comes up, so the grid never shows it.
//
// The shelf is a session surface: it refuses outside a pane, because there is
// no session to split in and no pane to split. The pane runs this same binary,
// so the record the run writes names the id this verb prints.
func devShelf(root string, args []string) error {
	session := os.Getenv("DM_SESSION")
	pane := os.Getenv("DM_PANE")
	if session == "" || pane == "" {
		return fmt.Errorf("dev --shelf: DM_SESSION and DM_PANE must be set: the shelf is a session surface")
	}
	shelf, args, err := devShelfFlags(args)
	if err != nil {
		return err
	}
	// An explicit -- strips the escape, so a command whose first word is
	// --shelf still starts, the way `dm dev --` runs a subverb word.
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		return fmt.Errorf("dev --shelf needs a command")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	// The pane runs this build, so the record it writes has the id below.
	argv := append([]string{exe, "dev"}, args...)
	cwd, _ := os.Getwd()
	m, err := transport.RPCAt(root, session, wire.Msg{
		Action: "split", Target: pane, Dir: "right",
		Name:  devPaneName(cwd, args),
		Shelf: true, NoFocus: true, Argv: argv, Group: shelf.group, Owner: shelf.owner,
	})
	if err != nil {
		return err
	}
	if !m.OK {
		return fmt.Errorf("%s", m.Error)
	}
	var res struct {
		Pane string `json:"pane"`
	}
	_ = json.Unmarshal(m.Res, &res)
	fmt.Println(res.Pane)
	return nil
}

// devShelfOpts is what the shelf flag does to the split: the group the pane
// joins and the owner mark it carries. Both empty is the default group and an
// unowned pane.
type devShelfOpts struct {
	group string
	owner string
}

// devShelfFlags peels the shelf's own flags off the front of the command, the
// way an explicit -- ends them. Both flags come before the command and may
// appear in either order, so a caller writes what it means. A flag needs its
// value; a flag named nowhere leaves its field empty.
func devShelfFlags(args []string) (devShelfOpts, []string, error) {
	var o devShelfOpts
	for len(args) > 0 && args[0] != "--" {
		switch args[0] {
		case devGroupFlag, devOwnerFlag:
			if len(args) < 2 || args[1] == "" {
				return devShelfOpts{}, nil, fmt.Errorf("dev --shelf %s needs a value", args[0])
			}
			if args[0] == devGroupFlag {
				o.group = args[1]
			} else {
				o.owner = args[1]
			}
			args = args[2:]
		default:
			return o, args, nil
		}
	}
	return o, args, nil
}

// maxDevPaneName caps the name a shelved dev pane carries. It matches the
// server's box text rule for every client-supplied name, so the split is never
// refused for a command that is legal to run.
const maxDevPaneName = 128

// devPaneName builds the name a shelved dev pane carries: the folder the
// command runs in, a colon, and the command. A name over the cap is cut on a
// rune boundary with no trailing colon, so it reads as a run, not as a folder.
func devPaneName(cwd string, args []string) string {
	name := strings.Join(args, " ")
	if folder := paths.FolderName(cwd); folder != "" {
		name = folder + ": " + name
	}
	return capDevPaneName(name)
}

// capDevPaneName cuts a pane name to the cap on a rune boundary, so the split is
// never refused for a name dm built.
func capDevPaneName(name string) string {
	if len(name) <= maxDevPaneName {
		return name
	}
	cut := maxDevPaneName
	for cut > 0 && !utf8.RuneStart(name[cut]) {
		cut--
	}
	return strings.TrimRight(name[:cut], ": ")
}

// devFleet opens the read-only view over the registry: `dm dev fleet`. The
// row carries its flags, so the parse, the defaults and the session resolution
// are the ones every other verb takes.
func devFleet(root string, args []string) error {
	c := newFlagsAt(root, "dev fleet")
	if err := c.parse(args); err != nil {
		return err
	}
	if err := c.extraArg(0); err != nil {
		return err
	}
	code := devview.RunDevFleet(context.Background(), devview.DevFleetOptions{
		Interval: c.interval, Once: c.once, Root: root,
		Session: devFleetSession{root: root, session: c.session},
		Out:     os.Stdout, ErrOut: os.Stderr,
	})
	if code != 0 {
		// The view answers in exit codes, the way dm plan fleet does: a
		// registry it cannot read is a failure, not an empty table.
		os.Exit(code)
	}
	return nil
}

// devFleetSession is devview.DevSession over the session's own socket: the
// read the preview asks for and the focus the action box runs. The view names
// no service, so this is the one place that puts the two back together.
type devFleetSession struct {
	root    string
	session string
}

func (s devFleetSession) Read(pane string) (string, error) {
	m, err := transport.RPCAt(s.root, s.session, wire.Msg{Action: "read", Target: pane})
	if err != nil {
		return "", err
	}
	if !m.OK {
		return "", fmt.Errorf("%s", m.Error)
	}
	var res struct {
		Lines []string `json:"lines"`
	}
	if err := json.Unmarshal(m.Res, &res); err != nil {
		return "", err
	}
	return strings.Join(res.Lines, "\n"), nil
}

func (s devFleetSession) Focus(pane string) error {
	m, err := transport.RPCAt(s.root, s.session, wire.Msg{Action: "focus", Target: pane})
	if err != nil {
		return err
	}
	if !m.OK {
		return fmt.Errorf("%s", m.Error)
	}
	return nil
}

// devVerb routes the subverbs. c.args[0] is the subverb the parse promoted,
// because the table is the parse-time source of truth.
func devVerb(c *cmdFlags) error {
	switch c.args[0] {
	case "tasks":
		return devTasks(c)
	case "up":
		return devUp(c)
	case "down":
		return devDown(c)
	case "ls":
		return devLs(c)
	case "port":
		return devPort(c)
	case "rm":
		return devRm(c)
	}
	return fmt.Errorf("dev: unknown verb %q: want tasks, up, down, ls, port or rm", c.args[0])
}

// devRun runs the command under the registry and returns its exit code through
// os.Exit, the way dm wait mirrors the command it ran. A run that never
// started is an error, which main turns into exit 1.
func devRun(args []string, task string) error {
	code, err := dev.Run(args, task, os.Stderr)
	if err != nil {
		return err
	}
	if code != 0 {
		os.Exit(code)
	}
	return nil
}

// devListing is one row dm dev ls reads: the record as the file holds it, plus
// the port evidence read now. A stale record keeps its evidence too, so the
// table says the same thing for a run that died.
type devListing struct {
	entry dev.Entry
	ports []int
	known bool
}

// devListings reads the registry under root, drops the files it cannot use
// with a line on stderr, reads each run's live ports, and sorts live rows
// before stale ones, then by repo, then by start time. A dead run never sits
// above a live one.
func devListings(root string) ([]devListing, error) {
	entries, err := dev.List(root)
	if err != nil {
		return nil, err
	}
	out := make([]devListing, 0, len(entries))
	for _, e := range entries {
		if e.Err != nil {
			fmt.Fprintf(os.Stderr, "dm dev ls: %v\n", e.Err)
			continue
		}
		ports, known := dev.Ports(e.PID)
		// A known answer with no ports is an empty list, so JSON prints [] and
		// not null. The null is reserved for a platform that cannot answer.
		if known && ports == nil {
			ports = []int{}
		}
		out = append(out, devListing{entry: e, ports: ports, known: known})
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].entry, out[j].entry
		if a.Live != b.Live {
			return a.Live
		}
		if a.Repo != b.Repo {
			return a.Repo < b.Repo
		}
		return a.Started.Before(b.Started)
	})
	return out, nil
}

// devLs prints the registry as a table, or as the JSON array with --json.
// --live hides stale rows. It never writes.
func devLs(c *cmdFlags) error {
	if err := c.extraArg(1); err != nil {
		return err
	}
	listings, err := devListings(c.root)
	if err != nil {
		return err
	}
	if c.live {
		live := listings[:0]
		for _, l := range listings {
			if l.entry.Live {
				live = append(live, l)
			}
		}
		listings = live
	}
	if c.jsonOut {
		return printDevListingsJSON(listings)
	}
	printDevTable(listings)
	return nil
}

// devListingJSON is one record as dm dev ls --json prints it: the file's fields
// plus the evidence read at list time. ports is null when the platform cannot
// answer and [] when the run holds no listening socket.
type devListingJSON struct {
	Live     bool      `json:"live"`
	PID      int       `json:"pid"`
	Repo     string    `json:"repo"`
	Worktree string    `json:"worktree"`
	Branch   string    `json:"branch"`
	Cwd      string    `json:"cwd"`
	Command  string    `json:"command"`
	Argv     []string  `json:"argv"`
	Started  time.Time `json:"started"`
	Session  string    `json:"session"`
	Pane     string    `json:"pane"`
	Task     string    `json:"task"`
	Ports    []int     `json:"ports"`
}

func printDevListingsJSON(listings []devListing) error {
	rows := make([]devListingJSON, 0, len(listings))
	for _, l := range listings {
		r := l.entry.Record
		rows = append(rows, devListingJSON{
			Live:     l.entry.Live,
			PID:      r.PID,
			Repo:     r.Repo,
			Worktree: r.Worktree,
			Branch:   r.Branch,
			Cwd:      r.Cwd,
			Command:  r.Command,
			Argv:     r.Argv,
			Started:  r.Started,
			Session:  r.Session,
			Pane:     r.Pane,
			Task:     r.Task,
			Ports:    l.ports,
		})
	}
	b, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}

// printDevTable prints the registry as PID LIVE TASK PORTS REPO WORKTREE BRANCH
// COMMAND, the columns a reader scans for "what runs from where".
func printDevTable(listings []devListing) {
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "PID\tLIVE\tTASK\tPORTS\tREPO\tWORKTREE\tBRANCH\tCOMMAND")
	for _, l := range listings {
		r := l.entry.Record
		live := "no"
		if l.entry.Live {
			live = "yes"
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			r.PID, live, devCell(orDash(r.Task)), devPortsCell(l), devCell(orDash(r.Repo)), devCell(orDash(r.Worktree)), devCell(orDash(r.Branch)), devCell(r.Command))
	}
	_ = w.Flush()
}

// devPortsCell renders the port evidence the way the table reads it: ? for a
// platform that cannot answer, - for a run that holds nothing.
func devPortsCell(l devListing) string {
	if !l.known {
		return "?"
	}
	if len(l.ports) == 0 {
		return "-"
	}
	ports := make([]string, 0, len(l.ports))
	for _, p := range l.ports {
		ports = append(ports, strconv.Itoa(p))
	}
	return strings.Join(ports, ",")
}

// orDash renders an empty field as a dash, so the column stays readable: a main
// checkout has no worktree, a detached HEAD has no branch.
func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// devCell keeps a value inside one table cell: a record's command comes from
// argv, so it may carry the tab or newline that would break the row.
func devCell(s string) string {
	return strings.NewReplacer("\t", " ", "\r", " ", "\n", " ").Replace(s)
}

// devPortRow is one answer from dm dev port: a registered run, or a process
// that never called dm dev with the repo and worktree its cwd belongs to.
type devPortRow struct {
	PID        int    `json:"pid"`
	Registered bool   `json:"registered"`
	Command    string `json:"command"`
	Cwd        string `json:"cwd"`
	Repo       string `json:"repo"`
	Worktree   string `json:"worktree"`
	Branch     string `json:"branch"`
}

// devPort names who holds a port. A registered run whose process tree holds the
// socket wins; otherwise every raw holder is named with its own cwd identity.
func devPort(c *cmdFlags) error {
	if err := c.extraArg(2); err != nil {
		return err
	}
	if len(c.args) < 2 {
		return fmt.Errorf("dev port needs a port")
	}
	port, err := strconv.Atoi(c.args[1])
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("dev port: %q is not a port, want 1..65535", c.args[1])
	}
	// The verb answers from socket evidence or not at all. A platform that
	// cannot read sockets must not report a held port as free.
	if _, known := dev.Ports(os.Getpid()); !known {
		return fmt.Errorf("dev port: this platform cannot read listening sockets")
	}
	rows := devPortRows(c.root, port)
	if c.check {
		if len(rows) == 0 {
			return nil
		}
		os.Exit(1)
	}
	if c.jsonOut {
		b, err := json.Marshal(rows)
		if err != nil {
			return err
		}
		fmt.Println(string(b))
		return nil
	}
	printDevPortTable(rows, port)
	return nil
}

// devPortRows finds the registered runs whose tree holds the port, else the raw
// holders. A run's tree holding the port is what dev.Ports answers for the
// run's command pid: the listener may be the command itself or a descendant.
func devPortRows(root string, port int) []devPortRow {
	rows := []devPortRow{}
	for _, rec := range devLiveRecords(root) {
		ports, _ := dev.Ports(rec.PID)
		if !hasPort(ports, port) {
			continue
		}
		rows = append(rows, devPortRow{
			PID:        rec.PID,
			Registered: true,
			Command:    rec.Command,
			Cwd:        rec.Cwd,
			Repo:       rec.Repo,
			Worktree:   rec.Worktree,
			Branch:     rec.Branch,
		})
	}
	if len(rows) > 0 {
		return rows
	}
	for _, h := range dev.Holders(port) {
		row := devPortRow{PID: h.PID, Command: h.Cmdline, Cwd: h.Cwd}
		if h.Cwd != "" {
			id := dev.Identify(h.Cwd)
			row.Repo, row.Worktree, row.Branch = id.Repo, id.Worktree, id.Branch
		}
		rows = append(rows, row)
	}
	return rows
}

// devLiveRecords reads the registry's live records, which are the only runs
// that can hold a socket now.
func devLiveRecords(root string) []dev.Record {
	entries, err := dev.List(root)
	if err != nil {
		return nil
	}
	var out []dev.Record
	for _, e := range entries {
		if e.Err == nil && e.Live && e.PID > 0 {
			out = append(out, e.Record)
		}
	}
	return out
}

func hasPort(ports []int, port int) bool {
	for _, p := range ports {
		if p == port {
			return true
		}
	}
	return false
}

func printDevPortTable(rows []devPortRow, port int) {
	if len(rows) == 0 {
		fmt.Printf("port %d is free\n", port)
		return
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "PID\tRUN\tCOMMAND\tREPO\tWORKTREE\tBRANCH")
	for _, r := range rows {
		run := "raw"
		if r.Registered {
			run = "registered"
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\n",
			r.PID, run, devCell(r.Command), devCell(orDash(r.Repo)), devCell(orDash(r.Worktree)), devCell(orDash(r.Branch)))
	}
	_ = w.Flush()
}

// devRm drops the registry's stale records. --stale is required, because the
// verb has no other job: a live record is never removed.
func devRm(c *cmdFlags) error {
	if err := c.extraArg(1); err != nil {
		return err
	}
	if !c.stale {
		return fmt.Errorf("dev rm needs --stale")
	}
	dropped, err := dev.Prune(c.root)
	if err != nil {
		return err
	}
	for _, e := range dropped {
		fmt.Printf("removed %s\n", e.Name)
	}
	return nil
}
