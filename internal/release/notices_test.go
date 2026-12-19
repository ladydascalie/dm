package release

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// goModRequires returns the module paths go.mod requires, from every require
// block and every single-line require, and drops the version and the
// "// indirect" comment. It reads the file as text, so the test needs no go
// toolchain, no network and no module cache.
func goModRequires(t *testing.T, src string) []string {
	t.Helper()
	var (
		paths []string
		block bool
	)
	for _, line := range strings.Split(src, "\n") {
		line = strings.TrimSpace(line)
		if comment := strings.Index(line, "//"); comment >= 0 {
			line = strings.TrimSpace(line[:comment])
		}
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "require ("):
			block = true
			continue
		case block && line == ")":
			block = false
			continue
		case strings.HasPrefix(line, "require ") && !strings.Contains(line, "("):
			paths = append(paths, strings.Fields(strings.TrimPrefix(line, "require "))[0])
			continue
		case block:
			fields := strings.Fields(line)
			if len(fields) >= 2 && strings.HasPrefix(fields[1], "v") {
				paths = append(paths, fields[0])
			}
		}
	}
	return paths
}

// TestNoticesNameEveryRequiredModule holds THIRD_PARTY_NOTICES to the modules
// go.mod requires. A require that the notices file does not name is a module dm
// links and does not attribute. A notices entry go.mod does not require is not
// a failure: the notices file names a module before the tree that requires it
// lands.
func TestNoticesNameEveryRequiredModule(t *testing.T) {
	mod, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	notices, err := os.ReadFile("../../THIRD_PARTY_NOTICES")
	if err != nil {
		t.Fatalf("read THIRD_PARTY_NOTICES: %v", err)
	}
	body := string(notices)

	required := goModRequires(t, string(mod))
	if len(required) == 0 {
		t.Fatal("go.mod holds no require line: nothing was checked")
	}
	for _, path := range required {
		// A heading is the module path in column zero. An indented line or a
		// path inside licence prose does not count.
		heading := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(path) + `\s+v\S+$`)
		if !heading.MatchString(body) {
			t.Errorf("THIRD_PARTY_NOTICES has no section for %s, which go.mod requires", path)
		}
	}
}
