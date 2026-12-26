# Documentation

Start with the maintained references below. `history/` preserves call traces,
measurements, rejected approaches, and older implementation descriptions;
its claims apply to their recorded revision and may be superseded. The ignored
root `TODO.md` is the local work queue. The root `README.md` and `CHANGELOG.md`
are written in Korean for players; everything here is English. `images/` holds
the page screenshots the root `README.md` shows.

## Running and developing

| Document | Use it for |
| --- | --- |
| [Running](running.md) | [Personal server](running.md#the-local-server), [shared hosting](running.md#shared-hosting), [data and backups](running.md#where-the-data-lives), [release archives](running.md#the-release-archives) and [desktop updates](running.md#updating-a-desktop-installation). |
| [Mobile](mobile.md) | Android/iOS packaging and device limitations. |
| [CLI](cli.md) | Commands, flags, routes, scans, and diagnostic tools. |
| [Testing](testing.md) | Required gates, fixtures, acceptance, and evidence limits. |
| [PWA acceptance](pwa-acceptance.md) | The release-time browser route across a PWA upgrade, the device table, and what CI does not cover. |
| [Maintenance](maintenance.md) | [Local checks](maintenance.md#local-checks) with `make plan` and `make check`, open decisions, and documentation ownership. |

## Outside `docs/`

| Document | Use it for |
| --- | --- |
| [Web host](../web/README.md) | The page: keypad, settings, game controllers, fullscreen, text input, PWA, and `text.properties`, where all of its words are. |
| [mobile](../mobile/README.md) | The Android and iOS shells and their build scripts. |
| [packaging](../packaging/README.md) | What a release archive carries beside the server binary. |
| [Runtime data](../var/README.md) | The ignored `var/` layout: games, added games, saves, logs, reports. |
| [MIDP](../internal/api/midp/README.md), [WIPI Java](../internal/api/wipi/README.md) | How the Java class libraries are declared in Go. |
| [JVM](../internal/jvm/testdata/README.md), [LGT](../internal/platform/lgt/testdata/README.md), [SKT](../internal/platform/skt/testdata/README.md) fixtures | What each authored test fixture exercises. |
| [Third-party notices](../internal/licenses/THIRD-PARTY-NOTICES.md) | Every bundled component's licence, as shipped in each release. |

## Runtime references

| Document | Use it for |
| --- | --- |
| [Architecture](architecture.md) | Layers and packages, archive detection and bounds, profiles, checkpoints and save locks, and shared service contracts. |
| [Sessions](session.md) | Browser protocol, retention, input, frames, audio, and save integrity. |
| [JVM](jvm.md) | Java execution, class library, and semantic limits. |
| [ARM](armcore.md) | Instruction boundary, threads, memory, profiling, and backend conformance. |
| [KTF](ktf.md), [LGT](lgt.md), [SKT Java](skvm.md), [SKT native](skt-native.md) | Platform loading, behavior, and remaining limitations. |
| [SKT checkpoints](skt-checkpoints.md) | The SKT Java, SGS and native Clet quick save/load contract; KTF and LGT are in [architecture](architecture.md#quick-load-and-ordinary-saves) and their platform pages. |
| [LCDUI](lcdui.md), [native text input](native-text-input.md) | Screens, widgets, Host keyboard/IME, and input ownership. |
| [Rapid fire](rapid-fire.md) | The keypad's rapid-fire switch, its timing and measured cost. |
| [WIPI storage](wipi-storage.md) | The one contract KTF, LGT and SKT keep for WIPI files, directories, space and databases. |
| [RMS](rms.md) | MIDP record storage and layout. |
| [Audio](audio.md), [audio ownership](audio-ownership.md), [hqx](hqx.md) | Sound formats/timelines, clip ownership and output recovery, and image scaling. |
| [Network](network.md), [authentication](authentication.md) | Offline policy and recognized compatibility services. |
| [Code-revision compatibility](platform-compatibility.md) | Embedded exception registry and rendering evidence. |

## Subject histories

| Record | Contents |
| --- | --- |
| [TEST archive QA, 2026-12-23](history/testing.md#test-archive-qa-2026-12-23) | Eleven of twelve reached play after screen, SGS and timer corrections. One script exits during installation checks. |
| [TEST archive QA, 2026-12-12](history/test-corpus-2026-12-12.md) | Eight archives reached play after repairs to SGS execution and input, offline dialing, keypad editing and automatic screen selection. |
| [TEST archive QA, 2026-12-07](history/test-corpus-2026-12-07.md) | Five runtime repairs, first-launch and relaunch play, automatic handset corrections for BREW and an SKT map. |
| [TEST archive QA, 2026-12-04](history/test-corpus-2026-12-04.md) | Launch and first-play results for 16 archives, with repair evidence, offline retry instructions and browser handset comparisons. |
| [TEST archive QA, 2026-12-01](history/test-corpus-2026-12-01.md) | Initial survey of 94 archives and the follow-up on 36 blocked routes. Three required additional service data. |
| [KTF](history/ktf.md), [LGT](history/lgt.md), [SKT](history/skt.md) | Detailed layouts, original investigations, routes, compatibility follow-up, and the dated QA and new-archive records from 2026-09-19 on. |
| [ARM](history/armcore.md) | Interpreter optimizations, benchmarks, and profile evidence. |
| [Shared server performance](shared-host-performance.md) | Startup, active play, and parked games across accounts on an Apple M1. |
| [Guest execution and picture encoding](history/emulator-performance.md) | Input waits, JVM allocation, ARM and Thumb execution, and lossless frame traffic under shared play. |
| [Sessions](history/session.md) | Protocol and retention decisions, previous measurements, and the 2026-09-23 CPU saturation investigation. |
| [Testing](history/testing.md) | Detailed probe instructions, dated acceptance, runtime regressions, settling, WebKit observations, and the 2026-09-23 text input audit. |
| [Coverage](history/coverage.md) | The 2026-09-12 API audits and the 2026-11-05 cross-platform parity fill; not a current missing-feature queue. |
| [Authentication](history/authentication.md) | Scheme recognition, controlled routes, and acceptance evidence. |
| [Maintenance](history/maintenance.md) | Superseded plans, performance watches, paused snapshot research, and the 2026-10-07 quick-save review. |
| [Audio](history/audio.md) | The cross-platform playback audit, corpus evidence, unverified vendor mappings, and the app timing investigation. |

## Source review

[Source review, 2026-10-16](source-review-2026-10-16.md) is a full-source
review: 153 code and 9 documentation findings, each with its resolution, and the
limits the fixes left. It stays here while its follow-up items are open, then
moves to `history/`.

<a id="paused-sgs-work"></a>

## SGS support and limits

[SGS overview](sgs.md) covers versions 1, 2 and [4](sgs.md#version-4).
[Acceptance](sgs-completion.md) records the September checkpoint for versions
1 and 2 and the remaining work for full compatibility. See the individual
references for
[opcodes](sgs-opcodes.md), [host state](sgs-host-state.md),
[images](sgs-images.md), [SIS](sgs-sis.md),
[resource formatting](sgs-resource-format.md), [scroll](sgs-scroll.md),
[text effects](sgs-text-effects.md), and [vectors](sgs-vectors.md).

## Keeping this structure small

Update an existing reference for changed behavior. Keep dated evidence in its
subject history; do not create another report per task or PR. A new standalone
document needs a distinct audience or reusable technical contract. Preserve
reproduction conditions and limitations when merging records, update links,
and keep local game-specific reports outside Git.
