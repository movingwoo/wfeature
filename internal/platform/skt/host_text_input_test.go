package skt

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/movingwoo/wfeature/internal/api/midp"
	"github.com/movingwoo/wfeature/internal/api/skvm"
	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/jvm"
)

func TestHostTextInputCommitsTheCurrentTextBox(t *testing.T) {
	runtime := startUIFixture(t)
	invokeFixtureVoid(t, runtime, "UIMIDlet", "showTextBox")

	edit, err := runtime.TextInput(context.Background())
	if err != nil {
		t.Fatalf("TextInput() error = %v", err)
	}
	if edit.Text != "abc" || edit.MaxLength != 16 || !edit.Multiline || edit.Password || edit.InputMode != "text" {
		t.Fatalf("TextInput() = %+v", edit)
	}
	if err := edit.Commit(context.Background(), "한글 입력"); err != nil {
		t.Fatalf("Commit() error = %v", err)
	}
	if text := fixtureString(t, runtime, "UIMIDlet", "typedText"); text != "한글 입력" {
		t.Fatalf("typedText() = %q", text)
	}
}

func TestHostTextInputRejectsStaleTextBoxSnapshots(t *testing.T) {
	runtime := startUIFixture(t)
	invokeFixtureVoid(t, runtime, "UIMIDlet", "showTextBox")

	changedValue, err := runtime.TextInput(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	currentTextBox := runtime.currentDisplayable
	if _, err := runtime.VM.InvokeVirtual(currentTextBox, "setString", "(Ljava/lang/String;)V",
		jvm.ReferenceValue(runtime.VM.NewString("guest edit"))); err != nil {
		t.Fatalf("setString() error = %v", err)
	}
	if err := runtime.RunPending(); err != nil {
		t.Fatalf("RunPending() error = %v", err)
	}
	if err := changedValue.Commit(context.Background(), "host edit"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("Commit() after guest edit error = %v", err)
	}

	current, err := runtime.TextInput(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	invokeFixtureVoid(t, runtime, "UIMIDlet", "showForm")
	if err := current.Commit(context.Background(), "host edit"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("Commit() after screen change error = %v", err)
	}
}

func TestHostTextInputRejectsCommandMenuOverlay(t *testing.T) {
	runtime := startUIFixture(t)
	invokeFixtureVoid(t, runtime, "UIMIDlet", "showTextBox")

	setCurrentMenuOpenForTest(t, runtime, true)
	if _, err := runtime.TextInput(context.Background()); !errors.Is(err, backend.ErrNoTextInput) {
		t.Fatalf("TextInput() below command menu error = %v", err)
	}

	setCurrentMenuOpenForTest(t, runtime, false)
	edit, err := runtime.TextInput(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	setCurrentMenuOpenForTest(t, runtime, true)
	if err := edit.Commit(context.Background(), "host edit"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("Commit() after command menu opened error = %v", err)
	}
}

func TestHostTextInputRejectsStaleConstraintMetadata(t *testing.T) {
	runtime := startUIFixture(t)
	invokeFixtureVoid(t, runtime, "UIMIDlet", "showTextBox")
	box := runtime.currentDisplayable

	constraintEdit, err := runtime.TextInput(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.VM.InvokeVirtual(box, "setConstraints", "(I)V", jvm.IntValue(2)); err != nil {
		t.Fatalf("setConstraints(NUMERIC) error = %v", err)
	}
	if err := constraintEdit.Commit(context.Background(), "12"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("Commit() after constraint change error = %v", err)
	}

	maxSizeEdit, err := runtime.TextInput(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.VM.InvokeVirtual(box, "setMaxSize", "(I)I", jvm.IntValue(8)); err != nil {
		t.Fatalf("setMaxSize(8) error = %v", err)
	}
	if err := maxSizeEdit.Commit(context.Background(), "12"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("Commit() after maxSize change error = %v", err)
	}
}

func TestHostTextInputSerializesGuestSetterAndPaint(t *testing.T) {
	runtime := startUIFixture(t)
	invokeFixtureVoid(t, runtime, "UIMIDlet", "showTextBox")
	box := runtime.currentDisplayable
	setter := runtime.setTextString(screenTextBox)
	values := []jvm.Value{
		jvm.ReferenceValue(box),
		jvm.ReferenceValue(runtime.VM.NewString("guest value")),
	}

	var group sync.WaitGroup
	setterErrors := make(chan error, 1)
	group.Add(1)
	go func() {
		defer group.Done()
		for index := 0; index < 200; index++ {
			if _, err := setter(runtime.VM, values); err != nil {
				setterErrors <- err
				return
			}
		}
	}()
	for index := 0; index < 200; index++ {
		edit, err := runtime.TextInput(context.Background())
		if err != nil {
			t.Fatalf("TextInput() error = %v", err)
		}
		if err := edit.Commit(context.Background(), "host value"); err != nil &&
			!errors.Is(err, backend.ErrTextInputChanged) {
			t.Fatalf("Commit() error = %v", err)
		}
	}
	group.Wait()
	select {
	case err := <-setterErrors:
		t.Fatalf("guest setString() error = %v", err)
	default:
	}
	if err := runtime.RunPending(); err != nil {
		t.Fatalf("RunPending() error = %v", err)
	}
}

func TestHostTextInputEnforcesMIDPConstraints(t *testing.T) {
	runtime := startUIFixture(t)
	invokeFixtureVoid(t, runtime, "UIMIDlet", "showTextBox")
	box := runtime.currentDisplayable
	if _, err := runtime.VM.InvokeVirtual(box, "setConstraints", "(I)V", jvm.IntValue(2)); err != nil {
		t.Fatalf("setConstraints(NUMERIC) error = %v", err)
	}
	if err := runtime.RunPending(); err != nil {
		t.Fatalf("RunPending() error = %v", err)
	}

	edit, err := runtime.TextInput(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if edit.InputMode != "numeric" {
		t.Fatalf("InputMode = %q, want numeric", edit.InputMode)
	}
	if err := edit.Commit(context.Background(), "12가"); !errors.Is(err, backend.ErrInvalidTextInput) {
		t.Fatalf("Commit(invalid numeric) error = %v", err)
	}
	if err := edit.Commit(context.Background(), "-42"); err != nil {
		t.Fatalf("Commit(valid numeric) error = %v", err)
	}
	if _, err := runtime.VM.InvokeVirtual(box, "setMaxSize", "(I)I", jvm.IntValue(1)); err != nil {
		t.Fatalf("setMaxSize(1) error = %v", err)
	}
	if _, err := runtime.VM.InvokeVirtual(box, "setConstraints", "(I)V", jvm.IntValue(0)); err != nil {
		t.Fatalf("setConstraints(ANY) error = %v", err)
	}
	oneUnit, err := runtime.TextInput(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := oneUnit.Commit(context.Background(), "😀"); !errors.Is(err, backend.ErrInvalidTextInput) {
		t.Fatalf("Commit(supplementary character into maxSize 1) error = %v", err)
	}
	if err := oneUnit.Commit(context.Background(), "가"); err != nil {
		t.Fatalf("Commit(BMP character into maxSize 1) error = %v", err)
	}

	if _, err := runtime.VM.InvokeVirtual(box, "setConstraints", "(I)V", jvm.IntValue(textFieldUneditable)); err != nil {
		t.Fatalf("setConstraints(UNEDITABLE) error = %v", err)
	}
	if _, err := runtime.TextInput(context.Background()); !errors.Is(err, backend.ErrNoTextInput) {
		t.Fatalf("TextInput() for UNEDITABLE field error = %v", err)
	}
}

func TestHostTextInputCommitsFocusedFormFieldAndNotifies(t *testing.T) {
	runtime := startUIFixture(t)
	invokeFixtureVoid(t, runtime, "UIMIDlet", "showForm")
	pressKey(t, runtime, KeyCodeDown)
	pressKey(t, runtime, KeyCodeDown)

	edit, err := runtime.TextInput(context.Background())
	if err != nil {
		t.Fatalf("TextInput() error = %v", err)
	}
	if edit.Text != "홍길동" || edit.MaxLength != 10 || edit.Multiline {
		t.Fatalf("TextInput() = %+v", edit)
	}
	if err := edit.Commit(context.Background(), "새 이름"); err != nil {
		t.Fatalf("Commit() error = %v", err)
	}
	if changes := invokeFixtureInt(t, runtime, "UIMIDlet", "itemChanges"); changes != 1 {
		t.Fatalf("itemChanges() = %d, want one Host edit callback", changes)
	}

	stale, err := runtime.TextInput(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	pressKey(t, runtime, KeyCodeUp)
	if err := stale.Commit(context.Background(), "다른 이름"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("Commit() after focus change error = %v", err)
	}

	// With the selection on the ChoiceGroup the Form's only TextField is still
	// the one, and its listener hears the edit as it does from the selection.
	moved, err := runtime.TextInput(context.Background())
	if err != nil || moved.Text != "새 이름" {
		t.Fatalf("TextInput() with the selection off the field = %+v, %v", moved, err)
	}
	if err := moved.Commit(context.Background(), "세 번째"); err != nil {
		t.Fatalf("Commit() with the selection off the field error = %v", err)
	}
	if changes := invokeFixtureInt(t, runtime, "UIMIDlet", "itemChanges"); changes != 2 {
		t.Fatalf("itemChanges() = %d, want a callback for each Host edit", changes)
	}
}

// A Form opens with its selection on its first item, and a label above its
// one TextField keeps the selection off the field until the player presses
// Down. With exactly one editable TextField that field is the one: the edit is
// offered and lands in it. An edit opened that way is not committed after the
// selection moves, even onto the same field, and the field the selection is
// then on is offered as before.
func TestHostTextInputOffersTheFormsOnlyTextField(t *testing.T) {
	runtime := startUIFixture(t)
	field := newTextFieldForTest(t, runtime, "이름", "홍길동", 10, 0)
	form := showFormForTest(t, runtime, newStringItemForTest(t, runtime, "안내", "이름을 입력하세요"), field)
	if selection := runtime.screenState(form, screenForm).selection; selection != 0 {
		t.Fatalf("Form selection = %d, want the label it opens on", selection)
	}
	edit, err := runtime.TextInput(context.Background())
	if err != nil || edit.Text != "홍길동" || edit.MaxLength != 10 || edit.Multiline {
		t.Fatalf("TextInput() = %+v, %v", edit, err)
	}
	if err := edit.Commit(context.Background(), "새 이름"); err != nil {
		t.Fatalf("Commit() error = %v", err)
	}
	if text := textFieldStringForTest(t, runtime, field); text != "새 이름" {
		t.Fatalf("TextField text = %q", text)
	}

	stale, err := runtime.TextInput(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	pressKey(t, runtime, KeyCodeDown)
	if err := stale.Commit(context.Background(), "다른 이름"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("Commit() after the selection moved error = %v", err)
	}
	if selected, err := runtime.TextInput(context.Background()); err != nil || selected.Text != "새 이름" {
		t.Fatalf("selected TextField = %+v, %v", selected, err)
	}
}

// Two editable TextFields with the selection on neither leave no way to tell
// which the player means, so neither is offered until the player selects one.
// An UNEDITABLE field is not one a Host edit could take, so it does not count,
// and the selection resting on one does not keep the Form's other field from
// being offered. The commit asks the same question again: a second field made
// editable since the edit opened leaves two, and nothing is written.
func TestHostTextInputLeavesTwoFormTextFieldsToTheSelection(t *testing.T) {
	runtime := startUIFixture(t)
	first := newTextFieldForTest(t, runtime, "이름", "first", 10, 0)
	second := newTextFieldForTest(t, runtime, "별명", "second", 10, 0)
	showFormForTest(t, runtime, newStringItemForTest(t, runtime, "안내", "두 칸"), first, second)
	if _, err := runtime.TextInput(context.Background()); !errors.Is(err, backend.ErrNoTextInput) {
		t.Fatalf("two TextFields off the selection offered one: %v", err)
	}
	setConstraints := func(field *jvm.Object, constraints int32) {
		t.Helper()
		if _, err := runtime.VM.InvokeVirtual(field, "setConstraints", "(I)V", jvm.IntValue(constraints)); err != nil {
			t.Fatal(err)
		}
	}
	setConstraints(second, textFieldUneditable)
	edit, err := runtime.TextInput(context.Background())
	if err != nil || edit.Text != "first" {
		t.Fatalf("the one editable TextField = %+v, %v", edit, err)
	}
	setConstraints(second, 0)
	if err := edit.Commit(context.Background(), "stale"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("Commit() with a second editable field error = %v", err)
	}
	if text := textFieldStringForTest(t, runtime, first); text != "first" {
		t.Fatalf("an ambiguous commit changed the first field to %q", text)
	}

	pressKey(t, runtime, KeyCodeDown)
	if selected, err := runtime.TextInput(context.Background()); err != nil || selected.Text != "first" {
		t.Fatalf("the selected TextField = %+v, %v", selected, err)
	}
	setConstraints(first, textFieldUneditable)
	other, err := runtime.TextInput(context.Background())
	if err != nil || other.Text != "second" {
		t.Fatalf("TextInput() with the selection on an UNEDITABLE field = %+v, %v", other, err)
	}
	if err := other.Commit(context.Background(), "별명 입력"); err != nil {
		t.Fatalf("Commit() error = %v", err)
	}
	if text := textFieldStringForTest(t, runtime, second); text != "별명 입력" {
		t.Fatalf("second TextField text = %q", text)
	}
}

func TestCanvasNameFieldRequiresTheVisibleEditablePage(t *testing.T) {
	runtime := startUIFixture(t)
	canvas := &jvm.Object{ClassName: "e"}
	field := &jvm.Object{ClassName: skvm.XTextFieldClass}
	if !runtime.canvasNameFieldVisible(canvas, field) {
		t.Fatal("ordinary Canvas used the registered visibility rule")
	}
	runtime.canvasNameForm = true
	canvas.SetFieldValue("e.a:Lcom/xce/lcdui/XTextField;", jvm.ReferenceValue(field))
	arr, err := runtime.VM.NewArray(jvm.Type{Kind: jvm.TypeInt}, 3)
	if err != nil {
		t.Fatal(err)
	}
	canvas.SetFieldValue("e.f:[I", jvm.ReferenceValue(arr))
	for _, test := range []struct {
		page, enabled int32
		want          bool
	}{{26, 1, false}, {1, 0, false}, {1, 1, true}, {3, 1, false}} {
		canvas.SetFieldValue("e.al:Z", jvm.IntValue(test.enabled))
		if err := jvm.SetArrayElement(arr, 2, jvm.IntValue(test.page)); err != nil {
			t.Fatal(err)
		}
		if got := runtime.canvasNameFieldVisible(canvas, field); got != test.want {
			t.Fatalf("page %d, enabled %d: visible=%t", test.page, test.enabled, got)
		}
	}
}

func TestHostTextInputCommitsOnlyTheFocusedXTextField(t *testing.T) {
	runtime := startUIFixture(t)
	invokeFixtureVoid(t, runtime, "UIMIDlet", "showBuffer")
	owner := runtime.currentDisplayable
	field := newXTextField(t, runtime, owner, "ab", 6, 0)
	setXTextFieldFocusForTest(t, runtime, field, true)

	edit, err := runtime.TextInput(context.Background())
	if err != nil {
		t.Fatalf("TextInput() error = %v", err)
	}
	if edit.Text != "ab" || edit.MaxLength != 6 || edit.Multiline {
		t.Fatalf("TextInput() = %+v", edit)
	}
	if err := edit.Commit(context.Background(), "한글"); err != nil {
		t.Fatalf("Commit() error = %v", err)
	}
	if data, _ := nativeXTextField(field); string(data.text) != "한글" {
		t.Fatalf("XTextField text = %q", data.text)
	}

	stale, err := runtime.TextInput(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	replacement := newXTextField(t, runtime, owner, "next", 6, 0)
	setXTextFieldFocusForTest(t, runtime, replacement, true)
	if err := stale.Commit(context.Background(), "wrong field"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("Commit() after vendor focus change error = %v", err)
	}
	if data, _ := nativeXTextField(field); string(data.text) != "한글" {
		t.Fatalf("stale commit changed old XTextField to %q", data.text)
	}
	if fresh, err := runtime.TextInput(context.Background()); err != nil || fresh.Text != "next" {
		t.Fatalf("TextInput() after vendor focus change = %+v, %v", fresh, err)
	}
}

func TestHostTextInputConstraintMetadataAndSyntax(t *testing.T) {
	for _, probe := range []struct {
		name       string
		constraint int32
		mode       string
		valid      []string
		invalid    []string
	}{
		{name: "any", constraint: 0, mode: "text", valid: []string{"", "한글"}},
		{name: "email", constraint: 1, mode: "email", valid: []string{"name@example.invalid"}},
		{name: "numeric", constraint: 2, mode: "numeric", valid: []string{"", "0", "-12"}, invalid: []string{"-", "1.2", "１２"}},
		{name: "phone", constraint: 3, mode: "tel", valid: []string{"", "+82101234", "12#*"}, invalid: []string{"12-34", "phone"}},
		{name: "url", constraint: 4, mode: "url", valid: []string{"https://example.invalid/경로"}},
		{name: "decimal", constraint: 5, mode: "decimal", valid: []string{"", "-12", ".5", "1."}, invalid: []string{"-", ".", "1.2.3", "1e2"}},
	} {
		t.Run(probe.name, func(t *testing.T) {
			if mode := hostInputMode(probe.constraint); mode != probe.mode {
				t.Fatalf("hostInputMode(%d) = %q, want %q", probe.constraint, mode, probe.mode)
			}
			for _, text := range probe.valid {
				if !validHostText(text, 64, probe.constraint, false) {
					t.Errorf("validHostText(%q) = false", text)
				}
			}
			for _, text := range probe.invalid {
				if validHostText(text, 64, probe.constraint, false) {
					t.Errorf("validHostText(%q) = true", text)
				}
			}
		})
	}
	if hostInputMode(5|midpTextFieldPassword) != "decimal" {
		t.Fatal("PASSWORD modifier changed the base input mode")
	}
	if !validHostText("가", 1, 0, false) || validHostText("😀", 1, 0, false) || !validHostText("😀", 2, 0, false) {
		t.Fatal("maxSize did not count Java UTF-16 char units")
	}
}

// showFormForTest makes a Form of the given items current. Its selection is
// on the first item, where every Form starts.
func showFormForTest(t *testing.T, runtime *Runtime, items ...*jvm.Object) *jvm.Object {
	t.Helper()
	form, err := runtime.VM.NewObject(midp.FormClass, "(Ljava/lang/String;)V", jvm.ReferenceValue(runtime.VM.NewString("입력")))
	if err != nil {
		t.Fatalf("new Form error = %v", err)
	}
	for _, item := range items {
		if _, err := runtime.VM.InvokeVirtual(form, "append", "(Ljavax/microedition/lcdui/Item;)I", jvm.ReferenceValue(item)); err != nil {
			t.Fatalf("Form.append() error = %v", err)
		}
	}
	if _, err := runtime.VM.InvokeVirtual(runtime.display, "setCurrent", "(Ljavax/microedition/lcdui/Displayable;)V", jvm.ReferenceValue(form)); err != nil {
		t.Fatalf("setCurrent(Form) error = %v", err)
	}
	if err := runtime.RunPending(); err != nil {
		t.Fatalf("RunPending() error = %v", err)
	}
	return form
}

func newStringItemForTest(t *testing.T, runtime *Runtime, label, text string) *jvm.Object {
	t.Helper()
	item, err := runtime.VM.NewObject(midp.StringItemClass, "(Ljava/lang/String;Ljava/lang/String;)V",
		jvm.ReferenceValue(runtime.VM.NewString(label)), jvm.ReferenceValue(runtime.VM.NewString(text)))
	if err != nil {
		t.Fatalf("new StringItem error = %v", err)
	}
	return item
}

func newTextFieldForTest(t *testing.T, runtime *Runtime, label, text string, maxSize, constraints int32) *jvm.Object {
	t.Helper()
	field, err := runtime.VM.NewObject(midp.TextFieldClass, "(Ljava/lang/String;Ljava/lang/String;II)V",
		jvm.ReferenceValue(runtime.VM.NewString(label)), jvm.ReferenceValue(runtime.VM.NewString(text)),
		jvm.IntValue(maxSize), jvm.IntValue(constraints))
	if err != nil {
		t.Fatalf("new TextField error = %v", err)
	}
	return field
}

func textFieldStringForTest(t *testing.T, runtime *Runtime, field *jvm.Object) string {
	t.Helper()
	value, err := runtime.VM.InvokeVirtual(field, "getString", "()Ljava/lang/String;")
	if err != nil {
		t.Fatalf("TextField.getString() error = %v", err)
	}
	object, err := value.Reference()
	if err != nil || object == nil {
		t.Fatalf("TextField.getString() = %v, %v", object, err)
	}
	text, ok := object.Native.(string)
	if !ok {
		t.Fatal("TextField.getString() did not return a String")
	}
	return text
}

func newXTextField(t *testing.T, runtime *Runtime, owner *jvm.Object, text string, maxSize, constraints int32) *jvm.Object {
	t.Helper()
	field, err := runtime.VM.NewObject(skvm.XTextFieldClass,
		"(Ljava/lang/String;IILjavax/microedition/lcdui/Canvas;)V",
		jvm.ReferenceValue(runtime.VM.NewString(text)), jvm.IntValue(maxSize), jvm.IntValue(constraints), jvm.ReferenceValue(owner))
	if err != nil {
		t.Fatalf("new XTextField error = %v", err)
	}
	return field
}

func setXTextFieldFocusForTest(t *testing.T, runtime *Runtime, field *jvm.Object, focused bool) {
	t.Helper()
	value := int32(0)
	if focused {
		value = 1
	}
	if _, err := runtime.VM.InvokeVirtual(field, "setFocus", "(Z)V", jvm.IntValue(value)); err != nil {
		t.Fatalf("setFocus(%t) error = %v", focused, err)
	}
}

func setCurrentMenuOpenForTest(t *testing.T, runtime *Runtime, open bool) {
	t.Helper()
	runtime.displayMu.RLock()
	current := runtime.currentDisplayable
	runtime.displayMu.RUnlock()
	state := runtime.lcdui()
	state.mu.Lock()
	defer state.mu.Unlock()
	display := state.displayables[current]
	if display == nil {
		t.Fatal("current Displayable has no LCDUI state")
	}
	display.menuOpen = open
}

func TestSKTRestoredSnapshots(t *testing.T) {
	for _, change := range []string{"text", "screen", "constraint", "menu", "limit"} {
		t.Run(change, func(t *testing.T) {
			r := startUIFixture(t)
			invokeFixtureVoid(t, r, "UIMIDlet", "showTextBox")
			box := r.currentDisplayable
			edit, err := r.TextInput(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			invoke := func(name, descriptor string, v jvm.Value) {
				t.Helper()
				if _, err := r.VM.InvokeVirtual(box, name, descriptor, v); err != nil {
					t.Fatal(err)
				}
			}
			switch change {
			case "text":
				for _, v := range []string{"guest edit", edit.Text} {
					invoke("setString", "(Ljava/lang/String;)V", jvm.ReferenceValue(r.VM.NewString(v)))
				}
			case "screen":
				invokeFixtureVoid(t, r, "UIMIDlet", "showForm")
				invokeFixtureVoid(t, r, "UIMIDlet", "showTextBox")
			case "constraint":
				invoke("setConstraints", "(I)V", jvm.IntValue(2))
				invoke("setConstraints", "(I)V", jvm.IntValue(0))
			case "limit":
				invoke("setMaxSize", "(I)I", jvm.IntValue(int32(edit.MaxLength+1)))
				invoke("setMaxSize", "(I)I", jvm.IntValue(int32(edit.MaxLength)))
			case "menu":
				data := r.displayableState(box)
				data.commands = make([]*jvm.Object, 3)
				if err := r.deliverScreenKey(box, KeyPressed, KeyCodeSoft2); err != nil {
					t.Fatal(err)
				}
				if !data.menuOpen {
					t.Fatal("command menu did not open")
				}
				if err := r.deliverScreenKey(box, KeyPressed, KeyCodeSoft2); err != nil {
					t.Fatal(err)
				}
			}
			if err := edit.Commit(t.Context(), "host edit"); !errors.Is(err, backend.ErrTextInputChanged) {
				t.Fatalf("restored %s accepted stale edit: %v", change, err)
			}
			fresh, err := r.TextInput(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if err := fresh.Commit(t.Context(), "fresh"); err != nil {
				t.Fatalf("fresh edit failed: %v", err)
			}
		})
	}
}

func TestSKTFormRestoredTargetRejectsOldEdit(t *testing.T) {
	for _, change := range []string{"selection", "text", "membership"} {
		t.Run(change, func(t *testing.T) {
			r := startUIFixture(t)
			invokeFixtureVoid(t, r, "UIMIDlet", "showForm")
			pressKey(t, r, KeyCodeDown)
			pressKey(t, r, KeyCodeDown)
			form := r.currentDisplayable
			data := r.screenState(form, screenForm)
			index := data.selection
			field := data.items[index]
			edit, err := r.TextInput(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "selection":
				pressKey(t, r, KeyCodeUp)
				pressKey(t, r, KeyCodeDown)
			case "text":
				for _, value := range []string{"guest", edit.Text} {
					if _, err := r.VM.InvokeVirtual(field, "setString", "(Ljava/lang/String;)V", jvm.ReferenceValue(r.VM.NewString(value))); err != nil {
						t.Fatal(err)
					}
				}
			case "membership":
				if _, err := r.VM.InvokeVirtual(form, "delete", "(I)V", jvm.IntValue(int32(index))); err != nil {
					t.Fatal(err)
				}
				if _, err := r.VM.InvokeVirtual(form, "insert", "(ILjavax/microedition/lcdui/Item;)V", jvm.IntValue(int32(index)), jvm.ReferenceValue(field)); err != nil {
					t.Fatal(err)
				}
				pressKey(t, r, KeyCodeDown)
			}
			if err := edit.Commit(t.Context(), "stale"); !errors.Is(err, backend.ErrTextInputChanged) {
				t.Fatalf("restored %s accepted stale edit: %v", change, err)
			}
			fresh, err := r.TextInput(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if err := fresh.Commit(t.Context(), "fresh"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSKTXTextFieldRestoredTargetRejectsOldEdit(t *testing.T) {
	for _, change := range []string{"focus", "text", "limit"} {
		t.Run(change, func(t *testing.T) {
			r := startUIFixture(t)
			invokeFixtureVoid(t, r, "UIMIDlet", "showBuffer")
			field := newXTextField(t, r, r.currentDisplayable, "ab", 6, 0)
			setXTextFieldFocusForTest(t, r, field, true)
			edit, err := r.TextInput(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "focus":
				other := newXTextField(t, r, r.currentDisplayable, "other", 6, 0)
				setXTextFieldFocusForTest(t, r, other, true)
				setXTextFieldFocusForTest(t, r, field, true)
			case "text":
				for _, text := range []string{"guest", "ab"} {
					if _, err := r.setXTextFieldText(r.VM, []jvm.Value{jvm.ReferenceValue(field), jvm.ReferenceValue(r.VM.NewString(text))}); err != nil {
						t.Fatal(err)
					}
				}
			case "limit":
				for _, limit := range []int32{7, 6} {
					if _, err := r.setXTextFieldMaxSize(r.VM, []jvm.Value{jvm.ReferenceValue(field), jvm.IntValue(limit)}); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := edit.Commit(t.Context(), "stale"); !errors.Is(err, backend.ErrTextInputChanged) {
				t.Fatalf("restored %s accepted stale edit: %v", change, err)
			}
			fresh, err := r.TextInput(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if err := fresh.Commit(t.Context(), "fresh"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSKTAppendStopsOnCallbackChange(t *testing.T) {
	for _, change := range []string{"detach", "restore", "screen", "cancel", "last-character", "insert error", "repaint error"} {
		t.Run(change, func(t *testing.T) {
			r := startUIFixture(t)
			component := &jvm.Object{ClassName: "test/ChangingTextComponent", Fields: map[string]jvm.Value{}}
			handler := &jvm.Object{ClassName: skvm.TextComponentHandlerClass}
			inserted := 0
			attach := func(target *jvm.Object) {
				t.Helper()
				if _, err := r.setTextComponent(r.VM, []jvm.Value{jvm.ReferenceValue(handler), jvm.ReferenceValue(target)}); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			for _, name := range []string{"size", "getCaretPosition", "getMaxSize", "getConstraints"} {
				if err := r.VM.RegisterNative(component.ClassName, name, "()I", func(*jvm.VM, []jvm.Value) (jvm.Value, error) {
					switch name {
					case "size", "getCaretPosition":
						return jvm.IntValue(int32(inserted)), nil
					case "getMaxSize":
						return jvm.IntValue(16), nil
					}
					return jvm.IntValue(0), nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			callbackErr := errors.New("guest callback failed")
			if err := r.VM.RegisterNative(component.ClassName, "repaint", "()V", func(*jvm.VM, []jvm.Value) (jvm.Value, error) {
				if change == "repaint error" {
					return jvm.VoidValue(), callbackErr
				}
				return jvm.VoidValue(), nil
			}); err != nil {
				t.Fatal(err)
			}
			stop := 1
			if change == "last-character" || change == "repaint error" {
				stop = 3
			}
			if err := r.VM.RegisterNative(component.ClassName, "insert", "(C)V", func(*jvm.VM, []jvm.Value) (jvm.Value, error) {
				inserted++
				if inserted == stop {
					switch change {
					case "detach", "last-character":
						attach(nil)
					case "restore":
						attach(nil)
						attach(component)
					case "screen":
						if _, err := r.VM.InvokeStatic("UIMIDlet", "showTextBox", "()V"); err != nil {
							return jvm.VoidValue(), err
						}
					case "cancel":
						cancel()
					case "insert error":
						return jvm.VoidValue(), callbackErr
					}
				}
				return jvm.VoidValue(), nil
			}); err != nil {
				t.Fatal(err)
			}
			attach(component)
			edit, err := r.TextInput(ctx)
			if err != nil {
				t.Fatal(err)
			}
			err = edit.Commit(ctx, "abc")
			wantErr := backend.ErrTextInputChanged
			if change == "cancel" {
				wantErr = context.Canceled
			}
			if inserted != stop || !errors.Is(err, wantErr) {
				t.Fatalf("delivery continued after %s: inserted=%d err=%v", change, inserted, err)
			}
			if (change == "insert error" || change == "repaint error") && !errors.Is(err, callbackErr) {
				t.Fatalf("lost guest error: %v", err)
			}
			if err := edit.Commit(t.Context(), "abc"); !errors.Is(err, backend.ErrTextInputChanged) || inserted != stop {
				t.Fatalf("consumed snapshot could be reused: inserted=%d err=%v", inserted, err)
			}
		})
	}
}

func TestSKTHostThenKeypadLimit(t *testing.T) {
	for _, route := range []string{"TextBox", "XTextField"} {
		t.Run(route, func(t *testing.T) {
			r := startUIFixture(t)
			var field *jvm.Object
			if route == "TextBox" {
				invokeFixtureVoid(t, r, "UIMIDlet", "showTextBox")
				field = r.currentDisplayable
				if _, err := r.VM.InvokeVirtual(field, "setMaxSize", "(I)I", jvm.IntValue(4)); err != nil {
					t.Fatal(err)
				}
			} else {
				invokeFixtureVoid(t, r, "UIMIDlet", "showBuffer")
				field = newXTextField(t, r, r.currentDisplayable, "", 4, 0)
				setXTextFieldFocusForTest(t, r, field, true)
			}
			key := func(ch rune) {
				t.Helper()
				if route == "TextBox" {
					if err := r.deliverScreenKey(field, KeyPressed, int32(ch)); err != nil {
						t.Fatal(err)
					}
				} else if _, err := r.xTextFieldKeyPressed(r.VM, []jvm.Value{jvm.ReferenceValue(field), jvm.IntValue(int32(ch))}); err != nil {
					t.Fatal(err)
				}
			}
			value := func() string {
				if route == "TextBox" {
					return fixtureString(t, r, "UIMIDlet", "typedText")
				}
				data, _ := nativeXTextField(field)
				return string(data.text)
			}
			edit, err := r.TextInput(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if err := edit.Commit(t.Context(), "AB\U0001F642"); !errors.Is(err, backend.ErrInvalidTextInput) {
				t.Fatalf("a commit the handset's encoding cannot hold: %v", err)
			}
			if err := edit.Commit(t.Context(), "ABCD"); err != nil {
				t.Fatal(err)
			}
			key('2')
			if text := value(); text != "ABCD" {
				t.Fatalf("keypad changed a full field: %q", text)
			}
			key('#')
			key('2')
			if text := value(); text != "ABCa" {
				t.Fatalf("delete then insert: %q", text)
			}
		})
	}
}

// The keypad types what a TextBox's constraint allows: digits in a NUMERIC
// box rather than the letters on the key, and nothing in an UNEDITABLE one.
func TestKeypadHonoursTextBoxConstraints(t *testing.T) {
	runtime := startUIFixture(t)
	invokeFixtureVoid(t, runtime, "UIMIDlet", "showTextBox")
	box := fixtureStatic(t, runtime, "textBox", "Ljavax/microedition/lcdui/TextBox;")
	invokeObjectVoid(t, runtime, box, "setString", "(Ljava/lang/String;)V", jvm.ReferenceValue(runtime.VM.NewString("")))
	invokeObjectVoid(t, runtime, box, "setConstraints", "(I)V", jvm.IntValue(2))

	pressKey(t, runtime, '2')
	pressKey(t, runtime, '2')
	pressKey(t, runtime, '5')
	if text := fixtureString(t, runtime, "UIMIDlet", "typedText"); text != "225" {
		t.Fatalf("NUMERIC typedText() = %q, want %q", text, "225")
	}

	invokeObjectVoid(t, runtime, box, "setConstraints", "(I)V", jvm.IntValue(textFieldUneditable))
	pressKey(t, runtime, '7')
	pressKey(t, runtime, '#')
	if text := fixtureString(t, runtime, "UIMIDlet", "typedText"); text != "225" {
		t.Fatalf("UNEDITABLE typedText() = %q, want it unchanged", text)
	}
}

// The vendor XTextField's keypad follows the constraint its constructor
// states, as a TextBox does: a numeric field types the digit on the key even
// after the mode key, and an UNEDITABLE one takes no edit and no caret move.
func TestKeypadHonoursXTextFieldConstraints(t *testing.T) {
	runtime := startUIFixture(t)
	invokeFixtureVoid(t, runtime, "UIMIDlet", "showBuffer")
	owner := runtime.currentDisplayable
	press := func(field *jvm.Object, keys ...int32) string {
		t.Helper()
		for _, key := range keys {
			if _, err := runtime.VM.InvokeVirtual(field, "keyPressed", "(I)V", jvm.IntValue(key)); err != nil {
				t.Fatalf("keyPressed(%d) error = %v", key, err)
			}
		}
		data, _ := nativeXTextField(field)
		runtime.textMu.Lock()
		defer runtime.textMu.Unlock()
		return string(data.text)
	}

	for _, constraint := range []int32{textFieldNumeric, textFieldPhoneNumber, textFieldDecimal, textFieldNumeric | midpTextFieldPassword} {
		field := newXTextField(t, runtime, owner, "", 8, constraint)
		if text := press(field, '2', '2', '5', '*', '3'); text != "2253" {
			t.Fatalf("constraint %#x typed %q, want %q", constraint, text, "2253")
		}
	}

	field := newXTextField(t, runtime, owner, "ro", 8, textFieldUneditable)
	if text := press(field, '7', '#', KeyCodeClear, KeyCodeLeft, '2'); text != "ro" {
		t.Fatalf("UNEDITABLE field typed %q, want it unchanged", text)
	}
	if data, _ := nativeXTextField(field); data.textRevision != 0 {
		t.Fatalf("UNEDITABLE field revision = %d, want no edit recorded", data.textRevision)
	}

	// A field with no constraint still types letters.
	field = newXTextField(t, runtime, owner, "", 8, 0)
	if text := press(field, '2'); text != "a" {
		t.Fatalf("ANY field typed %q, want %q", text, "a")
	}
}

// The keypad holds a numeric field in digit mode, the handset's digit mode,
// so a minus sign and a decimal point come from the page's text input, which
// takes them where the constraint allows them.
func TestPageTextTypesTheSignAndPointANumericXTextFieldTakes(t *testing.T) {
	runtime := startUIFixture(t)
	invokeFixtureVoid(t, runtime, "UIMIDlet", "showBuffer")
	owner := runtime.currentDisplayable
	for _, entry := range []struct {
		constraint int32
		text       string
	}{
		{textFieldNumeric, "-3"},
		{textFieldDecimal, "1.5"},
		{textFieldDecimal, "-0.25"},
	} {
		field := newXTextField(t, runtime, owner, "", 8, entry.constraint)
		setXTextFieldFocusForTest(t, runtime, field, true)
		edit, err := runtime.TextInput(context.Background())
		if err != nil {
			t.Fatalf("constraint %#x: TextInput() error = %v", entry.constraint, err)
		}
		if err := edit.Commit(context.Background(), entry.text); err != nil {
			t.Fatalf("constraint %#x: Commit(%q) error = %v", entry.constraint, entry.text, err)
		}
		if data, _ := nativeXTextField(field); string(data.text) != entry.text {
			t.Fatalf("constraint %#x: field holds %q after the page typed %q", entry.constraint, data.text, entry.text)
		}
		setXTextFieldFocusForTest(t, runtime, field, false)
	}
}
