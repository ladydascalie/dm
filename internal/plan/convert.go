package plan

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"dm/internal/kdl"

	"gopkg.in/yaml.v3"
)

// The two names an encounter's plan answers to. plan.kdl is the format every
// command reads; plan.yaml is converted on the first read that finds it. Both
// in one directory is refused, because two files and two schemas leave one
// ambiguous choice per encounter.
const (
	planKDLName  = "plan.kdl"
	planYAMLName = "plan.yaml"
	planYMLName  = "plan.yml"
)

var (
	// errNotConvertible marks a YAML plan whose model is refused. It stays
	// YAML, so the finding names the line the way it always did.
	errNotConvertible = errors.New("the plan does not convert")
	// errPlanLocked marks a conversion that another writer owns. A reader keeps
	// reading the YAML rather than waiting or failing.
	errPlanLocked = errors.New("the plan lock is held")
)

// Convert reads a YAML plan, decodes and validates it, and writes the KDL plan
// beside it with its comments, then removes the YAML. The state hash moves with
// the bytes when it records the YAML's hash, so an in-flight run does not read
// the conversion as an edit.
//
// A plan the model refuses, an anchor and a comment the writer cannot place all
// refuse the conversion and leave the YAML untouched. The whole move holds the
// plan lock, so two readers cannot convert one plan twice.
func Convert(path string) (string, error) {
	target := kdlSibling(path)
	if converted, err := alreadyConverted(path, target); err != nil {
		return path, err
	} else if converted {
		return target, nil
	}
	// A missing plan is named before the lock, because the lock would fail on
	// its directory and hide the file the operator asked for.
	if _, err := os.Stat(path); err != nil {
		return path, err
	}

	lock, err := Acquire(StatePath(path), "convert")
	if err != nil {
		var held *HeldError
		if errors.As(err, &held) {
			return path, errPlanLocked
		}
		return path, err
	}
	defer func() { _ = lock.Release() }()

	// Another reader may have converted while this one waited for the lock.
	if converted, err := alreadyConverted(path, target); err != nil {
		return path, err
	} else if converted {
		return target, nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return path, err
	}
	model, findings := Decode(data)
	if len(findings) > 0 {
		return path, fmt.Errorf("%w: %s", errNotConvertible, findings[0])
	}
	if findings = Validate(model); len(findings) > 0 {
		return path, fmt.Errorf("%w: %s", errNotConvertible, findings[0])
	}
	kdl, err := convertPlan(data, model)
	if err != nil {
		return path, err
	}
	if err := movePlan(path, target, data, kdl); err != nil {
		return path, err
	}
	fmt.Fprintf(os.Stderr, "converted %s to %s\n", ShortPath(path), ShortPath(target))
	return target, nil
}

// Resolve is the plan file a command acts on. .kdl is used as it is; .yaml and
// .yml are converted first. A directory, or a path with no extension, resolves
// to plan.kdl then plan.yaml. Both formats in one directory is refused, naming
// both.
//
// converted reports whether this call moved a YAML plan to KDL.
func Resolve(path string) (kdlPath string, converted bool, err error) {
	info, err := os.Stat(path)
	switch {
	case err == nil && info.IsDir():
		return resolveDir(path)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return "", false, err
	}

	switch strings.ToLower(filepath.Ext(path)) {
	case ".kdl":
		if sibling, err := yamlSibling(path); err != nil {
			return "", false, err
		} else if sibling != "" {
			return "", false, bothFormats(path, sibling)
		}
		return path, false, nil
	case ".yaml", ".yml":
		target := kdlSibling(path)
		if _, err := os.Stat(target); err == nil {
			if _, err := os.Stat(path); err == nil {
				return "", false, bothFormats(path, target)
			}
			// The YAML is gone: an earlier read converted it, and this path is
			// stale.
			return target, true, nil
		}
		return convertFrom(path)
	}
	if err == nil {
		return "", false, fmt.Errorf("%s is not a plan file: a plan is .kdl, .yaml or .yml", path)
	}
	// A path that does not exist and carries no extension is a directory
	// spelling, so resolve it the way a directory resolves.
	return resolveDir(path)
}

