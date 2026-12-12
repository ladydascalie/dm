package clidoc

import "strings"

// devCommands are the dev registry verbs, under dm dev: the tasks a repo
// declares, the runs a worktree started, the ports they hold, and a way to drop
// the records of runs that are gone.
var devCommands = []cliCommand{
	{
		name:    "dev",
		args:    "<command> [args...]",
		summary: "run a command and register it under its repo, worktree and branch",
		flags: []cliFlag{
			{"shelf", "", "run the command in its own shelved pane"},
			{"group", "name", "with --shelf: the shelf group the pane joins"},
			{"owner", "value", "with --shelf: an owner mark on the pane; dm stores it and reads no meaning into it"},
			{"task", "name", "the declared task this run belongs to, ahead of the command"},
		},
		example: `dm dev go run .`,
		group:   groupDev,
	},
	{
		name:    "dev up",
		args:    "[task] [--no-wait] [--json]",
		summary: "start a declared task in a shelf pane and wait for it",
		flags: []cliFlag{
			{"no-wait", "", "return as soon as the pane exists"},
			{"json", "", "print JSON"},
		},
		example: `dm dev up`,
		group:   groupDev,
	},
	{
		name:    "dev down",
		args:    "[task]",
		summary: "stop the run this worktree registered for a task",
		example: `dm dev down`,
		group:   groupDev,
	},
	{
		name:    "dev tasks",
		args:    "[--json]",
		summary: "list the tasks .dm/dev.kdl declares and their state",
		flags: []cliFlag{
			{"json", "", "print JSON"},
		},
		example: `dm dev tasks`,
		group:   groupDev,
	},
	{
		name:    "dev ls",
		args:    "[--json] [--live]",
		summary: "list the registered dev runs, live or stale",
		flags: []cliFlag{
			{"json", "", "print JSON"},
			{"live", "", "hide stale rows"},
		},
		example: `dm dev ls --live`,
		group:   groupDev,
	},
	{
		name:    "dev fleet",
		args:    "[--interval D] [--once]",
		summary: "watch the runs with the selected one's pane beside them",
		flags: []cliFlag{
			{"s", "name", "session name"},
			{"interval", "D", "how often to re-read the registry"},
			{"once", "", "print one frame and exit"},
		},
		example: `dm dev fleet --once`,
		group:   groupDev,
	},
	{
		name:    "dev port",
		args:    "<port> [--json] [--check]",
		summary: "name the run or process that holds a port",
		flags: []cliFlag{
			{"json", "", "print JSON"},
			{"check", "", "exit 1 when the port is held, 0 when free"},
		},
		example: `dm dev port 3000 --check`,
		group:   groupDev,
	},
	{
		name:    "dev rm",
		args:    "--stale",
		summary: "drop the records of runs that are gone",
		flags: []cliFlag{
			{"stale", "", "remove every stale record"},
		},
		example: `dm dev rm --stale`,
		group:   groupDev,
	},
}

// DevSubcommands is the bare dev verb's help: one row per subverb.
func DevSubcommands() string {
	var b strings.Builder
	b.WriteString("dm dev\n")
	var rows []usageRow
	for _, c := range cliCommands {
		if strings.HasPrefix(c.name, "dev ") {
			rows = append(rows, usageRow{c.line(), c.summary})
		}
	}
	writeRows(&b, rows)
	b.WriteString("\n  run dm help for every command, or dm dev <verb> -h for one verb.\n")
	return b.String()
}
