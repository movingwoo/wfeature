# TEST archive playability and work plan, 2026-12-01

## Repair results

The follow-up at `b67250f` retested the 36 archives that stopped at
startup, on input, before drawing or at a service prompt. Each used the
original ZIP, the implicit handset and its own empty save directory. The
second launch used exactly the files left by the first. Of those 36,
33 reached interactive play on both launches (15 KTF, 3 LGT and 15 SKT).

Three KTF revisions still needed data absent from the installations.
K01 required an opponent's team data. K34 and K36 lacked the records issued
at enrollment. The retest covered early play and left the separate waiting
and unexplored routes in the survey below open. Per-archive evidence stays
in the local `var/acceptance/repair-1201/` directory.

## Initial survey

Of 94 distinct archives, 22 returned a startup error on both launches, eight reached a runtime or input fault, one ended before drawing, and five refused the tested play path at a service prompt. Four more stayed on a loading or network screen through an extended wait. A playable scene was observed in 36. For the remaining 18, the tested route reached a menu, tutorial or story without establishing player control over the first play objective.

| Archive label | Files | Startup error | Runtime or input fault | Early exit | Service refusal | Waiting | Play seen | Route still open |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| KTF | 40 | 10 | 6 | 0 | 2 | 1 | 15 | 6 |
| LGT | 22 | 2 | 0 | 0 | 1 | 3 | 7 | 9 |
| SKT | 32 | 10 | 2 | 1 | 2 | 0 | 14 | 3 |
| **Total** | **94** | **22** | **8** | **1** | **5** | **4** | **36** | **18** |

The local ledger maps every dated ID to its filename, SHA-256 prefix, cold and relaunch evidence, browser result and most informative frame or error. Package refusals are included in the startup column. A recorded fault applies to the action that triggered it. Full-game completion and sound fidelity remain unverified. [Per-archive ledger](../../var/acceptance/test-20261201/results.md) · [Full archive hashes](../../var/acceptance/test-20261201/manifest.json)

## First repairs

Start with the four SKT MIDlets calling the same missing public method. Each row below can be tested and delivered independently. Reaching a later failure should move that archive's recorded stopping point.

