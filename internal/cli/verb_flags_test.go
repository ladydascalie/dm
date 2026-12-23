package cli

// Per-verb flag registration. The clidoc table is the parse-time source of
// truth: a verb registers exactly the flags its row declares, its Run path
// reads only fields those flags set, and the usage printer shows that row
// alone.

import (
	"bytes"
	"flag"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"strings"
	"testing"

	"dm/internal/clidoc"
	"dm/internal/testutil"
)

// ownFlagSet are the verbs that keep their own flag.FlagSet instead of the
// cmdFlags, so the per-verb tests skip them.
var ownFlagSet = map[string]bool{"man": true, "llms": true, "html": true, "layout": true}

// layoutAttachFlags are the flags the layout path adds to the verbs that start
// or attach a session: -L and its long form, and the --force that resets the
// session first. clidoc carries no layout row yet, so these register in
// cli.go beside the table's flags, and the tests below allow for them.
var layoutAttachFlags = map[string][]string{
	"attach": {"L", "layout", "force"},
	"new":    {"L", "layout", "force"},
}

// parseVerb builds one verb's flag set the way Run does and parses the args a
// bare invocation would carry. A msg subverb travels as the positional parse
// looks for.
func parseVerb(t *testing.T, verb string) *cmdFlags {
	t.Helper()
	name := verb
	args := []string{}
	for _, grouped := range []string{"msg ", "secret ", "plugin ", "ask ", "form ", "dev ", "mcp "} {
		sub, ok := strings.CutPrefix(verb, grouped)
		if !ok {
			continue
		}
		name = strings.TrimSuffix(grouped, " ")
		args = append(args, sub)
		break
	}
	c := newFlagsAt(t.TempDir(), name)
	if err := c.parse(args); err != nil {
		t.Fatalf("parse %s = %v", verb, err)
	}
	return c
}

// allFlagNames is every flag name the table declares, once.
func allFlagNames() []string {
	var names []string
	seen := map[string]bool{}
	for _, verb := range clidoc.Verbs() {
		for _, f := range clidoc.VerbFlags(verb) {
			if !seen[f.Name] {
				seen[f.Name] = true
				names = append(names, f.Name)
			}
		}
	}
	return names
}

// TestVerbParsesExactlyItsTableFlags runs one subtest per verb: the set
// carries every flag the row declares, nothing else, and one flag another row
// declares is absent, which is the parse-time proof of refusal.
func TestVerbParsesExactlyItsTableFlags(t *testing.T) {
	t.Parallel()
	every := allFlagNames()
	for _, verb := range clidoc.Verbs() {
		if ownFlagSet[verb] {
			continue
		}
		t.Run(verb, func(t *testing.T) {
			t.Parallel()
			c := parseVerb(t, verb)
			declared := map[string]bool{}
			for _, f := range clidoc.VerbFlags(verb) {
				declared[f.Name] = true
				if c.fs.Lookup(f.Name) == nil {
					t.Errorf("dm %s does not register --%s", verb, f.Name)
				}
			}
			for _, name := range layoutAttachFlags[verb] {
				declared[name] = true
				if c.fs.Lookup(name) == nil {
					t.Errorf("dm %s does not register --%s", verb, name)
				}
			}
			n := 0
			c.fs.VisitAll(func(*flag.Flag) { n++ })
			if n != len(declared) {
				t.Errorf("dm %s registers %d flags, want %d", verb, n, len(declared))
			}
			for _, name := range every {
				if declared[name] {
					continue
				}
				if c.fs.Lookup(name) != nil {
					t.Errorf("dm %s registers --%s, which its table row does not declare", verb, name)
				}
				break // one foreign flag absent is the proof
			}
		})
	}
}

// TestRegisterRefusesABindinglessRow proves a table row register has no field
// binding for comes back as an error, not a panic mid-parse.
func TestRegisterRefusesABindinglessRow(t *testing.T) {
	t.Parallel()
	c := newFlagsAt(t.TempDir(), "read")
	if err := c.register("nosuchflag", ""); err == nil {
		t.Fatal("register on a bindingless row = nil, want an error")
	}
}

