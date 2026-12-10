package plan

import "fmt"

// unitIndex is what the later passes read from the unit list: the first
// declaration of each id, for the dep checks, and the set of declared ids.
type unitIndex struct {
	first map[string]Unit
	ids   map[string]bool
}

// indexUnits validates the unit ids and returns what the unit and loop passes
// need from them.
func indexUnits(units []Unit) (unitIndex, []Finding) {
	var f []Finding
	idx := unitIndex{first: map[string]Unit{}, ids: map[string]bool{}}
	for i, u := range units {
		at := fmt.Sprintf("units[%d]", i)
		switch {
		case u.ID == "":
			f = append(f, Finding{ENoID, at + ".id", "unit needs an id"})
		case idx.ids[u.ID]:
			f = append(f, Finding{EDuplicateID, at + ".id", fmt.Sprintf("unit id %q is already used", u.ID)})
		}
		idx.ids[u.ID] = true
		if _, dup := idx.first[u.ID]; !dup {
			idx.first[u.ID] = u
		}
	}
	return idx, f
}

// checkUnit is every violation of one unit: its assignment, its paths, its
// verdict, its accept and its local deps.
func checkUnit(u Unit, at string, mi minionIndex, ui unitIndex) []Finding {
	var f []Finding
	role := ""
	if u.Split != nil {
		f = append(f, checkSplit(u, at, mi)...)
	} else {
		var af []Finding
		role, af = assignMinion(u, at, mi)
		f = append(f, af...)
	}
	f = append(f, checkUnitPaths(u, at, role)...)
	f = append(f, checkVerdict(u, at, role)...)
	f = append(f, checkIntegratorAccept(u, at, role)...)
	return append(f, checkLocalDeps(u, at, ui)...)
}

// checkSplit validates a split unit: it binds no minion, its role is worker, its
// count is positive and the plan declares enough workers for it.
func checkSplit(u Unit, at string, mi minionIndex) []Finding {
	var f []Finding
	if u.Minion != "" {
		f = append(f, Finding{
			ESplitInvalid, at + ".minion",
			"a split unit binds its children at dispatch time, so it names no minion",
		})
	}
	if u.Split.Role != RoleWorker {
		f = append(f, Finding{
			ESplitInvalid, at + ".split.role",
			fmt.Sprintf("split role %q must be worker: a split creates worker units", u.Split.Role),
		})
	}
	if u.Split.Count < 1 {
		f = append(f, Finding{ESplitInvalid, at + ".split.count", "split needs a count of at least 1"})
	}
	if u.Split.Role == RoleWorker {
		if n := countRole(mi.minions, u.Split.Role); n < u.Split.Count {
			f = append(f, Finding{
				ESplitNoMinion, at + ".split.count",
				fmt.Sprintf("split needs %d %s minions, the plan declares %d",
					u.Split.Count, u.Split.Role, n),
			})
		}
	}
	return f
}

// assignMinion resolves the minion a unit names and returns the role the later
// checks read, with the findings for a missing or unknown one.
func assignMinion(u Unit, at string, mi minionIndex) (string, []Finding) {
	var f []Finding
	switch u.Minion {
	case "":
		f = append(f, Finding{ENoMinion, at + ".minion", "unit names no minion"})
	default:
		role, ok := mi.roleOf[u.Minion]
		if !ok {
			f = append(f, Finding{
				EUnknownMinion, at + ".minion",
				fmt.Sprintf("minion %q is not declared", u.Minion),
			})
		}
		return role, f
	}
	return "", f
}

// checkUnitPaths validates the paths a unit declares: only a writer owns paths,
// and a worker must declare them.
func checkUnitPaths(u Unit, at, role string) []Finding {
	var f []Finding
	if len(u.Paths) > 0 && role != "" && !Writes(role) {
		f = append(f, Finding{
			EDMPlaysMinion, at + ".paths",
			fmt.Sprintf("the DM does not play a minion: role %q may not declare paths", role),
		})
	}
	if needsPaths(role) && len(u.Paths) == 0 {
		f = append(f, Finding{
			ENoPaths, at + ".paths",
			fmt.Sprintf("worker unit %q must declare the paths it owns", u.ID),
		})
	}
	return f
}

