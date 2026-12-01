package ktf

import (
	"encoding/binary"
	"image"
	"image/color"
)

// A captured BREW record carries the physical addresses of pixels (0,0) and
// (0,1). Its module probes both by drawing black and white through IDisplay
// and reading there, then draws straight to the same RGB565 pixels.
const (
	nativeDisplayBase   = 0x01fa2b68
	nativeDisplayWidth  = 120
	nativeDisplayHeight = 320
)

func (p *NativePlatform) writeDisplay(area image.Rectangle, colour color.RGBA) error {
	area = area.Intersect(image.Rect(0, 0, nativeDisplayWidth, nativeDisplayHeight))
	if area.Empty() {
		return nil
	}
	row := make([]byte, area.Dx()*2)
	pixel := encode565(colour)
	for i := 0; i < len(row); i += 2 {
		binary.LittleEndian.PutUint16(row[i:], pixel)
	}
	for y := area.Min.Y; y < area.Max.Y; y++ {
		address := uint32(nativeDisplayBase + (y*nativeDisplayWidth+area.Min.X)*2)
		if err := p.client.core.Memory().Write(address, row); err != nil {
			return err
		}
	}
	return nil
}

func (p *NativePlatform) readDisplay() error {
	area := p.screen.frame.Bounds().Intersect(image.Rect(0, 0, nativeDisplayWidth, nativeDisplayHeight))
	row := make([]byte, area.Dx()*2)
	for y := area.Min.Y; y < area.Max.Y; y++ {
		address := uint32(nativeDisplayBase + y*nativeDisplayWidth*2)
		if err := p.client.core.Memory().Read(address, row); err != nil {
			return err
		}
		for x := 0; x < area.Dx(); x++ {
			p.screen.frame.SetRGBA(x, y, decode565(binary.LittleEndian.Uint16(row[x*2:])))
		}
	}
	return nil
}
