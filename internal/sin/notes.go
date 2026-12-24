package sin

// Notes are the operator's own files: one note per markdown file under
// <state>/notes/<workspace key>/. A note is not state, so nothing here writes a
// record, a log or a root file, and the pruner never walks this tree.
//
// The four functions are the whole store. The frame lists a workspace's notes,
// names a fresh one for the editor, reads the one the operator picked, and
// writes nothing else.

import (
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// noteTitleRunes is how much of a note's first line is a title. A title is a
// label on one row of the column, so a line longer than this is cut rather than
// painted off the edge.
const noteTitleRunes = 80

// noteTitleBytes is how much of a file ListNotes reads to find its title. The
// first line is enough, so a long note is not loaded whole just to be listed.
const noteTitleBytes = 64 * 1024

// Note is one note file as the column paints it: where it is, what to call it,
// and how old and how big it is. Mod is the sort key.
type Note struct {
	Path  string
	Title string
	Mod   time.Time
	Size  int64
}

// NotesRoot is where one workspace keeps its notes: a directory under the
// state root, named by the same key rule as the sessions tree. It sits beside
// sessions/ and not inside it, because the pruner walks sessions/ and scratch/
// only, so a note nobody opened for a month is not state to delete.
//
// The directory is created if absent. No root file is written: a session root
// holds a path claim because a key that collides would share a conversation,
// but a note is found by workspace and nothing else, so there is nothing to
// claim.
func NotesRoot(state, workspace string) (string, error) {
	abs, err := filepath.Abs(workspace)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(state, "notes", sessionKey(abs))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// ListNotes reads the *.md files in dir, newest Mod first and ties by name.
//
// It never fails. A missing directory is no notes, an unreadable one is no
// notes, an entry that is a directory or a symlink is skipped without being
// read, and a file it cannot stat is skipped too: the column paints what the
// disk answers, and a listing that stopped on one bad entry would paint nothing
// at all.
func ListNotes(dir string) []Note {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []Note
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".md") {
			continue
		}
		// A directory called x.md is not a note, and a symlink is never
		// followed: a link in the notes tree names a file somewhere else, and
		// reading it would show and paste a file that is not a note.
		if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		path := filepath.Join(dir, name)
		out = append(out, Note{
			Path:  path,
			Title: noteTitle(path, name),
			Mod:   info.ModTime(),
			Size:  info.Size(),
		})
	}
	// Ties break on the file name, which is unique in one directory, so two
	// notes written in the same second always list in the same order.
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Mod.Equal(out[j].Mod) {
			return out[i].Mod.After(out[j].Mod)
		}
		return filepath.Base(out[i].Path) < filepath.Base(out[j].Path)
	})
	return out
}

// noteTitle is a note's label: its first non-empty line, trimmed and cut at
// noteTitleRunes runes. A file that is empty, all blank, or unreadable falls
// back to its file name without .md, so a note is never listed with no label.
func noteTitle(path, name string) string {
	f, err := os.Open(path)
	if err != nil {
		return strings.TrimSuffix(name, ".md")
	}
	defer f.Close()
	head, _ := io.ReadAll(io.LimitReader(f, noteTitleBytes))
	for _, line := range strings.Split(string(head), "\n") {
		// \r is trimmed with the spaces so a CRLF note's title does not paint a
		// carriage return.
		line = strings.Trim(line, " \t\r")
		if line == "" {
			continue
		}
		if r := []rune(line); len(r) > noteTitleRunes {
			return string(r[:noteTitleRunes])
		}
		return line
	}
	return strings.TrimSuffix(name, ".md")
}

// FreshNotePath names a note in dir that no file holds: the clock second as
// 20060102-150405.md, then -2, -3 and so on past a name already taken. The
// clock is a parameter so a test pins the name without waiting a second.
//
// It creates nothing. The editor creates the file, and a note the operator
// abandons unwritten leaves no empty file behind. Lstat decides whether a name
// is free, so a symlink left at the name counts as taken and the loop steps
// past it rather than let the editor write through it.
func FreshNotePath(dir string, now time.Time) string {
	base := now.Format("20060102-150405")
	name := base + ".md"
	for n := 2; ; n++ {
		path := filepath.Join(dir, name)
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			return path
		}
		name = base + "-" + strconv.Itoa(n) + ".md"
	}
}

// ReadNote is one note's text as the prompt line takes it: the file's bytes with
// one trailing newline trimmed and nothing else. An editor ends a file with a
// newline that the operator did not type, and exactly one goes; a second
// newline was typed and stays.
func ReadNote(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(string(b), "\n"), nil
}
