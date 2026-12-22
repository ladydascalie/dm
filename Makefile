# esctest2 is GPL-2.0. It is fetched, not vendored. The directory is
# gitignored. The gate test is opt-in because the full run takes minutes.

ESCTEST_DIR := internal/esctest/testdata/esctest
ESCTEST_REPO := https://github.com/ThomasDickey/esctest2
ESCTEST_REF := 2798f12149a19c3295e9b4853ab2da4b2eff1b2b

GREMLINS_PKGS = $(shell go list ./internal/... | grep -vE "/(testutil|e2e)$$" | sed "s|^dm/internal/||")
GREMLINS_OUT  := gremlins-results
# The manifest names the run the stored results came from: sha, date and every
# package mutated. `make gremlins` writes it last, so a run that dies midway
# leaves none. `make gremlins-check` refuses results whose sha is not HEAD.
GREMLINS_MANIFEST := $(GREMLINS_OUT)/manifest.txt

GO_TEST_PKGS = $(shell go list ./... 2>/dev/null | wc -l)

# TEST_PARALLEL caps one suite run: go test -p and -parallel both take it, so at
# 2 a run is two packages at once and two tests inside each. A suite that builds
# binaries must not own every core: the operator's machine is a desktop that
# runs a game, and the last uncapped run put the load at 36 and stuttered audio.
# At 4 the box was still at load 18 with two suites overlapping. `make test
# TEST_PARALLEL=16` opts back out.
#
# This line is the one home of the number. A bash gate that cannot read a
# Makefile variable parses it out of this line, so keep it one line with the
# value after `?=`.
TEST_PARALLEL ?= 2

# The release matrix. `make dist` builds and tars every row; the workflow in
# .github/workflows/release.yaml runs the same four. VERSION stamps the
# version, and "git describe --tags --always" stands in when it is unset.
DIST_PAIRS ?= linux/amd64 linux/arm64 darwin/amd64 darwin/arm64
VERSION ?=
DIST_COMMIT = $(shell git rev-parse --short HEAD 2>/dev/null || printf none)

.PHONY: help
help:
	@if [ -f $(GREMLINS_MANIFEST) ]; then \
		note="fail unless the manifest records HEAD (recorded: $$(sed -n 's/^sha //p' $(GREMLINS_MANIFEST)) at $$(sed -n 's/^date //p' $(GREMLINS_MANIFEST)))"; \
	else \
		note="fail unless the manifest records HEAD (absent: the stored results are the 2026-11-11/12 sweep, 28 of 44 packages, advisory until the next full run)"; \
	fi; \
	printf '%-16s %s\n' \
		test "go test -p TEST_PARALLEL -parallel TEST_PARALLEL ./... inside scripts/test-scope.sh and under the suite lock; opt-in gates stay off because:" \
		"" "scripts/test-scope.sh bounds the run in a systemd scope (cpuset, memory, quota); -p and -parallel do not cap the go builds a test starts" \
		"" "one suite run at a time per machine: a second waits and is told who holds it; TEST_LOCK_WAIT=0 refuses" \
		"" "capped at TEST_PARALLEL=$(TEST_PARALLEL) so a run leaves the machine usable; TEST_PARALLEL=16 opts back out" \
		"" "DM_ESCTEST=1 runs the esctest2 baseline (GPL-2.0, fetched, minutes)" \
		"" "DM_QRSCAN=1 runs TestQRArtScans, which shells out to zbarimg (not a build dependency)" \
		"" "TestPaneDaemonHelper skips unless the pane daemon spawns it as its own child" \
		"" "RACE=1 adds -race to the same run" \
		esctest-fetch "fetch esctest2 into $(ESCTEST_DIR)" \
		esctest-gate "run the esctest2 baseline gate" \
		gremlins "mutation-test every package, fail on survivors; records sha, date and packages in $(GREMLINS_MANIFEST)" \
		gremlins-pkg "mutation-test one package, e.g. PKG=pane; drops the manifest, so the results no longer claim one run" \
		gremlins-check "$$note" \
		lint "report golangci-lint and aislop into $(LINT_OUT)/; findings never fail it, LINT_GATE=1 does" \
		lint-go "golangci-lint, every default linter, uncapped, into $(LINT_OUT)/golangci.*" \
		lint-slop "aislop $(AISLOP_VERSION) scan, verbose text and JSON, into $(LINT_OUT)/aislop.*" \
		docs-internals "regenerate docs/internals/generated/package-graph.md" \
		kit-copy "mirror skills/ into internal/provision/kit, the copy the binary carries with go:embed" \
		kit-check "fail when the embedded kit differs from skills/ by one byte" \
		install "go install dm stamped from git describe, then link dungeon to it in the same bin directory" \
		dist "build and tar $(DIST_PAIRS) into out/, then write out/checksums.txt" \
		release-check "go test the release packages, then make dist" \
		release "VERSION=<next>: check the release is ready and print the three git commands; never tags or pushes" \
		provision-check "fail unless this checkout's extension and skill are linked into the harness" \
		docs-site "stage the published markdown and build the GitHub Pages site into site/" \
		hex-vendor "copy the pinned hex theme into docs/assets/hex" \
		docs-casts "record the demo casts the docs site plays, from a scratch state" \
		docs-casts-check "re-check the recorded casts: header, events, input, last frame, webfont" \
		docs-font "rebuild docs/assets/font/dm-cast-mono.woff2 from its upstream" \