// convertFrom converts one YAML plan, or keeps the YAML when the model refuses
// it or another writer owns the encounter.
func convertFrom(path string) (string, bool, error) {
	target, err := Convert(path)
	switch {
	case err == nil:
		return target, true, nil
	case errors.Is(err, errNotConvertible), errors.Is(err, errPlanLocked):
		return path, false, nil
	}
	return "", false, err
}

// resolveDir resolves a directory or an extensionless spelling to the one plan
// it holds.
func resolveDir(dir string) (string, bool, error) {
	kdl := filepath.Join(dir, planKDLName)
	yamlPath := ""
	for _, name := range []string{planYAMLName, planYMLName} {
		candidate := filepath.Join(dir, name)
		if _, err := os.Stat(candidate); err == nil {
			yamlPath = candidate
			break
		}
	}
	kdlFound := false
	if _, err := os.Stat(kdl); err == nil {
		kdlFound = true
	}
	switch {
	case kdlFound && yamlPath != "":
		return "", false, bothFormats(kdl, yamlPath)
	case kdlFound:
		return kdl, false, nil
	case yamlPath != "":
		return convertFrom(yamlPath)
	}
	return "", false, fmt.Errorf("%s holds no plan: looked for %s, %s and %s", dir, planKDLName, planYAMLName, planYMLName)
}

// alreadyConverted reports whether the KDL target is already on disk. When the
// YAML is still beside it, both formats are present and the caller refuses.
func alreadyConverted(path, target string) (bool, error) {
	if _, err := os.Stat(target); err != nil {
		return false, nil
	}
	if _, err := os.Stat(path); err == nil {
		return false, bothFormats(path, target)
	}
	return true, nil
}

// bothFormats names both files: the operator deletes one, because a plan is one
// file.
func bothFormats(a, b string) error {
	return fmt.Errorf("both %s and %s are plans: delete one", a, b)
}

// kdlSibling is the plan.kdl a YAML path converts to.
func kdlSibling(path string) string {
	return strings.TrimSuffix(path, filepath.Ext(path)) + ".kdl"
}

// yamlSibling is the YAML file beside a .kdl path, or empty when there is none.
func yamlSibling(path string) (string, error) {
	base := strings.TrimSuffix(path, filepath.Ext(path))
	for _, ext := range []string{".yaml", ".yml"} {
		if _, err := os.Stat(base + ext); err == nil {
			return base + ext, nil
		}
	}
	return "", nil
}

// convertPlan renders the KDL bytes from the YAML tree and proves they read
// back to the same model.
func convertPlan(data []byte, model Plan) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%w: %v", errNotConvertible, err)
	}
	if err := checkAnchors(&doc); err != nil {
		return nil, err
	}
	out, err := renderKDLPlan(&doc)
	if err != nil {
		return nil, err
	}
	back, findings, err := decodeKDL(out)
	if err != nil {
		return nil, fmt.Errorf("the converted plan does not read back: %v", err)
	}
	if len(findings) > 0 {
		return nil, fmt.Errorf("the converted plan does not read back: %s", findings[0])
	}
	if !reflect.DeepEqual(normalizePlan(back), normalizePlan(model)) {
		return nil, errors.New("the converted plan does not read back to the same model: refusing the conversion")
	}
	return out, nil
}

// movePlan writes the temp file, moves the state hash, renames the KDL into
// place and removes the YAML. Every step before the rename leaves the YAML as
// the plan.
func movePlan(path, target string, yamlData, kdl []byte) error {
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".plan-*.kdl")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }
	if _, err := tmp.Write(kdl); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		cleanup()
		return err
	}
	// The state hash names the KDL bytes only once those bytes are on disk in a
	// temp file, so a failed write leaves both the YAML and its hash alone.
	statePath := StatePath(path)
	if st, err := LoadState(statePath); err == nil && st.PlanHash != "" && st.PlanHash == HashPlan(yamlData) {
		st.PlanHash = HashPlan(kdl)
		if err := SaveState(statePath, st); err != nil {
			cleanup()
			return err
		}
	}
	if err := os.Rename(tmpPath, target); err != nil {
		cleanup()
		return err
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("%s is written but %s is still there: delete one: %w", target, path, err)
	}
	return nil
}

