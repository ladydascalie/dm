package sin

import (
	"strings"
	"testing"
)

// TestSystemPromptNamesTheWorkingDirectory pins the cwd line: a path the model
// names resolves against the tree the tools read, so the message says which
// tree that is, right after the preamble and before any project rules.
func TestSystemPromptNamesTheWorkingDirectory(t *testing.T) {
	t.Setenv("SIN_PROMPT", "")
	root := t.TempDir()
	prompts := LoadPrompts(PromptPaths{Root: root, Home: t.TempDir()})

	if prompts.Cwd != root {
		t.Fatalf("Cwd = %q, want the workspace %q", prompts.Cwd, root)
	}
	want := "Working directory: " + root
	if !strings.Contains(prompts.System, want) {
		t.Fatalf("the system message lacks %q:\n%s", want, prompts.System)
	}
	// The preamble is the first section, so the directory lands after it and
	// before the project rules that reference paths.
	if i, j := strings.Index(prompts.System, want), strings.Index(prompts.System, "## Project instructions"); j >= 0 && i > j {
		t.Fatalf("the directory came after the project instructions:\n%s", prompts.System)
	}

	var b strings.Builder
	ReportPrompt(&b, prompts)
	if !strings.Contains(b.String(), "cwd       "+root) {
		t.Fatalf("the report does not name the directory:\n%s", b.String())
	}
}

// TestSystemPromptOmitsAnEmptyDirectory pins the other side: a caller with no
// root gets no line, rather than a line naming nowhere.
func TestSystemPromptOmitsAnEmptyDirectory(t *testing.T) {
	t.Setenv("SIN_PROMPT", "")
	prompts := LoadPrompts(PromptPaths{Home: t.TempDir()})
	if prompts.Cwd != "" {
		t.Fatalf("Cwd = %q, want none", prompts.Cwd)
	}
	if strings.Contains(prompts.System, "Working directory") {
		t.Fatalf("the system message names a directory:\n%s", prompts.System)
	}
}
