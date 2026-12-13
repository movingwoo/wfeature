package ktf

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"slices"
	"strconv"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/jvm"
	"github.com/movingwoo/wfeature/internal/platform/compatibility"
)

// Stock forms and the toolkit's explicitly positioned form traverse their
// controls in declaration order and submit through the focused guest button.
type lwcTextForm struct {
	shell, form, label, button, buttonRow *jvm.Object
	controls                              []*jvm.Object
}

func (rt *initializationRuntime) textButtonForm() (lwcTextForm, bool) {
	if rt.runtimeObjects[runtimeKFCShownFormObject] != nil {
		return lwcTextForm{}, false
	}
	shell := rt.shownShell()
	if shell == nil {
		return lwcTextForm{}, false
	}
	children := runtimeComponentChildren(shell)
	if len(children) != 1 || children[0] == nil {
		return lwcTextForm{}, false
	}
	form := children[0]
	work, _ := shell.Fields[componentWorkField].Reference()
	if work != nil && work != form {
		return lwcTextForm{}, false
	}
	kids := runtimeComponentChildren(form)
	if len(kids) < 2 || len(kids) > 16 {
		return lwcTextForm{}, false
	}
	if shell.ClassName == runtimeShellComponentClass && form.ClassName == runtimeFormComponentClass && componentNumber(form, "vertical:Z", 1) != 0 &&
		len(kids) == 2 && kids[0] != nil && kids[0].ClassName == runtimeLabelComponentClass &&
		kids[1] != nil && kids[1].ClassName == runtimeFormComponentClass && componentNumber(kids[1], "vertical:Z", 1) == 0 {
		buttons := runtimeComponentChildren(kids[1])
		if len(buttons) == 0 || len(buttons) > 16 {
			return lwcTextForm{}, false
		}
		for _, button := range buttons {
			if !listenedFormButton(button) {
				return lwcTextForm{}, false
			}
		}
		return lwcTextForm{shell: shell, form: form, label: kids[0], buttonRow: kids[1], controls: buttons}, true
	}
	button := kids[len(kids)-1]
	if !listenedFormButton(button) {
		return lwcTextForm{}, false
	}
	result := lwcTextForm{shell: shell, form: form, button: button, controls: kids}
	switch form.ClassName {
	case runtimeFormComponentClass:
		if shell.ClassName != runtimeShellComponentClass || componentNumber(form, "vertical:Z", 1) == 0 ||
			len(kids) != 3 || kids[0] == nil || kids[0].ClassName != runtimeLabelComponentClass || kids[1] == nil || kids[1].ClassName != runtimeTextBoxComponentClass {
			return lwcTextForm{}, false
		}
		result.label, result.controls = kids[0], kids[1:]
	case runtimeGFormComponentClass:
		if _, independent := form.Fields[componentShellVisibilityRevisionField]; independent {
			return lwcTextForm{}, false
		}
		for i, child := range kids {
			if child == nil || componentNumber(child, "width:I", 0) <= 0 || componentNumber(child, "height:I", 0) <= 0 {
				return lwcTextForm{}, false
			}
			if child == button || i > 0 && child.ClassName == runtimeChoiceTextClass {
				continue
			}
			if !rt.platformPaintsTextBox(child) {
				return lwcTextForm{}, false
			}
		}
	default:
		return lwcTextForm{}, false
	}
	return result, true
}

func listenedFormButton(button *jvm.Object) bool {
	if button == nil || button.ClassName != runtimeButtonComponentClass {
		return false
	}
	listener, _ := button.Fields[componentActionListenerField].Reference()
	return listener != nil
}

func (form lwcTextForm) focusIndex(rt *initializationRuntime) int {
	return max(0, slices.Index(form.controls, rt.runtimeObjects["lwc:focus"]))
}

func (form lwcTextForm) textField(rt *initializationRuntime) *jvm.Object {
	focused := form.controls[form.focusIndex(rt)]
	if focused.ClassName == runtimeButtonComponentClass || focused.ClassName == runtimeChoiceTextClass {
		return nil
	}
	return focused
}

