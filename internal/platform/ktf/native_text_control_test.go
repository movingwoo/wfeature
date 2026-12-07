package ktf

import (
	"bytes"
	"errors"
	"image/color"
	"testing"

	"github.com/movingwoo/wfeature/internal/backend"
)

func TestNativeTextControlHandlesKeypadAndConvertsItsText(t *testing.T) {
	p := newTestNativePlatform(t, nil)
	out, err := p.client.Allocate(16)
	if err != nil {
		t.Fatal(err)
	}
	nativeCall(t, servedSlot(t, p, NativeEntryObject, nativeObjectQueryInterface), 0, 0x01003009, out)
	object, err := p.client.ReadWord(out)
	if err != nil {
		t.Fatal(err)
	}
	s := nativeInterfaceSurface(0x01003009)
	put := servedSlot(t, p, s, 8)
	nativeCall(t, servedSlot(t, p, s, 0x40), object, 2)
	for _, key := range []uint32{nativeKeyDigitBase + 2, nativeKeyDigitBase + 3, nativeKeyDigitBase + 4, NativeKeyStar, nativeKeyDigitBase + 5} {
		nativeCall(t, put, object, nativeEventKeyTyped, key, 0)
	}
	ptr := nativeCall(t, servedSlot(t, p, s, 0x38), object)
	nativeCall(t, servedSlot(t, p, NativePlatformTable, 0xa0), ptr, ^uint32(0), out, 16)
	if got := string(nativeRead(t, p, out, 3)); got != "25\x00" {
		t.Fatalf("narrow text %q", got)
	}
}

func TestNativeTextControlPaintsItsActiveRectangle(t *testing.T) {
	p := newTestNativePlatform(t, nil)
	slot, err := p.client.Allocate(12)
	if err != nil {
		t.Fatal(err)
	}
	nativeCall(t, servedSlot(t, p, NativeEntryObject, nativeObjectQueryInterface), 0, nativeClassTextControl, slot)
	obj, err := p.client.ReadWord(slot)
	if err != nil {
		t.Fatal(err)
	}
	s := nativeInterfaceSurface(nativeClassTextControl)
	if err = p.client.core.Memory().Write(slot, []byte{11, 0, 13, 0, 36, 0, 18, 0}); err != nil {
		t.Fatal(err)
	}
	nativeCall(t, servedSlot(t, p, s, 0x18), obj, slot)
	active := servedSlot(t, p, s, 0x14)
	if nativeCall(t, active, obj) != 0 {
		t.Fatal("new control is active")
	}
	nativeCall(t, servedSlot(t, p, s, 0x10), obj, 1)
	if nativeCall(t, active, obj) != 1 {
		t.Fatal("control did not activate")
	}
	before := p.screen.presents
	nativeCall(t, servedSlot(t, p, s, 8), obj, nativeEventKeyTyped, nativeKeyDigitBase+7)
	if p.screen.presents == before {
		t.Fatal("keypad digit was drawn without publishing the field")
	}
	nativeCall(t, servedSlot(t, p, s, 0x0c), obj)
	ink := 0
	for y := 13; y < 31; y++ {
		for x := 11; x < 47; x++ {
			if p.screen.frame.RGBAAt(x, y) == (color.RGBA{A: 255}) {
				ink++
			}
		}
	}
	if ink == 0 || p.screen.frame.RGBAAt(10, 13).A != 0 || p.screen.frame.RGBAAt(47, 13).A != 0 {
		t.Fatal("text outside bounds or no digit ink")
	}
	nativeCall(t, servedSlot(t, p, s, 8), obj, nativeEventKeyTyped, NativeKeyStar)
	for y := 13; y < 31; y++ {
		for x := 11; x < 47; x++ {
			if p.screen.frame.RGBAAt(x, y) != nativeDefaultGround {
				t.Fatal("deleted digit still visible")
			}
		}
	}
	nativeCall(t, servedSlot(t, p, s, 0x10), obj, 0)
	if nativeCall(t, active, obj) != 0 {
		t.Fatal("control did not deactivate")
	}
}

