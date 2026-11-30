package ktf

import (
	"fmt"
	"slices"

	"github.com/movingwoo/wfeature/internal/jvm"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
)

// com/ktf/kfc is the vendor widget toolkit. Runtime classes preserve its
// callable methods and component data, but do not draw a complete widget UI.
// A settings name editor uses GForm.show rather than a synchronous modal call.
// The bounded non-modal path exposes its sole listened GTextField to Host text
// input and leaves acceptance and dismissal to the guest; when that finds no
// field, the form's contents as they stand decide (relaxedVendorTextInput).
// doModal still returns immediately without presenting a dialog. See docs/native-text-input.md#lifecycle-widget-input-lifecycle-follow-up.
const (
	runtimeGFormClass          = "com/ktf/kfc/GForm"
	runtimeGMenubarFormClass   = "com/ktf/kfc/GMenubarForm"
	runtimeGMsgBoxClass        = "com/ktf/kfc/GMsgBox"
	runtimeGTextFieldClass     = "com/ktf/kfc/GTextField"
	runtimeGTextListenerClass  = "com/ktf/kfc/GTextListener"
	runtimeChoiceTextClass     = "com/ktf/kfc/ChoiceText"
	runtimeGFormComponentClass = "com/ktf/kfc/GFormComponent"
	runtimeDMInfoClass         = "wec/DMInfo"

	// componentShownField records explicit show and hide calls. The unsupported
	// synchronous doModal path does not change it.
	componentShownField = "shown:Z"
)

// runtimeGFormClassDefinition publishes the form and the two classes built on
// it. A form is a shell: a window with children, which is what
// `ShellComponent` already is here.
func runtimeGFormClassDefinition(class, super string) runtimeJavaClass {
	return runtimeJavaClass{
		name:        class,
		superName:   super,
		accessFlags: 0x0021,
		methods: []runtimeJavaMethod{
			{class: class, name: "<init>", descriptor: "(IIII)V", accessFlags: 0x0001, implementation: runtimeGFormConstructor},
			{class: class, name: "<init>", descriptor: "(Lorg/kwis/msp/lcdui/Display;IIII)V", accessFlags: 0x0001, implementation: runtimeGFormConstructor},
			{class: class, name: "<init>", descriptor: "(Lorg/kwis/msp/lcdui/Display;IIIIZ)V", accessFlags: 0x0001, implementation: runtimeGFormConstructor},
			// doModal shows the form and waits for it to be dismissed. There
			// is nothing to show and nobody to dismiss it, so it closes at
			// once and answers zero — which is what a dialog closed without a
			// choice answers.
			{class: class, name: "doModal", descriptor: "()I", accessFlags: 0x0001, implementation: runtimeGFormDoModal},
			{class: class, name: "show", descriptor: "()V", accessFlags: 0x0001, implementation: runtimeGFormShow},
			{class: class, name: "hide", descriptor: "()V", accessFlags: 0x0001, implementation: runtimeGFormHide},
			{class: class, name: "isShown", descriptor: "()Z", accessFlags: 0x0001, implementation: runtimeCardIntField(componentShownField, 0)},
			{class: class, name: "showNotify", descriptor: "(Z)V", accessFlags: 0x0001, implementation: runtimeComponentNoop},
			{class: class, name: "layout", descriptor: "()V", accessFlags: 0x0001, implementation: runtimeComponentNoop},
			{class: class, name: "move", descriptor: "(II)V", accessFlags: 0x0001, implementation: runtimeComponentNoop},
			{class: class, name: "resize", descriptor: "(II)V", accessFlags: 0x0001, implementation: runtimeComponentNoop},
			{class: class, name: "setTransparent", descriptor: "(Z)V", accessFlags: 0x0001, implementation: runtimeComponentNoop},
			{class: class, name: "setPluginLayer", descriptor: "(II)V", accessFlags: 0x0001, implementation: runtimeComponentNoop},
			{class: class, name: "getPluginPosition", descriptor: "(I)I", accessFlags: 0x0001, implementation: runtimeComponentZero},
		},
	}
}

