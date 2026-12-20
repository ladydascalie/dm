package sin

// A resumed session knows what changed while it was away. The log carries one
// `session` note from the run that opened it: the tree it stood on and the tools
// it was offered. A later open compares that note with the tree it finds now,
// folds the differences into the system prompt, and hands back one line for the
// operator.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// Git runs one git command in dir and returns its trimmed output. A test
// injects its own, so a resume is proved without a repository.
type Git func(dir string, args ...string) (string, error)

// GitCommand runs the git on PATH. A machine with no repository or no git is
// not a failure to report: it is a tree nobody can compare.
func GitCommand(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.String()), nil
}

// sessionPoint is the one `session` note a log carries: the tree it was opened
// on, and the declared tools it was offered.
type sessionPoint struct {
	Root   string   `json:"root"`
	Branch string   `json:"branch"`
	Head   string   `json:"head"`
	Tools  []string `json:"tools"`
}

// Resume is what changed between the run that opened the log and this one. The
// zero value means nothing did.
type Resume struct {
	Old       sessionPoint
	New       sessionPoint
	Worktrees []string
}

// Empty reports whether nothing changed: same tree, same branch, same tools.
func (r Resume) Empty() bool {
	return r.Old.Root == r.New.Root && r.Old.Branch == r.New.Branch &&
		r.Old.Head == r.New.Head && slices.Equal(r.Old.Tools, r.New.Tools)
}

// Added is the declared tools this run offers and the old run did not.
func (r Resume) Added() []string { return notIn(r.New.Tools, r.Old.Tools) }

// Removed is the declared tools the old run offered and this one does not.
func (r Resume) Removed() []string { return notIn(r.Old.Tools, r.New.Tools) }

func notIn(have, want []string) []string {
	var out []string
	for _, name := range have {
		if !slices.Contains(want, name) {
			out = append(out, name)
		}
	}
	return out
}

// short is a commit id as the operator reads it: seven characters, or the whole
// id when it is shorter or empty.
func short(id string) string {
	if len(id) > 7 {
		return id[:7]
	}
	if id == "" {
		return "unknown"
	}
	return id
}

