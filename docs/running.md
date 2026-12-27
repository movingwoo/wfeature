# Running wfeature

The desktop download runs a Go server and opens the browser player. Choose
[personal mode](#the-local-server) for your own games or [shared hosting](#shared-hosting)
for a read-only library and per-account saves. The [mobile apps](mobile.md)
run the personal server on the phone. The [CLI](cli.md) is for development
and diagnostics.

Building the server or CLI from source requires Go 1.26 or later. The server
embeds the web client. Node is used for browser-client tests.

## What is actually portable

**Supporting an operating system means running the server on it.** A release
is the server binary for an OS, a folder to drop games into, and a browser; the
client is a PWA and does not depend on which OS serves it.

The Go code cross-compiles and vets clean for the five release targets in the
`Makefile`'s `DIST_PLATFORMS` (`darwin/arm64`, `darwin/amd64`, `linux/amd64`,
`linux/arm64`, `windows/amd64`) and for the phone builds, `android/arm64` and
`ios/arm64`. Its `syscall` use is confined to file locks behind per-OS build
files (`internal/backend/save_lock_unix.go`, `save_lock_windows.go`, and
`save_lock_other.go` for a system with no known lock), error classification,
the signals that stop the server (`SIGTERM`, and `SIGHUP` from a closed terminal
window unless the server was started ignoring it; `SIGPIPE` is ignored) and the launcher's look at whether a stopped
server's process is still running (`internal/launcher/process_*.go`). It has no hardcoded `/tmp` and no hand-built path separators: every
path goes through `filepath.Join`, and save keys that cross the Host boundary
are slash-separated names normalized on both sides. The one `exec.Command` in a
shipped binary is `internal/launcher`'s, which opens a browser; the developer
tools under `internal/tools` also run subprocesses.

A phone runs the same server rather than a port of it; what each app does with
it, and what iOS forbids that Android allows, is in [`mobile.md`](mobile.md).

The server (`cmd/server`) carries the client files inside the binary, so
nothing about it is shell- or runtime-specific. Every setting is a flag, which
behaves the same in PowerShell, where a `VAR=value command` prefix does not
exist.

**The `Makefile` and the `*.sh` helpers are not portable** — the `Makefile` is
POSIX shell. Windows does not need them: every target is one or two commands,
listed below.

## The local server

```sh
# Ubuntu and macOS
make serve                       # debug profile, in the foreground
make serve-release               # release profile, in the foreground

./build.sh                       # build both binaries for a profile
./start.sh                       # start the server in the background
./status.sh                      # what is running, on which port
./stop.sh                        # stop it again
```

```powershell
# Windows PowerShell — what `make serve` does, spelled out
go run -tags debug .\cmd\server
```

