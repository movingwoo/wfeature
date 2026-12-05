package ktf

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"time"

	"github.com/movingwoo/wfeature/internal/armcore"
	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
	"github.com/movingwoo/wfeature/internal/wipic"
)

// NativePlatform answers the earlier KTF package's platform surface.
//
// Where `native_client.go` maps a module and traps every slot so a run reports
// what the module asked for, this is the other half: the slots whose meaning
// has been established, answered. Everything else stays a trap, so a run still
// stops at the first slot that matters and names it. See docs/history/ktf.md, "An
// earlier KTF package".
//
// The surface has three parts, and they are not one table:
//
//   - The flat table below the module's load address. The module reaches it
//     through the word at ImageBase-4 and indexes it by byte offset. A static
//     sweep of the module finds sixteen slots reachable in its code, which is
//     the whole of this half.
//   - The object handed to the entry, whose first three vtable entries raise a
//     count, drop it and answer a query by number. The module keeps it in the
//     application object it builds and calls further methods on it.
//   - One object per interface number it queries. Each is a table of its own,
//     so what the module calls on one is recorded apart from every other.
type NativePlatform struct {
	client         *NativeClient
	archive        *NativeArchive
	clock          wipicrt.Clock
	authentication backend.AuthenticationStatus
	// pace is the same clock, kept in its own type so the rate can be changed
	// and a guest duration converted back to what it costs a Host. source is
	// the clock underneath it, which is what a probe drives.
	pace   *backend.SpeedClock
	source wipicrt.Clock
	// started is the guest's zero for its millisecond clock. The module reads
	// that clock, subtracts a saved reading and loops while the difference is
	// below a bound, so what it needs is a monotonic millisecond count rather
	// than a date.
	started       time.Time
	lastClockRead time.Time
	clockPolls    uint32
	// application is the object the module's factory built, which the module
	// asks the platform to hand back rather than threading through its own
	// calls.
	application uint32
	// files holds every open file by the object the module was handed, and
	// fileTable is the table all of those objects point at.
	files     map[uint32]*nativeOpenFile
	fileTable uint32
	// installed guards Install against a second pass, which would build a
	// second set of trap surfaces for the same tables.
	installed bool
	// screen is what the title draws into.
	screen *nativeScreen
	// A pending Host edit belongs to one active BREW text control.
	textEdit *nativeTextControlState
	// shapes is what the shape interface keeps: its pen, point size and clip.
	shapes *nativeShapes
	// screenWidth and screenHeight are the handset the title is told it runs
	// on. Zero is the platform's own; see SetScreen.
	screenWidth  int
	screenHeight int
	// images holds every image the title asked the factory for, by the object
	// it was handed back.
	images map[uint32]*nativeImage
	// listeners are the functions the module registered on the event sources.
	listeners []NativeListener
	// timedDue is when the service the title is waiting on finishes.
	timedDue     time.Time
	timedRunning bool
	// timers are pending one-shot callbacks, in expiry order.
	timers []nativeSchedule
	// opens records every open the module asked for.
	opens []NativeFileOpen
	// written holds what the title has written this session, by the key
	// nativeFileKey gives its name. It shadows the store's and the package's
	// copy of the same file, and a quick load starts it empty: what the
	// restored title reads by name is the file as it is now.
	written map[string][]byte
	// unsaved names the entries of written the store has not been given yet.
	// See NativePlatform.keep.
	unsaved map[string]bool
	// refused names the entries of written the store was given at an ordinary
	// boundary and would not take. That boundary does not ask again, and the
	// write is not forgotten either: see NativePlatform.storePending. An entry
	// of written is in the store unless it is named here or in unsaved.
	refused map[string]bool
	// saves is where those writes go to outlive the session.
	saves wipicrt.SaveStore
	// packaged is the package's files by the key their base name gives, built
	// the first time a name is not in the package as it was written. See
	// NativePlatform.packagedFile.
	packaged map[string]string
	// audio owns what the title plays, and clip is the one it has loaded.
	audio    *backend.Audio
	clip     backend.AudioHandle
	sounding bool
	// clipRefusals counts clips this platform would not play.
	clipRefusals int
	// messages holds the status lines the title asked the handset to show.
	messages []string
	// resources holds the title's parsed resource files by the name it asked
	// for them under, with a nil entry for a name that is not one. See
	// native_resource.go.
	resources map[string]*nativeResourceFile
	// resourceNotes records every resource request this platform could not
	// answer, in order. A title that asks for a number its file does not carry
	// reads whatever the platform handed back, so the note is what turns the
	// fault that follows into the request that caused it.
	resourceNotes []string
	// storeFailures counts writes the store refused.
	storeFailures int
	// fileFailure is what the file interface's error report answers. See
	// nativeFileLastError.
	fileFailure uint32
	// posted holds the events the title has sent itself and not yet been given
	// back. See nativeObjectPostEvent.
	posted []nativePostedEvent
	// colours holds what the title set through nativeScreenColour, by the item
	// number it named. Nothing draws with them yet; they are kept because the
	// call that sets them is on the route to a screen this platform can not
	// yet put text on, and a colour recorded is a colour that call is not
	// silently losing.
	colours map[uint32]uint32
}

