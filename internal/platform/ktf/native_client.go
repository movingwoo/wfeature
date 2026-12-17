package ktf

import (
	"context"
	"encoding/binary"
	"fmt"
	"math/bits"
	"sort"
	"sync"

	"github.com/movingwoo/wfeature/internal/armcore"
	"github.com/movingwoo/wfeature/internal/platform/compatibility"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
)

// A module from the earlier KTF package reaches the platform through one flat
// table of function pointers, and it finds that table in the word immediately
// below its own load address:
//
//	ldr r0, [pc, #n]      ; a link-time offset
//	add r0, pc, r0        ; the module's own base, position independently
//	ldr r0, [r0, #-4]     ; the platform table pointer the loader planted
//	ldr r1, [r0, #0x68]   ; one of its functions
//	bx  r1
//
// That is a different binding from the descriptor package, whose entry is
// handed initialization arguments and asks for interfaces by name, and it is
// simpler: there is nothing to negotiate, so a loader only has to put a table
// where the module will look for it.
//
// What is *in* that table is the open question. The slot numbering is not the
// one this platform serves for the descriptor package — the module calls slot
// 26 as an allocator where the kernel table here has its allocator at 20 — so
// rather than guess a mapping, every slot is filled with a distinct trap. The
// module then names the slots it wants, in the order it wants them, and the
// list it produces is the specification for what to implement. See
// docs/history/ktf.md, "The platform table is planted below the module".
const (
	// nativeTableSlots bounds the trap table. The module indexes it with a
	// byte offset, so this is four times the largest reachable offset.
	nativeTableSlots = 128

	// The loader plants the platform table pointer in the word below the
	// module, which needs a mapping of its own: the module's own mapping
	// starts at the image base.
	nativeHeaderBase = wipicrt.ImageBase - nativePageSize

	// nativeStackHeadroom is how much of the stack mapping is left *above* the
	// module's first stack pointer.
	//
	// On the handset an applet is entered from the runtime's own dispatcher, so
	// the addresses above its stack pointer are the frames of whoever called
	// it, and they are mapped. A module of this generation reads them: one
	// copies a fixed 0x400 bytes out of a frame it declared as 0x58, which is
	// junk either way — the bytes it copies are never read back — but a copy is
	// a copy, and starting the guest at the very top of its mapping turns that
	// into a fault at the first byte past the end. Reserving a page above the
	// entry stack pointer is what makes this side look like the caller that is
	// not there.
	nativeStackHeadroom = nativePageSize

	// nativeInterfaceVersion goes in the word *two* below the image, and it is
	// what a later module of this generation asks for before it will hand over
	// anything at all. Its first six instructions take its own base PC-
	// relatively, load `[base - 8]`, compare it against 0x10000 and return 4
	// having written nothing if it differs — a version gate, answered before
	// the entry is worth calling. The first archive of this package never reads
	// the word and runs the same with it planted or zero; the two that do read
	// it go from refusing the platform to running under it. See docs/history/ktf.md,
	// "A later module refuses the platform before it does anything".
	nativeInterfaceVersion = 0x10000

	// A surface is one trapped table of function pointers. Two exist before
	// the module runs — the platform table below the image, and the object
	// handed to the entry — and the rest are created as the module asks for
	// them: it queries the platform for an interface by number and expects a
	// pointer to an object back, so each answered query needs a table of its
	// own to tell its calls from every other surface's.
	maxNativeSurfaces = 16

	// Each surface gets a page for its table and a page for its stubs, which
	// is more than either needs and keeps the arithmetic legible.
	nativeTableBase   = wipicrt.PlatformDataBase
	nativeStubBase    = wipicrt.PlatformCodeBase
	nativeScratchBase = wipicrt.PlatformDataBase + maxNativeSurfaces*nativePageSize

	// nativeEntryObject is the object handed to the entry as its first
	// argument, and nativeEntryOut is the out parameter it writes through.
	nativeEntryObject = nativeScratchBase
	nativeEntryOut    = nativeScratchBase + 0x200
	// nativeApplicationOut receives the title's own object.
	nativeApplicationOut = nativeScratchBase + 0x300

	// The module asks the platform for memory before it does anything else, so
	// a probe that cannot allocate sees one call and nothing after it. The
	// arena is bump-only here: this client exists to find out what a module
	// asks for, and reclaiming is a question for the platform that answers it.
	nativeArenaBase = wipicrt.PlatformDataBase + (maxNativeSurfaces+1)*nativePageSize
	nativeArenaSize = 32 << 20

	// nativeBlockAlignment is what an ARM procedure call standard block needs,
	// and the arena's own alignment is four. Rounding every size to it in
	// Allocate is what holds the whole arena on that grid rather than only the
	// first block: the cursor moves by a rounded size and nothing else, and a
	// released block goes back and comes out again on the same boundary.
	nativeBlockAlignment = 8

	// svcCategoryNativeTable is the category for platform and object tables:
	// a native client runs on a core of its own with a handler of its own, so
	// which surface a stub belongs to travels in the identifier rather than in
	// the category, and the category only has to be a number.
	svcCategoryNativeTable uint32 = 1
)

