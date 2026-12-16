package clidoc

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The sin page is the operator's page for `dm sin`, and it sits three files away
// from the three things that name its surface: the clidoc flag row, the view's
// command table and the environment reads in internal/sin. Each of those is
// parsed from the code rather than listed here, so a switch, a command or a
// variable that lands undocumented fails this test instead of shipping a page
// that cannot describe it.

// TestSinPage names everything the code holds, in one place, so a reader of the
// failure sees which of the three surfaces moved.
func TestSinPage(t *testing.T) {
	t.Parallel()
	page := readSinPage(t)

	// The switches: the row the command parses is the source of truth, so the
	// page cannot name a flag the verb refuses, and a flag added to the row
	// cannot ship undocumented.
	flags := VerbFlags("sin")
	if len(flags) == 0 {
		t.Fatal("the clidoc table has no sin row")
	}
	for _, f := range flags {
		if !namesFlag(page, f.Name) {
			t.Errorf("docs/guide/sin.md does not name the --%s switch", f.Name)
		}
	}

	// The slash commands: the table owns them, and the picker and the dispatcher
	// both read it, so a command missing here is a command the page never
	// teaches.
	commands, aliases := slashCommands(t, "../sinview/view.go")
	if len(commands) == 0 {
		t.Fatal("no commandTable entry found in ../sinview/view.go")
	}
	for _, c := range commands {
		if !namesSinCommand(page, c) {
			t.Errorf("docs/guide/sin.md does not name the %s command", c)
		}
	}
	for _, a := range aliases {
		if !namesSinCommand(page, a) {
			t.Errorf("docs/guide/sin.md does not name the %s alias", a)
		}
	}

	// The environment: every SIN_ variable internal/sin reads is a door the
	// operator can open, so each one has a row on the page.
	vars := sinEnvNames(t, "../sin")
	if len(vars) == 0 {
		t.Fatal("no SIN_ variable found in ../sin")
	}
	for _, v := range vars {
		if !strings.Contains(page, v) {
			t.Errorf("docs/guide/sin.md does not name %s", v)
		}
	}
}

// sinPagePath is the page under test, relative to this package.
const sinPagePath = "../../docs/guide/sin.md"

// readSinPage reads the page once. A missing page fails every check below with
// the same reason, so it is read here rather than in each of them.
func readSinPage(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(sinPagePath)
	if err != nil {
		t.Fatalf("read docs/guide/sin.md: %v", err)
	}
	return string(b)
}

// namesFlag reports whether the page spells one switch. A one-letter flag is
// written `-s`, because that is what the operator types, and a longer one
// `--once`. The bound on both sides keeps `--stats` from answering for `-s`,
// and `--mcp-call` from answering for `--mcp`.
func namesFlag(page, name string) bool {
	dash := "--"
	if len(name) == 1 {
		dash = "-"
	}
	pattern := `(^|[^-a-zA-Z0-9])` + regexp.QuoteMeta(dash+name) + `([^-a-zA-Z0-9]|$)`
	return regexp.MustCompile(pattern).MatchString(page)
}

// namesSinCommand reports whether the page spells one slash command as code.
// The backtick keeps a path like `<state>/sessions/<workspace>/` from answering
// for the `/sessions` alias, and the trailing boundary keeps `/session` and
// `/sessions` apart, which is the pair the page has to teach.
func namesSinCommand(page, name string) bool {
	pattern := "`" + regexp.QuoteMeta(name) + `([^a-z0-9-]|$)`
	return regexp.MustCompile(pattern).MatchString(page)
}

// slashCommands reads the view's command table and its alias map. The table is
// the one place a command is named, so the page's list cannot rot behind it.
func slashCommands(t *testing.T, path string) (commands, aliases []string) {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	ast.Inspect(file, func(n ast.Node) bool {
		decl, ok := n.(*ast.GenDecl)
		if !ok || decl.Tok != token.VAR {
			return true
		}
		for _, spec := range decl.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok || len(vs.Values) == 0 {
				continue
			}
			for i, name := range vs.Names {
				if i >= len(vs.Values) {
					break
				}
				lit, ok := vs.Values[i].(*ast.CompositeLit)
				if !ok {
					continue
				}
				switch name.Name {
				case "commandTable":
					commands = append(commands, commandNames(lit)...)
				case "commandAliases":
					aliases = append(aliases, commandAliasNames(lit)...)
				}
			}
		}
		return true
	})
	return commands, aliases
}

// commandNames is the Name field of every entry in the command table literal.
func commandNames(lit *ast.CompositeLit) []string {
	var out []string
	for _, el := range lit.Elts {
		entry, ok := el.(*ast.CompositeLit)
		if !ok {
			continue
		}
		for _, kv := range entry.Elts {
			pair, ok := kv.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := pair.Key.(*ast.Ident)
			if !ok || key.Name != "Name" {
				continue
			}
			if v, ok := stringLit(pair.Value); ok {
				out = append(out, v)
			}
		}
	}
	return out
}

// commandAliasNames is every alias key in the alias map literal.
func commandAliasNames(lit *ast.CompositeLit) []string {
	var out []string
	for _, el := range lit.Elts {
		pair, ok := el.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		if v, ok := stringLit(pair.Key); ok {
			out = append(out, v)
		}
	}
	return out
}

// sinEnvNames is every SIN_ variable the package names in a string literal. It
// scans the non-test files only: a variable a test invents is not a door the
// operator has.
func sinEnvNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	pattern := regexp.MustCompile(`SIN_[A-Z0-9_]+`)
	seen := map[string]bool{}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), dir+"/"+name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", dir+"/"+name, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			bl, ok := n.(*ast.BasicLit)
			if !ok || bl.Kind != token.STRING {
				return true
			}
			for _, v := range pattern.FindAllString(bl.Value, -1) {
				if seen[v] {
					continue
				}
				seen[v] = true
				out = append(out, v)
			}
			return true
		})
	}
	return out
}

// stringLit reads one string literal, quoted or backquoted.
func stringLit(e ast.Expr) (string, bool) {
	bl, ok := e.(*ast.BasicLit)
	if !ok || bl.Kind != token.STRING {
		return "", false
	}
	v, err := strconv.Unquote(bl.Value)
	if err != nil {
		return "", false
	}
	return v, true
}
