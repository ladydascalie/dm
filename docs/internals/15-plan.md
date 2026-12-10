# The plan

A plan is one KDL file that a command reads to dispatch work. Read this page to
change the plan schema, the reader, the converter or the editor.

## The model

A plan decodes into `Plan` (`internal/plan/plan.go#Plan`). The model holds the
encounter, its checkout, its base branch, its sidebar group, its concurrency,
and its lists. A `Minion` names one agent, a `Unit` names one change, a `Dep`
names one unit a unit waits on, and a `Loop` names one review and fix cycle.
`Split` names the fan-out a unit declares
(`internal/plan/plan.go#Split`).

The model carries no format. `internal/plan` imports `internal/kdl` for the
bytes and `gopkg.in/yaml.v3` for the converter only.

## The header

The top-level nodes name the encounter: `version`, `encounter`, `repo`, `base`,
`project`, `concurrency`, `split` and `harness`. `split` picks the direction a
role's panes grow. `harness` names the agent binary every lane runs, and it is
`pi` or `sin`. An explicit `harness` node wins; with no node the run uses the
harness it was started in, and falls back to pi when nothing names one
(`internal/dispatch/detect.go#runHarness`). A plan-level field covers every
lane: one encounter is one harness. `checkPlanHeader` refuses any other value
with `E_UNKNOWN_HARNESS`, and the finding names the two it accepts
(`internal/plan/check.go#EUnknownHarness`).

## The decoder

`DecodeKDL` maps KDL nodes onto the model (`internal/plan/kdl.go#DecodeKDL`).
The node name carries the list item, and the node's children are its fields. A
scalar field appears once. `paths` and `deps` append across repeats. A
`deps "unit"` node is a local dep and a `deps { plan; unit }` block names
another plan.

The decoder refuses an unknown node or field, a missing value, a repeated
scalar, and a value where a block belongs. Every refusal names the line. The
`version` node defaults to 1, and the decoder refuses another version.

The decoder runs the semantic checks after it reads the model
(`internal/plan/kdl.go#DecodeKDL`, `internal/plan/check.go#Validate`). A KDL
plan therefore fails where the same YAML plan fails.

## Reading a plan

`Resolve` is the one path rule (`internal/plan/convert.go#Resolve`). A `.kdl`
path is the plan. A `.yaml` or `.yml` path converts first. A directory, or a
path with no extension, resolves to `plan.kdl` then `plan.yaml`. A directory
with both formats is refused, naming both files.

`DecodeFile` picks the reader by extension (`internal/plan/plan.go#DecodeFile`).
`LoadPlan` is the path every command takes: it resolves, decodes, validates,
checks cross-plan deps, and expands loops (`internal/plan/loop.go#LoadPlan`).

Discovery names an encounter without converting it
(`internal/plan/paths.go#DiscoverPlans`). A command that acts on the plan
converts it. `DefaultPlan` walks up from the working directory to the nearest
`.dungeon` plan (`internal/plan/paths.go#DefaultPlan`).

A cross-plan dep resolves through `ResolveDepPlan`
(`internal/plan/check_deps.go#ResolveDepPlan`). A `.yaml` dep finds the `.kdl`
beside it. A directory or extensionless dep resolves to `plan.kdl` then
`plan.yaml`.

## The converter

`Convert` reads the YAML document with `yaml.Node`, so comments survive
(`internal/plan/convert.go#Convert`). It decodes and validates the model first.
A refused model stays YAML, and the finding names the line.

The writer renders from the YAML tree, node by node
(`internal/plan/convert.go#renderKDLPlan`). A YAML comment above a node goes
above it in KDL. A comment beside a node stays on its line. YAML spells a
comment with `#` and KDL with `//`, so the writer translates the marker and
keeps the text (`internal/plan/convert.go#commentLines`).

Every value goes through one writer (`internal/kdl/render.go#RenderValue`), the
same writer an edit renders through. A prose goal, focus, pass, review-goal or
fix-goal converts as a `"""` block, so the KDL reads as prose instead of a line
of `\n` escapes.

The writer refuses an anchor or an alias. It refuses a comment it cannot place,
such as a comment on one item of a list that KDL writes on one line.

The conversion decodes its own output and compares the two models. A mismatch
refuses the conversion.

`movePlan` writes a temp file beside the target, renames it, and removes the
YAML (`internal/plan/convert.go#movePlan`). It moves the state hash on one
condition: `state.json` records the YAML file's hash. A hash that already
differs names a real edit, and it stays
(`internal/plan/plan.go#HashPlan`).

The whole move holds the plan lock
(`internal/plan/lock_unix.go#Acquire`). A second reader waits for no lock: it
reads the YAML when the lock is held. `LockPath` puts the lock beside the state
(`internal/plan/lock_unix.go#LockPath`).

The state, the briefs, the reports and the sessions sit beside the plan and do
not depend on its extension (`internal/plan/state.go#StatePath`).

## The bytes

`internal/kdl` is the shared reader. `Token` carries its own byte offsets
(`internal/kdl/kdl.go#Token.Offset`, `internal/kdl/kdl.go#Token.End`). `Node`
carries `Start` and `End`, from its name to the last byte of its own code
(`internal/kdl/parse.go#Node.Start`, `internal/kdl/parse.go#Node.End`). A
comment after the node stays outside the span.

`Render` writes a subtree with four spaces per level and every value quoted
(`internal/kdl/render.go#Render`). The editor pairs it with `Parse`: the
rendered node replaces the span the parsed node came from
(`internal/kdl/parse.go#Parse`).

## The editor

`editScalar` replaces one node's span (`internal/dungeon/edit.go#editScalar`).
An empty value removes the node's line. A missing field is inserted after the
last sibling. An edit keeps the comment above the node and the comment beside
it.

`editList` rewrites the span of a list block
(`internal/dungeon/edit.go#editList`). A comment inside that block sits in the
span, so the edit loses it.

The list arithmetic is written once. `listEditor` reads a field's values and
writes them back (`internal/dungeon/dependency.go#listEditor`). `pathsEditor`
writes one node with many values. `depsEditor` writes local deps on one line and
each cross-plan dep as a block.

The editor resolves the plan before it reads the bytes
(`internal/dungeon/edit.go#editCmd`). A YAML plan converts first, so the editor
only ever sees KDL.

## Where a change goes

| change | lands in |
| --- | --- |
| a plan field | the decoder (`internal/plan/kdl.go`) and the writer (`internal/plan/convert.go`) |
| a semantic rule | `internal/plan/check.go` |
| a path rule | `Resolve` (`internal/plan/convert.go#Resolve`) |
| the state hash | `movePlan` (`internal/plan/convert.go#movePlan`) |
| a byte span or the writer | `internal/kdl` |
| an edit operation | `internal/dungeon/edit.go` and `internal/dungeon/dependency.go` |
