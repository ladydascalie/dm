# Dev registry

`dm dev` records a running command and the ports its process tree holds. A repo
also declares its dev tasks in one file, and the registry is what `dm dev up`
drives. Read this page to change the registry, the declaration, the supervisor
or the port evidence.

## The registry

`DirAt` names the registry directory: `dev` under the state root
(`internal/dev/record.go#DirAt`). `RecordName` names one run's file after the
supervisor's pid (`internal/dev/record.go#RecordName`).

`Create` makes the directory, opens the file and takes its lock
(`internal/dev/store.go#Create`). It writes the record and syncs the file before
it returns. The directory is mode 0700 and the file 0600.

`Record` carries the run (`internal/dev/record.go#Record`). `PID` is the
command's process, not the supervisor's (`internal/dev/record.go#Record.PID`).
`Repo` is the main checkout's top level (`internal/dev/record.go#Record.Repo`).
`Worktree` is the linked worktree and stays empty in the main checkout
(`internal/dev/record.go#Record.Worktree`). `Session` and `Pane` copy
`DM_SESSION` and `DM_PANE` (`internal/dev/record.go#Record.Session`,
`internal/dev/record.go#Record.Pane`). `Task` names the declared task the run
belongs to, and stays empty for an ad hoc run
(`internal/dev/record.go#Record.Task`).

`Identify` fills the git fields through `plan.GitRun`
(`internal/dev/identity.go#Identify`). It asks for the top level and the common
git directory, so a worktree reports the main checkout as its repo. A detached
HEAD leaves `Branch` empty (`internal/dev/identity.go#Identity`).

The registry needs no server. Every write is a file under the state root, so a
pane outside any live session still registers a run.

## Claim and truth

The record file is the claim. The flock on it is the truth.

`Lock` holds the open file, its path and its stat
(`internal/dev/lock_unix.go#Lock`). `claim` takes `LOCK_EX` without waiting and
reports a held file as `ErrLive` (`internal/dev/lock_unix.go#claim`,
`internal/dev/store.go#ErrLive`).

`held` probes a file and never creates it, so a listing leaves the registry as
it found it (`internal/dev/lock_unix.go#held`). `List` reads every file and
reports whether its lock is held (`internal/dev/store.go#List`). A malformed
file is named in `Entry.Err` and does not hide the others
(`internal/dev/store.go#Entry`, `internal/dev/store.go#readEntry`).

`Remove` refuses a held record (`internal/dev/store.go#Remove`). Unlinking a
held file leaves the lock on an inode no name reaches, and a second run could
then take the name. `Prune` removes every free record and returns what it
dropped (`internal/dev/store.go#Prune`).

`Create` retries when the path no longer names the locked file
(`internal/dev/lock_unix.go#Lock.ours`). A `Remove` between the open and the
lock can unlink the record the lock guards.

A platform without file locks refuses the registry with `ErrUnsupported`
(`internal/dev/lock_other.go#claim`). Without the lock there is no liveness
signal, so the package never guesses.

## The supervisor

`Run` stays the parent of the command (`internal/dev/run.go#Run`). It validates
the argv and looks up the program before it writes anything. A typo leaves the
registry untouched.

`Run` creates the record under the supervisor's pid, starts the child and fills
`PID` with the child's pid (`internal/dev/run.go#Run`). It writes that second
version with `Lock.Update` (`internal/dev/lock_unix.go#Lock.Update`). The child
inherits stdin, stdout, stderr and the environment, so the command sees the
caller's terminal.

A record lands before the child starts. A reader in that window sees `pid: 0` on
a record that reads live.

`Run` releases the lock and removes the record when the child ends.
`Lock.Release` never unlinks the file, because removing the record is
`Remove`'s job (`internal/dev/lock_unix.go#Lock.Release`).

When `Start` fails, the record stays with `pid: 0` and no lock. It reads stale,
and `Prune` drops it.

The supervisor tests drive a helper child
(`internal/dev/run_test.go#TestRunListsALiveRecordWhileTheChildRuns`).

## Signals and exit codes

