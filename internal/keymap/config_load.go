package keymap

import (
	"fmt"
	"log"
	"os"
	"path/filepath"

	"dm/internal/theme"
)

// DefaultKDL returns the built-in default config text, the text a first run
// writes to config.kdl. Callers that need the defaults with one node changed
// patch this text and parse it.
func DefaultKDL() string {
	return defaultConfigKDL
}

// LoadDefault returns the built-in default keymap without touching disk. A
// malformed built-in text is a programming error no call here can carry, so it
// is logged and this answers with no keymap; every accessor then reads a nil
// Config as the built-in default. The loaders that carry an error return it.
func LoadDefault() *Config {
	cfg, err := builtinDefault()
	if err != nil {
		log.Printf("dm: %v", err)
		return nil
	}
	return cfg
}

// builtinDefault parses the built-in default text. The error names a malformed
// built-in keymap, which a loader returns to a caller that can show it.
func builtinDefault() (*Config, error) {
	cfg, err := ParseConfig(defaultConfigKDL)
	if err != nil {
		return nil, fmt.Errorf("dm: default keymap is malformed: %w", err)
	}
	return cfg, nil
}

// builtinOrErr returns the built-in default keymap for a caller that carries an
// error, and joins a malformed built-in text beside the caller's own error.
func builtinOrErr(caller error) (*Config, error) {
	cfg, err := builtinDefault()
	if err != nil {
		if caller == nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w; %v", caller, err)
	}
	return cfg, caller
}

// defaultConfigPath returns the default keymap path. It honours XDG_CONFIG_HOME
// and falls back to $HOME/.config.
func defaultConfigPath() (string, error) {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "dm", "config.kdl"), nil
	}
	home := os.Getenv("HOME")
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("home directory not found: %w", err)
		}
	}
	return filepath.Join(home, ".config", "dm", "config.kdl"), nil
}

// LoadDefaultPath loads the default path. A missing file returns the built-in
// defaults. When write is true and the file is missing, it writes the default
// file first. A write or parse failure returns the defaults and the error, so
// the caller can toast it and keep running. It resolves the path from
// XDG_CONFIG_HOME and $HOME and delegates to LoadDefaultFrom, then records the
// outcome beside the file.
func LoadDefaultPath(write bool) (*Config, error) {
	path, err := defaultConfigPath()
	if err != nil {
		return builtinOrErr(err)
	}
	cfg, err := LoadDefaultFrom(path, write)
	recordLoadError(path, err)
	return cfg, err
}

// LoadDefaultPathReadOnly loads the default path and writes nothing. It runs
// the same parse, action check, theme and last good fallback LoadDefaultPath
// runs, so a reader sees the config the server and client see, but it skips
// saveGoodConfig and recordLoadError. A lane spawn must not rewrite the state
// files beside the operator's config.
func LoadDefaultPathReadOnly() (*Config, error) {
	path, err := defaultConfigPath()
	if err != nil {
		return builtinOrErr(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		// A missing file is the built-in defaults and no error: the same answer
		// a first run reads, and nothing on disk to write.
		if os.IsNotExist(err) {
			return builtinOrErr(nil)
		}
		return builtinOrErr(err)
	}
	cfg, _, err := loadConfigText(path, data)
	return cfg, err
}

// goodSuffix marks the copy of the config file that last parsed: dm keeps it
// beside the file and falls back to it when a later edit breaks the parse.
const goodSuffix = ".good"

// ErrorSuffix marks the file holding the last load error, kept beside the config
// so a failure outlives the toast that announced it.
const ErrorSuffix = ".error"

// DefaultPath returns the config path an attach reads and writes.
func DefaultPath() (string, error) { return defaultConfigPath() }

// recordLoadError keeps the last load failure in <config>.error and removes it
// on a clean load. A toast elides its text and dies in three seconds, so the
// file is what `dm config` reads once the toast is gone. Best effort: a folder
// that cannot be written loses the record, never the session.
func recordLoadError(path string, err error) {
	if err == nil {
		_ = os.Remove(path + ErrorSuffix)
		return
	}
	_ = os.WriteFile(path+ErrorSuffix, []byte(err.Error()+"\n"), 0o600)
}

// loadKeymap parses one config text, whitelists the action names and merges
// the defaults.
func loadKeymap(src string) (*Config, error) {
	cfg, err := ParseConfig(src)
	if err != nil {
		return nil, err
	}
	if err := cfg.checkActions(); err != nil {
		return nil, err
	}
	defaults, err := builtinDefault()
	if err != nil {
		return nil, err
	}
	mergeDefaults(cfg, defaults)
	return cfg, nil
}

// applyTheme loads the theme cfg names from dir. A failure leaves the built-in
// theme in place and returns the error.
func applyTheme(cfg *Config, dir string) error {
	th, err := theme.LoadThemeFile(dir, cfg.themeName)
	if err != nil {
		return err
	}
	cfg.theme = th
	return nil
}

// saveGoodConfig keeps the last text that parsed beside the config file, so a
// later broken edit falls back to the last good config instead of the built-in
// defaults. Best effort: a directory that cannot be written loses the
// fallback, and a later broken edit runs the defaults.
func saveGoodConfig(path string, data []byte) {
	tmp := path + goodSuffix + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path+goodSuffix)
}

