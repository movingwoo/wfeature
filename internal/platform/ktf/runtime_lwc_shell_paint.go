package ktf

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/jvm"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
)

const maxShellTextBytesPerFrame = 4 << 10

// lwcTextFrame keeps the current paint's unpublished reads and the fields
// already on the LCD. A paint that returns without flushing preserves the LCD.
type lwcTextFrame struct {
	painter *jvm.Object
	reads   []*jvm.Object
	card    *jvm.Object
	fields  map[*jvm.Object]image.Rectangle
}

func (rt *initializationRuntime) publishLWCTextFrame(update wipicrt.LCDUpdate) {
	frame := &rt.lwcLCD
	card := rt.topCard()
	full := update.Region.Empty()
	if frame.card != card || full {
		clear(frame.fields)
	} else if !update.Unchanged {
		for field, area := range frame.fields {
			if area.Overlaps(update.Region) {
				delete(frame.fields, field)
			}
		}
	}
	frame.card = card
	if card == nil || !rt.RepaintServicing || frame.painter != card {
		frame.reads = nil
		return
	}
	// Card.paint receives screen graphics. A flush from another framebuffer
	// can replace those pixels before this paint publishes its screen.
	if update.SourcePixels != 0 {
		return
	}
	// A partial flush can publish one field before the paint flushes another.
	remaining := frame.reads[:0]
	for _, field := range frame.reads {
		area := rt.lwcFieldArea(field)
		if area.Empty() {
			continue
		}
		if !full && !area.Overlaps(update.Region) {
			remaining = append(remaining, field)
			continue
		}
		if frame.fields == nil {
			frame.fields = make(map[*jvm.Object]image.Rectangle)
		}
		if _, held := frame.fields[field]; held || len(frame.fields) < maxPaintTextReads {
			frame.fields[field] = area
		}
	}
	clear(frame.reads[len(remaining):])
	frame.reads = remaining
}

func (rt *initializationRuntime) guestPaintedText(field *jvm.Object) bool {
	area, ok := rt.lwcLCD.fields[field]
	return ok && rt.lwcLCD.card == rt.topCard() && area == rt.lwcFieldArea(field)
}

func (rt *initializationRuntime) lwcFieldArea(field *jvm.Object) image.Rectangle {
	shell, _ := field.Fields[componentHostParentField].Reference()
	if shell == nil {
		return image.Rectangle{}
	}
	if _, independent := shell.Fields[componentShellVisibilityRevisionField]; !independent && shell.ClassName == runtimeGFormComponentClass {
		if outer, _ := shell.Fields[componentHostParentField].Reference(); outer != nil {
			shell = outer
		}
	}
	if !componentShown(shell) {
		return image.Rectangle{}
	}
	w, h := rt.client.ScreenSize()
	area, _, _ := shellTextArea(shell, field, w, h)
	return area
}

// displayShellText paints a platform text box or a non-modal vendor form's
// sole field in the rectangle the title supplied. The card owns the rest.
// Keep the LCD image intact so replacing, clearing or hiding a field reveals
// the original pixels, including after a partial flush.
func (runtime *initializationRuntime) displayShellText(rgba []byte, width, height int) []byte {
	if m := runtime.modalPaint; m != nil && m.dialog != nil {
		return runtime.displayModalDialog(rgba, width, height)
	}
	if form, ok := runtime.textButtonForm(); ok {
		return runtime.displayTextForm(form, rgba, width, height)
	}
	shell, field, multiline := runtime.shellDisplayField()
	if field == nil || runtime.guestPaintedText(field) {
		return rgba
	}
	size, err := backend.RGBAByteLength(width, height)
	if err != nil || size != len(rgba) {
		return rgba
	}
	area, origin, lineWidth := shellTextArea(shell, field, width, height)
	if area.Empty() {
		return rgba
	}
	background, hasBackground := componentColour(field, "bg:I")
	text := runtimeComponentText(field)
	if text == "" && !hasBackground {
		return rgba
	}
	frame := &image.RGBA{Pix: bytes.Clone(rgba), Stride: width * 4, Rect: image.Rect(0, 0, width, height)}
	if hasBackground {
		draw.Draw(frame, area, image.NewUniform(background), image.Point{}, draw.Src)
	}
	ink := shellTextInk(frame, field, area.Min)
	password := componentNumber(field, componentConstraintField, 0) == textConstraintPassword
	runtime.drawShellText(frame, area, origin, lineWidth, ink, text, multiline, password)
	return frame.Pix
}

// The specification leaves default ink to the component. Match it to the
// field's backing pixels when the guest supplies no colour.
func shellTextInk(frame *image.RGBA, field *jvm.Object, at image.Point) color.RGBA {
	if ink, ok := componentColour(field, "fg:I"); ok {
		return ink
	}
	if color.GrayModel.Convert(frame.RGBAAt(at.X, at.Y)).(color.Gray).Y < 128 {
		return color.RGBA{255, 255, 255, 255}
	}
	return color.RGBA{A: 255}
}

