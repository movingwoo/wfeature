# PWA release acceptance

This is the bounded acceptance path for a release of the browser PWA, the
primary distribution target. A release candidate's record must keep browser
automation, physical-device observations and untested routes apart. An
installed shell does not run the emulator offline: the server owns execution
and saves.

## Automated route

`web/acceptance/pwa.mjs` drives real Chromium or WebKit against two
release-profile server executables, first the previous release and then the
candidate, on the same origin with one persistent browser profile (390×844,
touch enabled). It passes `-web` a directory that does not exist, so each binary
serves its own embedded client, including the old service worker. It uses only
the authored `persistence-skt.zip` and `text-input-skt.zip` fixtures in the
library and uploads `canvas-skt.zip` through the picker. It uses isolated
paths for games and saves. The run's games are under
`var/games/.<run>`, its uploads under `var/ext/<run>` (removed at the end) and
its saves under `var/savedata/<run>`. Logs, screenshots, browser storage and
`result.json` stay under the ignored `var/acceptance/pwa-<engine>-<timestamp>/`.

The candidate's cache is named `wfeature-pwa-v<N>` in `web/service-worker.js`,
outside the cleanup prefix of already-installed legacy
workers. It retires legacy caches and strictly older versions in the new
prefix. The runner reads the candidate's cache name from its embedded worker and
waits for cache retirement after navigation, including the worker's
asynchronous work after the response completes. The
[final grid validation record](history/testing.md#final-fourteen-column-browser-validation)
records successful version-34 and version-35 upgrades in both engines; earlier
records keep the overlapping-worker failure and its regression proof. The
baseline may also be the seven-column grid build: its version-1 layout must
migrate to paired columns in the candidate's fourteen-column grid while the old
record stays byte-for-byte intact in its separate storage slot.

The route covers six steps.

1. Load the previous release, activate its service worker, change keypad type
   and a key assignment through the page, adjust size on a baseline that still
   has sliders, and upload an archive through the file picker.
2. Run the persistence fixture, advance its counter with a touch on Confirm,
   stop it, and export a `.wfs` through the page. The counter writes an RMS
   record through the guest runtime; it is not a file seeded by the runner.
3. Stop the browser and server. Start the candidate on the same address and
   data paths, reopen the browser profile, update the worker, and reload.
   Compare archive and save hashes and retained browser settings. Check that
   the old shell cache is retired and that the manifest declares standalone
   mode and icons. Search duplicate fixture labels in both folders by
   Hangul and initials. Refresh the picker and verify the selected path.
4. Start a fresh guest and read the saved counter through the canvas. Advance
   again and export the newer state. Cancel the preview of the previous
   `.wfs` and check the save tree. Confirm the same import, download the recovery
   file and compare it with the newer export. Start another fresh guest and
   require the old counter and identical exported backup bytes.
5. Check that touch release reaches the guest. Observe the AudioContext, suspend
   it, and require a game-key gesture to resume it; this does not prove audible
   output. Open text input over an unsupported canvas and over a supported
   editor. Verify status, disabled submission, Korean composition isolation,
   guest readback, and constraint failure/retry.
6. Reload the page and confirm the retained guest text survives. Stop the
   server, reload the cached shell, restart the server, and load saved progress
   in a fresh guest. A cached page is not evidence of offline gameplay.

The fixture paints red, green or blue for progress 0, 1 or 2; magenta reports
an RMS failure. A corner marker is white while a key is held and black after
release. This tests executable save restoration, not only copied bytes. It
establishes the shared upgrade/backup path and the authored SKT RMS route, not
progression recovery for every KTF/LGT/SKT archive.

## Running locally

Use an isolated source snapshot for the previous release. Set `baseline` to
the previous stable tag and `candidate` to the version under test. This
example builds the current checkout with a dry-run version and keeps each
run's files in a new directory under `build/`.

```sh
baseline=v0.7.0
candidate=0.0.0-dev
mkdir -p build
work=$(mktemp -d build/pwa-acceptance.XXXXXXXX)
mkdir "$work/baseline-source"
git archive "$baseline" | tar -x -C "$work/baseline-source"
(cd "$work/baseline-source" && \
  CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${baseline#v}" \
  -o ../baseline-server ./cmd/server)
CGO_ENABLED=0 go build -trimpath \
  -ldflags="-s -w -X main.version=$candidate" \
  -o "$work/candidate-server" ./cmd/server
```

Use an external Playwright installation with its matching Chromium and WebKit
browsers; it is an optional acceptance tool, not a bundled runtime dependency.
Set `PLAYWRIGHT_MODULE` to that installation's absolute `index.mjs` path, and
`PLAYWRIGHT_EXECUTABLE` to select a non-default browser binary.

```sh
node web/acceptance/pwa.mjs "$work/baseline-server" "$work/candidate-server" chromium
node web/acceptance/pwa.mjs "$work/baseline-server" "$work/candidate-server" webkit
```

Run it against the final candidate after web changes. A result records binary
hashes, the fixture hash, browser version, duration, archive/save hashes, cache
names, passed assertions and page errors. When validating an uncommitted
candidate, keep the commit and diff beside it. A failed attempt stays a failed
record; do not relabel it when a later attempt succeeds.

## Physical-device route

Use the same server over an HTTPS origin the phone trusts. Localhost on a
developer computer suits automated worker tests; plain HTTP to that computer's
LAN address does not establish phone PWA installation. Record device, OS and
browser versions, origin, candidate revision, build profile, archive hashes and
observed results, without naming individual games in tracked documents.

| Route | Actions | Pass condition |
| --- | --- | --- |
| Installation | Install through Chrome on Android and Add to Home Screen on iOS; close and open the installed icon. | Standalone view, usable safe areas, library available. |
| Update | Install/open the previous release first; preserve origin and data, replace server binary, reopen the icon and reload. | New UI appears, settings/library/saves remain, no stale module errors. |
| Settings | Change volume for one game and keep controls shared. Open another game, then return and switch the volume scope twice. | The second game uses shared volume. The first game's edits return when selected again. Controls stay shared. |
| Quick save | Open an older slot without a preview. Make a new quick save, reconnect and return to the picker. | The old slot shows its file time. The new picture and time match in settings and in the picker. |
| Touch | Hold, slide, release outside the pad, open settings while holding, and return from another app. | No stuck movement, duplicate press or accidental game input from settings. |
| Audio | Start a known audible route through a user gesture; change both volumes, lock the phone, return, and press a game key. | Music/effects heard as expected and recover without duplicate playback. |
| Text | Select a supported guest editor, open 🔤 text input, compose Korean, cancel once and submit once; try a screen without an editor. | Correct availability guidance, no leaked keypad input, complete text delivered once. |
| Personal retention | Leave the app for more than five minutes, lock and unlock, interrupt the network and return. Test takeover separately. | The same game resumes while the server and retained session remain available. No key stays pressed. |
| Shared retention | Disconnect and reconnect with the same account within five minutes. Disconnect again and let the full five minutes expire. | The first reconnect resumes the game. After expiry the account can start again from disk and has no live session to resume. |
| Progress | On each available platform, save in-game, stop the server, update it, restart and load. Export, change progress and preview an import. Cancel once, then repeat and confirm. | Cancellation leaves saves unchanged. A fresh launch reads the restored progress. The recovery download contains the state before replacement. |

A missing original archive, inaudible output or absent device is a recorded skip
with its reason, never a pass. The previously requested Jlet original is still
needed. Native APK/IPA upgrade signing, storage and document pickers need
separate app installation checks; desktop WebKit does not prove WKWebView
behavior. The iOS app's web view answers a JavaScript `confirm` "no" without
showing anything, so 세이브 가져오기 there needs its own check that the page's
question appears and a yes restores. Do not clear site data, change origin,
uninstall the app or delete saves as part of the preservation route; those
operations have different data lifetimes.

## CI boundary and cost

Go, Node, race, vet, `gofmt`, `govulncheck` and the per-OS server smoke checks
are the ordinary CI gates ([testing](testing.md#continuous-integration)). The
two browser routes stay opt-in prerelease acceptance: no browser download, npm
runtime dependency or per-push CI job is added, so they cost no recurring CI
minutes. Record local browser-route seconds separately from building both
servers and downloading browsers. Move this route into CI only after selecting a
runner and measuring its full cold-start cost. Physical installation, audible
playback and long phone suspension remain manual release observations
regardless of automation.

## Planning reconciliation

On 2026-09-18 the GitHub PR API reported #144–151 and #153 merged, and #152 and
#170 closed without merge; the former local review queue was obsolete. Those
states did not by themselves authorize restarting SGS or quick-save work. The
source at that date included the later merged text-input, mobile preference,
rendering, audio and runtime-boundary changes (#171–178). This reconciliation
was not a real-game acceptance run.

## Recorded result: 2026-09-18

The final runs used the embedded clients from both release binaries: `v0.4.2`
(`6d62c35797081ef0e235daa47fef2194d5aacb51`) and the working candidate based on
`b1dd1cff97654109ba9c954f4ad24507e3015341` with this change. Both ran at a 390
by 844 touch-enabled viewport with an isolated persistent browser profile, and
both reported ten passed route checks and no page errors.

| Engine | Version | Route time | Evidence directory under `var/acceptance/` |
| --- | --- | --- | --- |
| Chromium | 151.0.7922.34 | 6.493 s | `pwa-chromium-1789692119165` |
| WebKit | 26.6 | 6.076 s | `pwa-webkit-1789692119166` |

These times include starting and replacing the servers and opening the browsers,
but exclude compilation and browser installation; they are local measurements,
not projected CI timings. Each directory contains `result.json`, server logs,
the old and restored `.wfs`, and screenshots of both text-input states and the
restored guest counter. Binary SHA-256 values:

- Baseline: `0af7b99276533ee4abbc5a9ea536d1d45df918f45457219246b17182f1983054`.
- Candidate: `066806026d5912e6d5fd80f13559176a0293099357361886722da516b26de30e`.

Both replaced `wfeature-shell-v15` with `wfeature-shell-v28`, kept library and
uploaded archive bytes and all saved files across server replacement, restored
the chosen keypad type and size, and read the old guest counter in a new
runtime. After that counter changed, importing the old backup restored the old
value and exported identical backup bytes. The screenshots were also inspected
for the available and unavailable text-input states.

The route found two Host gaps. Game input did not call the audio resume boundary
after a context was suspended; game-key presses and supported canvas touches
now do. A replaced worker could recreate its old cache through a late fetch
response; navigation now repeats retirement after its cache write, cache writes
extend the fetch lifetime, and offline reads use only the current shell. Cache
retirement preserves caches outside `wfeature-shell-*`. The runner waits for
activation and settled resource requests before checking retirement, because
opening a new cache does not prove that a new worker controls the page.

Only the two final directories above support this upgrade claim. Earlier
exploratory runs that served the working tree's external `web/` for both
binaries are not embedded-client upgrade evidence. A WebKit attempt using
Playwright's forced offline mode failed navigation with an internal browser
error; the final unavailable-server step instead stops the real server and
loads the cached shell in both engines. It does not claim airplane-mode or
physical suspension coverage.

`make test` passed with 208 Node cases, as did `make test-debug`, the internal
race suite and `go vet ./...`. The authored fixture packages contain only the
declared fixture classes and matching JAR/descriptor pairs. Physical
installation, real sound, phone suspension, APK/IPA upgrades and per-platform
real-game progression remain the manual routes above. The user's report that
text input already worked is kept as user feedback; this UI change did not
expand platform editor support.

## iPhone initial audio recovery (2026-09-20)

A physical iPhone PWA report described silence on first launch, with audio
starting after a trip to the Home Screen and back. The reported OS version was
iOS 27, and no matching physical device was available. The earlier desktop
browser audio checks exercised playback after additional game input and did not
cover this first-launch route.

The page resumes both `suspended` and `interrupted` audio contexts. A game start,
game input or foreground return also checks whether the audio clock advances
over 500 ms; if a visible page still reports `running` with an unchanged clock,
the page attempts one suspend/resume cycle, preserving the graph and volumes.
The check does not use signal amplitude, because a musical rest or a muted
slider is not a device failure. Audio events do not schedule recovery checks,
and returning to the library does not create an audio context. State
transitions and recovery errors go through the browser debug report boundary.

This addresses the missing interruption state and the stalled-clock mechanism
reported in [WebKit issue 263627](https://bugs.webkit.org/show_bug.cgi?id=263627).
It does not establish that either mechanism caused the reported iOS 27 silence.
A device that advances its audio clock but produces no physical output cannot be
detected by this check, and a resume promise the OS never settles is outside the
verified recovery path.

Regression tests cover initial interruption, a stalled running clock, healthy
muted playback, foreground return, background/closed contexts, and recovery
failure without an automatic retry loop; the interruption regression fails
against the previous `web/audio.js`, which never called `resume()` for
`interrupted`. Physical acceptance remains: launch the installed PWA fresh,
enter a known audible route without leaving the app, then visit the Home Screen
and return. Confirm both music and effects before and after the switch, and
save the debug report if silence persists.

Validation: all 226 page tests and `go test ./internal/webhost ./web` passed,
and `make server` built the embedded debug client. Fresh Chromium and desktop
WebKit contexts produced a nonzero signal on the first click (peak about
0.0266). With a `currentTime` getter frozen until `suspend()`, each engine
performed exactly one recovery and produced the same signal; normal playback
performed none. This is fault injection, not reproduction of an iPhone OS bug.
The real-archive route also produced nonzero output in both engines. Local
evidence is in `build/qa-ios-audio-first.log`,
`build/qa-ios-audio-{chromium,webkit}.log` and `build/qa-ios-audio-node.log`.

## 0.5.0 final candidate (2026-09-23)

The local release-profile candidate used runtime revision `47b07bb`, stamped
`0.5.0`, built with Go 1.27.1 on darwin/arm64; its SHA-256 is
`03d7da36a44daa57ca5d53cc63b92d5c4427196ad3c3ca133624c68bcb9f5f36`. The
baseline was the embedded client from `v0.4.2`.

Both complete upgrade routes passed all ten assertions with no page errors:

| Engine | Version | Seconds | Local evidence under `var/acceptance/` |
| --- | --- | --- | --- |
| Chromium | 153.0.8010.12 | 13.098 | `pwa-chromium-1790160630932/result.json` |
| WebKit | 26.6 | 5.344 | `pwa-webkit-1790160630932/result.json` |

These runs retired `wfeature-shell-v15` for `wfeature-shell-v30`, preserved
settings and archive/save bytes, restored guest progress and backups, and
checked touch, text input, audio-context resumption, reconnection and
cached-shell load. The first attempts stopped because the runner selected an
`OK` key absent from the new Type2 layout; the runner now taps `5`, which both
Type2 layouts contain and the authored fixture maps to FIRE. The failed attempts
remain recorded as `pwa-chromium-1790160524887` and
`pwa-webkit-1790160524919`; no runtime fix was needed.

The ordinary suite (227 Node tests), debug suite, internal race suite, vet and
both server-profile builds passed, and the keypad checks passed after the runner
correction. This is browser automation; physical-device, audible-output,
native-app upgrade and per-platform real-game coverage remain as described
above.

## 0.5.1 release candidate (2026-10-01)

The candidate used runtime revision `deaba53a28c699436859d730de20cc8cc0c56330`,
with release metadata and acceptance-runner changes in the working tree. The
darwin/arm64 server came from the local `make dist VERSION=0.5.1` archive, built
with Go 1.27.1 and `CGO_ENABLED=0`; its SHA-256 is
`8b9cce01097707555244cfc19668199e5ac5d2549470313f5d0886ed24018359`. The
baseline was the published `v0.5.0` darwin/arm64 server, SHA-256
`6489cf0759cc1a15477a86cb3ec0207871992b8af32fcb05665dadb057f956c7`.

Both upgrade routes passed all ten assertions with no page errors:

| Engine | Version | Seconds | Local evidence under `var/acceptance/` |
| --- | --- | --- | --- |
| Chromium | 153.0.8010.12 | 12.649 | `pwa-chromium-1790820803031/result.json` |
| WebKit | 26.6 | 5.341 | `pwa-webkit-1790820804190/result.json` |

The routes replaced `wfeature-shell-v30` with `wfeature-shell-v32`, preserved
library, upload and save bytes and keypad settings, restored guest progress
through a fresh runtime and a `.wfs` backup, and covered text, touch,
audio-context resumption, retained-session reload and cached-shell loading.

The first PWA and frame-delivery attempts timed out on `#settings-toggle`,
because settings had moved into a keypad cell. The PWA runner now accepts both
versions' controls, and the frame-delivery and rapid-fire runners use the
current control; only acceptance scripts changed. Failed records remain under
`pwa-{chromium,webkit}-1790820687390` and
`frame-delivery-{chromium,webkit}-1790820740262`.

After that correction both frame-delivery routes passed all eleven assertions,
including lossless WebP decoding, pixel-exact update composition, explicit
redraws, reconnection and partial hq2x updates (evidence in
`frame-delivery-chromium-1790820815928/result.json` and
`frame-delivery-webkit-1790820809777/result.json`), and both rapid-fire routes
passed all nine checks. None of the six successful browser runs reported a page
error.

`make test` (271 Node tests), `make test-debug`, `go test -race ./internal/...`
and `go vet ./...` passed. The debug server built and reported its profile. All
five desktop archives, the APK and the IPA built locally with version `0.5.1`,
and the combined set passed `make dist-check` with `DISTCHECK_FLAGS=-phones`.
Local phone build numbers were `488`; CI derives the final build numbers from
the tagged commit. Artifacts, checksums, command logs and the source diff are
under ignored `build/release-0.5.1/`. The
[CI run for the runtime revision](https://github.com/movingwoo/wfeature/actions/runs/36804040435)
also passed its Ubuntu, Windows and macOS smoke checks.

These runs use authored fixtures. They do not close the
[WebKit Blob error observed during a real SKT reload](history/skt.md#skt-resume-2026-09-30-validation).
Physical installation, audible output, native-app upgrades, real-game saved
progression, phone heat/data use and WebP encoding cost on the intended free
server remain outside this release check.

## 0.6.0 pre-release check (2026-10-11)

The route from a 0.5.2 server to the 0.6.0 candidate passed all ten checks in
Chromium and WebKit. The rest of that release check (corpus comparison, reviews,
upgrade rehearsal, `make dist-check`) is recorded in
[testing](testing.md#pre-release-check-for-060).

## Upgrade from 0.6.1 (2026-12-21)

The documentation check used the server from tag `v0.6.1` and a local
release-profile build of `77b1590` with the updated embedded notices.
Both ran on darwin/arm64 with Go 1.27.5 and cgo disabled. The shell cache
advanced from `wfeature-pwa-v76` to `wfeature-pwa-v84`.

| Browser | Upgrade checks | Shared hosting checks |
| --- | ---: | ---: |
| Chromium 153.0.8010.12 | 12/12 | 13/13 |
| WebKit 26.6 | 12/12 | 13/13 |

The upgrade preserved fixture saves and settings. Both browsers found
duplicate labels by Hangul initials, cancelled a restore without changing
saves, downloaded the pre-import recovery copy and read the restored
progress in a fresh guest. The [shared hosting checks](testing.md#shared-hosting-review)
used the extracted macOS arm64 server. Both suites used authored fixtures.
Physical devices, native app updates, audible output and real-game
progression remain outside this check.

## Upgrade from 0.7.0 (2026-12-27)

The baseline was built from tag `v0.7.0`. The candidate was the server
extracted from a local macOS arm64 archive stamped `0.7.1`, with the player
from `693555d`. Both used Go 1.27.5 with cgo disabled. The normal upgrade
retired `wfeature-pwa-v84` and kept `wfeature-pwa-v92`. The other two
routes ran separately against the extracted server.

| Browser | Upgrade | Upgrade duration | [Shared hosting](testing.md#shared-hosting-review) | [Checkpoints and settings](testing.md#skt-execution-checkpoints) |
| --- | ---: | ---: | ---: | ---: |
| Chromium 161.0.8219.4 | 12/12 | 6.836 s | 13/13 | 20/20 |
| WebKit 27.2 | 12/12 | 6.933 s | 13/13 | 20/20 |

**Interrupted updates remain a known failure.** In a separate Chromium
check, load the old shell and wait until the worker controls the page and
has cached both `/` and `/app.js`. Replace the server on the same origin.
On the first reload, abort only the worker's first network fetch for one
of those URLs. Use a fresh browser profile for each case.

- Losing `/` paired old HTML with the new script. The library failed to
  initialize and the start button stayed disabled.
- Losing `/app.js` paired the new HTML with the old script. The library
  loaded but the settings scope controls stayed disabled.

Both failures reproduced with either cache v84 or v91 as the starting
point. A further online reload restored the library and both groups in
all four runs without clearing site data. These checks used authored
fixtures. Physical devices, native app upgrades, audible output and
real-game progression were outside this run.