`watchSignals` ignores `SIGINT` and `SIGQUIT`
(`internal/dev/signal_unix.go#watchSignals`). The terminal delivered both to the
child with the keystroke, so a handler here would signal it twice. It forwards
`SIGTERM` and `SIGHUP` to the child and lets the child decide.

`exitCode` reports the child's status (`internal/dev/run.go#exitCode`).
`signalledCode` returns 128 plus the signal that ended it, the number a shell
returns (`internal/dev/signal_unix.go#signalledCode`).

The CLI returns that code through `os.Exit` (`internal/cli/cli_dev.go#devRun`).
A run that never started is an error, and the CLI exits 1.

## Port evidence

`Ports` returns the sorted listening ports of a pid and its descendants
(`internal/dev/ports.go#Ports`). `Holders` returns every process holding one
port (`internal/dev/ports.go#Holders`, `internal/dev/ports.go#Holder`).

`listenInodes` reads `/proc/net/tcp` and `/proc/net/tcp6` and keeps the rows in
state `0A` (`internal/dev/ports.go#listenInodes`,
`internal/dev/ports.go#listenState`). It maps each socket inode to its port.

`readPorts` walks the pid tree through `/proc/<pid>/task/<pid>/children`
(`internal/dev/ports.go#readPorts`). It matches the `socket:[n]` links in
`/proc/<pid>/fd` against the listening inodes, then dedupes and sorts.

`readHolders` scans every numeric `/proc` entry for the port's inodes
(`internal/dev/ports.go#readHolders`). It fills each holder's pid, command line
and cwd.

`procRoot` names the mount point, and the readers take the root as a parameter
(`internal/dev/ports.go#procRoot`). Tests build a fake procfs under
`t.TempDir()` (`internal/dev/ports_test.go#TestReadPortsWalksChildrenAndSorts`).

An unreadable file or directory is skipped, never fatal. A missing table reports
unknown instead of an empty list. `ports.go` imports only the standard library
(`internal/dev/ports.go#package`), so the generated package graph stays current.

## The declaration

A repo declares its dev tasks in `.dm/dev.kdl` (`internal/devenv/parse.go#FilePath`).
`Load` walks up from the caller's directory to the first file and parses it
(`internal/devenv/load.go#Load`). `find` stops at the filesystem root and returns
`os.ErrNotExist` when no file is there (`internal/devenv/load.go#find`). A
rejected file comes back wrapped in its path and the line the reader refused.

`File` carries the default task's name and the tasks in file order
(`internal/devenv/devenv.go#File`). `Task` carries the name, the command line,
the directory, the readiness, the budget and the stop policy
(`internal/devenv/devenv.go#Task`).

`parse` reads the nodes and rejects every one the schema does not name
(`internal/devenv/parse.go#parse`). `parseTask` reads one task and fills the
settings it leaves out (`internal/devenv/parse.go#parseTask`). Four constants
hold the defaults, and one loader reads them
(`internal/devenv/devenv.go#defaultCwd`,
`internal/devenv/devenv.go#defaultTimeout`,
`internal/devenv/devenv.go#defaultSignal`,
`internal/devenv/devenv.go#defaultGrace`).

`resolveCwd` joins a relative directory with the repo directory that holds the
file (`internal/devenv/load.go#resolveCwd`). Every caller then starts the
command without joining again.

`Ready` names one check by `Kind` (`internal/devenv/devenv.go#Ready`). An
absent block leaves the kind empty, and the pane's start is the answer
(`internal/devenv/devenv.go#ReadyPane`). `Stop` holds the signal in its `SIG`
form and the grace (`internal/devenv/devenv.go#Stop`). `normalizeSignal` maps
TERM, INT, HUP, QUIT and KILL, with the prefix or without it and in any case,
to that one name (`internal/devenv/parse.go#normalizeSignal`).

`Task.Command` returns `["sh", "-c", cmd]` (`internal/devenv/devenv.go#Task.Command`).
The schema owns the shell decision, so no caller builds the argv. A command line
keeps its pipeline, its variables and its quoting.

