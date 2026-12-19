package sin

// /reload walks the skill directories again mid session. A skill installed
// after the session opened is advertised on the next call and loadable by the
// skill tool, and one that left is gone from both doors. The prompt keeps the
// paragraph a resume folded in, so a reload cannot quietly drop it.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// reloadAgent is a loop whose prompts came from a discovery root the test owns:
// a fresh workspace, a fresh home, and a log in its own directory.
func reloadAgent(t *testing.T, root, home string) *Agent {
	t.Helper()
	log, err := OpenSession(t.TempDir(), "reload")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	prompts := LoadPrompts(PromptPaths{Root: root, Home: home, Agents: home})
	cfg := Config{Workspace: root}
	return NewAgent(cfg, log, Options{Prompts: &prompts, Env: func(string) string { return "" }, MCP: testMCP()})
}

// TestReloadSkillsAdvertisesASkillAddedMidSession is the point of the command:
// a SKILL.md dropped into the workspace's skills directory while the session
// runs is in the system message and in the skill tool after one reload.
func TestReloadSkillsAdvertisesASkillAddedMidSession(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	a := reloadAgent(t, root, home)

	before := a.Prompts().System
	if strings.Contains(before, "midway") {
		t.Fatalf("the skill was advertised before it existed:\n%s", before)
	}
	if got := a.SkillsTool("midway"); !strings.HasPrefix(got, "error:") {
		t.Fatalf("the skill tool answered for a skill that did not exist: %q", got)
	}

	writeSkill(t, filepath.Join(root, ".agents", "skills"), "midway", "---\nname: midway\ndescription: added while the session ran\n---", "# midway")

	changed := a.ReloadSkills()
	if want := []string{"midway"}; !equalStrings(changed.Added, want) {
		t.Fatalf("added = %v, want %v", changed.Added, want)
	}
	if len(changed.Removed) != 0 {
		t.Fatalf("removed = %v, want none", changed.Removed)
	}
	if !strings.Contains(a.Prompts().System, "`midway`: added while the session ran") {
		t.Fatalf("the reloaded prompt does not advertise the skill:\n%s", a.Prompts().System)
	}
	if got := a.SkillsTool("midway"); !strings.Contains(got, "# midway") {
		t.Fatalf("the skill tool did not serve the new skill: %q", got)
	}

	// A second reload finds the same set and reports nothing changed.
	again := a.ReloadSkills()
	if len(again.Added) != 0 || len(again.Removed) != 0 {
		t.Fatalf("a second reload reported %+v, want no change", again)
	}
}

// TestReloadSkillsDropsASkillThatLeft is the other side: a skill removed from
// the tree while the session runs leaves the advertisement and the tool.
func TestReloadSkillsDropsASkillThatLeft(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	dir := writeSkill(t, filepath.Join(root, ".agents", "skills"), "temporary", "---\nname: temporary\ndescription: here for now\n---", "# temporary")
	a := reloadAgent(t, root, home)
	if !strings.Contains(a.Prompts().System, "`temporary`") {
		t.Fatalf("the fixture skill is not advertised:\n%s", a.Prompts().System)
	}

	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}

	changed := a.ReloadSkills()
	if want := []string{"temporary"}; !equalStrings(changed.Removed, want) {
		t.Fatalf("removed = %v, want %v", changed.Removed, want)
	}
	if strings.Contains(a.Prompts().System, "temporary") {
		t.Fatalf("a removed skill is still advertised:\n%s", a.Prompts().System)
	}
	if got := a.SkillsTool("temporary"); !strings.HasPrefix(got, "error:") {
		t.Fatalf("the skill tool still served a removed skill: %q", got)
	}
}

// TestReloadSkillsKeepsTheResumeParagraph pins the rebuild: the paragraph a
// resume folded into the prompt survives a skill reload, and the skill section
// still sits before it.
func TestReloadSkillsKeepsTheResumeParagraph(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	a := reloadAgent(t, root, home)
	a.prompts.extra = "## Since you last ran\n\nThe tree moved."
	a.prompts = a.prompts.build()

	writeSkill(t, filepath.Join(root, ".agents", "skills"), "late", "---\nname: late\ndescription: arrives late\n---", "# late")
	a.ReloadSkills()

	system := a.Prompts().System
	for _, want := range []string{"`late`: arrives late", "## Since you last ran", "The tree moved."} {
		if !strings.Contains(system, want) {
			t.Fatalf("the reloaded prompt lacks %q:\n%s", want, system)
		}
	}
	if i, j := strings.Index(system, "## Skills"), strings.Index(system, "## Since you last ran"); i > j {
		t.Fatalf("the skills came after the resume paragraph:\n%s", system)
	}
}

// SkillsTool is the model's skill door, asked directly: a reload is proved on
// the door the model actually uses, not on the map behind it.
func (a *Agent) SkillsTool(name string) string {
	return a.tools.run(context.Background(), "skill", `{"name":"`+name+`"}`)
}
