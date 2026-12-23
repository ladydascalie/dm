package plan

// LaneBranch is the branch a lane is cut on. The ai/ prefix is not cosmetic:
// ~/.gitconfig turns commit signing off on onbranch:ai/**, so a lane on any
// other shape asks 1Password to sign every commit.
func LaneBranch(encounter, minion string) string {
	return "ai/" + encounter + "/" + minion
}

// IntegrationBranch is the branch land merges a plan's lanes onto.
func IntegrationBranch(encounter string) string {
	return "ai/" + encounter + "/integration"
}

// LegacyLaneBranch is the shape a lane cut before the ai/ prefix still holds.
// Kept for the lookup only, so a lane in flight across the change is not
// orphaned.
func LegacyLaneBranch(encounter, minion string) string {
	return encounter + "/" + minion
}

// LegacyIntegrationBranch is the legacy shape of a plan's integration branch.
// Kept for the lookup only, for the same reason as LegacyLaneBranch.
func LegacyIntegrationBranch(encounter string) string {
	return encounter + "/integration"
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

// foreignWorktreeBranch names the branch a worktree holds when that branch is
// neither of this lane's two shapes, and "" when the path holds no worktree or
// holds one of the lane's branches. A branch of any other shape is not this
// lane's, however it got to the path: refusing it is what keeps another
// checkout's work out of a lane.
func foreignWorktreeBranch(encounter, minion, path string) string {
	held := worktreeBranch(path)
	if held == "" || held == LaneBranch(encounter, minion) || held == LegacyLaneBranch(encounter, minion) {
		return ""
	}
	return held
}

// LaneBranchNow is the branch for a lane, and it is one of exactly two refs:
// ai/<encounter>/<minion>, or the legacy <encounter>/<minion>. A branch of any
// other shape is not this lane's, however it got to the worktree path.
//
// When a worktree exists at the path it holds the answer: its checked-out
// branch, if it is one of the two shapes. Otherwise the ref that exists with
// commits ahead of base, preferring the ai/ shape, and the ai/ shape when
// neither exists yet.
func LaneBranchNow(repo, base, encounter, minion, path string) string {
	branch := LaneBranch(encounter, minion)
	legacy := LegacyLaneBranch(encounter, minion)
	if held := worktreeBranch(path); held == branch || held == legacy {
		return held
	}
	// No worktree answers. Work ahead of base is the strongest claim a ref can
	// make, so a ref that holds work wins over an empty one beside it: dropping
	// it as "no unique commits" would orphan that work.
	for _, candidate := range []string{branch, legacy} {
		if BranchExists(repo, candidate) && commitsAhead(repo, base, candidate) > 0 {
			return candidate
		}
	}
	for _, candidate := range []string{branch, legacy} {
		if BranchExists(repo, candidate) {
			return candidate
		}
	}
	return branch
}

// FindIntegrationBranch is the same question for a plan's integration branch.
func FindIntegrationBranch(repo, encounter string) string {
	branch := IntegrationBranch(encounter)
	if BranchExists(repo, branch) {
		return branch
	}
	legacy := LegacyIntegrationBranch(encounter)
	if BranchExists(repo, legacy) {
		return legacy
	}
	return branch
}
