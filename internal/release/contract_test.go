package release

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"dm/internal/version"
)

// TestTagShapeAgreesWithIsRelease holds the workflow's tag grammar to
// internal/version.IsRelease. The workflow is the one home of that grammar: a
// tag the tag shape step accepts is stamped into every binary, and dm upgrade
// refuses to move a version that is not a release. So the step must accept
// nothing that IsRelease rejects. The shape is allowed to be stricter, and is:
// it refuses a numeric field with a leading zero, which IsRelease accepts.
//
// The shape is read out of the workflow as text, so a rewrite of that line
// breaks this test rather than leaving the grammar untested.
func TestTagShapeAgreesWithIsRelease(t *testing.T) {
	shape := tagShape(t)
	re, err := regexp.Compile(shape)
	if err != nil {
		t.Fatalf("the workflow's tag shape does not compile: %v: %s", err, shape)
	}

	tests := []struct {
		tag     string
		shape   bool
		release bool
	}{
		{"v0.19.0", true, true},
		{"v0.20.0-rc.1", true, true},
		{"v1.0.0+build.7", true, true},
		// A git-describe tag is still semver identifiers, and dm reads it.
		{"v0.19.0-1-g306f7fa1", true, true},
		// The shape is stricter than IsRelease here: no leading zero.
		{"v01.2.3", false, true},
		// And here: the shape wants the v, IsRelease has already dropped it.
		{"1.2.3", false, true},
		{"v1.2", false, false},
		{"v1.2.3.4", false, false},
		{"v1.2.3-", false, false},
		{"v1.2.3-rc..1", false, false},
		{"v", false, false},
	}
	for _, tc := range tests {
		// IsRelease reads the version without the leading v.
		gotRelease := version.IsRelease(strings.TrimPrefix(tc.tag, "v"))
		if gotRelease != tc.release {
			t.Errorf("IsRelease(%q) = %v, want %v", strings.TrimPrefix(tc.tag, "v"), gotRelease, tc.release)
		}
		gotShape := re.MatchString(tc.tag)
		if gotShape != tc.shape {
			t.Errorf("the workflow's tag shape says %v for %q, want %v", gotShape, tc.tag, tc.shape)
		}
		// The invariant that matters: nothing passes the shape that dm would
		// refuse to call a release.
		if gotShape && !gotRelease {
			t.Errorf("%q passes the workflow's tag shape but IsRelease refuses it: the stamp would not reach a usable binary", tc.tag)
		}
	}
}

// TestMatrixAgrees holds the three homes of the platform list together:
// DIST_PAIRS in the Makefile, the matrix rows in the workflow, and matrix in
// this package. They are compared as sets, and a disagreement names both files
// and the pair.
func TestMatrixAgrees(t *testing.T) {
	sources := []struct {
		name  string
		pairs []string
	}{
		{"Makefile DIST_PAIRS", makefilePairs(t)},
		{".github/workflows/release.yaml matrix", workflowPairs(t)},
		{"internal/release/release.go matrix", matrixPairs()},
	}
	for _, s := range sources {
		if len(s.pairs) == 0 {
			t.Errorf("%s names no platform: the list was not checked", s.name)
		}
	}
	if t.Failed() {
		return
	}
	for _, a := range sources {
		for _, b := range sources {
			if a.name == b.name {
				continue
			}
			if gone := missing(a.pairs, b.pairs); len(gone) > 0 {
				t.Errorf("%s names %s, %s does not", a.name, strings.Join(gone, ", "), b.name)
			}
		}
	}
}

// TestReleasePagesAreInTheNav holds docs/releases/v*.md to the Releases block of
// mkdocs.yml: every page has a row, every row names a page that exists, and the
// rows run newest first. The release script writes both the page and the row,
// so this is what catches a page added without its row.
func TestReleasePagesAreInTheNav(t *testing.T) {
	files := releasePages(t)
	if len(files) == 0 {
		t.Fatal("docs/releases holds no v*.md page: nothing was checked")
	}
	rows := navReleaseRows(t)
	if len(rows) == 0 {
		t.Fatal("mkdocs.yml holds no Releases section: nothing was checked")
	}

	onDisk := map[string]bool{}
	for _, f := range files {
		onDisk[f] = true
	}
	// A page listed twice is a nav that disagrees with the pages, so the count
	// of rows is checked against the count of pages. The row-to-page loop below
	// is indexed, not guarded: a mismatch in the counts fails here rather than
	// disabling the order check.
	inNav := map[string]int{}
	for _, row := range rows {
		inNav[row]++
		if !onDisk[row] {
			t.Errorf("mkdocs.yml names docs/releases/%s in the Releases nav, and the file is not there", row)
		}
	}
	for row, n := range inNav {
		if n > 1 {
			t.Errorf("mkdocs.yml lists docs/releases/%s %d times in the Releases nav: one page, one row", row, n)
		}
	}
	for _, f := range files {
		if inNav[f] == 0 {
			t.Errorf("docs/releases/%s has no row in the Releases nav of mkdocs.yml", f)
		}
	}

	// Newest first: the nav reads the pages in version order, newest at the top.
	want := make([]string, len(files))
	copy(want, files)
	sort.Slice(want, func(i, j int) bool {
		return version.Compare(pageVersion(want[i]), pageVersion(want[j])) > 0
	})
	if len(rows) != len(want) {
		t.Fatalf("mkdocs.yml has %d Releases rows, and docs/releases holds %d pages: the nav and the pages disagree, so the order was not checked", len(rows), len(want))
	}
	for i := range rows {
		if rows[i] != want[i] {
			t.Errorf("mkdocs.yml Releases row %d is %s, want %s: the nav runs newest first", i+1, rows[i], want[i])
			break
		}
	}
}

