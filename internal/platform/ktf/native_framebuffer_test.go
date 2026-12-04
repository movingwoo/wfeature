package ktf

import (
	"encoding/binary"
	"image/color"
	"testing"

	"github.com/movingwoo/wfeature/internal/armcore"
)

func TestNativeDirectDisplaySharesPixelsWithDrawRectangle(t *testing.T) {
	p := newTestNativePlatform(t, nil)
	const base uint32 = 0x01fa2b68
	if err := p.client.core.Memory().Map(base, 120*320*2, armcore.PermissionReadWrite); err != nil {
		t.Fatal(err)
	}
	p.client.directDisplay = true
	rect, err := p.client.Allocate(8)
	if err != nil {
		t.Fatal(err)
	}
	bounds := []byte{0, 0, 1, 0, 1, 0, 1, 0}
	if err := p.client.core.Memory().Write(rect, bounds); err != nil {
		t.Fatal(err)
	}
	nativeCall(t, p.drawRectangle, 0, rect, nativeNoColour, 0xff000000)
	if pixel := binary.LittleEndian.Uint16(nativeRead(t, p, base+240, 2)); pixel != 31 {
		t.Fatalf("display row 1 pixel %#04x, want blue", pixel)
	}
	if err := p.client.core.Memory().Write(base, []byte{0, 0xf8}); err != nil {
		t.Fatal(err)
	}
	nativeCall(t, p.present)
	if got := p.screen.frame.RGBAAt(0, 0); got != (color.RGBA{R: 255, A: 255}) {
		t.Fatal("direct framebuffer update", got)
	}
}
