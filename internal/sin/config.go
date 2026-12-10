package sin

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"dm/internal/kdl"
)

// DefaultModel is what a config with no model runs on.
const DefaultModel = "deepseek/deepseek-v4.1-flash-1017"

// DefaultRounds is how many model rounds a turn may run before the gate asks
// the operator whether to carry on. It is the fallback for a config that sets
// no allowance.
//
// The number is the point where the gate asks, not where a turn stops, so it
// can afford to be generous: one long turn is often a whole task, and a
// question at 24 rounds turns routine work into an interruption. Four times
// that is the floor.
const DefaultRounds = 96

// DefaultBudget is the fold threshold for a model whose window the catalog
// cannot name. It is a fallback, not a policy: a session that knows the window
// folds at three quarters of it.
const DefaultBudget = 32000

// Config is everything the core needs. Nothing here is a plugin point.
type Config struct {
	Model     string
	Key       string
	Workspace string
	// Dir is sin's own config directory: prompt override, key, config file.
	Dir     string
	State   string
	KeyFrom string
	// Budget is the prompt size at which the harness folds the older part of
	// the conversation into a summary. The file or SIN_BUDGET may name it; a
	// session with neither takes three quarters of the model's window. Zero
	// disables compaction.
	Budget int
	// BudgetFrom names what set the threshold: "config", "env", "window" or
	// "default". The report prints it, because a number alone does not say
	// whether the operator set it or the model's window did.
	BudgetFrom string
	// Window is the context window the catalog names for the model, or zero
	// when it names none. The threshold derives from it.
	Window int
	// TurnLimit is the tokens one turn may spend. Zero is the default and
	// means no cap: the round allowance already bounds a turn, and a cap
	// derived from rounds times budget was a second way to say the same thing
	// that asked the operator twice at one boundary. Only the file or
	// SIN_TURN_LIMIT turns it on, and then it asks its own question, doubling
	// on a Continue for the rest of the turn.
	TurnLimit int
	// Rounds is the turn's allowance: how many model rounds run before the
	// gate asks the operator whether to carry on.
	Rounds int
	// Runtime names the interpreter the run tool drives. "auto" probes the
	// PATH at call time; any other value must resolve at call time.
	Runtime string
	// SkillsHide names the skills sin does not advertise: one shell-style
	// pattern per entry, matched against the skill's name. The skill is still
	// the model's to load by name, so it is a lazy load and not a loss. The
	// file it lives in is untouched, so pi keeps advertising the skills this
	// runtime does not pay for on every call.
	SkillsHide []string
}

// configName is the settings file inside sin's config dir.
const configName = "config.kdl"

// staleConfigName is the JSON file sin used to read. It is named on stderr when
// it is the only settings file present, and never parsed.
const staleConfigName = "config.json"

// ConfigError is a refused settings file: the path it was read from, the line
// the bad setting sits on, and what is wrong with it. It is distinct from every
// other load failure, so a caller can refuse a file without also refusing a
// missing key. A refusal from the environment has no path and no line.
type ConfigError struct {
	Path string
	Line int
	Err  error
}

// Error prints the file and the line before the reason, so a refusal reads as
// a place to go and fix, not a puzzle.
func (e *ConfigError) Error() string {
	switch {
	case e.Path != "" && e.Line > 0:
		return fmt.Sprintf("%s: line %d: %v", e.Path, e.Line, e.Err)
	case e.Path != "":
		return fmt.Sprintf("%s: %v", e.Path, e.Err)
	case e.Line > 0:
		return fmt.Sprintf("line %d: %v", e.Line, e.Err)
	}
	return e.Err.Error()
}

// Unwrap keeps the reason reachable, so errors.Is still finds it.
func (e *ConfigError) Unwrap() error { return e.Err }

// refusal names one line's problem. It is the only way a setting is refused, so
// every refusal carries the same type.
func refusal(line int, format string, args ...any) *ConfigError {
	return &ConfigError{Line: line, Err: fmt.Errorf(format, args...)}
}

