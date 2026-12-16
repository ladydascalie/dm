# Teaching a harness

dm teaches an agent harness with a skill directory the harness reads and an
extension file that registers dm's actions as tools. Only the extension knows a
harness API. Read this page to see what the installer assumes, and what a
second harness costs.

## Four mounts

`dm provision` installs the four mounts below
(`internal/provision/provision.go#repoSources`):

- The skill, `skills/dm-fleet`, mounts as `KindSkill`
  (`internal/provision/provision.go#KindSkill`). It is a directory holding
  `SKILL.md` in the Agent Skills layout: prose and `dm` verbs, with no harness
  API. pi, Claude Code and opencode all read that layout. Only the directory
  differs.
- The dungeon skill, `skills/dungeon`, mounts as `KindSkill` at its own name.
  It carries `SKILL.md` in the same layout. A skill mount is a directory, so
  the two skills sit side by side under the one skills directory.
- The watch extension, `skills/dungeon/dungeon-watch.ts`, mounts as
  `KindExtension` at its own name. It registers `dungeon_watch`, the box read
  loop every lane dispatch uses. It lives in the skill's directory in the
  checkout, but it is a separate mount: a harness that reads the skill still
  needs the extension to carry the tool.
- The extension, `skills/dm-agent/dm-agent.ts`, mounts as `KindExtension`
  (`internal/provision/provision.go#KindExtension`). It is pi's extension API:
  it imports `ExtensionAPI` and registers each tool with `pi.registerTool`
  (`skills/dm-agent/dm-agent.ts`). Its bodies are harness-neutral, though.
  Every action builds a `dm ... --json` argv or a `dm exec` action body, and
  reads JSON back.

A harness with no extension concept mounts the skills alone. One mount is a
complete install.

## sin is not a mount

sin is dm's own harness, so dm compiles what sin needs into its binary. The
capabilities are builtin tools over dm's CLI, and the `dm-fleet` and `dungeon`
skills are the files in `internal/provision/kit` (`internal/provision/kit/kit.go#FS`).
`internal/sin/skills.go#discoverSkills` reads that embedded tree last, after
every skill directory, so a project or user skill of the same name still wins.

The rule this sets: sin's capabilities and its skills are compiled into dm's
binary, so provision stays pi and claude, and a mount exists only for a harness
that is not dm. A dm update moves sin's skills with the binary, and sin needs no
install, no link and no provision run.

## Pointing at a file

A typed `@` names a workspace file, and a sent line carries it. Two decisions
make that work, and they sit on either side of a one-way import: the view lists
the paths and writes one into the line, and the agent turns a sent line into
file content on the wire. `internal/sinview` imports `internal/sin`, and sin
imports nothing of the view, so the grammar is stated in prose in both readers
and the agent's copy is the one that decides what a turn attaches.

**The list comes from the line.** `mentionToken`
(`internal/sinview/files.go#mentionToken`) reads the run of non-space runes that
ends at the caret, and the run is a mention only when its first rune is `@`, so
`me@host` opens nothing. A bare `@` opens the list, because the run is a mention
and the query after it is empty, and every path is then a candidate.
`mentionOpen` (`internal/sinview/files.go#model.mentionOpen`) derives the open
state from that token on every key, which is why the list is derived from the
line and never from an open flag: a space, a backspace past the `@` and a caret
moved out of the run must each close the list, and an open flag would let those
three drift out of step with the line the operator sees. `esc` and a completed
path are the two closures a derivation cannot express, so `model.closeMention`
records the line and caret they were dismissed at, and the next key `editsLine`
(`internal/sinview/view.go#editsLine`) accepts drops that record, so the list
comes back on the operator's next edit and on nothing else.

