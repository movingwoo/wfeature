package ktf

import (
	"encoding/binary"
	"image/color"
	"testing"
)

func TestNativeResourceImageHasItsOwnCropAndPixels(t *testing.T) {
	pixels := buildBitmap(3, 1, []color.RGBA{{R: 255, A: 255}, {G: 255, A: 255}}, []byte{0, 1, 0, 0})
	prefix := []byte("\x0c\x00image/bmp\x00")
	resource := buildResourceFile([]nativeResourceGroup{{Kind: 6, First: 3}}, [][]byte{append(prefix, pixels...)})
	p := newTestNativePlatform(t, map[string][]byte{"pictures.bar": resource})
	load := servedSlot(t, p, NativeEntryObject, 0x4c)
	name := nativeString(t, p, "pictures.bar")
	object := nativeCall(t, load, 0, name, 3, 0)
	if object == 0 || nativeCall(t, load, 0, name, 4, 0) != 0 {
		t.Fatal("wrong resource lookup")
	}
	surface := nativeInterfaceSurface(nativeClassImage)
	info, err := p.client.Allocate(16)
	if err != nil {
		t.Fatal(err)
	}
	nativeCall(t, servedSlot(t, p, surface, 0x10), object, info)
	record := nativeRead(t, p, info, nativeImageInfoSize)
	if binary.LittleEndian.Uint16(record) != 3 || binary.LittleEndian.Uint16(record[2:]) != 1 {
		t.Fatalf("wrong dimensions %x", record)
	}
	set := servedSlot(t, p, surface, 0x14)
	nativeCall(t, set, object, 1, 1, 0)
	nativeCall(t, set, object, 0, 1, 1)
	nativeCall(t, servedSlot(t, p, surface, 8), object, 4, 5)
	if got := p.screen.frame.RGBAAt(4, 5); got.G != 255 || got.R != 0 || p.screen.frame.RGBAAt(5, 5).A != 0 {
		t.Fatal("cropped source did not reach its destination", got)
	}
	nativeCall(t, servedSlot(t, p, surface, 4), object)
	if _, ok := p.client.blocks[object]; ok {
		t.Fatal("released image is still allocated")
	}
}
