# Dev runs

`dm dev` records the commands you run, the worktree they run from and the ports
they hold. Read this page to start a run, list what is running and find who
holds a port.

## The problem

A dev server binds one port. A second checkout of the same app tries that port
and fails. The server you started by hand in another pane is invisible to an
agent that wants the same port.

The registry answers three questions:

- What runs, from which worktree?
- Which run holds this port?
- Which records describe a run that is gone?

## Start a run

Put `dm dev` in front of the command:

```sh
dm dev go run .
dm dev npm run dev
```

`dm dev` stays the parent of the command. It writes a record before the command
starts, and it removes the record when the command exits. It returns the
command's exit code, so the shell reads `dm dev` as the command.

Your keystrokes reach the command. The terminal sends `SIGINT` and `SIGQUIT` to
the command directly, and `dm dev` ignores its own copy. A `SIGTERM` or a
`SIGHUP` from outside the terminal goes on to the command.

A command whose first word is `ls`, `port`, `rm`, `tasks`, `up`, `down` or
`help` needs the escape:

```sh
dm dev -- ls
```

The record carries `DM_SESSION` and `DM_PANE` from the environment. The
registry needs no server, because the records are files under the state root.

## Start a run on the shelf

```sh
dm dev --shelf go run .
```

The command runs in its own pane, already on the shelf: the layout does not
change, the pane sits in no window, and the run registers the way any other run
does. The verb prints the new pane id, the way `dm split` does:

```sh
$ dm dev --shelf go run .
w1p7
```

Read the run with `dm read w1p7`. `dm list` marks the row as shelved, and the
shelf float shows the pane when you want to watch it.

The pane is named `<folder>: <command>`, so the shelf chip and the rail row say
which run it is instead of `w1p7`. The folder is the directory's base name. A
name over 128 bytes is cut on a rune boundary, so the server never refuses a
command that is legal to run.

Add `--group <name>` after `--shelf` and the pane joins that shelf group. The
sidebar draws one subheader per group with its member count, and a folded group
keeps its subheader while hiding its rows. Without the flag the pane joins the
default group, whose subheader appears only once a named group exists, so a
shelf with no group reads as it always did.

```sh
dm dev --shelf --group sin go run .
```

The shelf is a session surface. `--shelf` needs `DM_SESSION` and `DM_PANE` and
refuses outside a pane: there is no session to split in and no pane to split.
`--shelf` with no command is an error, and so are `--group` and `--owner` with no
value. An explicit `--` after the flags is the escape, so a command whose first
word is `--shelf`, `--group` or `--owner` still starts.

Add `--owner <value>` and the pane carries that mark. dm stores the string and
echoes it: it does not read a meaning into it, so the vocabulary is the caller's.
sin writes one on every shelf pane it makes and reads it back on the next start
to close the panes whose owner is gone. A pane with no mark is never closed by
that sweep, because a sweep must not close what it cannot identify.

A close is the sweep working, not a fault, so it writes a `sweep` record and no
`fail` record. The transcript paints one dim line, `⤷ sweep: pane w1p4: closed,
the owner is dead: ...`, and the failure count a report prints never sees it. A
close that dm refuses is a real failure and still writes a `fail` record.

```sh
dm dev --shelf --owner "$mark" --group sin go run .
```

Blind spot: a shelved pane has no rect until the shelf opens it, so its PTY
starts at a default size. A dev server that reads its columns sees that default
until someone opens the shelf.

## A declared environment

A repo declares its dev tasks once in `.dm/dev.kdl`, and `dm dev up` starts one
from anywhere in that repo.

An ad hoc `dm dev --shelf <command>` runs a command you type. A declared task
runs in the same kind of pane. The file adds the name, the directory and the
readiness check. `dm dev up` waits for that readiness before it answers.
`dm dev down` finds the run again by name.

### The declaration

```kdl
default-task "dev"

task "dev" {
    cmd "npm run dev"
    cwd "."
    timeout "60s"
    ready { port 3000 }
    stop {
        signal "SIGTERM"
        timeout "5s"
    }
}
```

