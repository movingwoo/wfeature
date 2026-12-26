# SKT Java platform

`internal/platform/skt` loads SKT Java archives and composes the shared JVM,
MIDP, WIPI Java, and SKVM/vendor surfaces. [JVM](jvm.md) describes execution;
[LCDUI](lcdui.md) describes screens and drawing; [SKT history](history/skt.md)
keeps call traces, compatibility investigations, and dated acceptance results.
The separate GNEX/GVM path is documented in [sgs.md](sgs.md); its development
remains paused.

## Loading and lifecycle

An SKT container holds `<id>.jar` beside `<id>.msd`. The loader validates the
descriptor, JAR entries, class names, sizes, and paths. Every other container
entry except `.jar`, `.msd`, `.mod` and `.wmr` files is installed as the
title's own file under its bare name, so `XFile` finds it through the resource
fallback; a JAR entry of the same name wins. Secondary JARs remain installed
files. `XFile(String, String)` reads a bounded, read-only entry from a named
resource JAR; it does not interpret the second string as a file mode or add
secondary classes to the primary class path. A main class that extends
`org.kwis.msp.lcdui.Jlet` runs on the WIPI Java layer in `internal/api/wipi`,
whose classes subclass their MIDP counterparts. An archive with an `.SGS` body
starts through `StartScript` instead ([sgs.md](sgs.md)).

MIDP `Display.isColor()` and `numColors()` report the 24-bit display.
`Graphics` supports solid and dotted outlines and preserves the stroke style
in a quick save. WIPI `HandsetProperty` returns the session's subscriber
number for both identity keys. Its other values come from the shared handset
property table. WIPI `Volume` uses the device output setting.

MIDlet lifecycle work enters through bounded event processing. Guest Java
threads run independently of Host ticks. Their first uncaught asynchronous
error is retained and returned at the next `RunPending` boundary. Terminal
transitions close JVM waits and release audio waits. An exception that escapes
a Host-entered guest callback (paint, key, serial Runnable, command, listener)
ends that callback, not the MIDlet (`uncaught.go`). Lifecycle callbacks are not
absorbed: a `MIDletStateChangeException` from the initial `startApp` pauses
until retry, and a runtime exception forces cleanup and destroys the runtime.