// runtimeGTextFieldClassDefinition is the field itself. It is a text component
// of the same kind the lwc classes publish, so the text it holds and the limit
// it was given live in the same two fields and read back through the same
// helpers.
func runtimeGTextFieldClassDefinition() runtimeJavaClass {
	const class = runtimeGTextFieldClass
	return runtimeJavaClass{
		name:        class,
		superName:   runtimeTextFieldComponentClass,
		accessFlags: 0x0021,
		methods: []runtimeJavaMethod{
			{class: class, name: "<init>", descriptor: "(Lcom/ktf/kfc/GMenubarForm;Ljava/lang/String;I)V", accessFlags: 0x0001, implementation: runtimeGTextFieldConstructor},
			{class: class, name: "<init>", descriptor: "(Lorg/kwis/msp/lwc/Component;Ljava/lang/String;IIIII)V", accessFlags: 0x0001, implementation: runtimeGTextFieldConstructor},
			{class: class, name: "setString", descriptor: "(Ljava/lang/String;)V", accessFlags: 0x0001, implementation: runtimeGTextFieldSetString},
			{class: class, name: "getString", descriptor: "()Ljava/lang/String;", accessFlags: 0x0001, implementation: runtimeTextComponentGetString},
			{class: class, name: "setMaxLength", descriptor: "(I)V", accessFlags: 0x0001, implementation: runtimeTextComponentSetMaxLength},
			{class: class, name: "getGTextListener", descriptor: "()Lcom/ktf/kfc/GTextListener;", accessFlags: 0x0001, implementation: runtimeGTextFieldListener},
			{class: class, name: "setGTextListener", descriptor: "(Lcom/ktf/kfc/GTextListener;)V", accessFlags: 0x0001, implementation: runtimeComponentSetField("GTextField.setGTextListener", componentTextListenerField)},
			{class: class, name: "showNotify", descriptor: "(Z)V", accessFlags: 0x0001, implementation: runtimeComponentNoop},
			{class: class, name: "move", descriptor: "(II)V", accessFlags: 0x0001, implementation: runtimeComponentNoop},
			{class: class, name: "resize", descriptor: "(II)V", accessFlags: 0x0001, implementation: runtimeComponentNoop},
		},
	}
}

// runtimeGTextListenerClassDefinition is what a field hands back for its
// listener. It is a class rather than an interface here because a title
// operates it directly — it sets the input modes the field should offer
// before the field is ever shown — so the object has to answer those calls
// rather than only exist to be implemented.
func runtimeGTextListenerClassDefinition() runtimeJavaClass {
	const class = runtimeGTextListenerClass
	return runtimeJavaClass{
		name:        class,
		superName:   "java/lang/Object",
		accessFlags: 0x0021,
		methods: []runtimeJavaMethod{
			{class: class, name: "<init>", descriptor: "()V", accessFlags: 0x0001, implementation: runtimeComponentNoop},
			// The input modes a field offers — Hangul, alphabet, digits — as
			// the identifiers the input-method table uses. There is no
			// composing overlay to offer them in, so they are kept and not
			// acted on.
			{class: class, name: "setIMEModes", descriptor: "([I)V", accessFlags: 0x0001, implementation: runtimeComponentSetField("GTextListener.setIMEModes", componentIMEModesField)},
			{class: class, name: "textChanged", descriptor: "(Lcom/ktf/kfc/GTextField;)V", accessFlags: 0x0001, implementation: runtimeComponentNoop},
		},
	}
}

// runtimeGFormComponentClassDefinition is the toolkit's form as a component: a
// shell a title fills with widgets and hangs off its own card. It is the shell
// the lwc classes already publish, plus the one call the vendor added — a child
// with the rectangle it goes in, which the lwc form makes a title compute for
// itself.
func runtimeGFormComponentClassDefinition() runtimeJavaClass {
	const class = runtimeGFormComponentClass
	return runtimeJavaClass{
		name:        class,
		superName:   runtimeShellComponentClass,
		accessFlags: 0x0021,
		methods: []runtimeJavaMethod{
			{class: class, name: "<init>", descriptor: "()V", accessFlags: 0x0001, implementation: runtimeComponentNoop},
			{class: class, name: "<init>", descriptor: "(IIII)V", accessFlags: 0x0001, implementation: runtimeGFormConstructor},
			{class: class, name: "<init>", descriptor: "(Lorg/kwis/msp/lcdui/Display;IIII)V", accessFlags: 0x0001, implementation: runtimeGFormConstructor},
			{class: class, name: "addComponent", descriptor: "(Lorg/kwis/msp/lwc/Component;IIII)I", accessFlags: 0x0001, implementation: runtimeGFormAddComponent},
		},
	}
}

