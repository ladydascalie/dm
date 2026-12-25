package sin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"dm/internal/kdl"
)

// DefaultModel is what a config with no model runs on.
const DefaultModel = "deepseek/deepseek-v4.1-flash-1017"

// Config is everything the core needs. Nothing here is a plugin point.
type Config struct {
	Model string
	// Key is the OpenRouter key. It is never used for a custom provider.
	Key string
	// ProviderURL is an OpenAI-compatible API base. Empty selects OpenRouter.
	ProviderURL string
	// ProviderKey is the optional custom-provider key. It is resolved only when
	// ProviderURL is set, and never falls back to Key.
	ProviderKey     string
	ProviderKeyFrom string
	// Keys is the keys block sin.kdl carries, in file order: the named keys a
	// session may switch between. Each entry holds a secret, so KeyNames is the
	// same list without the values and a view lists that one.
	Keys []KeyEntry
	// KeyName is which named key this session runs on. It is empty when the key
	// came from the environment, sin-key or pi's auth store.
	KeyName string
	// KeyNames are the names the keys block holds, in file order.
	KeyNames []string
	// Workspace is the directory the tools are confined to.
	Workspace string
	// Dir is dm's config directory, the same one dm reads its own config from.
	// sin keeps no directory of its own: its settings, its prompt override, its
	// key, its tools and its MCP list are sin-named files in this one.
	Dir     string
	State   string
	KeyFrom string
	// Window is the context window the catalog names for the model, or zero
	// when it names none. The meter measures a prompt against it, and the fold
	// is never the harness's own idea, so it is a warning and nothing else.
	Window int
	// TurnLimit is the tokens one turn may spend. Zero is the default and
	// means no cap: the round allowance already bounds a turn, and a cap
	// derived from rounds times budget was a second way to say the same thing
	// that asked the operator twice at one boundary. Only the file or
	// SIN_TURN_LIMIT turns it on, and then it asks its own question, doubling
	// on a Continue for the rest of the turn.
	TurnLimit int
	// Rounds is the turn's cap: how many model rounds run before the gate asks
	// the operator whether to carry on. Zero is no cap, and that is the
	// default: a turn runs until the model stops or the operator aborts it.
	// Nothing else invents an allowance, because a number the operator never
	// set is a question they never asked for.
	Rounds int
	// RouteFloor is the context window a routed host must hold: the guard's
	// context floor. The file sets it with `route-context`, SIN_ROUTE_CONTEXT
	// overrides the file for one run, and a session may move it. Zero is no
	// floor, which is the setting's `off`; a config that names none runs at
	// RouteFloorDefault.
	RouteFloor int
	// Runtime names the interpreter the run tool drives. "auto" probes the
	// PATH at call time; any other value must resolve at call time.
	Runtime string
	// SkillsHide names the skills sin does not advertise: one shell-style
	// pattern per entry, matched against the skill's name. The skill is still
	// the model's to load by name, so it is a lazy load and not a loss. The
	// file it lives in is untouched, so pi keeps advertising the skills this
	// runtime does not pay for on every call.
	SkillsHide []string
	// StateDaysKept is how old a log or a scratch directory must be before the
	// janitor removes it. It is a count, never a switch: a value below one is
	// refused where it is written, and the file's absence runs at
	// StateDaysKeptDefault.
	StateDaysKept int
	// OtelEndpoint is SIN_OTEL_ENDPOINT: the collector sin sends its spans to.
	// Empty is off, which is the default, and it is never a config error: the
	// exporter reports a bad endpoint itself, and a broken trace must not stop
	// a session.
	OtelEndpoint string
	// GateOn is the tool gate for this repository: every tool call asks until
	// the operator allows that exact call. It is opt-in per repository and off
	// by default, because a gate in an ordinary code repository is noise. The
	// store holds the toggle and the entries, so it survives the session.
	GateOn bool
	// GatePath is the allow store this session read, empty when the workspace
	// has no origin to key one by.
	GatePath string
	// GateRepo is the normalized origin upstream the gate is keyed by.
	GateRepo string
	// GateHash is the sha256 of the store file at load. The gate re-checks it
	// at every call, so a store that changed under a running session refuses
	// its entries.
	GateHash string
	// GateEntries is how many calls the store allows, for the report.
	GateEntries int
	// GateNote is why the store could not be read. A refused store does not
	// refuse the session: the gate asks for every call, and this says why.
	GateNote string
}

