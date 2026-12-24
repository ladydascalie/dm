package sin

// The note store's rules: where a workspace's notes live, what the column lists,
// how a title is cut, how a fresh name steps past a taken one, and that reading
// trims one newline and nothing else. Every test drives a temp directory: no
// real state, no second clock.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeNote writes one note file and stamps its ModTime at now minus age.
func writeNote(t *testing.T, path, body string, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	when := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC).Add(-age)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
}

// TestNotesRootReusesTheSessionKey pins the layout: notes live beside sessions/
// under the same workspace key, and no root file is written, because a note is
// found by workspace and nothing else.
func TestNotesRootReusesTheSessionKey(t *testing.T) {
	state := t.TempDir()
	dir, err := NotesRoot(state, "/home/b/Code/one")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(state, "notes", "--home-b-Code-one--"); dir != want {
		t.Fatalf("notes root = %q, want %q", dir, want)
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		t.Fatalf("notes root is not a directory: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("notes root holds %d entries, want none: no root file", len(entries))
	}

	// The same key SessionRoot gives the sessions tree: one rule, no second
	// spelling of it.
	sessions, err := SessionRoot(state, "/home/b/Code/one")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(sessions) != filepath.Base(dir) {
		t.Fatalf("session key %q, note key %q", filepath.Base(sessions), filepath.Base(dir))
	}
	// notes/ sits beside sessions/, never inside it, so a prune pass that walks
	// sessions/ cannot reach it.
	if filepath.Dir(dir) == sessions {
		t.Fatalf("notes root %q landed inside the sessions tree", dir)
	}

	two, err := NotesRoot(state, "/home/b/Code/two")
	if err != nil {
		t.Fatal(err)
	}
	if two == dir {
		t.Fatal("two workspaces share one notes directory")
	}
}

// TestNotesRootCreatesADirectoryTwice proves the door is idempotent: a second
// open of the same workspace answers the same directory and keeps its notes.
func TestNotesRootCreatesADirectoryTwice(t *testing.T) {
	state := t.TempDir()
	one, err := NotesRoot(state, "/home/b/Code/one")
	if err != nil {
		t.Fatal(err)
	}
	writeNote(t, filepath.Join(one, "20261210-120000.md"), "keep me\n", time.Hour)
	two, err := NotesRoot(state, "/home/b/Code/one")
	if err != nil {
		t.Fatal(err)
	}
	if one != two {
		t.Fatalf("second call = %q, want %q", two, one)
	}
	if _, err := os.Stat(filepath.Join(two, "20261210-120000.md")); err != nil {
		t.Fatalf("note went missing: %v", err)
	}
}

// TestListNotesSortsNewestFirstTiesByName pins the order: newest Mod first, and
// two notes in the same second by file name, so the list is stable on every
// read.
func TestListNotesSortsNewestFirstTiesByName(t *testing.T) {
	dir := t.TempDir()
	writeNote(t, filepath.Join(dir, "b.md"), "second\n", 2*time.Hour)
	writeNote(t, filepath.Join(dir, "a.md"), "first\n", 2*time.Hour)
	writeNote(t, filepath.Join(dir, "new.md"), "newest\n", time.Hour)
	writeNote(t, filepath.Join(dir, "old.md"), "oldest\n", 5*time.Hour)

	list := ListNotes(dir)
	var names []string
	for _, n := range list {
		names = append(names, filepath.Base(n.Path))
	}
	want := "new.md,a.md,b.md,old.md"
	if got := strings.Join(names, ","); got != want {
		t.Fatalf("order = %s, want %s", got, want)
	}
	if list[0].Title != "newest" {
		t.Fatalf("title = %q, want the first line", list[0].Title)
	}
	if want := int64(len("newest\n")); list[0].Size != want {
		t.Fatalf("size = %d, want %d", list[0].Size, want)
	}
}

// TestListNotesSkipsDirectoriesAndSymlinks proves the two things never listed.
// A directory called x.md is not a note, and a symlink is never followed, so a
// link to a file outside the tree is neither shown nor pasted.
func TestListNotesSkipsDirectoriesAndSymlinks(t *testing.T) {
	dir := t.TempDir()
	writeNote(t, filepath.Join(dir, "real.md"), "real note\n", time.Hour)
	if err := os.Mkdir(filepath.Join(dir, "dir.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plain.txt"), []byte("not a note\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.md")
	if err := os.WriteFile(outside, []byte("outside\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link.md")); err != nil {
		t.Fatal(err)
	}

	list := ListNotes(dir)
	if len(list) != 1 {
		t.Fatalf("list = %d notes, want 1", len(list))
	}
	if got := filepath.Base(list[0].Path); got != "real.md" {
		t.Fatalf("listed %q, want real.md", got)
	}
}

// TestListNotesNeverFails proves the store is total: a missing directory, an
// unreadable one and an empty one each read as a list, not an error, because
// the column paints what the disk answers.
func TestListNotesNeverFails(t *testing.T) {
	if got := ListNotes(filepath.Join(t.TempDir(), "absent")); len(got) != 0 {
		t.Fatalf("absent dir listed %d notes, want none", len(got))
	}
	if got := ListNotes(t.TempDir()); len(got) != 0 {
		t.Fatalf("empty dir listed %d notes, want none", len(got))
	}
	// A directory this user cannot read is no notes either. Root reads it, so
	// the case is only pinned when the test is not root.
	if os.Geteuid() != 0 {
		dir := t.TempDir()
		writeNote(t, filepath.Join(dir, "secret.md"), "secret\n", time.Hour)
		if err := os.Chmod(dir, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		if got := ListNotes(dir); len(got) != 0 {
			t.Fatalf("unreadable dir listed %d notes, want none", len(got))
		}
	}
}

// TestListNotesTitleRules pins the label: the first non-empty line, trimmed of
// spaces and tabs, cut at 80 runes, and the file name without .md when the file
// is empty or all blank.
func TestListNotesTitleRules(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("é", 100)
	cases := []struct {
		name string
		body string
		want string
	}{
		{"lead.md", "\n\n   \t\n  the first real line  \nsecond\n", "the first real line"},
		{"trim.md", "\t\tpadded title\t\nmore\n", "padded title"},
		{"long.md", long + "\n", string([]rune(long)[:80])},
		{"empty.md", "", "empty"},
		{"blank.md", "   \n\t\n\n", "blank"},
	}
	for _, c := range cases {
		writeNote(t, filepath.Join(dir, c.name), c.body, time.Hour)
	}
	seen := map[string]bool{}
	for _, n := range ListNotes(dir) {
		base := filepath.Base(n.Path)
		for _, c := range cases {
			if c.name != base {
				continue
			}
			seen[base] = true
			if n.Title != c.want {
				t.Fatalf("%s title = %q, want %q", c.name, n.Title, c.want)
			}
		}
	}
	if len(seen) != len(cases) {
		t.Fatalf("listed %d notes, want %d", len(seen), len(cases))
	}
}

// TestFreshNotePathStepsPastATakenName proves the naming rule: the clock
// second, then a count, and no file is created by naming it.
func TestFreshNotePathStepsPastATakenName(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 10, 17, 2, 10, 0, time.UTC)
	one := FreshNotePath(dir, now)
	if want := filepath.Join(dir, "20261210-170210.md"); one != want {
		t.Fatalf("first path = %q, want %q", one, want)
	}
	if _, err := os.Stat(one); !os.IsNotExist(err) {
		t.Fatalf("FreshNotePath created the file: %v", err)
	}
	if err := os.WriteFile(one, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	two := FreshNotePath(dir, now)
	if want := filepath.Join(dir, "20261210-170210-2.md"); two != want {
		t.Fatalf("second path = %q, want %q", two, want)
	}
	// A symlink left at the name is a taken name: the loop steps past it rather
	// than let the editor write through it.
	if err := os.Symlink(filepath.Join(t.TempDir(), "elsewhere.md"), two); err != nil {
		t.Fatal(err)
	}
	three := FreshNotePath(dir, now)
	if want := filepath.Join(dir, "20261210-170210-3.md"); three != want {
		t.Fatalf("third path = %q, want %q", three, want)
	}
}

// TestReadNoteTrimsOneNewlineOnly proves what paste sees: one trailing newline
// goes, a second one stays, and the rest of the file is untouched.
func TestReadNoteTrimsOneNewlineOnly(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		file string
		body string
		want string
	}{
		{"one.md", "hello\n", "hello"},
		{"two.md", "hello\n\n", "hello\n"},
		{"none.md", "hello", "hello"},
		{"lines.md", "one\n  two  \n\n", "one\n  two  \n"},
		{"empty.md", "", ""},
	}
	for _, c := range cases {
		path := filepath.Join(dir, c.file)
		if err := os.WriteFile(path, []byte(c.body), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := ReadNote(path)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Fatalf("%s = %q, want %q", c.file, got, c.want)
		}
	}
	if _, err := ReadNote(filepath.Join(dir, "absent.md")); err == nil {
		t.Fatal("reading a missing note returned no error")
	}
}
