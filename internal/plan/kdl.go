package plan

import (
	"fmt"
	"strconv"
	"strings"

	"dm/internal/kdl"
)

// PlanVersion is the schema version a KDL plan declares. The version node is
// optional and defaults to it; a higher one is refused so a plan written for a
// newer dm does not half-load.
const PlanVersion = 1

// DecodeKDL reads a plan written in KDL. It maps the nodes onto the same Plan a
// YAML plan gives, then holds the result to the same semantic checks, so the two
// formats fail in the same places.
//
// A broken declaration is an error that names the line. A declaration that
// reads but violates a rule is a finding, exactly as Decode gives one.
func DecodeKDL(data []byte) (Plan, []Finding, error) {
	p, findings, err := decodeKDL(data)
	if err != nil || len(findings) > 0 {
		return p, findings, err
	}
	return p, Validate(p), nil
}

// decodeKDL reads the declarations and leaves the semantic checks to the
// caller. DecodeFile reads through it, so LoadPlan runs one check pass for both
// formats.
func decodeKDL(data []byte) (Plan, []Finding, error) {
	nodes, err := kdl.Parse(string(data))
	if err != nil {
		return Plan{}, nil, err
	}
	if len(nodes) == 0 {
		return Plan{}, []Finding{{Code: EParse, Path: "", Message: "plan is empty"}}, nil
	}
	p, err := decodeKDLPlan(nodes)
	if err != nil {
		return Plan{}, nil, err
	}
	return p, nil, nil
}

// decodeKDLPlan reads the top-level nodes: the plan-wide scalars, and the
// minion, unit and loop lists in declaration order.
func decodeKDLPlan(nodes []kdl.Node) (Plan, error) {
	var p Plan
	seen := map[string]bool{}
	for _, n := range nodes {
		switch n.Name {
		case "version":
			if err := once(seen, n, "the plan"); err != nil {
				return Plan{}, err
			}
			if err := checkVersion(n); err != nil {
				return Plan{}, err
			}
			continue
		case "minion":
			m, err := decodeMinion(n)
			if err != nil {
				return Plan{}, err
			}
			p.Minions = append(p.Minions, m)
			continue
		case "unit":
			u, err := decodeUnit(n)
			if err != nil {
				return Plan{}, err
			}
			p.Units = append(p.Units, u)
			continue
		case "loop":
			l, err := decodeLoop(n)
			if err != nil {
				return Plan{}, err
			}
			p.Loops = append(p.Loops, l)
			continue
		}
		if err := once(seen, n, "the plan"); err != nil {
			return Plan{}, err
		}
		var err error
		switch n.Name {
		case "encounter":
			err = setString(n, &p.Encounter)
		case "repo":
			err = setString(n, &p.Repo)
		case "base":
			err = setString(n, &p.Base)
		case "project":
			err = setString(n, &p.Project)
		case "concurrency":
			p.Concurrency, err = intValue(n)
		case "split":
			err = setString(n, &p.Split)
		case "harness":
			err = setString(n, &p.Harness)
		default:
			return Plan{}, lineError(n.Line,
				"unknown node %q: a plan declares version, encounter, repo, base, project, concurrency, split, harness, minion, unit and loop", n.Name)
		}
		if err != nil {
			return Plan{}, err
		}
	}
	return p, nil
}

// checkVersion accepts the version this dm reads. The message names the version
// it saw, because a refused plan must say what it asked for.
func checkVersion(n kdl.Node) error {
	v, err := intValue(n)
	if err != nil {
		return err
	}
	switch {
	case v > PlanVersion:
		return lineError(n.Line, "plan version %d is newer than the version this dm reads (%d)", v, PlanVersion)
	case v != PlanVersion:
		return lineError(n.Line, "plan version %d is not the version this dm reads (%d)", v, PlanVersion)
	}
	return nil
}

// decodeMinion reads one minion: the id on its line, and its fields below.
func decodeMinion(n kdl.Node) (Minion, error) {
	id, err := itemID(n)
	if err != nil {
		return Minion{}, err
	}
	m := Minion{ID: id}
	at := fmt.Sprintf("minion %q", id)
	seen := map[string]bool{}
	for _, c := range n.Children {
		if err := once(seen, c, at); err != nil {
			return Minion{}, err
		}
		var err error
		switch c.Name {
		case "role":
			err = setString(c, &m.Role)
		case "worktree":
			err = setString(c, &m.Worktree)
		case "of":
			err = setString(c, &m.Of)
		case "pane":
			err = setString(c, &m.Pane)
		case "tools":
			err = setString(c, &m.Tools)
		default:
			return Minion{}, lineError(c.Line,
				"%s has no field %q: a minion declares role, worktree, of, pane and tools", at, c.Name)
		}
		if err != nil {
			return Minion{}, err
		}
	}
	return m, nil
}

