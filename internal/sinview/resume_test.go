package sinview

// The resume picker: this workspace's logs, the line that opened each, a fuzzy
// filter on the prompt line, and the three keys a list needs. At the startup
// door it is the first screen, before any log is opened.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dm/internal/sin"
	"dm/internal/tui"
)

// resumeModel is a view whose picker is open over a temp session root.
func resumeModel(t *testing.T, dir string) *model {
	t.Helper()
	m := newModel("main")
	m.state = dir
	m.openResume(false)
	return m
}

// picked ids of the rows the filter keeps, in ranked order.
func pickedIDs(m *model) []string {
	rows := m.resumeMatches()
	out := make([]string, 0, len(rows))
	for _, at := range rows {
		out = append(out, m.resume[at].id)
	}
	return out
}

// TestResumeShowsTheOpeningLine proves a row is the conversation, not its file
// name: the first user line, folded, with the current log marked.
func TestResumeShowsTheOpeningLine(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("  pick up   the plot\nsecond line"))
	writeLog(t, dir, "work", userRecord("another job"))
	now := time.Now()
	for _, id := range []string{"main", "work"} {
		if err := os.Chtimes(filepath.Join(dir, id+".jsonl"), now, now); err != nil {
			t.Fatal(err)
		}
	}

	picks := sessionPicks(dir, "main")
	if len(picks) != 2 {
		t.Fatalf("picks = %d, want 2", len(picks))
	}
	for _, p := range picks {
		switch p.id {
		case "main":
			if p.line != "pick up the plot" {
				t.Errorf("main line = %q", p.line)
			}
			if !p.current {
				t.Error("main is not marked current")
			}
		case "work":
			if p.line != "another job" {
				t.Errorf("work line = %q", p.line)
			}
		}
	}
}

// TestResumeFiltersTheList proves the prompt line is a fuzzy filter over the
// opening line and the id, and that an empty line keeps everything.
func TestResumeFiltersTheList(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("fix the rail"))
	writeLog(t, dir, "work", userRecord("review the spec"))
	m := resumeModel(t, dir)

	if got := pickedIDs(m); len(got) != 2 {
		t.Fatalf("an empty filter keeps %v, want both", got)
	}
	typeLine(m, "rail")
	if got := pickedIDs(m); len(got) != 1 || got[0] != "main" {
		t.Fatalf("filter rail = %v, want main", got)
	}
	m.setInput("work", 4)
	if got := pickedIDs(m); len(got) != 1 || got[0] != "work" {
		t.Fatalf("filter work = %v, want work", got)
	}
	m.setInput("zzz", 3)
	if got := pickedIDs(m); len(got) != 0 {
		t.Fatalf("filter zzz = %v, want none", got)
	}
}

// TestResumeEnterOpensTheSession proves enter takes the same switch a /session
// line takes, and leaves the picker.
func TestResumeEnterOpensTheSession(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("one"))
	writeLog(t, dir, "work", userRecord("two"))
	m := newModel("main")
	m.state = dir
	chosen := ""
	m.open = func(id string) (opened, error) {
		chosen = id
		log, err := sin.OpenSession(dir, id)
		if err != nil {
			return opened{}, err
		}
		return opened{log: log, agent: &fakeChat{}}, nil
	}
	m.openResume(true)

	typeLine(m, "work")
	m.key(tui.Key{Name: "enter"})
	if chosen != "work" {
		t.Fatalf("opened %q, want work", chosen)
	}
	if m.resumeOpen {
		t.Fatal("the picker stayed open after a choice")
	}
	if m.session != "work" {
		t.Fatalf("session = %q, want work", m.session)
	}
	if m.log != nil {
		_ = m.log.Close()
	}
}

// TestResumeStartupDoorQuits proves -r's esc leaves sin, while the /session
// picker's esc only closes the list and returns to the frame.
func TestResumeStartupDoorQuits(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("one"))
	m := newModel("main")
	m.state = dir

	m.openResume(true)
	cmds := m.key(tui.Key{Name: "esc"})
	if len(cmds) != 1 || !cmds[0].Quit {
		t.Fatalf("the startup esc returned %v, want quit", cmds)
	}

	m.openResume(false)
	if cmds := m.key(tui.Key{Name: "esc"}); len(cmds) != 0 {
		t.Fatalf("/session esc returned %v, want no command", cmds)
	}
	if m.resumeOpen {
		t.Fatal("esc did not close the picker")
	}
}

// TestResumeDeleteRemovesALogAndRefusesTheOpenOne proves ctrl+d deletes a spent
// log and never the one being written.
func TestResumeDeleteRemovesALogAndRefusesTheOpenOne(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("one"))
	writeLog(t, dir, "spent", userRecord("two"))
	m := resumeModel(t, dir)

	typeLine(m, "spent")
	m.key(tui.Key{Name: "ctrl+d"})
	if _, err := os.Stat(filepath.Join(dir, "spent.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("the spent log survived: %v", err)
	}
	if len(m.resume) != 1 {
		t.Fatalf("the list holds %d rows after the delete, want 1", len(m.resume))
	}

	m.setInput("main", 4)
	m.key(tui.Key{Name: "ctrl+d"})
	if _, err := os.Stat(filepath.Join(dir, "main.jsonl")); err != nil {
		t.Fatalf("the open log was deleted: %v", err)
	}
	if !strings.Contains(m.notice, "cannot delete") {
		t.Fatalf("notice = %q, want the refusal", m.notice)
	}
}