// checkVerdict validates a verdict unit: only a reviewer proves a unit, and a
// proven unit cannot also set an accept command.
func checkVerdict(u Unit, at, role string) []Finding {
	if u.Verdict == "" {
		return nil
	}
	var f []Finding
	if role != RoleReviewer {
		f = append(f, Finding{
			EVerdictRole, at + ".verdict",
			fmt.Sprintf("unit %q sets a verdict but its role is %q: only a reviewer proves a unit", u.ID, role),
		})
	}
	if u.Accept != "" {
		f = append(f, Finding{
			EVerdictAccept, at + ".accept",
			"a verdict unit is proven by the reviewer's report line, so it cannot also set accept",
		})
	}
	return f
}

// Advisories is what the operator should know about a plan that runs: the
// advice for each unit, and nothing that refuses one. Validate is the only
// source of refusal, so a caller prints these and keeps the plan.
//
// They are separate from Validate on purpose. Every loader refuses a plan whose
// findings list is not empty (LoadPlan, loadValidPlan, LoadFleetTarget), so an
// A_ code returned by Validate would stop the encounter from dispatching
// instead of advising about it.
//
// The path anchors on the unit id, not its index: a caller hands in the plan
// LoadPlan expanded, where the loop units shift every index after them.
func Advisories(p Plan) []Finding {
	var f []Finding
	for _, u := range p.Units {
		if u.Loop != "" || u.Provisional {
			continue // a loop fix carries no accept by design: its review judges it
		}
		f = append(f, checkNeverSettles(u, "units."+u.ID)...)
		f = append(f, checkVerdictNoCommand(u, "units."+u.ID)...)
	}
	return f
}

// checkNeverSettles emits A_NEVER_SETTLES for a unit that nothing can ever
// prove. With no accept command and no verdict line the unit settles unproven,
// whatever its lane said, and the state never changes after that, so the
// encounter keeps reading as live work until the parent closes the unit by
// hand.
//
// It is advice, not a violation: the unit is legitimate, and a recon is the
// common case. A loop's fix unit also has no accept, but that is by design: the
// review after it judges the fix, so Advisories skips every unit a loop
// generated.
func checkNeverSettles(u Unit, at string) []Finding {
	if u.Accept != "" || u.Verdict != "" {
		return nil
	}
	return []Finding{{
		ANeverSettles, at,
		fmt.Sprintf("unit %q has no accept command and no verdict, so nothing can prove it: once the parent has read its report, close it with dm plan set unit %s canceled --note ...", u.ID, u.ID),
	}}
}

// checkVerdictNoCommand emits A_VERDICT_NO_ACCEPT for a unit a verdict proves:
// the reviewer's report line settles it and no command runs, so nothing a
// machine can repeat decides the unit.
//
// It is advice, not a violation: a verdict is legal, and a review with nothing
// to run is the case it exists for. The legal proof where a review does have
// something to run is an accept: a reviewer that sets one and no verdict
// validates today, and the sweep runs the command in the fixer's worktree. A
// unit that sets both is refused by checkVerdict, so the advice never asks for
// what that check refuses.
func checkVerdictNoCommand(u Unit, at string) []Finding {
	if u.Verdict == "" || u.Accept != "" {
		return nil
	}
	return []Finding{{
		AVerdictNoAccept, at,
		fmt.Sprintf("unit %q is proved by a report line and no command runs: replace verdict with accept: <cmd> when the review has a command to run, and keep the verdict only when it does not", u.ID),
	}}
}