Open `http://127.0.0.1:11541` locally, or use the [HTTPS address](#from-a-phone-over-https)
from another device. **Personal mode has no login and binds every interface
by default.** Anyone who can reach the server can list games, read and write
saves, upload games and remove uploads. Use `-addr 127.0.0.1:11541` to restrict
the listener to this machine.

A browser page on another site is a different caller from the network: it
can send a POST to `127.0.0.1` without asking anyone first. So every request
that changes something — any method but `GET` and `HEAD` — is refused with 403
when it carries an `Origin` whose host is not the `Host` it arrived on, the
rule the session WebSocket already keeps. A request with no `Origin` (`stop`,
curl, a script) is answered as before, and the page's own requests carry its
own origin, by address, by name, in the phone apps and behind a proxy that
passes `Host` through ([below](#behind-a-reverse-proxy-on-a-unix-socket)).
**DNS rebinding is not covered**: a page whose own name is made to resolve to
this machine sends an `Origin` and a `Host` that agree. A list of accepted
`Host` names would close that, and would also refuse every name a person
reaches the server by that the server cannot know — a `.local` name, a
router's name for the machine, a proxy's — so there is none; keep the server
off networks and browsers you do not trust, or bind it to loopback.

A page opened by the machine's address over plain
HTTP is not a secure context, so the browser gives it no game controller,
registers no service worker, and plays the music without an AudioWorklet;
`127.0.0.1`, the phone apps, the server's own [HTTPS port](#from-a-phone-over-https)
and an HTTPS proxy are secure contexts.

The game runs **on the server**, and the page draws the frames it sends; see
[`session.md`](session.md). There is nothing to build for the browser.

Command-line flags take precedence over environment variables.

| Flag | Default | Environment | Purpose |
|---|---|---|---|
| `-addr` | `:11541` | `WFEATURE_ADDR` | Listen on a TCP address or a [Unix socket](#behind-a-reverse-proxy-on-a-unix-socket) such as `unix:/path/to.sock`. |
| `-https` | `auto` | `WFEATURE_HTTPS_ADDR` | Use a port on the HTTP host, a separate `host:port`, or `off`. On a network address, `auto` adds 100 to the HTTP port. It skips loopback and Unix sockets. |
| `-tls` | `<data>/tls` | `WFEATURE_TLS_ROOT` | Store the self-signed certificate and key. |
| `-multi` | off | — | Enable [shared hosting](#shared-hosting) with accounts and a read-only game library. |
| `-bind-personal-saves` | unset | — | With `-multi`, give one registered login ID direct use of the personal save tree and exit. |
| `-web` | `web` | `WFEATURE_WEB_ROOT` | Serve client files from this directory or use the embedded copy if absent. |
| `-games` | `<data>/games` | `WFEATURE_GAME_ROOT` | Read the library, optionally grouped one directory deep. |
| `-ext` | `<data>/ext` | `WFEATURE_ADDED_ROOT` | Store uploads in personal mode. |
| `-saves` | `<data>/savedata/<profile>/ktf` | `WFEATURE_SAVE_ROOT` | Set the KTF save directory. The other platforms use sibling directories. |
| `-logs` | `<data>/logs` | `WFEATURE_LOG_ROOT` | Write debug reports here. |
| `-number` | `01000000000` | `WFEATURE_PHONE_NUMBER` | Set the handset's subscriber number to 1–11 digits. |
| `-open` | off | `WFEATURE_OPEN` | Open the page in a browser. Any nonempty environment value enables this. |
| `-version` | off | — | Print `wfeature-server <version> (<profile>)` to stdout and exit. |

`<data>` is `var` when the working directory has a `var/` directory, otherwise
the executable's own directory when a `games/` directory sits beside it, and
otherwise `var` ([A release build](#a-release-build)). The startup log names
the choice as `data=var/` or `data="beside the executable"`, together with the
client source (`client=web` or `client=embedded`) and each root.

When `WFEATURE_ADDR` is unset, `WFEATURE_HOST` and
`WFEATURE_PORT` compose the default address. `WFEATURE_PORT` is also the
default port of `status` and `stop`. `WFEATURE_HTTPS_PORT` names the HTTPS port
when `WFEATURE_HTTPS_ADDR` does not.

`-number` is the only setting that changes what a game sees rather than where
it lives. One title treats any number of five digits or more as a subscriber it
can bill and then asks to download data its own archive already carries; a
shorter number such as `-number 9999` lets it start. Another title needs the
full-length default for the certificate it checks, so the value is a choice
rather than a better answer; [`network.md`](network.md) has both sides. The CLI
reads the same `WFEATURE_PHONE_NUMBER`. Supplying a number explicitly, even
the default value, selects the original handset check in recognized SKT
license readers and one LGT save reader. A mismatching record can reach the game's own
refusal screen. [Offline authentication](authentication.md)

The build profile served is **the binary that is running**, not a flag: a
server built with `-tags debug` collects the full diagnostics and writes to the
debug save tree. One process cannot serve the other profile, which keeps a
debug session from moving a release session's progress. Every HTTP route the
server answers is listed in [`web/README.md`](../web/README.md#server).

### Shared hosting

The desktop executable selects its mode at startup. Its normal launch and the
mobile apps open the personal picker directly. To host registered players, run
the same executable behind an HTTPS access gate. For example, bind the shared
listener to loopback and forward the gate to that address.

```sh
./wfeature-server -multi -addr 127.0.0.1:12541 -https off
```

Pass `-multi` on each hosted restart. In the extracted directory use
`./start.sh -multi` on Linux, `./start.command -multi` on macOS, or
`.\start.bat -multi` in Windows PowerShell. With the default ports these
launchers open the built-in HTTPS listener. Give a personal server running
beside it another listener. Apply
the upstream access check to the entire site, including registration and the
WebSocket upgrade. Forward the original Host, set `X-Forwarded-Proto: https`
on a local proxy that terminates TLS, and set `X-Forwarded-For` so forwarded
traffic cannot use local shutdown. The built-in HTTPS listener can also
terminate TLS. Keep `/api/status` available to local launchers.
With `-open`, the shared launcher opens the bound HTTPS address. When the
proxy provides the only HTTPS listener, the launcher prints a reminder to
open the proxy's HTTPS URL.
[Reverse proxy configuration](#behind-a-reverse-proxy-on-a-unix-socket)

New login IDs use 3–20 Unicode letters, decimal digits, underscores or
hyphens and are case-sensitive. New passwords use 8–32 Unicode characters
and must contain a non-whitespace character. Spaces count and are preserved.
The limits count Unicode code points. Existing players can sign in with their
original credentials and use their original ID for save binding.
For each new account, the server derives a 32-byte password hash using a random
16-byte salt and 600,000 rounds of PBKDF2-HMAC-SHA256. SQLite stores the
algorithm, iteration count, salt and hash.

The server tracks consecutive login failures for each case-sensitive ID,
including unregistered IDs. The first four failures return HTTP 401 with the
same message. The fifth starts a 30-second wait. Each failed password check
after a wait increases the next wait to 1, 2, 4, 8 and then at most 15 minutes.
The failure that starts a wait and requests during it return HTTP 429 with
the remaining seconds rounded up in `Retry-After`. Requests during a wait
leave its deadline in place. A successful login or 30 minutes since the last
counted failure resets the count.

Each device receives a separate 30-day login. The page hides the game during
an account lookup outage and retries. An interrupted logout keeps the page
locked across reloads and offers a retry until the server acknowledges revocation.
Logging out or reaching that login's expiry disconnects its sockets. A server
using the same database checks the login before each game command and polls
idle sockets every five seconds. Another device signed in to the same account
can resume the game. Each account has one
game slot. A parked game keeps its ordinary saves claimed for five minutes, then
closes even if the server receives no requests. Shared hosting serves the
operator's archives in the library root and its immediate groups read-only.
For shared hosting, use relative symlinks for groups and archives. Every link
target must resolve inside the library. Replace absolute links with relative
ones before switching modes, even when they already point inside the library.
Page uploads and removals belong to the personal
host. [Session control](session.md#retention-and-control)

| Shared route | Behavior |
| --- | --- |
| `GET /api/account` | Returns `{"user":null}` when signed out, or a user with immutable `id` and chosen `login`. |
| `POST /api/register`, `POST /api/login` | Accept a JSON object with `id` and `password`, then set a Secure, HttpOnly, SameSite=Lax login cookie. |
| `POST /api/logout` | Revokes the current login and clears its cookie. |
| `/games.json`, `/games/`, `/api/session`, `/api/saves/`, `/api/savepack` and its preview and recovery routes, enabled `/api/debug-log` | Require a valid login. Save and checkpoint operations use the authenticated account's tree. |

The authenticated game list remains `no-store`. Lists of at least 1 KiB
vary by `Accept-Encoding` and use gzip when accepted.

Account changes require HTTPS. The browser rejects redirects when submitting
a password for login or registration. When a browser sends an origin, its
scheme, hostname and effective port must match the public HTTPS address. A
local TLS proxy must preserve the port in the Host header for non-default ports.

Shared startup creates or opens `accounts.sqlite` in the installation data
root. On macOS and Linux, the resolved path to `accounts.sqlite` can use up
to 504 bytes, including the filename. Choose a shorter installation path if
startup reports this limit. The `modernc.org/sqlite` driver stores accounts,
sessions and login failure counts in this file. Servers sharing it enforce
the same retry deadline across processes, restarts and changes of device.
An unreadable database stops shared startup.
With the default paths, each account starts with empty ordinary saves and
quick slots under `savedata/<profile>/users/<user_id>/<platform>/`. A custom
`-saves` supplies the KTF directory name within that account tree and its
parent supplies the base. If that directory is itself named `users`, the
private trees occupy the sibling `.wfeature-users`. On Unix, shared startup
creates the per-account root with mode `0700` and removes group and other
permissions from an existing per-account root. Startup stops if the filesystem
cannot enforce those permissions. The configured directory must have a parent
for these sibling trees. Shared startup checks the resolved public web,
archive and save directories for overlap and requires the database to be
outside those trees. Keep the TLS private key (`key.pem` in `-tls`)
outside the public web and save trees, including when a proxy terminates TLS.
Startup checks both the key's resolved target and its renewal location.
Personal save roots and the per-account save root must also be disjoint.
Existing directories are compared by filesystem
identity. For directories yet to be created, choose names distinct under
case folding and Unicode normalization. A dangling link in a configured path
stops startup before SQLite opens. Keep targets of manually linked owner
directories in private save storage. Back up SQLite and the complete save
and added-games trees together while the servers are stopped.

To share existing personal progress with **one** account, register that login,
stop the games in both modes and back up the entire personal save tree,
including quick slots. From that installation, run the local setup once.

```sh
./wfeature-server -multi -bind-personal-saves 'player'
```

Use the same `-saves` value in both modes. The chosen
immutable account ID uses those personal files directly. A binding does
not merge files from the account's previous tree. Repeating setup for
the same account is safe. The other accounts keep independent trees. On a
filesystem with only process-local save claims, use the bound tree in one
server at a time. To copy ordinary progress into an independent account,
export a `.wfs` backup and import it after logging in as that account.

### From a phone over HTTPS

A phone or another computer on the same network can open
`https://<the machine's address>:11641` as well as the plain address. The
server presents a certificate it made itself, so the browser warns once — in
Chrome and Edge "Advanced", then the link marked unsafe; in Firefox "Advanced",
then "Accept the Risk and Continue"; in Safari "Show Details", then "visit this
website", which on a Mac can go on to a confirmation and the account password —
and after that the page is a secure context: the music plays in an
AudioWorklet, as on the machine itself and in the phone apps, and a game
controller works. The machine itself needs none of this: a browser treats
`http://127.0.0.1:11541` as secure already.
Chrome still registers no service worker for a page whose certificate it was
told to accept, so the page cannot be installed or opened offline there.

The certificate is made at the first start, kept in `<data>/tls` (`-tls`) and
served again, because each new one is a new warning on every phone. It names
`localhost`, the machine's host name and every address of its interfaces, lasts
800 days (Apple's platforms refuse longer) and is made again a month before it
ends, or when `localhost` or an address a person opens is not on it: loopback,
the address printed for another device, and one given to `-https`. The new one
keeps the old names and addresses, so a machine that moves between two networks
settles on one, whatever host name each network gives it. The address printed
for another device is the one the machine's route out leaves by, so a virtual
adapter's (WSL's, Hyper-V's) is not printed, and neither is a VPN tunnel's
where the system reports the tunnel as point-to-point, as macOS and Linux do.
Windows reports only its PPP and tunnel-type adapters so: a VPN that takes the
whole route through another kind of adapter has its address printed, and the
one to open from a phone is then the machine's Wi-Fi or Ethernet address. An
address the system replaces on its own, a temporary IPv6 one or a virtual
adapter's, makes no new certificate, and neither does a host name; a browser
that opens one the certificate does not name is warned for it once. On a
network with IPv6 alone the printed address can itself be a temporary one, and
each day's makes a new certificate. A `-https` address the machine does not
have stops the start before the certificate is looked at, and changes nothing.
Its key is the file `key.pem`, readable by its owner only. Deleting the folder
makes a new certificate at the next start, and every browser that accepted the
old one warns again.

`auto` gives no HTTPS listener to `-addr 127.0.0.1:…` or a socket, which are
the machine itself or a proxy's to secure, and one it cannot open is left out
with a warning in the log while plain HTTP goes on. Moving the plain port with
`-addr :11542` moves the automatic HTTPS one to `:11642`. `-https 11700` puts it
on that port, `-https 192.168.0.5:11700` on that address, `-https off` turns it
off; a port or address given is required, and a server that cannot open it
does not start. Plain HTTP that reaches the HTTPS port — a phone's browser
puts `http://` in front of `192.168.0.60:11641` typed without a scheme — is
redirected to the same address over HTTPS (`302`, or `307` for a method other
than GET and HEAD), where the standard library would answer `400` and an
English line. The redirect is temporary: a browser keeps a permanent one with
no end, and would go on taking that address to HTTPS after HTTPS was turned off
or moved. The redirect names the port the request reached, wherever
`-addr`, `-https` or `WFEATURE_HTTPS_PORT` put it; an address typed without a
port (`-https 80`) keeps that port rather than becoming 443. The startup log
names where both listen (`url=http://[::]:11541 https=https://[::]:11641`)
and, on the next line, the addresses another device on the same network opens
(`open from another device on the same network`); `status` names the HTTPS one
too:

```text
wfeature server is running.
  address    http://127.0.0.1:11541
  other host http://192.168.0.60:11541
  https      https://192.168.0.60:11641
```

### Moving the page's settings

The page keeps its settings in the browser, and a browser keeps them apart
per address: the same phone at `http://…:11541` and `https://…:11641`, or at
two names of one machine, has two sets. **백업**, the divider under the game
picker's add and delete buttons, opens the saves of the chosen game and these
settings below it; its settings
**내보내기** and **가져오기** carry them as one JSON file
(`wfeature-settings.json`, `format: "wfeature-settings"`, `version: 1`):
the keypad's type and arrangement, the keyboard's and the game controller's
keys, the two volumes, picture against sound (`🎬 사운드 싱크`), the picture
filter, the screen and speed of each game, vibration and fullscreen
(`web/settings-file.js` lists the keys). The token that
takes a parked game back, the last game picked, whether a keyboard or a
controller has been used here and the copy of a damaged keypad record stay in
the browser that has them.

An import asks first, writes the file's settings over this browser's, leaves
those the file does not hold, and opens the page again, which is when every
setting is read. It reads only setting keys with string values of bounded size
from a file of at most 1 MiB, refuses a newer version, and refuses a `.wfs`
save backup, saying it is a game's save backup. A game's saves are not settings:
they are on the server and travel from the game picker, one game at a time.

### Adding a game from the page, and taking it back off

These actions are available on personal servers and in the phone apps.
In shared mode the operator manages the files under `-games`. The server
leaves `-ext` out of the picker and skips the startup move described below.

`POST /api/games?name=<file name>` writes one archive into the added root, and
the picker's **＋ 게임 추가** button calls it. The name is percent-encoded in the
query rather than carried in a header, because these names are Korean and a
header value is Latin-1. The route exists for a device with no reachable
folder: on Android since 11 a file manager cannot open the directory an app
keeps its files in.

The name is **refused rather than repaired**: a separator, a climb, a leading
dot or an extension other than `.zip` or `.jar` is answered with a sentence the
page shows, because a name that needs repairing is a request to write somewhere
else. The bytes are not examined — the platform is read from the content when
the archive is loaded — so the archive lands in the added root with no
platform directory. The write is atomic (a temporary file beside the target,
then a rename), so re-uploading a corrected archive never leaves a truncated
file. Uploads are bounded at 32 MiB; the largest archives of the era are a few
megabytes.

**Which root a game is in decides whether the page may delete it.** The library
is `var/games`, grouped by whatever directories its owner made; page uploads
land in `var/ext`. `DELETE /api/games?game=<picker path>` removes one archive
from `var/ext` and refuses everything else with a sentence the page shows —
including what in `var/ext` is not an archive the upload could have written,
such as the `.adopted` marker or an upload still in progress.
`games.json` marks those entries `"added": true` with an `ext/` path, and the
picker lists them under 추가한 게임, the only entries on which **게임 삭제** is
enabled.

The location is the record by design. An archive the page wrote and one a
person dropped into the library are the same bytes, and `games.json` is a
directory read every time; a registry kept beside it could drift from the disk,
and the location of a file cannot. A reserved directory inside `var/games` would
take a name out of the owner's own group names.

- A game that is playing when its archive is deleted **keeps playing**: the
  archive is read once at the start, and a parked session holds the game
  itself.
- Removing a game **does not touch its saves.** A save is keyed by what is
  inside the archive, so adding the same file again lands on the same progress.
  The save routes work on `ext/` paths as they do on library ones.
- **The page asks its own question before deleting.** `window.confirm` in the
  Android app is decided by the app's `WebChromeClient` (which the file picker
  behind ＋ 게임 추가 requires), where it can answer "no" with nothing on screen.
  `web/confirm.js` puts the dialog in the page so the question and answer are
  the same everywhere; the restart button uses it too.

Deleting matters for the same reason adding does: on Android, without it the
only way to clear a game is to clear the app's data and lose every save.

**First personal launch.** Older versions kept uploads directly under
`games/`. When `ext/.adopted` is absent, `AdoptLooseGames` moves loose
`.zip` and `.jar` files from `games/` into `ext/`, even on a fresh install.
It leaves group directories in place and never overwrites an existing file.
A successful pass writes the marker. An unfinished pass retries on the next
personal start. To keep manually managed games available in both modes,
put them in a group such as `games/ktf/` before the first start.

### Starting and stopping it in the background

`make serve` holds the terminal and Ctrl-C ends it, which suits watching a log.
`make serve` and `go run` compile the server into a temporary executable and
run it as a **child**, so killing the `go run` process leaves the child holding
the port — the usual cause of a busy port with no visible owner. The scripts
below avoid that:

```sh
./build.sh [debug|release]                 # `make debug server` or `make release server-release`
./start.sh [debug|release] [server args…]  # background; prints where it is
./status.sh [port]                         # what is running, on which port
./stop.sh [port]                           # stops it again
```

**A bare `build.sh` or `start.sh` means the release profile**, the build a
machine is left running; `make serve` still means debug. Both profiles can run
at once on different ports.

- `build.sh` reports only the CLI and server binaries it builds; other
  executables in the output directory are not build profiles.
- `start.sh` builds the profile on every start — a binary older than a pulled
  checkout serves its new `web/` with `{{key}}` in place of the phrases it does
  not know — and Go leaves an up-to-date binary as it is, in about a third of a
  second here. Go is what knows every input: a list of directories to compare
  dates against missed the fonts the binary embeds, the Makefile's flags and a
  file a pull deleted. Without Go a binary that is there runs as it was built.
  It starts the server in the background with its log in
  `var/run/server-<profile>.log` (truncated on each start), waits for the
  server to log its address, and prints what `status` reports. A server that
  exits at once has its log printed and `start.sh` exits 1. Arguments after
  the profile go to the server; a first argument starting with `-` keeps the
  release profile. There is no pid file.
- `status.sh` and `stop.sh` run `wfeature-server status` and
  `wfeature-server stop` from whichever of `build/release` and `build/debug` is
  built, falling back to `go run ./cmd/server`. Both take a port and nothing
  else (`-port N` or a bare number; default 11541 or `WFEATURE_PORT`): **the
  server is asked what it is** rather than looked up in a process list, so a
  stranger holding the port is reported and left alone, and `go run`'s
  executable in the build cache is recognised like any other.

A stop asks the server to stop itself, which drains as Ctrl-C does: it finishes
a save in flight and closes every game, including one whose page is still
connected, so what a title wrote reaches the save folder before the process
ends. `stop` reports the server stopped once the process it named has exited,
not when its port goes quiet: the drain closes the listener first and closes
the games after, so a `start` that followed a quiet port could run beside a
server still holding their save folders. It waits past the server's own drain
deadline, which outlasts a title's round and its ending (the numbers, and the
bounds they come from, are in [`session.md`](session.md#stopping-bounds)). Only
a server that does not answer is signalled, and only one that ignores the
signal is forced; a forced stop closes nothing. All output of `status` and
`stop` is English.

<a id="stopping-a-server"></a>

Closing the window a server runs in is the other way a player stops it. On
macOS and Linux that hangs up its terminal: the server receives `SIGHUP` and
drains as on Ctrl-C. A server started with the hangup ignored — `nohup
./start.sh &` over SSH, so that it outlives the login — keeps it ignored and
stays up. **Windows ends the process about five seconds after its console
window closes**, whatever the drain is doing: the server is told (Go delivers
the closing console as `SIGTERM`) and drains, but a game whose ending, or the
round before it, takes longer loses what it had not stored. Ctrl-C in the
window, or `stop.bat`, waits for the drain.

### /api/status

The server answers `GET /api/status` with what it is:

```json
{"server":"wfeature","profile":"debug","version":"dev","pid":4242,"https_port":11641}
```

`https_port` is the port the same server serves HTTPS on, and is left out when
it serves none.

The profile cannot be read from outside the process any other way: two servers
on two ports look alike, and the executable's path says nothing when it was
started with `go run` or renamed into a release archive. `status` and `stop`
use the answer to name the profile, to tell this server from a stranger before
anything is stopped, and to know which process to signal if the graceful stop
fails; `status` also prints the HTTPS address from `https_port`. The version is
the one a release build stamps (`make dist` and the phone builds stamp the
release's, the CI smoke job `ci`), and `dev` in every other build.

### /api/shutdown

`POST /api/shutdown` stops the server the way Ctrl-C does: it stops
accepting, answers `{"stopping":true}` with 202, finishes what is in flight,
closes the games it holds, and exits. **Only a caller on this machine may use
it**, because the server binds every interface and a stop anyone on the network
could send would end someone's game from the next room. A request from
elsewhere is refused with 403 and logged.

A reverse proxy on the same machine forwards every visitor from here — over the
[Unix socket](#behind-a-reverse-proxy-on-a-unix-socket) or over loopback — so a
request carrying `Forwarded`, `X-Forwarded-For` or `X-Real-IP` is refused as
well, whatever peer handed it over. That holds only if the proxy sets one of
them: Caddy does by default, and the nginx block below sets it explicitly.

The route replaces finding the process behind a port from outside, which took a
different tool on every operating system (`lsof`, `ss`, `fuser`, `netstat`)
and could not tell this server from a stranger. One implementation in
`internal/launcher` now behaves the same everywhere, and Windows gets the same
graceful stop rather than a `taskkill`.

A checkout has no Windows equivalent of these scripts; the PowerShell block
above and Ctrl-C in its window are the procedure there (closing the window cuts
the drain short; see [above](#stopping-a-server)). A release archive carries
`start`, `stop`, `status` and `update` for all three systems (see
[`packaging/README.md`](../packaging/README.md)).

### Behind a reverse proxy, on a Unix socket

`-addr unix:/run/wfeature/wfeature.sock` listens on a socket file instead of a
port, for one arrangement: a reverse proxy in front, terminating TLS and
forwarding to a path, so the server itself is never on the network. The same
string works through `WFEATURE_ADDR`. Nothing above the listener knows which it
got — the page, the save API and the session WebSocket are the same either way.

**The proxy must pass the browser's `Host` through.** The WebSocket handshake
and every route that changes something refuse an `Origin` whose host is not
the host the request arrived on, which stops any page on the internet from
opening a session or writing a save on someone's machine. A
proxy that rewrites `Host` to `localhost` while the browser sends
`Origin: https://games.example.com` fails that check, and the page loads but
never starts a game. nginx needs it spelled out; Caddy does it by default.

```nginx
location / {
    proxy_pass http://unix:/run/wfeature/wfeature.sock;
    proxy_set_header Host $http_host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;  # keeps /api/shutdown local
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;      # the session is a WebSocket
    proxy_set_header Connection "upgrade";
    proxy_read_timeout 1h;                       # a parked game outlives an idle socket
}
```

```caddy
games.example.com {
    reverse_proxy unix//run/wfeature/wfeature.sock
}
```

**The socket is created 0660**, so the proxy reaches it through the group rather
than by being world-writable. Run the server under a group the proxy is in,
which is what `Group=` is for:

```ini
[Service]
ExecStart=/opt/wfeature/wfeature-server -addr unix:/run/wfeature/wfeature.sock
User=wfeature
Group=www-data
RuntimeDirectory=wfeature
Restart=on-failure
```

`RuntimeDirectory=` makes systemd create and remove `/run/wfeature` for the
service, so the socket lives somewhere the service owns rather than in `/tmp`.

A socket file left by a kill or a power cut does not block the next start.
Binding onto one fails with "address already in use", which looks like a port
conflict, so the server connects to it first and removes it only when nothing
answers. **A socket a live server is serving is never removed**: a second
server fails with `a server is already serving this socket`, and a path that
exists but is not a socket fails with `the path exists and is not a socket`. A
clean stop removes the file.

**`start.sh`, `stop.sh` and `status.sh` work on a port only**; neither they nor
the stop route reach a socket path. That is deliberate: a deployment behind a
reverse proxy has a service manager, and the unit above is everything those
scripts would do. To ask a socket server what it is:

```sh
curl --unix-socket /run/wfeature/wfeature.sock http://localhost/api/status
```

## A release build

`make server` and `make server-release` write `build/<profile>/wfeature-server`;
`make debug` and `make release` write the CLI as `build/<profile>/wfeature`.
The server binary is the whole deliverable: it carries the page, the scripts
and the styles, and needs only a `games/` directory beside it.

```text
wfeature-server            desktop server with the embedded player
games/ktf/<game>.zip       what to play
ext/<game>.zip             what the page added, and what it may delete
savedata/<profile>/...     ordinary saves, quick slots and recovery copies
accounts.sqlite            accounts and logins, created in shared mode
logs/                      debug reports only
tls/                       the HTTPS certificate, made at the first start
```

When the working directory has no `var/`, the server reads and writes the
directory the executable sits in — provided a `games/` directory is beside it —
so a copy dropped anywhere with a `games/` folder works without flags. A
checkout keeps using `var/`.

```sh
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o wfeature-server.exe ./cmd/server
GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o wfeature-server     ./cmd/server
```

**Every build is profile-guided, including the two above and
`go run ./cmd/server`.** `cmd/server/default.pgo` and `cmd/cli/default.pgo` are
committed profiles of real game runs, and `go build` reads a `default.pgo`
beside a main package without a flag, so no build path can miss it. It was
worth about 12% of a session's host time when measured and changes nothing a
guest can see. `make pgo` regenerates it from local archives named by the
Makefile's `PGO_*` variables; [`armcore.md`](armcore.md#profile-guided-build)
describes the runs and
[`history/armcore.md`](history/armcore.md#implementation-the-host-profiles-next-answer-was-a-build-flag-and-it-was-12)
has the measurements.

## The release archives

`make dist` writes what a user downloads: one archive per entry of
`DIST_PLATFORMS` under `build/dist`, each holding the release server, its four
launchers (`start`, `stop`, `status`, `update`), the notices and an empty `games/` tree,
then writes `SHA256SUMS` (`make checksums`). The version is stamped into the
binary (`-X main.version`) and the archive names. Pass the intended version
without the leading `v` to override the Makefile default. A tag build takes
the version from the tag. The following example uses the workflow's dry-run
version.

```sh
make dist VERSION=0.0.0-dev
```

```text
wfeature-<version>-darwin-arm64.tar.gz     wfeature-<version>-windows-amd64.zip
wfeature-<version>-darwin-amd64.tar.gz     wfeature-<version>-linux-amd64.tar.gz
                                           wfeature-<version>-linux-arm64.tar.gz
SHA256SUMS                                 checksums for everything beside it
```

```text
wfeature-server[.exe]      the release binary stamped with the version
start, stop, status, update  launchers ending in .command, .sh or .bat
README.txt                 Korean, for the person who downloaded it
LICENSE.txt, THIRD-PARTY-NOTICES.md
games/{ktf,lgt,skt}/       empty, plus a README naming what goes where
```

Windows gets a `.zip` because Explorer opens it without a tool, and its text is
converted while staged: CRLF throughout, plus a UTF-8 BOM on the two Korean
READMEs so an editor cannot guess CP949; the `.bat` files stay ASCII without a
BOM, because `cmd.exe` would echo one. The `.tar.gz` archives are written with
`COPYFILE_DISABLE=1` so macOS adds no `._` files.

The empty `games/` tree is what makes `dataRoot` choose the extracted folder;
without it the server would write saves into whatever directory the launcher
started from. The sources for everything but the binary are in
[`packaging/`](../packaging/README.md), which also explains why a launcher
exists rather than a bare binary.

The phone builds are the other two files. `make mobile` (`mobile-android` and
`mobile-ios`) writes `wfeature-<version>-android-arm64.apk` and
`wfeature-<version>-ios-arm64.ipa` into the same directory and rewrites
`SHA256SUMS` over everything there, so a release lists seven files. They are a
separate command because each needs a toolchain the desktop build does not — an
Android SDK, and Xcode — and a machine with neither must still be able to build
the desktop archives. See [`mobile.md`](mobile.md).

`-version` prints what a user is running (`wfeature-server 0.1.0 (release)`),
and the startup log carries it too; a checkout reports `dev`. The version goes
to stdout and the log to stderr, so `wfeature-server -version | …` reads only
the answer, which the smoke job and version reports depend on.

**A pushed tag publishes them.** `.github/workflows/release.yml` runs on a tag
matching `v*`. It calls `checks.yml`, the gate every pull request and every
push to `main` runs (see
[What was verified, and where](#what-was-verified-and-where)), and at the same
time builds on three machines and starts both apps on three more:

| job | machine | what it does |
|---|---|---|
| `desktop` | Ubuntu | the five archives, `make dist` with `CGO_ENABLED=0` |
| `android` | Ubuntu | the APK, `make mobile-android` |
| `ios` | macOS | the IPA, `make mobile-ios` |
| `android-lifecycle` | Ubuntu | an x86_64 build of the app on an Android 16 emulator, [`android-lifecycle.mjs`](testing.md#the-android-apps-lifecycle-on-an-emulator) |
| `ios-simulator` | macOS, twice | the app in the newest simulator runtime, [`ios-gamepad.mjs` and `ios-lifecycle.mjs`](testing.md#the-ios-app-on-a-simulator), one per runner |

The split follows the runners: the Android SDK is on the Linux runner and Xcode
is on the macOS one, and no runner has both. A `publish` job waits for all of
them and the checks, gathers the seven files, runs `make checksums` over all of
them, runs `make dist-check DISTCHECK_FLAGS=-phones`, and creates the GitHub
release. **A failure in any build, check or app run publishes nothing**; a
release missing its APK is the failure this shape prevents. The builds do not
wait for the checks, because only the publish job needs both. The two app runs
keep what their scripts wrote under `var/acceptance/` as the run's
`android-lifecycle`, `ios-gamepad` and `ios-lifecycle` artifacts for a week.

The Android run cannot use the APK that ships. A hosted runner accelerates only
an x86_64 emulator, on Linux with KVM, and the release APK carries an arm64
server, so the job builds its own with `ANDROID_ABI=x86_64` and a throwaway key.
Go links `android/amd64` only through the platform's C linker, so that build
borrows the NDK's clang; no C is compiled. Everything but the server binary's
architecture is the release's. The arm64 server that ships is cross-compiled
and never started in CI. The first releases built
the five archives in CI and uploaded the phone builds by hand afterwards, a step
that was forgotten once; `-phones` is the check that now refuses a set without
them.

- **The version is the tag.** `v0.2.0` builds `0.2.0`, stamps it into
  `-version` and names the archives after it.
- **A tag with a suffix publishes as a pre-release** (`v0.4.0-pre`,
  `v0.5.0-rc1`; `v0.4.0` is not). Every release carries the same seven files.
- **The notes are that version's section of [`CHANGELOG.md`](../CHANGELOG.md)**,
  found by the tag's number with any suffix removed, so `v0.4.0-pre` and
  `v0.4.0` read the same section. A version with no section fails the release
  instead of publishing empty notes. Each group inside a version is a
  `<details>` block whose `<summary>` is the group name, so the file and the
  release page open folded; keep a blank line after `<summary>` and before
  `</details>`, or the list inside shows as raw Markdown. The `## <version>`
  line stays outside every block, because that line is what the notes step
  looks for.
- **The title is `W-Feature <tag>`**, because a release page shows the title
  above the notes and the tag alone does not say what it is a version of.
- **The `android` job needs the signing key**, `ANDROID_KEYSTORE_BASE64`, a
  repository secret holding `mobile/android/debug.keystore`. Without it the job
  fails rather than letting `build.sh` make a fresh key, because a new key each
  release is an app no phone can update onto. The `android` and `ios` jobs check
  out the full history, because the APK's `versionCode` and the bundle build
  number are the commit count and a shallow checkout counts one.
- **The IPA is unsigned on purpose**: whoever installs it re-signs it with their
  own Apple ID.
- **Running the workflow from the Actions tab** (input `version`, default
  `0.0.0-dev`) builds and checks everything and publishes nothing; the files are
  kept as a run artifact named `wfeature-<version>`, which is how packaging is
  tried before a version number is spent.

The workflow adds nothing to an archive — it runs the same `make dist` and
`make mobile` — so a release can be built and published by hand if it is ever
unavailable.

The archives are unsigned on macOS and Windows, so a first run is refused until
the user overrides Gatekeeper's "unidentified developer" or SmartScreen's
banner. Each `README.txt` says how, and the macOS launcher clears the quarantine
flag from the rest of the folder, which the binary cannot do for itself.

## Updating a desktop installation

Save progress and stop all servers running from the extracted folder, including
shared servers. Run `update.bat` on Windows, `update.command` on macOS or
`./update.sh` on Linux. Start the server again with the same options. Reload
any open tabs. A folder from before the updater shipped needs a one-time copy
of both the new server and its matching update launcher from a release archive.

The launchers use `wfeature-server -update`. Only an explicit local run checks
for a release. There is no background check, HTTP endpoint, forced shutdown or
automatic restart. Development builds, debug builds and phone apps do not use
this path. A release stamp has three numeric components. An installed
`-pre` or `-rc` preview can also advance to the final release of that version.
Pass no arguments to the launcher. Even a repeated `-update=false` is
rejected so the launcher cannot accidentally start the server.

On macOS and Linux the server account needs read and execute permission on
the executable. The updater checks the version again after locking the file.
If the installed version changed, run the launcher again. Each version check
ignores `WFEATURE_PHONE_NUMBER` and has a 10-second deadline.

1. Read [the latest release's SHA256SUMS](https://github.com/movingwoo/wfeature/releases/latest/download/SHA256SUMS).
   Require one matching desktop archive for the running binary's OS and CPU.
   Skip archive transfer if the installed version is current or newer.
2. Request that exact archive from the versioned release URL. Both requests
   use HTTPS and allow redirects only to GitHub and its release asset hosts.
   Compare SHA-256 before opening the archive. This trusts the project's GitHub
   release and its checksum list together. There is no separate publisher signature.
3. Stage only the exact regular server file in a private directory beside the
   installed copy. Restore the original Unix permission bits even under a
   restrictive umask. Require the staged server's `-version` to report the
   advertised release. Replace the installed executable with a same-filesystem
   rename. A failed download, checksum or probe leaves the installed binary in
   place. The updater keeps no rollback copy and does not change the scripts,
   readmes, games, saves, accounts or certificates. Keep independent backups.

Each download has a two-minute deadline. The checksum list is limited to
64 KiB, the archive to 64 MiB, the server to 96 MiB, the expanded tar stream
to 128 MiB and either archive to 128 entries. See
[packaging](../packaging/README.md) for the running-server checks.

## The native CLI

```sh
go run ./cmd/cli runktf var/games/ktf/<game>.zip -play
go run ./cmd/cli runlgt var/games/lgt/<game>.zip -cheat
go run ./cmd/cli runskt var/games/skt/<game>.jar
```

The same commands work in PowerShell with `\` separators. Every command and
flag is in [`cli.md`](cli.md).

## Where the data lives

```
var/games/<group>/             operator-managed game archives
var/ext/                       archives added from the page (the only ones it may remove)
var/accounts.sqlite            shared accounts, logins and retry limits
var/savedata/<profile>/<platform>/<owner>/   personal saves
var/savedata/<profile>/users/<user_id>/<platform>/<owner>/   shared account saves
var/logs/                      debug run reports
var/run/                       start.sh's per-profile server log
var/tls/                       the HTTPS listener's certificate and key
```

These are the checkout defaults. A desktop archive normally uses the same
layout beside the executable, without the `var/` prefix. See the
[runtime data guide](../var/README.md) and [shared save binding](#shared-hosting).

The picker lists the `.zip` and `.jar` files one level under `var/games/`, and
those directly in it, which the page groups as `기타`. A directory name is a
label only — the platform comes from the archive's bytes — and nothing deeper
than one level is scanned. In personal mode a group directory may be a
symbolic link to a directory kept elsewhere. Shared libraries accept relative
links that stay under the library root. Both modes open regular archives.

The package supplies `<owner>`. KTF and LGT WIPI descriptors use the PID,
falling back to the AID. [BREW](ktf.md#packages-and-execution) uses its
decimal ClassID. [LGT sync exports](lgt.md#packages-and-loading) derive
the owner from the module. SKT Java uses the program number when available,
then the MIDlet name or main class. The runtime maps names that cannot
be used across filesystems to portable folder names. See [RMS](rms.md).

Inside the owner folder, each save is
a file named by its key with what a file system would fold or refuse spelled
out: an upper-case letter is written `#` and the letter, `#` is written `##`,
and another letter with case outside ASCII, a character Unicode normalization
changes, what Windows refuses or drops in a name, a `~` before a digit and a
byte that is not UTF-8 are written by their number (`rms/#Option`, `fs/save##1`,
`caf#+0000e9`, `slot#+00003a1`), so two keys are two files on every system, and
the save folder may be on a drive formatted HFS+, exFAT or FAT. A folder holding
such names also holds `.wfeature-names#1`, which says so and moves with it; a
folder an earlier version wrote is converted the first time it is used. See
[save keys on disk](session.md#save-keys-on-disk). The browser reaches the same
tree through the save API. On a personal host, `/api/saves/<owner>` uses
the configured `-saves` directory. An explicit platform uses the sibling
named for that platform. With `-saves data/custom`, reads and writes to
`/api/saves/ktf/<owner>` use `data/ktf/<owner>`. Listings and backup exports
preflight up to 65,536 save keys and 64 MiB of encoded payload per game.
Directory traversal is limited to 131,072 entries. Exceeding any limit
returns HTTP 413. One game's saves leave and return as a `.wfs`
container through `GET`/`POST /api/savepack?game=<picker path>`, which the
page uses for export and import. An archive can share its folder with another
game. Review removals and overwrites with `POST /api/savepack/preview` before
import. The most recent destructive import for that archive leaves a recovery
copy outside guest storage. Download it via `GET /api/savepack/recovery` and
import it to undo the change. Both routes take the same `game` query.
[Restore protocol and failure handling](session.md#backup-restore)

The 64 MiB payload limit excludes the 50-byte container header. An import
is refused before it writes anything when the
container holds no saves (no export writes one), more than 65,536 entries (the
quick save's bound on a save tree), a name that is both a file and a folder, a
name the folder on disk has the other shape for, or a name longer than a file
system stores once it is written out (unless the folder already holds it under
an earlier build's name). Other write failures can still leave some entries
restored and the rest as they were, with nothing removed. On a filesystem that
ignores Unicode normalization, as macOS does by default, a restored save that
lands on a file an earlier build left under a differently normalized name keeps
that file's spelling and is not removed with the entries the backup left out.
Two keys the encoding writes are never such spellings of each other: a name that
differs only by case or normalization is another save.

The server checks the resulting owner again before starting the game,
exporting saves or importing a backup. If the owner still fails the
[folder checks](rms.md), it refuses the operation and reports the problem.

A per-game save folder may be a symbolic link to a directory kept elsewhere.
Saves are read and written through it, and quick save and quick load work as
they do anywhere else. The quick save is kept beside the link, in
`.wfeature-quicksave/owners/<folder>/`, never in the directory the link leads
to. Lock files also live in a reserved sibling directory beside the target, so
opening the same saves through the link and the real path cannot start two
competing sessions.

On a save location that cannot be written, a game still starts and reads its
saves, and the game's own save fails as a write. On a filesystem without file
locks, games run normally. In both cases the log says once per folder that it
has no file lock, which means a second server or CLI process is not kept out
of it.

Nothing under `var/` is touched by a rebuild; that is why it is outside the
source and build trees.

## What was verified, and where

| | Ubuntu | macOS | Windows |
|---|---|---|---|
| `go build ./...` | CI ✔ | **run ✔** | cross-compiled ✔ |
| `go build ./cmd/server` | CI ✔ | CI ✔ | CI ✔ |
| `go vet ./...` | CI ✔ | **run ✔** | cross-compiled ✔ |
| `gofmt -l cmd internal mobile`, `govulncheck ./...` | CI ✔ | — | — |
| `make test`, `make test-debug`, `go test -race ./internal/...` | CI ✔ | **run ✔** | — |
| Android server cross-compiles (`GOOS=android GOARCH=arm64`) | CI ✔ | — | — |
| iOS library and Swift app compile | — | CI ✔ | — |
| Go server serves index, `games.json`, save API | — | **run ✔** | — |
| a real game over a session at ~19fps, 13KB frames | — | **run ✔** | — |
| single release binary serving its embedded client | CI ✔ (smoke) | **run ✔**, CI ✔ (smoke) | CI ✔ (smoke) |
| a `make dist` archive extracted and launched | cross-compiled ✔ | **run ✔** | cross-compiled ✔ |

Only macOS was executed by hand: the repository is developed on one machine,
and cross-compiling proves a build, not a run. The CI rows are
`.github/workflows/checks.yml`: its `suite` job's three suites on Ubuntu, gathered into one `test` check, and its `smoke` job on
Ubuntu, Windows and macOS runners, which builds only `./cmd/server` there, also
cross-compiles the Android server on Linux and compiles the iOS library and app
on macOS. The rest of the tree is compiled for Windows only by cross-compiling. `verify.yml` calls
`checks.yml` on every pull request and every push to `main`, and `release.yml` calls it before
it publishes, so no tag can ship a binary that was never started. What the table
shows is that nothing in the Go tree is platform-specific enough to fail to
compile or to trip `vet`, and that the paths and process handling the server
depends on were written for all three.

The `smoke` job builds the release server (`-X main.version=ci`), stages it
with an empty `games/{ktf,lgt,skt}` tree as an archive does, and checks that it
reports `wfeature-server ci (release)`, binds `127.0.0.1:11541`, answers
`/api/status`, serves the page it carries, names `beside the executable` as its
data root, answers `status`, and stops on `stop` by draining (`shutting down`
in its log) rather than being killed. The last two matter most on Windows, the
one system where a stop has no signal to fall back on. Ubuntu and Windows are
therefore verified by execution for starting, serving, reporting and stopping —
not for playing a game.

```sh
make dist VERSION=0.0.0-dev
make dist-check
```

`make dist-check` (`internal/tools/distcheck`; flags in
[`cli.md`](cli.md#tools-under-internaltools)) reads the archives back, and the
release workflow runs it before publishing. It automates what the 0.3.0 and
0.3.1 sets were read by hand for:

- every entry extracts inside the archive's own folder, and none is a link;
- each archive holds the server, its four launchers, both READMEs, the licence
  and the notices, and the empty `games/{ktf,lgt,skt}` tree, and nothing else;
- the launchers and the binary in a Unix archive keep their executable bit and
  nothing else in it has one;
- Windows text is converted and Unix text is not: the two Korean READMEs open
  with a UTF-8 BOM and are CRLF throughout, the four `.bat` launchers are CRLF
  and ASCII without one, and no file in a `.tar.gz` carries a CR;
- the licence, the notices and both READMEs are byte-identical to this
  repository's files;
- `SHA256SUMS` covers every archive beside it and every hash matches;
- the archive built for the machine running the check unpacks a server that
  answers with the version stamped into it (`-run=false` skips this);
- with `-phones`, the APK and the IPA are present and named for this version.

What it does not answer is what that server then does, which is the smoke job
and, for a release, the same check by hand: the 0.3.1 native archive was run
from its extracted folder and served the page from its embedded client
(`client=embedded`, saves `beside the executable`), answered `/api/status`
with the stamped version, and drained on `/api/shutdown`. The macOS archive
was verified the same way, including its launcher clearing a quarantine flag
and listing a game dropped in `games/ktf/`; the launchers and the quarantine
step are what the smoke job does not cover.

**Talk to the server you started, and prove it before stopping it.** A
development machine often has servers left over from earlier sessions, each
answering `/api/status` and each willing to drain on `/api/shutdown` from any
local caller, because that route has no authentication and should not. A check that starts a server, waits for
`/api/status` and then posts a shutdown will do all three to another process if
its own failed to start. `/api/status` reports the PID for this reason: compare
it with the spawned process's before the request that stops it.

To repeat the checks by hand on another OS:

```sh
go vet ./... && go test ./... && node --test web/*.test.mjs
make serve   # or the PowerShell block above
curl -sS -o /dev/null -w '%{http_code}\n' http://127.0.0.1:11541/
curl -sS http://127.0.0.1:11541/games.json | head -c 120
```

On Windows the first run raises a firewall prompt, because the server binds
every interface. Allowing it on the private network lets a phone reach the
page.

## A game asks to restart

If an LGT title asks to press its OZ key and restart, press the emulator's
OK/confirmation key and let the game exit before launching it again. The guest
may save its acknowledgment only through that action; restarting the emulator
immediately repeats the notice. Do not delete saves to dismiss it. See the
[recorded restart investigation](history/ktf.md#startup-compatibility-2026-09-19-lgt-restart-notice-e934256c238a).
