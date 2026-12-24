# dm

[![test](https://github.com/ladydascalie/dm/actions/workflows/test.yaml/badge.svg?branch=main)](https://github.com/ladydascalie/dm/actions/workflows/test.yaml)

dm is a terminal multiplexer whose panes outlive the server. Read this page to
install dm, drive a session, and find the command for each surface.

It runs several terminal programs in one window, keeps them running when your
client quits, and brings them back after a reboot. It is built for coding
agents: a pane reports its state, asks the reader a question, and posts to a
message log. Every surface drives one JSON action set, so a script or an agent
works the screen you work.

dm carries its own harness, so one install gives you an agent as well as a
multiplexer. `dm sin` opens a conversation in the pane, with tools that read,
edit and run commands in the working directory. It is compiled into the binary:
there is nothing to install and nothing to link.

## Install

One line installs the latest release:

```sh
curl -fsSL https://github.com/ladydascalie/dm/releases/latest/download/install.sh | sh
```

dm targets Linux and macOS only, on amd64 and arm64. From a checkout, one
script does the install:

```sh
sh scripts/install.sh
```

It reads `uname`, downloads `dm_<goos>_<goarch>.tar.gz` from the latest release,
checks it against the release's `checksums.txt`, and puts `dm` in
`$HOME/.local/bin`. It then runs `dm doctor` and `dm provision`. Set
`DM_INSTALL_DIR` to install somewhere else, `DM_VERSION` to pin a tag from
a checkout copy, or
`DM_DIST_DIR` to install what `make dist` wrote.

The release stamps that published script with two values: the tag it was cut
from, and the sha256 of its `checksums.txt`. A run refuses a manifest whose
digest differs, and refuses `DM_VERSION` naming another tag. To install an
older release, fetch that release's script:

```sh
curl -fsSL https://github.com/ladydascalie/dm/releases/download/v0.10.0/install.sh | sh
```

[Install](docs/guide/install.md) covers each variable and the manual path.

To install by hand, download `dm_linux_amd64.tar.gz`, `dm_linux_arm64.tar.gz`,
`dm_darwin_amd64.tar.gz` or `dm_darwin_arm64.tar.gz` beside its
`checksums.txt`, check the digest, untar it, and put `dm` on your `PATH`. The
archive holds one file, `dm`. If you use pi, the agent harness, run
`dm provision` once to link its extension and the skill into `~/.pi/agent`.

This file is also published, with a sidebar and search, at
https://darkmage.dev/dm/. `PLUGINS.md` is the plugin contract by hand: the
declaration, the environment, the message log topics and the example under
`examples/`.

## Updating

An attach tells you when a newer release is out, twice: one line before the
session draws, and a toast in the session itself, both reading
`dm 1.4.0 is out, run dm upgrade`. `dm upgrade` installs the latest release over
the binary you ran, after checking the tarball's sha256, and `dm upgrade --check`
only reports. A session that is already running keeps the old binary until it
restarts: run `dm restart -s <name>`, or press `R` after the prefix, and the
server and the attached clients start again from the binary on disk while every
pane keeps running. Set `DM_NO_UPDATE_CHECK=1` to stop the check. It also stays
quiet on CI and in a build that carries no version string. A build with no
stamp, the one a plain `go build .` makes, reports `dev`: it has no version to
compare, so `dm upgrade` treats it as older than any release and installs the
latest one. A checkout build is not that build: `make install` stamps it from
`git describe`, so a build one commit past the tag reads `0.19.0-1-g306f7fa1`
and `dm upgrade` reports it current rather than reinstalling 0.19.0 over it.
`--force` reinstalls when you already run the latest, whether or not you are
past the tag.

## Start here

```sh
dm                      # attach to "main", creating it if missing
dm attach -s work       # resume a session
dm ls                   # sessions with pane counts and project
dm list                 # panes as a table
dm new -s work          # start a session without attaching
dm restart -s work      # restart server and clients; panes keep running
dm kill -s work         # stop the server; panes keep running
dm purge                # remove dead sessions whose panes are gone
dm reset -s work --force  # discard a session and its panes for a full restart
dm sin                  # a conversation with dm's own agent, in the pane
dm plan init            # a plan of units, one worker agent per unit
dm man                  # the man page, docs/dm.1
dm llms                 # the one-pass teaching document, docs/llms.txt
dm html                 # the same surface as a page, opened in the browser
dm html -o - > dm.html  # or write the page to stdout
dm web                  # serve the session to a browser
```

[Durability](docs/guide/durability.md) explains what a detach keeps.
[Web](docs/guide/web.md) explains how a browser watches a session.

`ctrl+b` arms the prefix and shows the prefix help box at the bottom right. The
box stays until an action runs or `esc` dismisses it. It sizes to its widest row,
its top border carries `prefix`, and a narrow screen drops the action column
before it cuts a key.

| key | action |
| --- | --- |
| `ctrl+b` | prefix (press it twice to send a literal `ctrl+b`) |
| `\|` / `-` / `_` | split right / down |
| `<` / `^` | split left / up |
| `[` | scrollback (also the mouse wheel) |
| `[` then `/` | search the scrollback, live screen included |
| `[` then `n` / `N` | older / newer search match, wrapping |
| `y` / `Y` | copy the focused pane's output / screen |
| `i` | copy the focused pane's id |
| `h j k l` or arrows | focus pane left / down / up / right |
| `n` / `p` | next / previous pane |
| `x` | close pane |
| `X` | close window |
| `f` | shelve the focused pane |
| `F` | restore the shelf as a floating pane, or put it away |
| `G` | pop the active shelf member back into the layout |
| `z` | zoom pane |
| `c` | new window |
| `w` / `W` | next / previous window |
| `o` / `O` | swap with the next / previous pane |
| `u` | cycle the window to the next preset layout |
| `L` | layout palette over the window's panes |
| `0-9` | select window |
| `t` | new workspace |
| `s` | switch session (picker: j/k, enter, esc) |
| `K` | command palette: type to filter every action, enter runs it, esc closes, ? explains the selection |
| `S` | synchronize panes |
| `ctrl+g` | toggle secret redaction; it is not a security control |
| `a` | dashboard: every pane in a full-screen table |
| `T` | pet screen: one creature per pane, drawn from its state |
| `m` | message log: the session's entries as a floating pane |
| `N` | message log opened on the `notify/` entries, the notification filter on |
| `U` | the URL the session daemon serves the page on, with its QR code, in a temporary float |
| `A` | show or hide the question panel, or reach the oldest one waiting elsewhere |
| `?` | all keymaps, in a floating pane |
| `)` | next workspace |
| `r` | rename the active workspace |
| `P` | set the active workspace's project, or clear it |
| `b` | cycle the sidebar: full, thin, hidden |
| `ctrl+r` | reload config.kdl and its theme |
| `,` | settings: the config.kdl nodes the settings page lists, saved to config.kdl and reloaded |
| `R` | restart the server and this client from the binary on disk; panes keep running |
| `d` / `q` | detach |
| `esc` | dismiss the prefix help box |

The status bar reads back three states you look for: `PREFIX ` while the prefix
is armed, `SCROLL <pane> +<offset>/<max>` while you scroll, and
` SEARCH <query> <i>/<n>` on an accepted query.

## Read the guide

The guide explains each feature on one page, from its keys to the states it
shows.

| page | question it answers |
| --- | --- |
| [Sessions](docs/guide/sessions.md) | What is a session, and what survives a detach? |
| [Panes](docs/guide/panes.md) | How do I split, focus, zoom and close a pane? |
| [Message log](docs/guide/message-log.md) | How does a pane tell another pane what happened? |
| [Asks](docs/guide/asks.md) | How does an agent put a question to me? |
| [sin](docs/guide/sin.md) | How do I talk to the agent dm carries? |
| [Config](docs/guide/config.md) | Where do I set a node, and what does it change? |
| [Web](docs/guide/web.md) | How do I watch a session from a browser? |

[The guide index](docs/guide/README.md) links every other page.

## Tests and licence

```sh
make test
```

`make test` runs the suite under `scripts/test-scope.sh` (a systemd scope:
cpuset, memory, quota) and `scripts/test-lock.sh` (one suite at a time per
machine). A bare `go test ./...` bounds neither: the `go build` processes each
test starts are what take the machine. `scripts/test-scope.sh go test
./internal/sin/` runs one package inside the same bounds.

The integration tests in `blackbox/` run the built binary against a temp state
dir. [docs/internals/README.md](docs/internals/README.md) lists the commands that
keep the tree honest, in reading order for a contributor.

`make release VERSION=<next>` prepares a release and runs every proof the tree
carries. It checks the tag shape, the version order, the tree, the release page,
the tests, the four tarballs and the installer. It never tags and never pushes.
It prints the three git commands you run last, and
[Shipping](docs/internals/12-release.md) has the step table.

dm is MIT. The text is in [LICENSE](LICENSE), and every release carries it
beside the tarballs.