// flagDefaults is the default every registered flag must keep, as the flag
// package renders a DefValue. -s is absent: its default follows DM_SESSION.
var flagDefaults = map[string]string{
	"msg": "", "enter": "false", "dir": "right", "lines": "0",
	"scrollback": "-1", "json": "false", "key": "", "prefix": "",
	"state": "", "body": "", "body-file": "", "seq": "-1", "from": "",
	"limit": "0", "after": "-1", "timeout": "5m0s", "dry-run": "false",
	"all": "false", "raw": "false", "force": "false", "trust": "false", "action-json": "",
	"argv": "", "split": "false", "window": "false", "target": "",
	"addr": "127.0.0.1:8099", "token": "", "read-only": "false", "restart": "false",
	"pane": "", "tool-call": "", "spec": "-",
	"check": "false", "print": "false", "uninstall": "false",
	"live": "false", "stale": "false", "shelf": "false",
	"interval": "1s", "once": "false", "no-wait": "false", "no-browser": "false", "task": "", "group": "", "owner": "",
	"p": "", "prompt": "false", "stats": "false", "config": "false",
	"tools": "false", "skills": "false", "mcp": "false", "mcp-call": "false", "rounds": "", "timebox": "",
	"routes": "false",
	"resume": "false", "r": "false",
}

// TestFlagDefaultsSurvivePerVerbRegistration proves the per-verb sets keep
// the defaults the shared set carried.
func TestFlagDefaultsSurvivePerVerbRegistration(t *testing.T) {
	t.Parallel()
	for _, verb := range clidoc.Verbs() {
		if ownFlagSet[verb] {
			continue
		}
		c := parseVerb(t, verb)
		for _, f := range clidoc.VerbFlags(verb) {
			if f.Name == "s" {
				continue
			}
			got := c.fs.Lookup(f.Name)
			if got == nil {
				t.Errorf("dm %s does not register --%s", verb, f.Name)
				continue
			}
			if want := flagDefaults[f.Name]; got.DefValue != want {
				t.Errorf("dm %s --%s defaults to %q, want %q", verb, f.Name, got.DefValue, want)
			}
		}
	}
}

// fieldFlag maps a cmdFlags field to the flag that sets it.
var fieldFlag = map[string]string{
	"session": "s", "msg": "msg", "enter": "enter", "dir": "dir",
	"msgJSON": "action-json", "lines": "lines", "scrollback": "scrollback",
	"jsonOut": "json", "key": "key", "keyPrefix": "prefix", "state": "state",
	"body": "body", "bodyFile": "body-file", "seq": "seq", "from": "from",
	"limit": "limit", "after": "after", "timeout": "timeout", "dry": "dry-run",
	"all": "all", "raw": "raw", "force": "force", "trust": "trust",
	"tool": "tool", "ref": "ref", "upstream": "upstream", "header": "header",
	"to": "to", "envs": "env",
	"argv":        "argv",
	"pluginSplit": "split", "pluginWindow": "window", "target": "target",
	"pane": "pane", "toolCall": "tool-call", "spec": "spec",
	"addr": "addr", "token": "token", "readOnly": "read-only",
	"webRestart": "restart",
	"check":      "check", "print": "print", "uninstall": "uninstall",
	"live": "live", "stale": "stale",
	"interval": "interval", "once": "once", "noWait": "no-wait", "noBrowser": "no-browser",
	"oneShot": "p", "resume": "resume", "rounds": "rounds", "timebox": "timebox", "promptReport": "prompt", "statsPrint": "stats",
	"configPrint": "config", "toolsPrint": "tools", "skillsPrint": "skills", "mcpPrint": "mcp", "mcpCall": "mcp-call",
	"routesPrint": "routes",
}

// cmdFlagsMethods are the methods the walk recurses into. parse is missing on
// purpose: it registers flags instead of reading them.
var cmdFlagsMethods = map[string]bool{"boxCursor": true, "extraArg": true}

// notFlags are the cmdFlags fields no flag sets. sessionFlag is the parse's own
// record of whether -s appeared, so a verb can tell an absent flag from the
// session the field defaults to.
var notFlags = map[string]bool{
	"fs": true, "args": true, "root": true, "usage": true, "sessionFlag": true,
}

