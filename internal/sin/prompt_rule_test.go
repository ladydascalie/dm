package sin

import (
	"strings"
	"testing"
)

// TestSystemPromptRules loads the shipped preamble the way a session does and
// holds the operating rules in it. A rule that lives only in prompts/system.md
// is one override away from silence: the test reads the loaded Base, the exact
// text every call pays for.
func TestSystemPromptRules(t *testing.T) {
	t.Setenv("SIN_PROMPT", "")
	prompts := LoadPrompts(PromptPaths{Root: t.TempDir(), Home: t.TempDir()})
	base := prompts.Base

	cases := []struct {
		rule string
		want []string
	}{
		{
			rule: "check before claiming",
			want: []string{"Check before claiming", "read the code or run the help", "answer anyway and name what you could not verify"},
		},
		{
			rule: "never kill by name pattern",
			want: []string{"Never kill a process by name pattern", "pane or pid"},
		},
		{
			rule: "plan before a second pass",
			want: []string{"call the plan tool before editing", "A one-pass question is answered, not planned"},
		},
		{
			rule: "read before edit",
			want: []string{"Read a file before you edit it"},
		},
		{
			rule: "codemode before a pile of calls",
			want: []string{"Reach for `code` when a job takes more than one call", "only what it prints or returns reaches you"},
		},
		{
			rule: "read output, not files",
			want: []string{"Never send output to a file", "A background `bash` returns a pane id"},
		},
		{
			rule: "name the file path",
			want: []string{"Show the file path when you name a file"},
		},
		{
			rule: "act on the harness line",
			want: []string{
				"When the harness line names a repeated call, do not make that call again",
				"use what it returned already",
			},
		},
	}
	for _, c := range cases {
		for _, want := range c.want {
			if !strings.Contains(base, want) {
				t.Fatalf("%s: system prompt lacks %q; base = %q", c.rule, want, base)
			}
		}
	}

	// The plan rule has to name the tool a session can call, not a concept.
	if !strings.Contains(base, "plan tool") {
		t.Fatalf("system prompt does not name the plan tool; base = %q", base)
	}

	// The timebox rule lives on the harness line, which knows the box, and not in
	// the preamble, which every session reads. A preamble that names a timebox
	// gives a session with no box a deadline to claim: one model did exactly that
	// and stopped a turn it had barely started.
	if strings.Contains(strings.ToLower(base), "timebox") {
		t.Fatalf("the preamble names a timebox, which only the harness line may do; base = %q", base)
	}
}
