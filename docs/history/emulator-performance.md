# Guest execution and picture encoding — 2026-12-13

We investigated long input waits and the cost of delivering frames to
multiple browsers. The [first trials](#conditional-performance-2026-12-13)
explain which approaches failed. The [follow-up](#performance-changes-2026-12-13)
covers the changes, their costs and the controls used to check them.
The [input and interpreter follow-up](#input-and-interpreter-follow-up)
compares two revisions of the performance branch on Apple silicon and Linux x86-64.
The [native input measurements](#native-input-scheduling) cover the
subsequent change to scheduling on the merged tree.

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

## Native input scheduling

The [host](../session.md#native-input-during-execution) now checks for
work at [foreground ARM boundaries](../armcore.md#execution-and-threads)
and finishes a batch of SKT rounds when input is waiting. It keeps the
live guest call on its original stack. Re-entering a synchronous key
handler could expose a partially updated game to the next key. A shorter
host budget alone cannot interrupt that handler.

A first experiment admitted LGT keys after timers, before dispatch. On
two visits, 42 of 192 key transitions still waited over 32 ms to reach
the game, compared with 40 on the control. A separate trace located
two more waits. A key waking an idle session could start a full tick and
wait behind a roughly 37 ms timer. A release during a long event could
wait for that event and the following tick's timer. The final version
also services native keys during idle time without advancing the frame
deadline and admits one more bounded batch after event delivery.
Already due timers retain priority. A running timer still has to finish.

### Measuring guest dispatch

We compared the working tree at `40973494` with and without the scheduling
change. Both builds included the same pending local changes. Two accounts
ran an SKT Clet and an LGT Clet together over TLS WebSockets on loopback
on an Apple M1 with Go 1.27.4 and release PGO. Each run used fresh saves
per account, the implicit handset and a return visit on the first visit's
files. After the first frame and 1.6 seconds of settling, each player made
48 taps, 250 ms apart, holding for 45 ms. The last eight taps used the
four directions twice. The other taps used confirm.

Temporary build overlays recorded each decoded input and the call site
immediately before the native event invocation. Both builds ran twice in
alternation, with control probes immediately following each release. All
384 transitions per platform per build reached the expected handler in
order with matching key codes and actions. The table pools four visits
per build. Percentiles use nearest rank. Times are milliseconds from
server receipt to guest dispatch, excluding display and browser delay.

| Platform and build | Median | p95 | Maximum | Over 32 ms |
| --- | ---: | ---: | ---: | ---: |
| LGT control | 4.39 | 38.07 | 131.34 | 82 |
| LGT updated | 0.81 | 35.47 | 86.70 | 39 |
| SKT control | 0.22 | 5.87 | 348.03 | 12 |
| SKT updated | 0.21 | 4.94 | 353.46 | 12 |

On SKT the fourth press occupied the handler for 391–392 ms on the
control and 389–398 ms after the change. Its release still waited
344–353 ms on the updated build. These results give no evidence that
scheduling shortens the long SKT callback. Reducing that wait requires
less work inside the handler or a verified point where the program can
accept another key safely.

### Measuring host controls

A separate pair of release builds had no observation hooks. We kept the
same tap schedule and sent a ping and a text cancellation 0, 30, 90 or
150 ms after release. Each timing had a first and return visit per build.
We ran the offsets in ascending order for the control and descending order
for the update. Each cell gives first / return p95 in milliseconds over
48 cancellations. Ping takes the reader path in both builds.

| Offset | SKT control | SKT updated | LGT control | LGT updated |
| ---: | ---: | ---: | ---: | ---: |
| 0 ms | 18.31 / 20.97 | 0.77 / 0.69 | 36.49 / 37.04 | 0.67 / 0.61 |
| 30 ms | 47.55 / 47.45 | 0.92 / 1.73 | 33.63 / 34.64 | 0.91 / 1.75 |
| 90 ms | 8.55 / 8.36 | 1.15 / 1.18 | 32.89 / 36.75 | 1.03 / 1.23 |
| 150 ms | 4.75 / 5.02 | 1.24 / 1.34 | 32.89 / 33.12 | 1.03 / 1.25 |

Pooling 384 replies per platform and build, p95 fell from 8.43 to
1.14 ms on SKT and from 36.26 to 1.04 ms on LGT. The longest SKT
cancellation took 357.51 ms before and 2.68 ms after the change.
A cancellation can now pass a pending release. Its reply establishes
only that the host handled the edit request. A save, load or park still
waits for a complete guest call. A slow account lookup, platform call
or blocked connection can still delay a reply.

Across the eight 12-second windows per build, mean server CPU was
69.86% and 68.92% of one core. The clients received 5,702,103 and
5,525,258 WebSocket bytes, including frame headers and excluding TLS.
They received 5,494 and 5,489 pictures. Frame timing and content varied.
This sample cannot establish a CPU or bandwidth saving. On both visits
the final frames showed the same SKT dialog and LGT dungeon scene across
both versions. Physical touch, display timing and power remain unmeasured.

### Acceptance for the scheduling change

Both trees produced 40 passes and two skips in a cache-disabled check of
11 local packages. The same SKT Clet had no JAR manifest for the sound
probe and its animated opening did not settle for the interactive probe.
Three isolated repeats per build also skipped at 150 ticks. A temporary
test overlay extended only the observation limit to 600 ticks. Both
repeats per build still skipped, with eight distinct frames in the last
32 ticks. We kept the original results.

In a separate four-account check of the updated release server we ran each
native package twice concurrently, giving one account the tap sequence and
one no key input. All four received the same control probes. On both first
and return visits the idle SKT account stayed on the title screen while the
active one reached an in-game dialog. The idle LGT account stayed at a
notice while the active one reached the dungeon.

The CLI ran all eleven packages twice per build with separate empty saves
and return visits on the first launch's files. All 44 visits completed.
We inspected both final frames per package and build. Of 110 paired
captures, 102 matched byte for byte. Eight differed during logo animation,
text or a scene transition on three SKT routes. We reversed build order
and repeated those three routes for another 12 visits. The control also
produced the later scene and dialogue frames seen on the updated build.
Several short routes reached only opening screens. These checks do not
establish full playability.

Chromium and WebKit each passed 12 frame delivery and 14 checkpoint
checks. Keypad checks passed 16 on Chromium and 14 on WebKit. These
browser fixtures cover input, rendering and persistence. The native
dispatch times above come from the separate server traces.

### Key release when the command queue fills

A separate overload probe used the repository SKT Clet fixture and the
session WebSocket reader over an in-memory connection. We delivered a
press of 1, paused command dispatch and sent complete taps of 3 followed
by release of 1. A ping confirmed the reader had seen the entire burst
before we drained the queue.

With 31 taps ahead of the release, both builds cleared the hold. With
32 taps, all 64 slots were occupied and the reader dropped the release.
The queue emptied but both the host and the runtime still held 1. The
release routine used when parking cleared both. We also reproduced the
lost release with all 64 slots held by deferred commands on the updated
build. This demonstrates a pre-existing overload risk. All transitions
arrived in the paced runs above. Any recovery must preserve the order of
keys relative to checkpoints and reject input from an earlier timeline.

## Profiling long callbacks before scheduling

We repeated the two-account native route after repairing input admission.
Temporary overlays counted instructions and completed interpreter stops
inside each SKT key, LGT timer and LGT event callback. The first and
return visits together gave the following measurements on the M1. Times
include the observation code. Each row's last three columns refer to its
slowest call.

| Callback | Calls | p95 ms | Max ms | Instructions | ARM stops | Of which SVC |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| SKT key | 192 | 0.44 | 399.13 | 84,036,508 | 6,665 | 1,572 |
| LGT timer | 912 | 38.24 | 69.76 | 8,180,783 | 10,278 | 9,893 |
| LGT event | 192 | 0.01 | 134.86 | 9,603,777 | 108,818 | 108,446 |

Both long SKT presses retired the same 84,036,508 instructions. In a
separate run with a guest stack sample every 4,093 instructions, five
64-byte code regions accounted for about 67.5% of the SKT key samples in
calls over a million instructions. The corresponding shares for LGT
timers and events were 45.0% and 65.1%. The samples recorded no dropped
callers. Shortening quanta for sampling changes timings, so the table
uses the run without stack sampling.

The multicore CPU profile attributed 75% of its samples to thread
wakeups. We repeated each archive alone with one Go slot to check the
interpreter paths. Across two 12-second windows per archive the Go CPU
profiles attributed 0.66 of 0.77 labelled seconds for SKT keys, 7.35 of
8.01 for LGT timers and 0.23 of 0.35 for LGT events to the ARM interpreter
loop. Sampling and core placement limit comparisons between configurations.

This mix argues against switching to the host on every supervisor call.
The slowest LGT event alone crossed more than 100,000 of them. A timed
slice can combine many short calls and still interrupt the computation
between platform calls. The longest gap within the slowest SKT press
was 4.38 ms. A slice target cannot guarantee a wall-time deadline.

## Bounded input and foreground scheduling

The [overload probe](#key-release-when-the-command-queue-fills) is now a
socket regression. A full queue blocked the reader on the release until
an earlier command was dispatched. Both the host and guest cleared their
holds, including when all 64 entries had moved to the deferred list.
A pointer release behind a drag and a save retained its position. A
waiting reader also exited on cancellation or server stop. This trades
socket read latency for ordered delivery while the connection stays open.
The input queue and the deferred list share the original 64 slots.

The [scheduler](../session.md#native-input-during-execution) keeps a live
stack per foreground call. The session owner can handle bounded controls
while an interpreter is suspended. It never runs another guest handler
on that stack. A KTF dialog exposed a lifetime issue with copying a hook
into a derived ARM call. In the regression the original owner received all
four turns, including three after a change of owner. Reading the root
thread's current hook delivered those three to the new owner.

### Guest delivery and host turns

The control included the earlier native input work. Both builds used
the same release profile, two accounts and the same first and return
routes. An offline check of the socket, host and platform traces matched
all 192 key edges per platform per build, including their action, order
and translated code. The table measures receipt by the server to entry
into the game's key handler, over 96 edges per visit.

| Route | Control p95 ms | Scheduled p95 ms | Control max ms | Scheduled max ms | Over 32 ms, control / scheduled |
| --- | ---: | ---: | ---: | ---: | ---: |
| SKT first | 7.80 | 6.42 | 346.05 | 335.83 | 3 / 3 |
| SKT return | 6.30 | 6.31 | 356.35 | 334.13 | 3 / 3 |
| LGT first | 35.07 | 35.12 | 81.29 | 86.41 | 9 / 8 |
| LGT return | 35.68 | 34.35 | 84.28 | 94.58 | 10 / 5 |

The 382.6 and 380.9 ms SKT key calls returned to the owner 188 and
184 times before completion. Respectively five and three turns came
before expiry for waiting input. The release still waited for the press
handler to complete. LGT's worst observed delay increased on both
visits. The traces establish opportunities to service the host, with
no evidence for a general reduction in guest input latency.

| Platform | Expired slices | Median ms | p95 ms | p99 ms | Max ms |
| --- | ---: | ---: | ---: | ---: | ---: |
| SKT | 1,213 | 2.03 | 2.32 | 3.54 | 8.62 |
| LGT | 5,189 | 2.04 | 2.12 | 2.17 | 7.00 |

Each interval covers the owner's resume until the next suspension.
These rows exclude early returns for input, event insertion and call
completion. Instrumentation was confined to temporary builds. The
2 ms target leaves the guest instruction and service budgets in place.

### Cost without tracing

The same two accounts ran for two 12-second windows per build and Go
slot setting. Each sent 48 taps per window, with a ping and a text
cancellation after each release. CPU is the average server process
usage as a percentage of one core. Frames and WebSocket bytes received
by both clients are totals over both visits, including control traffic
in the byte count.

| Go slots | Build | CPU % | Frames | Bytes | Text cancel p95 range, ms |
| --- | --- | ---: | ---: | ---: | ---: |
| Default | Control | 70.65 | 1,371 | 1,393,312 | 0.91–1.11 |
| Default | Scheduled | 68.48 | 1,370 | 1,352,183 | 0.92–1.68 |
| One | Control | 64.06 | 1,371 | 1,440,331 | 49.32–52.05 |
| One | Scheduled | 64.19 | 1,372 | 1,392,390 | 31.91–38.29 |

The final SKT dialog and LGT scene matched on both visits. An earlier
single-slot trial ranged from 29 to 67 ms in the control. CPU and
latency depend on scheduling, and scene timing can change encoded bytes.
These short runs do not establish a repeatable CPU or bandwidth saving.
No frame encoding or wire format changed.

Three alternating benchmark pairs also exercised unscheduled JVM code
on one slot. The median cost of a virtual call was 382.9 ns in the
control and 393.9 ns with the boundary check. Static calls measured
352.7 and 356.4 ns. Allocation counts stayed at 17 and 12 per 1,000-call
loop respectively. The interpreter check has a possible cost even when
a caller supplies no hook.

### Waiting for compiled Java workers

In a four-account check during other tests, one LGT Java route had a
560 ms p95 for a text cancellation. The machine was under load, so we
isolated the account and timed individual phases. The foreground thread
could spend over 140 ms waiting for work in a key callback without
reaching its own next ARM boundary. A worker can hold a monitor that
the callback needs, or the callback can run a worker until a condition
changes. The foreground instruction checks alone miss that time.

KTF and LGT now [pause the worker](../armcore.md#execution-and-threads)
at ARM boundaries within a grant. Only the waiting caller services the
host. One grant still has one completion event and spends its original
step budget. An authored loop retired exactly five instructions across
three worker pauses before hitting its limit. A separate regression
unwound a failing owner and verified the next grant.

We repeated the single-account route with three Go slots, first with
the worker change and then without it. The figures combine an empty-save
visit and a return visit per version. Tests were running on the same
machine. Each interval starts when the owner resumes execution and ends
when it next regains control, including ordinary returns.

| LGT Java | Intervals over 32 ms | Longest interval, ms | Longest input delivery phase, ms | Text cancel p95, first / return, ms |
| --- | ---: | ---: | ---: | ---: |
| Foreground only | 6 | 106.48 | 479.60 | 0.95 / 9.57 |
| Including the worker | 0 | 22.11 | 563.28 | 3.90 / 1.70 |

Both builds delivered 80 and 75 pictures on the two active windows.
All four visits ended on the same information screen. The total time in
the longest input phase increased in this pair. The worker change gives
the host opportunities to run within that phase. A native operation or
a blocked system call can still keep the owner waiting.

### Cross-platform validation

Uncached acceptance on the same 15 local packages gave 52 passes and
10 skips in both the control and final build. Matching by archive digest
and stage found no changed outcome. Eight stages skip the earlier KTF
package. One SKT sound probe needs a JAR manifest and one interactive
probe waits for an animated opening to settle.

The CLI launched all 15 packages twice per build. Each had an implicit
handset, an empty save root and a second launch on exactly the first
launch's writes. All 60 visits completed without command errors. We
inspected both final frames per archive and build. Of 150 paired captures,
136 matched byte for byte. The 14 differences were on six SKT routes.
Six pairs showed the same menu, dialogue or animated background. The
other eight were different points in one opening sequence. We repeated
the six routes on the control and compared the later scenes with the
[earlier paired runs](#acceptance-for-the-scheduling-change). All eight
later frames had exact matches in those earlier runs. Fourteen packages
had identical save bytes. The one changed file on the remaining package
differed only in three bytes of an eight-byte time value within 4 ms of
the write. Repeating the control also changed those bytes.

The release server exercised all 15 packages in four groups of two to
five accounts, and the debug server exercised four. Each account ran
both visits. The final screens included menus, notices, dialogue and
play. One LGT route ended on a network wait. We repeated that route on
both builds and waited another 11 seconds. Both showed the local
notification. With six more confirm taps both reached the opening
scene and, on the next launch, an interactive scene with an inventory.
These short routes cannot establish full playability. Chromium and
WebKit passed all 82 frame delivery, checkpoint and keypad checks. The
rapid-fire probe also completed both rounds without protocol errors.
Physical device latency, power use and behavior on other CPUs remain
unmeasured.

## Reducing callback work

A second comparison starts with the foreground scheduler and worker
grants above. Its control and candidate both exclude unrelated local
edits. The two-account route still reached an SKT press with 84,036,508
instructions and an LGT timer with 8,180,783. We sampled guest
instructions separately from the timing runs. Sampling shortens some
quanta and can make the engine step into a sequence it usually executes
as a unit. A frequently sampled instruction alone does not establish
the cost of dispatch.

### Instruction paths

We first joined the existing division stages. A small signed ARM
quotient can branch directly to the verified return path. The Thumb
case can stay in the same dispatch through scaling and sign correction.
The SKT press still took 379–381 ms in the first trial, close to
382 ms in the control. The LGT timer took 59–61 ms, down from 71–72 ms.
This led to separate checks of the two callback workloads.

- The SKT path repeatedly read one bit from a buffered byte. The fast
  path covers a nonempty counter. A refill can have side effects and
  always runs in the interpreter.
- The LGT path included a constant halfword fill. It can commit complete
  iterations within one data page. The existing textured span already
  covered a separate hot rendering loop.

All four paths are [instruction matches](../armcore.md) without archive
or address checks. The test fixtures assemble short routines locally.
Each candidate runs against the same bytes with shortcuts disabled.
The tests compare registers, flags, instruction counts, stop positions,
faults and affected memory. They also cover rewritten instructions,
small budgets, watches and page boundaries.

The following medians use one Go slot and both build orders on the
same machine. The ARM and Thumb tests ran four times per build. The
fill covers 240 halfwords per operation. The JVM loops ran six times
per build and report one guest call inside a 1,000-call loop.

| Benchmark | Scheduled control, ns | Updated, ns |
| --- | ---: | ---: |
| Signed ARM division | 36.58 | 33.66 |
| Signed Thumb division | 192.40 | 53.41 |
| Buffered bit read | 120.90 | 36.44 |
| Halfword fill | 8,975.50 | 242.75 |
| JVM instance call | 390.90 | 387.10 |
| JVM static call | 357.05 | 349.55 |

Run `BenchmarkSignedDivisionPaths` and `BenchmarkBufferPaths` in
`internal/armcore` and `BenchmarkGuestCallLoopInstance` and
`BenchmarkGuestCallLoopStatic` in `internal/jvm`. For the control we
supplied the same benchmark fixtures through a local test overlay.
Instance-call measurements overlap, so the small median difference
there is inconclusive.

### Scheduler cost

The idle-wake regression uses a native SKT fixture with one pending key
slot. Dispatching the next press before the timer ran left only `3` in
the field. Returning to the tick after the wake-up press preserved `13`.
With the clock held fixed, a long press offered five turns after a
disconnect or server stop because the queued release stayed unread.
Ending early polling at the first such turn matched the connected
control's one turn. This test excludes ordinary slice expiry.

An LGT key also passed an already due dial result and a ready socket
callback. The idle check now defers to the usual service order for
both. A future dial still lets a key through without moving the frame
deadline. Reapplying freezes after idle input kept a fixture word at
9,999 after key `5` wrote 53 and surfaced errors on an unmapped word.
In the SKT UI fixture, both Form listeners ran without an owner turn.
The state change and item command now yield once each, like the List
command. A guest call to `Item.notifyStateChanged` takes no key turn.

An LGT key only appends to the event queue. Creating a fresh suspension
for this operation and handing control back twice each tick with an
empty queue both cost time. The session now skips an early queue window
only when the owner can rule out pending work, including deferred keys.
An expired slice still offers the owner a turn. In a 64-window test the
median of three runs fell from 8.07 to 2.78 microseconds. Both allocated
425 bytes in 15 allocations per call.

The JVM now tests a single instruction count shared by nested frames.
The next check is due at the earlier of the step limit or the next
foreground turn. Tests cover both sides of the 4,096-instruction
boundary and a platform declining another window.

### Equal-work callback measurements

We repeated the instrumented run with the candidate first, stack
sampling off and callback counters on. Both visits reached each of these
workloads with the same instruction and supervisor call counts. The two
times are in visit order.

| Callback | Instructions | Supervisor calls | Scheduled control, ms | Updated, ms |
| --- | ---: | ---: | ---: | ---: |
| SKT key | 84,036,508 | 1,572 | 382.36 / 381.72 | 327.97 / 329.27 |
| LGT timer | 8,180,783 | 9,893 | 73.23 / 69.18 | 63.16 / 61.04 |
| LGT event | 15,902,650 | 4,653 | 57.95 / 56.96 | 45.45 / 45.21 |
| LGT event | 9,603,777 | 108,446 | 138.70 / 117.40 | 136.25 / 137.42 |

The event with the most supervisor calls remained slow. The time for
an entire callback can include native work and time spent descheduled.

A separate socket trace matched all 192 edges per platform per build
through receipt, session dispatch and guest delivery. The release that
arrived during the long SKT press waited 323.11 and 349.22 ms in the
control, then 288.48 and 279.52 ms after the change. LGT's maximum
delivery time was 88.73 and 87.24 ms respectively. Its early queue
turns fell from 3,892 to 88. Turns due to slice expiry are counted
separately. The interpreter still waits for a running input callback
to return before dispatching the next key.

### Four accounts sharing the server

Four independent TLS WebSockets on loopback ran an SKT Clet, an LGT
Clet, a KTF package and an LGT Java application concurrently on an Apple
M1. We used Go 1.27.4 release builds with the repository PGO profiles
and no tracing. Each process started with empty saves for the four
accounts and ran a second visit on the first visit's writes. Each
12-second window sent 48 taps per account, each held for 45 ms. Each
release was followed by a ping and a text cancellation.

The scheduled control and updated builds ran in both orders. We also
ran one pair of visits on the original main branch at `4097349` to
measure the combined change. These updated runs precede the final
LGT argument-read change measured below. CPU is the mean process usage as a
percentage of one core. WebSocket bytes received by the clients include
message headers and exclude TLS. The picture and byte columns are
means per window, summed across all four accounts. Percentiles pool
all replies in that row.

| Go slots | Build | Windows | CPU % | Pictures | KiB | Ping p95 ms | Cancel p95 ms | Cancel max ms | Cancels over 32 ms |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Default | Original | 2 | 78.11 | 869.50 | 972.1 | 0.55 | 36.87 | 415.79 | 31 / 384 |
| Default | Scheduled | 4 | 77.19 | 868.25 | 969.6 | 0.53 | 1.05 | 3.04 | 0 / 768 |
| Default | Updated | 4 | 72.48 | 870.25 | 962.1 | 0.55 | 1.09 | 3.64 | 0 / 768 |
| One | Original | 2 | 68.61 | 855.00 | 974.4 | 56.22 | 67.88 | 540.05 | 129 / 384 |
| One | Scheduled | 4 | 68.88 | 873.00 | 918.4 | 47.02 | 49.08 | 80.59 | 89 / 768 |
| One | Updated | 4 | 65.28 | 870.00 | 919.9 | 39.80 | 42.45 | 93.24 | 112 / 768 |

The updated server used less CPU in every paired window. Median guest
speed in each account stayed at 1.00 with default scheduling and at
least 0.98 with one slot on the two scheduled builds. Mean resident
memory stayed within 1 MiB between those builds in each configuration.
Their byte counts differed by less than 1% in opposite directions.
Picture counts also varied. These runs cannot establish a bandwidth
saving.

With one slot, more cancellation replies exceeded 32 ms on the updated
build than in the scheduled control, despite the lower p95. The maximum
also increased. In 27 of the 29 affected tap rounds all four accounts
were late together. For 105 of the 112 late replies the paired ping was
within 5 ms. A ping is answered by the socket reader, so a guest event
queue alone cannot account for those stalls. The measurements cover
host replies and delivery to guest code. Display latency, physical power
draw and temperature remain unmeasured.

### Small LGT memory copies

We counted supervisor calls by service on a separate run. Both visits
to the 9,603,777-instruction event made 103,185 calls to `memcpy`. Of
these, 70,018 copied two bytes, 16,326 copied four and 15,178 copied one.
The 8,180,783-instruction timer made 7,724 two-byte copies on each visit.

On this Go toolchain, the existing two-byte and 32-byte copies already
allocated nothing on the heap. An explicit small array added work. The
useful change was reading all three arguments under one thread lock
while the guest is suspended. The normal memory calls still check access,
handle overlapping copies, invalidate rewritten code and notify watches.
These calls stay outside the interpreter's quantum lock.

With one Go slot, three runs of `BenchmarkStdlibCopy` in
`internal/platform/lgt` gave the following median times. The benchmark
covers the standard library handler and excludes the guest call into it.

| Bytes | Before, ns | After, ns | Heap allocations per call on both builds |
| ---: | ---: | ---: | ---: |
| 2 | 82.65 | 55.93 | 0 |
| 32 | 82.18 | 56.17 | 0 |
| 480 | 169.90 | 141.50 | 1 |

We repeated the four-account run with this last change. The table
compares the original branch and the final build, with two visits each.
The response times pool 384 cancellation replies per row. The last two
columns total both 12-second windows.

| Go slots | Build | Mean CPU % | Cancel p95 ms | Cancel max ms | Over 32 ms | Pictures | WebSocket bytes |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Default | Original | 78.11 | 36.87 | 415.79 | 31 | 1,739 | 1,990,875 |
| Default | Final | 70.78 | 0.97 | 6.40 | 0 | 1,745 | 1,927,357 |
| One | Original | 68.61 | 67.88 | 540.05 | 129 | 1,710 | 1,995,596 |
| One | Final | 66.19 | 38.45 | 43.59 | 36 | 1,741 | 1,952,765 |

This final pair measures the combined changes. The two visits cannot
isolate the effect of the copy handler on the entire server. Single-slot
response times varied across runs. Neither this traffic sample nor the
earlier paired comparison establishes a repeatable network saving.

The final two-account counter run reached the same instruction and
supervisor counts in both visits. The SKT press took 331.12 and 327.14
ms. The LGT timer took 59.16 and 57.12 ms. The larger LGT event took
44.93 and 45.44 ms, while the event with 103,185 copies still took
133.41 and 130.77 ms. The latter overlaps the scheduled control's
range. Reducing argument access cost leaves the underlying guest calls
in place.

### Debug logging and validation

On the four-account route a compiled Java application stalled during
one debug visit. We repeated it alone with each debug build. The
scheduled control and the final build each had one slow visit and one
fast visit. Cancellation p95 on the slow visits reached 7.91 and 7.75
seconds respectively. Both pairs produced over 1.2 million Java
interface log lines each. In a private diagnostic run with the same
debug build accepting only info and higher levels, the two visits had
p95 below 9 ms. A separate release run was below 7 ms. Both of those
runs ended at the information screen. The slow debug visits were still
in an earlier scene. These checks overlapped other tests, and the
different guest progress prevents assigning the full delay to logging.
The debug profile keeps its detailed diagnostics.

Uncached acceptance compared the scheduled control and the final build
on 15 local packages by digest and stage. Both returned 52 passes and
the same 10 skips. The CLI checked both launches for each package on
each build with the implicit handset. It gave each package an empty
save root, then verified that the second launch opened exactly the
first launch's writes. All 60 visits completed without command errors.
Fourteen packages had identical save bytes across builds. One file
differed in three bytes of an eight-byte timestamp within 1 ms of its
write.

We inspected both final frames per package per build. Of 150 paired
captures, 138 matched byte for byte. Four differences showed the same
menu, dialogue or animated background. Eight showed different points
in one SKT opening sequence. We alternated another four visits per
build on that package with the same inputs. The control also reached
different scenes across runs. All four final frames from the additional
candidate runs exactly matched final frames seen on the control.

The four-account release test reached a dialogue, two interactive
scenes and an information screen on both visits. Short CLI routes also
ended at notices, logos and menus. These checks establish behavior only
along the sampled paths. Chromium and WebKit passed 108 checks across
frame delivery, checkpoints, keypad and shared accounts. Both rounds
of the rapid-fire load probe completed without protocol errors.
