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

## Lane launch

A lane starts with an argv a table builds, not with a line dungeon hardcodes.
`Harness` (`internal/fleet/harness.go#Harness`) holds one row per harness: the
name a plan writes, the binary, and the argv. `HarnessFor` resolves the name and
refuses one outside the table before `StartAgent` names or types into a pane
(`internal/fleet/client.go#Client.StartAgent`). `SpawnMinions` resolves
`Plan.HarnessOrDefault`, and `spawnRun.one` passes the harness name, the
minion's role and tools, and its session directory into `fleet.Launch`
(`internal/dispatch/spawn.go#spawnRun.one`).

A new adapter answers one seam: `Harness.Args` spells the full argv from the
lane's environment, role, tools and session directory. Everything else reads the
name. pi keeps the bytes it always ran: `exec env <assignments> pi --no-skills
--no-mcp --tools <list> --session-dir <dir>`. sin runs `dm sin --resume -s
<encounter>-<minion>`, so two encounters that share a workspace keep separate
logs.

The ready poll reads OSC 7501, and a harness whose program never reports one
cannot answer it. sin reports only around a turn
(`internal/sin/agent.go#Agent.TurnTyped`), not at startup. So a quiet harness
settles when its line lands, and a harness that reports keeps the 30s wait
(`internal/fleet/harness.go#Harness.readyDeadline`).

**The sin tool restriction is open.** dm sin has no allowlist flag: `--tools` is
its report switch and refuses a value. A sin lane therefore carries the tools
list unchanged in `DM_TOOLS`, and sin ignores it until sin gains the check. No
sin path enforces the list today.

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
