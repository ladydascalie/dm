package cli

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"dm/internal/clidoc"
	"dm/internal/client"
	"dm/internal/keymap"
	"dm/internal/paths"
	"dm/internal/sin"
	"dm/internal/transport"
)

type cmdFlags struct {
	fs           *flag.FlagSet
	session      string
	layout       string
	msg          string
	enter        bool
	dir          string
	msgJSON      string
	lines        int
	scrollback   int
	jsonOut      bool
	key          string
	keyPrefix    string
	state        string
	body         string
	bodyFile     string
	tool         string
	ref          string
	upstream     string
	header       string
	to           string
	addr         string
	token        string
	readOnly     bool
	webRestart   bool
	envs         []string
	argv         []string
	pluginSplit  bool
	pluginWindow bool
	target       string
	pane         string
	toolCall     string
	spec         string
	seq          int
	from         string
	limit        int
	after        int
	timeout      time.Duration
	interval     time.Duration
	dry          bool
	all          bool
	raw          bool
	force        bool
	trust        bool
	check        bool
	live         bool
	stale        bool
	once         bool
	noWait       bool
	noBrowser    bool
	// The sin switches: one turn, one report, one resume, or this run's
	// allowance.
	oneShot      string
	resume       bool
	rounds       int
	timebox      time.Duration
	promptReport bool
	statsPrint   bool
	configPrint  bool
	toolsPrint   bool
	skillsPrint  bool
	mcpPrint     bool
	routesPrint  bool
	mcpCall      bool
	print        bool
	uninstall    bool
	args         []string
	root         string
	// usage overrides the flag set's usage printer. The bare-word fallback
	// sets it, because a bad flag there is a top-level mistake, not one
	// verb's.
	usage func() string

	sessionEnv  string // DM_SESSION when the shell exported one, else empty
	sessionFlag bool   // -s appeared on the command line
	resolved    bool   // the env default has been checked against a live session
}

// newFlagsAt builds the flag set for one verb, rooted at the given state dir.
func newFlagsAt(root, name string) *cmdFlags {
	c := &cmdFlags{fs: flag.NewFlagSet(name, flag.ExitOnError), root: root}
	// The cursor flags default to -1: the absent mark their value refuses to
	// cross.
	c.scrollback, c.seq, c.after = -1, -1, -1
	// A pane exports its session, so a command from inside it targets that
	// session without -s. Outside dm the default stays main. A dead
	// DM_SESSION falls back to main at resolveSession, after the parse.
	c.sessionEnv = os.Getenv("DM_SESSION")
	def := c.sessionEnv
	if def == "" {
		def = "main"
	}
	// The -s flag itself comes from the verb's table row via register, so a
	// verb that does not take -s never parses one.
	c.session = def
	return c
}

// newFlags builds the flag set for one verb, rooted where paths.StateDir
// resolves: DM_STATE wins, then the XDG and home defaults.
func newFlags(name string) *cmdFlags { return newFlagsAt(paths.StateDir(), name) }

