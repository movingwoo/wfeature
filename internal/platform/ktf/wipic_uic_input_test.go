package ktf

import (
	"errors"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/armcore"
	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/jvm"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
)

func uicCall(t *testing.T, runtime *initializationRuntime, function uint32, args ...uint32) uint32 {
	t.Helper()
	regs := armcore.NewContext()
	copy(regs.Registers[:], args)
	result, err := runtime.HandleWIPICTableCall(armcore.NewThread(regs), wipicrt.WIPICTableUIC, function)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func newUICField(t *testing.T, runtime *initializationRuntime, limit uint32) uint32 {
	t.Helper()
	name, err := runtime.AllocateBytes([]byte("TextComponent\x00"))
	if err != nil {
		t.Fatal(err)
	}
	app := uicCall(t, runtime, 0)
	class := uicCall(t, runtime, 1, name)
	field := uicCall(t, runtime, 2, app, class)
	uicCall(t, runtime, 35, field, limit)
	uicCall(t, runtime, 11, field, 1)
	return field
}

// The C card reads the widget's bytes to paint its own text. A read made by
// another callback does not make the field visible.
func paintUICFields(t *testing.T, runtime *initializationRuntime, fields ...uint32) {
	t.Helper()
	buf, err := runtime.Allocate(32)
	if err != nil {
		t.Fatal(err)
	}
	runtime.RepaintServicing = true
	defer func() { runtime.RepaintServicing = false }()
	runtime.beginTextReads()
	for _, field := range fields {
		uicCall(t, runtime, 37, field, 0, buf, 32)
	}
	runtime.endTextReads(runtime.topCard(), true)
	flushUICFrame(t, runtime)
}

func flushUICFrame(t *testing.T, runtime *initializationRuntime) {
	t.Helper()
	if _, err := runtime.WIPICGetScreenFramebuffer(); err != nil {
		t.Fatal(err)
	}
	if err := runtime.PresentScreen(); err != nil {
		t.Fatal(err)
	}
}

func TestUICHostTextFollowsTheTimerThatFlushesTheFrame(t *testing.T) {
	client, runtime := newTestRuntime(t)
	session := &Session{Client: client}
	card := newWidget(jvm.ObjectClass)
	runtime.displayCards = append(runtime.displayCards, card)
	field := newUICField(t, runtime, 12)
	buf, err := runtime.Allocate(13)
	if err != nil {
		t.Fatal(err)
	}
	client.ActiveTimer = &wipicrt.WIPICTimer{}
	uicCall(t, runtime, 37, field, 0, buf, 13)
	flushUICFrame(t, runtime)
	client.ActiveTimer = nil
	// An intervening Java paint leaves the timer's explicit frame on the LCD.
	runtime.beginTextReads()
	runtime.endTextReads(card, true)
	edit, err := session.TextInput(t.Context())
	if err != nil || edit.Append {
		t.Fatalf("timer-drawn field = %+v, %v", edit, err)
	}
	client.ActiveTimer = &wipicrt.WIPICTimer{}
	uicCall(t, runtime, 37, field, 0, buf, 13)
	client.ActiveTimer = &wipicrt.WIPICTimer{}
	flushUICFrame(t, runtime)
	client.ActiveTimer = nil
	if err := edit.Commit(t.Context(), "stale"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("a read from a different timer owned the frame: %v", err)
	}
}

func TestUICPartialLCDUpdateKeepsUncoveredField(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		x, y                       uint32
		reuseBuffer, change, stale bool
	}{
		{"unchanged field pixels", 22, 22, false, false, false},
		{"changed corner", 0, 0, false, true, false},
		{"changed field", 22, 22, false, true, true},
		{"unlocated field with unchanged pixels", 0, 0, true, false, false},
		{"unrelated label at the same address", 0, 0, true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, rt := newTestRuntime(t)
			session := &Session{Client: client}
			rt.displayCards = append(rt.displayCards, newWidget(jvm.ObjectClass))
			field := newUICField(t, rt, 12)
			if !rt.UICText(field).ReplaceText([]byte("ABC")) {
				t.Fatal("could not initialize field")
			}
			buffer, err := rt.Allocate(16)
			if err != nil {
				t.Fatal(err)
			}
			screen, err := rt.WIPICGetScreenFramebuffer()
			if err != nil {
				t.Fatal(err)
			}
			client.ActiveTimer = &wipicrt.WIPICTimer{}
			n := uicCall(t, rt, 37, field, 0, buffer, 16)
			if tc.reuseBuffer {
				if err := client.Core().Memory().Write(buffer, []byte("XYZ")); err != nil {
					t.Fatal(err)
				}
			}
			gc := make([]uint32, wipicrt.WIPICGraphicsContextSize/4)
			gc[rt.WIPICForegroundOffset()/4] = 0xffff
			contextPtr, err := rt.AllocateWords(gc)
			if err != nil {
				t.Fatal(err)
			}
			stack, err := rt.AllocateWords([]uint32{n, contextPtr})
			if err != nil {
				t.Fatal(err)
			}
			regs := armcore.NewContext()
			copy(regs.Registers[:4], []uint32{screen, 20, 27, buffer})
			regs.Registers[armcore.RegisterSP] = stack
			if _, err := rt.HandleWIPICTableCall(armcore.NewThread(regs), wipicrt.WIPICTableGraphics, 17); err != nil {
				t.Fatal(err)
			}
			flushUICFrame(t, rt)
			edit, err := session.TextInput(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			source, err := rt.ReadWIPICFramebuffer(screen)
			if err != nil {
				t.Fatal(err)
			}
			if tc.change {
				address := source.Pixels + tc.y*source.Bpl + tc.x*2
				pixel := readTestBytes(t, client, address, 2)
				pixel[0] ^= 0xff
				pixel[1] ^= 0xff
				if err := client.Core().Memory().Write(address, pixel); err != nil {
					t.Fatal(err)
				}
			}
			if err := rt.FlushLCDRegion(source, int32(tc.x), int32(tc.y), 1, 1); err != nil {
				t.Fatal(err)
			}
			client.ActiveTimer = nil
			err = edit.Commit(t.Context(), "updated")
			if tc.stale {
				if !errors.Is(err, backend.ErrTextInputChanged) {
					t.Fatalf("covered field accepted edit: %v", err)
				}
			} else if err != nil || string(rt.UICText(field).Text) != "updated" {
				t.Fatalf("retained field = %q, %v", rt.UICText(field).Text, err)
			}
		})
	}
}