// The flat platform table, by the byte offset the module indexes it with.
// Nothing here is named in the module: the numbering is not the one the
// descriptor package's kernel table uses, where the allocator sits at 20.
const (
	// nativeSlotAllocate takes a size in r0 and returns a block. It is the
	// first thing the module calls, before anything else exists.
	nativeSlotAllocate = 0x68
	// nativeSlotFree gives one back.
	nativeSlotFree = 0x6c
	// nativeSlotReallocate takes a block and a size and answers a block of the
	// new size holding what fits. Its call site is what names it: the module
	// reads a pointer out of its own structure, asks for one byte more than the
	// string it is about to copy in, stores the answer back over the pointer
	// and gives up if it is null.
	nativeSlotReallocate = 0x74
	// nativeSlotInitial is called once, with three zeroes, immediately after
	// the module caches the platform table, and its result is kept in the
	// application object. What it answers is not established; answering zero
	// has not stopped a run yet.
	nativeSlotInitial = 0x8c
	// nativeSlotMilliseconds answers a millisecond clock. One call site saves
	// a reading and spins until a later one is 2,000 higher; another seeds the
	// module's own generator with it.
	nativeSlotMilliseconds = 0xac
	// nativeSlotElapsed answers the same millisecond clock as the slot beside
	// it, and is the one a later module reads. It takes nothing — the module
	// reaches it through the veneer that calls through r0, which leaves no
	// register for an argument — and every one of its 59 call sites does the
	// same thing with the answer: subtract a reading it saved, compare the
	// difference against an interval of its own, and save a fresh reading when
	// the interval has passed. So what it has to be is monotonic milliseconds,
	// and this platform has one of those already.
	nativeSlotElapsed = 0xb0
	// nativeSlotSeconds and nativeSlotDate are BREW's GETTIMESECONDS and
	// GETJULIANDATE: the local time in seconds since BREW's epoch, and a
	// count of those seconds as a date. A later title keeps the time of day
	// it reads through the two when a game starts, and a trap's zero left it
	// reading the date out of whatever its stack held.
	nativeSlotSeconds = 0xb4
	nativeSlotDate    = 0xb8
	// nativeSlotCurrentApplication answers with the object the module's
	// factory built. The module asks for it from thirty-nine call sites rather
	// than carrying it, and reads the fields it set on it itself.
	nativeSlotCurrentApplication = 0xc0
)

// The vtable of the object handed to the module's entry, by byte offset.
const (
	nativeObjectAddRef         = 0x00
	nativeObjectRelease        = 0x04
	nativeObjectQueryInterface = 0x08
	// nativeObjectSchedule takes an interval, a function and a context, and
	// the title's start event ends by calling it. What it registers is the
	// title's frame: the function it hands over reads the clock and steps the
	// game, so a run that never calls it back sees a title that loaded its
	// data and then did nothing.
	nativeObjectSchedule = 0x2c
	// nativeObjectDisplayInfo fills a caller-supplied record. Its first two
	// halfwords are taken as a size and kept; the halfword at 0xe is kept
	// beside it.
	nativeObjectDisplayInfo = 0x10
	// nativeObjectActiveApplet is BREW's ActiveApplet, the ClassID of the
	// applet in front. One later title compares it with its own before it
	// reads the handset's identity, and the title is the only applet here.
	nativeObjectActiveApplet = 0x20
)

