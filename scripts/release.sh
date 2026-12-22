#!/usr/bin/env bash
# release.sh prepares one dm release and checks mechanically that everything is
# right. It never tags and never pushes. It reads the remote with git ls-remote
# and git fetch and writes nothing there. It prints the commands the operator
# runs.
#
#   make release VERSION=0.20.0
#   VERSION=0.20.0 scripts/release.sh
#
# VERSION is the next tag, with or without the leading v. Every step prints one
# line when it passes and the first refusal stops the run with the reason.
#
# RELEASE_STEPS holds the steps to run, space separated, and defaults to all of
# them: shape order tree page gate contracts artifacts install print. A caller
# that already ran the repo gate passes RELEASE_STEPS without "gate". A name
# that is not a step is refused before any step runs.
#
# GATE_PARALLEL caps the repo gate: go test -p and -parallel both take it, and
# it defaults to 2. That cap does not bound the go build processes a test
# spawns, so the gate runs under scripts/test-scope.sh when that script is
# executable: a cgroup with a narrow cpuset. CPUQuota is a no-op on this kernel
# (sched_ext), so AllowedCPUs is the knob that binds. A tree without the wrapper
# says so and runs the capped go test alone.
#
# The gate also takes the machine-wide suite lock through scripts/test-lock.sh
# when that script is executable, so a release gate and a make test cannot run
# beside each other: the lock is per machine, the cgroup is per run. TEST_LOCK_WAIT
# and the holder line are the same ones make test uses (docs/guide/dev.md). A
# tree without the lock script says so and runs the bounded gate alone.
set -euo pipefail

say() { printf 'release: %s\n' "$*"; }
die() {
	printf 'release: %s\n' "$*" >&2
	exit 1
}

# all_steps is every step name, in the order the script runs them.
all_steps="shape order tree page gate contracts artifacts install print"

# normalize_steps turns RELEASE_STEPS into one space-separated line. Any run of
# whitespace counts as a separator, and an unset or empty RELEASE_STEPS is every
# step. A value that is set but holds no name at all is refused: a blank list
# must not read as "run nothing" and pass.
# It sets selected in this shell rather than printing, so the refusal below ends
# the run instead of leaving a subshell.
normalize_steps() {
	if [ -z "${RELEASE_STEPS:-}" ]; then
		selected=$all_steps
		return 0
	fi
	selected=$(printf '%s' "$RELEASE_STEPS" | tr -s '[:space:]' ' ' | sed -e 's/^ //' -e 's/ $//')
	if [ -z "$selected" ]; then
		die "steps: RELEASE_STEPS is set and names no step. Leave it empty for every step, or name a subset of: $all_steps"
	fi
}

# want_step reports whether a named step is selected. The selection is the
# normalised list, so a newline or a double space reads the same as one space.
want_step() {
	case " $selected " in
	*" $1 "*) return 0 ;;
	esac
	return 1
}

check_steps() {
	local step
	for step in $selected; do
		case " $all_steps " in
		*" $step "*) ;;
		*) die "steps: RELEASE_STEPS names '$step', which is not a step. The steps are: $all_steps" ;;
		esac
	done
}

# The steps read the tree and the workflow by relative path, so run from the
# top of the checkout. The exit of git and of cd are both checked here, in this
# shell: a die inside $( ) would only leave the subshell.
top=$(git rev-parse --show-toplevel 2>/dev/null) || die 'toplevel: not inside a git checkout'
cd "$top" || die "toplevel: could not enter $top"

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
	# The remote read is checked on its own: an empty answer means the tag is
	# free, and a failed command means nothing at all. A network failure must
	# never read as a free tag.
	local remote err
	if ! remote=$(git ls-remote --tags origin "refs/tags/$tag" 2>"$tmp/ls-remote.err"); then
		err=$(tr '\n' ' ' <"$tmp/ls-remote.err")
		die "shape: git ls-remote --tags origin refs/tags/$tag failed: ${err:-no output}. Nothing was read from the remote, so the tag was not checked"
	fi
	if [ -n "$remote" ]; then
		die "shape: the tag $tag already exists on origin: a version users installed is never re-cut, pick the next one"
	fi
	say "shape: $tag matches the workflow's tag shape and exists neither locally nor on origin"
}

# The version order comes from the module's own comparator, never from a second
# semver in bash. A build of dm is what asks it: one build, in this shell, into
# the temp directory, so the order it reports is the order dm itself uses.
cmp_build() {
	[ "$cmp_built" = "1" ] && return 0
	local err
	if ! go build -o "$tmp/dm" . 2>"$tmp/build.err"; then
		err=$(tail -3 "$tmp/build.err" | tr '\n' ' ')
		die "compare: could not build dm for the version comparator: ${err:-no output}"
	fi
	cmp_built=1
}

# compare_versions asks dm for the order of two versions and sets cmp_out to
# -1, 0 or 1. It runs in this shell, not in $( ), so a build that fails ends the
# run rather than leaving an empty answer that reads as "not above".
compare_versions() {
	cmp_out=$("$tmp/dm" __version-compare "$1" "$2") || die "compare: dm __version-compare $1 $2 failed: ${cmp_out:-no output}"
	case "$cmp_out" in
	-1 | 0 | 1) ;;
	*) die "compare: dm __version-compare $1 $2 printed '${cmp_out}', which is not -1, 0 or 1" ;;
	esac
}

