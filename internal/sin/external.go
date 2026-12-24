package sin

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// An external tool is a program named sin-tool-<name> on PATH. It describes
// itself with --describe and is invoked with a JSON argument object on stdin.
// This is the whole plugin API: no interface to implement, no import to add.
// The core stays small; every primitive is a process someone else maintains.
const toolPrefix = "sin-tool-"

type toolDescription struct {
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
	// Poll names the leading arguments whose call asks a question instead of
	// changing anything: a planner status, next or check. A call whose first
	// argument is one of these is never reported as a repeat, because the
	// orchestrating loop calls it every round by design. Absent means the tool
	// has no such argument and every repeat of it is reported.
	Poll []string `json:"poll"`
}

// discover walks SIN_TOOLS, then the operator's own sin-tools directory in dm's
// config directory, then the shipped set under <cfg.State>/tools, then PATH, and
// registers every sin-tool-* it finds. A tool that fails to describe itself is
// skipped and reported, never guessed.
//
// The order is the operator's: their own wrapper in SIN_TOOLS or in the config
// directory wins, and the shipped set always works without an install step.
func (r *registry) discover(env func(string) string) []string {
	notes := append([]string(nil), r.notes...)
	seen := map[string]bool{}
	var paths []string

	dirs := []string{}
	if v := env("SIN_TOOLS"); v != "" {
		dirs = append(dirs, filepath.SplitList(v)...)
	}
	if r.configDir != "" {
		dirs = append(dirs, filepath.Join(r.configDir, toolsName))
	}
	if r.toolsDir != "" {
		dirs = append(dirs, r.toolsDir)
	}
	dirs = append(dirs, filepath.SplitList(env("PATH"))...)

	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name, ok := strings.CutPrefix(e.Name(), toolPrefix)
			if !ok || name == "" || e.IsDir() {
				continue
			}
			path := filepath.Join(dir, e.Name())
			if info, err := e.Info(); err != nil || info.Mode()&0o111 == 0 {
				continue
			}
			if seen[name] {
				continue
			}
			if _, builtin := r.fns[name]; builtin {
				notes = append(notes, fmt.Sprintf("%s: builtin wins, external skipped", name))
				continue
			}
			seen[name] = true
			paths = append(paths, path)
		}
	}

	for _, path := range paths {
		name := strings.TrimPrefix(filepath.Base(path), toolPrefix)
		if _, err := r.registerExternal(name, path); err != nil {
			notes = append(notes, fmt.Sprintf("%s: %v", name, err))
		}
	}
	sort.Strings(notes)
	return notes
}

func (r *registry) registerExternal(name, path string) (toolSpec, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, path, "--describe")
	cmd.Env = os.Environ()
	out, err := cmd.Output()
	if err != nil {
		return toolSpec{}, fmt.Errorf("describe: %w", err)
	}

	var desc toolDescription
	if err := json.Unmarshal(out, &desc); err != nil {
		return toolSpec{}, fmt.Errorf("describe: %w", err)
	}
	if desc.Description == "" || desc.Parameters == nil {
		return toolSpec{}, fmt.Errorf("describe: description and parameters are required")
	}

	spec := toolSpec{
		origin:   filepath.Base(path),
		exposure: ExposureDirect,
		about:    desc.Description,
		decl: ToolDecl{Type: "function", Function: FuncDecl{
			Name:        name,
			Description: desc.Description,
			Parameters:  desc.Parameters,
		}},
		run: func(ctx context.Context, args json.RawMessage) string {
			return r.runExternal(ctx, path, args)
		},
	}
	if len(desc.Poll) > 0 {
		spec.poll = pollFirstArg(desc.Poll)
	}
	r.fns[name] = spec
	return spec, nil
}

// pollFirstArg builds the poll predicate for a wrapper that declares which
// leading arguments ask a question: a call is a poll when its args array's
// first element is one of them. A wrapper takes its own arguments in an args
// array, as the shipped plan wrapper does, so that element is the verb. An
// argument object that does not parse, or carries no args array, is not a
// poll: an exemption is never granted to a call sin could not read.
func pollFirstArg(verbs []string) func(json.RawMessage) bool {
	return func(raw json.RawMessage) bool {
		var a struct {
			Args []string `json:"args"`
		}
		if err := json.Unmarshal(raw, &a); err != nil || len(a.Args) == 0 {
			return false
		}
		for _, v := range verbs {
			if a.Args[0] == v {
				return true
			}
		}
		return false
	}
}

// runExternal sends the argument object to the tool's stdin in the runner, so
// an external tool travels the same road as bash: wherever the host runs it.
func (r *registry) runExternal(ctx context.Context, path string, args json.RawMessage) string {
	if !json.Valid(args) {
		return "error: arguments are not valid JSON"
	}

	ctx, cancel := context.WithTimeout(ctx, 300*time.Second)
	defer cancel()

	cmdline := fmt.Sprintf("printf '%%s' %s | %s", shellQuote(string(args)), shellQuote(path))
	out, code, err := r.sh.Exec(ctx, cmdline)
	if err != nil {
		if out == "" {
			return "error: " + err.Error()
		}
		return clip(out+"\nerror: "+err.Error(), 32*1024)
	}
	out = strings.TrimRight(out, "\n")
	if strings.TrimSpace(out) == "" {
		out = "(no output)"
	}
	if code != 0 {
		out += fmt.Sprintf("\nexit: %d", code)
	}
	return clip(out, 32*1024)
}

// shellQuote wraps one argument for /bin/sh.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