`internal/devenv` sits in the domain layer (`internal/arch/arch.go#Layers`). It
reads the document through `internal/kdl`, a leaf package, and runs nothing.

## The KDL reader

`kdl.Parse` reads a document into `Node` values over the scanner the config
already uses (`internal/kdl/parse.go#Parse`, `internal/kdl/parse.go#Node`). A
node starts at an ident at the beginning of its line. The idents and strings on
that line are its values, and a brace opens its children
(`internal/kdl/parse.go#parser.node`).

A value that opens with `"""` is a multi-line string: the scanner takes its
bytes raw and applies KDL's dedent, so prose reads back as the line breaks it was
written with (`internal/kdl/kdl.go#dedent`).

The reader rejects a value on the line below its node and an ident that carries
`=` or `;` (`internal/kdl/parse.go#checkIdent`). This KDL has no attributes and
no separators, so a stray one is a mistake and never a value.

`kdl.Parse` is the shared document reader. The plan reads its KDL file through
the same package ([The plan](15-plan.md)). The plan model is
`internal/plan/plan.go#Plan`.

## The verbs

`Run` routes `dev` to `runDevVerb` (`internal/cli/cli.go#Run`). `runDevVerb`
reads the first word itself (`internal/cli/cli_dev.go#runDevVerb`). A leading
`--task <name>` is the pane's own form: it names the record's task and runs the
rest as the command. A known subverb goes to `devVerb`, and any other word goes
to `dev.Run` verbatim.

`devVerb` routes `tasks`, `up`, `down`, `ls`, `port` and `rm`
(`internal/cli/cli_dev.go#devVerb`).
`devListings` adds the port evidence when `ls` reads the records
(`internal/cli/cli_dev.go#devListings`). The JSON shape is `devListingJSON`
(`internal/cli/cli_dev.go#devListingJSON`).

`devPortRows` names the registered run whose tree holds the port
(`internal/cli/cli_dev.go#devPortRows`). It falls back to the raw holders when
no live record owns the port.

`devRm` requires `--stale` and prints each dropped record
(`internal/cli/cli_dev.go#devRm`).

`devTasks`, `devUp` and `devDown` are the declared-task verbs
(`internal/cli/cli_dev_tasks.go#devTasks`,
`internal/cli/cli_dev_tasks.go#devUp`,
`internal/cli/cli_dev_tasks.go#devDown`). `devTaskChoice` applies the choice
rule: the argument, then `default-task`, then the task called `dev`
(`internal/cli/cli_dev_tasks.go#devTaskChoice`).

`devRefuseUp` holds the two refusals, and `devRefusePort` reads the port
evidence behind the second one (`internal/cli/cli_dev_tasks.go#devRefuseUp`,
`internal/cli/cli_dev_tasks.go#devRefusePort`). Each refusal names its holder: a
duplicate names the live pane, and a held port names the run or the raw pid.

`devStartRun` sends the same shelf split `--shelf` sends, with the task's
directory as `wire.Msg.Cwd` and the pane's argv built from `Task.Command`
(`internal/cli/cli_dev_tasks.go#devStartRun`, `internal/wire/wire.go#Msg.Cwd`).
The argv starts with this binary under `dev --task`, so the pane's supervisor
writes the task into the record.

`devAwaitReady` polls `devProbe` every 250ms until the budget runs out
(`internal/cli/cli_dev_tasks.go#devAwaitReady`,
`internal/cli/cli_dev_tasks.go#devProbe`). A probe is a TCP dial, an HTTP GET
below 500, or a delay that has passed. The loop also reads the registry, so a
record that vanishes after it was seen ends the wait with the run named as
exited.

`devDown` finds the record on repo, worktree and task
(`internal/cli/cli_dev_tasks.go#devRunEntry`). `devStopRun` closes the run's
pane through the session, which ends the pane's process group
(`internal/cli/cli_dev_tasks.go#devStopRun`). A shelved pane refuses
`close-pane`, so `devCloseRun` asks for `pop-pane` first
(`internal/cli/cli_dev_tasks.go#devCloseRun`). When the session does not answer,
`dev.Stop` signals the recorded tree with the declared signal and the grace
(`internal/dev/stop_unix.go#Stop`). `dev.WaitFree` then waits for the lock, so
a stopped run reads stopped (`internal/dev/store.go#WaitFree`).

