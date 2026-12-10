package plan

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
)

// The same plan in both formats. Every field the model carries appears in it, so
// a field that reads in one format and not the other fails the paired test.
const kdlPlan = `version 1

encounter "fix-auth-timeouts"
repo "~/src/api"
base "main"
project "billing"
concurrency 3
split "down"
harness "sin"

minion "scout" {
    role "scout"
}

minion "w1" {
    role "worker"
    worktree "fix-auth-w1"
    pane "alpha"
    tools "read, bash"
}

minion "w2" {
    role "worker"
    worktree "fix-auth-w2"
}

minion "r1" {
    role "reviewer"
    of "w1"
}

unit "recon" {
    minion "scout"
    goal "Where is the read timeout set? Cite file:line."
}

unit "api-timeout" {
    minion "w1"
    paths "apps/api/**" "lib/api/**"
    deps "recon"
    goal "Make the read timeout injectable."
    accept "go test ./apps/api/..."
}

unit "rates-screen" {
    minion "w2"
    paths "apps/web/**"
    deps {
        plan "../api-core/.dungeon/billing/plan.yaml"
        unit "rates-endpoint"
    }
    deps "recon"
    goal "Show the rate table."
    accept "npm test"
}

unit "review-api" {
    minion "r1"
    deps "api-timeout"
    verdict "Verdict: PASS"
}

unit "fanout" {
    split {
        role "worker"
        count 2
    }
    paths "apps/*"
    goal "Fan the work out."
}

loop "auth" {
    reviewer "r1"
    fixer "w1"
    rounds 2
    focus "timeout handling and error paths"
    pass "Verdict: PASS"
    paths "apps/api/**"
    deps "recon"
    review-goal "Review the timeout fix. Cite file:line."
    fix-goal "Fix what the review found."
}
`

const yamlPlan = `encounter: fix-auth-timeouts
repo: ~/src/api
base: main
project: billing
concurrency: 3
split: down
harness: sin
minions:
  - {id: scout, role: scout}
  - {id: w1, role: worker, worktree: fix-auth-w1, pane: alpha, tools: "read, bash"}
  - {id: w2, role: worker, worktree: fix-auth-w2}
  - {id: r1, role: reviewer, of: w1}
units:
  - id: recon
    minion: scout
    goal: Where is the read timeout set? Cite file:line.
  - id: api-timeout
    minion: w1
    paths: [apps/api/**, lib/api/**]
    deps: [recon]
    goal: Make the read timeout injectable.
    accept: go test ./apps/api/...
  - id: rates-screen
    minion: w2
    paths: [apps/web/**]
    deps:
      - {plan: ../api-core/.dungeon/billing/plan.yaml, unit: rates-endpoint}
      - recon
    goal: Show the rate table.
    accept: npm test
  - id: review-api
    minion: r1
    deps: [api-timeout]
    verdict: "Verdict: PASS"
  - id: fanout
    split: {role: worker, count: 2}
    paths: [apps/*]
    goal: Fan the work out.
loops:
  - id: auth
    reviewer: r1
    fixer: w1
    rounds: 2
    focus: timeout handling and error paths
    pass: "Verdict: PASS"
    paths: [apps/api/**]
    deps: [recon]
    review_goal: Review the timeout fix. Cite file:line.
    fix_goal: Fix what the review found.
`

// kdlPlanModel is kdlPlan decoded field by field.
func kdlPlanModel() Plan {
	return Plan{
		Encounter:   "fix-auth-timeouts",
		Repo:        "~/src/api",
		Base:        "main",
		Project:     "billing",
		Concurrency: 3,
		Split:       "down",
		Harness:     "sin",
		Minions: []Minion{
			{ID: "scout", Role: "scout"},
			{ID: "w1", Role: "worker", Worktree: "fix-auth-w1", Pane: "alpha", Tools: "read, bash"},
			{ID: "w2", Role: "worker", Worktree: "fix-auth-w2"},
			{ID: "r1", Role: "reviewer", Of: "w1"},
		},
		Units: []Unit{
			{
				ID:     "recon",
				Minion: "scout",
				Goal:   "Where is the read timeout set? Cite file:line.",
			},
			{
				ID:     "api-timeout",
				Minion: "w1",
				Paths:  []string{"apps/api/**", "lib/api/**"},
				Deps:   []Dep{{Unit: "recon"}},
				Goal:   "Make the read timeout injectable.",
				Accept: "go test ./apps/api/...",
			},
			{
				ID:     "rates-screen",
				Minion: "w2",
				Paths:  []string{"apps/web/**"},
				Deps: []Dep{
					{Plan: "../api-core/.dungeon/billing/plan.yaml", Unit: "rates-endpoint"},
					{Unit: "recon"},
				},
				Goal:   "Show the rate table.",
				Accept: "npm test",
			},
			{
				ID:      "review-api",
				Minion:  "r1",
				Deps:    []Dep{{Unit: "api-timeout"}},
				Verdict: "Verdict: PASS",
			},
			{
				ID:    "fanout",
				Paths: []string{"apps/*"},
				Goal:  "Fan the work out.",
				Split: &Split{Role: "worker", Count: 2},
			},
		},
		Loops: []Loop{
			{
				ID:         "auth",
				Reviewer:   "r1",
				Fixer:      "w1",
				Rounds:     2,
				Focus:      "timeout handling and error paths",
				Pass:       "Verdict: PASS",
				Paths:      []string{"apps/api/**"},
				Deps:       []string{"recon"},
				ReviewGoal: "Review the timeout fix. Cite file:line.",
				FixGoal:    "Fix what the review found.",
			},
		},
	}
}

