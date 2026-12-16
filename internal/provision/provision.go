// Package provision installs dm's teaching kit into an agent harness.
//
// The kit is five artefacts from this repo: the dm-agent and dungeon-watch
// extensions and the dm-fleet, dungeon and sin-docs skills. The binary carries them with
// an embed directive (package kit), so `dm provision` installs the teaching the
// binary was built with and a release tarball needs no checkout. The dm
// checkout itself may still link its working copy, so an edit there is live at
// once.
//
// Plan names the targets for one harness, Apply, Remove and Check carry the
// plan out, and Installed answers what a harness holds for dm doctor. Copy
// installs leave a stamp in each harness: the binary that wrote the files and
// the digest of each, so a second run, an upgrade and dm doctor all read the
// same record instead of guessing.
//
// The package knows harnesses only through adapters: adapter_pi.go and
// adapter_claude.go each return a Harness, and nothing in the plan or the
// write rules asks which one it is.
package provision

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"dm/internal/provision/kit"
)

// The artefacts this repo installs, relative to the repo root. The paths are
// the repo side: a harness never names them, it names a Kind and a mount name.
const (
	extensionSource    = "skills/dm-agent/dm-agent.ts"
	dungeonWatchSource = "skills/dungeon/dungeon-watch.ts"
	skillSource        = "skills/dm-fleet"
	dungeonSource      = "skills/dungeon"
)

// Kind names one artefact the kit installs.
type Kind string

const (
	// KindExtension is a program the harness loads as an extension or a
	// plugin. It is the only harness-specific artefact: its body calls the
	// harness's own tool API.
	KindExtension Kind = "extension"
	// KindSkill is a directory holding SKILL.md, in the Agent Skills layout
	// every harness on the list reads.
	KindSkill Kind = "skill"
)

// artefact is one row of the kit: the kind a mount asks for and the name it
// takes in the harness. Two skills differ only by name, so the name is part of
// the key.
type artefact struct {
	kind Kind
	name string
}

// repoSources is the repo side of every artefact: the path a mount of this
// kind and name installs. A new artefact is one row here, one row in
// scripts/kit-copy.sh and one Mount in each harness that carries it.
var repoSources = map[artefact]string{
	{kind: KindExtension, name: "dm-agent.ts"}:      extensionSource,
	{kind: KindExtension, name: "dungeon-watch.ts"}: dungeonWatchSource,
	{kind: KindSkill, name: "dm-fleet"}:             skillSource,
	{kind: KindSkill, name: "dungeon"}:              dungeonSource,
}

// Mount is one artefact placed in a harness: where it lands, and the name it
// takes there. A harness with no extension concept lists no extension mount,
// so one mount is a complete install. Two mounts of one kind at two names are
// two artefacts of that kind.
type Mount struct {
	Kind Kind
	Dir  string
	Name string
}

// Harness is one agent harness: its root and the artefacts it can carry. A
// second harness is one adapter function returning this value; nothing in the
// plan, the write rules or the verbs asks which harness it is.
//
// Dir must exist. Apply creates a mount's directory when it is absent, so a
// harness that has never had an extension gets one.
type Harness struct {
	Name   string
	Dir    string
	Mounts []Mount
}

// Harnesses returns every adapter this build knows, in a stable order. The
// verb installs into the ones whose root exists; dm doctor reports all of
// them, because a harness that is absent is an answer too.
func Harnesses(home string) []Harness {
	return []Harness{Pi(home), Claude(home)}
}

// ErrNoHarness reports that the harness directory is absent. An install there
// would invent a layout the harness never had, so the plan refuses instead.
var ErrNoHarness = errors.New("provision: harness directory is absent")

// ErrForeignTarget reports a target holding something provision did not
// write, or that the operator has edited since. Apply refuses the whole plan
// before it writes anything; Remove leaves the entry in place.
var ErrForeignTarget = errors.New("provision: target was not written by dm")

// Mode is how provision places an artefact in a harness.
type Mode string

const (
	// ModeCopy writes the bytes the binary carries and stamps the harness.
	// It is the default: a release tarball has no checkout to link.
	ModeCopy Mode = "copy"
	// ModeLink points at a dm checkout, so an edit in the repo is live in the
	// harness at once. Only the checkout itself can use it.
	ModeLink Mode = "link"
)

// File is one file an artefact installs: where it lands, relative to the
// harness directory with forward slashes, and the sha256 of its bytes. It is
// also one row of a stamp, so a stamp and a plan cannot disagree about which
// path holds which digest.
type File struct {
	Path string `json:"path"`
	Sum  string `json:"sum"`
	// from is the path in the embedded kit the bytes come from.
	from string
}

