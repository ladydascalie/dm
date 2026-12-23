package keymap

import (
	"fmt"

	"dm/internal/kdl"
)

// consumeDeclBlock skips one command or plugin block the caller already
// validated: a quoted name, then a brace-delimited body. It returns the index
// past the body's closing brace.
func consumeDeclBlock(toks []kdl.Token, i int) int {
	if i+1 < len(toks) && toks[i+1].Kind == kdl.String {
		i += 2
	} else {
		i++
	}
	if i < len(toks) && toks[i].Kind == kdl.LBrace {
		i++
		depth := 1
		for i < len(toks) && depth > 0 {
			switch toks[i].Kind {
			case kdl.LBrace:
				depth++
			case kdl.RBrace:
				depth--
			}
			i++
		}
	}
	return i
}

// topLevelIdent returns the index of the next ident named keyword at brace
// depth zero, searching from start, or -1 when there is none.
func topLevelIdent(toks []kdl.Token, start int, keyword string) int {
	depth := 0
	for i := start; i < len(toks); i++ {
		switch toks[i].Kind {
		case kdl.LBrace:
			depth++
		case kdl.RBrace:
			depth--
		case kdl.Ident:
			if depth == 0 && toks[i].Value == keyword {
				return i
			}
		}
	}
	return -1
}

// findCommands walks the top-level tokens for command blocks and returns the
// commands they define. It rejects a malformed block, a duplicate command
// name, a duplicate, missing or empty run, an unknown key inside the block,
// and a name that collides with a built-in action.
func findCommands(toks []kdl.Token) (map[string]string, error) {
	commands := make(map[string]string)
	for i := topLevelIdent(toks, 0, "command"); i >= 0; {
		cmd, next, err := parseCommandBlock(toks, i)
		if err != nil {
			return nil, err
		}
		if _, dup := commands[cmd.Name]; dup {
			return nil, fmt.Errorf("line %d: duplicate command %q", toks[i].Line, cmd.Name)
		}
		if builtinActions[cmd.Name] {
			return nil, fmt.Errorf("line %d: command name %q collides with a built-in action", toks[i].Line, cmd.Name)
		}
		commands[cmd.Name] = cmd.Run
		i = topLevelIdent(toks, next, "command")
	}
	return commands, nil
}

// parseCommandBlock reads one top-level command block: command <quoted name>
// { run <quoted text> }. toks[i] is the command ident. It returns the command
// and the index past the closing brace.
func parseCommandBlock(toks []kdl.Token, i int) (Command, int, error) {
	line := toks[i].Line
	if i+1 >= len(toks) || toks[i+1].Kind != kdl.String {
		return Command{}, i, fmt.Errorf("line %d: expected a quoted name after command", line)
	}
	name := toks[i+1].Value
	nameLine := toks[i+1].Line
	if err := checkCommandName(name); err != nil {
		return Command{}, i, fmt.Errorf("line %d: %w", nameLine, err)
	}
	i += 2
	if i >= len(toks) || toks[i].Kind != kdl.LBrace {
		return Command{}, i, fmt.Errorf("line %d: expected '{' after command %q", line, name)
	}
	i++
	run := ""
	runSet := false
	for {
		if i >= len(toks) {
			return Command{}, i, fmt.Errorf("line %d: command %q needs a run key", nameLine, name)
		}
		if toks[i].Kind == kdl.RBrace {
			i++
			break
		}
		if toks[i].Kind != kdl.Ident || toks[i].Value != "run" {
			return Command{}, i, fmt.Errorf("line %d: unknown key %q in command %q", toks[i].Line, toks[i].Value, name)
		}
		if runSet {
			return Command{}, i, fmt.Errorf("line %d: duplicate run in command %q", toks[i].Line, name)
		}
		i++
		if i >= len(toks) || toks[i].Kind != kdl.String {
			return Command{}, i, fmt.Errorf("line %d: expected a quoted command after run", toks[i-1].Line)
		}
		if toks[i].Value == "" {
			return Command{}, i, fmt.Errorf("line %d: run in command %q must not be empty", toks[i].Line, name)
		}
		run = toks[i].Value
		runSet = true
		i++
	}
	if !runSet {
		return Command{}, i, fmt.Errorf("line %d: command %q needs a run key", nameLine, name)
	}
	return Command{Name: name, Run: run}, i, nil
}

