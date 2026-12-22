# Audio history

This file preserves the dated sound evidence behind the October 2026 playback
repairs: the cross-platform audit, the app timing investigation that preceded
it, the validation runs of each repair and the frontier cadence change.
Statements about current behavior, corpus size and open work apply to their
original revision; later records may supersede them. The maintained contracts
are in [audio.md](../audio.md) and [audio ownership](../audio-ownership.md).

## Cross-platform sound audit

### Scope and conclusion

The 2026-10-08 audit followed the [APK timing repair](#apk-audio-timing). KTF,
LGT, SKT Java and SKT SGS use the shared `backend.Audio` output and the page's
`PageAudio`, so the coarse-clock scheduling and release defects applied to any
of these paths on an affected output, and the common client repair covered
them. The original report was KTF, probably APK 0.5.0; physical-phone
confirmation and LGT/SKT APK listening comparisons remained outstanding.

The audit itself changed no playback code. Its findings were present in the
working tree after the timing repair; a successful diagnostic reproduction was
evidence of a remaining defect, not a passing acceptance test.

### Repair status

The tables below keep the original audit observations, not current failures.
Later repairs, each with its maintained contract:

- [Ownership and recovery](../audio-ownership.md): shared clip stop, explicit
  PCM cancellation, equal-pitch/channel interference, output reconstruction
  after drops or overflow, and reconnect/quick-load ownership; natural PCM
  tails kept.
- Gain: known device and clip setters across KTF, LGT and SKT, including active
  MIDI/PCM attenuation and restoration after zero volume. SKT MIDP
  `VolumeControl` gained independent level/mute state, stable control identity
  and change notifications that survive a checkpoint. The gain work also found
  LGT Java data replacement dropping its loaded flag without closing the old
  handle; a regression clears an active clip, proves its previous output and
  handle are released, and checks that the new decode keeps its clip level.
- [Pause](../audio-ownership.md#clip-pause-and-resume): cursors, repeat mode,
  note envelope ages and PCM positions across the Java/MIDP/SKVM and LGT C
  paths. KTF Java and SKT WIPI resume keep their repeat mode; LGT C resume
  ignores the unspecified second register.
- Source mappings and the KTF C pause, resume and volume slots, open at this
  point, were later read from their callers
  ([below](#source-mutes-and-the-ktf-c-media-slots-read-from-callers)).
- Per-file decoder budgets bound allocation and expansion
  ([below](#bounded-decoding)).
- [MIDI state](../audio.md#midi-sustain-pitch-range-and-reset): sustain, RPN
  pitch sensitivity and controller reset.
- [MIDP lifecycle](../audio.md#midp-playback-lifecycle): finite repeat counts,
  natural completion, media time, closed-player guards and ordered deferred
  callbacks, including pending events across quick load. Standard event names
  keep reference identity with JVM literals and API constants, as the MIDP
  specification demonstrates, and a bounded JVM string pool keeps it through
  quick load while freshly constructed strings stay separate objects
  ([event delivery](../audio.md#midp-per-player-volume-controls),
  [JVM contract](../jvm.md#implemented)).
- Transient tones: handles close on completion or stop and keep that lifetime
  through quick load; unsupported tone-sequence players are refused and omitted
  from filtered capability queries.

The repair records separate authored and browser proof from the real-phone
listening still required.

### Reproduced playback gaps

| Boundary | Evidence | Required behavior |
| --- | --- | --- |
| LGT guest volume/mute | Device zero, clip zero, source zero and source mute each still emitted an authored note at velocity 100. | Apply the guest's level independently of the user's page sliders. Confirm vendor source identifiers before mapping mute. |
| SKVM guest volume | Volume zero followed by clip playback emitted velocity 100. | Make the getter/setter state control actual sound. |
| Shared clip stop | Two handles played channel 0, notes 60 and 67. Stopping the first cleared both output voices while the second handle stayed playing. | One clip's stop or natural completion must not silence another. |
| Shared PCM stop/mute | After emitting 8,000 mono samples at 8 kHz, stopping the handle and setting device volume to zero left all samples in output state. | Track playback ownership and cancel/mute the relevant PCM source. |
| LGT C resume | A repeating clip resumed with repeat disabled when unused r1 was zero. | `MC_mdaResume(clip)` must preserve the previous mode and ignore unspecified arguments. |
| SKT MIDP completion | After a 400 ms one-shot finished, state remained STARTED (400), media time remained zero, and another start emitted no note. | Finish the state transition, deliver natural-end events, report progress and permit replay. |
| SKT MIDP loop count | Count 2 produced six starts in 2.1 seconds from the authored 400 ms sound. | Preserve finite counts instead of converting them to a repeat boolean. |
| SKT transient tones | Call 257 to `Manager.playTone` failed with the 256-loaded-sound limit after previous tones had completed. | Release transient tone handles without closing reusable clips. |

Code boundaries: `internal/backend/audio.go`, `audio_output.go`;
`internal/platform/lgt/wipic_media.go`, `java_sound.go`; and
`internal/platform/skt/media.go`, `skvm.go`, `wipi.go`. The shared stop emitted
CC120/123 for every used MIDI channel, and the sink and wire format had no clip
identity or individual PCM-stop operation. Whole-session page stop/reset did
cancel PCM, percussion and release tails.

Code inspection also found KTF Java clip volume stored without affecting output,
KTF Java and C source mute accepted without being applied, and SKT WIPI clip
volume registered as a no-op with a constant getter. KTF C device volume already
scaled new note velocities and PCM samples; zero released active MIDI notes but
did not cancel PCM already emitted. Individual pause/resume generally restarted
the clip. LGT Java kept its repeat flag, while SKT WIPI resume disabled repeat.
LGT C completion callbacks and SKVM blocking-play interruption already had tests
to preserve.

The contracts were checked against the WIPI specification's
[C media API](https://mirusu400.github.io/wipi-wiki/c-api/media.md),
[Clip API](https://mirusu400.github.io/wipi-wiki/java-api/org/kwis/msp/media/Clip.md)
and [MIDP Player API](https://mirusu400.github.io/wipi-wiki/midp/java-api/javax/microedition/media/Player.md).
Vendor slot and source mappings still required observed evidence.

### Unverified vendor source and slot mappings

A follow-up search compared both published specification versions with the
bindings and local traces of the time. The
[1.2.1 C media contract](https://mirusu400.github.io/wipi-wiki/c-api/media.md)
names TONE, SOUND and RECORDER mute categories without numeric IDs. Its
pause/resume functions each take only a clip pointer, notify states 4/5 on
success, and distinguish unsupported from invalid state; that is the function
contract, not a carrier's dispatch-table slots.

The [2.0 Java media API](https://mirusu400.github.io/wipi-wiki/v20/java-api/media.md)
assigns VOICE=1, RING=2, KEYTONE=3, MESSAGE=4, ALARM=5, ALERT=6, MMEDIA=7 and
GAME=8; MMEDIA addresses all multimedia devices. The
[2.0 HAL media categories](https://mirusu400.github.io/wipi-wiki/v20/hal/media.md)
run from GENERAL through GAME. Neither proves the meaning of LGT source 11, nor
that an older carrier's source 3 or 6 uses the Java 2.0 namespace. KTF Java's
boolean `setDefaultVolume(II)Z` also differs from the standard void signature.

KTF C table 10, function 17 accepted source/mute without audio effect; slots 9
and 10 were no-ops between known play=8 and stop=11. Their position suggested
pause and resume, but no SDK declaration or original-runtime dispatch entry
named them, and slot 17 had no name at all. LGT source controls at
`0x4cf`–`0x4d2` kept levels and mute in getters and checkpoints without routing
them to audio. Observed source 11 and a source-6 startup mute did not establish
those categories' target sounds.

No matching carrier ABI table was found in the published specification corpus
or existing traces. The conclusion was that implementation needed matching
SDK/import declarations or named original-runtime dispatch entries, followed by
an authored caller test, and that the unresolved mappings must not become
guessed global mute controls. The next section settled them from what titles
pass instead.

### Source mutes and the KTF C media slots, read from callers

On 2026-10-09 a lifecycle sweep answered what the section above left open by
watching what titles hand each function and when.

**Method.** A temporary probe counted every KTF C media call with its argument
registers, its link register and the lifecycle phase it arrived in: inside
`pauseApp`, inside `resumeApp`, or an ordinary tick. Each of the 300 local KTF
archives (273 distinct) ran `runktf -play -speed 4 -ticks 900` with four key
presses and `-park 650:300`, and 71 of them reached the C media block. The 130
LGT archives ran 2,400 ticks with `runlgt -trace-live` on the media slots. Two
follow-ups used the same probe: one answered functions 14 and 25 with the marker
values 77 and 66, and one rewrote a single byte of the settings file a title
carries in its archive. The probe is not part of the tree.

**9 and 10 are pause and resume.** Function 9 arrives only inside `pauseApp`
(three titles) and function 10 only inside `resumeApp` (two); no title reaches
either anywhere else. In the title that makes both calls, each names the clip
its last function 8 played and had not stopped. A second title pauses and
resumes a clip it never created; the third pauses its music and on resume stops,
refills and plays it again. That is `MC_mdaPause(clip)` and `MC_mdaResume(clip)`.

**14, 25 and 26 are the two volume getters and the clip setter.** 26 arrives on
every clip between its putData and its play in 41 titles, with a level from 0 to
100 that is constant per title and differs between them (0 in fifteen, 60 in
nine, 20 in five, and 34, 40, 45, 75, 90, 100 among the rest). 14 takes nothing
(r0 holds the same platform stub address in every title, which is what a call
without arguments leaves there) and 25 takes a clip. With the getters answering
markers, seven of the eight titles that call one passed exactly that marker to
26: 77 in the four that call 14, 66 in the three that call only 25. The eighth
passes its own 50 either way. So 14 and 25 read a volume and 26 is handed one:
`MC_mdaGetVolume()`, `MC_mdaClipGetVolume(clip)` and
`MC_mdaClipSetVolume(clip, level)`, the setter sitting past the vibrator with
its getter in front of it. This rules out reading 26 as a streaming clip's water
mark, the other contract that takes a clip and a percentage. While unnamed, both
getters answered zero, so those titles were asking for every clip to be silent
through a call this platform discarded.

**A title's own volume setting is that level.** One title that passes 0 without
calling either getter carries a settings file whose first byte is a step from 0
to 5. Rewriting it to 0, 1, 2, 3 and 5 made 26 receive 0, 20, 40, 60 and 100.
The archive ships step 0, so on a handset that save plays muted by the title's
own option; here the option did nothing until 26 was bound.

**Source mutes are not the clips' source.** On KTF, 25 titles call 17: 23 mute
source 3 at startup, one mutes source 0 and one unmutes source 3. Nineteen of
the 23 go on to play their clips through function 8 for the rest of the run,
and an ordered trace of two of them shows the mute is their first media call.
Fourteen also call 18 with the same `(3)`, which is `MC_mdaGetMuteState`. On
LGT, 46 titles set a mute at startup (32 source 6, nine source 0, three source
3, two with an address where the source belongs), and 33 of the 44 that name a
source then play clips through `clipPlay`. Had any of those sources been the one
their clips play through, those titles would have been silent on a handset; the
key-press tone a handset makes fits instead, and this platform makes none. So a
source mute is remembered and read back and reaches no clip. LGT's source volume
has one caller, which reads source 11 and hands the level to `MC_mdaSetVolume`
itself.

**The KTF Java `Volume` extensions are unused.** `getMute`, `setMute`,
`getDefaultVolume` and `setDefaultVolume` appear in no local KTF image, nested
archives included, while 162 images name `setVolume`. They stay stubs.

**The `Clip` helper hooks are unused too.** `playStart(boolean)` and
`playUpdate(int,int)` appear in one KTF image's name pool, and its run reaches
neither: it receives its five playback events through `PlayListener`.

What changed: KTF C functions 9, 10, 14, 18, 25 and 26 are bound, with clip
volume applied beside the device level and mute state remembered; both are part
of the C control record a quick save keeps. Functions no local title reaches
are refused as before. [Verification](../testing.md#ktf-c-media-slots-read-from-callers).

### Rendered controller behavior

At the audit, real OfflineAudioContext probes in Chromium and WebKit produced
the same results:

- A held A4 kept late RMS about 0.05425 after CC7 became zero, identical to the
  unchanged-volume control: CC7/11/10 updated future notes only.
- With CC64 set to 127, note-off still released the voice; its later output was
  silent while the pedal remained down.
- After RPN 0 requested a twelve-semitone bend range, maximum bend rendered A4
  at about 493.876 Hz: the page still used its fixed two-semitone range.

Superseded: see [live MIDI channel controls](../audio.md#live-midi-channel-controls)
and [MIDI state](../audio.md#midi-sustain-pitch-range-and-reset). The control
repair separated channel gain/pan from note velocity and envelopes and
reconstructs current controls before resumed notes; seven native-reference
scenarios passed in both browsers at maximum sample error 5.96e-8, with zero
mute RMS and the held level restored without another attack. The sustain, RPN
and CC120/121/123 repair added nine more scenarios at the same error, and audio
state version 6 began recording pitch sensitivity, both RPN/NRPN selectors and
keys held by sustain; versions below 6 are refused.

At the audit, `pcmTrackEvents` also dropped parsed PCM controls and gate
lengths. ATR volume/expression/pan later followed the contract below through
decoder, runtime state, negotiated transport and live page groups; bend and gate
behavior stayed unresolved, and score-attached waves still bypassed melodic
velocity handling.

#### PCM contract evidence

Yamaha's SMAF 3.05 specification, sections 2.2–2.3 and 4.5.1 (pages 9 and
51–54), defines four PCM channels, volume/expression 0–127, expression default
127, and pan/bend defaults 64. Recommended amplitude is `(value/127)^2` and
pan gains are `cos(pi*value/254)` and `sin(pi*value/254)`. Duration advances the
sequence independently of GateTime. Gate zero is reserved. The reviewed text
does not settle initial volume, bend range, short-sample looping, exact gate
cutoff or same-channel retrigger behavior. The existing `0x36` expression alias
is an unverified compatibility extension; the documented opcode is `0x3b`.
Section 4.4.2 (page 43) gives score notes a 0–127 range and omitted velocity the
previous channel value, initially 64; stream-wave assignment is implementation
dependent. [Yamaha specification, mirrored copy](https://img.atwiki.jp/mmfuta/attach/19/78/SMAF3.05.pdf#page=51).

The Yamaha MA-5 authoring manual, section 4.2.3 (page 34), separately supports
editable stream velocity, position/length and two overlapping stream voices.
Its bank-125 note-to-wave mapping in section 4.5.1 (page 46) describes that
profile's SMF authoring path; it does not establish a universal SMAF wire rule
or same-channel replacement rule. [Yamaha MA-5 manual, mirrored copy](https://manuals.plus/m/66bfe529849a714a1d213edf827619a5c58de8170e50de271d0a9ea7e8cb2892.pdf#page=34).

A further primary-text review distinguishes format definitions from playback
guidelines: ATR duration and gate use separate time bases (page 49), and the
EOS guidance recommends muting at sequence end (page 51). The current natural
PCM-tail policy differs from that recommendation; original-runtime comparison
is still required before changing it. The MA-5 manual's release, sustain,
ignore-key-off and loop-point settings (pages 66–70) concern PCM instruments;
they do not establish ATR stream looping or gate behavior.

An anonymous 1x-rate corpus census covers the same 11,175 carrier-local records,
including 5,010 supported mono ATR tracks and 8,752 wave triggers. Gate length
is shorter than the decoded sample on 5,567 triggers, longer on 2,941 and equal
on 244; 14 gates are zero. Positive gates would trim more than 10% of the sample
on 5,042 triggers, so a universal hard cutoff would materially change output.
Decoded samples cross sequence end on 2,683 triggers and overlap the next
same-channel trigger on 1,324. No PCM bend event appears, and at most one channel
is used per sound. These are encoded durations and current-decoder lengths,
not recorded handset behavior: neither overlap nor a long gate proves looping
or replacement. The 1,014 known archive-member read exclusions remain.
The scanner, per-record anonymous counts and summary remain under
`build/sound-pcm-contract/`; no game files or saves are changed.

A boundary census on 2026-10-09 decoded every SMAF member of the local KTF and
LGT archives (5,976 and 3,628 distinct files, 6,645 and 2,340 wave events) and
measured how far each wave starts and ends from zero. No wave starts above a
tenth of full scale. 115 KTF and 100 LGT waves end above a tenth, and 25 and 62
above a quarter, which is a step to silence when the buffer runs out; 40 and 71
carry a DC offset above 5%. A short fade at a wave's natural end would remove
those steps and change nothing audible in the rest, but whether the handset
ends a stream that way is not known, so it is left for a listening decision.
The scanner counts only; no sample left the machine.

Score note zero selected `waves[channel+1]` and discarded missing waves. The
velocity repair made it update channel velocity memory before that dispatch,
even when the wave is absent or unsupported, and made Mobile CC121 restore the
remembered default of 64 as page 43 specifies; before it, both paths left later
omitted-velocity notes at the wrong level.
[Authored and corpus verification](../testing.md#pcm-buffer-reuse-and-mobile-velocity)
covers it. Changing the wave mapping or its gain needs profile evidence.

The [PCM control implementation](../audio.md#live-pcm-track-controls) keeps
owner/track/channel identity and raw samples, with current controls applied to
all sustained tails. Initial volume 127 is an explicit neutral compatibility
policy, distinct from the documented expression 127 and pan 64. Checkpoint v7
kept these states and read genuine v6 without inventing old routing. Normal
output admits at most 2,048 groups; reconstruction fits the 65,536-operation
limit. [Verification](../testing.md#pcm-track-control-propagation) covers
authored byte fixtures, full state/wire/page paths and the anonymous corpus.
Native rendering [passes](../testing.md#native-audio-rendering-acceptance) in
Chromium and WebKit; listening remains open. No reference code or assets were
imported.

### Delivery and resource limits

#### Java WIPI PlayListener contract

The published [PlayListener](https://mirusu400.github.io/wipi-wiki/java-api/org/kwis/msp/media/PlayListener.md)
contract declares `playUpdate(Clip, int event, int parm)` and event constants
ERROR=-1, END_OF_DATA=1, START=2, STOP=3, PAUSE=4, RESUME=5, RECORD=6 and
FULL_OF_DATA=7. The shared declaration exposed `playDone(Clip)` instead until
the repair gave it the verified signature and all eight constants.
[Clip.setListener](https://mirusu400.github.io/wipi-wiki/java-api/org/kwis/msp/media/Clip.md)
replaces one listener and null removes it. The specification leaves callback
threading, deferred-recipient replacement, per-loop notifications and
event-specific `parm` values unclear. It separately declares
`Clip.playUpdate(int,int)` and `playStart(boolean)` without explaining the
former's boolean return, so those surfaces need their own contract
verification.

The repairs delivered the callback on SKT through its bounded deferred Player
queue, on KTF through its serialized Host event service and on LGT through its
between-frame media service with explicit guest GC ownership and validated
ARM/Thumb callback targets. Superseded: the resulting policies, ownership and
rollback boundaries are maintained in
[Java WIPI playback listeners](../audio.md#java-wipi-playback-listeners). The
subsections below keep what the audit and reviews found.

##### KTF callback implementation boundaries

The KTF audit found that `Clip.setListener` was a no-op and Clip bookkeeping
used weak owner keys. A listener kept directly in the weak-key bookkeeping
would leak a listener-to-Clip cycle, so the repair keeps the listener on the
Clip object graph with separate strong roots for playing/paused owners and
queued recipients. Forced-collection tests cover active, paused, idle and
pending states before and after full checkpoint restoration. Natural completion
is observed before stop, pause, restart or orphan cleanup can discard it.

`ServiceEvents` drains the media snapshot even when the generic queue is empty
or the guest owns its event loop. `serviceAudio` takes the guest lock and
propagates bounded-queue errors. `NextDeadline` includes pending notifications
and the next natural completion, using the shared audio query without advancing
playback. Review reproduced same-round delivery when a media callback posted a
generic event, including into a full generic queue, and loss of the media
prefix when a generic callback raised a recoverable Java exception; the
service therefore runs the generic prefix first and keeps the captured media
prefix until that succeeds. A saved media counter must equal the saved audio
counter, so an implicit completion backlog cannot overflow or be lost
immediately after restore.

KTF AOT metadata in the JVM omits interface lists, while guest class records
contain them, so JVM `IsInstance` alone cannot validate these listeners.
Validation rereads the bounded guest superclass/interface graph without
trusting saved summaries, including derived interfaces and cycles, and checks
the exact callback method and its executable ARM/Thumb entry against the guest
binding. Native heap payload restoration happens before AOT object/class
bindings are installed, so typed validation belongs after heap restoration and
before workers start.

The existing root and Clip checkpoint structs are strict, so adding optional
fields would reject previous records; the `ktf-media-v1` native payload uses a
reserved named root instead and keeps the old shapes. A literal old empty
interface record delivers concrete callbacks and can be saved again without
repeating startup or old END events; its field and interface-method tables are
deliberately not rewritten. Authored regression and malformed-record evidence
is in [testing](../testing.md#ktf-wipi-playback-listeners).

##### LGT callback implementation boundaries

The authored descriptor/JAR/AOT application in
`internal/testfixture/lgt_listener.go` boots a Jlet and executes a real ARM
`playUpdate(receiver, Clip, event, parm)` through the queue at
`serviceMediaCallbacks`. Its empty-history failures before the repair are in
`build/sound-lgt-listener/lifecycle-before.log`. Recipient snapshots survive
replacement, null removal and buffer invalidation, and pending events and
natural completion shorten the guest-clock tick, including for zero-duration
one-shots. Forced collection inside the first callback of a batch proves that
later recipients survive.

Real-archive acceptance exposed an overstrict nominal-type check. Archives
`735a579d82ac53bb` and `70d709c40e10541f` omit the interface table entirely
(header `+0x14` is zero), but their member runs contain the exact
`playUpdate(Lorg/kwis/msp/media/Clip;II)V` callback with an executable body.
Their receiver vtables are unambiguous; one is synthesized and the other
compiler supplied. A diagnostic overlay with the old unchecked setter and no
event delivery ran through both failing scenes, confirming a new regression.
The validator now accepts that exact raw member without nominal interface
metadata; if the callback member is stripped too, it still requires a verified
PlayListener dispatch entry, and authored live/restore tests keep that
distinction. Evidence: `build/sound-lgt-listener/metadata/`,
`legacy-setter/runtime.jsonl` and the anonymous runtime probes. The
legacy-setter overlay isolates execution only: its deliberately disabled Java
ownership makes new-format capture refuse, so its checkpoint result is not a
compatibility test.

Reviews found three more defects. Clearing a raw superclass could still inherit
through a cached edge; that mismatch is now refused before replacing a valid
listener. Imported PlayListener constants read as zero; all eight now receive
the published values (`constants-before.log`). A stripped child's concrete
callback was bypassed by a parent's named method; delivery now follows the
receiver's verified interface dispatch before an inherited body, and both
address and slot forms continue after a full restore
(`review/override-before.log` holds the original mismatch against an ordinary
guest interface call).

Before the version-3 media envelope, the queue vanished on restore;
`checkpoint-before.log` reproduces pending, paused and completed-pass losses.
Acceptance evidence is in [testing](../testing.md#lgt-wipi-playback-listeners).

#### Guest event delivery

The backend now [merges due scores globally](../audio.md#global-score-order)
before applying the shared voice budget, including repeats, progress queries
and pause/resume boundaries. Native completion reconciliation and SKT audio
transactions preserve callback recipients, checkpoint validity and owner
retention when a query also advances its peers. Coarse versus fine authored
passes retain the same ordered note gates and 24 melodic voices.

The [presentation clock](../audio.md#presentation-timestamps-and-recovery) now
crosses the sink, JSON/binary transport and page. Speed transitions preserve
elapsed presentation time; silent batches retain a frontier. The page accepts
a bounded scheduling window or reconstructs current output, preserving short
gates, scheduled stops and restarts inside a packet. Retained envelopes, drums
and PCM include authored age and cannot rewind behind elapsed Host time.
New regressions cover volume/GC control timestamps, strict completion state at
rate changes, malformed-first-packet recovery and quick load during recovery.

Node and Go checks establish the scheduling contracts. Since 2026-10-09 the
port-free Chromium/WebKit rendering harness `web/acceptance/audio-presentation.mjs`
[passes in both engines](../testing.md#native-audio-rendering-acceptance), and the
Go socket negotiation tests run with real loopback binding. A
[live browser session](../testing.md#live-audio-session-acceptance) against a
running server negotiates every extension and schedules every source ahead of
the render clock on four archives in both engines; server stalls at one
title's start and one late batch fall back to reconstruction as designed.
Physical-device listening remains acceptance work. Debug reports now record separate
[batch-admission lateness](../audio.md#playout-lateness-diagnostics) distributions,
without retaining event payloads or collecting in release. First/reset anchors,
ordinary continuing anchors, clock-only batches and window refusals remain
distinguishable. Authored tests verify aggregation and unchanged recovery;
actual device distributions and later dispatch/native latency still need
measurement. The writer's picture wait remains bounded at 10 ms.

The 4,096-event collector cap and droppable outbound audio can discard note-offs
or controller changes. The [recovery path](../audio-ownership.md#queue-pressure-and-reconnect)
now resets and reconstructs current owned output after either condition,
including aged melodic envelopes and trimmed PCM. Overflow and dropped-batch
diagnostics remain separate. The preceding APK capture recorded no transport
drops, so this repair does not establish that transport caused that report.

The 24-note map is not a limit on every live PCM/percussion/release source.
The page now [reuses immutable PCM buffers](../audio.md#decoded-pcm-buffer-reuse)
within an explicit cache budget. An authored 512-trigger probe reduced buffer
creation requests from 512 to one and float payload writes from 4,096,000 to
8,000 bytes, retaining 512 independent sources and identical samples. This
measures API calls and copies, not native memory or CPU.

A subsequent authored pressure probe confirms a single valid 2,048-wave batch
can create 2,048 concurrent sources and 4,100 connected mock nodes despite
sharing one 32,000-byte buffer. Same-key melody retriggers, release tails and
percussion also reach 512 concurrent sources while the held-key map contains
one, zero and 24 entries respectively. With punctual simulated completion,
10-second PCM at 100 Hz reaches 512 live/scheduled sources before natural ends.
This is concurrent pressure, not evidence of missing cleanup.

The page now applies [source and PCM-reference bounds](../audio.md#live-source-bounds)
before batch dispatch. The 2,048-wave probe is refused before any buffer or
source allocation; the advancing-clock probe stops admission at 419 retained
320,000-byte float references under the 128 MiB cap. Timed pressure invokes
the existing reconstruction path; a full 280-source replay fits.
`build/sound-source-pressure/` retains before/after API counts and the authored
backend retention probe; these are not native-memory or rendered-output measurements.

That probe also exposed a backend mismatch: 512 PCM starts reached the sink,
but only 256 could be reconstructed, and quick save and pause failed until the
unretained tails expired. The backend now [admits PCM before emission](../audio.md#pcm-admission-and-restoration)
under its existing 256-reference/32 MiB raw budget. Excess starts are consumed
without emission; existing output and later controls continue. Paused waves
retain their reservation. Version-8 checkpoints preserve each original byte
charge even when only the sample suffix is saved, preventing quick load from
creating capacity that the live timeline did not have. Version-6/7 records
remain readable with charges derived from their saved tails.

Actual backend playback and reconstruction match all 11,175 statically decoded
sounds: 10,688 PCM starts and 2,912 retained tails. An independent periodic
interval analysis finds no individual sound exceeding either backend limit
under infinite repetition; the largest reference count is 64. These results
cover individual sounds at 1x, not concurrent game activity or native browser
cost. The [admission tests and corpus method](../testing.md#pcm-admission-and-checkpoint-charges)
also documented a subframe reconstruction limitation, now repaired below. Native
CPU/allocation, sustained browser pressure and actual mixed-output clipping
remain acceptance work.

Capturing midway through a PCM frame formerly discarded its fractional age.
For a one-second 4 Hz wave captured at 125 ms, restoration still retained a
sample after the uninterrupted wave had ended. At capacity that changed which
subsequent onset was admitted. Version 9 retains a bounded integer frame phase,
so repeated capture/restore preserves frame selection and floored expiry without
rounding through nanoseconds. A negotiated extension carries the fraction through
both protocols to Web Audio's buffer offset, also fixing fractional replay on
pause and reconnect. Older checkpoints and pages retain their whole-frame
interpretation. [Regression evidence](../testing.md#fractional-pcm-reconstruction)
distinguishes verified position/accounting from native rendering, which
[now matches exactly](../testing.md#native-audio-rendering-acceptance).

#### KTF speed-change clock continuity

The KTF Java/C client originally multiplied all time since `clockBase` by the
latest speed, so changing speed changed time that had already elapsed. An
authored manual-clock reproduction at one second moved audio time backward to
500 ms when switching to 0.5x, after which pause failed with an invalid clock;
switching to 2x instead jumped to two seconds and immediately consumed a note
with 100 ms remaining. The complete Host/session setter path did not rebase the
origin, while native KTF's `SpeedClock` preserved the instant in both cases.

The repair had to preserve the current guest instant and change only its future
rate, including paused clips and checkpoint clock relationships. That was a
prerequisite for trustworthy event timestamps and independent of the browser's
arrival-time scheduling repair. It rebases both active and prepared origins at
one Host instant, with nonbackward fractional rounding and transactional range
refusal, and keeps the checkpoint representation. A separate regression showed
that shared `ClampSpeed` accepted NaN and corrupted `SpeedClock`; NaN now
selects 1. Two real KTF scenes each switched through 0.5x, 2x and 1x, kept
MIDI/PCM, restored checkpoints and executed the next tick. All six measured
boundary deltas were forward and below 9 microseconds, instead of the prior
large jumps. Local anonymous results: `build/sound-speed/runtime.jsonl`; stderr
was empty. This is clock and continuation evidence, not a listening comparison.

### Bounded decoding

Repaired. The original two-byte single-leaf Huffman reproduction expanded to
8 MiB; a safe regression confirmed that 8 MiB plus one was also allocated.
The [decoder contract](../audio.md#decoder-resource-limits) now checks declared
lengths before allocation and shares byte, record, chunk, output-event, PCM and
SysEx budgets across the whole file. Hard failures cannot become partial success
through the parser's ordinary malformed-tail tolerance. `Decode` exposes the
cause through `backend.Audio.Load`; `Play` keeps its silent-failure contract.

Implementation review also reproduced signed setup-length overflow and wrapped
event times. Length readers now refuse quantities outside their integer range;
track, gate and layer arithmetic is checked in 64 bits before narrowing.
Boundary-size valid input remains accepted. The tests use small private budgets
for aggregate cases; no hostile multi-gigabyte allocation was executed.

Separate before/after binaries scanned the same seven local carrier folders.
All 11,175 carrier-local unique sounds have identical full output hashes and
metrics: KTF 5,976, LGT 3,628 and SKT 1,571. The hash includes ordered event fields,
timestamps, PCM samples and SysEx bytes. Per-file measured maxima are:

| Resource | Maximum |
| --- | ---: |
| Raw file bytes | 63,778 |
| Top-level / total nested chunks | 6 / 20 |
| Decoded sequence bytes | 28,543 |
| Parsed / playable event records | 6,494 / 12,569 |
| PCM bytes summed over triggers | 763,800 |
| Largest PCM trigger | 145,196 |
| Output SysEx bytes | 13,184 |

There were no decoder errors, panics, diagnostic preflight refusals or oversized
members. Coverage excludes 1,014 KTF ZIP-member read failures: 927 checksum
errors and 87 other read errors. The older audit silently skipped these same
reads; sound membership and counts are unchanged. The new scanner reports exit
2 for these exclusions, while the complete output comparison passes. No
compressed score tracks appeared, so authored tests cover that dialect's bounds.
This input-boundary repair does not establish the APK report's cause.

The subsequent [admission repair](../audio.md#loaded-sound-resources) also caps
the combined payload of 256 loaded sounds, using the checkpoint's
1,048,576-entry and 128 MiB limits and reserving possible active keys. Failed
admission leaves handles and playing peers unchanged, and authored buffers are
copied after acceptance so small subslices cannot retain oversized caller
allocations. A separate reproduction grew 501 active-key records from 250
repeated passes of one key; held-key replacement and zero-velocity release now
match the output. Gates and the six-scene smoke check are in
[repair validation runs](#repair-validation-runs). Diagnostics and comparison:
`build/sound-bounds/`; maintained tests are described in
[the test guide](../testing.md#smaf-decoder-bounds).

### Corpus evidence

Seven carrier-labelled local library folders were scanned, excluding hidden QA
copies. ZIP traversal handled prepended JAR headers, descended up to four levels
and bounded members at 64 MiB; none exceeded that bound. Input counts can include
duplicate packages. Sound hashes were deduplicated within each carrier group.

| Group | ZIP/JAR inputs | Inputs with SMAF | Unique SMAF | With MIDI | With PCM | Neither |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| KTF | 300 | 275 | 5,976 | 2,632 | 3,499 | 21 |
| LGT | 131 | 114 | 3,628 | 1,494 | 2,145 | 8 |
| SKT | 106 | 92 | 1,571 | 775 | 829 | 7 |

All 11,175 carrier-local unique SMAF files parsed without a returned error;
emitted events passed order/range/basic-wave checks. Mixed files count in both
MIDI and PCM columns. The 36 files without audible events are classified below;
partial parsing can succeed, so these are not fidelity or full-decoding results.
Database/native-array/custom-packed/generated sounds are outside this scan.

Twelve-semitone RPN requests occurred in 33/37/5 KTF/LGT/SKT files; pedal-on
values in 29/40/0; and PCM volume events in 2,950/984/772. Presence does not prove
audible damage: a control can request a default, or affect no sounding voice.
Discovered wave encodings were mono ADPCM and four mono 8-bit unsigned score
waves in each of the KTF/LGT groups. No unsupported embedded wave encoding was
found. Two standalone MIDI headers in the KTF group need usage classification;
the load path is SMAF-only.

#### Sounds without audible events

A follow-up scan reproduced all 36 carrier-local records (35 distinct byte
strings). An independent size-aware cursor read all 38 of their sequences
through EOS with nothing left over; none is empty or truncated, and every
dialect parses. What they lack is something the current decoder can turn into
sound:

| Why nothing sounds | KTF | LGT | SKT | Total |
| --- | ---: | ---: | ---: | ---: |
| HPS controls and Yamaha SysEx only, no note or wave trigger | 11 | 0 | 1 | 12 |
| Mobile stream note selects a wave the file does not carry | 10 | 7 | 6 | 23 |
| Mobile stream note in a file with no embedded wave | 0 | 1 | 0 | 1 |

Each of the 23 carries one supported mono ADPCM wave numbered 1, and its
note-zero triggers sit on channel 9 (21 files) or 15 (two files), which the
current channel-plus-one mapping turns into waves 10 and 16. That explains the
silence without establishing the intended assignment: page 43 of the
[SMAF specification](https://img.atwiki.jp/mmfuta/attach/19/78/SMAF3.05.pdf#page=43)
leaves assigning stream waves to the implementation, and a fallback to the only
wave would be a guess at that contract. The single LGT record has no wave to
fall back to. The twelve HPS files hold device commands (`43 03 90 Bn`/`Cn`
headers) whose meaning is not inferred from their bytes. The original runtime
or SDK is the evidence still needed for all three groups.

On 2026-11-01 channel 9's stream notes took the note-plus-one numbering
([stream notes on channel 9](../audio.md#stream-notes-on-channel-9)), and the
21 files whose triggers sit on channel 9 play their wave 1. The two on channel
15, the LGT record without a wave and the twelve HPS files remain silent.

Classifying them exposed the [HPS exclusive framing](../audio.md#hps-exclusive-messages)
defect. Across 2,721 HPS files with 7,763 sequences, an independent cursor
found 27,639 sized sequence messages, 82 of them with an `F7` inside the device
data (KTF 51, LGT 18, SKT 13). Reading to that `F7` invented 15,360–230,400
duration units in 30 sequences across 27 records (KTF 18, LGT 3, SKT 6): one to
fifteen minutes at their 4 ms timebase, with note, control and SysEx counts
unchanged. Every HPS setup chunk starts with `FF F0`. In 2,644 the declared
sizes end exactly at the chunk end; in the other 77 (KTF 60, LGT 13, SKT 4) the
first message's last declared byte is `7F` where `F7` belongs, so the repaired
reader emits nothing from that chunk, as before. Whether `7F` is a vendor
terminator is unverified.

After the repair, the same 11,175 records keep every note, wave and PCM size;
2,676 change output, each explained by 16,115 added setup messages (KTF 10,859,
LGT 1,327, SKT 3,929), sequence messages without their size byte, or removed
delays, and the decoded timelines match the independent cursor in every HPS
sequence. The repair does not make any of the 36 audible. Anonymous scans,
the frozen pre-repair decoder and the comparison are under
`build/sound-empty-classification/`; no game asset was copied or changed.

### Execution and validation

Six fresh host sessions ran at normal speed with in-memory saves, twelve-second
windows and three short confirm-key presses. Archive SHA-256 prefixes identify
the local inputs without naming games:

| Group | Archive prefix | MIDI starts | PCM starts |
| --- | --- | ---: | ---: |
| LGT | `87b04639cdfef6cc` | 9 | 1 |
| LGT | `3fd665ab33be4555` | 0 | 0 |
| LGT | `ea94cfa48b214c55` | 0 | 0 |
| SKT | `8bf2f80c0723fd97` | 307 | 0 |
| SKT | `e3276ce8557c1d26` | 0 | 5 |
| SKT | `14a62a8521a0d434` | 160 | 1 |

All advanced frames without a start, tick or input error. The two silent LGT
scenes are inconclusive. These are host-output checks, not Android load,
mixed-output or listening tests; no real SGS scene was exercised.

Focused sound/media Go checks produced 79 passing test/subtest results and two
skipped opt-in corpus checks; the scan above supplied corpus coverage. The
focused web audio/settings/session/frame suite passed 86 tests. Both browser
engines again passed the repaired twelve-note rendering check on a simulated
90 ms clock. Nine local Go diagnostic tests, including four additional volume
subcases, reproduced the remaining defects above. Their sources and results are
ignored under `build/sound-audit/`; their asserted outcomes described defects of
the time and are not permanent acceptance tests.

Full debug/release, race, vet and Android build/install validation for the
earlier repair is recorded in [APK audio timing](#apk-audio-timing); the audit
changed no product code. It required later ownership and control repairs to
cover simultaneous clips, stop/close, loop boundaries, reconnect and checkpoint
restore at both ends of the host protocol.

## APK audio timing

### Report and scope

On 2026-10-08 a user reported smeared music in the Android app while PC and
mobile-browser playback sounded normal. They confirmed the KTF variant and
estimated the app version as 0.5.0. The phone model, Android/WebView versions,
output device and exact comparison scene were not known.

The APK uses the same oscillator-based synthesizer as the web page, so changing
instrument banks would not address the timing defect reproduced below. The fix
uses no external sound assets or synthesis code.

### Reproduced defect

The published 0.5.0 APK and a build from `bf716b94` were exercised in a disposable
arm64 Android emulator using the same local KTF archive (SHA-256 prefix
`1379b56de66e`), isolated saves, normal speed and default volume. The emulator
ran Android 37.1 with WebView `153.0.8010.36`; the comparison used desktop
Chromium. This emulator does not advertise Android's low-latency audio feature.

Both contexts used 48 kHz. Desktop `baseLatency` was 5.33 ms; WebView reported
90.83 ms and its `currentTime` usually advanced by 90.67 ms. In the old client,
notes started and stopped at the current render-clock reading. Distinct arrivals
within one large output block therefore acquired the same scheduled time.
For the measured opening music, the mean absolute difference between received
MIDI gate duration and render-clock duration was 30.67 ms in the 0.5.0 APK,
35.34 ms in the current baseline APK, and 1.75 ms in desktop Chromium. These
numbers measure client scheduling, not fidelity to the original handset score.
No outbound audio shedding or long page tasks were recorded in those APK runs.

After the repair, a separate run measured actual oscillator start/stop times:
186 melodic releases had a mean gate-duration error of 1.61 ms relative to
arrival spacing. The maximum was 100.53 ms, so this is a reduction in timing
error, not a guarantee against an output stall. Excluding percussion from the
old measurements gives means of 31.67 ms for 0.5.0 and 36.79 ms for the current
baseline APK. Capture lengths and note counts differ between runs.

Release handling had a second defect: it canceled future gain automation and
read `AudioParam.value` to choose the release level. That value follows the
render clock, which may not have reached the scheduled attack, so a release
could cut an attack or start from the initial gain of 1 instead of the note's
intended level. A newly authored sequence of twelve short sine notes, captured
directly from WebView's mixed PCM through an AudioWorklet, peaked at 0.649 in
0.5.0 and at 0.109 after the repair, consistent with the requested velocity,
channel volume and stereo pan. An idle capture kept all twelve pulses. With a
10 ms RMS window and a 0.003 activity threshold, their active lengths were
60–70 ms after the repair, against 40–120 ms in the 0.5.0 capture; these
include the release tail, and the JavaScript timer used to request 35 ms gates
is itself subject to delay. The capture precedes Android's speaker/output
processing and is not a listening test on the reporter's phone.

The Web Audio specification describes `currentTime` as the next render block's
time, with scheduled operations using that timeline. See the
[Web Audio specification](https://www.w3.org/TR/webaudio-1.1/#dom-baseaudiocontext-currenttime)
and [audio scheduling guidance](https://web.dev/articles/audio-scheduling).

### Repair

`web/audio.js` preserves event arrival spacing with the monotonic page clock,
anchored ahead of the audio render clock; melody, percussion, pitch bends and
sampled effects share this mapping. It adds one reported output buffer of lead,
with a 10 ms floor and 250 ms cap, and bounds drift to a further 100 ms;
corrections trim excess drift without moving a release before its attack.
Context state changes and timeline replacement clear the anchor. Stopping a game
or loading a checkpoint still cancels queued sources immediately.

Melodic release reconstructs the scheduled attack/decay level and keeps the
partial ramp before fading out, instead of reading a stale instantaneous gain.
The waveform families, percussion model, volume defaults and server protocol
were unchanged. The service-worker shell version advanced so cached clients
received the repair. The later presentation clock (`timing=1`) superseded this
mapping for timed batches; it still schedules untimed ones
([presentation timestamps](../audio.md#presentation-timestamps-and-recovery)).

### Validation and remaining limits

`web/audio-timing.test.mjs` covers coarse-clock spacing, short-note attack and
decay, shared PCM/percussion/bend timing, drift correction, stalls and reset.
The existing audio tests cover activation, interrupted/stalled contexts,
percussion retriggers and stopping all pending sources.

The browser check renders twelve 35 ms notes against a simulated 90 ms clock
using the browser's real OfflineAudioContext. Every note must have an audible
body and a silent following rest. Run against a server serving the repaired
client:

```sh
PLAYWRIGHT_MODULE=/path/to/playwright/index.mjs node web/acceptance/audio-timing.mjs http://127.0.0.1:11541 chromium
PLAYWRIGHT_MODULE=/path/to/playwright/index.mjs node web/acceptance/audio-timing.mjs http://127.0.0.1:11541 webkit
```

The repaired release APK was also installed and exercised with the local KTF
archive and an authored PCM capture. This establishes a device-dependent
scheduling defect and its repair, not that every difference in the original
report has the same cause. A physical-phone comparison with the reporter's
scene, matching volumes and output route, was still needed.

Validation passed on 2026-10-08: `make test` (including 278 Node tests),
`make test-debug`, `go test -race ./internal/...`, `go vet ./...`, the Chromium
and WebKit audio-render checks above, and the Android release build/install.

The change preserves spacing between arrivals, not the score timestamps lost
before transport. Events already collected into one server batch, network
stalls, dropped audio batches and device underruns remained separate limits.
The scheduling lead also increases response latency, particularly on an output
with a large buffer. Richer instrument synthesis remained separate work.

## Repair validation runs

The ownership, gain, pause, lifecycle, control and listener repairs of
2026-10-08 and 2026-10-09 each ran the same six-scene smoke check: six local
archive scenes (two KTF, one LGT and three SKT), each for twelve seconds with
three confirm inputs, followed where possible by a checkpoint restore. The
ownership, MIDP lifecycle, channel-control, string-identity, MIDI,
decoder-budget, listener and transitive-interface slices also recorded passing
`make test`, `make test-debug`, `go test -race ./internal/...`, `go vet ./...`
and both `CGO_ENABLED=0` server profiles. No real SGS scene or physical phone
was exercised by these checks.

| Slice | Smoke-check result | Further evidence | Logs |
| --- | --- | --- | --- |
| Ownership | Owned MIDI or PCM in all six, no start, tick or input error; five restored and continued | — | `build/sound-ownership/` |
| Pause | Same five restores and one refusal, no errors (`runtime-pause-final.jsonl`) | A playback regression check, not evidence that the scenes exercised every pause call | `build/sound-ownership/` |
| MIDP lifecycle | Five restores, same refusal, no execution or input errors (`runtime-lifecycle-final.jsonl`) | `make test` ran 313 Node tests; page and wire protocol unchanged | `build/sound-midp/` |
| Live channel controls | — | 321 Node tests; ten browser runs (controllers, resume, gain, ownership, coarse timing) in both engines | `build/sound-controls/` |
| String identity | MIDI/PCM output and five restores kept; refusal unchanged | 321 Node tests | `build/sound-identity/` |
| MIDI sustain/RPN/reset | Output and five restores kept; refusal unchanged | 330 Node tests; nine MIDI scenarios per browser and the five earlier browser scripts in both engines | `build/sound-midi-state/` |
| Decoder budgets and admission | Five restores; refusal unchanged | Unchanged corpus output and bounded fuzzing ([bounded decoding](#bounded-decoding)) | `build/sound-bounds/` |
| WIPI Display factory | Exposed a second refusal in the same SKT scene; five restored | — | `build/sound-wipi-display/runtime.jsonl` |
| Bounded catch-up | All six restore and execute the next tick; the formerly refused scene keeps its MIDI output; stderr empty | Establishes the sampled checkpoint route, not physical listening | `build/sound-catchup/runtime.jsonl` |
| SKT WIPI listeners | All six keep output, restore and continue; stderr empty | 330 Node tests | `build/sound-wipi-listener/` |
| Transitive interfaces | Six-scene continuation passes | Separate Java and derived-listener JAR regressions | `build/sound-interface/` |

The refusal in the slices before the Display fix was one SKT WIPI scene whose default
Display had no MIDP owner while the platform validator required one. It
reproduced with the original audio implementation, so it was a pre-existing
display-state defect rather than an ownership regression, and the scene did not
count as a successful checkpoint acceptance. The fixture test had kept an owner
from an initialized MIDP display and did not cover this factory path. The
[Display fix](../audio-ownership.md#checkpoint-display-and-audio-catch-up)
accepted the ownerless WIPI Display, after which the same scene was refused by
the audio catch-up guard: it counted every note start and stop in the score,
including those the cursor had consumed, and their product exceeded the work
limit although little playback work was pending. Raising the limit would not
have corrected that estimate; the bounded calculation of due work did.

The live channel-control browser runs measured, in each engine, a maximum
sample error of 5.960464477539063e-8 across seven controller scenarios against
independent native graphs. Held RMS was about 0.09743595 before a controller
mute and after recovery, zero while volume or expression was zero, and
0.02455079 at level 32/127; pan moved the sounding signal between channels, and
peer owners and PCM kept their reference output. These fixtures establish
controller behavior, not physical-phone or handset-timbre acceptance. The MIDI
sustain slice's nine scenarios passed at the same maximum error, and its
JSON/binary reconstruction and legacy flattening tests verified parameter
ordering, released-key ownership and the larger bounded replay
([MIDI verification](../testing.md#midi-sustain-and-parameters)).

The string-identity slice verified canonical literals, native constants,
`String.intern()` and retained event names through heap restoration with
authored JVM classes and the MIDP lifecycle JAR. Resource-limit, concurrent,
malformed-restore and backing-allocation tests passed, and reverting either
text-detachment fix made its memory-retention test fail.

## Frontier cadence

On 2026-10-11 a brief comparison of 0.5.1, 0.5.2 and the then main branch,
each driven through its own release server and page in headless Chromium for
30 seconds of key presses, found the server's CPU unchanged and the page's up
by 11–36%. Part of the rise was sound messages: a timed page was sent its
frontier at every tick, so most of the messages it decoded and checked said
only that the clock had moved (34 of 59 sound messages a second on the
sound-heavy KTF title, and all 22 on the LGT title playing nothing). The runner
now sends a frontier alone at most every 100 ms after the last sound message,
at once after a longer gap, and not at all while its send queue is full. A shed
frontier had asked for a whole reconstruction although it carried nothing to
lose.

| Title | Sound messages a second, 0.5.1 / before / after | Browser CPU, 0.5.1 / before / after (cores) |
| --- | --- | --- |
| KTF, sound-heavy | 25 / 59 / 25 | 0.098 / 0.114 / 0.106 |
| SKT | 10 / 57 / 14 | 0.121 / 0.166 / 0.133 |
| LGT, playing nothing | 0.5 / 22 / 8 | 0.042 / 0.057 / 0.050 |

The browser figures include the keypad change in `web/README.md` that removed a
layout per press, so they are the two together. `web/acceptance/audio-live.mjs`
on the same three archives, 45 seconds each with keys mashed, debug servers
before and after:

| Title | Batches | Re-anchored | Events over 100 ms late | Recovery requests |
| --- | --- | --- | --- | --- |
| KTF, sound-heavy | 2,727 → 1,116 | 0 → 1 | 0 → 0 | 0 → 0 |
| SKT | 2,615 → 630 | 0 → 0 | 0 → 0 | 0 → 0 |
| LGT, server ticks stall | 1,365 → 401 | 13 → 9 | 56 → 19 | 1 → 1 |

Each cell is one run, and runs of one build differ by about a tenth on the
browser figures. The KTF title's one re-anchor is a batch with one event that
arrived 14 ms late; the page moved the anchor and played it that much later,
as it does for any batch up to 200 ms late.

## FM voices

<a id="fm-voices-2026-11-01"></a>

On 2026-11-01 the page's MIDI half moved from one oscillator per note to an FM
synthesizer that plays the voices scores define for themselves. The question
came from listening, not from a defect: the oscillators chose a waveform by
program family, while the music was written for FM chips.

What the files carry. The 2026-10-09 corpus records already showed that every
note-bearing sound but thirteen has a setup chunk (KTF 2,623 of 2,632, LGT 1,490
of 1,494, SKT 775 of 775). Reading those messages on one handset title gave
`43 03` definitions keyed by exactly the bank and program its tracks select,
drum voices included; one mobile title gave `43 79 06 7F 01` definitions. With
the decoder in place, a 2026-11-01 pass over the local archives (unique sounds;
KTF 7,300, LGT 3,140) found:

| | KTF | LGT |
| --- | ---: | ---: |
| Note-ons | 1,104,616 | 596,940 |
| Playing the file's own voice | 945,046 (85.6%) | 458,770 (76.9%) |
| Drum note-ons / with a file voice | 271,408 / 156,873 | 143,969 / 34,554 |
| Voice definitions | 16,552 | 5,666 |
| Four-operator definitions | 3,832 | 3,822 |
| Operators naming a wave past 7 | 4,188 | 3,888 |

The SKT archives' sounds sit where this pass did not look and are not counted.
Message prefixes seen in setup chunks besides the two voice forms: the bulk
wave blocks `43 79 06|07 7F 03` (KTF 457, LGT 511), the device commands
`7F 07`, `7F 7F` and `7F 00 value`, and a handful of `43 05` messages, none
read.

Decisions. The voices are read by the Go decoder, bounded, and travel as a
canonical encoding; the page does not interpret Yamaha bytes. A note names its
voice through the note-on's unused program and value fields rather than new
event fields, so event lists keep their checkpoint shape; only a sounding
note's voice is new (audio state version 10). Definitions are re-sent before
any reconstructed note, rebuilt from a restored score's events. The synthesizer
runs in an AudioWorklet where the page is a secure context and in a
ScriptProcessor where it is not, so a plain-HTTP page on the network hears the
same voices rather than the old oscillators. The modulation and feedback scales
follow the FM family's convention; whether the MA chips match it is not known,
and nothing was compared with a handset. The first listening check is the
user's.

Validation on 2026-11-01: the Go decoder, backend and web host tests, the
existing web audio suite moved to the synthesizer's commands, new synthesizer
and host tests, `go vet`, and the full Go suite in both profiles with the race
detector over the audio, backend, web host and session packages. Every unique
local SMAF sound (10,827) is admitted or refused exactly as before: the same
twenty empty sounds are refused. Five hundred ticks of each of 428 KTF and LGT
archives end on the same screen digest and exit state with and without the
change (424 compared; four start in neither). A quick save written by the
previous build loads in this one on all three platforms, and this build's own
quick saves round-trip. The live session passes in Chromium and WebKit, and in
Chromium with the worklet hidden ([live audio](../testing.md#live-audio-session-acceptance)).

A review of the change found that lanes stayed with clips that had ended, so
a long session could leave a new channel silent; that a reconstruction dropped
channel modulation, now part of the channel state the server replays (still
audio state version 10); that a stopped worklet's replacement lost the voices
and lane bends; that versions 6–9 could restore records carrying voice events;
and that restored version 6–9 sounds play stand-ins until loaded again, not
"for one note". Voice lookup became a map, and an operator stepping a cycle or
more per sample keeps its phase within one cycle. The server's and page's
reconstruction ceiling rose to 262,144 events for the voice definitions.

What could be checked without a handset is whether the voices sound the notes
the scores ask for. Twelve handset songs and sixteen mobile songs were rendered
offline through the synthesizer, one lane per channel, and the chroma of the
85 ms after each note-on that plays a file's own voice was compared with the
note's pitch class, allowing for each carrier's multiple. Where a fundamental
is at least 400 Hz, so that the analysis separates semitones, the strongest
pitch class is the note's in 88.5% of 549 handset notes, and every other one is
its third harmonic; in the mobile songs, whose channels often play chords, the
note is among the three strongest classes in 95.2% of 3,814 notes and one
semitone off in 0.7%. No note window was silent. Below 400 Hz the analysis
cannot resolve a semitone, and the apparent one-semitone misses there vanish
above it. Whether the timbres sound like a handset is the remaining question,
and only listening answers it; renders of four songs are under
`build/fm-listen/`.

## Sampled instruments in mobile scores

On 2026-12-22, at `48dc960`, an offline investigation traced the
[voice selection](../audio.md#the-files-own-voices) that currently reaches
the page with slot zero. Temporary Go overlays observed the raw bank,
program, key and selected slot inside the decoder. A second pass through
the ordinary decoder returned the same aggregate counts. Playback code
and checkpoints were unchanged.

The scan covered 743 local KTF, LGT and SKT archives, following nested
ZIPs to four levels and deduplicating complete SMAF members by SHA-256.
It found 13,792 distinct sounds. Ninety entries in two archives could not
be opened. These are file counts and nonzero note-ons over a single
decode of each file. They measure neither time in play nor audibility.

Of 2,202,072 note-ons, 406,981 used stand-ins. Matching the active voice
before General MIDI remapping gave the following split.

| Source for a stand-in | Melody | Percussion | Total |
| --- | ---: | ---: | ---: |
| Sample present in the same file | 44,029 | 22,657 | 66,686 |
| Chip ROM selection | 303 | 250,091 | 250,394 |
| Remaining stand-ins | 79,359 | 10,542 | 89,901 |

Only 2,759 of the 121,978 stand-in hits on keys 42, 44 and 46 selected
local data. Another 115,723 selected ROM. Improving those hits requires
better stand-ins even after local sample support.

### Matching a voice to its samples

The [MA-5 Authoring Tool manual, pp. 66–70](https://manuals.plus/m/66bfe529849a714a1d213edf827619a5c58de8170e50de271d0a9ea7e8cb2892.pdf#page=67)
describes seven ROM waves, user wave IDs, the frequency at note 60 for a
normal voice and equal loop and end points for a one-shot. The following
byte layout is inferred from local files. Offsets exclude MIDI framing.

- In `43 79 06|07 7F 01`, bytes 5–8 select bank MSB, bank LSB, program
  and drum key. Look up the original key before the kit default. Using the
  mapped key instead changed the selection of 2,094 local sample hits.
  The same lookup reproduced every observed mobile FM slot's presence.
- Byte 9 equal to 1 selected a 16-byte body. Unpack the data from byte
  10 using the existing seven-bit convention for form `06`. Form `07`
  stores it directly. Two other definitions had types 2 and 3 and
  different lengths. Leave them out of this interpretation.
- Within the body, read frequency, loop point and end point as big-endian
  pairs at offsets 0, 11 and 13. Body byte 15 held either `80`–`86`
  (8,445 ROM definitions) or a local ID (1,423 definitions). Masking off
  the high bit would falsely match 19,870 ROM hits to local samples.
- In `43 79 06|07 7F 03`, byte 5 is the local ID, byte 6 matches the
  low two bits of body byte 3 and data starts at byte 7. Unpack only
  form `06`. All 1,423 local definitions found their ID in that file.
  With the ID shifted by one in either direction only 354 or 366 matched.
  All observed definitions were at time zero. An implementation must
  still scope IDs by owner and respect redefinitions in score order.

Of 942 files with 1,400 wave blocks, 940 selected at least one block.
Tag zero accounted for 66,575 hits. The end point was at most twice the
unpacked byte length in all 1,418 tag-zero definitions, versus only 35
with little-endian fields. There were 21,121 in-range one-shots, 34,186
in-range loop candidates and 11,268 hits whose end point equalled the
frame count. Keep that last boundary distinct from the last valid index.
Tags 2 and 3 accounted for the other 111 local hits. Their coding and
the exact loop boundary still need independent confirmation.

### Decoder, transfer and replay checks

The 347 distinct tag-zero payloads included 36 identical across the two
packing forms. The existing ADPCM decoder's low-nibble-first order gave
lower absolute DC offset on 342 of 347. Median absolute offset was 34
signed 16-bit counts, versus 4,901 with the nibbles swapped. An isolated
browser decoder matched all 1,555,756 Go samples in Chromium 153 and
WebKit 26.6. In both engines, 59 distinct drum payload, rate and length
combinations rendered twice through `PageAudio.waveBuffer` and a 48 kHz
offline context. Every pair reused its buffer and produced nonzero output
with maximum repeat error below `1e-8`. This tested sample conversion and
reuse. Drum tuning, envelope levels and handset fidelity remain open.

Loading the decoded scores into the backend and encoding the first batch
with the protocol 2 collector already sent all 1,400 blocks as SysEx.
Their median cost per fresh connection was 3,235 bytes and the maximum
was 9,297. Re-encoding the same batch with definitions retained cost 5
bytes per block. The page currently ignores SysEx. On six selected scores,
capturing audio state, restoring it and decoding the reconstructed output
on a fresh connection recovered the FM definitions and held notes but
none of the sampled voice definitions or wave blocks. Simply interpreting
the initial SysEx on the page would therefore fail after restoration.

For a first playback test, 19,077 in-range one-shots were drums. Of these,
12,927 hits in 220 scores used the last decoded frame as the end point
and fit the existing 200 ms drum slot at the declared rate. For 3,869
of them the gate also covered the entire sample. Use those to check
pitch and level before deciding how key-off affects shorter gates.

Keep lookup in Go, send selected compressed data once in place of raw
setup for a capable page, and restore definitions before their notes.
Retain the music mixer, note budget and per-owner stop semantics. A
decoded Float32 copy of the selected tag-zero blocks would need a median
22,480 bytes per score and at most 64,912, before Web Audio copies and
object overhead. Using the current voiced note format adds two bytes per
hit. Removing seven-bit packing could save 333,048 bytes across one cold
pass of the 936 affected scores, against 133,150 extra note bytes. This
estimate excludes new headers and reconnects. With a warm cache the note
cost recurs. Measure complete sessions before changing the protocol.

### Playback and cost after implementation

The same 13,792 scores were decoded after adding
[sampled instruments and substitutes](../audio.md#sampled-instruments-and-drum-selectors).
Of the 66,686 notes selecting local waves, 24,791 play a single strike
and 41,784 repeat a melodic loop. This counts the 22,632 supported
percussion notes as strikes regardless of the loop fields. The 111
remaining notes use tags 2 or 3. Of the strikes, 3,351 percussion notes
have more than 200 ms of source data at the declared rate. Their tails
can outlast the window for admitting a resumed hit.

Seven substitute drums cover 95,965 hits on extended keys. Their choice
and pitch follow the ordinary kit keys associated with those selectors
in the files. The 27 individual program settings cover 53,423 of 79,568
melodic notes still using substitutes. Three files lost 180 redundant
ambience layers when their sampled instruments became available. All
1,795,091 file-defined FM notes kept their source. Rendering 2,048 frames
of each of 1,025 distinct FM definitions from the comparison packets
gave identical output before and after, covering all eight algorithms.

For each score, a local probe encoded one timed protocol 2 batch, then
encoded it again with definitions retained. The collector received all
events except PCM waves. The comparison excludes WebSocket framing,
clock-only messages, pictures and the page download.

| Encoding | First batch, bytes | Repeat, bytes |
| --- | ---: | ---: |
| Earlier FM support | 45,964,869 | 39,184,987 |
| Versioned instruments without compact notes | 44,867,201 | 39,425,052 |
| Versioned instruments with compact notes | 41,412,809 | 35,970,660 |

Suppressing duplicate raw setup alone increased repeat traffic. Encoding
the channel in the opcode when pitch equals note saved two bytes per
voiced hit. Against the first row the totals fell 9.9% and 8.2%.
Three individual scores grew on first transmission by at most 2,783
bytes and two grew on repeat by at most 7 bytes. The four changed
client modules together grew by 3,341 bytes when compressed separately
with gzip level 6. The largest compressed instrument set was 8,127
bytes. Across 938 scores containing supported definitions the decoded
16-bit arrays used a median 11,150 bytes and at most 32,454 bytes per
score, excluding object overhead.

Chromium and WebKit decoded 407 distinct instrument definitions through
the page's decoder. All 1,732,518 frames matched the Go decoder through
the declared exclusive end. A sampled drum and a melodic loop produced
stereo output in both hosts without allocating a buffer source. Of the
938 scores, 936 actually sounded a sampled instrument. Capturing and
restoring each at a sampled note reconstructed 1,871 sampled note starts
across those scores with the required definitions already in place.

The browser MIDI controller check caught a kick that faded too soon to
distinguish its natural decay from All Notes Off. Restoring a longer
initial decay exposed a second problem. Ignoring key-off inside every
substitute drum also suppressed the channel release. The page already
handles individual stand-in note-offs, so the synthesizer now honors
the releases that reach it. The unchanged controller check passed in
the worklet and script hosts on both engines.

A separate short-gate check compared an extended kick on key 17 with
the ordinary kick on 36. The [MA-5 manual, p. 67](https://manuals.plus/m/66bfe529849a714a1d213edf827619a5c58de8170e50de271d0a9ea7e8cb2892.pdf#page=67)
describes XOF as ignoring key-off. The selector discarded this flag on
all 95,965 extended hits. With a 40 ms gate at 48 kHz the worklet's
100–150 ms kick RMS fell 38.83 dB below the ordinary kick. Preserving
XOF in the selector brought the difference to 0 dB in Chromium and
WebKit through both rendering paths. A separate channel release still
overrides XOF.

The same scan found 182 sampled drum gates shorter than both the source
duration and 200 ms with XOF clear. A 200 ms test sample with release
rate 15, keyed off at 20 ms, had fallen silent before 100 ms. Replaying
it as held at that point revived it. The live page now owns the release
tail. Reconnect and checkpoint restore both omit the released hit while
retaining the XOF control. The 182 gates measure exposure, not audible
restarts.

Using General MIDI substitutes as keys also collapsed 25 simultaneous
pairs across three scores. For example, keys 31 and 47 both reached
the page as 47, so the second hit canceled the first before rendering.
Tracking file voices by the original mobile drum key removed all 25
collisions on the same 13,792 scores. The plain MIDI path retains the
shared tom key.

An offline comparison replayed six 12-second selections at 48 kHz in
128-frame blocks. The two renderers alternated, with three warm-ups
and five timed plays each per selection. The sum of the six medians
fell from 4,691 to 4,134 ms in Chromium and from 2,735 to 2,305 ms in
WebKit. Other checks ran concurrently. Chromium's absolute times varied
considerably. Repeating it with the opposite starting order gave 2,510
and 2,191 ms. These are elapsed synthesis times. They exclude the page
mixer, network and device playback and cannot establish phone power use.

The six selected archives reached the same acceptance stages as before.
One SKT archive lacked a Java manifest and skipped that sound stage on
both passes. Live Chromium sessions produced measurable output for all
six after setting volume in temporary saves where needed. An SKT session
played sampled drums, melodic loops, extended percussion and FM together
in both browsers and both hosts. These checks establish signal and
control behavior. Exact handset tuning and mix remain unverified.

### Pitch filtering and loop envelopes

On 2026-12-22 the same 13,792 distinct scores yielded 41,784 melodic
loop notes. At note-on, 242 would read more than 44,100 source frames
per second and 150 would exceed 48,000. The fastest reached 62,929.
Linear interpolation alone let harmonics above the output Nyquist
frequency fold back into the mix. A 32-tap filter keeps the cost per
frame bounded and requires no second copy of the waveform.

For each affected loop and pitch, a local probe separated the periodic
source harmonics above the output Nyquist frequency by discrete Fourier
projection. It rendered those harmonics alone and the complete loop at
the same pitch, with a flat envelope and no vibrato. It discarded 128
frames and measured 8,192. Dividing the first mean square by the second
matches levels within each renderer. The table gives the mean of those
ratios across notes in decibels. This isolates folding of high source
harmonics in the repeat region. It excludes attacks and later bends.

| Output | Notes | Distinct loop and rate pairs | Linear | Filtered |
| --- | ---: | ---: | ---: | ---: |
| 44.1 kHz | 242 | 35 | −26.9 dB | −41.5 dB |
| 48 kHz | 150 | 17 | −28.4 dB | −44.6 dB |

Every pair improved by this measure. The median level of the complete
loop rose by 0.21 and 0.23 dB respectively. Separately, a 12 kHz FM
carrier modulated at 18 kHz folded its upper sideband onto 18 kHz at
48 kHz. Rendering at twice the rate and filtering the sum reduced that
component by 39.5 dB. The 6 kHz sideband changed by +0.17 dB and the
carrier by +0.01 dB. Chromium and WebKit agreed at both test rates
with the tone frequencies scaled in proportion to the output rate.

The renderer selects voices by operator frequency, waveform, feedback
and modulator level. At their written pitches without bends, 135,884 of
1,532,905 melodic notes with file-defined FM patches selected the higher
rate at 48 kHz. The following offline test held 24 notes, half with four
operators, for two seconds in 128-frame blocks. The two implementations
alternated, with two warm-ups and seven timed runs each. Entries give
median elapsed milliseconds on the development machine. These timings
exclude the page mixer and give no measure of phone power consumption.

| Voices at double rate | Chromium before | Chromium after | WebKit before | WebKit after |
| ---: | ---: | ---: | ---: | ---: |
| 0 | 43.2 | 44.9 | 41 | 44 |
| 4 | 42.9 | 56.1 | 41 | 53 |
| 24 | 44.9 | 105.8 | 43 | 91 |

The score's rate, level and envelope varied even for the same ROM
selector. Comparing the decoded records with the original register
bytes matched all 154,126 ordinary and 95,965 extended hits. Selector
numbers 0–6 use the most frequent rate and total level observed at each
representative key to anchor the existing substitutes.

| Kit key | 36 | 38 | 45 | 42 | 46 | 51 | 49 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Rate in Hz | 12,000 | 19,000 | 12,500 | 15,000 | 15,500 | 16,000 | 13,200 |
| Total level | 4 | 4 | 4 | 16 | 12 | 12 | 0 |

The [MA-5 manual, p. 67](https://manuals.plus/m/66bfe529849a714a1d213edf827619a5c58de8170e50de271d0a9ea7e8cb2892.pdf#page=67)
describes XOF, the zero sustain rate and the interaction of SUS with
MIDI Hold 1. The bit assignments in the sample register are inferred.
All 18 XOF loop notes in three scores had moving decay and sustain
stages. Forcing release at every gate cut those tails short. Ignoring
every XOF gate would let a stationary loop ring indefinitely. The
regression covers both extremes and a zero decay rate with an immediate
transition to sustain. All 156 observed sample releases under the pedal
had SUS set. Authored controls with SUS clear check individual and
channel releases, pedal up and checkpoint reconstruction.

The affected local set covered 12 KTF, ten LGT and three SKT archives.
The same 136 checks passed before and after. Two checks skipped on
both runs. One LGT screen kept changing before input, and one SKT
archive lacked the Java manifest required by the sound check. The
comparison matched archive hashes and normalized the baseline's
absolute library path to the relative path in the second report.

## PCM tracks that end before their samples

On 2026-11-03 internal testing found one KTF title's sound effects ending about
half a second early, which led to measuring, for every local SMAF sound, how far
its PCM runs past the end of its event list. The pass decoded each distinct SMAF member of
the zip and JAR archives under the local KTF, LGT and SKT trees with the
repository's decoder (6,844, 3,012 and 1,016 distinct files) and compared, for
each sound with a supported PCM audio track, the latest end of a triggered
sample (its start plus its decoded length) with the sound's last event.

| | KTF | LGT | SKT |
| --- | ---: | ---: | ---: |
| Sounds with a PCM track | 3,324 | 845 | 512 |
| PCM only / with a score track too | 3,150 / 174 | 836 / 9 | 484 / 28 |
| PCM-only sounds whose sample runs past the end | 1,637 | 535 | 272 |
| … by 201–600 ms | 1,618 | 534 | 266 |
| With a score track, sample past the end | 8 | 0 | 4 |

Where a sample runs past the end, it does so by 507 ms at the median and 509 ms
at the ninetieth percentile, on all three carriers. That title's 38 sounds
include 11 that end 505–508 ms before their samples do. A constant
half second across carriers and publishers points to an authoring tool that
ends the sequence a fixed time before the sample, not to a decoding error: a
wrong sampling rate would scale with the sample's length rather than add a
constant. The part past the end is sound. Of the 2,409 sounds whose sample runs
more than 200 ms past the end, 20 are near silence there (peak below 1,000);
the median power past the end is 0.50, 0.49 and 0.42 of the power before it on
KTF, LGT and SKT, and the median peak past the end is about 26,000 of 32,767.

What changed. A sound made only of PCM tracks now ends at its last sample's
end when that is after its sequences, so its length, completion notification,
one-shot stop and repeat point follow what it plays. The specification's
playback guideline recommends muting at the sequence end
([contract evidence](#pcm-contract-evidence)); a player that did so would cut
the last half second of thousands of effects on every handset, which is why the
sample is played out and the length follows it. Whether a handset reports
completion at the sequence end or after the sample is still unknown. A sound
with a score keeps the score's end, because that is where a looping piece
starts again: the twelve in the table's last row have a PCM sample past it,
and 161 KTF, 243 LGT and 1 SKT sounds a stream wave. A first version extended
every PCM track's end, and an authored SKT test that loops a 400 ms score over
a ten-second sample caught the moved repeat point; the rule was narrowed to
sounds without a score. A review then pointed out that a looping PCM-only
effect would still restart half a second later each pass, a quarter slower for
a two-second loop, so its end is now marked and a repeat starts again where the
sequences end; only the last pass waits for the samples.

Validation: authored decoder tests for a sample longer and shorter than its
sequence and for a missing wave; the PCM control timelines whose expected end
moved to their sample's; and 500 ticks of each of the 89 archives in the local
KTF, LGT and SKT trees with and without the change. Every KTF and LGT screen
digest and exit state is the same; the six SKT archives that differ also differ
between three runs of the unchanged build, whose SKT runs are paced by the wall
clock. The census program is under `build/_atr-length/`.