dm walks up from the working directory to the first `.dm/dev.kdl`. A task
therefore starts in the worktree you stand in. Every `cwd` is relative to the
directory that holds the file. The default `cwd` is that directory itself.

| the file holds | what it says |
| --- | --- |
| `default-task "<name>"` | the task `dm dev up` starts with no argument |
| `task "<name>" { ... }` | one declared command, with a block of the nodes below |
| `cmd "<text>"` | the command line, required |
| `cwd "<path>"` | the directory, relative to the file's repo directory, default `.` |
| `timeout "<duration>"` | the readiness budget, default `60s` |
| `ready { ... }` | the readiness check, one of the three below |
| `stop { signal "<name>" timeout "<duration>" }` | the signal and its grace, defaults `SIGTERM` and `5s` |

The command is shell text, so a pipeline and a variable behave the way they do
in your shell. A task name is unique in the file.

A bad declaration is an error that names the line. An unknown node, a duplicate
task, a value that will not parse and a task with no `cmd` all count.

### Readiness

| the `ready` block | dm waits for |
| --- | --- |
| `{ port 3000 }` | a TCP dial to loopback on that port |
| `{ port 3000 127.0.0.1 }` | a TCP dial to that host and port |
| `{ http "http://127.0.0.1:9999/ready" }` | a GET that answers below 500 |
| `{ delay "2s" }` | that much time to pass |
| absent | nothing, because the pane's start is the answer |

`dm dev up` checks every 250ms until `timeout` runs out.

### List the tasks

```sh
dm dev tasks
dm dev tasks --json
```

| column | what it shows |
| --- | --- |
| `TASK` | the declared name |
| `STATE` | `-` with no run, `starting` with a run that has not answered, `running` with a run that has |
| `READY` | the declared check, `pane` when the file declares none |
| `PANE` | the live run's pane, `-` with no run |
| `PORTS` | the ports the live run holds |
| `CMD` | the declared command line |

`dm dev tasks` reads the declaration the working directory sits under. A repo
with no declaration is an error that names `.dm/dev.kdl`.

### Start a task

```sh
dm dev up
dm dev up api
dm dev up api --no-wait
```

`dm dev up` picks the task from the argument, else `default-task`, else the one
task called `dev`. With none of those it refuses and lists the file's tasks.

The task runs in a shelf pane, so the layout does not change. The verb prints
the pane id and what answered:

```sh
$ dm dev up
w1p7
ready: tcp 127.0.0.1:3000
```

`--no-wait` returns as soon as the pane exists. A wait that runs out of budget
leaves the run alive, prints the pane id, and exits 1. A run whose record
disappears before it is ready ends the wait, and the error says the run exited.

`--json` prints one object, with `task`, `cmd`, `cwd`, `pane` and `answer`.

The pane is named `<task>: <cmd>`, so the shelf chip says which task it runs.
The start is a session surface, so it needs `DM_SESSION` and `DM_PANE` the way
`--shelf` does.

### Refusals

| the situation | what happens |
| --- | --- |
| this worktree already runs the task | the start is refused, and the refusal names the live pane |
| a live run in another worktree holds the port | the start is refused, and the refusal names that run's pane and worktree |
| a raw process holds the port | the start is refused, and the refusal names the pid |

The port refusals apply to a task that declares `ready { port ... }`. dm never
kills a holder. Stop it yourself, or declare another port.

### Stop a task

```sh
dm dev down
dm dev down api
```

`dm dev down` picks the task the way `up` does. It matches the live record on
repo, worktree and task, so it never ends another worktree's run.

It closes the run's pane, and the pane ends its process group. When the session
does not answer, it signals the recorded tree with the declared signal. It waits
the grace, then kills what is left. It returns once the record's lock is free.

```sh
$ dm dev down
stopped dev (pane w1p7)
```

A task with no live run prints one line and exits 0. One with no declaration is
an error that names `.dm/dev.kdl`.

## List the runs

```sh
dm dev ls
dm dev ls --live
dm dev ls --json
```