// normalizePlan makes the two formats compare equal where they spell one model
// two ways: a zero-length list is nil, and a value loses the one trailing
// newline a YAML block scalar keeps. A KDL multi-line string has no blank line
// before its closer, so that newline cannot be written and the reader never
// reads it; the conversion trims it on both sides rather than refusing prose.
func normalizePlan(p Plan) Plan {
	p.Encounter = trimOneNewline(p.Encounter)
	p.Repo = trimOneNewline(p.Repo)
	p.Base = trimOneNewline(p.Base)
	p.Project = trimOneNewline(p.Project)
	p.Split = trimOneNewline(p.Split)
	p.Harness = trimOneNewline(p.Harness)
	if len(p.Minions) == 0 {
		p.Minions = nil
	}
	for i := range p.Minions {
		m := &p.Minions[i]
		m.ID = trimOneNewline(m.ID)
		m.Role = trimOneNewline(m.Role)
		m.Worktree = trimOneNewline(m.Worktree)
		m.Of = trimOneNewline(m.Of)
		m.Pane = trimOneNewline(m.Pane)
		m.Tools = trimOneNewline(m.Tools)
	}
	if len(p.Units) == 0 {
		p.Units = nil
	}
	for i := range p.Units {
		u := &p.Units[i]
		u.ID = trimOneNewline(u.ID)
		u.Minion = trimOneNewline(u.Minion)
		u.Goal = trimOneNewline(u.Goal)
		u.Accept = trimOneNewline(u.Accept)
		u.Verdict = trimOneNewline(u.Verdict)
		u.Paths = trimEachNewline(u.Paths)
		if len(u.Paths) == 0 {
			u.Paths = nil
		}
		for j := range u.Deps {
			u.Deps[j].Plan = trimOneNewline(u.Deps[j].Plan)
			u.Deps[j].Unit = trimOneNewline(u.Deps[j].Unit)
		}
		if len(u.Deps) == 0 {
			u.Deps = nil
		}
		if u.Split != nil {
			u.Split.Role = trimOneNewline(u.Split.Role)
		}
	}
	if len(p.Loops) == 0 {
		p.Loops = nil
	}
	for i := range p.Loops {
		l := &p.Loops[i]
		l.ID = trimOneNewline(l.ID)
		l.Reviewer = trimOneNewline(l.Reviewer)
		l.Fixer = trimOneNewline(l.Fixer)
		l.Focus = trimOneNewline(l.Focus)
		l.Pass = trimOneNewline(l.Pass)
		l.Accept = trimOneNewline(l.Accept)
		l.ReviewGoal = trimOneNewline(l.ReviewGoal)
		l.FixGoal = trimOneNewline(l.FixGoal)
		l.Paths = trimEachNewline(l.Paths)
		if len(l.Paths) == 0 {
			l.Paths = nil
		}
		l.Deps = trimEachNewline(l.Deps)
		if len(l.Deps) == 0 {
			l.Deps = nil
		}
	}
	return p
}

// trimOneNewline drops the one trailing newline a YAML block scalar keeps and
// the multi-line writer does not write.
func trimOneNewline(s string) string { return strings.TrimSuffix(s, "\n") }

// trimEachNewline is trimOneNewline over every value of a list.
func trimEachNewline(values []string) []string {
	if values == nil {
		return nil
	}
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = trimOneNewline(v)
	}
	return out
}

// The writer. It renders the YAML tree one node at a time, so each comment
// stays with the node it was written above or beside.

// kdlRender is the KDL text being written and the YAML nodes it has already
// read the comments of.
type kdlRender struct {
	b    strings.Builder
	used map[*yaml.Node]bool
}

