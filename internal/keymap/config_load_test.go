package keymap

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLoadDefaultPathRecordsTheError proves a failed load leaves the whole line
// beside the config and a clean load removes it, because a toast elides the
// text and dies in three seconds.
func TestLoadDefaultPathRecordsTheError(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if err := os.MkdirAll(filepath.Join(dir, "dm"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := writeConfigFile(t, filepath.Join(dir, "dm"), `plugin "top" {
    exec "/bin/true"
    where "split"
}`)

	if _, err := LoadDefaultPath(false); err == nil || !strings.Contains(err.Error(), "collides") {
		t.Fatalf("LoadDefaultPath on a broken file = %v, want the collision error", err)
	}
	data, err := os.ReadFile(path + ErrorSuffix)
	if err != nil {
		t.Fatalf("no %s beside the config: %v", ErrorSuffix, err)
	}
	if got := strings.TrimSpace(string(data)); got == "" || !strings.Contains(got, "collides") {
		t.Fatalf("%s holds %q, want the whole error line", ErrorSuffix, got)
	}

	if err := os.WriteFile(path, []byte(`prefix "ctrl+b"`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDefaultPath(false); err != nil {
		t.Fatalf("LoadDefaultPath on a clean file: %v", err)
	}
	if _, err := os.Stat(path + ErrorSuffix); !os.IsNotExist(err) {
		t.Fatalf("%s survived a clean load: %v", ErrorSuffix, err)
	}
}

// TestLoadPathRecordsNothing proves the read-only loader writes no error file,
// so `dm config` reports without changing the tree the client owns.
func TestLoadPathRecordsNothing(t *testing.T) {
	dir := t.TempDir()
	path := writeConfigFile(t, dir, `padding nope`)

	if _, err := LoadPath(path); err == nil {
		t.Fatal("LoadPath on a broken file returned no error")
	}
	if _, err := os.Stat(path + ErrorSuffix); !os.IsNotExist(err) {
		t.Fatalf("LoadPath wrote %s", path+ErrorSuffix)
	}
}

// TestLoadDefaultPathReadOnlyAgreesWithTheDefaultLoader proves the read-only
// path answers what the ordinary default-path load answers, on a clean config,
// on a broken config with a good copy beside it, and on a config naming an
// action the whitelist refuses. Every case must write no state file: the spawn
// that reads it owns no config state.
func TestLoadDefaultPathReadOnlyAgreesWithTheDefaultLoader(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, dir string)
		node  string
	}{
		{
			name: "clean config",
			setup: func(t *testing.T, dir string) {
				writeConfigFile(t, dir, `plan-harness "sin"`+"\n")
			},
			node: "sin",
		},
		{
			name: "broken config falls back to the good copy",
			setup: func(t *testing.T, dir string) {
				path := writeConfigFile(t, dir, "bogus \"x\"\n")
				// Seed the good copy the loader keeps beside a config that once
				// parsed, so the read-only load has the fallback to find.
				saveGoodConfig(path, []byte(`plan-harness "sin"`+"\n"))
			},
			node: "sin",
		},
		{
			name: "unknown keymap action is refused",
			setup: func(t *testing.T, dir string) {
				writeConfigFile(t, dir, "keymap \"main\" { \"cloes-pane\" \"x\" }\n")
			},
			node: "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ro := t.TempDir()
			dir := configDir(t, ro)
			c.setup(t, dir)
			path := filepath.Join(dir, "config.kdl")
			// What the read-only load must leave alone: the state files it finds.
			goodBefore, goodStatErr := os.ReadFile(path + goodSuffix)

			t.Setenv("XDG_CONFIG_HOME", ro)
			gotCfg, gotErr := LoadDefaultPathReadOnly()
			if got := gotCfg.PlanHarness(); got != c.node {
				t.Errorf("read-only node = %q, want %q", got, c.node)
			}
			if _, err := os.Stat(path + ErrorSuffix); !os.IsNotExist(err) {
				t.Errorf("the read-only load wrote %s", path+ErrorSuffix)
			}
			goodAfter, afterErr := os.ReadFile(path + goodSuffix)
			if (goodStatErr == nil) != (afterErr == nil) || string(goodBefore) != string(goodAfter) {
				t.Errorf("the read-only load wrote %s: before %q, after %q", path+goodSuffix, goodBefore, goodAfter)
			}

			// The same tree through the ordinary loader, in its own copy so the
			// state files it writes cannot confuse the read-only checks above.
			rw := t.TempDir()
			dir = configDir(t, rw)
			c.setup(t, dir)
			t.Setenv("XDG_CONFIG_HOME", rw)
			wantCfg, wantErr := LoadDefaultPath(false)
			if got := wantCfg.PlanHarness(); got != c.node {
				t.Errorf("default loader node = %q, want %q", got, c.node)
			}
			if (gotErr == nil) != (wantErr == nil) {
				t.Errorf("read-only error = %v, default loader error = %v, want the same shape", gotErr, wantErr)
			}
		})
	}
}

// configDir makes the dm folder under a temp XDG_CONFIG_HOME and returns it,
// the folder whose config.kdl the default-path loaders read.
func configDir(t *testing.T, xdg string) string {
	t.Helper()
	dir := filepath.Join(xdg, "dm")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}