# fetch_tags reads the tags origin holds. A tag that lives only on origin is
# still a tag the release must sit above, so every ranking of tags starts here.
# A failed fetch is refused: ranking the local tags alone would pass a version
# below one the remote already has.
fetch_tags() {
	local err
	# A repository with no origin makes `git fetch` a silent success, so the
	# remote is proven present first. Without it the tag order would be read
	# from the local tags alone and an origin-only tag would be missed.
	if ! err=$(git remote get-url origin 2>&1); then
		die "tags: no origin remote is configured, so the tags origin holds cannot be read: ${err:-no output}"
	fi
	if ! err=$(git ls-remote --tags origin >/dev/null 2>&1); then
		err=$(git ls-remote --tags origin 2>&1 >/dev/null || true)
		die "tags: git ls-remote --tags origin failed: ${err:-no output}. The tag order would be read from the local tags alone"
	fi
	if ! err=$(git fetch --tags --force --quiet 2>&1); then
		die "tags: git fetch --tags --force failed: ${err:-no output}. The tag order would be read from the local tags alone"
	fi
}

# newest_tag sets newest to the highest tag by the module's comparator, over the
# tags origin holds as well as the local ones.
newest_tag() {
	local t v
	fetch_tags
	newest=""
	for t in $(git tag -l 'v*'); do
		if [ -z "$newest" ]; then
			newest=$t
			continue
		fi
		v="${t#v}"
		compare_versions "$v" "${newest#v}"
		if [ "$cmp_out" = "1" ]; then
			newest=$t
		fi
	done
}

# order_step ranks the tags and refuses a version that is not above the newest.
order_step() {
	if ! want_step order; then
		return 0
	fi
	cmp_build
	newest_tag
	if [ -z "$newest" ]; then
		say "order: $version is the first tag, no earlier tag to compare against"
		return 0
	fi
	prev="${newest#v}"
	compare_versions "$version" "$prev"
	if [ "$cmp_out" != "1" ]; then
		die "order: $version is not above the newest tag $newest (dm __version-compare $version $prev printed $cmp_out)"
	fi
	say "order: $version is above the newest tag $newest"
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
		# names the tag the operator is about to cut. prev is left for the
		# notes script to derive: it resolves "git describe --tags --abbrev=0
		# $tag^", which for a tag about to be cut at HEAD is HEAD^, the same
		# rule the workflow applies. Passing prev in here would name HEAD's own
		# tag when one sits there, and print an empty body where the workflow
		# publishes the commits since the tag behind it.
		bash scripts/release-notes.sh "" HEAD 2>/dev/null | sed "1s/^## New in HEAD\$/## New in $tag/" >&2 || true
		exit 1
	fi
	say "page: $page exists"
}

# The repo gate runs capped. -p and -parallel hold go test to two packages and
# two tests per package, and they do not bound the go build processes a test
# starts. A blackbox harness builds dm once, so an uncapped ./... on a big
# machine starts dozens of builds at once and pegs every core.
#
# scripts/test-scope.sh is the bound the tree uses: a cgroup with a narrow
# cpuset, because CPUQuota is a no-op under sched_ext on this kernel. When the
# script is there the gate runs through it. A tree without it (an older
# checkout, a fixture) runs the capped go test alone, and says so.
#
# The same goes for scripts/test-lock.sh, the machine-wide suite lock: the
# cgroup bounds one run, the lock serialises two, so the gate takes both. The
# lock wraps the scope (lock outside, scope inside): a second run waits on the
# lock before it starts a cgroup of its own. A tree without the lock script
# still runs the bounded gate.
gate_step() {
	if ! want_step gate; then
		return 0
	fi
	local cmd=(go test -p "$gate_parallel" -parallel "$gate_parallel" ./...)
	if [ -x scripts/test-scope.sh ]; then
		cmd=(scripts/test-scope.sh "${cmd[@]}")
	else
		printf 'release: gate: scripts/test-scope.sh is absent, so this run is UNBOUNDED and may take every core\n' >&2
	fi
	if [ -x scripts/test-lock.sh ]; then
		cmd=(scripts/test-lock.sh "${cmd[@]}")
	else
		printf 'release: gate: scripts/test-lock.sh is absent, so this gate may run beside another suite\n' >&2
	fi
	if ! "${cmd[@]}" >"$tmp/gate.log" 2>&1; then
		report_failures "$tmp/gate.log" "release: gate:"
		die "gate: ${cmd[*]} failed: the packages above are not green"
	fi
	say "gate: ${cmd[*]} passed"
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
	# The stamp is "dm <version> (<goos>/<goarch>)", or "dm <version>+<commit>
	# (...)" when the build carried a commit. The version is compared as a
	# whole word, not by a regular expression: a version may carry "+build.7",
	# where a bare + would be an ERE quantifier, and 0.19 must not pass for
	# 0.19.0.
	stamp_field=$(printf '%s\n' "$stamp" | awk 'NR == 1 { print $2 }')
	case "$stamp_field" in
	"$version" | "$version"+*) ;;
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
	if [ ! -f out/checksums.txt ]; then
		die "install: out/checksums.txt is missing, so there is no digest to stamp. Run the artifacts step first: make dist writes it"
	fi
	checksums_sha256=$(sha256sum out/checksums.txt | cut -d' ' -f1) || die "install: sha256sum out/checksums.txt failed"
	if [ -z "$checksums_sha256" ]; then
		die "install: sha256sum out/checksums.txt printed nothing"
	fi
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

selected=""
normalize_steps
check_steps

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
