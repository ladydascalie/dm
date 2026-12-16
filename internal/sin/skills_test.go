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
		// The disk read and the bytes parser share one implementation, so
		// both doors are proved on every shape.
		parsers := map[string]func() (map[string]string, string){
			"file":  func() (map[string]string, string) { return parseFrontmatter(path) },
			"bytes": func() (map[string]string, string) { return parseFrontmatterBytes([]byte(full)) },
		}
		for label, parse := range parsers {
			meta, body := parse()
			if got := meta["description"]; got != c.want {
				t.Fatalf("%s/%s: description = %q, want %q", c.name, label, got, c.want)
			}
			if !strings.Contains(body, "# body") || strings.Contains(body, "name:") {
				t.Fatalf("%s/%s: body = %q", c.name, label, body)
			}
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
	// alpha, beta, gamma, hidden, then the three embedded kit skills.
	if len(skills) != 7 {
		t.Fatalf("skills = %d, want alpha, beta, gamma, hidden and the kit: %+v", len(skills), skills)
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

// TestHideListKeepsSkillsOutOfThePrompt proves the config's hide list is sin's
// diet alone: the skill leaves the advertisement, and stays the model's to load
// when the operator names it.
func TestHideListKeepsSkillsOutOfThePrompt(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	userDir := filepath.Join(home, ".agents", "skills")
	writeSkill(t, userDir, "htmx-guidance", "---\nname: htmx-guidance\ndescription: writes html\n---", "# html")
	writeSkill(t, userDir, "mockery", "---\nname: mockery\ndescription: reviews mockups\n---", "# mockups")

	p := LoadPrompts(PromptPaths{Root: root, Home: home, Hide: []string{"htmx-*"}})
	if strings.Contains(p.System, "htmx-guidance") {
		t.Fatalf("a hidden skill was advertised: %q", p.System)
	}
	if !strings.Contains(p.System, "`mockery`") {
		t.Fatalf("an unlisted skill left the prompt: %q", p.System)
	}
	body, ok := loadSkill(p.SkillMap(), "htmx-guidance")
	if !ok || !strings.Contains(body, "# html") {
		t.Fatalf("an unlisted skill is a lazy load, not a loss: %q, %v", body, ok)
	}
}

func TestSkillToolReturnsTheBody(t *testing.T) {
	root := t.TempDir()
	dir := writeSkill(t, root, "beta", "---\nname: beta\ndescription: does beta\n---", "# Beta\n\nRun the thing.")
	body := "# Beta\n\nRun the thing."
	skills := map[string]Skill{"beta": {Name: "beta", Description: "does beta", Path: filepath.Join(dir, "SKILL.md"), Dir: dir, Body: body}}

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

// TestEmbeddedSkillsAreDiscoveredLast proves the kit's three skills are found
// with no directory to hold them, are advertised, and load with their text and
// the kit path. A project skill of the same name still wins.
func TestEmbeddedSkillsAreDiscoveredLast(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	dirs := skillDirs(root, home)

	skills := discoverSkills(dirs)
	if len(skills) != 3 {
		t.Fatalf("skills = %d, want dm-fleet, dungeon and sin-docs: %+v", len(skills), skills)
	}
	byName := map[string]Skill{}
	for _, s := range skills {
		byName[s.Name] = s
	}
	for _, name := range []string{"dm-fleet", "dungeon", "sin-docs"} {
		if s, ok := byName[name]; !ok || !s.Embedded {
			t.Fatalf("%s is not discovered from the kit: %+v", name, byName)
		}
	}
	prompt := skillsPrompt(skills)
	for _, name := range []string{"`dm-fleet`", "`dungeon`", "`sin-docs`"} {
		if !strings.Contains(prompt, name) {
			t.Fatalf("an embedded skill is not advertised: %q", prompt)
		}
	}

	body, ok := loadSkill(byName, "dungeon")
	if !ok {
		t.Fatal("the model could not load the embedded dungeon skill")
	}
	if !strings.Contains(body, "built in: internal/provision/kit/dungeon") {
		t.Fatalf("embedded body names no kit path: %q", body)
	}
	if !strings.Contains(body, "# dungeon: the parent orchestrates") {
		t.Fatalf("embedded body is missing its text: %q", body)
	}
	if strings.Contains(body, "description:") {
		t.Fatalf("embedded body still carries its frontmatter: %q", body)
	}

	// The project's dungeon claims the name first, so the kit copy is not
	// listed beside it and the built-in one never appears.
	project := filepath.Join(root, ".agents", "skills")
	writeSkill(t, project, "dungeon", "---\nname: dungeon\ndescription: project dungeon\n---", "# project dungeon")
	skills = discoverSkills(dirs)
	seen := 0
	for _, s := range skills {
		if s.Name != "dungeon" {
			continue
		}
		seen++
		if s.Embedded || s.Description != "project dungeon" {
			t.Fatalf("the embedded copy won the name: %+v", s)
		}
	}
	if seen != 1 {
		t.Fatalf("dungeon is listed %d times: %+v", seen, skills)
	}
	fleet := false
	for _, s := range skills {
		if s.Name == "dm-fleet" && s.Embedded {
			fleet = true
		}
	}
	if !fleet {
		t.Fatalf("the other kit skill disappeared: %+v", skills)
	}
}
