package skt

import (
	"bytes"

	"github.com/movingwoo/wfeature/internal/sgsvm"
)

func (g *scriptGraphics) scroll(vm *sgsvm.VM) error {
	a := vm.Args(4)
	buffer, dx, dy, mode := int(a[0]), int(a[1]), int(a[2]), int(a[3])
	if buffer < 0 || buffer > 1 || mode < 0 || mode > 1 {
		return nil
	}
	if err := vm.ChargeWork(len(g.pixels) + 1); err != nil {
		return err
	}
	// The original oversized blank path always clears the drawing buffer,
	// including when the caller selected backup. Exact dimensions do not.
	if mode == 0 && (dx < -g.width || dx > g.width || dy < -g.height || dy > g.height) {
		for i := range g.pixels {
			g.pixels[i] = 255
		}
		return nil
	}
	dst := g.pixels
	if buffer == 1 {
		dst = g.backup
	}
	scrollScriptPixels(dst, g.width, g.height, 1, dx, dy, mode == 1)
	return nil
}

// The indexed and RGBA buffers use the same displacement and white fill.
// Reduce guest offsets before converting them to byte offsets.
func scrollScriptPixels(dst []byte, width, height, pixelSize, dx, dy int, wrap bool) {
	if wrap {
		dx = (dx%width + width) % width
		dy = (dy%height + height) % height
	} else {
		dx = max(-width, min(width, dx))
		dy = max(-height, min(height, dy))
	}
	if dx == 0 && dy == 0 {
		return
	}
	stride := width * pixelSize
	src := bytes.Clone(dst)
	if !wrap {
		for i := range dst {
			dst[i] = 255
		}
	}
	left, right := max(0, dx)*pixelSize, min(width, width+dx)*pixelSize
	for y := 0; y < height; y++ {
		sy := y - dy
		if wrap {
			sy = (sy + height) % height
		} else if sy < 0 || sy >= height {
			continue
		}
		row := dst[y*stride : (y+1)*stride]
		old := src[sy*stride : (sy+1)*stride]
		copy(row[left:right], old[left-dx*pixelSize:])
		if wrap {
			copy(row[:left], old[stride-left:])
		}
	}
}