// parse registers the verb's table flags and parses argv. The clidoc table
// is the parse-time source of truth: a verb gets exactly the flags its row
// declares, so -h and a bad flag print that verb's flags alone. A flag the
// row does not declare is refused, as it is not one the verb reads.
//
// The subverb decision and the flag parse both read what a flag consumed
// from the original argv order, so they cannot disagree: the one value a
// flag may still steal at parse time, the dangling flag's own missing
// value, is refused by name before Parse runs.
func (c *cmdFlags) parse(args []string) error {
	ordered := reorder(args)
	_, pos, dangling := split(args)
	verb := c.fs.Name()
	if verb == "msg" || verb == "secret" || verb == "plugin" || verb == "ask" || verb == "form" || verb == "dev" || verb == "mcp" {
		// The subverb of a grouped verb is the first positional, read
		// from the original argv order: reorder has moved a dangling
		// value-taking flag in front of it, and reading the reordered
		// slice would consume the subverb as the flag's value and lose
		// the name. A known subverb promotes the verb, so its row's
		// flags register. An unknown subverb is a command mistake, not
		// a flag one: the bare group registers no flags, so parsing
		// would refuse the first flag it met and bury the name that was
		// typed wrong under "flag provided but not defined". Skip the
		// parse and hand the positionals to the group's dispatcher,
		// which reports the unknown verb.
		if len(pos) > 0 {
			if clidoc.VerbFlags(verb+" "+pos[0]) != nil {
				verb = verb + " " + pos[0]
			} else {
				c.args = pos
				return nil
			}
		}
	}
	for _, f := range clidoc.VerbFlags(verb) {
		if err := c.register(f.Name, f.Desc); err != nil {
			return err
		}
	}
	// The verbs that start or attach a session also take -L and --force, which
	// their clidoc rows do not declare: the layout path registers both here,
	// and a row that declared them would register each one twice. The layout
	// verbs keep their own flag set instead, because layoutParse calls
	// c.fs.Parse and never c.parse, and c.parse is the call that applies
	// clidoc.VerbFlags.
	if verb == "attach" || verb == "new" {
		registerLayoutFlags(c)
	}
	c.fs.Usage = func() {
		out := c.fs.Output()
		if out == nil {
			out = os.Stderr
		}
		if c.usage != nil {
			fmt.Fprint(out, c.usage())
			return
		}
		if verb == "plugin" {
			fmt.Fprint(out, clidoc.PluginSubcommands())
			return
		}
		if verb == "msg" {
			fmt.Fprint(out, clidoc.MsgSubcommands())
			return
		}
		if verb == "secret" {
			fmt.Fprint(out, clidoc.SecretSubcommands())
			return
		}
		if verb == "ask" {
			fmt.Fprint(out, clidoc.AskSubcommands())
			return
		}
		if verb == "form" {
			fmt.Fprint(out, clidoc.FormSubcommands())
			return
		}
		if verb == "mcp" {
			fmt.Fprint(out, clidoc.MCPSubcommands())
			return
		}
		fmt.Fprint(out, clidoc.VerbHelp(verb))
	}
	// A value-taking flag left dangling at the end of argv has no value of
	// its own, and reorder has moved it in front of the positionals, so
	// Parse would feed it the first one: the subverb or the argument the
	// caller did type. Refuse the flag instead, and name it, never the
	// token it would have eaten. The verb's own flags are registered here,
	// so a flag the verb does not read still falls through to Parse, which
	// reports it as undefined. The check runs after the unknown-subverb
	// return, so a command mistake keeps precedence over a flag one.
	if dangling != "" && len(pos) > 0 {
		if f := c.fs.Lookup(strings.Trim(dangling, "-")); f != nil {
			return fmt.Errorf("%s: flag %s needs a value", verb, dangling)
		}
	}
	_ = c.fs.Parse(ordered)
	c.args = c.fs.Args()
	c.resolveSession()
	return nil
}

// resolveSession pins the target session: -s wins, then DM_SESSION when it
// names a live session, else main. The liveness check is the ls path's socket
// dial in transport, and the verdict is cached on the flags, so one verb run
// checks once. A dead DM_SESSION falls back to main with one stderr line, so
// a verb typed inside a dead pane is never silently retargeted.
func (c *cmdFlags) resolveSession() {
	if c.resolved {
		return
	}
	c.resolved = true
	c.fs.Visit(func(f *flag.Flag) {
		if f.Name == "s" {
			c.sessionFlag = true
		}
	})
	// An explicit -s never consults the environment. Without one the env
	// names the target, except main: there the fallback is the same session,
	// so the liveness check would decide nothing.
	if c.sessionFlag || c.sessionEnv == "" || c.sessionEnv == "main" {
		return
	}
	if envSessionLive(c.root, c.sessionEnv) {
		return
	}
	fmt.Fprintf(os.Stderr, "dm: session %q from DM_SESSION is not live; using main\n", c.sessionEnv)
	c.session = "main"
}

// envSessionLive reuses the ls liveness check: the session's socket answers.
func envSessionLive(root, name string) bool {
	sessions, err := transport.ListSessionsAt(root)
	if err != nil {
		return false
	}
	for _, s := range sessions {
		if s.Name == name {
			return s.Live
		}
	}
	return false
}

// split walks argv once and classifies every token: a flag and the value a
// withValue flag takes go to flags, the rest to positionals. The one token
// split consumes nothing for is a value-taking flag left dangling at the
// end of argv, and it names that one: parse refuses it before the reordered
// argv reaches Parse, where left in it would eat the first positional. A
// trailing token split took as the previous flag's value is a value, never
// a dangling flag. reorder and parse both read split, so the two cannot
// disagree on what a flag consumed.
func split(args []string) (flags, pos []string, dangling string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && a != "-" {
			flags = append(flags, a)
			if withValue[a] {
				if i+1 < len(args) {
					i++
					flags = append(flags, args[i])
				} else {
					dangling = a
				}
			}
			continue
		}
		pos = append(pos, a)
	}
	return flags, pos, dangling
}

