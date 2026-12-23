package plan

import (
	"fmt"
	"regexp"
	"strings"
)

// Codes are stable: a plan's problems are addressed by code, not by prose.
type Code string

const (
	EParse            Code = "E_PARSE"
	ENoEncounter      Code = "E_NO_ENCOUNTER"
	EBadEncounter     Code = "E_BAD_ENCOUNTER"
	ENoMinion         Code = "E_NO_MINION"
	EUnknownMinion    Code = "E_UNKNOWN_MINION"
	EUnknownRole      Code = "E_UNKNOWN_ROLE"
	EDuplicateID      Code = "E_DUPLICATE_ID"
	EDuplicatePane    Code = "E_DUPLICATE_PANE"
	EDuplicateAgent   Code = "E_DUPLICATE_AGENT"
	EBadMinionID      Code = "E_BAD_MINION_ID"
	ENoID             Code = "E_NO_ID"
	ENoWorktree       Code = "E_NO_WORKTREE"
	EDMPlaysMinion    Code = "E_DM_PLAYS_MINION"
	ENoPaths          Code = "E_NO_PATHS"
	EMissingDep       Code = "E_MISSING_DEP"
	ECycle            Code = "E_CYCLE"
	EDepPlan          Code = "E_DEP_PLAN"
	EDepUnit          Code = "E_DEP_UNIT"
	EDepSelf          Code = "E_DEP_SELF"
	ESplitInvalid     Code = "E_SPLIT_INVALID"
	ESplitNoMinion    Code = "E_SPLIT_NO_MINION"
	EUnknownSplit     Code = "E_UNKNOWN_SPLIT"
	EUnknownHarness   Code = "E_UNKNOWN_HARNESS"
	EBadTools         Code = "E_BAD_TOOLS"
	EVerdictRole      Code = "E_VERDICT_ROLE"
	EVerdictAccept    Code = "E_VERDICT_ACCEPT"
	EIntegratorAccept Code = "E_INTEGRATOR_ACCEPT"
	ELoopRole         Code = "E_LOOP_ROLE"
	ELoopRounds       Code = "E_LOOP_ROUNDS"
	ELoopPass         Code = "E_LOOP_PASS"
	ELoopPassAccept   Code = "E_LOOP_PASS_ACCEPT"
	ELoopAcceptTree   Code = "E_LOOP_ACCEPT_TREE"
	ELoopFocus        Code = "E_LOOP_FOCUS"
	EOfNotWriter      Code = "E_OF_NOT_WRITER"
	ESharedWorktree   Code = "E_SHARED_WORKTREE"

	// An A_ code is advice. The plan runs, so no loader refuses on one; a
	// command prints it where the operator already reads the round.
	ALoopNoAccept    Code = "A_LOOP_NO_ACCEPT"
	ANeverSettles    Code = "A_NEVER_SETTLES"
	AVerdictNoAccept Code = "A_VERDICT_NO_ACCEPT"
)

type Finding struct {
	Code    Code   `json:"code"`
	Path    string `json:"path,omitempty"`
	Message string `json:"message"`
}

// Advice reports whether a code advises rather than refuses. An A_ code says
// the plan runs but the operator should know something, so a command prints it
// and keeps the plan.
func (f Finding) Advice() bool { return strings.HasPrefix(string(f.Code), "A_") }

// Refuses reports whether any finding refuses the plan. A plan whose findings
// are all advice still runs.
func Refuses(findings []Finding) bool {
	for _, f := range findings {
		if !f.Advice() {
			return true
		}
	}
	return false
}

func (f Finding) String() string {
	if f.Path == "" {
		return fmt.Sprintf("%s %s", f.Code, f.Message)
	}
	return fmt.Sprintf("%s %s: %s", f.Path, f.Code, f.Message)
}

// A minion id becomes an agent name, so it obeys dungeon's own naming rule:
// lowercase, and short enough for every backend to accept.
var minionID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`) // 32 characters: fits every backend

// A tool name is what pi accepts after --tools.
var toolName = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// The directions a pane can be split in.
var splits = map[string]bool{"right": true, "down": true, "left": true, "up": true}

// The harnesses a plan can run in.
var harnesses = map[string]bool{HarnessPi: true, HarnessSin: true}

// An encounter becomes a segment of the lane branch and integration branch
// names, a tab label and a directory name, so it is restricted to what all
// three accept.
var encounterID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

// Validate returns every violation in the plan, in declaration order.
func Validate(p Plan) []Finding {
	f := checkPlanHeader(p)
	mi, mf := indexMinions(p.Minions)
	f = append(f, mf...)
	f = append(f, checkPairs(p.Minions, mi)...)
	ui, uf := indexUnits(p.Units)
	f = append(f, uf...)
	for i, u := range p.Units {
		f = append(f, checkUnit(u, fmt.Sprintf("units[%d]", i), mi, ui)...)
	}
	f = append(f, checkLoops(p.Loops, mi, ui.ids)...)
	f = append(f, duplicatePanes(p.Minions)...)
	f = append(f, duplicateAgentNames(p.Minions)...)
	f = append(f, cycles(p.Units, ui.first)...)
	return append(f, checkSharedWorktrees(p.Units, mi, ui)...)
}

// checkPlanHeader validates the plan-wide fields: the encounter name, the split
// direction and the minion list.
func checkPlanHeader(p Plan) []Finding {
	var f []Finding
	switch {
	case p.Encounter == "":
		f = append(f, Finding{ENoEncounter, "encounter", "name the encounter"})
	case !encounterID.MatchString(p.Encounter):
		f = append(f, Finding{
			EBadEncounter, "encounter",
			fmt.Sprintf("encounter %q must match [a-z0-9][a-z0-9-]{0,40}: it becomes a branch path segment", p.Encounter),
		})
	}
	if p.Split != "" && !splits[p.Split] {
		f = append(f, Finding{
			EUnknownSplit, "split",
			fmt.Sprintf("split %q is not one of right, down, left, up", p.Split),
		})
	}
	if p.Harness != "" && !harnesses[p.Harness] {
		f = append(f, Finding{
			EUnknownHarness, "harness",
			fmt.Sprintf("harness %q is not one of pi, sin", p.Harness),
		})
	}
	if len(p.Minions) == 0 {
		f = append(f, Finding{ENoMinion, "minions", "a plan with no minions dispatches nothing"})
	}
	return f
}

// FindUnit is the unit called id, in declaration order.
func FindUnit(p Plan, id string) (Unit, bool) {
	for _, u := range p.Units {
		if u.ID == id {
			return u, true
		}
	}
	return Unit{}, false
}

// FindMinion is the minion called id, in declaration order.
func FindMinion(p Plan, id string) (Minion, bool) {
	for _, m := range p.Minions {
		if m.ID == id {
			return m, true
		}
	}
	return Minion{}, false
}
