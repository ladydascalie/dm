# Plan

`dm plan` splits one task into units, runs one worker agent per unit, and lands
the result. Read this page to write a plan, dispatch it, watch the graph and
merge what it proved.

A unit is one reviewable change. It names the worker agent, the paths that agent
may touch, and one command that proves the work. Units order themselves with
`deps`, so independent work runs at once.

You write the plan and read the graph. The worker agent in the pane writes the
unit. You never open a source file to make a unit pass.

## The plan file

A plan is one KDL file, `.dungeon/plan.kdl`, beside the work it describes. It
stays in git, so the split and the proof review like any other diff.

```sh
dm plan init     # write a starter .dungeon/plan.kdl
dm plan check    # refuse a plan that cannot dispatch
```

`dm plan init` also writes `.dungeon/.gitignore`, which keeps the run out of
git. It writes KDL only, and it refuses a `--plan` path ending `.yaml` or `.yml`.

The plan names its encounter, its base branch, its sidebar group and its
concurrency. Then it names the agents and the units. A lane's branch is
`ai/<encounter>/<minion>`, and the integration branch `land` merges onto is
`ai/<encounter>/integration`. The `ai/` prefix keeps commit signing off those
branches.

```kdl
version 1

encounter "auth-timeouts"    // names the lane and integration branches
repo "/abs/path/to/repo"
base "main"
project "auth"               // the sidebar group; defaults to the folder name
concurrency 2

minion "w1" {
    role "worker"
    worktree "w1"
}
minion "r1" {
    role "reviewer"
    of "w1"
}

unit "api-timeout" {
    minion "w1"
    paths "apps/api/**"              // every file this unit may touch
    goal """
        Make the read timeout injectable.
        Keep the default at 30 seconds.
        """
    accept "go test ./apps/api/..."  // exit 0 is the only proof
}

unit "review-api" {
    minion "r1"
    deps "api-timeout"
    verdict "Verdict: PASS"          // this report line proves the unit
}
```

The node name carries the list item, and a node's children are its fields. A
plan declares these top-level nodes:

| node | what it declares |
| --- | --- |
| `version` | the schema. `1` is the only version this dm reads. |
| `encounter` | the name. It names the branch: a lane is `ai/<encounter>/<minion>`, integration is `ai/<encounter>/integration`. |
| `repo` | the checkout the worktrees are cut from. |
| `base` | the branch the worktrees start from. |
| `project` | the sidebar group. It defaults to the folder name. |
| `concurrency` | how many units run at once. |
| `split` | the pane direction: `right`, `down`, `left` or `up`. |
| `minion` | one agent: `role`, `worktree`, `of`, `pane`, `tools`. |
| `unit` | one reviewable change. |
| `loop` | one review and fix cycle: `reviewer`, `fixer`, `rounds`, `focus`, `pass` or `accept`, `paths`, `deps`, `review-goal`, `fix-goal`. |

A unit names `minion`, `paths`, `deps`, `goal`, `accept`, `verdict` and an
optional `split { role "worker"; count 2 }`. The `paths` and `deps` nodes repeat,
and every value appends. A scalar field appears once.

A value with a newline, or longer than 100 bytes, is a multi-line string:
`"""` after the field's name, the text four spaces deeper than the field, and
the closing `"""` on a line of its own at the field's indent. Write a goal that
way and it reads as prose in the plan, the review and the diff.

The reader strips the whitespace the block's lines share, so do not indent the
first line deeper than the rest. A value that holds `"""` stays quoted, with
`\n` for each line break.

A dep names a unit in this plan, or a unit in another plan:

```kdl
unit "rates-screen" {
    minion "w2"
    paths "apps/web/**"
    deps "recon"
    deps {
        plan "../../api-core/.dungeon/billing-api/plan.kdl"
        unit "rates-endpoint"
    }
}
```

A relative plan path resolves against the directory of the plan that names it.
A dep naming a `.yaml` plan finds the `.kdl` beside it. A directory or a path
with no extension resolves to `plan.kdl` then `plan.yaml`.

`paths` is also the commit guard. A unit whose changed files leave its paths is
refused, and the note names the field to widen.

A unit with no `accept` and no `verdict` settles `unproven`. Nothing that
depends on it starts.

`dm plan edit` changes a field in place and keeps the comments around it. It
converts a YAML plan first, so it edits KDL only.

## YAML plans

A plan written before the move is YAML. The first command that reads it
converts it to `plan.kdl` and removes the YAML. The read prints one line naming
both files.

The conversion carries each comment above its node and at the end of its line.
It refuses three things: a plan that does not validate, an anchor or an alias,
and a comment it cannot place. The plan stays YAML until you fix it.

A converted plan changes the checkout. `plan.yaml` is gone and `plan.kdl` is a
new file, so commit the move.

The state hash moves with the bytes when `state.json` records the YAML file's
hash. An in-flight run does not read the conversion as an edit. A hash that
already differs names a real edit, and the conversion leaves it alone.

A directory holding both `plan.kdl` and `plan.yaml` is refused, naming both.
Delete one. The next read converts the other.

## The loop

| step | command | what happens |
| --- | --- | --- |
| write | `dm plan init` | a starter plan and its `.gitignore` |
| check | `dm plan check` | findings, or a clean plan |
| dispatch | `dm plan up` | a workspace and one pane per agent, then the first units start |
| round | `dm plan next` | it reads the units that stopped and dispatches the ready ones |
| watch | `dm plan view` | the live graph, in a pane beside the work |
| watch all | `dm plan fleet` | every encounter in one pane, with the selected lane's live output |
| land | `dm plan land` | it merges the done units, then re-runs every accept on the result |
| stop | `dm plan down` | it closes the workspace and keeps the run |
| read live | `dm web` | the fleet, one encounter and one unit as pages, refreshed |
| read after | `dm plan export` | one HTML page of the plan, the run and the files it left |