func TestUICHostTextUsesThePaintedWidget(t *testing.T) {
	client, runtime := newTestRuntime(t)
	session := &Session{Client: client}
	runtime.displayCards = append(runtime.displayCards, newWidget(jvm.ObjectClass))
	field := newUICField(t, runtime, 6)
	if _, err := cInputCall(t, runtime, wipicrt.WIPICIMSetCurrentMode, 0); err != nil {
		t.Fatal(err)
	}
	paintUICFields(t, runtime, field, field)
	edit, err := session.TextInput(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if edit.Append || edit.MaxLength != 6 {
		t.Fatalf("painted UIC text offered append=%t limit=%d", edit.Append, edit.MaxLength)
	}
	for _, invalid := range []string{"abcd\uac00a", "a\x00b", "\U0001F600"} {
		if err := edit.Commit(t.Context(), invalid); !errors.Is(err, backend.ErrInvalidTextInput) {
			t.Fatalf("commit %q: %v", invalid, err)
		}
	}
	paintUICFields(t, runtime, field)
	const text = "ab\uac00"
	if err := edit.Commit(t.Context(), text); err != nil {
		t.Fatal(err)
	}
	buf, err := runtime.Allocate(5)
	if err != nil {
		t.Fatal(err)
	}
	if n := uicCall(t, runtime, 37, field, 0, buf, 5); n != 4 || backend.DecodeEUCKR(readTestBytes(t, client, buf, 4)) != text || !runtime.RepaintPending {
		t.Fatalf("guest read %d bytes, repaint pending %t", n, runtime.RepaintPending)
	}
	edit, err = session.TextInput(t.Context())
	if err != nil || edit.Text != text {
		t.Fatalf("reopened field = %+v, %v", edit, err)
	}
	paintUICFields(t, runtime)
	paintUICFields(t, runtime, field)
	if err := edit.Commit(t.Context(), "stale"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("commit after leaving and returning to the field: %v", err)
	}
	second := newUICField(t, runtime, 6)
	paintUICFields(t, runtime, field, second)
	if _, err := session.TextInput(t.Context()); !errors.Is(err, backend.ErrNoTextInput) {
		t.Fatalf("two visible fields offered an edit: %v", err)
	}
}

func TestUICDoesNotTypeJavaHostCarriers(t *testing.T) {
	for _, test := range []struct {
		name            string
		event           int32
		timer, consumed bool
	}{
		{"press", wipicrt.KeyPressed, false, false},
		{"release forwarded as press", wipicrt.KeyReleased, false, false},
		{"queued press", wipicrt.KeyPressed, true, false},
		{"press after Java consumption", wipicrt.KeyPressed, false, true},
		{"queued release after Java consumption", wipicrt.KeyReleased, true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			clock := wipicrt.NewManualClock(time.Unix(1000, 0))
			client, runtime := newPacedTestRuntime(t, clock, 1)
			session := &Session{Client: client}
			card := newWidget("test/MixedInputCard")
			runtime.displayCards = append(runtime.displayCards, card)
			field := newUICField(t, runtime, 12)
			paintUICFields(t, runtime, field)
			listener, edits := recordingInputMethodListener(t, client, "test/NameListener")
			handler := newGuestInputMethodHandler(t, client, runtime, textConstraintAny, listener)
			forward := func(key int32) {
				if handled := uicCall(t, runtime, 8, field, wipicrt.CInputPressed, uint32(key), 0); handled != 1 {
					t.Errorf("UIC refused forwarded key %d", key)
				}
			}
			var timer uint32
			if test.timer {
				handleEvent, err := runtime.Stub(wipicrt.SVCCategoryWIPIC, wipicrt.WIPICTableUIC<<16|8)
				if err != nil {
					t.Fatal(err)
				}
				// The timer receives (record, key) and calls the C UIC
				// import with (field, key pressed, key, 0).
				callback := installThumb(t, runtime, wipicrt.ImageBase+0x40,
					0x460a, // mov r2, r1
					0x6883, // ldr r3, [r0, #8]
					0x469c, // mov ip, r3
					0x6840, // ldr r0, [r0, #4]
					0x2102, // movs r1, #2
					0x2300, // movs r3, #0
					0x4760, // bx ip
				)
				timer, err = runtime.AllocateWords([]uint32{callback, field, handleEvent})
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := client.vm.RegisterNative(card.ClassName, "keyNotify", "(II)Z", func(vm *jvm.VM, args []jvm.Value) (jvm.Value, error) {
				event, _ := args[1].Int32()
				key, _ := args[2].Int32()
				if test.consumed && event == wipicrt.KeyPressed && key == '0' {
					if _, err := vm.InvokeVirtual(handler, "notifyKeyInput", "(II)Z", args[2], args[1]); err != nil {
						return jvm.VoidValue(), err
					}
				}
				if event == test.event && key == '0' {
					if test.timer {
						kernelTimerCall(t, runtime.WIPICSetTimer, timer, 1, 0, uint32(key))
					} else {
						forward(key)
					}
				}
				return jvm.IntValue(0), nil
			}); err != nil {
				t.Fatal(err)
			}
			runTimer := func() {
				t.Helper()
				if !test.timer {
					return
				}
				clock.Advance(time.Second)
				if n, err := client.ServiceTimers(t.Context(), 1); err != nil || n != 1 {
					t.Fatalf("serviced %d timers: %v", n, err)
				}
			}
			edit, err := session.TextInput(t.Context())
			if err != nil || !edit.Append {
				t.Fatalf("Java append edit = %+v, %v", edit, err)
			}
			revision := runtime.UICText(field).Revision
			err = edit.Commit(t.Context(), "X")
			if test.consumed {
				if err != nil || len(*edits) != 1 || (*edits)[0].text != "X" {
					t.Fatalf("Java delivery = %+v, %v", *edits, err)
				}
			} else if !errors.Is(err, backend.ErrTextInputChanged) || len(*edits) != 0 {
				t.Fatalf("undelivered Java edit = %+v, %v", *edits, err)
			}
			if err := session.SendKey(t.Context(), wipicrt.KeyPressed, '2'); err != nil {
				t.Fatal(err)
			}
			runTimer()
			if got := runtime.UICText(field); got.Revision != revision || len(got.Text) != 0 {
				t.Errorf("Java carrier typed %q into the C widget", got.Text)
			}
			for _, event := range []int32{wipicrt.KeyPressed, wipicrt.KeyReleased} {
				if err := session.SendKey(t.Context(), event, '0'); err != nil {
					t.Fatal(err)
				}
			}
			runTimer()
			if got := string(runtime.UICText(field).Text); got != " " {
				t.Errorf("player zero typed %q, want one space", got)
			}
		})
	}
}