// tagShape reads the shape line out of the workflow's "tag shape" step.
func tagShape(t *testing.T) string {
	t.Helper()
	const path = ".github/workflows/release.yaml"
	src, err := os.ReadFile(filepath.Join("..", "..", path))
	if err != nil {
		t.Fatal(err)
	}
	body, ok := workflowStep(string(src), "tag shape")
	if !ok {
		t.Fatalf("%s has no \"tag shape\" step: the test looked for `- name: tag shape` and found none", path)
	}
	m := regexp.MustCompile(`(?m)^\s*shape='([^']+)'\s*$`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("%s \"tag shape\" step carries no shape='...' line: the grammar the test reads moved", path)
	}
	return m[1]
}

// workflowStep returns the block of the named step in a workflow file: the
// lines under `- name: <name>` until the next step or job.
func workflowStep(src, name string) (string, bool) {
	lines := strings.Split(src, "\n")
	start := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "- name: "+name {
			start = i
			break
		}
	}
	if start < 0 {
		return "", false
	}
	indent := indentOf(lines[start])
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		if indentOf(lines[i]) <= indent {
			end = i
			break
		}
	}
	return strings.Join(lines[start+1:end], "\n"), true
}

// indentOf counts the leading spaces of a line.
func indentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

// makefilePairs reads DIST_PAIRS out of the Makefile.
func makefilePairs(t *testing.T) []string {
	t.Helper()
	const path = "Makefile"
	src, err := os.ReadFile(filepath.Join("..", "..", path))
	if err != nil {
		t.Fatal(err)
	}
	line := regexp.MustCompile(`(?m)^DIST_PAIRS\s*[?:]?=\s*(.*)$`).FindStringSubmatch(string(src))
	if line == nil {
		t.Fatalf("%s sets no DIST_PAIRS: the platform list the test reads moved", path)
	}
	return strings.Fields(line[1])
}

// workflowPairs reads the matrix rows out of the workflow.
func workflowPairs(t *testing.T) []string {
	t.Helper()
	const path = ".github/workflows/release.yaml"
	src, err := os.ReadFile(filepath.Join("..", "..", path))
	if err != nil {
		t.Fatal(err)
	}
	var pairs []string
	goos := ""
	for _, raw := range strings.Split(string(src), "\n") {
		line := strings.TrimSpace(raw)
		if rest, ok := strings.CutPrefix(line, "- goos:"); ok {
			goos = strings.TrimSpace(rest)
			continue
		}
		if rest, ok := strings.CutPrefix(line, "goarch:"); ok && goos != "" {
			pairs = append(pairs, goos+"/"+strings.TrimSpace(rest))
			goos = ""
		}
	}
	if len(pairs) == 0 {
		t.Fatalf("%s carries no goos/goarch matrix row: the list the test reads moved", path)
	}
	return pairs
}

// matrixPairs lists this package's own matrix.
func matrixPairs() []string {
	pairs := make([]string, 0, len(matrix))
	for _, p := range matrix {
		pairs = append(pairs, p.goos+"/"+p.goarch)
	}
	return pairs
}

// missing lists what a names and b does not.
func missing(a, b []string) []string {
	in := map[string]bool{}
	for _, s := range b {
		in[s] = true
	}
	var gone []string
	for _, s := range a {
		if !in[s] {
			gone = append(gone, s)
		}
	}
	return gone
}

// releasePages lists the file names, without the directory, of every release
// page in docs/releases.
func releasePages(t *testing.T) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("..", "..", "docs", "releases", "v*.md"))
	if err != nil {
		t.Fatal(err)
	}
	files := make([]string, 0, len(paths))
	for _, p := range paths {
		files = append(files, filepath.Base(p))
	}
	return files
}

// navReleaseRows reads the file names the Releases block of mkdocs.yml names,
// in the order the nav lists them.
func navReleaseRows(t *testing.T) []string {
	t.Helper()
	const path = "mkdocs.yml"
	src, err := os.ReadFile(filepath.Join("..", "..", path))
	if err != nil {
		t.Fatal(err)
	}
	var (
		rows    []string
		inBlock bool
	)
	for _, raw := range strings.Split(string(src), "\n") {
		if strings.TrimRight(raw, " ") == "  - Releases:" {
			inBlock = true
			continue
		}
		if !inBlock {
			continue
		}
		// A sibling nav entry ends the block.
		if strings.HasPrefix(raw, "  - ") {
			break
		}
		if rest, ok := strings.CutPrefix(strings.TrimSpace(raw), "- "); ok {
			if _, page, found := strings.Cut(rest, ": "); found {
				rows = append(rows, strings.TrimPrefix(page, "docs/releases/"))
			}
		}
	}
	return rows
}

// pageVersion is the version a release page is named for: v0.19.0.md is 0.19.0.
func pageVersion(file string) string {
	return strings.TrimPrefix(strings.TrimSuffix(file, ".md"), "v")
}