// kdlComment is the text written above a KDL node, at the end of its line, and
// after it. A comment written under a YAML node becomes comment lines under the
// KDL node it decorated.
type kdlComment struct {
	head []string
	line string
	foot []string
}

// renderKDLPlan writes the nodes of one YAML document as KDL.
func renderKDLPlan(doc *yaml.Node) ([]byte, error) {
	root := documentRoot(doc)
	if root == nil || root.Kind != yaml.MappingNode {
		return nil, errors.New("the plan is not a mapping")
	}
	r := &kdlRender{used: map[*yaml.Node]bool{}}
	// The first paragraph of a plan header sits above the file's first blank
	// line, and YAML gives that group to the document node rather than to the
	// first field. It has no KDL node of its own, so it rides on the version
	// line, which is the plan's first line, and the group after the last node
	// goes after the plan.
	top, err := r.take(doc)
	if err != nil {
		return nil, err
	}
	head := top
	head.foot = nil
	r.write(head, 0, "version "+strconv.Itoa(PlanVersion))
	for i := 0; i+1 < len(root.Content); i += 2 {
		if err := r.top(root.Content[i], root.Content[i+1]); err != nil {
			return nil, err
		}
	}
	if err := r.checkUnplaced(doc); err != nil {
		return nil, err
	}
	r.writeFoot(top.foot, 0)
	return []byte(r.b.String()), nil
}

// top writes one top-level field of the plan.
func (r *kdlRender) top(key, value *yaml.Node) error {
	switch key.Value {
	case "encounter", "repo", "base", "project", "split", "harness":
		return r.scalar(key, value, key.Value, 0)
	case "concurrency":
		return r.number(key, value, key.Value, 0)
	case "minions", "units", "loops":
		return r.section(key, value)
	}
	return lineError(nodeLine(key), "the plan has no field %q", key.Value)
}

// section writes one list of nodes: minions, units or loops. The list key's
// comments ride on the first node, because a KDL list is a run of nodes with no
// line of its own.
func (r *kdlRender) section(key, seq *yaml.Node) error {
	if seq.Kind != yaml.SequenceNode {
		return lineError(nodeLine(key), "%q is a list", key.Value)
	}
	name := strings.TrimSuffix(key.Value, "s")
	section, err := r.take(key, seq)
	if err != nil {
		return err
	}
	if len(seq.Content) == 0 {
		r.commentBlock(section, 0)
		return nil
	}
	for i, item := range seq.Content {
		r.gap()
		var outer kdlComment
		if i == 0 {
			outer = section
		}
		if err := r.item(name, item, outer); err != nil {
			return err
		}
	}
	return nil
}

// item writes one minion, unit or loop: the id on the node's own line and the
// rest of its mapping as children.
func (r *kdlRender) item(name string, item *yaml.Node, outer kdlComment) error {
	if item.Kind != yaml.MappingNode {
		return lineError(nodeLine(item), "a %s is a mapping", name)
	}
	idKey, idValue, ok := yamlField(item, "id")
	if !ok {
		return lineError(nodeLine(item), "a %s has no id", name)
	}
	inner, err := r.take(item, idKey, idValue)
	if err != nil {
		return err
	}
	head, err := mergeComments(outer, inner)
	if err != nil {
		return lineError(nodeLine(item), "%v", err)
	}
	foot := head.foot
	head.foot = nil
	r.write(head, 0, name+" "+kdl.RenderValue(idValue.Value, "")+" {")
	for i := 0; i+1 < len(item.Content); i += 2 {
		k, v := item.Content[i], item.Content[i+1]
		if k.Value == "id" {
			continue
		}
		if err := r.field(name, k, v); err != nil {
			return err
		}
	}
	r.b.WriteString("}\n")
	r.writeFoot(foot, 0)
	return nil
}

