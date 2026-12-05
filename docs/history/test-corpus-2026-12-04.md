# TEST archive QA, 2026-12-04

After the follow-up, 15 of 16 archives reached interactive play. K05 is an incomplete installation. The seven downloadable assets it requires are unavailable. Of the seven initial findings, six now have verified playable routes. K05 now presents the required download, retry and exit choices. [Repairs and gameplay evidence](#runtime-repairs) · [Current per-archive results](../../var/acceptance/repair-1204/results.csv)

In the initial inventory, one archive failed to open, two stopped before play, and four reached play with a visible display issue. Nine reached an interactive scene without a problem on the tested route. The IDs below belong to the December 4 inventory. [Filenames, hashes and per-archive evidence](../../var/acceptance/test-20261204/results.csv)

| Archive label | Tested | Failed to open | Stopped before play | Display issue in a playable session | Early play without an observed issue |
| --- | ---: | ---: | ---: | ---: | ---: |
| KTF | 10 | 0 | 2 | 2 | 6 |
| SKT | 6 | 1 | 0 | 2 | 3 |
| **Total** | **16** | **1** | **2** | **4** | **9** |

## Runtime repairs

The initial findings below are retained for comparison. Each repaired display was checked in the ordinary CLI session and the embedded browser player with the handset left on automatic.

| ID | Cause, change and verification |
| --- | --- |
| S04 | Detection now recognizes a DAF paired with its MOB install record. The Clet checks that a kernel allocation's payload starts four bytes after its handle. With the SKT memory layout and touch events restored, both launches reached town, selected a rod and bait, cast and received the fishing result. The menu's optional network error can be dismissed. A quick load resumed the same frame and accepted another input. [First cast](../../var/acceptance/repair-1204/s04/fishing/26.png) · [Result](../../var/acceptance/repair-1204/s04/fishing/28.png) · [Relaunch](../../var/acceptance/repair-1204/s04/fishing-second/34.png) · [Browser equipment selection](../../var/acceptance/repair-1204/browser-menu/S04/20.png) |
| K03 | The guest scrolls text up from below a 176×204 playfield on its 176×220 LCD. Each redraw clears the playfield, leaving glyphs that escaped into the bottom 16 rows. This client now receives a screen Graphics clipped to the drawable height it uses. The corresponding heights on 160- and 320-row handsets are 146 and 296. Other tested heights use their full area. Across both 38-frame launches, all 204 playfield rows stayed pixel-identical to baseline and all 16 reserved rows stayed clear. The same comparison passed at 128×160. [Pixel comparison](../../var/acceptance/repair-1204/core/card-comparison.json) · [Card battle](../../var/acceptance/repair-1204/core/viewport/K03/second/113.png) · [Browser](../../var/acceptance/repair-1204/browser-implicit/K03/15.png) |
| K04 | The guest permits offline play after four failed enrollment attempts. Restart once after installation, accept enrollment, then accept three retries. Decline the optional balance lookup to enter the main menu. Two clean installs and Chromium reached the story. The following launch reached Continue without a network request. The original runtime already supports this path. [Browser route](../../var/acceptance/repair-1204/k04/browser-play/result.json) · [Story](../../var/acceptance/repair-1204/k04/browser-play/11-next-dialogue.png) · [Gameplay menu](../../var/acceptance/repair-1204/k04/controls-shots/chosen.png) |
| K05 | The white screen hid a required-download dialog and the guest's failed-connection form. The dialog waits for a choice. Cancel exits with zero connection attempts. Accept shows the retry form, Yes repeats the guest request, and No exits. Leaving the browser page and returning during consent restored the same dialog and the same working retry choices. The client tests for seven additional assets, `imgFSB0.msr` through `imgFSB6.msr`. These files are absent from the supplied archive. A search of local games, imports and saves found no copy, and the owner confirmed there is no separate backup. Gameplay stops at the download requirement. [Consent](../../var/acceptance/repair-1204/k05/final-accept/modal.png) · [Browser consent](../../var/acceptance/repair-1204/browser-final/K05/04.png) · [Browser retry](../../var/acceptance/repair-1204/browser-final/K05/10.png) · [Reconnect route](../../var/acceptance/repair-1204/browser-lifecycle/K05/result.json) · [Local inventory](../../var/acceptance/repair-1204/k05/search.log) |
| K09 | The applet requests its text with BREW shell slot 0x44. The service now reads type-1 strings from the BAR into the caller's bounded AECHAR buffer. Its module selects the existing 120×160 handset. Both automatic launches drew the Korean menu, confirmation and field dialogue at matching positions. [Confirmation](../../var/acceptance/repair-1204/k09/default-first/11.png) · [Field dialogue](../../var/acceptance/repair-1204/k09/default-second/124.png) · [Browser](../../var/acceptance/repair-1204/browser-implicit/K09/12.png) |
| S03 | The class set selects a 128×160 handset when neither the host nor the package provides a size. The snowy first mission, units and dialogue were visible on both launches. [First mission](../../var/acceptance/repair-1204/core/handset/S03/first/234.png) · [Relaunch](../../var/acceptance/repair-1204/core/handset/S03/second/440.png) |
| S06 | The same 128×160 default brings the settings icons, training list and cost onto one panel. The automatic browser training selector matches the explicit 128×160 control pixel for pixel. Selecting training on each CLI launch produced the game's duplicate-skill response. [Training selector](../../var/acceptance/repair-1204/browser-implicit/S06/18.png) · [Relaunch response](../../var/acceptance/repair-1204/core/handset/S06/second/197.png) |

The other nine titles also completed their original input routes on the repaired build, on both an empty save and a relaunch. [First-launch frames](../../var/acceptance/repair-1204/core/other-first.jpg) · [Relaunch frames](../../var/acceptance/repair-1204/core/other-second.jpg) · [Restored last port](../../var/acceptance/repair-1204/core/other-port/K01/second/14.png)

The uncached acceptance suite classified all 16 archives and recorded zero failures across 12 stages. The automatic interaction probes skip three moving screens, and JAR-only probes skip native packages. The gameplay checks above use actual inputs and inspected frames. [Acceptance results and skip reasons](../../var/acceptance/repair-1204/release-ladder/2026-12-04.md)

The SKT allocation change was also replayed on 20 earlier native archives, each started twice with an independent save root per build. All 40 final frames reached the same scenes before and after the change. Thirty-eight were pixel-identical. In each launch of the remaining archive, only two pixels in the top row changed. An existing SKT quick save restored to the same frame and responded identically to the next key. All 36 comparison frames from the 18 earlier KTF archives that import both the dialog class and its modal method were pixel-identical at the end of the same short route. These checks cover the sampled inputs. [SKT comparison](../../var/acceptance/repair-1204/native-regression/comparison.json) · [Earlier checkpoint](../../var/acceptance/repair-1204/s04/legacy-quick/new.jsonl) · [KTF comparison](../../var/acceptance/repair-1204/modal-regression/comparison.json)

Release and debug tests, the internal Go race suite and `go vet ./...` passed from a source-only snapshot of the working tree. The release test run includes 599 web client tests. [Gate results](../../var/acceptance/repair-1204/gates/release-check/results.json)

## Save compatibility and regression checks

All 15 archives that could produce a quick save on the preceding main build
restored on the updated build. The sixteenth archive first became runnable in
this change. The updated build also restored all 16 sets of slots made during
the initial repair. Ordinary save hashes matched across restoration and
immediate recapture. Chromium restored the same older KTF slot through the
player's quick-load key. [Slot comparisons](../../var/acceptance/pr300-fixes/verified-nwxicmi1/checkpoint-matrix.json) · [Browser result](../../var/acceptance/pr300-fixes/verified-nwxicmi1/browser/fixed/result.json)

Across 21 installed SKT Clets, fresh captures loaded in both directions and
29 ordinary save files matched. Six heaps made by the intermediate build still
contained short live allocations. Their version 4 captures resumed while the
older executable could still load its own version 3 file. In all six cases the
older executable then saved new progress, the upgrade restored that progress,
and the next compatible save retired the compact slot. [Clet comparisons](../../var/acceptance/pr300-review/clet-fixed/matrix-final.json) · [Downgrade and re-upgrade](../../var/acceptance/pr300-review/clet-fixed/slot-witness.json)

The KTF dialog tests cover saving in `pauseApp` before shutdown, worker and
timer progress, a card key released under the dialog and a dialog confirmation
key held across quick load. K03 matched a fresh execution pixel for pixel across
36 frames from restoration through battle. A BREW applet restored all seven
menu captions, and the six ordinary files produced across 23 BREW applets
matched their earlier hashes. [Dialog tests](../../var/acceptance/pr300-fixes/modal-tests.log) · [K03 frame comparison](../../var/acceptance/pr300-review/K03-viewport/fixed-pixels.json) · [BREW comparison](../../var/acceptance/pr300-review/brew-fixed-corpus/summary.json)

## Blockers

| ID | Reproduction and result |
| --- | --- |
| S04 | Both launches stopped before the first frame. The picker listed the archive, then the PWA returned the same startup error. The outer ZIP passed its CRC check. It carries a DAF payload, a MOB descriptor declaring `application/x-wipi-app`, a WMR file and a JSON record. Detection returned `no-marker` for this package layout. [Archive check](../../var/acceptance/test-20261204/archive-check.json) · [CLI error](../../var/acceptance/test-20261204/paired/S04/first/stderr.log) · [Browser session](../../var/acceptance/test-20261204/chromium/S04/result.json) |
| K04 | The first launch wrote installation data, asked for a restart and exited on a key. The next launch requested a server-issued certificate. Accepting produced an authentication failure. Selecting retry produced the same message. Declining closed the game. The release diagnostic counted two refused connections. [Restart notice](../../var/acceptance/test-20261204/paired/K04/first/02.png) · [Enrollment](../../var/acceptance/test-20261204/live/K04/0086.png) · [Retry result](../../var/acceptance/test-20261204/live/K04/0098.png) · [Relaunch diagnostic](../../var/acceptance/test-20261204/platform/K04/relaunch/diag.json) |
| K05 | Pressing OK at the publisher logo left all 38,720 pixels of the 176 × 220 display the same near-white color. A no-input run still showed the logo at tick 2,600 before a soft key produced the same blank screen. An extended run with directional, numeric and confirm inputs was still blank at tick 10,540. Chromium reproduced it. A separate 8,464-tick platform run recorded 8,463 LCD flushes, a refused `BillSocket` request and a `SchemeNotFoundException`. The causal link between the refusal and the blank screen remains unverified. [Logo](../../var/acceptance/test-20261204/live/K05/0027.png) · [Tick 10,540](../../var/acceptance/test-20261204/live/K05/0020.png) · [Browser](../../var/acceptance/test-20261204/browser-targeted/K05/08.png) · [Diagnostic](../../var/acceptance/test-20261204/controls/K05-stock/diag.json) |

## Display issues

| ID | Automatic handset | Control or play result |
| --- | --- | --- |
| K09 | The 240 × 320 title draws in separate regions around a white block. Menu rows and a field dialogue box have empty interiors. | 128 × 160 improves the title layout. Both sizes still showed empty dialogue after 1,500 additional ticks on the field. [Default title](../../var/acceptance/test-20261204/controls/K09-stock/02.png) · [Compact title](../../var/acceptance/test-20261204/controls/K09-128/02.png) · [Default dialogue](../../var/acceptance/test-20261204/dialogue/stock/128.png) · [Compact dialogue](../../var/acceptance/test-20261204/dialogue/128x160/128.png) |
| S03 | The 240 × 320 title and mission draw in the left 160 columns. The other 80 remain black. | Advanced through the first mission dialogue and opened the tactical map. At 128 × 160 the browser prologue occupies the available width. [Mission and minimap](../../var/acceptance/test-20261204/live/S03/0627.png) · [Default prologue](../../var/acceptance/test-20261204/browser-targeted/S03/05.png) · [Compact prologue](../../var/acceptance/test-20261204/browser-128/S03/05.png) |
| S06 | At 240 × 320 the terrain, icons and character panel are separated across the display. Parts of the background remain blank in the schedule screen. | The training selector accepts input. The same selector and its artwork sit together at 128 × 160. [Default schedule](../../var/acceptance/test-20261204/browser-targeted/S06/18.png) · [Compact schedule](../../var/acceptance/test-20261204/browser-128/S06/18.png) |
| K03 | A white strip with scattered black pixels appears at the bottom of the opening story and persists into the card battle. The PWA also shows it. | Numeric 1 starts a new game. Selecting and playing a card changes the field. The origin of the strip has not been established. [Story](../../var/acceptance/test-20261204/live/K03/0038.png) · [Card battle](../../var/acceptance/test-20261204/play/K03/first/113.png) · [Browser](../../var/acceptance/test-20261204/browser-targeted/K03/15.png) |

The browser size comparisons used the screen setting before launch and a fresh save root for each run. [Side-by-side browser captures](../../var/acceptance/test-20261204/display-comparison.png)

The PWA text-input control reported no active field on K05's blank screen or K09's empty yellow prompt. [K05 editor check](../../var/acceptance/test-20261204/browser-field/K05/result.json) · [K09 editor check](../../var/acceptance/test-20261204/browser-field/K09/result.json)

## Other play observations

| ID | Milestone |
| --- | --- |
| K01 | Departed the harbor and moved the ship. On relaunch, choosing the last port restored the harbor. The other Continue choice reported an empty last-position slot. [Ship at sea](../../var/acceptance/test-20261204/live/K01/0563.png) · [Restored port](../../var/acceptance/test-20261204/port/K01/second/14.png) |
| K02 | Consecutive attack inputs advanced the combat tutorial and filled three combo markers. [First marker](../../var/acceptance/test-20261204/play/K02/first/54.png) · [Three markers](../../var/acceptance/test-20261204/play/K02/second/60.png) |
| K06 | Entered the first fight, moved and swung the sword. [Attack](../../var/acceptance/test-20261204/live/K06/0095.png) |
| K07 | Advanced the in-game day and opened the character status panel. [Opening day](../../var/acceptance/test-20261204/live/K07/0080.png) · [Next day](../../var/acceptance/test-20261204/play/K07/second/417.png) |
| K08 | Advanced the briefing and entered the scrolling shooter. The ship and projectiles are visible on both launches. [First flight](../../var/acceptance/test-20261204/play/K08/first/548.png) · [Relaunch](../../var/acceptance/test-20261204/play/K08/second/548.png) |
| K10 | Advanced the opening dialogue and moved the character along the snowy street. [Before movement](../../var/acceptance/test-20261204/live/K10/0068.png) · [After movement](../../var/acceptance/test-20261204/play/K10/second/80.png) |
| S01 | Used 0 to skip the opening, moved on the field and reached a conversation with another character. [Field](../../var/acceptance/test-20261204/live/S01/0053.png) · [Conversation](../../var/acceptance/test-20261204/play/S01/second/68.png) |
| S02 | Entered the tennis tutorial and moved the player across the court. [Left position](../../var/acceptance/test-20261204/live/S02/0032.png) · [Right position](../../var/acceptance/test-20261204/live/S02/0035.png) |
| S05 | Confirmed the new tournament with the hash key and served in a match. [Serve](../../var/acceptance/test-20261204/live/S05/0082.png) · [Ball in play](../../var/acceptance/test-20261204/play/S05/second/85.png) |

## Test scope

The release CLI and embedded PWA server were built from the working tree at `9ba31fdd` with Go 1.27.4 on darwin/arm64 and cgo disabled. The acceptance build ID was `9ba31fddca78089b7cf3edec8370263b2a512c8c+fc634fe551af9392`. Each ZIP passed an outer CRC check and had a distinct SHA-256 digest. [Manifest](../../var/acceptance/test-20261204/manifest.json) · [Acceptance record](../../var/acceptance/test-20261204/ladder/2026-12-04.ndjson)

Each of the 16 archives had its own empty save root and the automatic handset. The second shared-session launch inherited exactly the files and hashes from the first. The final frames were inspected for all 30 launches that drew one. The remaining two attempts were the S04 startup refusals. Chromium 153 independently attempted all 16 through the game picker at normal speed. Focused routes exercised numeric choices, direction keys, retries and size changes. Later levels, full-game completion and audio fidelity remain unverified. [Initial input sequence](../../var/acceptance/test-20261204/paired/options.json) · [Archive results and session links](../../var/acceptance/test-20261204/results.csv)

The uncached acceptance run exercised 12 KTF and SKT stages. The KTF Java probes skip K09's earlier package. Three automatic input checks skipped moving screens, and the SKT JAR sound probe skipped S02's native package. Their interactive results above come from actual sessions. [Stage results and skip reasons](../../var/acceptance/test-20261204/ladder/2026-12-04.md)
