package sin

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runRegistry builds a registry whose batch door uses the given runtime.
func runRegistry(t *testing.T, runtime string) *registry {
	t.Helper()
	root := t.TempDir()
	return newRegistry(toolsConfig{root: root, sh: LocalRunner{Root: root}, session: "test", runtime: runtime})
}

// callRun invokes the run tool with one script and an optional language.
func callRun(t *testing.T, r *registry, script, language string) string {
	t.Helper()
	args, err := json.Marshal(map[string]string{"script": script, "language": language})
	if err != nil {
		t.Fatal(err)
	}
	return r.run(context.Background(), "run", string(args))
}

// fakeInterpreter writes an executable named name. No body means it prints its
// own name, so a test can tell which interpreter ran.
func fakeInterpreter(t *testing.T, dir, name, body string) {
	t.Helper()
	if body == "" {
		body = "#!/bin/sh\necho " + name + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// fakePath puts only the named interpreters on PATH and returns the directory.
func fakePath(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range names {
		fakeInterpreter(t, dir, name, "")
	}
	t.Setenv("PATH", dir)
	return dir
}

// execPath keeps the shell's own startup quiet while the fake interpreter still
// wins, because it comes first.
func execPath(t *testing.T, names ...string) string {
	t.Helper()
	dir := fakePath(t, names...)
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	return dir
}

func TestRuntimeProbeOrder(t *testing.T) {
	cases := []struct {
		have []string
		want string
	}{
		{[]string{"python3"}, "python3"},
		{[]string{"lua"}, "lua"},
		{[]string{"node"}, "node"},
		{[]string{"deno"}, "deno"},
		{[]string{"python3", "lua", "node", "deno"}, "python3"},
		{[]string{"lua", "deno"}, "lua"},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.have, "+"), func(t *testing.T) {
			fakePath(t, tc.have...)
			name, path, err := pickRuntime("", RuntimeAuto, exec.LookPath)
			if err != nil {
				t.Fatal(err)
			}
			if name != tc.want {
				t.Fatalf("name = %q, want %q", name, tc.want)
			}
			if filepath.Base(path) != tc.want {
				t.Fatalf("path = %q, want the %q on PATH", path, tc.want)
			}
		})
	}

	t.Run("none", func(t *testing.T) {
		fakePath(t)
		_, _, err := pickRuntime("", RuntimeAuto, exec.LookPath)
		if err == nil || !strings.Contains(err.Error(), "no python3, lua, node or deno on PATH") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestRuntimeNamedMustResolve(t *testing.T) {
	fakePath(t, "lua")
	if name, path, err := pickRuntime("", "lua", exec.LookPath); err != nil || name != "lua" || filepath.Base(path) != "lua" {
		t.Fatalf("pickRuntime = %q, %q, %v", name, path, err)
	}

	_, _, err := pickRuntime("", "deno", exec.LookPath)
	if err == nil || !strings.Contains(err.Error(), "no deno on PATH") {
		t.Fatalf("err = %v", err)
	}
}

func TestRuntimeSetting(t *testing.T) {
	cases := []struct {
		file, env, want, wantErr string
	}{
		{"", "", RuntimeAuto, ""},
		{"lua", "", "lua", ""},
		{"lua", "node", "node", ""},
		{"ruby", "", "", "not one of"},
		{"", "ruby", "", "not one of"},
		{"ruby", "lua", "lua", ""},
	}
	for _, tc := range cases {
		got, err := runtimeSetting(tc.file, tc.env)
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("runtimeSetting(%q,%q) err = %v", tc.file, tc.env, err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Fatalf("runtimeSetting(%q,%q) = %q, %v", tc.file, tc.env, got, err)
		}
	}
}

func TestLoadConfigRuntime(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "test-key")
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("SIN_RUNTIME", "")

	dir := filepath.Join(cfgHome, "sin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "config.json")

	if cfg, err := LoadConfig(); err != nil || cfg.Runtime != RuntimeAuto {
		t.Fatalf("Runtime = %q, %v, want auto", cfg.Runtime, err)
	}

	if err := os.WriteFile(file, []byte(`{"runtime":"lua"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if cfg, err := LoadConfig(); err != nil || cfg.Runtime != "lua" {
		t.Fatalf("Runtime = %q, %v, want lua", cfg.Runtime, err)
	}

	// The environment wins over the file.
	t.Setenv("SIN_RUNTIME", "node")
	if cfg, err := LoadConfig(); err != nil || cfg.Runtime != "node" {
		t.Fatalf("Runtime = %q, %v, want node", cfg.Runtime, err)
	}

	// An unknown value is refused at load, and the accepted set is named.
	t.Setenv("SIN_RUNTIME", "ruby")
	if _, err := LoadConfig(); err == nil || !strings.Contains(err.Error(), "python3, python, lua, node, deno, auto") {
		t.Fatalf("err = %v, want the accepted set named", err)
	}

	t.Setenv("SIN_RUNTIME", "")
	if err := os.WriteFile(file, []byte(`{"runtime":"ruby"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(); err == nil || !strings.Contains(err.Error(), "python3, python, lua, node, deno, auto") {
		t.Fatalf("err = %v, want the accepted set named", err)
	}
}

func TestRunLanguageWins(t *testing.T) {
	// Both interpreters print their own name, so the result says who ran.
	execPath(t, "lua", "node")

	r := runRegistry(t, "lua")
	if got := callRun(t, r, `print("hi")`, ""); got != "lua" {
		t.Fatalf("configured runtime ran %q, want lua", got)
	}
	if got := callRun(t, r, `console.log("hi")`, "node"); got != "node" {
		t.Fatalf("per-call language ran %q, want node", got)
	}

	r = runRegistry(t, RuntimeAuto)
	if got := callRun(t, r, `print("hi")`, "node"); got != "node" {
		t.Fatalf("per-call language ran %q, want node", got)
	}
}

func TestRunRejectsUnknownLanguage(t *testing.T) {
	r := runRegistry(t, RuntimeAuto)
	got := callRun(t, r, `print("hi")`, "ruby")
	if !strings.Contains(got, "python3, python, lua, node, deno, auto") {
		t.Fatalf("got %q, want the accepted set named", got)
	}
}

func TestRunPython(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not on PATH")
	}
	r := runRegistry(t, RuntimeAuto)
	if got := callRun(t, r, "print('value-from-python')", ""); got != "value-from-python" {
		t.Fatalf("got %q", got)
	}
}

func TestRunLua(t *testing.T) {
	if _, err := exec.LookPath("lua"); err != nil {
		t.Skip("lua is not on PATH")
	}
	r := runRegistry(t, RuntimeAuto)
	if got := callRun(t, r, `print("value-from-lua")`, "lua"); got != "value-from-lua" {
		t.Fatalf("got %q", got)
	}
}

func TestRunKeepsScriptIntact(t *testing.T) {
	// The fake interpreter cats the temp file, so the result is exactly what
	// the file holds: quoting, backslashes and blank lines included.
	dir := t.TempDir()
	fakeInterpreter(t, dir, "python3", "#!/bin/sh\nexec /bin/cat \"$1\"\n")
	t.Setenv("PATH", dir+":/usr/bin:/bin")

	script := "it's \"quoted\"\nback\\slash\n\nblank line above\n"
	r := runRegistry(t, RuntimeAuto)
	if got := callRun(t, r, script, ""); got != strings.TrimRight(script, "\n") {
		t.Fatalf("got %q, want the script intact", got)
	}
}

func TestRunCapsOutput(t *testing.T) {
	dir := t.TempDir()
	fakeInterpreter(t, dir, "python3", "#!/bin/sh\nexec /bin/cat \"$1\"\n")
	t.Setenv("PATH", dir+":/usr/bin:/bin")

	script := strings.Repeat("a", 9000)
	r := runRegistry(t, "python3")
	got := callRun(t, r, script, "")
	if !strings.Contains(got, "808 bytes clipped") {
		t.Fatalf("got %d bytes, want the 808 byte cut named", len(got))
	}
	if len(got) > runOutputCap+64 {
		t.Fatalf("got %d bytes, want the cap near %d", len(got), runOutputCap)
	}
}

func TestRunReportsExit(t *testing.T) {
	dir := t.TempDir()
	fakeInterpreter(t, dir, "python3", "#!/bin/sh\nexit 3\n")
	t.Setenv("PATH", dir+":/usr/bin:/bin")

	r := runRegistry(t, "python3")
	if got := callRun(t, r, "print('x')", ""); !strings.Contains(got, "exit: 3") {
		t.Fatalf("got %q, want exit: 3", got)
	}
}

func TestRunMissingInterpreter(t *testing.T) {
	fakePath(t)
	r := runRegistry(t, "python3")
	got := callRun(t, r, "print('x')", "")
	want := "error: no python3 on PATH: install it or set SIN_RUNTIME=<one of python3, lua, node, deno>"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	// Auto with no interpreter says so once, not four times.
	r = runRegistry(t, RuntimeAuto)
	if got := callRun(t, r, "print('x')", ""); !strings.Contains(got, "no python3, lua, node or deno on PATH") {
		t.Fatalf("got %q", got)
	}
}

func TestRunRemovesTempFile(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	dir := t.TempDir()
	fakeInterpreter(t, dir, "python3", "#!/bin/sh\necho ok\n")
	t.Setenv("PATH", dir+":/usr/bin:/bin")

	r := runRegistry(t, "python3")
	if got := callRun(t, r, "print('x')", ""); got != "ok" {
		t.Fatalf("got %q", got)
	}
	entries, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		t.Fatalf("temp files left behind: %v", names)
	}
}

func TestRunSchema(t *testing.T) {
	r := runRegistry(t, RuntimeAuto)
	for _, decl := range r.decls() {
		if decl.Function.Name != "run" {
			continue
		}
		if got := strings.Join(requiredOf(t, decl), ","); got != "script" {
			t.Fatalf("required = %q, want script", got)
		}
		props, _ := decl.Function.Parameters["properties"].(map[string]any)
		if _, ok := props["language"]; !ok {
			t.Fatalf("parameters = %v, want language", decl.Function.Parameters)
		}
		for _, want := range []string{"batch door", "one script per call", "output is capped", "sin-tool-*"} {
			if !strings.Contains(decl.Function.Description, want) {
				t.Errorf("description is missing %q: %s", want, decl.Function.Description)
			}
		}
		return
	}
	t.Fatal("the run tool is not registered")
}

// requiredOf reads the schema's required list back as strings.
func requiredOf(t *testing.T, decl ToolDecl) []string {
	t.Helper()
	raw, ok := decl.Function.Parameters["required"].([]string)
	if !ok {
		t.Fatalf("required is %T, want []string", decl.Function.Parameters["required"])
	}
	return raw
}
