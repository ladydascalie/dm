package sin

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// kitNames is the shipped set. The list is pinned, so a wrapper that vanishes
// from the embed fails here rather than silently shrinking the tool surface.
var kitNames = []string{"mem", "plan", "ved-edit", "ved-insert", "ved-sub"}

// TestKitMaterialises proves the embedded set lands executable in a state
// directory, and that the second build writes nothing: state is regenerable, so
// an install must be cheap and idempotent.
func TestKitMaterialises(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tools")

	if err := InstallKit(dir); err != nil {
		t.Fatalf("install: %v", err)
	}
	for _, name := range kitNames {
		path := filepath.Join(dir, toolPrefix+name)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if info.Mode().Perm()&0o111 != 0o111 {
			t.Fatalf("%s is not executable: %v", name, info.Mode())
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want, err := fs.ReadFile(kit, kitDir+"/"+toolPrefix+name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if string(got) != string(want) {
			t.Fatalf("%s does not match the embedded copy", name)
		}
	}

	marks := make(map[string]time.Time, len(kitNames))
	for _, name := range kitNames {
		info, err := os.Stat(filepath.Join(dir, toolPrefix+name))
		if err != nil {
			t.Fatal(err)
		}
		marks[name] = info.ModTime()
	}

	// A rewrite would move the mtime; give the clock room to show it if it did.
	time.Sleep(10 * time.Millisecond)
	if err := InstallKit(dir); err != nil {
		t.Fatalf("second install: %v", err)
	}
	for _, name := range kitNames {
		info, err := os.Stat(filepath.Join(dir, toolPrefix+name))
		if err != nil {
			t.Fatal(err)
		}
		if !info.ModTime().Equal(marks[name]) {
			t.Fatalf("%s was rewritten on the second install", name)
		}
	}
}

// TestKitReplacesStaleContent is the other half of "only when it differs": a
// changed file is rewritten, and a lost execute bit is restored.
func TestKitReplacesStaleContent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tools")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, toolPrefix+"mem")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := InstallKit(dir); err != nil {
		t.Fatalf("install: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "stale") {
		t.Fatalf("stale wrapper survived: %q", got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o111 != 0o111 {
		t.Fatalf("replaced wrapper is not executable: %v", info.Mode())
	}
}

// TestDiscoveryFindsTheShippedSet builds a registry on a temp state directory
// with no SIN_TOOLS and an empty PATH, so every tool it finds came from the
// embedded set. $HOME is redirected to an empty directory and the environment
// function answers nothing, which is how the test says "no operator install".
func TestDiscoveryFindsTheShippedSet(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	state := t.TempDir()
	dir := filepath.Join(state, "tools")

	r := newRegistry(toolsConfig{root: t.TempDir(), session: "test", toolsDir: dir})
	env := func(string) string { return "" }
	if notes := r.discover(env); len(notes) != 0 {
		t.Fatalf("notes = %v", notes)
	}

	names := map[string]bool{}
	for _, tool := range r.list() {
		names[tool.Name] = true
		if tool.Origin == "builtin" {
			continue
		}
		if !strings.HasPrefix(tool.Origin, toolPrefix) {
			t.Fatalf("%s has origin %q", tool.Name, tool.Origin)
		}
	}
	for _, name := range kitNames {
		if !names[name] {
			t.Fatalf("%s is not registered; tools = %v", name, names)
		}
	}

	// The schema is the wrapper's --describe reply, not a Go copy of it.
	for _, decl := range r.decls() {
		if decl.Function.Name != "plan" {
			continue
		}
		if !strings.Contains(decl.Function.Description, "planner") {
			t.Fatalf("plan description = %q", decl.Function.Description)
		}
		props, _ := decl.Function.Parameters["properties"].(map[string]any)
		if _, ok := props["args"]; !ok {
			t.Fatalf("plan parameters = %v", decl.Function.Parameters)
		}
	}
}

// TestKitToolsKeepTheWrappedExitCode pins the two wrappers that pass an argv
// array through. The xargs path replaced every failing call with its own 123,
// so sin reported a code the tool never returned; a phrase also has to stay one
// argument.
func TestKitToolsKeepTheWrappedExitCode(t *testing.T) {
	shipped := filepath.Join(t.TempDir(), "tools")
	if err := InstallKit(shipped); err != nil {
		t.Fatalf("install: %v", err)
	}

	// The fake prints its argv, one element per line, then fails the way a
	// status with several encounters does.
	body := `#!/bin/sh
for a in "$@"; do printf '[%s]\n' "$a"; done
exit 2
`
	tools := []struct {
		tool, program, args, phrase string
	}{
		{"plan", "dm", `["set", "unit-1", "done", "--note", "a phrase with spaces"]`, "a phrase with spaces"},
		{"mem", "mem", `["add", "--tier", "pi", "--slug", "a-slug", "a fact with spaces"]`, "a fact with spaces"},
	}
	for _, tc := range tools {
		t.Run(tc.tool, func(t *testing.T) {
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, tc.program), []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}

			cmd := exec.Command(filepath.Join(shipped, toolPrefix+tc.tool))
			cmd.Env = []string{"PATH=" + bin + ":" + os.Getenv("PATH")}
			cmd.Stdin = strings.NewReader(`{"args":` + tc.args + `}`)
			out, err := cmd.CombinedOutput()

			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("%s exit = %v, output = %q", tc.tool, err, out)
			}
			if exit.ExitCode() != 2 {
				t.Fatalf("%s exit = %d, want 2; output = %q", tc.tool, exit.ExitCode(), out)
			}
			if !strings.Contains(string(out), "["+tc.phrase+"]") {
				t.Fatalf("%s argv lost the phrase %q: %q", tc.tool, tc.phrase, out)
			}
		})
	}
}

