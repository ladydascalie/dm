package sin

// The sin-docs skill is a teaching document, so this test is a gate on the two
// ways it rots: a fact that names something sin does not have, and frontmatter
// a harness will not load. Every surface the skill cites is read from the code
// rather than listed here, so a node, an environment door or a slash command
// that moves fails this test instead of shipping a lesson that lies.
//
// It lives in internal/sin because every lane's accept runs this package's
// tests, and a gate nobody runs is not a gate. The view is read as source text,
// so this package keeps no import of internal/sinview.

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

// skillDocsPath is the skill under test, relative to this package.
const skillDocsPath = "../../skills/sin-docs/SKILL.md"

// skillDocsMaxDescription is the Agent Skills limit on a description.
const skillDocsMaxDescription = 1024

func TestSinDocsSkill(t *testing.T) {
	t.Parallel()
	body, front := readSinDocsSkill(t)

	t.Run("frontmatter", func(t *testing.T) {
		checkSinDocsFrontmatter(t, front)
	})
	t.Run("kdl nodes", func(t *testing.T) {
		checkSinDocsNodes(t, body)
	})
	t.Run("environment doors", func(t *testing.T) {
		checkSinDocsEnv(t, body)
	})
	t.Run("slash commands", func(t *testing.T) {
		checkSinDocsCommands(t, body)
	})
	t.Run("first screen", func(t *testing.T) {
		checkSinDocsFirstScreen(t, body)
	})
}

// readSinDocsSkill reads the skill once and splits its frontmatter from its
// body with the same parser a session uses, so the gate and the loader cannot
// disagree about what a SKILL.md is.
func readSinDocsSkill(t *testing.T) (body string, front map[string]string) {
	t.Helper()
	data, err := os.ReadFile(skillDocsPath)
	if err != nil {
		t.Fatalf("read %s: %v", skillDocsPath, err)
	}
	front, body = parseFrontmatterBytes(data)
	if len(front) == 0 {
		t.Fatalf("%s opens with no frontmatter block", skillDocsPath)
	}
	if body == "" {
		t.Fatalf("%s has no body after its frontmatter", skillDocsPath)
	}
	return body, front
}

// checkSinDocsFrontmatter holds the skill to the Agent Skills rules: a name that
// matches its directory, and a description under the limit that says when to
// load it.
func checkSinDocsFrontmatter(t *testing.T, front map[string]string) {
	t.Helper()
	name := strings.TrimSpace(front["name"])
	desc := strings.TrimSpace(front["description"])
	if name != filepath.Base(filepath.Dir(skillDocsPath)) {
		t.Errorf("frontmatter name = %q, want the directory name %q", name, filepath.Base(filepath.Dir(skillDocsPath)))
	}
	if name == "" {
		t.Error("frontmatter name is empty")
	}
	if n := utf8.RuneCountInString(desc); n > skillDocsMaxDescription {
		t.Errorf("description is %d characters, cap %d", n, skillDocsMaxDescription)
	}
	if desc == "" {
		t.Error("description is empty")
	}
	if !strings.Contains(desc, "Use when") {
		t.Errorf("description does not say when to load it: %q", desc)
	}
}

// nodeShape is a kebab-case KDL node name and nothing else: no path, no
// extension, no dot.
var nodeShape = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// checkSinDocsNodes fails when the skill cites a sin.kdl node that
// parseSettings does not accept, and when an accepted node is undocumented.
func checkSinDocsNodes(t *testing.T, body string) {
	t.Helper()
	accepted := acceptedKDLNodes(t, "config.go")
	if len(accepted) == 0 {
		t.Fatal("no sin.kdl node found in config.go; the case list moved")
	}
	cited := citedKDLNodes(body)
	if len(cited) < 7 {
		t.Fatalf("the skill cites %d nodes, too few to prove the scan: %v", len(cited), cited)
	}
	for _, node := range cited {
		// The parser is the authority: a node it passes, or one it refuses with
		// its own sentence, exists. Only "unknown node" is drift.
		if _, err := parseSettings(node + ` "1"` + "\n"); err != nil && strings.Contains(err.Error(), "unknown node") {
			t.Errorf("the skill cites a sin.kdl node %q that parseSettings does not accept: %v", node, err)
		}
	}
	for _, node := range accepted {
		if !contains(cited, node) {
			t.Errorf("parseSettings accepts the node %q and the skill never names it", node)
		}
	}
}

