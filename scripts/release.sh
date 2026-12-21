#!/usr/bin/env bash
# release.sh prepares one dm release and checks mechanically that everything is
# right. It never tags, never pushes and never touches GitHub: it prints the
# three commands the operator runs.
#
#   make release VERSION=0.20.0
#   VERSION=0.20.0 scripts/release.sh
#
# VERSION is the next tag, with or without the leading v. Every step prints one
# line when it passes and the first refusal stops the run with the reason.
#
# RELEASE_STEPS holds the steps to run, space separated, and defaults to all of
# them: shape order tree page gate contracts artifacts install print. A caller
# that already ran the repo gate passes RELEASE_STEPS without "gate".
#
# GATE_PARALLEL caps the repo gate: go test -p and -parallel both take it, and
# it defaults to 2. Each blackbox harness builds dm once, so an uncapped ./...
# on a big machine pegs every core for minutes.
set -euo pipefail

say() { printf 'release: %s\n' "$*"; }
die() {
	printf 'release: %s\n' "$*" >&2
	exit 1
}

# want_step reports whether a named step is in RELEASE_STEPS. An empty list is
# every step.
want_step() {
	if [ -z "${RELEASE_STEPS:-}" ]; then
		return 0
	fi
	case " ${RELEASE_STEPS} " in
	*" $1 "*) return 0 ;;
	esac
	return 1
}

# The steps read the tree and the workflow by relative path, so run from the
# top of the checkout.
cd "$(git rev-parse --show-toplevel 2>/dev/null || die 'not inside a git checkout')"

usg() {
	printf 'usage: make release VERSION=<next>\n' >&2
	printf '       VERSION is the next tag, with or without the leading v: 0.20.0 or v0.20.0\n' >&2
}

version="${VERSION:-}"
if [ -z "$version" ]; then
	usg
	prev=$(git describe --tags --abbrev=0 2>/dev/null || true)
	printf 'release: VERSION is empty. The newest tag is %s and these commits came after it:\n' "${prev:-none}" >&2
	if [ -n "$prev" ]; then
		git log --oneline "$prev..HEAD" 2>/dev/null | head -20 >&2 || true
	else
		git log --oneline -20 >&2 || true
	fi
	exit 1
fi

# The tag shape is the workflow's: it is the one home of the grammar, and
# internal/release's TestTagShapeAgreesWithIsRelease holds it to
# internal/version.IsRelease.
shape_step() {
	if ! want_step shape; then
		return 0
	fi
	shape=$(awk '/- name: tag shape/{f=1} f && /shape=/{print; exit}' .github/workflows/release.yaml 2>/dev/null || true)
	if [ -z "$shape" ]; then
		die "shape: .github/workflows/release.yaml has no tag shape step carrying a shape='...' line"
	fi
	shape=$(printf '%s' "$shape" | sed -e "s/^[[:space:]]*shape='//" -e "s/'[[:space:]]*\$//")
	if [[ ! "$tag" =~ $shape ]]; then
		die "shape: $tag is not v<major>.<minor>.<patch>, semver identifiers only, no leading zero"
	fi
	if git rev-parse -q --verify "refs/tags/$tag" >/dev/null 2>&1; then
		die "shape: the tag $tag already exists locally: git tag -d $tag removes it if it is wrong"
	fi
	if [ -n "$(git ls-remote --tags origin "refs/tags/$tag" 2>/dev/null)" ]; then
		die "shape: the tag $tag already exists on origin: a version users installed is never re-cut, pick the next one"
	fi
	say "shape: $tag matches the workflow's tag shape and exists neither locally nor on origin"
}

# The version order comes from the module's own comparator, never from a second
# semver in bash. A build of dm is what asks it.
order_step() {
	if ! want_step order; then
		return 0
	fi
	newest=$(newest_tag)
	if [ -z "$newest" ]; then
		say "order: $version is the first tag, no earlier tag to compare against"
		return 0
	fi
	prev="${newest#v}"
	cmp_out=$(compare_versions "$version" "$prev") || die "order: dm __version-compare $version $prev failed: $cmp_out"
	if [ "$cmp_out" != "1" ]; then
		die "order: $version is not above the newest tag $newest (dm __version-compare $version $prev printed $cmp_out)"
	fi
	say "order: $version is above the newest tag $newest"
}