The list ranks with `palette.Filter` (`internal/palette/match.go#Filter`) over
one `palette.Command` per path (`internal/palette/palette.go#Command`), so the
program holds one fuzzy scorer. `model.insertFile`
(`internal/sinview/files.go#model.insertFile`) replaces the token with `@` and
the highlighted path: it keeps the `@`, because the agent's reader looks for it
when the line is sent, and a bare path would attach nothing. Tab leaves the
caret against the path and enter adds one trailing space, so enter on an open
list completes and never sends. The completed word still starts with `@`, so the
token rule alone would hold the list open over the path just taken:
`model.closeMention` (`internal/sinview/files.go#model.closeMention`) shuts it
on the completed line and caret, the way `esc` does, and an edit that
`editsLine` accepts opens it again. `listFiles`
(`internal/sinview/files.go#listFiles`) reads the tree once per workspace, from
git's own list when the directory is a repository
(`internal/sinview/files.go#gitFiles`) and from a walk that skips `.git`,
`node_modules`, `vendor` and `.dungeon` when it is not
(`internal/sinview/files.go#walkFiles`). Both stop at `filesCap`
(`internal/sinview/files.go#filesCap`), and the notice says when the cap cut the
list.

**The send carries the bytes, the log carries the path.**
`Agent.TurnTyped` (`internal/sin/agent.go#Agent.TurnTyped`) parses the typed
line before it writes the message. `mentionTokens`
(`internal/sin/mention.go#mentionTokens`) is the agent's one reader of the
grammar, and `mentionPaths` (`internal/sin/mention.go#mentionPaths`) resolves
each token through the registry's own rule
(`internal/sin/tools.go#registry.resolve`), so `..` cannot escape the workspace
and an absolute path is refused outside the session's scratch directory.
`Agent.attach` (`internal/sin/mention.go#Agent.attach`) reads what resolves. The
typed line reaches the log unchanged, so `Session.History`
(`internal/sin/session.go#Session.History`) recalls `@internal/sin/tools.go`
rather than a rewritten line. `Agent.attach` records the file from the content
the turn sent, and only when the part carried the whole file. The attach is then
a read the session did, so a later edit is not refused, while a cut or a binary
file records no hash at all. A queued steer or follow-up takes the same
path through `Agent.deliver` (`internal/sin/agent.go#Agent.deliver`), so an
`@path` in a line sent mid-turn attaches too.

The grammar is stated once in prose in each reader. The two texts differ in two
places, and both follow from what each side has. The view reads up to the caret,
so a token is still open while the operator types, and it opens on a bare `@`
because nothing follows it yet. The agent reads whole words after the line is
sent, and it wants one rune after the `@`, so a line of just `@` opens a list
and attaches nothing. Keep both in mind before you edit either comment.

`Message.Files` (`internal/sin/provider.go#Message.Files`) holds the paths and
no bytes. `wireMessage` (`internal/sin/provider.go#wireMessage`) sends one text
content part per file, the path then a newline then its content, after the
content text part and before the images. A message with files and no images
still sends parts, and a message with neither sends the plain string exactly as
before.

Two bounds, `attachFileCap` and `attachTurnCap`
(`internal/sin/mention.go#attachFileCap`): 64 KB for one file and 256 KB for one
turn, spent in the order the operator named the files (`attachShares`,
`internal/sin/mention.go#attachShares`). `attachText`
(`internal/sin/mention.go#attachText`) reads no more than a file's share, so a
2 GB file costs one stat and at most 64 KB of reading. A part the per-file cap
cut carries a truncation line that names the file's real size. A part the turn's
budget cut names the budget instead, and a file the budget never reached carries
a skip line naming it, so the model can tell the two apart. A binary file keeps
its part and carries a skip line naming the path. A token naming a missing file
or a directory attaches nothing: the turn stats it first, the token stays a
plain word in the message, and the report says why, so no path is dropped in
silence.
`fileParts` (`internal/sin/provider.go#fileParts`) re-reads the files on every
request, because the log kept the paths and not the bytes: an edit after the
turn changes what the model is shown on the next round.