// acceptedKDLNodes reads the node set parseSettings accepts, out of its source.
// The case list is the one place the names live, so it is read there rather
// than retyped here.
func acceptedKDLNodes(t *testing.T, path string) []string {
	t.Helper()
	src := readSource(t, path)
	start := strings.Index(src, "func parseSettings(")
	if start < 0 {
		t.Fatalf("%s has no parseSettings", path)
	}
	rest := src[start:]
	end := strings.Index(rest, "\n}\n")
	if end < 0 {
		t.Fatalf("%s: parseSettings does not end", path)
	}
	re := regexp.MustCompile(`case ((?:"[a-z0-9-]+",? ?)+):`)
	m := re.FindStringSubmatch(rest[:end])
	if m == nil {
		t.Fatalf("%s: parseSettings has no node case list", path)
	}
	var out []string
	for _, q := range regexp.MustCompile(`"([a-z0-9-]+)"`).FindAllStringSubmatch(m[1], -1) {
		out = append(out, q[1])
	}
	return out
}

// nodeLine is a sin.kdl node as a reader writes it: a kebab-case identifier at
// the start of a line of a KDL block, or the first token of a backticked node
// citation. That shape is the whole rule, so a word in prose that happens to
// look like a node is never a citation.
var nodeLine = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// nodeValue is a value a node citation can carry: a quoted string, a bare
// integer, a context floor, or a bare word like off or auto. A backticked span
// whose second token has this shape is a node and its value.
var nodeValue = regexp.MustCompile(`^(".*"|-?[0-9]+[km]?|[a-z0-9]+)$`)

// citedKDLNodes reads every node the skill names, over the whole body, so a
// wrong node in the first screen or in a prose line fails as surely as one in
// the settings table. Three shapes count as a citation:
//
//   - the first word of each line of a ```kdl block, but the lines inside a
//     keys block, which are key names and never nodes,
//   - a node-shaped code span alone in the first cell of a row of a table whose
//     first column is headed node or mistake, which is how the node table and
//     the refusal table name theirs,
//   - a backticked pair of a node-shaped word and a value-shaped second word,
//     which is how the model line and the wrong-value lines are written.
//
// A bare word in prose is not a citation: "model" in a sentence is a noun, and
// the skill writes prose in sentences.
func citedKDLNodes(body string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(token string) {
		token = strings.Trim(strings.TrimSpace(token), "`")
		if !nodeLine.MatchString(token) || seen[token] {
			return
		}
		seen[token] = true
		out = append(out, token)
	}
	inKDL := false
	// blockIndent is the indentation of the line that opened a keys block, or
	// -1 outside one. The block's children are key names, not nodes, so the
	// scan skips to the closing brace at that same indentation.
	blockIndent := -1
	// tableHead is the first cell of the header row of the table being read, so
	// a key table or a command table is never mistaken for a node table.
	tableHead := ""
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "```kdl"):
			inKDL = true
			blockIndent = -1
			continue
		case trimmed == "```":
			inKDL = false
			blockIndent = -1
			continue
		}
		if inKDL {
			indent := len(line) - len(strings.TrimLeft(line, " \t"))
			if blockIndent >= 0 {
				if strings.HasPrefix(trimmed, "}") && indent <= blockIndent {
					blockIndent = -1
				}
				continue
			}
			field := strings.Fields(trimmed)
			if len(field) > 0 {
				add(field[0])
				if field[0] == "keys" && strings.Contains(trimmed, "{") {
					blockIndent = indent
				}
			}
			continue
		}
		if strings.HasPrefix(trimmed, "|") {
			if cell := strings.Split(trimmed, "|"); len(cell) >= 2 && tableHead == "" {
				tableHead = strings.Trim(strings.TrimSpace(cell[1]), "`")
				continue
			}
			// A node table row: the header's first cell is node or mistake, and
			// the row's first cell is one code span holding the node.
			if tableHead == "node" || tableHead == "mistake" {
				cell := strings.Split(trimmed, "|")
				if len(cell) >= 2 {
					if field := strings.Fields(strings.TrimSpace(cell[1])); len(field) == 1 {
						add(field[0])
					}
				}
			}
			continue
		}
		tableHead = ""
	}
	// A backticked pair anywhere in the body: a node and the value written after
	// it. The model line in the first screen and the wrong-value table both take
	// this shape.
	for _, span := range codeSpans(body) {
		field := strings.Fields(span)
		if len(field) == 2 && nodeLine.MatchString(field[0]) && nodeValue.MatchString(field[1]) {
			add(field[0])
		}
	}
	return out
}