func decodeKDLOK(t *testing.T, src string) Plan {
	t.Helper()
	p, findings, err := DecodeKDL([]byte(src))
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if len(findings) > 0 {
		t.Fatalf("unexpected findings: %v", findings)
	}
	return p
}

func TestDecodeKDLFullFixture(t *testing.T) {
	got := decodeKDLOK(t, kdlPlan)
	if want := kdlPlanModel(); !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded plan differs\n got: %#v\nwant: %#v", got, want)
	}
}

// TestPairedKDLAndYAMLDecodeTheSamePlan is the spec's paired fixture: one plan
// in each format must give one model. It stays green until the converter lands,
// and it catches a field the KDL decoder gains or loses.
func TestPairedKDLAndYAMLDecodeTheSamePlan(t *testing.T) {
	yamlModel, yamlFindings := Decode([]byte(yamlPlan))
	if len(yamlFindings) > 0 {
		t.Fatalf("YAML decode failed: %v", yamlFindings)
	}
	kdlModel := decodeKDLOK(t, kdlPlan)
	if !reflect.DeepEqual(yamlModel, kdlModel) {
		t.Fatalf("the two formats decode differently\nYAML: %#v\n KDL: %#v", yamlModel, kdlModel)
	}
	if !reflect.DeepEqual(yamlModel, kdlPlanModel()) {
		t.Fatalf("the YAML fixture differs from the expected model\n got: %#v\nwant: %#v", yamlModel, kdlPlanModel())
	}
}

func TestDecodeKDLDepForms(t *testing.T) {
	const src = `encounter "x"
minion "s" {
    role "scout"
}
unit "one" {
    minion "s"
    goal "g"
}
unit "two" {
    minion "s"
    goal "g"
}
unit "four" {
    minion "s"
    goal "g"
}
unit "u" {
    minion "s"
    goal "g"
    deps "one" "two"
    deps {
        plan "../other/plan.kdl"
        unit "three"
    }
    deps "four"
}
`
	p := decodeKDLOK(t, src)
	want := []Dep{
		{Unit: "one"},
		{Unit: "two"},
		{Plan: "../other/plan.kdl", Unit: "three"},
		{Unit: "four"},
	}
	if got := p.Units[len(p.Units)-1].Deps; !reflect.DeepEqual(got, want) {
		t.Fatalf("deps differ\n got: %#v\nwant: %#v", got, want)
	}
}

func TestDecodeKDLPathsAppendAcrossRepeats(t *testing.T) {
	const src = `encounter "x"
minion "w1" {
    role "worker"
    worktree "wt"
}
unit "u" {
    minion "w1"
    paths "a" "b"
    paths "c"
    goal "g"
}
`
	p := decodeKDLOK(t, src)
	if want := []string{"a", "b", "c"}; !reflect.DeepEqual(p.Units[0].Paths, want) {
		t.Fatalf("paths: got %#v, want %#v", p.Units[0].Paths, want)
	}
}

func TestDecodeKDLSplit(t *testing.T) {
	const src = `encounter "x"
split "down"
minion "w1" {
    role "worker"
    worktree "w1"
}
minion "w2" {
    role "worker"
    worktree "w2"
}
unit "fanout" {
    split {
        role "worker"
        count 2
    }
    paths "apps/*"
    goal "g"
}
`
	p := decodeKDLOK(t, src)
	if p.Split != "down" {
		t.Fatalf("plan split: got %q, want down", p.Split)
	}
	if want := (&Split{Role: "worker", Count: 2}); !reflect.DeepEqual(p.Units[0].Split, want) {
		t.Fatalf("unit split: got %#v, want %#v", p.Units[0].Split, want)
	}
}

func TestDecodeKDLHarness(t *testing.T) {
	const src = `encounter "x"
harness "sin"
minion "w1" {
    role "worker"
    worktree "w1"
}
`
	if p := decodeKDLOK(t, src); p.Harness != HarnessSin {
		t.Fatalf("harness: got %q, want %q", p.Harness, HarnessSin)
	}
}

