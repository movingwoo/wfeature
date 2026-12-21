# Shared server performance across SKT, KTF and LGT

Measured on 2026-11-30 on an eight-core Apple M1, 16 GiB, macOS arm64,
Go 1.27.4. The release server used the current worktree at base
`d576809b8f64`, including shared hosting and its five-minute retention
window. The release binary SHA-256 starts with `3b015573ac13` and the
committed server PGO profile with `626c46f52379`. CPU is process user plus
system time divided by elapsed wall time. 100% occupies one logical core.

The follow-up uses the release code from PR #295, with disconnected SKT
workers suspended and the early KTF idle wait in place. [Active play on PR #295](#active-play-on-pr-295)

## Measuring a scene

- The corpus screen hashed every JAR and ZIP in the shared picker's confined
  library. Each digest got an empty save store and the implicit handset.
  Its second launch opened its own first-launch saves in a fresh process.
  Up to three independent processes measured at a time, each with
  `GOMAXPROCS=2` and the server's PGO profile. Each used the normal
  session engine, honoured guest deadlines, waited 350 ms, then delivered
  four short taps over 1.25 seconds. After lifecycle pause and 100 ms of
  settling, the host made no more ticks for a 600 ms CPU window. The screen
  recorded flushes, the last available frame on each launch and refusals,
  exits and timeouts. Its CPU includes the runtime and frame capture.
- The server trials used loopback HTTPS and authenticated protocol 2
  WebSockets with WebP and audio enabled. Each player had a separate account
  in a new installation. From the first picture, clients waited 1.6 seconds
  and made four taps a second for 12 seconds, then stayed attached without
  input for six seconds. They parked, closed every socket, and measured a
  further 5.2 seconds after settling. The clients reconnected, stopped,
  relaunched from their account's saves, captured the final picture and
  stopped again. Opening, account creation and saving screenshots sat
  outside the measured active windows.
- Picture rate counts delivered changes. A still menu can correctly yield
  zero. Guest speed, when available, is guest time over wall time.
  The control round trip follows a key release through the same socket and
  runner queue, using a text-cancel message with no editor open. It measures
  server responsiveness. Input-to-display latency and browser decoding need
  separate client measurements. Resident memory is total process RSS.
- Hot functions were sampled in separate single-P runs, using a diagnostic
  build that bracketed each phase with Go CPU profiling. Single-P profiles
  reduce Darwin scheduler sampling bias. The capacity measurements used the
  standard release server. `GOMAXPROCS` controls Go parallelism on this Mac.
  A deployment on a Linux VPS needs measurements under its own CPU and memory
  limits. [Profiling and runtime clocks](armcore.md#profile-guided-build)

## Coverage and short-window CPU

All 619 picker paths had distinct SHA-256 digests. The content detector
identified 347 KTF, 156 LGT and 107 SKT archives. Eight more were wrapped
packages and one had no supported marker. Every digest was attempted twice.
There were 607 final images per launch. Visual inspection of all 1,214
frames found playfields, menus, loading screens, restart or connection
prompts and 39 spatially uniform images. A screen that drew successfully
does not establish that the whole game was playable.

Of the 619 pairs, 577 reached the end of both input windows. Three of
those reported pause or resume errors (two SKT Java and one LGT Clet).
Another 29 exited on first-launch input and completed their saved relaunch.
One KTF module exited on both launches, ten archives returned startup errors
(including the eight wrapped packages), one was unclaimed and one SKT Java
archive reached the 27-second watchdog twice. The latter finished two
instrumented retries in under three seconds. The table uses the 574 pairs
with both complete windows and successful lifecycle calls. Percentiles use
nearest rank over archives, so each archive contributes once per launch.

| Engine | Pairs | First active p50 | First active p90 | Relaunch active p50 | Relaunch active p90 | Parked ≥80% on both |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| SKT Java | 79 | 3.4% | 100.1% | 3.2% | 100.3% | 22 |
| SKT ARM Clet | 11 | 9.1% | 72.8% | 9.7% | 71.6% | 0 |
| SKT SGS script | 14 | 0.6% | 2.2% | 0.7% | 3.5% | 0 |
| KTF descriptor, AOT Java | 226 | 2.6% | 13.9% | 2.4% | 15.0% | 0 |
| KTF descriptor, Clet entry points | 107 | 10.5% | 60.1% | 13.5% | 60.1% | 0 |
| KTF early native module | 8 | 2.3% | 90.5% | 2.0% | 92.6% | 0 |
| LGT Java | 23 | 2.7% | 10.0% | 1.9% | 9.8% | 0 |
| LGT ARM Clet | 106 | 12.3% | 48.0% | 11.3% | 48.5% | 0 |

All 22 busy parked SKT games had distinct sets of class bytes. Including the
two SKT Java archival pairs with lifecycle errors gives 22 of 81 with a
measured parked window. A class-byte match for the original guest worker was
unique to that archive. Among **all** measured KTF and LGT park windows,
including completed second launches after first-run exits, the observed
maxima were 0.15% and 0.09% respectively. KTF workers run on explicit
scheduler grants, and LGT's native callbacks and Java worker grants depend
on host ticks. The SKT Java thread runner has independent goroutines.
[KTF workers](../internal/platform/ktf/workers.go) · [LGT worker grants](../internal/platform/lgt/java_thread.go) · [SKT JVM](../internal/jvm/builtins.go)

## Where a core goes

### SKT Java workers continue after lifecycle pause

On the initial sample, `0ed66634d3dc`, the guest repeatedly yields and
checks a redraw flag in a stationary map dialog. A different archive,
`090877d7a3e0`, keeps calling its frame clock in a save-list menu. Its
pause handler hides the canvas. The drawing function then returns early
while the outer clock loop continues. In the second archive, 4.42 of 4.48
sampled CPU seconds in a parked 5.2-second window occurred under
`VM.runGuestThread`. The host had stopped ticking and the sockets were
closed. Each such worker can consume roughly five core-minutes through the
current timeout if it stays busy. [Prior map and expiry measurements](testing.md#why-the-parked-skt-game-used-a-core) · [Host park](../internal/webhost/session.go) · [JVM threads](../internal/jvm/builtins.go)

The timing of disconnect also matters. In `02bc66e85cf4` the guest spins
while waiting for a loader thread and checks a frame clock in animation
code. Parking early sustained nearly a core. Parking after reaching the
main menu took about 1% CPU. In `9a34adba5432`, two matched runs left
the same menu attached and used 1.2–1.4% CPU in the first five seconds.
Two runs parked at the same point and used 98–100% in those five seconds.
The menu was still accessible on reconnect. Labelling a whole archive by a
single scene would miss both changes.

A private active-play experiment identified a guest worker's yield site by
method and bytecode offset. On the 32nd consecutive yield at the same site
in under 1 ms it requested a 1 ms interruptible timer. In two single-P trials
each, the original map's 12-second input window went from 86–87% CPU to
9–11%, with the same last map and resumed frame. The save-list sample went
from 97% to 60%. A normally paced SKT field went from 5.4% to 9.3%, and
the loading sample reached a different endpoint. This heuristic can slow
useful work at a frequently visited site. Frame, input and sound timing
across real games are release criteria before changing active scheduling.

### KTF native can poll an empty event queue

The early native archive `3b7992fbbcbf` reached a storage warning with no
new pictures. With no registered frame, timed service or active sound poll,
`UntilNextFrame` returns zero. The server interprets zero as work due now
and immediately calls the engine again. In two trials it ticked 1.43–1.48
million times per second while waiting for input. The profile sampled wall
clock reads, audio time advancement and runner dispatch. Parking stopped
the loop. [Native deadline](../internal/platform/ktf/native_events.go) · [Server command wait](../internal/webhost/session.go)

A local comparison allowed a 16 ms wait only when the native schedule and
posted-event queue were both empty. The existing command channel woke it on
input. Stationary CPU fell from 99–100% to 0.2%, at about 59 ticks/s.
The warning frame and the relaunch frame were pixel-identical across both
trial pairs. A synthetic empty-schedule test failed on the release path and
passed with the change. Pending posted events and overdue callbacks still
returned zero, and a future 7 ms callback kept its deadline. A second native
archive with an active frame timer delivered 19.5 pictures/s in both
stationary runs. Scheduled callbacks, sound completion and posted events
are the regression cases for a production fix.

### LGT can use a core to render actual gameplay

In `559d580bc0d7` the player reached a lit dungeon with enemies on screen.
In six seconds without input, 4.36 of 4.66 sampled CPU seconds (94%) were
in `armcore.Engine.Run`. Pressing no keys still left a live world to advance.
Parked CPU was under 1%. The ARM condition check alone had 13% of samples
in that scene. Four alternating paired comparisons added an unconditional
ARM-instruction fast path in a private build. The median paired CPU saving
was 2.6%, with individual pairs ranging from a 1.3% loss to a 5.8% gain.
Every run retired the same 399,879,818 instructions, advanced 3.722 guest
seconds and presented 64 frames. The first, field and final frame hashes
matched. An LGT Java control gained no time. This puts a measured limit
on the benefit of that small change. [ARM dispatch](../internal/armcore/engine.go)

In a second Clet, `ecb1bf8d2079`, almost all instructions in a local-service
notice were ARM. CPU fell 5.9% across paired trials, around 7 ms per 160
ticks. The dispatch change passed ARM conformance and a differential check
over 1,024 opcode, condition and flag combinations. The input schedule and
workload matter more to the size of the gain than the vendor label.

Server work also varies inside KTF. In an AOT field, `8fdd8f52b5bf`
used about 5% of one core in the single-P profiling run. In a KTF Clet
dialog, `3b72d4676d5d`, the picture encoder took 170 ms of 740 ms sampled
over 12 seconds. A large *share* of this inexpensive scene is a small
absolute cost. The ARM-heavy LGT field and the parked SKT worker both had
larger opportunities elsewhere.

## Multiple accounts on one release server

The capacity series ran serially after the corpus sweep and profiling jobs
finished. The lighter mix used the KTF AOT field `8fdd8f52b5bf`, SKT
Clet `0294ca7d87cc`, SKT SGS `8d6f2315f6b4` and LGT Java
`c046d43d429b`. The demanding mix used the LGT dungeon `559d580bc0d7`,
the two spinning SKT Java archives `0ed66634d3dc` and `090877d7a3e0`,
and the KTF AOT field. Each client drained its own picture and audio
stream. The control p95 pools 24 acknowledgments per player per run.

| Playing together | Go Ps | Active CPU | Attached, no input | All parked | Control p95 | Parked RSS |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| LGT dungeon | 2 | 71% | 91% | 0% | 58 ms | 54 MiB |
| LGT dungeon and SKT map | 2 | 150% | 191% | 101% | 97 ms | 75 MiB |
| Four lighter games | 2 | 57% | 52% | 0% | 18 ms | 110 MiB |
| Four lighter games | 8 | 62% | 55% | 0% | 40 ms | 110 MiB |
| Four demanding games, two runs | 2 | 189–190% | 200% | 200% | 1,079–1,148 ms | 152–156 MiB |
| Same four, two runs | 8 | 265% | 305–306% | 203% | 52–56 ms | 124 MiB |

At two Go Ps, the single LGT dungeon used 71% CPU during the input route,
delivered 18.7 pictures/s and ran at 0.96 guest seconds per real second.
Adding the first SKT Java game raised the process to 150% CPU. The LGT
session still delivered 18.8 pictures/s at 0.96 speed. After parking those
two, the process still used 101% CPU. With all four demanding games active,
LGT guest speed was 0.22 in both two-P runs and 0.92 in both eight-P runs.
The KTF account reported a guest clock ratio of 1.0 in both configurations,
but delivered about nine pictures/s at eight Ps and four at two. The final
images at two Ps showed it was still in the opening sequence. All ten
processes measured 0% CPU after every game had stopped. The 0% readings are
at process CPU time resolution over each window.

### One new player while four games are parked

In each trial the original four accounts disconnected. A fifth account then
started the same LGT dungeon from empty saves, on the implicit handset,
with the same timed input as the one-player reference. Two release trials
at two Ps measured 200% CPU after all four had parked. The arriving player
received 7.2–7.6 pictures/s, at 0.23–0.53 guest seconds per real second.
Control p95 was 1.20–1.63 s.

A separate binary let the normal SKT pause callback finish, then parked
JVM-owned workers at bytecode boundaries, releasing them before resume or
destroy. With the same four accounts parked, the process measured 0% CPU
over both 5.2-second windows. The new game received 18.7 pictures/s and
0.96 guest seconds per real second in both trials. Control p95 was 58–59 ms.
The original accounts received resume replies and pictures and could
relaunch. These checks cover the measured scenes. Replacement, repeated
pause, expiry, blocked platform calls and checkpoint ownership need
verification before applying this policy. The experiment retained
150–159 MiB process RSS while parked. [Lifecycle and quick-save ownership](../internal/jvm/thread_checkpoint.go)

## Improvement order

1. Suspend JVM-owned SKT workers for the lifetime of an unobserved game
   after its normal lifecycle callback. Pair ownership of the suspension
   with resume, replacement, timeout and shutdown, including failed pause
   callbacks, native waits and quick-save capture. Keep the five-minute
   reconnect window. [Existing worker barrier](../internal/jvm/thread_checkpoint.go) · [Session control](session.md#retention-and-control)
2. Give the KTF native engine a positive wait when it has no scheduled work.
   Keep immediate delivery for posted work and overdue callbacks, and allow
   input to wake the server. This has a small implementation surface and a
   reproducible failure in an empty native schedule.
3. Budget simultaneous starts and retained games across accounts. The current
   reservation is per account. Reserve before archive load, allow existing
   owners to resume and release on every exit. CPU must cover active guests;
   memory must also cover parked guests. Choose an operating limit on the
   intended machine using a demanding game mix, guest progress, control
   latency and RSS. [Account reservation](../internal/webhost/account_session.go) · [Session ownership](../internal/webhost/resume.go)

For active-play improvements, benchmark fixed guest work on real scenes
before changing the JVM yield policy or ARM dispatch. The 600,000-round
password derivation runs at registration and password verification. Its
cost is outside these established play and park windows. Archive inspection
is a separate startup cost. [Authentication and startup measurements](testing.md#shared-hosting-performance)

The diagnostic builds and screenshots remain in the local ignored
`build/perf-vendors-20261130/` directory. `corpus/results.ndjson` has one
anonymous row per digest and `corpus/pages/` holds the paired endpoint
sheets. `server/runs/` holds the WebSocket metrics, captured frames and CPU
profiles. `arm/summary.json` contains the fixed-work pairs. All scheduling
and interpreter changes described here were private experiments.

## Active play on PR #295

The follow-up used commit `5af59b0`, the committed server PGO profile and
the same M1. The server runs a separate game for each player. The browser
receives picture and audio messages. A connected player can keep a game
world advancing while making no inputs.

### Cost distribution

Of 619 picker archives, 575 completed the short input window on both their
empty-save launch and their own saved relaunch, with successful lifecycle
calls. Each window lasted 1.25 seconds after a 350 ms warm-up. Up to five
processes ran at once with two Go execution slots each. The figures cover
engine execution and local frame capture during opening scenes.

| Process CPU as a fraction of one core | First launch | Saved relaunch |
| --- | ---: | ---: |
| Median across the 575 archives | 5.6% | 5.7% |
| 90th percentile | 47.9% | 45.9% |

437 archives used under 20% of a core in both windows. Eleven used at
least 80% in both. First-launch medians ranged from 0.6% for the 14 SKT
script games to 16.3% for the 106 LGT Clets. Longer input routes can move
the same game from a still menu into a much more expensive field.

Two live four-account trials used the release server, two Go execution
slots, lossless WebP and audio over loopback TLS. Each player sent the
same 12-second input sequence. The lighter mix contained a KTF AOT field,
an SKT native game, an SKT script game and an LGT Java game. The demanding
mix used the LGT dungeon, two polling SKT Java games and the KTF AOT
field. All eight accounts reconnected and relaunched on their own saves.

| Four accounts playing | Server CPU | Control round trip p95 | Reported guest speed |
| --- | ---: | ---: | --- |
| Lighter mix | 50.1% | 6.4 ms | 1.00× on all four |
| Demanding mix | 191.7% | 995 ms | 0.51× on LGT, 1.00× on KTF, unavailable on SKT Java |

Each row is one workload on this machine, with 96 acknowledged control
requests. Control round trips include server queuing. These samples
measure the route through the server; the client did not measure the
time from a key press to a displayed picture.

### Where to spend optimization work

- **SKT Java wait loops.** On one Go execution slot, an authenticated
  WebSocket drove an SKT game into its map dialog. The server used 87.5%
  CPU during 12 seconds of input. During the following six seconds it used
  100% CPU and delivered zero changed pictures. Its JVM worker accounted
  for 4.65 of the 5.16 sampled CPU seconds. The guest repeatedly yields
  and checks a redraw flag. The earlier same-site yield experiment reduced
  this game's active cost to 9–11%, increased the cost of an already paced
  game and changed another game's loading endpoint. A narrower candidate
  is to wait only where the condition and the event or deadline that can
  wake it are known. Input, repaint, animation and sound progress need
  comparison on paced games as well. [Worker measurements](#skt-java-workers-continue-after-lifecycle-pause)
- **LGT native execution.** A dungeon on the same server used 66.9% CPU
  during the input route and 88.6% during the following six seconds, when
  the client still received 14.3 changed pictures/s. The ARM interpreter
  accounted for 93.7% of quiet-phase CPU samples and the picture encoder
  for 0.65%. A separate fixed-work run sampled guest instructions for 160
  ticks after the input route. Both launches retired 399,879,818
  instructions, presented 64 frames and advanced 3.722 guest seconds.
  The same two guest code regions accounted for 53.6% of instruction
  samples each time. Their instruction share identifies where to examine
  repeated work. A host CPU saving needs a timed comparison with the same
  output and guest progress. The earlier fast path for unconditional ARM
  instructions saved a median 2.6% on this scene. [Fixed-work comparison](#lgt-can-use-a-core-to-render-actual-gameplay)
- **Archive inspection during launch.** The web host inspects the bytes
  to identify the save owner. The common session start inspects the same
  bytes again before starting the platform. Two isolated passes inspected
  all 619 in-memory archives in opposite orders. For the 609 successful
  inspections, one pass cost a median 15.2 ms of process CPU and allocated
  4.51 MiB per archive. The 90th percentiles were 44.2 ms and 16.74 MiB.
  These percentiles use the two measurements' mean for each archive.
  Reusing the verified summary within one launch can remove one such
  pass. The measurement excludes disk reads and gameplay. Password
  derivation runs at registration and password verification, before the
  measured game input. [Web launch](../internal/webhost/session.go) · [Common session start](../internal/session/session.go) · [Authentication](../internal/accounts/store.go)

### JVM switch dispatch experiment

The SKT map profile attributed 17.9% of active CPU samples and 24.4% of
stationary CPU samples to JVM `tableswitch`. Each execution bounds-checks
the table and materializes every branch offset in a slice, then uses one
entry. A diagnostic build kept the table bounds and selected branch target
checks and read that one entry directly. A fixed-input test checked the
result for every key and the default on tables with 1 to 256 entries. The
JVM and class-file package tests passed on the diagnostic build.

| Entries | Existing dispatch | Direct lookup | Allocated bytes per dispatch, existing / direct |
| ---: | ---: | ---: | ---: |
| 4 | 76.6 ns | 43.5 ns | 0 / 0 |
| 16 | 199 ns | 43.0 ns | 64 / 0 |
| 64 | 666 ns | 42.7 ns | 256 / 0 |

Values are medians of five 250 ms Go benchmark runs on one execution slot.
Whole-game measurements below used the normal release server and an
otherwise equivalent build with the diagnostic dispatch. [Interpreter dispatch](../internal/jvm/interpreter.go)

The already paced SKT game delivered 31.6 changed pictures/s on the
release and 31.4 with direct lookup. Active CPU was 19.5% and 20.0%
respectively in one trial each. On the busy map route, the two release
runs completed their 24 acknowledged controls. Two direct-lookup runs
timed out waiting 45 seconds for a control response. A process sample
during the second timeout showed the guest JVM worker executing. The
experiment leaves the reason for the missed response open. Resolving the
busy wait and preserving responsiveness take priority over shipping this
isolated speedup.

The local ignored `build/perf-active-295/` directory contains the raw
WebSocket measurements, active and stationary CPU profiles, fixed-work
guest profiles, archive and switch measurements, and endpoint images.