// The interface numbers the module queries, in the order it asks for them.
const (
	// nativeInterfaceApplication is queried by the class factory while it
	// builds the application object, and the module checks the pointer it
	// passed rather than the result.
	nativeInterfaceApplication = 0x1001001
	// nativeInterfaceMemory is asked how much memory is free and whether a
	// given size can be had. The module walks it down from 64KB by halves
	// looking for the largest block it can keep.
	nativeInterfaceMemory = 0x1001002
	// nativeInterfaceFile is asked for the title's own resource files by
	// name.
	nativeInterfaceFile = 0x1001003
	// nativeInterfaceEventSource and nativeInterfaceSecondEventSource are the
	// two the module hands a function and a context to, and then waits on: one
	// of the two functions it registers clears the flag its own modal wait
	// spins on. Which events each carries is not established, so nothing is
	// delivered through them yet.
	// nativeInterfaceSound is the player the title hands SMAF files to, and
	// the source that reports the end of one.
	nativeInterfaceSound = 0x1002000
	// nativeInterfaceTimed is the service the title starts with a duration in
	// milliseconds and then waits on: it sets a flag beside the call and
	// clears it only when this source reports the end.
	nativeInterfaceTimed = 0x100100b
)

// nativeSourceAddListener is the method both event sources take a function
// and a context through.
const nativeSourceAddListener = 0x08

// The memory interface's methods, by byte offset.
const (
	// nativeMemoryFits is asked with a size and answers whether it is
	// available.
	nativeMemoryFits = 0x18
	// nativeMemoryFree answers the free byte count.
	nativeMemoryFree = 0x1c
)

// nativeInterfaceSurface names the trap surface serving one interface number.
func nativeInterfaceSurface(identifier uint32) NativeSurface {
	return NativeSurface(fmt.Sprintf("interface %#x", identifier))
}

// NewNativePlatform prepares the platform half of the earlier package. A nil
// clock uses the wall clock, which is what a Host showing the title to a
// person wants; a probe measuring what the guest computes passes a
// ManualClock.
func NewNativePlatform(client *NativeClient, archive *NativeArchive, clock wipicrt.Clock) *NativePlatform {
	if clock == nil {
		clock = wipicrt.WallClock{}
	}
	pace := backend.NewSpeedClock(clock.Now)
	return &NativePlatform{
		client:  client,
		archive: archive,
		clock:   pace,
		pace:    pace,
		source:  clock,
		started: pace.Now(),
	}
}

// SetScreen names the handset the title is told it runs on, with zero for
// either side selecting the platform's own 240x320. It has the same contract
// as the descriptor package's Client.SetScreen — the size the display record
// reports and the size of the frame the title draws into are one answer, read
// from here by both — and it has to be called before Install builds the
// screen.
func (platform *NativePlatform) SetScreen(width, height int) {
	if platform == nil {
		return
	}
	platform.screenWidth = width
	platform.screenHeight = height
}

// screenSize is the handset to answer with, with the platform's own standing
// in for whatever was not chosen.
func (platform *NativePlatform) screenSize() (int, int) {
	width, height := wipicrt.RuntimeDisplayPixelWidth, wipicrt.RuntimeDisplayPixelHeight
	if platform != nil {
		if platform.archive != nil && platform.archive.compactDisplay {
			width, height = 120, 160
		}
		if platform.screenWidth > 0 && platform.screenHeight > 0 {
			width, height = platform.screenWidth, platform.screenHeight
		}
		if platform.client != nil && platform.client.directDisplay {
			width, height = min(width, nativeDisplayWidth), min(height, nativeDisplayHeight)
		}
	}
	return width, height
}