// field writes one child of a minion, unit or loop.
func (r *kdlRender) field(kind string, key, value *yaml.Node) error {
	name := kdlKey(key.Value)
	switch kind {
	case "minion":
		switch key.Value {
		case "role", "worktree", "of", "pane", "tools":
			return r.scalar(key, value, name, 1)
		}
	case "unit":
		switch key.Value {
		case "minion", "goal", "accept", "verdict":
			return r.scalar(key, value, name, 1)
		case "paths":
			return r.values(key, value, name, 1)
		case "deps":
			return r.deps(key, value, 1)
		case "split":
			return r.split(key, value, 1)
		}
	case "loop":
		switch key.Value {
		case "reviewer", "fixer", "focus", "pass", "accept", "review_goal", "fix_goal":
			return r.scalar(key, value, name, 1)
		case "rounds":
			return r.number(key, value, name, 1)
		case "paths", "deps":
			return r.values(key, value, name, 1)
		}
	}
	return lineError(nodeLine(key), "%s has no field %q", kind, key.Value)
}

// scalar writes one string field through the writer the editor also uses, so a
// goal reads as prose in both.
func (r *kdlRender) scalar(key, value *yaml.Node, name string, indent int) error {
	if value.Kind != yaml.ScalarNode {
		return lineError(nodeLine(value), "%q is a plain value", key.Value)
	}
	c, err := r.take(key, value)
	if err != nil {
		return err
	}
	r.write(c, indent, name+" "+kdl.RenderValue(value.Value, indentStr(indent)))
	return nil
}

// number writes one whole-number field. The value is written from the decoded
// number, so a YAML spelling the KDL reader would not take cannot slip through.
func (r *kdlRender) number(key, value *yaml.Node, name string, indent int) error {
	if value.Kind != yaml.ScalarNode {
		return lineError(nodeLine(value), "%q is a number", key.Value)
	}
	n, err := strconv.Atoi(value.Value)
	if err != nil {
		return lineError(nodeLine(value), "%q %q is not a number", key.Value, value.Value)
	}
	c, err := r.take(key, value)
	if err != nil {
		return err
	}
	r.write(c, indent, name+" "+strconv.Itoa(n))
	return nil
}

// values writes a list field's values on one line: paths "a" "b".
func (r *kdlRender) values(key, value *yaml.Node, name string, indent int) error {
	if value.Kind != yaml.SequenceNode {
		return lineError(nodeLine(value), "%q is a list", key.Value)
	}
	c, err := r.take(key, value)
	if err != nil {
		return err
	}
	if len(value.Content) == 0 {
		r.commentBlock(c, indent)
		return nil
	}
	parts := make([]string, 0, len(value.Content))
	for _, item := range value.Content {
		if item.Kind != yaml.ScalarNode {
			return lineError(nodeLine(item), "a %s value is a plain value", key.Value)
		}
		parts = append(parts, kdl.RenderValue(item.Value, indentStr(indent)))
	}
	r.write(c, indent, name+" "+strings.Join(parts, " "))
	return nil
}

// deps writes a unit's deps: a list value is a local dep, a mapping is a
// cross-plan dep, and a node that carries a line comment of its own keeps it.
func (r *kdlRender) deps(key, value *yaml.Node, indent int) error {
	if value.Kind != yaml.SequenceNode {
		return lineError(nodeLine(value), "%q is a list", key.Value)
	}
	outer, err := r.take(key, value)
	if err != nil {
		return err
	}
	first := true
	for _, item := range value.Content {
		switch item.Kind {
		case yaml.ScalarNode:
			inner, err := r.take(item)
			if err != nil {
				return err
			}
			c, err := firstComment(outer, inner, first)
			if err != nil {
				return lineError(nodeLine(item), "%v", err)
			}
			r.write(c, indent, "deps "+kdl.RenderValue(item.Value, indentStr(indent)))
		case yaml.MappingNode:
			inner, err := r.take(item)
			if err != nil {
				return err
			}
			c, err := firstComment(outer, inner, first)
			if err != nil {
				return lineError(nodeLine(item), "%v", err)
			}
			foot := c.foot
			c.foot = nil
			r.write(c, indent, "deps {")
			if err := r.depFields(item, indent+1); err != nil {
				return err
			}
			r.b.WriteString(indentStr(indent) + "}\n")
			r.writeFoot(foot, indent)
		default:
			return lineError(nodeLine(item), "a dep is a unit id or {plan, unit}")
		}
		first = false
	}
	return nil
}

