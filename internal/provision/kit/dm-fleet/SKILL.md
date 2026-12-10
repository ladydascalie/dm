---
name: dm-fleet
description: "Use when you run, supervise or fan out agents in dm's panes: choosing between a split, a new window and a plan graph, writing a brief a lane can finish alone, reading box wake-ups instead of polling a pane, and deciding when a lane is blocked, done or looping. Names the lane key lane/<encounter>/<minion>, DM_PANE and DM_SESSION, and the rule that a lane never commits."
---

# dm-fleet

You are one agent among other agents, each in a pane. This page carries the
judgement. It covers when to open a pane, how to brief the agent that works in
it, and how to read what it sends back. The mechanical half lives in `dm llms`:
ids, verbs, flags and JSON shapes.

A worker agent is one you start in a pane and supervise. The group of agents is
every worker agent you have running.

A plan graph is driven with `dm plan <verb>`. `dungeon <verb>` is the same
command under the old name.

## Inside dm

```sh
test -n "${DM_SESSION:-}"
```

A failed test means you are not inside dm. Say so and stop.

## Where you stand

`DM_SESSION` names the session. `DM_PANE` names your pane. A pane id is a window
id, then `p`, then a sequence: `w2p3`. The counter only moves forward, so a
closed id never comes back.

Read the tree. Never guess an id, and never copy an example id:

```sh
dm list --json | jq -r '.snapshot.all[] | [.id, .cwd, .agent, .status] | @tsv'
```

`dm status` prints the OSC 7501 state that the pane's agent reported. It is the
cheapest true fact about a worker agent, and reading it costs that agent no
turn.

## Before you run a server

A server binds one port, and another worktree may already hold it. Check the
registry before you start anything long-lived:

```sh
dm dev ls --json | jq -r '.[] | select(.live) | [.pid, (.ports // [] | join(",")), .worktree, .command] | @tsv'
```

A live row names a run you share the machine with. Start anything long-lived
in a shelf pane, because a foreground dev server never returns your tool call.

A repo that commits `.dm/dev.kdl` declares its dev tasks. Ask for one:

```sh
dm dev tasks                    # the declared tasks and their state
dm dev up                       # the default task, waits for its readiness
dm dev up api                   # a named task
dm dev up api --no-wait         # return as soon as the pane exists
```

`dm dev up` refuses a task this worktree already runs, and it refuses a port a
live run or a raw process holds. It names the holder and never kills it. End a
task you started with `dm dev down api`, which ends this worktree's run only.

Without a declaration, start the command yourself on the shelf:

```sh
dm dev --shelf npm run dev     # prints the pane id, returns at once
```

Keep the pane id. `dm dev ls --json` carries it as `pane`, so a later turn
reads the server's output with `dm read <pane>`. The grid stays as it was,
and the registry keeps the run's repo, worktree and ports.

A command whose result you need runs in the foreground, without `--shelf`: it
returns the command's own exit code.

```sh
dm dev go test ./...
```

Before you kill a process because a port is taken, ask who holds it:

```sh
dm dev port 3000
dm dev port 3000 --check
```

`--check` exits 1 when the port is held and 0 when it is free. A run that owns
the port belongs to another worker agent or to the operator. Do not kill it.
Pick another port, or ask the owner on the message log.

`ports` is `null` when the machine cannot report sockets. That is not the
same as a run that holds none. On such a machine, `dm dev port` refuses to
answer, so `--check` never reports a port free. Read the refusal as unknown,
then find the holder another way before you kill anything.

## Shape the work

Pick the smallest shape that holds the work. A split shares your window. A new
window holds its own layout. A plan graph is one graph of units, one worker per
unit, ordered by dependency. `dm plan init` writes a starter plan, `dm plan up`
spawns one pane per worker, and `dm plan next` settles and dispatches a round
until nothing is left to do.

| the work | shape | why |
| --- | --- | --- |
| One edit you can finish now | no pane | A pane is a context you then watch |
| Independent, blocks your next step, one command proves it | split a pane | You keep your screen and gain a second one |
| Another cwd, branch or repo, or a long build | new window | Separation, not width. One window per line of work |
| Order, review, a merge decision, or a bug that must be proved | plan graph | The graph holds the order and the proof |

Close calls:

- Split for width. Run `dm split <pane> --dir right` when you want both results
  in view at once.
- Open a window for separation. Run `dm new-window` when the work has its own
  branch or checkout. A worker agent on its own branch inside your window
  invites a stray write into the wrong pane.
- Open a plan graph when the work needs a second pass, a reviewer, or an order
  you cannot hold in your head. Two dependent chunks are a plan, not a fan-out.
- Every pane you open owes you a report. A pane without a definition of done
  burns tokens.

## Worth a worker agent

Open a worker agent only when all three hold:

1. You can name what finished looks like, and one command proves it.
2. The work touches no file you hold, and no file another worker agent holds.
3. You will read its report and its diff.

If one fails, do the work yourself. A worker agent whose output you rewrite line
by line is slower than the work, and it hides your own progress.

## The brief

The worker agent starts with your brief and nothing else. It does not remember
your conversation.