The loop reports one `attach` step per turn that attached anything or could not
(`internal/sin/agent.go#Agent.TurnTyped`). No painter handles that step today:
the live view's stream buffer drops every step kind it does not use, and the
headless printer draws only `tool` and `result`
(`internal/sinview/headless.go#stepPrinter`). So the attachment report reaches
`Agent.Steps` (`internal/sin/agent.go#Agent.Steps`) and appears nowhere, which
is a gap in the view and not a decision about the wire.

## Host routing

sin ranks OpenRouter's hosts and pins each call to the order it ranks. The
behaviour is a port of the `openrouter-discount-guard.ts` pi extension, and the
port keeps the extension's constants and comparisons rather than reinventing
them (`internal/sin/route.go#package`).

The rule is the bill, not the sticker price. An agentic session re-reads a large
context every turn, and on this account 96.4 percent of prompt tokens arrive as
cache reads while completion tokens are 0.49 percent of prompt. Both were
measured on 2026-10-18, and `routeCacheReadShare` and `routeOutputPerInput`
(`internal/sin/route.go#routeCacheReadShare`) hold them. The blend is
`0.036 * prompt + 0.964 * cache_read + 0.0049 * completion`, so a host with a
cheap prompt and a dear cache read loses to one the other way round. Ranking on
the prompt price alone picks the dearest host.

The `Router` (`internal/sin/route.go#Router`) reads
`<base>/api/v1/models/<model>/endpoints`, maps every endpoint to one
`RouteHost` (`internal/sin/route.go#RouteHost`), and keeps one row per slug. A
host qualifies when its context window holds the floor, its uptime is at least
98 percent or unmeasured, and its p50 throughput is measured and reaches the
stage. `Rank` (`internal/sin/route.go#Rank`) keeps the cheapest row of each
slug, lets the hosts within 1.25 times the cheapest compete on throughput, and
takes five. The throughput floor starts at 80 tok/s and relaxes to 50 and then
0 when a stage routes nowhere (`internal/sin/route.go#routeStages`), so a quiet
window costs speed and never control. Context and uptime never relax, because a
host that cannot hold the session is not a fallback.

`Order` (`internal/sin/route.go#Router.Order`) returns the slugs, and the
request carries them as `provider.order` with `allow_fallbacks: false`
(`internal/sin/provider.go#Client.routeOrder`). That is the fallback ladder:
OpenRouter walks the list in turn and never leaves it. `min_context` is never
sent, because OpenRouter refuses it as an unknown key under `provider` with HTTP
400, which is why the guard filters the list itself and pins the order instead.

**The guard fails open.** A nil router, an empty order and a failed lookup all
send the body with no `provider` key at all, so a routing failure costs money
and never a turn. That is the one place the port is deliberately permissive.

The context floor is the one knob. It is `route-context` in sin's `sin.kdl`
inside dm's config directory, `SIN_ROUTE_CONTEXT` in the environment for a run,
and `/route-floor` in a live session
(`internal/sin/config.go#Config.RouteFloor`). All three parse one grammar,
`500k`, `1m`, `250000` or `off`, through `ParseRouteFloor`
(`internal/sin/config.go#ParseRouteFloor`), so a value one door accepts cannot
be refused by another. The default is `RouteFloorDefault`
(`internal/sin/route.go#RouteFloorDefault`), 500 thousand tokens. Moving the
floor clears the ranking cache for every model (`internal/sin/route.go#Router.SetFloor`),
so the next call ranks the list again rather than a stale one.

The session shows its decision three ways. The loop writes one `route` record
when a host is first decided for a model and floor, and again when the pick
changes, never once a turn (`internal/sin/agent.go#Agent.noteRoute`). The
transcript draws that record as one dim line. `/route` opens the whole host
table over the transcript, and `dm sin --routes` prints the same table for a
script (`internal/sinview/headless.go#runRoutes`). A failed lookup writes no
record and no line, because a failure is not a routing decision.