// checkSinDocsEnv fails when the skill states a SIN_ variable that is not a
// door, or omits one the code reads.
func checkSinDocsEnv(t *testing.T, body string) {
	t.Helper()
	doors := sinDoors(t)
	if len(doors) == 0 {
		t.Fatal("no SIN_ door found; the tables or the readers moved")
	}
	cited := regexp.MustCompile(`SIN_[A-Z0-9_]+`).FindAllString(body, -1)
	if len(cited) < 10 {
		t.Fatalf("the skill states %d SIN_ names, too few to prove the scan: %v", len(cited), cited)
	}
	stated := map[string]bool{}
	for _, name := range cited {
		stated[name] = true
		if !doors[name] {
			t.Errorf("the skill states %s, which is not a door: no configdoc row and no sin reader", name)
		}
	}
	for name := range doors {
		if !stated[name] {
			t.Errorf("the code reads %s and the skill never states it", name)
		}
	}
}

// sinDoors is every environment door sin has: the rows in configdoc's env table
// plus every SIN_ name a non-test source file of internal/sin or internal/sinview
// reads. The view is read as source text, so this package imports no view.
func sinDoors(t *testing.T) map[string]bool {
	t.Helper()
	doors := map[string]bool{}
	source := readSource(t, "../configdoc/tables.go")
	for _, m := range regexp.MustCompile(`Name: *"(SIN_[A-Z0-9_]+)"`).FindAllStringSubmatch(source, -1) {
		doors[m[1]] = true
	}
	for _, dir := range []string{".", "../sinview"} {
		for _, name := range sinNamesInDir(t, dir) {
			doors[name] = true
		}
	}
	return doors
}

// sinNamesInDir is every SIN_ name the non-test Go files of one directory name
// in a string literal.
func sinNamesInDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	re := regexp.MustCompile(`SIN_[A-Z0-9_]+`)
	var out []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src := readSource(t, filepath.Join(dir, name))
		out = append(out, re.FindAllString(src, -1)...)
	}
	return out
}

// checkSinDocsCommands fails when the skill writes a slash command the frame
// does not answer, or leaves one out.
func checkSinDocsCommands(t *testing.T, body string) {
	t.Helper()
	commands, aliases := viewCommands(t, "../sinview/view.go")
	if len(commands) == 0 {
		t.Fatal("no commandTable entry found in ../sinview/view.go")
	}
	known := map[string]bool{}
	for _, c := range commands {
		known[c] = true
	}
	for _, a := range aliases {
		known[a] = true
	}

	// A command citation is a whole code span that is a slash name: a path like
	// `/home/b/dm` is not one, and the anchor keeps `/session` and `/sessions`
	// apart.
	commandShape := regexp.MustCompile("^/[a-z][a-z0-9-]*$")
	var cited []string
	for _, span := range codeSpans(body) {
		if commandShape.MatchString(span) {
			cited = append(cited, span)
		}
	}
	if len(cited) < 8 {
		t.Fatalf("the skill writes %d slash commands, too few to prove the scan: %v", len(cited), cited)
	}
	stated := map[string]bool{}
	for _, name := range cited {
		stated[name] = true
		if !known[name] {
			t.Errorf("the skill writes %s, which is neither in commandTable nor an alias", name)
		}
	}
	for _, c := range commands {
		if !stated[c] {
			t.Errorf("commandTable holds %s and the skill never writes it", c)
		}
	}
	for _, a := range aliases {
		if !stated[a] {
			t.Errorf("commandAliases holds %s and the skill never writes it", a)
		}
	}
}