- Name the files it owns and the files it must not touch.
- Name the accept command and the report path.
- Give the path of every report and spec it needs. Do not make it search.
- One concern. If the goal needs an "and", write two briefs.

## The worker protocol

A plan is one graph of units, and a worker is one agent in it. The worker agent
talks on the message log, under the key `lane/<plan>/<worker>`. The key carries
the plan, because two plans may both run a worker called `w1`.

The three states that matter here:

| state | what it means | what you do |
| --- | --- | --- |
| `working` | alive and on it | Do not help it, and do not type into it. Typed text corrupts the turn |
| `blocked` | it cannot proceed without a decision | Decide now. The entry names the decision and what the worker agent already tried |
| `done` | the work is in the worktree and its accept command passed | Read the report path the entry names. Nothing else is proof |

An ask belongs to the operator, not to the parent. It moves their screen to
the asking pane and holds their keys until they answer. A decision the parent
can take goes on the message log. A worker agent that cannot proceed writes
`blocked` there. Reach for `dm_turn ask` only when the person must decide.

A worker agent never commits. It leaves uncommitted changes in its worktree and
hands over a report. The parent runs the accept command and reads the diff, then
commits on the worker's branch. A worker agent that commits has taken a decision
the parent owns.

A wake-up is not a verdict. A `done` entry means a worker agent stopped talking,
and not that the work is done. Settle the work yourself: run the accept command
and read the report. A summary that sounds finished is not evidence.

Read every report for three things: what changed, what it ran, and what it did
not do. A report that claims a test passed without the command and its exit code
states a claim, not a result.

## Read a worker agent

One look, one command, then decide.

```sh
dm wait w2p3 --timeout 60                            # the pane's command ended
dm msg wait --key lane/provision/w3 --timeout 60      # a message log entry arrived
```

Do not poll a pane with `dm read` in a loop. A sleep loop spends a turn per
tick. It also hides the thing you look for. That is a worker agent that repeats
the same command, re-reads the same file, or retries an accept that already
failed. Read the pane once per look, and compare it with the last look.

A timeout is a cue to look, not a failure. Check `dm status`, then read the pane
of every worker agent that still says `working`.

While a watch runs, do your own work: read reports, answer blocked worker
agents, split units. Do not idle on a long wait.

## The gate

Rounds is off by default. A turn runs until the model stops asking for tools or
the operator aborts it with esc, and no round question is asked, because nothing
invented a number the operator never set.

Setting `rounds N` in the lane's `config.kdl`, `SIN_ROUNDS=N`, or `--rounds N`
turns the question back on. The turn then runs N rounds; when the block is spent
and the model still wants a tool, the turn stops to ask instead of giving up
quietly. A Continue buys the same block again, so the next gate comes one block
later. All three refuse a value below 1, because a cap of zero would be a second
way to say no cap.

The token cap is separate and is also off by default. Set `turn limit` or
`SIN_TURN_LIMIT` to bound a turn's spend instead of its rounds.

The ask announces itself on the box under the lane's own key:
`gate/<encounter>/<minion>` when the pane carries `DM_ENCOUNTER` and
`DM_MINION`, `gate/<session>` when it carries neither.

```sh
dm msg list --prefix gate/ --json | jq -r '.entries[] | [.key, .msg, .body] | @tsv'
```

One line names the ask id and the decision: `a7: continue after 24 rounds,
$0.42 this turn`, where 24 is the cap the layer set. The body carries the pane,
the rounds, the allowance and the turn's cost, one per line. Read the body
before you decide, because the cost is the part the lane cannot judge for you.

Answer with the ask id, and the answer on stdin. Continue is option 0, Hand off
is option 1:

```sh
echo '{"items":[{"questionIndex":0,"optionIndexes":[0]}]}' | dm ask answer a7   # Continue
echo '{"items":[{"questionIndex":0,"optionIndexes":[1]}]}' | dm ask answer a7   # Hand off
echo '{"cancel":true}' | dm ask answer a7                                      # decline
```

`dm ask list` prints the open asks with their ids when you hold no line. The
ask and the box live in the lane's session, so add `-s <session>` when that
session is not yours.

What the lane does with each answer:

| answer | what the lane does |
| --- | --- |
| Continue | the allowance grows by one block, and the turn runs on |
| Hand off | one tool-less round writes what is done, what is left and the next step, then the turn ends as done with `turn closed at round N` |
| a cancel, an ask error, or five minutes of silence | the same handoff, because anything but Continue stops the turn |

Five minutes is the gate's own wait, and silence is the safe direction. An
answer that is late, unreadable or absent never lets a lane run unattended.

The policy is the operator's:

- Answer Continue when the unit is on its brief and the spend is ordinary.
- Hand off when the work is drifting, when the same tool call keeps failing, or
  when the decision is the operator's. In that last case, open your own ask to
  the operator and answer the gate with what they say.

The model's own ask tool questions are not on `gate/`. They belong to the
operator, and they are never the parent's to answer.

## Do not

- Do not commit a worker agent's work.
- Do not type into a worker agent that is `working`.
- Do not claim a worker agent passed without its accept output.
- Do not poll a pane with `dm read`.
- Do not build a pane id by hand.
- Do not keep a stuck worker agent alive to save face. Kill it, then write a
  fresh brief.