.PHONY: test
test:
	@echo "test: go test $(if $(RACE),-race )-p $(TEST_PARALLEL) -parallel $(TEST_PARALLEL) ./... over $(GO_TEST_PKGS) packages, inside scripts/test-scope.sh and under the machine-wide suite lock"
	@echo "test: scripts/test-scope.sh bounds the whole run in a systemd scope (cpuset, memory, quota): -p and -parallel do not cap the go build processes a test starts"
	@echo "test: one suite runs at a time per machine: a second waits and is told who holds it, TEST_LOCK_WAIT=0 refuses instead"
	@echo "test: capped at TEST_PARALLEL=$(TEST_PARALLEL) so a run leaves the machine usable: make test TEST_PARALLEL=16 opts back out"
	@echo "test: off by default: DM_ESCTEST=1 (esctest2 baseline: GPL-2.0, fetched, slow), DM_QRSCAN=1 (QR art scan: shells out to zbarimg, not a build dependency), TestPaneDaemonHelper (skips unless the pane daemon spawns it)"
	./scripts/test-scope.sh ./scripts/test-lock.sh go test $(if $(RACE),-race )-p $(TEST_PARALLEL) -parallel $(TEST_PARALLEL) ./...

# The binary carries the kit with go:embed, and go:embed cannot reach a parent
# directory, so internal/provision/kit holds a generated mirror of skills/.
# kit-copy rewrites the mirror; kit-check asks the same question `go test ./...`
# asks, by name. Never edit the mirror by hand.
.PHONY: kit-copy
kit-copy:
	./scripts/kit-copy.sh

.PHONY: kit-check
kit-check:
	go test ./internal/provision -run Kit

.PHONY: esctest-fetch
esctest-fetch:
	@if [ -d $(ESCTEST_DIR)/.git ]; then \
		git -C $(ESCTEST_DIR) fetch --depth 1 origin $(ESCTEST_REF) && \
		git -C $(ESCTEST_DIR) checkout --detach FETCH_HEAD; \
	else \
		mkdir -p $(dir $(ESCTEST_DIR)) && \
		git clone $(ESCTEST_REPO) $(ESCTEST_DIR) && \
		git -C $(ESCTEST_DIR) fetch --depth 1 origin $(ESCTEST_REF) && \
		git -C $(ESCTEST_DIR) checkout --detach FETCH_HEAD; \
	fi

.PHONY: esctest-gate
esctest-gate:
	DM_ESCTEST=1 go test ./internal/esctest/ -run TestEsctestBaseline -v

