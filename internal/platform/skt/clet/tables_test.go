package clet

import (
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/armcore"
	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt/wipicrttest"
	"github.com/movingwoo/wfeature/internal/testfixture"
)

// The SKT root table and its divergences from the KTF function numbering are
// the whole of what is SKT-specific in the dispatch; see clet_tables.go and
// docs/skt-native.md. These bound them against regression.

func TestSKTFilesystemFunctionSwapsExistAndTell(t *testing.T) {
	// SKT's filesystem table is the specification's order with MC_fsIsExist and
	// MC_fsTell at 15 and 16 exchanged from the KTF table.
	if got := sktFilesystemFunction(15); got != wipicrt.WIPICFileExists {
		t.Errorf("SKT fs 15 = %d, want MC_fsIsExist (%d)", got, wipicrt.WIPICFileExists)
	}
	if got := sktFilesystemFunction(16); got != wipicrt.WIPICFileTell {
		t.Errorf("SKT fs 16 = %d, want MC_fsTell (%d)", got, wipicrt.WIPICFileTell)
	}
	// Every other slot is the specification's own number.
	for _, function := range []uint32{0, 1, 2, 3, 4, 5, 6, 8, 12} {
		if got := sktFilesystemFunction(function); got != function {
			t.Errorf("SKT fs %d = %d, want unchanged", function, got)
		}
	}
}

func TestSKTMediaFunctionsMapToRuntime(t *testing.T) {
	want := map[uint32]uint32{
		0:  wipicrt.WIPICMediaClipCreate,
		1:  wipicrt.WIPICMediaClipFree,
		2:  wipicrt.WIPICMediaSetWaterMark,
		4:  wipicrt.WIPICMediaClipPutData,
		10: wipicrt.WIPICMediaClipClearData,
		12: wipicrt.WIPICMediaClipGetVolume,
		13: wipicrt.WIPICMediaClipSetVolume,
		14: wipicrt.WIPICMediaPlay,
		17: wipicrt.WIPICMediaStop,
		20: wipicrt.WIPICMediaSetVolume,
		21: wipicrt.WIPICMediaVibrator,
		24: wipicrt.WIPICMediaSetMuteState,
		25: wipicrt.WIPICMediaGetMuteState,
	}
	for slot, expected := range want {
		if got, ok := sktMediaFunctions[slot]; !ok || got != expected {
			t.Errorf("SKT media %d = (%d, %v), want %d", slot, got, ok, expected)
		}
	}
}

func TestSKTRootSlotOrder(t *testing.T) {
	// The SKT root order read off both local titles (docs/skt-native.md).
	cases := []struct {
		name string
		slot int
		want int
	}{
		{"kernel", sktRootKernel, 0}, {"graphics", sktRootGraphics, 1},
		{"filesystem", sktRootFilesystem, 3}, {"misc", sktRootMisc, 4},
		{"net", sktRootNet, 5}, {"util", sktRootUtil, 6}, {"media", sktRootMedia, 7},
		{"serial", sktRootSerial, 9}, {"phone", sktRootPhone, 10},
		{"terminal", sktRootTerminal, 11}, {"clibrary", sktRootCLibrary, 14},
	}
	for _, c := range cases {
		if c.slot != c.want {
			t.Errorf("SKT root %s = %d, want %d", c.name, c.slot, c.want)
		}
	}
}

func TestSKTCallocReturnsPayloadAfterHandle(t *testing.T) {
	session := fixtureSession(t, fixtureProgram(t, testfixture.SKTCletOptions{}), nil)
	defer session.Close()
	runtime := session.Client.runtime
	ctx := armcore.NewContext()
	ctx.Registers[0] = 1
	handle, err := runtime.handleCletCall(armcore.NewThread(ctx), wipicrt.WIPICKernelCalloc)
	if err != nil {
		t.Fatal(err)
	}
	data, err := runtime.ReadWord(handle)
	if err != nil || data != handle+4 {
		t.Fatalf("calloc data = %#x, %v, want handle %#x + 4", data, err, handle)
	}
	if got := wipicrttest.ReadBytes(t, runtime.Client, data, 1)[0]; got != 0 {
		t.Fatalf("calloc payload = %#x, want zero", got)
	}
	ctx.Registers[0] = data - 4
	if _, err := runtime.handleCletCall(armcore.NewThread(ctx), wipicrt.WIPICKernelFree); err != nil {
		t.Fatal(err)
	}
	if _, live := runtime.WIPICAllocations[handle]; live {
		t.Error("free did not release the payload's handle")
	}
}