// reorder moves flags before positionals, so -s may follow a pane id.
func reorder(args []string) []string {
	flags, pos, _ := split(args)
	return append(flags, pos...)
}

// register adds one table flag to the set, bound to the field the verb's Run
// path reads. The defaults are the ones the shared set carried, so parsing
// semantics do not move. A table row with no binding is a mistake in the
// table, and register reports it rather than panicking mid-parse.
func (c *cmdFlags) register(name, desc string) error {
	if c.registerSession(name, desc) || c.registerSecret(name, desc) || c.registerPlugin(name, desc) || c.registerDev(name, desc) || c.registerSin(name, desc) {
		return nil
	}
	return fmt.Errorf("cli: no field binding for flag %s", name)
}

// registerSession binds the flags every surface carries: the session, the
// message text and the output switches.
func (c *cmdFlags) registerSession(name, desc string) bool {
	switch name {
	case "s":
		c.fs.StringVar(&c.session, "s", c.session, desc)
	case "msg":
		c.fs.StringVar(&c.msg, "msg", "", desc)
	case "enter":
		c.fs.BoolVar(&c.enter, "enter", false, desc)
	case "dir":
		c.fs.StringVar(&c.dir, "dir", "right", desc)
	case "lines":
		c.fs.Var(countValue{&c.lines}, "lines", desc)
	case "scrollback":
		c.fs.Var(cursorValue{&c.scrollback}, "scrollback", desc)
	case "json":
		c.fs.BoolVar(&c.jsonOut, "json", false, desc)
	case "key":
		c.fs.StringVar(&c.key, "key", "", desc)
	case "prefix":
		c.fs.StringVar(&c.keyPrefix, "prefix", "", desc)
	case "state":
		c.fs.StringVar(&c.state, "state", "", desc)
	case "body":
		c.fs.StringVar(&c.body, "body", "", desc)
	case "body-file":
		c.fs.StringVar(&c.bodyFile, "body-file", "", desc)
	case "seq":
		c.fs.Var(cursorValue{&c.seq}, "seq", desc)
	case "from":
		c.fs.StringVar(&c.from, "from", "", desc)
	case "limit":
		c.fs.Var(countValue{&c.limit}, "limit", desc)
	case "after":
		c.fs.Var(cursorValue{&c.after}, "after", desc)
	case "timeout":
		c.fs.DurationVar(&c.timeout, "timeout", 5*time.Minute, desc)
	case "dry-run":
		c.fs.BoolVar(&c.dry, "dry-run", false, desc)
	case "all":
		c.fs.BoolVar(&c.all, "all", false, desc)
	case "raw":
		c.fs.BoolVar(&c.raw, "raw", false, desc)
	case "force":
		c.fs.BoolVar(&c.force, "force", false, desc)
	case "trust":
		c.fs.BoolVar(&c.trust, "trust", false, desc)
	case "action-json":
		c.fs.StringVar(&c.msgJSON, "action-json", "", desc)
	default:
		return false
	}
	return true
}

// registerSecret binds the flags the secret verbs carry.
func (c *cmdFlags) registerSecret(name, desc string) bool {
	switch name {
	case "tool":
		c.fs.StringVar(&c.tool, "tool", "", desc)
	case "ref":
		c.fs.StringVar(&c.ref, "ref", "", desc)
	case "upstream":
		c.fs.StringVar(&c.upstream, "upstream", "", desc)
	case "header":
		c.fs.StringVar(&c.header, "header", "", desc)
	case "to":
		c.fs.StringVar(&c.to, "to", "", desc)
	case "addr":
		c.fs.StringVar(&c.addr, "addr", keymap.DefaultWebAddr, desc)
	case "token":
		c.fs.StringVar(&c.token, "token", "", desc)
	case "read-only":
		c.fs.BoolVar(&c.readOnly, "read-only", false, desc)
	case "restart":
		c.fs.BoolVar(&c.webRestart, "restart", false, desc)
	case "env":
		c.fs.Var(repeatValue{&c.envs}, "env", desc)
	case "argv":
		c.fs.Var(repeatValue{&c.argv}, "argv", desc)
	default:
		return false
	}
	return true
}