// lastGoodConfig loads the copy of the config file that last parsed.
func lastGoodConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path + goodSuffix)
	if err != nil {
		return nil, err
	}
	return loadKeymap(string(data))
}

// LoadDefaultFrom loads the keymap at an explicit path. A missing file returns
// the built-in defaults. When write is true and the file is missing, it writes
// the default file first. A parse failure falls back to the last good copy of
// the file, kept as <path>.good, so a broken edit never runs the session on
// the built-in defaults after one transient toast; the returned error names
// the broken line and the fallback. Without a good copy it returns the
// built-in defaults and the error, so the caller can toast it and keep
// running.
func LoadDefaultFrom(path string, write bool) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return builtinOrErr(err)
		}
		cfg, derr := builtinOrErr(nil)
		if derr != nil {
			return nil, derr
		}
		if !write {
			return cfg, nil
		}
		if err := writeDefaultConfig(path); err != nil {
			return cfg, err
		}
		return cfg, nil
	}
	cfg, good, err := loadConfigText(path, data)
	if good {
		saveGoodConfig(path, data)
	}
	return cfg, err
}

// loadConfigText loads config text already read from path: the clean parse with
// its action check and theme, or the last good copy when the text is broken.
// good reports whether the text itself parsed, so a caller that keeps a good
// copy knows to save this one.
func loadConfigText(path string, data []byte) (cfg *Config, good bool, err error) {
	cfg, err = loadKeymap(string(data))
	if err == nil {
		return cfg, true, applyTheme(cfg, filepath.Dir(path))
	}
	// The file is broken. The last copy that parsed is still on disk; run it
	// rather than the built-in defaults, so a broken edit costs the operator
	// at most the edits since the last good parse.
	if gcfg, gerr := lastGoodConfig(path); gerr == nil {
		if terr := applyTheme(gcfg, filepath.Dir(path)); terr != nil {
			return gcfg, false, fmt.Errorf("%v; running the last good config from %s; theme: %v", err, path+goodSuffix, terr)
		}
		return gcfg, false, fmt.Errorf("%v; running the last good config from %s", err, path+goodSuffix)
	}
	cfg, gerr := builtinOrErr(err)
	return cfg, false, gerr
}

// LoadPath loads an explicit path. It never writes. A missing file returns the
// built-in defaults. A parse failure returns the last good config, or the
// built-in defaults without one, and the error. A theme read or parse failure
// returns the parsed keymap with the built-in theme and the error.
func LoadPath(path string) (*Config, error) {
	return LoadDefaultFrom(path, false)
}

// writeDefaultConfig writes the default keymap text. It creates the directory
// with 0700 and the file with 0600.
func writeDefaultConfig(path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(defaultConfigKDL), 0o600)
}