**A host can move under a session.** Its price, its context limit and its
uptime are readings from the last 30 minutes, and the router caches an endpoint
list for 15 minutes, so a host that cut its window or doubled its price keeps
the pin until the window expires. That is how a session dies mid-turn on a host
that no longer serves it. `/reroute` is the operator's answer: it calls
`Router.Reroute` (`internal/sin/route.go#Router.Reroute`), which reads the list
past the cache, ranks it through the same `Order` and the same floors, records
the pick through the same `Agent.recordRoute` a turn uses
(`internal/sin/agent.go#Agent.recordRoute`), and opens the table under its own
header with the new host named in the notice line. It writes, so it waits for
the turn in flight unlike `/route`, which only reads the cache.

A failed reroute keeps the last good reading. The rows a session already ranked
stay in the cache, so a provider blip costs one notice line and never the pin:
the next turn still routes by the last list that answered
(`internal/sin/route.go#Router.Hosts`).

Re-measure the mix before changing either constant, and read the bill as the
smoke test. The `openrouter-host-triage` skill carries the query, the management
key it needs and the two divisions that turn the response into the constants. It
lives in the pi agent's skills directory, not in this repo, so sin cites it by
name rather than by a path a clone would not have
(`internal/sin/route.go#routeCacheReadShare`). A workload that changed shape
makes the ranking wrong in a way no test in this tree can see.

## Lane launch

A lane starts with an argv a table builds, not with a line dungeon hardcodes.
`Harness` (`internal/fleet/harness.go#Harness`) holds one row per harness: the
name a plan writes, the binary, the argv builder and whether its program reports
a status. `HarnessFor` resolves the name and refuses a name outside the table or
a row with no argv builder, before `StartAgent` names or types into a pane
(`internal/fleet/client.go#Client.StartAgent`). `spawnRun.one` passes the
harness name, the minion's role and tools, and its session directory into
`fleet.Launch` (`internal/dispatch/spawn.go#spawnRun.one`).

`runHarness` picks the harness a run uses, in three steps
(`internal/dispatch/detect.go#runHarness`). An explicit `harness` node wins. If
the plan names none, `detectHarness` reads the `DM_HARNESS` marker a harness
exports on its commands, then walks the process tree for the nearest harness
ancestor (`internal/dispatch/detect.go#detectHarness`). If neither names one, the
run uses pi. A marker value that is not `pi` or `sin` falls through to the walk
(`internal/dispatch/detect.go#markerHarness`).

pi keeps the bytes it always ran: `exec env <assignments> pi --no-skills
--no-mcp --tools <list> --session-dir <dir>`. sin runs `dm sin -s
<encounter>-<minion>`, so two encounters that share a workspace keep separate
logs. The line names the session and opens it, so the brief lands in the agent.
The `-s` is load-bearing rather than a preference: a bare `dm sin` starts a
fresh log, the way a bare `pi` starts a fresh session, so a lane's brief would
land in a conversation nothing else can address
(`internal/sin/session.go#FreshSessionID`).
It never carries `--resume`: that flag is sin's startup picker, which empties
the session id and lists sessions, so `-s` is discarded and the brief goes into
a fuzzy filter while the unit hangs with no error
(`internal/fleet/harness.go#sinArgv`, pinned by
`TestSinLaunchLineOpensTheSessionNotThePicker`).

sin reports its session file on OSC 7502 when it opens a log
(`internal/sinview/run.go#reportSession`), so `dm web` draws sin's transcript
instead of its screen. The file sits in sin's state tree, which is the second
root `/api/session` may read (`internal/webui/session.go#Handler.sessionRoots`).

The ready poll reads OSC 7501, and a harness whose program never reports one
cannot answer it. sin reports only around a turn
(`internal/sin/agent.go#Agent.TurnTyped`), not at startup. So a quiet harness
settles when its line lands, and a harness that reports keeps the 30s wait
(`internal/fleet/harness.go#Harness.readyDeadline`).

**The sin tool restriction is open.** dm sin has no allowlist flag: `--tools` is
its report switch and refuses a value. A sin lane therefore carries the tools
list unchanged in `DM_TOOLS`, and sin ignores it until sin gains the check. No
sin path enforces the list today.