**A title whose start completed is resumed, not started again**
(`resumeStarted`). A Jlet is resumed through its `resumeApp`, as KTF and LGT
resume theirs. A MIDlet is resumed through a `resumeApp` it declares itself,
which MIDP does not have, and one without it is made active with no callback.
MIDP reactivates a MIDlet through `startApp`, and that is what this runtime
did before 0.6.0, but the SKT titles were not written for it: 56 of the 93 local
MIDlets declare their own `resumeApp`, and a second `startApp` started a
thread it had already started, built a second game beside the first or ended
the title. Only a deferred initial start is tried again through `startApp`.
An exception a `resumeApp` lets out ends that callback, as one from a paint or
a key does, and not the title. The screen is then queued for a full repaint,
as a handset redrew it after whatever covered it, unless the title is about to
draw anyway — a paint already queued, or a serial call its frame loop hands
itself back through — where a second paint would start a second frame loop.
Two recognized class sets that recreate their Canvas and workers on every
`startApp` keep their earlier correction (`skt.resume_without_start`), which
calls nothing on a resume — neither their `resumeApp` nor the repaint
([first investigation](history/skt.md#skt-resume-2026-09-30)).

**A title's own `resumeRequest` is answered by the same rule.** MIDP has the
application manager answer it by moving the MIDlet to the active state, which
it does through `startApp`; here the request resumes a paused MIDlet as a Host
resume does, through its `resumeApp` and without a second `startApp`, and a
`notifyPaused` before it calls no `pauseApp`. This differs from the
specification on purpose and has nothing local to check it against: of the 642
local archives, none of the 634 that could be read holds the string
`resumeRequest` (the eight that could not are KTF and LGT ones), and none of
the 2,327 classes of the 96 SKT titles parked in the 0.6.0 review refers to
`resumeRequest` or `notifyPaused`, where the same scan of the class files'
constant pools and code finds `notifyDestroyed`, a title ending itself, in 58
classes of 51 of the titles (the ignored `build/_review-273/lifecycle_scan.py`,
which prints these counts). A title found to pause
itself and ask to come back through `startApp` would get the registry's
`skt.resume_through_start`, which answers its request through `startApp` as it
answers a Host resume.

Two local MIDlets are written for MIDP's reactivation: a park ends a thread
of theirs, and their `startApp` starts that same `Thread` object again once
`isAlive()` says it has ended, which the language refuses and the handset VM
they were written for allowed. Their class sets select
`skt.resume_through_start`: a resume runs their `startApp` again, and their
VM starts a finished thread again (`jvm.Options.RestartableThreads`); a thread
still running is refused as before. Every other title keeps the rule above:
the same two changes as a rule left 91 of the 96 local archives playing on
after a park, where the rule leaves 94 and the exception brings back the other
two. On the earlier runtime an immediate reconnect could call `startApp`
before the old loop saw its stop flag, leaving two loops running. Both titles
played at their usual rate with a 100 ms park.

The repaint after a resume resets the one screen Graphics while a title that
draws through it from its own thread, pushing frames with `XDisplay.refresh`,
can be drawing: each native handed that Graphics, or a `com.skt.m.Graphics2D`
made over it, holds its state lock for the call, and the reset takes it too
(`screenStateMu`), so the two take turns call by call. A thread that sets a
clip and then draws can still find the paint's clip between the two calls, as
a handset's threads could. The state lock comes before the render lock that
guards the pixels, and nothing waits for it while holding the render lock: the
`Toolkit` class initializer, which asks for the screen Graphics on a title's
first read of a `Toolkit` field, did, and stopped for good against a draw on
the screen from another of the title's threads. The same pause grace lets a
Jlet's timer thread exit before its `resumeApp` starts another.
[Resume compatibility](history/skt.md#skt-resume-2026-11-10)

Thread state belongs to the Thread object. Only active threads and the main
thread remain roots; completion and failed starts preserve restart prohibition
without retaining inactive roots. A VM built with `RestartableThreads` starts a
finished thread again on a fresh state, and the run that ended unregisters
only itself, not a run started in the moment between. Untimed `Thread.join()`
supports multiple waiters, interruption, and VM shutdown. Joining a live cooperative thread is
explicitly unsupported. `VM.Close` does not wait for arbitrary Host native calls.

After `pauseApp` and its queued lifecycle notifications finish, a Host pause
allows existing workers up to 100 ms to exit. Remaining JVM-owned workers
suspend at their next bytecode or wait boundary. A checkpoint holds the same
boundary independently. A restored Host pause suspends workers before their
first instruction. On a host reconnect, the two `skt.resume_through_start`
revisions wait for the retiring workers before `startApp` can re-enable their
loops. The wait uses the host call bound. Other reconnect and destroy callbacks
run with workers available. A native callback reentering the VM to join a worker
waits for completion, interruption or closure throughout suspension.
The guest wall clock continues to reflect elapsed time.

## Java and device surfaces

The runtime installs its library declarations from Go. CLDC `DataInput` and
`DataOutput` interfaces, assignability, and floating-point stream methods are
covered by class fixtures and a packaged MIDlet. Float/double output uses
canonical NaN encodings. The default charset is EUC-KR: `String.getBytes`,
the byte constructors and `com.xce.io.ByteToCharEUC_KR` share one decoder.

`System.getProperty` answers the MIDP names and the handset properties `MIN`,
`m.MIN`, `m.VENDER`, `m.MODEL`, `m.MONDEL`, `m.CARRIER`, `m.COLOR`,
`m.SK_VM`, `m.EXT_SW`, `m.TYPE` and `com.xce.wipi.version`. `m.SKT_API` stays
null on purpose. The subscriber number comes from `-number` on the server or
`WFEATURE_PHONE_NUMBER`; a runtime takes it once, when it is built, and answers
that number for the whole session, and `m.CARRIER` is derived from its prefix
(`subscriberCarrier`). With an explicitly selected handset, recognized license
methods run their original digest comparison against the key in the descriptor.
Their quick saves require the same handset. With the default handset, the
recognized methods keep their existing compatibility correction. See
[SKT license checks](authentication.md#skt-license-checks).

An authored MIDlet computes a synthetic checksum from its handset and service
inputs. Its fixed descriptor key accepts the matching handset and rejects a
different one. A local four-generation check exited on its first tick with an
explicit mismatch. Its implicit-handset session stayed active for 150 ticks
and restored a quick save produced by the previous implementation.

The SKVM surface includes supported file, graphics, fixed-point math, audio,
and device-property APIs. Missing methods and deliberate stubs remain bounded
by their documented callers; a successful class lookup does not establish
complete semantics. `SISImage` answers no frame, and the 3D classes keep state
without a rasterizer. Network, SMS, calls, and phonebook APIs do not provide a
live carrier service. See [network policy](network.md).

The cheat engine works on a synthetic address space built over the object
graph (`heapmap.go`, `heapread.go`), and a write watch observes the
interpreter's own stores (`watch.go`). `runskt -cheat` attaches the console;
[cli.md](cli.md#runskt) lists the other diagnostic flags.

## Graphics and input

MIDP Canvas and high-level LCDUI paths provide the supported screen, image,
font, repaint, clipping, and input contracts. Normal clipping is count-based.
`Display.callSerially` runs one Runnable per Host pass. `XDisplay.refresh`
limits producer loops to 60 refreshes per guest second, scaled by the selected
speed. This supplies pacing for loops without sleeps; slower drawing already
counts toward the interval. See the
[gameplay QA evidence](history/skt.md#gameplay-qa-2026-09-20-skt-refresh-driven-speed).
An exact Java-class fingerprint can enable the recorded inclusive `setClip`
exception; a legacy profile string alone cannot. The selected correction does
not change WIPI Graphics, `clipRect`, fills, or image dimensions. See
[compatibility registry](platform-compatibility.md).

WIPI `Graphics.getRGBPixels` hands each pixel out as `0x00RRGGBB`, the form the
specification gives (it carried the surface's alpha in the top byte, so an
opaque pixel compared unequal to the colour drawn), and reads the surface under
the lock a title's drawing takes. `getRGBPixels` and `setRGBPixels` read their
last argument as the element stride between rows, 0 meaning the width. The
specification calls it bytes per line, and the KTF platform reads it that way (a
pitch of a quarter of it, nothing copied when that is shorter than the width).
The one local SKT title that has them passes 1 with a `w*h` array, which neither
reading copies as a packed picture, from a method nothing in the title calls;
what the handset did is not settled, and no reachable code depends on it. A
stride shorter than the width overlaps the rows in the array, a later row
overwriting an earlier one; the read writes each element once, so its work is
bounded by the array.

Since 2026-11-05 SKT's WIPI `Graphics` also answers what KTF answers for
`copyArea`, `drawPolygon`, `setPixel`, `getPixel` (`0x00RRGGBB`, translated,
not clipped), the colour components, `setXORMode`/`isXORMode` and
`setStrokeStyle`/`getStrokeStyle`, and `Image.createImage(Image)` is an
editable copy with the mask turned white, as the specification says
(`internal/api/wipi/graphics.go`). They are built from the MIDP calls the
platform already registers. **XOR mode reaches every drawing call** — the
rectangles, lines, curves, text, `drawChar`, both `drawImage` forms,
`setPixel`, `drawPolygon` and `copyArea` — by drawing the platform's own call
onto a scratch picture and inverting each covered pixel once, by its coverage
at a picture's blended edge; KTF inverts on every write, so where two strokes
of one call meet (a rectangle's corners) KTF leaves the pixel and SKT inverts
it. The stroke style is kept and answered but lines stay solid, as on KTF.
`reset` and the start of every paint put XOR mode off and the stroke back to
SOLID, as a new Graphics has them; SKT reuses one screen Graphics for the
session. `getGrayScale` and the byte forms `getPixels`/`setPixels` are not
served: KTF's gray-scale answer is the packed colour where the specification
says the grey level, and the byte form is a handset's own LCD format, which
for a display answering 24 bits a pixel is not settled. Where KTF is lenient
and the specification would throw or clip (a stroke style other than SOLID or
DOTTED, polygon arrays of different lengths), SKT is lenient too
([history](history/coverage.md#cross-platform-parity-2026-11-05-skt-graphics)).

`Canvas.getHeight()` reports the display less 16 rows (`canvasReservedRows`),
because the corpus adds those rows back; the framebuffer and the `XDisplay`
`width`, `height` and `height2` fields still answer the whole display, and
drawing is not clipped to the smaller rectangle. A WIPI `Card` reports the
display.

Repaints requested from a serial Runnable wait for the next Host pass and run
before the next Runnable. This lets paint consume input arriving between
animation updates. MIDP Canvas callbacks receive handset code `190` for the
Host's Call key (`10`); WIPI Cards receive `-10`. See the
[input and tile investigation](history/skt.md#skt-qa-2026-09-29) for reproduction and tests.
The Call mapping was also exercised in two additional games; the
[cross-archive audit](history/skt.md#skt-qa-2026-09-29-cross-archive-call-verification)
records the evidence and its limits. It is an observed handset mapping, not a
universal MIDP Call constant. A Canvas without MIDP commands receives the first
soft key as menu code `129`. A Jlet session translates Host keys once into the
`EventQueue` game-key values the titles compare against (`wipiKeyOfDevice`),
and its soft keys reach the Card as keys rather than commands.

The runtime has Canvas pointer handlers, but the shared SKT session does not
offer browser pointer input. Host keyboard/IME entry supports known active
editors, including an append-only vendor component whose API cannot return its
existing value. Constraints and UTF-16 limits remain authoritative, and Host
text must be encodable in KSC5601; other characters are refused. See
[native text input](native-text-input.md) for the supported targets and limits.

Display selection follows resource-name evidence. `skt.PackagedScreen` reads
path components ending in `_<width>`, counting only the widths 128, 176, 240
and 320 (a suffix such as `_120` is ignored rather than counted against them);
when every counted component agrees and at least two state it, it selects
128x160, 176x208, 240x320 or 320x480. An SKT descriptor declares no screen
size. Without a size from resources, the [registry](platform-compatibility.md#registered-fixes)
can select 128×146, 128×160, 176×178 or 176×220 for a recognized fixed Java layout.
A Host's `-screen` flag or page setting overrides the selection.
Supplying `-screen 320x240` is a diagnostic override, not proof that a
package declares landscape operation.

## Saves and sound

MIDP RMS and vendor files share the Host save boundary. A Jlet's WIPI `File`,
`FileSystem` and `DataBase` use the same boundary and answer as
[the WIPI storage contract](wipi-storage.md) says: `FileSystem` answers about
the `fs/` paths `XFile` uses, the directories `mkdir` made are a list at
`wipi/directories`, and a database is `jdb/<name>` with an index at
`jdb/.index` (see [the WIPI library](../internal/api/wipi/README.md#storage)).
`XFile.READ_RESOURCE` (8) opens the immutable packaged bytes and keeps an
independent read cursor even when the save contains a file at the same path.
Restoring a checkpoint reopens that resource at its saved cursor.

`XFile` keys live under `fs/` beside RMS. A writable open of a missing path
creates the file: an empty one that every later read sees at once — `exists`
and `isFile` answer true, `filesize` and `sizeOf` 0, a later open finds it —
and that is stored no later than the handle's flush or close or the end of the
session. That is
`XFile` with the write bit, WIPI `File` `WRITE`, `READ_WRITE` and
`WRITE_TRUNC`, and `com.xce.io.FileOutputStream`, appending or not. A
read-only open of a missing path is an `IOException` and makes nothing.
Error-aware stores report read failures as guest storage exceptions. Record
decoding rejects truncation and trailing bytes. [RMS](rms.md) describes record
identity and layout; [save integrity](session.md#save-integrity) describes
Host contracts.

**A path is one file for the whole session.** Every handle on it — an
`XFile`, a WIPI `File`, the input stream a `File` opens, the
`com.xce.io` streams built on `XFile` — reads and writes the same bytes with
a position of its own, under every spelling of the path (`/save`, `save`,
`./save`). A write or a truncation is therefore seen at once by every later
read: `XFile.exists` and `filesize`, `FileSystem.exists`, `isFile` and
`sizeOf`, a new open, and a handle or stream already open. A handle with a
copy of its own would answer with the file as it was stored until that copy
was closed, and its close could store the older copy over another handle's
write.

**Saves are stored at the points the KTF, LGT and SKT file layers share, and
at no other:** the title's flush or close of a handle stores its path as every
handle has left it; a truncating open stores the empty file at the open; a
removal is stored when it is made; a quick save stores what is not stored yet
before it records anything; and the end of the session — the Host's destroy,
the title's `notifyDestroyed` or `System.exit`, or a failure that ends it —
stores every file not stored yet and retries every RMS write the store
refused. A store the Host refused leaves the file dirty, and the next of those
points writes it again; `XFile`'s flush and close answer nothing, and a WIPI
output stream reports the refusal as an `IOException`. Nothing stores on a
timer, a pause, a resume or a tick. A session a quick load replaces stores its
writes in the load's own step and nothing after it.

WIPI `File` modes are the specification's enumeration, not the `XFile` bits
of the handle underneath: 1 `READ_ONLY`, 2 `WRITE` (writing starts at the end
of an existing file), 3 `WRITE_TRUNC` (the open empties the file and stores the
empty file there and then, so a close with nothing written, or no close at
all, leaves it empty) and 4 `READ_WRITE`; any other mode is an `IOException`.
`File.read` answers -1 at the end of the file, where `XFile.read` answers 0.
`com.xce.io.FileOutputStream(String)` and `(String, false)` start the file
over as their java.io counterparts do — a truncating open, through the private
`XFile.truncate`, which leaves an existing empty file rather than a removed
one — and `(String, true)` appends; `FileInputStream.read` of zero bytes
answers 0. `XFile`'s own modes never truncate. An `XFile` write that would
grow a file past 16 MiB (`xFileMaxBytes`) fails with -1, so a seek far past the
end cannot make the process allocate gigabytes, and `fsavail` still reports
512 KiB; a WIPI `File` holds at most the contract's 4 MiB, and its write past
that, through the `File` or its stream, is `IOException`. One write of more
than 1 MiB is refused before that, with `RecordStoreFullException`, by the
array bound the RMS path shares
([review](history/skt.md#skt-storage-review-2026-10-22)).

**A removed file is gone, not empty.** `XFile.unlink` and `FileSystem.remove`
make the path absent to every later read: `exists` and `isFile` answer false,
`filesize` and `sizeOf` answer -1, a read-only open throws `IOException`, and a
handle still open on it reads an empty file. The removal stores, in one batch,
the emptied file and the path on `fs/.removed` — the key and form of the KTF
guest filesystem's list, names joined by newlines, each the path of the save key
below `fs/` — so the path stays absent in later sessions, a packaged file of the
same name included. Opening the path for writing again brings it back as an
empty file, and a write through a handle left open on it brings it back holding
what was written; the store that writes it takes the name off the list in the
same batch as its bytes. Removing a name that does not exist changes and stores
nothing: `unlink` answers 0, as it always did; `remove(name)` throws the
`IOException` the specification gives a missing file, and `remove(name, flag)`
returns, as the contract has the flagged form do. Removing a file made or
written in this session that never reached the store, and that the archive does
not package, stores nothing either, since a later session would not find it. A
name with a line break cannot go on the list, so nothing is removed: `unlink`
answers -1 for it and both forms of `remove` throw `IOException` for such a
file, the specification's answer for a file it could not remove. A removal the
store refuses stands for the session and waits for the session's end, as a
refused write does; `remove`
reports it with an `IOException`, and `unlink` answers 0. An empty file an
earlier build's `unlink` left behind is a present empty file: nothing records
which empty files were removals. `/.removed` and paths below it are refused, as
the list's own key.

The missing-name answers rest on the local corpus rather than a handset. A
2026-10-17 scan of its 91 distinct SKT archives (79 Java, 12 SGS) found 3
`FileSystem.remove` call sites, all in one title, each behind the title's own
`isFile` check and inside a handler that catches `Exception`, so throwing for a
missing name changes nothing a title does. It found 44 `XFile.unlink` call
sites in 17 titles, every one discarding the answer; 41 sit inside a handler
and the other 3 in methods whose callers catch `Exception`. The specification
does not describe `XFile`, so `unlink` keeps its answer. The three `remove`
call sites are the unflagged form, whose answer the WIPI storage contract now
gives every platform.

An SGS save load that cannot read `nv/data` stops the script with the error
rather than handing the title zeros it would save over its progress.

Audio requests use the guest timeline and shared sink boundary. MIDI messages
and sampled-audio buffers prove software delivery, not audible playback on a
phone. One recorded MIDlet route proves an in-game save, fresh-runtime reload,
and restoration to the same map checkpoint. That result does not cover every
archive or the Jlet path.

## Quick save and quick load

SKT Java/MIDP/WIPI sessions, and GNEX/GVM SGS sessions, are recorded between
rounds and restored through the shared checkpoint envelope, the CLI `run`
command and the page's keypad controls, without replaying startup. A load
leaves ordinary saves where they are, per
[the shared rule](architecture.md#quick-load-and-ordinary-saves). The state
recorded, the refusals and the limits are in [SKT checkpoints](skt-checkpoints.md).
A file handle's record holds its path, mode, open state and position and no
bytes; a load puts every handle on one path back on the path's one file, read
from the current saves (the removal list, the save, the packaged file), and
records written before files were shared restore the same way. A handle the
record had open for writing does not make its file again when the current
saves do not have it, since a removal made after the quick save is the later
write; a write through the handle brings the file back.

## Validation and limits

Run the [standard gates and opt-in probes](testing.md). Newly authored JARs
cover lifecycle, streams, threads, clipping, and supported input; their
sources and rebuild commands are in
[the fixture README](../internal/platform/skt/testdata/README.md). The
SKVM fixture's regeneration command remains in
[SKT history](history/skt.md#implementation-validation).

Known limits include Java SIS image decoding, absent 3D rasterizers, incomplete
vendor APIs, and no general browser pointer path. The available dated corpus
contained MIDlets rather than a real Jlet acceptance route. Jlet gameplay/save
verification, landscape package evidence, physical keyboard composition, and
audible playback still need the corresponding archives or human checks.