// depFields writes the plan and unit of one cross-plan dep.
func (r *kdlRender) depFields(mapping *yaml.Node, indent int) error {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		k, v := mapping.Content[i], mapping.Content[i+1]
		switch k.Value {
		case "plan", "unit":
			if err := r.scalar(k, v, k.Value, indent); err != nil {
				return err
			}
		default:
			return lineError(nodeLine(k), "a dep has no key %q: it is {plan, unit}", k.Value)
		}
	}
	return nil
}

// split writes a unit's split block.
func (r *kdlRender) split(key, value *yaml.Node, indent int) error {
	if value.Kind != yaml.MappingNode {
		return lineError(nodeLine(value), "%q is a block", key.Value)
	}
	c, err := r.take(key, value)
	if err != nil {
		return err
	}
	foot := c.foot
	c.foot = nil
	r.write(c, indent, "split {")
	for i := 0; i+1 < len(value.Content); i += 2 {
		k, v := value.Content[i], value.Content[i+1]
		switch k.Value {
		case "role":
			err = r.scalar(k, v, "role", indent+1)
		case "count":
			err = r.number(k, v, "count", indent+1)
		default:
			return lineError(nodeLine(k), "a split has no field %q: it is role and count", k.Value)
		}
		if err != nil {
			return err
		}
	}
	r.b.WriteString(indentStr(indent) + "}\n")
	r.writeFoot(foot, indent)
	return nil
}

// firstComment merges a list key's comments into the first node it decorates.
func firstComment(outer, inner kdlComment, first bool) (kdlComment, error) {
	if !first {
		return inner, nil
	}
	return mergeComments(outer, inner)
}

// take reads the comments of the given YAML nodes and records them used. A node
// read twice is skipped, so a comment is written once.
func (r *kdlRender) take(nodes ...*yaml.Node) (kdlComment, error) {
	var c kdlComment
	for _, n := range nodes {
		if n == nil || r.used[n] {
			continue
		}
		r.used[n] = true
		c.head = append(c.head, commentLines(n.HeadComment)...)
		c.foot = append(c.foot, commentLines(n.FootComment)...)
		if n.LineComment == "" {
			continue
		}
		if strings.Contains(n.LineComment, "\n") {
			return c, lineError(nodeLine(n), "a line comment spans more than one line")
		}
		line := kdlCommentText(n.LineComment)
		if c.line != "" && c.line != line {
			return c, lineError(nodeLine(n), "two comments want one KDL line: move one above its node")
		}
		c.line = line
	}
	return c, nil
}

// write appends one KDL line with its head comments, its line comment and the
// comments written after it.
func (r *kdlRender) write(c kdlComment, indent int, text string) {
	for _, h := range c.head {
		r.commentLine(h, indent)
	}
	r.b.WriteString(indentStr(indent))
	r.b.WriteString(text)
	if c.line != "" {
		r.b.WriteByte(' ')
		r.b.WriteString(c.line)
	}
	r.b.WriteByte('\n')
	r.writeFoot(c.foot, indent)
}

// writeFoot writes the comments that followed a node on their own lines.
func (r *kdlRender) writeFoot(foot []string, indent int) {
	for _, f := range foot {
		r.commentLine(f, indent)
	}
}

// commentBlock writes a node's comments with no node under them: an empty YAML
// list still carries what the operator wrote about it.
func (r *kdlRender) commentBlock(c kdlComment, indent int) {
	for _, h := range c.head {
		r.commentLine(h, indent)
	}
	if c.line != "" {
		r.commentLine(c.line, indent)
	}
	r.writeFoot(c.foot, indent)
}

