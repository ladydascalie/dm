// Package kit carries the dm teaching kit inside the binary.
//
// The kit is five artefacts from this repo: the dm-agent and dungeon-watch
// extensions and the dm-fleet, dungeon and sin-docs skills. A release tarball has no
// checkout, so the binary carries its own copy and provision installs that
// copy. A tarball and the skill it teaches then come from one build.
//
// The tree mirrors skills/ and is generated. scripts/kit-copy.sh writes it and
// `make kit-copy` runs that script, so a file here is never edited by hand.
// TestKitMatchesSkills compares every file with its source byte for byte: a
// source edit that skips the script fails the build, not the operator.
package kit

import "embed"

// FS holds the kit. A path in it is the path the same file has under skills/,
// so the dungeon skill is "dungeon/SKILL.md" here and
// skills/dungeon/SKILL.md in the checkout.
//
// The all: prefix keeps a file whose name starts with "." or "_" in the
// embed: the copy script copies every file an artefact holds, and a test that
// demands every copied file must also have it here.
//
//go:embed all:dm-agent all:dungeon all:dm-fleet all:sin-docs
var FS embed.FS