Run `dm plan next` until it says nothing to do. It is safe to run again.

`dm plan view` opens on the graph. Press `d` for one unit, `space` for the
actions, `space f` to jump to that unit's pane, and `space w` to open that
unit's worktree in `$EDITOR`.

`dm plan fleet` shows every encounter under the nearest `.dungeon` in one
pane. Add `--all` and it gathers every plan in the session, across repos: it
reads the repository of every pane, so a lane worktree in another checkout
folds into the plan it copies, and it hides a plan with no unit working,
blocked, ready or failed. A session it cannot read shows no plans, never the
working directory's.

`dm plan clear` retires a plan whose units are all done. Add `--remove` to
take its briefs and reports with it.

`dm plan <verb> --help` prints every flag for that verb. `dm man` carries the
whole set.

## Briefs and reports

`dm plan up` writes one brief per unit to `.dungeon/briefs/<unit>.md`. The
worker agent starts with that file and nothing else.

The brief names the paths the unit owns, the accept command, the report path and
the reports of its deps.

The worker agent writes `.dungeon/reports/<unit>.md` when it stops. It also
posts one entry to the session message log, under `lane/<plan>/<worker>`. The
report is the record. The entry is only a wake-up.

`dm plan next` runs the accept command in the unit's worktree and settles the
unit on the report and on that command. A done entry in the log is not a
verdict.

## Reading the plan in a browser

`dm web` serves the plan as a tab on the session page, under the same token. The
tab is the viewer: the chrome, the counts and the tab bar are the page's, and
the plan fills its own pane. It is not a separate page.

Every level still has an address, so a link can be handed over and a reload
lands where the reader stood:

| route | what it answers |
| --- | --- |
| `/plan/` | the fleet: one row per unit, band by band |
| `/plan/<project>/<encounter>/` | one encounter: its units by status, one line each |
| `/plan/<project>/<encounter>/<unit>/` | one unit: report, brief, history, files |

`<project>` is the plan's `project`, else the checkout's folder name. A link
inside the plan switches the view in place, so the tab bar never blinks and the
back gesture walks the plan. The fleet and the encounter views poll, so a status
moves as `dm plan next` writes it. A unit view is a record: it loads once and
holds still, so a reader can select the text.

A unit view links its lane's pane, so the plan and the transcript behind it are
one tap apart. That link opens the panes tab with the lane in it.

An encounter page draws two views, and the header switches between them. They
are the two `dm plan view` modes. `tree` is the default: one row per unit,
nested under the unit it unblocks, one rule per branch. `sections` is the table,
grouped by status, with the facts a tree row has no room for.

The tree is what a DAG can be without lying: a unit sits under its deepest
dependency, and a unit that waits on several carries a join marker naming how
many. Every unit appears once, so the shape is read by indentation, the same way
the terminal reads it. A unit that waits on another plan says so in its own row
and in its unit page.

Rows are read downwards, so the page is as tall as the plan is long and no wider
than its longest line: 60 units are 60 rows, whatever the font size, on a phone
as much as on a desk. A row is also an address: its anchor is the unit id, so
`/plan/<project>/<encounter>/#u-<unit>` opens the tree at that line and the unit
page's breadcrumb hands you back to it.

Each row carries the lane, the goal, a link to the unit
page, and on the right the sentence the terminal puts there: `needs you` for a
unit a person has to judge, `waits <unit>` for one that is only waiting, and the
status word otherwise.

One writer per encounter: a round holds the state in memory, so `next`, `up`,
`land`, `down`, `set`, `link`, `attach` and `clear` take the encounter's lock
first. A second run refuses at once and names the run that holds it. Reading
never waits.

The fleet scans the checkouts the session's panes work in, which is the rule
`dm plan fleet --all` uses. One scan answers every reader for two seconds, so
four open tabs cost one worktrunk call.

## The record

An encounter leaves a directory: the plan, the state, one brief and one report
per unit, and whatever `dm plan attach` kept beside a unit.

`dm plan export` turns that directory into one HTML page. The page carries the
units in status order, the history of each, and the briefs and reports as prose.
It asks for nothing: no stylesheet, no font, no script, so it opens from a
folder, from a laptop offline, and after the checkout is gone. Send it to
somebody who was not there; the live pages are for you.

```sh
dm plan export                 # .dungeon/export.html, beside the state
dm plan export -o report.html  # anywhere
dm plan export -o -            # the page on stdout
dm plan export --open          # write it, then open it
```

The page reads the record, not the session: a finished encounter has no live
agent to name. `dm plan clear` deletes the plan and keeps the state, the
briefs and the reports, so the page outlives the plan it renders.

## The commit rule

A worker agent leaves uncommitted changes in its worktree and writes its
report. The tool commits that worktree on the worker agent's branch when the
unit stops.

Read a report for three things: what changed, what it ran, and what it did not
do. A report that claims a test passed without its command and exit code states
a claim.

## The old name

`dungeon <verb>` is the old name for `dm plan <verb>`. The two spellings run
the same command, and the plan file keeps its `.dungeon/` folder.

## Where the rest is

- [Message log](message-log.md) explains the `lane/<plan>/<worker>` key.
- [Status](status.md) explains the state a worker agent reports.
- [Scripting](scripting.md) explains `dm exec`, for a script that drives a pane.
- `skills/dm-fleet/SKILL.md` carries the judgement a schema cannot.