// A plan that names no harness runs in pi. The field stays empty so detection
// can tell an explicit pi from an absent one, and the default is what the
// launcher reads.
func TestDecodeKDLHarnessDefaultsToPi(t *testing.T) {
	const src = `encounter "x"
minion "s" {
    role "scout"
}
`
	p := decodeKDLOK(t, src)
	if p.Harness != "" {
		t.Fatalf("harness: got %q, want empty", p.Harness)
	}
	if got := p.HarnessOrDefault(); got != HarnessPi {
		t.Fatalf("harness default: got %q, want %q", got, HarnessPi)
	}
}

func TestDecodeKDLLoop(t *testing.T) {
	const src = `encounter "x"
minion "w1" {
    role "worker"
    worktree "w1"
}
minion "r1" {
    role "reviewer"
    of "w1"
}
unit "recon" {
    minion "r1"
    goal "g"
    verdict "Verdict: PASS"
}
loop "gate" {
    reviewer "r1"
    fixer "w1"
    rounds 3
    focus "timeouts"
    accept "go test ./..."
    paths "apps/**" "lib/**"
    deps "recon"
    review-goal "Review it."
    fix-goal "Fix it."
}
`
	p := decodeKDLOK(t, src)
	want := Loop{
		ID:         "gate",
		Reviewer:   "r1",
		Fixer:      "w1",
		Rounds:     3,
		Focus:      "timeouts",
		Accept:     "go test ./...",
		Paths:      []string{"apps/**", "lib/**"},
		Deps:       []string{"recon"},
		ReviewGoal: "Review it.",
		FixGoal:    "Fix it.",
	}
	if !reflect.DeepEqual(p.Loops[0], want) {
		t.Fatalf("loop differs\n got: %#v\nwant: %#v", p.Loops[0], want)
	}
}

func TestDecodeKDLVersion(t *testing.T) {
	const plan = `encounter "x"
minion "s" {
    role "scout"
}
`
	// version is optional and defaults to 1.
	decodeKDLOK(t, plan)
	decodeKDLOK(t, "version 1\n"+plan)

	_, _, err := DecodeKDL([]byte("version 2\n" + plan))
	if err == nil {
		t.Fatal("a newer version should be refused")
	}
	if !strings.Contains(err.Error(), "line 1:") || !strings.Contains(err.Error(), "version 2") {
		t.Fatalf("error should name the line and the version it saw: %v", err)
	}
}

func TestDecodeKDLEmptyPlan(t *testing.T) {
	_, findings, err := DecodeKDL(nil)
	if err != nil {
		t.Fatalf("an empty plan is a finding, as Decode gives one: %v", err)
	}
	wantCodes(t, findings, EParse)
	if findings[0].Message != "plan is empty" {
		t.Fatalf("message: got %q, want %q", findings[0].Message, "plan is empty")
	}
}

// TestDecodeKDLRunsTheSameChecks shows a KDL plan fails where the same plan in
// YAML fails: decode hands the model to the existing checks.
func TestDecodeKDLRunsTheSameChecks(t *testing.T) {
	const kdlSrc = `encounter "x"
minion "s" {
    role "scout"
}
unit "u" {
    minion "ghost"
    goal "g"
}
`
	const yamlSrc = `encounter: x
minions:
  - {id: s, role: scout}
units:
  - {id: u, minion: ghost, goal: g}
`
	yamlModel, yamlFindings := Decode([]byte(yamlSrc))
	if len(yamlFindings) > 0 {
		t.Fatalf("YAML decode failed: %v", yamlFindings)
	}
	want := Validate(yamlModel)
	if len(want) == 0 {
		t.Fatal("the fixture should fail the checks")
	}
	_, kdlFindings, err := DecodeKDL([]byte(kdlSrc))
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if got := codes(kdlFindings); !reflect.DeepEqual(got, codes(want)) {
		t.Fatalf("KDL findings differ from YAML\n got: %v\nwant: %v", got, codes(want))
	}
}