// scanRefusal carries a scanner's refusal over. The scanner puts the line in
// its message; it moves to the field here, so the printed form names the line
// once.
func scanRefusal(err error) *ConfigError {
	rest, ok := strings.CutPrefix(err.Error(), "line ")
	if !ok {
		return &ConfigError{Err: err}
	}
	num, reason, ok := strings.Cut(rest, ": ")
	if !ok {
		return &ConfigError{Err: err}
	}
	line, convErr := strconv.Atoi(num)
	if convErr != nil {
		return &ConfigError{Err: err}
	}
	return &ConfigError{Line: line, Err: errors.New(reason)}
}

// withPath puts the file a refusal came from on it. A parse refusal knows its
// line; only the reader knows the path.
func withPath(err error, path string) error {
	var ce *ConfigError
	if errors.As(err, &ce) {
		e := *ce
		e.Path = path
		return &e
	}
	return &ConfigError{Path: path, Err: err}
}

// refuseLoad drops a half-built Config when the file is refused: no caller may
// print a model row the file never set, or a default dressed as a setting.
func refuseLoad(c Config, err error) (Config, error) {
	var ce *ConfigError
	if errors.As(err, &ce) {
		return Config{}, err
	}
	return c, err
}

// fileSettings is what Dir/config.kdl may set. Env wins over it, so a one-off
// run never needs an edit.
type fileSettings struct {
	Model     string
	Budget    *int
	TurnLimit *int
	Rounds    *int
	Runtime   string
	// MCPConfig moves the MCP file a run reads.
	MCPConfig string
	// SkillsHide are the skills sin keeps out of the advertisement.
	SkillsHide []string
}

// LoadConfig resolves the config: the file, then the environment, then the
// defaults, and the key last because resolving it may run a command.
func LoadConfig() (Config, error) {
	dir := filepath.Join(configHome(), "sin")
	c := Config{
		Model:   os.Getenv("SIN_MODEL"),
		Dir:     dir,
		State:   filepath.Join(stateHome(), "sin"),
		Budget:  DefaultBudget,
		Rounds:  DefaultRounds,
		Runtime: RuntimeAuto,
	}
	fs, err := readSettings(dir)
	if err != nil {
		return refuseLoad(c, err)
	}
	if fs.Model != "" {
		c.Model = fs.Model
	}
	if fs.Budget != nil {
		c.Budget = *fs.Budget
	}
	if fs.TurnLimit != nil {
		c.TurnLimit = *fs.TurnLimit
	}
	if fs.Rounds != nil {
		c.Rounds = *fs.Rounds
	}
	c.SkillsHide = fs.SkillsHide

	if c.Model == "" {
		c.Model = DefaultModel
	}
	if v := os.Getenv("SIN_TURN_LIMIT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			c.TurnLimit = n
		}
	}
	if v := os.Getenv("SIN_MODEL"); v != "" {
		c.Model = v
	}
	// The allowance is a count, never a switch: a turn of no rounds cannot
	// answer, so a value below one is refused where a script reads it.
	if v := os.Getenv("SIN_ROUNDS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return refuseLoad(c, &ConfigError{Err: fmt.Errorf("SIN_ROUNDS wants an integer, got %q", v)})
		}
		if n < 1 {
			return refuseLoad(c, &ConfigError{Err: fmt.Errorf("SIN_ROUNDS is %d: give at least 1", n)})
		}
		c.Rounds = n
	}
	runtime, err := runtimeSetting(fs.Runtime, os.Getenv("SIN_RUNTIME"))
	if err != nil {
		return refuseLoad(c, err)
	}
	c.Runtime = runtime

	wd, err := os.Getwd()
	if err != nil {
		return c, err
	}
	c.Workspace = wd

	// The fold threshold resolves last, because the window it may derive from
	// is the one the final model names. The operator's number wins over the
	// window, and SIN_BUDGET's over the file's. Nothing said means three
	// quarters of the window, and the flat default only when the catalog names
	// no window at all.
	c.Window = catalogWindow(c.Model)
	if v := os.Getenv("SIN_BUDGET"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			c.Budget, c.BudgetFrom = n, "env"
		}
	}
	if c.BudgetFrom == "" && fs.Budget != nil {
		c.Budget, c.BudgetFrom = *fs.Budget, "config"
	}
	if c.BudgetFrom == "" {
		c.Budget, c.BudgetFrom = FoldBudget(c.Window), "window"
		if c.Window == 0 {
			c.BudgetFrom = "default"
		}
	}

	key, from, err := apiKey(dir)
	if err != nil {
		return c, err
	}
	c.Key, c.KeyFrom = key, from
	return c, nil
}

