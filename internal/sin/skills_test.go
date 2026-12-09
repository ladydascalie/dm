package sin

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSkill(t *testing.T, dir, name, front, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "SKILL.md"), []byte(front+"\n"+body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestParseFrontmatterShapes(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name  string
		front string
		want  string
	}{
		{"plain", "---\nname: a\ndescription: does a plain thing\n---", "does a plain thing"},
		{"quoted", `---` + "\nname: a\ndescription: \"does a quoted: thing\"\n---", "does a quoted: thing"},
		{"folded", "---\nname: a\ndescription: >-\n  does a folded\n  thing\n---", "does a folded thing"},
		{"literal", "---\nname: a\ndescription: |\n  two\n  lines\n---", "two\nlines"},
	}
	for _, c := range cases {
		path := filepath.Join(dir, c.name+".md")
		full := c.front + "\n\n# body\n"
		if err := os.WriteFile(path, []byte(full), 0o644); err != nil {
			t.Fatal(err)
		}
		meta, body := parseFrontmatter(path)
		if got := meta["description"]; got != c.want {
			t.Fatalf("%s: description = %q, want %q", c.name, got, c.want)
		}
		if !strings.Contains(body, "# body") || strings.Contains(body, "name:") {
			t.Fatalf("%s: body = %q", c.name, body)
		}
	}
}

func TestDiscoverSkillsFollowsLinksAndTheProject(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	userDir := filepath.Join(home, ".agents", "skills")
	projectDir := filepath.Join(root, ".agents", "skills")

	writeSkill(t, userDir, "alpha", "---\nname: alpha\ndescription: user alpha\n---", "# alpha")
	writeSkill(t, userDir, "hidden", "---\nname: hidden\ndescription: nope\ndisable-model-invocation: true\n---", "body")
	writeSkill(t, projectDir, "alpha", "---\nname: alpha\ndescription: project alpha\n---", "# alpha")
	writeSkill(t, projectDir, "beta", "---\nname: beta\ndescription: >-\n  project\n  beta\n---", "# beta")

	// A skill that is a link to a directory, which is how they are installed.
	real := writeSkill(t, t.TempDir(), "gamma", "---\nname: gamma\ndescription: linked gamma\n---", "# gamma")
	if err := os.Symlink(real, filepath.Join(projectDir, "gamma")); err != nil {
		t.Skipf("symlink: %v", err)
	}

	skills := discoverSkills(skillDirs(root, home))
	byName := map[string]Skill{}
	for _, s := range skills {
		byName[s.Name] = s
	}
	if len(skills) != 4 {
		t.Fatalf("skills = %d, want alpha, beta, gamma, hidden: %+v", len(skills), skills)
	}
	if byName["alpha"].Description != "project alpha" {
		t.Fatalf("project did not win: %q", byName["alpha"].Description)
	}
	if byName["beta"].Description != "project beta" {
		t.Fatalf("folded description = %q", byName["beta"].Description)
	}
	if byName["gamma"].Description != "linked gamma" {
		t.Fatalf("linked skill missing: %+v", byName["gamma"])
	}
	if h, ok := byName["hidden"]; !ok || !h.Hidden {
		t.Fatal("a skill with disable-model-invocation must be kept and marked hidden")
	}

	prompt := skillsPrompt(skills)
	if !strings.Contains(prompt, "`alpha`: project alpha") || !strings.Contains(prompt, "## Skills") {
		t.Fatalf("prompt = %q", prompt)
	}
	if strings.Contains(prompt, "hidden") {
		t.Fatalf("a hidden skill was advertised: %q", prompt)
	}
	if _, ok := loadSkill(byName, "hidden"); ok {
		t.Fatal("the model could load a hidden skill")
	}
	if body := skillBody(byName["hidden"]); !strings.Contains(body, "hidden`") || !strings.Contains(body, "\n\nbody") {
		t.Fatalf("the operator cannot load a hidden skill: %q", body)
	}
}

func TestSkillToolReturnsTheBody(t *testing.T) {
	root := t.TempDir()
	dir := writeSkill(t, root, "beta", "---\nname: beta\ndescription: does beta\n---", "# Beta\n\nRun the thing.")
	skills := map[string]Skill{"beta": {Name: "beta", Description: "does beta", Path: filepath.Join(dir, "SKILL.md"), Dir: dir}}

	r := newRegistry(toolsConfig{root: root, sh: LocalRunner{Root: root}, skills: skills})
	got := r.run(context.Background(), "skill", `{"name":"beta"}`)
	if !strings.Contains(got, "# Beta") || strings.Contains(got, "description:") {
		t.Fatalf("skill body = %q", got)
	}
	if !strings.Contains(got, dir) {
		t.Fatalf("skill reply does not name its directory: %q", got)
	}
	if bad := r.run(context.Background(), "skill", `{"name":"nope"}`); !strings.HasPrefix(bad, "error:") {
		t.Fatalf("unknown skill = %q", bad)
	}
}

func TestDiscoverContextWalksTheRepo(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	deep := filepath.Join(repo, "a", "b")
	for _, d := range []string{filepath.Join(home, ".agents"), deep} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		filepath.Join(home, ".agents", "AGENTS.md"): "# global rules",
		filepath.Join(repo, "AGENTS.md"):            "# repo rules",
		filepath.Join(repo, "a", "AGENTS.md"):       "# a rules",
		filepath.Join(deep, "AGENTS.md"):            "# deep rules",
	}
	for path, body := range files {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	got := discoverContext(deep, filepath.Join(home, ".agents", "AGENTS.md"))
	if len(got) != 4 {
		t.Fatalf("context files = %d, want 4: %+v", len(got), got)
	}
	prompt := contextPrompt(got)
	order := []string{"# global rules", "# repo rules", "# a rules", "# deep rules"}
	at := -1
	for _, want := range order {
		i := strings.Index(prompt, want)
		if i < 0 || i <= at {
			t.Fatalf("%q out of order in:\n%s", want, prompt)
		}
		at = i
	}

	// The same file through two paths is one rule set. The deep file is
	// replaced by a link to the repo one.
	if err := os.Remove(filepath.Join(deep, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(repo, "AGENTS.md"), filepath.Join(repo, "a", "b", "AGENTS.md")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if got := discoverContext(deep, filepath.Join(home, ".agents", "AGENTS.md")); len(got) != 3 {
		t.Fatalf("a symlinked duplicate was loaded twice: %+v", got)
	}
}

func TestDiscoverContextOutsideARepo(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("# root rules"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := discoverContext(root, filepath.Join(home, ".agents", "AGENTS.md"))
	if len(got) != 1 || got[0].Path != filepath.Join(root, "AGENTS.md") {
		t.Fatalf("context = %+v", got)
	}
}