// registerPlugin binds the flags the plugin and layout surfaces carry.
func (c *cmdFlags) registerPlugin(name, desc string) bool {
	switch name {
	case "split":
		c.fs.BoolVar(&c.pluginSplit, "split", false, desc)
	case "window":
		c.fs.BoolVar(&c.pluginWindow, "window", false, desc)
	case "target":
		c.fs.StringVar(&c.target, "target", "", desc)
	case "pane":
		c.fs.StringVar(&c.pane, "pane", "", desc)
	case "tool-call":
		c.fs.StringVar(&c.toolCall, "tool-call", "", desc)
	case "spec":
		c.fs.StringVar(&c.spec, "spec", "-", desc)
	case "check":
		c.fs.BoolVar(&c.check, "check", false, desc)
	case "live":
		c.fs.BoolVar(&c.live, "live", false, desc)
	case "stale":
		c.fs.BoolVar(&c.stale, "stale", false, desc)
	case "shelf":
		// The shelf flag is read before the parse, in runDevVerb: the dev row
		// declares it so the help and the pages list it, and the set carries
		// it so a declared flag always registers.
		c.fs.Bool("shelf", false, desc)
	case "print":
		c.fs.BoolVar(&c.print, "print", false, desc)
	case "uninstall":
		c.fs.BoolVar(&c.uninstall, "uninstall", false, desc)
	default:
		return false
	}
	return true
}

// registerDev binds the flags the dev view carries: the interval it re-reads
// the registry on and the one-frame switch. The view parses them from its own
// row, so its help and the pages show what it reads.
func (c *cmdFlags) registerDev(name, desc string) bool {
	switch name {
	case "interval":
		c.fs.DurationVar(&c.interval, "interval", time.Second, desc)
	case "once":
		c.fs.BoolVar(&c.once, "once", false, desc)
	case "no-wait":
		c.fs.BoolVar(&c.noWait, "no-wait", false, desc)
	case "no-browser":
		c.fs.BoolVar(&c.noBrowser, "no-browser", false, desc)
	case "task":
		// The task flag is read before the parse, in runDevVerb: a task's
		// pane carries it ahead of the command. The set carries it so a
		// declared flag always registers.
		c.fs.String("task", "", desc)
	case "group":
		// The group flag is read before the parse, in devShelfFlags: it
		// follows --shelf and names the shelf group the new pane joins. The
		// set carries it so a declared flag always registers.
		c.fs.String("group", "", desc)
	case "owner":
		// The owner flag is read before the parse too, in devShelfFlags: it
		// follows --shelf and carries the mark a sweep reads to tell a live
		// pane from an orphan. The set carries it so a declared flag always
		// registers.
		c.fs.String("owner", "", desc)
	default:
		return false
	}
	return true
}

// registerSin binds the flags the sin verb carries: the one-shot turn, this
// run's allowance and the five reports, so a pipe or a script gets sin's doors
// without the screen.
func (c *cmdFlags) registerSin(name, desc string) bool {
	switch name {
	case "p":
		c.fs.StringVar(&c.oneShot, "p", "", desc)
	case "rounds":
		c.fs.Var(roundsValue{&c.rounds}, "rounds", desc)
	case "timebox":
		c.fs.Var(timeboxValue{&c.timebox}, "timebox", desc)
	case "resume":
		c.fs.BoolVar(&c.resume, "resume", false, desc)
	case "r":
		c.fs.BoolVar(&c.resume, "r", false, desc)
	case "prompt":
		c.fs.BoolVar(&c.promptReport, "prompt", false, desc)
	case "stats":
		c.fs.BoolVar(&c.statsPrint, "stats", false, desc)
	case "config":
		c.fs.BoolVar(&c.configPrint, "config", false, desc)
	case "tools":
		c.fs.BoolVar(&c.toolsPrint, "tools", false, desc)
	case "skills":
		c.fs.BoolVar(&c.skillsPrint, "skills", false, desc)
	case "mcp":
		c.fs.BoolVar(&c.mcpPrint, "mcp", false, desc)
	case "mcp-call":
		c.fs.BoolVar(&c.mcpCall, "mcp-call", false, desc)
	case "routes":
		c.fs.BoolVar(&c.routesPrint, "routes", false, desc)
	default:
		return false
	}
	return true
}

// repeatValue is a repeatable flag value: --env KEY=VALUE or --argv WORD.
// Each occurrence appends one entry, so a flag can take several.
type repeatValue struct{ p *[]string }

