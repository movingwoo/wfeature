package skt

import (
	"testing"

	"github.com/movingwoo/wfeature/internal/jvm"
)

func TestMIDPCanvasReceivesHandsetCallKey(t *testing.T) {
	archive, err := Open(canvasJAR)
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := Start(archive, testRuntimeOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Destroy(true) })
	for _, event := range []KeyEventType{KeyPressed, KeyRepeated, KeyReleased} {
		if err := runtime.SendKey(event, KeyCodeCall); err != nil {
			t.Fatal(err)
		}
		if got := invokeFixtureInt(t, runtime, "CanvasMIDlet", "lastKeyCode"); got != 190 {
			t.Fatalf("%s delivered %d, want handset call code 190", event, got)
		}
	}
}

func TestEZJavaCanvasKeysAndActions(t *testing.T) {
	archive, err := Open(canvasJAR)
	if err != nil {
		t.Fatal(err)
	}
	archive.Descriptor.EZJava = true
	guest, err := Start(archive, testRuntimeOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guest.Destroy(true) })
	for _, tc := range []struct {
		device, key, action int32
		name                string
	}{
		{KeyCodeUp, -1, 1, "UP"}, {KeyCodeDown, -2, 6, "DOWN"}, {KeyCodeLeft, -3, 2, "LEFT"}, {KeyCodeRight, -4, 5, "RIGHT"},
		{KeyCodeFire, -5, 8, "FIRE"}, {KeyCodeSoft1, -6, 0, "SOFT1"}, {KeyCodeSoft2, -7, 0, "SOFT2"}, {KeyCodeClear, -8, 0, "CLEAR"},
		{KeyCodeCall, -10, 0, "CALL"}, {-1, -11, 0, "END"}, {13, -13, 0, "VOLUME UP"}, {14, -14, 0, "VOLUME DOWN"}, {'5', '5', 8, "5"},
	} {
		for _, event := range []KeyEventType{KeyPressed, KeyRepeated, KeyReleased} {
			if err := guest.SendKey(event, tc.device); err != nil {
				t.Fatal(err)
			}
			if got := invokeFixtureInt(t, guest, "CanvasMIDlet", "lastKeyCode"); got != tc.key {
				t.Errorf("%s device %d delivered %d, want %d", event, tc.device, got, tc.key)
			}
		}
		canvas := guest.currentDisplayable
		action, _ := wipiStreamCall(t, guest, canvas, "getGameAction", "(I)I", jvm.IntValue(tc.key)).Int32()
		if action != tc.action {
			t.Errorf("key %d action %d, want %d", tc.key, action, tc.action)
		}
		if action != 0 && tc.device != '5' {
			key, _ := wipiStreamCall(t, guest, canvas, "getKeyCode", "(I)I", jvm.IntValue(action)).Int32()
			if key != tc.key {
				t.Errorf("action %d returns key %d, want %d", action, key, tc.key)
			}
		}
		name, _ := wipiStreamCall(t, guest, canvas, "getKeyName", "(I)Ljava/lang/String;", jvm.IntValue(tc.key)).Reference()
		if name.Native != tc.name {
			t.Errorf("key %d has name %q, want %q", tc.key, name.Native, tc.name)
		}
	}
}

func TestCanvasWithoutCommandsReceivesHandsetMenuKey(t *testing.T) {
	archive, err := Open(canvasJAR)
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := Start(archive, Options{Framebuffer: newTestFramebuffer(t, 4, 3)})
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range []KeyEventType{KeyPressed, KeyRepeated, KeyReleased} {
		if err := runtime.SendKey(event, KeyCodeSoft1); err != nil {
			t.Fatal(err)
		}
		if code := invokeFixtureInt(t, runtime, "CanvasMIDlet", "lastKeyCode"); code != 129 {
			t.Fatalf("%s delivered %d, want handset menu code 129", event, code)
		}
	}
	if events := invokeFixtureInt(t, runtime, "CanvasMIDlet", "keyEvents"); events != 132 {
		t.Fatalf("key events = %d, want press/repeat/release sequence 132", events)
	}

	// Commands retain ownership of the soft keys, even without a listener.
	data := runtime.displayableState(runtime.currentDisplayable)
	data.commands = []*jvm.Object{{ClassName: "javax/microedition/lcdui/Command"}}
	for _, key := range []int32{KeyCodeSoft1, KeyCodeSoft2} {
		for _, event := range []KeyEventType{KeyPressed, KeyRepeated, KeyReleased} {
			if err := runtime.SendKey(event, key); err != nil {
				t.Fatal(err)
			}
		}
	}
	if events := invokeFixtureInt(t, runtime, "CanvasMIDlet", "keyEvents"); events != 132 {
		t.Fatalf("commands leaked raw Canvas events: %d", events)
	}
}