// decodeUnit reads one unit: the id on its line, and its fields below. paths and
// deps append, because a list field may repeat.
func decodeUnit(n kdl.Node) (Unit, error) {
	id, err := itemID(n)
	if err != nil {
		return Unit{}, err
	}
	u := Unit{ID: id}
	at := fmt.Sprintf("unit %q", id)
	seen := map[string]bool{}
	for _, c := range n.Children {
		switch c.Name {
		case "paths":
			vals, err := values(c)
			if err != nil {
				return Unit{}, err
			}
			u.Paths = append(u.Paths, vals...)
			continue
		case "deps":
			deps, err := decodeDeps(c)
			if err != nil {
				return Unit{}, err
			}
			u.Deps = append(u.Deps, deps...)
			continue
		}
		if err := once(seen, c, at); err != nil {
			return Unit{}, err
		}
		var err error
		switch c.Name {
		case "minion":
			err = setString(c, &u.Minion)
		case "goal":
			err = setString(c, &u.Goal)
		case "accept":
			err = setString(c, &u.Accept)
		case "verdict":
			err = setString(c, &u.Verdict)
		case "split":
			var sp Split
			if sp, err = decodeSplit(c); err == nil {
				u.Split = &sp
			}
		default:
			return Unit{}, lineError(c.Line,
				"%s has no field %q: a unit declares minion, paths, deps, goal, accept, verdict and split", at, c.Name)
		}
		if err != nil {
			return Unit{}, err
		}
	}
	return u, nil
}

// decodeLoop reads one loop: the id on its line, and its fields below.
func decodeLoop(n kdl.Node) (Loop, error) {
	id, err := itemID(n)
	if err != nil {
		return Loop{}, err
	}
	l := Loop{ID: id}
	at := fmt.Sprintf("loop %q", id)
	seen := map[string]bool{}
	for _, c := range n.Children {
		switch c.Name {
		case "paths":
			vals, err := values(c)
			if err != nil {
				return Loop{}, err
			}
			l.Paths = append(l.Paths, vals...)
			continue
		case "deps":
			// A loop dep is a unit id: the model carries no cross-plan loop
			// dep, so a block here is refused rather than dropped.
			vals, err := values(c)
			if err != nil {
				return Loop{}, err
			}
			l.Deps = append(l.Deps, vals...)
			continue
		}
		if err := once(seen, c, at); err != nil {
			return Loop{}, err
		}
		var err error
		switch c.Name {
		case "reviewer":
			err = setString(c, &l.Reviewer)
		case "fixer":
			err = setString(c, &l.Fixer)
		case "rounds":
			l.Rounds, err = intValue(c)
		case "focus":
			err = setString(c, &l.Focus)
		case "pass":
			err = setString(c, &l.Pass)
		case "accept":
			err = setString(c, &l.Accept)
		case "review-goal":
			err = setString(c, &l.ReviewGoal)
		case "fix-goal":
			err = setString(c, &l.FixGoal)
		default:
			return Loop{}, lineError(c.Line,
				"%s has no field %q: a loop declares reviewer, fixer, rounds, focus, pass, accept, paths, deps, review-goal and fix-goal", at, c.Name)
		}
		if err != nil {
			return Loop{}, err
		}
	}
	return l, nil
}

// decodeSplit reads a split block: the role it creates and how many units.
func decodeSplit(n kdl.Node) (Split, error) {
	if len(n.Values) > 0 {
		return Split{}, lineError(n.Line, "split takes a block, not a value: write split { role %q; count 2 }", n.Values[0])
	}
	var s Split
	seen := map[string]bool{}
	for _, c := range n.Children {
		if err := once(seen, c, "split"); err != nil {
			return Split{}, err
		}
		var err error
		switch c.Name {
		case "role":
			err = setString(c, &s.Role)
		case "count":
			s.Count, err = intValue(c)
		default:
			return Split{}, lineError(c.Line, "split has no field %q: it takes role and count", c.Name)
		}
		if err != nil {
			return Split{}, err
		}
	}
	return s, nil
}

