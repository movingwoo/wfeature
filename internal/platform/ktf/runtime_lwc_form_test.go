package ktf

import (
	"bytes"
	"errors"
	"image"
	"testing"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/jvm"
)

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