func (v repeatValue) String() string { return strings.Join(*v.p, ",") }

func (v repeatValue) Set(s string) error {
	*v.p = append(*v.p, s)
	return nil
}

// countValue is a whole-number flag value: --lines and --limit. Zero means
// the flag is absent, so a negative count is refused at parse time instead
// of silently meaning the same thing.
type countValue struct{ p *int }

func (v countValue) String() string {
	if v.p == nil {
		return "0"
	}
	return strconv.Itoa(*v.p)
}

func (v countValue) Set(s string) error {
	n, err := strconv.Atoi(s)
	if err != nil {
		return errors.New("must be a whole number")
	}
	if n < 0 {
		return errors.New("must not be negative")
	}
	*v.p = n
	return nil
}

// roundsValue is the sin turn's allowance: a whole number of at least one. Zero
// is refused at parse time, because a turn of no rounds cannot answer, and the
// absent flag is how the config decides.
type roundsValue struct{ p *int }

func (v roundsValue) String() string {
	if v.p == nil || *v.p == 0 {
		return ""
	}
	return strconv.Itoa(*v.p)
}

func (v roundsValue) Set(s string) error {
	n, err := strconv.Atoi(s)
	if err != nil {
		return errors.New("must be a whole number")
	}
	if n < 1 {
		return errors.New("must be at least 1")
	}
	*v.p = n
	return nil
}

// timeboxValue is the sin turn's timebox: a Go duration the model reads as one
// line on every call. Zero, which is the absent flag, is no timebox, so a
// negative value is refused at parse time instead of reading as off.
// time.ParseDuration takes "20m" and "1h30m" and refuses everything else, so
// the refusal names the shape the flag wants. A box under a second is refused
// by the same rule the setter applies, because the harness line spells whole
// seconds and would read it as 0s.
type timeboxValue struct{ p *time.Duration }

func (v timeboxValue) String() string {
	if v.p == nil || *v.p == 0 {
		return ""
	}
	return v.p.String()
}

func (v timeboxValue) Set(s string) error {
	d, err := time.ParseDuration(s)
	if err != nil {
		return errors.New("must be a duration like 20m or 1h30m")
	}
	if err := sin.CheckTimebox(d); err != nil {
		return errors.New(strings.TrimPrefix(err.Error(), "timebox "))
	}
	*v.p = d
	return nil
}

// cursorValue is a sequence-number flag value: --after, --scrollback and
// --seq. The default -1 means the flag is absent, so anything below it is
// refused at parse time instead of silently meaning the same thing.
type cursorValue struct{ p *int }

func (v cursorValue) String() string {
	if v.p == nil {
		return "-1"
	}
	return strconv.Itoa(*v.p)
}

func (v cursorValue) Set(s string) error {
	n, err := strconv.Atoi(s)
	if err != nil {
		return errors.New("must be a whole number")
	}
	if n < -1 {
		return errors.New("must be a sequence number, or -1 for absent")
	}
	*v.p = n
	return nil
}

// extraArg reports the first positional beyond the n a verb takes, so a
// surplus argument is refused instead of silently dropped.
func (c *cmdFlags) extraArg(n int) error {
	if len(c.args) <= n {
		return nil
	}
	return fmt.Errorf("%s: unexpected argument %q", c.fs.Name(), c.args[n])
}

// withValue names the flags that take a value, so split knows where a flag
// ends and the next argument begins.
var withValue = map[string]bool{
	"-s": true, "--s": true, "-msg": true, "--msg": true,
	"-action-json": true, "--action-json": true, "-dir": true, "--dir": true,
	"-lines": true, "--lines": true, "-scrollback": true, "--scrollback": true,
	"-key": true, "--key": true, "-state": true, "--state": true,
	"-body": true, "--body": true, "-body-file": true, "--body-file": true,
	"-seq": true, "--seq": true, "-from": true, "--from": true,
	"-prefix": true, "--prefix": true, "-after": true, "--after": true,
	"-limit": true, "--limit": true, "-timeout": true, "--timeout": true,
	"-interval": true, "--interval": true,
	"-tool": true, "--tool": true, "-ref": true, "--ref": true,
	"-env": true, "--env": true,
	"-argv": true, "--argv": true,
	"-target": true, "--target": true,
	"-pane": true, "--pane": true,
	"-tool-call": true, "--tool-call": true,
	"-spec": true, "--spec": true,
	"-upstream": true, "--upstream": true, "-header": true, "--header": true,
	"-to": true, "--to": true,
	"-addr": true, "--addr": true, "-token": true, "--token": true,
	"-L": true, "--L": true, "-layout": true, "--layout": true,
	"-p": true, "--p": true,
	"-rounds": true, "--rounds": true,
	"-timebox": true, "--timebox": true,
}

