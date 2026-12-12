package skt

import (
	"math"
	"testing"

	"github.com/movingwoo/wfeature/internal/jvm"
)

func newMMPPRuntime(t *testing.T) *Runtime {
	t.Helper()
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
	return guest
}

func TestMMPPFixedPointAndPhone(t *testing.T) {
	guest := newMMPPRuntime(t)
	vm := guest.VM
	const fixed = "mmpp/lang/MathFP"
	const textResult = "(Ljava/lang/String;)Ljava/lang/String;"
	for _, tc := range []struct {
		method, descriptor string
		args               []jvm.Value
		want               int32
	}{
		{"parseFP", "(I)I", []jvm.Value{jvm.IntValue(-1)}, -4096},
		{"parseFP", "(Ljava/lang/String;)I", []jvm.Value{jvm.ReferenceValue(vm.NewString("0.125"))}, 512},
		{"multiply", "(II)I", []jvm.Value{jvm.IntValue(-6144), jvm.IntValue(2048)}, -3072},
		{"add", "(II)I", []jvm.Value{jvm.IntValue(512), jvm.IntValue(-3072)}, -2560},
		{"toInt", "(I)I", []jvm.Value{jvm.IntValue(6144)}, 2},
		{"toInt", "(I)I", []jvm.Value{jvm.IntValue(-3072)}, -1},
		{"toInt", "(I)I", []jvm.Value{jvm.IntValue(math.MaxInt32)}, -524288},
	} {
		v, err := vm.InvokeStatic(fixed, tc.method, tc.descriptor, tc.args...)
		if n, intErr := v.Int32(); err != nil || intErr != nil || n != tc.want {
			t.Errorf("%s%s: value %v, error %v, want %d", tc.method, tc.descriptor, v, err, tc.want)
		}
	}
	for _, input := range []string{"no digits", "524287.5", "99999999999"} {
		_, err := vm.InvokeStatic(fixed, "parseFP", "(Ljava/lang/String;)I", jvm.ReferenceValue(vm.NewString(input)))
		if !vm.IsGuestException(err, "java/lang/NumberFormatException") {
			t.Errorf("parseFP(%q) error = %v", input, err)
		}
	}
	if _, err := vm.InvokeStatic(fixed, "multiply", "(II)I", jvm.IntValue(524287<<12), jvm.IntValue(4097)); !vm.IsGuestException(err, "java/lang/ArithmeticException") {
		t.Errorf("fixed-point multiplication overflow = %v", err)
	}
	v, err := vm.InvokeStatic("mmpp/phone/Phone", "getProperty", textResult, jvm.ReferenceValue(vm.NewString("MIN")))
	ref, _ := v.Reference()
	if s, ok := jvm.StringText(ref); err != nil || !ok || s != guest.subscriberNumber {
		t.Errorf("MIN = %q, err %v", s, err)
	}
}

func TestMMPPGraphicsAlpha(t *testing.T) {
	guest := newMMPPRuntime(t)
	vm := guest.VM
	const gfx = "mmpp/microedition/lcdui/GraphicsX"
	image, err := guest.newMIDPImage(2, 1, true, []byte{0, 0, 0, 255, 0, 0, 0, 255})
	if err != nil {
		t.Fatal(err)
	}
	v, err := vm.InvokeVirtual(image, "getGraphics", "()Ljavax/microedition/lcdui/Graphics;")
	g, _ := v.Reference()
	if err != nil || g == nil || g.ClassName != gfx {
		t.Fatalf("getGraphics = %v, err %v", g, err)
	}
	alpha, err := vm.StaticField(gfx, "DEFAULT_ALPHA", "I")
	if n, e := alpha.Int32(); err != nil || e != nil || n != 256 {
		t.Fatalf("DEFAULT_ALPHA = %v, err %v", alpha, err)
	}
	if _, err := vm.InvokeVirtual(g, "setAlpha", "(I)V", jvm.IntValue(257)); !vm.IsGuestException(err, "java/lang/IllegalArgumentException") {
		t.Fatalf("setAlpha(257) = %v", err)
	}
	set := func(name, d string, a ...jvm.Value) {
		t.Helper()
		if _, err := vm.InvokeVirtual(g, name, d, a...); err != nil {
			t.Fatal(err)
		}
	}
	set("setAlpha", "(I)V", jvm.IntValue(128))
	set("setColor", "(I)V", jvm.IntValue(0xff0000))
	set("fillRect", "(IIII)V", jvm.IntValue(0), jvm.IntValue(0), jvm.IntValue(1), jvm.IntValue(1))
	source, err := guest.newMIDPImage(1, 1, false, []byte{0, 255, 0, 128})
	if err != nil {
		t.Fatal(err)
	}
	set("drawImage", "(Ljavax/microedition/lcdui/Image;III)V", jvm.ReferenceValue(source), jvm.IntValue(1), jvm.IntValue(0), jvm.IntValue(0))
	pixels := image.Native.(*imageData).snapshot()
	if pixels[0] != 127 || pixels[5] != 64 {
		t.Fatalf("blended pixels = %v", pixels)
	}
	set("setAlpha", "(I)V", alpha)
	set("fillRect", "(IIII)V", jvm.IntValue(0), jvm.IntValue(0), jvm.IntValue(1), jvm.IntValue(1))
	if pixel := image.Native.(*imageData).snapshot()[0]; pixel != 255 {
		t.Fatalf("opaque red = %d", pixel)
	}
	set("setAlpha", "(I)V", jvm.IntValue(255))
	set("setColor", "(I)V", jvm.IntValue(0x0000ff))
	set("fillRect", "(IIII)V", jvm.IntValue(0), jvm.IntValue(0), jvm.IntValue(1), jvm.IntValue(1))
	if blue := image.Native.(*imageData).snapshot()[2]; blue != 255 {
		t.Fatalf("maximum 8-bit alpha blue = %d", blue)
	}
}