.PHONY: gremlins
gremlins:
	@mkdir -p $(GREMLINS_OUT)
	@rm -f $(GREMLINS_OUT)/*.json $(GREMLINS_MANIFEST) $(GREMLINS_MANIFEST).partial
	@set -e; trap 'rm -f $(GREMLINS_MANIFEST).partial' EXIT; for p in $(GREMLINS_PKGS); do \
		echo "=== $$p"; \
		gremlins unleash ./internal/$$p -o $(GREMLINS_OUT)/$$p.json > $(GREMLINS_OUT)/$$p.log 2>&1; \
		grep -E "Killed|Lived|Timed out|Mutator coverage|Test efficacy" $(GREMLINS_OUT)/$$p.log | tail -4; \
		if grep -qE '"LIVED"|"TIMED OUT"' $(GREMLINS_OUT)/$$p.json; then \
			echo "FAIL: $$p has surviving mutants"; \
			exit 1; \
		fi; \
		echo "package $$p" >> $(GREMLINS_MANIFEST).partial; \
	done; \
	{ printf 'sha %s\ndate %s\n' "$$(git rev-parse HEAD)" "$$(date -u +%Y-%m-%dT%H:%M:%SZ)"; \
	  cat $(GREMLINS_MANIFEST).partial; } > $(GREMLINS_MANIFEST); \
	rm -f $(GREMLINS_MANIFEST).partial; \
	echo "gremlins: all packages clean"; \
	echo "gremlins: recorded $$(git rev-parse --short HEAD) in $(GREMLINS_MANIFEST)"

.PHONY: gremlins-pkg
gremlins-pkg:
	@test -n "$(PKG)" || { echo "usage: make gremlins-pkg PKG=pane"; exit 1; }
	@mkdir -p $(GREMLINS_OUT)
	@rm -f $(GREMLINS_MANIFEST)
	@gremlins unleash ./internal/$(PKG) -o $(GREMLINS_OUT)/$(PKG).json

.PHONY: gremlins-check
gremlins-check:
	@if [ ! -f $(GREMLINS_MANIFEST) ]; then \
		echo "gremlins-check: no $(GREMLINS_MANIFEST): no run recorded its sha, so the stored results are advisory"; \
		exit 1; \
	fi; \
	recorded=$$(sed -n 's/^sha //p' $(GREMLINS_MANIFEST)); \
	when=$$(sed -n 's/^date //p' $(GREMLINS_MANIFEST)); \
	head=$$(git rev-parse HEAD); \
	if [ "$$recorded" != "$$head" ]; then \
		echo "gremlins-check: stale: results recorded at $$recorded ($$when), HEAD is $$head"; \
		exit 1; \
	fi; \
	echo "gremlins-check: results recorded at $$recorded ($$when), current HEAD"

# Reporting only. Two analysers, one directory, no gate: this tree finds far
# more than it passes today, so both targets run to completion, keep every
# finding, and exit 0. LINT_GATE=1 is the later switch that fails on findings.
# A broken tool is not findings: the target reads the JSON report back and fails
# when there is none, whatever exit code the tool chose. golangci-lint caps
# issues per linter by default, which would hide most of the list, so both caps
# are lifted. aislop comes from npm, so the first run of a version needs the
# network; npx caches it afterwards.
#
# One owner per language class. golangci-lint owns the Go linters, with the
# config above deciding what a Go finding is; aislop's go/* rules are ignored,
# because they would report the same checks with a second, weaker policy.
# aislop keeps its own ai-slop rules and the JavaScript ones.
#
# docs/assets/asciinema is excluded: PROVENANCE says it is upstream byte for
# byte, so its unused CSS classes are not this tree's to fix.
# skills and internal/provision/kit are excluded for the same reason: a pi
# extension is installed as one file, and provision copies exactly the four
# kit artefacts byte for byte. Splitting a 700-line extension into modules
# would change that contract, so its size is a shape, not a finding.
LINT_OUT       := lint-results
AISLOP_VERSION ?= 0.24.0
GOLANGCI_LINT  ?= golangci-lint
LINT_GATE      ?=
LINT_MANIFEST  := $(LINT_OUT)/manifest.txt

.PHONY: lint
lint: lint-go lint-slop
	@printf 'sha %s\ndate %s\ngolangci-lint %s\naislop %s\n' \
		"$$(git rev-parse HEAD)" \
		"$$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
		"$$($(GOLANGCI_LINT) --version | sed 's/^golangci-lint has version //; s/ built with.*//')" \
		"$(AISLOP_VERSION)" > $(LINT_MANIFEST)
	@echo "lint: reports and manifest in $(LINT_OUT)/"