`dm dev --shelf <command>` is the group's one split request
(`internal/cli/cli_dev.go#devShelf`). It sets `wire.Msg.Shelf`
(`internal/wire/wire.go#Msg.Shelf`), and `server.splitSpec`
(`internal/server/server_mutate_tree.go#splitSpec`) prunes the new pane out of
the window's tree and adds it to the shelf in the same locked section, before
the pane's PTY is ensured.

The same request carries `wire.Msg.Group`, the shelf group the pane joins
(`internal/cli/cli_dev.go#devShelf`). `--group <name>` names it; absent is the
empty name, the default group. The rail draws one subheader per group, so the
dev run sits under its own rows.

The same request carries `splitSpec.name`, checked with `checkName` before the
lock so a bad name creates no pane. It lands on the pane's state as
`PaneState.Name` in the locked section, so the pane is named from its first
state. `devPaneName` (`internal/cli/cli_dev.go#devPaneName`) builds it as
`<folder>: <command>`, cut to 128 bytes on a rune boundary.

`dm dev fleet` is the read-only view over the registry. `devFleet` parses its
own flags and hands the frame to `RunDevFleet`
(`internal/cli/cli_dev.go#devFleet`,
`internal/devview/devfleet_run.go#RunDevFleet`). The model is `devFleetModel`
(`internal/devview/devfleet.go#devFleetModel`), and `devFleetLive`
(`internal/devview/devfleet_run.go#devFleetLive`) implements `Live`
(`internal/tui/run.go#Live`), so the loop, the key decoder and the frame are
the ones `dm plan fleet` already runs, from `internal/tui`. The model reads the
registry through `dev.List` and `dev.Ports` on the tick, and `devFleetRead`
(`internal/devview/devfleet.go#devFleetRead`) reads the selected run's pane
through the `DevSession` the CLI hands in (`internal/devview/devfleet.go#DevSession`,
`internal/cli/cli_dev.go#devFleetSession`). The frame is painted by
`devFleetLine` and the card by `detailCard`
(`internal/devview/devfleet_view.go#devFleetLine`,
`internal/devview/devfleet_view.go#devFleetModel.detailCard`). The copy action
writes its OSC 52 to the writer `DevFleetOptions` carries, never to the
process's stdout, because a read command does not own it.

The table rows are `devCommands` (`internal/clidoc/commands_dev.go#devCommands`).
`DevSubcommands` renders the bare verb's help
(`internal/clidoc/commands_dev.go#DevSubcommands`).

`internal/dev` and `internal/devenv` sit in the domain layer
(`internal/arch/arch.go#Layers`). `internal/kdl` is a leaf. The view is
`internal/devview`, a presentation package, and the terminal runtime is
`internal/tui`.

## Next change

- A record field starts in `Record` (`internal/dev/record.go#Record`). Then
  `Run` fills it (`internal/dev/run.go#Run`), then `devListingJSON` prints it
  (`internal/cli/cli_dev.go#devListingJSON`).
- A new subverb starts with a row (`internal/clidoc/commands_dev.go#devCommands`).
  Then add a case in `devVerb` and its handler in `internal/cli/cli_dev.go`
  (`internal/cli/cli_dev.go#devVerb`).
- A new port reader sits beside `readHolders` (`internal/dev/ports.go#readHolders`).
  Add a fake procfs test beside it (`internal/dev/ports_test.go#TestReadHoldersNamesOwner`).
- A new declared node starts in `parse`, then reaches `Task`
  (`internal/devenv/parse.go#parse`, `internal/devenv/devenv.go#Task`). A new
  readiness kind starts in `Ready` and the probe
  (`internal/devenv/devenv.go#Ready`, `internal/cli/cli_dev_tasks.go#devProbe`).
- Another platform implements the lock files behind a build tag
  (`internal/dev/lock_other.go#claim`). The signals go in the same split
  (`internal/dev/signal_other.go#watchSignals`).
