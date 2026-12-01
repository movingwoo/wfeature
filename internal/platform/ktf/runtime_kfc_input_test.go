package ktf

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/jvm"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
)

func shownVendorTextField(t *testing.T, text string) (*Session, *jvm.Object, *jvm.Object, *jvm.Object) {
	t.Helper()
	client, runtime := newTestRuntime(t)
	form := newWidget(runtimeGFormClass)
	field := newWidget(runtimeGTextFieldClass)
	listener := newWidget("test/VendorFieldListener")
	if _, err := runtimeGFormConstructor(runtime, client.JVM(), []jvm.Value{jvm.ReferenceValue(form)}); err != nil {
		t.Fatal(err)
	}
	if _, err := runtimeGTextFieldConstructor(runtime, client.JVM(), []jvm.Value{
		jvm.ReferenceValue(field), jvm.ReferenceValue(nil), jvm.ReferenceValue(client.JVM().NewString(text)), jvm.IntValue(12),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := runtimeComponentSetEventListener(runtime, client.JVM(), []jvm.Value{
		jvm.ReferenceValue(field), jvm.ReferenceValue(listener), jvm.ReferenceValue(nil),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := runtimeComponentAddComponent(runtime, client.JVM(), []jvm.Value{
		jvm.ReferenceValue(form), jvm.ReferenceValue(field),
	}); err != nil {
		t.Fatal(err)
	}
	callVendorFormMethod(t, runtime, client.JVM(), form, "show")
	return &Session{Client: client}, form, field, listener
}

func callVendorFormMethod(t *testing.T, runtime *initializationRuntime, vm *jvm.VM, form *jvm.Object, name string) {
	t.Helper()
	definition := runtimeGFormClassDefinition(form.ClassName, runtimeShellComponentClass)
	for _, method := range definition.methods {
		if method.name == name && method.descriptor == "()V" {
			if _, err := method.implementation(runtime, vm, []jvm.Value{jvm.ReferenceValue(form)}); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("missing %s", name)
}

func TestShownVendorFormOffersItsUniqueListenedTextField(t *testing.T) {
	session, form, field, _ := shownVendorTextField(t, "old")
	input, err := session.TextInput(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if input.Text != "old" || input.MaxLength != 12 || input.Multiline || input.InputMode != "text" {
		t.Fatalf("TextInput() = %+v", input)
	}
	if err := input.Commit(context.Background(), "한글 이름"); err != nil {
		t.Fatal(err)
	}
	if got := runtimeComponentText(field); got != "한글 이름" {
		t.Fatalf("component text = %q, want complete Host composition", got)
	}
	if got := widgetInt(t, form, componentShownField); got != 1 {
		t.Fatalf("Host commit hid the guest form: shown = %d", got)
	}
}

func addVendorFormChild(t *testing.T, session *Session, form, child *jvm.Object) {
	t.Helper()
	if _, err := runtimeComponentAddComponent(session.Client.runtime, session.Client.JVM(), []jvm.Value{
		jvm.ReferenceValue(form), jvm.ReferenceValue(child),
	}); err != nil {
		t.Fatal(err)
	}
}

// Of several listened fields, or several fields with no listener, the form
// does not say which one the player is typing into.
func TestVendorFormDoesNotGuessAmongItsFields(t *testing.T) {
	for _, probe := range []struct {
		name   string
		mutate func(*testing.T, *Session, *jvm.Object, *jvm.Object)
	}{
		{
			name: "two listened fields",
			mutate: func(t *testing.T, session *Session, form, _ *jvm.Object) {
				other := newWidget(runtimeGTextFieldClass)
				other.Fields[componentEventListenerField] = jvm.ReferenceValue(newWidget("test/OtherListener"))
				addVendorFormChild(t, session, form, other)
			},
		},
		{
			name: "two unlistened fields",
			mutate: func(t *testing.T, session *Session, form, field *jvm.Object) {
				field.Fields[componentEventListenerField] = jvm.ReferenceValue(nil)
				addVendorFormChild(t, session, form, newWidget(runtimeGTextFieldClass))
			},
		},
	} {
		t.Run(probe.name, func(t *testing.T) {
			session, form, field, _ := shownVendorTextField(t, "old")
			probe.mutate(t, session, form, field)
			if _, err := session.TextInput(context.Background()); !errors.Is(err, backend.ErrNoTextInput) {
				t.Fatalf("TextInput() error = %v", err)
			}
		})
	}
}

// The form's fields are read as the form holds them when the Host asks: its
// only field is offered without a listener, a field added or given its
// listener after the show is offered, and of several listened fields the one
// the title focused is. The keypad still follows only the field the form was
// shown with, so presses keep reaching the card beneath.
func TestVendorFormOffersTheFieldItHoldsNow(t *testing.T) {
	for _, probe := range []struct {
		name   string
		mutate func(*testing.T, *Session, *jvm.Object, *jvm.Object) *jvm.Object
	}{
		{
			name: "listener removed",
			mutate: func(_ *testing.T, _ *Session, _, field *jvm.Object) *jvm.Object {
				field.Fields[componentEventListenerField] = jvm.ReferenceValue(nil)
				return field
			},
		},
		{
			name: "added after the show",
			mutate: func(t *testing.T, session *Session, form, field *jvm.Object) *jvm.Object {
				if _, err := runtimeComponentRemoveComponent(session.Client.runtime, session.Client.JVM(), []jvm.Value{
					jvm.ReferenceValue(form), jvm.ReferenceValue(field),
				}); err != nil {
					t.Fatal(err)
				}
				callVendorFormMethod(t, session.Client.runtime, session.Client.JVM(), form, "hide")
				callVendorFormMethod(t, session.Client.runtime, session.Client.JVM(), form, "show")
				addVendorFormChild(t, session, form, field)
				return field
			},
		},
		{
			name: "focused of two listened",
			mutate: func(t *testing.T, session *Session, form, _ *jvm.Object) *jvm.Object {
				other := newWidget(runtimeGTextFieldClass)
				other.Fields[componentEventListenerField] = jvm.ReferenceValue(newWidget("test/OtherListener"))
				addVendorFormChild(t, session, form, other)
				callShellInput(t, session, runtimeComponentSetFocus, other)
				return other
			},
		},
	} {
		t.Run(probe.name, func(t *testing.T) {
			session, form, field, _ := shownVendorTextField(t, "old")
			want := probe.mutate(t, session, form, field)
			if _, active := session.Client.runtime.activeVendorTextInput(); active {
				t.Fatal("the probe left the field the form was shown with active")
			}
			input, err := session.TextInput(context.Background())
			if err != nil {
				t.Fatalf("TextInput() error = %v", err)
			}
			if err := input.Commit(context.Background(), "새 이름"); err != nil || runtimeComponentText(want) != "새 이름" {
				t.Fatalf("commit: text=%q err=%v", runtimeComponentText(want), err)
			}
			cardEvents := 0
			if err := session.Client.JVM().RegisterNative("test/UnderlyingCard", "keyNotify", "(II)Z", func(_ *jvm.VM, _ []jvm.Value) (jvm.Value, error) {
				cardEvents++
				return jvm.IntValue(0), nil
			}); err != nil {
				t.Fatal(err)
			}
			session.Client.runtime.displayCards = append(session.Client.runtime.displayCards, newWidget("test/UnderlyingCard"))
			pressCardKey(t, session.Client.runtime, wipicrt.KeyFire)
			if cardEvents != 2 {
				t.Fatalf("card beneath the form received %d events, want press and release", cardEvents)
			}
		})
	}
}

func TestVendorFormSkipsANilChild(t *testing.T) {
	session, form, _, _ := shownVendorTextField(t, "old")
	form.Native = append([]*jvm.Object{nil}, runtimeComponentChildren(form)...)
	if _, err := session.TextInput(context.Background()); err != nil {
		t.Fatalf("TextInput with nil sibling: %v", err)
	}
}

func TestVendorTextInputRejectsHideRemovalAndReshow(t *testing.T) {
	for _, probe := range []struct {
		name   string
		mutate func(*testing.T, *Session, *jvm.Object, *jvm.Object)
	}{
		{
			name: "hide",
			mutate: func(t *testing.T, session *Session, form, _ *jvm.Object) {
				callVendorFormMethod(t, session.Client.runtime, session.Client.JVM(), form, "hide")
			},
		},
		{
			name: "remove",
			mutate: func(t *testing.T, session *Session, form, field *jvm.Object) {
				if _, err := runtimeComponentRemoveComponent(session.Client.runtime, session.Client.JVM(), []jvm.Value{
					jvm.ReferenceValue(form), jvm.ReferenceValue(field),
				}); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "remove and re-add",
			mutate: func(t *testing.T, session *Session, form, field *jvm.Object) {
				if _, err := runtimeComponentRemoveComponent(session.Client.runtime, session.Client.JVM(), []jvm.Value{
					jvm.ReferenceValue(form), jvm.ReferenceValue(field),
				}); err != nil {
					t.Fatal(err)
				}
				if _, err := runtimeComponentAddComponent(session.Client.runtime, session.Client.JVM(), []jvm.Value{
					jvm.ReferenceValue(form), jvm.ReferenceValue(field),
				}); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "listener remove and restore",
			mutate: func(t *testing.T, session *Session, _ *jvm.Object, field *jvm.Object) {
				listener := field.Fields[componentEventListenerField]
				data := field.Fields[componentEventDataField]
				for _, value := range []jvm.Value{jvm.ReferenceValue(nil), listener} {
					if _, err := runtimeComponentSetEventListener(session.Client.runtime, session.Client.JVM(), []jvm.Value{
						jvm.ReferenceValue(field), value, data,
					}); err != nil {
						t.Fatal(err)
					}
				}
			},
		},
		{
			name: "text change and restore",
			mutate: func(t *testing.T, session *Session, _ *jvm.Object, field *jvm.Object) {
				original := field.Fields[componentTextField]
				if _, err := runtimeGTextFieldSetString(session.Client.runtime, session.Client.JVM(), []jvm.Value{
					jvm.ReferenceValue(field), jvm.ReferenceValue(session.Client.JVM().NewString("changed")),
				}); err != nil {
					t.Fatal(err)
				}
				field.Fields[componentTextField] = original
			},
		},
		{
			name: "hide and reshow",
			mutate: func(t *testing.T, session *Session, form, _ *jvm.Object) {
				callVendorFormMethod(t, session.Client.runtime, session.Client.JVM(), form, "hide")
				callVendorFormMethod(t, session.Client.runtime, session.Client.JVM(), form, "show")
			},
		},
	} {
		t.Run(probe.name, func(t *testing.T) {
			session, form, field, _ := shownVendorTextField(t, "old")
			input, err := session.TextInput(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			probe.mutate(t, session, form, field)
			if err := input.Commit(context.Background(), "stale"); !errors.Is(err, backend.ErrTextInputChanged) {
				t.Fatalf("stale commit error = %v", err)
			}
			if got := runtimeComponentText(field); got != "old" {
				t.Fatalf("stale commit changed field to %q", got)
			}
		})
	}
}

func TestVendorFieldListenerAcceptsCommittedTextAndOwnsTrailingRelease(t *testing.T) {
	session, form, field, listener := shownVendorTextField(t, "old")
	runtime := session.Client.runtime
	accepted := ""
	var listenerEvents [][4]int32
	if err := session.Client.JVM().RegisterNative(listener.ClassName, "eventNotify", "(IIIILjava/lang/Object;)Z", func(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
		var event [4]int32
		for index := range event {
			value, err := arguments[index+1].Int32()
			if err != nil {
				return jvm.VoidValue(), err
			}
			event[index] = value
		}
		listenerEvents = append(listenerEvents, event)
		data, err := arguments[5].Reference()
		if err != nil {
			return jvm.VoidValue(), err
		}
		if data != nil {
			return jvm.VoidValue(), errors.New("event data is not null")
		}
		if event[2] == wipicrt.KeyFire {
			accepted = runtimeComponentText(field)
			form.Fields[componentShownField] = jvm.IntValue(0)
			runtime.clearActiveVendorForm(form)
		}
		// The observed guest listener returns false after both branches.
		return jvm.IntValue(0), nil
	}); err != nil {
		t.Fatal(err)
	}
	cardEvents := 0
	if err := session.Client.JVM().RegisterNative("test/UnderlyingCard", "keyNotify", "(II)Z", func(_ *jvm.VM, _ []jvm.Value) (jvm.Value, error) {
		cardEvents++
		return jvm.IntValue(0), nil
	}); err != nil {
		t.Fatal(err)
	}
	runtime.displayCards = append(runtime.displayCards, newWidget("test/UnderlyingCard"))

	input, err := session.TextInput(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := input.Commit(context.Background(), "새 이름"); err != nil {
		t.Fatal(err)
	}
	for _, eventType := range []int32{wipicrt.KeyPressed, wipicrt.KeyReleased} {
		if err := runtime.dispatchKeyToCards(eventType, wipicrt.KeyFire); err != nil {
			t.Fatal(err)
		}
	}
	if accepted != "새 이름" {
		t.Fatalf("guest accepted %q", accepted)
	}
	if len(listenerEvents) != 1 || listenerEvents[0] != [4]int32{3, wipicrt.KeyPressed, wipicrt.KeyFire, 0} {
		t.Fatalf("listener events = %v", listenerEvents)
	}
	if cardEvents != 0 {
		t.Fatalf("underlying card received %d events from a dismissed form", cardEvents)
	}
	if got := widgetInt(t, form, componentShownField); got != 0 {
		t.Fatalf("guest acceptance left form shown = %d", got)
	}
	if _, err := session.TextInput(context.Background()); !errors.Is(err, backend.ErrNoTextInput) {
		t.Fatalf("TextInput after guest dismissal error = %v", err)
	}
}

func TestOpeningReleaseStaysWithTheCardThatOwnedItsPress(t *testing.T) {
	client, runtime := newTestRuntime(t)
	form := newWidget(runtimeGFormClass)
	field := newWidget(runtimeGTextFieldClass)
	listener := newWidget("test/VendorFieldListener")
	field.Fields[componentEventListenerField] = jvm.ReferenceValue(listener)
	form.Native = []*jvm.Object{field}
	listenerEvents := 0
	if err := client.JVM().RegisterNative(listener.ClassName, "eventNotify", "(IIIILjava/lang/Object;)Z", func(_ *jvm.VM, _ []jvm.Value) (jvm.Value, error) {
		listenerEvents++
		return jvm.IntValue(0), nil
	}); err != nil {
		t.Fatal(err)
	}
	cardEvents := 0
	if err := client.JVM().RegisterNative("test/OpeningCard", "keyNotify", "(II)Z", func(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
		eventType, _ := arguments[1].Int32()
		if eventType == wipicrt.KeyPressed {
			callVendorFormMethod(t, runtime, client.JVM(), form, "show")
		}
		cardEvents++
		return jvm.IntValue(0), nil
	}); err != nil {
		t.Fatal(err)
	}
	runtime.displayCards = append(runtime.displayCards, newWidget("test/OpeningCard"))

	for _, eventType := range []int32{wipicrt.KeyPressed, wipicrt.KeyReleased} {
		if err := runtime.dispatchKeyToCards(eventType, wipicrt.KeyFire); err != nil {
			t.Fatal(err)
		}
	}
	if listenerEvents != 0 {
		t.Fatalf("new form received %d events from the opening key", listenerEvents)
	}
	if cardEvents != 2 {
		t.Fatalf("opening card received %d events, want press and release", cardEvents)
	}
	if _, active := runtime.activeVendorTextInput(); !active {
		t.Fatal("opening release dismissed the newly shown field")
	}
}

func TestOwnedReleaseDoesNotReachAReplacementVendorLifecycle(t *testing.T) {
	for _, probe := range []struct {
		name    string
		replace func(*testing.T, *initializationRuntime, *jvm.VM, *jvm.Object)
	}{
		{
			name: "another form",
			replace: func(t *testing.T, runtime *initializationRuntime, vm *jvm.VM, _ *jvm.Object) {
				otherForm := newWidget(runtimeGFormClass)
				otherField := newWidget(runtimeGTextFieldClass)
				otherField.Fields[componentEventListenerField] = jvm.ReferenceValue(newWidget("test/ReplacementListener"))
				otherForm.Native = []*jvm.Object{otherField}
				callVendorFormMethod(t, runtime, vm, otherForm, "show")
			},
		},
		{
			name: "same form reshown",
			replace: func(t *testing.T, runtime *initializationRuntime, vm *jvm.VM, form *jvm.Object) {
				callVendorFormMethod(t, runtime, vm, form, "hide")
				callVendorFormMethod(t, runtime, vm, form, "show")
			},
		},
	} {
		t.Run(probe.name, func(t *testing.T) {
			session, form, _, listener := shownVendorTextField(t, "old")
			runtime := session.Client.runtime
			currentEvents := 0
			if err := session.Client.JVM().RegisterNative(listener.ClassName, "eventNotify", "(IIIILjava/lang/Object;)Z", func(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
				currentEvents++
				eventType, _ := arguments[2].Int32()
				if eventType == wipicrt.KeyPressed {
					probe.replace(t, runtime, session.Client.JVM(), form)
				}
				return jvm.IntValue(0), nil
			}); err != nil {
				t.Fatal(err)
			}
			replacementEvents := 0
			if err := session.Client.JVM().RegisterNative("test/ReplacementListener", "eventNotify", "(IIIILjava/lang/Object;)Z", func(_ *jvm.VM, _ []jvm.Value) (jvm.Value, error) {
				replacementEvents++
				return jvm.IntValue(0), nil
			}); err != nil {
				t.Fatal(err)
			}
			for _, eventType := range []int32{wipicrt.KeyPressed, wipicrt.KeyReleased} {
				if err := runtime.dispatchKeyToCards(eventType, wipicrt.KeyFire); err != nil {
					t.Fatal(err)
				}
			}
			if currentEvents != 1 || replacementEvents != 0 {
				t.Fatalf("events before/after lifecycle replacement = %d/%d", currentEvents, replacementEvents)
			}
		})
	}
}

func TestVendorKeyReleaseDoesNotReachReplacementListener(t *testing.T) {
	session, _, field, listener := shownVendorTextField(t, "old")
	runtime := session.Client.runtime
	replacement := newWidget("test/ReplacementFieldListener")
	deliveries := 0
	if err := session.Client.JVM().RegisterNative(replacement.ClassName, "eventNotify", "(IIIILjava/lang/Object;)Z", func(_ *jvm.VM, _ []jvm.Value) (jvm.Value, error) { deliveries++; return jvm.IntValue(0), nil }); err != nil {
		t.Fatal(err)
	}
	if err := session.Client.JVM().RegisterNative(listener.ClassName, "eventNotify", "(IIIILjava/lang/Object;)Z", func(_ *jvm.VM, _ []jvm.Value) (jvm.Value, error) {
		_, err := runtimeComponentSetEventListener(runtime, session.Client.JVM(), []jvm.Value{jvm.ReferenceValue(field), jvm.ReferenceValue(replacement), jvm.ReferenceValue(nil)})
		return jvm.IntValue(0), err
	}); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []int32{wipicrt.KeyPressed, wipicrt.KeyReleased} {
		if err := runtime.dispatchKeyToCards(kind, wipicrt.KeyFire); err != nil {
			t.Fatal(err)
		}
	}
	if deliveries != 0 {
		t.Fatalf("replacement listener received %d events without its own press", deliveries)
	}
}

func TestVendorReleaseErrorClearsKeyOwner(t *testing.T) {
	session, form, _, listener := shownVendorTextField(t, "old")
	runtime := session.Client.runtime
	failure := errors.New("release callback failed")
	if err := session.Client.JVM().RegisterNative(listener.ClassName, "eventNotify", "(IIIILjava/lang/Object;)Z", func(_ *jvm.VM, args []jvm.Value) (jvm.Value, error) {
		kind, _ := args[2].Int32()
		if kind == wipicrt.KeyReleased {
			callVendorFormMethod(t, runtime, session.Client.JVM(), form, "hide")
			return jvm.VoidValue(), failure
		}
		return jvm.IntValue(0), nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.dispatchKeyToVendorForm(wipicrt.KeyPressed, wipicrt.KeyFire); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.dispatchKeyToVendorForm(wipicrt.KeyReleased, wipicrt.KeyFire); !errors.Is(err, failure) {
		t.Fatalf("release error = %v", err)
	}
	if handled, err := runtime.dispatchKeyToVendorForm(wipicrt.KeyPressed, wipicrt.KeyFire); handled || err != nil {
		t.Fatalf("next card press handled=%v error=%v", handled, err)
	}
}

func TestNestedVendorFieldFollowsItsContainerLifetime(t *testing.T) {
	client, rt := newTestRuntime(t)
	s := &Session{Client: client}
	form, group, field := newWidget(runtimeGMenubarFormClass), newWidget(runtimeGFormComponentClass), newWidget(runtimeGTextFieldClass)
	addVendorFormChild(t, s, group, field)
	addVendorFormChild(t, s, form, group)
	callVendorFormMethod(t, rt, client.vm, form, "show")
	edit, err := s.TextInput(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtimeComponentRemoveComponent(rt, client.vm, []jvm.Value{jvm.ReferenceValue(group), jvm.ReferenceValue(field)}); err != nil {
		t.Fatal(err)
	}
	addVendorFormChild(t, s, group, field)
	if err := edit.Commit(t.Context(), "old"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("reattached field accepted stale edit: %v", err)
	}
	addVendorFormChild(t, s, group, newWidget(runtimeGTextFieldClass))
	if _, err := s.TextInput(t.Context()); !errors.Is(err, backend.ErrNoTextInput) {
		t.Fatalf("ambiguous embedded fields offered: %v", err)
	}
}

func showDelegatingVendorForm(t *testing.T, s *Session, text string) (form, group, field *jvm.Object) {
	t.Helper()
	vm := s.Client.JVM()
	form = newWidget("test/NestedForm")
	if _, err := s.Client.runtime.ensureJavaClass(runtimeGMenubarFormClass); err != nil {
		t.Fatal(err)
	}
	if err := vm.RegisterAOTClass(jvm.AOTClassMetadata{
		Address: 0x1000, Name: form.ClassName, SuperName: runtimeGMenubarFormClass,
		Methods: []jvm.AOTMethodMetadata{{Address: 0x1100, Body: 0x1201, Name: "processEvent", Descriptor: "(IIII)Z"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := vm.RegisterNative(form.ClassName, "processEvent", "(IIII)Z", func(vm *jvm.VM, args []jvm.Value) (jvm.Value, error) {
		return vm.InvokeSpecial(form, runtimeContainerComponentClass, "processEvent", "(IIII)Z", args[1:]...)
	}); err != nil {
		t.Fatal(err)
	}
	group, field = newWidget(runtimeGFormComponentClass), newWidget(runtimeGTextFieldClass)
	callShellInput(t, s, runtimeGFormConstructor, form, jvm.IntValue(0), jvm.IntValue(0), jvm.IntValue(75), jvm.IntValue(40))
	callShellInput(t, s, runtimeGTextFieldConstructor, field, jvm.ReferenceValue(form), jvm.ReferenceValue(vm.NewString(text)), jvm.IntValue(5))
	callShellInput(t, s, runtimeGFormAddComponent, group, jvm.ReferenceValue(field), jvm.IntValue(4), jvm.IntValue(3), jvm.IntValue(60), jvm.IntValue(18))
	addVendorFormChild(t, s, form, group)
	callShellInput(t, s, runtimeGFormShow, form)
	return form, group, field
}

func TestNestedVendorFieldCoversBackgroundHostEditors(t *testing.T) {
	for _, focus := range []string{"background", "vendor"} {
		t.Run(focus, func(t *testing.T) {
			s, shell, background := shellTextBox(t)
			callShellInput(t, s, runtimeComponentShown(true), shell)
			callShellInput(t, s, runtimeComponentSetFocus, background)
			old, err := s.TextInput(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			form, _, field := showDelegatingVendorForm(t, s, "name")
			if focus == "vendor" {
				callShellInput(t, s, runtimeComponentSetFocus, field)
			}
			input, err := s.TextInput(t.Context())
			if err != nil || input.Text != "name" {
				t.Fatalf("shown vendor editor = %+v, %v", input, err)
			}
			if err := old.Commit(t.Context(), "late"); !errors.Is(err, backend.ErrTextInputChanged) {
				t.Fatalf("covered editor accepted old edit: %v", err)
			}
			if err := input.Commit(t.Context(), "new"); err != nil || componentText(field) != "new" || componentText(background) != "old" {
				t.Fatalf("commit = %v, vendor %q, background %q", err, componentText(field), componentText(background))
			}
			for _, event := range []int32{KeyPressed, KeyReleased} {
				if err := s.SendKey(t.Context(), event, '2'); err != nil {
					t.Fatal(err)
				}
			}
			if input, err := s.TextInput(t.Context()); err != nil || input.Text != "newa" || componentText(background) != "old" {
				t.Fatalf("keypad edit = %+v, %v, background %q", input, err, componentText(background))
			}
			// A composition listener owns its deltas while the background stays covered.
			handler, _ := field.Fields[componentInputHandlerField].Reference()
			callShellInput(t, s, runtimeInputMethodSetListener, handler, jvm.ReferenceValue(newWidget("test/CompositionListener")))
			if _, err := s.TextInput(t.Context()); !errors.Is(err, backend.ErrNoTextInput) {
				t.Fatalf("unavailable foreground offered another editor: %v", err)
			}
			callShellInput(t, s, runtimeGFormHide, form)
			if input, err := s.TextInput(t.Context()); err != nil || input.Text != "old" {
				t.Fatalf("uncovered editor = %+v, %v", input, err)
			}
		})
	}
}

func TestNestedVendorKeyVisitsListenersBeforeEditing(t *testing.T) {
	client, _ := newTestRuntime(t)
	s := &Session{Client: client}
	form, group, field := showDelegatingVendorForm(t, s, "")
	callShellInput(t, s, runtimeComponentSetFocus, field)
	listener := newWidget("test/NestedFieldListener")
	var visited []*jvm.Object
	var consume, remove *jvm.Object
	if err := client.vm.RegisterNative(listener.ClassName, "eventNotify", "(IIIILjava/lang/Object;)Z", func(_ *jvm.VM, args []jvm.Value) (jvm.Value, error) {
		node, _ := args[5].Reference()
		if args[1] != jvm.IntValue(componentKeyNotifyEvent) || args[3] != jvm.IntValue('2') || args[4] != jvm.IntValue(0) {
			t.Fatalf("key tuple %v", args[1:5])
		}
		visited = append(visited, node)
		if args[2] == jvm.IntValue(KeyPressed) && node == remove {
			callShellInput(t, s, runtimeComponentRemoveComponent, group, jvm.ReferenceValue(field))
		}
		return javaBooleanValue(node == consume), nil
	}); err != nil {
		t.Fatal(err)
	}
	path := []*jvm.Object{form, group, field}
	for _, node := range path {
		callShellInput(t, s, runtimeComponentSetEventListener, node, jvm.ReferenceValue(listener), jvm.ReferenceValue(node))
	}
	for _, tc := range []struct {
		name            string
		consume, remove *jvm.Object
		press, release  int
		text            string
	}{
		{"form consumes", form, nil, 1, 1, ""},
		{"group consumes", group, nil, 2, 2, ""},
		{"field consumes", field, nil, 3, 3, ""},
		{"all delegate", nil, nil, 3, 3, "a"},
		{"group detaches field", nil, group, 2, 1, "a"},
	} {
		consume, remove = tc.consume, tc.remove
		for _, event := range []int32{KeyPressed, KeyReleased} {
			visited = nil
			if err := s.SendKey(t.Context(), event, '2'); err != nil {
				t.Fatal(err)
			}
			wantVisits := tc.press
			if event == KeyReleased {
				wantVisits = tc.release
			}
			if !slices.Equal(visited, path[:wantVisits]) {
				t.Fatalf("%s, event %d: visited %v, want %v", tc.name, event, visited, path[:wantVisits])
			}
		}
		if got := componentText(field); got != tc.text {
			t.Fatalf("%s: field text %q, want %q", tc.name, got, tc.text)
		}
	}
}

func TestVendorContainerEventListenerCanConsumeAKeyBeforeTheField(t *testing.T) {
	client, rt := newTestRuntime(t)
	s := &Session{Client: client}
	form, group, field := newWidget(runtimeGMenubarFormClass), newWidget(runtimeGFormComponentClass), newWidget(runtimeGTextFieldClass)
	addVendorFormChild(t, s, group, field)
	addVendorFormChild(t, s, form, group)
	callVendorFormMethod(t, rt, client.vm, form, "show")
	listener, data := newWidget("test/FormListener"), newWidget("test/EventData")
	consume := true
	if err := client.vm.RegisterNative(listener.ClassName, "eventNotify", "(IIIILjava/lang/Object;)Z", func(_ *jvm.VM, args []jvm.Value) (jvm.Value, error) {
		if args[0] != jvm.ReferenceValue(listener) || args[3] != jvm.IntValue('2') || args[5] != jvm.ReferenceValue(data) {
			t.Fatalf("listener received %v", args)
		}
		return javaBooleanValue(consume), nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := runtimeComponentSetEventListener(rt, client.vm, []jvm.Value{jvm.ReferenceValue(form), jvm.ReferenceValue(listener), jvm.ReferenceValue(data)}); err != nil {
		t.Fatal(err)
	}
	process := findRuntimeMethod(t, runtimeContainerComponentClass, "processEvent", "(IIII)Z").implementation
	for _, want := range []string{"", "a"} {
		result, err := process(rt, client.vm, []jvm.Value{jvm.ReferenceValue(form), jvm.IntValue(componentKeyNotifyEvent), jvm.IntValue(KeyPressed), jvm.IntValue('2'), jvm.IntValue(0)})
		if err != nil || result != jvm.IntValue(1) || componentText(field) != want {
			t.Fatalf("consumed=%t, result=%v, text=%q, error=%v", consume, result, componentText(field), err)
		}
		consume = false
	}
}

func TestVendorFormDispatchesGuestVisibilityAndOwnedKey(t *testing.T) {
	client, rt := newTestRuntime(t)
	form := newWidget("test/EditorForm")
	if err := client.vm.RegisterAOTClass(jvm.AOTClassMetadata{Address: 0x1000, Name: form.ClassName, SuperName: runtimeGMenubarFormClass, Methods: []jvm.AOTMethodMetadata{
		{Address: 0x1100, Body: 0x1201, Name: "showNotify", Descriptor: "(Z)V"}, {Address: 0x1140, Body: 0x1241, Name: "processEvent", Descriptor: "(IIII)Z"},
	}}); err != nil {
		t.Fatal(err)
	}
	var visibility []int32
	if err := client.vm.RegisterNative(form.ClassName, "showNotify", "(Z)V", func(_ *jvm.VM, args []jvm.Value) (jvm.Value, error) {
		shown, _ := args[1].Int32()
		visibility = append(visibility, shown)
		return jvm.VoidValue(), nil
	}); err != nil {
		t.Fatal(err)
	}
	var keys [][4]int32
	if err := client.vm.RegisterNative(form.ClassName, "processEvent", "(IIII)Z", func(_ *jvm.VM, args []jvm.Value) (jvm.Value, error) {
		var event [4]int32
		for i := range event {
			event[i], _ = args[i+1].Int32()
		}
		keys = append(keys, event)
		if event[2] == wipicrt.KeyFire {
			callVendorFormMethod(t, rt, client.vm, form, "hide")
		}
		return jvm.IntValue(1), nil
	}); err != nil {
		t.Fatal(err)
	}
	callVendorFormMethod(t, rt, client.vm, form, "show")
	for _, key := range []int32{'2', wipicrt.KeyFire} {
		for _, kind := range []int32{wipicrt.KeyPressed, wipicrt.KeyReleased} {
			owned, err := rt.dispatchKeyToVendorForm(kind, key)
			if err != nil || !owned {
				t.Fatalf("key %d/%d ownership=%t error=%v", kind, key, owned, err)
			}
		}
	}
	if !slices.Equal(visibility, []int32{1, 0}) || !slices.Equal(keys, [][4]int32{{3, wipicrt.KeyPressed, '2', 0}, {3, wipicrt.KeyReleased, '2', 0}, {3, wipicrt.KeyPressed, wipicrt.KeyFire, 0}}) {
		t.Fatalf("visibility %v, key events %v", visibility, keys)
	}
}
