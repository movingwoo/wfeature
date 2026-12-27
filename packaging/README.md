# packaging

The files a release archive carries beside the server binary. `make dist`
stages one directory per platform out of this tree and archives it; nothing
here is compiled or read at runtime.

```
packaging/macos/    start.command  stop.command  status.command  update.command  README.txt
packaging/linux/    start.sh       stop.sh       status.sh       update.sh       README.txt
packaging/windows/  start.bat      stop.bat      status.bat      update.bat      README.txt
packaging/games/    README.txt     shared by every platform, staged as games/README.txt
```

**`start` exists because a double-clicked binary cannot do two things**: set
the working directory to the extracted folder, so the `games/` tree beside the
binary is the one that is read, and open the page, which `start` asks of the
server with `-open` once its port answers (on a Linux machine with no
`DISPLAY` or `WAYLAND_DISPLAY` the server skips the browser). On macOS it does
a third: clearing the quarantine flag the rest of the folder inherited from the
download (`xattr -dr com.apple.quarantine .`), which is the failure a
first-time user hits with an unsigned binary. Each `start` passes its own
arguments on to the server. The Windows one runs the server in its own window
with `cmd /k`, so a startup error stays readable. Ctrl-C in the window stops
the server after its drain; closing the window stops it too, but Windows ends
the process about five seconds after the window closes, whatever the drain is
doing (see `docs/running.md`).

**`stop` and `status` delegate to the server binary.**
`wfeature-server status` and `wfeature-server stop` ask `/api/status` what is on
the port — the only way to tell this server from a stranger holding it, since a
released binary's path says nothing about what it is — and stop it through
`/api/shutdown`, which drains as Ctrl-C does. Nothing is stopped
without that answer. Both take an optional port (`stop 11542`), because the
archive has no place to keep run state that survives being moved, and the port
is what the user is asking about. See `internal/launcher` and
`docs/running.md`. They exist for the server whose window was closed without
stopping it, or that was left running from an earlier login.

These scripts replace three per-OS implementations that found the process
behind a port with whatever tool the system had: `lsof`, `ss` or `fuser` on
Linux, `lsof` on macOS, `netstat` and `tasklist` on Windows. What remains in
each script is what only a script can do — set the working directory, clear
macOS quarantine, hold a double-clicked window open (`pause` on Windows, a
prompt in `status.command`) — and one line saying what is starting and how to
stop it. That line is English, like the server's own output beneath it; the
Korean in a release is in the `README.txt` beside these, not in the window they
open.

**`update` installs one desktop executable.** The launcher invokes
`wfeature-server -update` from the extracted folder. To upgrade from 0.7.0
or earlier, stop the server and copy both the new executable and update
launcher for the same OS and CPU into that folder. An older server can
mistake an unknown positional command for a normal start. The flag makes it
stop with a usage error if only the new script was copied. The update logic
ships inside the server so the next upgrade uses the new implementation.

On macOS and Linux each packaged server holds a shared lock on its executable
through shutdown, including when started through an alias. An unreadable
executable or a busy lock prevents startup. A filesystem without `flock`
support allows serving and refuses updates. Updating takes an exclusive
lock on the file and verifies its version against the running updater before
contacting GitHub. This also covers non-default ports and Unix sockets without
a process list or a state file.

On Windows the batch file runs a private copy from a temporary child
directory, so the installed executable is free for replacement. The copy
requires write access to the original, checks that both files match, and
releases its handle just before the rename. The batch file then removes the
copy and preserves the exit status. See [updating a desktop installation](../docs/running.md#updating-a-desktop-installation)
for the download source, bounds and checks.

The repository's own `build.sh` and `start.sh` are a different set for a
different job: they take a profile and build from source, neither of which
exists in an archive. Its `stop.sh` and `status.sh` use the binary the
checkout has built, with `go run ./cmd/server` as the fallback.

The same desktop executable opens the personal picker by default and serves
registered players with `-multi`. The packaged launchers pass this flag
through. All five targets use the pure-Go SQLite driver pinned in
[`go.mod`](../go.mod). Each OS guide covers the HTTPS login, the read-only
shared library and backing up `accounts.sqlite` with the save tree.
[Shared server setup](../docs/running.md#shared-hosting)

In the original size comparison with `modernc.org/sqlite` v1.63.0 on
darwin/arm64 with Go 1.27.4, the personal-only release binary
measured 27,181,970 bytes. The combined executable, including the pure-Go
SQLite driver, its notices and the shared web client, measured 31,278,770 bytes,
an increase of 4,096,800 bytes (15.1%). Both builds used `CGO_ENABLED=0`, `-trimpath`
and `-ldflags="-s -w -X main.version=0.6.1"`. Sizes are for the extracted
executables.

**Keep the empty `games/` tree in every archive.** When a `var/` directory
exists in the working directory, `dataRoot` uses it. Otherwise a `games/`
directory beside the executable selects the extracted folder for runtime
data. Without either directory the server falls back to `var/` under the
working directory.

The `README.txt` files are end-user text for the same audience as the root
`README.md`, so they are Korean; the rest of the documentation stays English.

Text destined for Windows is converted while it is staged: CRLF, because
`cmd.exe` parses `.bat` files line by line and the READMEs open in whatever
editor a first-time user has, and a UTF-8 BOM on the two READMEs so an editor
does not guess CP949. The `.bat` files get no BOM, because `cmd.exe` would echo
it. The sources here stay LF like the rest of the repository.
`make dist-check` verifies all of this in the built archives
(`docs/running.md`, "What was verified, and where").