// NativeSurface names which trap table a call went through.
type NativeSurface string

const (
	// NativePlatformTable is the flat table below the module's load address.
	NativePlatformTable NativeSurface = "platform"
	// NativeEntryObject is the table reached through the entry's first
	// argument.
	NativeEntryObject NativeSurface = "entry object"
)

// NativeCall records one call the module made into a trapped table.
type NativeCall struct {
	// Surface names which table was indexed.
	Surface NativeSurface
	// Offset is the byte offset the module indexed the table with, which is
	// how its own code names the call.
	Offset uint32
	// Slot is that offset as a word index.
	Slot uint32
	// Arguments holds r0 to r3 as the call was made.
	Arguments [4]uint32
	// Caller is the link register, which names the instruction after the call
	// site and so the code to disassemble.
	Caller uint32
	// Served reports whether the platform answered with anything but zero.
	Served bool
}

// NativeSlotHandler answers one table slot. Returning an error stops the run.
type NativeSlotHandler func(thread *armcore.Thread) (uint32, error)

// NativeClient runs a module from the earlier KTF package.
type NativeClient struct {
	directDisplay                   bool
	boundedMapTiles                 bool
	run                             sync.Mutex
	servingBuiltins, customBindings bool
	core                            *armcore.Core
	thread                          *armcore.Thread
	archive                         *NativeArchive
	mapped                          uint32
	// calls is the ordered log a probe reads, bounded by
	// maxNativeRecordedCalls; slotCounts is what a run actually has to keep,
	// and it is bounded by the number of slots rather than by the length of
	// the session. calls made is the total the window no longer carries.
	calls      []NativeCall
	slotCounts map[nativeSlotKey]*NativeSlotCount
	made       uint64
	served     map[nativeSlotKey]NativeSlotHandler
	arena      *wipicrt.GuestArena
	// blocks records the size of every live allocation, because the module
	// gives a block back as a bare pointer.
	blocks map[uint32]uint64

	surfaces   []nativeSurfaceTable
	interfaces map[uint32]uint32

	traceLimit int
	traceLog   []uint32
	tracing    bool
}

// nativeSurfaceTable is one trapped table of function pointers.
type nativeSurfaceTable struct {
	name  NativeSurface
	table uint32
	stubs uint32
}

// AsksForInterfaceVersion reports whether a module gates on the version word
// two below its image, which is what tells the two generations of this package
// apart from the module alone.
//
// The later generation opens by loading `[base - 8]` and comparing it against
// the version this loader plants; the 2005 module never reads the word. Both
// are ARM at their entry and both put the pair within their first sixteen
// instructions, so this is a fixed-size look rather than a scan — and it
// matches the two instructions rather than their exact encodings, because the
// literal offset the module loads its own base through is its own business.
//
// It is a version check and it is used as one: where the two generations
// disagree about what a call means, this is what says which one is asking. See
// docs/history/ktf.md, "The file interface answers the generation that asked".
func (archive *NativeArchive) AsksForInterfaceVersion() bool {
	if archive == nil {
		return false
	}
	const (
		// ldr rD, [rN, #-8]
		loadBelowBase = 0xE5100008
		loadBelowMask = 0xFFF00FFF
		// cmp rN, #0x10000
		compareImmediate = 0xE3500000
		compareMask      = 0xFFF0F000
	)
	const window = 16
	for index := 0; index+2 <= window; index++ {
		if (index+2)*4 > len(archive.Module) {
			break
		}
		word := binary.LittleEndian.Uint32(archive.Module[index*4:])
		next := binary.LittleEndian.Uint32(archive.Module[index*4+4:])
		immediate := bits.RotateLeft32(next&0xff, -2*int(next>>8&0xf))
		if word&loadBelowMask == loadBelowBase && next&compareMask == compareImmediate &&
			word>>12&0xf == next>>16&0xf && immediate == nativeInterfaceVersion {
			return true
		}
	}
	return false
}