func (rt *initializationRuntime) dispatchTextFormKey(event, key int32) (bool, error) {
	if key != KeyUp && key != KeyDown && key != KeyLeft && key != KeyRight && key != KeyFire && key != KeyClear && key != KeyStar && key != KeyHash && (key < KeyNum0 || key > KeyNum9) {
		return false, nil
	}
	held := "lwc:form-key:" + strconv.Itoa(int(key))
	if event != KeyPressed {
		captured := rt.runtimeObjects[held] != nil
		if event == KeyReleased {
			delete(rt.runtimeObjects, held)
		}
		return captured, nil
	}
	delete(rt.runtimeObjects, held)
	form, ok := rt.textButtonForm()
	if !ok {
		if !rt.client.revision.Has(compatibility.KTFDrawnTextBoxKeys) {
			return false, nil
		}
		taken, err := rt.pressDrawnTextBoxKey(key)
		if taken {
			rt.runtimeObjects[held] = rt.topCard()
		}
		return taken, err
	}
	rt.runtimeObjects[held] = form.shell
	if rt.hostCarrierInFlight() {
		return true, nil
	}
	index := form.focusIndex(rt)
	focused := form.controls[index]
	if form.buttonRow != nil {
		switch key {
		case KeyLeft:
			key = KeyUp
		case KeyRight:
			key = KeyDown
		}
	}
	switch key {
	case KeyUp, KeyDown:
		next := max(0, index-1)
		if key == KeyDown {
			next = min(len(form.controls)-1, index+1)
		}
		if index != next {
			rt.client.DisplayUpdates++
		}
		_, err := runtimeComponentSetFocus(rt, rt.client.vm, []jvm.Value{jvm.ReferenceValue(form.controls[next])})
		return true, err
	case KeyFire:
		if focused.ClassName != runtimeButtonComponentClass {
			return true, nil
		}
		listener, _ := focused.Fields[componentActionListenerField].Reference()
		data, ok := focused.Fields[componentActionDataField]
		if !ok {
			data = jvm.ReferenceValue(nil)
		}
		_, err := rt.client.vm.InvokeVirtual(listener, "action", "(Lorg/kwis/msp/lwc/Component;Ljava/lang/Object;)V", jvm.ReferenceValue(focused), data)
		return true, err
	case KeyLeft, KeyRight:
		if focused.ClassName == runtimeChoiceTextClass {
			array, selection := selectedChoice(focused)
			if array != nil && array.Length() > 1 {
				delta := 1
				if key == KeyLeft {
					delta = -1
				}
				focused.Fields[choiceTextSelectedField] = jvm.IntValue(int32((selection + delta + array.Length()) % array.Length()))
			}
			return true, nil
		}
	}
	if field := form.textField(rt); field != nil {
		var err error
		if field.ClassName == runtimeTextBoxComponentClass {
			_, err = runtimeTextComponentKeyNotify(rt, rt.client.vm, []jvm.Value{jvm.ReferenceValue(field), jvm.IntValue(event), jvm.IntValue(key)})
		} else {
			_, err = rt.client.vm.InvokeVirtual(field, "keyNotify", "(II)Z", jvm.IntValue(event), jvm.IntValue(key))
		}
		if err == nil {
			err = rt.publishTextComponent(field)
		}
		return true, err
	}
	return true, nil
}

// One card draws a focused box without forwarding its keypad presses.
// A later paint can drop the box without removing focus. Only the current
// paint can claim a press, and the form dispatcher pairs it with its release.
func (rt *initializationRuntime) pressDrawnTextBoxKey(key int32) (bool, error) {
	if key != KeyClear && key != KeyStar && key != KeyHash && (key < KeyNum0 || key > KeyNum9) {
		return false, nil
	}
	if rt.hostCarrierInFlight() {
		return false, nil
	}
	// Older checkpoints omitted the last paint's field. If the first
	// keypad edit beats the next paint, let the card identify the box
	// before dispatching it. Focus alone can outlive the name screen.
	if card := rt.restoredTextCard; card != nil && card == rt.topCard() {
		rt.restoredTextCard = nil
		rt.RepaintPending = true
		if _, err := rt.paintTopCard(); err != nil {
			return true, err
		}
	}
	if rt.lastPaintedCard == nil || rt.lastPaintedCard != rt.topCard() {
		return false, nil
	}
	field := rt.drawnTextComponent()
	if box, _, _ := rt.client.lwcTextInputKind(field); !box || !rt.client.textInputComponentUsable(field, false, false) {
		return false, nil
	}
	_, err := runtimeTextComponentKeyNotify(rt, rt.client.vm, []jvm.Value{jvm.ReferenceValue(field), jvm.IntValue(KeyPressed), jvm.IntValue(key)})
	if err != nil {
		return true, err
	}
	return true, rt.publishTextComponent(field)
}

func selectedChoice(choice *jvm.Object) (*jvm.Array, int) {
	values, _ := choice.Fields[choiceTextChoicesField].Reference()
	if values == nil {
		return nil, 0
	}
	options, _ := values.Native.(*jvm.Array)
	if options == nil || options.Length() == 0 {
		return nil, 0
	}
	return options, max(0, min(int(componentNumber(choice, choiceTextSelectedField, 0)), options.Length()-1))
}

func widgetString(widget *jvm.Object, key string) string {
	value, _ := widget.Fields[key].Reference()
	text, _ := jvm.StringText(value)
	return text
}

