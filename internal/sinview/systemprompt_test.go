package sinview

import (
	"strings"
	"testing"

	"dm/internal/sin"
	"dm/internal/tui"
)

// promptChat is a loop that reports a prompt, so a test can prove the command
// prints the message a call sends.
type promptChat struct {
	fakeChat
	prompts sin.Prompts
}

func (p *promptChat) Prompts() sin.Prompts { return p.prompts }

// promptFixture is one resolved prompt with every part the report prints.
func promptFixture(extra string) sin.Prompts {
	p := sin.Prompts{
		Base:    "SIN: a thin chat loop over OpenRouter.",
		Source:  "prompts/system.md",
		Context: []sin.ContextFile{{Path: "/work/AGENTS.md", Body: "Check before claiming."}},
		Skills: []sin.Skill{{
			Name:        "dungeon",
			Description: "Plan work as units.",
			Path:        "/skills/dungeon/SKILL.md",
		}},
		Fold: "Summarise this conversation.",
	}
	p.System = strings.Join([]string{p.Base, p.Context[0].Body, extra}, "\n\n")
	return p
}

// TestSystemPromptShowsTheWholeMessage pins the command: the panel carries the
// preamble, the context file and the skill advertisement, because the claim the
// command exists for is what the model reads on every call.
func TestSystemPromptShowsTheWholeMessage(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 80, 24
	m.agent = &promptChat{prompts: promptFixture("one body line")}

	typeLine(m, "/system-prompt")
	if cmds := m.enter(); len(cmds) != 0 {
		t.Fatalf("enter returned %d commands, want the panel and no work", len(cmds))
	}
	if len(m.panel) == 0 {
		t.Fatal("/system-prompt opened no panel")
	}
	if !strings.Contains(m.panel[0], "system prompt") {
		t.Fatalf("the panel title is %q, want it to name the system prompt", m.panel[0])
	}
	body := strings.Join(m.panel, "\n")
	for _, want := range []string{
		"SIN: a thin chat loop over OpenRouter.",
		"Check before claiming.",
		"skills    1 advertised",
		"Summarise this conversation.",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("the panel lacks %q:\n%s", want, body)
		}
	}
	if view := m.view(); !strings.Contains(view, "system prompt") {
		t.Fatalf("the panel is not painted:\n%s", view)
	}
}

// TestSystemPromptPanelScrolls pins the one key the panel keeps: a whole prompt
// is longer than the body, so page up and page down move it rather than closing
// it, and every other key puts the session back.
func TestSystemPromptPanelScrolls(t *testing.T) {
	long := strings.TrimRight(strings.Repeat("a body line that wraps at eighty columns\n", 120), "\n")
	m := newModel("main")
	m.cols, m.rows = 80, 24
	m.agent = &promptChat{prompts: promptFixture(long)}

	// A prompt longer than the body opens at its title, so the first thing the
	// operator reads is the start of the message a call sends.
	typeLine(m, "/system-prompt")
	m.enter()
	if m.panel == nil {
		t.Fatal("/system-prompt opened no panel")
	}
	if m.panelScroll == 0 {
		t.Fatalf("the panel opened at offset 0, want its top")
	}
	top := m.view()
	if !strings.Contains(top, "system prompt  ") {
		t.Fatalf("the panel did not open at its title:\n%s", top)
	}

	m.key(tui.Key{Name: "pgdown"})
	if m.panel == nil {
		t.Fatal("page down dismissed the panel")
	}
	if got := m.view(); got == top {
		t.Fatal("page down painted the same rows")
	}
	if strings.Contains(m.view(), "system prompt  ") {
		t.Fatalf("the title is still on screen after page down:\n%s", m.view())
	}

	m.key(tui.Key{Name: "pgup"})
	if !strings.Contains(m.view(), "system prompt  ") {
		t.Fatalf("page up did not return to the title:\n%s", m.view())
	}

	m.key(tui.Key{Name: "x"})
	if m.panel != nil {
		t.Fatal("a plain key did not dismiss the panel")
	}
	if string(m.prompt) != "" {
		t.Fatalf("the dismissing key typed %q", string(m.prompt))
	}
}

// TestSystemPromptNeedsALoopThatReadsIt pins the refusal: a loop that cannot
// report its prompt is a notice, not an empty panel.
func TestSystemPromptNeedsALoopThatReadsIt(t *testing.T) {
	m := newModel("main")
	m.agent = &fakeChat{}

	typeLine(m, "/system-prompt")
	m.enter()
	if m.panel != nil {
		t.Fatalf("a loop with no prompt opened %v", m.panel)
	}
	if !m.noticeErr || !strings.Contains(m.notice, "prompt") {
		t.Fatalf("notice = %q (%v), want the refusal", m.notice, m.noticeErr)
	}
}