// readSettings reads Dir/config.kdl. A missing file is zero settings, not an
// error. A stale config.json beside it is named once, and never read: when the
// KDL file is absent the loader warns and keeps the defaults, and when the KDL
// file is present it says nothing. A malformed file is an error naming the path.
func readSettings(dir string) (fileSettings, error) {
	path := filepath.Join(dir, configName)
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			if fileExists(filepath.Join(dir, staleConfigName)) {
				fmt.Fprintf(os.Stderr, "sin: %s is no longer read; settings live in %s\n", staleConfigName, configName)
			}
			return fileSettings{}, nil
		}
		return fileSettings{}, fmt.Errorf("%s: %w", path, err)
	}
	fs, err := parseSettings(string(b))
	if err != nil {
		return fileSettings{}, withPath(err, path)
	}
	return fs, nil
}

// parseSettings reads the KDL settings shape: one node per line, a kebab-case
// name and its values. Every node takes one value but skills-hide, which takes
// as many as it lists. Comments and blank lines are the scanner's business. An
// unknown node, a repeated node and an ill-typed value are refused with the
// line.
func parseSettings(src string) (fileSettings, error) {
	var fs fileSettings
	toks, err := kdl.Scan(src)
	if err != nil {
		return fs, scanRefusal(err)
	}
	// seen holds the nodes the file already set, so a repeat is named at the
	// line the second one sits on.
	seen := make(map[string]bool, 4)
	for i := 0; i < len(toks); {
		t := toks[i]
		if t.Kind == kdl.EOF {
			break
		}
		if t.Kind != kdl.Ident || !t.Bol {
			return fs, refusal(t.Line, "expected a node name, got %q", t.Value)
		}
		switch t.Value {
		case "model", "budget", "turn-limit", "rounds", "runtime", "mcp-config", "skills-hide":
		default:
			return fs, refusal(t.Line, "unknown node %q", t.Value)
		}
		if seen[t.Value] {
			return fs, refusal(t.Line, "%s is set twice", t.Value)
		}
		seen[t.Value] = true

		var vals []kdl.Token
		for i++; i < len(toks); i++ {
			v := toks[i]
			if v.Kind == kdl.EOF || v.Bol || v.Kind == kdl.RBrace {
				break
			}
			if v.Kind == kdl.LBrace {
				return fs, refusal(t.Line, "%s takes no block", t.Value)
			}
			vals = append(vals, v)
		}
		if t.Value == "skills-hide" {
			// The one node with a list: each value is a name or a pattern.
			if len(vals) == 0 {
				return fs, refusal(t.Line, "%s takes at least one value", t.Value)
			}
			for _, v := range vals {
				if err := setSetting(&fs, t.Value, v); err != nil {
					return fs, err
				}
			}
			continue
		}
		if len(vals) != 1 {
			return fs, refusal(t.Line, "%s takes one value", t.Value)
		}
		if err := setSetting(&fs, t.Value, vals[0]); err != nil {
			return fs, err
		}
	}
	return fs, nil
}