// The no-argument shell fills the screen. Lay out this form's guest-provided
// strings in their declared order using the handset's line height. The visible
// underline follows the same focus as the input dispatcher.
func (rt *initializationRuntime) displayTextForm(form lwcTextForm, rgba []byte, w, h int) []byte {
	length, err := backend.RGBAByteLength(w, h)
	if err != nil || length != len(rgba) {
		return rgba
	}
	area, _, _ := shellTextArea(form.shell, form.form, w, h)
	if area.Empty() {
		return rgba
	}
	frame := &image.RGBA{Pix: bytes.Clone(rgba), Stride: 4 * w, Rect: image.Rect(0, 0, w, h)}
	if form.label == nil {
		rt.drawPositionedTextForm(frame, form)
		return frame.Pix
	}
	paper, ok := componentColour(form.shell, "bg:I")
	if !ok {
		paper = color.RGBA{255, 255, 255, 255}
	}
	ink, ok := componentColour(form.shell, "fg:I")
	if !ok {
		ink = color.RGBA{A: 255}
	}
	draw.Draw(frame, area, image.NewUniform(paper), image.Point{}, draw.Src)
	inner := area.Inset(2)
	if inner.Empty() {
		return frame.Pix
	}
	y := inner.Min.Y
	gap := int(min(max(componentNumber(form.form, "gab:I", 0), 0), int32(inner.Dy())))
	focused := form.controls[form.focusIndex(rt)]
	drawLine := func(widget *jvm.Object, text string, area image.Rectangle, password bool) int {
		if area.Empty() || y >= area.Max.Y {
			return y
		}
		lineInk, explicit := componentColour(widget, "fg:I")
		if !explicit {
			lineInk = ink
		}
		bottom := rt.drawShellText(frame, area, image.Pt(area.Min.X, y), int32(area.Dx()), lineInk, text, true, password)
		if widget == focused {
			underline := image.Rect(area.Min.X, bottom, area.Max.X, bottom+1).Intersect(area)
			draw.Draw(frame, underline, image.NewUniform(lineInk), image.Point{}, draw.Src)
		}
		return bottom + 2 + gap
	}
	if title := widgetString(form.shell, componentTitleTextField); title != "" {
		y = drawLine(form.shell, title, inner, false)
	}
	if label := widgetString(form.label, "m_str:Ljava/lang/String;"); label != "" {
		y = drawLine(form.label, label, inner, false)
	}
	if form.buttonRow != nil {
		for i, button := range form.controls {
			cell := inner
			cell.Min.X = inner.Min.X + i*inner.Dx()/len(form.controls)
			cell.Max.X = inner.Min.X + (i+1)*inner.Dx()/len(form.controls)
			drawLine(button, runtimeComponentText(button), cell, false)
		}
	} else {
		field := form.controls[0]
		y = drawLine(field, runtimeComponentText(field), inner, componentNumber(field, componentConstraintField, 0) == textConstraintPassword)
		drawLine(form.button, runtimeComponentText(form.button), inner, false)
	}
	return frame.Pix
}

// The containing shell can have its own paintContent for the background
// and labels. Add only the controls the guest explicitly positioned.
func (rt *initializationRuntime) drawPositionedTextForm(frame *image.RGBA, form lwcTextForm) {
	clip, parent, width := shellTextArea(form.shell, form.form, frame.Rect.Dx(), frame.Rect.Dy())
	focused := form.controls[form.focusIndex(rt)]
	for _, child := range form.controls {
		area, origin, lineWidth := childTextArea(clip, parent, width, 0, child)
		if area.Empty() || rt.guestPaintedText(child) {
			continue
		}
		if paper, ok := componentColour(child, "bg:I"); ok {
			draw.Draw(frame, area, image.NewUniform(paper), image.Point{}, draw.Src)
		}
		ink := shellTextInk(frame, child, area.Min)
		text := runtimeComponentText(child)
		if child.ClassName == runtimeChoiceTextClass {
			if options, index := selectedChoice(child); options != nil {
				value, _ := options.Load(index)
				entry, _ := value.Reference()
				text, _ = jvm.StringText(entry)
			}
		}
		if child == form.button {
			if picture, _ := child.Fields["image:Lorg/kwis/msp/lcdui/Image;"].Reference(); picture != nil {
				if source, ok := picture.Native.(image.Image); ok {
					at := source.Bounds().Min.Add(area.Min.Sub(origin))
					draw.Draw(frame, area, source, at, draw.Over)
				}
			}
		}
		password := componentNumber(child, componentConstraintField, 0) == textConstraintPassword
		multiline := child != form.button && child.ClassName != runtimeChoiceTextClass
		rt.drawShellText(frame, area, origin, lineWidth, ink, text, multiline, password)
		if child == focused {
			line := image.Rect(area.Min.X, area.Max.Y-1, area.Max.X, area.Max.Y)
			draw.Draw(frame, line, image.NewUniform(ink), image.Point{}, draw.Src)
		}
	}
}
