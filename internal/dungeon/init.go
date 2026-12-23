package dungeon

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// init writes the smallest plan that validates and explains itself. A plan is
// the one thing the tool cannot derive: it has to come from a person who knows
// what the work is.

const initGitignore = `state.json
sessions/
briefs/
reports/
export.html
*.tmp
`

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func slug(s string) string {
	s = strings.ToLower(s)
	s = slugRe.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}

func gitOutput(dir string, args ...string) string {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func initPlan(planPath, encounter, base string, force bool) error {
	if existing := existingPlan(planPath); existing != "" && !force {
		return fmt.Errorf("%s already exists. Edit it, or pass --force to replace it", existing)
	}
	dir := filepath.Dir(planPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	repo := gitOutput(filepath.Dir(dir), "rev-parse", "--show-toplevel")
	if repo == "" {
		repo = filepath.Dir(dir)
	}
	if base == "" {
		base = gitOutput(repo, "symbolic-ref", "--short", "HEAD")
	}
	if base == "" {
		base = "main"
	}
	// An encounter names ai/<encounter>/<minion> and
	// ai/<encounter>/integration, so it is always slugged, never kept as
	// typed.
	encounter = slug(encounter)
	if encounter == "" {
		encounter = slug(filepath.Base(repo))
	}
	if encounter == "" {
		encounter = "encounter"
	}

	plan := fmt.Sprintf(`version 1

// dungeon plan. Edit this, then:
//   dm plan check          // validates
//   dm plan up             // spawns the lanes and dispatches
//   dm plan view           // the live graph
encounter %s
repo %s
base %s
// project: the dm rail group the encounter workspace joins. Defaults to the
// repo folder name.
concurrency 1

// A writer owns a worktree, may edit files, and must declare the paths it owns.
minion "w1" {
    role "worker"
    worktree "w1"
}
// A reviewer reads and returns a verdict. It owns no paths and gets no worktree.
// minion "r1" {
//     role "reviewer"
//     of "w1"
// }

// One unit is one reviewable change: one concern, one minion, one acceptance
// command. Uncomment the block below.
// unit "first-change" {
//     minion "w1"
//     paths "src/**"
//     goal "What changes, in one sentence."
//     accept "make test"
// }
`, kdlQuote(encounter), kdlQuote(repo), kdlQuote(base))

	if err := os.WriteFile(planPath, []byte(plan), 0o644); err != nil {
		return err
	}
	if force {
		// Replace a plan in another format too. Two plans in one directory is
		// refused by every read, so --force that left the old YAML would leave
		// a directory no command can read.
		if err := removePlanSiblings(planPath); err != nil {
			return err
		}
	}
	ignore := filepath.Join(dir, ".gitignore")
	if _, err := os.Stat(ignore); os.IsNotExist(err) {
		if err := os.WriteFile(ignore, []byte(initGitignore), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func initCmd(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("init", stderr)
	dir := fs.String("dir", ".", "directory to hold .dungeon")
	planPath := fs.String("plan", "", "path to write (default: <dir>/.dungeon/plan.kdl)")
	encounter := fs.String("encounter", "", "encounter name (default: the repo directory name)")
	base := fs.String("base", "", "branch to cut worktrees from (default: the current branch)")
	force := fs.Bool("force", false, "replace an existing plan")
	rest, err := parseMixed(fs, args)
	if err != nil {
		return 2
	}
	if len(rest) > 0 {
		*dir = rest[0]
	}
	if *planPath == "" {
		*planPath = filepath.Join(*dir, ".dungeon", "plan.kdl")
	}
	if ext := strings.ToLower(filepath.Ext(*planPath)); ext == ".yaml" || ext == ".yml" {
		fmt.Fprintf(stderr, "dungeon: a new plan is KDL, not YAML: write %s.kdl\n",
			strings.TrimSuffix(*planPath, filepath.Ext(*planPath)))
		return 2
	}

	if err := initPlan(*planPath, *encounter, *base, *force); err != nil {
		fmt.Fprintf(stderr, "dungeon: %v\n", err)
		return 2
	}
	fmt.Fprintf(stdout, "wrote %s\n\nnext:\n  edit it\n  dm plan check %s\n  dm plan up %s\n",
		*planPath, *planPath, *planPath)
	return 0
}

// existingPlan is the plan already at the target or beside it under the same
// stem in another format: a new plan must not land next to one, because two
// plans in one directory is an ambiguity every read refuses.
func existingPlan(planPath string) string {
	if _, err := os.Stat(planPath); err == nil {
		return planPath
	}
	for _, other := range planSiblings(planPath) {
		if _, err := os.Stat(other); err == nil {
			return other
		}
	}
	return ""
}

// removePlanSiblings deletes the other format's file at the same stem, so a
// forced init replaces a plan instead of leaving two.
func removePlanSiblings(planPath string) error {
	for _, other := range planSiblings(planPath) {
		if _, err := os.Stat(other); err == nil {
			if err := os.Remove(other); err != nil {
				return err
			}
		}
	}
	return nil
}

// planSiblings is the same plan name in each format the reader takes.
func planSiblings(planPath string) []string {
	stem := strings.TrimSuffix(planPath, filepath.Ext(planPath))
	out := make([]string, 0, 2)
	for _, ext := range []string{".kdl", ".yaml", ".yml"} {
		if path := stem + ext; path != planPath {
			out = append(out, path)
		}
	}
	return out
}

// kdlQuote writes one value as a KDL string. The plan reader takes these five
// escapes; a repo path is the one value init does not control.
func kdlQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		case '\r':
			b.WriteString(`\r`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