// Run parses argv and runs one verb. The state root comes from
// paths.StateDir, so the environment decides where sessions live. A test
// moves the whole state tree by building its flags with newFlagsAt instead.

// Run parses argv and runs one verb. The state root comes from
// paths.StateDir, so the environment decides where sessions live. A test
// moves the whole state tree by building its flags with newFlagsAt instead.
func Run(argv []string) error {
	root := paths.StateDir()
	if len(argv) == 0 {
		return client.Run("main")
	}
	switch argv[0] {
	case "attach", "a", "new":
		return runSessionVerb(root, argv[0], argv[1:])
	case "web":
		return runWebVerb(root, argv[0], argv[1:])
	case "size":
		return runSizeVerb(root, argv[0], argv[1:])
	case "watch":
		return runWatchVerb(root, argv[0], argv[1:])
	case "ls", "list-sessions":
		return runLsVerb(root, argv[0], argv[1:])
	case "kill":
		return runKillVerb(root, argv[0], argv[1:])
	case "restart":
		return runRestartVerb(root, argv[0], argv[1:])
	case "reset":
		return runResetVerb(root, argv[0], argv[1:])
	case "upgrade":
		return runUpgradeVerb(root, argv[0], argv[1:])
	case "purge":
		return runPurgeVerb(root, argv[0], argv[1:])
	case "provision":
		return runProvisionCmd(root, argv[0], argv[1:])
	case "config":
		return runConfigVerb(root, argv[0], argv[1:])
	case "version":
		return runVersionVerb(root, argv[0], argv[1:])
	case "doctor":
		return runDoctorVerb(root, argv[0], argv[1:])
	case "man":
		return runManVerb(root, argv[0], argv[1:])
	case "llms":
		return runLlmsVerb(root, argv[0], argv[1:])
	case "html":
		return runHtmlVerb(root, argv[0], argv[1:])
	case "exec":
		return runExecVerb(root, argv[0], argv[1:])
	case "write-to", "write":
		return runWriteToVerb(root, argv[0], argv[1:])
	case "read":
		return runReadVerb(root, argv[0], argv[1:])
	case "yank":
		return runYankVerb(root, argv[0], argv[1:])
	case "wait":
		return runWaitVerb(root, argv[0], argv[1:])
	case "split":
		return runSplitVerb(root, argv[0], argv[1:])
	case "focus":
		return runFocusVerb(root, argv[0], argv[1:])
	case "rename-workspace":
		return runRenameWorkspaceVerb(root, argv[0], argv[1:])
	case "set-project":
		return runSetProjectVerb(root, argv[0], argv[1:])
	case "new-window":
		return runNewWindowVerb(root, argv[0], argv[1:])
	case "next-pane", "prev-pane", "next-window", "prev-window":
		return runNextPaneVerb(root, argv[0], argv[1:])
	case "status":
		return runStatusVerb(root, argv[0], argv[1:])
	case "dash":
		return runDashVerb(root, argv[0], argv[1:])
	case "peek":
		return runPeekVerb(root, argv[0], argv[1:])
	case "plugin":
		return runPluginVerb(root, argv[0], argv[1:])
	case "msg":
		return runMsgVerb(root, argv[0], argv[1:])
	case "ask":
		return runAskVerb(root, argv[0], argv[1:])
	case "form":
		return runFormVerb(root, argv[0], argv[1:])
	case "dev":
		return runDevVerb(root, argv[1:])
	case "sin":
		return runSinVerb(root, argv[1:])
	case "mcp":
		return runMCPVerb(root, argv[1:])
	case "census":
		return runCensusVerb(root, argv[0], argv[1:])
	case "list":
		return runListVerb(root, argv[0], argv[1:])
	case "secret":
		return runSecretVerb(root, argv[0], argv[1:])
	case "plan":
		return runPlanVerb(root, argv[0], argv[1:])
	case "layout":
		return runLayoutVerb(root, argv[0], argv[1:])
	default:
		return runDefaultVerb(root, argv)
	}
}
