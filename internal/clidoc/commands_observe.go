package clidoc

import "strings"

var observeCommands = []cliCommand{
	// Observe: read a pane or the tree without touching it.
	{
		name:    "sin",
		args:    "[--once] [-r|--resume] [--rounds N] [-p text] [--prompt|--stats|--config|--tools|--skills|--mcp|--routes] [--mcp-call <server> <tool> <json>]",
		summary: "open a live conversation over a fresh sin session log, or answer one headless switch",
		flags: []cliFlag{
			{"s", "name", "session name; without it the run starts a fresh log"},
			{"once", "", "print one frame and exit"},
			{"resume", "", "choose one of this workspace's logs before the frame, instead of starting one"},
			{"r", "", "short for --resume"},
			{"rounds", "N", "cap this turn at N rounds, so the gate asks whether to continue; off by default"},
			{"p", "text", "send one turn, stream the answer to stdout and exit"},
			{"prompt", "", "print the preamble, the context, the skills, the system prompt and the fold prompt"},
			{"stats", "", "print the timetable of -s, or of the log this workspace wrote last"},
			{"config", "", "print the model, the budget, the dir and each path, present or absent"},
			{"tools", "", "list every registered tool, its exposure and its origin"},
			{"skills", "", "list every discovered skill as advertised or hidden"},
			{"mcp", "", "list sin's MCP servers and their exposure, secrets redacted"},
			{"routes", "", "print the host table for the current model: the pick, its prices, context, tok/s and latency"},
			{"mcp-call", "", "connect one server, call one tool and print its text; no model and no key"},
		},
		example: `dm sin -p 'what changed today?'`,
		group:   groupObserve,
	},
	{
		name:    "status",
		args:    "[pane]",
		summary: "show OSC 7501 agent status",
		flags:   []cliFlag{{"s", "name", "session name"}},
		group:   groupObserve,
	},
	{
		name:    "list",
		summary: "print panes as a table, or the raw tree with --json",
		flags: []cliFlag{
			{"s", "name", "session name"},
			{"json", "", "print JSON"},
		},
		group: groupObserve,
	},
	{
		name:    "census",
		args:    "[-s name] [--json]",
		summary: "print the real load of every session: panes, ring budget and measured bytes per second",
		flags: []cliFlag{
			{"s", "name", "session name; without it every session on the machine"},
			{"json", "", "print the rows as JSON"},
		},
		example: `dm census -s main`,
		group:   groupObserve,
	},
	{
		name:    "dash",
		args:    "[-s name]",
		summary: "print the palette rows",
		flags:   []cliFlag{{"s", "name", "session name"}},
		group:   groupObserve,
	},
	{
		name:    "peek",
		args:    "<id> [--lines N]",
		summary: "print the screen a palette row lands on",
		flags: []cliFlag{
			{"s", "name", "session name"},
			{"lines", "N", "number of screen lines"},
		},
		group: groupObserve,
	},
	{
		name:    "wait",
		args:    "<pane> [--timeout D]",
		summary: "stream a pane's output until a command ends, the next one when nothing runs, then name the exit code",
		flags: []cliFlag{
			{"s", "name", "session name"},
			{"timeout", "D", "quiet-idle limit, not total"},
			{"json", "", "print JSON"},
		},
		example: `dm wait w1p1 --timeout 10m`,
		group:   groupObserve,
	},
	{
		name:    "watch",
		args:    "[session] [--raw]",
		summary: "stream the session as NDJSON on stdout: one pane record per line, the whole session on --raw",
		flags: []cliFlag{
			{"s", "name", "session name"},
			{"raw", "", "print the session frames, not the records"},
		},
		extra: []cliExtra{
			{args: "session --raw", summary: "print the snapshot, screen, bytes and exit frames"},
		},
		example: `dm watch -s main | jq .t`,
		group:   groupObserve,
	},
	{
		name:    "read",
		args:    "<pane> [--lines N]",
		summary: "print a pane's screen",
		flags: []cliFlag{
			{"s", "name", "session name"},
			{"lines", "N", "number of screen lines"},
			{"scrollback", "N", "history rows above the screen"},
		},
		extra: []cliExtra{
			{args: "<pane> --scrollback N", summary: "print N rows above the screen"},
		},
		group: groupObserve,
	},
	{
		name:    "yank",
		args:    "<pane> [--lines N]",
		summary: "print a pane's output since the last Enter",
		flags: []cliFlag{
			{"s", "name", "session name"},
			{"lines", "N", "number of output lines"},
		},
		example: `dm yank w1p1`,
		group:   groupObserve,
	},

	{
		name:    "mcp",
		args:    "<serve|ensure|status|stop|login|logout> [-s name]",
		summary: "run the session's MCP pool: serve it, ensure it, report it, stop it",
		example: `dm mcp ensure`,
		group:   groupObserve,
	},
	{
		name:    "mcp serve",
		args:    "[-s name]",
		summary: "run the pool host in the foreground, so a pane can carry it",
		flags: []cliFlag{
			{"s", "name", "session name"},
		},
		example: `dm mcp serve -s main`,
		group:   groupObserve,
	},
	{
		name:    "mcp ensure",
		args:    "[-s name]",
		summary: "start the pool host detached unless it already answers, then print its socket",
		flags: []cliFlag{
			{"s", "name", "session name"},
		},
		example: `dm mcp ensure`,
		group:   groupObserve,
	},
	{
		name:    "mcp status",
		args:    "[-s name] [--json]",
		summary: "print the socket and each server's tool count, read from the host",
		flags: []cliFlag{
			{"s", "name", "session name"},
			{"json", "", "print JSON"},
		},
		example: `dm mcp status`,
		group:   groupObserve,
	},
	{
		name:    "mcp stop",
		args:    "[-s name]",
		summary: "signal the pool host and remove its socket, or say there was nothing to stop",
		flags: []cliFlag{
			{"s", "name", "session name"},
		},
		example: `dm mcp stop`,
		group:   groupObserve,
	},
	{
		name:    "mcp login",
		args:    "<server> [-s name] [--timeout D] [--no-browser]",
		summary: "sign one OAuth MCP server in: print the URL, open the browser, wait for the redirect, store the credential",
		flags: []cliFlag{
			{"s", "name", "session name"},
			{"timeout", "D", "how long to wait for the redirect (default 5m)"},
			{"no-browser", "", "print the URL and do not open a browser"},
		},
		example: `dm mcp login stripe`,
		group:   groupObserve,
	},
	{
		name:    "mcp logout",
		args:    "<server> [-s name]",
		summary: "remove one server's stored OAuth credential, or say there was none",
		flags: []cliFlag{
			{"s", "name", "session name"},
		},
		example: `dm mcp logout stripe`,
		group:   groupObserve,
	},

	// The box, under dm msg.
	{
		name:    "msg post",
		args:    "--state S [--key K] [--msg T] [--body T | --body-file P]",
		summary: "post one entry to the box",
		flags: []cliFlag{
			{"s", "name", "session name"},
			{"state", "S", "box state: note working blocked done error"},
			{"key", "K", "box key"},
			{"msg", "", "message text"},
			{"body", "", "long body text under the message line"},
			{"body-file", "P", "read the body from a path, - for stdin"},
		},
		example: `dm msg post --key build --state done --msg 'all green'`,
		group:   groupBox,
	},
	{
		name:    "msg list",
		args:    "[--key K | --prefix P] [--after SEQ] [--limit N] [--json]",
		summary: "print the box newest first",
		flags: []cliFlag{
			{"s", "name", "session name"},
			{"key", "K", "box key"},
			{"prefix", "P", "box key prefix"},
			{"after", "SEQ", "box seq cursor: entries after this one"},
			{"limit", "N", "list rows, 0 for the whole box"},
			{"json", "", "print JSON"},
		},
		group: groupBox,
	},
	{
		name:    "msg show",
		args:    "--key K [--seq N | --from PANE]",
		summary: "print one entry's body, or its summary line",
		flags: []cliFlag{
			{"s", "name", "session name"},
			{"key", "K", "box key"},
			{"seq", "N", "the entry's seq"},
			{"from", "PANE", "the posting pane"},
		},
		example: `dm msg show --key build --seq 12`,
		group:   groupBox,
	},
	{
		name:    "msg wait",
		args:    "[--key K | --prefix P] [--state S] [--after SEQ] [--timeout 5m] [--json]",
		summary: "block until an entry matches",
		flags: []cliFlag{
			{"s", "name", "session name"},
			{"key", "K", "box key"},
			{"prefix", "P", "box key prefix"},
			{"state", "S", "box state: note working blocked done error"},
			{"after", "SEQ", "box seq cursor: entries after this one"},
			{"timeout", "D", "wait timeout"},
			{"json", "", "print JSON"},
		},
		example: `dm msg wait --key build --state done --timeout 10m`,
		group:   groupBox,
	},
	{
		name:    "msg sub",
		args:    "[--key K | --prefix P] [--state S] [--after SEQ] [--json]",
		summary: "stream entries as they arrive",
		flags: []cliFlag{
			{"s", "name", "session name"},
			{"key", "K", "box key"},
			{"prefix", "P", "box key prefix"},
			{"state", "S", "box state: note working blocked done error"},
			{"after", "SEQ", "box seq cursor: entries after this one"},
			{"json", "", "print JSON"},
		},
		example: `dm msg sub --prefix build --json`,
		group:   groupBox,
	},
	{
		name:    "msg clear",
		args:    "[--key K | --prefix P]",
		summary: "clear one key, or a prefix branch, or the whole box",
		flags: []cliFlag{
			{"s", "name", "session name"},
			{"key", "K", "box key"},
			{"prefix", "P", "box key prefix"},
		},
		group: groupBox,
	},
	{
		name:    "msg watchers",
		args:    "[--json]",
		summary: "print the live watches",
		flags: []cliFlag{
			{"s", "name", "session name"},
			{"json", "", "print JSON"},
		},
		group: groupBox,
	},
	{
		name:    "msg schema",
		summary: "print the box schema the server serves",
		flags:   []cliFlag{{"s", "name", "session name"}},
		group:   groupBox,
	},
}

// MCPSubcommands is the bare mcp verb's help: one row per subverb.
func MCPSubcommands() string {
	var b strings.Builder
	b.WriteString("dm mcp\n")
	var rows []usageRow
	for _, c := range cliCommands {
		if strings.HasPrefix(c.name, "mcp ") {
			rows = append(rows, usageRow{c.line(), c.summary})
		}
	}
	writeRows(&b, rows)
	b.WriteString("\n  run dm help for every command, or dm mcp <verb> -h for one verb.\n")
	return b.String()
}