| Order | Archives | Reproduced failure | Work and acceptance |
| --- | --- | --- | --- |
| 1 | S10, S22, S23, S32 | All four call MIDP `javax/microedition/lcdui/Display.numColors()I` in `startApp`. Method resolution fails before a frame. | Implement the MIDP display capability in the shared Java API. Exercise a repository-authored MIDlet, then take each of the four past startup to its first interactive scene. |
| 2 | K10, K13, K14, K18 | BREW platform slot `0x30` asks for the current application before the host has recorded one. | Trace the order of shell construction, application creation and lookup in the BREW launcher. Add a fixture for the observed order. All four must draw and take input. K15 and K16 are working BREW controls. |
| 3 | K27, K28 | Confirming at the title ends the guest thread in WIPI `Clip(String, byte[])`. The constructor rejects its data-or-length argument. Both display variants passed the interactive ladder. | Trace the AOT argument and resource at the constructor, then exercise the actual operand with an authored fixture. Enter a round from both title screens and check the clip path and key input. |
| 4 | S01, S02 | Both SKT native revisions reject a data relocation at `0x1f4`, exactly the end of a 500-byte region. | Validate the region and relocation-table layout against both packages and a working native control. Add boundary fixtures. A supported layout must yield a bounded relocation and a playable scene. If the records are malformed, document the specific defect and retain the rejection. |
| 5 | S13, S18, S15, S17 | Root 2 functions 14 and 15 stop two Clets at entry. Media root 7 function 20 stops a third at entry. Root 7 function 11 stops S17 in a timer after the bookshelf appears, at tick 713 on the paired route. | Identify each function from its caller, arguments, result use and the WIPI specification. Add the verified adapter in the SKT Clet tables. Exercise each entry call and the later timer route, including callback delivery for any media operation. [SKT table layout](../skt-native.md#calling-the-platform) · [WIPI specification](https://mirusu400.github.io/wipi-wiki/llms-full.txt) |

## Other reproducible runtime failures

| Archives | Evidence | Next check and completion condition |
| --- | --- | --- |
| K01, K39 | K01 exhausts the 200,000,000-instruction budget at application entry. K39 exhausts it in a frame at `0x110bb5` after menu input. | Inspect the wait or loop separately at each boundary. Keep the instruction guard and show the first usable screen for K01 and a completed menu action for K39. |
| K05, K26, K32 | A null guest read stops K05 at entry (`0x1176f0`). K26 and K32 draw, then FIRE faults at `0x10a0e8` and `0x121536`. Chromium reported both key errors. | Trace the object or interface returned before each read. Reproduce initialization and key dispatch with separate fixtures. Confirm that FIRE enters the selected activity on both input cases. |
| K22, K40 | K22 throws an uncaught `NullPointerException` in AOT `LoadInfo()Z` during startup. K40 fails later in paint resolving `java/lang/Float.<init>(F)V`. | Identify K22's missing input or object on an empty save. Exercise K40's boxed-float constructor through the AOT dispatch path. Verify startup for K22 and a completed repaint after input for K40. |
| L22, S16 | L22 lacks the LGT Java `ShellComponent.<init>()V` call. S16 cannot resolve `org/kwis/msp/lwc/AnnunciatorComponent` at SKT startup. | Exercise the required widget lifecycle on each platform. Check a visible transition and key handling through the created component. |
| S05, S11 | S05's fresh start waits on the game-start screen while paint reports `NumberFormatException` parsing two NUL bytes. Its MIDlet remains active. S11 reaches the destroyed state on tick 1, with zero lit pixels on both launches. | For S05, trace the value passed to `Integer.parseInt` on new-game and existing-slot routes. For S11, capture the guest's first ending decision. Require a visible first play action, or establish the precise guest refusal. |

## Package disposition

| Archive | What the supplied bytes establish | Work |
| --- | --- | --- |
| K19 | A nested JAR entry escapes its archive root. The existing path check rejects it. | Retain confinement. Recheck using a structurally valid, independently supplied copy. |
| K23 | The descriptor requires `0102D3AB.jar`. The sole packaged JAR is `00000000.jar`. | Compare a matching capture or establish the inner JAR's identity before considering a revision-specific mapping. |
| K38 | The ZIP contains a BREW module, resources and signature, with no MIF. Detection reports `no-marker`. | Determine whether the installation metadata is missing or an alternate package supplies it elsewhere. |
| L16 | The outer JAD and inner JAR identify CLDC 1.0 / MIDP 1.0 and an ez-java download. There is no LGT `app_info`. | Use this sample for the existing ez-java scope decision. A future implementation needs detection, lifecycle and input fixtures for that format. |

## Service refusals and extended waits

| Archives | Observed route | Follow-up |
| --- | --- | --- |
| K34, K36 | Both request one installation restart. On K34, declining the certificate returns to the main menu, where Game Start requests it again. Accepting reports a network failure. K36 returns to the title on refusal and reports authentication error 4000 on the connection path. | Replay each visible branch with the default handset and ordinary saves. Compare the request and expected reply with the documented offline compatibility contracts. |
| L17, S20, S27 | L17 retries a failed connection. Declining reports that a certificate is required and offers to quit. S20 displays authentication failure and exits on confirmation. S27 displays an unauthorized-content message and ends at tick 1. | Identify each title's local prerequisite or service dependency and record the expected offline outcome. Keep an explicit refusal distinct from a runtime fault. |
| K24, L02, L20, L21 | K24's New Game still shows an hourglass at tick 16,609. L02 still says it is authenticating at tick 5,825. L20 and L21 still show network progress at tick 6,900 after consent. The last three each received 5,000 additional ticks without input. | Trace the pending request, timer and completion or failure callback at the last responsive screen. These are bounded observations. A permanent hang and a shared root cause remain unproven. |

L08 provides a control for service investigations. One choice displayed authentication failure. Accepting the prompts reached character selection and a field conversation. L11 progressed past its apparent authentication wait to its game hub. L14 entered its tutorial after choosing to continue without server save recovery. Check the documented offline behavior and existing revision rules when replaying these choices. [Offline network policy](../network.md) · [Compatibility registry](../platform-compatibility.md)

## Route verification

The remaining 18 have a specific next play objective. Use their existing command transcripts and last frames to continue from the relevant choice.

| Archives | Next milestone |
| --- | --- |
| K03, K06, K08, K31, L06, L07, L13, L19, S31 | Leave the opening scene and demonstrate movement, a battle action or another player-controlled state change. For K03, check the castle input separately from the help page. |
| K35, K37, S24, S26 | Complete the numbered dialogue choice, character/mode setup or story branch and capture its visible consequence. K37's apparently empty panel advances with number keys. |
| L01, L10, L11, L14, L15 | Complete a pitch, an unlocked minigame or a song. L15 accepts a keypad name and `#` confirms it. An empty recent-game slot, a locked item and a server-recovery prompt all have other choices. |

For each repair, compare both launches on the original archive hash and implicit handset. Capture the first real action and its effect through the PWA. Where the game exposes ordinary saves, save, close and load that progress in a new session. Add the platform fixture at the failing boundary and rerun the scoped acceptance ladder. Java execution changes also need the Java fixture, Go unit test and J2ME integration path specified in the project rules.

## Test record

- The run used the post-pull working tree at `8c79809`, including its existing LGT changes, on darwin/arm64 with Go 1.27.4. The acceptance build identity was `8c798092acf9246dd337b4e4ae6a8308951b9d1e+ad45400b53c5360c`. Both the CLI and embedded PWA server were freshly built in release profile with cgo disabled.
- The 94 ZIPs had 94 different SHA-256 hashes. Detection claimed 39 KTF, 21 LGT and 32 SKT. K38 and L16 account for the two unclaimed packages. All 15 ladder stages ran with caching disabled. The KTF ladder skips 14 earlier packages. All 14 also received the paired shared-session test. [Ladder and stage counts](../../var/acceptance/test-20261201/ladder/2026-12-01.md)
- Each of the 188 shared-session launches used stock settings. The first root was empty for every archive. All 94 second launches inherited exactly the files and hashes left by the first. The route requested 180 initial ticks, then confirmation, soft, numeric and direction keys with three-tick holds. The full uninterrupted route takes 825 ticks. Each pass yielded a final frame for 71 archives, and each frame was inspected. The other 23 comprised 22 startup errors and one guest exit before a visible frame. [Paired route](../../var/acceptance/test-20261201/paired/options.json)
- Chromium exercised the picker and embedded client on all 94 archives at normal speed. K26 and K32 displayed input errors that interrupted further keypad taps. Seven first launches requested installation or optimization followed by restart (K34, K36, L05, L07, L08, L13, L14). Four additional Chromium runs used copies of the paired ordinary saves. The stock K34 relaunch hit its 105-second wall deadline. A 260-second CLI attempt also timed out and a shorter targeted route completed. Chromium independently reproduced the certificate choices.
- Exploratory routes for K09, K34, L01, L05, L07, L19 and S30 reached their 200-second wall deadline. Their assessments use the frames seen before the cutoff or a separate, completed input sequence. [Exploratory route log](../../var/acceptance/test-20261201/routes.log)
- In this checkout, direct `make test` encountered three pre-existing Go build/setup failures under ignored `build/perf-active-295`. The same project's source files, including working-tree edits, were copied to an isolated directory without ignored build outputs. There `make test` passed the Go suite and all 599 web tests. [Checkout log](../../var/acceptance/test-20261201/test.log) · [Isolated source log](../../var/acceptance/test-20261201/test-source.log)

To repeat the ladder against the same directory, choose a new evidence directory for the run.

```sh
make acceptance ARGS="-games var/games/TEST -cache=false -since= -out var/acceptance/test-repeat"
```

The local ledger retains the exact shared-session commands, their replies, screen captures and save manifests. The browser and emulator sessions used separate save roots. Archive files and player saves stayed in place.