# cmp_build builds dm once, into the temp directory, for the comparator. It is
# the module's own code, so the order it reports is the order dm itself uses.
cmp_build() {
	if [ "$cmp_built" = "1" ]; then
		return 0
	fi
	if ! go build -o "$tmp/dm" . 2>"$tmp/build.err"; then
		die "compare: could not build dm for the version comparator: $(tail -3 "$tmp/build.err" | tr '\n' ' ')"
	fi
	cmp_built=1
}

# compare_versions asks dm for the order of two versions. dm prints -1, 0 or 1
# and exits 0; a build of dm runs here, so -1 is a result and not an error.
compare_versions() {
	cmp_build
	"$tmp/dm" __version-compare "$1" "$2"
}

# newest_tag is the highest tag by the module's comparator.
newest_tag() {
	local best="" t v
	for t in $(git tag -l 'v*'); do
		if [ -z "$best" ]; then
			best=$t
			continue
		fi
		v="${t#v}"
		if [ "$(compare_versions "$v" "${best#v}")" = "1" ]; then
			best=$t
		fi
	done
	printf '%s' "$best"
}

tree_step() {
	if ! want_step tree; then
		return 0
	fi
	if [ -n "$(git status --porcelain)" ]; then
		die "tree: the checkout is dirty: git status --porcelain prints lines, and a tag would describe code nobody merged"
	fi
	branch=$(git branch --show-current)
	if [ "$branch" != "main" ]; then
		die "tree: the checkout is on '${branch:-a detached HEAD}', not main: git switch main, because a release ships main"
	fi
	git fetch origin main --quiet || die "tree: git fetch origin main failed: check the remote"
	local here there
	here=$(git rev-parse main)
	there=$(git rev-parse origin/main 2>/dev/null) || die "tree: origin/main does not resolve: git fetch origin main"
	if [ "$here" != "$there" ]; then
		die "tree: main is not level with origin/main: git log --oneline origin/main..main shows the work, and the operator pushes main before the tag"
	fi
	say "tree: clean, on main, level with origin/main"
}

page_step() {
	if ! want_step page; then
		return 0
	fi
	page="docs/releases/$tag.md"
	if [ ! -f "$page" ]; then
		printf 'release: page: %s is missing. This file is the body the operator reads on the release page, and the workflow publishes it verbatim. Write it, then run this again. The generated body the workflow would use without it:\n' "$page" >&2
		# The tag does not exist yet, so the notes run over HEAD and the header
		# names the tag the operator is about to cut.
		bash scripts/release-notes.sh "$(newest_tag)" HEAD 2>/dev/null | sed "1s/^## New in HEAD\$/## New in $tag/" >&2 || true
		exit 1
	fi
	say "page: $page exists"
}

# The repo gate runs capped. Each blackbox harness builds dm once, so an
# uncapped ./... on a big machine starts dozens of go builds at once and pegs
# every core. -p and -parallel hold it to two packages and two tests per
# package; the gate asks whether the tree is green, not how fast it is.
gate_step() {
	if ! want_step gate; then
		return 0
	fi
	if ! go test -p "$gate_parallel" -parallel "$gate_parallel" ./... >"$tmp/gate.log" 2>&1; then
		report_failures "$tmp/gate.log" "release: gate:"
		die "gate: go test -p $gate_parallel -parallel $gate_parallel ./... failed: the packages above are not green"
	fi
	say "gate: go test -p $gate_parallel -parallel $gate_parallel ./... passed"
}

# report_failures names every package a go test log says failed, with the first
# lines that explain it. A tail of the log hides the failure under the cached
# ok lines, so the FAIL rows are pulled out by name.
report_failures() {
	local log=$1 prefix=$2 pkg
	for pkg in $(awk '$1 == "FAIL" && NF >= 2 {print $2}' "$log" | sort -u); do
		printf '%s %s failed\n' "$prefix" "$pkg" >&2
	done
	# One block per failing test, cut at the package summary, so the first
	# failing assertion is the line the operator reads.
	awk '/^--- FAIL/ {keep = 1; n = 0} keep && /^(ok|FAIL|\?)[[:space:]]/ {keep = 0} keep {n++; if (n <= 6) print "    " $0}' "$log" >&2
	return 0
}

contracts_step() {
	if ! want_step contracts; then
		return 0
	fi
	if ! go test ./internal/release/ ./internal/version/ >"$tmp/contracts.log" 2>&1; then
		report_failures "$tmp/contracts.log" "release: contracts:"
		die "contracts: go test ./internal/release/ ./internal/version/ failed: the packages above are not green"
	fi
	say "contracts: the release and version tests passed"
}

artifacts_step() {
	if ! want_step artifacts; then
		return 0
	fi
	if ! make dist VERSION="$version" >"$tmp/dist.log" 2>&1; then
		tail -20 "$tmp/dist.log" >&2
		die "artifacts: make dist VERSION=$version failed"
	fi
	checksums=$(cd out && sha256sum -c checksums.txt 2>&1) || die "artifacts: sha256sum -c checksums.txt failed: $checksums"
	ok=$(printf '%s\n' "$checksums" | grep -c ': OK$' || true)
	if [ "$ok" -ne 4 ]; then
		die "artifacts: checksums.txt verified $ok of 4 files"
	fi
	mkdir -p "$tmp/artifact"
	if ! tar -xzf out/dm_linux_amd64.tar.gz -C "$tmp/artifact"; then
		die "artifacts: could not extract out/dm_linux_amd64.tar.gz"
	fi
	stamp=$("$tmp/artifact/dm" version 2>&1) || die "artifacts: the tarball's dm version failed: $stamp"
	case "$stamp" in
	*" $version"*) ;;
	*) die "artifacts: the tarball's dm version printed '${stamp}', which does not name ${version}: the stamp did not reach the binary" ;;
	esac
	count=$(ls -1 out/dm_*.tar.gz | wc -l | tr -d ' ')
	if [ "$count" -ne 4 ]; then
		die "artifacts: out/ holds ${count} tarballs, want 4"
	fi
	say "artifacts: four tarballs, four checksum lines OK, and the linux tarball's dm version prints '${stamp}'"
}

