package keymap

import (
	"fmt"
	"path/filepath"
	"strings"

	"dm/internal/kdl"
)

// pluginBlock is one plugin declaration being read: its name and line, the
// declaration the keys fill, and the key being read.
type pluginBlock struct {
	name    string
	line    int
	p       Plugin
	key     string
	keyLine int
}

// closePluginBlock ends a plugin block: exec and where are required, so a
// declaration without one is refused at the closing brace.
func closePluginBlock(toks []kdl.Token, i int, b *pluginBlock) (Plugin, int, error) {
	i++
	if len(b.p.Exec) == 0 {
		return Plugin{}, i, fmt.Errorf("line %d: plugin %q needs exec", b.line, b.name)
	}
	if b.p.Where == "" {
		return Plugin{}, i, fmt.Errorf("line %d: plugin %q needs where", b.line, b.name)
	}
	return b.p, i, nil
}

// parsePluginField reads one key of a plugin block and returns the index past
// its value.
func parsePluginField(toks []kdl.Token, i int, b *pluginBlock) (int, error) {
	switch b.key {
	case "exec":
		return parsePluginExec(toks, i, b)
	case "cwd":
		return parsePluginCwd(toks, i, b)
	case "where":
		return parsePluginWhere(toks, i, b)
	case "env":
		return parsePluginEnv(toks, i, b)
	}
	return i, fmt.Errorf("line %d: unknown key %q in plugin %q", b.keyLine, b.key, b.name)
}

// parsePluginExec reads the exec argument list: one or more argv words, every
// one of which the pane flag can carry back, and an absolute program.
func parsePluginExec(toks []kdl.Token, i int, b *pluginBlock) (int, error) {
	if len(b.p.Exec) > 0 {
		return i, fmt.Errorf("line %d: duplicate exec in plugin %q", b.keyLine, b.name)
	}
	for i < len(toks) && toks[i].Kind == kdl.String {
		if err := checkExecWord(toks[i].Value); err != nil {
			return i, fmt.Errorf("line %d: %w", toks[i].Line, err)
		}
		b.p.Exec = append(b.p.Exec, toks[i].Value)
		i++
	}
	if len(b.p.Exec) == 0 {
		return i, fmt.Errorf("line %d: exec in plugin %q needs a program", b.keyLine, b.name)
	}
	if !filepath.IsAbs(b.p.Exec[0]) {
		return i, fmt.Errorf("line %d: exec in plugin %q must be an absolute path, got %q", b.keyLine, b.name, b.p.Exec[0])
	}
	return i, nil
}

// parsePluginCwd reads the folder the plugin runs in.
func parsePluginCwd(toks []kdl.Token, i int, b *pluginBlock) (int, error) {
	if b.p.Cwd != "" {
		return i, fmt.Errorf("line %d: duplicate cwd in plugin %q", b.keyLine, b.name)
	}
	if i >= len(toks) || toks[i].Kind != kdl.String {
		return i, fmt.Errorf("line %d: expected a quoted folder after cwd", b.keyLine)
	}
	v := toks[i].Value
	if v == "" {
		return i, fmt.Errorf("line %d: cwd must not be empty", toks[i].Line)
	}
	if !filepath.IsAbs(v) {
		return i, fmt.Errorf("line %d: cwd must be an absolute path, got %q", toks[i].Line, v)
	}
	if strings.ContainsRune(v, '\x00') {
		return i, fmt.Errorf("line %d: cwd contains a NUL byte", toks[i].Line)
	}
	b.p.Cwd = v
	return i + 1, nil
}

// parsePluginWhere reads where the plugin's pane opens.
func parsePluginWhere(toks []kdl.Token, i int, b *pluginBlock) (int, error) {
	if b.p.Where != "" {
		return i, fmt.Errorf("line %d: duplicate where in plugin %q", b.keyLine, b.name)
	}
	if i >= len(toks) || toks[i].Kind != kdl.String {
		return i, fmt.Errorf("line %d: expected a quoted placement after where", b.keyLine)
	}
	if v := toks[i].Value; v != "split" && v != "window" {
		return i, fmt.Errorf("line %d: where in plugin %q must be \"split\" or \"window\", got %q", toks[i].Line, b.name, v)
	}
	b.p.Where = toks[i].Value
	return i + 1, nil
}

// parsePluginEnv reads one KEY=VALUE the plugin adds to its environment.
func parsePluginEnv(toks []kdl.Token, i int, b *pluginBlock) (int, error) {
	if i >= len(toks) || toks[i].Kind != kdl.String {
		return i, fmt.Errorf("line %d: expected a quoted KEY=VALUE after env", b.keyLine)
	}
	if err := checkPluginEnv(b.p.Env, toks[i].Value); err != nil {
		return i, fmt.Errorf("line %d: %w", toks[i].Line, err)
	}
	b.p.Env = append(b.p.Env, toks[i].Value)
	return i + 1, nil
}