// LoadNativeClient maps a module and plants a fully trapping platform table
// below it.
func LoadNativeClient(archive *NativeArchive, options armcore.CoreOptions) (*NativeClient, error) {
	if archive == nil || len(archive.Module) == 0 {
		return nil, fmt.Errorf("KTF native archive carries no module")
	}
	mapped, err := nativeMappedSize(archive)
	if err != nil {
		return nil, err
	}
	if uint64(wipicrt.ImageBase)+uint64(mapped) > uint64(wipicrt.ThreadStackBase) {
		return nil, fmt.Errorf("KTF native module maps %d bytes and overlaps the guest stack", mapped)
	}

	core := armcore.NewCore(options)
	memory := core.Memory()
	// The module is position independent and carries no relocation table, so
	// it is loaded rather than relocated: where the descriptor package's entry
	// point walks a table adding its own load delta to every word, this one has
	// nothing to walk and runs wherever it is put.
	if err := memory.Map(wipicrt.ImageBase, uint64(mapped), armcore.PermissionReadWriteExecute); err != nil {
		return nil, fmt.Errorf("map KTF native module: %w", err)
	}
	if err := memory.Load(wipicrt.ImageBase, archive.Module); err != nil {
		return nil, fmt.Errorf("load KTF native module: %w", err)
	}
	if err := memory.Map(nativeHeaderBase, nativePageSize, armcore.PermissionReadWrite); err != nil {
		return nil, fmt.Errorf("map KTF native module header: %w", err)
	}
	if err := memory.Map(wipicrt.ThreadStackBase, wipicrt.ThreadStackSize, armcore.PermissionReadWrite); err != nil {
		return nil, fmt.Errorf("map KTF native stack: %w", err)
	}
	if err := memory.Map(nativeTableBase, maxNativeSurfaces*nativePageSize, armcore.PermissionReadWrite); err != nil {
		return nil, fmt.Errorf("map KTF native trap tables: %w", err)
	}
	if err := memory.Map(nativeScratchBase, nativePageSize, armcore.PermissionReadWrite); err != nil {
		return nil, fmt.Errorf("map KTF native entry scratch: %w", err)
	}
	if err := memory.Map(nativeArenaBase, nativeArenaSize, armcore.PermissionReadWrite); err != nil {
		return nil, fmt.Errorf("map KTF native arena: %w", err)
	}
	if err := memory.Map(nativeStubBase, maxNativeSurfaces*nativePageSize, armcore.PermissionReadExecute); err != nil {
		return nil, fmt.Errorf("map KTF native trap stubs: %w", err)
	}

	client := &NativeClient{
		core:       core,
		mapped:     mapped,
		served:     map[nativeSlotKey]NativeSlotHandler{},
		interfaces: map[uint32]uint32{},
		arena:      wipicrt.NewGuestArena(nativeArenaBase, nativeArenaSize),
		blocks:     map[uint32]uint64{},
	}
	revision := compatibility.IdentifyNative("ktf", archive.Module)
	client.boundedMapTiles = revision.Has(compatibility.KTFBREWMapTileBounds)
	if err := client.installMapTileBounds(memory); err != nil {
		return nil, err
	}
	if revision.Has(compatibility.KTFBREWDirectDisplay) {
		if err := memory.Map(nativeDisplayBase, nativeDisplayWidth*nativeDisplayHeight*2, armcore.PermissionReadWrite); err != nil {
			return nil, fmt.Errorf("map KTF native framebuffer: %w", err)
		}
		client.directDisplay = true
	}
	platformTable, err := client.addSurface(NativePlatformTable)
	if err != nil {
		return nil, err
	}
	entryTable, err := client.addSurface(NativeEntryObject)
	if err != nil {
		return nil, err
	}
	// The entry's first argument is an object, and an object here is a pointer
	// to its table.
	object := make([]byte, 4)
	binary.LittleEndian.PutUint32(object, entryTable)
	if err := memory.Load(nativeEntryObject, object); err != nil {
		return nil, fmt.Errorf("plant KTF native entry object: %w", err)
	}

	// Two words sit below the image: the version a module may gate on, and the
	// platform table pointer every module of this generation loads from -4.
	header := make([]byte, 8)
	binary.LittleEndian.PutUint32(header, nativeInterfaceVersion)
	binary.LittleEndian.PutUint32(header[4:], platformTable)
	if err := memory.Load(wipicrt.ImageBase-8, header); err != nil {
		return nil, fmt.Errorf("plant the words below the KTF native module: %w", err)
	}

	initial := armcore.NewContext()
	initial.Registers[armcore.RegisterSP] = wipicrt.ThreadStackBase + uint32(wipicrt.ThreadStackSize) - nativeStackHeadroom
	client.thread = armcore.NewThread(initial)
	client.archive = archive
	return client, nil
}

// AddSurface builds a trapped table that is not tied to an interface number,
// for the objects a served slot hands back. Every instance of one kind shares
// its table, so a handler tells them apart by the object it is called on.
func (client *NativeClient) AddSurface(name NativeSurface) (uint32, error) {
	if !client.servingBuiltins {
		client.customBindings = true
	}
	return client.addSurface(name)
}