func TestNativeTextControlHostEdits(t *testing.T) {
	p := newTestNativePlatform(t, nil)
	session := &NativeSession{platform: p}
	ctx := t.Context()
	slot, err := p.client.Allocate(16)
	if err != nil {
		t.Fatal(err)
	}
	surface := nativeInterfaceSurface(nativeClassTextControl)
	create := func() uint32 {
		t.Helper()
		nativeCall(t, servedSlot(t, p, NativeEntryObject, nativeObjectQueryInterface), 0, nativeClassTextControl, slot)
		obj, err := p.client.ReadWord(slot)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.client.core.Memory().Write(slot, []byte{5, 0, 5, 0, 80, 0, 20, 0}); err != nil {
			t.Fatal(err)
		}
		nativeCall(t, servedSlot(t, p, surface, 0x18), obj, slot)
		nativeCall(t, servedSlot(t, p, surface, 0x40), obj, 3)
		return obj
	}
	field, other := create(), create()
	active := servedSlot(t, p, surface, 0x10)
	nativeCall(t, active, field, 1)
	open := func() *backend.TextInput {
		t.Helper()
		edit, err := session.TextInput(ctx)
		if err != nil || edit.MaxLength != 3 || edit.Multiline || edit.Append {
			t.Fatalf("active control = %+v, %v", edit, err)
		}
		return edit
	}
	edit := open()
	nativeCall(t, active, other, 1)
	if _, err := session.TextInput(ctx); !errors.Is(err, backend.ErrNoTextInput) {
		t.Fatalf("two active controls: %v", err)
	}
	nativeCall(t, active, other, 0)
	if err := edit.Commit(ctx, "old"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("stale edit after focus change: %v", err)
	}
	edit = open()
	put := servedSlot(t, p, surface, 8)
	nativeCall(t, put, field, nativeEventKeyTyped, nativeKeyDigitBase+2)
	nativeCall(t, put, field, nativeEventKeyTyped, NativeKeyClear)
	if err := edit.Commit(ctx, "old"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("stale edit after typing and deletion: %v", err)
	}
	edit = open()
	for _, text := range []string{"ABCD", "\U0001f600", "A\x00B", "\n"} {
		if err := edit.Commit(ctx, text); !errors.Is(err, backend.ErrInvalidTextInput) {
			t.Fatalf("invalid replacement %q: %v", text, err)
		}
	}
	// Repainting an unchanged field leaves a corrected submission available.
	nativeCall(t, active, field, 1)
	nativeCall(t, servedSlot(t, p, surface, 0x0c), field)
	const name = "A\ud55cB"
	before := p.screen.presents
	if err := edit.Commit(ctx, name); err != nil {
		t.Fatal(err)
	}
	if p.screen.presents == before {
		t.Fatal("Host edit was drawn without publishing the field")
	}
	ptr := nativeCall(t, servedSlot(t, p, surface, 0x38), field)
	if raw := nativeRead(t, p, ptr, 8); !bytes.Equal(raw, []byte{'A', 0, 0xc7, 0xd1, 'B', 0, 0, 0}) {
		t.Fatalf("guest text and terminator = %x", raw)
	}
	edit = open()
	if edit.Text != name {
		t.Fatalf("reopened text = %q", edit.Text)
	}
	if err := p.client.core.Memory().Write(ptr, []byte{'Z', 0}); err != nil {
		t.Fatal(err)
	}
	if err := edit.Commit(ctx, "old"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("edit after a direct guest buffer write: %v", err)
	}
	edit = open()
	nativeCall(t, servedSlot(t, p, surface, 4), field)
	if err := edit.Commit(ctx, "old"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("edit after releasing its control: %v", err)
	}
}
