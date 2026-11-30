package ktf

import (
	"errors"
	"testing"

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
