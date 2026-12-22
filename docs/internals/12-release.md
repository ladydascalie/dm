# Release and upgrade

dm ships as a GitHub release of four tarballs, one per platform, beside a
`checksums.txt`. The linker writes the tag and the commit into every binary.
`dm version` then reports what was built, and `dm upgrade` replaces the running
file with a newer release. An attach prints one line when a newer tag exists.

Read this page to cut a release and to find the version string. It also says
what the two verbs and the startup update check read and write.

Four packages carry it. `internal/version` holds the version string and orders
two tags (`internal/version/version.go#package`). `internal/release` is the
GitHub side and the file work an upgrade needs
(`internal/release/release.go#package`). The verbs sit in `internal/cli`
(`internal/cli/upgrade.go#runUpgrade`), and the notice sits in `internal/client`
(`internal/client/update.go#updateNotice`).

## Cutting a release

`.agents/skills/dm-release/SKILL.md` is the runbook, which pi loads when it works
in this checkout. It carries the checklist, the commands and the recovery paths.
This page carries the design.

Cut the tag on `main` and push it:

```sh
git tag -a v0.4.0 -m "dm v0.4.0"
git push origin v0.4.0
```

`make release VERSION=<next>` runs every proof before those two commands and
prints them at the end. [Preparing a release](#preparing-a-release) has the
steps.

A pushed tag matching `v<major>.<minor>.<patch>` starts
`.github/workflows/release.yaml`. A `workflow_dispatch` run builds the same four
archives and publishes nothing: it leaves them on the run.

The workflow's `tag shape` step checks the name against a grammar stricter than
`version.IsRelease` accepts (`internal/version/version.go#IsRelease`). It allows
semver identifiers only, and no leading zero in a numeric field. It accepts
nothing that `IsRelease` rejects. The step writes the tag into the binary, and
`dm upgrade` refuses a non-release version.

The matrix has four rows, and `internal/release` holds the same list
(`internal/release/release.go#matrix`): linux/amd64, linux/arm64, darwin/amd64
and darwin/arm64. There is no windows build. Each row builds with
`CGO_ENABLED=0`, strips the binary, and tars one file:

| Asset | Platform |
| --- | --- |
| `dm_linux_amd64.tar.gz` | linux, amd64 |
| `dm_linux_arm64.tar.gz` | linux, arm64 |
| `dm_darwin_amd64.tar.gz` | darwin, amd64 |
| `dm_darwin_arm64.tar.gz` | darwin, arm64 |

`AssetName` spells these names in Go (`internal/release/release.go#AssetName`).
The workflow and the `Makefile` build the same names from `${GOOS}` and
`${GOARCH}`. A pair outside the matrix is an error that names the pair and lists
the four dm ships.

Each archive holds exactly one regular file, `dm`, at the archive root
(`internal/release/extract.go#Extract`). The publish job refuses to run unless
four tarballs arrived. It writes `checksums.txt` in sha256sum format,
`sha256sum dm_*.tar.gz > checksums.txt`, and checks it with `sha256sum -c`
before anything is uploaded. The reader accepts that format, and it refuses a
missing line, a duplicate and a digest of the wrong shape
(`internal/release/download.go#Checksum`).

`LICENSE` and `THIRD_PARTY_NOTICES` are published as their own assets beside the
four tarballs. `THIRD_PARTY_NOTICES` names every module `go.mod` requires and
carries its licence text, so a binary dm ships attributes the code it links
(`internal/release/notices_test.go#TestNoticesNameEveryRequiredModule` keeps it
honest). `checksums.txt` covers the tarballs only, because neither file is what
runs. Both files stay out of the archive on purpose. `Extract` refuses a tarball
that holds a second entry (`internal/release/extract.go#Extract`). A licence or a
notices file inside would break the upgrade of every installed binary.

The release notes come from the commits between the previous tag and this one.
`scripts/release-notes.sh` prints `## New in <tag>` and then the groups that hold
a commit, in this order: Features, Fixes, Performance, Docs, Other. One bullet
per commit, oldest first, the short sha in parentheses, and the `type:` or
`type(scope):` prefix stripped. A merge or landing commit keeps its subject whole
under Other. That subject is the record of what landed. The workflow resolves
the previous tag as the nearest tag behind the new one and passes both to the
script.

A curated body wins over the generated one. The workflow copies
`docs/releases/<tag>.md` into the release verbatim when the file exists. A
release without one falls back to the commit range. A release whose story is not
its commit list deserves a curated body (`docs/releases/v0.1.0.md`).

`make dist` builds the same matrix locally, so a contributor can prove the
pipeline without GitHub. It stamps `VERSION` or `git describe --tags --always`,
and writes the four tarballs and `checksums.txt` into `out/`.
`make release-check` runs the release packages' tests first, then builds the
same matrix.

## Preparing a release

`make release VERSION=<next>` prepares one release and checks mechanically that
everything is right, so the operator's part is the three git commands it prints.
It never tags and never pushes. It reads the remote with `git ls-remote` and
`git fetch`, and writes nothing there. `VERSION` is the next tag,
`0.20.0` or `v0.20.0`; an empty one is refused with the newest tag and the commit
subjects since it, and the script never guesses a number. The work is in
`scripts/release.sh`.

The steps run in this order, each printing one line when it passes and stopping
at the first refusal:

| step | what it holds | refuses when |
| --- | --- | --- |
| shape | the tag against the workflow's tag grammar, and its absence | the tag does not match the shape, exists locally or on origin, or `git ls-remote` could not be read |
| order | the tag above every existing tag, through `version.Compare` | `dm __version-compare` says the new tag is not above the newest one, or `git fetch --tags` failed |
| tree | a clean checkout on `main`, level with `origin/main` | `git status --porcelain` prints a line, the branch is another, or `main` differs from `origin/main` |
| page | `docs/releases/v<next>.md` exists | the body is missing. The refusal prints the generated body to write from |
| gate | `go test -p 2 -parallel 2 ./...` under `scripts/test-lock.sh` and `scripts/test-scope.sh` | any test fails. `-p` and `-parallel` do not bound the `go build` processes a test starts, so the gate runs inside the wrapper's cpuset, and under the machine-wide suite lock so it cannot run beside `make test`. A tree without either wrapper prints what is missing and runs what it has |
| contracts | the release and version tests | the tag grammar, the matrix or the nav rows disagree |
| artifacts | `make dist`, four checksum lines, the stamp inside the tarball | a digest, a count, or the version inside the linux tarball |
| install | the workflow's stamp over `scripts/install.sh`, then `sh -n` | a stamp line is missing or the script does not parse |

`version.Compare` is what decides the order, not a second semver in bash: the
script asks the module through a hidden process role,
`dm __version-compare <a> <b>` (`main.go#versionCompare`). It prints `-1`, `0`
or `1` and exits 0. The role reads no file and touches no state. The comparator
comes from one `go build` of the module into the script's temp directory, made
once for the whole run. The order step fetches tags first, so a tag that lives
only on origin counts; a remote read that fails is a refusal, never a free
tag.

The last step prints the release body and then the commands the operator runs:
`git push origin main`, `git tag -a v<next> -m "dm v<next>"`, `git push origin
v<next>`, then `gh run watch`. The branch push comes first so the tag names a
commit the remote already holds.

`RELEASE_STEPS` names the subset to run, space separated. An empty value, the
default, runs every step. A caller that already ran the repo gate passes the
list without `gate`. A name that is not a step is refused before any step runs,
so a typo cannot skip a check. Any run of whitespace separates the names, and a
value that names no step is refused rather than running nothing. `GATE_PARALLEL`
caps the gate, `go test -p` and `-parallel` both take it, and it defaults to 2.
`scripts/test-scope.sh` is the bound that holds: it wraps the gate in a cgroup
with a narrow cpuset, because `CPUQuota` does not bind under sched_ext and
`-p`/`-parallel` do not bound the builds a test spawns. `scripts/test-lock.sh`
wraps that in the machine-wide suite lock, the same one `make test` takes, so a
release gate and a suite run cannot overlap: the cgroup is per run, the lock is
per machine. A refused gate names
each failing package and the first assertion that failed, not the last lines of
the log.

## The version string

The version string is two package-level strings in `internal/version`
(`internal/version/version.go#Version`, `internal/version/version.go#Commit`). An
unstamped build, the one `go build .` makes, reports `dev` and `none`
(`internal/version/version.go#DevVersion`,
`internal/version/version.go#DevCommit`). The release workflow, `make dist` and
`make install` write both with the linker:

```sh
go build -ldflags "-X dm/internal/version.Version=0.4.0 \
                   -X dm/internal/version.Commit=abc1234"
```

`version.String` renders what the operator reads: the version alone when no
commit was stamped, otherwise `0.4.0+abc1234`
(`internal/version/version.go#String`).

`version.IsRelease` accepts a bare semantic version: three dot-separated
integers, an optional `-prerelease` or git-describe stamp, and an optional
`+build`, with no leading `v` (`internal/version/version.go#IsRelease`).
`version.Compare` orders two of them (`internal/version/version.go#Compare`). A
prerelease sorts below the release it belongs to, and build metadata is
ignored. A git-describe suffix of the form `<digits>-g<hex>` is a distance past
its base tag, not a prerelease, so it sorts above the release it was stamped
from and above a prerelease of that same base; two stamps on one base order by
distance (`internal/version/version.go#describeDistance`). Each numeric field
compares as a number, so 0.2.0 is below 0.10.0. When either side does not parse,
Compare falls back to string comparison rather than guess.

The workflow does not trust a stripped tarball to prove its own version. Before
uploading, each build job also builds the runner's own binary unstripped, and
asserts that `./dm version` names the tag. A version string that never reached
the binary fails the run, with no file to publish.

## dm version

`dm version` prints `dm <version> (<goos>/<goarch>)`, and appends the commit as
`+<commit>` inside the version (`internal/cli/upgrade.go#runVersion`). A dev
build prints `dm dev (linux/amd64)`. `--json` prints one object and no wrapper:

```json
{"version":"0.4.0","commit":"abc1234","os":"linux","arch":"amd64"}
```

The object is `versionReport` (`internal/cli/upgrade.go#versionReport`), and the
row lives in the documentation group of the command table
(`internal/clidoc/clidoc.go#cliCommands`).

## dm upgrade

`dm upgrade` moves the running binary to the latest release. The target is the
running file resolved through every symlink
(`internal/cli/upgrade.go#installedBinary`). An install that is a link into a
`bin` directory keeps the link, because the verb replaces the resolved file.

A build with no release version reports `dev`, which has no version to compare.
Only a release build can be current. `dm upgrade` treats a `dev` build as older
than every release and replaces it (`internal/cli/upgrade.go#runUpgrade`). A
checkout build is not that build: `make install` stamps it from `git describe`,
so it names a real version and compares for real. Only a build with no stamp at
all, the one a plain `go build .` makes, reports `dev` and is replaced.

The verb reads the newest release from the releases base. `runUpgrade` strips
the leading `v` from the tag (`internal/cli/upgrade.go#runUpgrade`,
`internal/release/release.go#Reader.Latest`). When the latest tag is not newer,
it reports `dm <version> is current` and stops. A git-describe stamp names
commits past its base tag, so it compares above that tag and `dm upgrade`
reports a build one commit past `v0.19.0` as current rather than reinstalling
0.19.0 over it (`internal/version/version.go#describeDistance`). `--force`
reinstalls the same release instead of stopping. `--check` prints either `dm
<version> is current` or `dm <version> to <to> is available`, and exits 0
without writing anything.

An install runs these steps in this order
(`internal/cli/upgrade.go#installRelease`):

1. Name the asset for this platform with `release.AssetName`, and find it in the
   release's own asset list (`internal/cli/upgrade.go#findAsset`).
2. Fetch `checksums.txt` from that same release, not from another
   (`internal/cli/upgrade.go#fetchChecksums`,
   `internal/cli/upgrade.go#checksumAsset`).
3. Download the tarball into a temp directory outside the target's directory,
   hashing as it writes. Compare the digest with the checksums line
   (`internal/release/download.go#Download`). A mismatch, a short body or a
   failed request removes the file and names both digests.
4. Create a second temp directory beside the target, and extract the `dm` from
   the verified tarball there (`internal/release/extract.go#Extract`). Extract
   refuses an entry that leaves the archive root, a second entry, a directory and
   a symlink. It also refuses an archive with no `dm`. It writes the binary 0755.
5. Rename the fresh file over the target (`internal/release/replace.go#Replace`).
   It writes a temporary file, syncs it, chmods it 0755, and renames it over the
   target. The target is then the old binary or the new one, never half of each.

Nothing writes into the target's directory until the digest matched, and both
temp directories go in a deferred cleanup. A failure leaves the old binary where
it was. On success the verb prints three lines: the move, the installed path,
and `live sessions keep the old binary until they restart: run dm restart, or
press R inside the session`.

That line holds because a running server and pane daemon keep the code they
started with in memory. Neither reads the executable again.

## Startup update check

An attach tells the operator about a newer release without delaying the session.
The check is the fourth process role, `dm __update-check` (`main.go#main`,
`internal/client/update.go#RunUpdateCheck`): one release read, one cache write,
exit 0. It takes the state root from `paths.StateDir`
(`internal/paths/paths.go#StateDir`) and holds the answer in `update.json`
(`internal/client/update.go#updateFile`), as an `updateCache`
(`internal/client/update.go#updateCache`):

```json
{"checkedAt":"…","latest":"0.4.0","notified":"0.4.0","notifiedAt":"…"}
```

| field | holds |
| --- | --- |
| `CheckedAt` | when the check last ran |
| `Latest` | the newest tag, with its `v` stripped |
| `Notified` | the last version announced |
| `NotifiedAt` | when that announcement happened |

The cache is written through a temporary file and a rename
(`internal/client/update.go#writeUpdateCache`). A reader sees the old file or the
new one. A missing, unreadable or corrupt cache reads as no cache at all
(`internal/client/update.go#readUpdateCache`).

`RunWithLayout` runs the check on every attach, after the tty check and before
the alternate screen (`internal/client/client_model_run.go#RunWithLayout`). It
prints the notice to stderr, so the line survives the frame that follows and
remains after the client exits. It hands the same line to the client as
`Harness.Notice` (`internal/client/client_model_run.go#Harness.Notice`), which the
first frame raises as a toast
(`internal/client/client_model_toast.go#tui.announceUpdate`). The stderr line is the
history, and the toast is the ping. A line written above the alternate screen is
easy to miss while a session starts.

When the cache is stale it leaves one detached refresh behind. The child gets
its own session (`internal/client/update_unix.go#detachUpdate`), and the browser
build's `internal/client/update_js.go#detachUpdate` does nothing. Its stdin,
stdout and stderr are `/dev/null`, and the attach does not wait for it
(`internal/client/update.go#spawnUpdateCheck`). A spawn that fails is ignored,
and the next attach tries again.

Two TTLs bound how often that happens. A successful answer stays fresh for 24
hours (`internal/client/update.go#updateTTL`). A failed answer, one where the
release read left `Latest` empty, stays fresh for one hour
(`internal/client/update.go#updateFailTTL`). An offline start then does not
retry on every attach. `updateFresh` is the rule, and an absent `CheckedAt` is
stale (`internal/client/update.go#updateFresh`).

The notice is `dm <latest> is out, run dm upgrade`. It prints on one condition
and stays quiet on every other: the cached latest is a newer release than the
running version, and that version was not announced within the day
(`internal/client/update.go#updateNotice`,
`internal/client/update.go#updateNoticeTTL`). Announcing records the version and
the day in the cache. The line then lands once per version per day, not once per
attach. A cache write that fails is ignored.

| the notice | because |
| --- | --- |
| prints `dm <latest> is out, run dm upgrade` | the cached latest compares above the running version, past the day's record |
| stays quiet for a describe stamp of the cached latest | `0.19.0-1-g306f7fa1` is one commit past the tag, so the build is newer than 0.19.0 (`internal/version/version.go#Compare`) |
| stays quiet for a `dev` build, a missing cache, or a latest that is not a release | there is no pair of releases to compare |

The refresh is skipped, and `update.json` is left alone, when any of these holds
(`internal/client/update.go#shouldCheck`):

| skip the refresh when | because |
| --- | --- |
| `DM_NO_UPDATE_CHECK` is set (`internal/client/update.go#updateSkipEnv`) | the operator turned the check off |
| `CI` is set (`internal/client/update.go#ciEnv`) | a CI machine is not an operator waiting for a notice |
| the running build is not a release (`internal/version/version.go#IsRelease`) | a `dev` build has no version to compare |
| the cache is fresh | the last answer is younger than its TTL |

`DM_NO_UPDATE_CHECK` stops the refresh. It does not reach the notice itself. A
cache that already holds a newer release prints its line until that version's
day is up. To silence the line as well, remove `update.json` or wait out the
window.

## The release endpoint

`DM_RELEASE_API` replaces the releases base the reader asks for. The default is
`https://api.github.com/repos/ladydascalie/dm/releases`
(`internal/release/release.go#DefaultAPI`,
`internal/release/release.go#APIEnv`). `NewReader` reads it once
(`internal/release/release.go#NewReader`), and trims a trailing slash and a
trailing `/latest`, because `Latest` appends that segment.

Both `dm upgrade` and the startup check read through this one base. A release
response carries each asset's own download URL, so a stub server can point a
test anywhere. A body over 1 MiB is refused
(`internal/release/release.go#maxBody`), and one request is bounded by a 30
second timeout (`internal/release/release.go#Timeout`).

## Extending the release

- A new platform is a row in three places: the workflow's matrix, the
  `DIST_PAIRS` list in `Makefile`, and `matrix`
  (`internal/release/release.go#matrix`). Add it to all three, or `AssetName`
  will refuse a platform the release publishes.
- A new cache field needs `updateCache`
  (`internal/client/update.go#updateCache`) and the refresh that fills it
  (`internal/client/update.go#RunUpdateCheck`). Add a TTL rule if the field
  needs one.
- A new verb over the release library goes through the CLI table, as [Config and
  the CLI surface](10-config.md) says. The release library returns values and
  errors, and prints nothing (`internal/release/release.go#package`).

## See also

- [Entry point](01-entry-point.md) for the process roles and the sentinel
  switch.
- [Config and the CLI surface](10-config.md) for the command table and the
  environment.
- [The layers](11-layers.md) for where `internal/version` and
  `internal/release` sit.
- [The repository README](../../README.md) for the install and update steps.
