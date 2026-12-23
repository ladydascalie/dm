package clidoc

import (
	"fmt"
	"strings"
)

// The CLI surface lives here, once. UsageText renders the help text from it,
// and the man page and llms.txt render from the same rows. A test proves every
// case in runCLI has a row and every row has a case.

// cliFlag is one flag a command accepts. arg is empty for a boolean flag.
type cliFlag struct {
	name string
	arg  string
	desc string
}

// cliExtra is an alternate usage line for a command, such as the scrollback
// form of read. It carries its own summary because the shape differs.
type cliExtra struct {
	args    string
	summary string
}

// cliCommand is one row of the CLI surface. name is the word after dm; an
// empty name is the bare invocation, which attaches. args is the argument
// shape after the name. group is the section the verb renders under, both in
// the top-level help and in the html page.
type cliCommand struct {
	name    string
	aliases []string
	args    string
	summary string
	flags   []cliFlag
	example string
	group   string
	extra   []cliExtra
}

const (
	groupSessions = "sessions"
	groupLayouts  = "layouts"
	groupPanes    = "panes"
	groupWindows  = "windows and workspaces"
	groupObserve  = "observe"
	groupDev      = "dev"
	groupBox      = "message box"
	groupAsk      = "ask"
	groupForm     = "form"
	groupSecrets  = "secrets"
	groupPlan     = "plan"
	groupDocs     = "docs"
)

// cliGroups is every group in the order the sections render, with the header
// each section prints.
var cliGroups = []struct {
	id    string
	title string
}{
	{groupSessions, "Sessions"},
	{groupLayouts, "Layouts"},
	{groupPanes, "Panes"},
	{groupWindows, "Windows and workspaces"},
	{groupObserve, "Observe"},
	{groupDev, "Dev"},
	{groupBox, "Message box"},
	{groupAsk, "Ask"},
	{groupForm, "Form"},
	{groupSecrets, "Secrets"},
	{groupPlan, "Plan"},
	{groupDocs, "Docs"},
}

// cliCommands is the whole CLI, in the order the usage text prints it: rows of
// one group sit together, and the groups follow cliGroups. Each commands file
// owns one stretch of the table.
var cliCommands = concatCommands(
	sessionCommands,
	paneCommands,
	observeCommands,
	devCommands,
	askCommands,
	opsCommands,
)

