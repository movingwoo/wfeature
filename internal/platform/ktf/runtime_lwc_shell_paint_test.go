package ktf

import (
	"bytes"
	"image"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/jvm"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
)

func TestShownTextBoxPaintsTheCommittedNameInsideItsShell(t *testing.T) {
	session, shell, field := shellTextBox(t)
	rt := session.Client.runtime
	ctor := findRuntimeMethod(t, runtimeShellComponentClass, "<init>", "(IIII)V").implementation
	callShellInput(t, session, ctor, shell, jvm.IntValue(7), jvm.IntValue(4), jvm.IntValue(30), jvm.IntValue(15))
	callShellInput(t, session, runtimeComponentShown(true), shell)
	if _, err := rt.newScreenGraphics(); err != nil {
		t.Fatal(err)
	}
	if err := rt.PresentScreen(); err != nil {
		t.Fatal(err)
	}
	edit, err := session.TextInput(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := edit.Commit(t.Context(), "\ud55c\uae00"); err != nil {
		t.Fatal(err)
	}
	updates := make(chan backend.FrameUpdate, 1)
	session.Client.SetFrameSink(backend.FrameSink{Output: updates, Scale: 1})
	if err := rt.PresentScreen(); err != nil {
		t.Fatal(err)
	}
	pixels, w, h, _ := session.Frame()
	raw := session.Client.FrameRGBA
	if bytes.Equal(pixels, raw) {
		t.Fatal("committed name did not draw on the main frame")
	}
	select {
	case update := <-updates:
		if !bytes.Equal(update.RGBA, pixels) {
			t.Fatal("intermediate frame and main frame show different text")
		}
	default:
		t.Fatal("missing intermediate frame")
	}
	for y := range h {
		for x := range w {
			i := 4 * (y*w + x)
			if !image.Pt(x, y).In(image.Rect(7, 4, 37, 19)) && !bytes.Equal(pixels[i:i+4], raw[i:i+4]) {
				t.Fatalf("text escaped shell bounds at %d,%d", x, y)
			}
		}
	}

	digest := session.FrameDigest()
	edit, err = session.TextInput(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := edit.Commit(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	cleared, _, _, _ := session.Frame()
	if !bytes.Equal(cleared, raw) || session.FrameDigest() == digest {
		t.Fatal("clearing kept previous text")
	}

	callShellInput(t, session, runtimeTextComponentSetString, field, jvm.ReferenceValue(session.Client.JVM().NewString("A")))
	callShellInput(t, session, runtimeComponentShown(false), shell)
	hidden, _, _, _ := session.Frame()
	if !bytes.Equal(hidden, raw) {
		t.Fatal("hidden shell still draws")
	}
}

func TestShellTextUsesTheFieldColoursAndMasksPasswords(t *testing.T) {
	session, shell, field := shellTextBox(t)
	callShellInput(t, session, runtimeComponentConfigure, shell, jvm.IntValue(-5), jvm.IntValue(2), jvm.IntValue(44), jvm.IntValue(23), jvm.IntValue(3))
	callShellInput(t, session, runtimeComponentConfigure, field, jvm.IntValue(3), jvm.IntValue(4), jvm.IntValue(15), jvm.IntValue(11), jvm.IntValue(3))
	callShellInput(t, session, runtimeComponentShown(true), shell)
	field.Fields["bg:I"] = jvm.IntValue(0x001020)
	field.Fields["fg:I"] = jvm.IntValue(0xff0000)
	field.Fields[componentConstraintField] = jvm.IntValue(textConstraintPassword)
	rt := session.Client.runtime
	pixels := bytes.Repeat([]byte{10, 20, 30, 255}, 40*30)
	render := func(value string) []byte {
		field.Fields[componentTextField] = jvm.ReferenceValue(session.Client.JVM().NewString(value))
		return rt.displayShellText(pixels, 40, 30)
	}
	got := render("\ud55c\uae00")
	if !bytes.Equal(render("AZ"), got) {
		t.Fatal("password glyphs disclose the contents")
	}
	field.Fields[componentConstraintField] = jvm.IntValue(textConstraintAny)
	if !bytes.Equal(render("**"), got) || bytes.Equal(render("AZ"), got) {
		t.Fatal("password mask does not match the platform font")
	}
	ink := 0
	for y := range 30 {
		for x := range 40 {
			i := 4 * (y*40 + x)
			if !image.Pt(x, y).In(image.Rect(0, 6, 13, 17)) {
				if !bytes.Equal(got[i:i+4], pixels[i:i+4]) {
					t.Fatalf("off-field pixel changed at %d,%d", x, y)
				}
			} else if got[i] > 0 {
				ink++
			} else if !bytes.Equal(got[i:i+4], []byte{0, 16, 32, 255}) {
				t.Fatalf("background at %d,%d = %v", x, y, got[i:i+4])
			}
		}
	}
	if ink == 0 {
		t.Fatal("missing requested red ink")
	}
}

func TestShellTextLeavesGuestPaintAndAmbiguousFieldsAlone(t *testing.T) {
	session, shell, field := shellTextBox(t)
	callShellInput(t, session, runtimeComponentConfigure, shell, jvm.IntValue(2), jvm.IntValue(1), jvm.IntValue(14), jvm.IntValue(15), jvm.IntValue(3))
	callShellInput(t, session, runtimeComponentShown(true), shell)
	rt := session.Client.runtime
	raw := bytes.Repeat([]byte{0, 0, 0, 255}, 20*20)
	if bytes.Equal(raw, rt.displayShellText(raw, 20, 20)) {
		t.Fatal("bounded box did not draw")
	}
	drawnFieldCard(t, session, "test/ShellPainter", nil, field)()
	if !bytes.Equal(raw, rt.displayShellText(raw, 20, 20)) {
		t.Fatal("already painted guest text drawn twice")
	}
	if err := rt.PresentScreen(); err != nil {
		t.Fatal(err)
	}
	callShellInput(t, session, runtimeComponentAddComponent, shell, jvm.ReferenceValue(newWidget(runtimeTextBoxComponentClass)))
	if !bytes.Equal(raw, rt.displayShellText(raw, 20, 20)) {
		t.Fatal("guessed a layout for multiple children")
	}
}

func TestNonModalVendorFieldDisplaysItsTextInTheFormsRectangle(t *testing.T) {
	session, form, _, _ := shownVendorTextField(t, "")
	callShellInput(t, session, runtimeGFormConstructor, form, jvm.IntValue(3), jvm.IntValue(4), jvm.IntValue(38), jvm.IntValue(14))
	callShellInput(t, session, runtimeGFormShow, form)
	edit, err := session.TextInput(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := edit.Commit(t.Context(), "\ud55c\uae00"); err != nil {
		t.Fatal(err)
	}
	rt := session.Client.runtime
	raw := bytes.Repeat([]byte{240, 240, 240, 255}, 48*24)
	got := rt.displayShellText(raw, 48, 24)
	if bytes.Equal(got, raw) {
		t.Fatal("shown vendor field kept a blank frame")
	}
	for y := range 24 {
		for x := range 48 {
			i := 4 * (y*48 + x)
			if !image.Pt(x, y).In(image.Rect(3, 4, 41, 18)) && !bytes.Equal(got[i:i+4], raw[i:i+4]) {
				t.Fatalf("vendor field escaped at %d,%d", x, y)
			}
		}
	}
	callShellInput(t, session, runtimeGFormHide, form)
	if !bytes.Equal(raw, rt.displayShellText(raw, 48, 24)) {
		t.Fatal("hidden form still paints")
	}
}

func TestNestedVendorFieldPaintUsesGroupBounds(t *testing.T) {
	for _, tc := range []struct {
		name           string
		configureGroup bool
		group          image.Rectangle
		want           image.Rectangle
	}{
		{"unspecified", false, image.Rectangle{}, image.Rect(6, 5, 49, 21)},
		{"translated and clipped", true, image.Rect(30, 10, 52, 19), image.Rect(36, 15, 54, 22)},
		{"clipped by outer form", true, image.Rect(-8, 2, 14, 11), image.Rect(2, 7, 16, 14)},
		{"zero width", true, image.Rect(30, 10, 30, 19), image.Rectangle{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, rt := newTestRuntime(t)
			s := &Session{Client: client}
			form, group, field := newWidget(runtimeGMenubarFormClass), newWidget(runtimeGFormComponentClass), newWidget(runtimeGTextFieldClass)
			callShellInput(t, s, runtimeGFormConstructor, form, jvm.IntValue(2), jvm.IntValue(3), jvm.IntValue(64), jvm.IntValue(35))
			if tc.configureGroup {
				r := tc.group
				callShellInput(t, s, runtimeGFormConstructor, group, jvm.IntValue(int32(r.Min.X)), jvm.IntValue(int32(r.Min.Y)), jvm.IntValue(int32(r.Dx())), jvm.IntValue(int32(r.Dy())))
			}
			callShellInput(t, s, runtimeGFormAddComponent, group, jvm.ReferenceValue(field), jvm.IntValue(4), jvm.IntValue(2), jvm.IntValue(43), jvm.IntValue(16))
			addVendorFormChild(t, s, form, group)
			callShellInput(t, s, runtimeGFormShow, form)
			field.Fields["bg:I"] = jvm.IntValue(0xff0000)
			if _, err := rt.newScreenGraphics(); err != nil {
				t.Fatal(err)
			}
			if err := rt.PresentScreen(); err != nil {
				t.Fatal(err)
			}
			pixels, w, h, _ := s.Frame()
			for y := range h {
				for x := range w {
					i := 4 * (y*w + x)
					if changed := !bytes.Equal(pixels[i:i+4], client.FrameRGBA[i:i+4]); changed != image.Pt(x, y).In(tc.want) {
						t.Fatalf("pixel (%d,%d) changed=%t, wanted %v", x, y, changed, tc.want)
					}
				}
			}
		})
	}
}

func TestVendorFieldPaintFollowsThePublishedLCD(t *testing.T) {
	s, form, field, _ := shownVendorTextField(t, "old")
	rt := s.Client.runtime
	callShellInput(t, s, runtimeGFormConstructor, form, jvm.IntValue(10), jvm.IntValue(12), jvm.IntValue(40), jvm.IntValue(18))
	callShellInput(t, s, runtimeGFormShow, form)
	graphics, err := rt.newScreenGraphics()
	if err != nil {
		t.Fatal(err)
	}
	screen := graphics.Native.(*runtimeGraphicsState).target
	source := screen
	card := newWidget("test/NamePreview")
	rt.displayCards = append(rt.displayCards, card)
	const paper = 0x001f
	read, erase, flush := true, true, true
	var afterFlush func() error
	if err := s.Client.vm.RegisterNative(card.ClassName, "paint", "(Lorg/kwis/msp/lcdui/Graphics;)V", func(vm *jvm.VM, args []jvm.Value) (jvm.Value, error) {
		if erase {
			if err := rt.FillFramebufferRect(screen, wipicrt.WIPICClip{}, wipicrt.WIPICPixelOp{}, paper, 0, 0, int32(screen.Width), int32(screen.Height)); err != nil {
				return jvm.VoidValue(), err
			}
		}
		if read {
			value, err := vm.InvokeVirtual(field, "getString", "()Ljava/lang/String;")
			if err != nil {
				return jvm.VoidValue(), err
			}
			g, _ := args[1].Reference()
			if _, err := vm.InvokeVirtual(g, "drawString", "(Ljava/lang/String;III)V", value, jvm.IntValue(14), jvm.IntValue(14), jvm.IntValue(0)); err != nil {
				return jvm.VoidValue(), err
			}
		}
		if flush {
			if err := rt.FlushLCDRegion(source, 10, 12, 40, 18); err != nil {
				return jvm.VoidValue(), err
			}
			if afterFlush != nil {
				return jvm.VoidValue(), afterFlush()
			}
		}
		return jvm.VoidValue(), nil
	}); err != nil {
		t.Fatal(err)
	}
	updates := make(chan backend.FrameUpdate, 8)
	s.Client.SetFrameSink(backend.FrameSink{Output: updates, Scale: 1})
	clock := time.Now()
	s.Client.FrameSampleClock = func() time.Time {
		clock = clock.Add(time.Second)
		return clock
	}
	paint := func() {
		t.Helper()
		rt.RepaintPending = true
		if _, err := rt.paintTopCard(); err != nil {
			t.Fatal(err)
		}
	}
	check := func(stage string, overlay, published bool) {
		t.Helper()
		frame, _, _, _ := s.Frame()
		if changed := !bytes.Equal(frame, s.Client.FrameRGBA); changed != overlay {
			t.Errorf("%s: platform overlay=%t, want %t", stage, changed, overlay)
		}
		if got := len(updates) != 0; got != published {
			t.Errorf("%s: intermediate frame present=%t, want %t", stage, got, published)
		}
		for len(updates) > 0 {
			if update := <-updates; !bytes.Equal(update.RGBA, frame) {
				t.Errorf("%s: intermediate frame differs from main LCD", stage)
			}
		}
	}
	paint()
	check("guest field", false, true)
	read, erase, flush = false, false, false
	count := s.Flushes()
	paint()
	if s.Flushes() != count {
		t.Fatal("a no-op paint replaced the LCD")
	}
	check("retained LCD", false, false)
	if err := rt.FlushLCDRegion(screen, 0, 0, 2, 2); err != nil {
		t.Fatal(err)
	}
	check("disjoint partial flush", false, true)
	if err := rt.FlushLCDRegion(screen, 10, 12, 40, 18); err != nil {
		t.Fatal(err)
	}
	check("identical partial flush", false, false)
	erase, flush = true, true
	paint()
	check("overlapping partial erase", true, true)
	read = true
	paint()
	check("guest field repainted", false, true)
	callShellInput(t, s, runtimeGFormHide, form)
	read, flush = false, false
	paint()
	check("hidden full erase", false, true)
	callShellInput(t, s, runtimeGFormShow, form)
	edit, err := s.TextInput(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := edit.Commit(t.Context(), "new"); err != nil {
		t.Fatal(err)
	}
	paint()
	check("full erase and reopen", true, true)
	read = true
	paint()
	check("guest paint published on return", false, true)
	if err := rt.PresentScreen(); err != nil {
		t.Fatal(err)
	}
	check("external full publication", true, true)

	handle, err := rt.NewWIPICFramebufferRecord(screen.Width, screen.Height)
	if err != nil {
		t.Fatal(err)
	}
	source, err = rt.ReadWIPICFramebuffer(handle)
	if err != nil {
		t.Fatal(err)
	}
	flush = true
	paint()
	check("field drawn to screen while a different buffer is published", true, true)

	source = screen
	var firstLCD []byte
	afterFlush = func() error {
		firstLCD = bytes.Clone(s.Client.FrameRGBA)
		if err := rt.FillFramebufferRect(screen, wipicrt.WIPICClip{}, wipicrt.WIPICPixelOp{}, paper, 10, 12, 40, 18); err != nil {
			return err
		}
		return rt.FlushLCDRegion(screen, 10, 12, 40, 18)
	}
	paint()
	if len(updates) != 2 {
		t.Fatalf("one paint published %d intermediate frames, want 2", len(updates))
	}
	if first := <-updates; !bytes.Equal(first.RGBA, firstLCD) {
		t.Fatal("the first publication duplicated the guest-drawn field")
	}
	check("erase after the same paint published its field", true, true)
}
