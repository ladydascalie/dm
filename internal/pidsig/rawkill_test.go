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
	files, skipped, err := goFiles(root)
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	if len(files) == 0 {
		t.Fatal("the walk found no Go file: the gate would pass by finding nothing")
	}
	// A skipped directory that holds Go source is a hole in this gate. Name it
	// rather than passing quietly, the same way ownN and parsed below guard
	// the other two ways the walk could see nothing.
	if len(skipped) > 0 {
		lines := make([]string, len(skipped))
		for i, sk := range skipped {
			lines[i] = sk.dir + " holds " + sk.file
		}
		sort.Strings(lines)
		t.Errorf("%d Go file(s) sit under a directory this walk skips: a raw kill call there would go unseen\n%s",
			len(skipped), strings.Join(lines, "\n"))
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

// skipDirs names the directories the walk does not enter. Each one is a known
// non-source directory: git's own store, the tool caches, the staged and built
// docs site, the build output, and the test fixtures. The list is by name and
// not a rule about dots, because a dot directory is not a promise that it
// holds no Go file. Any other directory is walked.
var skipDirs = map[string]bool{
	".git":             true,
	".cache":           true,
	".ruff_cache":      true,
	".site":            true,
	"gremlins-results": true,
	"lint-results":     true,
	"node_modules":     true,
	"out":              true,
	"site":             true,
	"testdata":         true,
}

// skippedGoFile is one Go file the walk did not read, under a skipped
// directory. The walk reports it so a skip can never hide a raw kill call.
type skippedGoFile struct {
	// dir is the skipped directory, relative to the module root.
	dir string
	// file is the Go file inside it.
	file string
}

// goFiles returns every Go file under root, sorted, and every Go file it found
// under a skipped directory. The second list is the guard on the first: a
// skipped directory that holds Go source is a hole in the gate, and the test
// names it instead of passing quietly.
func goFiles(root string) (files []string, skipped []skippedGoFile, err error) {
	var out []string
	var skips []skippedGoFile
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path == root {
				return nil
			}
			if skipDirs[entry.Name()] {
				rel, relErr := filepath.Rel(root, path)
				if relErr != nil {
					rel = path
				}
				// Record any Go file under it before the skip, so a source
				// directory masquerading as a cache is named, not swallowed.
				_ = filepath.WalkDir(path, func(inner string, d fs.DirEntry, err error) error {
					if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".go") {
						return nil
					}
					skips = append(skips, skippedGoFile{
						dir:  filepath.ToSlash(rel),
						file: filepath.ToSlash(inner),
					})
					return nil
				})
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
		return nil, nil, err
	}
	sort.Strings(out)
	return out, skips, nil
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

// TestNoRawKillCallWalksDotDirectories proves the walk does not skip a
// directory for having a leading dot. A dot directory is not a promise that it
// holds no Go file, so the walk enters it and reads any Go file there.
func TestNoRawKillCallWalksDotDirectories(t *testing.T) {
	root := t.TempDir()
	dotDir := filepath.Join(root, ".probe")
	if err := os.MkdirAll(dotDir, 0o755); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(dotDir, "probe.go")
	body := "package probe\n\nfunc f(pid int, sig int) { _ = syscall.Kill(pid, sig) }\n"
	if err := os.WriteFile(probe, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	files, _, err := goFiles(root)
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	if len(files) != 1 || files[0] != probe {
		t.Fatalf("files = %v, want the Go file under a dot directory", files)
	}
	hits, err := scanRawKill(".probe/probe.go", probe)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("hits = %d, want the raw kill call under a dot directory found", len(hits))
	}
}

// TestNoRawKillCallNamesASkippedGoFile proves the skip guard: a directory the
// walk does not enter is checked for Go source first, and a Go file found there
// is named rather than swallowed. A skipped directory holding source is a hole
// in the gate.
func TestNoRawKillCallNamesASkippedGoFile(t *testing.T) {
	root := t.TempDir()
	// "out" is in the skip list: the build output. A Go file under it must be
	// reported, not silently skipped.
	outDir := filepath.Join(root, "out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stray := filepath.Join(outDir, "stray.go")
	if err := os.WriteFile(stray, []byte("package stray\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	files, skipped, err := goFiles(root)
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	if len(files) != 0 {
		t.Fatalf("files = %v, want no file read under a skipped directory", files)
	}
	if len(skipped) != 1 || skipped[0].dir != "out" {
		t.Fatalf("skipped = %+v, want the Go file under a skipped directory named", skipped)
	}
}