// TestEveryVerbReadsOnlyDeclaredFlags walks Run's switch, follows each case to
// its handler, and proves every cmdFlags field read under it is a flag the
// verb's table row declares. A read the table does not declare is a bug: the
// verb would eat a flag its help never shows.
func TestEveryVerbReadsOnlyDeclaredFlags(t *testing.T) {
	t.Parallel()
	fset := gotoken.NewFileSet()
	// The files the front door lives in: Run, its verb handlers and the
	// grouped dispatchers. A verb body that calls into another file's runner
	// is not followed, so that file's flags stay out of this walk.
	files := map[string]*ast.File{}
	for _, name := range []string{
		"cli.go", "cli_verbs.go", "cli_verbs_io.go",
		"cli_secret.go", "cli_box.go", "cli_ask.go", "cli_form.go",
		"cli_dev.go", "cli_reset.go", "cli_list.go", "cli_wait.go", "cli_sin.go",
		"cli_mcp.go",
	} {
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		files[name] = f
	}
	// The functions that read the cmdFlags: a *cmdFlags receiver or param.
	readers := map[string]*ast.FuncDecl{}
	takesFlags := func(ty ast.Expr) bool {
		star, ok := ty.(*ast.StarExpr)
		return ok && fmtIdent(star.X, "cmdFlags")
	}
	var run *ast.FuncDecl
	handlers := map[string]*ast.FuncDecl{}
	for _, f := range files {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			if fn.Name.Name == "Run" {
				run = fn
			}
			if strings.HasPrefix(fn.Name.Name, "run") {
				handlers[fn.Name.Name] = fn
			}
			if fn.Recv != nil && len(fn.Recv.List) > 0 && takesFlags(fn.Recv.List[0].Type) {
				readers[fn.Name.Name] = fn
				continue
			}
			for _, p := range fn.Type.Params.List {
				if takesFlags(p.Type) {
					readers[fn.Name.Name] = fn
					break
				}
			}
		}
	}
	if run == nil {
		t.Fatal("Run not found in the cli package")
	}

	// walk collects the flags one node's field reads set, following calls to
	// the other readers. visited breaks the recursion on a cycle.
	var walk func(node ast.Node, into map[string]bool, visited map[string]bool)
	walk = func(node ast.Node, into map[string]bool, visited map[string]bool) {
		ast.Inspect(node, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if ok {
				switch fun := call.Fun.(type) {
				case *ast.SelectorExpr:
					if id, ok := fun.X.(*ast.Ident); ok && id.Name == "c" &&
						cmdFlagsMethods[fun.Sel.Name] && !visited[fun.Sel.Name] {
						visited[fun.Sel.Name] = true
						walk(readers[fun.Sel.Name].Body, into, visited)
					}
				case *ast.Ident:
					if inner, ok := readers[fun.Name]; ok && inner != run && !visited[fun.Name] {
						visited[fun.Name] = true
						walk(inner.Body, into, visited)
					}
				}
				return true
			}
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			id, ok := sel.X.(*ast.Ident)
			if !ok || id.Name != "c" {
				return true
			}
			name := sel.Sel.Name
			switch {
			case name == "parse", cmdFlagsMethods[name], notFlags[name]:
			case fieldFlag[name] != "":
				into[fieldFlag[name]] = true
			default:
				t.Errorf("cmdFlags field %q is not mapped to a flag; extend fieldFlag or drop the field", name)
			}
			return true
		})
	}

	// verbOf maps a table label to the table row that parses it. The bare
	// fallback parses as attach.
	verbOf := func(label string) string {
		if label == "" {
			return "attach" // the bare fallback parses as attach
		}
		aliases := map[string]string{"a": "attach", "write": "write-to", "list-sessions": "ls"}
		if v, ok := aliases[label]; ok {
			return v
		}
		for _, v := range clidoc.Verbs() {
			if v == label {
				return v
			}
		}
		return label
	}

	// declaredOf gathers the flags a verb's rows declare. A grouped verb
	// dispatches on args, so its rows are the union of its subverbs.
	declaredOf := func(verb string) map[string]bool {
		out := map[string]bool{}
		grouped := verb == "msg" || verb == "secret" || verb == "plugin" || verb == "ask" || verb == "dev" || verb == "plan" || verb == "mcp"
		for _, v := range clidoc.Verbs() {
			if grouped && !strings.HasPrefix(v, verb+" ") {
				continue
			} else if v != verb {
				continue
			}
			for _, fl := range clidoc.VerbFlags(v) {
				out[fl.Name] = true
			}
			for _, name := range layoutAttachFlags[verb] {
				out[name] = true
			}
		}
		return out
	}

	// dispatch checks a verb whose body dispatches on its first argument:
	// each case label L must read only the flags the row prefix+L declares.
	dispatch := func(fn *ast.FuncDecl, prefix string) int {
		checked := 0
		for _, stmt := range fn.Body.List {
			sw, ok := stmt.(*ast.SwitchStmt)
			if !ok {
				continue
			}
			for _, stmt := range sw.Body.List {
				cc, ok := stmt.(*ast.CaseClause)
				if !ok {
					continue
				}
				for _, e := range cc.List {
					bl, ok := e.(*ast.BasicLit)
					if !ok || bl.Kind != gotoken.STRING {
						continue
					}
					label := strings.Trim(bl.Value, `"`)
					reads := map[string]bool{}
					walk(cc, reads, map[string]bool{fn.Name.Name: true})
					declared := declaredOf(prefix + label)
					if !verbRowExists(prefix + label) {
						t.Errorf("%s case %q maps to no table row", fn.Name.Name, prefix+label)
						continue
					}
					checked++
					for name := range reads {
						if !declared[name] {
							t.Errorf("dm %s%s reads %q, which its table row does not declare", prefix, label, name)
						}
					}
				}
			}
		}
		if checked == 0 {
			t.Errorf("%s dispatches no cases", fn.Name.Name)
		}
		return checked
	}

	// routes reads Run's switch: each verb case maps to the handler it calls,
	// and the default clause is the bare-word attach fallback. Run delegates
	// to the handler, so the handler is where the flags are read now.
	routes := map[string]string{}
	var bare *ast.FuncDecl
	for _, stmt := range run.Body.List {
		sw, ok := stmt.(*ast.SwitchStmt)
		if !ok {
			continue
		}
		for _, stmt := range sw.Body.List {
			cc, ok := stmt.(*ast.CaseClause)
			if !ok {
				continue
			}
			name := ""
			for _, s := range cc.Body {
				ret, ok := s.(*ast.ReturnStmt)
				if !ok || len(ret.Results) != 1 {
					continue
				}
				call, ok := ret.Results[0].(*ast.CallExpr)
				if !ok {
					continue
				}
				id, ok := call.Fun.(*ast.Ident)
				if !ok {
					continue
				}
				name = id.Name
			}
			if name == "" {
				t.Errorf("Run case %v calls no handler", cc.List)
				continue
			}
			if cc.List == nil {
				bare = handlers[name]
				continue
			}
			for _, e := range cc.List {
				bl, ok := e.(*ast.BasicLit)
				if !ok || bl.Kind != gotoken.STRING {
					continue
				}
				routes[strings.Trim(bl.Value, `"`)] = name
			}
		}
	}
	if len(routes) == 0 {
		t.Fatal("Run's switch has no cases")
	}

	skip := map[string]bool{"man": true, "llms": true, "html": true, "layout": true}
	found := 0
	for label, handler := range routes {
		verb := verbOf(label)
		if skip[verb] {
			continue // man, llms and html keep their own flag set
		}
		fn, ok := handlers[handler]
		if !ok {
			t.Errorf("verb %q routes to %s, which is not a run function", label, handler)
			continue
		}
		if verb == "msg" || verb == "secret" || verb == "plugin" || verb == "ask" || verb == "form" || verb == "dev" || verb == "plan" || verb == "mcp" {
			// The grouped verb dispatches on args[0], so each subverb is
			// checked against its own row, and the handler itself against the
			// union. The plan handler hands argv to internal/dungeon, which
			// parses the flags, so its body reads no cmdFlags field at all.
			reads := map[string]bool{}
			walk(fn.Body, reads, map[string]bool{handler: true, "runBox": true, "runSecret": true, "runPlugin": true, "runAsk": true, "runForm": true, "devVerb": true, "mcpVerb": true})
			for name := range reads {
				if !declaredOf(verb)[name] {
					t.Errorf("dm %s reads %q, which no %s row declares", verb, name, verb)
				}
			}
			switch verb {
			case "msg":
				found += dispatch(readers["runBox"], "msg ")
			case "secret":
				found += dispatch(readers["runSecret"], "secret ")
			case "ask":
				found += dispatch(readers["runAsk"], "ask ")
			case "form":
				found += dispatch(readers["runForm"], "form ")
			case "dev":
				found += dispatch(readers["devVerb"], "dev ")
			case "plan":
				// internal/dungeon routes the verbs, so the cli carries
				// no switch here to check against the rows.
				found++
			case "mcp":
				found += dispatch(readers["mcpVerb"], "mcp ")
			default:
				found += dispatch(readers["runPlugin"], "plugin ")
			}
			continue
		}
		declared := declaredOf(verb)
		if len(declared) == 0 {
			t.Errorf("verb %q maps to no table row", label)
			continue
		}
		found++
		reads := map[string]bool{}
		walk(fn.Body, reads, map[string]bool{handler: true})
		for name := range reads {
			if !declared[name] {
				t.Errorf("dm %s reads %q, which its table row does not declare", verb, name)
			}
		}
	}
	if bare == nil {
		t.Fatal("Run has no default clause for the bare-word attach fallback")
	}
	// The bare fallback parses as attach.
	found++
	reads := map[string]bool{}
	walk(bare.Body, reads, map[string]bool{bare.Name.Name: true})
	for name := range reads {
		if !declaredOf("attach")[name] {
			t.Errorf("the bare fallback reads %q, which an attach row does not declare", name)
		}
	}
	if found == 0 {
		t.Fatal("no verbs walked")
	}
}