// configName is sin's settings file inside dm's config directory. sin keeps no
// directory of its own: every file it reads from the config root is a dm file
// with a sin prefix, so there is one config dir to back up, one to document and
// one to inspect.
const configName = "sin.kdl"

// The other leaves sin reads from the config root. Each one is a dm file whose
// name says whose it is, so nothing in the config root is sin's alone.
const (
	// promptName overrides the embedded system prompt.
	promptName = "sin-system.md"
	// keyName holds the OpenRouter key, or a !command that prints it.
	keyName = "sin-key"
	// toolsName is the operator's own sin-tool-* directory. sin only reads it.
	toolsName = "sin-tools"
	// mcpName is the MCP server list, in the shape every MCP client uses.
	mcpName = "sin-mcp.json"
)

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

// KeyEntry is one named key from sin.kdl's keys block: the name an operator
// types and the value it stands for. The value is a literal key or a !command,
// exactly as sin-key is, so the block carries no second secret grammar.
type KeyEntry struct {
	Name  string
	Value string
}

// fileSettings is what sin.kdl in dm's config directory may set. Env wins over
// it, so a one-off run never needs an edit.
type fileSettings struct {
	Model       string
	ProviderURL string
	ProviderKey string
	TurnLimit   *int
	Rounds      *int
	RouteFloor  *int
	Runtime     string
	// MCPConfig moves the MCP file a run reads.
	MCPConfig string
	// StateDaysKept is the pruner's window, in days. Nil is a file that names
	// none, which runs at StateDaysKeptDefault.
	StateDaysKept *int
	// SkillsHide are the skills sin keeps out of the advertisement.
	SkillsHide []string
	// Keys is the keys block, in file order. A block with no children is no
	// block: nothing names a key, so nothing is reachable.
	Keys []KeyEntry
	// DefaultKey names the entry a session runs on, and DefaultKeySet records
	// that the node was written at all. An empty name is a value like any
	// other, so the node's presence is its own fact: a file with no default-key
	// node runs on the first entry, and default-key "" names nothing.
	DefaultKey    string
	DefaultKeySet bool
}