install_step() {
	if ! want_step install; then
		return 0
	fi
	local checksums_sha256 staged
	checksums_sha256=$(sha256sum out/checksums.txt | cut -d' ' -f1)
	staged="$tmp/install.sh"
	if ! sed -e "s/^release_tag=.*/release_tag=${tag}/" \
		-e "s/^checksums_sha256=.*/checksums_sha256=${checksums_sha256}/" \
		scripts/install.sh >"$staged"; then
		die "install: the stamp sed over scripts/install.sh failed"
	fi
	if ! grep -qx "release_tag=${tag}" "$staged"; then
		die "install: the stamped install.sh does not carry release_tag=${tag}"
	fi
	if ! grep -qx "checksums_sha256=${checksums_sha256}" "$staged"; then
		die "install: the stamped install.sh does not carry checksums_sha256=${checksums_sha256}"
	fi
	if ! sh -n "$staged" 2>"$tmp/install.err"; then
		die "install: sh -n refused the stamped install.sh: $(cat "$tmp/install.err")"
	fi
	say "install: scripts/install.sh stamps to release_tag=${tag} and checksums_sha256=${checksums_sha256} and passes sh -n"
}

print_step() {
	if ! want_step print; then
		return 0
	fi
	if [ ! -f "docs/releases/$tag.md" ]; then
		die "print: docs/releases/$tag.md is missing, so there is no body to show"
	fi
	printf '\n----- %s -----\n' "docs/releases/$tag.md"
	cat "docs/releases/$tag.md"
	printf '\n%s\n' "release: the tag and the push are yours. Run these three, in this order, then watch the run:"
	printf '    git push origin main\n'
	printf '    git tag -a %s -m "dm %s"\n' "$tag" "$version"
	printf '    git push origin %s\n' "$tag"
	printf '    gh run watch\n'
}

version="${version#v}"
tag="v$version"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cmp_built=0
gate_parallel="${GATE_PARALLEL:-2}"

shape_step
order_step
tree_step
page_step
gate_step
contracts_step
artifacts_step
install_step
print_step
