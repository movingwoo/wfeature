package ktf

import (
	"bytes"
	"context"
	"slices"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/jvm"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
)

func TestLabelDialogWaitsInItsOriginalPaintForChoiceOrTimeout(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  int32
		want int32
	}{{"accept", KeyFire, runtimeDialogOK}, {"cancel", KeyRight, runtimeDialogCancel}, {"timeout", 0, runtimeDialogTimeout}, {"close", 0, -2}} {
		t.Run(tc.name, func(t *testing.T) {
			clock := wipicrt.NewManualClock(time.Unix(2, 0))
			client, rt := newPacedTestRuntime(t, clock, 1)
			s := &Session{Client: client}
			label, dialog := newWidget(runtimeLabelComponentClass), newWidget(runtimeDialogComponentClass)
			label.Fields["m_str:Ljava/lang/String;"] = jvm.ReferenceValue(client.vm.NewString("A connection is required."))
			callShellInput(t, s, runtimeDialogConstructor, dialog, jvm.ReferenceValue(label), jvm.ReferenceValue(client.vm.NewString("Connect")), jvm.IntValue(runtimeDialogTypeOKCancel))
			if tc.key == 0 {
				callShellInput(t, s, runtimeDialogSetTimeout, dialog, jvm.IntValue(100))
			}
			// The fixture declares the class just as the archive's linker does.
			rt.classes[runtimeDialogComponentClass] = 1
			card := newWidget("test/ConfirmationCard")
			rt.displayCards = []*jvm.Object{card}
			calls, result := 0, int32(-2)
			if err := client.vm.RegisterNative(card.ClassName, "paint", "(Lorg/kwis/msp/lcdui/Graphics;)V", func(vm *jvm.VM, _ []jvm.Value) (jvm.Value, error) {
				calls++
				if calls > 1 {
					return jvm.VoidValue(), nil
				}
				val, err := runtimeDialogDoModal(rt, vm, []jvm.Value{jvm.ReferenceValue(dialog)})
				if err != nil {
					return jvm.VoidValue(), err
				}
				if err := rt.CurrentContext.Err(); err != nil {
					return jvm.VoidValue(), err
				}
				result, err = val.Int32()
				return jvm.VoidValue(), err
			}); err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			ctx, cancel := context.WithCancel(t.Context())
			beforeDisplay, beforeLCD := s.Flushes(), client.FlushCount
			if _, err := client.ServicePaint(ctx); err != nil {
				t.Fatal(err)
			}
			cancel()
			raw := bytes.Repeat([]byte{150, 110, 90, 255}, 80*80)
			before := rt.displayShellText(raw, 80, 80)
			if calls != 1 || result != -2 || bytes.Equal(raw, before) {
				t.Fatalf("opened modal: calls %d, result %d, visible %v", calls, result, !bytes.Equal(raw, before))
			}
			if s.Flushes() == beforeDisplay || client.FlushCount != beforeLCD {
				t.Fatal("the Host was not notified of the dialog independently of the guest LCD")
			}
			if _, err := s.Tick(t.Context()); err != nil || calls != 1 || result != -2 {
				t.Fatalf("waiting modal: calls %d, result %d, error %v", calls, result, err)
			}
			if tc.name == "accept" {
				if err := s.Pause(t.Context()); err != nil {
					t.Fatal(err)
				}
				if err := s.Resume(t.Context()); err != nil {
					t.Fatal(err)
				}
				if len(client.modalLifecycle) != 2 || client.modalLifecycle[0] != jletPauseApp || client.modalLifecycle[1] != jletResumeApp {
					t.Fatalf("visibility changes entered the suspended paint: %v", client.modalLifecycle)
				}
			}
			if tc.name == "close" {
				s.Close()
				if calls != 1 || result != -2 || rt.modalPaint != nil || client.modalOpen.Load() || rt.RepaintServicing {
					t.Fatal("closing a pending paint left its stack or returned a choice")
				}
				return
			}
			if tc.key == 0 {
				if !s.SkipToNextDeadline() || !clock.Now().Equal(time.Unix(2, 0).Add(100*time.Millisecond)) {
					t.Fatal("the batch clock did not reach the modal timeout")
				}
			} else {
				if s.SkipToNextDeadline() {
					t.Fatal("infinite modal advanced the batch clock")
				}
				if tc.key == KeyRight {
					beforeMove := s.Flushes()
					if err := s.SendKey(t.Context(), KeyPressed, KeyRight); err != nil {
						t.Fatal(err)
					}
					if s.Flushes() == beforeMove || bytes.Equal(before, rt.displayShellText(raw, 80, 80)) {
						t.Fatal("selection did not move")
					}
					if err := s.SendKey(t.Context(), KeyReleased, KeyRight); err != nil {
						t.Fatal(err)
					}
				}
				if err := s.SendKey(t.Context(), KeyPressed, KeyFire); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.Tick(t.Context()); err != nil {
				t.Fatal(err)
			}
			if calls != 1 || result != tc.want || widgetInt(t, dialog, runtimeDialogActionField) != tc.want || !bytes.Equal(raw, rt.displayShellText(raw, 80, 80)) {
				t.Fatalf("closed modal: calls %d, result %d, want %d", calls, result, tc.want)
			}
			if tc.key != 0 {
				if err := s.SendKey(t.Context(), KeyReleased, KeyFire); err != nil {
					t.Fatalf("release reached the covered card: %v", err)
				}
			}
			if tc.name == "accept" {
				if _, err := s.Tick(t.Context()); err != nil || len(client.modalLifecycle) != 0 {
					t.Fatalf("deferred lifecycle %v, error %v", client.modalLifecycle, err)
				}
			}
		})
	}
}