// The toolkit takes the child's rectangle when adding it to the form.
func runtimeGFormAddComponent(runtime *initializationRuntime, vm *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	if len(arguments) != 6 {
		return jvm.VoidValue(), fmt.Errorf("GFormComponent.addComponent expected receiver, child and four bounds, got %d arguments", len(arguments))
	}
	index, err := runtimeComponentAddComponent(runtime, vm, arguments[:2])
	if err == nil {
		child, _ := arguments[1].Reference()
		setComponentBounds(child, arguments[2:])
	}
	return index, err
}

// runtimeChoiceTextClassDefinition is the toolkit's list-of-strings widget: a
// component constructed from the choices it offers. A second local title puts
// one in a form beside the lwc components, holds it in a field of its own, and
// works it through the component calls the form already answers.
//
// A positioned form displays the selection and changes it with left and right.
func runtimeChoiceTextClassDefinition() runtimeJavaClass {
	const class = runtimeChoiceTextClass
	return runtimeJavaClass{
		name:        class,
		superName:   runtimeComponentClass,
		accessFlags: 0x0021,
		methods: []runtimeJavaMethod{
			{class: class, name: "<init>", descriptor: "([Ljava/lang/String;)V", accessFlags: 0x0001, implementation: runtimeChoiceTextConstructor},
			{class: class, name: "getSelectedIndex", descriptor: "()I", accessFlags: 0x0001, implementation: runtimeCardIntField(choiceTextSelectedField, 0)},
		},
	}
}

// choiceTextChoicesField is the array a choice list was constructed from, and
// choiceTextSelectedField is the entry a title is looking at.
const (
	choiceTextChoicesField                    = "choices:[Ljava/lang/String;"
	choiceTextSelectedField                   = "selected:I"
	componentKFCVisibilityRevisionField       = "kfcVisibilityRevision:J"
	componentKFCTextRevisionField             = "kfcTextRevision:J"
	runtimeKFCShownFormObject                 = "kfc:shown-form"
	runtimeKFCActiveFieldObject               = "kfc:active-field"
	componentKeyNotifyEvent             int32 = 3
)

func runtimeChoiceTextConstructor(_ *initializationRuntime, _ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	receiver, err := runtimeComponentReceiver("ChoiceText constructor", arguments, 2)
	if err != nil {
		return jvm.VoidValue(), err
	}
	receiver.Fields[choiceTextChoicesField] = arguments[1]
	receiver.Fields[choiceTextSelectedField] = jvm.IntValue(0)
	return jvm.VoidValue(), nil
}

// componentIMEModesField is the mode list a listener was given.
const componentIMEModesField = "imeModes:[I"

// componentTextListenerField is the text-change listener a field was given,
// handed back by getGTextListener. Host whole-string editing does not synthesize
// its delta callback.
const componentTextListenerField = "listener:Lcom/ktf/kfc/GTextListener;"

// runtimeKFCReceiver takes the receiver of a constructor whose argument count
// varies with the overload, which is every form constructor here: the three
// take four, five and six arguments for the same object.
func runtimeKFCReceiver(method string, arguments []jvm.Value) (*jvm.Object, error) {
	if len(arguments) == 0 {
		return nil, fmt.Errorf("%s expected a receiver", method)
	}
	receiver, err := arguments[0].Reference()
	if err != nil {
		return nil, err
	}
	if receiver == nil {
		return nil, fmt.Errorf("%s receiver is null", method)
	}
	if receiver.Fields == nil {
		receiver.Fields = make(map[string]jvm.Value)
	}
	return receiver, nil
}

