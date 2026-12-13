# TEST archive QA, 2026-12-12

All eight archives reached interactive play after the [runtime repairs](#runtime-repairs).
K04 still requests one restart on a new installation. The IDs below refer to this batch only.
[Original filenames, SHA-256 hashes and results](../../var/acceptance/test-20261212/results.csv)

## Runtime repairs

Each archive started on the automatic handset with a separate empty save root.
The second process received exactly the files the first left behind. The
archive hashes matched the original inventory. K01, K02 and K03 reproduced
their original final frames on both launches, including K03's saved location.
[All 16 final frames](../../var/acceptance/repair-1212/sheets/final.png) ·
[Save and frame checks](../../var/acceptance/repair-1212/audit.json) ·
[Input sequences](../../var/acceptance/repair-1212/final.json)

The uncached [acceptance comparison](../../var/acceptance/repair-1212/verified/2026-12-12.md)
moved S01 from a boot failure through the interactive probe. No probe regressed.
K05 still falls outside the JAR probe and K01 still animates too much to score
automatically. The shared session exercised both. Chromium exercised the five
changed revisions with the embedded release server and again with
[their saved data](../../var/acceptance/repair-1212/sheets/returns.png).
These routes cover early play. Full completion, physical devices and sound
quality remain unverified.

### Word script play

S01 uses scalar 83 as a slot index. Its empty value is `-1`. The script skips
one update for that value but still reads bank 160 at `0x71da` and later reads
and writes parallel arrays during character selection. The registered image
resolves only this subscript and value in banks 160–194 to word 9 of the
preceding ten-word bank. Both bank sizes must match. Other direct symbol
references still check their declared extents.

After the first frame, the script reads the volume through `0x8a` and passes
it to `0x8b`. The renderer treats unused external palette selectors such as
`248` as transparent, just as it does for embedded palettes. An effect with
its own colors supplies a zero address containing type zero to `0x2d`.
That leaves the override unchanged. Movement uses [backup scrolling](../sgs-scroll.md#version-4)
before the guest repaints the exposed edge. Its masks at 240×320 leave a
176×180 playfield, now the automatic display for this image.

The key callback at `0x1f88` overwrites the current key with `255` on release.
A short tap could disappear between 120 ms polls. This revision keeps the most
recent press visible until timer zero runs once, then delivers any pending
release. The optional checkpoint field preserves this across a quick load.
One-tick taps reached a match on both launches. All three selectable characters
reached normal and practice play.
[Short taps in Chromium](../../var/acceptance/repair-1212/browser-tap/S01/23.png) ·
[Six play routes](../../var/acceptance/repair-1212/sheets/stagefinal.png)

### Offline dial

K04's first installation still writes `firs.dat` and exits on confirmation.
On the next launch its dial callback ignores the error and attempts to open
a socket. After 45 seconds the timeout branch at `0x133a68` skips the request
reset at `0x133a3a`. Each subsequent frame closes the connection again and
replaces the notice.

For this client digest, `MC_netConnect` returns `M_E_ERROR` immediately
and queues no callback. The guest already handles this result at `0x134072`.
It clears its request, closes once and writes the same `acon.sav` bytes as
the timeout path. No server, archive edit or fabricated save is involved.
The second launch proceeds from the [notice](../../var/acceptance/repair-1212/browser-play/K04/09.png)
to the [menu](../../var/acceptance/repair-1212/browser-play/K04/12.png) and
[story](../../var/acceptance/repair-1212/browser-play/K04/50.png).

### Fixed displays

S02 creates a 176-pixel canvas and centers its graphics against 178 rows.
The offsets at 240×320 were (32, 71), while the clip ended at the original
canvas edge. The automatic display now fits the [whole dashboard](../../var/acceptance/repair-1212/browser-play/S02/20.png).
K05 uses the existing 120×160 BREW handset. Its [road and status strip](../../var/acceptance/repair-1212/browser-play/K05/27.png)
fit after accepting a delivery. Explicit host dimensions still take priority.

### Keypad entry

K06 focuses a text box subclass and reads its string during paint without
forwarding keypad events. For this revision only, a single focused box read
on the current top card's last completed paint receives keypad edits. The
older field retained for Host text input cannot capture keys after confirmation.
Tapping 2 and 3 entered [two letters](../../var/acceptance/repair-1212/browser-play/K06/07.png).
OK confirmed the name and `#` accepted the stats. Both the
[keypad](../../var/acceptance/repair-1212/browser-play/K06/36.png) and the
[Host editor](../../var/acceptance/repair-1212/browser-match/K06/30.png)
reached practice.

### Restoring earlier checkpoints

An earlier quick save can contain the state that caused the original fault.
The following changes apply only to registered revisions. They run on the
restored session and leave the slot and ordinary saves in place.

- **K06.** Save at the name prompt, load, then press 2 and 3. The field used
  to receive only the second key if the first arrived before the next paint.
  The heap now records the current card's focused text box by reference.
  An empty binding records a paint with no target. For a slot without that
  binding, a keypad edit that arrives first requests one paint to identify
  the field. A field left focused after confirmation cannot claim the key.
  Chromium accepted both letters in ten trials with an older slot and ten
  with a new one, including immediate input.
- **K04.** An older slot can resume after the dial call, so changing the
  return value on a new call cannot release it. In this module, operation
  31 with mode 3, request 1, a refused socket and no failure flag identifies
  the wait. While busy, restore the failure flag that the call site sets at
  `0x134072` and let the guest handle it. After timeout the guest has already
  closed the socket and shown the notice. Clear only the outstanding request
  that `0x133a68` skipped. Both slots reached the menu after confirmation.
- **S02.** On automatic load from 240×320, the Canvas's cached translation
  changes from (32, 71) to (0, 0) and its cached clipping height from 222 to
  178. The drawing, queued and presented frames stay separate. The first
  regular repaint fills pixels that the old clip never drew.
- **K05.** The applet retains its old drawing origin. Keeping the full saved
  surface and presenting its centered 120×160 area preserves later blits and
  repeated loads. Changing the surface size alone displaced the next frame.
  Both display corrections leave a manually selected handset alone.

### Local regression tests

Each variable names the absolute path to one local archive. Set the variables
for the archives on hand, then run the tests without the Go test cache.

```sh
go test -count=1 ./internal/platform/ktf \
  -run '^TestLocal(ImmediateDialError|PendingDialCheckpoint|DrawnTextBoxKeys)$'
go test -count=1 ./internal/platform/skt -run '^TestLocalFixedHandset$'
go test -count=1 ./internal/session -run '^TestLocal(WideScriptSlots|AutomaticCheckpointScreen)$'
go test -count=1 ./internal/session -run '^TestLocalKTFNativeAutomaticScreen$/^120x160$'
```

| ID | Variable | Test |
| --- | --- | --- |
| S01 | `WFEATURE_SKT_WIDE_SLOTS` | `internal/session.TestLocalWideScriptSlots` |
| K04 | `WFEATURE_KTF_OFFLINE_CLIENT` | `internal/platform/ktf.TestLocalImmediateDialError`, `TestLocalPendingDialCheckpoint` |
| S02 | `WFEATURE_SKT_FIXED_HANDSET` | `internal/platform/skt.TestLocalFixedHandset`, `internal/session.TestLocalAutomaticCheckpointScreen` |
| K05 | `WFEATURE_KTF_NATIVE_120_SCREEN` | `internal/session.TestLocalKTFNativeAutomaticScreen/120x160` |
| K05 | `WFEATURE_KTF_CENTERED_HANDSET` | `internal/session.TestLocalAutomaticCheckpointScreen` |
| K06 | `WFEATURE_KTF_FOCUSED_KEYPAD` | `internal/platform/ktf.TestLocalDrawnTextBoxKeys` |

## Original observations

Seven of eight archives initially reached interactive play. S01 stopped before
its first frame. K04 required an extra restart after authentication. S02 cropped
the dashboard and K05 left large borders on the automatic handset.

### Startup and progress

| ID | Reproduction | Evidence |
| --- | --- | --- |
| S01 | Start the SGS v4 archive. Before any input or picture, the runtime reports `SGS v4 opcode 0x72 at 0x71da: symbol 160 index -1 outside declared extent`. Both CLI launches and both browser sessions stopped here. A separate 128×160 run gave the same error. | [First launch](../../var/acceptance/test-20261212/diagnostic/S01/first/error.log) · [Second launch](../../var/acceptance/test-20261212/diagnostic/S01/second/error.log) · [Browser](../../var/acceptance/test-20261212/chromium/S01/page-error.png) · [128×160](../../var/acceptance/test-20261212/routes/size-128x160/S01/first/summary.json) |
| K04 | On first launch, confirm the restart request. The guest writes `firs.dat` and calls `MC_knlExit`. On the second launch, confirm the notices and wait for the authentication success message. The guest writes `acon.sav`. The message stayed up for over 100 seconds despite OK presses. In a separate run, using Restart and starting the same archive again opened the menu. Story mode reached the town tutorial. | [First exit](../../var/acceptance/test-20261212/diagnostic/K04/first/summary.json) · [Second launch files](../../var/acceptance/test-20261212/diagnostic/K04/second/process.json) · [Success message](../../var/acceptance/test-20261212/browser-auth-wait/K04/11.png) · [After 101 seconds](../../var/acceptance/test-20261212/browser-auth-wait/K04/37.png) · [Three launches](../../var/acceptance/test-20261212/browser-cycle/K04/result.json) · [Town](../../var/acceptance/test-20261212/browser-cycle/K04/57.png) |

### Automatic display

| ID | Observation | Browser setting tested |
| --- | --- | --- |
| S02 | At 240×320, the opening logo and white background remain around the cab. Only a 144×151 region changes between the title and driving frames. The right gauge and the bottom of the dashboard are cut off on both launches. | At 176×220 the gauges and distance counter are visible. The speed increased with the up key. [Automatic](../../var/acceptance/test-20261212/routes/play/S02/second/47.png) · [176×220](../../var/acceptance/test-20261212/browser-mid-drive/S02/20.png) |
| K05 | The BREW street map occupies just 120×115 pixels on the 240×320 screen. Accepted a delivery and returned to the road. | At 128×160 the borders shrink. All 36 frames matched the center crop of the automatic run. [Automatic](../../var/acceptance/test-20261212/routes/play/K05/first/102.png) · [128×160](../../var/acceptance/test-20261212/browser-small/K05/27.png) |

### Other play routes

| ID | Observed result |
| --- | --- |
| K01 | A 130 ms OK press advanced the animated title. Entered the first room, moved the magnifier and [examined a box](../../var/acceptance/test-20261212/browser-hold/K01/14.png). |
| K02 | Built the barracks in mission one and trained a unit. [Production on first launch](../../var/acceptance/test-20261212/routes/play/K02/first/54.png) · [Second launch](../../var/acceptance/test-20261212/routes/play/K02/second/54.png) |
| K03 | Selected New Game below Continue, moved through the village and saved to slot one. A new process restored the same location and accepted movement. [Save](../../var/acceptance/test-20261212/routes/play/K03/first/233.png) · [Restore](../../var/acceptance/test-20261212/routes/play/K03/second/14.png) · [Movement](../../var/acceptance/test-20261212/routes/play/K03/second/20.png) |
| K06 | Tapping 2 and 3 left the team name blank. The browser's Text Input dialog set the name. Confirmed it with OK and accepted team stats with `#`. The practice game ran on both launches. [Keypad](../../var/acceptance/test-20261212/browser-extended/K06/07.png) · [Text entry](../../var/acceptance/test-20261212/browser-extended/K06/08.png) · [Play](../../var/acceptance/test-20261212/browser-play/K06/35.png) · [Relaunch](../../var/acceptance/test-20261212/browser-game/K06/35.png) |

### Scope

The release CLI and embedded server came from the modified working tree at `c49a82df` on darwin/arm64 with Go 1.27.4 and cgo disabled. All six KTF and two SKT ZIPs had distinct hashes and passed outer CRC checks. Each automatic run started with an empty save root per archive. The next process used the preceding run's files, verified by hash. The review covered the final frames, errors, input and saves on the routes above. Chromium 153 exercised the picker and controls. Later stages, physical devices and sound quality were outside this check.

The uncached `make acceptance` sweep of `var/games/TEST` reported one boot failure, S01. It skipped the BREW package K05 and could not score K01's animated title for input. The shared session and browser covered both. [Acceptance report](../../var/acceptance/test-20261212/ladder/2026-12-12.md) · [Diagnostic frames](../../var/acceptance/test-20261212/sheets/diagfinal.png) · [Run checks](../../var/acceptance/test-20261212/audit.json)