// addSurface builds one trapped table and returns its address. Every slot is a
// stub carrying its own surface and slot number across the supervisor-call
// boundary, so a call names where it came from as well as what it wanted.
func (client *NativeClient) addSurface(name NativeSurface) (uint32, error) {
	index := len(client.surfaces)
	if index >= maxNativeSurfaces {
		return 0, fmt.Errorf("KTF native client already has %d trap surfaces", maxNativeSurfaces)
	}
	surface := nativeSurfaceTable{
		name:  name,
		table: nativeTableBase + uint32(index)*nativePageSize,
		stubs: nativeStubBase + uint32(index)*nativePageSize,
	}
	memory := client.core.Memory()
	table := make([]byte, nativeTableSlots*4)
	for slot := range nativeTableSlots {
		address := surface.stubs + uint32(slot*wipicrt.SVCStubSize)
		if err := memory.Load(address, wipicrt.SVCStub(svcCategoryNativeTable, uint32(index)<<16|uint32(slot))); err != nil {
			return 0, fmt.Errorf("load KTF native trap stub %d of surface %q: %w", slot, name, err)
		}
		// Every stub is Thumb, which the low bit of its address says.
		binary.LittleEndian.PutUint32(table[slot*4:], address|1)
	}
	if err := memory.Load(surface.table, table); err != nil {
		return 0, fmt.Errorf("load KTF native trap table for surface %q: %w", name, err)
	}
	client.surfaces = append(client.surfaces, surface)
	return surface.table, nil
}

// nativeMappedSize decides how much to map for a module.
//
// It maps the module's own length rounded to a page, and nothing beyond it.
// That is not an assumption but a measurement: this module addresses its data
// PC-relatively, holds no absolute address at all, and reads exactly one word
// from outside its image — the platform table pointer the loader plants below
// it. Everything else it works on it asks the platform to allocate, including
// the object it keeps its whole state in. A local title runs its start-up, its
// data loading and thousands of frames byte-identically with no allowance past
// the image and with the 0x8000 an earlier pass mapped.
//
// So the second size the information file names is not a BSS size for this
// module. If a module of this generation ever does need space past its image,
// it faults on the first access rather than running on quietly, and the fault
// names the address — which is the report that would say so.
//
// It also asks the information file for nothing. An earlier pass required the
// file to name this same rounded length and refused a package that did not,
// which read as a check and was a coincidence: the tag it matched carries the
// same constant in three archives whose modules are three different sizes. A
// number this side can compute is not evidence about a file that also contains
// it, and requiring the two to agree only turns the other two archives away.
func nativeMappedSize(archive *NativeArchive) (uint32, error) {
	rounded := (uint64(len(archive.Module)) + nativePageSize - 1) &^ (nativePageSize - 1)
	if rounded > maxClientMappedSize {
		return 0, fmt.Errorf("KTF native module maps %d bytes, limit %d", rounded, maxClientMappedSize)
	}
	return uint32(rounded), nil
}

// Serve answers one table slot from here on. It is how a slot moves from the
// call list into the platform: name it, answer it, and run again to see what
// the module asks for next.
func (client *NativeClient) Serve(surface NativeSurface, offset uint32, handler NativeSlotHandler) {
	if !client.servingBuiltins {
		client.customBindings = true
	}
	client.served[nativeSlotKey{surface: surface, slot: offset / 4}] = handler
}

// nativeSlotKey names one slot of one trap surface.
type nativeSlotKey struct {
	surface NativeSurface
	slot    uint32
}

// Start calls the module's entry point.
//
// The entry is the first instruction of the module, in ARM state. It shifts its
// three arguments up and hands them to an internal dispatcher along with a
// selector of its own, and that dispatcher rejects a null first or third
// argument before doing anything else — a run started with zeroes returns
// immediately and calls nothing, which reads exactly like a module that does
// not work. The third argument is written through, so it is an out parameter;
// what the first one points at is not yet known, so it is given writable
// scratch rather than nothing.
func (client *NativeClient) Start(ctx context.Context) error {
	client.run.Lock()
	defer client.run.Unlock()
	arguments := []uint32{nativeEntryObject, nativeScratchBase + 0x100, nativeEntryOut}
	_, err := client.core.Call(ctx, client.thread, wipicrt.ImageBase, wipicrt.ReturnAddress, arguments, client.handleSupervisorCall)
	return err
}

// Trace records the instruction addresses the guest executes, up to limit.
//
// Attaching a debugger slows the core to one instruction per quantum, so this
// is a probe facility and not something a run does by default. It exists
// because the module's own control flow is the question here: a call that
// returns success without asking the platform for anything has gone somewhere,
// and the trace is what says where.
func (client *NativeClient) Trace(limit int) {
	client.tracing = true
	client.traceLimit = limit
	client.traceLog = client.traceLog[:0]
	client.core.AttachDebugger(func(_ context.Context, core *armcore.Core, thread *armcore.Thread, _ armcore.DebugStop) error {
		if len(client.traceLog) < client.traceLimit {
			executing := thread.Context()
			client.traceLog = append(client.traceLog, executing.PC())
		}
		core.StepOnce()
		return nil
	})
	client.core.StepOnce()
}

// StopTrace detaches the debugger and returns what was recorded.
func (client *NativeClient) StopTrace() []uint32 {
	client.tracing = false
	client.core.AttachDebugger(nil)
	return client.traceLog
}