func (r *kdlRender) commentLine(text string, indent int) {
	r.b.WriteString(indentStr(indent))
	r.b.WriteString(text)
	r.b.WriteByte('\n')
}

// gap separates two nodes by one blank line.
func (r *kdlRender) gap() {
	s := r.b.String()
	if s == "" || strings.HasSuffix(s, "\n\n") {
		return
	}
	r.b.WriteByte('\n')
}

// checkUnplaced refuses a comment whose node the writer never wrote: dropping
// it would lose what the operator said.
func (r *kdlRender) checkUnplaced(doc *yaml.Node) error {
	var bad error
	walkYAML(doc, func(n *yaml.Node) bool {
		if bad != nil || r.used[n] {
			return bad == nil
		}
		if n.HeadComment != "" || n.LineComment != "" || n.FootComment != "" {
			bad = lineError(nodeLine(n), "the conversion cannot place a comment on %q: move it above the node it belongs to", n.Value)
			return false
		}
		return true
	})
	return bad
}

// checkAnchors refuses an anchor or an alias: a plan is one tree, not a
// template.
func checkAnchors(doc *yaml.Node) error {
	var bad error
	walkYAML(doc, func(n *yaml.Node) bool {
		if bad != nil {
			return false
		}
		if n.Anchor != "" || n.Kind == yaml.AliasNode {
			bad = lineError(nodeLine(n), "an anchor or alias does not convert: a plan is one tree")
			return false
		}
		return true
	})
	return bad
}

// walkYAML visits each node in the tree until visit returns false.
func walkYAML(n *yaml.Node, visit func(*yaml.Node) bool) {
	if n == nil || !visit(n) {
		return
	}
	for _, c := range n.Content {
		walkYAML(c, visit)
	}
}

// mergeComments writes the outer node's comments before the inner node's, and
// refuses two line comments on one line.
func mergeComments(outer, inner kdlComment) (kdlComment, error) {
	c := kdlComment{head: append([]string(nil), outer.head...)}
	c.head = append(c.head, inner.head...)
	c.foot = append(c.foot, outer.foot...)
	c.foot = append(c.foot, inner.foot...)
	switch {
	case outer.line == "":
		c.line = inner.line
	case inner.line == "" || outer.line == inner.line:
		c.line = outer.line
	default:
		return kdlComment{}, errors.New("two comments want one KDL line: move one above its node")
	}
	return c, nil
}

// documentRoot is the mapping a document holds.
func documentRoot(doc *yaml.Node) *yaml.Node {
	if doc == nil {
		return nil
	}
	if doc.Kind == yaml.DocumentNode && len(doc.Content) == 1 {
		return doc.Content[0]
	}
	return doc
}

// yamlField is one key and its value in a YAML mapping.
func yamlField(m *yaml.Node, key string) (*yaml.Node, *yaml.Node, bool) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, nil, false
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i], m.Content[i+1], true
		}
	}
	return nil, nil, false
}

// kdlKey is the KDL name of a YAML field. Only the two loop goals differ: an
// underscore is not a KDL spelling this reader takes.
func kdlKey(name string) string {
	switch name {
	case "review_goal":
		return "review-goal"
	case "fix_goal":
		return "fix-goal"
	}
	return name
}

// commentLines turns the YAML spelling of a comment into the KDL one.
func commentLines(c string) []string {
	if c == "" {
		return nil
	}
	lines := strings.Split(c, "\n")
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		out = append(out, kdlCommentText(l))
	}
	return out
}

// kdlCommentText is one comment line in KDL: YAML marks a comment with #, KDL
// with //, and the text after the marker is kept as it was written.
func kdlCommentText(c string) string {
	if strings.HasPrefix(c, "#") {
		return "//" + strings.TrimPrefix(c, "#")
	}
	return "// " + c
}

func indentStr(n int) string { return strings.Repeat("    ", n) }

// nodeLine is the line a node starts on, or 1 for a node with none.
func nodeLine(n *yaml.Node) int {
	if n == nil || n.Line < 1 {
		return 1
	}
	return n.Line
}