// setSetting assigns one node's value. A model and a runtime are strings; a
// budget and a turn limit are non-negative integers, quoted or bare; a round
// count is an integer of at least one.
func setSetting(fs *fileSettings, name string, v kdl.Token) error {
	switch name {
	case "mcp-config":
		if v.Kind != kdl.String {
			return refusal(v.Line, "%s wants a string, got %q", name, v.Value)
		}
		fs.MCPConfig = v.Value
		return nil
	case "skills-hide":
		if v.Kind != kdl.String {
			return refusal(v.Line, "%s wants a string, got %q", name, v.Value)
		}
		// A pattern is checked where it is written, so discovery never has to
		// guess what a malformed one meant.
		if _, err := path.Match(v.Value, ""); err != nil {
			return refusal(v.Line, "%s %q is not a pattern: %v", name, v.Value, err)
		}
		fs.SkillsHide = append(fs.SkillsHide, v.Value)
		return nil
	case "model", "runtime":
		if v.Kind != kdl.String {
			return refusal(v.Line, "%s wants a string, got %q", name, v.Value)
		}
		if name == "model" {
			fs.Model = v.Value
			return nil
		}
		// The runtime is checked where the file states it, so a name sin
		// cannot drive is refused at its own line rather than at load.
		if v.Value != RuntimeAuto && !knownRuntime(v.Value) {
			return refusal(v.Line, "runtime %q is not one of %s", v.Value, runtimeSet)
		}
		fs.Runtime = v.Value
		return nil
	}
	n, err := strconv.Atoi(v.Value)
	if name == "rounds" {
		// A round count has a floor as well as a type: a turn of no rounds
		// cannot answer, so the gate would ask before the first call.
		if err != nil || n < 1 {
			return refusal(v.Line, "rounds wants a whole number of rounds, at least 1, got %q", v.Value)
		}
		fs.Rounds = &n
		return nil
	}
	if err != nil || n < 0 {
		return refusal(v.Line, "%s wants a non-negative integer, got %q", name, v.Value)
	}
	if name == "budget" {
		fs.Budget = &n
	} else {
		fs.TurnLimit = &n
	}
	return nil
}

// apiKey resolves the OpenRouter key: env first, then sin's own config, then
// pi's auth store so the two harnesses share one credential.
func apiKey(dir string) (key, from string, err error) {
	if k := os.Getenv("OPENROUTER_API_KEY"); k != "" {
		k, err = resolveSecret(k)
		return k, "OPENROUTER_API_KEY", err
	}

	path := filepath.Join(dir, "key")
	if fileExists(path) {
		b, err := os.ReadFile(path)
		if err != nil {
			return "", "", err
		}
		k, err := resolveSecret(strings.TrimSpace(string(b)))
		return k, path, err
	}

	// Pi's auth store is a convenience, not a dependency: any sin config that
	// names a key wins over it.
	authPath := filepath.Join(homeDir(), ".pi", "agent", "auth.json")
	b, err := os.ReadFile(authPath)
	if err != nil {
		return "", "", errors.New("no OpenRouter key: set OPENROUTER_API_KEY or write " + filepath.Join(dir, "key"))
	}
	var store map[string]struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(b, &store); err != nil {
		return "", "", fmt.Errorf("parse %s: %w", authPath, err)
	}
	entry, ok := store["openrouter"]
	if !ok || entry.Key == "" {
		return "", "", errors.New("no openrouter entry in " + authPath)
	}
	k, err := resolveSecret(entry.Key)
	return k, authPath + " (openrouter)", err
}

// resolveSecret honours pi's leading "!" indirection, which runs the rest as a
// shell command and uses its output as the secret.
func resolveSecret(v string) (string, error) {
	v = strings.TrimSpace(v)
	if !strings.HasPrefix(v, "!") {
		return v, nil
	}
	out, err := exec.Command("/bin/sh", "-c", strings.TrimPrefix(v, "!")).Output()
	if err != nil {
		return "", fmt.Errorf("key command: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// ScratchRoot is where every session keeps the probe files that must not land
// in the checkout. A config with no state root has none.
func ScratchRoot(state string) string {
	if state == "" {
		return ""
	}
	return filepath.Join(state, "scratch")
}

// ScratchDir is one session's scratch directory. The session name is already a
// file name under the state root, so the directory needs no second rule.
func ScratchDir(state, session string) string {
	root := ScratchRoot(state)
	if root == "" || session == "" {
		return ""
	}
	return filepath.Join(root, session)
}

func stateHome() string {
	if v := os.Getenv("XDG_STATE_HOME"); v != "" {
		return v
	}
	return filepath.Join(homeDir(), ".local", "state")
}

func configHome() string {
	if v := os.Getenv("XDG_CONFIG_HOME"); v != "" {
		return v
	}
	return filepath.Join(homeDir(), ".config")
}

func homeDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
