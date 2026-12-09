package sin

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ContextFile is one AGENTS.md. The harness always loads them: it knows the
// rules of the house or it improvises.
type ContextFile struct {
	Path string
	Body string
}

// discoverContext reads every rule that applies to the working directory:
// the shared global file, then the repository root, then each directory down
// to the workspace. Deeper rules land later in the prompt, so they are the ones
// a nearby path contradicts last.
func discoverContext(root, agents string) []ContextFile {
	var out []ContextFile
	seen := map[string]bool{}

	add := func(path string) {
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return
		}
		// Two paths to one file are one rule set, not two.
		if seen[real] {
			return
		}
		b, err := os.ReadFile(path)
		if err != nil || strings.TrimSpace(string(b)) == "" {
			return
		}
		seen[real] = true
		out = append(out, ContextFile{Path: path, Body: strings.TrimSpace(string(b))})
	}

	add(agents)
	for _, dir := range contextDirs(root) {
		add(filepath.Join(dir, "AGENTS.md"))
	}
	return out
}

// contextDirs lists the directories whose AGENTS.md applies, outermost first:
// the repository root through to the workspace.
func contextDirs(root string) []string {
	top := root
	if r := repoRoot(root); r != "" {
		top = r
	}

	var down []string
	for p := root; ; {
		down = append(down, p)
		parent := filepath.Dir(p)
		if p == top || parent == p {
			break
		}
		p = parent
	}

	out := make([]string, 0, len(down))
	for i := len(down) - 1; i >= 0; i-- {
		out = append(out, down[i])
	}
	return out
}

// repoRoot walks up to the nearest directory holding .git, or empty when there
// is none. A workspace outside a repository uses only its own rules.
func repoRoot(dir string) string {
	for p := dir; ; {
		if _, err := os.Stat(filepath.Join(p, ".git")); err == nil {
			return p
		}
		parent := filepath.Dir(p)
		if parent == p {
			return ""
		}
		p = parent
	}
}

func contextPrompt(files []ContextFile) string {
	if len(files) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Project instructions\n\n")
	for _, f := range files {
		fmt.Fprintf(&b, "<!-- %s -->\n", f.Path)
		b.WriteString(f.Body)
		b.WriteString("\n\n")
	}
	return strings.TrimSpace(b.String())
}
