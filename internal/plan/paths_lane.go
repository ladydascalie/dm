package plan

import (
	"os"
	"path/filepath"
)

// MinionDir is where a minion reads and runs its accept command. A writer
// works in its own worktree. A staff minion paired with a writer reads the
// writer's worktree, so a reviewer sees the branch it reviews. Staff with no
// pair reads the base checkout.
func MinionDir(p Plan, m Minion) string {
	if Writes(m.Role) {
		return LanePath(p, m.ID)
	}
	if m.Of != "" {
		return LanePath(p, m.Of)
	}
	return p.Repo
}

// LanePath is where a lane actually is. The path the encounter would create
// answers when it still holds a worktree. A worktree that moved after it was
// cut is still the lane, so worktrunk or git answers when that path is gone.
// The stat is the common case and costs no subprocess: next asks for this path
// once per unit.
func LanePath(p Plan, minion string) string {
	path := WorktreePath(p.Repo, p.Encounter, minion)
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		if _, err := os.Stat(filepath.Join(path, ".git")); err == nil {
			return path
		}
	}
	branch := LaneBranchNow(p.Repo, p.Base, p.Encounter, minion, path)
	if moved, ok := resolveWorktreePath(p.Repo, branch); ok {
		return moved
	}
	// The other shape is worth one more question: a worktree can still be on
	// the legacy branch while git answers about the ai/ one, and the lane is
	// that worktree either way.
	for _, other := range []string{LaneBranch(p.Encounter, minion), LegacyLaneBranch(p.Encounter, minion)} {
		if other == branch {
			continue
		}
		if moved, ok := resolveWorktreePath(p.Repo, other); ok {
			return moved
		}
	}
	return path
}

// DepLabels is every dep as one token, for a brief line or a status row.
func DepLabels(deps []Dep) []string {
	out := make([]string, len(deps))
	for i, d := range deps {
		out[i] = d.String()
	}
	return out
}

// DepSatisfied answers whether a dep releases its dependants. A provisional
// unit is unproven on purpose: the review after it is the judge.
//
// A loop review that a command rejected releases the next fix, exactly as a
// failed verdict does: the fixer reads what the review found and runs. An
// ordinary rejected unit releases nothing, because its gate failed.
//
// A cross-plan dep needs the other plan to be done with the unit. A unit that
// produced a branch must also be landed: done alone means proven, not merged. A
// staff unit has no branch to merge, so done is the whole proof, which is what
// lets one repo wait on another's review.
func DepSatisfied(planPath string, p Plan, st *State, dep Dep) bool {
	if !dep.Local() {
		otherPath := ResolveDepPlan(planPath, dep)
		other, err := LoadState(StatePath(otherPath))
		if err != nil {
			return false // an unreadable state satisfies nothing and is no error here
		}
		u, ok := other.Units[dep.Unit]
		if !ok || u.Status != "done" {
			return false
		}
		staff, known := depStaff(otherPath, dep.Unit)
		return (known && staff) || u.Landed != nil
	}
	switch st.UnitStatus(dep.Unit) {
	case "done", "failed":
		return true
	case "rejected":
		for _, u := range p.Units {
			if u.ID == dep.Unit {
				return u.Kind == "review"
			}
		}
	case "unproven":
		for _, u := range p.Units {
			if u.ID == dep.Unit {
				return u.Provisional
			}
		}
	}
	return false
}

// depStaff reports whether the named unit of another plan has no branch to
// merge. known is false when the plan or the unit cannot be read, and the dep
// then needs Landed: a claim nothing backs is not a claim.
func depStaff(planPath, unit string) (staff, known bool) {
	p, findings, err := DecodeFile(planPath)
	if err != nil || len(findings) > 0 {
		return false, false
	}
	p, _ = ExpandLoops(p)
	u, ok := FindUnit(p, unit)
	if !ok {
		return false, false
	}
	m, ok := FindMinion(p, u.Minion)
	if !ok {
		return false, false
	}
	return !Writes(m.Role), true
}

// DepReport is one dep's report, named by unit so the lane knows which report
// answers which dependency. A cross-plan dep also says the ref and commit it
// landed on: that report is the contract the lane reads.
type DepReport struct {
	ID   string
	Path string
	Note string
}

func WorktreePath(repo, encounter, minion string) string {
	root := filepath.Base(repo) + ".worktrees"
	return filepath.Join(filepath.Dir(repo), root, encounter+"-"+minion)
}

// EnsureIntegrationWorktree cuts or attaches the integration branch's worktree.
func EnsureIntegrationWorktree(repo, base, path, branch string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	return cutWorktree(repo, base, branch, path, !BranchExists(repo, branch))
}