// TestDecodeKDLRefusals covers every declaration the decoder refuses. Each case
// names the line it broke.
func TestDecodeKDLRefusals(t *testing.T) {
	cases := []struct {
		name string
		src  string
		line int
		want string
	}{
		{
			name: "unknown top-level node",
			src:  "encounter \"x\"\nminon \"w1\"\n",
			line: 2,
			want: "minon",
		},
		{
			name: "the unknown node message lists the plan header fields",
			src:  "minon \"w1\"\n",
			line: 1,
			want: "harness",
		},
		{
			name: "unknown field on a unit",
			src:  "unit \"u\" {\n    goal \"g\"\n    nope \"x\"\n}\n",
			line: 3,
			want: "nope",
		},
		{
			name: "unknown field on a minion",
			src:  "minion \"w1\" {\n    rol \"worker\"\n}\n",
			line: 2,
			want: "rol",
		},
		{
			name: "unknown field on a loop",
			src:  "loop \"l\" {\n    reviewer \"r1\"\n    fixr \"w1\"\n}\n",
			line: 3,
			want: "fixr",
		},
		{
			name: "a field with no value",
			src:  "unit \"u\" {\n    goal\n}\n",
			line: 2,
			want: "needs one value",
		},
		{
			name: "a field with a repeated value",
			src:  "unit \"u\" {\n    goal \"a\" \"b\"\n}\n",
			line: 2,
			want: "needs one value",
		},
		{
			name: "a scalar repeated",
			src:  "unit \"u\" {\n    goal \"a\"\n    goal \"b\"\n}\n",
			line: 3,
			want: "twice",
		},
		{
			name: "a top-level scalar repeated",
			src:  "encounter \"x\"\nencounter \"y\"\n",
			line: 2,
			want: "twice",
		},
		{
			name: "a value where split expects a block",
			src:  "unit \"u\" {\n    split \"worker\"\n}\n",
			line: 2,
			want: "takes a block",
		},
		{
			name: "a block where a scalar expects a value",
			src:  "unit \"u\" {\n    goal \"g\" {\n        note \"x\"\n    }\n}\n",
			line: 2,
			want: "takes no block",
		},
		{
			name: "a minion with no id",
			src:  "minion {\n    role \"worker\"\n}\n",
			line: 1,
			want: "needs one id",
		},
		{
			name: "a unit with two ids",
			src:  "unit \"a\" \"b\" {\n    goal \"g\"\n}\n",
			line: 1,
			want: "needs one id",
		},
		{
			name: "a block where paths expects values",
			src:  "unit \"u\" {\n    paths {\n        goal \"x\"\n    }\n}\n",
			line: 2,
			want: "takes values",
		},
		{
			name: "a deps block with no unit",
			src:  "unit \"u\" {\n    deps {\n        plan \"p.kdl\"\n    }\n}\n",
			line: 2,
			want: "names no unit",
		},
		{
			name: "a deps block with no plan",
			src:  "unit \"u\" {\n    deps {\n        unit \"x\"\n    }\n}\n",
			line: 2,
			want: "names no plan",
		},
		{
			name: "an unknown deps key",
			src:  "unit \"u\" {\n    deps {\n        plan \"p.kdl\"\n        paln \"q\"\n        unit \"x\"\n    }\n}\n",
			line: 4,
			want: "paln",
		},
		{
			name: "a dep key repeated",
			src:  "unit \"u\" {\n    deps {\n        plan \"p.kdl\"\n        plan \"q.kdl\"\n        unit \"x\"\n    }\n}\n",
			line: 4,
			want: "twice",
		},
		{
			name: "a dep that names no unit",
			src:  "unit \"u\" {\n    deps \"\"\n}\n",
			line: 2,
			want: "names no unit",
		},
		{
			name: "a number that is not a number",
			src:  "encounter \"x\"\nconcurrency \"three\"\n",
			line: 2,
			want: "not a number",
		},
		{
			name: "a newer plan version",
			src:  "version 2\nencounter \"x\"\n",
			line: 1,
			want: "version 2",
		},
		{
			name: "a version below the schema",
			src:  "version 0\nencounter \"x\"\n",
			line: 1,
			want: "version 0",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := DecodeKDL([]byte(c.src))
			if err == nil {
				t.Fatal("want an error, got none")
			}
			if at := fmt.Sprintf("line %d:", c.line); !strings.Contains(err.Error(), at) {
				t.Fatalf("error should name %s: %v", at, err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error should name %q: %v", c.want, err)
			}
		})
	}
}

// A YAML plan that names a harness converts to the same node in KDL, so the
// field survives the move to plan.kdl.
func TestConvertCarriesHarness(t *testing.T) {
	const src = `encounter: enc
harness: sin
minions:
  - {id: w1, role: worker, worktree: w1}
units:
  - id: A
    minion: w1
    paths: [src/**]
    goal: Do the thing.
`
	kdlPath, err := Convert(writeConvertFixture(t, src))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(kdlPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `harness "sin"`) {
		t.Fatalf("the converted plan has no harness node:\n%s", data)
	}
	p, findings, err := DecodeFile(kdlPath)
	if err != nil || len(findings) > 0 {
		t.Fatalf("the converted plan does not read: %v %v", err, findings)
	}
	if p.Harness != HarnessSin {
		t.Fatalf("harness: got %q, want %q", p.Harness, HarnessSin)
	}
}
