package plan

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// A worktree can move after it is cut. The convention in worktreePath is where
// dungeon creates a lane; it is not proof of where the lane is now. Ask
// worktrunk, then git, for the path that has the branch checked out.

type wtList struct {
	Items []struct {
		Branch   string `json:"branch"`
		Worktree *struct {
			Path string `json:"path"`
		} `json:"worktree"`
	} `json:"items"`
}

// resolveWorktreePath returns the path that has branch checked out. It reports
// false when no worktree has the branch, so a caller can fall back to the
// creation convention.
func resolveWorktreePath(repo, branch string) (string, bool) {
	if path, found, ok := wtWorktreePath(repo, branch); ok {
		return path, found
	}
	return gitWorktreePath(repo, branch)
}

// wtWorktreePath asks worktrunk when it is installed. ok is false when
// worktrunk could not answer, so the caller can ask git instead.
func wtWorktreePath(repo, branch string) (path string, found bool, ok bool) {
	if _, err := exec.LookPath("wt"); err != nil {
		return "", false, false
	}
	out, err := exec.Command("wt", "-C", repo, "list", "--format", "json").Output()
	if err != nil {
		return "", false, false
	}
	var list wtList
	if err := json.Unmarshal(out, &list); err != nil {
		return "", false, false
	}
	for _, item := range list.Items {
		if item.Branch == branch && item.Worktree != nil && item.Worktree.Path != "" {
			return item.Worktree.Path, true, true
		}
	}
	return "", false, true
}

// gitWorktreePath is the fallback, and the only source when wt is missing.
func gitWorktreePath(repo, branch string) (string, bool) {
	out, err := exec.Command("git", "-C", repo, "worktree", "list", "--porcelain").Output()
	if err != nil {
		return "", false
	}
	var path string
	for _, line := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			path = strings.TrimPrefix(line, "worktree ")
		case line == "branch refs/heads/"+branch:
			if path != "" {
				return path, true
			}
		case line == "":
			path = ""
		}
	}
	return "", false
}

func BranchExists(repo, branch string) bool {
	_, err := GitRun(repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

// cutWorktree cuts a worktree at path. Worktrunk does the work when it is
// installed, so its hooks and ignored-file copies run. The path override pins
// the lane where worktreePath put it. Plain git is the fallback, and only when
// wt is missing.
func cutWorktree(repo, base, branch, path string, create bool) error {
	if _, err := exec.LookPath("wt"); err == nil {
		args := []string{
			"--config-set", fmt.Sprintf("worktree-path=%q", path),
			"-C", repo, "-y", "switch", "--no-cd", "--format", "json",
		}
		if create {
			args = append(args, "--create", "--base", base)
		}
		args = append(args, branch)
		var stderr strings.Builder
		cmd := exec.Command("wt", args...)
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("wt switch %s: %s", branch, strings.TrimSpace(stderr.String()))
		}
	} else {
		args := []string{"-C", repo, "worktree", "add"}
		if create {
			args = append(args, "-b", branch, path, base)
		} else {
			args = append(args, path, branch)
		}
		var stderr strings.Builder
		cmd := exec.Command("git", args...)
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("git worktree add %s: %s", path, strings.TrimSpace(stderr.String()))
		}
	}
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("worktree %s was not created: %w", path, err)
	}
	return nil
}

// worktreeBranch reports the branch a worktree has checked out, or "" when it
// is detached or the path is not a worktree. A worktree on disk answers for
// itself: the ref it holds is the one its work is on.
func worktreeBranch(path string) string {
	branch, err := GitRun(path, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil || branch == "" || branch == "HEAD" {
		return ""
	}
	return branch
}

// EnsureWorktree cuts or attaches a lane's worktree and reports what it found.
func EnsureWorktree(repo, base, encounter, minion, path string) (LaneCut, error) {
	branch := FindLaneBranch(repo, encounter, minion)
	lane := LaneCut{Path: path, Branch: branch}
	if _, err := os.Stat(path); err == nil {
		// The worktree is already there. Both shapes can exist as refs at once,
		// so the branch the worktree holds wins over what the repo would
		// resolve: recording the other ref would report a lane that is not this
		// worktree, and its work would never merge.
		if held := worktreeBranch(path); held != "" && BranchExists(repo, held) {
			lane.Branch = held
		}
		if err := fillLaneFacts(repo, base, &lane); err != nil {
			return lane, err
		}
		return lane, nil
	}
	create := true
	if BranchExists(repo, branch) {
		lane.Ahead = commitsAhead(repo, base, branch)
		if lane.Ahead == 0 {
			// No unique commits: the branch holds no work that base lacks, so
			// replace it and start from base. The dead branch is gone, so the
			// fresh cut takes the current shape.
			if _, err := GitRun(repo, "branch", "-D", branch); err != nil {
				return lane, err
			}
			lane.Recreated = true
			branch = LaneBranch(encounter, minion)
			lane.Branch = branch
		} else {
			lane.Resumed = true
			create = false
		}
	}
	if err := cutWorktree(repo, base, branch, path, create); err != nil {
		return lane, err
	}
	if err := fillLaneFacts(repo, base, &lane); err != nil {
		return lane, err
	}
	return lane, nil
}

func commitsAhead(repo, base, branch string) int {
	out, err := GitRun(repo, "rev-list", "--count", base+"..refs/heads/"+branch)
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0
	}
	return n
}

func fillLaneFacts(repo, base string, lane *LaneCut) error {
	// lane.Branch is the branch the lane recorded, resolved by the caller: a
	// lane cut before the ai/ prefix holds the legacy shape, so recomputing it
	// here would read a branch that does not exist.
	head, err := GitRun(repo, "rev-parse", "--short", "refs/heads/"+lane.Branch)
	if err != nil {
		return err
	}
	lane.Head = head
	subject, err := GitRun(repo, "log", "-1", "--format=%s", "refs/heads/"+lane.Branch)
	if err != nil {
		return err
	}
	lane.Subject = subject
	lane.Ahead = commitsAhead(repo, base, lane.Branch)
	if files, err := ChangedFiles(lane.Path); err == nil {
		lane.Dirty = len(files)
	}
	return nil
}
