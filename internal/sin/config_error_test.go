package sin

// The refused settings file: one type for every refusal, the file and the line
// on it, and a load that leaves no half-built config behind.

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// TestConfigErrorNamesTheFileAndLine pins the four refusals a file can make,
// each at the line that made it.
func TestConfigErrorNamesTheFileAndLine(t *testing.T) {
	tests := []struct {
		name string
		body string
		line int
		want string
	}{
		{"unknown node", "rounds 2\ncolour \"red\"\n", 2, `unknown node "colour"`},
		{"duplicate node", "model \"a/b\"\nrounds 2\nrounds 3\n", 3, "rounds is set twice"},
		{"non-integer rounds", "rounds lots\n", 1, "rounds wants a whole number"},
		{"a budget that is gone", "budget 1500\n", 1, "budget is gone"},
		{"unknown runtime", "runtime \"ruby\"\n", 1, "not one of"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			seamHome(t, tc.body)
			path := filepath.Join(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "dm"), configName)

			cfg, err := LoadConfig()
			if err == nil {
				t.Fatal("a refused setting was accepted")
			}
			var ce *ConfigError
			if !errors.As(err, &ce) {
				t.Fatalf("err = %v (%T), want a *ConfigError", err, err)
			}
			if ce.Path != path {
				t.Fatalf("Path = %q, want %q", ce.Path, path)
			}
			if ce.Line != tc.line {
				t.Fatalf("Line = %d, want %d", ce.Line, tc.line)
			}
			if !strings.Contains(ce.Error(), path) || !strings.Contains(ce.Error(), "line "+strconv.Itoa(tc.line)) {
				t.Fatalf("Error() = %q, want the path and the line", ce.Error())
			}
			if !strings.Contains(ce.Error(), tc.want) {
				t.Fatalf("Error() = %q, want %q", ce.Error(), tc.want)
			}
			// A refused file is not a half-built config: nothing downstream may
			// print a model row the file never set.
			if !reflect.DeepEqual(cfg, Config{}) {
				t.Fatalf("cfg = %+v, want the zero value", cfg)
			}
		})
	}
}

// TestParseSettingsRefusalType proves a parse refusal is the same type, with
// the line set and no path yet: only the reader knows the path.
func TestParseSettingsRefusalType(t *testing.T) {
	_, err := parseSettings("rounds 2\ncolour \"red\"\n")
	var ce *ConfigError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v (%T), want a *ConfigError", err, err)
	}
	if ce.Path != "" || ce.Line != 2 {
		t.Fatalf("ConfigError = %+v, want line 2 and no path", ce)
	}

	// A scanner refusal carries its line over too.
	_, err = parseSettings("model \"open\n")
	if !errors.As(err, &ce) {
		t.Fatalf("scan refusal = %v (%T), want a *ConfigError", err, err)
	}
	if ce.Line != 1 || !strings.Contains(ce.Error(), "unterminated string") {
		t.Fatalf("scan refusal = %+v, want line 1 and the reason", ce)
	}
}

// TestRuntimeSettingRefusalType proves an unknown runtime from the environment
// is a ConfigError with no file and no line, and that its reason survives.
func TestRuntimeSettingRefusalType(t *testing.T) {
	sentinel := errors.New("sentinel")
	wrapped := withPath(&ConfigError{Err: sentinel}, "/tmp/config.kdl")
	if !errors.Is(wrapped, sentinel) {
		t.Fatal("errors.Is lost the reason through the ConfigError")
	}
	var ce *ConfigError
	if !errors.As(wrapped, &ce) || ce.Path != "/tmp/config.kdl" {
		t.Fatalf("errors.As lost the ConfigError through the wrapping: %v", wrapped)
	}

	_, err := runtimeSetting("", "ruby")
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v (%T), want a *ConfigError", err, err)
	}
	if ce.Path != "" || ce.Line != 0 {
		t.Fatalf("ConfigError = %+v, want no file and no line for the environment", ce)
	}
	if ce.Error() != `runtime "ruby" is not one of `+runtimeSet {
		t.Fatalf("Error() = %q", ce.Error())
	}
}

// TestLoadConfigValidFileUnaffected proves a good file still loads and never
// comes back as a refusal.
func TestLoadConfigValidFileUnaffected(t *testing.T) {
	seamHome(t, "model \"someone/else\"\nturn-limit 1500\nruntime \"lua\"\n")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	var ce *ConfigError
	if errors.As(err, &ce) {
		t.Fatalf("a valid file was refused: %v", ce)
	}
	if cfg.Model != "someone/else" || cfg.TurnLimit != 1500 || cfg.Runtime != "lua" {
		t.Fatalf("cfg = %+v", cfg)
	}
}
