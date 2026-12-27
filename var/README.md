# Runtime data

This directory is the root for local runtime data that is neither source nor a
build artifact. A desktop release normally uses the same layout beside
its executable. See [data root selection](../docs/running.md#a-release-build).

- `games/`: user-provided game archives, put here by hand. The picker reads
  this directory and one level of group directories below it.
- `ext/` holds personal uploads. Only files here can be removed through
  the page. Deletion leaves saves in place, so adding the same game again
  restores access to its progress. The empty `.adopted` marker records the
  [one-time move of loose games](../docs/running.md#adding-a-game-from-the-page-and-taking-it-back-off).
  Removing it triggers another pass at the next personal launch. Shared
  hosting excludes this tree.
- `routes/`: scripted ways back to a scene, for `runktf`, `runlgt` and
  `runskt -route`. A route is written against one archive, usually named after
  it, and reaching a late scene can take thousands of ticks to script, so the
  ones worth keeping live here beside the archives they drive. `docs/cli.md`,
  "Routes", has the syntax.
- `run/server-<profile>.log`: the log of the server `./start.sh` started for
  that profile, truncated on each start. No pid file is kept: `./status.sh` and
  `./stop.sh` ask the server on its port instead.
- `accounts.sqlite` stores registered accounts, login sessions, retry limits
  and any personal save binding. Shared hosting creates this database.
  Stop servers using the installation before backing it up together with
  `savedata/`, `games/` and `ext/`. See [shared hosting](../docs/running.md#shared-hosting).
- `savedata/<profile>/users/<user_id>/<platform>/<owner>/` holds ordinary
  saves for an account under its immutable ID. One account may be explicitly
  bound to the personal tree instead.
- `savedata/<profile>/<platform>/<owner>/` holds personal saves, where
  `<platform>` is `ktf`, `lgt` or `skt`. The platform derives the owner
  from the package. More than one game can share an owner. This
  tree is the source of truth for saves — the CLI and the browser both read and
  write it in place. Each build profile owns its own tree, so playing a debug
  build never moves a release build's progress. Both binaries pick the profile
  from their own build tag; the server's `-saves` flag or `WFEATURE_SAVE_ROOT`
  moves its KTF tree (the other platforms are its siblings), and the CLI's
  `-save` flag moves its tree.
- In both modes `.wfeature-quicksave/owners/<owner>/` under the platform
  root holds each archive's quick slot, optional
  [`<archive SHA-256>.preview`](../docs/architecture.md#envelope-and-slot)
  and [most recent recovery copy](../docs/session.md#backup-restore).
  Ordinary `.wfs` exports exclude all three. The browser stores its own
  [settings](../docs/running.md#moving-the-pages-settings) and exports them
  separately as JSON.
- `savedata/pending-import/`: save data brought over from another emulator whose
  game this build cannot identify yet. It is kept in the layout it arrived in
  rather than converted, so `wfeature importsaves var/savedata/pending-import`
  can pick it up once the platform that claims it lands.
- `logs/`: the reports a debug server writes, and the page logs posted beside
  them, named `<UTC timestamp>[-<label>].log`. A report is at most 2 MiB, at
  most ten are accepted a minute, and reports older than 14 days or beyond
  64 MiB in total are dropped oldest first. A release server writes none.
- `tls/`: the HTTPS listener's self-signed certificate, `cert.pem` and
  `key.pem` (the key readable by its owner only), made at the first start that
  opens HTTPS and presented again after it. Deleting the folder makes a new
  certificate at the next start, and every browser that accepted the old one
  warns again. `-tls` or `WFEATURE_TLS_ROOT` moves it.
- `acceptance/<date>.md` and `<date>.ndjson`: what `make acceptance` found when
  it ran every local archive probe, as a report and one record per archive.
  One pair per day it is run, because the answer is only true of a date and of
  the corpus in `games/` at the time. The rows are archive file names, which is
  why they live here rather than in `docs/`.
- `custom/`: a local working area for modified copies of archives. Nothing in
  the build reads it.

Everything under `var/` except this file is excluded from Git (`/var/*` in
`.gitignore`): the archives are not this project's to publish, saves belong to
whoever played, and a run's reports are that run's alone. The trees are shared
by the debug and release builds except where a path names the profile. Nothing
here is touched by a rebuild.
