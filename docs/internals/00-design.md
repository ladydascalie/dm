# Design intent

Read this page before deciding where a change belongs. dm, `dm plan` (the
`dungeon` spelling) and sin are three primitives of one control plane, and this
page states the frame that decides which of them owns a knob.

None of the pages after this one are wrong without it. Each of them is easier to
place with it: a field in a state file, a request on the protocol, a key action,
a plan node and a turn boundary all answer the same question, which layer of the
plane should own this.

## Hard and soft inference

Hard inference is the datacenter's contract: the weights and the serving. It
arrives at the edge as tokens, a cost and an error, and nothing here changes
them.

Soft inference is everything near the machine and the user: which context goes
in, which tools exist, when the conversation folds, when the harness asks, what
it verifies. That is where most of the cost and most of the outcome is decided,
and it is what `internal/sin/agent.go#Agent` runs.

Routing sits between the two, and it is soft. Which host serves a call is a
policy the client picks per request, and sin picks it. The `Router`
(`internal/sin/route.go#Router`) reads the model's OpenRouter endpoint list,
ranks the hosts on the blended cost this account pays, and pins the request to
that order (`internal/sin/provider.go#Client.routeOrder`). No datacenter decides
it, so this repository may. [Harnesses](13-harnesses.md) carries the behaviour.

## Three primitives

dm is the execution plane. It owns the pseudoterminal a program reads keys from
and writes output to (`internal/pane/pane.go#paneProc`), the box any pane may
post to (`internal/box/box.go#Entry`), the ask and form stores a question
becomes (`internal/ask/ask.go#Question`), and the CLI every tool already speaks.

`dm plan` is the scheduler. A plan decodes into `Plan`
(`internal/plan/plan.go#Plan`): units, the minions that write them,
dependencies, and lands. It orders work and merges it. It never runs a model.

sin is the agent runtime. An `Agent` (`internal/sin/agent.go#Agent`) turns one
operator intent into model calls and tool calls, and the log is the only state
it keeps. Its tool surface is a registry (`internal/sin/tools.go#registry`) whose
external entries are programs named `sin-tool-*`
(`internal/sin/external.go#toolPrefix`).

## The nexus of agency

Every capability enters the network through sin's tool surface, and every
decision about context, spend and verification is made inside the agent. dm
cannot make those decisions, because dm does not know what a model is, and the
plan only orders them. So sin is the nexus of agency.

dm is the substrate the nexus runs inside. That distinction is the useful one:
it says which of the two a new fact belongs to, and it is why `dm sin` lives in
this binary rather than in a second one.

## The boundary

| the thing | its home | an example |
| --- | --- | --- |
| a mechanism | dm | the ask store, the box, a pane, a pty |
| a schedule | `dm plan` | a unit's dependency, a land, a loop |
| an inference policy | sin | budget, rounds, runtime, when to ask, what a turn attaches |

The layer test is the mechanical form of the boundary
(`internal/arch/arch.go#Layers`). The sentence form is shorter. dm never decides
what a model is, so no mechanism of its own holds a model's policy: a pane, a
box entry or a protocol message carries the name a view paints, never the budget
or the prompt that shaped it. sin never grows a scheduler: an agent that
dispatches other agents is plan's job, and sin's part is to call a tool or ask a
question.

When a change does not fit that table it is a design question, not a code
question. Say so before writing the code.

## Where inference policy lands

`Config` (`internal/sin/config.go#Config`) holds the policy sin owns: the model,
the fold budget, the round allowance, the runtime for a script, the optional turn
cap, and the routing floor (`Config.RouteFloor`). They are sin's because a change
in any of them changes how the agent spends and how it behaves, not how dm runs a
program. The routing floor is the clearest recent case: which hosts may carry a
call changes the bill and nothing about how dm runs a pane.

A turn gate is the clearest case. When the round allowance is spent, the agent
asks through the `Asker` seam (`internal/sin/hooks.go#Asker`): that is policy.
The question reaches the operator through dm's ask store and announces itself on
the box (`internal/sinview/bridge.go#dmAsker`): that is mechanism. The two live
in different layers on purpose, so a question can be routed to a parent lane
without teaching the agent anything about panes.

## Peers

sin has tools, not peers. A tool is a program with a contract: it describes
itself and takes JSON, and it may be written in any language installed on the
machine.

The first peer-shaped call in the plane is the turn gate. A lane asks, the lane
that dispatched it may answer, and the operator gets the cases the parent pushes
up. A real peer call, one agent asking another for work and getting a contract
back, is the next primitive this frame implies. It is not built.

## See also

- [Internals index](README.md)
- [Entry point](01-entry-point.md)
- [Layers](11-layers.md)
- [The plan](15-plan.md)
- [The guide](../guide/README.md)
