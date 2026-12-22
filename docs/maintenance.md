# Maintenance and unresolved decisions

The ignored root `TODO.md` is the local execution queue. This page keeps durable
constraints, evidence triggers and unresolved decisions; it does not authorize
implementing every possible compatibility gap. Dated reviews and retired plans
are in [maintenance history](history/maintenance.md).

## Working a change

Choose one observable result. Check `git rev-parse --short HEAD` and
`git status --short` before editing. Start with the relevant section below.
Consult dated traces only for a matching symptom.

| Symptom | First reference | Smallest useful check |
| --- | --- | --- |
| Guest exception or wrong return | [JVM](jvm.md#implemented), [ARM](armcore.md) or the [platform](README.md#runtime-references) | Reproduce the call with an authored fixture. Check the arguments, return and side effects at the first incorrect boundary. |
| A single revision fails | [Registry](platform-compatibility.md#adding-or-removing-an-exception), [CLI routes](cli.md#routes) | Replay the same input on the affected revision and an unaffected control. Keep both results. |
| Frame, sound or input diverges | [Session](session.md), [browser routes](testing.md#browser-and-device-acceptance) | Compare the shared session output with the embedded client on the same action. |
| Progress disappears | [Save integrity](session.md#save-integrity), [checkpoint semantics](architecture.md#quick-load-and-ordinary-saves) | Start with an isolated empty root. Check ordinary saves on relaunch and quick load separately. |
| Build or packaging fails | [Required gates](testing.md#required-gates), [release archives](testing.md#release-archives) | Identify the profile and target. Reproduce the failing command with the same inputs. |

Pick a probe that distinguishes the suspected cause from a plausible
alternative. Compare its result with your prediction. Add a regression that
fails for the observed reason, fix the owning layer and repeat the route. Keep
the archive hash, profile, handset, save state and inputs fixed across runs.
When a failure recurs, turn its distinguishing observation into a test or
improve the existing check. Record a manual step only where observation still
requires a person or a device.

For parallel work, assign one owner to each writable path and separate the
save roots and report directories. Share the baseline, expected result and
reproduction command. One owner integrates the changes and checks the combined
diff. A second investigation can independently challenge the proposed cause
without editing the same files.

If work spans sessions, move the open item to the active section of the local
queue. Keep one line with the last verified result, the next check and a link
to the evidence. Include failed approaches and their outcomes in that evidence.
On resumption, compare the current revision and edits with that record before
reusing it. A missing prerequisite belongs in the waiting section with the
condition for resuming. Keep private routes and per-archive reports under
`var/`. Follow [documentation ownership](#documentation-ownership) for durable
findings.

## Local checks

Run from the repository root. Preview the selected checks with `make plan`.
`make check` computes the plan again and runs the automated commands in order,
stopping at the first failure. Both include staged, unstaged and untracked
files visible to Git. A move counts under both its old and new paths.
On a clean tree the standard checks run. Each execution prints the path to a
private `build/check-*.log` with the time, HEAD when available, selected paths,
review reminders, commands, output and result. The path list alone cannot
identify the contents of uncommitted edits. Recheck those before resuming.

For a mixed tree, planned work or an already committed change, supply the
relevant file paths directly. Include both sides of a move.

```sh
go run ./internal/tools/check -- internal/session/session.go web/session.js
go run ./internal/tools/check -run -- internal/session/session.go web/session.js
```

Paths select commands. The commands check the current tree, including other
edits. Git checks whitespace in staged and unstaged diffs. Additional checks
depend on the files involved.

| Change | Automated checks |
| --- | --- |
| Markdown | For `docs/`, the compatibility tests check registry document paths. For the root README, the licence tests compare the component list. Review anchors and content separately. |
| Browser files in `web/` | `make test` exercises the Go host and Node client. |
| Go, embedded licence notices, other files or a clean tree | [Standard gates](testing.md#required-gates) including formatting, vet, release, debug and race tests. |
| `Makefile`, `build.sh` or `internal/backend/build_*` | Also build CLI and server in both profiles. Check the affected behavior in each. |

Broader suites already include the narrower tests. Add checks when the
behavior reaches beyond the selected paths.

Go package discovery skips only the root `build/` and `var/` output trees
through `go.mod`. Both can contain unrelated Go probes. A local run should
exercise the same source packages as a clean checkout without removing probes,
games or saves.

Check the separate evidence listed by the plan against the behavior changed.
For real-game changes with local archives, run [local acceptance](testing.md#local-acceptance)
and read the delta, including skipped and carried rows. A zero exit status
means the stages ran. For a release or corpus sweep, inspect each archive's
first and second launch on the implicit handset, starting with a separate
empty save root and retaining exactly what the first run wrote. Check each
final frame and the effect of input. Report refusals, waiting screens and
routes still unverified separately from observed play.

<a id="keypad-density-and-available-space"></a>

## Keypad grid acceptance

The fourteen-by-nine grid keypad, its version-2 storage, migration from the
seven-column layout and the available-space sizing are implemented. The
contract is in [the web host reference](../web/README.md#grid-keypad),
repeatable checks are in [testing](testing.md#grid-keypad), the measured layout
and browser routes are in
[the validation history](history/testing.md#keypad-grid-validation-2026-10-08),
and the rendered Chromium/WebKit runs, including the version-34 and version-35
upgrades to shell version 41 on 2026-10-08, are in
[the final browser record](history/testing.md#final-fourteen-column-browser-validation).

Acceptance is still open:

- Run a local real game through gameplay with merged keypad buttons. The recorded
  KTF run confirms menu and character-selection input only; its screenshot name
  does not establish gameplay.
- Observe a physical phone using L-shaped buttons, two fingers, rotation and
  reload. Automated touch contacts do not replace this observation.

Layout sharing, server-side settings, additional services and external runtime
dependencies are outside this request.

## Execution and acceptance follow-up

[PWA acceptance](pwa-acceptance.md) defines the release route across a service
worker upgrade — saves, settings, audio activation, touch and text input — in
Chromium and WebKit, and the physical-device table it cannot fill itself.
Real-phone suspension, long pauses, active soundtrack recovery and
operating-system IME behavior need human or device observation.

Three questions are open only in dated records and have not been rechecked:

- An LGT title's page report at medium speed showed transient drops (0.67x
  guest speed at 4.4 fps and 57.1 ms per tick) and a later severe window down to
  0.06x (635.6 ms per tick) before recovering; a CLI replay and a WebSocket
  replay did not reproduce it
  ([gameplay QA](history/skt.md#gameplay-qa-2026-09-20-outstanding-investigation)).
- A KTF C title advances gameplay faster than expected; extra card paints were
  excluded as the cause, and its timer and update loop were not investigated
  ([KTF QA](history/ktf.md#ktf-qa-2026-09-21-speed-and-text-evidence-still-open)).
- A guest callback that blocks has no out-of-band way to export a report; the
  one evidenced key-callback wait was fixed separately
  ([LGT key callback hang](history/lgt.md#lgt-key-callback-hang-2026-09-23)).

Questions that wait for evidence rather than work:

- One KTF native (BREW) archive stops on its loading screen: it blits from a
  surface nothing writes after start-up
  ([history](history/ktf.md#implementation-what-writes-this-for-a-title-nothing-is-unanswered-for)).
- Automatic landscape selection needs a package or handset contract; a
  successful forced-size run is not that evidence.
- The available dated SKT corpus supplies MIDlet progression evidence but no
  real Jlet save route.
- The LGT `resumeClet` read at `0x1` and the intermittent WebKit Blob failure
  remain reproduction questions, not defects inferred fixed from later ticks.
- The alternative LGT 52-byte graphics context needs field offsets and a
  discriminator. The KTF native environment return is established for tag-2
  word results only
  ([KTF QA](history/ktf.md#ktf-qa-2026-09-21-native-environment-return-and-the-slow-case));
  other tags and wide returns need address, width, initialization and validity
  rules. Neither is a reproduced defect with a known repair. See [KTF](ktf.md),
  [LGT](lgt.md) and [runtime validation](testing.md#runtime-boundary-regressions).

## Sound: what needs a handset or an ear

The playback contracts in [audio](audio.md) and
[audio ownership](audio-ownership.md) are implemented and tested in Go, in Node
and in rendered Chromium/WebKit output. The remainder cannot be settled there:

- **The original APK report.** A KTF title on the Android app (probably 0.5.0;
  phone, WebView version and output route unknown) sounded different. The
  coarse-clock scheduling defect found for it is repaired in the shared page
  ([APK audio timing](history/audio.md#apk-audio-timing)); the reporter's scene
  has not been compared on a physical phone, and LGT/SKT have not been listened
  to on the app. Compare one playback at a time with the same archive, scene,
  version, speed, BGM/effects settings and physical output:

  | Route | Server | Client | What the pair separates |
  | --- | --- | --- | --- |
  | A | PC | Chrome on the phone | the browser baseline |
  | B | the phone (the app's own server) | Chrome on the phone, `http://127.0.0.1:11541` | A/B: local emulation and delivery load |
  | C | the phone | the app's WebView | B/C: WebView, settings, lifecycle and output |

  For B, keep the app's server alive and check that switching apps does not end
  or pause the session; the app and the browser keep separate settings. Record
  the mixed output with event arrivals, clock steps, sample rate, latency, tick
  cost and drops, and distinguish rhythm, pitch/timbre, clipping and silence
  after returning to the foreground.
- **Handset decisions on PCM.** Whether a stream wave stops at its gate or plays
  out, same-channel retrigger, and a short fade for waves that end loud (25 KTF
  and 62 LGT decoded waves end above a quarter of full scale) are listening
  decisions; the census is in
  [PCM contract evidence](history/audio.md#pcm-contract-evidence).
- **Lateness tolerance.** A late batch re-anchors when it holds only the clock
  frontier or is at most 200 ms late (`MAX_REANCHOR_LATE` in `web/audio.js`);
  a later one is refused and current output is reconstructed. The 200 ms bound
  comes from a slowed desktop browser, not a phone; tuning it needs lateness
  distributions from devices.
  [The live sessions](testing.md#live-audio-session-acceptance) show the two
  cases seen so far.
- **Silent files.** Two files whose channel 15 stream notes select a wave they
  do not carry, one stream note in a file with no wave, and twelve HPS files
  that hold only device commands need original runtime evidence, not a guessed
  mapping ([sounds without audible events](history/audio.md#sounds-without-audible-events)).
  The 21 whose only triggers were channel 9 note zero play since 2026-11-01
  ([stream notes on channel 9](audio.md#stream-notes-on-channel-9)).

Timbre: since 2026-11-01 the page plays the FM voices scores define for
themselves, and its own FM stand-ins for the programs and drum keys they leave
to the chip's bank ([the file's own voices](audio.md#the-files-own-voices)).
The page models the [29 fixed waveform selections](audio.md#fm-multiplier-codes-and-waveforms).
Comparing the curves and stand-in voices with a handset and reading the
user waveforms in slots 15, 23 and 31 remain open. No vendor sound bank
is bundled.
Measure clipping of the actual mixed MIDI/PCM output at the supported slider
settings before adding headroom or a limiter, and the synthesizer's CPU on a
phone before raising the voice budget past its 32 held notes (raised from 24
on 2026-11-01 without a phone measurement; the offline cost of the densest
local song rose by about 2%).

## Performance and optional features

Remeasure before changing ownership, scheduling or interpreter strategy:

- KTF session/SVC work needs paired fixed-work measurements on an idle machine;
  the old overloaded-machine timing is not a usable speed comparison.
- Frame copies, debug stack profiling and boundary string reads need a current
  allocation profile before optimization. Borrowed/owned buffer contracts are
  in [architecture](architecture.md#shared-runtime-services).
- A native-code backend needs conformance, interpreter fallback, pure-Go core
  compatibility and a demonstrated improvement; see [ARM execution](armcore.md).
- Keypad JSON preset sharing and external-access add-ons need a product scope.
  Local keypad storage exists, and the settings file (`wfeature-settings.json`)
  carries a browser's keypad type and arrangement, with its other settings, to
  another browser. The personal server has no login. [Shared hosting](running.md#shared-hosting)
  provides player accounts. Public deployments still need an upstream
  access check for the entire site, including registration and WebSockets.

Historical counts, benchmark names and rejected approaches are in
[the maintenance record](history/maintenance.md); they are not current
measurements.

## Paused work and provenance

Quick save/load is implemented for KTF (Java/AOT, older modules and native
packages), LGT (Clets, AOT Java and ezJava) and SKT (Java, SGS and native Clet
packages) through the shared session, CLI and browser hosts.
[Architecture](architecture.md#quick-load-and-ordinary-saves) defines the state
and save-ownership contracts and [testing](testing.md) records the supported
variants and evidence. Later BREW checks cover [native display and checkpoint
restoration](history/test-corpus-2026-12-07.md#automatic-brew-handset) and
[character entry](native-text-input.md#brew-character-name-entry-2026-12-05).
Earlier snapshot attempts and component costs are in
[the history](history/maintenance.md#quick-save-implementation-measurements).

The [September SGS checkpoint](sgs-completion.md#september-version-12-checkpoint)
covers partial version 1 and 2 support. The [version 4 record](sgs.md#version-4)
includes the later compatibility fixes and their limits.

Do not import assets, fixtures or notices with unclear provenance. The SMAF test
provenance question (`internal/audio/smaf/smaf_test.go` describes carried-over
cases; the third-party notices describe the SMAF/MIDI code as project-authored)
needs evidence before attribution changes. Existing bundled licenses and
copyright notices stay intact. Release-facing Korean changelog proofreading
belongs to the release review.

## Documentation ownership

[The documentation index](README.md) separates maintained references from
history. Update the owning reference when behavior changes. Add dated evidence to
the existing subject history when a trace, measurement or rejected design must be
retained; avoid a new file per task, PR, audit date or work assignment.

Keep source revision, test conditions, outcome and limitations with
measurements. Mark superseded claims historical. Remove completed checklist prose
once the behavior and evidence have an owner. Maintain relative links and
registry evidence anchors when consolidating files. Local reports and
game-specific artifacts stay outside tracked documentation.