// CallExport calls one of the module's exported functions on this client's
// thread, with the trap tables still in force, so what it asks for is recorded
// the same way the entry's calls were.
func (client *NativeClient) CallExport(ctx context.Context, address uint32, arguments []uint32) (uint32, error) {
	client.run.Lock()
	defer client.run.Unlock()
	// The result comes off the summary rather than the thread. Call derives a
	// temporary context and restores the parent by leaving it untouched, so
	// reading r0 from the thread afterwards reports whatever the parent held —
	// which is zero on a fresh client, and reads exactly like a call that
	// succeeded.
	summary, err := client.core.Call(ctx, client.thread, address, wipicrt.ReturnAddress, arguments, client.handleSupervisorCall)
	if err != nil {
		return 0, err
	}
	return summary.Context.Registers[0], nil
}

// EntryRecord is the block a module hands back through its entry's out
// parameter. The module builds it, fills it with pointers to its own functions
// and returns it, which makes it the module's half of the ABI: the platform
// table is what the module calls, and this is what the platform calls.
type EntryRecord struct {
	// Address is where the block was allocated.
	Address uint32
	// Words is the block verbatim.
	Words []uint32
	// Functions holds the module's exported entry points, from the table the
	// block's first word points at.
	Functions []uint32
}

// ReadEntryRecord follows the entry's out parameter to the block behind it.
func (client *NativeClient) ReadEntryRecord() (EntryRecord, error) {
	address, err := client.EntryResult()
	if err != nil {
		return EntryRecord{}, err
	}
	if address == 0 {
		return EntryRecord{}, fmt.Errorf("KTF native entry wrote no record")
	}
	// The block is nine words: a pointer to the module's own function table,
	// a one, the three values the entry was given, and the function table
	// itself sitting at the block's tail.
	const recordWords = 9
	words, err := client.readWords(address, recordWords)
	if err != nil {
		return EntryRecord{}, fmt.Errorf("read KTF native entry record: %w", err)
	}
	record := EntryRecord{Address: address, Words: words}
	const exportedFunctions = 4
	if functions, err := client.readWords(words[0], exportedFunctions); err == nil {
		record.Functions = functions
	}
	return record, nil
}

// ReadObjectTable reads the function table an object's first word points at,
// as guest addresses. An object here is a pointer to its table, so this is how
// a probe sees what a module handed back.
func (client *NativeClient) ReadObjectTable(object uint32, count int) (uint32, []uint32, error) {
	table, err := client.ReadWord(object)
	if err != nil {
		return 0, nil, err
	}
	functions, err := client.readWords(table, count)
	if err != nil {
		return table, nil, err
	}
	return table, functions, nil
}

// ReadFields reads an object's own words, which is how a probe finds the
// function pointers a module stored in itself rather than in a table.
func (client *NativeClient) ReadFields(object uint32, count int) ([]uint32, error) {
	return client.readWords(object, count)
}

// ReadWord reads one guest word, which is how a probe reads an out parameter
// the module wrote through.
func (client *NativeClient) ReadWord(address uint32) (uint32, error) {
	words, err := client.readWords(address, 1)
	if err != nil {
		return 0, err
	}
	return words[0], nil
}

func (client *NativeClient) readWords(address uint32, count int) ([]uint32, error) {
	data := make([]byte, count*4)
	if err := client.core.Memory().Read(address, data); err != nil {
		return nil, err
	}
	words := make([]uint32, count)
	for index := range words {
		words[index] = binary.LittleEndian.Uint32(data[index*4:])
	}
	return words, nil
}

// EntryResult reads the word the entry's out parameter received.
func (client *NativeClient) EntryResult() (uint32, error) {
	word := make([]byte, 4)
	if err := client.core.Memory().Read(nativeEntryOut, word); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(word), nil
}

// SetYieldHook installs the host's foreground hook between native calls.
func (client *NativeClient) SetYieldHook(hook func()) {
	client.thread.SetYieldHook(hook)
}

// Steps reports how many instructions this client's core has executed, which
// is how a probe tells a frame that ran the game from one that returned
// immediately.
func (client *NativeClient) Steps() uint64 { return client.core.Steps() }

// Calls reports the platform-table calls the module made, in order, up to
// maxNativeRecordedCalls; a failed call is always among them. CallCount is how
// many there were altogether, and SlotSummary counts every one of them.
func (client *NativeClient) Calls() []NativeCall {
	return client.calls
}

// CallCount is how many platform-table calls the module has made, including
// the ones the ordered log no longer carries.
func (client *NativeClient) CallCount() uint64 {
	return client.made
}

// SlotSummary reports how many times each slot was called, lowest first. It is
// the list that says what implementing this package actually costs, so it
// counts every call rather than the ones the ordered log kept.
func (client *NativeClient) SlotSummary() []NativeSlotCount {
	summary := make([]NativeSlotCount, 0, len(client.slotCounts))
	for _, entry := range client.slotCounts {
		summary = append(summary, *entry)
	}
	sort.Slice(summary, func(a, b int) bool {
		if summary[a].Surface != summary[b].Surface {
			return summary[a].Surface < summary[b].Surface
		}
		return summary[a].Offset < summary[b].Offset
	})
	return summary
}