A new harness touches five places:

- the plan enum in `internal/plan/plan.go` (`HarnessPi`, `HarnessSin`).
- the check map in `internal/plan/check.go` (`harnesses`), so a plan naming it
  validates.
- the marker and argv classification in `internal/dispatch/detect.go`
  (`markerHarness`, `harnessOf`), so detection can name it.
- its argv builder in the `internal/fleet/harness.go` table
  (`internal/fleet/harness.go#Harness.argv`), beside its binary and its report
  flag. `HarnessFor` refuses a row with no builder.
- its provision adapter when it needs the kit installed. `Pi`
  (`internal/provision/adapter_pi.go#Pi`) is the only adapter today.

## The extension point

The installer is data plus link rules, and it names no harness:

- `Harness` (`internal/provision/provision.go#Harness`) carries a name, a root
  that must exist, and a list of `Mount`
  (`internal/provision/provision.go#Mount`). A mount names a `Kind`, the harness
  directory the link lands in, and the leaf name it takes there.
- `New` (`internal/provision/provision.go#New`) turns those mounts into
  `Target`s through the `repoSources` table. It refuses an absent root, an
  empty mount list, an unknown kind, a mount with no directory or name, and two
  mounts on one path. Nothing else in the package asks which harness it holds.
- `Check`, `Apply` and `Remove` (`internal/provision/link.go#Check`,
  `internal/provision/link.go#Apply`, `internal/provision/link.go#Remove`) work
  on the plan's targets. Apply creates a mount's directory when it is absent.
  Remove deletes only a link that points inside the checkout, and leaves a file
  it did not make.
- The adapter is one function, `Pi` (`internal/provision/adapter_pi.go#Pi`). It
  is the only file that spells `~/.pi/agent`.
- The verb (`internal/cli/provision.go#runProvision`) builds that one adapter
  and passes it to `New`. It is the only caller.

The guarantee is mechanical. `TestProvisionSecondHarness`
(`internal/provision/provision_test.go#TestProvisionSecondHarness`) plans,
applies and checks a harness that is not pi, and mounts no extension. If that
test needs a change to the engine, the extension point has leaked.

## Adding a harness

`.agents/skills/dm-add-harness/SKILL.md` is the checklist. It names the facts to
read from the harness docs, the adapter file to write, the mount list, the
`--harness` flag, the test to extend and the pages to update. This page carries
the design.

## What does not transfer

The extension is glue, per harness. opencode plugins are JavaScript with their
own hook shape. Claude Code and Codex speak MCP. Porting `dm-agent.ts` is N shims
that rot on their own release schedule, so do not pretend the file is the
portable half.

Two honest options when a harness needs typed tools:

- **Skills only.** Mount the skill and let the agent run `dm` like any other
  process. `dm llms` is the mechanical surface and needs no install. This is the
  cheap path, and it covers most of what the extension does.
- **One protocol instead of N shims.** A stdio MCP server in dm (`dm mcp`)
  exposes the same four groups, `dm_layout`, `dm_pane`, `dm_box` and `dm_turn`,
  because their bodies are already JSON actions over the RPC. Every harness that
  speaks MCP then loads one config entry, and provision's work per harness
  shrinks to writing that entry. That is not built. It is a plan, not a patch:
  it needs the four schemas, the exposure rules the extension already encodes,
  its output caps, its timeout defaults, and a parity test proving the server
  answers what the extension answers.

## Keeping it cheap

- The neutral package names no harness in a path, a branch or an error string.
  An error names the harness it was given
  (`internal/provision/provision.go#ErrNoHarness`).
- Mounts are data, so a harness is a list, not a code path.
- No registry and no plugin loading while one harness exists. Two adapters and
  a switch is honest. A registry for one adapter guesses at the second.
- Do not fork the skill per harness. A sentence that differs belongs in that
  harness's extension, not in a copy of the skill that will drift.
