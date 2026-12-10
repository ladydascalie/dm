# Web

`dm web` serves a running session to a browser, so a phone on your tailnet can
watch and drive it. Read this page to open the page, keep its link alive across
restarts, and get push notifications.

The page is a view of the socket contract, not a terminal. It reads panes
through the actions the CLI sends, so it owns no state and never resizes a pane.
The session needs no attached client, so a phone can watch a screen nobody sits
at.

## Three ways to start

```sh
dm web                                        # loopback only
dm web --addr you.ts.net:8099                 # your own host, reachable from the phone
dm web --addr you.ts.net:8099 --read-only     # no input, no compose, no actions
```

| start | who owns the listener | what you get |
| --- | --- | --- |
| `dm web` | this process | loopback on `127.0.0.1:8099`, or the `web-addr` the config names |
| `dm web --addr host:port` | this process | the address you name, and a QR code when it is not loopback |
| `web-auto true` in `config.kdl` | the session daemon | the page is live from the first attach, with no `dm web` in a pane |

A bare `dm web` asks the session daemon first. When the daemon owns the
listener, the command prints that URL and binds nothing. An explicit `--addr` or
`--token` binds a listener. With no daemon, `dm web` binds one too.

The daemon binds `web-addr` when the server starts. The token comes from
`web-token`, or from the session's `web.token`. A failed bind leaves the
session running and holds the error. Fix `web-addr`, then run `dm web
--restart`. A `reload` neither starts nor stops the listener, because the
server fixes both at start; `dm web --restart` is the command that closes the
daemon's listener and binds a fresh one. Name `--addr` or `--token` to move it,
or leave both out to rebind what the config names. The daemon's listener always
takes input, so run `dm web --read-only` when the page must not.

The `U` key, the `web-url` action, opens a floating pane with the URL and its QR
code. The key reads the daemon, not the config, so the floating pane shows what
answers. `esc`, `q` or `U` closes it.

## The token

The token is the whole access model. A tailnet is shared, and a port is
reachable by everything on it. `dm web` prints the URL with the token in `?t=`.
The page trades it for a cookie on the first load. The cookie lasts 400 days, so
bookmark the bare address. A script sends `Authorization: Bearer <token>`
instead.

| place | what it does |
| --- | --- |
| `--token t` | overrides both, and the run keeps it in `web.token` |
| `web-token` in `config.kdl` | pins it, so a bookmark and an installed app survive a restart, a new session directory and a moved state tree |
| `sessions/<name>/web.token` | keeps the generated token between runs; a new session directory starts a new one |

A token that rotated locks the page out. The next `GET /` answers with a field
for the current token, so the phone recovers without the old URL. Every other
request gets a plain refusal, and the daemon logs it.

## The plan tab

The plan is the page's third tab, beside Panes and Box: the chrome stays and the
plan fills its own pane. It is not a page of its own.

| route | what it answers |
| --- | --- |
| `/plan/` | the fleet: one row per unit, in the pane's band order |
| `/plan/<project>/<encounter>/` | one encounter: units by status or as a tree |
| `/plan/<project>/<encounter>/<unit>/` | one unit: report, brief, history, files |

Those routes are still real addresses. Opening one answers the same page with
the plan tab already showing, so a handed link and a reload land on the plan
rather than on the pane list. A link inside the plan switches the view in place
and pushes its address, so the back gesture walks the plan the reader visited.

The tab asks its route for `?frag=1` and swaps the markup the server renders, so
the page holds no template of its own and a plan is drawn one way. The fleet and
an encounter poll every two seconds; a unit is a record and loads once. One scan
answers every reader for two seconds.

The fleet scans the checkouts the session's panes work in, so a plan in another
repo appears without a flag. A unit page names its lane and links that pane's
transcript, `/#panes&pane=w1p2`. A pane that is gone by the time the fleet
answers closes itself.

