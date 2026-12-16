package provision

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dm/internal/provision/kit"
)

// kitSources are the artefacts the binary carries, named relative to the repo
// root. A directory row is the whole artefact: every file in it must ride
// along. TestKitMatchesSkills reads this list, so a fifth artefact is one row
// here and one row in scripts/kit-copy.sh.
var kitSources = []string{
	"skills/dm-agent/dm-agent.ts",
	"skills/dungeon",
	"skills/dm-fleet",
	"skills/sin-docs",
}

// kitRepo is the repo root as this package sees it: the test runs in
// internal/provision.
const kitRepo = "../.."

// TestKitMatchesSkills holds the embedded kit to the checkout. go:embed copies
// at build time, so without this test an edited skill would ship yesterday's
// prose in the binary and the operator would never see the difference.
func TestKitMatchesSkills(t *testing.T) {
	repo, err := filepath.Abs(kitRepo)
	if err != nil {
		t.Fatalf("kit: repo root: %v", err)
	}
	sources := kitSourceFiles(t, repo)

	embedded := make(map[string]bool)
	err = fs.WalkDir(kit.FS, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		embedded[name] = true
		source, ok := sources[name]
		if !ok {
			t.Errorf("kit: %s is embedded but skills/ has no such artefact file; edit scripts/kit-copy.sh", name)
			return nil
		}
		want, err := os.ReadFile(source)
		if err != nil {
			return err
		}
		got, err := fs.ReadFile(kit.FS, name)
		if err != nil {
			return err
		}
		if !bytes.Equal(got, want) {
			t.Errorf("kit: %s differs from %s; run scripts/kit-copy.sh", name, source)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("kit: walk the embed: %v", err)
	}
	for name := range sources {
		if !embedded[name] {
			t.Errorf("kit: %s is in skills/ but not embedded; run scripts/kit-copy.sh", name)
		}
	}
}

// kitSourceFiles maps every file an artefact covers, named relative to
// skills/, to the checkout path it must match.
func kitSourceFiles(t *testing.T, repo string) map[string]string {
	t.Helper()
	skills := filepath.Join(repo, "skills")
	files := make(map[string]string)
	for _, artefact := range kitSources {
		path := filepath.Join(repo, filepath.FromSlash(artefact))
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatalf("kit: source %s: %v", artefact, err)
		}
		if !fi.IsDir() {
			files[strings.TrimPrefix(artefact, "skills/")] = path
			continue
		}
		err = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, err := filepath.Rel(skills, p)
			if err != nil {
				return err
			}
			files[filepath.ToSlash(rel)] = p
			return nil
		})
		if err != nil {
			t.Fatalf("kit: walk source %s: %v", artefact, err)
		}
	}
	return files
}