`dm dev ls` prints a table, sorted by repo and then by start time.

| column | what it shows |
| --- | --- |
| `PID` | the command's process id, the one you kill |
| `LIVE` | `yes` while the run holds its lock, `no` when the run is gone |
| `TASK` | the declared task, `-` for an ad hoc run |
| `PORTS` | the listening ports, `?` when the platform cannot answer, `-` when the run holds none |
| `REPO` | the main checkout's top level |
| `WORKTREE` | the linked worktree, `-` in the main checkout |
| `BRANCH` | the checked out branch, `-` on a detached HEAD |
| `COMMAND` | the command line you typed |

The lock is the truth. A record whose process died holds no lock, so `LIVE`
reads `no` even though the file is still there. The file is a claim, and the
lock decides.

`--live` hides the stale rows. `--json` prints one array, with one object per
record. Its `ports` value is `null` when the platform cannot read sockets, and
`[]` when the run holds none. A zero is a fact and an unknown is not. Its `task`
key names the declared task, and stays empty for an ad hoc run.

## Watch the runs

```sh
dm dev fleet
dm dev fleet --once
```

`dm dev fleet` opens a read-only view over the registry, the way `dm plan fleet`
opens one over the encounters. The rows come in two bands, LIVE then STALE,
each sorted by repo and then by start time. One row shows the state, the pid,
the ports the run holds now, the repo, the worktree, the branch and the command.
A record the registry cannot read prints as `broken` with its error on the row.

The selected run's pane sits under the rows, headed by the pane id and whether
the run is live. A pane that cannot be read prints its error under that header,
and the rows stay where they are: a dead run must never read as no run. Without
a session the rows still paint and the preview says the session is missing.

The view never writes: it does not pop, shelve, kill or rename anything. The
keys are the ones `dm plan fleet` already taught:

| key | what it does |
| --- | --- |
| `j` `k` or the arrows | move down and up |
| `g` `G` | first and last row |
| `enter` or `d` | open the detail card: every field, then the preview |
| `esc` | close the card, never quit |
| `space` | open the action box |
| `space f` | focus the run's pane; a shelved pane becomes the shelf's active member, so `prefix F` then shows it |
| `space c` | copy the pane id through the terminal |
| `q` or `ctrl+c` | quit |

`--interval D` sets how often the rows and the preview are re-read, one second
by default. `--once` prints one frame and exits, with no loop, and a pipe gets
the same one plain-text frame. There is no `--json`: `dm dev ls --json` is that
surface.

## Name a port

```sh
dm dev port 3000
dm dev port 3000 --json
dm dev port 3000 --check
```

`dm dev port` reads the listening socket. A server that binds a port its command
line never named still answers.

It names the registered run whose process tree holds the socket. When no record
owns the port, it names the raw process: pid, command line, cwd, and the repo and
worktree that cwd belongs to. That is the answer for a server you started by
hand.

`--check` turns the question into a test. It exits 1 when the port is held and 0
when the port is free:

```sh
if dm dev port 3000 --check; then
  echo 'port 3000 is free'
fi
```

Check again after a build. A run can bind its port late, so an early free answer
is not a promise.

## Drop stale records

```sh
dm dev rm --stale
```

`dm dev rm` requires `--stale`. It removes every record whose lock is free, and
prints each one. It never removes a live record.

## The record

The registry lives in `dev/` under the state root. Each run writes one file
named for the pid of the `dm dev` process, which is the supervisor. The path is
`dev/<supervisor pid>.json`. The file is mode 0600 and the directory 0700.

| field | what it holds |
| --- | --- |
| `pid` | the command's process id |
| `repo` | the main checkout's top level |
| `worktree` | the linked worktree, empty in the main checkout |
| `branch` | the checked out branch, empty on a detached HEAD |
| `cwd` | the directory the command runs in |
| `command` | the command line, joined with spaces |
| `argv` | the command and its arguments as separate words |
| `started` | the start time in UTC |
| `session` | `DM_SESSION` when the command started |
| `pane` | `DM_PANE` when the command started |
| `task` | the declared task the run belongs to, empty for an ad hoc run |