// LoadConfig resolves the config: the file, then the environment, then the
// defaults, and the key last because resolving it may run a command.
func LoadConfig() (Config, error) {
	dir := dmConfigDir()
	c := Config{
		Model:         os.Getenv("SIN_MODEL"),
		Dir:           dir,
		State:         filepath.Join(stateHome(), "sin"),
		Runtime:       RuntimeAuto,
		RouteFloor:    RouteFloorDefault,
		StateDaysKept: StateDaysKeptDefault,
	}
	fs, err := readSettings(filepath.Join(dir, configName))
	if err != nil {
		return refuseLoad(c, err)
	}
	if fs.Model != "" {
		c.Model = fs.Model
	}
	c.ProviderURL = fs.ProviderURL
	if raw := os.Getenv("SIN_PROVIDER_URL"); raw != "" {
		base, err := parseProviderURL(raw)
		if err != nil {
			return refuseLoad(c, &ConfigError{Err: fmt.Errorf("SIN_PROVIDER_URL %w", err)})
		}
		c.ProviderURL = base
	}
	if fs.RouteFloor != nil {
		c.RouteFloor = *fs.RouteFloor
	}
	if fs.StateDaysKept != nil {
		c.StateDaysKept = *fs.StateDaysKept
	}
	c.SkillsHide = fs.SkillsHide
	// The block is carried whether or not the session runs on one of its keys:
	// a session that took the environment's key may still switch to a named
	// one, so the names and their values travel with the config always.
	c.Keys = fs.Keys
	c.KeyNames = keyNamesOf(fs.Keys)

	if c.Model == "" {
		c.Model = DefaultModel
	}
	if v := os.Getenv("SIN_MODEL"); v != "" {
		c.Model = v
	}
	caps, err := turnCaps(fs)
	if err != nil {
		return refuseLoad(c, err)
	}
	c.Rounds, c.TurnLimit = caps.Rounds, caps.TurnLimit
	// The context floor is a number or the word off, so a value that does not
	// parse is refused where it is read rather than routing on a floor nobody
	// meant. The environment wins for one run, like the other doors.
	if v := os.Getenv("SIN_ROUTE_CONTEXT"); v != "" {
		floor, ok := parseRouteFloor(v)
		if !ok {
			return refuseLoad(c, &ConfigError{Err: fmt.Errorf("SIN_ROUTE_CONTEXT wants 500k, 1m, 250000 or off, got %q", v)})
		}
		c.RouteFloor = floor
	}
	runtime, err := runtimeSetting(fs.Runtime, os.Getenv("SIN_RUNTIME"))
	if err != nil {
		return refuseLoad(c, err)
	}
	c.Runtime = runtime

	// The trace endpoint is sin's own door and is taken as typed. A value that
	// does not parse is the exporter's to report and the host's to survive, so
	// this read never refuses a session: an endpoint that looks wrong leaves
	// tracing off, and the turn runs untraced.
	c.OtelEndpoint = strings.TrimSpace(os.Getenv("SIN_OTEL_ENDPOINT"))

	wd, err := os.Getwd()
	if err != nil {
		return c, err
	}
	c.Workspace = wd
	// The gate store is read once here, after the workspace is known, because
	// the identity is the repository's origin upstream. A store that refuses to
	// load must not refuse the session: the gate asks for every call and the
	// note says why, so a corrupt file never bricks a run.
	c.GateOn, c.GatePath, c.GateRepo, c.GateHash, c.GateEntries, c.GateNote = gateSettings(c.Dir, wd, GitCommand)

	// The window resolves last, because it belongs to the final model. Nothing
	// folds on it: the meter measures a prompt against it and the header warns,
	// so the conversation is the operator's to spend.
	if c.ProviderURL == "" {
		c.Window = CatWindow(ModelsCachePath(), c.Model)
	} else {
		// The custom catalog is its own cache file, so the window a custom
		// session measures against comes from it and never from the OpenRouter
		// models.json. A cache nobody has fetched yet names no window, which is
		// the honest zero until /model reads it.
		c.Window = CatWindow(CustomModelsCachePath(c.ProviderURL), c.Model)
	}
	if os.Getenv("SIN_BUDGET") != "" {
		// The setting named a fold threshold the harness no longer has. Saying
		// so beats ignoring a number someone still believes in.
		fmt.Fprintf(os.Stderr, "sin: SIN_BUDGET is no longer read; sin warns on the model's window instead of folding\n")
	}

	if c.ProviderURL != "" {
		// A present-but-empty SIN_PROVIDER_KEY still counts as the environment
		// speaking: it overrides provider-key in sin.kdl and means no header.
		raw, present := os.LookupEnv("SIN_PROVIDER_KEY")
		from := "SIN_PROVIDER_KEY"
		if !present {
			raw = fs.ProviderKey
			from = filepath.Join(dir, configName) + " (provider-key)"
		}
		key, err := resolveSecret(raw)
		if err != nil {
			return c, err
		}
		c.ProviderKey = key
		if key != "" {
			c.ProviderKeyFrom = from
		}
		return c, nil
	}
	key, name, from, err := apiKey(dir, fs)
	if err != nil {
		return c, err
	}
	c.Key, c.KeyName, c.KeyFrom = key, name, from
	return c, nil
}

// CustomProvider reports whether calls go to an OpenAI-compatible base instead
// of OpenRouter.
func (c Config) CustomProvider() bool { return c.ProviderURL != "" }

