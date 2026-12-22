package dungeon

import (
	"dm/internal/plan"
	"fmt"
	"io"
)

// usage is the contract in one page: every verb, its flags and its exit codes.
func usage(w io.Writer) {
	fmt.Fprint(w, `dm plan — a plan that dispatches

  dungeon <verb> is still the same command: it is an alias for dm plan <verb>.

  dm plan init   [--dir path] [--encounter name] [--base branch] [--force]
      Write a starter .dungeon/plan.kdl, and a .dungeon/.gitignore that keeps
      the run out of git while the plan stays in it.

  dm plan check  [--json] [--plan path] [path]
      Validate a plan. Exit 0 clean, 1 findings, 2 unreadable.

  dm plan status [--json] [--plan path] [--state path]
      Who is working, who is not, and which pane they are in.

  dm plan set unit   <id> <status> [--note text]
  dm plan set minion <id> <status> [--note text]
      Record a change. Unit statuses: blocked, failed, working, planned,
      unproven, rejected, done, canceled.
      Minion statuses: spawned, busy, waiting, lost, absent.

  dm plan edit unit <id>   [--minion m] [--goal text] [--accept cmd]
                           [--verdict line] [--paths-add glob]...
                           [--deps-add id|plan#unit]...
  dm plan edit minion <id> [--role r] [--tools list] [--of id] [--worktree name]
      Change the plan without hand-editing the file. An empty value deletes the
      field. --paths-set and --deps-set replace a list; --paths-rm and
      --deps-rm remove an entry, and refuse one the unit never had. A dep is
      a bare id in this plan, or plan#unit for a unit in another plan, and
      --deps-add, --deps-set and --deps-rm all take either form. An add that
      changes nothing writes nothing. The edit is surgical: comments, blank
      lines and the rest of the file are untouched, and the diff is printed.
      Nothing is written unless the plan still parses and adds no finding.
      --dry-run shows the diff and writes nothing.

  dm plan link <unit> <url> | --clear
      Pin a pull request, review or any http(s) url to a unit. The view shows
      it and opens it with o, whatever the forge.

  dm plan attach <unit> <path>
      Keep a file with a unit: a brief, a report, a handoff note. It shows up
      in the detail pane of dm plan view.

  dm plan up     [--all [--only name]] [--no-dispatch] [--split right|down|left|up]
      Spawn a workspace, a tab per role and a pane per minion. Panes grow to the
      right by default, because tall and narrow beats short and wide; the plan's
      split: field or --split changes it. A writer gets its own worktree on
      its lane branch, ai/<encounter>/<minion>, because the ai/ prefix keeps
      commit signing off it. Worktrunk cuts it when wt is installed, plain git
      otherwise. Idempotent: a live minion is left alone.
      --all spawns every encounter under .dungeon, one workspace each, then runs
      one next --all round. --only names the encounters it means.
      The brief tells each lane to ping the dispatching pane when it stops.

  dm plan next   [--all [--only name]] [--timeout 30m] [--accept-timeout 10m] [--poll 2s]
                 [--dry-run] [--force]
      Settle the lanes that stopped, dispatch the units whose deps landed, and
      wait. The only path to done is the unit's accept command exiting 0.
      --all sweeps every encounter with one mux, one deadline and one poll, and
      prints one block per plan. A plan that does not validate is named and
      skipped, and the rest of the sweep still runs. --only names the
      encounters it means.
      A plan edited after dispatch is refused unless --force.

  dm plan land   [--all [--only name] [--branch name]] [--no-gate] [--plan path]
                 [--state path] [--force] [--accept-timeout 10m]
      Merge the done units into ai/<encounter>/integration in declaration order,
      then run each unit's accept command against the merged result. It never
      touches the base branch and never pushes.
      --all lands every encounter. When two or more plans merged something it
      cuts --branch (default ai/fleet/integration) from the base, merges each
      plan's integration branch in plan-path order, and runs every merged unit's
      accept against the combined tree. Every plan must share one repo root and
      one base. --only names the encounters it means.
      A plan edited after dispatch is refused unless --force. A done unit whose
      done nobody proved is refused too: land names the unit, the command that
      would prove it and --force, and cuts no branch. --all withholds the
      combined branch for that plan and keeps sweeping. --force lands the unit
      unproved.

  dm plan down   [--force] [--plan path] [--state path]
      Close the lanes and the encounter tab. A working lane is refused unless
      --force. The plan, the state, the briefs and the reports stay.

  dm plan clear  [--plan path] [--remove] [--remove-worktrees] [--dry-run]
      Delete the plan of every encounter whose units are all done or
      canceled and whose lanes are gone. The state, the briefs, the reports
      and the sessions stay, because they are the record of what was done;
      --remove deletes those too, including the run of a plan cleared
      earlier. --remove-worktrees deletes the lane worktrees and the
      ai/<encounter>/<minion> branches, which can hold work that never landed,
      so it is never implied. A directory goes only when it is empty, so a
      named encounter leaves nothing behind and the default one leaves
      .dungeon itself alone.

  dm plan view   [--once] [--interval 2s] [--plan path] [--state path]
      The live table. j/k move, g/G ends, d detail, space actions.
      Piped output and --once print one frame instead. With more than one
      encounter under .dungeon and no --plan, view opens a picker.

  dm plan fleet  [--once] [--json] [--interval 2s] [--all]
      Every encounter in one pane, with the selected lane's live output. Work
      in progress leads, then BLOCKED, READY, and the folded FAILED and
      SETTLED runs. Inside a section the unit that moved last leads. j/k move,
      enter detail, space actions, q quits, esc backs out. Piped output and
      --once print one frame instead.
      --all gathers every plan in the session, across repos. It reads the
      repository of every pane, folds a lane worktree into the plan it copies,
      and hides a plan with no unit working, blocked, ready or failed. A read
      that fails shows no plans, never the cwd's.

  dm plan export [-o path] [--plan path] [--state path] [--open]
      Write one self contained HTML page for an encounter: the plan, the run,
      the history, the briefs, the reports and the files attached to a unit.
      -o - writes it to stdout. The default is export.html beside the state,
      which survives the clear that deletes the plan. The page asks for
      nothing: no stylesheet, no font, no script, so it opens offline and
      from a folder nobody serves.

  dm plan rail
      rail is retired; dm owns the agent rail.

A lane refuses init, up, next and land. A spawned lane carries DM_ENCOUNTER,
DM_MINION and DM_UNIT, and a lane worktree is recognised from its branch and
the state that records it. A lane reports blocked, not a second plan.

The plan defaults to `+plan.DefaultPlanPath+`. Extra encounters live at
.dungeon/<name>/plan.kdl, each with its own state. A plan.yaml from before the
move is converted by the first command that reads it. With more than one,
view opens a picker and the other commands require --plan, or --all on up, next
and land to sweep every encounter. --only takes a name once or comma separated
to sweep only the encounters named: the plan's encounter: field, else the
directory holding the plan. It needs --all.

`)
}