// concatCommands joins the table's stretches in the order they are handed over,
// so the split across files cannot reorder the surface.
func concatCommands(parts ...[]cliCommand) []cliCommand {
	var out []cliCommand
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// usageHeader is the first line of the help text.
const usageHeader = "dm - durable terminal multiplexer (prototype)"

// usageFooter is the closing block: the action JSON is the same on every
// command that takes one.
const usageFooter = `Actions are the same everywhere:
  {"action":"write-to","target":"w1p1","msg":"ls","enter":true}
`

// usageMaxWidth is the widest command line that still carries a summary. A
// longer line prints alone, so the box verbs do not push every summary right.
// The width holds the longest of the verbs that start a session, with its
// layout flags, without letting the box verbs in.
const usageMaxWidth = 42

// cliLine is the command line a row prints, without the leading indent.
func (c cliCommand) line() string {
	s := "dm"
	if c.name != "" {
		s += " " + c.name
	}
	if c.args != "" {
		s += " " + c.args
	}
	return s
}

// usageRow is one line of a help block: the left column and its summary.
type usageRow struct {
	line    string
	summary string
}

// writeRows renders rows in the table's two-column style: the left column
// aligned, a summary only when the line fits the width.
func writeRows(b *strings.Builder, rows []usageRow) {
	width := 0
	for _, r := range rows {
		if r.summary != "" && len(r.line) <= usageMaxWidth {
			width = max(width, len(r.line))
		}
	}
	for _, r := range rows {
		b.WriteString("  ")
		b.WriteString(r.line)
		if r.summary != "" && len(r.line) <= usageMaxWidth {
			b.WriteString(strings.Repeat(" ", width-len(r.line)+2))
			b.WriteString(r.summary)
		}
		b.WriteString("\n")
	}
}

// Flag is one flag a verb accepts, as the table declares it. Arg is empty for
// a boolean flag.
type Flag struct {
	Name string
	Arg  string
	Desc string
}

// Verbs lists every verb name the table carries, in table order, including
// the msg subcommands. The bare attach row has no name and is not listed.
func Verbs() []string {
	var names []string
	for _, c := range cliCommands {
		if c.name != "" {
			names = append(names, c.name)
		}
	}
	return names
}

// VerbFlags returns the flags one verb's row declares, or nil when the table
// has no row for the name.
func VerbFlags(verb string) []Flag {
	c, ok := verbRow(verb)
	if !ok {
		return nil
	}
	flags := make([]Flag, 0, len(c.flags))
	for _, f := range c.flags {
		flags = append(flags, Flag{Name: f.name, Arg: f.arg, Desc: f.desc})
	}
	return flags
}

// verbRow finds one row by name or alias.
func verbRow(verb string) (cliCommand, bool) {
	for _, c := range cliCommands {
		if c.name == verb {
			return c, true
		}
		for _, a := range c.aliases {
			if a == verb {
				return c, true
			}
		}
	}
	return cliCommand{}, false
}

// UsageText renders the top-level help: one section per group, in table
// order, with a two-line gap between sections.
func UsageText() string {
	sections := make([]string, 0, len(cliGroups))
	for _, g := range cliGroups {
		var rows []usageRow
		for _, c := range cliCommands {
			if c.group != g.id {
				continue
			}
			rows = append(rows, usageRow{c.line(), c.summary})
			for _, e := range c.extra {
				rows = append(rows, usageRow{"dm " + c.name + " " + e.args, e.summary})
			}
		}
		var b strings.Builder
		b.WriteString(g.title)
		b.WriteString("\n")
		writeRows(&b, rows)
		sections = append(sections, b.String())
	}
	var out strings.Builder
	out.WriteString(usageHeader)
	out.WriteString("\n\n")
	out.WriteString(strings.Join(sections, "\n\n"))
	out.WriteString("\n")
	out.WriteString(usageFooter)
	return out.String()
}

// VerbHelp renders one verb's help: the summary line from the table, its
// alternate forms, its flags in the table's two-column style, then a hint
// naming dm help and dm <verb> -h.
func VerbHelp(verb string) string {
	c, ok := verbRow(verb)
	if !ok {
		return ""
	}
	var b strings.Builder
	b.WriteString(c.line())
	b.WriteString("\n")
	b.WriteString("  ")
	b.WriteString(c.summary)
	b.WriteString("\n")
	for _, e := range c.extra {
		b.WriteString("dm ")
		b.WriteString(c.name)
		b.WriteString(" ")
		b.WriteString(e.args)
		b.WriteString("\n")
		b.WriteString("  ")
		b.WriteString(e.summary)
		b.WriteString("\n")
	}
	if len(c.flags) > 0 {
		b.WriteString("\n")
		rows := make([]usageRow, 0, len(c.flags))
		for _, f := range c.flags {
			rows = append(rows, usageRow{f.text(), f.desc})
		}
		writeRows(&b, rows)
	}
	fmt.Fprintf(&b, "\n  run dm help for every command, or dm %s -h for this help.\n", verb)
	return b.String()
}

// subcommands renders the bare verb's help: one row per subverb, in table
// order.
func subcommands(verb string) string {
	var b strings.Builder
	b.WriteString("dm " + verb + "\n")
	var rows []usageRow
	for _, c := range cliCommands {
		if strings.HasPrefix(c.name, verb+" ") {
			rows = append(rows, usageRow{c.line(), c.summary})
		}
	}
	writeRows(&b, rows)
	b.WriteString("\n  run dm help for every command, or dm " + verb + " <verb> -h for one verb.\n")
	return b.String()
}

// MsgSubcommands renders the list dm msg prints with no subcommand: one row
// per msg verb, in table order.
func MsgSubcommands() string { return subcommands("msg") }

// AskSubcommands is the bare ask verb's help: one row per subverb.
func AskSubcommands() string { return subcommands("ask") }

// FormSubcommands is the bare form verb's help: one row per subverb.
func FormSubcommands() string { return subcommands("form") }

// SecretSubcommands is the bare secret verb's help: one row per subverb.
func SecretSubcommands() string { return subcommands("secret") }

// PluginSubcommands is the bare plugin verb's help: one row per subverb.
func PluginSubcommands() string { return subcommands("plugin") }

// cliFlagText renders one flag the way a man page names it.
func (f cliFlag) text() string {
	if f.arg == "" {
		return "--" + f.name
	}
	return fmt.Sprintf("--%s %s", f.name, f.arg)
}
