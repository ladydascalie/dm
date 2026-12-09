package sin

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// The batch door: one script, one interpreter, one result. It exists so a model
// can do the whole job in one call instead of a dozen tool calls.
const (
	// RuntimeAuto probes the interpreters in probeOrder and takes the first
	// one the PATH resolves.
	RuntimeAuto = "auto"

	// runOutputCap is what one call may put in the model's context. A batch
	// script prints one value, so more than this is a script that forgot the
	// contract.
	runOutputCap = 8 * 1024
)

// probeOrder is the fixed order auto walks. python3 comes first because it is
// the most common, lua next because it is small, and node and deno last because
// they start slowly.
var probeOrder = []string{"python3", "lua", "node", "deno"}

// interpreterExt is the file extension a script gets for one interpreter, so
// the interpreter recognises its own input.
var interpreterExt = map[string]string{
	"python3": ".py",
	"python":  ".py",
	"lua":     ".lua",
	"node":    ".js",
	"deno":    ".js",
}

// interpreterArgs is the subcommand an interpreter needs before the script.
var interpreterArgs = map[string][]string{
	"deno": {"run"},
}

// runtimeSet names everything config.kdl and SIN_RUNTIME accept.
const runtimeSet = "python3, python, lua, node, deno, auto"

// addRun registers the batch door. Its description is the whole contract: the
// model sees this and nothing else.
func (r *registry) addRun() {
	// The description names the interpreter a call with no language gets, so
	// the model reads the default instead of guessing. It resolves through the
	// same function --config prints with, so the two cannot disagree.
	language := "python3, python, lua, node or deno."
	clause := "Language names one of the known interpreters; nothing is installed to default to, so pass one."
	if name, _, err := runtimeDefault(r.runtime); err == nil {
		language += " Defaults to " + name + "."
		clause = "Language names one of the known interpreters and defaults to " + name + "."
	}
	r.add("run", "The batch door: one script per call. Write the whole job in one script. "+
		"Print only the value the next step needs, because the output is capped. "+
		"Call the sin-tool-* programs as subprocesses when the script needs a tool. "+
		clause,
		object(map[string]any{
			"script":   strProp("The whole job, in one script."),
			"language": strProp(language),
		}, "script"), r.runTool)
}

// runtimeDefault resolves the interpreter a call with no language gets. The
// --config row and the run tool's description both read it, so the print and
// the call answer with one interpreter.
func runtimeDefault(configured string) (name, path string, err error) {
	return pickRuntime("", configured, exec.LookPath)
}

// runTool writes the script to a temp file, runs it through the same Runner
// bash uses, and removes the file on every path.
func (r *registry) runTool(ctx context.Context, raw json.RawMessage) string {
	var a struct {
		Script   string `json:"script"`
		Language string `json:"language"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return "error: " + err.Error()
	}
	if strings.TrimSpace(a.Script) == "" {
		return "error: script is empty"
	}

	name, path, err := pickRuntime(a.Language, r.runtime, exec.LookPath)
	if err != nil {
		return "error: " + err.Error()
	}

	f, err := os.CreateTemp("", "sin-run-*"+interpreterExt[name])
	if err != nil {
		return "error: " + err.Error()
	}
	script := f.Name()
	defer func() { _ = os.Remove(script) }()
	if _, err := f.WriteString(a.Script); err != nil {
		_ = f.Close()
		return "error: " + err.Error()
	}
	if err := f.Close(); err != nil {
		return "error: " + err.Error()
	}

	// The resolved interpreter path is quoted and run as it was found, so the
	// node on PATH is the node the operator has, bundled or not.
	argv := append([]string{path}, interpreterArgs[name]...)
	argv = append(argv, script)
	quoted := make([]string, len(argv))
	for i, s := range argv {
		quoted[i] = shellQuote(s)
	}
	cmdline := strings.Join(quoted, " ")

	ctx, cancel := context.WithTimeout(ctx, 300*time.Second)
	defer cancel()

	out, code, err := r.sh.Exec(ctx, cmdline)
	if err != nil {
		if out == "" {
			return "error: " + err.Error()
		}
		return clip(out+"\nerror: "+err.Error(), runOutputCap)
	}
	out = strings.TrimRight(out, "\n")
	if strings.TrimSpace(out) == "" {
		out = "(no output)"
	}
	if code != 0 {
		out += fmt.Sprintf("\nexit: %d", code)
	}
	return clip(out, runOutputCap)
}

// pickRuntime resolves the interpreter for one call. The call's language wins
// over the configured runtime, and auto probes the PATH in its fixed order.
// Resolution is at call time, so an install lands without a restart.
func pickRuntime(language, configured string, look func(string) (string, error)) (name, path string, err error) {
	if language != "" {
		if !knownRuntime(language) {
			return "", "", fmt.Errorf("language %q is not one of %s", language, runtimeSet)
		}
		return lookRuntime(language, look)
	}
	if configured == "" {
		configured = RuntimeAuto
	}
	if configured != RuntimeAuto {
		return lookRuntime(configured, look)
	}
	for _, candidate := range probeOrder {
		if p, err := look(candidate); err == nil {
			return candidate, p, nil
		}
	}
	return "", "", fmt.Errorf("no python3, lua, node or deno on PATH: install it or set SIN_RUNTIME=<one of python3, lua, node, deno>")
}

// lookRuntime resolves one named interpreter or says how to fix it.
func lookRuntime(name string, look func(string) (string, error)) (string, string, error) {
	path, err := look(name)
	if err != nil {
		return "", "", fmt.Errorf("no %s on PATH: install it or set SIN_RUNTIME=<one of python3, lua, node, deno>", name)
	}
	return name, path, nil
}

// knownRuntime reports whether sin can drive this interpreter.
func knownRuntime(name string) bool {
	_, ok := interpreterExt[name]
	return ok
}

// runtimeSetting resolves the configured runtime. The environment wins over the
// file, and a value that names nothing sin can drive is refused at load.
func runtimeSetting(file, env string) (string, error) {
	v := file
	if env != "" {
		v = env
	}
	if v == "" {
		return RuntimeAuto, nil
	}
	if v != RuntimeAuto && !knownRuntime(v) {
		// The environment states a name with no file and no line, so the
		// refusal carries neither. A name from the file is refused at its line
		// when the file is parsed.
		return "", refusal(0, "runtime %q is not one of %s", v, runtimeSet)
	}
	return v, nil
}