func (runtime *initializationRuntime) drawShellText(frame *image.RGBA, area image.Rectangle, origin image.Point, lineWidth int32, ink color.RGBA, text string, multiline, password bool) int {
	face := runtime.FontFace()
	column, y := int64(0), origin.Y
	for offset, ch := range text {
		// A large off-screen box or a string of zero-width controls still
		// has a bounded rendering cost.
		if offset >= maxShellTextBytesPerFrame || y >= area.Max.Y {
			break
		}
		if password {
			ch = '*'
		}
		if ch == '\r' || ch == 0 {
			continue
		}
		advance := int64(runtime.GraphicsCharAdvance(ch))
		if ch == '\n' || column > 0 && column+advance > int64(lineWidth) {
			if !multiline {
				break
			}
			column = 0
			y += face.Height()
			if ch == '\n' || y >= area.Max.Y {
				continue
			}
		}
		if ch != ' ' && ch != '\t' {
			drawFrameGlyph(frame, area, origin.X+int(column), y+face.Ascent, face.Render(ch), ink)
		}
		column += advance
	}
	return y + face.Height()
}

func (runtime *initializationRuntime) shellDisplayField() (*jvm.Object, *jvm.Object, bool) {
	if form := runtime.runtimeObjects[runtimeKFCShownFormObject]; form != nil {
		vendor, ok := runtime.activeVendorTextInput()
		if ok && len(runtimeComponentChildren(form)) == 1 && vendor.field.ClassName == runtimeGTextFieldClass {
			return form, vendor.field, false
		}
		if field, _ := runtime.nestedVendorTextField(form); field != nil {
			return form, field, false
		}
		return nil, nil, false
	}
	shell := runtime.shownShell()
	if shell != nil {
		field := runtime.client.directShellTextComponent(shell)
		if field != nil && runtime.platformPaintsTextBox(field) {
			return shell, field, true
		}
	}
	return nil, nil, false
}

// TextBoxComponent supplies paintContent. A subclass implementing a paint
// method owns its pixels. Single-line fields and vendor forms have separate
// painting contracts.
func (runtime *initializationRuntime) platformPaintsTextBox(field *jvm.Object) bool {
	name := field.ClassName
	for depth := 0; depth < maxShellWalkDepth; depth++ {
		if name == runtimeTextBoxComponentClass {
			return true
		}
		if name == runtimeTextFieldComponentClass || name == runtimeTextComponentClass {
			return false
		}
		class, ok := runtime.client.vm.AOTClass(name)
		if !ok {
			return false
		}
		for _, m := range class.Methods {
			if (m.Name == "paintContent" || m.Name == "paint") && m.Descriptor == "(Lorg/kwis/msp/lcdui/Graphics;)V" {
				return false
			}
		}
		name = class.SuperName
	}
	return false
}

func componentNumber(component *jvm.Object, key string, fallback int32) int32 {
	if n, err := component.Fields[key].Int32(); err == nil {
		return n
	}
	return fallback
}

func componentColour(component *jvm.Object, key string) (color.RGBA, bool) {
	n, err := component.Fields[key].Int32()
	return color.RGBA{uint8(n >> 16), uint8(n >> 8), uint8(n), 255}, err == nil
}

// TextBoxComponent takes the container width when it has no configured bounds.
// Intersect in 64 bits before narrowing coordinates supplied by the guest.
func shellTextArea(shell, field *jvm.Object, width, height int) (image.Rectangle, image.Point, int32) {
	sx, sy := int(componentNumber(shell, "x:I", 0)), int(componentNumber(shell, "y:I", 0))
	sw, sh := componentNumber(shell, "width:I", 0), componentNumber(shell, "height:I", 0)
	x0, y0 := max(sx, 0), max(sy, 0)
	x1, y1 := min(int64(sx)+int64(sw), int64(width)), min(int64(sy)+int64(sh), int64(height))
	if int64(x0) >= x1 || int64(y0) >= y1 {
		return image.Rectangle{}, image.Point{}, 0
	}
	clip, origin := image.Rect(x0, y0, int(x1), int(y1)), image.Pt(sx, sy)
	if group, _ := field.Fields[componentHostParentField].Reference(); group != nil && group != shell && group.ClassName == runtimeGFormComponentClass {
		if outer, _ := group.Fields[componentHostParentField].Reference(); outer == shell {
			// An embedded group without explicit bounds fills its parent's work area.
			clip, origin, sw = childTextArea(clip, origin, sw, sh, group)
			sh = componentNumber(group, "height:I", sh)
		}
	}
	return childTextArea(clip, origin, sw, sh, field)
}

func childTextArea(clip image.Rectangle, parent image.Point, parentWidth, parentHeight int32, field *jvm.Object) (image.Rectangle, image.Point, int32) {
	x, y := int64(parent.X)+int64(componentNumber(field, "x:I", 0)), int64(parent.Y)+int64(componentNumber(field, "y:I", 0))
	w, h := componentNumber(field, "width:I", parentWidth), componentNumber(field, "height:I", parentHeight)
	x0, y0 := max(x, int64(clip.Min.X)), max(y, int64(clip.Min.Y))
	x1, y1 := min(x+int64(w), int64(clip.Max.X)), min(y+int64(h), int64(clip.Max.Y))
	if x0 >= x1 || y0 >= y1 {
		return image.Rectangle{}, image.Point{}, 0
	}
	return image.Rect(int(x0), int(y0), int(x1), int(y1)), image.Pt(int(x), int(y)), w
}
