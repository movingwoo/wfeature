package ktf

import (
	"bytes"
	"image"
	"testing"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/jvm"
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
	rt.paintTextReads = []*jvm.Object{field}
	if !bytes.Equal(raw, rt.displayShellText(raw, 20, 20)) {
		t.Fatal("already painted guest text drawn twice")
	}
	rt.paintTextReads = nil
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
