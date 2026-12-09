package sin

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReports pins each headless section. The reports read the config and the
// filesystem, so the test owns both: a temporary home, one config file, and one
// skill set.
func TestReports(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))

	dir := filepath.Join(home, ".config", "sin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// The config file is present, the key is not: a report must not need one.
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := Config{
		Model:     "test/model",
		Budget:    32000,
		TurnLimit: maxRounds * 32000,
		Dir:       dir,
		State:     filepath.Join(home, ".local", "state", "sin"),
		Workspace: filepath.Join(home, "work"),
	}
	prompts := Prompts{
		Base:    "you are sin",
		Source:  "prompts/system.md",
		Context: []ContextFile{{Path: filepath.Join(home, "work", "AGENTS.md"), Body: "rule one"}},
		Skills: []Skill{
			{Name: "alpha", Description: "does alpha", Path: "/skills/alpha/SKILL.md"},
			{Name: "beta", Description: "does beta", Path: "/skills/beta/SKILL.md", Hidden: true},
		},
		Fold: "fold it",
	}
	prompts.System = prompts.Base + "\n\nrule one"

	log, err := OpenSession(t.TempDir(), "main")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	if err := log.write(Record{Kind: "msg", Msg: &Message{Role: "user", Content: "read a.txt"}}); err != nil {
		t.Fatal(err)
	}

	// line is how a presence row reads: label, path, verdict.
	line := func(label, path, state string) string {
		return fmt.Sprintf("%-8s %-40s %s", label, path, state)
	}

	tests := []struct {
		name string
		run  func(io.Writer)
		want []string
		not  []string
	}{
		{
			name: "config names every path and its presence",
			run:  func(w io.Writer) { ReportConfig(w, cfg) },
			want: []string{
				"model    test/model",
				"budget   32000 tok",
				fmt.Sprintf("turn cap %d tok", maxRounds*32000),
				"dir      " + dir,
				line("config", filepath.Join(dir, "config.json"), "present"),
				line("prompt", filepath.Join(dir, "system.md"), "absent"),
				line("embedded", "prompts/system.md", "present"),
				line("fold", "prompts/fold.md", "present"),
				line("key", filepath.Join(dir, "key"), "absent"),
				line("agents", filepath.Join(home, ".agents", "AGENTS.md"), "absent"),
				line("tools", filepath.Join(dir, "tools"), "absent"),
				line("shipped", filepath.Join(cfg.State, "tools"), "absent"),
				line("state", cfg.State, "absent"),
			},
			not: []string{"key from"},
		},
		{
			name: "prompt names the parts and prints both prompts",
			run:  func(w io.Writer) { ReportPrompt(w, prompts) },
			want: []string{
				"preamble  prompts/system.md  11 chars",
				"context   " + filepath.Join(home, "work", "AGENTS.md") + "  8 chars",
				"skills    1 advertised",
				"total     21 chars  ~5 tok",
				"you are sin\n\nrule one",
				"--- fold  prompts/fold.md  7 chars ---\nfold it",
			},
			not: []string{"does beta"},
		},
		{
			name: "skills split advertised from hidden",
			run:  func(w io.Writer) { ReportSkills(w, prompts) },
			want: []string{
				fmt.Sprintf("%-11s %-22s %5d chars  %s", "advertised", "alpha", 10, "/skills/alpha/SKILL.md"),
				fmt.Sprintf("%-11s %-22s %5d chars  %s", "hidden", "beta", 9, "/skills/beta/SKILL.md"),
			},
		},
		{
			name: "tools name the registry and the origin",
			run: func(w io.Writer) {
				ReportTools(w, cfg, Options{Prompts: &prompts, Env: func(string) string { return "" }}, "main")
			},
			want: []string{
				"bash       builtin",
				"edit       builtin",
				"read       builtin",
				"skill      builtin",
				"write      builtin",
			},
			// A registry with no host and no shelf runner has neither tool.
			not: []string{"ask", "shelf"},
		},
		{
			name: "stats read the log alone",
			run:  func(w io.Writer) { ReportStats(w, log, "main") },
			want: []string{
				"session main",
				"1 turn",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			tc.run(&b)
			out := b.String()
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q:\n%s", want, out)
				}
			}
			for _, not := range tc.not {
				if strings.Contains(out, not) {
					t.Errorf("unwanted %q:\n%s", not, out)
				}
			}
		})
	}
}

// TestReportShippedTools pins the seam a live agent has: a report build must
// install the embedded wrappers into <state>/tools, exactly where the agent
// does, and discovery must then find all five. Before the build, the shipped
// row in --config reads absent, so the operator can see the install happen.
func TestReportShippedTools(t *testing.T) {
	home := t.TempDir()
	cfg := Config{
		Model:     "test/model",
		Dir:       filepath.Join(home, ".config", "sin"),
		State:     t.TempDir(),
		Workspace: t.TempDir(),
	}
	shipped := filepath.Join(cfg.State, "tools")
	row := func(state string) string {
		return fmt.Sprintf("%-8s %-40s %s", "shipped", shipped, state)
	}

	configOut := func() string {
		var b bytes.Buffer
		ReportConfig(&b, cfg)
		return b.String()
	}
	if out := configOut(); !strings.Contains(out, row("absent")) {
		t.Errorf("shipped row before the build:\n%s", out)
	}

	var b bytes.Buffer
	notes := ReportTools(&b, cfg, Options{Env: func(string) string { return "" }}, "main")
	if len(notes) != 0 {
		t.Errorf("ReportTools notes %q, want none", notes)
	}
	out := b.String()
	for _, name := range []string{"mem", "plan", "ved-edit", "ved-insert", "ved-sub"} {
		origin := "sin-tool-" + name
		want := fmt.Sprintf("%-10s %s", name, origin)
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}

	if out := configOut(); !strings.Contains(out, row("present")) {
		t.Errorf("shipped row after the build:\n%s", out)
	}
	if _, err := os.Stat(shipped); err != nil {
		t.Errorf("shipped dir: %v", err)
	}
}