// NativeSlotCount is one row of a run's slot summary.
type NativeSlotCount struct {
	Surface NativeSurface
	Offset  uint32
	Slot    uint32
	Count   int
	// First is the link register of the first call, which names the module
	// code to disassemble when a slot has to be identified.
	First uint32
	// Served reports whether the platform answered any of these calls, which
	// is what tells an implemented slot from one that is still a trap.
	Served bool
}

// maxNativeRecordedCalls bounds the ordered call log. A title calls the
// platform for as long as it runs -- about seven times a frame on the local
// corpus -- so keeping every record cost a session roughly 25 MB an hour and
// never gave it back. What a run needs kept is the per-slot count, which
// recordCall accumulates in a map the number of slots bounds; the ordered list
// is a start-up diagnostic, so it keeps the first calls the way Trace and the
// blit list do.
const maxNativeRecordedCalls = 16384

// recordCall counts a call against its slot and keeps it in the ordered log if
// there is still room. A call that failed is kept whatever the window holds:
// it is the one a reader is looking for, and it ends the run anyway.
func (client *NativeClient) recordCall(record NativeCall, failed bool) {
	client.made++
	if client.slotCounts == nil {
		client.slotCounts = map[nativeSlotKey]*NativeSlotCount{}
	}
	key := nativeSlotKey{surface: record.Surface, slot: record.Slot}
	entry, ok := client.slotCounts[key]
	if !ok {
		entry = &NativeSlotCount{
			Surface: record.Surface,
			Offset:  record.Offset,
			Slot:    record.Slot,
			First:   record.Caller,
		}
		client.slotCounts[key] = entry
	}
	entry.Count++
	if record.Served {
		entry.Served = true
	}
	if failed || len(client.calls) < maxNativeRecordedCalls {
		client.calls = append(client.calls, record)
	}
}

func (client *NativeClient) handleSupervisorCall(ctx context.Context, thread *armcore.Thread, call armcore.SupervisorCall) error {
	if call.Immediate == nativeMapTileCall && client.boundedMapTiles && call.Address == nativeMapTileAddress {
		return client.readMapTile(thread)
	}
	if call.Immediate != svcCategoryNativeTable {
		return fmt.Errorf("unknown KTF native supervisor call %#x at %#x", call.Immediate, call.Address)
	}
	identifier, err := thread.Register(12)
	if err != nil {
		return err
	}
	index, slot := identifier>>16, identifier&0xffff
	if int(index) >= len(client.surfaces) {
		return fmt.Errorf("KTF native trap surface %d does not exist", index)
	}
	if slot >= nativeTableSlots {
		return fmt.Errorf("KTF native trap slot %d is outside the table", slot)
	}
	surface := client.surfaces[index].name
	record := NativeCall{Surface: surface, Offset: slot * 4, Slot: slot}
	for index := range record.Arguments {
		if record.Arguments[index], err = thread.Register(index); err != nil {
			return err
		}
	}
	if record.Caller, err = thread.Register(armcore.RegisterLR); err != nil {
		return err
	}

	result := uint32(0)
	if handler, ok := client.served[nativeSlotKey{surface: surface, slot: slot}]; ok {
		if result, err = handler(thread); err != nil {
			client.recordCall(record, true)
			return fmt.Errorf("KTF native platform slot %#x (offset %#x): %w", slot, record.Offset, err)
		}
		record.Served = true
	}
	client.recordCall(record, false)
	return thread.SetRegister(0, result)
}

// Allocate hands out zeroed guest memory from this client's arena and
// remembers the block's size, which is what lets Free give it back: the module
// hands a block back as a bare pointer.
func (client *NativeClient) Allocate(size uint32) (uint32, error) {
	if size == 0 {
		return 0, fmt.Errorf("KTF native allocation of zero bytes")
	}
	if uint64(size) > wipicrt.MaxPlatformAllocation {
		return 0, fmt.Errorf("KTF native allocation %d exceeds %d bytes", size, wipicrt.MaxPlatformAllocation)
	}
	// Eight-byte alignment is what an ARM procedure call standard block needs,
	// and a module that stores doubles into what it was handed needs it here.
	aligned := (uint64(size) + nativeBlockAlignment - 1) &^ uint64(nativeBlockAlignment-1)
	address, ok := client.arena.Allocate(aligned)
	if !ok {
		return 0, fmt.Errorf("KTF native arena exhausted at %d bytes", size)
	}
	client.blocks[address] = aligned
	if err := client.core.Memory().Write(address, make([]byte, aligned)); err != nil {
		return 0, fmt.Errorf("clear KTF native allocation at %#x: %w", address, err)
	}
	return address, nil
}

// Free gives a block back. A pointer this client never handed out is ignored
// rather than refused: the module frees what it built during a start-up that
// failed too, and a run that stops on a stray free reports the free instead of
// what failed before it.
func (client *NativeClient) Free(address uint32) {
	size, ok := client.blocks[address]
	if !ok {
		return
	}
	delete(client.blocks, address)
	client.arena.Release(address, size)
}