.PHONY: lint-go
lint-go:
	@rm -f $(LINT_MANIFEST) $(LINT_OUT)/golangci.txt $(LINT_OUT)/golangci.json $(LINT_OUT)/golangci.summary
	@mkdir -p $(LINT_OUT)
	@$(GOLANGCI_LINT) run --color never --timeout 10m \
		--max-issues-per-linter 0 --max-same-issues 0 \
		--output.text.path $(LINT_OUT)/golangci.txt \
		--output.json.path $(LINT_OUT)/golangci.json \
		> $(LINT_OUT)/golangci.summary 2> $(LINT_OUT)/golangci.err; \
	code=$$?; \
	n=$$(jq -r '.Issues | length' $(LINT_OUT)/golangci.json 2>/dev/null); \
	if [ -z "$$n" ]; then \
		echo "lint-go: golangci-lint wrote no usable JSON report (exit $$code)"; \
		rm -f $(LINT_OUT)/golangci.txt $(LINT_OUT)/golangci.json; \
		tail -5 $(LINT_OUT)/golangci.err; \
		exit 1; \
	fi; \
	cat $(LINT_OUT)/golangci.summary; \
	echo "lint-go: $$n issue(s), full list in $(LINT_OUT)/golangci.txt"; \
	if [ -n "$(LINT_GATE)" ] && [ "$$n" -ne 0 ]; then exit 1; fi

.PHONY: lint-slop
lint-slop:
	@rm -f $(LINT_MANIFEST) $(LINT_OUT)/aislop.txt $(LINT_OUT)/aislop.json
	@mkdir -p $(LINT_OUT)
	@npx --yes aislop@$(AISLOP_VERSION) scan --exclude 'docs/assets/asciinema/**,skills/**,internal/provision/kit/**' --ignore 'go/errcheck,go/staticcheck,go/unused,go/ineffassign' --verbose > $(LINT_OUT)/aislop.txt 2> $(LINT_OUT)/aislop.err; \
	npx --yes aislop@$(AISLOP_VERSION) scan --exclude 'docs/assets/asciinema/**,skills/**,internal/provision/kit/**' --ignore 'go/errcheck,go/staticcheck,go/unused,go/ineffassign' --json > $(LINT_OUT)/aislop.json 2>> $(LINT_OUT)/aislop.err; \
	n=$$(jq -r '.diagnostics | length' $(LINT_OUT)/aislop.json 2>/dev/null); \
	if [ -z "$$n" ] || ! grep -q 'Scan result' $(LINT_OUT)/aislop.txt; then \
		echo "lint-slop: aislop wrote no usable report"; \
		rm -f $(LINT_OUT)/aislop.txt $(LINT_OUT)/aislop.json; \
		tail -5 $(LINT_OUT)/aislop.err; \
		exit 1; \
	fi; \
	jq -r '"lint-slop: score \(.score) \(.label), \(.summary.errors) error(s), \(.summary.warnings) warning(s), \(.summary.fixable) fixable"' $(LINT_OUT)/aislop.json; \
	echo "lint-slop: $$n finding(s), full list in $(LINT_OUT)/aislop.txt"; \
	if [ -n "$(LINT_GATE)" ] && [ "$$n" -ne 0 ]; then exit 1; fi

# The install is one file. dm answers every plan verb itself when it is started
# as `dungeon` (main.go reads argv[0]), so the alias is a link, never a second
# build. BIN_DIR is the directory `go install .` writes to: GOBIN when the
# operator set it, else the first GOPATH bin.
#
# The install carries the same stamp `make dist` writes: the version from
# "git describe --tags --always" with its leading v stripped, and the commit
# from the short sha. That stamp is what makes `dm upgrade` and the boot notice
# read the truth: a build one commit past a tag compares above that tag, so
# `dm upgrade` reports it current. A build with no stamp at all reports dev, is
# treated as older than every release, and the next `dm upgrade` replaces it.
BIN_DIR := $(shell bin=$$(go env GOBIN); [ -n "$$bin" ] || bin=$$(go env GOPATH | cut -d: -f1)/bin; printf '%s' "$$bin")

.PHONY: install
install:
	@ver=$$(git describe --tags --always 2>/dev/null || true); \
	ver=$$(printf '%s' "$$ver" | sed 's/^v//'); \
	if [ -z "$$ver" ]; then ver=dev; fi; \
	echo "install: version $$ver commit $(DIST_COMMIT)"; \
	go install -ldflags "-X dm/internal/version.Version=$$ver -X dm/internal/version.Commit=$(DIST_COMMIT)" .
	@mkdir -p $(BIN_DIR)
	@ln -sfn dm $(BIN_DIR)/dungeon
	@ls -l $(BIN_DIR)/dm $(BIN_DIR)/dungeon