// Paragraph is what the system prompt gains when the tree moved. It names the
// old and new HEAD, every other change, the sibling worktrees, and the rule
// that makes the difference safe to work with.
func (r Resume) Paragraph() string {
	if r.Empty() {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Since you last ran\n\n")
	if r.Old.Head != r.New.Head {
		fmt.Fprintf(&b, "The tree moved from %s to %s. A file you read before the move may not say what you remember.\n", short(r.Old.Head), short(r.New.Head))
	}
	if r.Old.Branch != r.New.Branch {
		fmt.Fprintf(&b, "The branch changed from %s to %s.\n", r.Old.Branch, r.New.Branch)
	}
	if r.Old.Root != r.New.Root {
		fmt.Fprintf(&b, "The worktree changed from %s to %s. Paths you used before point at the old tree.\n", r.Old.Root, r.New.Root)
	}
	if added := r.Added(); len(added) > 0 {
		fmt.Fprintf(&b, "Tools joined: %s.\n", strings.Join(added, ", "))
	}
	if removed := r.Removed(); len(removed) > 0 {
		fmt.Fprintf(&b, "Tools left: %s.\n", strings.Join(removed, ", "))
	}
	if len(r.Worktrees) > 0 {
		fmt.Fprintf(&b, "This repository has %s: %s.\n", plural(len(r.Worktrees), "worktree"), strings.Join(r.Worktrees, ", "))
	}
	b.WriteString("Re-read a file before you edit it: the tree moved while you were away.\n")
	return b.String()
}

// Line is the one startup line the operator sees on stderr.
func (r Resume) Line() string {
	if r.Empty() {
		return ""
	}
	var parts []string
	if r.Old.Head != r.New.Head {
		parts = append(parts, fmt.Sprintf("HEAD %s -> %s", short(r.Old.Head), short(r.New.Head)))
	}
	if r.Old.Branch != r.New.Branch {
		parts = append(parts, fmt.Sprintf("branch %s -> %s", r.Old.Branch, r.New.Branch))
	}
	if r.Old.Root != r.New.Root {
		parts = append(parts, fmt.Sprintf("worktree %s -> %s", r.Old.Root, r.New.Root))
	}
	if added := r.Added(); len(added) > 0 {
		parts = append(parts, "tools +"+strings.Join(added, ",+"))
	}
	if removed := r.Removed(); len(removed) > 0 {
		parts = append(parts, "tools -"+strings.Join(removed, ",-"))
	}
	if len(r.Worktrees) > 1 {
		parts = append(parts, plural(len(r.Worktrees), "worktree"))
	}
	return "resumed: " + strings.Join(parts, ", ")
}

// BeginResume compares the log's session note with the tree now. It writes the
// note on every compare, so the next open compares against the run that just
// opened it, never against the first run the log ever had. A log with no note
// reports nothing: there is no earlier run to compare. The later opens fold the
// differences into the system prompt.
func (a *Agent) BeginResume(workspace string) (Resume, error) {
	git := a.git
	if git == nil {
		git = GitCommand
	}
	now, trees, err := readPoint(git, workspace, a.Surface())
	if err != nil {
		// A tree nobody can read is not a fault of the session, but it is not
		// nothing either: the workspace still has a path, and a log opened in
		// another directory must not continue unnamed. The point carries the
		// path alone; branch and head stay empty.
		root, absErr := filepath.Abs(workspace)
		if absErr != nil {
			return Resume{}, nil
		}
		now = sessionPoint{Root: root, Tools: a.Surface()}
		trees = nil
	}
	old, ok := a.sessionPoint()
	// The note follows the run that just opened the log, so the boundary reads
	// "since you last ran", not "since the log began".
	if err := a.log.Note("session", encodePoint(now)); err != nil {
		return Resume{}, err
	}
	if !ok {
		return Resume{}, nil
	}
	r := Resume{Old: old, New: now, Worktrees: trees}
	// Once per log: a second check would fold the same paragraph in again.
	if !r.Empty() && !a.resumed {
		a.resumed = true
		a.prompts.extra = r.Paragraph()
		a.prompts = a.prompts.build()
	}
	return r, nil
}

// sessionPoint reads the note this log carries, and reports whether it had one.
func (a *Agent) sessionPoint() (sessionPoint, bool) {
	note := a.log.LastNote("session")
	if note == "" {
		return sessionPoint{}, false
	}
	var p sessionPoint
	if err := json.Unmarshal([]byte(note), &p); err != nil {
		return sessionPoint{}, false
	}
	return p, true
}

func encodePoint(p sessionPoint) string {
	b, err := json.Marshal(p)
	if err != nil {
		return ""
	}
	return string(b)
}

// readPoint reads the tree the workspace stands on and every worktree the
// repository names. The tool names are sorted by the caller.
func readPoint(git Git, workspace string, tools []string) (sessionPoint, []string, error) {
	root, err := git(workspace, "rev-parse", "--show-toplevel")
	if err != nil {
		return sessionPoint{}, nil, err
	}
	branch, err := git(root, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return sessionPoint{}, nil, err
	}
	head, err := git(root, "rev-parse", "HEAD")
	if err != nil {
		return sessionPoint{}, nil, err
	}
	trees, err := git(root, "worktree", "list", "--porcelain")
	if err != nil {
		// The list is prompt context, not a fact the compare depends on, so a
		// git that cannot list the worktrees still resumes with none named.
		trees = ""
	}
	p := sessionPoint{Root: root, Branch: branch, Head: head, Tools: tools}
	return p, worktreeNames(trees), nil
}

// worktreeNames reads the paths out of `git worktree list --porcelain`, in the
// order git prints them.
func worktreeNames(out string) []string {
	var names []string
	for _, line := range strings.Split(out, "\n") {
		if path, ok := strings.CutPrefix(line, "worktree "); ok {
			names = append(names, strings.TrimSpace(path))
		}
	}
	return names
}