// Install registers every handler whose slot is established. It is called
// before the module runs, and again for nothing afterwards: the application
// object the module builds is read through the platform rather than bound
// here, so no handler has to be replaced once a run has started.
func (platform *NativePlatform) Install() error {
	if platform.installed {
		return nil
	}
	platform.installed = true
	client := platform.client
	client.servingBuiltins = true
	defer func() { client.servingBuiltins = false }()
	client.Serve(NativePlatformTable, nativeSlotAllocate, platform.allocate)
	client.Serve(NativePlatformTable, nativeSlotFree, platform.free)
	client.Serve(NativePlatformTable, nativeSlotReallocate, platform.reallocate)
	client.Serve(NativePlatformTable, nativeSlotInitial, nativeAnswerZero)
	client.Serve(NativePlatformTable, nativeSlotMilliseconds, platform.milliseconds)
	client.Serve(NativePlatformTable, nativeSlotElapsed, platform.milliseconds)
	client.Serve(NativePlatformTable, nativeSlotSeconds, platform.laterOnly(platform.seconds))
	client.Serve(NativePlatformTable, nativeSlotDate, platform.laterOnly(platform.date))
	client.Serve(NativePlatformTable, nativeSlotCurrentApplication, platform.currentApplication)
	client.Serve(NativePlatformTable, nativeSlotCreateObject, platform.createObject)

	client.Serve(NativeEntryObject, nativeObjectAddRef, nativeAnswerOne)
	client.Serve(NativeEntryObject, nativeObjectRelease, nativeAnswerOne)
	client.ServeQueryInterface(NativeEntryObject, nativeObjectQueryInterface)
	client.Serve(NativeEntryObject, nativeObjectDisplayInfo, platform.displayInfo)
	client.Serve(NativeEntryObject, nativeObjectActiveApplet, platform.activeApplet)
	client.Serve(NativeEntryObject, nativeObjectSchedule, platform.schedule)
	client.Serve(NativeEntryObject, nativeObjectPostEvent, platform.postEvent)
	client.Serve(NativeEntryObject, nativeObjectCancelTimer, platform.cancelTimer)
	client.Serve(NativeEntryObject, nativeObjectLoadResourceString, platform.loadResourceString)
	client.Serve(NativeEntryObject, nativeObjectLoadResource, platform.loadResource)
	client.Serve(NativeEntryObject, nativeObjectFreeResource, platform.freeResource)

	memory := nativeInterfaceSurface(nativeInterfaceMemory)
	client.Serve(memory, nativeMemoryFits, platform.memoryFits)
	client.Serve(memory, nativeMemoryFree, platform.memoryFree)
	platform.installMemoryStream()
	platform.installDatabase()
	platform.installTextControl()
	platform.installPictures()
	platform.installLibrary()
	platform.images = map[uint32]*nativeImage{}
	platform.installScreen()
	platform.installText()
	platform.installShapes()
	platform.installSound()
	platform.installTimed()
	platform.installNetwork()
	platform.installRemaining()
	for _, identifier := range []uint32{nativeInterfaceSound, nativeInterfaceTimed} {
		client.Serve(nativeInterfaceSurface(identifier), nativeSourceAddListener, platform.addListener(identifier))
	}
	return platform.installFiles()
}

func nativeAnswerZero(*armcore.Thread) (uint32, error) { return 0, nil }
func nativeAnswerOne(*armcore.Thread) (uint32, error)  { return 1, nil }

// allocate answers the platform table's allocator. A size of nothing is
// answered with null rather than refused, which is what BREW's own heap does
// with it: one title sizes each of its sounds from a table whose last entry is
// zero, keeps whatever it was handed and reads zero bytes into it.
func (platform *NativePlatform) allocate(thread *armcore.Thread) (uint32, error) {
	size, err := thread.Register(0)
	if err != nil {
		return 0, err
	}
	if size == 0 {
		return 0, nil
	}
	return platform.client.Allocate(size)
}

// free answers the platform table's deallocator. A pointer the platform never
// handed out is ignored rather than refused: the module frees what it built
// during a failed start-up too, and a run that stops on a stray free reports
// the free instead of what failed before it.
func (platform *NativePlatform) reallocate(thread *armcore.Thread) (uint32, error) {
	arguments, err := nativeArguments(thread, 2)
	if err != nil {
		return 0, err
	}
	return platform.client.Reallocate(arguments[0], arguments[1])
}

func (platform *NativePlatform) free(thread *armcore.Thread) (uint32, error) {
	address, err := thread.Register(0)
	if err != nil {
		return 0, err
	}
	platform.client.Free(address)
	return 0, nil
}

// activeApplet answers with the title's own ClassID.
func (platform *NativePlatform) activeApplet(*armcore.Thread) (uint32, error) {
	identifier, _ := platform.archive.ApplicationIdentifier()
	return identifier, nil
}

