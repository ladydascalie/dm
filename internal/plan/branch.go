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

// FindLaneBranch returns the branch ref that exists for a lane: the ai/ form
// when it is there, else the legacy form when that one is there, else the ai/
// form, which is what a fresh cut will create.
func FindLaneBranch(repo, encounter, minion string) string {
	branch := LaneBranch(encounter, minion)
	if BranchExists(repo, branch) {
		return branch
	}
	legacy := LegacyLaneBranch(encounter, minion)
	if BranchExists(repo, legacy) {
		return legacy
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