A link that carries `?t=` pairs the device on any route, not only the index, so
a plan link can be handed to a phone. The plan routes write nothing.

## The page

| part | what it holds |
| --- | --- |
| pane list | every pane with its agent status, message, branch and folder; the panes that want a decision come first |
| message log | the newest entries, and a compose row that posts a key, a state and a message through `msg-post` |
| pane views | one pane in three views, a tap apart |
| action sheet | one large row per command, with a target picker for panes, windows, workspaces, split sites and layout presets |
| screen grid | the active window's panes painted as blocks |

The page keeps one look: one mono face, square corners, bracketed headers, and a
state word in capitals. It has no second skin.

That face is Fira Mono Nerd Font Mono, carried in the binary as two subsets: the
text face, and the Nerd Fonts icons as a fallback the page reaches only for a
glyph the text face lacks. A shell's prompt therefore draws with the same glyphs
the desk's terminal shows, and a page with no icons in it never fetches the
megabyte the icon face costs. `scripts/web-font.sh` builds both from the pinned
nerd-fonts release, and the SIL Open Font License they came under sits beside
them.

| view | what it draws | offered when |
| --- | --- | --- |
| transcript | the agent's session file, reshaped as turns | the pane reported a session |
| activity | the same steps, one row each | the pane reported a session |
| screen | the screen the pane printed | always |

Both harnesses dm ships report a session. pi keeps its JSONL under
`~/.pi/agent/sessions`, and sin keeps its log under the state tree, at
`<state>/sin/sessions/<workspace>/`. The reader picks the format from the file's
first record, so a sin pane opens on its transcript the way a pi pane does. It
resolves the reported path and reads only inside those two trees.

A pane that reported no session, a shell for example, opens on the screen and
offers no other view. That screen is drawn from the record lane while the pane
is on its primary screen: lines arrive with the wrap the pty applied, and the
page joins a soft line and wraps it at its own width, so a long line reads as
one line on a phone. Each row carries the pane's own colours: a record names a
colour by palette slot, and the page paints it with the sixteen ANSI colours it
keeps, so a prompt, a diff or a log keeps the colours the desk showed. A program
that prints without a newline gets one break the page adds itself at 8 KB, so a
single row cannot grow for as long as it prints.
A pane whose program takes the alternate screen gets the read poll instead,
because such a program emits a whole screen per change and the poll is a
fraction of the bytes. Agent prose is markdown. Every view keeps the input row
that types into the pane. A `pic` button uploads a photo to the session's
`uploads/` folder and types its path. One row carries new window, rename and
close pane. While the pane is working or blocked, the header carries `stop`. It
sends Escape through `/api/keys` and declines a waiting question. A pane whose
agent asked a question draws the ask form above its view.

A command that fails paints the daemon's message in the banner. The foot
carries one row that reloads the page. An installed app has no reload button,
and the server sends the page and its script with no cache. That tap is the
whole way a new build arrives. A tile in the grid is a link only when every tile
is at least 44 points each way. A grid too dense for that is a screen snapshot,
and the pane list below it stays the way in.

## The session stream

`GET /api/stream` carries the session stream as server-sent events, behind the
same token as every other `/api` route. It is the stream `dm watch --raw`
prints, not a second view of it. Add `records=1` and it is the stream `dm watch`
prints instead: the record lane.

| event | payload |
| --- | --- |
| `snapshot` | the whole session state |
| `screen` | one pane's starting picture, base64 of its vt snapshot JSON |
| `bytes` | one pane's live output after that screen, base64 |
| `record` | one pane record, the pane's own object as it wrote it |
| `exit` | a pane that died |
| `end` | why the stream stopped |

A record event carries the record's own JSON in `record`, with the pane id on
the frame beside it, so a renderer reads `v`, `t` and the fields without a copy
of the shape. The cell lanes and the record lane are one content mode: a
`records=1` stream carries no `screen` and no `bytes`.