// Target is one artefact placed in a harness: the path it occupies, the repo
// path it teaches, and every file it holds.
type Target struct {
	Name string
	Kind Kind
	// Link is the path the artefact occupies: the file for an extension, the
	// directory for a skill.
	Link string
	// Source is the repo path the artefact teaches, for --print. In link mode
	// it is also what the link names.
	Source string
	// Files is what a copy install writes, relative to the harness directory.
	Files []File
}

// Plan is the install for one harness.
type Plan struct {
	Harness  Harness
	RepoRoot string
	Mode     Mode
	Targets  []Target
}

// New returns the install plan for one harness. In ModeCopy every target
// carries the bytes this binary was built with. In ModeLink the targets name
// the checkout, which must hold every artefact.
//
// It refuses a harness root that is absent, a harness with no mount, a mode it
// does not know, a mount of an unknown artefact, a mount with no directory or
// name, two mounts that would land on the same path, and an artefact the
// embedded kit does not hold.
func New(repoRoot string, h Harness, mode Mode) (Plan, error) {
	if mode != ModeCopy && mode != ModeLink {
		return Plan{}, fmt.Errorf("provision: unknown mode %q", mode)
	}
	root := repoRoot
	if mode == ModeLink {
		abs, err := filepath.Abs(repoRoot)
		if err != nil {
			return Plan{}, fmt.Errorf("provision: repo root %s: %w", repoRoot, err)
		}
		root = abs
	}
	if len(h.Mounts) == 0 {
		return Plan{}, fmt.Errorf("provision: %s mounts no artefact", h.Name)
	}
	fi, err := os.Stat(h.Dir)
	if err != nil {
		return Plan{}, fmt.Errorf("%w: %s (%s): %w", ErrNoHarness, h.Dir, h.Name, err)
	}
	if !fi.IsDir() {
		return Plan{}, fmt.Errorf("%w: %s is not a directory (%s)", ErrNoHarness, h.Dir, h.Name)
	}
	targets := make([]Target, 0, len(h.Mounts))
	seen := make(map[string]bool, len(h.Mounts))
	for _, m := range h.Mounts {
		if m.Dir == "" || m.Name == "" {
			return Plan{}, fmt.Errorf("provision: %s mounts %q with no directory or name", h.Name, m.Kind)
		}
		source, known := repoSources[artefact{kind: m.Kind, name: m.Name}]
		if !known {
			return Plan{}, fmt.Errorf("provision: %s mounts unknown artefact %q named %q", h.Name, m.Kind, m.Name)
		}
		link := filepath.Join(m.Dir, m.Name)
		if seen[link] {
			return Plan{}, fmt.Errorf("provision: %s mounts two artefacts at %s", h.Name, link)
		}
		seen[link] = true
		files, err := artefactFiles(h.Dir, m, source)
		if err != nil {
			return Plan{}, err
		}
		target := Target{
			Name:   m.Name,
			Kind:   m.Kind,
			Link:   link,
			Source: filepath.Join(root, source),
			Files:  files,
		}
		if mode == ModeLink {
			if _, err := os.Stat(target.Source); err != nil {
				return Plan{}, fmt.Errorf("provision: %s: %s: %w", h.Name, source, err)
			}
		}
		targets = append(targets, target)
	}
	return Plan{Harness: h, RepoRoot: root, Mode: mode, Targets: targets}, nil
}

// artefactFiles lists what one mount writes: where each file lands, relative
// to the harness directory, and the digest of the bytes the binary carries.
func artefactFiles(harnessDir string, m Mount, source string) ([]File, error) {
	base := strings.TrimPrefix(source, "skills/")
	info, err := fs.Stat(kit.FS, base)
	if err != nil {
		return nil, fmt.Errorf("provision: embedded kit: %w", err)
	}
	if !info.IsDir() {
		f, err := land(harnessDir, m, base, "")
		if err != nil {
			return nil, err
		}
		return []File{f}, nil
	}
	var files []File
	err = fs.WalkDir(kit.FS, base, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(name, base), "/")
		f, err := land(harnessDir, m, name, rel)
		if err != nil {
			return err
		}
		files = append(files, f)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("provision: embedded kit %s: %w", base, err)
	}
	return files, nil
}

// land returns the File for one embedded artefact entry. The digest is taken
// from the bytes the binary carries, so a plan and the stamp it writes cannot
// disagree about what was installed.
func land(harnessDir string, m Mount, from, rel string) (File, error) {
	b, err := fs.ReadFile(kit.FS, from)
	if err != nil {
		return File{}, fmt.Errorf("provision: embedded kit: %w", err)
	}
	dest := filepath.Join(m.Dir, m.Name, filepath.FromSlash(rel))
	path, err := filepath.Rel(harnessDir, dest)
	if err != nil {
		return File{}, fmt.Errorf("provision: %s: %w", dest, err)
	}
	return File{Path: filepath.ToSlash(path), Sum: digest(b), from: from}, nil
}