// milliseconds answers the module's clock.
func (platform *NativePlatform) milliseconds(*armcore.Thread) (uint32, error) {
	now := platform.clock.Now()
	if manual, ok := platform.source.(*wipicrt.ManualClock); ok {
		// A polling applet can remain inside one callback until elapsed time
		// changes. The host normally advances this clock between callbacks.
		if !now.Equal(platform.lastClockRead) {
			platform.clockPolls = 0
		}
		platform.clockPolls++
		if platform.clockPolls == 128 {
			manual.Advance(platform.pace.SourceDuration(time.Millisecond))
			now = platform.clock.Now()
			platform.clockPolls = 0
		}
		platform.lastClockRead = now
	}
	return uint32(now.Sub(platform.started) / time.Millisecond), nil
}

// nativeEpoch is where BREW counts its seconds from: the 6th of January 1980,
// where GPS time starts.
var nativeEpoch = time.Date(1980, time.January, 6, 0, 0, 0, 0, time.UTC)

// nativeDateSize is BREW's JulianType: year, month, day, hour, minute, second
// and day of the week, a halfword each.
const nativeDateSize = 14

// seconds answers GETTIMESECONDS.
func (platform *NativePlatform) seconds(*armcore.Thread) (uint32, error) {
	return platform.localSeconds(), nil
}

// localSeconds is the session's clock as BREW counts it: seconds since its
// epoch in the local time a handset shows, which is the zone the guest's Java
// calendar reads too.
func (platform *NativePlatform) localSeconds() uint32 {
	now := platform.clock.Now()
	_, offset := now.In(time.Local).Zone()
	seconds := int64(now.Sub(nativeEpoch)/time.Second) + int64(offset)
	return uint32(min(max(seconds, 0), math.MaxUint32))
}

// date answers GETJULIANDATE(seconds, date) by filling the date those seconds
// name, counted the way GETTIMESECONDS counts them. Zero seconds is the clock
// now. The day of the week counts from Monday.
func (platform *NativePlatform) date(thread *armcore.Thread) (uint32, error) {
	arguments, err := nativeArguments(thread, 2)
	if err != nil {
		return 0, err
	}
	seconds, out := arguments[0], arguments[1]
	if out == 0 {
		return 0, nil
	}
	if seconds == 0 {
		seconds = platform.localSeconds()
	}
	moment := nativeEpoch.Add(time.Duration(seconds) * time.Second)
	record := make([]byte, nativeDateSize)
	fields := []int{moment.Year(), int(moment.Month()), moment.Day(), moment.Hour(), moment.Minute(), moment.Second(), (int(moment.Weekday()) + 6) % 7}
	for index, value := range fields {
		binary.LittleEndian.PutUint16(record[2*index:], uint16(value))
	}
	if err := platform.client.core.Memory().Write(out, record); err != nil {
		return 0, fmt.Errorf("write KTF native date at %#x: %w", out, err)
	}
	return 0, nil
}

// currentApplication hands back the object the module's factory built.
func (platform *NativePlatform) currentApplication(*armcore.Thread) (uint32, error) {
	if platform.application != 0 {
		return platform.application, nil
	}
	// AEEApplet_New publishes its object through the factory's out parameter
	// before calling the module's initializer. That initializer can call
	// GET_APP_INSTANCE while CreateApplication is still on the guest stack.
	return platform.client.ReadWord(nativeApplicationOut)
}

// nativeDisplayRecordSize covers the halfwords the module reads out of the
// display record: a size at 0 and 2, and one more at 0xe.
const nativeDisplayRecordSize = 0x10

// displayInfo fills the record the module hands in. It reads the first two
// halfwords as a size and keeps them, and keeps the halfword at 0xe beside
// them; the rest of the record is not read by this title, so it is zeroed
// rather than invented.
func (platform *NativePlatform) displayInfo(thread *armcore.Thread) (uint32, error) {
	out, err := thread.Register(1)
	if err != nil {
		return 0, err
	}
	width, height := platform.screenSize()
	record := make([]byte, nativeDisplayRecordSize)
	binary.LittleEndian.PutUint16(record[0:], uint16(width))
	binary.LittleEndian.PutUint16(record[2:], uint16(height))
	binary.LittleEndian.PutUint16(record[0xe:], nativeDisplayBitsPerPixel)
	if err := platform.client.core.Memory().Write(out, record); err != nil {
		return 0, fmt.Errorf("write KTF native display record at %#x: %w", out, err)
	}
	return 1, nil
}

