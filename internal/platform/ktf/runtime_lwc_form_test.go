package ktf

import (
	"bytes"
	"errors"
	"image"
	"slices"
	"testing"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/jvm"
)

func TestDrawnTextBoxKeypadRequiresCurrentPaintAndFocus(t *testing.T) {
	s, field := focusedLWCField(t, runtimeTextBoxComponentClass, textConstraintAny, "")
	rt := s.Client.runtime
	delete(rt.runtimeObjects, "lwc:focus")
	keys := keyRecordingCard(t, s, "test/NameEntry")
	card := rt.topCard()
	paint := func(fields ...*jvm.Object) {
		rt.paintTextReads = fields
		rt.endTextReads(card, true)
	}
	press := func(key int32, want bool, text string) {
		t.Helper()
		got, err := rt.pressDrawnTextBoxKey(key)
		if got != want || err != nil || runtimeComponentText(field) != text {
			t.Fatalf("key %d: handled %t, text %q, error %v", key, got, runtimeComponentText(field), err)
		}
	}
	paint(field)
	press('2', false, "")
	field.Fields[componentFocusedField] = jvm.IntValue(1)
	// The default runtime leaves a card that draws its own input in control.
	if err := rt.dispatchKeyToCards(KeyPressed, '2'); err != nil || len(*keys) != 1 || runtimeComponentText(field) != "" {
		t.Fatalf("unregistered card: %v, %v", *keys, err)
	}
	press('2', true, "a")
	press('3', true, "ad")
	press(KeyFire, false, "ad")
	press(KeyLeft, false, "ad")
	press(KeyHash, true, "a")
	press(KeyClear, true, "")
	paint()
	press('2', false, "")
	other := newWidget(runtimeTextBoxComponentClass)
	other.Fields[componentFocusedField] = jvm.IntValue(1)
	paint(field, other)
	press('2', false, "")
	paint(field)
	keyRecordingCard(t, s, "test/Overlay")
	press('2', false, "")
}