// parseProviderURL validates and normalizes an OpenAI-compatible API base.
// Empty selects OpenRouter. A base keeps its path, so /v1 becomes
// /v1/chat/completions when the client builds its endpoint.
func parseProviderURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("is not a valid URL: %q", raw)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("wants an http or https URL, got %q", raw)
	}
	if u.Host == "" || u.Hostname() == "" {
		return "", fmt.Errorf("wants a host, got %q", raw)
	}
	if u.User != nil {
		return "", fmt.Errorf("must not carry user information: %q", raw)
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") {
		return "", fmt.Errorf("must not carry a query or fragment: %q", raw)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// keyNamesOf is the block's names in file order, which is the order the
// refusals and the view both list them.
func keyNamesOf(keys []KeyEntry) []string {
	if len(keys) == 0 {
		return nil
	}
	names := make([]string, 0, len(keys))
	for _, k := range keys {
		names = append(names, k.Name)
	}
	return names
}

// TurnCaps are the two settings a running turn reads: the round cap that makes
// the gate ask, and the turn's token cap. They are the reloadable part of a
// config, so a lane applies them again at the start of each turn. Model,
// provider, key, skills-hide and runtime are not here: they stay process-start
// values, because changing the model under a live transcript is a different
// decision and not this seam's.
type TurnCaps struct {
	// Rounds is the turn's round cap. Zero is no cap.
	Rounds int
	// TurnLimit is the turn's token cap. Zero is no cap.
	TurnLimit int
}

// turnCaps resolves the reloadable settings the way LoadConfig does: the file
// first, then the environment, which wins. One home for the rule, so a startup
// and a reload can never disagree about what the file means.
func turnCaps(fs fileSettings) (TurnCaps, error) {
	var caps TurnCaps
	if fs.TurnLimit != nil {
		caps.TurnLimit = *fs.TurnLimit
	}
	if fs.Rounds != nil {
		caps.Rounds = *fs.Rounds
	}
	if v := os.Getenv("SIN_TURN_LIMIT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			caps.TurnLimit = n
		}
	}
	// The allowance is a count, never a switch: a turn of no rounds cannot
	// answer, so a value below one is refused where a script reads it.
	if v := os.Getenv("SIN_ROUNDS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return TurnCaps{}, &ConfigError{Err: fmt.Errorf("SIN_ROUNDS wants an integer, got %q", v)}
		}
		if n < 1 {
			return TurnCaps{}, &ConfigError{Err: fmt.Errorf("SIN_ROUNDS is %d: give at least 1", n)}
		}
		caps.Rounds = n
	}
	return caps, nil
}

// ReadTurnCaps reads the settings a running turn reads from the file now,
// without resolving the key, the model or the prompts. A lane calls it at the
// start of a turn, so a raised allowance takes effect without a respawn.
func ReadTurnCaps() (TurnCaps, error) {
	fs, err := readSettings(filepath.Join(dmConfigDir(), configName))
	if err != nil {
		return TurnCaps{}, err
	}
	return turnCaps(fs)
}

// ApplyTurnCaps replaces the two caps the next turn reads. An explicit --rounds
// still wins, so a reload can never take back a number the operator gave this
// run. Nothing here touches the model or the client.
func (a *Agent) ApplyTurnCaps(caps TurnCaps, roundsOverride int) {
	a.rounds = caps.Rounds
	if roundsOverride > 0 {
		a.rounds = roundsOverride
	}
	a.limit = caps.TurnLimit
}

// CapsReloader re-reads the settings a running turn reads and applies them to
// one loop. A file that fails to parse keeps the last good values, and the
// failure is warned once per broken state on the path a startup config warns
// on, so an editor mid-save never fails a turn and never spams the terminal.
type CapsReloader struct {
	agent    *Agent
	rounds   int
	warnTo   io.Writer
	lastWarn string
}

// NewCapsReloader wires a loop to the file it was built from. roundsOverride is
// the --rounds value, and zero means the flag was absent.
func NewCapsReloader(a *Agent, roundsOverride int, warnTo io.Writer) *CapsReloader {
	return &CapsReloader{agent: a, rounds: roundsOverride, warnTo: warnTo}
}

// Reload re-reads the file and applies what a turn reads. It never fails a
// turn: a refusal keeps the values already in force and warns once, and a file
// that parses again clears the warning so the next break is heard too.
func (r *CapsReloader) Reload() {
	caps, err := ReadTurnCaps()
	if err != nil {
		msg := err.Error()
		if msg != r.lastWarn && r.warnTo != nil {
			fmt.Fprintf(r.warnTo, "sin: %v\n", err)
		}
		r.lastWarn = msg
		return
	}
	r.lastWarn = ""
	r.agent.ApplyTurnCaps(caps, r.rounds)
}