// nativeDisplayBitsPerPixel is what the descriptor package's display info
// reports, and this package's screen is the same handset's.
const nativeDisplayBitsPerPixel = 16

// memoryFits answers whether a size is available. The module asks this in a
// loop from 64KB downwards and keeps the first size that both this answers and
// the allocator delivers, so answering generously costs nothing: the
// allocation that follows is the real test.
func (platform *NativePlatform) memoryFits(thread *armcore.Thread) (uint32, error) {
	size, err := thread.Register(1)
	if err != nil {
		return 0, err
	}
	if uint64(size) > platform.client.AvailableMemory() {
		return 0, nil
	}
	return 1, nil
}

// memoryFree answers the free byte count.
func (platform *NativePlatform) memoryFree(*armcore.Thread) (uint32, error) {
	return uint32(platform.client.AvailableMemory()), nil
}

// Boot performs the package's start-up protocol and delivers the first event.
//
// The three steps are the module's, not ours: its entry answers with a factory
// through an out parameter, the factory builds the title's object from the
// identifier the information file carries, and a small integer sent to that
// object is an event. See docs/history/ktf.md, "The start-up protocol".
func (platform *NativePlatform) Boot(ctx context.Context) error {
	if err := platform.Create(ctx); err != nil {
		return err
	}
	return platform.Start(ctx)
}

// Create runs the first two steps: the entry answers with a factory, and the
// factory builds the title's object. It is separate from Start because the
// object only exists between them, and everything a probe wants to watch —
// the fields the title sets on itself — lives in it.
func (platform *NativePlatform) Create(ctx context.Context) error {
	if err := platform.Install(); err != nil {
		return err
	}
	if err := platform.client.Start(ctx); err != nil {
		return fmt.Errorf("KTF native entry: %w", err)
	}
	identifier, ok := platform.archive.ApplicationIdentifier()
	if !ok {
		return fmt.Errorf("KTF module information file carries no application identifier")
	}
	application, err := platform.client.CreateApplication(ctx, identifier)
	if err != nil {
		return fmt.Errorf("KTF native application %#x: %w", identifier, err)
	}
	platform.application = application
	return nil
}

// Start delivers the first event, which is what runs the title's own start-up:
// it loads its data, draws its first screen and registers the frame it wants
// to be called back on.
func (platform *NativePlatform) Start(ctx context.Context) error {
	if platform.application == 0 {
		return fmt.Errorf("KTF native start event before the application was created")
	}
	if _, err := platform.client.SendEvent(ctx, platform.application, nativeEventStart, 0, 0); err != nil {
		return fmt.Errorf("KTF native start event: %w", err)
	}
	return nil
}

// Images reports how many of the title's own bitmaps the platform has built.
func (platform *NativePlatform) Images() int { return len(platform.images) }

// Application reports the object the module built, once Boot has run.
func (platform *NativePlatform) Application() uint32 { return platform.application }

// The last of the module's flat table, and the objects it asks for that are
// not the screen, the files, the memory or the player.
//
// Slot 47 is a second deallocator. Its call site is what says so: the module
// picks between it and the ordinary free on a flag it keeps beside each entry,
// and what it hands over is one of the objects the factory built. So an object
// is destroyed through the slot that knows what it is, and everything else
// through free.
const nativeSlotDestroyObject = 0xbc

// The screen's remaining methods. The first the title calls once a second
// while it is running, which is what a handset's "keep the backlight on" looks
// like, and its answer is not read. The slot beside it was read as a status
// line the handset shows somewhere of its own; it is the display's own text
// call, and native_text.go draws it.
const (
	nativeScreenKeepAwake = 0x24
	// nativeScreenColour takes an item number and a colour, and a later module
	// sets two of them before it draws its own text: item 2 to 0xffffff00 and
	// item 1 to 0. The low byte is not part of the colour in either — this is
	// the same red-green-blue-and-a-spare word the bitmap palette uses — and
	// neither answer is read.
	nativeScreenColour = 0x28
)

// nativeInterfaceHandset is the object the title queries for a record it turns
// into a 26-character identifier, padding whatever the record leaves empty
// with `X`. Its two methods fill that record and drop the object.
const (
	nativeInterfaceHandset = 0x18000fe
	nativeHandsetRelease   = 0x04
	nativeHandsetRecord    = 0x08
)

