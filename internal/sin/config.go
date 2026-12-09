package sin

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// DefaultModel is what a config with no model runs on.
const DefaultModel = "deepseek/deepseek-v4.1-flash-1017"

// DefaultTurnLimit is the fallback cap for a turn with no fold to derive from.
// Zero disables the cap.
const DefaultTurnLimit = 200000

// defaultTurnLimit is the cap a turn gets when neither the file nor the
// environment sets one. A turn may run maxRounds rounds, and every round
// re-sends the folded prompt, so the worst honest turn is maxRounds prompts of
// Budget size. Deriving the cap keeps it tied to the fold: raise the budget and
// the cap follows.
//
// A budget of zero switches the fold off. The prompt then has no size to
// derive from, so the fallback guards the turn instead.
func defaultTurnLimit(budget int) int {
	if budget <= 0 {
		return DefaultTurnLimit
	}
	return maxRounds * budget
}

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
	// the conversation into a summary. Zero disables compaction.
	Budget int
	// TurnLimit is the tokens one turn may spend. Zero disables the cap.
	TurnLimit int
	// Runtime names the interpreter the run tool drives. "auto" probes the
	// PATH at call time; any other value must resolve at call time.
	Runtime string
}

// fileSettings is what ~/.config/sin/config.json may set. Env wins over it, so
// a one-off run never needs an edit.
type fileSettings struct {
	Model     string `json:"model"`
	Budget    *int   `json:"budget"`
	TurnLimit *int   `json:"turn_limit"`
	Runtime   string `json:"runtime"`
}

// LoadConfig resolves the config: the file, then the environment, then the
// defaults, and the key last because resolving it may run a command.
func LoadConfig() (Config, error) {
	dir := filepath.Join(configHome(), "sin")
	c := Config{
		Model:   os.Getenv("SIN_MODEL"),
		Dir:     dir,
		State:   filepath.Join(stateHome(), "sin"),
		Budget:  32000,
		Runtime: RuntimeAuto,
	}
	// turnSet records an explicit cap. Without one the cap is derived from the
	// budget once the budget is final, because the file may set one and the
	// environment may overrule it.
	turnSet := false

	fs, err := readSettings(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sin: config.json: %v\n", err)
	}
	if fs.Model != "" {
		c.Model = fs.Model
	}
	if fs.Budget != nil && *fs.Budget >= 0 {
		c.Budget = *fs.Budget
	}
	if fs.TurnLimit != nil && *fs.TurnLimit >= 0 {
		c.TurnLimit = *fs.TurnLimit
		turnSet = true
	}

	if c.Model == "" {
		c.Model = DefaultModel
	}
	if v := os.Getenv("SIN_BUDGET"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			c.Budget = n
		}
	}
	if v := os.Getenv("SIN_TURN_LIMIT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			c.TurnLimit = n
			turnSet = true
		}
	}
	if v := os.Getenv("SIN_MODEL"); v != "" {
		c.Model = v
	}
	runtime, err := runtimeSetting(fs.Runtime, os.Getenv("SIN_RUNTIME"))
	if err != nil {
		return c, err
	}
	c.Runtime = runtime

	if !turnSet {
		c.TurnLimit = defaultTurnLimit(c.Budget)
	}

	wd, err := os.Getwd()
	if err != nil {
		return c, err
	}
	c.Workspace = wd

	key, from, err := apiKey(dir)
	if err != nil {
		return c, err
	}
	c.Key, c.KeyFrom = key, from
	return c, nil
}

// readSettings reads ~/.config/sin/config.json. A missing file is zero
// settings, not an error.
func readSettings(dir string) (fileSettings, error) {
	var fs fileSettings
	b, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return fs, nil
		}
		return fs, err
	}
	err = json.Unmarshal(b, &fs)
	return fs, err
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
