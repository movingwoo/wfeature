# Code-revision compatibility

`internal/platform/compatibility/registry.json` is the source-controlled registry
of exceptions for specific code revisions on SKT, KTF and LGT. Go embeds it in
every build, so the CLI and the server read the same registry through the
platform runtimes. There is no external database, runtime JSON override or
separate download; a registry change requires rebuilding and restarting the
executable.

The registry identifies original code revisions. Recognition of shared
authentication code patterns is separate; see [authentication](authentication.md).

## Entry format

The document has schema `version: 1` and an `entries` array. Each entry contains:

- `id`: a unique, behavior-based identifier, without an individual game name.
- `platform`: `skt`, `ktf` or `lgt`.
- `match.kind`: the fingerprint algorithm, `java_class_set`, `native_module` or
  `script_image`.
- `match.sha256`: the exact lowercase SHA-256 code fingerprint.
- `fixes`: names of reviewed implementations in Go.
- `evidence`: a repository documentation path, optionally with a section anchor,
  recording the reproduction, reason, validation and limits.

The three fingerprints:

- `java_class_set` sorts all `.class` entry names, then hashes each name's UTF-8
  bytes and its complete class bytes, each preceded by its byte length as an
  unsigned 64-bit big-endian integer. Any added, removed or changed class changes
  the fingerprint.
- `native_module` hashes the complete, unmodified native executable. LGT uses
  `binary.mod` including its ELF headers and sections, SKT uses the entire
  `.daf` including its relocation table, KTF BREW uses the packaged module, and
  a KTF descriptor package uses the `client.bin` entry of its JAR as packaged,
  before the client relocates itself.
- `script_image` hashes the complete SGS script image: the bytes after the
  optional 32-byte download prefix, which are also what names the title's save
  directory.

Archive filenames, display names, descriptors, ZIP metadata and resources select
nothing, so identical code repackaged with different resources receives the same
exception.

Matching uses the platform, fingerprint kind and digest together. The shared
package validates the metadata and looks up the fixes. Each platform supplies
the original code and applies its selected fixes. SKT Java uses
`java_class_set`, SKT scripts use `script_image`, and native fixes on all
three platforms use `native_module`.

### Registered fixes

The `evidence` field of
each entry is the authoritative index; this table groups them by fix.