`pane` names the one pane the stream follows. The session arms a record
subscription only for the panes a client asked for, so a page that draws one
pane costs the other panes no emitter.

Every event carries two version fields. `version` is the stream version this
route speaks. `sessionVersion` is the version the session answered, and it is
absent while the session has said nothing. Read them before anything else: a
client refuses a version it does not know and names the one it saw.

When the session answers, the first event is `snapshot` and its `sessionVersion`
matches the snapshot's own version. A screen follows for each pane, then live
bytes, in the order the stream carries them. In record mode a record follows for
each pane instead, so a client that asked for one pane takes the snapshot and
that pane's records.

When the session cannot answer, there is no snapshot. The first and only event
is then `end`, and it carries both fields: `version` is still what this route
speaks, and `sessionVersion` is what the session answered, when it answered
anything. That covers a session with no daemon, where `sessionVersion` is
absent, and a session of a version this build does not speak, where it is the
version that was refused. Read `version` before assuming a snapshot arrived.

The payload is the shape `dm watch --raw` prints, so one decoder serves the CLI
and a browser. Bytes are base64 in JSON.

The route is read only by construction. It subscribes as a viewer with no input
rights, so it never sends a key, a pane size claim or a resize, and
`--read-only` changes nothing about it.

A client that stops reading is dropped rather than waited for. When more than 64
events wait for it, the stream sends one `end` event naming a slow reader, and
the reconnect takes a fresh snapshot and screens. A slow client never stalls the
session.

## Read only mode

`dm web --read-only` refuses every write: pane input, the message log compose
and every action. The daemon answers 403 for each write too, so a control the
page leaves visible cannot act.

| the page hides | the page keeps |
| --- | --- |
| the action sheet | the pane list |
| the pane action row | the message log |
| the send row | the three pane views |
| the compose | the collapse button |
| the `stop` button | the screen grid |

## Push to a phone

Push is a second renderer of the `notify/` entry, beside the desktop pop. The
daemon owns the decision.

| the entry | reaches the phone |
| --- | --- |
| state `blocked` or `error` | yes |
| state `done`, `working` or `note` | no |
| the pane an attached client is looking at | no |

The daemon does the sending, so `dm web` has to be running when a pane changes
state.

The title is the pane and the state. A tap opens the page on that pane. Each
urgent entry costs one request per subscribed device, at most eight, under a 15
second bound. A push service that answers `410 Gone` prunes that subscription.

A browser subscribes only from a secure context, so the page must answer on an
https name. `tailscale serve` terminates that name in front of the loopback
listener, and the tailnet certificate is enough. A plain `http://` tailnet
address cannot subscribe.

iOS ships push only to a home-screen web app, from 16.4 on. Install it once:

1. Delete the old icon. It opens a Safari tab and cannot subscribe.
2. Open the `dm web` URL in Safari, then tap Share and Add to Home Screen.
3. Open dm from the new icon, which runs standalone and may notify.
4. Tap `notify` in the page header and allow notifications.

| the button reads | what it means |
| --- | --- |
| `on` | the device holds a stored subscription; a tap turns it off |
| `off` | the device holds no subscription; a tap turns it on |
| `denied` | permission was refused in the browser's site settings; re-enable it there |
| `unsupported` | the browser has no push at all |

## The two files

| file | what it holds |
| --- | --- |
| `sessions/<name>/webpush.json` | the subscriptions, one entry per device |
| `sessions/<name>/webpush.key` | the VAPID key pair, mode 0600 |

`webpush.key` signs every push. Deleting it revokes every device at once, so tap
`notify` on each device again afterwards.

## Where the rest is

- [Message log](message-log.md) explains the `notify/` entries. [Config](config.md)
  carries `web-addr`, `web-token` and `web-auto`.
- [Asks](asks.md) explains the ask form, and [Status](status.md) the push state.
- `dm man` carries the `dm web` flags, and `dm llms` carries the same page.