// fmtIdent reports whether expr is the identifier name.
func fmtIdent(expr ast.Expr, name string) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == name
}

// TestMsgWithNoSubcommandPrintsTheList proves dm msg prints the subcommand
// list instead of a flag dump or an error.
func TestMsgWithNoSubcommandPrintsTheList(t *testing.T) {
	t.Parallel()
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"msg"}); err != nil {
			t.Fatalf("dm msg: %v", err)
		}
	})
	for _, want := range []string{"dm msg post", "dm msg list", "dm msg wait", "dm msg schema"} {
		if !strings.Contains(out, want) {
			t.Errorf("dm msg does not name %q", want)
		}
	}
}

// usageOf renders one verb's usage printer into a buffer.
func usageOf(t *testing.T, c *cmdFlags) string {
	t.Helper()
	var b bytes.Buffer
	c.fs.SetOutput(&b)
	c.fs.Usage()
	return b.String()
}

// TestVerbUsagePrintsOnlyItsOwnFlags proves the usage printer shows the
// verb's summary and its flags alone.
func TestVerbUsagePrintsOnlyItsOwnFlags(t *testing.T) {
	t.Parallel()
	c := parseVerb(t, "split")
	text := usageOf(t, c)
	for _, want := range []string{"split a pane: left right up down", "--dir D", "--json", "dm split -h"} {
		if !strings.Contains(text, want) {
			t.Errorf("split usage does not carry %q", want)
		}
	}
	for _, no := range []string{"--state", "--dry-run", "--scrollback"} {
		if strings.Contains(text, no) {
			t.Errorf("split usage carries %q", no)
		}
	}
}