func TestDialogButtonCaptionsFollowTheGuestType(t *testing.T) {
	client, rt := newTestRuntime(t)
	s := &Session{Client: client}
	dialog := newWidget(runtimeDialogComponentClass)
	caption := jvm.ReferenceValue(client.vm.NewString("Later"))
	callShellInput(t, s, runtimeDialogConstructor, dialog, jvm.IntValue(runtimeDialogTypeNone))
	callShellInput(t, s, runtimeDialogSetButtonString, dialog, jvm.IntValue(-1), caption)
	callShellInput(t, s, runtimeDialogSetType, dialog, jvm.IntValue(runtimeDialogTypeOKCancel))
	callShellInput(t, s, runtimeDialogSetButtonString, dialog, jvm.IntValue(runtimeDialogCancelButton), caption)
	if got := widgetString(dialog, dialogButtons[1].field); got != "Later" {
		t.Fatalf("cancel caption = %q", got)
	}
	_, err := runtimeDialogSetButtonString(rt, client.vm, []jvm.Value{jvm.ReferenceValue(dialog), jvm.IntValue(-1), caption})
	if !isGuestException(err, "java/lang/IllegalArgumentException") {
		t.Fatalf("undefined button = %v", err)
	}
}

func installLabelDialogCard(t *testing.T, s *Session) *jvm.Object {
	t.Helper()
	client, rt := s.Client, s.Client.runtime
	dialog := newWidget(runtimeDialogComponentClass)
	callShellInput(t, s, runtimeDialogConstructor, dialog, jvm.ReferenceValue(newWidget(runtimeLabelComponentClass)), jvm.ReferenceValue(client.vm.NewString("Continue?")), jvm.IntValue(runtimeDialogTypeOKCancel))
	if _, err := rt.ensureJavaClass(runtimeDialogComponentClass); err != nil {
		t.Fatal(err)
	}
	card := newWidget("test/ModalCard")
	rt.displayCards = []*jvm.Object{card}
	shown := false
	if err := client.vm.RegisterNative(card.ClassName, "paint", "(Lorg/kwis/msp/lcdui/Graphics;)V", func(vm *jvm.VM, _ []jvm.Value) (jvm.Value, error) {
		if shown {
			return jvm.VoidValue(), nil
		}
		shown = true
		_, err := runtimeDialogDoModal(rt, vm, []jvm.Value{jvm.ReferenceValue(dialog)})
		return jvm.VoidValue(), err
	}); err != nil {
		t.Fatal(err)
	}
	return card
}

func TestLabelDialogReleasesTheCoveredCardsKey(t *testing.T) {
	client, _ := newPacedTestRuntime(t, wipicrt.NewManualClock(time.Unix(2, 0)), 1)
	s := &Session{Client: client}
	defer s.Close()
	card := installLabelDialogCard(t, s)
	var events []int32
	if err := client.vm.RegisterNative(card.ClassName, "keyNotify", "(II)Z", func(_ *jvm.VM, args []jvm.Value) (jvm.Value, error) {
		event, _ := args[1].Int32()
		key, _ := args[2].Int32()
		if key != KeyLeft {
			t.Errorf("unexpected card key %d", key)
		}
		events = append(events, event)
		return jvm.IntValue(0), nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SendKey(t.Context(), KeyPressed, KeyLeft); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ServicePaint(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.SendKey(t.Context(), KeyReleased, KeyLeft); err != nil {
		t.Fatal(err)
	}
	if err := s.SendKey(t.Context(), KeyPressed, KeyFire); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.SendKey(t.Context(), KeyReleased, KeyFire); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(events, []int32{KeyPressed, KeyReleased}) {
		t.Fatalf("card events = %v", events)
	}
}