// Reallocate grows or shrinks a block, keeping what fits.
//
// The arena hands out blocks it can only give back whole, so this is an
// allocate, a copy and a free rather than an extension in place — which is
// what the C library it stands in for is allowed to do, and what a module
// that stores the result back over its own pointer already handles. A null
// pointer allocates and a zero size frees, both the way the library does,
// because the module's call site passes whatever it holds: it reads a pointer
// out of its own structure, asks for one byte more than the string it is about
// to write, and stores the answer back.
func (client *NativeClient) Reallocate(address, size uint32) (uint32, error) {
	if size == 0 {
		client.Free(address)
		return 0, nil
	}
	grown, err := client.Allocate(size)
	if err != nil {
		return 0, err
	}
	if kept, ok := client.blocks[address]; ok {
		if kept > uint64(size) {
			kept = uint64(size)
		}
		carried := make([]byte, kept)
		memory := client.core.Memory()
		if err := memory.Read(address, carried); err != nil {
			return 0, fmt.Errorf("read the %d bytes at %#x a reallocation keeps: %w", kept, address, err)
		}
		if err := memory.Write(grown, carried); err != nil {
			return 0, fmt.Errorf("carry %d bytes to %#x: %w", kept, grown, err)
		}
	}
	client.Free(address)
	return grown, nil
}

// AvailableMemory reports what a further allocation could still claim, which
// is the number the module asks the platform for before sizing its own caches.
func (client *NativeClient) AvailableMemory() uint64 { return client.arena.Available() }

// ServeAllocator answers one table slot as an allocator taking its size in r0.
func (client *NativeClient) ServeAllocator(surface NativeSurface, offset uint32) {
	client.Serve(surface, offset, func(thread *armcore.Thread) (uint32, error) {
		size, err := thread.Register(0)
		if err != nil {
			return 0, err
		}
		return client.Allocate(size)
	})
}

// ServeQueryInterface answers one slot as an interface query.
//
// The module asks the platform for an interface by number and passes a pointer
// to write the answer through — and it checks *that pointer*, not the return
// value, so a handler that only returns something is a handler that fails. Each
// distinct number gets a trap surface of its own, so what the module goes on to
// call on the object it was handed is recorded apart from every other surface.
func (client *NativeClient) ServeQueryInterface(surface NativeSurface, offset uint32) {
	client.Serve(surface, offset, func(thread *armcore.Thread) (uint32, error) {
		identifier, err := thread.Register(1)
		if err != nil {
			return 0, err
		}
		out, err := thread.Register(2)
		if err != nil {
			return 0, err
		}
		var object uint32
		switch identifier {
		case nativeClassMemoryStream:
			object, err = client.newInterfaceInstance(identifier, nativeStreamObjectSize)
		case nativeClassTextControl:
			object, err = client.newInterfaceInstance(identifier, nativeTextControlSize)
		case nativeClassImage:
			object, err = client.newInterfaceInstance(identifier, nativePictureObjectSize)
		default:
			object, err = client.InterfaceObject(identifier)
		}
		if err != nil {
			return 0, err
		}
		word := make([]byte, 4)
		binary.LittleEndian.PutUint32(word, object)
		if err := client.core.Memory().Write(out, word); err != nil {
			return 0, fmt.Errorf("write KTF native interface %#x to %#x: %w", identifier, out, err)
		}
		return 0, nil
	})
}

// InterfaceObject returns the trapped object answering one interface number,
// building it on first use. An object is a pointer to its table, which is the
// shape both sides of this protocol use.
func (client *NativeClient) InterfaceObject(identifier uint32) (uint32, error) {
	if address, ok := client.interfaces[identifier]; ok {
		_, err := client.changeReference(address, true, false)
		return address, err
	}
	surface := nativeInterfaceSurface(identifier)
	table, err := client.addSurface(surface)
	if err != nil {
		return 0, err
	}
	address, err := client.Allocate(8)
	if err != nil {
		return 0, err
	}
	var header [8]byte
	binary.LittleEndian.PutUint32(header[:4], table)
	binary.LittleEndian.PutUint32(header[4:], 1)
	if err := client.core.Memory().Write(address, header[:]); err != nil {
		return 0, fmt.Errorf("write KTF native interface object %#x: %w", identifier, err)
	}
	client.interfaces[identifier] = address
	client.serveReferences(surface)
	return address, nil
}

// Entry points already provided by a particular class take precedence.
func (client *NativeClient) serveReferences(surface NativeSurface) {
	for _, offset := range []uint32{nativeObjectAddRef, nativeObjectRelease} {
		key := nativeSlotKey{surface: surface, slot: offset / 4}
		if _, ok := client.served[key]; !ok {
			client.served[key] = client.interfaceRef(offset == nativeObjectAddRef, false)
		}
	}
}

