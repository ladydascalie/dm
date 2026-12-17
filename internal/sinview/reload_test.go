package sinview

// /reload is the mid-session door to the skill directories: the operator
// installs a skill while the frame is open, types /reload, and the notice says
// what arrived and what left. The command is a read, so it runs beside a turn
// in flight and the notice is the only thing it writes.

import (
	"strings"
	"testing"

	"dm/internal/sin"
	"dm/internal/tui"
)

// reloadChat is a loop that answers a skill reload the test chose, and counts
// the calls, so a test can pin both the notice and that the loop was asked once.
type reloadChat struct {
	fakeChat
	reloads int
	last    sin.SkillReload
}

func (r *reloadChat) ReloadSkills() sin.SkillReload {
	r.reloads++
	return r.last
}

// TestReloadNamesWhatArrivedAndLeft pins the notice: added and removed are
// named, and the total is always printed, because a reload that said nothing
// would read the same as one that found nothing.
func TestReloadNamesWhatArrivedAndLeft(t *testing.T) {
	cases := []struct {
		name string
		last sin.SkillReload
		want []string
	}{
		{"added", sin.SkillReload{Added: []string{"midway"}, Total: 8}, []string{"skills 8", "added midway"}},
		{"removed", sin.SkillReload{Removed: []string{"temporary"}, Total: 7}, []string{"skills 7", "removed temporary"}},
		{"both", sin.SkillReload{Added: []string{"a"}, Removed: []string{"b"}, Total: 7}, []string{"skills 7", "added a", "removed b"}},
		{"unchanged", sin.SkillReload{Total: 7}, []string{"skills 7", "unchanged"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fake := &reloadChat{last: c.last}
			m := newModel("main")
			m.cols, m.rows = 80, 24
			m.agent = fake

			typeLine(m, "/reload")
			if cmds := m.enter(); len(cmds) != 0 {
				t.Fatalf("enter returned %d commands, want the notice and no work", len(cmds))
			}
			if fake.reloads != 1 {
				t.Fatalf("the loop was asked %d times, want 1", fake.reloads)
			}
			for _, want := range c.want {
				if !strings.Contains(m.notice, want) {
					t.Fatalf("notice %q lacks %q", m.notice, want)
				}
			}
			if m.noticeErr {
				t.Fatalf("notice %q is marked an error", m.notice)
			}
		})
	}
}

// TestReloadWaitsForTheTurn pins the busy gate: a reload swaps the prompt and
// the skill tool, which the turn in flight is reading, so it refuses with the
// busy notice rather than landing mid call.
func TestReloadWaitsForTheTurn(t *testing.T) {
	fake := &reloadChat{last: sin.SkillReload{Added: []string{"midway"}, Total: 8}}
	m := busyModel(t, fake)

	typeLine(m, "/reload")
	if cmds := m.key(tui.Key{Name: "enter"}); len(cmds) != 0 {
		t.Fatalf("a busy reload asked for %+v, want the notice", cmds)
	}
	if fake.reloads != 0 {
		t.Fatalf("the loop was asked %d times while busy, want none", fake.reloads)
	}
	if !m.noticeErr || !strings.Contains(m.notice, "busy") {
		t.Fatalf("notice = %q (err %v), want the busy refusal", m.notice, m.noticeErr)
	}
}

// TestReloadRefusesWithoutADoor: a loop that cannot reload skills says so,
// rather than reporting a reload it never ran.
func TestReloadRefusesWithoutADoor(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 80, 24
	m.agent = &fakeChat{}

	typeLine(m, "/reload")
	m.enter()
	if !m.noticeErr || !strings.Contains(m.notice, "cannot reload") {
		t.Fatalf("notice = %q (err %v), want a refusal", m.notice, m.noticeErr)
	}
}
