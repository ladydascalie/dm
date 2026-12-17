package sin

import (
	_ "embed"
	"os"
	"path/filepath"
	"strings"
)

// The prompts are markdown files, embedded so the binary carries them and
// editable without a rebuild by pointing PromptPaths.Override or SIN_PROMPT at
// another file. The preamble is the whole personality: it names the primitives,
// it does not implement them. Keep it short, because every token is paid on
// every call.
//
//go:embed prompts/system.md
var systemPromptFile string

//go:embed prompts/fold.md
var foldPromptFile string

// Prompts is what one session runs on: the preamble, every AGENTS.md that
// applies, and the skill advertisements, resolved once into one system message.
type Prompts struct {
	// System is the message the model reads.
	System string
	// Base is the preamble alone, before context and skills.
	Base string
	// Cwd is the directory the harness runs in, so a path the model reads or
	// names resolves against the same tree the tools do.
	Cwd string
	// Source names where Base came from.
	Source string
	// Context is the AGENTS.md files, outermost first.
	Context []ContextFile
	// Skills is what discovery found, hidden ones included.
	Skills []Skill
	// Fold is the summariser's instructions.
	Fold string
	// extra is what a resume folded in after the skills: the "Since you last
	// ran" paragraph. It is kept apart from System so a skill reload can
	// rebuild the message without losing it.
	extra string
	// root, home and hide are where discovery looked and what it left out, kept
	// so a reload walks the same tree the session was built from.
	root string
	home string
	hide []string
}

// build assembles the one system message from its parts: the preamble, the
// working directory, the context files, the skill advertisement and whatever a
// resume folded in. Every writer of a Prompts goes through here, so a reload
// and a load cannot disagree about the order.
func (p Prompts) build() Prompts {
	sections := []string{p.Base}
	if cwd := cwdPrompt(p.Cwd); cwd != "" {
		sections = append(sections, cwd)
	}
	if c := contextPrompt(p.Context); c != "" {
		sections = append(sections, c)
	}
	if s := skillsPrompt(p.Skills); s != "" {
		sections = append(sections, s)
	}
	if p.extra != "" {
		sections = append(sections, p.extra)
	}
	p.System = strings.Join(sections, "\n\n")
	return p
}

// PromptPaths is where a prompt may come from: the workspace is the standing
// override, the environment wins for a one-off.
type PromptPaths struct {
	Root string
	// Home holds the user's skills. Empty means the real home directory.
	Home     string
	Agents   string
	Override string
	// Hide names the skills kept out of the advertisement: a name, or a
	// pattern a shell would match. One stays loadable by name.
	Hide []string
}

// DefaultPromptPaths is where a harness looks when it has no opinion.
func DefaultPromptPaths(cfg Config) PromptPaths {
	return PromptPaths{
		Root:     cfg.Workspace,
		Home:     homeDir(),
		Agents:   filepath.Join(homeDir(), ".agents", "AGENTS.md"),
		Override: filepath.Join(cfg.Dir, promptName),
		Hide:     cfg.SkillsHide,
	}
}

// LoadPrompts builds the one system message: the preamble, then every AGENTS.md,
// then the skill advertisements. Context is loaded, not discovered by the model.
func LoadPrompts(p PromptPaths) Prompts {
	home := p.Home
	if home == "" {
		home = homeDir()
	}

	base := strings.TrimSpace(systemPromptFile)
	source := "prompts/system.md"
	if p.Override != "" {
		if b, err := os.ReadFile(p.Override); err == nil {
			base = strings.TrimSpace(string(b))
			source = p.Override
		}
	}
	if path := os.Getenv("SIN_PROMPT"); path != "" {
		if b, err := os.ReadFile(path); err == nil {
			base = strings.TrimSpace(string(b))
			source = path
		}
	}

	out := Prompts{
		Base:    base,
		Source:  source,
		Cwd:     p.Root,
		Context: discoverContext(p.Root, p.Agents),
		Skills:  hideSkills(discoverSkills(skillDirs(p.Root, home)), p.Hide),
		Fold:    strings.TrimSpace(foldPromptFile),
		root:    p.Root,
		home:    home,
		hide:    p.Hide,
	}
	return out.build()
}

// reloadSkills walks the skill directories again and rebuilds the system
// message around the result. It is the /reload door: a skill installed while
// the session runs is advertised in the next call without a restart, and the
// skills the session has never seen arrive with the ones it has lost removed.
//
// A Prompts built by a test, with no discovery root recorded, keeps its skills
// as they are: there is no tree to walk a second time.
func (p Prompts) reloadSkills() Prompts {
	if p.root == "" && p.home == "" {
		return p
	}
	home := p.home
	if home == "" {
		home = homeDir()
	}
	p.Skills = hideSkills(discoverSkills(skillDirs(p.root, home)), p.hide)
	return p.build()
}

// addedSkills is the skills this set holds and the older one did not.
func addedSkills(now, was []Skill) []string {
	had := make(map[string]bool, len(was))
	for _, s := range was {
		had[s.Name] = true
	}
	var out []string
	for _, s := range now {
		if !had[s.Name] {
			out = append(out, s.Name)
		}
	}
	return out
}

// removedSkills is the skills the older set held and this one does not.
func removedSkills(now, was []Skill) []string {
	has := make(map[string]bool, len(now))
	for _, s := range now {
		has[s.Name] = true
	}
	var out []string
	for _, s := range was {
		if !has[s.Name] {
			out = append(out, s.Name)
		}
	}
	return out
}

// cwdPrompt names the directory the tools resolve against. It is one line and
// it sits right after the preamble, before any path the context files mention.
func cwdPrompt(cwd string) string {
	if cwd == "" {
		return ""
	}
	return "Working directory: " + cwd
}

// Messages puts the system message in front of the log.
func (p Prompts) Messages(log []Message) []Message {
	out := make([]Message, 0, len(log)+1)
	out = append(out, Message{Role: "system", Content: p.System})
	return append(out, log...)
}

// SkillMap is the discovered skills by name, which is how both doors look a
// skill up.
func (p Prompts) SkillMap() map[string]Skill {
	out := make(map[string]Skill, len(p.Skills))
	for _, s := range p.Skills {
		out[s.Name] = s
	}
	return out
}
