package sin

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	provisionkit "dm/internal/provision/kit"
)

// kitPath is where the embedded kit lives in the checkout. An embedded skill
// keeps that path, so a reader can find the same file in the repo.
const kitPath = "internal/provision/kit"

// Skill is a directory with a SKILL.md, per the Agent Skills specification.
// The model sees the name and the description on every call and loads the body
// only when it asks for one: the advertisement is cheap, the instructions are
// not.
type Skill struct {
	Name        string
	Description string
	// Path is the file the body came from, or its checkout path when the skill
	// is embedded.
	Path string
	// Dir is the directory the body's relative paths resolve against.
	Dir string
	// Body is the instructions without the frontmatter, read once at
	// discovery. An embedded skill has no file to read, so both kinds carry
	// their body here and the loader reads nothing.
	Body string
	// Embedded is true for a skill carried inside dm's binary.
	Embedded bool
	// Hidden is disable-model-invocation: the skill is not advertised and the
	// model cannot load it. The operator still can, by name.
	Hidden bool
	// Unlisted is sin's own diet: the skill is not advertised, but the model
	// may still load it by name. It is a lazy load, not a loss, so the config
	// can keep an unused family out of every prompt without making it
	// unreachable.
	Unlisted bool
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

// discoverSkills reads every skill the directories offer, then the kit dm
// carries. The kit is last, so a project or user skill of the same name still
// wins and the operator keeps the override.
func discoverSkills(dirs []string) []Skill {
	byName := map[string]Skill{}
	for _, dir := range dirs {
		for _, path := range findSkillFiles(dir) {
			b, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			addSkill(byName, path, b, false)
		}
	}
	for _, path := range findKitSkillFiles() {
		b, err := provisionkit.FS.ReadFile(path)
		if err != nil {
			continue
		}
		addSkill(byName, filepath.Join(kitPath, path), b, true)
	}

	out := make([]Skill, 0, len(byName))
	for _, s := range byName {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// addSkill parses one SKILL.md and records it when its name is free. byName
// keeps the first claim, so discovery order is override order.
func addSkill(byName map[string]Skill, path string, data []byte, embedded bool) {
	meta, body := parseFrontmatterBytes(data)
	name := strings.TrimSpace(meta["name"])
	desc := strings.TrimSpace(meta["description"])
	if name == "" || desc == "" {
		return
	}
	if _, taken := byName[name]; taken {
		return
	}
	byName[name] = Skill{
		Name:        name,
		Description: desc,
		Path:        path,
		Dir:         filepath.Dir(path),
		Body:        body,
		Embedded:    embedded,
		Hidden:      meta["disable-model-invocation"] == "true",
	}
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

// findKitSkillFiles walks the embedded kit for SKILL.md. The kit is generated
// from skills/, so this reads exactly the files provision would mount.
func findKitSkillFiles() []string {
	var out []string
	_ = fs.WalkDir(provisionkit.FS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if d.Name() == "SKILL.md" {
			out = append(out, path)
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// parseFrontmatter reads a SKILL.md from disk and parses it.
func parseFrontmatter(path string) (map[string]string, string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, ""
	}
	return parseFrontmatterBytes(b)
}

// parseFrontmatterBytes reads the subset of YAML that skills use: plain
// scalars, quoted scalars, and the folded and literal block forms. It returns
// the body with the frontmatter removed. A disk skill and an embedded one take
// this same path.
func parseFrontmatterBytes(data []byte) (map[string]string, string) {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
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

// hideSkills marks a skill unlisted whose name matches one of the patterns. A
// pattern is a shell's: htmx-* covers a family. A pattern that matches nothing
// is not an error, because a skill comes and goes with the checkout it lives
// in, and the config outlives it.
func hideSkills(skills []Skill, patterns []string) []Skill {
	for i, s := range skills {
		for _, pattern := range patterns {
			if ok, _ := path.Match(pattern, s.Name); ok {
				skills[i].Unlisted = true
				break
			}
		}
	}
	return skills
}

// skillsPrompt advertises only the skills the model is told about. A hidden
// skill stays out of the prompt entirely: that is what disable-model-invocation
// means, and the operator calls it by name. An unlisted one is out for cost
// alone, so the model can still open it when the operator names it.
func skillsPrompt(skills []Skill) string {
	var b strings.Builder
	for _, s := range skills {
		if s.Hidden || s.Unlisted {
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
// its directory, so paths relative to the skill resolve. An embedded skill
// names the kit path instead: it has no directory of its own on disk.
func skillBody(s Skill) string {
	if s.Embedded {
		return "Skill `" + s.Name + "` is built in: " + s.Dir + "\n\n" + s.Body
	}
	return "Skill `" + s.Name + "` in " + s.Dir + "\n\n" + s.Body
}

// loadSkill is the model's door: a hidden skill is not its to open, and an
// unlisted one still is, because its absence was sin's choice, not the
// skill's.
func loadSkill(skills map[string]Skill, name string) (string, bool) {
	s, ok := skills[name]
	if !ok || s.Hidden {
		return "", false
	}
	return skillBody(s), true
}