// The names are the ones both WIPI platforms answer to, so a scripted run reads
// the same whichever vendor it drives. CLR is the one that was missing: a title
// of this era draws "BACK:CLR" on every screen that can be left, and a run that
// cannot send it cannot get out of a settings screen — which is where that
// title writes its settings.
func TestKeyCodeByNameCoversTheNamesTheCommandLineUses(t *testing.T) {
	for name, want := range map[string]int32{
		"up": KeyCodeUp, "down": KeyCodeDown, "left": KeyCodeLeft, "right": KeyCodeRight,
		"fire": KeyCodeFire, "ok": KeyCodeFire, "FIRE": KeyCodeFire,
		"soft1": KeyCodeSoft1, "soft2": KeyCodeSoft2,
		"call": KeyCodeCall, "clear": KeyCodeClear, "clr": KeyCodeClear, "back": KeyCodeClear,
		"0": '0', "9": '9', "*": '*', "#": '#',
	} {
		got, ok := KeyCodeByName(name)
		if !ok || got != want {
			t.Errorf("KeyCodeByName(%q) = %d, %v; want %d, true", name, got, ok, want)
		}
	}
	for _, name := range []string{"", "sideways", "10", "fire2"} {
		if _, ok := KeyCodeByName(name); ok {
			t.Errorf("KeyCodeByName(%q) resolved, want it rejected", name)
		}
	}
}

// The pad this runtime hands the shared rule is the four navigation keys and
// the digits a keypad prints them on: a local side-scroller walks on both.
func TestThePadIsTheNavigationKeysAndTheDigitsUnderThem(t *testing.T) {
	for _, code := range []int32{KeyCodeUp, KeyCodeDown, KeyCodeLeft, KeyCodeRight, '2', '4', '6', '8'} {
		if !isPadKey(code) {
			t.Errorf("%d is not counted as the pad", code)
		}
	}
	for _, code := range []int32{KeyCodeFire, KeyCodeSoft1, KeyCodeSoft2, KeyCodeClear, '1', '3', '5', '7', '9', '0', '*', '#'} {
		if isPadKey(code) {
			t.Errorf("%d is counted as the pad", code)
		}
	}
}

// A Jlet's Card is handed the WIPI key code, not this vendor's MIDP one. The
// numbers are read off two local titles that disagree about everything else:
// one keys a per-handset resource table on them, the other switches on them
// directly. Both sets are the same, and both are the EventQueue game keys.
func TestAJletReadsTheWIPIKeyCodes(t *testing.T) {
	for device, want := range map[int32]int32{
		KeyCodeUp:    wipiKeyUp,
		KeyCodeLeft:  wipiKeyLeft,
		KeyCodeRight: wipiKeyRight,
		KeyCodeDown:  wipiKeyDown,
		KeyCodeFire:  wipiKeyFire,
		KeyCodeSoft1: wipiKeySoft1,
		KeyCodeSoft2: wipiKeySoft2,
		KeyCodeClear: wipiKeyClear,
		KeyCodeCall:  wipiKeySend,
	} {
		if got := wipiKeyOfDevice(device); got != want {
			t.Errorf("wipiKeyOfDevice(%d) = %d, want %d", device, got, want)
		}
	}
	// An ITU key is its ASCII value on both sides, so it passes through.
	for _, code := range []int32{'0', '5', '9', '*', '#'} {
		if got := wipiKeyOfDevice(code); got != code {
			t.Errorf("wipiKeyOfDevice(%d) = %d, want it unchanged", code, got)
		}
	}
}

// getGameAction and getKeyCode answer in the same vocabulary the Card is
// handed, so a title that asks what it just received gets an answer it can
// compare against what it will receive next.
func TestTheGameActionsRoundTripThroughTheWIPIKeyCodes(t *testing.T) {
	for _, device := range []int32{KeyCodeUp, KeyCodeLeft, KeyCodeRight, KeyCodeDown, KeyCodeFire} {
		key := wipiKeyOfDevice(device)
		action, err := wipiGameAction(nil, []jvm.Value{jvm.IntValue(key)})
		if err != nil {
			t.Fatalf("getGameAction(%d) error = %v", key, err)
		}
		value, err := action.Int32()
		if err != nil {
			t.Fatalf("getGameAction(%d) value = %v", key, err)
		}
		back, err := wipiKeyCode(nil, []jvm.Value{jvm.IntValue(value)})
		if err != nil {
			t.Fatalf("getKeyCode(%d) error = %v", value, err)
		}
		got, err := back.Int32()
		if err != nil {
			t.Fatalf("getKeyCode(%d) value = %v", value, err)
		}
		if got != key {
			t.Errorf("getKeyCode(getGameAction(%d)) = %d, want %d", key, got, key)
		}
	}
	// The digits a handset lets stand in for the pad answer the pad's action,
	// and the digits that are only digits answer nothing.
	for digit, want := range map[int32]int32{'2': wipiKeyUp, '4': wipiKeyLeft, '6': wipiKeyRight, '8': wipiKeyDown, '5': wipiKeyFire, '0': 0} {
		action, err := wipiGameAction(nil, []jvm.Value{jvm.IntValue(digit)})
		if err != nil {
			t.Fatalf("getGameAction(%q) error = %v", digit, err)
		}
		got, err := action.Int32()
		if err != nil {
			t.Fatalf("getGameAction(%q) value = %v", digit, err)
		}
		if got != want {
			t.Errorf("getGameAction(%q) = %d, want %d", digit, got, want)
		}
	}
}