// TestMsgUsageFollowsTheSubverb proves dm msg wait -h prints wait's help,
// and a msg with no subverb prints the subcommand list.
func TestMsgUsageFollowsTheSubverb(t *testing.T) {
	t.Parallel()
	c := parseVerb(t, "msg wait")
	text := usageOf(t, c)
	for _, want := range []string{"block until an entry matches", "--timeout D", "--json"} {
		if !strings.Contains(text, want) {
			t.Errorf("msg wait usage does not carry %q", want)
		}
	}
	for _, no := range []string{"--dry-run", "dm msg list"} {
		if strings.Contains(text, no) {
			t.Errorf("msg wait usage carries %q", no)
		}
	}
	c = parseVerb(t, "msg")
	text = usageOf(t, c)
	for _, want := range []string{"dm msg post", "dm msg schema", "dm msg <verb> -h"} {
		if !strings.Contains(text, want) {
			t.Errorf("msg usage does not carry %q", want)
		}
	}
	for _, want := range []string{"dm msg show", "dm msg sub", "dm msg clear", "dm msg watchers"} {
		if !strings.Contains(text, want) {
			t.Errorf("msg usage does not name %q", want)
		}
	}
}

// TestBareFlagUsageCarriesTheGroupedSurface proves the bare-word fallback
// raises the grouped top-level usage, since a bad flag there is not one
// verb's mistake.
func TestBareFlagUsageCarriesTheGroupedSurface(t *testing.T) {
	t.Parallel()
	c := newFlagsAt(t.TempDir(), "attach")
	c.usage = clidoc.UsageText
	if err := c.parse(nil); err != nil {
		t.Fatalf("parse = %v", err)
	}
	text := usageOf(t, c)
	for _, want := range []string{"Sessions", "Panes", "Windows and workspaces", "Observe", "Message box", "Docs"} {
		if !strings.Contains(text, want) {
			t.Errorf("top-level usage does not carry the %q section", want)
		}
	}
}

// verbRowExists reports whether the clidoc table carries a row for label. A row
// that declares no flags is still a row: its verb reads none.
func verbRowExists(label string) bool {
	for _, v := range clidoc.Verbs() {
		if v == label {
			return true
		}
	}
	return false
}