| Fix | Entries | Effect | Evidence |
| --- | --- | --- | --- |
| `ktf.card_viewport` | 1 | Clips a client's screen drawing at the bottom of its visible playfield on three LCD heights | [Card drawing](history/test-corpus-2026-12-04.md#runtime-repairs) |
| `ktf.brew_centered_checkpoint` | 1 | Presents the centered playfield from an older large display on automatic load | [Restored playfield](history/test-corpus-2026-12-12.md#restoring-earlier-checkpoints) |
| `ktf.brew_compact_display` | 9 | Selects a 120×160 display for fixed-layout applets when the host supplies no size | [Compact BREW dialogue](history/test-corpus-2026-12-04.md#runtime-repairs), [Fixed playfields](history/test-corpus-2026-12-07.md#earlier-brew-revisions), [Street map](history/test-corpus-2026-12-12.md#fixed-displays) |
| `ktf.brew_display_176x220` | 6 | Selects 176×220 for BREW revisions with fixed-width scenes when the host supplies no size | [Handset comparisons](history/test-corpus-2026-12-07.md#automatic-brew-handset) |
| `ktf.brew_map_tile_bounds` | 1 | Reads foreground tiles outside the map as empty cells | [Foreground map tiles](history/test-corpus-2026-12-07.md#brew-foreground-map-tiles) |
| `skt.compact_display` | 5 | Selects 128×160 for fixed-layout Java class sets when the host and package supply no size | [Two Java layouts](history/test-corpus-2026-12-04.md#runtime-repairs), [Fixed map](history/test-corpus-2026-12-07.md#skt-map-handset), [Two more layouts](history/testing.md#automatic-screen-selection) |
| `skt.display_128x146` | 1 | Fits a Java canvas to its 128×146 back buffer on the automatic handset | [Startup drawing](history/testing.md#automatic-screen-selection) |
| `skt.display_176x220` | 1 | Selects 176×220 for a Java board on the automatic handset and restores its cached layout from older 240×320 checkpoints | [Board rendering](history/testing.md#automatic-screen-selection) |
| `skt.display_176x178` | 1 | Selects a 176×178 Java canvas for a fixed dashboard when the host and package supply no size | [Dashboard](history/test-corpus-2026-12-12.md#fixed-displays) |
| `ktf.brew_packaged_certificate` | 2 | Checks the guest-supplied record against the certificate bound to this installation | [KTF BREW](ktf.md#brew-packaged-certificate) |
| `ktf.save_subscriber_identity` | 2 | Lets the implicit default handset read the owner record, or the saves, its capture carries. An explicitly configured handset uses the guest's comparison | [KTF owner record](history/ktf.md#ktf-first-launch-2026-11-20-owner-record), [KTF save owner](history/ktf.md#ktf-first-launch-2026-11-21-save-owner) |
| `ktf.save_owner_handset` | 1 | Uses the subscriber recorded by two checksum-verified private saves as this session's implicit handset | [KTF save owner handset](ktf.md#save-owner-handset) |
| `ktf.card_cached_text` | 2 | Binds the selected name field to its visible form and updates the text array drawn by the card | [KTF cached fields](native-text-input.md#card-cached-fields) |
| `ktf.drawn_text_box_keys` | 1 | Routes keypad edits to the focused box read by the top card's current paint | [Keypad entry](history/test-corpus-2026-12-12.md#keypad-entry) |
| `ktf.character_picker` | 1 | Edits the five uppercase name cells while the guest's character selector is active | [Five-cell name selector](history/ktf.md#five-cell-name-selector) |
| `ktf.dial_checkpoint` | 1 | Recovers a refused dial already in progress or timed out when captured | [Restored request](history/test-corpus-2026-12-12.md#restoring-earlier-checkpoints) |
| `ktf.dial_failure_notice` | 1 | Rewrites a client's dial callback so that a failed dial stores the title's own network-error state, and answers its saved-file check with the title's branch for a server that holds nothing. As packaged the callback drops the failure and the title waits without end | [KTF dial failure](network.md#ktf-dial-failure-notice) |
| `ktf.immediate_dial_error` | 1 | Returns a synchronous connection error to a client that ignores the callback error and repeats its timeout notice | [Offline dial](history/test-corpus-2026-12-12.md#offline-dial) |
| `ktf.withheld_private_file` | 1 | Keeps a capture's options record from the guest: it lists saves the capture does not carry, and the title starts a reset character from them | [KTF withheld files](ktf.md#withheld-private-files) |
| `ktf.save_subscriber_key` | 1 | With the implicit handset, presents a capture's saves, which the client enciphers under a key derived from `PHONENUMBER`, under the session's key. An explicitly configured handset reads them as packaged | [KTF save key](ktf.md#save-subscriber-key) |
| `ktf.save_file_time` | 1 | Sends a client's comparison of the file time its save records with the file's time now to the exit a matching time takes, so a save its capture carries is not deleted | [KTF save file time](ktf.md#save-file-time) |
| `ktf.null_page_memory` | 1 | Maps the first page as zero-filled read-write memory for a client whose own routine reads and stores through a null pointer on a path a handset completes. Every other title still stops at such an access | [KTF null page](ktf.md#null-page-memory) |
| `skt.inclusive_set_clip` | 2 | MIDP `Graphics.setClip` treats extents as inclusive | [below](#skt-skt-original-specific-clip-compatibility), [SKT QA](history/skt.md#skt-qa-2026-09-29-inclusive-tile-clipping) |
| `skt.resume_without_start` | 2 | Preserves a live game whose start callback would recreate it | [SKT resume](history/skt.md#skt-resume-2026-09-30), [SKT QA](history/skt.md#skt-qa-2026-09-29) |
| `skt.resume_through_start` | 2 | Resumes through `startApp` again and lets a thread whose run returned start again, for a MIDlet whose `startApp` restarts the thread its `pauseApp` ended | [SKT resume](history/skt.md#skt-resume-2026-11-10) |
| `skt.tutorial_name_cache` | 1 | Clears a stale item-name cache at a tutorial transition | [tutorial reproduction](history/skt.md#gameplay-qa-2026-09-20-skt-tutorial-reproduction) |
| `skt.canvas_name_form` | 1 | Offers the pre-focused field on the Canvas's visible name page | [Canvas name form](history/skt.md#canvas-name-form) |
| `lgt.visible_framebuffer_origin` | 1 | Removes a Clet's 24-row display-strip addition in initialization code | [below](#lgt-lgt-visible-framebuffer-origin-2026-09-15) |
| `lgt.direct_framebuffer_origin` | 1 | Removes the strip offset used by direct pixel writers | [LGT QA](history/lgt.md#lgt-qa-2026-09-21-direct-framebuffer-origin) |
| `lgt.image_framebuffer_origin` | 1 | Removes the strip offset from a native image path | [LGT QA](history/lgt.md#lgt-qa-2026-09-21-image-path-origin) |
| `lgt.color_key_sample_origin` | 1 | Aligns a native transparency calibration sample | [LGT QA](history/lgt.md#lgt-qa-2026-09-21-transparency-calibration-origin) |
| `lgt.date_keypad` | 2 | Passes an eight-digit date to the active native keypad and validates its live cursor and buffer | [LGT date input](history/lgt.md#lgt-date-keypad) |
| `lgt.screen_strip_constant` | 6 | Clears the 24-row strip a Clet adds to its own screen setup or pixel pointers, at instructions verified per module | [First five modules](history/lgt.md#lgt-new-archives-2026-11-17), [sixth module](history/lgt.md#lgt-puzzle-screen-strip) |
| `lgt.wide_graphics_context` | 4 | Selects the 56-byte graphics context ABI instead of the compact default | [below](#lgt-wide-graphics-context) |
| `lgt.wide_exclusive_clip` | 1 | Keeps the wide context's clip ends exclusive | [LGT QA](history/lgt.md#lgt-qa-2026-09-21-second-color-report-wide-context-proof) |
| `lgt.save_subscriber_identity` | 2 | Lets the implicit default handset read the saves, registration record or owner record its capture carries. An explicitly configured handset uses the guest's subscriber checks | [LGT QA](history/lgt.md#lgt-qa-2026-09-21-save-subscriber-comparison), [first launch](history/lgt.md#lgt-first-launch-2026-11-20) |
| `lgt.certificate_message` | 6 | Selects the two-stage local certificate exchange and one revision’s separate empty backup lookup | [LGT QA](history/lgt.md#lgt-qa-2026-09-21-certificate-message-compatibility), [later revisions](history/lgt.md#lgt-puzzle-archives-2026-11-18), [backup lookup](lgt.md#lgt-certificate-message-flagged-handset) |
| `lgt.packaged_certificate` | 1 | Serves an archive's own packaged certificate at the bare name the title opens it by | [LGT QA](history/lgt.md#lgt-new-archives-2026-11-03-packaged-certificate) |
| `lgt.record_table_terminator` | 1 | Appends the end sequence a record-table search stops on, which the packaged table lacks | [LGT QA](history/lgt.md#lgt-qa-2026-10-28-unterminated-record-table) |
| `lgt.data_service_lock` | 1 | Answers `DS_LOCK` with `1` for a module whose network scene has its own notice for a locked data service and no way out of a dial that fails. No guest byte changes | [LGT data service lock](network.md#lgt-data-service-lock) |
| `lgt.authentication_allowance` | 2 | Lets a title give its one-time network authentication up after the first failed attempt rather than the fifth | [Authentication allowance](authentication.md#lgt-authentication-allowance) |
| `lgt.null_page_memory` | 2 | Maps the first page read only and zero-filled for a module whose weapon key reads through a null pointer during its opening. A store through null still stops the guest | [LGT null page](lgt.md#null-page-memory) |
| `skt.native_discard_owner_state` | 4 | Withholds a recognized device dump's install directory so the game starts fresh | [SKT native](skt-native.md#skt-native-identity-discard) |
| `skt.native_save_identity` | 1 | Runs the guest's save-digit check on an explicit handset, or accepts that comparison on the implicit handset | [SKT native](skt-native.md#skt-native-identity-save) |
| `skt.native_cert_subscriber` | 1 | Runs the guest's cert.c2s subscriber check on an explicit handset, or accepts that comparison on the implicit handset (error 5001) | [SKT native](skt-native.md#skt-native-identity-cert) |
| `skt.native_pointer_events` | 2 | Exposes the touch surface for Clets that take two-word screen coordinates in their event entry | [SKT native](skt-native.md#skt-native-pointer-events), [MOB export](history/test-corpus-2026-12-04.md#runtime-repairs) |
| `skt.native_packaged_subscriber` | 1 | Supplies the archived handset number from a validated installation record when the handset is implicit. An explicit handset uses its own number | [SKT native](skt-native.md#skt-native-identity-packaged-subscriber) |
| `skt.native_paired_certificate` | 1 | Uses the explicit handset for the original guest checks, or selects the identity confirmed by both packaged records for the implicit handset (errors 1004 and 3003) | [SKT native](skt-native.md#skt-native-identity-paired-certificate) |
| `skt.native_certdata_subscriber` | 1 | Runs the original CERTIDATA comparison with an explicitly configured handset and uses the compatibility comparison with the implicit default | [SKT native](skt-native.md#skt-native-identity-cert) |
| `skt.native_service_allowance` | 1 | Raises a recognized native executable's Host service step allowance for a one-shot load past the default ceiling | [SKT native](skt-native.md#skt-native-identity-load-allowance) |
| `skt.native_timer_returns_one` | 1 | Returns one on a successful call to SKT kernel slot 45 | [Timer return value](history/testing.md#timer-return-value) |
| `skt.script_install_identity` | 1 | Accepts a version-four script's comparison of the handset with the user ID its installation was issued, on the implicit handset, in a session-owned copy of the script | [SGS install identity](history/skt.md#sgs-install-identity-2026-11-20) |
| `skt.script_compact_display` | 1 | Selects the 176 × 201 drawable area used by the port and sea map on the automatic handset | [Display comparison](history/test-corpus-2026-12-07.md#runtime-repairs) |
| `skt.script_display_120x146` | 1 | Selects the script's 120×146 playfield on the automatic handset | [Playfield](history/testing.md#automatic-screen-selection) |
| `skt.script_display_176x180` | 1 | Selects the script's 176×180 playfield on the automatic handset | [Playfield](history/test-corpus-2026-12-12.md#word-script-play) |
| `skt.script_mirror_edge` | 1 | Positions a reflected bitmap at the outer edge of its destination | [Mirrored halves](history/testing.md#automatic-screen-selection) |
| `skt.script_poll_keys` | 1 | Delivers a short tap's release after the script's main timer samples the press | [Key polling](history/test-corpus-2026-12-12.md#word-script-play) |
| `skt.script_slot_sentinel` | 1 | Resolves the empty slot of a set of parallel arrays to the preceding array's final word | [Slot addressing](history/test-corpus-2026-12-12.md#word-script-play) |
| `skt.script_map_probe` | 1 | Returns an empty tile when the script probes beyond its mutable map data | [Port entry](history/test-corpus-2026-12-07.md#runtime-repairs) |
| `skt.script_map_timer` | 1 | Gives this script's timer callback enough bounded work to build the sea map | [Departure](history/test-corpus-2026-12-07.md#runtime-repairs) |

`skt.tutorial_name_cache` replaces a redundant phase assignment in an in-memory
class copy when one verified code revision returns from its tutorial equipment
menu to combat; JVM array checks are unchanged. The optional
`TestLocalTutorialCompatibilityFingerprint` uses the absolute local path in
`WFEATURE_SKT_TUTORIAL_ARCHIVE` to check selection and the rejection of a changed
class set.

Two older KTF corrections, a camera bound and a dialog text position
(`camera_bounds.go` and `menu_text.go`), still match the AOT client image and
routine digests within `internal/platform/ktf`. The BREW entries identify a
different executable format.

## Adding or removing an exception

First reproduce the defect and determine whether the platform contract can be
fixed generally. Use this registry only when evidence requires a
revision-specific exception. Record the evidence in `docs/`, then add the
verified revision's fingerprint and fix names to the JSON. Fixes for the same
platform, fingerprint kind and digest share one entry. A different code revision
requires its own evidence and entry; never match by title or filename.

For a new fix, add its platform and fingerprint kind to `fixScopes` in
`registry.go`. Add the platform implementation and tests for the selected and
ordinary paths. If the implementation needs a table of data for each code
revision, compare its digest set with `compatibility.DigestsForFix(fix)` in
the platform tests. This catches both a registration missing its implementation
data and a Go table entry missing its registration. JSON cannot express
bytecode patches, addresses or scripts. When a general platform fix makes an
exception unnecessary, remove the entry or its obsolete fix.

The parser rejects an unsupported schema version, unknown fields, a second JSON
document, invalid fingerprints, missing metadata, duplicate IDs or
platform/kind/digest targets, unknown or repeated fix names, and an entry that
selects both SKT resume rules (`skt.resume_without_start`, which calls nothing on
a resume, and `skt.resume_through_start`, which runs `startApp` again): they
answer the same question two ways. Embedded-data
errors fail initialization and are caught by the registry tests, which also check
that every evidence document exists.

After editing the registry, run
`go test ./internal/platform/compatibility ./internal/platform/ktf ./internal/platform/lgt ./internal/platform/skt`.
The optional `TestLocalClipCompatibilityArchive` uses `WFEATURE_SKT_CLIP_ARCHIVE`
with an absolute local archive path to verify the current original and its
rejection after class mutations. Real archives remain outside Git.

The initial registry migration passed the authored clipping regression, embedded
registry validation, the local original fingerprint and class-mutation checks,
`make test`, `make test-debug`, `go test -race ./internal/...` and `go vet ./...`.
It preserved the previously verified clip behavior and added no browser or
full-game playthrough claim.

## Registry maintenance

KTF and LGT share the original native module fingerprint across a load.
`NativeRevision` holds its SHA-256 and the fixes selected for those bytes.
Checkpoints and cheat table keys use that fingerprint for the life of the client.
KTF uses the packaged client image for identification, including for a module
whose pointers are relocated in memory. LGT computes the fingerprint on first
use, which can be while opening a sync export, resolving a packaged certificate,
loading the client or validating a checkpoint.

A standalone LGT `Load` fingerprints the current `Archive.Module`. It reuses
the packaged certificate alias and the sync export's save directory name
(`syncOwner`) from `Open`. If either needs to match a replacement module,
call `Open` on the updated archive bytes before calling `Load`.

On November 23, 2026, the registry contained 49 code revisions and 33 fixes.
The platform tests compared 12 revision tables against the registry. In
separate test overlays, each table check caught both an extra JSON digest and
a Go digest whose registration was removed. The parser tests exercised each
registered fix under all three platforms and all three fingerprint kinds.
The LGT screen strip test also checks that each revision in its site table
selects the fix through the loader's `native_module` lookup.

Coverage counters on the same authored session fixtures before and after this
change recorded a drop from ten full-module hashes to one for LGT startup and
from nine to one for KTF startup. Restoring a checkpoint took one new module
hash on each platform. The shared CLI ran all 36 registered KTF
and LGT revisions and one unregistered revision from each platform with the
implicit handset. Each archive started with its own empty save root, then
launched again on its own saves. All 76 final frames at 120 ticks matched the
previous build byte for byte. Two revisions per platform also passed every
acceptance stage through input. One KTF and one LGT checkpoint restored in
both directions between the builds with matching final frames.

<a id="skt-skt-original-specific-clip-compatibility"></a>

## SKT inclusive clip evidence (2026-09-15)

The reported archive's background loop places tiles on a 16-pixel grid and
passes `(x, y, 15, 15)` to a clipping wrapper. The wrapper has a branch that adds
one to each extent, but its static boolean selects the branch that passes
extents unchanged. Count-based clipping therefore drops the last row and column
of every tile and exposes the background as a regular grid. This reproduces in
the CLI framebuffer.

The archive declares `M_Profile-1.0, SKTP-1.0`, which does not establish an
inclusive clipping contract for that profile, so the initial profile-wide rule
was removed. The reporter withdrew the alleged second-platform edition; only the
reported SKT original is in scope. The exception is the
[`registry.json`](../internal/platform/compatibility/registry.json) entry
`skt-inclusive-clip-001`, selected by the `java_class_set`
[fingerprint](#entry-format). No original class bytes are bundled. The same
entry also resumes this revision through `startApp`
(`skt.resume_through_start`, [SKT resume](history/skt.md#skt-resume-2026-11-10)).

For this code revision only, MIDP `Graphics.setClip` converts nonnegative
inclusive extents to pixel counts. A request for 15 by 15 covers 16 by 16 where
the surface and device clip allow it; a boundary still limits the drawable
region. Conversion uses 64-bit arithmetic, negatives remain empty, and zero
covers one pixel. Clip getters report the resulting region. WIPI Graphics,
`clipRect`, fills, image sizes and repaint rectangles keep their contracts. The
[MIDP Graphics contract](https://mirusu400.github.io/wipi-wiki/midp/java-api/javax/microedition/lcdui/Graphics.md)
remains count-based for every unrecognized code revision, regardless of profile.

The authored `ClipTilesMIDlet` JAR checks normal clipping and the explicitly
enabled compatibility path; its legacy profile alone must not enable the
exception. Unit cases cover translation, zero and negative extents, extreme
coordinates, device bounds and the WIPI exclusion.
`TestLocalClipCompatibilityArchive` (above) also checks display-name
independence and rejection after changing each class in turn.

The replay `var/logs/skt-tiles.route` (`-hold 5 -ticks 1100`) reaches the opening
map. `skt-tiles-before/tiles.png` shows the grid;
`skt-render-revised/tiles.png` shows continuous terrain under the restricted rule
and is pixel-identical to the earlier capture under the broader rule.

<a id="skt-validation"></a>

### Validation

The authored clipping JAR, bounds, registry and local original fingerprint tests
passed. The isolated SKT branch passed `make test`, `make test-debug`,
`go test -race ./internal/...` and `go vet ./...`. A local CLI map replay
verified the grid removal; this is not a full playthrough or a new Safari check.
Original assets and saves remain outside Git.

<a id="lgt-lgt-visible-framebuffer-origin-2026-09-15"></a>

## LGT framebuffer origin evidence (2026-09-15)

<a id="lgt-evidence"></a>

### Evidence

A reported 240x320 native Clet starts and accepts input, but some artwork is
drawn below its intended position. The saved session and page reports confirm
continued frame delivery and record the input sequence; they contain no pixel
coordinates. The earlier
[investigation](history/lgt.md#implementation-one-build-draws-twenty-four-rows-below-everything-the-platform-draws)
identified a 24-row addition in the guest's own display drawing state.

The supplied local module has SHA-256
`9d8f286d632b3a77b32250b6b7216b38fec2fa1f544a43171c2606dee2189bcb`.
Its initialization at guest address `0x1ef8c` contains:

```asm
adds r2, #0x90
ldr  r3, [r2]
adds r3, #24
str  r3, [r2]
```

The immediate instruction is at module file offset `0x1dfc4`, mapped to
`0x1ef90`. This is the display-strip addition from the earlier investigation,
already in the guest's drawing coordinates before a platform copy presents the
image.

The WIPI 1.2.1 graphics specification describes the screen framebuffer and
initializes the graphics context's relative origin to `(0, 0)`; it does not
require a framebuffer to include a 24-row strip. The sections
`MC_grpGetScreenFrameBuffer` and `MC_grpInitContext` were checked in the
[complete specification](https://mirusu400.github.io/wipi-wiki/llms-full.txt).
The strip convention is a compatibility inference from this original, not a
general WIPI requirement; other local Clets use row zero directly.

<a id="lgt-correction-boundary"></a>

### Correction boundary

Registry fix `lgt.visible_framebuffer_origin` is selected by the `native_module`
fingerprint of the complete, unmodified `binary.mod`. Archive names, descriptors
and resources do not select it, and a changed module is unrecognized.

The shared LGT loader applies the correction after mapping the module and
before its first instruction runs. It verifies the four instructions above, then
replaces only `adds r3, #24` with `adds r3, #0` in guest memory, which keeps the
existing origin without the strip. The original archive and parsed section data
are unchanged. Drawing, clipping, fonts and framebuffer pointers keep their
ordinary contracts.

The correction adapts one initialization rather than translating a finished
frame, because platform-drawn text and guest-drawn artwork can share a frame
while using different origins; moving the whole output would move correct text
too. Addresses and instructions are implemented in Go, not as configurable JSON
patches. An unexpected instruction sequence on a recognized module fails
loading.

<a id="lgt-validation"></a>

### Validation

An authored Thumb regression executes the initialization and verifies an origin
of 24 without the correction and zero with it, together with the surrounding
instructions and the rejection of unexpected code. The opt-in
`TestLocalFramebufferOriginArchive` checks real-loader selection, unchanged
archive bytes, independence from descriptor and resource changes, and rejection
of a module with a changed instruction:

```sh
WFEATURE_LGT_ORIGIN_ARCHIVE=/absolute/path/to/archive.zip \
  go test ./internal/platform/lgt -run FramebufferOrigin -count=1
```

A fresh-save CLI replay captured the notice, title and opening scene before and
after the correction. Both runs completed 1,712 ticks, 392 flushes and
433,409,278 guest instructions. The notice text was unchanged. The corrected
title restored the bottom credit and removed the stale credit fragment at the
top, and the opening artwork moved up by 24 rows. This is direct rendering
evidence, not a handset comparison or full-game completion.

A longer replay reached gameplay and held Right to move the character and scroll
the map. Both builds completed 7,824 ticks, 1,441 flushes and 2,114,774,337
guest instructions. The corrected frame places the character, name label and
lower HUD together; the old frame draws part of the HUD across the top and
misaligns the character and label. The notice frame is byte-identical.

An unregistered native Clet completed a separate 900-tick replay in both builds
with a byte-identical final PNG. Registry, LGT and SKT tests passed, as did
`make test`, `make test-debug`, `go test -race ./internal/...` and
`go vet ./...`. The local original and module-mutation checks passed in release,
debug and race runs. All seven named screenshots from the longer replay were
byte-identical between debug and release, and both server profiles built. The
running server was not restarted; an existing session needs a server restart and
a new game session to use the new initialization. Full-game completion,
long-term save restoration and handset visual comparison remain outside this
validation.

Local screenshots, routes and logs remain ignored under
`var/diagnostics/lgt-origin-20260915/`. Probe save data used separate
directories under `var/savedata/`; the user's existing saves were not used or
modified.

## LGT wide graphics context

`lgt.wide_graphics_context` selects the verified 56-byte context ABI for four
native code revisions (`lgt-wide-context-001` to `-004`); the compact ABI remains
the default. The fourth also takes `lgt.wide_exclusive_clip`: its context
setter computes `x + width` and `y + height` and its direct blitter treats them
as exclusive ends, while the earlier wide revisions keep their evidenced
inclusive convention. Field offsets,
direct callbacks, selection boundaries and acceptance status are in the
[first layout evidence](history/lgt.md#lgt-qa-2026-09-20-wide-graphics-context), the
[third revision](history/lgt.md#lgt-qa-2026-09-21-blank-rendering-and-context-layout) and the
[exclusive-clip proof](history/lgt.md#lgt-qa-2026-09-21-second-color-report-wide-context-proof).