# dist builds the whole matrix locally, so a lane and the operator can prove
# what the workflow does without GitHub. A tarball holds one file, dm, at the
# archive root, the shape release.Extract accepts. `make install` writes the
# dungeon symlink beside the installed dm. checksums.txt is sha256sum format:
# "cd out && sha256sum -c checksums.txt" proves the four.
.PHONY: dist
dist:
	@set -e; \
	trap 'rm -f out/dm out/dungeon' EXIT; \
	rm -f out/dm out/dungeon out/checksums.txt out/dm_*.tar.gz; \
	ver='$(VERSION)'; \
	if [ -z "$$ver" ]; then ver=$$(git describe --tags --always 2>/dev/null || true); fi; \
	ver=$$(printf '%s' "$$ver" | sed 's/^v//'); \
	if [ -z "$$ver" ]; then ver=dev; fi; \
	echo "dist: version $$ver commit $(DIST_COMMIT)"; \
	mkdir -p out; \
	for pair in $(DIST_PAIRS); do \
		goos=$${pair%%/*}; goarch=$${pair##*/}; \
		CGO_ENABLED=0 GOOS=$$goos GOARCH=$$goarch go build -trimpath \
			-ldflags "-s -w -X dm/internal/version.Version=$$ver -X dm/internal/version.Commit=$(DIST_COMMIT)" \
			-o out/dm . ; \
		tar -czf out/dm_$${goos}_$${goarch}.tar.gz -C out dm; \
		echo "dist: dm_$${goos}_$${goarch}.tar.gz"; \
	done; \
	rm -f out/dm out/dungeon; \
	( cd out && sha256sum dm_*.tar.gz > checksums.txt ); \
	ls -l out/dm_*.tar.gz out/checksums.txt

.PHONY: release-check
release-check:
	go test ./internal/version/ ./internal/release/
	$(MAKE) dist

# release prepares one release and checks mechanically that everything is right:
# the tag shape, the version order, the tree, the release page, the repo gate,
# the release contract tests, the four artifacts, and the installer the workflow
# stamps. It never tags, never pushes and never reaches GitHub. It prints the
# three commands the operator runs. VERSION is the next tag, 0.20.0 or v0.20.0.
# RELEASE_STEPS names the subset to run, space separated; empty is all of them.
# GATE_PARALLEL caps the repo gate, go test -p and -parallel, default 2.
.PHONY: release
release:
	VERSION='$(VERSION)' RELEASE_STEPS='$(RELEASE_STEPS)' GATE_PARALLEL='$(GATE_PARALLEL)' bash scripts/release.sh

# Local, never a gate: the links live in the operator's home, which CI does not
# have. A symlink cannot go stale, so this catches a one-time setup state only.
.PHONY: provision-check
provision-check:
	go run . provision --check

.PHONY: docs-internals
docs-internals:
	go test -count=1 -run TestGenerated ./internal/archdoc -update

# The Pages site. Never a gate: it needs zensical from requirements-docs.txt,
# which the Go build does not. The workflow runs the same script, so a local
# build and the deployed site cannot disagree.
.PHONY: docs-site
docs-site:
	uv run --quiet --with-requirements requirements-docs.txt ./scripts/docs-site.sh

# hex is a separate repository, and the docs build fetches nothing. This copies
# the pinned tag's release assets into docs/assets/hex; the Material map in
# that directory stays dm's own.
.PHONY: hex-vendor
hex-vendor:
	./scripts/hex-vendor.sh

# A cast is recorded from a live session, by a feeder script and an asciinema
# pty. The taping is local: it needs a terminal, real timing and a whole dm
# server, none of which belong in CI. The recipe is in the tree, so the casts
# are checked in beside the pages that play them. One demo is one file in
# scripts/casts/scenario, and `record.sh --dry-run` prints what each one would
# record. Pass a name to tape one: `make docs-casts CASTS=split`.
.PHONY: docs-casts
docs-casts:
	./scripts/casts/record.sh $(CASTS)

# check.sh needs no recorder and no terminal: it reads the checked-in casts.
.PHONY: docs-casts-check
docs-casts-check:
	./scripts/casts/check.sh docs/casts/*.cast

# The subset carries the glyphs dm draws, and the recorder fails when a cast
# grows one the font lacks. Rebuild it after such a failure, and after a dm
# change that adds a glyph to the rail or the status bar.
.PHONY: docs-font
docs-font:
	./scripts/casts/font.sh
