# Guest execution and picture encoding — 2026-12-13

We investigated long input waits and the cost of delivering frames to
multiple browsers. The [first trials](#conditional-performance-2026-12-13)
explain which approaches failed. The [follow-up](#performance-changes-2026-12-13)
covers the changes, their costs and the controls used to check them.
The [input and interpreter follow-up](#input-and-interpreter-follow-up)
compares two revisions of the performance branch on Apple silicon and Linux x86-64.

The first two sections and their full archive survey used a local integration
tree based on `c49a82d`, including other pending compatibility, save
and browser changes. The results describe that tree and its controls.
A checkout with only the performance changes can have different archive
outcomes and a different browser shell.

<a id="conditional-performance-2026-12-13"></a>

## Shared play before the changes

We tested JVM table dispatch, scroll detection and WebP rectangle selection
on the same input traces. The release server used
the normal PGO profile, Go 1.27.4 and eight default Go execution slots on
one Apple M1. Each trial used a fresh shared host on loopback HTTPS, separate
test accounts, empty save roots and the implicit handset. Completed trials
included a second launch on each account's own files. Only diagnostic
builds used Go overlays. One occupied core counts as 100% CPU.

### Which commands waited

Once every client had a picture, we waited 1.6 seconds and sent 48 taps per
client over 12 seconds. After alternate releases, each client sent a ping
and a text cancel with no editor open. The [socket reader](../../internal/webhost/session.go)
answers the ping directly. The cancel goes through the session queue and
account lookup behind the keys. Each cell shows first launch / relaunch.
The nearest-rank p95 pools 24 replies per account per visit. These are
control round trips. Measuring the delay until a visible response would
also require observing the action on the player's display.

| Workload | Go slots | Server CPU % | Ping p95 ms | Queued control p95 ms | Longest queued control ms |
| --- | ---: | ---: | ---: | ---: | ---: |
| SKT Java map | 8 | 67.1 / 67.4 | 0.93 / 0.80 | 2.09 / 1.43 | 2.13 / 2.43 |
| Same map | 1 | 80.1 / 80.3 | 175.83 / 127.81 | 2193.83 / 2880.08 | 2695.37 / 3379.47 |
| Four lighter games | 8 | 62.1 / 63.5 | 1.22 / 1.27 | 11.69 / 19.53 | 299.47 / 308.28 |
| Four mixed games | 8 | 145.0 / 145.1 | 1.85 / 2.47 | 46.91 / 46.86 | 75.73 / 77.57 |
| Same mix | 2 | 139.7 / 137.6 | 76.41 / 37.54 | 128.71 / 58.69 | 811.39 / 653.24 |
| Eight mixed games | 8 | 168.4 / 169.0 | 1.26 / 0.69 | 34.02 / 36.63 | 81.41 / 81.90 |

The four-game mix used two SKT Java workers, a KTF field and an LGT native
dungeon. The eight-game run added four different routes. Pooling more fast
replies can lower p95. The dungeon's own control p95 was 74.5–77.5 ms with
four accounts and 75.9–78.4 ms with eight. Restricting Go parallelism also
slowed the ping path. These limits simulate contention on this machine.
They do not characterize a smaller host or an internet connection.

A separate diagnostic build timed actual key events from admission to the
command queue, account lookup and delivery. It also recorded the intervals
spent inside [session ticks](../../internal/session/session.go).

- The dungeon's key queue p95 was 43–44 ms alone, 45 ms in the mixed four
  and 49–51 ms in the eight. In the mixed four, 35 of 192 key events waited
  over 32 ms. Prior ticks overlapped 99.7% of that waiting time. Account
  lookup p95 stayed below 0.5 ms for that session. The [LGT adapter](../../internal/session/engine.go)
  runs one [platform tick](../../internal/platform/lgt/session.go) at a time.
  The host budget cannot interrupt one in progress. A smaller host budget
  would leave this call intact.
- On both lighter runs, the largest outlier was an SKT native game. In the
  diagnostic repeats the fourth press spent 589 and 598 ms in its handler
  after authentication. The next measured cancel waited 292 and 301 ms
  behind that press. The [native key path](../../internal/platform/skt/clet/clet.go)
  delivers the event synchronously. A separate LGT Java transition took a
  466 ms tick on the first diagnostic visit. Its long tick did not repeat on
  the second. The slow calls warrant tracing before changing scheduling.
- On the SKT Java map in the mixed four, key queue p95 stayed below 0.03 ms
  on both visits with default parallelism. At two slots it reached 131 and
  109 ms. The queue and the guest handler both contributed. The evidence
  does not isolate a JVM opcode as the source of this contention.

### JVM table dispatch

The original [interpreter](../../internal/jvm/interpreter.go) read all branch offsets
before selecting one. A diagnostic build kept the range, length and branch
checks, advanced past the table and read only the selected offset. The two
versions agreed on the resulting program counter, stack depth and errors in
20,000 generated cases including truncated tables and invalid destinations.
The JVM suite, compiled Java switch fixture and three MIDlet JAR tests passed.

| Entries | Existing ns | Direct ns | Existing bytes allocated | Direct bytes allocated |
| ---: | ---: | ---: | ---: | ---: |
| 4 | 73.15 | 42.24 | 0 | 0 |
| 16 | 186.90 | 41.62 | 64 | 0 |
| 64 | 626.30 | 41.29 | 256 | 0 |

These are medians of five 160 ms benchmark runs per case. On the map alone
the candidate used 65.8–66.1% CPU, bracketed by 67.0–67.4% for the release
server. In the mixed four it used 143.1–143.6% against 144.9–145.6%.
Control p95 was 46.9–47.1 ms against 44.8–47.1 ms. At two slots the direct
build still reached 176–180 ms in the mixed four. Both the ordinary and
instrumented direct builds missed a 45-second deadline on one slot.
The map has no reported guest clock ratio. Equal endpoint pictures alone
cannot establish equal work.

### Why a faster switch still missed input

On one execution slot, all 24 pings returned in the instrumented direct
run. No queued control returned by second 42. The first press occupied
the handler for 47.16 seconds through shutdown. A further 64 commands
filled the queue and 55 were dropped. In seven stack samples taken six seconds apart,
the session was inside a guest key callback calling
[Java System.gc](../../internal/jvm/builtins.go), which waited for Go's
process-wide `runtime.GC()`. A guest worker remained runnable. With ordinary
dispatch and the same instrumentation both visits completed their controls.

For a separate diagnostic, we left automatic Go collection,
`Runtime.gc()` and [guest heap enforcement](../jvm.md#the-heap-budget)
in place and skipped only the host call for `System.gc()`. On one slot
the release dispatch completed both visits with control p95 of 272 and
173 ms, down from 2,194 and 2,880 ms. The direct build now completed both
visits with p95 of 382 and 317 ms. The same map endpoint appeared on all
completed map visits. The release dispatch delivered 86 and 87 active
pictures with this change against 71 and 71 before. With default
parallelism the map alone used 63.85% and 63.82% CPU, with p95 of 1.70 and
1.61 ms. At two slots in the shared mix the dungeon's control p95 rose
from 82 to 128 ms on the first visit and stayed near 121 ms on the second.
These short runs leave long-term memory use and general performance open.

Another diagnostic timed each explicit request. On both visits the first
press coincided with 11 consecutive calls to Go's collector. With ordinary
dispatch those calls took a combined 9.45 and 12.41 ms on eight slots,
and 2.99 and 2.64 seconds on one slot. In the direct build with one slot
the 11 calls spanned 51.78 seconds through shutdown, between 3.99 and 5.55
seconds each. This third timeout also dropped 55 commands. These are wall
times of the requesting goroutine. Other goroutines could still run.

These controls implicate repeated synchronous collection during the key
callback. They do not establish why individual collections take longer
with the direct build. Test coalescing closely spaced requests against
heap growth, guest allocation failures, checkpoint restoration and other
players' latency before considering a change. The diagnostic that ignores
the requests is unsuitable as a release policy.

### Scroll search and rectangle choice

The [picture encoder](../../internal/webhost/frame_patch.go) tests scroll
shifts when the base is opaque and at least 1/32 of the screen changed.
We replayed both visits for nine distinct routes, using one recording per
route and visit. The 216.07 seconds of active play contained 3,395 pictures,
1,003 searches and 201 accepted shifts. WebP pictures accounted for
2,880,722 of 3,141,034 server WebSocket bytes including framing. This
excludes TLS, login, startup, forced comparison pictures and client traffic.

The alternative scored contiguous row spans. It stopped when even matching
every remaining sample could only tie the best score. Sampling, shift order
and tie handling stayed the same. All 36,000 generated searches agreed and
all 3,617 encoded messages including setup and redraws matched byte for byte.
Across six rotating passes per recording, all 108 comparisons used less
encoder CPU. Summed per-recording medians fell from 2,104 to 1,640 ms
(22.0%). Dividing the difference by the recorded play time gives **0.215 percentage
points of one core per active session**. This projection covers
encoding delivered pictures. The session, socket and client ran outside
the timed replay.

To check that projection, we ran four active accounts with frequent
picture changes. Two release visits preceded and two followed the search
trial. The release visits used 66.46–71.23% process CPU and delivered
1,012–1,026 pictures in 12 seconds across the four accounts. The candidate
used 67.46% and 67.79% and delivered 1,015 and 1,019 pictures. Its 302 and
304 ms slowest controls were in the same range as the release. Run-to-run
variation covered the projected savings. Only the fixed-picture test
establishes a reduction in CPU time here.

For unshifted masked updates we also compared sending every pixel of the
rectangle with sending only changed pixels against the previous picture.
The percentages below use the changed share of that rectangle. Positive
savings mean fewer bytes. All variants kept every picture.

| Replacement rule | Rectangles replaced | Larger updates | Picture bytes saved | All server WebSocket bytes saved |
| --- | ---: | ---: | ---: | ---: |
| At least 50% changed | 1,132 | 513 | 0.42% | 0.39% |
| At least 65% changed | 501 | 105 | 1.25% | 1.15% |
| At least 75% changed | 485 | 100 | 1.14% | 1.05% |
| At least 90% changed | 228 | 76 | 0.27% | 0.25% |
| Smaller of both encodings on 3,194 eligible updates | 1,050 | 0 | 3.89% | 3.57% |

The last row is an upper bound for these two choices on these recordings.
It ignores the cost of finding the smaller encoding. The 75% rule saved
32,936 bytes, including 18,744 from one dungeon. Chromium and WebKit each
reconstructed all 3,617 original and 3,617 threshold-based pictures with
matching pixel digests. Expanding the sample reduced the estimated picture
saving from 1.8% in a shorter trial to 1.14%.
The routes and time windows differ. No single threshold won for every game.

The initial trials supported changing scroll detection while preserving
its exact output. The rectangle threshold could increase traffic and the
direct switch reader still missed a deadline. The follow-up tested
collection hints, measured native handlers and compared actual payloads
before choosing a rectangle encoding. The measurements cover short
loopback sessions on one Mac. Device power and sustained host capacity
remain unmeasured.

<a id="performance-changes-2026-12-13"></a>

## Five performance changes and their controls

The [shared-play investigation](#conditional-performance-2026-12-13)
separated delays in guest callbacks from the cost of sending a frame.
We followed up on the same M1 with Go 1.27.4, the release PGO profile,
empty per-archive save roots, the implicit handset and return visits on
the files from each first visit. Fixed-work tests use the same guest
clock or the same recorded pictures. Live trials use the same input
schedule. A control reply includes the command queue, handler and
delivery time. A player can still wait for the next picture.

### Collection hints and table dispatch

The [heap budget](../jvm.md#the-heap-budget) now uses completed Go cycles
to act on both Java collection requests. A repeated request can reclaim
charges once per cycle without holding the caller through a forced host
collection. A sampled allocation over budget can still force a collection,
refuse the allocation and raise a catchable guest exception. Tests exercise
those paths, including allocation after a refusal and heap restoration.

The JVM regression made eleven requests through each API. It observed 22
forced collections before the change and zero afterwards. It also checks
that a dead array leaves the account. The packaged MIDlet made another
eleven requests through a dense switch and went from eleven forced cycles
to zero.

The table reader validates the full range in 64-bit arithmetic and advances
past every entry. It reads the one signed offset the branch needs. The old
and new readers agreed on program counter, stack depth and error in 20,000
generated cases, including malformed ranges, truncated tables, missing keys
and invalid destinations. The median of five 160 ms runs on one execution
slot was as follows.

| Entries | Original ns | Direct ns | Allocated bytes before / after |
| ---: | ---: | ---: | ---: |
| 4 | 74.21 | 42.30 | 0 / 0 |
| 16 | 190.40 | 41.75 | 64 / 0 |
| 64 | 649.90 | 42.71 | 256 / 0 |

On the SKT Java map, queued control p95 on one Go slot fell from 2,194 /
2,880 ms to 196 / 225 ms with collection hints alone. With direct dispatch
as well, both visits finished at 295 / 309 ms. Before the collection fix,
the direct reader had repeatedly missed the 45-second deadline. The
allocation and dispatch measurements support the table change. The short
control trials show no additional latency gain from it.

For a longer check we built two servers differing only in the table reader
and sampled Go runtime metrics once a second. Each handled 240 taps and
120 control requests per visit for two 60-second visits on one slot.
The process with the original reader allocated 3,355 MiB cumulatively
and completed 396 collection cycles. Direct dispatch used 1,026 MiB and
136 cycles. Peak sampled live heap was 11.92 and 11.36 MiB respectively.
Neither run forced a collection or dropped a queued command. The two runs
delivered 526 and 523 pictures during the active intervals. Other checks
shared the machine, so these measurements cover memory pressure under this
input trace and do not establish equal guest work or long-term stability.
CPU use in the direct trial was higher at 49.5–51.8% of a core compared
with 45.6–46.3% in the original trial. The timing result for an isolated
switch does not imply a CPU saving for the whole JVM.

### Work in the native handlers

On one Go slot, 510 of 530 ms in the SKT native key-handler CPU profile
fell under `Engine.Run`. The same loop accounted for 4.60 of 6.00 seconds
across the LGT native session. Guest instruction samples located two
different shift-and-subtract sequences used during integer division.
[Decoding](../armcore.md#validation) now recognizes a register-only
sequence in each instruction set on a single executable page. Both keep
the intermediate remainder, scratch register, flags, program counter and
instruction charge. Debug stepping and stops inside the sequence still see
individual instructions. Event ordering and the host tick budget are unchanged.

The tests compare each sequence with ordinary interpretation across 3,000
inputs per instruction set, all short budgets and internal stops on edge
operands, and every single-bit mutation of the assembled code. A write to
the last byte, a split page and active watches have separate checks.
Three benchmark runs put the ARM sequence at 106.7 ns interpreted and
19.2 ns cached, and Thumb at 107.6 and 19.1 ns respectively.

A first version put both sequences directly in the common dispatch
switches. One LGT control then retired about 7.7% more host instructions.
We moved the checks into the fallback paths and test ARM's unconditional
AL code first. All 256 flag and condition combinations agree with the
original flag test. In six paired LGT routes with equal guest time, step
counts, presentation counts and picture digests, the same control used
5.2–5.3% fewer host instructions. The dungeon used 10.6% fewer on both
visits with 399,574,609 guest instructions per visit. The remaining four
routes ranged from 0.3% fewer to 1.5% more. Core placement and concurrent
checks varied during this comparison, so the instruction counts alone
cannot establish a wall-time gain.

We then compared equal work on performance cores with one Go slot.
The fourth SKT key press took a median 581.8 ms of process CPU before
the change and 484.5 ms afterwards across six visits per build (16.7%
less). The LGT dungeon took 2,628 and 2,268 ms across four visits per
build (13.7% less). Both routes matched on guest time, presentations
and picture digests. The dungeon also reported identical guest step
counts. A long key can still take about half a second.

To check the cost outside division we ran four synthetic loops, each
for 15 million steps, twelve times per build on each core type. The
register digests matched. ARM arithmetic used 14.6% fewer processor
cycles on performance cores and 9.9% fewer on efficiency cores. Thumb
arithmetic and memory operations stayed within 0.2% on both. The Thumb
conditional branch loop took 2.7% and 2.5% **more** cycles respectively.
In this loop performance-core CPU time rose from 69.5 to 71.3 ms. We
measured the core types separately because alternating them made the
time depend strongly on which build ran first.

To check for the same slowdown in play we repeated the five other LGT
routes with two pairs of cold and return visits, reversing build order
on the second pair. All twenty comparisons matched on guest work and
screens. Seventeen used less CPU. The three increases were 0.05%, 0.63%
and 0.91% on the two shortest routes. The other three routes saved
4.5–5.1% in median paired CPU time. These controls still leave workloads
outside this sample and other processors untested.

With both sessions live on eight slots, the longest SKT press took
597 / 599 ms on the original build and 501 / 500 ms on the updated one.
LGT tick p95 fell from 45.5 / 45.4 ms to 40.4 / 40.5 ms. The slowest
tick still took 133 ms. The measured server used 79.2 / 78.9% of one
core originally and 72.1 / 72.2% afterwards. Key queue p95 fell from
50 / 53 ms to 5 / 7 ms on SKT and from 41 / 44 ms to 37 / 38 ms on LGT.

### Picture search and encoding

The [encoder](../../internal/webhost/frame_patch.go) now scores contiguous
spans and stops when a candidate cannot win. It still samples every fourth
row and retains the earlier candidate on a tie. All 36,000 generated
searches and all 3,617 messages matched the prior implementation byte for
byte with this change alone. Across the same 18 recordings, summed median
active encoder CPU time over five passes fell from 2,117 to 1,634 ms.

A separate change addresses the cost of inserting transparent holes into
solid areas. On unshifted opaque WebP updates the encoder estimates colour
runs on every fourth row and tries a replacement only when masking creates
more runs. The actual payload must be smaller to win. The earlier density
threshold increased 100 updates. The new rule made 721 of the 3,395 active
messages smaller and none larger. All nine routes saved bytes. Active
picture traffic fell from 2,880,722 to 2,789,868 bytes. With all server
WebSocket messages and framing included, the same traces fell from
3,141,034 to 3,050,180 bytes (2.89%). The calculation excludes setup,
forced redraws, TLS and client traffic.

The second encoding costs CPU. In a final five-pass comparison, summed
medians were 2,129 ms originally, 1,652 ms with search alone and 1,777 ms
with both changes. That adds 7.6% to the faster search and still saves
16.5% of the original encoder CPU time. Two background-scheduled passes
gave the same ordering at 5,495, 4,343 and 4,632 ms. Combining pixel
packing with the alpha scan, packing two pixels per operation and skipping
identical rows did not improve that control. Chromium and WebKit each
reconstructed all 3,617 final messages with the original pixel digests,
including setup and redraws. Frame rate, wire format and client decoding
stay unchanged.

### Shared sessions and control delays

With the full set of changes in the release server, two visits to the
SKT Java map on one Go slot gave control p95 of 384 / 296 ms, down from
2,352 / 2,284 ms. Process CPU fell from 77.4 / 78.6% of one core to
63.9 / 65.5%. The updated server delivered 88 / 85 active pictures
compared with 74 / 71. In a separate four-account test with two SKT
sessions, one KTF and one LGT, CPU fell from 144.6 / 145.5% to
126.0 / 125.4%. Control p95 fell from 46.8 / 47.5 ms to 38.0 / 39.5 ms.
These are two 12-second loopback visits per configuration. They include
different amounts of guest work, and none of the sessions shed commands.

For the two native sessions the longest control wait fell from 307 /
310 ms to 216 / 213 ms, but p95 rose from 49 / 51 ms to 65 / 76 ms.
Here p95 is the third slowest of 48 queued replies. On the updated build
that reply spent 64 / 76 ms waiting for an LGT tick. Processing
the request after admission took less than a millisecond. The slowest
reply in both builds waited for the fourth SKT press.

We left the taps at 250 ms intervals with a 45 ms hold and varied only
the interval between release and the probes. Each cell gives the cold
and return visits in milliseconds. These offsets belong to the test
client. The player never waits for a deliberate delay.

| Probe after release | Original p95 | Updated p95 | Original maximum | Updated maximum |
| ---: | ---: | ---: | ---: | ---: |
| Immediate | 49.3 / 50.5 | 64.5 / 76.2 | 307 / 310 | 216 / 213 |
| 30 ms | 64.9 / 66.5 | 40.0 / 40.5 | 273 / 277 | 173 / 184 |
| 90 ms | 44.7 / 37.8 | 35.4 / 36.9 | 214 / 214 | 122 / 121 |
| 150 ms | 41.2 / 43.9 | 28.6 / 28.3 | 155 / 152 | 66 / 63 |

The worst wait fell in all eight comparisons. A fixed probe can still
land earlier in a busy tick, so the p95 improvement depends on when the
request arrives. None of these trials measure screen latency on a phone.

### Acceptance and limits

On the local integration tree, `make check` passed, including the race
detector, both test profiles and both CLI and server builds. Chromium and
WebKit each passed 12 PWA checks and 14 keypad checks, including session
recovery and offline startup.

Cache-disabled platform checks kept all prior failures. The KTF input
stage reached its ten-minute limit after 186 cases. The remaining 219
ran separately with a 220-second limit each. Every result matched the
earlier run. LGT also matched throughout. SKT changed three input skips to
passes and one pass to a skip. In three repeats per build, that last case
passed every time on both builds. Each of the other three passed at least
twice on the updated build. The table keeps the original decisions.

| Input stage | Passed | Skipped | Failed | Timed out |
| --- | ---: | ---: | ---: | ---: |
| KTF | 303 | 98 | 1 | 3 |
| LGT | 173 | 6 | 1 | 0 |
| SKT | 91 | 60 | 0 | 0 |

A separate release CLI sweep covered 841 archive entries with 777 distinct
hashes. Each started with empty saves and relaunched against its own
writes. All 1,682 visits agreed with the control on exit, guest termination,
availability of an image and reaching the last requested capture. The same
18 entries lacked a picture on both visits. We inspected both endpoints
using the 766 distinct final images and compared the 96 changed captures
side by side. The other 1,550 images matched byte for byte. The captures
include refusals and waits, so a matching endpoint does not establish play.

For twelve ambiguous cases we repeated cold and return launches on both
builds with additional held keys. All 48 visits reached the later capture.
The black transition led to the same menu. Three SKT entries that showed
loading or setup on the original run reached a scene or dialogue on the
updated build. Two longer comparisons added eight visits and showed the
dialogue or introduction advancing on both builds. All 28 return visits
began with exactly the files left by their first visit. These checks found
no reproducible new loss of progress. The existing failures and three
KTF timeouts were still open at the end of this survey.

## Input and interpreter follow-up

The control here is `4a981fe`, which already includes the five changes
above. The updated interpreter is `bde77af`. Both target the same main
revision. Compare each pair on its own host. The earlier percentages
come from a different integration tree and cannot be added to these.
This follow-up keeps the frame protocol, clock policy, guest scheduling
and save format intact. A key handler still runs to completion.

### Matching guest work

The native comparisons used an Apple M1, Go 1.27.4, the server PGO profile
and one Go execution slot. We alternated build order, started each pair
with separate empty saves and repeated each route on its own writes.
The handset was implicit. We checked the first, pre-measurement and final
picture digests, presentation counts and guest time on each visit.
We required at least 95% performance-core time on both sides. The table
gives median process CPU time and the median of the paired reductions.
These two statistics can differ when clock speed changes.

| Work per visit, ten pairs | Control ms | Updated ms | CPU saved | Host instructions saved | Cycles saved |
| --- | ---: | ---: | ---: | ---: | ---: |
| SKT native fourth press | 575.3 | 402.5 | 22.9% | 19.3% | 22.7% |
| LGT native 160 ticks | 2,269.2 | 2,132.0 | 6.0% | 7.1% | 6.0% |

The SKT route sent ten presses at 250 ms guest intervals, holding each
for 45 ms. Only the fourth press was timed for CPU. It cost less on
all ten visits, but still occupied the session for hundreds of milliseconds.
The LGT route issued 48 presses before the timed window, then a direction
every 20 ticks. Every window retired 399,574,609 guest instructions
and presented 64 frames. CPU time fell in eight of ten comparisons. In the
first cold and return pair, CPU time rose 12–14% even though cycle
counts fell.
In the final four visits per build we also sampled CPU around each tick
and matched all per-tick instruction counts. Median visit p95 was
36.2 / 34.0 ms and the median maximum was 37.0 / 34.4 ms.

[Division stages](../armcore.md) cover the signed ARM setup and return,
Thumb scaling and repeated groups of four quotient bits. Tests compare
each stage against ordinary execution for 3,000 inputs, including edge
operands. They cover stops, short budgets, watches, code writes, partial
pages and single-bit mutations. On the Linux x86-64 runner the median
time for the full Thumb quotient loop fell from 1,103 to 85.9 ns when
the decoder accepted the complete sequence. This isolated benchmark
compares the same build with shortcuts disabled and enabled.

### Conditional branches and other instruction mixes

Testing the zero flag directly still left a loop check on fall-through.
On [one Linux AMD runner](https://github.com/movingwoo/wfeature/actions/runs/49095347570)
this first version took 8.738 ns per instruction in the Thumb conditional
loop, up from 8.290. The updated version skips the check on untaken
`EQ` and `NE`. The tests cover all 16 flag combinations, 14 valid
conditions and four signed displacements, including both limits.

On M1 each trial warmed up for one million guest instructions and
measured another 15 million. We discarded two warm-up pairs, kept 12
pairs per case with matching register digests and compared the core
types separately. The [second Linux run](https://github.com/movingwoo/wfeature/actions/runs/49095908462)
used an Intel Xeon 6975P-C, Go 1.27.5 and one Go slot. Both test
binaries ran four times each in ABBA order twice, 30 million steps
per case without the server profile. Each Linux comparison shares a
runner with its control. The two runs used different processors, so the
effect on the original AMD host is still unknown.

| Loop | M1 performance core CPU ms, control / updated | Linux x86-64 ns per step, control / updated |
| --- | ---: | ---: |
| Thumb conditional | 72.55 / 63.17 | 5.595 / 4.878 |
| ARM arithmetic | 103.64 / 106.97 | 8.215 / 8.223 |
| Thumb arithmetic | 72.02 / 71.36 | 5.483 / 5.557 |
| Thumb loads and stores | 99.73 / 100.05 | 7.412 / 7.362 |

The conditional loop saved 13.0% paired CPU time on performance cores
and 7.5% on efficiency cores. Against main it saved 10.8% and 2.8%
respectively. The final Intel comparison saved 12.8%. Costs remain
workload dependent. ARM arithmetic cost 3.2% more on the M1 performance
core and Thumb arithmetic cost 1.4% more on Intel.

### Instance field access

The packaged MIDlet benchmark runs 4,096 updates through a switch,
two objects and one inherited field. Both versions run the same JAR
and check the result of every invocation. The [per-VM cache](../jvm.md)
reuses the field key and descriptor kind. A caller change or slot collision
forces a fresh resolution. Class definition and heap restore invalidate
entries. No object field value or save data enters the cache.

In ten alternating M1 pairs of 250 calls, median process CPU per call
including amortized startup fell from 2.767 to 2.409 ms (12.8% paired).
Timed benchmark work fell from 2.739 to 2.383 ms with 3,091 bytes and
28 allocations per call on both sides. On the first Linux runner the
same JVM change reduced median benchmark time from 4.789 to 4.380 ms
across three samples with 29 allocations per call in both builds.

In a separate single-slot release server run, an SKT Java session
received 48 presses over 12 seconds on each visit. The control consumed
64.59% / 65.51% of one core on the first / return visits and the updated
server consumed 64.75% / 64.88%. The queued command p95 went from
328 / 298 ms to 314 / 314 ms. An earlier pair under load went from
264 / 294 ms to 322 / 313 ms. Both runs completed. This real-time route
produced different frame counts and provides no evidence of a consistent
session-wide CPU or latency reduction.

### Input to visible canvas change

The [browser check](../testing.md) starts the page clock on the DOM
event, then reads the expected opaque pixel on the first matching
animation callback. The repository MIDlet paints distinct colors on
press, repeat and release. The test rejects a wrong initial color,
ignores unrelated redraws and fails after three seconds. No sampling
runs in the shipped client.

Both headless browsers passed 12 checks per run on loopback. We reversed
build order on the second run and pooled 40 events per edge and build.
Each cell gives nearest-rank p50 / p95 milliseconds. Keyboard input used
a 1280 × 1000 viewport and mouse presses on the keypad used 390 × 844.

| Route | Control press | Updated press | Control release | Updated release |
| --- | ---: | ---: | ---: | ---: |
| Chromium keyboard | 156.2 / 288.5 | 190.9 / 308.4 | 149.4 / 306.3 | 207.0 / 271.2 |
| Chromium keypad | 188.5 / 323.6 | 195.0 / 292.0 | 179.1 / 323.0 | 193.0 / 291.1 |
| WebKit keyboard | 31.0 / 34.0 | 29.0 / 32.0 | 31.0 / 33.0 | 30.0 / 33.0 |
| WebKit keypad | 29.0 / 32.0 | 29.0 / 32.0 | 29.0 / 32.0 | 29.0 / 32.0 |

The intervals include browser scheduling and canvas readback. Chromium
varied substantially across runs. This probe detects missing responses
and measures the fixture under test. It cannot establish an improvement
in physical display latency. No Android device was attached and the
paired iPhone was unavailable. Touch timing, power and thermal effects
on both phones remain unmeasured.

The earlier corpus failures and three KTF timeouts are covered separately
in the [compatibility change](https://github.com/movingwoo/wfeature/pull/308).
These targeted trials do not repeat the full corpus survey.