// findPlugins walks the top-level tokens for plugin blocks and returns the
// declarations they make. It rejects a malformed block, a duplicate name, a
// name that collides with a built-in action, and an exec the pane flag cannot
// carry back.
func findPlugins(toks []kdl.Token) (map[string]Plugin, error) {
	plugins := make(map[string]Plugin)
	for i := topLevelIdent(toks, 0, "plugin"); i >= 0; {
		p, next, err := parsePluginBlock(toks, i)
		if err != nil {
			return nil, err
		}
		if _, dup := plugins[p.Name]; dup {
			return nil, fmt.Errorf("line %d: duplicate plugin %q", toks[i].Line, p.Name)
		}
		if builtinActions[p.Name] {
			return nil, fmt.Errorf("line %d: plugin name %q collides with a built-in action", toks[i].Line, p.Name)
		}
		plugins[p.Name] = p
		i = topLevelIdent(toks, next, "plugin")
	}
	return plugins, nil
}

// parsePluginBlock reads one top-level plugin block: plugin <quoted name>
// { exec <argv...>; cwd <quoted folder>; where <split|window>; env <KEY=VALUE>... }.
// toks[i] is the plugin ident. It returns the declaration and the index past
// the closing brace.
func parsePluginBlock(toks []kdl.Token, i int) (Plugin, int, error) {
	line := toks[i].Line
	if i+1 >= len(toks) || toks[i+1].Kind != kdl.String {
		return Plugin{}, i, fmt.Errorf("line %d: expected a quoted name after plugin", line)
	}
	name := toks[i+1].Value
	nameLine := toks[i+1].Line
	if err := checkPluginName(name); err != nil {
		return Plugin{}, i, fmt.Errorf("line %d: %w", nameLine, err)
	}
	i += 2
	if i >= len(toks) || toks[i].Kind != kdl.LBrace {
		return Plugin{}, i, fmt.Errorf("line %d: expected '{' after plugin %q", line, name)
	}
	i++
	b := &pluginBlock{name: name, line: nameLine, p: Plugin{Name: name}}
	for {
		if i >= len(toks) || toks[i].Kind == kdl.EOF {
			return Plugin{}, i, fmt.Errorf("line %d: plugin %q is not closed", b.line, b.name)
		}
		if toks[i].Kind == kdl.RBrace {
			return closePluginBlock(toks, i, b)
		}
		if toks[i].Kind != kdl.Ident {
			return Plugin{}, i, fmt.Errorf("line %d: expected a key in plugin %q, got %q", toks[i].Line, b.name, toks[i].Value)
		}
		b.key, b.keyLine = toks[i].Value, toks[i].Line
		i++
		next, err := parsePluginField(toks, i, b)
		if err != nil {
			return Plugin{}, i, err
		}
		i = next
	}
}

// findPrefix scans the top-level tokens for the prefix node. It returns the
// default ctrl+b when no prefix node is present. It rejects a duplicate prefix
// node and a prefix key that is not one sequence.
func findPrefix(toks []kdl.Token) (string, []byte, error) {
	depth := 0
	found := false
	name := ""
	var keyBytes []byte
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		switch t.Kind {
		case kdl.LBrace:
			depth++
		case kdl.RBrace:
			depth--
		case kdl.Ident:
			if depth != 0 || t.Value != "prefix" {
				continue
			}
			if found {
				return "", nil, fmt.Errorf("line %d: duplicate prefix node", t.Line)
			}
			found = true
			if i+1 >= len(toks) || toks[i+1].Kind != kdl.String {
				return "", nil, fmt.Errorf("line %d: expected quoted key after prefix", t.Line)
			}
			name = toks[i+1].Value
			if name == "" {
				return "", nil, fmt.Errorf("line %d: empty prefix key", toks[i+1].Line)
			}
			seqs, err := KeySequences(name, nil)
			if err != nil {
				return "", nil, fmt.Errorf("line %d: prefix: %w", toks[i+1].Line, err)
			}
			if len(seqs) != 1 {
				return "", nil, fmt.Errorf("line %d: prefix key must be one sequence", toks[i+1].Line)
			}
			keyBytes = seqs[0]
			i++
		}
	}
	if !found {
		seqs, err := KeySequences("ctrl+b", nil)
		if err != nil {
			return "", nil, err
		}
		return "ctrl+b", seqs[0], nil
	}
	return name, keyBytes, nil
}
