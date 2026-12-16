#!/usr/bin/env bash
# kit-copy.sh mirrors the five kit artefacts into internal/provision/kit.
#
#   scripts/kit-copy.sh     rewrite the embedded copy from skills/
#
# The binary carries the kit with go:embed, and go:embed cannot reach a parent
# directory, so the copy lives in the package that embeds it. A release tarball
# then installs the kit it was built with, not whatever a checkout holds.
#
# The copy is generated, never edited. TestKitMatchesSkills in
# internal/provision/kit_test.go compares it with skills/ byte for byte, so a
# source edit that skips this script fails the test rather than shipping a
# stale lesson.
set -euo pipefail

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
src=$root/skills
dst=$root/internal/provision/kit

# One row per artefact, named the way skills/ names it. A row that names a
# directory is copied whole, so a file added to that skill ships with it.
artefacts=(
	dm-agent/dm-agent.ts
	dungeon
	dm-fleet
	sin-docs
)

for artefact in "${artefacts[@]}"; do
	if [ ! -e "$src/$artefact" ]; then
		printf 'kit-copy: no %s under %s\n' "$artefact" "$src" >&2
		exit 1
	fi
	rm -rf "${dst:?}/$artefact"
	mkdir -p "$(dirname -- "$dst/$artefact")"
	cp -R "$src/$artefact" "$dst/$artefact"
	printf 'kit-copy: %s\n' "$artefact"
done

printf 'kit-copy: mirrored the kit into %s\n' "${dst#"$root"/}"