func (client *NativeClient) interfaceRef(add, freeOnZero bool) NativeSlotHandler {
	return func(thread *armcore.Thread) (uint32, error) {
		object, err := thread.Register(0)
		if err != nil {
			return 0, err
		}
		return client.changeReference(object, add, freeOnZero)
	}
}

func (client *NativeClient) changeReference(object uint32, add, freeOnZero bool) (uint32, error) {
	if client.blocks[object] < 8 {
		return 0, nil
	}
	count, err := client.ReadWord(object + 4)
	if err != nil {
		return 0, err
	}
	if add {
		if count < ^uint32(0) {
			count++
		}
	} else if count > 0 {
		count--
	}
	if count == 0 && freeOnZero {
		client.Free(object)
		return 0, nil
	}
	var word [4]byte
	binary.LittleEndian.PutUint32(word[:], count)
	return count, client.core.Memory().Write(object+4, word[:])
}

// The start-up protocol, in the order a loader performs it.
//
// The package's two halves negotiate through one reference-counted interface
// shape, used on both sides: an object is a pointer to a table whose first two
// entries raise and drop a count and whose third dispatches. Nothing is named —
// every step is a number — and the numbers that matter come out of the
// information file rather than out of the module.
//
//  1. Start calls the module's entry with the platform object, and the module
//     answers with a factory object written through an out parameter.
//  2. CreateApplication dispatches on that factory with the identifier the
//     information file carries, and the module answers with the title's own
//     object — again through an out parameter, which is what the module checks
//     rather than the result.
//  3. SendEvent dispatches on the title's object with a small integer. That is
//     an event number, not an identifier: the title's own handler switches on
//     0, 1, 2, 3 and above, which is the Clet event contract the specification
//     describes.
//
// Two of those steps look like they succeeded when they have not. The factory
// rejects a null second or fourth argument before doing anything, and returns
// the same way it would on any other failure; and the created object arrives in
// the out parameter, so a caller reading the result alone sees zero and calls
// it success. Both cost a session here. See docs/history/ktf.md, "Two steps
// that look like they succeeded when they have not".

// ApplicationIdentifier is the ClassID of the applet in the package, and the
// one CreateApplication needs.
//
// It is the first word of the information file's applet record, and the record
// is picked out by its shape: five words, of which the second and fourth are
// zero and the third is the same 0x3e8 in every archive of this package. In
// three archives the first word of that record is a ClassID the module beside
// it carries as a literal — 0x0102e0a9, 0x010345ec and 0x0103267f — and it is
// what the module's own dispatch compares its argument against.
//
// The record's *last* word is not an anchor, and reading it as one is what kept
// two archives out. It is 0x00100000 in the first archive, which is also where
// this platform maps a KTF image, so a search for the image base landed in the
// right record for one sample and made a coincidence look like a contract. The
// two later archives carry 0x10100000 there — one bit apart, in a word that is
// a property of the applet rather than an address. What that word means is not
// established.
//
// The shape is what has to do the work, because the first record in the file
// also opens with a number (0x1000) and the module refuses it. A package
// carrying two applets would have two records of this shape; this takes the
// first, and a wrong one is a loud failure rather than a quiet one — the module
// checks the identifier and refuses to build anything from one it does not know.
func (archive *NativeArchive) ApplicationIdentifier() (uint32, bool) {
	const (
		appletRecordWords = 5
		appletRecordMark  = 0x3e8
	)
	for _, record := range archive.Info.Records {
		if len(record) != appletRecordWords || record[0] == 0 {
			continue
		}
		if record[1] != 0 || record[2] != appletRecordMark || record[3] != 0 {
			continue
		}
		return record[0], true
	}
	return archive.recoveredClassID, archive.recoveredClassID != 0
}

// CreateApplication asks the factory the entry returned for the title's own
// object.
func (client *NativeClient) CreateApplication(ctx context.Context, identifier uint32) (uint32, error) {
	record, err := client.ReadEntryRecord()
	if err != nil {
		return 0, err
	}
	if len(record.Functions) < 3 {
		return 0, fmt.Errorf("KTF native entry record exports %d functions, want at least 3", len(record.Functions))
	}
	out := nativeApplicationOut
	if _, err := client.CallExport(ctx, record.Functions[2],
		[]uint32{record.Address, nativeEntryObject, identifier, out}); err != nil {
		return 0, err
	}
	object, err := client.ReadWord(out)
	if err != nil {
		return 0, err
	}
	if object == 0 {
		return 0, fmt.Errorf("KTF native module refused to create application %#x", identifier)
	}
	return object, nil
}

// SendEvent dispatches one event on the title's object.
func (client *NativeClient) SendEvent(ctx context.Context, object, event, first, second uint32) (uint32, error) {
	_, functions, err := client.ReadObjectTable(object, 3)
	if err != nil {
		return 0, err
	}
	if len(functions) < 3 || functions[2] == 0 {
		return 0, fmt.Errorf("KTF native application object at %#x has no dispatch", object)
	}
	return client.CallExport(ctx, functions[2], []uint32{object, event, first, second})
}