// readSettings reads one settings file. A missing file is zero settings, not an
// error. A malformed file is an error naming the path.
func readSettings(path string) (fileSettings, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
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
// as many as it lists, and keys, which is the one node that takes a block.
// Comments and blank lines are the scanner's business. An unknown node, a
// repeated node and an ill-typed value are refused with the line.
func parseSettings(src string) (fileSettings, error) {
	var fs fileSettings
	toks, err := kdl.Scan(src)
	if err != nil {
		return fs, scanRefusal(err)
	}
	// seen holds the nodes the file already set, so a repeat is named at the
	// line the second one sits on.
	seen := make(map[string]bool, 4)
	// defaultLine is where default-key sat, so the cross-check names the line
	// the operator wrote and not the line the file ends on.
	defaultLine := 0
	for i := 0; i < len(toks); {
		t := toks[i]
		if t.Kind == kdl.EOF {
			break
		}
		if t.Kind != kdl.Ident || !t.Bol {
			return fs, refusal(t.Line, "expected a node name, got %q", t.Value)
		}
		// A budget was a fold threshold the harness no longer has. Naming the
		// setting here beats "unknown node", which would read as a typo.
		if t.Value == "budget" {
			return fs, refusal(t.Line, "budget is gone: sin warns on the model's window and folds only when you ask")
		}
		switch t.Value {
		case "model", "provider-url", "provider-key", "turn-limit", "rounds", "state-days-kept", "route-context", "runtime", "mcp-config", "skills-hide", "keys", "default-key":
		default:
			return fs, refusal(t.Line, "unknown node %q", t.Value)
		}
		if seen[t.Value] {
			return fs, refusal(t.Line, "%s is set twice", t.Value)
		}
		seen[t.Value] = true

		// keys is the one node with a block. A node with no block is a
		// mistake, not a block of no keys: a block is the only place a named
		// key can live, so refusing it here names the shape the operator
		// wanted rather than a stray brace further down.
		if t.Value == "keys" {
			if i+1 >= len(toks) || toks[i+1].Kind != kdl.LBrace {
				return fs, refusal(t.Line, "keys wants a block of key names and values")
			}
			next, err := parseKeys(&fs, toks, i+2, t.Line)
			if err != nil {
				return fs, err
			}
			i = next
			continue
		}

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
		if t.Value == "default-key" && vals[0].Kind != kdl.String {
			return fs, refusal(vals[0].Line, "%s wants a string, got %q", t.Value, vals[0].Value)
		}
		if err := setSetting(&fs, t.Value, vals[0]); err != nil {
			return fs, err
		}
		if t.Value == "default-key" {
			defaultLine = t.Line
		}
	}
	// The cross-check runs once the whole file is read, so default-key names
	// its entry whether it sits above the block or below it. A node that is
	// present names an entry, and an empty name names none of them.
	if fs.DefaultKeySet {
		if _, ok := keyNamed(fs.Keys, fs.DefaultKey); !ok {
			return fs, refusal(defaultLine, "default-key %q names no key in the keys block", fs.DefaultKey)
		}
	}
	return fs, nil
}

// parseKeys reads the children of a keys block. i is the token after the
// opening brace and openLine is the line that brace sits on, which is where an
// unclosed block is named: the end of the file is no place to send an operator.
// Each child is a key name and one string value, on the same line or on the
// line below it: an operator writes a long key on its own line and sin reads it
// either way. The return value is the index of the token after the closing
// brace.
func parseKeys(fs *fileSettings, toks []kdl.Token, i, openLine int) (int, error) {
	names := make(map[string]bool, 4)
	for i < len(toks) {
		t := toks[i]
		if t.Kind == kdl.EOF {
			return i, refusal(openLine, "keys block is not closed")
		}
		if t.Kind == kdl.RBrace {
			return i + 1, nil
		}
		if t.Kind != kdl.Ident {
			return i, refusal(t.Line, "a key wants a name, got %s", tokenName(toks, i))
		}
		name, line := t.Value, t.Line
		if names[name] {
			return i, refusal(line, "key %s is set twice", name)
		}
		names[name] = true

		// One value, on this line or the next. A refusal names the child's own
		// line, which is the line the operator named the key on, so the place
		// to go and fix is the entry and not a stray token below it.
		i++
		if i >= len(toks) || toks[i].Kind == kdl.EOF {
			return i - 1, refusal(openLine, "keys block is not closed")
		}
		if toks[i].Kind != kdl.String {
			return i - 1, refusal(line, "a key wants one string, got %s", tokenName(toks, i))
		}
		v := toks[i]
		i++
		// A second value on the same line is a key with two values, not two
		// keys: the shape says one value each. The end of the file is not a
		// second value, so an unclosed block is refused as an unclosed block.
		if i < len(toks) && !toks[i].Bol && toks[i].Kind != kdl.RBrace && toks[i].Kind != kdl.EOF {
			return i - 1, refusal(line, "a key wants one string, got %s", tokenName(toks, i))
		}
		fs.Keys = append(fs.Keys, KeyEntry{Name: name, Value: v.Value})
	}
	return i, refusal(openLine, "keys block is not closed")
}

// tokenName is a token as a refusal prints it: the value, so the operator sees
// what they wrote. Past the end of the file there is nothing to show.
func tokenName(toks []kdl.Token, i int) string {
	if i >= len(toks) || toks[i].Kind == kdl.EOF {
		return "nothing"
	}
	return fmt.Sprintf("%q", toks[i].Value)
}

// keyNamed finds one entry of the keys block by name.
func keyNamed(keys []KeyEntry, name string) (KeyEntry, bool) {
	for _, k := range keys {
		if k.Name == name {
			return k, true
		}
	}
	return KeyEntry{}, false
}

// setSetting assigns one node's value. A model and a runtime are strings; a
// turn limit is a non-negative integer, quoted or bare; a round count is an
// integer of at least one; so is the pruner's window in days.
func setSetting(fs *fileSettings, name string, v kdl.Token) error {
	switch name {
	case "default-key":
		if v.Kind != kdl.String {
			return refusal(v.Line, "%s wants a string, got %q", name, v.Value)
		}
		fs.DefaultKey = v.Value
		fs.DefaultKeySet = true
		return nil
	case "provider-url":
		if v.Kind != kdl.String {
			return refusal(v.Line, "%s wants a string, got %q", name, v.Value)
		}
		base, err := parseProviderURL(v.Value)
		if err != nil {
			return refusal(v.Line, "%s %v", name, err)
		}
		fs.ProviderURL = base
		return nil
	case "provider-key":
		if v.Kind != kdl.String {
			return refusal(v.Line, "%s wants a string, got %q", name, v.Value)
		}
		fs.ProviderKey = v.Value
		return nil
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
	if name == "route-context" {
		// The grammar is the guard's /context-floor: 500k, 1m, 250000, off.
		// It is checked at its line, so a session never routes on a floor the
		// operator did not mean.
		floor, ok := parseRouteFloor(v.Value)
		if !ok {
			return refusal(v.Line, "%s wants 500k, 1m, 250000 or off, got %q", name, v.Value)
		}
		fs.RouteFloor = &floor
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
	if name == "state-days-kept" {
		// The window is a count of days with the same floor as the round cap
		// and no off switch: zero would make every log old, so it is refused
		// where it is written rather than read as "keep nothing". The ceiling is
		// a Duration's: past about 106751 days the cutoff wraps into the future
		// and every log reads as old, so a window that wide is refused at its
		// own line rather than read as "delete everything".
		if err != nil || n < 1 {
			return refusal(v.Line, "state-days-kept wants a whole number of days, at least 1, got %q", v.Value)
		}
		if n > StateDaysKeptMax {
			return refusal(v.Line, "state-days-kept wants at most %d days, got %q", StateDaysKeptMax, v.Value)
		}
		fs.StateDaysKept = &n
		return nil
	}
	if err != nil || n < 0 {
		return refusal(v.Line, "%s wants a non-negative integer, got %q", name, v.Value)
	}
	fs.TurnLimit = &n
	return nil
}

// routeFloorMax bounds a context floor at a size no model has, so a typo is
// refused here instead of becoming a floor nothing can clear. The guard has no
// such bound; it is the one place this parse is stricter.
const routeFloorMax = 2_000_000_000

// routeFloorGrammar is the guard's /context-floor pattern: digits with an
// optional fraction, then k or m. Underscores and commas are stripped before
// the match, exactly as the guard strips them.
var routeFloorGrammar = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)\s*([km])?$`)

// parseRouteFloor reads the guard's /context-floor grammar: a count, k for
// thousands or m for millions, underscores and commas ignored, or off for no
// floor. Zero is the same as off.
func parseRouteFloor(raw string) (int, bool) {
	text := strings.NewReplacer("_", "", ",", "").Replace(strings.ToLower(strings.TrimSpace(raw)))
	if text == "off" {
		return 0, true
	}
	m := routeFloorGrammar.FindStringSubmatch(text)
	if m == nil {
		return 0, false
	}
	unit := 1.0
	switch m[2] {
	case "k":
		unit = 1_000
	case "m":
		unit = 1_000_000
	}
	n, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false
	}
	tokens := math.Round(n * unit)
	if tokens > routeFloorMax {
		return 0, false
	}
	return int(tokens), true
}

// ParseRouteFloor is parseRouteFloor for a caller outside the package: the
// session's /route-floor parses a typed value with the same grammar the file
// and the environment use, so the three doors cannot drift apart.
func ParseRouteFloor(raw string) (int, bool) { return parseRouteFloor(raw) }

// RouteFloorLabel is the context floor as the guard spells it: 500k, 1m,
// or off when nothing is floored.
func RouteFloorLabel(floor int) string {
	if floor <= 0 {
		return "off"
	}
	return ContextSize(floor)
}

// apiKey resolves the OpenRouter key: env first, then the keys block in sin.kdl,
// then sin's key file in dm's config directory, then pi's auth store so the two
// harnesses share one credential. from answers where it came from and name is
// which entry of the block it was, empty for every door but the block.
//
// The block is read only when nothing above it answered, so a session on the
// environment's key never reaches it. A !command in one named key that fails
// refuses only that entry's resolution, which is why a session can switch to
// another entry and run.
func apiKey(dir string, fs fileSettings) (key, name, from string, err error) {
	if k := os.Getenv("OPENROUTER_API_KEY"); k != "" {
		k, err = resolveSecret(k)
		return k, "", "OPENROUTER_API_KEY", err
	}

	if len(fs.Keys) > 0 {
		entry, ok := defaultKeyEntry(fs)
		if !ok {
			return "", "", "", refusal(0, "default-key %q names no key in the keys block", fs.DefaultKey)
		}
		k, err := resolveSecret(entry.Value)
		return k, entry.Name, filepath.Join(dir, configName) + " (keys:" + entry.Name + ")", err
	}

	path := filepath.Join(dir, keyName)
	if fileExists(path) {
		b, err := os.ReadFile(path)
		if err != nil {
			return "", "", "", err
		}
		k, err := resolveSecret(strings.TrimSpace(string(b)))
		return k, "", path, err
	}

	// Pi's auth store is a convenience, not a dependency: any sin config that
	// names a key wins over it.
	authPath := filepath.Join(homeDir(), ".pi", "agent", "auth.json")
	b, err := os.ReadFile(authPath)
	if err != nil {
		return "", "", "", errors.New("no OpenRouter key: set OPENROUTER_API_KEY or write " + path)
	}
	var store map[string]struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(b, &store); err != nil {
		return "", "", "", fmt.Errorf("parse %s: %w", authPath, err)
	}
	entry, ok := store["openrouter"]
	if !ok || entry.Key == "" {
		return "", "", "", errors.New("no openrouter entry in " + authPath)
	}
	k, err := resolveSecret(entry.Key)
	return k, "", authPath + " (openrouter)", err
}

// defaultKeyEntry is the entry a session runs on: default-key's, when the node
// is written, else the first one. The block is a list an operator reads top
// down, so the first entry is what a block with no default means.
func defaultKeyEntry(fs fileSettings) (KeyEntry, bool) {
	if fs.DefaultKeySet {
		return keyNamed(fs.Keys, fs.DefaultKey)
	}
	if len(fs.Keys) == 0 {
		return KeyEntry{}, false
	}
	return fs.Keys[0], true
}

// resolveSecret honours pi's leading "!" indirection, which runs the rest as a
// shell command and uses its output as the secret.
//
// A failure names the first stderr line, because that is where a command says
// why it gave up. stdout never reaches the error: it may be the secret itself.
// A zero exit is a success whatever stderr says, and the child's stderr is
// captured rather than passed on, so a warning from a working command prints
// nothing.
func resolveSecret(v string) (string, error) {
	v = strings.TrimSpace(v)
	if !strings.HasPrefix(v, "!") {
		return v, nil
	}
	out, err := exec.Command("/bin/sh", "-c", strings.TrimPrefix(v, "!")).Output()
	if err != nil {
		// Output fills ExitError.Stderr only while Cmd.Stderr stays nil, so the
		// capture costs no buffer of our own.
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			if line := stderrLine(string(ee.Stderr)); line != "" {
				return "", fmt.Errorf("key command: %w: %s", err, line)
			}
		}
		return "", fmt.Errorf("key command: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// stderrLineMax is how much of a command's stderr line the error carries. A
// wall of text is the child's to keep; the operator needs the reason, not the
// dump.
const stderrLineMax = 200

// stderrLine is a command's own words in one capped line: the first line that
// holds anything, trimmed, with every control dropped, cut at stderrLineMax
// runes with a trailing "..." when it was longer. A stderr of only whitespace
// has no line.
//
// The line is printed raw by both doors, so a control byte would reach the
// operator's terminal: a carriage return hides the exit status on the row, and
// a CSI or OSC sequence erases the prefix or writes the clipboard. Dropping
// them here is the same rule the view paints by. The split on "\n" comes first,
// so a dropped byte never joins two lines. A line holding only controls leaves
// nothing and is skipped like a blank one.
func stderrLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(bareText(l))
		if l == "" || saverNote(l) {
			continue
		}
		if r := []rune(l); len(r) > stderrLineMax {
			return string(r[:stderrLineMax]) + "..."
		}
		return l
	}
	return ""
}

// bareText drops what a terminal would act on: every rune below 0x20, the DEL
// at 0x7f and every C1 control up to 0x9f. Each run of dropped runes becomes
// one space, because the child put something between two words there and
// running them together would misread it. The control goes before the cap is
// counted, so the cap measures runes that will actually print.
func bareText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	gap := false
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r >= 0x80 && r <= 0x9f {
			gap = true
			continue
		}
		if gap {
			b.WriteByte(' ')
			gap = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// saverNote reports whether a line is os/exec's own words rather than the
// child's. The stderr saver keeps 32 KiB at each end and writes this one line
// between them when it dropped bytes, so a command that fills the prefix with
// spaces would have its real reason reported as a note about the capture. A
// prefix and a suffix compare is the smallest rule that tells the fixed text
// apart; a command that prints it verbatim loses that one line and keeps the
// next.
func saverNote(l string) bool {
	return strings.HasPrefix(l, "... omitting ") && strings.HasSuffix(l, " bytes ...")
}

// ScratchRoot is where every session keeps the probe files that must not land
// in the checkout. A config with no state root has none.
func ScratchRoot(state string) string {
	if state == "" {
		return ""
	}
	return filepath.Join(state, "scratch")
}

// ScratchDir is one session's scratch directory: the workspace's directory
// under the scratch root, then the session's own directory inside it. The
// workspace key is sessionKey's, the same one the sessions tree spells, so a
// workspace is one directory in both trees and two checkouts can never share a
// scratch directory. Without the workspace key a prune of one checkout could
// remove files another was still writing, because two workspaces mint the same
// session id in one second.
//
// A session name is already a file name under the state root and the workspace
// key is sessionKey's, so neither needs a second rule here.
func ScratchDir(state, workspace, session string) string {
	root := ScratchRoot(state)
	if root == "" || workspace == "" || session == "" {
		return ""
	}
	abs, err := filepath.Abs(workspace)
	if err != nil {
		return ""
	}
	return filepath.Join(root, sessionKey(abs), session)
}

func stateHome() string {
	if v := os.Getenv("XDG_STATE_HOME"); v != "" {
		return v
	}
	return filepath.Join(homeDir(), ".local", "state")
}

// gateSettings reads the tool gate's store for one config dir and workspace.
// A workspace with no origin, and a store that refuses to load, both leave the
// gate off and return no error: a refused store must not refuse a session, so
// the reason travels in the note for the report to print.
func gateSettings(dir, workspace string, git Git) (on bool, path, repo, hash string, entries int, note string) {
	s, err := LoadAllowStore(dir, workspace, git)
	if err != nil {
		return false, s.Path, s.Repo, s.Hash, 0, err.Error()
	}
	if s.Repo == "" {
		return false, "", "", "", 0, ""
	}
	return s.Gate, s.Path, s.Repo, s.Hash, len(s.Entries), ""
}

// dmConfigDir is dm's own config directory: $XDG_CONFIG_HOME/dm, or
// ~/.config/dm when XDG_CONFIG_HOME is unset. It is the one directory sin reads
// its settings from, because sin has no config directory of its own.
func dmConfigDir() string {
	if v := os.Getenv("XDG_CONFIG_HOME"); v != "" {
		return filepath.Join(v, "dm")
	}
	return filepath.Join(homeDir(), ".config", "dm")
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