func runtimeGFormConstructor(_ *initializationRuntime, _ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	receiver, err := runtimeKFCReceiver("GForm constructor", arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	switch len(arguments) {
	case 5: // x, y, width, height
		setComponentBounds(receiver, arguments[1:5])
	case 6, 7: // Display, x, y, width, height, optional flag
		setComponentBounds(receiver, arguments[2:6])
	}
	receiver.Fields[componentShownField] = jvm.IntValue(0)
	return jvm.VoidValue(), nil
}

// A shown non-modal form can own its visibility and key handling, or install
// an event listener on its text field. Both run in the guest.
func runtimeGFormShow(runtime *initializationRuntime, _ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	receiver, err := runtimeComponentReceiver("GForm.show", arguments, 1)
	if err != nil {
		return jvm.VoidValue(), err
	}
	shown := componentShown(receiver)
	receiver.Fields[componentShownField] = jvm.IntValue(1)
	runtimeComponentIncrementRevision(receiver, componentKFCVisibilityRevisionField)
	runtime.runtimeObjects[runtimeKFCShownFormObject] = receiver
	runtime.runtimeObjects[runtimeKFCActiveFieldObject] = runtime.uniqueVendorTextField(receiver)
	if !shown && runtime.vendorFormOverrides(receiver, "showNotify", "(Z)V") {
		return jvm.VoidValue(), runtime.invokeShowNotify(receiver, true)
	}
	return jvm.VoidValue(), nil
}

func runtimeGFormHide(runtime *initializationRuntime, _ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	receiver, err := runtimeComponentReceiver("GForm.hide", arguments, 1)
	if err != nil {
		return jvm.VoidValue(), err
	}
	shown := componentShown(receiver)
	receiver.Fields[componentShownField] = jvm.IntValue(0)
	runtimeComponentIncrementRevision(receiver, componentKFCVisibilityRevisionField)
	runtime.clearActiveVendorForm(receiver)
	if shown && runtime.vendorFormOverrides(receiver, "showNotify", "(Z)V") {
		return jvm.VoidValue(), runtime.invokeShowNotify(receiver, false)
	}
	return jvm.VoidValue(), nil
}

// Runtime-supplied platform methods have a native body. Only an override in
// the application's class hierarchy gives a form its own event handling.
func (runtime *initializationRuntime) vendorFormOverrides(form *jvm.Object, name, descriptor string) bool {
	class, ok := runtime.client.vm.AOTClass(form.ClassName)
	if !ok {
		return false
	}
	method, found, err := runtime.client.vm.FindAOTMethod(class.Address, name, descriptor)
	return err == nil && found && method.Body != 0 && method.NativeBody == 0
}

func (runtime *initializationRuntime) clearActiveVendorForm(form *jvm.Object) {
	if runtime.runtimeObjects[runtimeKFCShownFormObject] != form {
		return
	}
	delete(runtime.runtimeObjects, runtimeKFCShownFormObject)
	delete(runtime.runtimeObjects, runtimeKFCActiveFieldObject)
}

func (runtime *initializationRuntime) uniqueVendorTextField(form *jvm.Object) *jvm.Object {
	var field *jvm.Object
	several := false
	runtime.eachVendorTextField(form, func(child *jvm.Object, listened bool) bool {
		if !listened {
			return true
		}
		if field != nil {
			field, several = nil, true
			return false
		}
		field = child
		return true
	})
	if several {
		return nil
	}
	return field
}

// eachVendorTextField hands visit each GTextField a form holds directly, in
// order, and whether a listener for its events is set, until visit answers
// false. It is the one reading of which children are vendor fields, for the
// rule a form is shown under and for the relaxed one alike.
func (runtime *initializationRuntime) eachVendorTextField(form *jvm.Object, visit func(field *jvm.Object, listened bool) bool) {
	for _, child := range runtimeComponentChildren(form) {
		if child == nil {
			continue
		}
		vendor, err := runtime.client.vm.IsSubclassOf(child.ClassName, runtimeGTextFieldClass)
		if err != nil || !vendor {
			continue
		}
		state, ok := runtimeComponentEventListenerState(child)
		if !visit(child, ok && state.listener != nil) {
			return
		}
	}
}

// A vendor form may delegate its work area to one embedded GFormComponent.
// Its sole field has a definite owner all the way to the shown outer form.
func (runtime *initializationRuntime) nestedVendorTextField(form *jvm.Object) (*jvm.Object, []lwcTextAncestor) {
	children := runtimeComponentChildren(form)
	if len(children) != 1 || children[0] == nil || children[0].ClassName != runtimeGFormComponentClass {
		return nil, nil
	}
	fields := runtimeComponentChildren(children[0])
	if len(fields) != 1 || fields[0] == nil || fields[0].ClassName != runtimeGTextFieldClass {
		return nil, nil
	}
	owners, visible := runtime.client.lwcTextOwnership(fields[0], true)
	if !visible || len(owners) != 3 || owners[1].object != children[0] || owners[2].object != form {
		return nil, nil
	}
	return fields[0], owners
}

// A form subclass handles its own commands and delegates the remaining
// events to its container. A registered listener gets the first chance to
// consume an event. The single embedded text field owns ordinary keypad edits.
func runtimeContainerProcessEvent(rt *initializationRuntime, vm *jvm.VM, args []jvm.Value) (jvm.Value, error) {
	form, err := runtimeComponentReceiver("ContainerComponent.processEvent", args, 5)
	if err != nil {
		return jvm.VoidValue(), err
	}
	kind, err := args[1].Int32()
	if err != nil {
		return jvm.VoidValue(), err
	}
	var field *jvm.Object
	var owners []lwcTextAncestor
	path := [3]*jvm.Object{form}
	visibility := form.Fields[componentKFCVisibilityRevisionField]
	if kind == componentKeyNotifyEvent && rt.runtimeObjects[runtimeKFCShownFormObject] == form && componentShown(form) {
		field, owners = rt.nestedVendorTextField(form)
		if field != nil {
			path[1], path[2] = owners[1].object, field
		}
	}
	for _, component := range path {
		if component == nil {
			break
		}
		event, ok := runtimeComponentEventListenerState(component)
		if !ok || event.listener == nil {
			continue
		}
		result, err := vm.InvokeVirtual(event.listener, "eventNotify", "(IIIILjava/lang/Object;)Z",
			args[1], args[2], args[3], args[4], jvm.ReferenceValue(event.data))
		if err != nil {
			return jvm.VoidValue(), err
		}
		consumed, err := result.Int32()
		if err != nil || consumed != 0 {
			return result, err
		}
		// A listener may remove the field, replace the group or reopen the form.
		// The same key must not continue into that new hierarchy.
		if field != nil {
			current, chain := rt.nestedVendorTextField(form)
			if rt.runtimeObjects[runtimeKFCShownFormObject] != form || form.Fields[componentKFCVisibilityRevisionField] != visibility ||
				current != field || !slices.Equal(chain, owners) {
				return jvm.IntValue(0), nil
			}
		}
	}
	if field == nil {
		return jvm.IntValue(0), nil
	}
	before := field.Fields[componentTextField]
	result, err := runtimeTextComponentKeyNotify(rt, vm, []jvm.Value{jvm.ReferenceValue(field), args[2], args[3]})
	if err != nil {
		return jvm.VoidValue(), err
	}
	if field.Fields[componentTextField] != before {
		runtimeComponentIncrementRevision(field, componentKFCTextRevisionField)
		rt.RepaintPending = true
		rt.PostRepaintEvent()
	}
	// The keypad helper returns zero when it consumed the key.
	unhandled, err := result.Int32()
	return javaBooleanValue(unhandled == 0), err
}

// relaxedVendorTextInput is the vendor rule a Host snapshot falls back on once
// every route under its first rules found nothing. The field is read off the
// shown form as it stands, not as it stood when it was shown: a title that
// adds its field, or gives it a listener, after the show is still showing it.
// One listened field is the one; of several, the one the title gave focus is,
// and without that the form is ambiguous. A form whose fields have no listener
// is typed into at its only field, and with more than one it is ambiguous.
//
// Key events follow the shown form's guest override or the listener it held
// at show time. A Host commit updates the selected field directly.
func (runtime *initializationRuntime) relaxedVendorTextInput() (vendorTextInputState, bool) {
	if runtime == nil {
		return vendorTextInputState{}, false
	}
	form := runtime.runtimeObjects[runtimeKFCShownFormObject]
	if !componentShown(form) {
		return vendorTextInputState{}, false
	}
	var fields, listened []*jvm.Object
	runtime.eachVendorTextField(form, func(child *jvm.Object, isListened bool) bool {
		fields = append(fields, child)
		if isListened {
			listened = append(listened, child)
		}
		return true
	})
	var field *jvm.Object
	switch focus := runtime.runtimeObjects["lwc:focus"]; {
	case len(listened) == 1:
		field = listened[0]
	case len(listened) > 1 && focus != nil && slices.Contains(listened, focus):
		field = focus
	case len(listened) == 0 && len(fields) == 1:
		field = fields[0]
	}
	if field == nil {
		return vendorTextInputState{}, false
	}
	return vendorTextState(form, field, nil)
}

// The guest form processes keys itself when it overrides processEvent. A
// platform-managed form delegates to the listened field selected at show.
// Keep the matching release with the press across a hide or replacement.
func (runtime *initializationRuntime) dispatchKeyToVendorForm(eventType, key int32) (bool, error) {
	previous := runtime.kfcOwnedKeys[key]
	if eventType == wipicrt.KeyReleased {
		delete(runtime.kfcOwnedKeys, key)
	}
	if eventType != wipicrt.KeyPressed && previous.form == nil {
		return false, nil
	}
	form := runtime.runtimeObjects[runtimeKFCShownFormObject]
	if !componentShown(form) {
		return previous.form != nil, nil
	}
	owner := kfcKeyOwner{form: form, visibilityRevision: form.Fields[componentKFCVisibilityRevisionField]}
	if !runtime.vendorFormOverrides(form, "processEvent", "(IIII)Z") {
		state, ok := runtime.activeVendorTextInput()
		if !ok {
			return previous.form != nil, nil
		}
		owner.field, owner.childrenRevision, owner.event = state.field, state.childrenRevision, state.event
	}
	if eventType == wipicrt.KeyPressed {
		if runtime.kfcOwnedKeys == nil {
			runtime.kfcOwnedKeys = make(map[int32]kfcKeyOwner)
		}
		runtime.kfcOwnedKeys[key] = owner
	} else if owner.form != previous.form || owner.visibilityRevision != previous.visibilityRevision ||
		owner.field != previous.field || owner.childrenRevision != previous.childrenRevision || !sameRuntimeComponentEventState(owner.event, previous.event) {
		return true, nil
	}
	if owner.field == nil {
		_, err := runtime.client.vm.InvokeVirtual(form, "processEvent", "(IIII)Z", jvm.IntValue(componentKeyNotifyEvent), jvm.IntValue(eventType), jvm.IntValue(key), jvm.IntValue(0))
		if err != nil {
			return true, fmt.Errorf("dispatch KTF vendor form %s key: %w", form.ClassName, err)
		}
		return true, nil
	}
	_, err := runtime.client.vm.InvokeVirtual(owner.event.listener, "eventNotify", "(IIIILjava/lang/Object;)Z",
		jvm.IntValue(componentKeyNotifyEvent), jvm.IntValue(eventType), jvm.IntValue(key), jvm.IntValue(0), jvm.ReferenceValue(owner.event.data))
	if err != nil {
		return true, fmt.Errorf("notify KTF vendor text field listener %s: %w", owner.event.listener.ClassName, err)
	}
	return true, nil
}

type kfcKeyOwner struct {
	form               *jvm.Object
	visibilityRevision jvm.Value
	field              *jvm.Object
	childrenRevision   jvm.Value
	event              runtimeComponentEventState
}

func runtimeGFormDoModal(runtime *initializationRuntime, _ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	if _, err := runtimeComponentReceiver("GForm.doModal", arguments, 1); err != nil {
		return jvm.VoidValue(), err
	}
	runtime.CountDiagnostic("kfc doModal answered without a dialog")
	return jvm.IntValue(0), nil
}

func runtimeGTextFieldConstructor(_ *initializationRuntime, vm *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	receiver, err := runtimeKFCReceiver("GTextField constructor", arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	text := ""
	if len(arguments) > 2 {
		if object, refErr := arguments[2].Reference(); refErr == nil && object != nil {
			text, _ = jvm.StringText(object)
		}
	}
	receiver.Fields[componentTextField] = jvm.ReferenceValue(vm.NewString(text))
	receiver.Fields[componentMaxLengthField] = jvm.IntValue(0)
	attachInputMethodHandler(receiver, jvm.IntValue(0))
	setComponentCursor(receiver, len([]rune(text)))
	if len(arguments) > 3 {
		if length, intErr := arguments[3].Int32(); intErr == nil && length > 0 {
			receiver.Fields[componentMaxLengthField] = jvm.IntValue(length)
		}
	}
	return jvm.VoidValue(), nil
}

func runtimeGTextFieldSetString(_ *initializationRuntime, vm *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	receiver, err := runtimeComponentReceiver("GTextField.setString", arguments, 2)
	if err != nil {
		return jvm.VoidValue(), err
	}
	text := ""
	if object, refErr := arguments[1].Reference(); refErr == nil && object != nil {
		text, _ = jvm.StringText(object)
	}
	receiver.Fields[componentTextField] = jvm.ReferenceValue(vm.NewString(text))
	setComponentCursor(receiver, len([]rune(text)))
	runtimeComponentIncrementRevision(receiver, componentKFCTextRevisionField)
	return jvm.VoidValue(), nil
}

// runtimeGTextFieldListener answers the field's listener, building one the
// first time it is asked for. A field always has one on the handset — it is
// how the toolkit reports a change back — and a title that asks for it walks
// into it straight away, so answering null is how one ends up throwing its own
// NullPointerException inside its constructor.
func runtimeGTextFieldListener(runtime *initializationRuntime, vm *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	receiver, err := runtimeComponentReceiver("GTextField.getGTextListener", arguments, 1)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if value, ok := receiver.Fields[componentTextListenerField]; ok {
		if object, refErr := value.Reference(); refErr == nil && object != nil {
			return value, nil
		}
	}
	listener := jvm.ReferenceValue(&jvm.Object{ClassName: runtimeGTextListenerClass, Fields: map[string]jvm.Value{}})
	receiver.Fields[componentTextListenerField] = listener
	runtime.CountDiagnostic("kfc text listener created")
	return listener, nil
}

// runtimeDMInfoClassDefinition publishes the one vendor class outside
// `com/ktf/kfc` a local title asks for. It is not the title's own — the archive
// ships no class file for it and the module names it the way it names every
// other class the handset provides — and the only member the module links
// against is the static that answers the instance.
//
// **What it is for is not known and nothing here pretends to know.** The
// instance exists so the call the title makes has something to answer with; a
// member asked of it that is not here fails by name, which is the evidence the
// next round would need.
func runtimeDMInfoClassDefinition() runtimeJavaClass {
	const class = runtimeDMInfoClass
	return runtimeJavaClass{
		name:        class,
		superName:   "java/lang/Object",
		accessFlags: 0x0021,
		methods: []runtimeJavaMethod{
			{class: class, name: "<init>", descriptor: "()V", accessFlags: 0x0001, implementation: runtimeComponentNoop},
			{class: class, name: "getDMInfo", descriptor: "()Lwec/DMInfo;", accessFlags: 0x0009, implementation: runtimeDMInfoInstance},
			// The one thing the local title asks the instance is the handset's
			// MIN — its subscriber number. That is a number this platform
			// already has one answer for, the one `MC_knlGetSysProperty`
			// reports for `PHONENUMBER` and the one a certificate is sealed
			// with, so it is the answer here too: two calls that ask the
			// handset who it is must not disagree. See docs/network.md for
			// where the number comes from and what it costs.
			{class: class, name: "gethandsetMIN", descriptor: "()Ljava/lang/String;", accessFlags: 0x0001, implementation: runtimeDMInfoHandsetNumber},
		},
	}
}

// runtimeDMInfoInstance answers the one instance, built the first time it is
// asked for. A title compares what it got with what it got last time.
func runtimeDMInfoInstance(runtime *initializationRuntime, _ *jvm.VM, _ []jvm.Value) (jvm.Value, error) {
	instance := runtime.runtimeObjects[runtimeDMInfoClass]
	if instance == nil {
		instance = &jvm.Object{ClassName: runtimeDMInfoClass, Fields: make(map[string]jvm.Value)}
		runtime.runtimeObjects[runtimeDMInfoClass] = instance
	}
	return jvm.ReferenceValue(instance), nil
}

// runtimeDMInfoHandsetNumber answers the subscriber number, which is what a MIN
// is. It is the same number every other question about this handset's identity
// is answered with.
func runtimeDMInfoHandsetNumber(runtime *initializationRuntime, vm *jvm.VM, _ []jvm.Value) (jvm.Value, error) {
	return jvm.ReferenceValue(vm.NewString(runtime.client.SubscriberNumber)), nil
}