func TestSKTExtendedGraphicsThroughGuestTable(t *testing.T) {
	store, _ := backend.NewMemorySaveStore(nil)
	session := fixtureSession(t, fixtureProgram(t, testfixture.SKTCletOptions{}), store)
	defer session.Close()
	runtime := session.Client.runtime
	table, err := runtime.ReadWord(session.Client.clet.root + sktRootGraphics*4)
	if err != nil {
		t.Fatal(err)
	}
	for _, index := range []uint32{sktGraphicsPropertyGet, sktGraphicsPropertySet} {
		stub, err := runtime.ReadWord(table + index*4)
		if err != nil {
			t.Fatal(err)
		}
		want := uint64(svcCategoryClet)<<32 | sktRootGraphics<<16 | uint64(index)
		if runtime.StubKeys[stub] != want {
			t.Errorf("graphics slot %d points at service %#x, want %#x", index, runtime.StubKeys[stub], want)
		}
	}
}

func TestSKTClipSetPositionRewindsLoadedAudio(t *testing.T) {
	store, _ := backend.NewMemorySaveStore(nil)
	session := fixtureSession(t, fixtureProgram(t, testfixture.SKTCletOptions{}), store)
	defer session.Close()
	runtime := session.Client.runtime
	call := func(slot, arg0, arg1, arg2 uint32) uint32 {
		t.Helper()
		ctx := armcore.NewContext()
		ctx.Registers[0], ctx.Registers[1], ctx.Registers[2] = arg0, arg1, arg2
		got, err := runtime.handleCletCall(armcore.NewThread(ctx), sktRootMedia<<16|slot)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	sound := wipicrttest.OneNoteSMAF()
	clip := call(0, 0, uint32(len(sound)), 0)
	if got := call(11, clip, 0, 0); got != 0 {
		t.Fatalf("position zero before first play = %#x", got)
	}
	buf, err := runtime.AllocateBytes(sound)
	if err != nil {
		t.Fatal(err)
	}
	if put := call(4, clip, buf, uint32(len(sound))); put != uint32(len(sound)) {
		t.Fatalf("put = %d", put)
	}
	if got := call(14, clip, 1, 0); got != 0 {
		t.Fatalf("play = %#x", got)
	}
	handle := runtime.WIPICClips[clip].State.Handle
	session.options.Clock.(*wipicrt.ManualClock).Advance(20 * time.Millisecond)
	before, err := runtime.Client.Audio.Playback(handle, runtime.GuestElapsed())
	if err != nil || before.Position <= 0 {
		t.Fatalf("playback before rewind = %+v, %v", before, err)
	}
	if got := call(11, clip, 0, 0); got != 0 {
		t.Fatalf("rewind = %#x", got)
	}
	after, err := runtime.Client.Audio.Playback(handle, runtime.GuestElapsed())
	if err != nil || after.Position != 0 || !after.Playing {
		t.Fatalf("playback after rewind = %+v, %v", after, err)
	}
	if got := call(11, clip, 5, 0); got != 0xfffffff0 {
		t.Fatalf("unsupported seek = %#x", got)
	}
	if got := call(11, 0, 0, 0); got != wipicrt.WipiErrorCode {
		t.Fatalf("invalid clip = %#x", got)
	}
}

func TestSKTKernelTimerWithOption(t *testing.T) {
	store, _ := backend.NewMemorySaveStore(nil)
	session := fixtureSession(t, fixtureProgram(t, testfixture.SKTCletOptions{}), store)
	defer session.Close()
	runtime := session.Client.runtime
	if len(runtime.PendingTimers) != 1 {
		t.Fatalf("fixture armed %d timers, want one", len(runtime.PendingTimers))
	}
	original := runtime.PendingTimers[0]
	stack, err := runtime.AllocateWords([]uint32{0})
	if err != nil {
		t.Fatal(err)
	}
	thread := armcore.NewThread(armcore.NewContext())
	if err := thread.SetRegister(armcore.RegisterSP, stack); err != nil {
		t.Fatal(err)
	}
	for i, value := range []uint32{original.Pointer, 37, 1, 0x1234} {
		if err := thread.SetRegister(i, value); err != nil {
			t.Fatal(err)
		}
	}
	got, err := runtime.handleCletCall(thread, sktRootKernel<<16|45)
	if err != nil || got != 0 {
		t.Fatalf("arm timer: %#x, %v", got, err)
	}
	timers := runtime.PendingTimers
	const delay = 1<<32 | 37
	if len(timers) != 1 || timers[0].Pointer != original.Pointer || timers[0].Callback != original.Callback ||
		timers[0].Delay != delay || timers[0].Param != 0x1234 {
		t.Fatalf("rearmed timer: %+v", timers)
	}
	session.Client.clet.program.TimerReturnsOne = true
	for _, tc := range []struct{ slot, want uint32 }{{45, 1}, {wipicrt.WIPICKernelSetTimer, 0}} {
		got, err := runtime.handleCletCall(thread, tc.slot)
		if err != nil || got != tc.want || len(runtime.PendingTimers) != 1 || runtime.PendingTimers[0].Delay != delay {
			t.Fatalf("timer slot %d: %#x, %v, timers %+v", tc.slot, got, err, runtime.PendingTimers)
		}
	}
	if err := runtime.WriteWord(stack, 1); err != nil {
		t.Fatal(err)
	}
	if err := thread.SetRegister(1, 99); err != nil {
		t.Fatal(err)
	}
	got, err = runtime.handleCletCall(thread, sktRootKernel<<16|45)
	if err != nil || got != wipicrt.WIPICErrorInvalid || len(runtime.PendingTimers) != 1 || runtime.PendingTimers[0].Delay != delay {
		t.Fatalf("unknown timer option: %#x, %v, timers %+v", got, err, runtime.PendingTimers)
	}
}

// TestSKTHandsetCallsTitlesFallBackOn pins the handset's own slots three
// titles call: the default volume by category name, and two the titles carry
// on without — a text the kernel is asked for and the font faces.
func TestSKTHandsetCallsTitlesFallBackOn(t *testing.T) {
	store, _ := backend.NewMemorySaveStore(nil)
	session := fixtureSession(t, fixtureProgram(t, testfixture.SKTCletOptions{}), store)
	defer session.Close()
	runtime := session.Client.runtime
	call := func(slot, function uint32, registers ...uint32) uint32 {
		t.Helper()
		thread := armcore.NewThread(armcore.NewContext())
		for index, value := range registers {
			if err := thread.SetRegister(index, value); err != nil {
				t.Fatal(err)
			}
		}
		result, err := runtime.handleCletCall(thread, slot<<16|function)
		if err != nil {
			t.Fatalf("root %d function %d: %v", slot, function, err)
		}
		return result
	}
	general, err := runtime.AllocateBytes([]byte("GENERAL\x00"))
	if err != nil {
		t.Fatal(err)
	}
	ring, err := runtime.AllocateBytes([]byte("RING\x00"))
	if err != nil {
		t.Fatal(err)
	}
	buffer, err := runtime.AllocateBytes(make([]byte, 1024))
	if err != nil {
		t.Fatal(err)
	}
	session.Client.Audio.SetVolume(60)
	if got := call(sktRootMedia, sktMediaDefaultVolume, general); got != 60 {
		t.Errorf("default volume of GENERAL = %d, want the device's 60", got)
	}
	if got := call(sktRootMedia, sktMediaDefaultVolume, ring); got != wipicrt.WIPICErrorInvalid {
		t.Errorf("default volume of RING = %#x, want M_E_INVALID", got)
	}
	if got := call(sktRootKernel, sktKernelVersionText, buffer, 150); got != wipicrt.WIPICErrorInvalid {
		t.Errorf("kernel 63 = %#x, want M_E_INVALID", got)
	}
	if got := call(sktRootGraphics, sktGraphicsFontFaces, buffer, 1024); got != wipicrt.WIPICErrorInvalid {
		t.Errorf("graphics 54 = %#x, want M_E_INVALID", got)
	}
}
