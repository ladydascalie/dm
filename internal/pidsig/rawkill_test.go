package pidsig

// TestNoRawKillCall is the mechanical gate: no file of the module outside this
// package may call syscall.Kill or unix.Kill. It reads the files as text, the
// way internal/release/notices_test reads go.mod, so it needs no toolchain and
// no build. The next raw kill call is a red build, not a dead session.

import (
	"bufio"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// rawKillCalls are the call shapes the gate forbids. The parenthesis is part of
// the shape, so a mention of the name in prose does not trip it.
var rawKillCalls = []string{"syscall.Kill(", "unix.Kill("}

// rawKill is one offending call the walk found.
type rawKill struct {
	// file is the path relative to the module root, slashed.
	file string
	// line is the 1-based line number.
	line int
	// text is the source line, trimmed.
	text string
	// replacement is the door that replaces the call.
	replacement string
}

// String names the file, the line and the replacement.
func (k rawKill) String() string {
	return k.file + ":" + itoa(k.line) + ": raw kill call, use " + k.replacement + ": " + k.text
}

// itoa formats a line number.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// TestNoRawKillCall walks every Go file of the module and fails on a raw kill
// call outside this package. The failure names the file, the line and the door
// that replaces the call.
func TestNoRawKillCall(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve the module root: %v", err)
	}
	own, err := filepath.Abs(".")
	if err != nil {
		t.Fatalf("resolve the package directory: %v", err)
	}
	files, err := goFiles(root)
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	if len(files) == 0 {
		t.Fatal("the walk found no Go file: the gate would pass by finding nothing")
	}
	var (
		found  []rawKill
		ownN   int
		parsed int
	)
	for _, path := range files {
		if filepath.Dir(path) == own {
			// This package is where the syscall belongs. Count it so a walk
			// that reaches nothing in here cannot pass quietly.
			ownN++
			continue
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			rel = path
		}
		parsed++
		hits, err := scanRawKill(filepath.ToSlash(rel), path)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		found = append(found, hits...)
	}
	if ownN == 0 {
		t.Errorf("the walk found no Go file in this package under %s", own)
	}
	if parsed == 0 {
		t.Errorf("the walk scanned no file outside this package under %s", root)
	}
	if len(found) == 0 {
		return
	}
	lines := make([]string, len(found))
	for i, hit := range found {
		lines[i] = hit.String()
	}
	sort.Strings(lines)
	t.Errorf("%d raw kill call(s) outside internal/pidsig: route each through the door\n%s",
		len(found), strings.Join(lines, "\n"))
}

// goFiles returns every Go file under root, sorted. It skips the directories
// that hold no source of this module: git and the other dot directories, the
// staged and built docs site, the build output, and the test fixtures.
func goFiles(root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path == root {
				return nil
			}
			switch name := entry.Name(); {
			case strings.HasPrefix(name, "."), name == "site", name == "out", name == "testdata", name == "node_modules":
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(entry.Name(), ".go") {
			out = append(out, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

// scanRawKill reads one file as text and returns every raw kill call on it.
func scanRawKill(rel, path string) ([]rawKill, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	// A close failure on a read-only file says nothing about the scan.
	defer func() { _ = file.Close() }()
	scanner := bufio.NewScanner(file)
	// A generated table row can be long, and a scanner limit would skip a file
	// silently.
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var out []rawKill
	line := 0
	for scanner.Scan() {
		line++
		text := scanner.Text()
		// A comment may name the call to explain the rule.
		if isCommentLine(text) {
			continue
		}
		for _, call := range rawKillCalls {
			if !strings.Contains(text, call) {
				continue
			}
			replacement := "pidsig.Signal"
			if strings.Contains(text, "Kill(-") {
				replacement = "pidsig.SignalGroup"
			}
			out = append(out, rawKill{
				file:        rel,
				line:        line,
				text:        strings.TrimSpace(text),
				replacement: replacement,
			})
		}
	}
	return out, scanner.Err()
}

// isCommentLine reports whether text is a comment line, leading whitespace
// allowed. A call after code on the same line is still a call.
func isCommentLine(text string) bool {
	return strings.HasPrefix(strings.TrimSpace(text), "//")
}
