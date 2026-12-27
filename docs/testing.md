# Testing

This file lists the checks every change must pass, the opt-in local and browser
routes, and what each kind of evidence does and does not establish. The
sections from [Quick save and checkpoints](#quick-save-and-checkpoints) onward
are verification records for specific changes; their counts are dated.
[Testing history](history/testing.md) keeps earlier investigations and the
reasoning behind the probes; [coverage audits](history/coverage.md) keep the
2026-09-12 API snapshot.

## Contents

- [Required gates](#required-gates), [continuous integration](#continuous-integration)
  and [release archives](#release-archives)
- [Test boundaries](#test-boundaries) and [fuzz targets](#fuzz-targets)
- [Test layout](#test-layout) and
  [local tests and their variables](#local-tests-and-their-variables)
- [Local acceptance](#local-acceptance)
- [Browser and device acceptance](#browser-and-device-acceptance):
  [grid keypad](#grid-keypad), [rapid-fire input](#rapid-fire-input),
  [game controllers](#game-controllers), [full-screen layout](#full-screen-layout),
  [frame delivery](#frame-delivery)
- [Quick save and checkpoints](#quick-save-and-checkpoints)
- [Runtime boundary regressions](#runtime-boundary-regressions)
- [Reading old validation](#reading-old-validation): audio, release and
  text-input records

## Required gates

From the repository root, preview the checks for the current changes with
`make plan` and run them with `make check`. See [local checks](maintenance.md#local-checks)
for path selection, logs and separate manual checks. To run the standard
checks individually, use the commands below.

```sh
gofmt -l cmd fonts internal mobile web   # must print nothing
make test                      # go test ./... and node --test web/*.test.mjs
make test-debug                # go test -tags debug ./...
go test -race ./internal/...
go vet ./...
```

`make test-debug` compiles the debug-only logging and diagnostics in, so it
catches a change that builds or behaves correctly in one profile only. When a
change touches profile behavior, also build both profiles
(`make debug release server server-release`) and check each.

JVM changes need authored Java class fixtures, Go regressions, and a packaged
J2ME integration fixture when applicable. Protocol changes exercise both
`internal/webhost` and `web/`. Use isolated saves for local archive probes.
Do not commit real games, runtime saves, or generated corpus reports.

Tests in `cmd/server`, `internal/appserver`, `internal/launcher`,
`internal/webhost` and `internal/wsproto` bind loopback sockets. Where a sandbox
forbids binding, those tests fail at the bind; report them as not run, keep the
port-free handler and header tests passing, and state that a real browser check
remains. If the sandbox blocks the default Go cache, point `GOCACHE` and
`GOTMPDIR` at directories under `/tmp`.

### Continuous integration

`.github/workflows/verify.yml` calls `checks.yml` on every pull request and
every push to `main`, and `release.yml` calls the same file alongside its
builds and app runs; none of them waits for it, and only its `publish` job
waits for the checks and every build to pass. A push to another branch runs
nothing on its own: its pull request runs the same commit merged with `main`,
and running both doubled the wait for nothing. The `suite` job (Ubuntu, newest stable Go) is three suites on three
runners at once: `release` runs the `gofmt` check above, `go vet ./...`,
`govulncheck ./...` and `make test` (with Node 22); `debug` runs
`make test-debug`; `race` runs `go test -race ./internal/...`. The `test` job
passes only when all three did; it is the one check the repository's ruleset
requires, so the suites can be split differently without touching the ruleset.

Each suite restores the Go build and module caches that the newest `main` push
saved for it, keyed by suite, Go version and commit, so a run recompiles only
what changed since then. Only a push to `main` saves one, after dropping the
entries that run did not read, which keeps a cache the size of one build.
Tests run with `-count=1`, so a result `main` cached is run again rather than
reused. The setup-go action's own cache stays off in these jobs: it is keyed by
`go.sum` alone, and whichever job wrote it first — the one-binary smoke build —
kept it that way while the tree grew. The `smoke` job builds the release server with
`CGO_ENABLED=0` on Ubuntu, Windows and macOS. It runs
[`account-database.mjs`](../web/acceptance/account-database.mjs) against two
servers using the same database, then checks the archive layout, `-version`,
`/api/status`, the embedded page, the data root, `status` and `stop`.
Each desktop runner also runs `go test ./internal/launcher/update` with a
local executable fixture. The tests run the host's update launcher and exercise
replacement and failure cases without contacting GitHub.
The Ubuntu runner also cross-compiles the server for
`android/arm64`, and the macOS runner compiles the iOS library and app. No
archive in the repository is a real game, so every local-archive probe runs by
hand. [Running wfeature](running.md#what-was-verified-and-where) describes the
release jobs and what each operating system is verified for.

### Release archives

`make dist` builds the five desktop archives into `build/dist`;
`make mobile-android` and `make mobile-ios` add the APK and IPA where their
toolchains exist. `make dist-check` (`go run ./internal/tools/distcheck -dir
build/dist $(DISTCHECK_FLAGS)`) reads the archives without unpacking them: all
five platforms are present under one version, `SHA256SUMS` matches every file
in both directions, every entry extracts inside its own folder, the launchers
keep their executable bit, the Windows text has CRLF line endings and a byte
order mark on the READMEs, the licence and notices match the repository, and
the server built for this machine, unpacked into a temporary directory, reports
the stamped version (`-run=false` skips that step). `DISTCHECK_FLAGS=-phones`
also requires the APK and IPA, as the release workflow does. It checks
packaging, not runtime behavior.

For the [desktop update](running.md#updating-a-desktop-installation) check on
2026-12-26, the updater read all five locally built archives and selected
the matching cgo-free server in each. On macOS arm64, a test build stamped
`0.6.1` refused an update while serving on a non-default port. After a normal
stop, `update.command` installed the published `0.7.0` server. Its `-version`,
`/api/status` and embedded page worked after restart. Hashes matched for the
four scripts, the readme and sample files in place of games, saves, accounts
and TLS data. This used a newly built updater with an older stamp. The actual
`0.7.0` binary predates the flag and rejected it. Windows and Linux execution
remained for the native CI jobs.

On 2026-12-27 the macOS arm64 launcher refused to update a server started
by its usual name, a symlink or a differently capitalized name. An execute-only
copy failed to start. In 20 runs where a newer server replaced the old one
before the updater acquired its lock, the old updater stopped before the
network request and the newer executable retained its hash. Use a fresh file
and rename it into place for each trial. Overwriting an executable in place
during test setup triggered a macOS code signature rejection before startup.
The published `0.7.0` server installed and restarted with mode `0755` after
the updater ran under umask `077` with an invalid `WFEATURE_PHONE_NUMBER`.

## Test boundaries

| Area | Main evidence |
| --- | --- |
| Loaders | Invalid paths, duplicates, lengths, expansion bounds, metadata, and malformed inputs. |
| JVM | Authored bytecode/JARs, initialization, exceptions, monitors, threads, streams, and heap roots. |
| ARM | Authored ARM/Thumb programs, memory checks, instruction charging, and backend conformance. |
| Platforms | Service fixtures, Java/ARM round trips, graphics pixels, file/record failure injection, and resource lifetime. |
| Sessions | Lifecycle, save ownership, admission, parking/resume, protocol handlers, and encoder output. |
| Page | Node tests for controls, transport, composition, frame handling, and lifecycle; `text.test.mjs` for the text file — read the way the server reads it, every key asked for written and every key written asked for, and no Korean outside it. |
| Release | Cross-platform server smoke checks, archive contents, metadata, and embedded notices (`internal/licenses` requires the three lists of bundled components to agree). |
| Tools | The acceptance runner's records, cache and sweep staging; `distcheck`, `apiscan` and `javastub` against authored inputs; the settle and relaunch rules in `internal/ladder`. |

A fixture proves its tested contract. Startup does not establish gameplay;
a write at boot does not establish saved progress; generated audio does not
establish audible playback. Static API references and startup import scans are
lower bounds, not a complete inventory of executed methods.

### Fuzz targets

Everything that reads untrusted bytes before a game has proved to be a game has
a fuzz target, except the two native-package loaders, `ktf.OpenNative` and
`skt.OpenNative` (with `skt.ParseNativeExecutable`), which have refusal tests
only. Each target holds two rules: it may not panic, and what it
accepts must be usable (an opener that returns no error and a nil module has
moved the crash into its caller). Their seeds run in every `go test`; each
target seeds one input of every shape its parser branches on, because a fuzzer
starting from noise spends its budget discovering the container format.

| Target | What it reads |
| --- | --- |
| `internal/platform/detect.FuzzArchiveNeverPanics` | detection before any loader: the zip directory, marker names and the class-file scan |
| `internal/platform/ktf.FuzzOpenNeverPanics` | the KTF archive and its nested JAR |
| `internal/platform/skt.FuzzOpenNeverPanics` | the SKT archive and its manifest |
| `internal/platform/skt.FuzzUnpackArchiveNeverPanics` | an SKT container unpacked under small archive limits |
| `internal/platform/lgt.FuzzOpenNeverPanics` | the LGT archive, its descriptor and its nested JAR |
| `internal/platform/lgt.FuzzParseModuleNeverPanics` | the ELF module, whose section headers are offsets and sizes |
| `internal/platform/lgt.FuzzParseDescriptorNeverPanics` | `app_info`, parsed before anything says it is text |
| `internal/jvm/classfile.FuzzParseNeverPanics` | a class file |
| `internal/sgsvm.FuzzParse` | an SGS script program |
| `internal/platform/ktf.FuzzPackagedRecordDatabaseNeverPanics` | the two shapes a KTF archive packages a record database in |
| `internal/platform/ktf.FuzzDatabaseNameSurvivesTheRemovalList` | property: a database name against the key it makes and the removal list it lands in |
| `internal/platform/skt.FuzzPackagedRecordStoreNeverPanics` | one `.sb` record table against the `.db` it points into |
| `internal/platform/skt.FuzzPackagedRecordStoresNeverPanics` | the whole scan of a container's record stores |
| `internal/platform/skt.FuzzRecordStoreNameSurvivesTheIndex` | property: a store name against the key it makes and the index it lands in |
| `internal/audio/smaf.FuzzBoundedSMAF` | SMAF data under small per-call budgets ([SMAF decoder bounds](#smaf-decoder-bounds)) |
| `internal/backend.FuzzCheckpointRecord` | the checkpoint state-record decoder |
| `internal/vp8l.FuzzEncode` | a WebP lossless round trip of a small picture |
| `internal/vp8l.FuzzReferences` | the fast match parse against the plain one |

```sh
go test ./internal/platform/lgt -run FuzzOpen                       # the seeds only
go test ./internal/platform/lgt -fuzz FuzzOpenNeverPanics -fuzztime 60s
```

The two property targets assert that a name a table accepts keys to a name
under its own scope, does not address one of the lists the table keeps beside
its entries, and comes back from that list unchanged beside another name. Why
they exist, and the four-way archive bound every loader enforces
(`TestAnArchiveIsBoundedFourWays`), is recorded in
[what a hostile archive may not do](history/testing.md#implementation-what-a-hostile-archive-may-not-do).

## Test layout

Where a test lives says what it checks, so the tests of one behavior are found
in one file. The rules below are what the
[test layout cleanup](history/testing.md#test-layout-cleanup-2026-11-02)
brought the tree to.

- **One subject per file.** A test goes in the file named for the code or the
  behavior it checks: `<subject>_test.go` beside `<subject>.go`, or a name for
  the behavior when it spans files (`class_init_test.go`,
  `local_compatibility_test.go`). A regression test joins the file of the
  behavior it pins, and its doc comment says what broke. No file is named for
  the review, pull request, date or session that found its tests.
- **The WIPI-C engine is tested where it lives.** Behavior of
  `internal/platform/wipicrt` is tested in that directory, in the black-box
  package `wipicrt_test`, on the engine `wipicrttest.NewRuntime` builds with no
  platform above it: KTF's platform values, a small image and a supervisor
  handler that answers the WIPI-C calls. A platform package keeps the tests that
  need the platform — KTF's Java bindings and sessions, its record database,
  its interface tables. Helpers both sides use (`MediaCall`, `DatabaseCall`,
  `ReadSurfacePixels` and the rest) live in `wipicrttest`, because a `_test.go`
  file cannot be imported from another package.
- **Local tests are named and filed as such.** A test that needs what the
  repository does not hold — a game under `var/games`, a reference binary, an
  external sample — or that only reports, is named `TestLocal…`, lives in a
  `local_*_test.go` file, and gates itself through `internal/testlocal`:
  `Enabled` for a `=1` switch, `Value` for a path, `Int` for a window. `make
  test` and CI see it skipped; `go test -run '^TestLocal' ./...` lists them
  all, and [the table below](#local-tests-and-their-variables) names their
  variables.
- **A measurement that only reports is kept while it is a tool.** A probe that
  prints numbers and never fails stays only while it is documented as
  something to run: here, in the [CLI reference](cli.md), or in
  [`armcore.md`](armcore.md) for `make pgo`. Once its numbers are recorded, the
  record goes to the history and the probe goes;
  `git log --diff-filter=D -- <file>` finds the commit that removed one.
- **Helpers shared between packages** live in a test-support package that
  imports nothing that would close a cycle: `internal/testlocal` (gates),
  `internal/platform/wipicrt/wipicrttest` (the engine),
  `internal/ladder` (the interactive rungs' judgments and the words of their
  reports), `internal/testfixture` (authored archives and saves for the
  session and Host tests). Within one package a helper sits beside the tests
  that use it most.

### Local tests and their variables

Every local test, with the variable a run needs. A test that reads further
variables lists them where it is documented: the [CLI reference](cli.md) for
the diagnostic probes, [`armcore.md`](armcore.md) for the profile runs, the
[ladder table](#local-acceptance) for the rungs. `=1` marks a switch;
`WFEATURE_DISASSEMBLE_RANGES` and `WFEATURE_NATIVE_WATCH_OFFSETS` take
comma-separated guest addresses, and the others an absolute path.

| Test | Package | Run with | What it is |
| --- | --- | --- | --- |
| `TestLocalArchiveSMAFFilesPlay` | `internal/audio/smaf` | `WFEATURE_SMAF_ACCEPTANCE=1` | every SMAF file in the local KTF archives decodes and plays |
| `TestLocalADPCMMatchesAnExternalVectorPair` | `internal/audio/smaf` | `WFEATURE_ADPCM_VECTOR` | MA ADPCM against an external sample pair ([audio](audio.md)) |
| `TestLocalMatchesReferenceImplementation` | `internal/filter/hqx` | `WFEATURE_HQX_REFERENCE` | the scaler against the reference binary, pixel for pixel ([hqx](hqx.md)) |
| `TestLocalKTFArchivesParse` | `internal/platform/ktf` | `WFEATURE_KTF_ACCEPTANCE=1` | rung 1 |
| `TestLocalKTFArchivesInitialize` | `internal/platform/ktf` | `WFEATURE_KTF_EXECUTE_ACCEPTANCE=1` | rung 2 |
| `TestLocalKTFArchivesLoadMainClass` | `internal/platform/ktf` | `WFEATURE_KTF_LIFECYCLE_ACCEPTANCE=1` | rung 3 |
| `TestLocalKTFArchivesConstructMainClass` | `internal/platform/ktf` | `WFEATURE_KTF_CONSTRUCT_ACCEPTANCE=1` | rung 4 |
| `TestLocalKTFArchivesStartMainClass` | `internal/platform/ktf` | `WFEATURE_KTF_START_ACCEPTANCE=1` | rung 5 |
| `TestLocalKTFArchivesRenderFirstFrame` | `internal/platform/ktf` | `WFEATURE_KTF_FRAME_ACCEPTANCE=1` | rung 6 |
| `TestLocalKTFArchivesSustainAFrame` | `internal/platform/ktf` | `WFEATURE_KTF_SUSTAINED_ACCEPTANCE=1` | rung 7 |
| `TestLocalKTFArchivesAnswerAKey` | `internal/platform/ktf` | `WFEATURE_KTF_INTERACTIVE_ACCEPTANCE=1` | rung 8 |
| `TestLocalKTFStoppedScreenAnswersEveryKey` | `internal/platform/ktf` | `WFEATURE_KTF_STOPPED_PROBE=1`, `WFEATURE_KTF_STOPPED_ARCHIVE` | every key against one archive's settled screen |
| `TestLocalSubscriberReceiptRecognition` | `internal/platform/ktf` | `WFEATURE_KTF_RECEIPT_ARCHIVE` | the recognized subscriber-receipt revision against its archive |
| `TestLocalOwnerRecordArchive` | `internal/platform/ktf`, `internal/platform/lgt` | `WFEATURE_KTF_OWNER_RECORD_ARCHIVE`, `WFEATURE_LGT_OWNER_RECORD_ARCHIVE` | registry entries `ktf.save_subscriber_identity` and the second `lgt.save_subscriber_identity`: selection for each handset, and for KTF a first launch on an empty save root |
| `TestLocalSaveOwnerArchive` | `internal/platform/ktf` | `WFEATURE_KTF_SAVE_OWNER_ARCHIVE` | the second `ktf.save_subscriber_identity` entry and `ktf.null_page_memory`: selection for each handset, the saves a first launch replaces, and play on an empty save root |
| `TestLocalDialFailureArchive` | `internal/platform/ktf` | `WFEATURE_KTF_DIAL_FAILURE_ARCHIVE` | registry entry `ktf.dial_failure_notice`: the rewritten dial callback and the options record a first launch leaves |
| `TestLocalDataServiceLockArchive` | `internal/platform/lgt` | `WFEATURE_LGT_DATA_SERVICE_LOCK_ARCHIVE` | registry entry `lgt.data_service_lock`: the network scene's state after agreeing, answered and not |
| `TestLocalSaveSubscriberKeyArchive` | `internal/platform/ktf` | `WFEATURE_KTF_SAVE_SUBSCRIBER_KEY_ARCHIVE` | registry entry `ktf.save_subscriber_key`: the capture's options read as the title's own on the implicit handset, rewritten with a configured handset and with compatibility disabled |
| `TestLocalSaveFileTimeArchive` | `internal/platform/ktf` | `WFEATURE_KTF_SAVE_FILE_TIME_ARCHIVE` | registry entry `ktf.save_file_time`: the capture's save survives a first launch with compatibility enabled and disabled |
| `TestLocalNullPageArchive` | `internal/platform/lgt` | `WFEATURE_LGT_NULL_PAGE_ARCHIVES` (a path list) | registry entries `lgt.null_page_memory`: the weapon key in the opening, and a record without the page restoring with it |
| `TestLocalAuthenticationAllowanceArchive` | `internal/platform/lgt` | `WFEATURE_LGT_AUTHENTICATION_ALLOWANCE_ARCHIVES` (a path list) | registry entries `lgt.authentication_allowance`: the setup record after one failure, and none with compatibility disabled |
| `TestLocalKTFClientCheckpoint` | `internal/platform/ktf` | `WFEATURE_KTF_CALL_ARCHIVE` | a restored client against its source over later rounds |
| `TestLocalKTFCallCheckpointInventory` | `internal/platform/ktf` | `WFEATURE_KTF_CALL_ARCHIVE` | the pending call shapes of an archive (report) |
| `TestLocalNativeCheckpointContinuation` | `internal/platform/ktf` | `WFEATURE_KTF_NATIVE_CHECKPOINT_ACCEPTANCE=1` | native-package checkpoints continue as the run did |
| `TestLocalKTFNativePackageParses` | `internal/platform/ktf` | `WFEATURE_KTF_NATIVE_ACCEPTANCE=1` | the earlier native package parses |
| `TestLocalKTFNativePackageRuns` | `internal/platform/ktf` | `WFEATURE_KTF_NATIVE_ACCEPTANCE=1` | the earlier native package boots and runs its frame |
| `TestLocalKTFNativePackageScreenshot` | `internal/platform/ktf` | `WFEATURE_KTF_NATIVE_ACCEPTANCE=1`, `WFEATURE_KTF_NATIVE_SHOT` | its screen after a key route, as a PNG |
| `TestLocalKTFStorageInventory` | `internal/platform/ktf` | `WFEATURE_KTF_STORAGE_INVENTORY=1` | storage tables of the local descriptor archives (report) |
| `TestLocalKTFNativeStorageInventory` | `internal/platform/ktf` | `WFEATURE_KTF_STORAGE_INVENTORY=1` | file tables of the authored native packages (report) |
| `TestLocalRegenerateWIPISurfaceReference` | `internal/platform/ktf` | `WFEATURE_WIPI_REFERENCE_SOURCE` | rewrites `testdata/wipi_java_surface.txt` |
| `TestLocalBreakpointProbe` | `internal/platform/ktf` | `WFEATURE_BREAKPOINT_ARCHIVE` | registers and memory at guest addresses ([CLI](cli.md)) |
| `TestLocalDisassembleProbe` | `internal/platform/ktf`, `internal/platform/lgt` | `WFEATURE_DISASSEMBLE_ARCHIVE`, `WFEATURE_DISASSEMBLE_RANGES` | guest code ranges as hex ([CLI](cli.md)) |
| `TestLocalSymbolizeProbe` | `internal/platform/ktf` | `WFEATURE_SYMBOLIZE_ARCHIVE` | AOT method names for crash addresses ([CLI](cli.md)) |
| `TestLocalNativeWatchProbe` | `internal/platform/ktf` | `WFEATURE_NATIVE_WATCH_ARCHIVE`, `WFEATURE_NATIVE_WATCH_OFFSETS` | what writes a word of an earlier-package title ([CLI](cli.md)) |
| `TestLocalLGTArchivesBootAndPaint` | `internal/platform/lgt` | `WFEATURE_LGT_ACCEPTANCE=1` | rung 1 |
| `TestLocalLGTArchivesSustainAFrame` | `internal/platform/lgt` | `WFEATURE_LGT_SUSTAINED_ACCEPTANCE=1` | rung 2 |
| `TestLocalLGTArchivesAnswerAKey` | `internal/platform/lgt` | `WFEATURE_LGT_INTERACTIVE_ACCEPTANCE=1` | rung 3 |
| `TestLocalLGTCheckpointsContinueIdentically` | `internal/platform/lgt` | `WFEATURE_LGT_CHECKPOINT=1` | quick save and load over the local archives ([LGT checkpoints](#lgt-checkpoints)) |
| `TestLocalLGTCollectionKeepsTheFrame` | `internal/platform/lgt` | `WFEATURE_LGT_COLLECT_PROBE=1` | a collection leaves what a title draws unchanged |
| `TestLocalLGTStorageInventory` | `internal/platform/lgt` | `WFEATURE_LGT_STORAGE_INVENTORY=1` | storage tables of the local archives (report) |
| `TestLocalCertificateMessageSelection` | `internal/platform/lgt` | `WFEATURE_LGT_CERTIFICATE_MESSAGE_ARCHIVE` | registry entry `lgt.certificate_message` against its archive |
| `TestLocalSaveSubscriberArchive` | `internal/platform/lgt` | `WFEATURE_LGT_SAVE_SUBSCRIBER_ARCHIVE` | registry entry `lgt.save_subscriber_identity` |
| `TestLocalArchivedSubscriberFirstLaunch` | `internal/platform/lgt` | `WFEATURE_LGT_SAVE_SUBSCRIBER_ARCHIVE`, `WFEATURE_LGT_OWNER_RECORD_ARCHIVE` | both recognized archives started on an empty save root, with the comparison as packaged and accepted |
| `TestLocalColorKeyCalibrationArchive` | `internal/platform/lgt` | `WFEATURE_LGT_COLOR_KEY_ARCHIVE` | registry entry `lgt.color_key_sample_origin` |
| `TestLocalDirectFramebufferOriginArchive` | `internal/platform/lgt` | `WFEATURE_LGT_DIRECT_ORIGIN_ARCHIVE` | registry entry `lgt.direct_framebuffer_origin` |
| `TestLocalImageFramebufferOriginArchive` | `internal/platform/lgt` | `WFEATURE_LGT_IMAGE_ORIGIN_ARCHIVE` | registry entry `lgt.image_framebuffer_origin` |
| `TestLocalFramebufferOriginArchive` | `internal/platform/lgt` | `WFEATURE_LGT_ORIGIN_ARCHIVE` | registry entry `lgt.visible_framebuffer_origin` |
| `TestLocalRecordTableArchive` | `internal/platform/lgt` | `WFEATURE_LGT_RECORD_TABLE_ARCHIVE` | registry entry `lgt.record_table_terminator` |
| `TestLocalPackagedCertificateArchive` | `internal/platform/lgt` | `WFEATURE_LGT_PACKAGED_CERTIFICATE_ARCHIVE` | registry entry `lgt.packaged_certificate` |
| `TestLocalAPIDemandProbe` | `internal/platform/lgt` | `WFEATURE_API_DEMAND_ARCHIVE` | the members an LGT Java title links against ([CLI](cli.md)) |
| `TestLocalLGTLoadCostProbe` | `internal/platform/lgt` | `WFEATURE_PERF_ARCHIVE` | what a routed run costs the host; a `make pgo` run ([armcore](armcore.md)) |
| `TestLocalSKTArchivesBootAndPaint` | `internal/platform/skt` | `WFEATURE_SKT_ACCEPTANCE=1` | rung 1 |
| `TestLocalSKTArchivesSustainAFrame` | `internal/platform/skt` | `WFEATURE_SKT_SUSTAINED_ACCEPTANCE=1` | rung 2 |
| `TestLocalSKTArchivesAnswerAKey` | `internal/platform/skt` | `WFEATURE_SKT_INTERACTIVE_ACCEPTANCE=1` | rung 3 |
| `TestLocalSKTArchiveSoundsDecode` | `internal/platform/skt` | `WFEATURE_SKT_ACCEPTANCE=1` | every SMAF resource decodes |
| `TestLocalClipCompatibilityArchive` | `internal/platform/skt` | `WFEATURE_SKT_CLIP_ARCHIVE` | registry entry `skt.inclusive_set_clip` |
| `TestLocalResumeCompatibilityFingerprints` | `internal/platform/skt` | `WFEATURE_SKT_RESUME_ARCHIVES` | registry entry `skt.resume_without_start`, over archives separated as `PATH` is |
| `TestLocalResumeThroughStartFingerprints` | `internal/platform/skt` | `WFEATURE_SKT_RESUME_THROUGH_START_ARCHIVES` | registry fix `skt.resume_through_start`, over archives separated as `PATH` is |
| `TestLocalTutorialCompatibilityFingerprint` | `internal/platform/skt` | `WFEATURE_SKT_TUTORIAL_ARCHIVE` | registry entry `skt.tutorial_name_cache` |
| `TestLocalSKTArchiveCost` | `internal/platform/skt` | `WFEATURE_SKT_COST_ARCHIVE` | a run for the Go profiler ([JVM](jvm.md)) |
| `TestLocalSKTCheckpoint` | `internal/session` | `WFEATURE_SKT_CHECKPOINT_ACCEPTANCE=1` | SKT checkpoints over the local archives ([SKT checkpoints](skt-checkpoints.md)) |
| `TestLocalKTFNativeAutomaticScreen` | `internal/session` | `WFEATURE_KTF_NATIVE_120_SCREEN`, `WFEATURE_KTF_NATIVE_176_SCREEN`, `WFEATURE_KTF_NATIVE_DEFAULT_SCREEN` | OS path lists for checking automatic picker and runtime sizes and an explicit handset override |
| `TestLocalEarlierKTFPackageIsOnePlatformNeutralSession` | `internal/session` | `WFEATURE_KTF_NATIVE_ACCEPTANCE=1` | the earlier KTF package through the shared session |
| `TestLocalScriptInstallIdentity` | `internal/session` | `WFEATURE_SKT_SCRIPT_IDENTITY_ARCHIVE` | registry entry `skt.script_install_identity` through the shared session: a first launch on an empty save root, with compatibility disabled and enabled, and a quick load |
| `TestLocalSessionRunsTheEarlierKTFPackage` | `internal/webhost` | `WFEATURE_KTF_NATIVE_ACCEPTANCE=1` | the earlier KTF package over the page's protocol |
| `TestLocalCheatProbe` | `internal/webhost` | `WFEATURE_CHEAT_ARCHIVE` | the page's cheat path against a real archive ([CLI](cli.md)) |
| `TestLocalStartEndingProbe` | `internal/webhost` | `WFEATURE_ENDING_ARCHIVE` | the two runs a self-installing title takes ([CLI](cli.md)) |
| `TestLocalSessionCostProbe` | `internal/webhost` | `WFEATURE_PERF_ARCHIVE` | what a page's session costs the host; a `make pgo` run ([armcore](armcore.md)) |

## Local acceptance

`make acceptance` runs `go run ./internal/tools/acceptance $(ARGS)` over the
ignored local corpus in `var/games/{ktf,lgt,skt}`; it runs nowhere else and is
not part of `make test`. Each stage is an opt-in `go test` run enabled by one
variable, read through `go test -json`, with one subtest per archive. A stage
can also be run alone:

```sh
WFEATURE_SKT_ACCEPTANCE=1 go test -run TestLocalSKTArchivesBootAndPaint -v ./internal/platform/skt
```

| Platform | Rung | Stage | Test | Variable |
| --- | ---: | --- | --- | --- |
| KTF | 1 | parse | `TestLocalKTFArchivesParse` | `WFEATURE_KTF_ACCEPTANCE` |
| KTF | 2 | initialize | `TestLocalKTFArchivesInitialize` | `WFEATURE_KTF_EXECUTE_ACCEPTANCE` |
| KTF | 3 | load | `TestLocalKTFArchivesLoadMainClass` | `WFEATURE_KTF_LIFECYCLE_ACCEPTANCE` |
| KTF | 4 | construct | `TestLocalKTFArchivesConstructMainClass` | `WFEATURE_KTF_CONSTRUCT_ACCEPTANCE` |
| KTF | 5 | start | `TestLocalKTFArchivesStartMainClass` | `WFEATURE_KTF_START_ACCEPTANCE` |
| KTF | 6 | frame | `TestLocalKTFArchivesRenderFirstFrame` | `WFEATURE_KTF_FRAME_ACCEPTANCE` |
| KTF | 7 | sustained | `TestLocalKTFArchivesSustainAFrame` | `WFEATURE_KTF_SUSTAINED_ACCEPTANCE` |
| KTF | 8 | interactive | `TestLocalKTFArchivesAnswerAKey` | `WFEATURE_KTF_INTERACTIVE_ACCEPTANCE` |
| LGT | 1 | boot | `TestLocalLGTArchivesBootAndPaint` | `WFEATURE_LGT_ACCEPTANCE` |
| LGT | 2 | sustained | `TestLocalLGTArchivesSustainAFrame` | `WFEATURE_LGT_SUSTAINED_ACCEPTANCE` |
| LGT | 3 | interactive | `TestLocalLGTArchivesAnswerAKey` | `WFEATURE_LGT_INTERACTIVE_ACCEPTANCE` |
| SKT | 1 | boot | `TestLocalSKTArchivesBootAndPaint` | `WFEATURE_SKT_ACCEPTANCE` |
| SKT | 2 | sustained | `TestLocalSKTArchivesSustainAFrame` | `WFEATURE_SKT_SUSTAINED_ACCEPTANCE` |
| SKT | 3 | interactive | `TestLocalSKTArchivesAnswerAKey` | `WFEATURE_SKT_INTERACTIVE_ACCEPTANCE` |
| SKT | — | sound | `TestLocalSKTArchiveSoundsDecode` | `WFEATURE_SKT_ACCEPTANCE` |

The sound stage asks whether every SMAF resource decodes; it is not a rung, so
a title whose sounds fail has not fallen down the ladder. The KTF construct
and start rungs run the constructor and `startApp` under the Host service
allowance. The start rung uses the same launcher setup as a session, with an
empty save root per archive, so it exercises the handset selected for the
saves visible on first launch. The SKT rungs drive an archive whose
executable is a native `.daf` program through the session a Host starts it
with (the SKT Clet engine), and a MIDlet as before. The interactive
judgment (settle, hold, release, compare, and *unanswerable* when the screen
never settles) and the rules for settling again and for a second launch live in
`internal/ladder`, shared by all three platforms.
`WFEATURE_<platform>_SUSTAIN_TICKS` and `WFEATURE_<platform>_HOLD_TICKS` widen
the sustained and interactive windows for an investigation.

**Opening and first-frame controls.** KTF initialization, load, construction
and start use the session step allowance, subject to `WFEATURE_KTF_MAX_STEPS`.
If none of the five keys moves a settled opening, the probe checks one
press-length interval with nothing held and then retries fire once if the
screen stayed quiet. Automatic movement restarts settling. The two idle
windows together allow 65,536 ticks. Each idle observation has a separate
billion-instruction ceiling checked between ticks. Exhaustion reports an
error for that archive. The stage timeout still limits the whole Go test.

An LGT title that only presented black after its normal boot window gets
one fire press for up to 16 ticks. The probe releases it even on error and
requires lit pixels. The interactive test then settles the screen and needs
another key. A certificate and data export without an application is a
reported skip in the platform folder. Automatic detection does not claim it.

A cache-disabled check on eight KTF and four LGT archives covered the five
earlier failures, three long input probes and four controls. The three
lower KTF probes had rejected a launch at ten million instructions. All
eight reached a first frame with the session allowance. Three workers had
kept polling at 0, 16.667 or 33.334 ms. One now answered fire and two kept
animating through the settle window. On a fourth title the initial press
preceded the notice's input threshold. Both launches stayed on that notice
for 65,536 idle ticks with the original sequence. Fire after 64 quiet ticks
changed it within two ticks. Six KTF input probes passed, two were inconclusive.

One LGT title remained black through 1,200 idle ticks on both visits.
Pressing fire at tick 60 or 300 produced content two ticks later and a
separate press changed the settled screen in 14 ticks. Five files in a
second export also occur in the complete installation. That export was
skipped on all three rungs, and the other three packages passed. All eleven
executable packages completed separate release CLI runs on empty saves and
again on their own writes. Both endpoint images were inspected for each.
Reaching an introduction or notice alone does not establish gameplay.

```sh
make acceptance                                  # all three platforms, compared with the newest record
make acceptance ARGS="-platform ktf"
make acceptance ARGS="-cache=false"              # measure every archive again
make acceptance ARGS="-since ''"                 # no comparison
make acceptance ARGS="-games 'var/games/one,var/games/two' -exclude broken -out var/acceptance/sweep"
go run ./internal/tools/acceptance -compare old.ndjson new.ndjson
```

| Flag | Default | Meaning |
| --- | --- | --- |
| `-platform` | `ktf,lgt,skt` | platforms to run, comma separated; also narrows a `-games` sweep |
| `-out` | `var/acceptance` | directory for `<date>.md` and `<date>.ndjson` |
| `-since` | `auto` | record file to compare with: a path, `auto` for the newest in `-out` other than today's, or empty for none |
| `-cache` | `true` | carry an archive's row forward when its bytes and the build identity are unchanged |
| `-games` | empty | sweep these comma-separated directories recursively instead of the three platform folders |
| `-exclude` | empty | directories a `-games` sweep does not enter, by base name or by path relative to the swept root |
| `-timeout` | `60m` | `go test` timeout for one stage |
| `-compare` | `false` | run no probes; compare the two record files given as arguments and print the difference |

The Markdown report lists what was in each corpus, one table per stage (with a
carried-forward column), failures grouped by cause (`why_class`), what no
platform claimed, and what changed since the compared run. The NDJSON file has
one run line and one line per file in every corpus, including files no probe
picked up; its schema is described in
[one archive, one line](history/testing.md#implementation-one-archive-one-line).
Both files name the games, so both stay under the ignored `var/`. When quoting a
run, cite its date and record the corpus, archive identity, source revision,
profile, save setup, stages attempted, outcomes and limits.

On 2026-11-23, the focused KTF run compared `ac5055d` with its working-tree
fixes for two descriptor archives (`06a9c63e8251`, `d5d1157c93c3`). Both
advanced from construction to passing all eight rungs. Separate release runs
used the implicit handset and a fresh save root for each archive. On both
launches the Clet reached its running stage and responded to the action key.
The Jlet played a complete deal, settled the score and dealt again. Its second
launch offered the saved game and accepted a card at the table. It recorded
one guest `showNotify` exception on each launch. The release Chromium client
also reached both play screens. The reports and paired final frames are in
`var/acceptance/ktf-launch-20261123/`.

- **Exit status.** The acceptance tool returns 0 when every stage is complete,
  even if individual archives failed. It returns 1 when a stage could not run
  or returned incomplete results, and 2 for setup or report-writing errors.
  The `make` and `go run` wrappers can use different nonzero exit codes.
- **Stage coverage.** Each probe must return exactly one pass, skip or failure
  for each uncached ZIP in its corpus. The inventory and all platform probes
  ignore filenames beginning with a dot, including macOS `._*.zip` metadata.
  The runner checks subtest names even on a full run without a filter.
  Other surveyed files remain in the records.
  Go replaces spaces with underscores and numbers repeated subtest names
  in filename order. The runner matches those suffixes to the original ZIPs
  and remeasures files whose base subtest name was ambiguous in either run.
  The runner removes `WFEATURE_KTF_ONLY` from KTF probe processes so the
  numbering stays consistent. Direct `go test` runs still honor that filter.
  A timeout after an archive failure can leave a partial result. Check the
  stage error in the NDJSON header and the **Incomplete stage** warning in
  the report. Both files retain the results received before the interruption.
  If the parent test fails before reporting any archives, its diagnostic
  appears in the stage error without creating an archive row.
  If a stage answers more than once for a ZIP, the stage totals include all
  replies. The archive gets no grade from that stage and runs again next time.
  Other archives with complete, unique results remain eligible for reuse.
- **Carried rows.** A row is carried only when the file's SHA-256, the build
  identity (the commit, plus a digest of the diff and untracked files on a
  modified checkout), the operating system, the architecture and the Go version
  all match. The cache reads today's earlier record when there is one, otherwise
  the `-since` record. A carried row keeps its original `measured_run`; it is
  not a new measurement.
- **Sweeps.** With `-games`, `detect.Classify` decides each file's platform,
  each group directory becomes a corpus named `<directory> (<platform>)`, and
  files no platform claims remain reported outcomes. Sweeps also skip dot
  files. Use a separate `-out` for a one-off sweep, because the delta lines
  runs up by corpus name.
- **Comparisons.** Rows match by corpus name and archive, so compare the same
  corpora and stages. A record written from another worktree, or with absolute
  rather than relative directories, needs the path prefix stripped from its
  corpus names before `-compare` (as in
  [whole-corpus acceptance against 0.5.2](#whole-corpus-acceptance-against-052)).

The probes behind each rung, the reasoning for the ladder, the cache and the
sweep, and the CLI-driven investigation methods are recorded in
[testing history](history/testing.md#implementation-driving-a-real-title-and-reading-what-it-says).
The [CLI reference](cli.md) covers replay, frame comparison, API scans, guest
profiles and save inspection. Historical counts belong to their recorded runs.

Settling observes 64 frame samples and retains two rounds; the dated
comparison found no outcome change from four rounds. A changing screen leaves
an input question unanswered, which is not by itself an emulator failure. See
[settling evidence](history/testing.md#settling-settling-and-key-response-validation).

## Browser and device acceptance

Go handler tests and Node client tests are ordinary gates. The browser
runners under `web/acceptance/` use an external Playwright installation.
Set `PLAYWRIGHT_MODULE` to its `index.mjs`. Run each browser route with
`chromium` and `webkit` as the last argument. The table marks the runners
that run without a browser or use a native emulator or simulator.

| Runner | Arguments | Section |
| --- | --- | --- |
| `multi.mjs` | `SERVER [chromium\|webkit]` | Same executable in both modes, separate browser accounts, ordinary saves, quick slots, backups, owner binding and offline access. |
| `account-database.mjs` (no browser) | `SERVER` | Two instances of the packaged server share accounts, saves, revocation and retry limits. |
| `pwa.mjs` | `BASELINE_SERVER CANDIDATE_SERVER` | [PWA release acceptance](pwa-acceptance.md) |
| `keypad-grid.mjs` | `SERVER` | [Grid keypad](#grid-keypad) |
| `rapid-fire.mjs`; `rapid-fire-load.mjs` (no browser) | `SERVER`; `SERVER [SECONDS_PER_PHASE]` | [Rapid-fire input](#rapid-fire-input) |
| `gamepad.mjs` | `SERVER` | [Game controllers](#game-controllers) |
| `android-gamepad.mjs` | `REGISTER.json` | [The Android app on an emulator](#the-android-app-on-an-emulator) |
| `ios-gamepad.mjs` (no Playwright) | none; `IOS_RUNTIME` | [The iOS app on a simulator](#the-ios-app-on-a-simulator) |
| `android-lifecycle.mjs` (no Playwright) | none; `ANDROID_SERIAL`, `ADB` | [The Android app's lifecycle on an emulator](#the-android-apps-lifecycle-on-an-emulator) |
| `ios-lifecycle.mjs` (no Playwright) | none; `IOS_RUNTIME`, `IOS_APP_SWIFT` | [The iOS app on a simulator](#the-ios-app-on-a-simulator) |
| `fullscreen.mjs` | `SERVER` | [Full-screen layout](#full-screen-layout) |
| `frame-delivery.mjs` | `SERVER`; `WFEATURE_FRAME_ARCHIVE` | [Frame delivery](#frame-delivery) |
| `checkpoint-skt.mjs` | `SERVER` | [SKT execution checkpoints](#skt-execution-checkpoints) |
| `audio-live.mjs` | `DEBUG_SERVER`; `WFEATURE_AUDIO_ARCHIVE` | [Live audio session acceptance](#live-audio-session-acceptance) |
| `audio-pcm.mjs`, `audio-load.mjs` | none (request interception) | [Native audio rendering](#native-audio-rendering-acceptance), [native cost](#native-cost-of-the-largest-sound-loads) |
| `audio-presentation.mjs` | none (its own loopback server); `WFEATURE_AUDIO_NO_WORKLET` | [Native audio rendering](#native-audio-rendering-acceptance) |
| `audio-controls.mjs`, `audio-gain.mjs`, `audio-midi-state.mjs`, `audio-ownership.mjs`, `audio-resume.mjs`, `audio-timing.mjs` | `URL` of a static server for `web/`; `WFEATURE_AUDIO_NO_WORKLET` | [Native audio rendering](#native-audio-rendering-acceptance) |

The runners use authored fixtures, or a local archive copied into a scratch
library where a variable names one, with isolated save directories; they never
change a person's library or saves. A runner that starts a server removes its temporary
`var/ext/<run>` tree after stopping it; reports, screenshots and isolated saves
stay under `var/acceptance/` for diagnosis. The installation's root
`var/ext/.adopted` marker and user uploads are outside those temporary trees.

Local Chromium and WebKit records also cover selected retention/takeover,
reconnect, restart, native-text and save-confirmation routes. Automated
composition events are not evidence of a physical phone keyboard or desktop IME
behaving correctly. A mocked bitmap decoder does not establish decoding in a
real browser.

The WebKit Blob failure did not recur in the 2026-09-12 instrumented routes
([WebKit observations](history/testing.md#webkit-webkit-frame-decoding-investigation))
and recurred during the 2026-09-30 SKT retained-session reload route
([resume investigation](history/skt.md#skt-resume-2026-09-30-validation)). Its cause is
unresolved. On recurrence, preserve the lifecycle phase, browser version, Blob
properties, origin/navigation and server frame evidence.

On 2026-11-27, Chromium and WebKit each ran `multi.mjs` against the extracted
darwin/arm64 release executable. Both recovered personal progress after a
mode switch and kept two players' ordinary saves, quick slots and restores
separate. The host tests started five accounts on one archive, raced starts
for one account and advanced a test clock through a parked game's deadline.
Two fresh accounts also ran a local SKT archive with the implicit handset,
changed an in-game setting, restarted from their own saves and exported
their records. Android WebView and the iOS simulator exercised the personal
picker and save paths. [Server operation](running.md#shared-hosting)

[PWA release acceptance](pwa-acceptance.md) defines the two-version upgrade
check and the physical-device steps. No automated route establishes
installation, service-worker replacement on a phone, audible audio
activation/recovery, real touch, real-phone suspension or saved progression;
each needs an explicit route and observation.

### Shared hosting review

Chromium and WebKit each passed all 13 `multi.mjs` checks on the release
build. Both resumed the original game after its proposed replacement was
removed, kept the game hidden across reloads after an interrupted logout,
and recovered the same open tab after the server restarted.

The Go tests cover overlapping storage roots and dangling links, HTTPS origins
behind a local proxy, login revocation between servers, and the original
personal KTF save URL. The listing and export routes return HTTP 413 when an
owner's tree exceeds the entry or byte budget. Session tests cover competing
starts, occupied save directories, and damaged checkpoints. A successful
replacement using the same saves holds the directory claim through the
original game's final writes.

Startup tests cover the TLS key's resolved target and its renewal location
across the web, personal and per-account save roots. Unix host tests check
the permissions on fresh and existing per-account roots and on adjacent
personal saves. The web account tests check redirect rejection on both
password submissions.

Account tests advance a test clock through every login cooldown, the
15-minute cap, expiry and successful sign-in. Two stores on the same database
exercise concurrent failures and restart. HTTP tests compare the complete
responses for registered and unregistered IDs, including the remaining
`Retry-After` value. The browser suite submits both kinds of failed login
and signs in a different player during the wait.

Account startup creates the database with private permissions before SQLite
opens it. The lock regression test keeps a read transaction open through a
second, rejected startup and checks from a separate process that the reader
still holds its file lock.

`node web/acceptance/account-database.mjs SERVER` starts with an empty database
under an installation path containing URL punctuation and Unicode. Two instances
race to register the same ID and share one cooldown across concurrent login
attempts. The check reads back bound and private saves and revokes a session
on the peer. A fresh process then opens the same database and verifies those
saves, the session revocation and the remaining retry deadline. The desktop
smoke jobs run this check on Windows, macOS and Linux.

Two new accounts each played a local SKT archive twice on the implicit
handset, starting with empty saves. Both accepted keypad input, displayed
gameplay on the first launch and the in-game pause menu on relaunch, and
exported their own ordinary saves. The same archive passed boot, sustained
execution, interactive input and sound at the same stages as the previous
run. [Shared hosting](running.md#shared-hosting) · [Session control](session.md#retention-and-control)

### Shared hosting performance

The [three-vendor performance audit](shared-host-performance.md) covers the
619-archive shared library, mixed-account load, idle polling and the cost of
holding a disconnected game for five minutes.

PR #294 at `e01e1b7` was measured on an eight-core Apple M1 with 16 GiB,
Go 1.27.4, the PGO release server, local SQLite and loopback HTTPS and WSS.
`GOMAXPROCS` limited Go parallelism on this machine. A deployment's CPU
quota, disk latency and mix of games need measurements on that host.

#### Running and parked games

Each row started a fresh server. Each player used a separate account, empty
saves and the default handset. Protocol 2 clients requested WebP and drained
picture and audio messages. Starting 1.6 seconds after the first pictures,
each client tapped four times per second for 12 seconds, first Fire, then
direction keys. The SKT run reached a map dialog and the KTF run reached a
name-entry screen. Each client then parked its game and disconnected.
CPU is the change in server process CPU time over wall time, with 100% equal
to one core. Parked CPU and end-of-window resident memory (RSS) were taken
over 5.2 seconds with all sockets closed.

| Archive SHA-256 prefix | GOMAXPROCS | Players | Active CPU | Pictures/s per player | Parked CPU | Parked process RSS |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| SKT Java `0ed66634d3dc` | 8 | 1 | 90% | 7.3 | 103% | 49 MiB |
| Same SKT archive | 8 | 4 | 354% | 7.4 | 409% | 107 MiB |
| Same SKT archive | 2 | 4 | 181% | 5.4–5.9 | 200% | 137 MiB |
| KTF `5f6037b8852b` | 8 | 4 | 58% | 13.8–13.9 | 0% | 133 MiB |

All accounts resumed, stopped and started the same archive again over their
own saves. The four-player processes measured 0% CPU after the games stopped.
In a separate one-player SKT run, 4.25 of 4.52 sampled CPU seconds (94%)
were under `VM.runGuestThread` while parked. The host stops ticking and calls
the MIDlet's `pauseApp`. A Java worker started in its own Go goroutine can
keep executing after that callback returns. [Host park](../internal/webhost/session.go) · [SKT lifecycle](../internal/platform/skt/runtime.go) · [JVM threads](../internal/jvm/builtins.go)

Shared hosting retains one game per account for up to five minutes after
disconnect, with no host-wide limit. An operator-set budget for starting,
active and parked games would bound admission. Reserve capacity before
opening the archive and allow a player to resume an already reserved slot.
[Session retention](session.md#retention-and-control)

##### Why the parked SKT game used a core

On the same stationary map dialog, the release server used 103% CPU with
the page attached and 104% after disconnect. The attached client received
zero new pictures in five seconds. The earlier 90% active measurement
included advancing through the opening screens.

The guest's `d.run()` calls `Thread.yield()` on every pass. At bytecode
offset 63, state 5 jumps directly to the redraw flag test at 2265. With the
flag clear, the worker checks for exit and starts the loop again. Key events
arrive through separate callbacks. The MIDlet's entire `pauseApp()` is a
return instruction. SKT's yield implementation returns immediately, and the
JVM continues granting instruction budgets in the paused state. [JVM yield](../internal/jvm/builtins.go#L277) · [SKT instruction budget](../internal/platform/skt/runtime.go#L282) · [CLDC thread API](https://docs.oracle.com/javame/config/cldc/ref-impl/cldc1.0/jsr030/java/lang/Thread.html)

An instrumented build counted 2.92 million loop passes in five seconds
attached to the stationary map, then 2.86 million in five seconds parked.
Both windows stayed in state 5, with zero guest sleep calls and the redraw
flag clear on every check. The nested JAR inspected with `javap` has SHA-256
prefix `6367a15d206d`. The outer archive inventory is REA evidence
`ev_45d165c95d997754a5d3c910b9fac734ae9f79e94e361638e90348a1aba557dc`.

**Retention tradeoff.** With only the shared timeout shortened to five
minutes, one abandoned session consumed 308–310 CPU seconds through expiry
in two fresh runs.
The process then measured 0% CPU and the same account could start again from
its ordinary saves. At this steady rate a ten-minute window would cost about
ten core-minutes while allowing five more minutes to recover the live scene.
The deadline test passed at both durations, including
last-moment resume, expiry, save-claim release and preservation of the
ordinary save and manual quick slot. Player return times were unmeasured.

A separate prototype parked the JVM workers at instruction boundaries after
`pauseApp` returned and released them before resume or destroy. Parked CPU
measured 0% over five seconds. Reconnecting restored the same map dialog,
and the Clear key opened the in-game menu. This check covers one SKT Java
archive. Replacement, shutdown and workers blocked inside other platform
calls still need coverage before shipping this behavior. [JVM worker suspension](../internal/jvm/thread_checkpoint.go#L36)

#### Login and game commands

The server runs PBKDF2-HMAC-SHA256 outside the write transaction, with
four hash slots per store. Registration and password verification use it.
Subsequent requests use a 30-day token. Game commands look up its SHA-256
digest in SQLite, and each open socket repeats the lookup every five seconds.
The following valid HTTPS logins used 20 single requests and eight waves of
eight distinct accounts, with the server otherwise idle. [Account store](../internal/accounts/store.go) · [Socket checks](../internal/webhost/account.go)

| GOMAXPROCS | Single login p50 | Eight simultaneous logins p95 | Throughput during login waves |
| ---: | ---: | ---: | ---: |
| 8 | 68 ms | 146 ms | 55 logins/s |
| 2 | 67 ms | 283 ms | 28 logins/s |

With one SKT game running and `GOMAXPROCS=2`, eight other accounts signed
in together. The active socket sent eight acknowledged game commands at
40 ms intervals during each wave, alternating with a quiet control window.
The command cancelled an unopened text editor and went through the same
authorization and dispatch path as keys. Each build ran twice in opposite
order, with 64 command samples per condition per run. The range below spans
the two p95 measurements. A one-slot build changed only hash concurrency.

| Concurrent password hashes | Quiet command p95 | Command p95 during sign-ins | Login p95 during play |
| --- | ---: | ---: | ---: |
| 4 (current) | 0.52–0.54 ms | 247–346 ms | 411–432 ms |
| 1 (experiment) | 0.51–0.53 ms | 130–152 ms | 562–563 ms |

On a small host, a configurable hash slot count can protect game response
time at the cost of a longer login queue. The current 600,000 rounds match
the work factor OWASP recommends for this PBKDF2 variant. [Password Storage Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Password_Storage_Cheat_Sheet.html#pbkdf2)

With eight concurrent readers and a warm local database, 5,000 token
lookups had a p95 of 0.37 ms through the store's single connection. The
authenticated game list rebuilt 619 entries and returned 92 kB per request.
Its HTTPS p95 was 4.4 ms with one reader and 15 ms with eight. These
measurements support keeping the per-command revocation check.

#### Game startup

An ordinary web launch calls `session.Inspect` before admitting the game,
then `session.Start` inspects the same bytes again. Two runs of 40 inspections
each, with the archive already in memory, cost 4.9–5.7 ms and 1.62 MiB of
allocations per SKT inspection, 22.7–23.5 ms and 10.05 MiB per KTF
inspection. Reusing the verified summary within a single launch would remove
one inspection for every player starting a game. [Web launch](../internal/webhost/session.go) · [Session startup](../internal/session/session.go)

### Shared-host idle CPU

The November 2026 comparison used the `-multi` release server, Go 1.27.4,
the server PGO profile and an eight-core Apple M1. CPU percentages are per
process, with 100% representing one fully occupied core.

- Each of the 82 local SKT Java archives and eight early KTF native archives
  started on the implicit handset with empty saves and then on its own first
  launch's saves. The last presented picture was inspected for each launch.
  With the parent build, 22 SKT Java archives used over 5% CPU in both
  600 ms parked samples. With worker suspension, the highest sample across
  both launches was 0.04%. Two archives reported pause and resume errors
  on both builds. One parent archive hit the 27-second cutoff on both
  launches and produced a splash screen on both runs of the new build.
  The two archives that restart a finished thread each went through three
  parks per launch. On both builds each had two live workers before the park,
  zero while parked and two after resume. Their two-second windows after
  resume recorded 20 and 19 frame presentations respectively on every cycle.
- On one Go execution slot, a connected KTF native storage prompt produced
  no changed pictures during six seconds without input. Across two runs it
  went from 97–98% CPU and 792,000–826,000 ticks/s to 0.5% CPU and 55–57
  ticks/s. Another native archive with a frame timer stayed at 19 ticks/s.
- On two Go execution slots, four independent accounts played one LGT, two
  SKT Java and one KTF game over HTTPS/WebSocket. Parking all four used
  173–198% CPU on the parent. Both new runs accumulated less than 0.01
  seconds of process CPU in the 5.2-second sample and retained 139–140 MiB
  RSS. A fifth account started the same LGT game from empty saves. It
  received 6.3–6.5 changed frames/s on the parent and 14.2–15.2 on the new
  build. The p95 round trip for a game control request went from 850–2,644 ms
  to 133–154 ms (24 acknowledgements per run). All four accounts reconnected,
  stopped and relaunched on their own saves. The machine also ran local QA
  jobs, so these timings describe this workload and host.

The reconnect check also ran both restartable SKT Java archives at 0.25× and
0.1×. Each retained two live workers after three disconnects at each speed.
A packaged MIDlet wrote an RMS record from a worker and joined a sleeping
thread in its listener. The parked process used under 0.2 ms of CPU in each
300 ms sample. On the idle KTF native screen, a CLI quick-load with a manual
clock completed 30 ticks in 22–33 µs without advancing guest time. A guest
handler that posted a second event ran it at the same guest instant on the
CLI and web tick paths, before a frame scheduled 7 ms later.

## Grid keypad

The contract is in [the web host reference](../web/README.md#grid-keypad);
release-facing instructions are in the root README.

The grid model and geometry suites cover preset topology, every legacy cell's
migration, action policies, connected shapes, holes, conflicts, settings
uniqueness, split/clear/undo, per-type reset, reload, corrupted records, unknown
versions and failed writes; with the rendered browser route they replace the
removed slider assertions. The recorded old preset table stays independent of
the new defaults. `keypad-refinement.test.mjs` records the version-1
seven-column schema on its own and checks paired-column migration, assigned and
cleared shapes, occupied holes, activation policies, independent empty halves,
split/reload, failed writes, per-type recovery and a concurrent old tab writing
its separate storage slot. `keypad-editor.test.mjs` drives the editor's event
handlers with DOM stubs: it reproduces the stale multiple-selection mode after
merging, then checks immediate assignment to the merged button, conflict
recovery and settings protection. Explicit font metrics check that single-cell
labels fit (including two-character names), that resizing or merging restores
the available font size, and that changing rapid-fire text refits without
accumulating shrink. The stubs do not establish real font rendering; the
browser route measures real range widths and no-wrap styles.
`service-worker.test.mjs` reproduces a late legacy navigation and overlapping
future workers; both failed before the cache repair.

```sh
PLAYWRIGHT_MODULE=/path/to/playwright/index.mjs \
  node web/acceptance/keypad-grid.mjs build/release/wfeature-server chromium
```

The runner uses the embedded client and an authored SKT canvas archive with
isolated runtime directories. It creates rectangle, L, T and ring buttons
through the editor, checks the hole's separate key and the native hit targets,
and observes the session's key messages. It covers mouse drag selection, touch
taps, keyboard/pointer shared ownership, duplicate pressed feedback, focused
activation, cancellation, blur, local-action exclusion, reload and full storage.
Chromium also supplies two browser touch contacts through its automation
protocol; these are not physical-device evidence.

Geometry checks cover 240×320, 320×480, 320×568, 390×844, 390×700, 768×1024,
844×390, 1280×900 and 1280×390 px windows plus explicit inputs for all four
safe-area insets. They wait for resized button positions, then check full width,
contact with the game wrapper, bottom alignment, overflow, the last cell's hit
target and unchanged saved coordinates. At 240×320 the first and last
start-menu controls must stay reachable by scrolling inside the game area.
Rapid-fire mode changes are checked after the authored game starts. The route
also loads a version-1 grid and checks paired columns and retained source
storage. It stops its server and reloads the cached page to establish offline
shell availability, not offline game execution; WebKit's forced-offline API is
avoided because of the navigation failure recorded in
[PWA acceptance](pwa-acceptance.md#recorded-result-2026-09-18).

The checkpoint route uses the grid positions while keeping its Java/SGS pixel,
input-epoch, ordinary-save and reconnect assertions. The two-version PWA route
edits a legacy cell or coarse grid, keeps the old records, and verifies the
migrated key and stored source after the new shell replaces the old one; it
waits for cache retirement after navigation, because the worker's fetch
lifetime can extend past the completed response.

The browser results, including the initial Chromium update-cache failure and
the version-34/35 to version-41 upgrades, are in the
[2026-10-08 validation record](history/testing.md#keypad-grid-validation-2026-10-08)
and its [final fourteen-column runs](history/testing.md#final-fourteen-column-browser-validation).
Physical-phone and real-game play observations are still open.

## Rapid-fire input

[Rapid-fire behavior and measurements](rapid-fire.md) records the deterministic
input tests, real WebSocket route, Chromium/WebKit checks, and the separate
server CPU probe. Its authored fixture does not establish all-game input cost.

## Game controllers

`gamepad.test.mjs` drives the controller reader with recorded controller states
and the page's real key holds: button and trigger thresholds, stick sectors and
their edge margin, the direction pad and the left stick sharing one key, sliding
between the right stick's number keys, page controls acting on the press, input
held back by the page, a control held across a reset staying dead, unrecognised
controllers and their resting axes, a hat switch handed over as one axis (all
eight directions and both rests, and one first seen pressed, which is an axis
until it rests), a lever that overshoots its range and an axis that reads
between a hat's steps (both levers), a four-position hat (a lever, never a
misread eight), two controllers on one key, disconnection, and the motor's
strength and refusals. `vibrate.test.mjs` checks that a controller's motor
takes the same requests under the same switch, and that a controller that
cannot be reached never disables the phone's own vibration.

The browser route gives the page a stand-in for `navigator.getGamepads` and the
connection events, then checks the real page against a server: key messages on
the socket, the lit keypad button and settings row, rebinding while a button is
held, the settings toggle, rapid fire, focus loss, the narrow-screen modal, an
unrecognised controller's own table, another's hat switch as four direction
rows, disconnection, and storage across reload:

```sh
PLAYWRIGHT_MODULE=/path/to/playwright/index.mjs \
  node web/acceptance/gamepad.mjs build/release/wfeature-server chromium
```

On 2026-10-15 its sixteen checks passed in Chromium and WebKit with the release
server and in Chromium with the debug server. On 2026-10-19 it gained a
seventeenth, a question answered with the controller (directions move between
the answers, B backs out, A presses the one in focus), and all seventeen passed
in Chromium and WebKit with a release server built from this tree; the
0.6.0-pre release server failed the new check at its first step, where the
controller could not move the focus off 취소. Later that day the check also
required the directions to stop at either end (LEFT and UP on 취소, and with no
answer in focus, stay on or go to 취소; RIGHT on the last answer stays there)
and Escape to take the controller's mark with the question; all seventeen
passed in Chromium and WebKit with a release server built from `main` with
#241, #242 and the follow-ups of #241's review, and the #241 page failed at
LEFT on 취소, which went round to the answer that goes through. It is not evidence about a
physical controller or an operating system's mapping of one. How a browser
hands over a controller it does not recognise was read from the browsers'
sources, not observed: Chrome numbers a HID axis by its usage less 0x30 on
macOS and Windows, so a hat switch (0x39) is `axes[9]`, normalised over its
logical range with nothing pressed past the end; Firefox on macOS normalises a
hat the same way; WebKit makes a hat four buttons.

### The Android app on an emulator

The app's own half (the activity, the web view's Gamepad API, the motors) is
checked on an emulator with a virtual controller. `adb shell hid` registers a
HID device from a real controller's report descriptor, so the kernel driver and
Android's key layout make it the same input device a paired controller is, and
its reports are the controller's own bytes. The script reads the page through
the web view's DevTools socket and starts nothing with a touch:

```sh
make mobile-android && adb install -r mobile/android/build/wfeature.apk
PLAYWRIGHT_MODULE=/path/to/playwright/index.mjs \
  node web/acceptance/android-gamepad.mjs microsoft_xboxones_register.json
```

The register command is the Xbox One S (Bluetooth) one from Android's own
hardware input tests, `cts/tests/tests/hardware/res/raw/` in the platform
source; it is not in this repository. `ANDROID_SERIAL` picks the device and
`ADB` the binary.

It checks that the controller reaches the page in the standard layout with no
touch since launch; that B sends 취소 and neither walks the page's history nor
leaves the app; every face button, shoulder, trigger, the hat's four
directions and a diagonal, both sticks, View, Menu toggling the settings and
Home sending nothing; that `playEffect` reaches the controller as an output
report; and that `navigator.vibrate` reaches the phone's motor
(`dumpsys vibrator_manager`).

On 2026-10-15, on a Pixel 10 Pro image of Android 37.1 with web view 154, it
passed with the app built from this tree and failed against the same tree
without its two Android fixes: on the first press, because the web view had no
focus in touch mode, and, with focus given by a DevTools click (which is input
to the view), on the phone's motor, because the app had no `VIBRATE`
permission. In both builds the first press after a page load or a connection
never showed the controller to the page, so the script presses Home first.

### The Android app's lifecycle on an emulator

The activity's half of [leaving the screen](mobile.md#when-the-app-leaves-the-screen)
is checked on the same emulator. The script changes the rotation, the display's
handling of the orientation request, the density, the display size, the night
mode and the font scale, one at a time and back, and puts every setting back as
it found it even when a check fails. It then finishes the activity with BACK,
leaves a task the home screen started with BACK and comes back to it, and opens
the app again while the server it just ended is draining, once more with the
game it parked a title whose `destroyApp` never returns:

```sh
make mobile-android && adb install -r mobile/android/build/wfeature.apk
node web/acceptance/android-lifecycle.mjs
```

Uninstall the image's own copy of the app only once the device has settled
after boot (no package installs for a minute and a half), and confirm that
`/sdcard/Android/data/com.movingwoo.wfeature` is gone before installing. An
uninstall right after boot can leave that directory owned by the old copy's
uid; the new install then can neither read its game list nor write a save, and
the drain checks fail with nothing wrong in the app.

The release workflow runs it before publishing (`android-lifecycle`, see
[the release archives](running.md#the-release-archives)) on an x86_64 Google
APIs emulator, with an APK built by `ANDROID_ABI=x86_64 sh
mobile/android/build.sh`; that build needs an NDK (`ANDROID_NDK_HOME`) for its
linker. On 2026-10-29 its first dry run there passed every check on Android 16
in 466 seconds, with 99 more to boot the emulator.

It needs Node 22 for its WebSocket and does not use Playwright.
`connectOverCDP` attaches to every page and turns on focus emulation in each,
which makes the hidden page of a destroyed activity's web view visible again,
and that page then takes the game back from the new one. The script attaches
only to the page on the window, and to none while a change is made.

It checks seven things:

- each change `configChanges` declares leaves the activity instance, the
  page's document, its session socket and the server's pid as they were;
- the font scale, which the manifest does not declare, rebuilds the activity
  while the server keeps its pid and the new page resumes the game
  (`session parked`, then `session resumed`), and the old activity's page is
  gone from the web views' DevTools targets, its web view destroyed;
- BACK, which finishes a task started with `am start`, ends the server within
  five seconds of `onDestroy`, and the server's drain closes the game on the
  way: a record the destroy-save MIDlet's `destroyApp` writes is there after
  every finish, as after the control, `POST /api/shutdown`;
- BACK on a task the home screen started only stops the activity: the server
  keeps its pid and parks the game, and the record is not written. The script
  starts the app with a tap on its icon (from a `uiautomator` dump of the home
  screen, or of the app list, which it opens with the launcher's `ALL_APPS`
  intent: the Pixel launcher takes the key of that name for a search and brings
  the keyboard up over the icons), because Android counts a start as the home
  screen's only when the launcher made it; `am start` with the launcher's own
  intent still makes a task BACK finishes. It stays away until Android freezes
  the cached app (90 s at most); the server is in the app's cgroup and freezes
  with it. Opened again from the icon, the same activity, page document and
  server resume the game, and its frames reach the page again;
  `POST /api/shutdown` then writes the record, once;
- the app opened again right after a BACK finish, while the old server is
  still draining, says it is waiting for that server and starts the next one
  only after the old process is gone, on the device's clock, and the old
  game's record is written; the page on screen is the new server's, the only
  one running. One command on the device presses BACK, waits for `onDestroy`
  and starts the app. A drain with nothing in flight is over in well under a
  second, before the new activity gets as far as starting a server, so the
  script leaves a game upload in flight that never sends its whole body (and
  is never written); the drain waits for it until its deadline
  (`webhost.StopDeadline`; see [`session.md`](session.md#stopping-bounds)).
  Three times, as for the finish;
- the same reopening while the server holds parked the hang-destroy fixture
  (`internal/platform/skt/testdata/hang-destroy-skt.zip`), whose `destroyApp`
  waits for a notification nobody sends: the old server ends on its own once
  that `destroyApp` has run out its fifteen seconds, within 21 seconds of
  `onDestroy` — that ending and a margin, short of the drain's 35-second
  deadline, so a drain that only ended at its deadline fails — the app has not
  had to end it, and the next server starts after it. The page lets go of its session first (it is sent to
  `about:blank`) and the script waits for `session parked`: finished with the
  game attached, the activity reaches the drain before the page's own parking
  does, and the drain then closes the game through its runner, which the
  deadline bounded before. The server's lines after its SIGTERM do not reach
  the log, since `Process.destroy()` closes the pipe they go to;
- a second activity over the first, which `am start` with the component and
  an action of its own makes in the default launch mode, shares the server:
  BACK finishes the second, and the server keeps its pid and its game — and no
  server started in between, by the app's log — one activity is left, and the
  first one's page plays the game again, at once or through its own 이 화면에서
  이어하기 button when it came back before the second let go of the game;
- the same two activities, the second made while the first waits for the
  server a finished activity ended (the hang fixture parked, as above): when
  that server ends the second starts the next one and shows its page, and its
  BACK leaves one activity, whose start runs again (the app logs it) and whose
  page comes up over the second's server, with no other server started.

On 2026-10-16, on the Pixel 10 Pro image of Android 17 (SDK 37) with web view
155, the app built from this tree passed all fifteen checks in two runs. Every
BACK finish ended the server 0.1–0.6 s after `onDestroy` with the `destroyApp`
record written, 6 of 6, as in both controls. Before the server ignored
SIGPIPE, the record was written in only 5 of 9 finishes: `Process.destroy()`
closes the pipe the server logs to right after its SIGTERM, and the drain's
first log line then ended the server. The app from the commit before the
lifecycle fixes failed the density change and the font scale both ways: a new
server started each time and the game was gone. It passed the size changes,
because Android rebuilds an activity for a size change only when the change
crosses a width or height its resources are qualified by, and the app has none.
A plain rotation never reached the portrait-only activity.

On 2026-10-17, on the same image and web view, the app built from this tree
passed all nineteen checks in three runs. Left from the home screen, one BACK
stopped the activity without finishing it, Android froze the cached app,
server and all, about 70 s after it stopped, and the server answered nothing
until the icon brought the app back; then the same activity, page and server
resumed the game, and only the shutdown that followed wrote the record. Opened
again during the drain, the app said it was waiting within 0.6 s of the new
start and started the next server 9.0–9.8 s later, in the same millisecond as
its line that the old one had ended, which the in-flight upload held to the
drain's ten-second deadline; 9 of 9. The app from the commit before (eb93831),
run the same way as a control, passed seventeen and failed two: after the font
scale was put back the old activity's page was still one of the web views'
pages (after the first rebuild it was not listed), and opened again during the
drain it started the new server 0.1–1.9 s after `onDestroy` while the old one
drained on for another 8–9.5 s, 0 of 3. Its home-screen checks passed: BACK
from the home screen needed no change. Finishing was slower on this boot for
both builds (`onDestroy` 1.2–2.9 s after BACK, the server gone 0.2–0.8 s
after it), so the destroyed web view does not slow the drain.

On 2026-10-18, on the same image and web view, the app built from this tree
passed all twenty checks. Opened again during the drain, its old server ended
9.9–10.0 s after `onDestroy`, held there by the upload in flight, and the next
one started 11.6–11.8 s after BACK, 3 of 3; with the hang fixture parked, the
old server ended by itself 10.1 s after `onDestroy` and the next one started
after it. The app from `0ba8f2b`, run the same way as a control, passed the
other nineteen and failed that one: its old server was still there 255 s after
`onDestroy`, and the new activity was still waiting for it. A first version of
the step finished the activity with the game attached; the old server then
closed the game through its runner and ended at its deadline on both builds,
which is why the page now lets go of its session first. On this boot the app
list's key opened the launcher's search with the keyboard over the icons, and
the script's tap typed into it until it opened the list with the intent
instead.

On 2026-10-19, on the same image with web view 155, the app built from this
tree passed all twenty-one checks. Opened again during the drain, its old
server ended 19.9–20.0 s after `onDestroy`, held by the upload in flight to the
drain's new twenty-second deadline, 3 of 3; with the hang fixture parked, the
old server ended by itself 15.1 s after `onDestroy`, once the `destroyApp` had
run its fifteen seconds. The second activity's BACK left the server's pid and
its game, and the first one's page played it again. In an earlier run of that
step the first page came back before the second had let go of the game and
offered it back instead, which is why the step now presses its button when it
does. The 0.6.0-pre APK, taken through the same step by hand (`am start` with
the component and an action, then BACK on the second activity), was left with
no server: `pidof libwfeature.so` answered nothing after the BACK.

Later on 2026-10-19, on the same image with its own web view 149 after a fresh
boot, the app built from the follow-ups of the review of #241 passed all
twenty-two checks. Opened again during the drain, its old server ended
34.7–35.2 s after `onDestroy`, held by the upload in flight to the drain's
35-second deadline, and the next one started after it, 3 of 3; with the hang
fixture parked the old server ended 15.0 s after `onDestroy` and the app did
not have to end it. In the new step the first activity started again when the
second finished and showed its page over the second's server. The app from
`9a4b696`, run the same way as a control, passed the other twenty-one and
failed that one: both activities waited for the old server, the second started
the next server and showed its page, and after its BACK the first showed no
page and nothing started it again. Its drain ended at its own twenty-second
deadline (19.9–20.0 s).

### The iOS app on a simulator

The iOS app's half is checked in the simulator with Xcode alone. The script
builds the app for the simulator the way `mobile/ios/build.sh` builds it for a
phone, with `mobile/ios/acceptance/` linked in beside the unchanged
`App.swift`, makes a temporary simulator device, and deletes it afterwards. The
driver connects a hidden `GCVirtualController` and presses it with the iOS 17
`setValue(_:forButtonElement:)` and `setPosition(_:forDirectionPadElement:)`.
WebKit reads controllers through the same framework in the app's process, so to
WebKit this is a GameController device like a paired one. The script reads the
keys the page sent; `IOS_RUNTIME` picks the simulator runtime (the newest by
default):

```sh
node web/acceptance/ios-gamepad.mjs
IOS_RUNTIME=com.apple.CoreSimulator.SimRuntime.iOS-26-5 node web/acceptance/ios-gamepad.mjs
```

It checks three things:

- after load, the web view's content view is first responder, and the page sees
  the controller in the standard layout;
- every face button, shoulder, trigger, the direction pad and both sticks send
  their keys, from the first press;
- with first responder taken away, as a view controller presented over the web
  view leaves it, nothing reaches the page, and `becomeFirstResponder`, which
  is what the app does, brings the controller back.

On 2026-10-15 it passed on iOS 26.5. On iOS 27 an app built with the 27 SDK
starts only with the scene life cycle; without it the script stops with that
message, and with it the script passed there too. One manual build without
`takeControllers` showed no controller to the page at all. A simulator does
not cover a physical controller's pairing.

The release workflow runs this script and `ios-lifecycle.mjs` before
publishing (`ios-simulator`, see
[the release archives](running.md#the-release-archives)), on the newest runtime
of the runner's Xcode, each script on its own runner. On 2026-10-29 both passed
there on iOS 26.5 (326 and 418 seconds a job). One earlier run read the canvas
fixture's picture before the frame its key asked for had arrived; the driver
now waits up to 30 seconds for that picture before it marks the page.

`ios-lifecycle.mjs` checks [what the app does when it leaves the
screen](mobile.md#when-the-app-leaves-the-screen) the same way, with its own
driver (`LifecycleDriver.swift`, `lifecycle-load.c`) beside the unchanged
`App.swift`. The driver adds `canvas-skt.zip` and `checkpoint-skt.zip` through
the page's own add-game request and runs a cycle for each: it starts the game
from inside the page and sets a marker in the page; the script opens Settings,
waits 25 seconds and opens the app again. The simulator shares the Mac's
network, so the script reads with `lsof` which process holds `127.0.0.1:11541`,
asks `/api/status` only while that is the app, and lists the save tree in the
app's container; RunningBoard's record of the app is kept beside the report.
`IOS_APP_SWIFT` builds another `App.swift`, for a control run:

```sh
node web/acceptance/ios-lifecycle.mjs
IOS_RUNTIME=com.apple.CoreSimulator.SimRuntime.iOS-26-5 node web/acceptance/ios-lifecycle.mjs
```

A cycle passes when:

- the page was not loaded again: its marker, time origin and load count are the
  ones from before;
- the app's process held the port throughout and answered `/api/status` before
  and after; while away it answered or, suspended, did not, and the port never
  closed;
- the game that came back is the one that was running: the page parked it on
  `hidden` and resumed it on `visible` over the socket it had, its picture was
  kept, and the canvas fixture still took a key;
- nothing in the save tree appeared or changed. The checkpoint fixture writes
  an `XFile` at its start and keeps it open, which only closing the game
  stores, so its cycle is the one that would see a save made by leaving.

On 2026-10-16 it passed on iOS 27.0 and 26.5. iOS suspended the app within six
seconds of leaving, except in a cycle where WebKit's own background task kept it
running until the return; either way it came back as the same process with its
port open. A control build that drained the server 15 seconds after leaving and
started it again on the return failed it on both runtimes: the page was loaded
again and the game was gone, and in the checkpoint cycle the port closed about
15 seconds after leaving and `skt/Checkpoint Fixture/fs/checkpoint`, the three
bytes the game had not closed, appeared in the save tree. While the app runs,
`127.0.0.1:11541` on the Mac is the app's: a desktop server on that port keeps
its connections, but new IPv4 loopback ones reach the app. A simulator does not
cover iOS ending a suspended app on a phone.

## Full-screen layout

`fullscreen.test.mjs` covers the stored choice: restored onto the document
before anything draws, remembered, announced once per change, and kept for the
page when storage throws. The browser route checks the layout at five window
shapes (the picture's width against the largest 3:4 width that keeps the
top-right corner clear, centring, and the corner button beside rather than on
the picture) and every way in and out: the settings button, Escape, the corner
button, a reload, opening the keypad editor, and a keypad cell assigned through
the editor, on a wide and a narrow window, with keyboard keys still reaching the
game:

```sh
PLAYWRIGHT_MODULE=/path/to/playwright/index.mjs \
  node web/acceptance/fullscreen.mjs build/release/wfeature-server chromium
```

The controller route adds R3 and the settings reached by Menu in full screen.
Both passed on 2026-10-14 in Chromium and WebKit with the release server and in
Chromium with the debug server.

On 2026-10-15 the layout was measured through DevTools on the Android emulator
above. In the app (portrait only, as is the iOS app), the web view reports
insets of 52px at the top and 24px at the bottom; the picture took the full
width and the corner button sat above its top-right corner, below the status
bar. In the phone's Chrome, portrait placed the button above the picture the
same way, and landscape (900×318 under the address bar) gave the picture the
height less the 23px gesture inset with the button beside it. An iPhone's notch
and home indicator still need a device.

## Frame delivery

`internal/webhost/frame_encoding_test.go` checks pixel changes, dimensions,
scaling, explicit redraws under queue pressure and lifecycle-message ordering.
Session tests preserve owned raw snapshots and the synchronous scaled-frame API.
`BenchmarkFrameEncoding` compares unchanged and changing pictures at original
scale and hq4x through the encoder goroutine; it excludes guest execution.
Protocol 2 tests reconstruct consecutive updates pixel for pixel the way the page
composes them (complete, masked, replacing and shifted), check the scale each
names, the palette, a scrolling field under a fixed bar, a shift with nothing
left to draw and the refusal to shift over a picture that is not opaque, and
verify protocol negotiation through the WebSocket handler.
`TestFramePatchBandwidth` and `BenchmarkFramePatchBandwidth` compare protocols 1
and 2 over an authored moving sprite and an authored scrolling field; neither is
real-game traffic. `audio_stream_test.go` covers the binary sound operations,
definitions carried once, the budget, a shed message and protocol 1's unchanged
JSON. `outbound_test.go` checks that queued messages leave in one write and that
sound waits for its tick's picture only while one is being encoded. Static
serving tests cover gzip, validators and 304 answers for the shell and the game
list. `internal/wsproto` checks that each message, and each batch, is one
transport write.

`web/av-sync.test.mjs` covers the picture delay of the 🎬 사운드 싱크 setting
with a mocked clock and canvases: a held picture is a copy shown when due, the
pictures due together show the newest with every skipped dirty area, the byte
bound drops the oldest copy and keeps its change, a changed delay shows what
waits at once and a reset forgets it. `audio-timing.test.mjs` checks that a
sound delay joins the lead and that changing it asks for the current output
instead of moving scheduled sounds. A headless check on 2026-11-03 with the
canvas fixture measured the first picture's arrival to its first draw at 3 ms
(Chromium) and 10 ms (WebKit) with no delay and 348 ms and 309 ms with 300 ms,
and the setting and its label survived a reload in both.

`internal/filter/hqx/javascript_test.go` regenerates `web/hqx-patterns.js` from
the Go tables and fails when they differ, and holds the digests of an authored
picture magnified at each scale; `web/hqx.test.mjs` magnifies the same picture
in JavaScript and must produce the same digests, and checks that redoing only
the blocks around a change matches magnifying everything. `magnify.test.mjs`,
`frame-stream.test.mjs` and `session.test.mjs` cover the page's side of the
protocol with mocked canvases and sockets.

`internal/vp8l` round-trips its pictures through the WebP decoder in
`golang.org/x/image`: colour counts either side of each colour-table size,
widths either side of the neighbourhood codes, authored pixel art with
transparent bands, gradients, and every path the defaults avoid (the predictor
on every picture, no colour cache). A fully transparent pixel may come back
with another colour, which is the one difference allowed. `FuzzEncode` does the
same for random small pictures, and the prefix, distance and Huffman helpers
are checked against the decoder's arithmetic. An Encoder keeps tables between
pictures, so one reused encoder, and copies of it used in turn, must write
exactly what a fresh one writes, including when its position base wraps. The
parse and the colour-cache trial, both written for speed, are checked against
plain versions of themselves, the parse also by `FuzzReferences`. A browser
decodes with its own decoder rather than the Go one, so the encoder was also
checked by hand against `dwebp`, the WebP project's decoder, on the authored
pictures and on all 13,268 rectangles of recorded play; see
[the record](history/session.md#frame-bandwidth-webp-2026-09-25). The session
tests in `internal/webhost` compose every protocol 2 case from WebP as well as
PNG. Translucent-frame regressions compare both formats after composition,
including complete pictures, replacing and masked updates, explicit redraws,
and both paletted and full-colour pictures. WebP must use PNG's conversion from
premultiplied RGBA to straight alpha, including its rounding.

The opt-in browser route uses repository-authored SKT and LGT fixtures:

```sh
PLAYWRIGHT_MODULE=/path/to/playwright/index.mjs \
  node web/acceptance/frame-delivery.mjs build/release/wfeature-server chromium
```

Run with `webkit` as well. The report includes `latency.keyboard` at
1280 × 1000 and `latency.pointer` at 390 × 844. Each records 20 presses
and 20 releases with per-edge observations and nearest-rank p50, p95 and
maximum milliseconds. The clock starts on the captured DOM event. The
first animation callback that reads the expected opaque fixture pixel
ends the interval. The fixture paints yellow for a press, cyan for a
release and magenta for repeat. An unchanged or unrelated redraw cannot
finish a sample. A missing event or expected color fails after three seconds.
The page reads its canvas during this probe only. This includes browser
scheduling and readback, and ends before the display panel presents the
image. Narrow-window mouse input exercises the keypad in a desktop browser.
Physical touch and display timing still require devices.

`WFEATURE_FRAME_ARCHIVE` may name a local archive under `var/games` for an
additional six-second original-scale probe. The runner uses isolated game and
save directories and records results under `var/acceptance`. It exercises
static presentation, restart, park/resume, reconnection, changed input frames,
lossless update composition against a forced complete server picture, WIPI
scale changes, and hq2x of partial updates against hq2x of a forced complete
picture. A static picture that sends no new pictures is expected, but the
runtime must keep ticking. Both engines decode lossless WebP, so the route also
checks that the page asked for WebP pictures and drew them; every composition
check above ran on WebP. Measured scope and results are in
[the CPU investigation](history/session.md#cpu-saturation-investigation-2026-09-23) and the
[bandwidth record](history/session.md#frame-bandwidth-2026-09-24).

## Quick save and checkpoints

A quick save captures execution state; a quick load restores it and leaves
every ordinary save as it is ([the contract](architecture.md#quick-load-and-ordinary-saves)).
The tests below are grouped by layer: KTF component records, client
continuation, the shared session and its slot, the Hosts, then per-platform
records and the save store. Each layer's tests prove that layer only; component
tests do not establish full-session quick save/load.

**KTF component records.** The ARM call-checkpoint tests and KTF continuation
tests cover parked call records, including restoration in a subprocess and
recapture after another wait. Cases cover native return cleanup, caught
exceptions, and `Thread.run` delegation whose target field changes after entry.
JVM tests and a packaged J2ME MIDlet check that unsupported bytecode callers are
refused without changing the source execution; these checks do not enable
checkpoints for J2ME sessions. Older module cases exercise compiled and native
invocation, direct module waits, two result registers, argument-spill cleanup,
exceptions and recapture after a second wait. Invalid remainders, missing
children and overflowing stack cleanup are rejected before execution, and the
original worker can still finish.

The records serialize the ARM address space, JVM heap, allocator and runtime
metadata. The destination registers VM native implementations without preparing
guest tables or recreating the fixture's ARM code. Per area:

- heap: dynamic objects and guest-memory arrays exercise aliasing and both
  directions of subsequent writes; the packaged Java heap case continues without
  running class initialization or MIDlet startup again;
- graphics: transparent color keys and a shared image/framebuffer mask are
  preserved, malformed and truncated image records refused;
- storage: database generations and shared File/stream cursors are preserved;
  C storage continues reads/writes and handle allocation, including a cursor
  kept past truncation through another handle, and keeps lazy cache state
  distinct;
- Calendar: authored rules cover both sides of past and post-2038 transitions,
  subsequent Java calls, malformed-record refusal and source independence;
- platform roots: restored `Timer.cancel`, event consumption, shared key
  ownership and weak resource collection;
- editors: an unfinished multi-tap cycle continues at a new clock epoch,
  including UTF-16 limits and focused-editor/native-payload sharing;
- metadata: native dispatch, allocation, pixel-cache lookup and collection
  continue, and saved older-module class links resolve without rerunning entry;
- relay: a partly written request is finished and the remaining reply read,
  socket/stream ownership and close flags are preserved, and a runtime-only
  socket is kept without allocating a guest identity; a continuation case
  carries relay state through a fresh process and finishes its partial frame
  after the worker returns;
- control: fractional guest time is preserved at another Host epoch, queued C
  text is delivered after a canceled carrier is discarded, a pending network
  callback runs once, and an unloaded C clip decodes and plays after
  restoration;
- vibrator: active, expired and indefinite requests are reanchored to another
  Host epoch, the next request number is preserved, and invalid records are
  refused without changing an existing motor request;
- audio timeline: subsequent event output and repeat boundaries match, saved
  active notes stop, the next handle is preserved, nested PCM/SysEx data is
  copied, and malformed records are refused without output. This does not
  establish restoration of already sounding Host voices or in-flight wave
  samples.

**Client continuation.** Client tests restore the joined records without guest
startup, including multiple parked workers, initial Timer grants, stack reuse
order, retained LCD pixels, pacing deadlines at another clock epoch, and logical
audio/vibration. An activation test advances the detached clock by ten seconds
and verifies that the final adoption preserves wait, timer, editor and device
offsets. Recapture before the first restored grant preserves its saved
continuation. Invalid worker ownership, stacks, budgets, heap roots, image
identity and audio catch-up bounds are rejected before any goroutine starts, and
the original source stays usable. Malformed component records leave existing
metadata and heap bindings untouched, and a failed detached client is
discarded. Set `WFEATURE_CALL_CHECKPOINT_RESTORE_BINARY` to another compiled KTF
test binary to check restoration across debug/release profiles. To inspect
pending calls in a local KTF loading route:

```sh
WFEATURE_KTF_CALL_ARCHIVE=/absolute/path.zip go test ./internal/platform/ktf -run '^TestLocalKTFCallCheckpointInventory$' -count=1 -v
```

The inventory uses in-memory saves and reports ARM call components and complete
worker continuations separately. Passing it does not establish that the
session's heap, devices or files can be restored.

`TestLocalKTFClientCheckpoint` uses the same archive variable and a separate
in-memory save store. It captures after 300 manual-clock rounds, restores the
session from a bounded checkpoint envelope at another clock epoch, then
compares 100 rounds of exact frame bytes, flushes, ARM instruction totals, guest
time, worker counts and resulting saves against the source. Six local loading
routes passed on 2026-10-01: SHA-256 prefixes `cc2c96d671cd`, `aa3fcba4598b`,
`023c935aea8e`, `5d3ba49eccf7`, `ab601085dc04` and `6c96c5050b2b`. Three older
module routes also pass: `1d5831e42a8a`, `56d6865251cc` and `98db83c3bda6`;
they first refused capture with an unrepresented supervisor category 7, which
the invocation/wait remainder tests above cover. The restored client is given a
copy of the store as it was at the boundary, so the comparison does not
establish gameplay, server-restart restoration, what a load does to a save
written after the checkpoint, or audible continuity. Authored older-module
tests also cover its initialized client and class links without re-entering the
module.

**Session and slot.** KTF session-checkpoint tests restore the execution record over a store that
changed after the capture, and make a displaced worker write during its abort.
The later save must still be the save, and the worker's write must land only in
the old client's isolated memory store
(`TestSessionCheckpointLeavesLaterSavesAndIsolatesDiscardedWrites`). A save
that cannot be read, cancellation and a busy client leave the original usable
and the store as it was. A separate subprocess restores the envelope over the
saves on disk after the source workers have terminated; the same cross-profile
binary variable applies. Backend container tests reject wrong archives,
lengths, checksums, variants, an earlier envelope version and a non-zero
reserved word, and keep ordinary `.wfs` backups separate. Record tests
exercise typed-allocation amplification, depth/value limits, invalid UTF-8,
missing/duplicate/unknown fields, wrong scalar types and failed-decode isolation.

Shared-session tests use the authored archive generated by
`internal/testfixture/ktf.go`, which runs the ordinary descriptor/JAR/AOT
startup path and increments a guest startup counter. Capture/load restores that
counter without another startup, along with pause state, held keys and pointer,
and key-repeat phase, and leaves a save written after the capture as it is. A
child process reads the reserved slot after the source closes and restores
through the public shared API. Set `WFEATURE_SHARED_CHECKPOINT_RESTORE_BINARY`
to a compiled `internal/session` test binary to exercise this path between
debug and release. Malformed shared settings and input are refused before
changing the live session or any save. Slot tests verify restart persistence,
archive isolation, exclusion from loose save export, survival across ordinary
writes, and that a file under an earlier format's name is reported, refused and
never touched. Sparse oversized files, symlinks and directories are refused.
`FuzzCheckpointRecord` covers the state-record decoder; a 15-second run on
2026-10-01 processed 70,281 inputs without a failure, which is parser evidence,
not Host UI acceptance.

Audio output tests keep emitted note volume and note-on settings across later
channel changes, resume owned PCM tails at another clock epoch, exclude detached
preparation time, preserve future note-offs, match the page's voice stealing and
refuse malformed/oversized output state. Page audio tests stop PCM, percussion
and melodic release tails when replacing a timeline.

**Hosts and CLI.** Host checkpoint tests cover shared-session live replacement,
wrong-archive and damaged-slot refusal, stale-input rejection, a fresh complete
frame after an epoch change and writer ordering.
`TestCheckpointServerSubprocess` starts a real WebSocket server in a fresh
process and restores a saved guest value without replaying startup, over a save
written after the source server stopped, which must still be there. Set
`WFEATURE_WEB_CHECKPOINT_RESTORE_BINARY` to a compiled `internal/webhost` test
binary to test the two build profiles together; both directions passed for Java
and native packages after the [lock repair](#checkpoint-adoption-blocker).
Paused-slot tests check that live and startup browser restoration resume
through the Host lifecycle. Node tests exercise delayed bitmap decoding across
reset, audio definitions, stale request cancellation, failed-load isolation,
explicit disk restoration and button state.

CLI tests drive `run` through live JSON checkpoint commands and through a fresh
process with `-quickload`. They check saved input, no repeated guest startup,
saves left as they were, missing-slot refusal and save-claim release. Set
`WFEATURE_CLI_CHECKPOINT_RESTORE_BINARY` to a compiled `cmd/cli` test binary for
`TestCheckpointCLIProcess` and `TestCheckpointNativeCLIProcess`;
debug-to-release and release-to-debug both passed. A paused CLI restore reports
a stalled step and can resume through `park`, without keeping a false ending.

**Native package.** The authored fixture in `internal/testfixture/ktf_native.go`
runs its entry, factory, event handler and scheduled frames through generated
ARM code. Its checkpoint tests compare subsequent frames, instruction counts,
input, elapsed time and ordinary saves without rerunning startup. Device tests
preserve a decoded image whose guest pixels changed, pending events, timers,
resume callbacks and sound, and reopen the files the record names from the store
(`TestNativeCheckpointPreservesDevicesAndReopensFiles`). Detached staging
advances by an hour before adoption to check rebasing; continued runtime
records and saves then match the source exactly. Malformed allocator, mapping,
pixel, callback, file and device records are refused before adoption. A store
that refuses a pending write or cannot be read, busy execution and cancellation
preserve the original runtime and files.
`TestCheckpointNativeRejectsMalformedAudioAndLeavesSaves` sends modified native
audio records with a valid envelope checksum through the public shared-session
load API: repeating clips and negative playback origins must fail before
changing the live session, input or disk saves, the original session must stay
runnable, and a later valid load must leave the saves as they are. The device
round trip above covers supported one-shot audio playback.

On 2026-10-01 the three local archives in the older BREW-labelled group were
Java descriptor modules, not the native `.mod`/`.mif` package shape, and no real
native package was in the local corpus, so native evidence uses authored
fixtures. The opt-in `TestLocalNativeCheckpointContinuation` uses the Host's
library discovery boundary and skips explicitly when there is no native
package.

**Route evidence, 2026-10-01.** A Chromium page check used the picker,
save/load controls, key input and disk-restore button for both authored archive
formats: a changed guest word returned to its saved value, and after a real
server restart the same word was restored through the page, with fresh frames
and no JavaScript error. The nine local digests listed above also passed live
save/load and restoration after a real server restart from their loading
routes, with a fresh frame and no page JavaScript errors. Two local gameplay
routes, `aa3fcba4598b` (Java AOT) and `1d5831e42a8a` (older module), reached
interactive play through CLI input before saving; a sequence of left/fire/right
input over 168 ticks gave identical per-command screen digests, final RGBA
hashes and present counts after live restoration and in a fresh CLI process.
The page then loaded each CLI-produced slot, saved/loaded during play, and
restored again after a server restart. These are bounded routes, not
completion of either game or a physical-phone/audio-listening test.

These page checks, gameplay routes and cost measurements were taken when a load
still put back the saves a slot carried. The gameplay routes and cost
measurements were not run again after that changed; what was run again,
including a browser check on authored storage titles, is under
[Quick load and the saves](#quick-load-and-the-saves).

The ordinary/debug gates, `go test -race ./internal/...`, `go vet ./...` and
278 Node tests passed on 2026-10-01, and `CGO_ENABLED=0 make dist` produced all
five targets in an isolated output directory. File locks have runtime evidence
on macOS only; those builds establish Windows/Linux compilation. The fallback
for a location that cannot hold a lock (2026-10-03) has authored tests for a
linked owner directory, an injected failure of each fallback class at both steps
(making the reserved directory, locking the file), a read-only root, contention
that must not fall back, and a tampered reserved path. They ran on macOS;
`go vet` with `GOOS=windows` and `GOOS=linux` establishes that the platform
error lists compile, not that those systems answer with them. Six alternating
baseline/current measurements at one Go CPU, 2,000 rounds each, gave median
instruction costs of 33.27/33.27 ns (`cc2c96d671cd`), 41.60/41.69 ns
(`aa3fcba4598b`, +0.22%) and 419.50/426.94 ns (`1d5831e42a8a`, +1.77%), with
matching instruction counts and guest times. The module sample lasts about
60 ms and is more sensitive to fixed overhead; these are loading-route
measurements, not browser FPS or a bound on all gameplay costs.

### Checkpoint keypad controls

Quick save and quick load are keypad assignments; the 2026-10-02 UI revision
removed the picker and settings checkpoint buttons. The Type1–3 defaults put
them in top-row columns 5 and 6, and Type4 leaves them unassigned. Node tests
cover default row geometry, legacy preservation, reset, per-type persistence,
duplicate assignments, editing unavailable cells, immediate requests,
pending-operation exclusion, inline failure feedback and retry (270 Node tests
passed on 2026-10-02).

Chromium at 320 px and WebKit at 390 px, both with touch, exercised the
embedded release page against the authored native checkpoint fixture: touch and
focused Space/Enter activation, restored guest memory, no handset input or modal
popup, stable keypad positions, sliding past action cells, corrupt-slot refusal
and retry, layout persistence across reload, and quick load after ordinary
startup on a restarted server. Reset removed all checkpoint assignments, and
neither browser reported a page JavaScript error. The touch route also found
and verified the repair of a canceled local-button `pointerdown` suppressing
WebKit's generated click. These are browser checks, not physical-phone or
real-game acceptance for this UI revision.

<a id="lgt-checkpoints"></a>

### LGT checkpoints

LGT quick save/load reuses the envelope, slot and Host commands above; the
tests below cover what is new, the platform record and the guest-thread
continuation.

**Every continuation test asks for one property**: a session restored from a
checkpoint, over the saves as they were when it was taken, agrees with the
source session after every following tick (presented frame, flush count,
retired instructions, guest clock) and in guest memory and ordinary saves at the
end. A matching still frame at the moment of the load establishes none of that.
What a load does when the saves have changed since is a separate property,
tested in [Quick load and the saves](#quick-load-and-the-saves).

Authored tests in `internal/platform/lgt`:

- `checkpoint_state_test.go` runs the authored Clet with a timer that counts,
  draws, presents and arms itself again. It covers restoration into a fresh
  client, a record that survives a round trip unchanged with every table
  populated, a live load that leaves the saves as they are and cuts the
  displaced session off from them without closing it, thirty-two malformed
  records each refused before a save is touched, capture away from a boundary,
  the two behaviors the feature changed (timer order and the writable-open
  copy), and the generator, whose sequence is checked against the standard
  library's for 5,000 draws over six seeds and restored at seven points in it.
- `TestCheckpointAccountsForEveryRuntimeField` lists every field of the client,
  the Java runtime, a guest thread and the structures they hold, and says for
  each whether it is recorded, rebuilt, the Host's, fixed at a boundary or a
  diagnostic. **A field added without a line there fails the test**; nothing
  else keeps "the checkpoint covers the runtime" true after the next table is
  added.
- `checkpoint_worker_test.go` gives the Clet a Java runtime and guest threads
  whose `run` is assembled in the test, so the parking point is chosen: inside
  a sleep, behind a contended lock, in a two-level `wait`, at the end of its
  budget, inside a static initializer and a C-library function call that each
  outlast a slice, inside an armed try region, and before its first slice. A
  thread beneath a class declaration thunk is refused by name and restored once
  it has left it. Thirty-five inconsistent Java records are refused, each for
  the reason the case names. A restored session saved again before it runs
  writes the record it was restored from. Sixteen threads running at once, the
  most a title can start, save and load, and the next start throws
  `OutOfMemoryError` instead of mapping a stack the record could not carry.
- Three checks have tables of their own, because what they refuse is not
  contained by a panic boundary. `TestCheckpointRefusesAClassChainThatNeverEnds`
  closes a superclass chain through recorded links and through the name a
  platform class's superclass is looked up under.
  `TestCheckpointRefusesAnObjectTheAllocatorDidNotHandOut` gives the
  collector's table an address, a size and a shared block the allocator never
  handed out. `TestCheckpointRefusesALayoutThatCannotBeWalked` closes a layout
  chain through its own classes and through the specification's hierarchy, and
  states sizes no class has. Each also accepts the well-formed table beside the
  ones it refuses.
- `TestCheckpointSurvivesADamagedRecord` changes one or two values anywhere in
  a valid record (a number to a boundary, a flag, a list's length, an optional
  part) and requires the result to be refused or to run ten bounded ticks,
  never to panic or hang. A case that does not return is reported by its seed
  rather than as a timeout, and every failing seed is listed. It runs 250
  seeded cases per variant as an ordinary gate;
  `WFEATURE_LGT_CHECKPOINT_DAMAGE=100000` ran 200,000 on 2026-10-02 with no
  failure, about 45% accepted. **Run the same count again whenever the record
  changes shape**, because a seed then names a different change: the run after
  the generator's state was reworked found a case earlier runs had not (a dial
  marked as accepted by a local service in a record with no such service, now
  refused). The 2026-10-03 run, after the record stopped carrying file bytes and
  path lists, processed 200,000 cases with no failure; 45,404 of the Clet's
  100,000 and 46,003 of the Java title's were accepted. The test changes values,
  not relationships, so a record in which two tables disagree is left to the
  three table tests above.
- `TestCheckpointRestoresJavaThreadsInAnotherProcess` restores the Java
  fixture's parked threads in a second process and compares what they counted,
  the instruction total, the guest clock and the memory image six ticks later.

Host tests use `testfixture.LGTCheckpointArchive`, a Clet authored in ARM words
that starts through the ordinary loader. `internal/session/checkpoint_lgt_test.go`
covers held input, pause, speed, the continuation and refusals through the
shared API, and a slot restored by another process. `internal/webhost` runs the
WebSocket subprocess route the KTF fixtures use
(`TestCheckpointLGTServerSubprocess`), and `cmd/cli` runs live
`quicksave`/`quickload` commands and a `-quickload` restart
(`TestCheckpointLGTCLIProcess`).

**Local archives.** The opt-in probe runs every archive in the two local LGT
directories, takes a checkpoint, restores it into a second session with saves
of its own, and ticks both with the same keys:

```sh
WFEATURE_LGT_CHECKPOINT=1 go test -run TestLocalLGTCheckpointsContinueIdentically -v ./internal/platform/lgt
```

`WFEATURE_LGT_CHECKPOINT_WARM` and `WFEATURE_LGT_CHECKPOINT_ROUNDS` set the tick
the checkpoint is taken at and how long the two are compared;
`WFEATURE_LGT_CHECKPOINT_MATCH` and `WFEATURE_LGT_CHECKPOINT_DIR` narrow the
set. `WFEATURE_LGT_CHECKPOINT_SWEEP=1` instead takes a checkpoint after every
round and prepares a session from each, which finds a refused boundary.

On 2026-10-02 the two directories held 130 archives: 105 Clets, 23 AOT Java
titles, and two files no LGT loader claims. A title whose first run only
installs itself is started again over the saves that run left.

| run | Clets | Java titles |
| --- | ---: | ---: |
| checkpoint at tick 150, compared for 100 | 105 of 105 identical | 21 identical, 2 ended together |
| checkpoint at tick 300, compared for 200 | 105 of 105 identical | 21 of 21 identical |
| checkpoint at tick 400, compared for 250 | 105 of 105 identical | 21 of 21 identical |
| a checkpoint at each of 260 boundaries from tick 20 | none refused | none refused while running |

The two Java archives missing from the later rows are one title packaged twice;
the probe's keys take it to its own exit before tick 300, after which a
checkpoint is refused because the title has ended. No other boundary was
refused. An earlier inventory over 300 ticks found every guest thread at every
boundary one call deep: in `Thread.sleep` (19 titles, two of them at times
holding a lock), `Object.wait` (3 titles without a deadline and 1 with),
`Thread.yield` (5), or waiting for a first slice. No local title was parked at
its budget, inside an initializer or behind a contended lock at a boundary;
only the authored threads above cover those.

**Another process (2026-10-02).** For 128 of the 130 files, `run -ticks 500`
and `run -ticks 300 -quicksave` followed by `run -quickload -ticks 200` in a new
process end on the same screen digest; the other two are the files no loader
claims. Slots were 0.82 to 6.3 MB at tick 300, median 1.96 MB.

**Gameplay (2026-10-02).** Local routes drove two archives into play:
`a947f46eebb2`, a Clet, 1,790 ticks to a field scene, and `735a579d82ac`, an
AOT Java title, 5,915 ticks to an in-game dialogue. A fixed sequence of six key
taps over 170 ticks then gives the same per-command screen digests and flush
counts in an uninterrupted run, in a fresh process started with `-quickload`,
and after a live `quickload` that follows other input; the sequences show
thirteen and seven distinct pictures. Both pass with a debug binary saving and
a release binary loading, and the reverse. Slots were 3.7 MB and 10.7 MB.

**Browser (2026-10-02).** Chromium and WebKit at 390 px with touch, against the
release and the debug server, used the page's own picker and keypad: quick save
and quick load were assigned to cells, the authored Clet's startup word
returned to its saved value after a live load while its frame counter kept
running, a slot with one byte changed was refused inline and loaded on retry,
and the slot loaded after a real server restart and ordinary startup. A real
Clet (`3cc7a9b4cb15`) and a real Java title (`a30bbe008b5e`) were then saved,
loaded live and loaded again after a restart, each answering with fresh frames.
All four engine/profile pairs passed. Neither browser reported a page error;
WebKit reported the game-list request that the script's own reload cut off, in
two of three release runs, counted separately. Both real titles were on a
notice screen, so this part establishes the controls and the transport, not
gameplay; the route runs above are the gameplay evidence.

**Cost while running (2026-10-02).** The work adds two things to a tick, the
order timers fire in and a generator that keeps its own state; everything else
runs at a save or a load. `TestLocalLGTLoadCostProbe` was built from `4ae66a7` and
from this work and run over the two gameplay routes above, 2,400 and 6,400
ticks, as six alternating pairs on one Go CPU with nothing else running. Both
binaries retired the same number of instructions on each route, 3,420,023,111
and 487,333,258. The median of the six per-pair ratios, this work over
`4ae66a7`, was 0.996 for the Clet (pairs 0.994 to 1.006) and 1.008 for the Java
title (pairs 0.998 to 1.013). Two earlier runs on a less quiet machine gave
0.995 and 0.998 for the Clet and 1.005 twice for the Java title. The Clet is
inside the noise. The Java route was above one each time, by under one percent,
so it was profiled: in both binaries neither the generator nor the timer
ordering is among the functions taking half a percent of the time or more, so
neither accounts for the difference. Code placement in a rebuilt binary
produces an effect of that size, and this comparison cannot separate it from a
cost; it bounds either at about one percent.

**Gates (2026-10-02).** `make test` (280 Node tests), `make test-debug`,
`go test -race ./internal/...`, `go vet ./...`, `gofmt` and `git diff --check`
passed, and the CLI and the server built without cgo for `linux/amd64`,
`linux/arm64`, `darwin/amd64`, `darwin/arm64` and `windows/amd64`.

**After a load stopped replacing saves.** The 2026-10-02 measurements were
taken when a load still put back the saves a slot carried. The continuation
probe, the sweep, the damage count and the process comparison were run again on
2026-10-03 and are recorded under
[Quick load and the saves](#quick-load-and-the-saves), with a browser check on
authored storage titles. The gameplay routes, the browser check on real titles
and the cost comparison were not run again.

These are bounded routes over one local library on macOS, not a physical phone,
a listening test, or every scene of every title. Audio state is restored through
the shared output record and was not listened to.

### SKT execution checkpoints

[The SKT checkpoint record](skt-checkpoints.md) describes the implementation and
its supported boundaries. Focused suites are `TestThreadCheckpoint*`,
`TestCheckpointNativeWait*`, `TestJavaCheckpoint*`, `TestJavaPlatformCheckpoint*`,
`TestScriptCheckpoint*` and the shared `TestCheckpointSKTJava*`/
`TestCheckpointScript*`. Authored worker fixtures verify continuation and
monitor ownership; platform tests verify ordinary-save reconstruction and
refused-load isolation. The native Clet has `TestCheckpointSKTClet*` and
`TestTextInputSKTClet*` in `internal/session`, over the authored native package
`internal/testfixture.SKTCletArchive`, and the engine's own
`TestCheckpointAccountsForEveryField`, `TestCheckpointRefuses*` and
`TestCheckpointLoadReadsTheStoreOnlyAtCommit` in `internal/platform/skt/clet`. Subprocess tests accept
`WFEATURE_SHARED_CHECKPOINT_RESTORE_BINARY` to exercise both debug/release
directions with separately compiled test executables.

The CLI and webhost checkpoint suites include the SKT Java and script variants,
and `TestSKTNativeQuickSaveAndTextInputOverTheSocket` takes the native one over
the real socket: offered quick save, a quick save and a live load, and the
page's text committed to the program's field before and after the load. The rendered
route `web/acceptance/checkpoint-skt.mjs` exercises keypad placement, save and
load, restored pixels and input epochs, corrupt-slot feedback and unchanged
ordinary save hashes in Chromium and WebKit. It also checks that the first
restored picture follows the reset and that a later speed change survives page
reload, including the resumed metadata, control and saved preference.
Both engines also check the picker's explicit quick start with absent, damaged
and valid slots, including first input and ordinary save hashes after restore.
The same route switches between two games with separate control and volume
preferences. It checks that the radio groups start on shared settings, that
touch and keyboard changes affect only the selected group and that the
native radio stays visible when the stylesheet cannot use `:has()`.
It checks the thumbnail pixels and timestamp after saving, after
reconnection and on return to the picker. The fixture rewrites the slot during
the corruption test, so using the file's latest modification time in place of
the original save time fails the check. The gamepad route switches preferences
while a button is held and checks the release against the original binding.
The checkpoint route holds an upload or a failing list response across
startup, transfers control between two tabs and replaces the file while
the original game is running. Both archives have slots, so a path-only
preview would show a different game's image. In the session test,
`TestCheckpointSKTJavaPreviewMatchesTheParkedFrame` presents a new picture
as soon as workers resume and compares the preview with the restored frame.
Real-archive probes stay opt-in through `TestLocalSKTCheckpoint`
(`WFEATURE_SKT_CHECKPOINT_ACCEPTANCE`, with `WFEATURE_SKT_CHECKPOINT_VARIANT`
selecting `java`, `script` or `native`; see the record for its other variables),
with separate temporary saves and anonymous digest labels. No local game data is
bundled in these tests.

The [2026-10-07 review](history/maintenance.md#quicksave-review-2026-10-07) records eight reproduced
defects and their fixes. Regressions cover:

- SKT files shared per path: a quick step stores every dirty path's current
  content, a refused write refuses the step and keeps the file dirty, deletion
  and failed writes, and handles restored from a checkpoint taken when each
  handle kept its own buffer bind onto one file per path.
- LGT File/DataBase collisions and unreadable path lists; refusal preserves
  issued writes and the live Clet stays usable after a checkpoint read fault.
- SKT RMS close after a later deletion, subsequent record mutations and
  retrying failed writes on close.
- Linked and real owner paths contending for claims and transactions in one or
  separate processes, including process-only fallback and missing owner creation.
- Java/SGS audio catch-up limits, late reset arrival at the writer boundary and
  current speed on both attached and parked session resumes.

### Checkpoint adoption blocker

On 2026-10-01 a controlled concurrent read exposed a defect in the whole-folder
replacement a quick load then made. After the replacement wrote its intent but
before its first rename, an independent reader treated the active transaction
as abandoned and removed staging and intent. Replacement then moved the live
directory to its backup and failed to install the missing staging; its rollback
found no intent, so the original bytes stayed in the backup while the live saves
were missing. Three ordinary reproductions and a debug run with authored
temporary files failed this way, and HTTP save listing and export reached the
same recovery path.

The repair gave every directory-store operation one filesystem lock, including
independent objects, complete loose-tree walks, imports and slot access; every
store operation still takes it. The replacement writer was removed once a load
stopped replacing saves, together with the tests that held it at its rename
boundaries.

`TestSaveDirectoryAliasesShareTransaction` covers relative paths, linked parent
directories, and case/Unicode aliases where the executing filesystem supports
them. `TestSaveTransactionExcludesAnotherProcess` checks a child process waiting
for an active transaction.
`TestSaveClaimsExcludeSessionsButAllowReadsAndReleaseOnExit` checks the longer
Host claim: competing sessions are refused, reads remain possible, and an
abruptly exited child leaves no stale claim. `TestSaveHTTPReadsNeverSplitABatch`
runs the HTTP listing and export while batches are written and requires each
read to see both keys of one batch; an unreadable recovery record is reported as
an error rather than as an empty save tree. Separate server instances cannot
claim the same live save directory.

Backend test binaries cross-compiled without cgo for the five distribution
targets when the lock was added. Those builds do not establish runtime
file-lock behavior on Windows or Linux.

### Save folder snapshot and recovery tests

Backend snapshot tests preserve empty and dotted keys, reject path conflicts,
oversized input and symlinked files, and check independent in-memory reads and
batches. `TestSaveRecoveryOfLeftoversFromEarlierBuilds` builds from literal
bytes on disk every state the removed replacement writer could leave when its
process stopped, and runs every store operation on each: a prepared or
half-swapped replacement rolls back, a completed one keeps the live folder and
its `previous`, an unreadable record refuses the operation, and staging or a
`previous` with no record is left in place. These tests exercise recovery on
the executing host, not a physical power loss.

<a id="quick-load-and-the-saves"></a>

### Quick load and the saves

The rule under test is the one in
[architecture](architecture.md#quick-load-and-ordinary-saves): a checkpoint is
execution state, a load leaves every save where it is, the restored game reads
and writes the saves as they are then, and the one thing either step writes is
what the running game had issued and the host had not yet stored. The tests are
on the [storage fixtures](#storage-fixtures-and-the-boundary-inventory) below,
which act on a save when they are sent a key.

**Shared session.** `internal/session/quickload_saves_test.go` drives eight
titles through `Start`, `SendKey`, `Tick`, `CaptureCheckpoint`,
`LoadCheckpoint` and `RestoreCheckpoint`: KTF Java/AOT, the older KTF module,
the native package with and without a frame callback, the LGT Clet, and the LGT
Java title on each of its three surfaces. The store is the directory store a
Host uses, in a temporary folder, behind a wrapper that counts writes and fails
a write or the read of one key on request. Every claim about the disk compares
the whole save root before and after, file for file and byte for byte, the
reserved directory included.

| Test | What must hold on every title |
| --- | --- |
| `TestQuickLoadKeepsTheGamesSaves` | Quick save, a save in the game, load. The later save is byte-identical and the load made no store write; the guest's progress word is the quick save's; the game reads the later save; a patch lands on it and keeps its other part. Run over the running game, where the displaced runtime must be cut off, and into a session that never ran the title. |
| `TestQuickLoadTwiceLeavesTheSameSaves` | Two loads in a row write nothing and change nothing. |
| `TestQuickSaveStoresOnlyWhatTheGameIssued` | With a part written through a file still open, a quick save makes exactly one store write where that part was pending (LGT files and streams on a `File`, the native package) and none where the platform had stored it. A second quick save writes nothing. |
| `TestQuickLoadStoresTheRunningGamesIssuedWritesFirst` | The same pending part is on disk after a load, and the restored game reads it. |
| `TestRefusedQuickStepsKeepTheRunningGamesWrites` | A store that refuses writes refuses the quick save or the load with `ErrCheckpointSaveWrite`; nothing on disk changed; the same session is running; its pending write is finished by the game's next key; the step succeeds once the store takes writes. |
| `TestRefusedQuickLoadRevertsNothing` | A save the load has to read and cannot refuses it with `ErrCheckpointSaveRead`, with no store write; the running game saves again and the same load is then accepted. |
| `TestQuickLoadAfterTheGameDeletedItsSave` | A delete made after the quick save stays: the restored game finds no save, and saving makes one. |
| `TestQuickLoadReopensWhatTheGameHadOpenOnTheSaveAsItIsNow` | A file kept open across the quick save is open after the load on the save as it is: over a later save, over a shorter one (its position is kept, so the write lands behind what is there), and over a deleted one (the object is empty and the write fills the gap before its position with zeros). In each case the load itself wrote nothing. |
| `TestQuickLoadRefusesAnotherArchivesCheckpoint` | A checkpoint of another archive of the same variant is refused with either archive's bytes. |
| `TestQuickLoadValidatesWithoutTheSaves` | No load logs that validation asked the save store for anything. |

The native interface has no delete and a record store has no truncating open
or position, so those cases are absent where the surface has none. Copied onto
the tree before the change, with the store wrapper given the snapshot methods
that tree required, `TestQuickLoadKeepsTheGamesSaves` fails on every title for
the reason the change exists: the save file is back to the first save and a
`previous` directory has appeared.

**Platform packages.** Each platform's own rules are tested where they live:
`native_quickload_test.go` (pending and refused names, the single attempt at an
ordinary boundary, reopening from the store and the package, an emptied object,
one budget for every object and one read per key however many records name
it), `session_quickload_test.go` and `storage_rebind_test.go` in
`internal/platform/ktf` (one store per name after a load, listings, unreadable
and undecodable saves, the budget and one read per key, a field-accounting test
for the storage tables, the running client's lock given back when a store
panics), and `checkpoint_storage_test.go` in `internal/platform/lgt` (the
buffer the handles on one path share, stored once at a quick step; the refusal
of a buffer a `DataBase` stored behind or that has no save key; two objects of
one database storing one set of records; path lists read again; file streams
and `DataBase` objects filled from the store, with the bytes a stream held in
an earlier build's record put into its `File`; the adapter deriving its disk
state again). `TestRebuildReader*` in
`internal/backend` cover the reader a load reads through: one read per key, a
shared budget, and a refused and remembered write.

One rule has a test on each platform because getting it wrong loses a save. An
object whose open asked for an empty file takes at most what it had written; an
object whose open only created a missing file takes the whole file as it is.
`TestCheckpointGivesAHandleThatMadeItsFileTheFileAsItIsNow` (LGT),
`TestSessionQuickLoadGivesAFileThatMadeItsSaveTheSaveAsItIsNow` (KTF `File`)
and the "made by its open" case of
`TestNativeQuickLoadNeverHandsAnEmptiedObjectANewerTail` write a save through a
handle that created it, take a quick save, save more behind it, load, write the
front again and require what was saved behind it to still be there.

The rules were also removed one at a time to confirm that a test fails: 23
changes in the native package, 37 in LGT, about 38 in the descriptor runtime and
19 in the hosts. Every one failed a test except two. One LGT change removed a
redundant statement, which was then deleted. One host change dropped the shared
session's archive-identity check, which changes nothing observable because each
platform's commit makes the same check.

**Web host and CLI.** `internal/webhost/quickload_saves_test.go` runs a
write-through title and a title with pending writes through the runner's own
commands: the save folder is byte-identical across a quick load and across a
start from the slot; the three refusals a person can act on read as the page's
sentences while the cause, naming the file, is in the log
(`TestQuickStepRefusalsAreWordedForThePage`, where a directory put in place of
the save file makes the real store fail to write, and a save file without read
permission makes it fail to read); an
earlier-format slot is offered, refused with its sentence and never touched,
and a new slot is written beside it; an earlier build's `previous` directory is
reported in the log and left byte-identical; a start from the slot that is
certain to be refused leaves the running game running and its saves claimed;
saves laid out as the released 0.5.1 leaves them, with dotted keys, nested
directories, an empty file and a leftover temporary file, stay byte-identical
and only the reserved directory is added; and the scenario passes over a real
WebSocket connection with the runner ticking on its own clock.
`cmd/cli/checkpoint_saves_test.go` runs `run -serve` and `run -quickload`: a
save made after the quick save is still the save after a live load and after a
start in another command, and an earlier-format slot ends the command with
status 1 and a reason that names the file.

**Local archives, 2026-10-03.** The opt-in probes ran on the tree before the
change and on this one. The continuation probes give the restored session a
copy of the store as it was at the boundary, so they establish, on real titles,
that storage a record no longer carries is rebuilt to the source's state. What
a load does to a later save is established by the authored tests above and the
real-title scenario below, not by these probes.

| Probe | Before the change | After it |
| --- | --- | --- |
| LGT `TestLocalLGTCheckpointsContinueIdentically`, 130 files | 126 identical, 2 ended together, 2 not LGT games | the same answer for every file |
| LGT sweep, a checkpoint at each of 150 boundaries | not run again | none refused in 126; the title packaged twice that ends itself is refused once it has ended, which the tree before the change answers the same way |
| KTF `TestLocalKTFClientCheckpoint`, three older modules | 3 | 3 |
| KTF, the 38 files of the `ktf` directory | 34; three differ in the saves they went on to write; one is not a descriptor archive | 37; the same one is not a descriptor archive |
| KTF, the 259 files of the 1.2 directory | 253 | 253, the same files, in a quiet run; 251 in a run beside other work |
| LGT, `run -ticks 500` against `run -ticks 300 -quicksave` and `run -quickload -ticks 200` in a new process, 130 files | 128 end on the same screen digest; 2 are not LGT games | the same |

The six files of the 1.2 directory that do not pass are two titles that end
themselves inside the probe, one whose boundary is refused because a clip's
owner still awaits collection, one that outruns the probe's five-minute limit,
and two files that are not KTF descriptor archives. A boundary refused for a
clip awaiting collection, or for a record over the allocation limit, depends on
when the collector ran: in other runs of each tree two or three further files
were refused once and passed the next time, and the run of this tree that
shared the machine with the other measurements passed 251.

Slots in the process comparison were 0.82 to 6.3 MB at tick 300, median
1.96 MB, as before; an LGT record of a title on its opening screens holds
little that was a file.

Without a quick save the two trees behave alike. A first run of 500 ticks and a
second run of 300 over the saves the first left, through the shared `run`
command, give the same exit status, screen digest and save bytes in both trees
for all 130 LGT files and for the 41 KTF files of the `ktf` directory and the
older modules. Those KTF runs repeat exactly when the same binary runs twice, so
the comparison has no noise floor.

**Upgrade rehearsal, 2026-10-03.** The released 0.5.1 command-line binary, built
from its tag, made the saves: each archive ran for 500 ticks with the fire key
pressed at seven fixed ticks, into a new save root. Each resulting tree was
copied, and the copies were read by 0.5.1 again, by the tree before this change
and by this one. No save a person made was read.

- LGT, 130 files: 102 titles wrote saves, 26 wrote none in those ticks and 2
  are not LGT games. For all 102, a second run of 300 ticks by this tree ends
  on the same final frame and leaves the same save bytes as the same run by
  0.5.1 and by the tree before the change. Over the same saves a quick save at
  tick 300, a start from it in a new process and 200 more ticks end on the
  screen digest of an uninterrupted 500 ticks, and a start from the slot with
  no tick leaves every save file as it was.
- KTF, 300 files: 166 titles wrote saves, 129 wrote none, 4 are not archives
  the released command runs and 1 outran the time limit. Through the shared
  `run` command, which steps a manual clock and repeats exactly, the tree
  before the change and this one end a second run of 300 ticks on the same
  screen digest and leave the same save bytes for all 166; 291 of the 304
  files 0.5.1 had made were byte-identical afterwards and the titles rewrote
  the other 13. A quick save at tick 300 and a start from it in a new process
  ended on the digest of an uninterrupted run for all 162 titles whose quick
  save was accepted, and a start from the slot with no tick changed no save
  file.
- The released command line has no `run`, so 0.5.1 itself was compared through
  `runktf`, which is paced by the wall clock. There two runs of one binary over
  the same saves can end on different frames, and five titles write different
  bytes on every run of any of the three binaries, which was checked by
  running each binary more than once. With that set aside, 100 titles agree
  with 0.5.1 on the final frame and on every save byte, 57 differ in the final
  frame alone and none differs in a way one binary shows and another does not.
- Four KTF quick saves were refused. Two were at a boundary where a clip's
  owner still awaited collection. Two were on titles that the released 0.5.1
  cannot run a second time either: they keep a save inside a directory and then
  ask whether the directory exists, and the store answered a read of a
  directory with an error, which ended the session. That defect was in the
  released build and was left for a separate change; it was fixed on
  2026-10-07 ([runtime boundary regressions](#runtime-boundary-regressions)).

**Records of no bytes, 2026-10-07.** `TestSaveRecordsKeepAnEmptyRecordApartFromADeletedOne`
pins the encoded bytes of a list holding empty, deleted and filled records and
requires decoding to give each back as it was. The KTF Java `DataBase`, the
KTF WIPI C record table and SKT RMS each write an empty record, read it in a
later session (counted, selectable, and on SKT a null `getRecord` and a
`setRecord` that fills it), and fail on the tree before the change. Saves made
from nothing by the released 0.5.1 over the local library — 300 KTF and 106
SKT files, 500 ticks with the fire key tapped seven times — hold 183 record
lists and not one record of no bytes, so no second run over them reads
differently. Run with this change, the 59 KTF titles that keep Java databases
write one such record: one title inserts an empty record 0 before its data,
which 0.5.1 stored as deleted. Two `runktf` runs of it over one save folder,
twice on each tree, all end normally on the same scene of play, the change's
saves holding the empty record and the earlier tree's the deleted one; the
final frames differ between any two runs of either tree, which `runktf`'s
wall-clock pacing does to this title.

**A Java database deleted while held, 2026-10-07.** In a running session the
next open of a deleted name takes the store a `DataBase` object kept; a test
writes through the old and the new object and reads one record list in both
and in a later session (it fails without the change), and a checkpoint taken
in that state comes back with the object on the name's one store. Twenty local
KTF archives name `deleteDataBase`. Through `run -serve`, forty rounds of
twenty ticks with the fire key tapped every third round, a first and a second
run over one save folder end on the same screen digest and leave the same save
bytes before and after the change for all twenty. A probe build that reported
the path showed two of them delete a database they held and open it again, and
take the kept store at that open.

**A linked save folder, 2026-10-07.** `TestCheckpointSlotBesideALinkedOwner`
stores and loads a slot over an owner directory that is a link, and requires
the slot to be in the reserved directory beside the link, the link to stay a
link and the directory it leads to to hold the saves alone.
`TestQuickSaveAndLoadOnALinkedSaveFolder` runs the scenario through the web
host's runner on both host titles: quick save, save in the game, quick load,
and the folder the link leads to is byte-identical across the load and is what
the restored game reads. On the tree before the change both fail: the quick
save is refused with "save replacement path is not a directory".

**Real titles through the scenario, 2026-10-03.** No input script takes a real
title to its save menu, so the save made in the game is one the title makes by
itself. `run -serve` ran each archive in rounds of twenty ticks, with the fire
key tapped in every third round, and watched the save folder for a change. A
second run then took a quick save one round before that change, ran until the
folder changed again after the quick save had returned, loaded the quick save
and read the folder. What the quick save itself stored, a pending write, does
not count as the title's later save.

| | LGT, 130 files | KTF, 300 files |
| --- | ---: | ---: |
| titles that wrote after the quick save | 84 | 104 |
| this tree: the write is still on disk after the load | 72 | 102 |
| the tree before the change: the folder is back as it was at the quick save | 72 | 99 |
| ended by itself during the rounds, on both trees | 12 | 2 |
| the quick save was refused at that boundary | 0 | none on this tree, 3 on the tree before |
| wrote only before a quick save could be taken, or only what the quick save stored | 24 | 68 |
| wrote nothing in forty rounds | 22 | 128 |

The refusals on KTF are a clip whose owner still awaits collection, or a record
over the allocation limit. They fall on different titles in the two trees and
on different runs of one tree: an earlier run refused two on each. After the
load every title that kept its write ran six more rounds without an error.

**Browser, 2026-10-03.** Chromium and WebKit at 390 px with touch, against the
release and the debug server, drove the page's own picker and keypad on three
authored storage titles and read the save folder from disk after every step.
Quick save and quick load were stored as two keypad cells the way the editor
stores them. On a KTF Java title and an LGT Clet the sequence was a save, quick
save, a save that leaves the file shorter, and quick load: the status line said,
in the page's wording, that the game went back to the quick-save moment and
that saves were not reverted, and the save folder was byte-identical across the
load. A key that patches the save in place then landed in the shorter file;
after the server was stopped and started and the game started from the picker,
quick load again left the folder byte-identical. On a native package with an
earlier build's slot beside its saves, quick load was offered and refused in the
error style with the sentence for an earlier format, the old file stayed
byte-identical, and a new quick save was written beside it and loaded. All four
engine/profile pairs passed. The page logged the refused load's reason, as it
does for any refusal, and WebKit logged the socket the script's own server stop
closed; nothing else was reported. These are authored titles, so the check
establishes the controls, the wording and the transport, not a real game's save.

### Storage fixtures and the boundary inventory

The three checkpoint fixtures make no storage call, so a Host test using them
could only imitate a game's save with its own store write. Authored storage
fixtures exist for every checkpoint variant. Each starts through the ordinary
loader and acts once per key press on one save of two four-byte parts: write
both, patch the first in place, read both back, delete, hold the save open
after writing the first part, open it with truncation without writing, and
finish through what was kept.

| Fixture | Variant | Surface | Where a held write waits |
| --- | --- | --- | --- |
| `KTFSaveArchive` | KTF Java/AOT | Java `File` | nowhere: stored at the call; the `File` keeps a private copy and its cursor |
| `KTFModuleSaveArchive` | KTF older module | Java `File` | the same |
| `KTFNativeSaveArchive` | KTF native, with a frame callback | file interface | in the written table until the frame ends |
| `KTFNativeSaveArchiveWithoutFrame` | KTF native, no frame callback | file interface | in the written table until a file or the session is closed |
| `LGTSaveArchive` | LGT Clet | WIPI-C files | in the handle buffer until the handle is closed |
| `LGTJavaSaveArchive` | LGT AOT Java | `File`, a stream on a `File`, or `DataBase`, chosen by a guest word | in the `File`'s buffer, written there through a stream too, until a close or a stream's flush; nowhere for `DataBase` |

The native interface has no delete, and a record store has no truncating open;
those actions are absent where the surface has none. Each fixture has tests of
its own actions against a store, and is captured and restored once to show
that it is a valid checkpoint subject.

Four backend pieces a load is built from have tests of their own: the sentinels
`ErrCheckpointSaveWrite`, `ErrCheckpointSaveRead` and `ErrCheckpointLegacy`;
`NewDetachedSaveStore`, the placeholder a record is validated against, which
answers every read as absent, refuses writes and counts calls; `ReadSaveLimit`,
which checks a directory entry's size before reading it; and
`DisplacedGeneration`, which reports a `previous` directory without reading it.
The journal's recovery is also tested from literal on-disk states, without the
writer that produces them.

Opt-in probes count what the platform holds for a title's storage at tick
boundaries, in in-memory stores:

```sh
WFEATURE_LGT_STORAGE_INVENTORY=1 go test -run TestLocalLGTStorageInventory -v ./internal/platform/lgt
WFEATURE_KTF_STORAGE_INVENTORY=1 go test -run 'TestLocalKTFStorageInventory|TestLocalKTFNativeStorageInventory' -v ./internal/platform/ktf
```

`WFEATURE_STORAGE_INVENTORY_OUT` names a directory outside the repository for
one record per archive. On 2026-10-03 the local libraries gave the following,
with no input sent, so these are boot and notice screens rather than play.

LGT, 200 ticks of warm-up and 150 boundaries each, 130 files: 105 Clets and 23
AOT Java titles ran; two files are not LGT games; two Java archives are one
title packaged twice and exit at round 13.

| At a boundary | Archives |
| --- | --- |
| an open file handle | 3 Clets, at every boundary |
| a writable handle | 2 |
| a dirty handle, a write only the buffer holds | 1 Clet, at every boundary |
| a handle whose buffer differs from the store | the same 1; none that is clean |
| an open `DataBase`, a file stream, a sink with bytes | 0 |
| two handles on one key, a pending truncation, a stale path list | 0 |

KTF descriptor runtime, 300 rounds of warm-up and 100 boundaries each, 38 files
in the local KTF directory: 36 ran, all of the Java/AOT variant.

| At a boundary | Archives |
| --- | --- |
| C file catalog entries | 17, up to 13 entries |
| live Java `File` payloads | 9, up to 29 |
| Java database catalog entries | 3 |
| a record database catalog entry | 1 |
| an open C file handle | 2, one of them at every boundary |
| files this session wrote | 2 |
| a `File` payload whose buffer differs from the store | 1, at every boundary |
| a stale catalog entry or ledger, a pending truncation | 0 |

The authored native package held nothing open or pending. No real native
package was in the local library on that date.

### Quick saves from 0.5.2

0.5.2 is the first release with quick saves, and this tree changed the records
inside a slot (audio component version 9, JVM heap version 2, the media
listener records) while the envelope stayed at version 2. An upgrade rehearsal
captured slots with the 0.5.2 tree from seven of the eight real scenes the
sound sections use (the eighth, an SKT title, cannot be quick-saved in 0.5.2
at all, which this tree repairs) and loaded them with this tree: all seven were
refused as damaged, `checkpoint record is missing fields`, which the page would
have shown as that English cause instead of its sentence for an earlier build.

The envelope is now version 3 and a slot is `<archive SHA-256>.v3.wfq`; a
`.v2.wfq` or `.wfq` file is an earlier build's, as
[the slot rules](architecture.md#leftovers-from-earlier-builds) describe.
`TestCheckpointSlotNeverTouchesAnEarlierBuildsSlot` runs both earlier names:
offered, refused with `ErrCheckpointLegacy` naming the file, never touched, and
a new quick save written beside it. `TestCheckpointRefusesAnEarlierFormatByVersion`
refuses version 1 and version 2 envelopes for their version at every size.
`TestQuickLoadRefusesAnEarlierBuildsSlotWithAReason` runs every host title
against both names: a start from the slot and a quick load both answer the
page's sentence for an earlier build, the running game and its saves are
unchanged, the log names the file left in place, and the new quick save beside
it loads. The rehearsal program is the ignored `build/_rehearsal`
(`rehearsal capture|load|store GAMES_DIR OUT_DIR PREFIX...`), built once in a
0.5.2 worktree and once here.

The same seven slots then went through this tree's slot store as the bytes
0.5.2 wrote. The `store` mode puts each one where a directory store keeps
slots, as `<archive SHA-256>.v2.wfq`, and asks for it the way a Host does. All
seven are offered, all seven are refused with `ErrCheckpointLegacy` naming the
file, none returns a byte, and every file is unchanged afterwards.

## Runtime boundary regressions

The 2026-09-17 fixtures cover thread lifecycle, archive selection/names, UTF-16,
JVM/ARM reentry, graphics and media ownership, storage failure recovery, and
intermediate frame delivery; the ordinary, debug, internal race and vet gates
passed after those changes. The
[fixture and ABI evidence](history/testing.md#runtime-runtime-boundary-follow-up-2026-09-17)
is in the implementation record. That change included no new real-game,
physical-device or browser acceptance.

The alternate LGT graphics context layout remains unconfirmed. The later
[KTF investigation](history/ktf.md#ktf-qa-2026-09-21-native-environment-return-and-the-slow-case)
establishes tag-2 word results in the environment; other tags and wide
environment returns remain unconfirmed.

**LGT class chains (2026-10-02).** An LGT module states what each of its
classes extends, and a chain can come back to itself. `java_class_chain_test.go`
plants such records in guest memory (a class over itself, two over each other,
and a class registered under the root of the platform's hierarchy above a
platform class) and requires preparation to fail with the class named, the type
check to return, and every chain left behind to end. The layout's check by name
has a table of shapes it accepts and refuses, each then walked. Before the fix
the first two prepared without error and the type check did not return. One
more test requires the specification's hierarchy table to end, which several
walks rely on and nothing else checks.

**A directory where a save key points (2026-10-07).** A save key whose path is
a directory reads as no entry. `TestSaveReadOfADirectoryReportsMissing` asks it
of the directory and memory stores, through the ordinary and the bounded read,
before and after a save below it, and requires a write to it to fail without
touching that save. The KTF `FileSystem.exists` and LGT `MC_fsIsExist` tests
ask about a folder over three and two runs of one save directory; all three
fail on the tree before the fix. Two local KTF titles that keep their saves in a
folder ended their second `runktf` with
`read save fs/<folder>: ... is a directory` before the fix and run to the end
after it. Tests that used a directory as their unreadable entry now use a file
without permissions or an injected failure. Two quick load tests that refused a
load over a directory where the save file had been now require the load to
treat it as a missing save: the object over it is empty and the tree is
unchanged.

**Members a sustained key sweep reached (2026-10-10).**
`runtime_input_method_test.go` holds a title's own `InputMethodHandler` field to
the edits three titles' listeners apply. The keypad types a digit only in the
digit mode and sends clear as a deletion; letters, Hangul, releases, star, hash
and the navigation keys come back unprocessed, and a handler without a listener
processes nothing. A test card that hands its field every press but fire and its
mode key shows the Host text input offered from the listener's registration,
kept through the presses the field takes and the mode switch, and withdrawn
after fire, under another card and for a title with its own event loop. A commit
of three Hangul syllables reaches the listener as three single-character
insertions over three carrier presses, a spent edit is refused, a field that
closes partway keeps what it was handed and refuses the rest, and an edit taken
before the field closed sends no key. A field rebuilt while handling a key, with
a message over it, stays open through the press that dismisses the message and
closes after taking a key; one opened outside a key closes on its confirmation.
A numeric constraint takes Host digits and refuses letters, a text component's
handler opens nothing, and the open field survives a heap checkpoint with the
text input offered before any key. The same file resolves
`Character.<init>(C)V`, `String.<init>(Ljava/lang/StringBuffer;)V`,
`notifyKeyInput` and the two `StringBuffer` members through the guest's class
record and runs them. On real archives a probe drove the first title's field
open on a manual clock and committed through `Session.TextInput`: the text
appears in the field and becomes the candidate's name on fire, six characters
bring up the title's own message after the fifth and the rebuilt field takes the
next commit, and a checkpoint taken with the field open and loaded into a new
session offers the text input before any key; the second title's store-name
field takes a commit and keeps six of eight characters.

The sweep that found the three members (every local KTF archive for 3,000 ticks
at four times speed, a key every twelve ticks) was run again on the final
change: 267 archives ran to the end of the script, 15 ended with an error
(seven of them the title's own `System.exit`), and 18 were still running at the
180-second limit, against 254, 20 and 26 in the run that found the three. The
three titles run all 3,000 ticks and no run stops on a method lookup; the one
lookup still failing was the field `TextComponent.m_cPos:I` in one title, a
failure [recorded before](history/ktf.md#ktf-qa-2026-09-21-comparison-and-current-gates)
and published since (below). Every title whose outcome differs between runs had
already flipped the same way across earlier runs of this sweep, and the four
that looked worse on the first rerun gave the same result twice each on `main`
and on this change, so the differences are the run-to-run variation of a
`-play` session under eight workers on eight cores. Two titles ended some runs
on an uncaught guest exception, a `StringIndexOutOfBoundsException` after typing
into an LWC text box and a `NumberFormatException`, in the run that found the
three as well; both come from the titles' own `keyNotify`, and the key path now
ends only that call (below). See
[the KTF history](history/ktf.md#implementation-three-members-a-sweep-that-held-keys-down-reached).

**The rest of the core library, a text component's fields and a key's exception
(2026-10-10).** `runtime_core_members_test.go` resolves the 45 members the KTF
table lacked through the guest's class record and runs the ones with a value to
give: the radix forms in both signs, `Long`'s hash of a value with a high word,
`Math` against values the specification names exactly, `String.intern` handing
two equal strings one object, and a character array printed to the log.
`TestEveryPublishedCoreClassDeclaresItsCLDCMembers` requires every public or
protected core-library member of a published class to be declared, apart from
five the library keeps for itself, and fails on the earlier table.
`TestThreadPriorityIsKeptForGetPriority` keeps an in-range priority and ignores
one out of range; `TestThreadJoinParksTheWorkerUntilTheThreadEnds` parks a worker
through three slices of a live thread and returns once it ends, and
`TestThreadJoinOutsideAWorkerReturns` returns at once for a thread never started
and on the client thread. `runtime_text_component_fields_test.go` builds a text
field in guest memory and reads its payload: the handler, characters exactly as
long as the text, their count, the caret, the mode, -1 for no limit, the
constraint, the font and the display, each field resolving through a text
field's class record at the offset it is published at. A title's own caret
survives a call that edits nothing, and an insert, a delete and a new value each
put it where they leave it; a title's own mode word survives a text edit and
gives way when the handler is given a mode; a Host commit reaches the character
words; and a component registered under the earlier four-byte layout keeps
every word past it. `TestAnUncaughtExceptionInKeyNotifyEndsOnlyThatKey` sends a
key whose `keyNotify` throws: the session goes on, the exception is counted, and
the next key is delivered; it fails before the change.

On real archives the title that stopped on `m_cPos` at tick 883 now runs all
3,000 ticks of the sweep's key script, through its name entry to its menus. The
two exception titles each ran the script four times on the fixed build and
reached 3,000 ticks every time. `run -ticks 500` gives the same digest before
and after over the 282 local archives (two titles that differed once with eight
runs at a time agree when run alone), and the 44 titles that extend `Thread`,
`InputStream` or `Random` reach the same tick with the same error under the key
script, the two exceptions finishing alike on three repeats each. See
[the KTF history](history/ktf.md#implementation-publishing-the-rest-of-the-core-library).

**Fixture regeneration.** Compile `internal/platform/ktf/testdata/src/ReentryProbe.java`
with `javac -source 1.8 -target 1.8 -g:none` into a temporary directory and copy
only `ReentryProbe.class` into `internal/platform/ktf/testdata/`; its
`ReentryBridge` declaration is compile-time only, and the test installs the ARM
body. The SKT `async-failure.jar` and `tutorial-cache.jar` recipes are in
[`internal/platform/skt/testdata/README.md`](../internal/platform/skt/testdata/README.md).
General fixture commands, including the `javastub` class path, are in
[compiling a Java fixture](history/testing.md#implementation-compiling-a-java-fixture).

## Reading old validation

The sections below are dated verification records for audio, release checks and
text input; each states its own date, tree and limits. Earlier experiments and
release checks are in [testing history](history/testing.md).
[Coverage audits](history/coverage.md) keep the 2026-09-12 source snapshot;
their missing-method tables are historical, not a current task list. Current
platform overviews identify supported behavior and remaining limits.

### Independent audio ownership

The [2026-10-08 ownership repair](audio-ownership.md) adds backend ownership and
checkpoint regressions, JSON/binary capability and cancellation tests, and an
authored SGS Host route through dropped sound, quick load and reconnect.
`web/acceptance/audio-ownership.mjs` renders simultaneous clips in Chromium and
WebKit, cancels one and compares the remaining output with a separate reference.
The existing coarse-clock timing route also passes. These checks do not establish
physical-phone listening or the remaining source/controller contracts.

### Guest audio gain

`internal/backend/audio_gain_test.go` covers device and clip multiplication,
active mute without position loss, raw checkpoint output, malformed levels,
late sink attachment and legacy scaling. KTF VM, LGT ARM Java/C and the authored
SKT `audio-gain.jar` exercise their native adapters; the SKT fixture also restores
both clip levels through a complete checkpoint. Host tests verify gain before
reconstructed sources in both protocols, dropped mute recovery and older pages.

`web/audio-gain.test.mjs` checks the source routes and pending automation
after a clock reset. `web/acceptance/audio-gain.mjs` compares rendered MIDI and
nonperiodic PCM against uninterrupted references in Chromium and WebKit,
through zero, quarter and full gain, with sample tolerance 0.000001.

`internal/backend/audio_transient_test.go` checks overlapping transient sounds,
preserved reusable clips, cleanup after encoded restoration and refused loads.
`internal/platform/skt/media_tone_test.go` runs 512 sequential tones, checks
guest argument errors and capability filters, and restores an active Java tone
through the complete SKT checkpoint path before verifying its reclamation.

`internal/platform/skt/media_volume_test.go` and the authored `media-volume.jar`
exercise MIDP control interfaces from Java, stable identity and array isolation,
invalid-state queries, live MIDI/PCM level/mute changes, duplicate-event
suppression, reentrant callbacks and concurrent native setters/getters. A full
checkpoint preserves the muted control/listener graph and a retained closed
control; five malformed graph variants are refused before activation.

### Clip pause and envelope continuation

`internal/backend/audio_pause_test.go` checks cursor/repeat retention, frozen
note/drum ages and PCM frames through encoded checkpoints, replay isolation,
active and paused voice budgets, eviction order and sample-budget refusal.
Invalid clocks and malformed state are refused before output is cancelled.
Platform tests exercise KTF Java, LGT Java/C, SKT WIPI/MIDP and SKVM through
their existing authored fixtures. They check remaining gates, repeat changes,
explicit Stop versus Pause, rewind, paused quick load, deallocate reentrancy
and SKVM wait interruption. Platform checkpoint guards use paused guest time
even after long pauses; KTF checks include speed changes.

The web Host negotiates `sound=resume` through the WebSocket handlers and
tests envelope ages in JSON and binary alongside older capabilities. The page
tests route both formats and reject truncated resume operations.
`web/acceptance/audio-resume.mjs` renders melodic, PCM and percussion resumes
against independent native Web Audio references in Chromium and WebKit. Both
engines match within 0.000001, remain silent during pause and preserve a peer
source. Melodic phase is deliberately fresh in the reference. The gain,
ownership and coarse-clock browser checks continue to pass; see
[pause verification](audio-ownership.md#verification).

### MIDP loops, progress and event delivery

`internal/backend/audio_playback_test.go` covers exact finite counts across
coarse ticks, replay after completion, frozen media time, finite rewind and
encoded progress restoration. Invalid remaining counts, positions and
completion counters are refused. KTF, LGT and SKT checkpoint guards cap finite
catch-up work at the remaining passes and use the frozen clock while paused.

The authored `media-lifecycle.jar` exercises the Player interface and receives
boxed Long event payloads from Java. The 400 ms score emits exactly two attacks
when count 2 is advanced by 1.3 seconds. Its event history is STARTED(0),
END_OF_MEDIA(400000), STARTED(0), END_OF_MEDIA(400000); state becomes PREFETCHED
and a subsequent start replays from zero. Tests verify stopped media time,
remaining gates, duplicate suppression, closed guards and callback-generated
work waiting for the next `RunPending` pass. Full checkpoint restoration after
one completed pass preserves the remaining pass, pending events, payloads and
listener/control/Player identities without duplicate delivery. Standard event
names are compared by `==` in the Java callback. A previously delivered name
also retains its literal identity immediately after restoration, before queued
callbacks run.

The JVM `StringIdentity` Java fixture and Go regressions cover repeated and
cross-class literal loads, class-file/native constants, distinct constructed
strings, `String.intern()` receiver adoption and encoded heap round trips.
Concurrent interning, count/text budgets and malformed pool records have
separate tests. A refused restore preserves the destination pool; a successful
restore replaces its bootstrap objects. Heap version 2 carries the canonical
roots, including empty strings and embedded NUL characters.

Malformed queued-event and Player graphs are refused before activation,
including an open Player omitted from the registry despite remaining reachable
from Java. Concurrent event producers and delivery are exercised under the
race detector; removing a listener preserves its already queued notifications.

Host/native concurrency regressions run media-time queries, stop/start/rewind
and SKVM pause/resume against advancing clocks. The earlier per-Player exclusion
workaround has been replaced by [whole audio transaction serialization](#global-audio-score-order)
so progress queries can merge peer scores without racing a transition. An
authored Java loop worker also verifies that successful SKVM media replacement
interrupts its old wait, while invalid replacement leaves the previous sound
playing.

### Live channel controls

`internal/backend/audio_controls_test.go` verifies current controller values
before resumed note output, original per-note programs, raw velocity and
remaining envelope age. It covers reconnect, encoded checkpoint restoration
and pause/resume with two owners and overlapping notes. The regression fails
under the former replay of stale per-note controllers.

`web/audio-controls.test.mjs` covers live volume/expression/pan, zero recovery,
unmodified envelopes, shared channel nodes, retained release/drum tails, owner
and channel isolation, PCM independence, activation, interrupted/same-time
ramps and clock-reanchor cancellation. Existing timing/resume tests now inspect
the velocity envelope before channel gain; their scheduling and age assertions
remain intact.

`web/acceptance/audio-controls.mjs` renders seven scenarios in Chromium and
WebKit and compares them against independent native graphs, with a maximum
sample error below 0.000001 and explicit RMS/stereo-energy assertions. Both
engines pass at 5.960464477539063e-8 maximum error. The resume, gain, ownership
and twelve-note 90 ms-clock acceptance scripts pass alongside it. `make test`
(321 Node tests), `make test-debug`, race, vet and both cgo-free server builds
passed for this change; local logs are under `build/sound-controls/`.

### MIDI sustain and parameters

`internal/backend/audio_midi_state_test.go` covers pedal-held released keys,
zero-velocity note-on, CC120/121/123, one-shot drum lifetime, RPN/NRPN partial
and null selection, cents carry, bounds and reset preservation. Reconnect,
encoded checkpoint and paused resume restore parameters before any resumed
note and reproduce its released-key flag under the held pedal. Invalid fields,
released drums, released keys without sustain and old component versions are
refused before output. A legacy sink regression observes each note's owner
controls at note-on; it fails when independent-owner replay ordering is used
for a flattened sink.

`internal/webhost/audio_midi_state_test.go` exercises JSON and binary output,
including reconstruction, checkpoint restore, peer isolation and legacy
flattening. The maximum-state replay fixture now varies sensitivity, both
selector pairs and selected family for every channel of 256 sound owners.
It verifies every state independently and returns to the ordinary collection
limit after reconstruction. Focused Host tests also pass under the race detector.

`web/audio-midi-state.test.mjs` has nine state/scheduling regressions.
`web/acceptance/audio-midi-state.mjs` separately renders nine authored scenarios
against native Web Audio graphs. Its expected actions identify source releases,
cuts and frequencies directly rather than interpreting MIDI controls. Both
graphs apply actions at the same suspended rendering boundaries; pre-scheduling
the reference's future frequency changes caused a comparison discrepancy before
the reset and was corrected without increasing the 0.000001 tolerance.
Chromium and WebKit pass with maximum sample error 5.960464477539063e-8.
The five existing acceptance scripts (controls, resume, gain, ownership and
timing) also pass in both engines.

All four required gates, both cgo-free server builds and 330 Node tests pass.
Six real archive scenes retain MIDI/PCM output and five successful restores;
the known SKT WIPI Display-owner refusal is unchanged. Local results and logs:
`build/sound-midi-state/`. These checks do not substitute for phone listening.

### SMAF decoder bounds

`internal/audio/smaf/limits_test.go` uses small per-call budgets to verify every
exact boundary and one-over refusal without large hostile allocations. It covers
all sequence dialects, overwritten sequences, nested/unknown chunks, ignored
records, atmosphere event expansion, repeated PCM and framed SysEx. Public
`Parse`/`Play` reject an excessive compressed declaration after a valid track,
while ordinary malformed tails retain the previous behavior. Disabling the
shared charging function makes nine regression groups fail.

The separate allocation/overflow regressions reproduce an oversized single-leaf
Huffman expansion, setup length overflow, track/gate products, accumulated time
and atmosphere tails. They pass after repair, including the exact uint32 time
boundary. `internal/backend/audio_decode_test.go` proves `Audio.Load` reports
the typed resource error without changing active output or consuming a handle.

`FuzzBoundedSMAF` seeds mobile, handset, PCM, compressed and Softbank data,
length overflow and aggregate failures. Fresh small budgets bound each call;
the target checks no partial result after a hard failure, output ceilings and
input immutability. A 30-second two-worker run passed 1,204,551 executions.
All four required gates and both cgo-free server profiles passed. The page did
not change in this decoder change, and the 330 Node tests still passed.

Before/after decoder binaries produced identical membership, complete event and
PCM/SysEx hashes and metrics for 11,175 unique local sounds. The comparison exits
successfully; the scanner separately exposes 1,014 unchanged ZIP-read exclusions.
See [the audit](history/audio.md#bounded-decoding) for measured maxima and coverage.
Local logs, frozen binaries and anonymous comparison: `build/sound-bounds/`.

### HPS exclusive framing

`internal/audio/smaf/hps_exclusive_test.go` builds complete authored SMAF files
around [the HPS exclusive contract](audio.md#hps-exclusive-messages). A sized
sequence message must keep its payload and final `F7`, drop its size byte, and
leave the following note's onset and deadline where the score puts them. One-byte
sizes of 12, 128 and 255 carry an interior `F7`, an `FF F0` pair, zero runs and
an `F7` just before the terminator, all of which must stay payload; decoding
must not modify the input. Seven malformed tails (short header, missing size,
zero size, truncated payload, missing terminator, terminator outside the size,
interior `F7` only) must keep the messages and notes before them, the next
setup chunk, the next sequence chunk and the next track. HPS setup chunks must
emit back-to-back messages at time zero ahead of the sequence, and their bytes
and events are charged to the shared budgets at the exact boundaries. Softbank
sizes 0, 128 and 255 and a 128-byte Mobile MIDI-length message pin the other two
dialects to their previous output. `TestExclusiveDelimitingDiffersByDialect`
now states the sized handset form instead of the lengthless one it assumed.

Run against the pre-repair `score.go` and `player.go` through a Go overlay,
five of the six new tests and the corrected dialect case fail; the other-dialect
test passes on both, as expected. All pass after the repair in normal, debug
and race modes, alongside the unchanged decoder-bound and fuzz seeds, and a
30-second `FuzzBoundedSMAF` run passed 5,572,442 executions.

The corpus comparison freezes the pre-repair decoder and rescans the same
11,175 carrier-local records. Notes, waves and per-trigger PCM sizes are equal
for every record; the event-count change equals the added setup messages
exactly; each of the 2,676 changed outputs has a recorded reason; and in all
7,763 HPS sequences the decoded duration, note, control and exclusive counts
and timeline hash match an independent size-aware cursor that ends at EOS. The
measured effects are in [the audit](history/audio.md#sounds-without-audible-events).
The scanner keeps the known 1,014 KTF member-read exclusions and exits 2. The
local KTF acceptance probe still plays all 895 SMAF files in 38 archives. The
same eight real scenes as [the fractional PCM check](#fractional-pcm-reconstruction)
start, change speed, capture, restore and tick again with no failure and empty
stderr; their PCM totals (12 routed waves, 23,268 samples) are unchanged. Logs,
the overlay and the anonymous comparison are under `build/sound-hps-exclusive/`
and `build/sound-empty-classification/`.

On 2026-10-09 the complete working tree also passes `make test` (427 Node
tests), `make test-debug`, `go test -race ./internal/...`, `go vet ./...` and
both `CGO_ENABLED=0` server profiles in an environment that permits binding
ports, so the server, appserver, launcher, webhost and wsproto socket tests run
too. Those were the tests the earlier sound sections record as blocked.

### Loaded audio admission

`internal/backend/audio_resources_test.go` covers combined entry/byte limits
through decoded load, authored load and transient playback. It verifies exact
boundaries, atomic refusal, no consumed handle, retained reusable stop/pause/end
capacity, all five transient removal routes, repeated payload accounting,
encoded restore, malformed active keys and concurrent admission. The full MIDI
key-space fixture admits 2,048 distinct keys at exactly 4,097 reserved entries
and 147,648 bytes, while output remains capped at 24 audible voices.

Before repair, 250 repeated passes of an unmatched key retained 501 active
entries; velocity-zero note-on added another held record, and mutating the
caller's nested buffers changed loaded/transient data. All three regressions
now pass. The new 11-test suite also passes under the race detector. All four
required gates, both cgo-free server builds and 330 Node tests pass. The decoder
also compiles for Linux/386 with cgo disabled.

Six real archive scenes retain MIDI/PCM output, five successful checkpoint
restores and the existing SKT WIPI Display-owner refusal, without execution or
input errors. Logs: `build/sound-bounds/loaded-*.log`; anonymous smoke results:
`build/sound-bounds/runtime-loaded.jsonl`. The page and session protocol did not
change in this admission change.

### Checkpoint Display and audio catch-up

The authored `audio-gain.jar` covers both WIPI Display factories before MIDP
owner binding, shared factory identity, capture/prepare/commit, preserved clip
aliases and active gains. A later MIDP lookup binds the existing Display to
its first MIDlet; a second owner is refused. Invalid Display/owner roots are
refused at capture and typed restore without displacing the live session.

`TestJavaCheckpointAcceptsConsumedAudioPrefix` independently exercises capture
and detached preparation after 1,200 note-on/off pairs have already completed.
Both failed under the old whole-score note-work product, despite only a future
End remaining. The shared `AudioCatchup` tests cover exact/over-limit event,
payload and ordered key-work budgets, multiple owners, consumed/future events,
repeat boundaries, cheap same-key retriggers, finite passes, frozen pauses,
zero-length scores, maximum clocks and immutable malformed-state refusals.
Positive note searches and stable release compaction have separate adversarial
coverage; the Java/SGS refusal tests retain unchanged ordinary saves and a
running source. Existing KTF/LGT pause and finite-loop regressions pass too.

All four required gates, both cgo-free server builds and 330 Node tests pass.
All six previously sampled real scenes now restore and execute the following
tick, with MIDI/PCM output and no execution/input errors; stderr is empty.
Logs and anonymous results: `build/sound-catchup/`. Earlier Display-only
evidence is in `build/sound-wipi-display/`. No page or wire format changed.

### KTF speed-change continuity

Authored KTF clock/audio tests reproduce the old backward clock at 0.5x and
the skipped remaining gate/repeat at 2x. Seven regressions now cover elapsed
guest time/date continuity, subsequent rate, active/prepared aliases, one Host
clock sample, fractional rounding, clamping, atomic range refusal and paused
audio. A serialized client checkpoint restores on another epoch after a
three-hour detached activation delay; saved output age and remaining finite
passes continue correctly without changing the source.

Shared-session tests cover eight initial/setter rates, normalized stored
options, accepted guest/public/input-repeat agreement, the 600 ms held-key
delay and successful checkpoint capture after a refused rate. Before repair,
raw and nonfinite shared rates invalidated checkpoints or advanced input repeat
at a different rate from the guest. A separate backend regression reproduces
NaN corrupting `SpeedClock` and verifies its normalized future progression.

All four required gates, both cgo-free server builds and 330 Node tests pass.
Two real KTF scenes each run through 0.5x, 2x and 1x, then restore and execute
another tick; MIDI/PCM remains present and stderr is empty. The six measured
before/after clock deltas are forward and under 9 microseconds. Logs, baseline
failures and anonymous results: `build/sound-speed/`. No page, transport or
checkpoint schema changed; physical listening remains separate acceptance.

### SKT WIPI playback listeners

The authored `WIPIListenerMIDlet` JAR and 17 Go tests cover deferred integer
events, no-op and unsupported clips, each natural repeat, listener replacement
and null removal, reentrant restart, a full queue and concurrent transition,
replacement and delivery. The API test resolves the real installed interface
method and all eight constant fields; the original declaration and missing
START delivery each fail their baseline regression.

Review found that a listener implementing an interface derived from
`PlayListener` was incorrectly refused. The JAR now uses such an interface,
and both setter and checkpoint paths reproduce the original refusal. The
JVM `InterfaceIdentity` Java fixture covers transitive/diamond/inherited
interfaces through `instanceof`, casts and interface calls. Native metadata
tests cover cycles, distinct-type and edge work bounds, missing branches,
nulls and the existing array rules. Diagnostic baselines and subsequent gates
are under `build/sound-interface/`. All four gates, both cgo-free profiles,
330 Node tests and the six-scene restore/continuation probe pass again after
this JVM repair; stderr is empty.

Full checkpoints retain paused gates, pending recipients and unreferenced
playing owners. A record with the previous native Player kind and reference
layout restores and continues, then can be captured again. Eighteen malformed
ownership/event cases are refused without changing source audio, pending
events or ordinary saves. Forced Go collection plus JVM heap refresh verifies
that active/paused owners survive, idle owners are collectible, and completed
or stopped owners are retained only until their queued callback is delivered
and the guest releases its event history.

`make test` (330 Node tests), `make test-debug`, `go test -race ./internal/...`,
`go vet ./...` and both `CGO_ENABLED=0` server builds pass. The six real archive
scenes retain MIDI/PCM output, restore and execute their next tick, with no
start/input/execution errors and empty stderr. Logs and anonymous results:
`build/sound-wipi-listener/`. This verifies the SKT Java callback implementation;
physical-phone listening remains separate work. The
page and wire protocol did not change.

### KTF WIPI playback listeners

`internal/testfixture/ktf_listener.go` authors a complete descriptor/JAR/AOT
application with a real Thumb callback; it contains no copied runtime or game
bytes. Twenty-seven Go tests cover the callback ABI and installed constants,
deferred transitions, per-pass completion, replacement/null recipients,
no-op and unsupported clips, reentrant restart and bounded queues. The original
no-op setter fails the START regression. Host deadline tests cover a long guest
sleep, a guest-owned event loop, pause/resume, speed changes and a zero-length
one-shot. Derived guest interfaces with a cycle remain valid across restoration.

Full checkpoints retain pending recipients and a paused note's age and
remaining gate after a long detached activation delay. Forced Go/guest
collection verifies active/paused roots, idle cycle collection and release
after pending completion/stop delivery. A record without the media carrier and
with the old empty interface restores without rerunning startup or inventing
historical END events, and can be captured and restored again.

Twenty-four malformed cases cover missing/wrong owner and recipient references,
carrier identity, counts, progress, active flags, listener fields, executable
callbacks and disagreement between cached types and guest memory.
Refusal leaves the source audio, queue and ordinary save intact. Review also
reproduced two BaseClip regressions: overstrict validation rejected supported
playback checkpoints, while understrict event validation admitted a non-Clip
callback argument. Both are repaired and have separate baseline failures.
Further review reproduced new generic events being delivered during the media
callback's round and a recoverable generic exception discarding the waiting
media prefix. Empty, pending and full generic queues, both cross-queue posting
directions, and exception recovery now have regression coverage. Saved audio
and media completion counters must match; small, overflowing and stopped
unreconciled backlogs are refused during preparation.

The existing outbound sound/frame test also exposed a real-time sleep race
under concurrent validation load. It now uses the standard library's virtual
test clock, asserting no write before the delayed frame and one combined
write after it. One hundred race-enabled repetitions pass without changing
the production linger interval or wire format.

`make test` (330 Node tests), `make test-debug`, `go test -race ./internal/...`,
`go vet ./...` and both `CGO_ENABLED=0` server builds pass. The six real archive
scenes retain MIDI/PCM output, restore and execute their next tick, with no
start/input/execution errors and empty stderr. Logs and anonymous results:
`build/sound-ktf-listener/`. No page or wire format changed;
physical-device listening remains separate acceptance.

### LGT WIPI playback listeners

`internal/testfixture/lgt_listener.go` authors a complete descriptor/JAR/AOT
application, boots its Jlet and executes a real ARM playback callback. No
runtime or game bytes were imported. The fixture checks receiver, Clip, event
and parameter words, bounds its own history, and can restart a completed Clip
through the imported Player. The original missing delivery and lost pending
checkpoint events fail executable regressions in
`build/sound-lgt-listener/lifecycle-before.log` and `checkpoint-before.log`.

Tests cover deferred transitions, existing no-op boolean results, original
recipient snapshots after replacement/null, per-pass END without synthetic
START, reentrant restart, native/completion queue limits and guest-clock
deadlines. Zero-duration one-shots, paused time and uncaught callback exceptions
are included. The static-field import path verifies all eight event constants;
`constants-before.log` records their original zero values.

Forced guest collections cover active and paused owners, a reachable idle
Clip's listener edge, queued old recipients, release of idle cycles and native
sounds, and collection twice inside the first callback of a detached batch.
Native target tests refuse unissued copied vtables, wrong Clip/listener types,
wrong descriptors, invalid executable entries and malformed raw class graphs
without replacing the previous listener. Real archives exposed omitted nominal
interface metadata with an exact executable callback member; authored live and
restore tests now accept that observed AOT form. Inherited/derived interfaces
and both stripped direct-interface dispatch forms remain executable. Cached interface or
superclass metadata cannot override a different raw guest declaration.
Review also reproduced stripped child overrides being bypassed by a named
parent. The authored regression compares deferred delivery with an ordinary
guest interface call, including both dispatch forms and full restoration;
`review/override-before.log` records the original failure.

Full checkpoints preserve pending recipients, paused repeat progress, already
completed passes, cleared buffers and guest GC ownership without rerunning
startup or reading saves during preparation. The previous strict version-2
shape restores without historical callbacks and can be saved/restored again;
an older strict reader refuses the new version-3 envelope. Malformed cases cover
ownership, shared sound handles, exact completion counters, pause/repeat/gain,
C/Java state mixing, event limits, raw target records and both readers' strict
unknown/duplicate/missing-field checks. Refusal leaves source playback and its
pending queue usable.

`make test` (330 Node tests), `make test-debug`, `go test -race ./internal/...`,
`go vet ./...` and both `CGO_ENABLED=0` server profiles pass after the real AOT
compatibility repair. Formatting and diff checks pass; final read-only review
found no remaining issue. The six existing real scenes retain output, restore
and execute the next tick, with empty stderr. The LGT Clet was also rerun after
the override repair. Two additional real Java archives then ran for twelve
seconds with three confirm-key presses and restored their version-3 media
snapshots without startup/input/tick errors: `735a579d82ac53bb` retained one
Clip and emitted 74 note starts; `70d709c40e10541f` retained two Clips and emitted
nine note starts plus one PCM start. Both executed their next restored tick;
stderr is empty. These runs use in-memory saves and do not change real saves.

Final logs and anonymous results are under `build/sound-lgt-listener/`, including
`runtime-java-final.jsonl`. The `pre-corpus-*` gates preceded discovery of the
omitted-interface regression; the unprefixed gates include its repair. The
page and wire format did not change. Physical-device listening remains separate
acceptance.

### Global audio score order

`internal/backend/audio_order_test.go` checks explicit note sequences across
three owners, finite and unbounded repeats, equal deadlines, coarse 950 ms
advances, separate deadline passes and an intervening checkpoint. All produce
the same twenty note gates. A separate 32-note interleaving verifies which 24
melodic voices survive under a fixed output clock. Progress queries merge all
owners, resumed voices follow older due peer attacks, and `PlaybackState`
observes a serviced boundary without emitting or advancing anything. Existing
pause, transient, maximum-clock and malformed-state tests remain in force.
The original per-owner drain fails all four initial ordering regressions.

`internal/platform/skt/audio_order_test.go` holds a Player stop between progress
and pause while another Player query or raw SKVM pause attempts to advance the
clock from 450 to 850 ms. Removing the transaction guard fails both cases with
an invalid pause clock. A bounded concurrent test also runs two Players, raw
clip transitions, 32 tones and Host advancement, then verifies independent
paused/running states and full checkpoint capture/preparation. The WIPI
listener regression covers replacement, removal and late registration after
a peer query has completed the old owner's score; the end keeps its original
recipient exactly once, and late registration creates no historical callback.

The KTF and LGT `audio_order_checkpoint_test.go` fixtures enter their registered
Java/AOT APIs with two Clips and no intervening Host audio service. Stopping or
pausing one must reconcile the peer's natural end before the requested
transition. Tests preserve recipient snapshots, clear completed ownership,
capture/restore immediately and reject duplicate delivery. Before repair,
both strict checkpoint paths refused stale peer completion records. The LGT
mixed C/Java regression additionally resumes a C clip past a Java peer's end;
its Java notification and strict checkpoint must remain valid. Existing record
versions and exact completion validation remain unchanged.

Final validation on 2026-10-09 passes `make test` (330 Node tests),
`make test-debug`, `go test -race ./internal/...`, `go vet ./...` and both
`CGO_ENABLED=0` server profiles. Formatting and diff checks pass. Read-only
review found the LGT C-resume omission above; its regression and repair are
included in these final gates, and the follow-up review reports no issue.

Eight existing real scenes (two KTF, one LGT Clet, two LGT Java and three SKT)
run for twelve seconds with three confirm-key presses, emit audio, restore a
checkpoint and execute the next tick without startup/input/tick errors or
stderr. All three LGT scenes were repeated after the final C-resume repair.
The probes use in-memory saves. Final gate logs and anonymous scene summaries
are under `build/sound-event-order/`; the pre-review gate logs are not the final
acceptance result. Reproductions include `backend-order-before.log`,
`resume-before.log`, `skt-order-before.log`, `platform-checkpoint-before.log`,
`listener-recipient-before.log` and `c-resume-before.log`.

The page and wire format did not change. These checks establish backend score
order, concurrency and continuation; true event timestamps, browser playout,
Host-time aging under coarse batches and physical-device listening remain
separate work in the [audio audit](history/audio.md#guest-event-delivery).

### Audio presentation timestamps

`internal/backend/audio_timing_test.go` compares fine and coarse service across
owners and repeats, checks piecewise rate changes, pause/resume/gain/stop times,
negative overdue deadlines after restoration and transient end cancellation.
Retained-state comparisons include drum expiry and exact PCM suffixes on a
stationary Host clock. A slow-guest regression prevents expired output from
becoming young again. `SpeedClock` returns a rate transition from one source
sample, which lets platform audio share the exact boundary.

KTF timing tests exercise pre-runtime rate setup, GC cancellation and a real
listener completion across speed change, strict checkpoint validation and
restore. SKT tests invoke both WIPI volume signatures between Host ticks.
These complement the existing platform pause, rate and checkpoint tests.

`internal/webhost/audio_timing_test.go` covers collector deadlines and silent
frontiers, binary selection bytes, zero/signed timestamps, legacy JSON/binary
fallback and negotiated, epoch-bound recovery. The socket negotiation test
also includes supported and unsupported timing queries. Node tests exercise
both decoders, complete-batch refusal, source and automation times, repeated
retired-graph cleanup, short gates, expired-percussion admission, interruption,
malformed-first-packet recovery and quick load with recovery outstanding.

For native rendered comparison:

```sh
PLAYWRIGHT_MODULE=/path/to/playwright/index.mjs node web/acceptance/audio-presentation.mjs chromium
PLAYWRIGHT_MODULE=/path/to/playwright/index.mjs node web/acceptance/audio-presentation.mjs webkit
```

The harness serves local modules through browser request interception, without
binding a server port. It renders identical notes, PCM, sustain, bend, gain,
pan and stop/restart events in an `OfflineAudioContext`, comparing 5 ms and
70 ms packet grouping against a 90 ms render-clock model. The expected maximum
sample difference is below `1e-6`; nonzero energy prevents a silent false pass.
It models already mapped speed changes, not a native guest execution. Device
latency and real foreground interruption still require a live browser/device.

On 2026-10-09 all 359 Node tests passed. Backend and platform packages passed
both profiles and the race detector, as did 133 webhost tests with no
transitive socket binding. `go vet ./...` and `CGO_ENABLED=0 make server
server-release` passed, and binary build metadata confirmed debug/release and
cgo disabled. In the full test/debug/race gates only the socket-binding tests
failed under the sandbox (server, appserver, launcher, webhost, wsproto), and
Chromium could not launch, so the rendered comparison was only syntax-checked.
Both ran later the same day: [gates](#hps-exclusive-framing),
[native rendering](#native-audio-rendering-acceptance). Logs are in
`build/sound-timestamps/`, including the transitive socket-test exclusion
expression used for the port-free webhost checks. No tracked test was skipped or
weakened for this environment. Browser and device acceptance remains open in
the audio audit and the local work plan.

Eight real scenes (two KTF, one LGT Clet, two LGT Java and three SKT) also ran
for twelve seconds with three confirm presses, at 1.5x, then 0.5x after three
seconds and 2x after seven seconds. All emitted MIDI or PCM, restored an
in-memory checkpoint and ran the next tick without errors or stderr. Anonymous
results are `runtime.jsonl` and `runtime-lgt.jsonl` in that log directory; the
probe also records output event timestamps.

One SKT scene first showed a backward timestamp. Six diagnostic repeats placed
it only after restoration: a pending note-off was due 5.839489 ms before the
saved epoch, after the reconstruction's zero timestamp. It is an overdue saved
event, not a backward running clock. The backend keeps that signed deadline;
the page rejects the stale post-reconstruction batch and requests current
output, and a page regression verifies atomic refusal and successful subsequent
reconstruction. The trace is in `runtime-skt-timing-audit.jsonl`; ordinary
playback in these probes has no backward event timestamps. This is
protocol/state evidence, not audible or device-render validation.

### PCM buffer reuse and mobile velocity

`internal/audio/smaf/smaf_test.go` adds two complete authored SMAF fixture
families. A stream note must update omitted-velocity memory even when its wave
is missing or unsupported; explicit zero, initial 64 and another channel's
value remain distinct. Mobile CC121 resets only that channel's memory to 64.
Both zero and nonzero controller operands are covered, followed by another
explicit velocity. Bank/program mapping, emitted gain/pan events, wave mapping,
sample bytes and event times remain unchanged. The new cases fail before the
repair and pass afterward in normal, debug and race modes.

The anonymous corpus comparison covers 11,175 carrier-local unique records.
Exactly 57 records (21 KTF, 34 LGT and two SKT; 50 distinct sound hashes) change
667 note-on velocities. A separate sequence-memory replay explains every
change as an omitted velocity following an explicit stream note. Hashes masking
only note-on velocity are identical for all 11,175 records, including every
PCM/SysEx byte. Applying only the stream-note fix reproduces the combined result;
applying only the CC121 fix changes no scanned record. The independent oracle
checks 8,385 mobile records with no mismatches; 2,721 handset and 69 layered
records are excluded from that oracle, but remain in the complete hash comparison.
All scans retain the known 1,014 KTF archive-member read exclusions and exit 2;
this does not claim those members decoded. Existing checkpoints retain their
already decoded scores. No archive assets are copied or save data changed.

`web/audio-buffer.test.mjs` exercises the binary decoder and page
dispatcher. Nine regressions cover 512 repeated immutable samples, independent
owners/sources/gains/times, mono/stereo/rate variants, context replacement,
definition forget/replacement, unchanged mutable/JSON callers, 256-entry and
16 MiB least-recently-used eviction, oversized uncached playback and global
reset. The existing session tests also verify the optional cacheability argument
without changing the wire format. All 368 Node tests pass.

The port-free allocation probe uses one authored 2,000-frame mono definition at
8 kHz for 512 timed plays. Before reuse it requests 512 AudioBuffers and copies
4,096,000 float payload bytes; afterward it requests one and copies 8,000 bytes.
All 512 source creations/starts remain, sample comparisons report no mismatches,
and simulated completion releases every source. These are instrumented API calls
and sample writes, not measurements of native memory or CPU. The native
`web/acceptance/audio-presentation.mjs` comparison checks cached coarse packets
against uncached fine packets, including exact buffer-request counts; it was
only syntax-checked under the browser-launch restriction and passed later on
2026-10-09 ([native rendering](#native-audio-rendering-acceptance)).

Normal/debug/race SMAF, backend and platform packages passed, as did vet, 133
port-free webhost tests in all three modes, and both cgo-free server builds.
Full `make test`, `make test-debug` and `go test -race ./internal/...` failed
only on socket-binding denials, with no race report. The builds emitted the
nonfatal denied module stat-cache warning but exited successfully with the
expected debug tag, release trimming and `CGO_ENABLED=0`. No tracked test was
disabled. Evidence, pinned diagnostic overlays, allocation before/after records
and the independent velocity oracle are under `build/sound-pcm-followup/`.
Device listening remains open; native rendering and live socket acceptance ran
later ([native rendering](#native-audio-rendering-acceptance),
[live sessions](#live-audio-session-acceptance)).

### PCM track control propagation

The 2026-10-09 extension carries ATR volume/expression/pan through decoding,
runtime output, checkpoints, negotiated transport and the page. Six complete
authored SMAF fixture tests cover all four local channels, duplicate track tags,
same-time control ordering, mid-wave deadlines, canonical/compatibility/short
opcodes, ignored invalid values, unchanged samples and exact event/group bounds.
The pre-change run fails for missing controls/routing and uncharged control
events; normal/debug/race SMAF runs pass after the repair.

Backend tests cover live controls without restarted samples, owner isolation,
neutral unset volume, capable/incapable reconnects, stereo onset fallback with
one application of clip gain, pause, natural/repeated tails, explicit restart,
control-only admission, stereo catch-up accounting and atomic invalid-state
refusal. v7 state round-trips and sends current controls before a trimmed raw
wave. A genuine authored v6 JSON record is read, adopted and recaptured as v7
without inventing channels. Six codec tests independently cover field ordering,
mixed-version wrappers, null/empty lists, malformed hybrids, duplicate/unknown
or unrelated missing fields, allocation limits and unchanged destinations after
refusal. Version-6 records omit every new PCM field; version-7 records require them.

Host tests exercise real collector/backend paths, golden JSON and WFA2 bytes,
both legacy formats, ownership and PCM negotiation, dropped output, full
checkpoint reconstruction and parked reconnection in both capability directions.
A maximum reconstruction includes 256 owners and all 2,048 PCM groups with 6,144
PCM controls and fits the existing 65,536-operation bound; normal collection
still refuses above 4,096 operations. Page tests cover exact speaker coefficients,
timed mute/unmute without another source or buffer, initial controls before
activation, independent MIDI/PCM/owners, shared-buffer routing, malformed and
over-budget batch atomicity, reset reconstruction, stop/restart generations,
natural source cleanup and failed allocation. All 380 Node tests pass. An
independent review found no backend or page defects in this extension.

The anonymous corpus comparison covers all 11,175 carrier-local unique sounds.
Exactly 5,010 records (4,473 distinct hashes) gain PCM controls or routing:
3,112 KTF, 1,089 LGT and 809 SKT. A separate translator over parsed ATR sequences
matches all 4,732 controls and 8,752 routed waves, including their group, value,
type and deadline. Removing only the new controls and routing yields identical
ordered hashes for every pre-existing event field and PCM/SysEx byte. All decoded
records pass shared runtime admission; the observed maximum is one PCM group
per sound. No parse/panic/admission error or new exclusion occurs. The known
1,014 KTF archive-member read exclusions remain, and the scan exits 2 to report
them. These checks establish propagation and preservation, not handset loudness.

Eight real archive runs use an in-memory save store, 12-second windows, injected
keys and speed changes 1.5 → 0.5 → 2. All start, capture, restore and advance after
restoration without error. Eleven PCM controls and eleven routed waves reach the
capable shared sink across KTF, LGT and SKT; all ordinary and post-restore event
times are monotonic in this run. The prior overdue-restore case remains documented
above and covered by its regression; a clean observation does not remove it.
Archive hashes, counters and stage results remain in ignored evidence. No game
assets are copied, and ordinary save files are not written by these probes.

The required `make test`, `make test-debug` and `go test -race ./internal/...`
runs failed only in socket-binding tests under the sandbox, with no race report.
SMAF, backend and all platform packages passed in these runs, and all 139
port-free webhost tests passed separately in normal/debug/race modes.
`go vet ./...`, formatting/diff checks and both `CGO_ENABLED=0` server builds
passed; build metadata confirmed the debug tag and release trimming, with the
nonfatal denied module stat-cache warning. No tracked test was disabled or
weakened.

`web/acceptance/audio-pcm.mjs` holds four port-free native-render comparisons:
gain/pan and mid-wave mute, overlapping groups/owners, future stop/restart and
trimmed restoration against a full-buffer offset. Independent native graphs
check samples within 1e-6, source starts/counts, shared-buffer reuse, silence
windows and graph retirement. Run it with `PLAYWRIGHT_MODULE` set and
`node web/acceptance/audio-pcm.mjs chromium` (or `webkit`). It was only
syntax-checked here and passed in both engines later on 2026-10-09
([native rendering](#native-audio-rendering-acceptance)).

Evidence and the pinned anonymous scanner are under `build/sound-pcm-controls/`,
including `corpus-comparison.json`, `runtime-summary.json` and gate logs. Node
graph checks and runtime event counters do not substitute for native WebAudio
rendering, live socket acceptance or phone listening; the first two ran later
([native rendering](#native-audio-rendering-acceptance),
[live sessions](#live-audio-session-acceptance)) and listening remains open.

### Receiver source pressure

The 2026-10-09 receiver repair adds whole-batch admission for 512 retained
sources and 128 MiB of PCM float payload per live reference. Twenty page
regressions cover exact/excess limits, immutable binary and JSON input,
same-key retriggers, melodic release/percussion tails, future owner stops,
stale end callbacks, direct calls, zero-velocity/expired resumes, allocation
and start failures, and preservation of controls/output after refusal.
The largest reconstruction fits both limits at once: 256 references to a
512 KiB float payload plus 24 resumed notes. Its canonical padded JSON shape
also passes preflight without decoding or allocating a sample buffer; one
extra frame is refused. Huge declared lengths use a failing allocation stub,
so boundary tests do not allocate a 128 MiB sample.

Review caught a legacy compatibility regression in the first conservative
stop policy: refusing a combined immediate stop/restart at capacity left the
old sound playing. Both source and byte boundaries reproduce it before the
fix. Untimed preflight now credits that owner's stopped sources, including
sources created earlier in the batch, without freeing peers or double-crediting
repeated stops. Timed stops stay charged. Invalid explicit owner identities
refuse the complete batch before controllers, stops or resets change output.

Three integration tests drive real `GameSession`, binary/JSON decoding and
`PageAudio`: pressure requests one epoch-bound recovery, immediately clears
old sources, ignores stale batches, accepts all 280 reconstructed sources and
reuses the remaining capacity. An untimed peer drops a refused batch and
accepts subsequent output without requesting an unsupported handshake. All
three fail against the frozen pre-limit page and pass after the repair.

The original authored 2,048-wave probe now refuses the batch with zero native
buffer/source requests; 512 smaller waves still fit. A 10-second wave at 100 Hz
reaches 419 retained references under the byte ceiling, then refuses further
starts until capacity is released. Simulated natural completion and reset
disconnect all sources. The measurements count mock API calls and graph
connections, not native CPU/RAM or audible output. Before/after results, the
frozen page, and an independent backend replay/retention probe remain under
`build/sound-source-pressure/`.

All 403 Node tests and `go vet ./...` passed. The full normal/debug/race Go
gates failed only in socket-binding tests under the sandbox, with no race
report, and the port-free webhost suites passed separately in all three modes.
Both `CGO_ENABLED=0` server profiles built; the denied module stat-cache write
is nonfatal. PWA version 51 carried the new receiver. Native rendering and the
socket tests ran later on 2026-10-09
([native rendering](#native-audio-rendering-acceptance)); phone listening
remains open.

### PCM admission and checkpoint charges

The shared backend now refuses a PCM onset before emission when retaining it
would exceed 256 waves or 32 MiB of original raw samples. The authored 512-wave
Host reproduction previously emitted every wave while retaining only 256;
all four JSON/WFA2 and PCM-capable/fallback cases fail against that frozen
backend. The repaired path emits, captures and reconstructs the same admitted
waves, including dropped-batch recovery, reconnect with changed capabilities,
and checkpoint restoration. No checkpoint budget field enters either wire format.

`internal/backend/audio_admission_test.go` covers exact count and byte limits,
refusal without disturbing peers, MIDI, PCM controls or completion, frozen pause
reservations, expiry/stop/close capacity reuse, and identical admission under
fine and coarse advancement with equal-time owner ordering. A 32 MiB fixture
captures half-consumed waves, then tries an onset that fits only if restoration
incorrectly charges the shortened tails. Both original and restored runtimes
refuse it, release the original charges on expiry, and refill the capacity.
Frame-aligned capture isolates this accounting contract. At this stage,
whole-frame reconstruction still shifted expiry by less than one sample frame;
the [fractional PCM repair](#fractional-pcm-reconstruction) below closes that gap.

`audio_admission_state_test.go` rejects absent, undersized, misaligned and
excessive charges before runtime construction. It verifies typed legacy
adoption without mutating caller data and debug-only, logarithmically throttled
diagnostics through sink changes and logger detachment. The checkpoint codec
required exact version-6, version-7 or version-8 shapes at this stage, including
when Version follows its children or versions coexist in separate nested
records. Null,
duplicate, mixed, missing and over-budget records leave the destination unchanged.
Version 8 preserves original charges; older records derive them from available
tails. An older binary requires its supported checkpoint or ordinary startup.

An anonymous corpus pass exercises public `LoadEvents`, `Play`, `Advance`,
`CaptureState`, live replay and restored replay for all 11,175 decoded sounds.
Independent ordered hashes match all 10,688 PCM calls and 80,954,352 raw emitted
bytes; independent suffix hashes and charges match all 2,912 retained tails.
This run's recaptures use version 8. Coverage, decoded events and exclusions
match the preceding PCM census: 1,014 known KTF member-read failures remain, and
the scan exits 2 solely to report them. No parse, panic, admission or replay
failure occurs.

Single-pass overlap peaks at five references. A separate exact periodic analysis
uses each score's final event time as the repetition period. For sample duration
`D` and period `P`, `D / P` complete copies are always retained, while `D % P`
contributes one circular interval. Sweeping these intervals counts natural ends
before equal-time starts and charges full original buffers. An independent
finite enumeration validates 220 authored fixtures. The infinite-repeat peaks
below describe one sound at 1x; count and byte witnesses can differ.

| Platform | Peak retained references | Peak raw admission bytes |
| --- | ---: | ---: |
| KTF | 64 | 520,192 |
| LGT | 64 | 520,448 |
| SKT | 64 | 520,192 |

No individual sound exceeds either limit; no zero-period score occurs. The
analytic repeats do not prove live repeated playback, simultaneous game owners,
changed speed, browser source cost or audible quality. Method, reproducible
commands, anonymous hashes and before/after evidence are retained locally under
`build/sound-pcm-admission/`.

Eight real archive scenes also start, capture, restore and advance successfully
with in-memory saves and the existing 12-second key/speed script. This pass
records 12 PCM controls, 12 routed starts and 23,268 samples. The wall-clock
probe is not a deterministic event-count oracle: one additional SKT onset
occurs compared with the preceding pass. One first post-restore note-off has
the already permitted overdue timestamp, about -6.54 ms behind the replay
frontier. The corpus comparison above provides deterministic PCM preservation.
This scene sink lacks guest-gain support and a logger, so it does not establish
gain rendering or the absence of PCM refusals.

All backend tests passed in normal/debug/race modes, and all 403 Node tests
passed. The required `make test`, `make test-debug` and
`go test -race ./internal/...` gates failed only at sandbox-denied socket
binding, with no race report. Port-free webhost suites passed separately: 137
tests in normal/race and 139 in debug, with three and one skips respectively.
`go vet ./...`, formatting/diff checks and both `CGO_ENABLED=0` server builds
passed; metadata confirmed the debug tag, release trimming and identical
embedded PWA 51, with the nonfatal module stat-cache warning. No tracked test was
disabled. Browser rendering, live sockets and phone listening were not verified
in this sandbox.

### Playout lateness diagnostics

`web/audio-lateness.test.mjs` exercises the public batch preparation and report
callback. The baseline fails because no timing aggregate exists. Ten authored
regressions cover exact histogram boundaries, accepted lateness within 5 ms,
every event after a batch's first window refusal, distinct late/future/range
refusals, invalid mapped times, late frontier-only re-anchoring and re-anchoring
of a batch with events up to 200 ms late (and refusal past it or past the
horizon). First/reset anchors stay separate from continuing anchors. Recovery and `stopAll` preserve
pending measurements; flushing and log clear discard them without changing
live sources or their anchor. Disabled/default diagnostics retain no aggregate,
and malformed, backward, resource-refused and unavailable-context inputs do
not become timing samples.

The two transport cases pass authored JSON and independently encoded WFA2
through `GameSession`, decoding, dispatch and `PageAudio`. A late packet makes
one existing recovery request, suppresses subsequent stale batches and retains
its diagnostic through `allOff` and reconstruction. All 427 Node tests passed,
and the production diff passed independent review. Evidence is retained under
`build/sound-lateness/`. These are controlled clock and callback measurements,
not native rendering, network transit, post-admission source allocation cost,
physical-device distributions or listening acceptance.

A later change stops refusing a late batch that holds only its frontier. "A
late frontier without events moves the anchor and keeps playing" replaces the
silent clock-only refusal case: the anchor moves to place the frontier one lead
ahead, the batch is counted as `reanchored`, a note that follows is scheduled
from the moved anchor, and a late batch that carries an event is still refused.
"A reset anchor after a refusal is counted apart from continuing batches" keeps
the reset accounting the old case covered, now through a refused event batch.
Both fail against the previous page; all 428 Node tests passed. The live sessions
that motivated it are in [sustained load](#sustained-sound-load-in-real-titles).

### Fractional PCM reconstruction

The authored baseline at 4 Hz captures a one-second wave at 125 ms. At another
125 ms after restoration, its first remaining sample differs from uninterrupted
output; at another 875 ms, it still retains a sample that should have expired.
The repaired version-9 state keeps a bounded integer fraction of the first
remaining frame. `audio_wave_phase_test.go` compares future suffixes and expiry
against the uninterrupted runtime and uses an independent arbitrary-precision
oracle over original samples through repeated checkpoint round trips. Rates
include 1, 3, 44,100, values around one billion, 1.5 billion and maximum uint32,
with mono, stereo and 32-channel cases. Tests preserve the existing floor-to-
nanoseconds expiry, including sub-nanosecond sample periods.

Further backend cases verify exact-deadline admission at 256 retained waves,
frozen pause/resume, delayed detached activation, original byte charges,
owned/group routing, guest gain and onset-rendered stereo fallback. Legacy
version-6/7/8 state adopts phase zero; out-of-range phase or phase in an older
typed record is refused before construction. The strict codec separately checks
all four encoded shapes, Version-last ordering, nested independent versions,
missing/duplicate/null/negative/overflow fields, allocation bounds and unchanged
destinations after refusal.

Host tests reproduce the missing extension against the frozen encoder and
compare independently authored bytes for `0x16`, JSON phase, and unchanged old
wave operations. Backend/collector replay covers capability combinations,
trimmed capture/restore, dropped replay and parked reconnect in both directions.
The page requests `phase=1`; new client tests drive `GameSession`, both decoders,
dispatch and `PageAudio` to the source's start arguments. Invalid phase
or truncated operands cannot deliver partial audio. Recovery waits for observed
timing support after a malformed first binary packet and requests only one reset.

Seven page tests also check independent offsets on a shared immutable buffer,
sample-rate and channel handling, atomic refusal before controls/reset/allocation,
failed-start cleanup and retiring graph cleanup. Payload reservations remain
unchanged until source cleanup. Missing or zero phase keeps the original
`start(when)` call; a nonzero phase adds an explicit offset without moving `when`.
The native `web/acceptance/audio-pcm.mjs` harness includes a fifth scenario
comparing two fractional offsets with an independently authored native graph
using the same suffix; it was only syntax-checked under the sandbox and matched
exactly on 2026-10-09 ([native rendering](#native-audio-rendering-acceptance)).
These checks do not claim to preserve an earlier renderer's hidden resampling
history.

The complete 11,175-sound corpus also passes public backend playback, v9 capture
and live/restored phase-aware replay. Decoded event digests, ordered raw PCM
hashes, byte charges and coverage match the preceding run: 10,688 PCM calls,
80,954,352 emitted raw bytes and 2,912 retained endpoint tails. Of those tails,
32 have nonzero phase. An independent original-age oracle then performs 11,634
bounded future capture/restore steps across 2,905 sounds. It checks 8,751
surviving tails, including 5,889 nonzero phases, immediately before and at every
one of the 2,912 original tail deadlines. At most ten future points are needed
per sound. No waveform payload is written to the evidence directory.
The same 1,014 archive-read exclusions remain; exit 2 reports those exclusions,
not a phase failure. This checks individual sounds at 1x, not mixed game or
native browser playback. Anonymous results and commands are under
`build/sound-pcm-phase/`.

Eight real archive scenes also start, capture v9 state, restore and advance
successfully with the existing in-memory-save, 12-second key/speed probe. The
pass produces 12 routed PCM starts and 23,268 samples. Two already permitted
overdue restore deadlines appear: a KTF SysEx at about -7.24 ms and an SKT
note-off at about -9.50 ms. The probe deliberately retains its legacy sink
without phase, gain or logger support; it checks real platform adoption and
compatibility, not fractional rendering or admission diagnostics. Original
evidence remains unchanged and no ordinary saves are written.

All 417 Node tests passed. Backend and platform packages passed the required
normal, debug and race runs; the full Go gates failed only on sandbox socket
binding, with no race report. Port-free webhost suites passed separately, 143
tests in normal/race and 145 in debug, with three and one skips respectively.
`go vet ./...`, formatting/diff checks and both cgo-free server builds passed;
metadata confirmed the debug tag, release trimming and the then-current embedded
PWA 52, with the nonfatal module stat-cache warning. Live sockets and native
rendering ran later on 2026-10-09 (below); physical-phone listening remains
open.

### Native audio rendering acceptance

These harnesses render authored events offline in headless Chromium and WebKit
through Playwright and compare the page's output with an independent
reference. They settle native graph behavior, not a live game session, device
latency or listening. `audio-pcm.mjs` serves the shell through request
interception; `audio-presentation.mjs` serves an allow-list of `web/` from an
in-process loopback server, because Chromium does not pass an AudioWorklet's
module fetch to Playwright's routes; the other six take the origin of a
static server for `web/`, which as a loopback origin is a secure context.

**Since 2026-11-05 the page's notes come from the FM synthesizer itself.**
Until then six of the harnesses built their references from the per-note
oscillator envelopes the page used before 2026-11-01, and
`audio-presentation.mjs` dropped every note without failing, because its fake
clock had no channel splitter and the page reported the synthesizer
unavailable. Now each harness:

- renders the page: `PageAudio` keeps its fake clock, but its `createFM` builds
  the real `FMHost` on the `OfflineAudioContext`. On the AudioWorklet path
  `web/acceptance/audio-worklet-ack.js` is added to the worklet scope first,
  so the processor answers each command batch, and every suspended step
  waits for those answers before rendering resumes; an offline render
  otherwise outruns the message port and lands a batch a few quanta late.
  `WFEATURE_AUDIO_NO_WORKLET=1` hides the worklet, so the ScriptProcessor
  fallback renders instead;
- builds the reference without the page's graph code
  (`web/acceptance/audio-offline.js`): `FMSynth` from `fm-synth.js` is driven
  with the commands the scenario should produce and rendered one 128-frame
  quantum at a time, as the worklet renders, or in the render calls recorded
  from the fallback; a second offline context then applies the routing the
  scenario checks — channel level (volume/127)·(expression/127), pan
  (pan − 64)/64, 5 ms moves, clip gain, the sliders, and stops at their
  instant;
- fails if a timed command reaches the synthesizer after its time, if a step
  was not scheduled exactly one lead after the render clock (< 1e-9), or if
  notes are missing.

On 2026-11-05 every harness passed in both engines on both paths:

| Harness | What it renders | Chromium | WebKit |
| --- | --- | --- | --- |
| `audio-presentation.mjs` | one score in 5 ms and 70 ms packets, cached PCM, 90 ms render clock, 14 notes at their presentation time plus the lead | error 0 | error 0 |
| `audio-pcm.mjs` | gain/pan laws, overlap, future stop/restart, trimmed and fractional restored PCM | ≤ 1.5e-8 | ≤ 1.5e-8 |
| `audio-controls.mjs` | seven live CC7/CC11/CC10 scenarios | ≤ 1.2e-7 | ≤ 1.2e-7 |
| `audio-midi-state.mjs` | nine sustain, RPN and reset scenarios | ≤ 6.0e-8 | 0 |
| `audio-resume.mjs` | MIDI, PCM and percussion pause/resume with a peer | 0 | 0 |
| `audio-gain.mjs` | MIDI and PCM live mute, quarter gain, unmute | 0 | 0 |
| `audio-ownership.mjs` | one clip cancelled, peer matches its reference | 0 | 0 |
| `audio-timing.mjs` | twelve short notes on a 90 ms clock | 0 | 0 |

Sample tolerances are 1e-6, gain ratios 1e-5, silent windows 1e-8. The
nonzero maxima are 2^-24 and 2^-23, float32 rounding in the native mixes, and
vary from run to run; the synthesizer's lanes match bit for bit. Each
harness was also run against mutated copies of `web/` (expression ignored,
sustain ignored, a resume at age 0, one clip stop stopping every owner, clip
gain at half, events on the coarse render clock, a 20 ms lead, notes dropped,
the synthesizer failing to start) and failed on the mutants of its own
contract.

What the synthesizer changed in the contracts:

- **Percussion is tonal in the exact checks.** The synthesizer's noise voices
  draw `Math.random`, which no independent render repeats, so the drum keys
  moved to tonal stand-ins (40 → 36, 42 → 35, 44 → 56). Snare, clap, hats,
  cymbals and programs 120–127 are outside every exact comparison.
- **Releases are the voices' own.** The stand-ins release over about 0.36 s
  (program 72) and 0.72 s (program 40) rather than 60 ms, so the sustain,
  reset and resume scenarios run longer and each silent window starts after
  the last tail. A drum rings for its whole envelope: All Notes Off is checked
  on the melody and on a window where the released drums must be silent, and a
  resumed drum must end 20–50 ms after its reference lane.
- **A short note's rest is no longer silence**: on time it is −20.6 dB below
  the note, a lost key-off 0 dB and one a 90 ms block late −2.3 dB, so
  `audio-timing.mjs` checks the rest below an eighth of the body, the exact
  reference, the arrival spacing and the on/off counts.
- **`audio-gain.mjs` and `audio-ownership.mjs` compared the page with itself**
  (a clip rendered alone); both now have independent references.

**One failure did not recur.** On 2026-11-05 `audio-gain.mjs` failed once in
WebKit on the ScriptProcessor path (its PCM comparison, an error of 0.166)
and then passed 67 runs in a row of the same case, under load and idle, 100
renders of it in one page, and three further rounds of all eight harnesses in
both engines on both paths, 90 runs, on the final tree. No single clip can be off by more than about 0.094,
so the size fits a stretch of output shifted in time rather than a wrong level.
**Its cause is not known.** Two of the case's three suspensions fall on the
quanta where the offline ScriptProcessor fires, so the engine was tested
without the page: 36,470 renders of the same context, processor, suspensions
and scheduled ramps in WebKit (idle, under CPU load, with a busy page thread,
in fresh processes and in reused ones) and 6,000 in Chromium found no late
suspension, no source off its frame and no dropped or repeated quantum; a
suspension on a callback quantum resolves before that quantum renders.
`playWave` schedules its source synchronously, so no step can reach the
context after it resumes. Every suspension in five of the harnesses is now
checked against the frame its time rounds up to, failing with a message that
names the engine ("the engine resolved suspend(0.55) at frame 26624 …"), and a
failed sample comparison in seven of them now says, in its assertion message, the first, worst and last bad frames, the shift
of the reference that best lines the bad stretch up with the page (within 32
quanta), and every step's frame, render calls and scheduled time; a reference
shifted by three quanta reads as "384 frames (3 quanta, 8.00 ms) later". Passing
runs print as before.

Two things the offline renders show about the fallback, neither changed: in
both engines an offline ScriptProcessor callback reports a `playbackTime` one
quantum before the frame its buffer starts at, so offline its notes sound 128
frames after the worklet's; and `bufferClock` adds buffer lengths in floating
point, so a stand-in voice's vibrato table can pick a neighbouring entry,
up to 1.6e-4 from a quantum render, which is inaudible.

### Live audio session acceptance

`web/acceptance/audio-live.mjs` runs a debug server binary, the embedded page
and a running `AudioContext` in Chromium or WebKit. No authored fixture plays
sound unless a test calls it, so the harness takes a local archive through
`WFEATURE_AUDIO_ARCHIVE`, copies it into a scratch library, presses OK three
times like the real-scene probe, and removes the copy and its save tree
afterwards. It checks that the socket negotiates
`protocol=2&sound=resume&timing=1&pcm=1&phase=1&voice=1&wavevelocity=1&compactvoice=1`, that binary sound
batches reach a running context, that the FM synthesizer's worklet module
loads, and that every source and every synthesizer note the page schedules
starts ahead of the render clock; notes are counted from the commands posted to
the worklet, with how many play the score's own voices, and waves are counted
with how many carry their stream note's velocity. With
`WFEATURE_AUDIO_NO_WORKLET=1` it hides the AudioWorklet as a plain-HTTP page
on the network has none, and checks instead that the page's ScriptProcessor
renders, reporting how many of its buffers were handed over after their
playback began and how many timed commands arrived for a time it had already
rendered, with the latest. `WFEATURE_AUDIO_BUSY=30/150` keeps the page's thread busy 30 ms in
every 150, `WFEATURE_AUDIO_THROTTLE=6` slows Chromium's page thread to a sixth,
and `WFEATURE_AUDIO_STALL=12000/180` stops it once, 12 s after load for 180 ms,
and reports the median note lead before, after and in each second from the
stall. It folds the debug page's
`audio playout timing`
reports into totals. A wrapper around the page's own window check records the
first batches and every refusal with page time, render time and the batch's
presentation times. It also reports the most sources alive at once and the
peak of the mix the page sends to the speakers. `WFEATURE_AUDIO_SECONDS`
lengthens the run and `WFEATURE_AUDIO_KEYS=mash` keeps pressing keys after the
three confirms; timing reports are copied as they are logged, because a long
run pushes the first ones out of the debug log view.

```sh
WFEATURE_AUDIO_ARCHIVE=/path/to/archive PLAYWRIGHT_MODULE=/path/to/playwright/index.mjs \
  node web/acceptance/audio-live.mjs build/debug/wfeature-server chromium
```

On 2026-10-09 four local archives pass in both engines, each for about
twelve seconds:

| Archive prefix | Sound batches | Scheduled sources | Lead (s) | Window refusals |
| --- | ---: | ---: | --- | --- |
| SKT `8bf2f80c0723fd97` | 682–688 | 463 | 0.078–0.105 | none |
| SKT `14a62a8521a0d434` | 689–690 | 172–176 | 0.044–0.109 | WebKit: one late |
| KTF `aa3fcba4598b` | 666–678 | 113–116 | 0.078–0.116 | none |
| LGT `87b04639cdfef6cc` | 329 | 10 | 0.030–0.092 | one future, one late |

On 2026-11-01, after the FM synthesizer replaced the oscillators, a handset
KTF archive (`8ac1d682de08`) and a mobile-format LGT archive (`af7d82e5e239`)
pass for 16–20 seconds:

| Archive prefix | Engine | Sound batches | Notes (own voices / definitions) | Note lead (s) | Mix peak |
| --- | --- | ---: | --- | --- | ---: |
| KTF `8ac1d682de08` | Chromium, worklet | 187 | 94 (94 / 23) | 0.053–0.105 | 0.075 |
| KTF `8ac1d682de08` | WebKit, worklet | 183 | 94 (94 / 23) | 0.083–0.107 | 0.067 |
| KTF `8ac1d682de08` | Chromium, ScriptProcessor | 185 | — | — | 0.069 |
| LGT `af7d82e5e239` | Chromium, worklet | 167 | 10 (10 / 3) | 0.081–0.112 | 0.062 |

No batch was refused late in any run and no meter read exceeded full scale.

No source started late and no event was more than 100 ms late. The LGT
archive's first ticks take about 300 ms: the batch sent before the first stall
and the one after it arrive together, so the second looks 309 ms ahead, and the
batch after the reconstruction waits out a 363 ms stall and arrives late. Each
refusal requests current output once, and the rest of the run stays 30–100 ms
ahead without another. In WebKit the second SKT archive delivered one batch,
around a key press, about 55 ms later than its neighbours; its first event, 65
ms older than the batch's frontier, missed the 5 ms tolerance by 10 ms and the
page reconstructed once. These are the designed recoveries from a stalled
server, not lost timestamps. Whether an event a few milliseconds late should
play at once instead of reconstructing is a tuning question for device
lateness data. Per-run results without archive names are in
`build/sound-live-audio/`.

### Sound fidelity rules of 2026-11-01

Seven rules changed together: channel 9 stream notes name wave n+1, ADPCM
rounds each bit of its difference, handset channels sound one note at a time
(the decoder, `internal/audio/smaf`); velocity follows a square root, the
attack rises in a straight line, 32 notes sound at once (the page, with the
server's output budget); and stream waves keep their velocity (decoder, audio
state version 11, `wavevelocity=1`). The rules and their corpus counts are in
[sound](audio.md#stream-notes-on-channel-9).

Each rule has a unit test written to fail on the previous code, and did:
`TestChannelNineNoteNPlaysWaveNPlusOne`, `TestADPCMDifferenceSumsEachBitsTruncatedShare`,
`TestHandsetChannelSoundsOneNoteAtATime`, the velocity and attack tests in
`web/fm-synth.test.mjs`, and `web/audio-wave-velocity.test.mjs`. The opt-in
`TestLocalADPCMMatchesAnExternalVectorPair` (`WFEATURE_ADPCM_VECTOR`) passed against
a published MA ADPCM pair kept outside the repository. Checkpoint tests cover
v11 and every older shape, and `TestAudioWaveVelocitySurvivesCaptureAndReconstruction`
a sounding wave's velocity through capture, the record codec and replay.

Every SMAF file in the local library (11,175 carrier-local sounds) was decoded
by the previous and the new decoder and the outputs compared by hash. Note
events changed in exactly the 166 handset sounds with overlapping notes, the
89 with channel 9 notes 1 to 6 on waves and the nine with zero-gate notes;
samples changed in every sound with a wave; the wave count changed in exactly
the 255 sounds with channel 9 stream notes; no sound's length changed and no
other file moved. Silent sounds went from 36 to 15, and no file is newly
refused by a decode limit. The tools and outputs are in the ignored
`build/sound-quality/` (`_soundscan`, `_adpcmstat` and `_smafdump` under
`build/`).

Quick saves taken by the previous build and loaded by the new one restore and
save again on two archives per platform, chosen for channel 9 waves or
overlapping handset notes. The 500-tick final-frame digests of 428 KTF and LGT
archives are identical between the builds (424 equal, four start in neither).
Offline renders of four songs through the page's synthesizer, before and
after, are the listening material; handset listening is outstanding.

The live harness passed on a mobile-format LGT archive (`87b04639cdfe`) in Chromium
and WebKit worklets and in Chromium's ScriptProcessor, and on a second LGT
archive in Chromium; 15 of the first archive's 16 waves in 20 seconds arrived
with their velocity (the other is a PCM track's), at a mix peak of 0.199. A KTF
archive whose channel 9 waves now play (30 in 20 seconds, all with their
velocity) fails the harness's silent-mix check on both builds: its mix reads
zero with or without the change.

### FM operator comparisons

Run `node --test web/fm-synth.test.mjs`. The tests use authored voices and
compare the [FM model](audio.md#fm-multiplier-codes-and-waveforms) with
frequency counts, phase samples and analytic gains. At 110 Hz the former
renderer sounded multiplier codes 11, 13 and 14 at 1,210, 1,430 and
1,540 Hz. The targets are 1,100, 1,320 and 1,650 Hz. A separate local
check on 2026-12-22 decoded all 16 codes from the handset, packed mobile
and direct mobile layouts and rendered them at 44.1 and 48 kHz. All 18
affected renders matched the corresponding duplicate code. The other 78
were sample-identical to the previous renderer.

The waveform test isolates a carrier at 375 Hz and probes its second
cycle at 48 kHz. This skips the initial gain ramp. The envelope tests
compare uninterrupted playback with a note started at the corresponding
age. When both decay rate and sustain level were zero, a resumed note
could skip sustain decay and sound again after it should have ended.

In a scan of 13,792 distinct local SMAF files, 534,271 of 2,202,072
nonzero note-ons selected an operator with a wave above 7 and 78,090
selected a corrected multiplier. None selected a user slot. Each count
includes modulators and counts a note once. The groups can overlap and
selection alone does not establish audibility. The scan missed 90
unreadable entries in two archives.

On an Apple M1, a local comparison rendered four 12-second excerpts and
one six-second authored phrase in 128-frame blocks at 48 kHz. It replayed
the same FM commands in alternating order, with three warm-ups and eight
timed renders per version. The sums of the five median render times fell
from 1,345 to 1,203 ms in Chromium and from 1,201 to 1,145 ms in WebKit.
Computing shapes per sample instead raised elapsed time by 26% and 15%
in a separate trial. The selected renderer prepares tables on first use
and scales modulation as the carrier reads it. A comparison across eight
algorithms, 32 wave selections and two rates gave identical samples before
and after combining the modulation passes.

These timings exclude device playback, transport and PCM. In separate
16-second offline mixes of the four songs, waveform sample storage was
16–48 KiB per freshly loaded module, previously 32 KiB. The largest
absolute sample was 0.814 at the default sliders. A PCM-only control
was unchanged. Phone power and handset listening remain unverified.

The [live check](#live-audio-session-acceptance) passed on one KTF, LGT
and SKT archive in each engine, plus the KTF archive in both ScriptProcessor
fallbacks. The SKT run selected waves 8, 16 and 20 and 29 operator instances
with corrected multipliers. No meter exceeded full scale. In one LGT WebKit
run two timed commands arrived up to 4.13 ms behind the render clock, within
the harness's 5 ms note tolerance. Neither a control run nor the repeat
showed that delay. Two archives per platform reached the same acceptance
stage as before and restored a previous quick save in a fresh process.

### Sampled instruments and substitute voices

Run `go test ./internal/audio/smaf ./internal/backend ./internal/webhost`
and `node --test web/fm-synth.test.mjs web/fm-host.test.mjs web/audio-voice.test.mjs web/audio-ownership-stream.test.mjs`.
The authored scores cover both packing forms, a block in another
track, replacement, missing and ambiguous IDs, and the compressed
byte limits. Restoration must define the sample before the resumed
note. Check both compact notes and remapped pitches.

The renderer tests check a known ADPCM sequence, reuse of the decoded
frames, note ages, loop interpolation, bend, key-off and cancellation.
At 44.1 and 48 kHz, measure both a wanted tone and a folded tone for
pitched samples and FM. Compare a single render with a split inside
a control period. Verify that a bend can enable filtering without
moving a timed cut. For loop envelopes, compare a fading XOF loop
against a held note and check that a stationary one ends. Exercise
SUS with the damper down during note-off and checkpoint restore.
For the substitutes they check hat damping on one lane, kick attack and
decay, note velocity and program differences. Keep the MIDI controller
acceptance check in both hosts. Its unreleased kick must still have
energy when the released kick has gone silent.

For [live playback](#live-audio-session-acceptance), check the game's
own volume and music settings in an isolated save. Some archives start
with zero gain. Compare a repeated run after changing the setting.
Count note-ons by their definition version and measure the mixed
output. Receiving a definition alone does not establish playback.
See the [local comparison](history/audio.md#playback-and-cost-after-implementation)
for the coverage and transfer measurements.

### Settings file

`web/game-settings.test.mjs` round-trips both [scope choices](running.md#moving-the-pages-settings)
with a muted channel and escaped paths long enough for the former
1,024-character key limit to drop the choice alone.
`web/keypad-editor.test.mjs` switches between
shared settings and two games with a protected grid and checks each
temporary edit before and after a usable record replaces the original.

`web/settings-file.test.mjs` checks which keys an export holds and which it
leaves, that an import writes over this browser's settings and keeps the rest,
that only setting keys with bounded string values are read from a file of the
right kind and version, that the buttons ask before an import and open the page
again after it, that a `.wfs` is sent to the save import, and that a browser
that cannot store the settings is told so without a reload. On 2026-11-01
Chromium and WebKit exported on `http://127.0.0.1` and imported on
`http://localhost`, two origins of one server: after the reload the keypad type
and the music volume showed in the panel, and the browser's own resume token was
unchanged. The Android picker change was compiled against the SDK, not run.
The same day the four buttons folded under the 백업 divider: in Chromium and
WebKit at 390×844, 240×320 and 1280×860 it opened below itself and closed
again, a short screen scrolled to what it opened, and its settings export still
downloaded; `keypad-grid.mjs` scrolls the short screen to the divider instead
of the save import, and `pwa.mjs` opens the fold only on a shell that has it and
only when it is closed, since its first export runs on the baseline.

### HTTPS from the network

`cmd/server/certificate_test.go` checks where `auto` puts the HTTPS listener
and where it puts none, where a bare port or a `host:port` puts it and which
values are refused, `WFEATURE_HTTPS_ADDR` over `WFEATURE_HTTPS_PORT`, the
`https` line of `status`, that the self-signed certificate is made once, served
again, made again for a new address while keeping the old ones, renewed a month
before its end and replaced when unreadable, with a lifetime under 825 days
and its key readable by its owner only, and that the page and the session
socket answer over TLS and stop with the server.

On 2026-11-01 the debug server ran with its defaults on the development
machine, and Chromium and WebKit opened a KTF archive by the machine's network
address with certificate errors ignored, standing in for a person who accepted
the warning. Over `https://…:<port + 100>` the page was a secure context, the
synthesizer's AudioWorklet module loaded, the session socket was `wss:` and the
sound batches arrived; over the plain port none of that, and the synthesizer ran
in the ScriptProcessor. Chrome refused the service worker on the HTTPS page
("An SSL certificate error occurred when fetching the script"). Accepting the
warning by hand on a phone, Android Chrome and iPhone Safari, is not covered.

### ScriptProcessor buffer clock

In both engines a ScriptProcessor callback's `playbackTime` is exactly one
buffer after the render clock read inside the callback, 42.7 ms for 2048
frames at 48 kHz: the engines compute it when they post the callback, so it is
not when the buffer plays. `web/fm-host.test.mjs` renders through reports late
by different waits and past a buffer silenced without a callback, and gets the
buffers rendered at their real times; both tests failed on the previous code,
which rendered at the report.

### Anchor steering

`web/audio-catch-up.test.mjs` drives the page's own scheduling through batches
that arrive on time, late once, late again and again, late again soon, with
jitter, in silence, behind a slow or a fast render clock, and with two batches
at one instant. Before the change a 200 ms late batch left every later note 0.3
s ahead for good, the typical jittered batch stayed 0.28 s ahead, and a render
clock 0.5% slow was refused after 50 seconds. Now the lead stays where the late
batch put it for two seconds and is back within 20 ms of 0.1 s about two
seconds later, at once in silence; spikes every three seconds keep the lead
that absorbs them without another late batch; a second late batch within 30
seconds holds four seconds and a third eight; and no note moves before one
already scheduled or changes its spacing by more than 10%.

`WFEATURE_AUDIO_STALL=12000/180` stops the page's thread once for 180 ms. On the
LGT archive over 40 seconds with the worklet, the median note lead in each
second from the stall:

| Engine | Before | 1 s | 2 s | 3 s | 4 s | 5 s | 6 s |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Chromium | 0.103 | 0.231 | 0.215 | 0.123 | 0.085 | 0.117 | 0.086 |
| WebKit | 0.088 | 0.232 | 0.235 | 0.141 | 0.091 | 0.129 | 0.109 |

Each run re-anchored once and was never rebuilt. A note's lead varies by its
place in its batch, so the seconds after the return spread over 0.08–0.13 s as
before the stall. A stall of 250 ms is late past `MAX_REANCHOR_LATE` and asks
for a rebuild instead, which starts a new anchor. An earlier build that held
ten seconds and moved at 5% took about fourteen.

### Native cost of the largest sound loads

`web/acceptance/audio-load.mjs` renders the page's own `PageAudio` offline, four
seconds at 48 kHz, under loads up to the two admission ceilings, and samples the
browser's resident memory from outside while it runs. The time a render takes
against the audio it produces is the audio thread's share of one core:

```sh
PLAYWRIGHT_MODULE=/path/to/playwright/index.mjs node web/acceptance/audio-load.mjs chromium
```

Every wave is a distinct 8 kHz buffer, so nothing is shared through the buffer
cache. On 2026-10-09, on the development machine (Apple silicon, Chromium 153
and WebKit 26.6 through Playwright 1.63):

| Load | Native sources | Chromium (× real time) | WebKit (× real time) |
| --- | ---: | ---: | ---: |
| 24 notes | 24 | 40 | 98 |
| 24 notes + 4 waves | 28 | 24 | 80 |
| 24 notes + 16 waves | 40 | 8.8 | 71 |
| 24 notes + 32 waves | 56 | 4.5 | 59 |
| 24 notes + 64 waves | 88 | 2.3 | 42 |
| 24 notes + 128 waves | 152 | 1.4 | 25 |
| backend ceiling: 24 notes + 256 waves, 32 MiB of 16-bit charges | 280 | 0.8 | 15 |
| receiver ceiling: 512 sources, just under 128 MiB of floats | 512 | 0.5 | 8.3 |

Every load was admitted and rendered. A wave costs Chromium far more than a
note, and somewhere between 128 and 256 simultaneous waves its audio thread
stops keeping up on this machine; WebKit keeps up at both ceilings. Chromium's
renderer grew from 357 MiB to 488 MiB under the backend ceiling and to 608 MiB
under the receiver's; WebKit runs its audio outside the processes the harness
can see. A phone is slower than this machine, so these are upper bounds on
what an Android WebView sustains. The ceilings bound memory and recovery, not
real-time cost: the [sustained load in real titles](#sustained-sound-load-in-real-titles)
is what says how far below them play stays. Logs: `build/sound-load/`.

### Sustained sound load in real titles

A temporary probe recorded, for each run, the most PCM references and raw bytes
the backend held at once, the most retained notes, every wave started and every
wave refused. Each local archive ran 3,000 ticks with a key pressed every
twelve ticks, cycling OK, 5, the four directions, 2 and 8 (KTF under
`runktf -play -speed 4`, LGT under `runlgt`, SKT under `runskt`):

| Group | Runs | Runs with PCM | Most waves at once | Most bytes at once | Waves started | Refused |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| KTF | 300 (260 distinct finished) | 138 | 7 | 156,768 | 4,272 | 0 |
| LGT | 130 (90 distinct finished) | 44 | 2 | 69,860 | 1,020 | 0 |
| SKT | 106 (90 distinct finished) | 44 | 7 | 106,640 | 2,166 | 0 |

Against the backend's 256 references and 32 MiB, the busiest title holds 2.7%
of the first and 0.5% of the second; the most notes held is the 24-note voice
limit. A run cut at the 180-second probe timeout prints nothing, which is what
the distinct counts leave out. A second pass over the 71 titles that use
the KTF C media block, with functions 14, 25 and 26 bound, found at most two
waves at once. Three titles run with both builds side by side started 3 and 3,
0 and 0, and 60 and 42 waves. The third shows the run-to-run variation `-play`
introduces into a count: eight runs of the earlier build started 27 to 90 waves
and six of this one 11 to 63, and every run's peak was a single wave.

The two titles with the most PCM on each platform then ran for 90 seconds in
the real page, against a debug server, with keys pressed the same way:

```sh
WFEATURE_AUDIO_SECONDS=90 WFEATURE_AUDIO_KEYS=mash WFEATURE_AUDIO_ARCHIVE=/path/to/archive \
  PLAYWRIGHT_MODULE=/path/to/playwright/index.mjs \
  node web/acceptance/audio-live.mjs build/debug/wfeature-server chromium
```

| Archive prefix | Most sources alive (Chromium / WebKit) | Mix peak at default sliders | Late refusals, frontier-only in brackets (Chromium / WebKit) |
| --- | --- | ---: | --- |
| KTF `ab601085` | 24 / 25 | 0.27 | 3 (2) / 0 |
| KTF `599c1325` | 25 / 25 | 0.11 | 0 / 0 |
| SKT `858d7a15` | 20 / 18 | 0.42 | 1 (1) / 0 |
| SKT `2f524600` | 7 / 7 | 0.18 | 3 (3) / 0 |
| LGT `ecb1bf8d` | 13 / 13 | 0.10 | 31 (25) / 18 (13) |
| LGT `c9b287e3` | 31 / 28 | 0.08 | 4 (0) / 2 (1) |

No source started late and no meter read crossed full scale. At most 31 sources
were alive against the 512 the page admits. The page's two sliders default to
half and its master gain is fixed, so full sliders double the mix: the loudest
peak, 0.42, would reach about 0.84, short of clipping, so this sample does not
call for a limiter. The meter sums everything the page connects to the speakers, read
four times a second over overlapping windows.

Every late refusal asked the server for its current output, and 80 of the 121
over both passes were batches holding only their frontier, which lose nothing
by arriving late. Most came from one LGT title whose server ticks stall for up
to a quarter second under the debug build. The page now moves its anchor for
such a batch instead of reconstructing ([the contract](audio.md#presentation-timestamps-and-recovery)).
Run again on that title for the same 90 seconds, it asked for 6 reconstructions
in Chromium and 7 in WebKit where it had asked for 31 and 18, and 14 batches in
each moved the anchor instead; the remaining requests all follow batches that
carried events.

The first KTF title stopped in both engines partway through its run: its guest
thread called `new Character(char)`, which the KTF class table then did not
declare although the JVM implements it. The CLI sweep found the same in one
title and `InputMethodHandler.notifyKeyInput(II)Z` missing in two. Neither is a
sound defect; both were fixed afterwards (see
[runtime boundary regressions](#runtime-boundary-regressions)). Results and the probe's patch are
under `build/sound-load/`.

### Whole-corpus acceptance against 0.5.2

On 2026-10-09 the acceptance tool behind `make acceptance` ran the seven local
corpora twice with `-since '' -cache=false`: once with the 0.5.2 tree and once
with this one. They hold 546 archives across KTF, LGT and SKT. The default
60-minute stage timeout stopped the largest KTF corpus's interactive rung after
126 of its 257 archives on both sides, so that rung compares those 126. The
other rungs and corpora compare every archive. One run recorded absolute corpus
paths and the other relative ones, so the repository prefix was stripped before
`-compare`.

Two archives got worse and none got better:

- **An older relocatable KTF module stopped at `startApp` in `Clip.setListener`.**
  0.5.2 ignored listeners. The new check read the listener's implements-list
  entry `0xb` as a class record, but it is a reference cell naming
  `org/kwis/msp/media/PlayListener`
  ([the older modules](history/ktf.md#the-older-modules-run-under-the-platform-and-all-three-of-them-play)).
  The check now treats a record it cannot read as undecided, as the guest's
  type check does, and still requires a concrete, executable `playUpdate`.
  `TestKTFWIPIListenerAcceptsAnUnlinkedImplementsEntry` covers the entry and a
  quick save over it. All three older modules pass all eight rungs again, and
  the regressed one receives four `playUpdate` calls in 600 ticks. Both this
  check and the guest's type check later learned to read such a cell by its
  name ([below](#older-module-implements-cells)).
- **An SKT title passed the interactive rung in the 0.5.2 batch but skipped it
  in this one**, because its screen was still changing. Run alone, both trees
  skip it three times out of three for the same reason, so the batch pass was
  load timing.

Every other archive reached the same rung, with the same outcome at every
stage.

<a id="pre-release-check-for-060"></a>

### Pre-release check for 0.6.0

On 2026-10-11 the same seven corpora ran again on `main` at `9946468`, from a
separate worktree with the same absolute paths and timeout as the 0.5.2 run
above, so `-compare` took the two records as they were. The KTF interactive
rung again stopped at 126 archives on its timeout. Against 0.5.2, the older
module that regressed above passes every rung, and one archive got worse: an
SKT title whose screen was still changing at the interactive rung. Run alone,
twice on each tree, 0.5.2 and `main` stop at that rung for the same reason, so
the batch pass was load timing again. No archive regressed. The repaired tree
described below then ran the same corpora under the same settings, and every
archive reached the rung it reached on `main`.

Three read-only reviews of the changes since 0.5.2 — audio and its protocol,
saves and quick saves, the platform runtimes — found five defects, each
reproduced by a test that failed before its repair:

- A looping clip or Player with a listener, left playing across a long park,
  came back owing more completions than the event queue holds; the first tick
  after resume ended a KTF game and put an SKT MIDlet in its error state. A
  backlog now collapses into one end
  ([audio](audio.md#midp-playback-lifecycle)).
  `TestKTFParkedLoopingClipSurvivesALongPark`,
  `TestMIDPLoopingPlayerSurvivesALongPark` and the LGT queue-bound case.
- A reconnect rebuilt sound before a tick had moved the audio timeline, so the
  page anchored at the pre-park clock, refused the next batch as early and
  asked for a second rebuild. A live probe through the real page reproduced
  the extra `audioResume` and its refusal on an SKT and a KTF title in Chromium
  (CPU slowed four times) and on the SKT title in WebKit; after the repair
  there was none. `TestAudioReplayUsesLiveGuestStateAfterDropsQuickLoadAndReconnect`
  now requires the rebuild to wait for the first tick.
- A batch with events more than 5 ms late always asked for a rebuild; one
  review measured fourteen in nine seconds on a slowed page, where 0.5.2 had
  none (that machine was also running other tests). Batches up to 200 ms late now move the anchor
  ([presentation timestamps](audio.md#presentation-timestamps-and-recovery));
  `web/audio-lateness.test.mjs` covers both sides of the bound and the horizon
  check. The probes above did not reach that lateness at the time they ran,
  so this one rests on the page tests.
- `/api/shutdown` behind a reverse proxy on the same machine accepted every
  visitor, because each arrives over the socket or loopback. A request with a
  forwarding header is now refused (`TestShutdownIsLocalOnlyAndAsksTheHost`).
- A KTF Host text commit passed an uncaught exception from the title's
  `keyNotify` to the page instead of ending that key
  (`TestHostTextSurvivesAnUncaughtExceptionInKeyNotify`).

The review also showed every SKT Java title playing at half the loudness of
0.5.2, because the handset's default device level of 50 had started to reach
the output as half gain. By the user's decision the default plays at full
output again and a lower level scales down from it
(`TestSKTDeviceLevelPlaysRelativeToTheHandsetDefault`). The two SKT corpora ran
again after that change, and every archive reached the rung it reached before.

The review of saves found no change to an ordinary save key, path or format
since 0.5.2. An upgrade rehearsal made saves and a quick save with the 0.5.2
CLI for two KTF Java titles, an older KTF module, two LGT Clets, an LGT Java
title and two SKT titles, then ran `main` over them: each read its saves as
before, the 0.5.2 slot was refused with the earlier-format message and stayed
byte-identical, and a new quick save wrote `.v3.wfq` beside it. About 200
checkpoints over 25 titles, many with sound playing, paused, at speeds from
0.1x to 16x, loaded again in the running session, a fresh session and a fresh
process.

The release route in [PWA acceptance](pwa-acceptance.md), from a 0.5.2 server
to the candidate, passed all ten checks in Chromium and WebKit. The five
`make dist` archives passed `make dist-check`, and the darwin/arm64 one,
extracted and started, served its embedded page at shell `v55`, answered
`/api/status` with its version, refused a forwarded shutdown and stopped on
`stop`. The ordinary, debug and race suites, `go vet` and the 431 Node tests
passed on the repaired tree.

<a id="release-check-for-060"></a>

### Release check for 0.6.0

On 2026-11-10 the seven corpora ran again on `main` at `b8de86c`, from a
separate worktree with absolute paths and the default timeout, and were
compared with the 0.5.2 record above and with the pre-release one after their
corpus names were made alike. The KTF interactive rung stopped on its timeout
again. Against both, one archive got worse: a KTF title whose title screen
still animated at 240 ticks, so the interactive rung could not tell a key's
change from its own. Run alone, 0.6.0-pre02 and `main` both stop there for
that reason, and `fire` on that screen opens the title's menu. Every other
archive reached the rung it reached before.

The other local corpora, about seventy archives neither record holds, ran under
0.6.0-pre02 and `main`: seven got further and none got worse. Two native SKT
archives are SKT to the probes now and stopped at the boot rung, which read a
MIDlet JAR, and two KTF WIPI 2.0 titles stopped at the start rung on the step
allowance, because the probe started them outside the service allowance a
session gives `startApp`; all four run under the CLI and the server. Both
probes were mended afterwards: the KTF pair passes every rung, and the native
pair passes boot and sustained, one of them interactive as well.

A 500-tick digest A/B of the 607 local archives against 0.6.0-pre02 ended 558
on the same digest, and 21 SKT archives moved between runs of either build. Of
the 28 that moved, nine had failed to start under 0.6.0-pre02, eight KTF
titles show the same screen at another point of its animation, an LGT title
shows its notice where 0.6.0-pre02 asked to be started again, and ten SKT
archives move on every run of either build. Over 6,000 ticks of eleven
archives across the platforms, peak memory stayed within 2.5 MB and the
instructions retired within 1% of 0.6.0-pre02.

Three reviews — saves and upgrades; the server, the page and sound; the
engines over time — and the sweeps after them found these. Each is covered by
a test that failed before its repair:

- **The SKT Clet answered `MC_fsAvailable` without the saves of earlier
  sessions** until the program opened them: the engine's own count, which only
  the Clet uses, counted open files alone
  ([storage contract](wipi-storage.md#space);
  `TestFreeSpaceCountsTheSavesOfEarlierSessions`).
- **The HTTPS certificate was made again whenever any interface address
  changed** — a temporary IPv6 address every day, a virtual adapter's at each
  boot — and on every start of a machine with more addresses than a
  certificate keeps, and each new one is a new warning on every phone. Only the
  names and the addresses a person opens are now asked of a kept certificate
  ([running](running.md#from-a-phone-over-https);
  `TestAnAddressNobodyOpensKeepsTheCertificate`).
- **A park froze an LGT C title** that does its pausing in its frame timer
  ([history](history/lgt.md#lgt-paused-timer-2026-11-10)).
- **A park froze, sped up or ended SKT titles**: a resume ran `startApp` again
  rather than the title's `resumeApp` ([SKVM](skvm.md),
  [history](history/skt.md#skt-resume-2026-11-10)). Two MIDlets written for
  MIDP's reactivation, which start again in `startApp` the thread their
  `pauseApp` ended, are resumed through `startApp` with a restartable `Thread`
  (`skt.resume_through_start`). The same sweep found a MIDlet that ended in its
  name screen on a missing `TextComponentHandler.isLoaded()`.
- Three figures in the documentation had drifted from the code: the
  reconstruction bound in [session](session.md) and
  [audio ownership](audio-ownership.md), and the shell cache's name in
  `web/README.md`.

The park defects are older than 0.6.0-pre02, which behaves the same way.

The repaired tree then ran these:

- Each of the 96 local SKT MIDlets and Jlets parked for two seconds in the
  middle of play beside a run never parked: 26 of the 28 that ended, stood
  still, ran at double rate or answered no key after the park under the old
  rule play on, and none that played on before stops.
- The 148 local LGT archives parked after their opening and again after 30
  keys, under the build before the change and this one: no new freeze, end,
  refused command or error line, and two archives that stood still after the
  deeper park answer every key.
- A quick save 0.6.0-pre02 took of each of 578 archives loaded, and 568 ended
  on 0.6.0-pre02's own digest 100 ticks later; the other ten are SKT archives,
  which move on every run. None was refused.
- A race build played 69 archives across the platforms through two parks
  each. Two SKT titles that draw through the screen Graphics from their own
  thread raced the repaint a resume now queues, on every run, where the build
  before showed no race — the race two threads drawing at once had always had.
  The Graphics' state took a lock of its own, and the SKT archives of the list
  ran again with no report
  ([history](history/skt.md#skt-resume-2026-11-10)). The rest showed none; the
  heaviest KTF title ran out of the 15 minutes a race build is given.
- The five `make dist` archives passed `make dist-check`. The darwin/arm64 one,
  unpacked and started, served its embedded page with shell `v72`, answered
  `/api/status` with `0.6.0` and HTTPS 100 ports above, kept its certificate
  over a restart, refused a forwarded shutdown and stopped on `stop`. The
  release route in [PWA acceptance](pwa-acceptance.md) from a 0.6.0-pre02
  server to it passed all ten checks in Chromium and WebKit.
- The ordinary, debug and race suites, `go vet` and the 569 Node tests passed.

After these, KTF took the 16,384-instruction quantum the Clets run at, with a
restore that runs a quick save at the restoring core's quantum: the five
native modules ended on the same digests, the quick save the build before took
of each of the 332 KTF archives that reach one loaded on that build's own
digest, and the heaviest title used 17% less processor on the profiled release
build, where it drew 171 frames in ten seconds instead of 181
([history](history/armcore.md#ktf-quantum-2026-11-10)). Plain HTTP
reaching the HTTPS port is redirected to the port it reached, wherever
`-addr`, `-https` or the environment put it ([running](running.md)).

Left for later, with a line in the local `TODO.md`: a check of HTTPS on an
iPhone, which a headless browser cannot make.

A review of the repairs then found these, each now covered by a test that
fails on the repair it follows:

- **A title's first read of a `Toolkit` field could stop for good against a
  draw on the screen** from another of its threads: the class initializer held
  the render lock while it waited for the screen Graphics' state lock, which a
  drawing native takes first ([SKVM](skvm.md);
  `TestTheToolkitScreenGraphicsTakesTheLocksInTheDrawingOrder`). A
  `com.skt.m.Graphics2D` made over the screen Graphics took no state lock at
  all (`TestAGraphics2DOverTheScreenTakesTheScreenGraphicsStateLock`).
- **The LGT pause timer fell short of its deadline** after a frame of real
  work, fired the first timer alone and moved the clock to a timer however far
  ahead ([history](history/lgt.md#lgt-paused-timer-2026-11-10)).
- **Asking how much room is left ended the game** when a save it had not
  opened could not be read, on all three platforms, and KTF and the SKT Clet
  counted a save opened under another spelling twice
  ([storage contract](wipi-storage.md#space);
  `TestFreeSpaceIsAnsweredWhenAnUnopenedSaveCannotBeRead`,
  `TestFreeSpaceCountsASaveOnceWhateverItsSpelling`,
  `TestSpaceCountsASaveOnceAndSkipsOneItCannotRead`,
  `TestStorageContractCSpaceSkipsASaveItCannotRead`). Neither local native SKT
  title asks for the figure in its opening and menus, so it is read from the
  store on each question, as KTF's is.
- **HTTPS**: the redirect from plain HTTP was permanent and is temporary now; a
  `-https` address the machine does not have made a new certificate before the
  start failed; a new host name made a new one; and the address printed for
  another device was the first interface's, a virtual adapter's on Windows,
  where it is now the one the route leaves by
  ([running](running.md#from-a-phone-over-https)).
- A title's own `resumeRequest` is answered by the resume rule, which the
  [SKVM](skvm.md) page now says, with what was scanned for it; the registry
  refuses an entry that selects both resume rules; and the two lifecycle
  tests deleted with the rule run again, on `skt.resume_through_start`, the
  one rule under which a resume still runs `startApp`.

### Older module implements cells

An older relocatable module leaves each implements-list entry as a reference
cell: a name-table index with the unresolved bit. The guest's type check and the
media listener check both walk those lists. Before, neither could read a cell,
so the listener check left the answer open and the type check fell back to the
Host registry, which records superclass names only and answered no to every
interface target — including the one a class names outright. Both now read a
cell's name from the module's name table, compare it with the target and follow
the record it names; a name neither the module nor the registry knows stays
undecided. The registry fallback also stops answering no for an interface
target at all, since it cannot see one.

`TestCheckTypeReadsAModuleImplementsCellByName` covers a cell naming the target
(yes), one naming an interface that extends it (yes), one naming an unrelated
interface (a decided no) and an unknown name (permissive yes); the first three
answered no before. `TestCheckTypeRegistryFallbackLeavesAnInterfaceTargetOpen`
covers the fallback. `TestKTFWIPIListenerReadsAModuleImplementsCellByName`
refuses a listener whose cell names an unrelated interface — the previous check
accepted it as undecided — and accepts one naming `PlayListener` without an
undecided count. None of the three local older modules asks the type check
anything in a 600-tick run with keys, so no local title changes.

### KTF C media slots read from callers

The evidence for functions 9, 10, 14, 18, 25 and 26 of the KTF C media block is
in [the audio history](history/audio.md#source-mutes-and-the-ktf-c-media-slots-read-from-callers).
It came from a temporary probe, kept out of the tree, that counted each call
with its argument registers, link register and lifecycle phase, over all 300
local KTF archives:

```sh
wfeature runktf <archive> -play -speed 4 -ticks 900 \
  -key 200:fire -key 300:fire -key 400:fire -key 500:5 -park 650:300 -diag <report>
```

and over the LGT archives with `runlgt -ticks 2400 -trace-live` on the media
slot names. `TestWIPICMediaPauseAndResumeKeepTheClipsPlace` pauses a playing C
clip at 250 ms, holds it for ten seconds without output, resumes the held note
at age 250 ms and ends its gate at the remaining 250 ms; second calls, a stopped
clip and a null clip answer `M_E_ERROR`. `TestWIPICMediaClipVolumeIsTheTitlesOwn`
reads the device level, sets a clip level before load and after, and clamps.
`TestWIPICMediaMuteStateIsRememberedAndSilencesNothing` reads back what was set,
plays a clip under a muted source and bounds the sources a guest can name. The
control-state round trip carries mute state and clip volume through a quick
save, and two malformed records are refused.

### Host text commits a title can see

The behaviour is in [native text input](native-text-input.md#what-a-title-sees-after-a-commit).
The survey that found it drove real archives through `internal/session`, the
path the page uses, with a temporary probe kept out of the tree: tick with a
manual KTF clock, press a fixed cycle of keys every 12 ticks for 3,000 ticks
(restarting a title that exits, up to four runs), and whenever `TextInput`
opens, commit Korean text at the field's limit (four characters for append
targets), then record the frame before the commit, 30 ticks after it, and
after one more key, and read the field back where the route allows. It ran on
the 89 archives under `var/games/{ktf,lgt,skt}` and on the 72 archives whose
packages name a text-entry class (`TextFieldComponent`, `TextBoxComponent`,
`GTextField`, `InputMethodHandler`, `XTextField`, `TextComponentHandler`,
`lcdui/TextField`), plus the documented C-editor archives.

The sweeps reached 16 editors in 14 archives, and two manual routes added a
KTF C and an LGT C name editor. Eleven LGT archives also offered input on their
splash screen and refused the commit (open, see the page above). Two SKT
titles showed the committed text only after another key on the
`TextComponent` route (one field of one title, two of three fields of the
other), and one on `XTextField`. With the redraw key all four fields show the
text within 30 ticks and none gains a character. The LGT name widget reported
every commit as changed although the name reached it; with the delivery fix
the same commit succeeds. Three titles kept the text off screen whatever key
followed: two drew black `XTextField` text over a dark field, and a KTF
title's name box stays empty because it expects the platform to paint an LWC
`TextBoxComponent`, which keypad input shows as well. No KTF C editor reached
flushes inside its key, so the
first-character stop is reproduced by
`TestCInputHostDeliveryToleratesAFlushInsideTheCarrier`, which delivers `b0a1`
(one character) and reports the field changed before the fix.

`TestTextInputCommitRequestsAFrameForTheShownCard` (KTF) and
`TestTextInputCommitAsksThePushedCardToPaint` (LGT) fail without the frame
request. `TestLGTDeliveryToleratesAFlushInsideTheCarrier` uses the C fixture's
optional flush after each key and still requires a player key between
snapshot and commit to stale the edit; the KTF test does the same.
`TestHostCommitRedrawsATitleTextComponent` and
`TestHostCommitRedrawsATitleXTextField` define a Canvas that redraws only after
passing a key to its field, and require exactly one redraw after the commit and
no extra character. Package tests, `-race` on the KTF, LGT, SKT, session and
webhost packages, and `go vet` pass.

A second pass the same day examined the screens the first one could not
explain. On the eleven LGT archives that offered input where no field was
shown, 1,500-tick runs with the same key cycle made 57 offers before the
availability change and 9 after: two name editors, which commit; a ranking
name widget, which commits once its field is in edit mode; and four loading or
menu screens entered by a key that also selected a mode. The ranking widget
reads its keys in a frame timer and holds eight bytes per call; before, every
commit there failed and its carrier landed in the name as `0`. The name widget
fed four bytes per carrier selects its mode again after each key; a route from
an earlier report reaches it, and a four-character commit now arrives in two
carriers, with the widget's own four-character limit keeping what fits.
`TestLGTCInputFollowsTheKeysTheWidgetTakes` uses a fixture word that stops the
widget passing keys to the automaton: a start-up mode selection offers
nothing, a passed key opens input, a key that is not passed closes it and
stales the edit, and an unrouted carrier closes it. The capacity test now
requires a value over the fixture's 16 bytes to arrive in two carriers.

`XTextField.paint` was compared between black text and the title's colour on
the twelve SKT archives that call it. The editor was reached in five: two
change from no visible name to white text, one sets black itself and is
unchanged, one keeps its dark leftover colour, and one shows no field on the
screen reached. `TestXTextFieldPaintsInTheTitlesColour` paints a black bar,
sets white and paints the field, and fails on the earlier code.

The KTF field a player reported was out of reach of both sweeps because the
title's slot service answered every new slot with a name, so its name screen
never opened. With the receipt answering "no character yet"
([A name the title asks for](history/ktf.md#implementation-a-name-the-title-asks-for)),
a scripted route through `internal/session` on the wall clock reaches the
screen in about 1,520 ticks. There the Host offers the field (limit seven),
refuses `똠방` as outside KSC5601, commits `홍길동`, and the confirm key
registers the name: the service reaches its last phase with nothing refused,
the opening uses the name, and a second process over the same save lists the
slot under it. The same route under `runktf -play` stayed on the connecting
screen in 6 of 6 runs before `-play` took the server's entry, and passed it in
3 of 3 after. The title's own name rule refuses lowercase letters, so a keypad
name there has to be capitals or digits; that rule is the title's, not the
field's.

Whether the drawn-field rule offers input anywhere it should not was measured
the same way as the first survey: the 33 KTF archives whose packages name both
a text component's `getString` and `focusNotify`, 3,000 ticks each on a manual
clock with a key every 12 ticks. The rule offered nothing in any of them,
including the reported title, whose name screen needs its route.

`TestTextInputOffersAFocusedFieldTheCardDraws` and
`TestTextInputDoesNotGuessBetweenDrawnFields` paint a test card that reads its
fields' text and require exactly one focused, read field to be offered, and a
commit to go stale once a paint stops reading it; both fail before the change.
`TestEncodeKSC5601TakesOnlyWhatTheHandsetEncodingHolds` pins the shared rule,
and the KTF, SKT, LGT, session and webhost tests that used to commit emoji now
commit KSC5601 text and expect emoji and extension syllables to be refused.