// viewCommands reads the view's command table and alias map out of its source.
func viewCommands(t *testing.T, path string) (commands, aliases []string) {
	t.Helper()
	src := readSource(t, path)
	table := blockText(src, "var commandTable = []commandEntry{")
	for _, m := range regexp.MustCompile(`Name: *"(/[a-z0-9-]+)"`).FindAllStringSubmatch(table, -1) {
		commands = append(commands, m[1])
	}
	alias := blockText(src, "var commandAliases = map[string]string{")
	for _, m := range regexp.MustCompile(`"(/[a-z0-9-]+)":`).FindAllStringSubmatch(alias, -1) {
		aliases = append(aliases, m[1])
	}
	return commands, aliases
}

// checkSinDocsFirstScreen holds the operator's test: a reader who asks how to
// change the model finds the file, the exact line and the session door before
// the first screen of the body ends.
func checkSinDocsFirstScreen(t *testing.T, body string) {
	t.Helper()
	lines := strings.Split(body, "\n")
	if len(lines) > 45 {
		lines = lines[:45]
	}
	first := strings.Join(lines, "\n")
	for _, want := range []string{"sin.kdl", `model "`, "/model"} {
		if !strings.Contains(first, want) {
			t.Errorf("the first screen of the body does not carry %q; a model question must answer in one hop", want)
		}
	}
	if !strings.Contains(body, "docs/guide/sin.md") {
		t.Error("the skill never names docs/guide/sin.md, the page that owns the detail")
	}
}

// blockText is the text of a Go block: from its opening line to its closing
// brace at column zero.
func blockText(src, opening string) string {
	start := strings.Index(src, opening)
	if start < 0 {
		return ""
	}
	rest := src[start:]
	if end := strings.Index(rest, "\n}"); end >= 0 {
		return rest[:end]
	}
	return rest
}

// codeSpans is every backtick span in one line or one body of text.
func codeSpans(text string) []string {
	matches := regexp.MustCompile("`([^`\n]+)`").FindAllStringSubmatch(text, -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		out = append(out, m[1])
	}
	return out
}

// readSource reads a file this test reads as text rather than as a package.
func readSource(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

// contains reports whether a list holds one token.
func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// TestCitedKDLNodesSkipsKeyNames proves the one shape a fence may carry that is
// not a node: the children of a keys block are key names. A skill that shows
// the block must not be read as citing a node called work, and a wrong node
// after the block must still fail.
func TestCitedKDLNodesSkipsKeyNames(t *testing.T) {
	body := strings.Join([]string{
		"```kdl",
		"keys {",
		`  work "sk-or-a"`,
		`  personal "!op read op://b/openrouter/key"`,
		"}",
		"model \"someone/else\"",
		"```",
	}, "\n")
	cited := citedKDLNodes(body)
	if contains(cited, "work") || contains(cited, "personal") {
		t.Fatalf("cited = %v, want the key names skipped", cited)
	}
	if !contains(cited, "keys") || !contains(cited, "model") {
		t.Fatalf("cited = %v, want keys and model", cited)
	}

	// The same body with the block closed early: the line after it is a node
	// again, and a wrong one fails the parser.
	after := strings.Join([]string{
		"```kdl",
		"keys {",
		`  work "sk-or-a"`,
		"}",
		"colour \"red\"",
		"```",
	}, "\n")
	if got := citedKDLNodes(after); !contains(got, "colour") {
		t.Fatalf("cited = %v, want colour read as a node after the block", got)
	}
	if _, err := parseSettings("colour \"red\"\n"); err == nil || !strings.Contains(err.Error(), "unknown node") {
		t.Fatalf("err = %v, want the wrong node refused", err)
	}
}
