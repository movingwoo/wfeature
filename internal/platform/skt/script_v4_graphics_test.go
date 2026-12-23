package skt

import (
	"bytes"
	"testing"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/platform/compatibility"
	"github.com/movingwoo/wfeature/internal/sgsvm"
)

func TestWideRGBPaletteIndex(t *testing.T) {
	fb, _ := backend.NewMemoryFramebuffer(1, 1)
	s, err := newWideScreen(fb)
	if err != nil {
		t.Fatal(err)
	}
	runWideStorageTest(t, nil, func(vm *sgsvm.WideVM) {
		for _, tc := range []struct {
			r, g, b int32
			want    uint32
		}{{0, 0, 0, 0}, {255, 255, 255, 0xffffff}, {191, 223, 254, 0xc0e0ff}} {
			for _, v := range []int32{tc.r, tc.g, tc.b} {
				if err := vm.Push(v); err != nil {
					t.Fatal(err)
				}
			}
			for _, id := range []uint16{0x3f, 0x26} {
				if ok, err := s.call(id, vm); !ok || err != nil {
					t.Fatalf("service %#x: %v, %v", id, ok, err)
				}
			}
			if s.g.color != tc.want {
				t.Fatalf("palette color = %#x, want %#x", s.g.color, tc.want)
			}
		}
	})
}