// checkIntegratorAccept refuses an accept on an integrator: its worktree is cut
// from base and does not contain the other writers' work.
func checkIntegratorAccept(u Unit, at, role string) []Finding {
	if role != RoleIntegrator || u.Accept == "" {
		return nil
	}
	return []Finding{{
		EIntegratorAccept, at + ".accept",
		fmt.Sprintf("integrator unit %q cannot set accept: its worktree is cut from base and does not contain the other writers' work. Drop the accept; dm plan land merges and re-gates", u.ID),
	}}
}

// checkLocalDeps validates the local deps of one unit: not itself, and declared.
// A cross-plan dep is ValidateDeps's job: this pass sees one plan.
func checkLocalDeps(u Unit, at string, ui unitIndex) []Finding {
	var f []Finding
	for j, d := range u.Deps {
		if !d.Local() {
			continue
		}
		where := fmt.Sprintf("%s.deps[%d]", at, j)
		if d.Unit == u.ID {
			f = append(f, Finding{ECycle, where, "unit depends on itself"})
			continue
		}
		if !ui.ids[d.Unit] {
			f = append(f, Finding{
				EMissingDep, where,
				fmt.Sprintf("dep %q is not a declared unit", d.Unit),
			})
		}
	}
	return f
}

// checkSharedWorktrees refuses two writing units that name one minion with no
// order between them. The commit guard counts every file the worktree changed
// since the unit was dispatched, so a unit that dispatches while a sibling's
// work sits in that tree is blocked for files it never wrote. A dep serializes
// the two: the earlier unit settles, dungeon commits its work, and the later
// one starts from a clean tree.
//
// The order is the dep graph's, not the plan's reading order. Reading order
// decides nothing here, so two units refused in one order are refused in the
// other, and two ordered either way pass.
//
// Only a writing minion shares a worktree. A reviewer or a scout names a
// minion that writes nothing, so it is paired with nothing and this pass skips
// it. A split unit names no minion: its children are bound at dispatch time.
func checkSharedWorktrees(units []Unit, mi minionIndex, ui unitIndex) []Finding {
	depends := dependsOn(ui)
	var f []Finding
	for i := 0; i < len(units); i++ {
		a := units[i]
		if a.Minion == "" || !Writes(mi.roleOf[a.Minion]) {
			continue
		}
		for j := i + 1; j < len(units); j++ {
			b := units[j]
			if b.Minion != a.Minion || a.ID == b.ID {
				continue
			}
			if depends[b.ID][a.ID] || depends[a.ID][b.ID] {
				continue
			}
			f = append(f, Finding{
				ESharedWorktree, "units." + b.ID,
				fmt.Sprintf("units %q and %q write minion %q's worktree with no order between them: the commit guard counts the whole tree, so add deps %q to unit %q",
					a.ID, b.ID, a.Minion, a.ID, b.ID),
			})
		}
	}
	return f
}

// dependsOn is, per declared unit, the set of units it waits on transitively
// through local deps. A cross-plan dep orders nothing inside this plan, and a
// dep on an undeclared unit is EMissingDep's finding, so neither is an edge
// here.
//
// A cycle is E_CYCLE's finding. The set is stored before a unit's deps are
// read, so a cycle terminates instead of recursing forever, and the partial set
// it leaves behind is the best answer for a plan that already refuses.
func dependsOn(ui unitIndex) map[string]map[string]bool {
	sets := map[string]map[string]bool{}
	var visit func(id string) map[string]bool
	visit = func(id string) map[string]bool {
		if got, done := sets[id]; done {
			return got
		}
		got := map[string]bool{}
		sets[id] = got
		for _, d := range ui.first[id].Deps {
			if !d.Local() || d.Unit == id {
				continue
			}
			if _, declared := ui.first[d.Unit]; !declared {
				continue
			}
			got[d.Unit] = true
			for up := range visit(d.Unit) {
				got[up] = true
			}
		}
		return got
	}
	for id := range ui.first {
		visit(id)
	}
	return sets
}