// decodeDeps reads one deps node: bare values are local deps, a block is one
// cross-plan dep. The node may repeat, and each call appends.
func decodeDeps(n kdl.Node) ([]Dep, error) {
	if len(n.Children) == 0 {
		if len(n.Values) == 0 {
			return nil, lineError(n.Line, "deps names no unit")
		}
		out := make([]Dep, 0, len(n.Values))
		for _, v := range n.Values {
			if strings.TrimSpace(v) == "" {
				return nil, lineError(n.Line, "deps names no unit")
			}
			out = append(out, Dep{Unit: v})
		}
		return out, nil
	}
	if len(n.Values) > 0 {
		return nil, lineError(n.Line, "deps takes unit ids or a {plan; unit} block, not both")
	}
	return decodeDepBlock(n)
}

// decodeDepBlock reads one cross-plan dep. It names a plan and a unit: a block
// with no plan is a local dep written the long way, and saying so beats a dep
// that silently resolves against the wrong plan.
func decodeDepBlock(n kdl.Node) ([]Dep, error) {
	var plan, unit string
	seen := map[string]bool{}
	for _, c := range n.Children {
		if err := once(seen, c, "dep"); err != nil {
			return nil, err
		}
		var err error
		switch c.Name {
		case "plan":
			err = setString(c, &plan)
		case "unit":
			err = setString(c, &unit)
		default:
			return nil, lineError(c.Line, "dep has unknown key %q: a dep is a unit id or {plan; unit}", c.Name)
		}
		if err != nil {
			return nil, err
		}
	}
	if strings.TrimSpace(unit) == "" {
		return nil, lineError(n.Line, "dep names no unit")
	}
	if strings.TrimSpace(plan) == "" {
		return nil, lineError(n.Line,
			"dep names no plan: write %q as a dep value for a local dep, or {plan <path>; unit %s}", unit, unit)
	}
	return []Dep{{Plan: plan, Unit: unit}}, nil
}

// itemID is the id a list node carries on its own line: exactly one value.
func itemID(n kdl.Node) (string, error) {
	if len(n.Values) != 1 {
		return "", lineError(n.Line, "%s needs one id, got %d values", n.Name, len(n.Values))
	}
	return n.Values[0], nil
}

// values is a list field's values: one or more, and no block.
func values(n kdl.Node) ([]string, error) {
	if len(n.Children) > 0 {
		return nil, lineError(n.Line, "%q takes values, not a block", n.Name)
	}
	if len(n.Values) == 0 {
		return nil, lineError(n.Line, "%q needs a value", n.Name)
	}
	for _, v := range n.Values {
		if strings.TrimSpace(v) == "" {
			return nil, lineError(n.Line, "%q has an empty value", n.Name)
		}
	}
	return n.Values, nil
}

// oneValue is a scalar field's single value: no block, exactly one value.
func oneValue(n kdl.Node) (string, error) {
	if len(n.Children) > 0 {
		return "", lineError(n.Line, "%q takes no block", n.Name)
	}
	if len(n.Values) != 1 {
		return "", lineError(n.Line, "%q needs one value, got %d", n.Name, len(n.Values))
	}
	return n.Values[0], nil
}

// setString copies a node's single value into dst.
func setString(n kdl.Node, dst *string) error {
	v, err := oneValue(n)
	if err != nil {
		return err
	}
	*dst = v
	return nil
}

// intValue is a node's single value read as a whole number.
func intValue(n kdl.Node) (int, error) {
	v, err := oneValue(n)
	if err != nil {
		return 0, err
	}
	i, err := strconv.Atoi(v)
	if err != nil {
		return 0, lineError(n.Line, "%q %q is not a number", n.Name, v)
	}
	return i, nil
}

// once refuses a field's second declaration inside one item. A scalar declared
// twice is a mistake, not a list.
func once(seen map[string]bool, n kdl.Node, at string) error {
	if seen[n.Name] {
		return lineError(n.Line, "%s declares %q twice", at, n.Name)
	}
	seen[n.Name] = true
	return nil
}

// lineError names the line a declaration broke.
func lineError(line int, format string, args ...any) error {
	return fmt.Errorf("line %d: "+format, append([]any{line}, args...)...)
}