// nativeHandsetRecordSize is what the module clears before it asks. It copies
// the first ten bytes and then sixteen more from offset ten, so the record is
// two fields and the identifier is made of both.
const nativeHandsetRecordSize = 0x26

// installRemaining registers the remaining object and platform slots.
func (platform *NativePlatform) installRemaining() {
	client := platform.client
	client.Serve(NativePlatformTable, nativeSlotDestroyObject, platform.destroyObject)

	screen := nativeInterfaceSurface(nativeInterfaceApplication)
	client.Serve(screen, nativeScreenKeepAwake, nativeAnswerOne)
	client.Serve(screen, nativeScreenColour, platform.screenColour)

	certificate := nativeInterfaceSurface(nativeInterfaceCertificate)
	client.Serve(certificate, nativeCertificateCheck, platform.checkCertificate(platform.selectPackagedCertificate()))

	handset := nativeInterfaceSurface(nativeInterfaceHandset)
	client.Serve(handset, nativeHandsetRecord, platform.handsetRecord)
	client.Serve(handset, nativeHandsetRelease, nativeAnswerOne)
}

// destroyObject drops an object the factory built.
func (platform *NativePlatform) destroyObject(thread *armcore.Thread) (uint32, error) {
	object, err := thread.Register(0)
	if err != nil {
		return 0, err
	}
	if object == 0 {
		return 0, nil
	}
	// An image's bitmap copy was allocated beside its object and goes with
	// it; nothing else holds that block.
	if image, ok := platform.images[object]; ok && image != nil {
		platform.client.Free(image.data)
	}
	delete(platform.images, object)
	platform.client.Free(object)
	return 1, nil
}

// Messages reports the text the title has drawn, in order. A screen shows it
// now, and the list is still what a run reports: it turns "the screen went
// blank" into the sentence the title put there.
func (platform *NativePlatform) Messages() []string { return platform.messages }

// screenColour records one of the colours the title set.
func (platform *NativePlatform) screenColour(thread *armcore.Thread) (uint32, error) {
	arguments, err := nativeArguments(thread, 3)
	if err != nil {
		return 0, err
	}
	if platform.colours == nil {
		platform.colours = map[uint32]uint32{}
	}
	platform.colours[arguments[1]] = arguments[2]
	return 0, nil
}

// Colours reports what the title set, by item number.
func (platform *NativePlatform) Colours() map[uint32]uint32 { return platform.colours }

// ResourceNotes reports every resource request that went unanswered.
func (platform *NativePlatform) ResourceNotes() []string { return platform.resourceNotes }

// maxNativeRecordedNotes bounds the lists a run reports what the title did
// through: the text it drew, the files it opened and the resource requests
// nobody answered. Each gained an entry a call for as long as the title ran —
// a title that draws its status line every frame added one a frame — so like
// the ordered call log they keep the first entries, which is what a report
// that starts from the beginning of a run reads.
const maxNativeRecordedNotes = 4096

// keepFirst appends one entry to a run log until it holds the bound.
func keepFirst[T any](log []T, entry T) []T {
	if len(log) >= maxNativeRecordedNotes {
		return log
	}
	return append(log, entry)
}

// note records one unanswered resource request.
func (platform *NativePlatform) note(text string) {
	platform.resourceNotes = keepFirst(platform.resourceNotes, text)
}

// handsetRecord fills the record the title turns into its identifier.
//
// What belongs in it is the handset's own identity, and the only part of that
// this emulator has is the subscriber number every platform here already
// answers with. The title hashes the result and compares it against a hash it
// computed the same way, so what is in the record decides nothing on its own —
// but a record left empty becomes an identifier of twenty-six `X`s, which is
// the same identifier on every handset that ever ran it.
func (platform *NativePlatform) handsetRecord(thread *armcore.Thread) (uint32, error) {
	out, err := thread.Register(1)
	if err != nil {
		return 0, err
	}
	if out == 0 {
		return 0, nil
	}
	record := make([]byte, nativeHandsetRecordSize)
	copy(record, wipic.SubscriberNumber())
	if err := platform.client.core.Memory().Write(out, record); err != nil {
		return 0, fmt.Errorf("write KTF native handset record at %#x: %w", out, err)
	}
	return 1, nil
}
