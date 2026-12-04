package ktf

import (
	"image/color"
	"testing"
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
	nativeCall(t, servedSlot(t, p, s, 8), obj, nativeEventKeyTyped, nativeKeyDigitBase+7)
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