func TestShownTextFormEditsTraversesAndInvokesItsGuestButton(t *testing.T) {
	s, field := focusedLWCField(t, runtimeTextBoxComponentClass, 0, "")
	rt := s.Client.runtime
	shell, form := newWidget(runtimeShellComponentClass), newWidget(runtimeFormComponentClass)
	callShellInput(t, s, findRuntimeMethod(t, runtimeShellComponentClass, "<init>", "()V").implementation, shell)
	label, button := newWidget(runtimeLabelComponentClass), newWidget(runtimeButtonComponentClass)
	shell.Fields[componentTitleTextField] = jvm.ReferenceValue(s.Client.vm.NewString("Name"))
	label.Fields["m_str:Ljava/lang/String;"] = jvm.ReferenceValue(s.Client.vm.NewString("Nickname"))
	button.Fields[componentTextField] = jvm.ReferenceValue(s.Client.vm.NewString("OK"))
	listener := newWidget("test/OnNameAccepted")
	confirmed := ""
	if err := s.Client.vm.RegisterNative(listener.ClassName, "action", "(Lorg/kwis/msp/lwc/Component;Ljava/lang/Object;)V", func(vm *jvm.VM, args []jvm.Value) (jvm.Value, error) {
		if len(args) != 3 || args[1] != jvm.ReferenceValue(button) || args[2] != jvm.ReferenceValue(form) {
			t.Fatalf("wrong callback arguments: %v", args)
		}
		confirmed = runtimeComponentText(field)
		return runtimeComponentShown(false)(rt, vm, []jvm.Value{jvm.ReferenceValue(shell)})
	}); err != nil {
		t.Fatal(err)
	}
	callShellInput(t, s, runtimeComponentSetActionListener, button, jvm.ReferenceValue(listener), jvm.ReferenceValue(form))
	for _, child := range []*jvm.Object{label, field, button} {
		callShellInput(t, s, runtimeComponentAddComponent, form, jvm.ReferenceValue(child))
	}
	callShellInput(t, s, runtimeComponentAddComponent, shell, jvm.ReferenceValue(form))
	keys := keyRecordingCard(t, s, "test/UnderlyingCard")
	callShellInput(t, s, runtimeComponentShown(true), shell)
	raw := bytes.Repeat([]byte{48, 32, 16, 255}, 80*80)
	before := rt.displayShellText(raw, 80, 80)
	if bytes.Equal(before, raw) {
		t.Fatal("shown form left the old card visible")
	}
	edit, e := s.TextInput(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	if e := edit.Commit(t.Context(), "\ud55c\uae00"); e != nil {
		t.Fatal(e)
	}
	if bytes.Equal(before, rt.displayShellText(raw, 80, 80)) {
		t.Fatal("field text did not draw")
	}
	edit, e = s.TextInput(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	pressCardKey(t, rt, KeyDown)
	if _, e = s.TextInput(t.Context()); !errors.Is(e, backend.ErrNoTextInput) {
		t.Fatalf("focused button offered text: %v", e)
	}
	if e := edit.Commit(t.Context(), "other"); !errors.Is(e, backend.ErrTextInputChanged) {
		t.Fatalf("stale focus: %v", e)
	}
	pressCardKey(t, rt, KeyUp)
	pressCardKey(t, rt, '2')
	if componentText(field) != "\ud55c\uae00a" {
		t.Fatalf("keypad value = %q", componentText(field))
	}
	pressCardKey(t, rt, KeyDown)
	pressCardKey(t, rt, KeyFire)
	if confirmed != "\ud55c\uae00a" || !bytes.Equal(raw, rt.displayShellText(raw, 80, 80)) || len(*keys) != 0 {
		t.Fatalf("confirmation = %q, underlying keys = %v", confirmed, *keys)
	}
	pressCardKey(t, rt, '5')
	if len(*keys) != 2 {
		t.Fatal("closed form captured a later key")
	}
}

func TestPositionedTextFormKeepsEachFieldAndConfirmsItsSelection(t *testing.T) {
	s, first := focusedLWCField(t, runtimeTextBoxComponentClass, 0, "")
	rt := s.Client.runtime
	shell, form := newWidget(runtimeShellComponentClass), newWidget(runtimeGFormComponentClass)
	callShellInput(t, s, runtimeShellDefaultConstructor, shell)
	second, choice, button := newWidget(runtimeTextBoxComponentClass), newWidget(runtimeChoiceTextClass), newWidget(runtimeButtonComponentClass)
	callShellInput(t, s, runtimeTextComponentConstructorWithText, second, jvm.ReferenceValue(s.Client.vm.NewString("")), jvm.IntValue(0))
	choices, err := s.Client.vm.NewArray(jvm.Type{Kind: jvm.TypeReference, ClassName: "java/lang/String"}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := jvm.SetArrayRange(choices, 0, []jvm.Value{jvm.ReferenceValue(s.Client.vm.NewString("First")), jvm.ReferenceValue(s.Client.vm.NewString("Second"))}); err != nil {
		t.Fatal(err)
	}
	callShellInput(t, s, runtimeChoiceTextConstructor, choice, jvm.ReferenceValue(choices))
	tapped := false
	listener := newWidget("test/PositionedFormAction")
	if err := s.Client.vm.RegisterNative(listener.ClassName, "action", "(Lorg/kwis/msp/lwc/Component;Ljava/lang/Object;)V", func(vm *jvm.VM, args []jvm.Value) (jvm.Value, error) {
		tapped = componentText(first) == "\ud558\ub298" && componentText(second) == "\ubc14\ub2e4" && componentNumber(choice, choiceTextSelectedField, -1) == 1 && args[1] == jvm.ReferenceValue(button)
		return runtimeComponentShown(false)(rt, vm, []jvm.Value{jvm.ReferenceValue(shell)})
	}); err != nil {
		t.Fatal(err)
	}
	callShellInput(t, s, runtimeComponentSetActionListener, button, jvm.ReferenceValue(listener), jvm.ReferenceValue(nil))
	children := []*jvm.Object{first, second, choice, button}
	rects := []image.Rectangle{image.Rect(20, 5, 56, 18), image.Rect(20, 25, 56, 38), image.Rect(20, 45, 56, 58), image.Rect(25, 65, 48, 78)}
	for i, child := range children {
		r := rects[i]
		callShellInput(t, s, runtimeGFormAddComponent, form, jvm.ReferenceValue(child), jvm.IntValue(int32(r.Min.X)), jvm.IntValue(int32(r.Min.Y)), jvm.IntValue(int32(r.Dx())), jvm.IntValue(int32(r.Dy())))
	}
	callShellInput(t, s, runtimeComponentAddComponent, shell, jvm.ReferenceValue(form))
	callShellInput(t, s, runtimeComponentSetFocus, first)
	keys := keyRecordingCard(t, s, "test/PositionedUnderlyingCard")
	callShellInput(t, s, runtimeComponentShown(true), shell)
	raw := bytes.Repeat([]byte{100, 130, 240, 255}, 80*80)
	before := rt.displayShellText(raw, 80, 80)
	current, err := s.TextInput(t.Context())
	if err != nil {
		t.Fatalf("shown form did not offer its focused first field: %v", err)
	}
	if err := current.Commit(t.Context(), "\ud558\ub298"); err != nil {
		t.Fatal(err)
	}
	written := rt.displayShellText(raw, 80, 80)
	if bytes.Equal(before, written) {
		t.Fatal("committed name did not appear in the first field")
	}
	for y := range 80 {
		for x := range 80 {
			offset := 4 * (y*80 + x)
			if !image.Pt(x, y).In(rects[0]) && !bytes.Equal(before[offset:offset+4], written[offset:offset+4]) {
				t.Fatalf("name changed guest graphics at %d,%d", x, y)
			}
		}
	}
	current, err = s.TextInput(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	pressCardKey(t, rt, KeyDown)
	if err := current.Commit(t.Context(), "stale"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("previous field accepted input after down: %v", err)
	}
	current, err = s.TextInput(t.Context())
	if err != nil || current.Text != "" {
		t.Fatalf("second field = %+v, err %v", current, err)
	}
	if err := current.Commit(t.Context(), "\ubc14\ub2e4"); err != nil {
		t.Fatal(err)
	}
	pressCardKey(t, rt, KeyDown)
	if _, err := s.TextInput(t.Context()); !errors.Is(err, backend.ErrNoTextInput) {
		t.Fatalf("choice offered a text target: %v", err)
	}
	pressCardKey(t, rt, KeyRight)
	selected, err := findRuntimeMethod(t, runtimeChoiceTextClass, "getSelectedIndex", "()I").implementation(rt, s.Client.vm, []jvm.Value{jvm.ReferenceValue(choice)})
	if value, e := selected.Int32(); e != nil || err != nil || value != 1 {
		t.Fatalf("guest choice = %v, err %v", selected, err)
	}
	pressCardKey(t, rt, KeyDown)
	pressCardKey(t, rt, KeyFire)
	if !tapped || !bytes.Equal(raw, rt.displayShellText(raw, 80, 80)) || len(*keys) != 0 {
		t.Fatalf("confirmed = %v, underlying keys = %v", tapped, *keys)
	}
}

func positionedTextBox(t *testing.T, constraint int32) (*Session, *jvm.Object, *string) {
	t.Helper()
	s, field := focusedLWCField(t, runtimeTextBoxComponentClass, constraint, "")
	shell, form, button := newWidget(runtimeShellComponentClass), newWidget(runtimeGFormComponentClass), newWidget(runtimeButtonComponentClass)
	callShellInput(t, s, runtimeShellDefaultConstructor, shell)
	listener := newWidget("test/TextBoxAction")
	confirmed := ""
	if err := s.Client.vm.RegisterNative(listener.ClassName, "action", "(Lorg/kwis/msp/lwc/Component;Ljava/lang/Object;)V", func(*jvm.VM, []jvm.Value) (jvm.Value, error) {
		confirmed = runtimeComponentText(field)
		return jvm.VoidValue(), nil
	}); err != nil {
		t.Fatal(err)
	}
	callShellInput(t, s, runtimeComponentSetActionListener, button, jvm.ReferenceValue(listener), jvm.ReferenceValue(form))
	callShellInput(t, s, runtimeGFormAddComponent, form, jvm.ReferenceValue(field), jvm.IntValue(2), jvm.IntValue(2), jvm.IntValue(20), jvm.IntValue(55))
	callShellInput(t, s, runtimeGFormAddComponent, form, jvm.ReferenceValue(button), jvm.IntValue(2), jvm.IntValue(60), jvm.IntValue(24), jvm.IntValue(12))
	callShellInput(t, s, runtimeComponentAddComponent, shell, jvm.ReferenceValue(form))
	callShellInput(t, s, runtimeComponentSetFocus, field)
	keyRecordingCard(t, s, "test/TextBoxCard")
	callShellInput(t, s, runtimeComponentShown(true), shell)
	return s, field, &confirmed
}

func TestPositionedTextFormKeypadHonorsFieldConstraints(t *testing.T) {
	for _, tc := range []struct {
		name       string
		constraint int32
		invalid    string
		keys       []int32
		want       string
	}{
		{"number", textConstraintNumber, "a", []int32{'2', '2', '*', '0', '9', KeyClear, '1'}, "221"},
		{"password", textConstraintPassword, "a", []int32{'2', '2', '*', '0', '9', '#', '1'}, "221"},
		{"phone", textConstraintPhoneNumber, "+", []int32{'2', '2', '3'}, "223"},
		{"email", textConstraintEmailAddress, " ", []int32{'2', '0', '2'}, "a0a"},
		{"URL", textConstraintURL, " ", []int32{'9', '0', '0'}, "w00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, field, confirmed := positionedTextBox(t, tc.constraint)
			callShellInput(t, s, runtimeTextComponentSetMaxLength, field, jvm.IntValue(3))
			edit, err := s.TextInput(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if err := edit.Commit(t.Context(), tc.invalid); !errors.Is(err, backend.ErrInvalidTextInput) {
				t.Fatalf("accepted %q: %v", tc.invalid, err)
			}
			for _, key := range tc.keys {
				pressCardKey(t, s.Client.runtime, key)
			}
			pressCardKey(t, s.Client.runtime, KeyDown)
			pressCardKey(t, s.Client.runtime, KeyFire)
			if *confirmed != tc.want {
				t.Fatalf("button read %q, want %q", *confirmed, tc.want)
			}
		})
	}
}

func TestPositionedTextBoxRedrawsAfterGuestReplacesTheLCD(t *testing.T) {
	s, field, _ := positionedTextBox(t, textConstraintAny)
	rt := s.Client.runtime
	field.Fields["bg:I"] = jvm.IntValue(0xff0000)
	if _, err := rt.newScreenGraphics(); err != nil {
		t.Fatal(err)
	}
	publish := func(read bool) {
		t.Helper()
		rt.RepaintServicing = true
		rt.beginTextReads()
		if read {
			callShellInput(t, s, runtimeTextComponentGetString, field)
		}
		rt.endTextReads(rt.topCard(), true)
		if err := rt.PresentScreen(); err != nil {
			t.Fatal(err)
		}
		rt.RepaintServicing = false
	}
	for _, read := range []bool{true, false} {
		publish(read)
		pixels, w, _, _ := s.Frame()
		i := (4*w + 4) * 4
		got := pixels[i : i+4]
		if filled := bytes.Equal(got, []byte{255, 0, 0, 255}); filled == read {
			t.Fatalf("guest read=%t, composed box pixel=%v", read, got)
		}
	}
}

func TestPositionedTextBoxDrawsNewlinesAndWrappedText(t *testing.T) {
	s, _, _ := positionedTextBox(t, textConstraintAny)
	rt := s.Client.runtime
	raw := bytes.Repeat([]byte{255, 255, 255, 255}, 80*80)
	secondLine := func(value string) []byte {
		t.Helper()
		edit, err := s.TextInput(t.Context())
		if err != nil || !edit.Multiline {
			t.Fatalf("multiline edit: %+v, %v", edit, err)
		}
		if err := edit.Commit(t.Context(), value); err != nil {
			t.Fatal(err)
		}
		pixels := rt.displayShellText(raw, 80, 80)
		y := 2 + rt.FontFace().Height()
		return pixels[4*80*y : 4*80*(y+rt.FontFace().Height())]
	}
	one := secondLine("A")
	for _, value := range []string{"A\nB", "AAAAAA"} {
		if bytes.Equal(one, secondLine(value)) {
			t.Errorf("missing second line for %q", value)
		}
	}
}

func TestHorizontalButtonRowShowsAndDispatchesEachGuestAction(t *testing.T) {
	client, rt := newTestRuntime(t)
	s := &Session{Client: client}
	shell, form := newWidget(runtimeShellComponentClass), newWidget(runtimeFormComponentClass)
	setComponentBounds(shell, []jvm.Value{jvm.IntValue(8), jvm.IntValue(8), jvm.IntValue(64), jvm.IntValue(64)})
	label, row := newWidget(runtimeLabelComponentClass), newWidget(runtimeFormComponentClass)
	shell.Fields[componentTitleTextField] = jvm.ReferenceValue(client.vm.NewString("Transfer"))
	label.Fields["m_str:Ljava/lang/String;"] = jvm.ReferenceValue(client.vm.NewString("Try again?"))
	row.Fields["vertical:Z"] = jvm.IntValue(0)
	listener := newWidget("test/TransferAction")
	var actions []jvm.Value
	buttons := []*jvm.Object{newWidget(runtimeButtonComponentClass), newWidget(runtimeButtonComponentClass)}
	data := []*jvm.Object{client.vm.NewString("retry"), client.vm.NewString("quit")}
	for i, name := range []string{"Retry", "Quit"} {
		buttons[i].Fields[componentTextField] = jvm.ReferenceValue(client.vm.NewString(name))
		callShellInput(t, s, runtimeComponentSetActionListener, buttons[i], jvm.ReferenceValue(listener), jvm.ReferenceValue(data[i]))
		callShellInput(t, s, runtimeComponentAddComponent, row, jvm.ReferenceValue(buttons[i]))
	}
	if err := client.vm.RegisterNative(listener.ClassName, "action", "(Lorg/kwis/msp/lwc/Component;Ljava/lang/Object;)V", func(vm *jvm.VM, args []jvm.Value) (jvm.Value, error) {
		actions = append(actions, args[1:]...)
		if args[1] == jvm.ReferenceValue(buttons[1]) {
			return runtimeComponentShown(false)(rt, vm, []jvm.Value{jvm.ReferenceValue(shell)})
		}
		return jvm.VoidValue(), nil
	}); err != nil {
		t.Fatal(err)
	}
	callShellInput(t, s, runtimeComponentAddComponent, form, jvm.ReferenceValue(label))
	callShellInput(t, s, runtimeComponentAddComponent, form, jvm.ReferenceValue(row))
	callShellInput(t, s, runtimeComponentAddComponent, shell, jvm.ReferenceValue(form))
	keys := keyRecordingCard(t, s, "test/TransferCard")
	callShellInput(t, s, runtimeComponentShown(true), shell)
	raw := bytes.Repeat([]byte{191, 135, 63, 255}, 80*80)
	first := rt.displayShellText(raw, 80, 80)
	if bytes.Equal(raw, first) || rt.runtimeObjects["lwc:focus"] != buttons[0] {
		t.Fatal("shown button row did not paint and focus its first button")
	}
	if _, err := s.TextInput(t.Context()); !errors.Is(err, backend.ErrNoTextInput) {
		t.Fatalf("button row offered text input: %v", err)
	}
	pressCardKey(t, rt, KeyFire)
	pressCardKey(t, rt, KeyDown)
	second := rt.displayShellText(raw, 80, 80)
	if bytes.Equal(first, second) || rt.runtimeObjects["lwc:focus"] != buttons[1] {
		t.Fatal("focus did not move to the next displayed button")
	}
	for y := range 80 {
		for x := range 80 {
			at := 4 * (80*y + x)
			if !image.Pt(x, y).In(image.Rect(8, 8, 72, 72)) && !bytes.Equal(raw[at:at+4], second[at:at+4]) {
				t.Fatalf("form drew outside its bounds at %d,%d", x, y)
			}
		}
	}
	pressCardKey(t, rt, KeyLeft)
	if rt.runtimeObjects["lwc:focus"] != buttons[0] {
		t.Fatal("left did not reach the previous horizontal button")
	}
	pressCardKey(t, rt, KeyRight)
	pressCardKey(t, rt, KeyFire)
	want := []jvm.Value{jvm.ReferenceValue(buttons[0]), jvm.ReferenceValue(data[0]), jvm.ReferenceValue(buttons[1]), jvm.ReferenceValue(data[1])}
	if !slices.Equal(actions, want) || len(*keys) != 0 || !bytes.Equal(raw, rt.displayShellText(raw, 80, 80)) {
		t.Fatalf("actions %v, underlying keys %v", actions, *keys)
	}
}