// TestOperatorWrapperWins keeps the order honest: a SIN_TOOLS entry shadows the
// shipped file of the same name.
func TestOperatorWrapperWins(t *testing.T) {
	state := t.TempDir()
	shipped := filepath.Join(state, "tools")
	if err := InstallKit(shipped); err != nil {
		t.Fatalf("install: %v", err)
	}

	own := t.TempDir()
	body := `#!/bin/sh
if [ "$1" = "--describe" ]; then
  echo '{"description":"the operator copy","parameters":{"type":"object","properties":{},"required":[]}}'
  exit 0
fi
`
	if err := os.WriteFile(filepath.Join(own, toolPrefix+"mem"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	r := newRegistry(toolsConfig{root: t.TempDir(), session: "test", toolsDir: shipped})
	env := func(k string) string {
		if k == "SIN_TOOLS" {
			return own
		}
		return ""
	}
	if notes := r.discover(env); len(notes) != 0 {
		t.Fatalf("notes = %v", notes)
	}
	for _, decl := range r.decls() {
		if decl.Function.Name == "mem" {
			if decl.Function.Description != "the operator copy" {
				t.Fatalf("mem came from %q", decl.Function.Description)
			}
			return
		}
	}
	t.Fatal("mem was not registered")
}

// TestOperatorWrapperInConfigDir proves dm's config directory is an operator
// tool home: a wrapper in its sin-tools leaf is registerable, and it wins over
// the shipped file of the same name. sin reads that directory and never writes
// it, so an operator's own wrapper needs no environment variable.
func TestOperatorWrapperInConfigDir(t *testing.T) {
	state := t.TempDir()
	shipped := filepath.Join(state, "tools")
	if err := InstallKit(shipped); err != nil {
		t.Fatalf("install: %v", err)
	}

	config := t.TempDir()
	own := filepath.Join(config, toolsName)
	if err := os.MkdirAll(own, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `#!/bin/sh
if [ "$1" = "--describe" ]; then
  echo '{"description":"the config dir copy","parameters":{"type":"object","properties":{},"required":[]}}'
  exit 0
fi
`
	if err := os.WriteFile(filepath.Join(own, toolPrefix+"mem"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	r := newRegistry(toolsConfig{root: t.TempDir(), session: "test", configDir: config, toolsDir: shipped})
	if notes := r.discover(func(string) string { return "" }); len(notes) != 0 {
		t.Fatalf("notes = %v", notes)
	}
	for _, decl := range r.decls() {
		if decl.Function.Name == "mem" {
			if decl.Function.Description != "the config dir copy" {
				t.Fatalf("mem came from %q", decl.Function.Description)
			}
			return
		}
	}
	t.Fatal("mem was not registered")
}
