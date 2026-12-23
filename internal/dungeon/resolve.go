package dungeon

import (
	"dm/internal/plan"
	"flag"
	"fmt"
	"io"
	"path/filepath"
)

// Choosing the encounter: an explicit flag wins, one encounter under .dungeon
// is used, and two or more are refused, or offered to --all.

// resolvePlan refuses to guess between encounters. An explicit --plan flag or
// positional wins. With exactly one encounter under .dungeon it uses that one;
// with none it leaves the default path so the error names it.
func resolvePlan(fs *flag.FlagSet, planPath *string, stderr io.Writer) int {
	return resolvePlanIn(fs, planPath, stderr, false)
}

// resolvePlanIn is resolvePlan for a command that also takes --all: its refusal
// names the sweep, because sweeping is the other way to answer the question.
func resolvePlanIn(fs *flag.FlagSet, planPath *string, stderr io.Writer, fleet bool) int {
	if flagSet(fs, "plan") || *planPath != "" {
		return 0
	}
	found := plan.DiscoverPlans()
	if len(found) == 0 {
		*planPath = plan.DefaultPlan()
		return 0
	}
	if len(found) == 1 {
		*planPath = found[0].Path
		return 0
	}
	if fleet {
		return refuseAmbiguous(found, stderr)
	}
	fmt.Fprintf(stderr, "dungeon: %d encounters under %s\n", len(found), plan.ShortPath(filepath.Dir(found[0].Path)))
	plan.PrintEncounters(stderr, found)
	fmt.Fprintln(stderr, "pass --plan to choose one")
	return 2
}

// refuseAmbiguous is the refusal a command with --all prints: the encounters,
// then both ways out of the choice.
func refuseAmbiguous(found []plan.Encounter, stderr io.Writer) int {
	fmt.Fprintf(stderr, "dungeon: %d encounters under %s\n", len(found), plan.ShortPath(filepath.Dir(found[0].Path)))
	plan.PrintEncounters(stderr, found)
	fmt.Fprintln(stderr, "pass --plan to choose one, or --all to sweep every encounter")
	return 2
}

// loadPlanFor resolves the encounter first, so a nested plan and a refusal are
// decided before anything reads the wrong file.
func loadPlanFor(fs *flag.FlagSet, planPath *string, stderr io.Writer) (plan.Plan, int) {
	if code := resolvePlan(fs, planPath, stderr); code != 0 {
		return plan.Plan{}, code
	}
	return loadValidPlan(planPath, stderr)
}

// lockState takes the encounter's write lock and turns a refusal into the exit
// code every verb uses. One writer per encounter: a round holds the state in
// memory and saves it after each step, so a second writer's save would land on
// top of it and vanish.
func lockState(statePath, verb string, stderr io.Writer) (*plan.Lock, int) {
	lock, err := plan.Acquire(statePath, verb)
	if err != nil {
		fmt.Fprintf(stderr, "dungeon: %v\n", err)
		return nil, 1
	}
	return lock, 0
}

// loadValidPlan refuses to work on a plan that does not validate: a status
// table over a broken plan is a lie with columns. The path is resolved first, so
// a YAML plan converts and every later message and hash names the KDL the
// command reads.
func loadValidPlan(planPath *string, stderr io.Writer) (plan.Plan, int) {
	resolved, _, err := plan.Resolve(*planPath)
	if err != nil {
		fmt.Fprintf(stderr, "dungeon: %v\n", err)
		return plan.Plan{}, 2
	}
	*planPath = resolved
	p, findings, err := plan.LoadPlan(resolved)
	if err != nil {
		fmt.Fprintf(stderr, "dungeon: %v\n", err)
		return plan.Plan{}, 2
	}
	if len(findings) > 0 {
		for _, f := range findings {
			fmt.Fprintln(stderr, f)
		}
		fmt.Fprintf(stderr, "dungeon: %d findings in %s\n", len(findings), resolved)
		return plan.Plan{}, 1
	}
	return p, 0
}