func TestWideIndexedBitmap(t *testing.T) {
	// Two RGB palette colors, transparent index zero, three continuous pixels 1,0,1.
	data := []byte{9, 3, 1, 1, 0, 1, 2, 1, 2, 3, 12, 34, 56, 0xa0}
	img, err := readWideBitmap(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := img.pixel(0); !ok || c != 0x0c2238 {
		t.Fatalf("first pixel = %#x, %v", c, ok)
	}
	if _, ok := img.pixel(1); ok {
		t.Fatal("transparent pixel is opaque")
	}
	if _, err := readWideBitmap(data[:len(data)-1], nil); err == nil {
		t.Fatal("accepted truncated raster")
	}
}

func TestWideExtendedBitmap(t *testing.T) {
	// A 257-pixel line, an external hotspot, and a two-color RGB palette.
	data := []byte{0x89, 1, 1, 1, 0, 0xd4, 0xfe, 44, 1, 1, 2, 9, 8, 7, 21, 22, 23}
	data = append(data, make([]byte, 33)...)
	data[len(data)-1] = 0x80
	b, err := readWideBitmap(data, nil)
	if err != nil || b.w != 257 || b.h != 1 || b.ax != -300 || b.ay != 300 {
		t.Fatalf("extended geometry = %dx%d (%d,%d), %v", b.w, b.h, b.ax, b.ay, err)
	}
	if c, ok := b.pixel(256); !ok || c != 0x151617 {
		t.Fatalf("last extended pixel = %#x, %v", c, ok)
	}
	for _, size := range []int{5, 8, 10, 16, len(data) - 1} {
		if _, err := readWideBitmap(data[:size], nil); err == nil {
			t.Fatalf("accepted %d bytes", size)
		}
	}
}

func TestWidePackedHandsetPalette(t *testing.T) {
	img, err := readWideBitmap([]byte{2, 2, 1, 0, 0, 0x43, 0x40, 0}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := img.pixel(0); ok {
		t.Fatal("first pixel should be transparent")
	}
	if c, ok := img.pixel(1); !ok || c != 0 {
		t.Fatalf("black pixel = %#x, %v", c, ok)
	}
}

func TestWidePaletteOverrideReservedSelectors(t *testing.T) {
	screen := new(wideScreen)
	screen.palette[181] = 0x123456
	vm := sgsvm.NewWide(&sgsvm.Program{
		Wide: &sgsvm.WideProgram{Variables: [][]int32{{0x04f8b6b5}}},
	}, nil)
	img := wideBitmap{bits: 2, pixels: []byte{0x1b}}
	if err := screen.override(&img, 6, vm, 0); err != nil {
		t.Fatal(err)
	}
	if c, ok := img.pixel(0); !ok || c != 0x123456 {
		t.Fatalf("last valid selector: %#x, %v", c, ok)
	}
	for i := 1; i <= 3; i++ {
		if _, ok := img.pixel(i); ok {
			t.Fatalf("pixel %d should be transparent", i)
		}
	}
	if err := screen.override(&img, 6, vm, 1); err == nil {
		t.Fatal("accepted an override outside the word bank")
	}
}

func TestWideAbsentPalette(t *testing.T) {
	vm := sgsvm.NewWide(&sgsvm.Program{
		Wide: &sgsvm.WideProgram{Variables: [][]int32{{0, 0x1234, 0, 7}}},
	}, nil)
	screen := new(wideScreen)
	if err := screen.draw(0x2d, []int32{1, 0}, vm); err != nil || vm.Variables[0][1] != 0x1234 {
		t.Fatalf("absent palette changed the packed colors: %v, %v", vm.Variables, err)
	}
	for _, addr := range []int32{-1, 2, 3, 4} {
		if err := screen.draw(0x2d, []int32{1, addr}, vm); err == nil {
			t.Fatalf("accepted malformed palette at %d", addr)
		}
	}
}

func TestWideScroll(t *testing.T) {
	fb, _ := backend.NewMemoryFramebuffer(3, 2)
	screen, err := newWideScreen(fb)
	if err != nil {
		t.Fatal(err)
	}
	// Use distinct channels to catch a byte shift in place of a pixel shift.
	rgba := func(values ...byte) []byte {
		var pixels []byte
		for _, v := range values {
			pixels = append(pixels, v, v|0x10, v|0x20, 255)
		}
		return pixels
	}
	original := rgba(1, 2, 3, 4, 5, 6)
	copy(screen.back, original)
	copy(screen.g.pixels, original)
	screen.g.clip = paintRect{0, 0, 1, 1}
	visible := bytes.Clone(screen.visible)
	scroll := func(args ...int32) {
		t.Helper()
		vm := new(sgsvm.WideVM)
		for _, v := range args {
			vm.Push(v)
		}
		if ok, err := screen.call(0x54, vm); !ok || err != nil {
			t.Fatalf("scroll handled %v: %v", ok, err)
		}
		if _, err := vm.Args(1); err == nil {
			t.Fatal("scroll left an operand")
		}
	}
	scroll(1, -1, 1, 0)
	shifted := rgba(255, 255, 255, 2, 3, 255)
	if !bytes.Equal(screen.back, shifted) || !bytes.Equal(screen.g.pixels, original) {
		t.Fatalf("backup scroll: %x, drawing: %x", screen.back, screen.g.pixels)
	}
	scroll(0, 4, -1, 1)
	scroll(1, 2, 0, -1)
	scroll(2, 1, 0, 0)
	if !bytes.Equal(screen.g.pixels, rgba(6, 4, 5, 3, 1, 2)) || !bytes.Equal(screen.back, shifted) {
		t.Fatalf("drawing scroll: %x, backup: %x", screen.g.pixels, screen.back)
	}
	scroll(1, -1<<31, 0, 0)
	if !bytes.Equal(screen.back, rgba(255, 255, 255, 255, 255, 255)) || !bytes.Equal(screen.visible, visible) || screen.presents != 0 {
		t.Fatal("oversized scroll did not blank only the selected buffer")
	}
}

func TestWideMirroredEdge(t *testing.T) {
	registered := compatibility.DigestsForFix(compatibility.SKTScriptMirrorEdge)
	if len(registered) == 0 {
		t.Fatal("missing mirror convention")
	}
	banks := make([][]int32, 10)
	for i := range banks {
		banks[i] = []int32{0}
	}
	p := &sgsvm.Program{Data: []byte{0xff, 0}, CodeEnd: 2, Wide: &sgsvm.WideProgram{Variables: banks},
		Resources: []sgsvm.Resource{{Kind: 1, Data: []byte{9, 2, 1, 0, 0, 0, 2, 255, 0, 0, 0, 255, 0, 0x40}}}}
	for _, digest := range append(registered, "") {
		fb, _ := backend.NewMemoryFramebuffer(4, 1)
		s, err := StartScript(t.Context(), &Archive{Script: p, scriptDigest: digest}, ScriptOptions{Framebuffer: fb})
		if err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]int32{{0, 0, 0, 0}, {4, 0, 0, 1}} {
			if err := s.screen.draw(0xf095, args, s.wide); err != nil {
				t.Fatal(err)
			}
		}
		// The two mirrored tiles meet between columns one and two. The
		// ordinary hotspot convention leaves the third column untouched.
		pixels := s.screen.g.pixels
		want := []byte{255, 0, 0, 255, 0, 255, 0, 255, 0, 255, 0, 255, 255, 0, 0, 255}
		if digest == "" {
			copy(want[8:], []byte{0, 0, 0, 255, 0, 255, 0, 255})
		}
		if !bytes.Equal(pixels, want) {
			t.Fatalf("mirror placement for %q: %v", digest, pixels)
		}
		s.Close()
	}
}

func TestWideScreenPresentation(t *testing.T) {
	fb, _ := backend.NewMemoryFramebuffer(4, 3)
	screen, err := newWideScreen(fb)
	if err != nil {
		t.Fatal(err)
	}
	img, err := readWideBitmap([]byte{9, 2, 1, 1, 0, 0, 2, 255, 0, 0, 0, 255, 0, 0x40}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := screen.blit(new(sgsvm.WideVM), img, 1, 1, 2, 1, 0, 1, 0); err != nil {
		t.Fatal(err)
	}
	if _, n := fb.Snapshot(); n != 0 {
		t.Fatal("early presentation")
	}
	if err := screen.present(screen.full()); err != nil {
		t.Fatal(err)
	}
	f, _ := fb.Snapshot()
	if f.RGBA[(1*4+1)*4+1] != 255 || f.RGBA[(1*4+2)*4] != 255 {
		t.Fatalf("mirrored pixels = %v", f.RGBA[20:28])
	}
}

func TestWideScreenBoundsNativeWork(t *testing.T) {
	fb, _ := backend.NewMemoryFramebuffer(64, 64)
	s, err := newWideScreen(fb)
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range []struct {
		id   uint16
		args []int32
	}{
		{0x3a, nil}, {0x46, []int32{-1 << 30, -1 << 30, 1 << 30, 1 << 30}},
		{0x47, []int32{0, 0, 63, 63, 2}}, {0x51, nil}, {0x52, nil}, {0x5f, nil},
		{0x60, []int32{0, 0, 0, 0}}, {0x42, []int32{-1 << 30, -1 << 30, 1 << 30, 1 << 30}},
		{0x4c, []int32{-5000, -5000, 5000, 5000}},
	} {
		vm := new(sgsvm.WideVM)
		if err := vm.Charge(sgsvm.MaxSteps); err != nil {
			t.Fatal(err)
		}
		if err := s.draw(op.id, op.args, vm); err == nil {
			t.Errorf("operation %#x escaped budget", op.id)
		}
	}
	if _, n := fb.Snapshot(); n != 0 {
		t.Fatal("failed flush reached host")
	}
}

func TestWideClippedBitmapWork(t *testing.T) {
	fb, _ := backend.NewMemoryFramebuffer(64, 64)
	s, err := newWideScreen(fb)
	if err != nil {
		t.Fatal(err)
	}
	// A tile sheet is redrawn with a one-pixel clip over its bottom corner.
	bitmap := append([]byte{5, 64, 64, 0, 0, 0, 3}, make([]byte, 64*64/8)...)
	vm := &sgsvm.WideVM{Resources: []sgsvm.Resource{{Data: bitmap}}}
	if err := vm.Charge(sgsvm.MaxSteps - 17); err != nil {
		t.Fatal(err)
	}
	s.g.clip = paintRect{63, 63, 64, 64}
	if err := s.draw(0xf094, []int32{0, 0, 0}, vm); err != nil {
		t.Fatal(err)
	}
	if err := vm.Charge(1); err == nil {
		t.Fatal("clipped draw did not charge its bitmap header and visible pixel")
	}
}

func TestWideScreenHandsetPaletteAndBlend(t *testing.T) {
	fb, _ := backend.NewMemoryFramebuffer(3, 1)
	s, err := newWideScreen(fb)
	if err != nil {
		t.Fatal(err)
	}
	vm := new(sgsvm.WideVM)
	if err := s.draw(0x3a, nil, vm); err != nil {
		t.Fatal(err)
	}
	if err := s.draw(0x3c, []int32{0, 0, 1}, vm); err != nil {
		t.Fatal(err)
	}
	if err := s.draw(0x3c, []int32{1, 0, 2}, vm); err != nil {
		t.Fatal(err)
	}
	if err := s.draw(0x47, []int32{2, 0, 2, 0, 3}, vm); err != nil {
		t.Fatal(err)
	}
	if err := s.present(s.full()); err != nil {
		t.Fatal(err)
	}
	f, _ := fb.Snapshot()
	want := []byte{197, 194, 197, 255, 131, 129, 131, 255, 180, 186, 180, 255}
	if !bytes.Equal(f.RGBA, want) {
		t.Fatalf("palette and RGB565 blend: %v", f.RGBA)
	}
}

func TestWideDrawTextRetainsAlignment(t *testing.T) {
	fb, _ := backend.NewMemoryFramebuffer(64, 24)
	s, err := newWideScreen(fb)
	if err != nil {
		t.Fatal(err)
	}
	vm := &sgsvm.WideVM{Resources: []sgsvm.Resource{{Data: []byte("ABCD\x00")}}}
	for _, op := range []struct {
		id uint16
		a  []int32
	}{{0x3a, nil}, {0x28, []int32{0, 3, 0, 1}}, {0x57, []int32{32, 4, 0}}, {0x5f, nil}} {
		if err := s.draw(op.id, op.a, vm); err != nil {
			t.Fatal(err)
		}
	}
	f, _ := fb.Snapshot()
	left, right := 64, -1
	for y := 0; y < 24; y++ {
		for x := 0; x < 64; x++ {
			if f.RGBA[4*(64*y+x)] == 0 {
				left = min(left, x)
				right = max(right, x)
			}
		}
	}
	if left < 20 || left >= 26 || right < 38 || right >= 44 {
		t.Fatalf("centered large text occupies x=%d..%d", left, right)
	}
}

func TestWideGammaAppliesToImagesAndPalette(t *testing.T) {
	fb, _ := backend.NewMemoryFramebuffer(3, 1)
	s, err := newWideScreen(fb)
	if err != nil {
		t.Fatal(err)
	}
	vm := &sgsvm.WideVM{Resources: []sgsvm.Resource{{Data: []byte{9, 1, 1, 0, 0, 0, 1, 193, 61, 95, 0, 0}}}}
	for _, entry := range []struct {
		id   uint16
		args []int32
	}{
		{0x25, []int32{2}}, {0xf094, []int32{0, 0, 0}}, {0x3c, []int32{1, 0, 1}}, {0x3e, []int32{2, 0, 193, 61, 95}}, {0x5f, nil},
	} {
		if err := s.draw(entry.id, entry.args, vm); err != nil {
			t.Fatal(err)
		}
	}
	f, _ := fb.Snapshot()
	if want := []byte{230, 157, 172, 255, 230, 226, 230, 255, 197, 60, 90, 255}; !bytes.Equal(f.RGBA, want) {
		t.Fatalf("gamma frame %v", f.RGBA)
	}
}
