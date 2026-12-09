package sin

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testRegistry builds a registry with no dm, so tools run as children.
func testRegistry(root string) *registry {
	return newRegistry(toolsConfig{root: root, sh: LocalRunner{Root: root}, session: "test"})
}

func TestEditRefusesAmbiguousText(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(path, []byte("x := 1\nx := 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	r := testRegistry(dir)
	args, _ := json.Marshal(map[string]string{"path": "a.txt", "old": "x := 1", "new": "x := 2"})
	got := r.run(context.Background(), "edit", string(args))
	if !strings.Contains(got, "2 times") {
		t.Fatalf("edit said %q", got)
	}
	b, _ := os.ReadFile(path)
	if string(b) != "x := 1\nx := 1\n" {
		t.Fatalf("file changed: %q", b)
	}
}

func TestToolsStayInsideWorkspace(t *testing.T) {
	r := testRegistry(t.TempDir())
	for _, path := range []string{"../x", "/etc/passwd", ""} {
		args, _ := json.Marshal(map[string]string{"path": path})
		if got := r.run(context.Background(), "read", string(args)); !strings.HasPrefix(got, "error:") {
			t.Fatalf("read %q returned %q", path, got)
		}
	}
}

func TestExternalToolDescribesAndRuns(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, toolPrefix+"echo")
	body := `#!/bin/sh
if [ "$1" = "--describe" ]; then
  echo '{"description":"echo the command","parameters":{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}}'
  exit 0
fi
jq -r '.command'
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	r := testRegistry(dir)
	env := func(k string) string {
		switch k {
		case "SIN_TOOLS":
			return dir
		case "PATH":
			return os.Getenv("PATH")
		}
		return ""
	}
	if notes := r.discover(env); len(notes) != 0 {
		t.Fatalf("notes = %v", notes)
	}

	names := strings.Join(r.names(), ",")
	if !strings.Contains(names, "echo") {
		t.Fatalf("tools = %s", names)
	}
	for _, decl := range r.decls() {
		if decl.Function.Name == "echo" && decl.Function.Description != "echo the command" {
			t.Fatalf("decl = %+v", decl.Function)
		}
	}
	if got := r.run(context.Background(), "echo", `{"command":"hello"}`); got != "hello" {
		t.Fatalf("echo returned %q", got)
	}
}