The record stores no liveness and no ports. Both change while the command runs,
so `dm dev ls` reads them when you ask.

## Linux only

Port evidence comes from `/proc`. Linux answers with the listening sockets of
the run's process tree. Any other platform answers unknown, and the table prints
`?`.

`dm dev port` refuses to answer where it cannot read sockets. A held port never
reads free on such a platform. Liveness works on any unix, because a file lock
carries it.

## What it does not do

Registration is observational. `dm dev <command>` does not reserve a port and
does not refuse a second run. Two worktrees of one repo can both run, and
`dm dev ls` says who was there first. A declared task is the one exception:
`dm dev up` refuses a duplicate run and a held port, as the section above says.

A run started without `dm dev` is invisible to `dm dev ls`. `dm dev port` names
it.

## Tests

One suite runs at a time per machine. `make test` takes an exclusive lock on
`$DM_STATE/test.lock` before it starts, so two panes running the suite cannot
overlap: a second run waits, prints one line naming the holder (its pid, how
long it has held the lock and its command) and takes the lock when the first
run lets go. `TEST_LOCK_WAIT=0` refuses instead, naming the holder and saying
how to wait. The wait is bounded at ten minutes, and a holder that dies has its
lock dropped by the kernel, so a killed run cannot wedge the box. A script that
runs the suite takes the same lock with `scripts/test-lock.sh <command>`.

The wrapper runs your command as a child so its daemons do not inherit the
lock. That means a `kill -9` on the wrapper's own pid frees the lock while the
command keeps running, so the wrapper records the child's pid and start time in
the holder line and the next run refuses, naming the orphan to kill, until it
is gone. A finished run clears the child from the line, so only a run that was
killed leaves one behind. A `kill -TERM` or a Ctrl-C forwards to the command,
so use that instead of `kill -9`.

There is a few-millisecond gap between the wrapper starting its child and
recording it. A `kill -9` in that gap cannot say whether a command was started,
so the wrapper writes a provisional holder line first and the next run fails
closed on it: it refuses, names the dead wrapper and the time, and tells you to
look for a child started then with `ps -eo pid,ppid,lstart,args`. It cannot say
for certain; if nothing matches, remove `$DM_STATE/test.lock` and run again. A
clean run, including one that exits non-zero or is killed with `kill -TERM`,
never leaves that provisional line, so this refusal only follows a `kill -9`.

`make test` is also capped at `TEST_PARALLEL` (2 by default): `go test -p
$(TEST_PARALLEL) -parallel $(TEST_PARALLEL)`, so a run leaves the machine
usable instead of taking every core. Raise it when you want speed over comfort,
with `make test TEST_PARALLEL=16` to opt back out. The blackbox package builds
dm once per run and hard links that one build into each harness, so 114
harnesses cost one build and one 40 MB inode rather than 114 copies.

Every suite run goes through `scripts/test-scope.sh`, which puts the whole run
inside a systemd scope: `scripts/test-scope.sh go test ./internal/sin/`. Three
knobs come from the environment, so a heavy run widens them without editing a
file: `DM_TEST_CPUS` (the cpuset, default `0-3`), `DM_TEST_MEM` (the memory
cap, default `1G`) and `DM_TEST_QUOTA` (the CPU quota, default `50%`). The
cgroup is what bounds the run, not the Go flags: `-p` and `-parallel` cap the
tests `go test` schedules but not the `go build` processes each test starts,
and on this kernel `CPUQuota` does not bind at all because sched_ext with
scx_lavd is loaded, so the cpuset is the knob that holds.

## Where the rest is

- [Durability](durability.md) explains the state root and what survives in it.
- [Scripting](scripting.md) explains how a script or an agent drives dm.
- [Plan](plan.md) explains how a parent splits work across worker agents.
- [Dev registry](../internals/14-dev.md) explains how the code keeps the record.
- `dm man` carries every flag. `dm llms` carries the same surface for an agent.
