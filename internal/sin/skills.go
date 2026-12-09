package sin

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Skill is a directory with a SKILL.md, per the Agent Skills specification.
// The model sees the name and the description on every call and loads the body
// only when it asks for one: the advertisement is cheap, the instructions are
// not.
type Skill struct {
	Name        string
	Description string
	Path        string
	Dir         string
	// Hidden is disable-model-invocation: the skill is not advertised and the
	// model cannot load it. The operator still can, by name.
	Hidden bool
}

// skillDirs is the discovery order: project first, then the user's standard
// location, then pi's own directory. A name is claimed by the first skill that
// offers it, so a project can override a user skill.
func skillDirs(root, home string) []string {
	dirs := []string{
		filepath.Join(root, ".agents", "skills"),
		filepath.Join(root, ".pi", "skills"),
	}
	if home != "" {
		dirs = append(dirs,
			filepath.Join(home, ".agents", "skills"),
			filepath.Join(home, ".pi", "agent", "skills"),
		)
	}
	return dirs
}

func discoverSkills(dirs []string) []Skill {
	byName := map[string]Skill{}
	for _, dir := range dirs {
		for _, path := range findSkillFiles(dir) {
			meta, _ := parseFrontmatter(path)
			name := strings.TrimSpace(meta["name"])
			desc := strings.TrimSpace(meta["description"])
			if name == "" || desc == "" {
				continue
			}
			if _, taken := byName[name]; taken {
				continue
			}
			byName[name] = Skill{
				Name:        name,
				Description: desc,
				Path:        path,
				Dir:         filepath.Dir(path),
				Hidden:      meta["disable-model-invocation"] == "true",
			}
		}
	}

	out := make([]Skill, 0, len(byName))
	for _, s := range byName {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// findSkillFiles walks a directory for SKILL.md, at most three levels deep, so a
// collection of skills can live in a group folder.
func findSkillFiles(dir string) []string {
	var out []string
	var walk func(path string, depth int)
	walk = func(path string, depth int) {
		if depth > 3 {
			return
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			return
		}
		for _, e := range entries {
			full := filepath.Join(path, e.Name())
			// Follow links: a skill is often a link to the repo that owns it.
			info, err := os.Stat(full)
			if err != nil {
				continue
			}
			if info.IsDir() {
				walk(full, depth+1)
				continue
			}
			if e.Name() == "SKILL.md" {
				out = append(out, full)
			}
		}
	}
	walk(dir, 0)
	sort.Strings(out)
	return out
}

// parseFrontmatter reads the subset of YAML that skills use: plain scalars,
// quoted scalars, and the folded and literal block forms. It returns the body
// with the frontmatter removed.
func parseFrontmatter(path string) (map[string]string, string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, ""
	}
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return map[string]string{}, text
	}
	rest := text[4:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return map[string]string{}, text
	}
	head := rest[:end]
	body := strings.TrimPrefix(rest[end+4:], "\n")

	meta := map[string]string{}
	lines := strings.Split(head, "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		key, value, ok := strings.Cut(line, ":")
		if !ok || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)

		switch value {
		case "|-", "|", ">-", ">":
			folded := strings.HasPrefix(value, ">")
			var block []string
			for i+1 < len(lines) && (strings.HasPrefix(lines[i+1], " ") || strings.HasPrefix(lines[i+1], "\t")) {
				i++
				block = append(block, strings.TrimSpace(lines[i]))
			}
			if folded {
				meta[key] = strings.Join(block, " ")
			} else {
				meta[key] = strings.Join(block, "\n")
			}
		default:
			meta[key] = strings.Trim(value, `"'`)
		}
	}
	return meta, body
}

// skillsPrompt advertises only the skills the model may invoke. A hidden skill
// stays out of the prompt entirely: that is what disable-model-invocation
// means, and the operator calls it by name.
func skillsPrompt(skills []Skill) string {
	var b strings.Builder
	for _, s := range skills {
		if s.Hidden {
			continue
		}
		b.WriteString("- `" + s.Name + "`: " + s.Description + "\n")
	}
	if b.Len() == 0 {
		return ""
	}
	return "## Skills\n\nLoad a skill with the `skill` tool before following its workflow.\n\n" + strings.TrimSpace(b.String())
}

// skillBody returns a skill's instructions without its frontmatter, headed by
// its directory, so paths relative to the skill resolve.
func skillBody(s Skill) string {
	_, body := parseFrontmatter(s.Path)
	return "Skill `" + s.Name + "` in " + s.Dir + "\n\n" + body
}

// loadSkill is the model's door: a hidden skill is not its to open.
func loadSkill(skills map[string]Skill, name string) (string, bool) {
	s, ok := skills[name]
	if !ok || s.Hidden {
		return "", false
	}
	return skillBody(s), true
}
