package jvm

import (
	"context"
	_ "embed"
	"errors"
	"testing"
	"time"
)

//go:embed testdata/YieldWorker.class
var yieldWorkerClass []byte

func TestForegroundYieldStaysWithOneInvocation(t *testing.T) {
	vm := New(mapClassSource{"YieldWorker": yieldWorkerClass}, Options{MaxSteps: 10000})
	t.Cleanup(vm.Close)
	thread, err := vm.NewObject("YieldWorker", "()V")
	if err != nil {
		t.Fatal(err)
	}
	turns := 0
	_, err = vm.InvokeVirtualWithYield(thread, "run", "()V", func() {
		turns++
		if turns == 2 {
			if err := vm.SetField(thread, "YieldWorker", "gate", "I", IntValue(7)); err != nil {
				t.Fatal(err)
			}
		}
	})
	got, _ := thread.FieldValue("YieldWorker.completed:I")
	if err != nil || turns != 2 || got != IntValue(7) {
		t.Fatalf("run: %v, turns=%d, completed=%v", err, turns, got)
	}
	if _, err := vm.InvokeVirtual(thread, "run", "()V"); err != nil || turns != 2 {
		t.Fatalf("ordinary invocation: %v, turns=%d", err, turns)
	}
	if err := vm.SetField(thread, "YieldWorker", "gate", "I", IntValue(0)); err != nil {
		t.Fatal(err)
	}
	turns = 0
	_, err = vm.InvokeVirtualWithYield(thread, "run", "()V", func() { turns++ })
	if !errors.Is(err, ErrStepLimit) || turns != 3 {
		t.Fatalf("step budget: %v, turns=%d", err, turns)
	}
}

func TestIdleYieldWakesForGuestStateAndCheckpoint(t *testing.T) {
	for _, action := range []string{"field", "element", "range", "close"} {
		t.Run(action, func(t *testing.T) {
			armed := make(chan struct{}, 4)
			vm := New(mapClassSource{"YieldWorker": yieldWorkerClass}, Options{
				RenewSteps: func() error { return nil },
				WorkerIdle: func(read *YieldObservation, self *Object, pc int) bool {
					if self.ClassName != "YieldWorker" || pc < 0 {
						return false
					}
					gate, ok := read.Field(self, "YieldWorker.gate:I")
					slots, present := read.Field(self, "YieldWorker.slots:[I")
					if !ok || !present || gate != IntValue(0) {
						return false
					}
					element, err := read.Element(slots.ref.Native.(*Array), 0)
					if err != nil || element != IntValue(0) {
						return false
					}
					if read.signal != nil {
						armed <- struct{}{}
					}
					return true
				},
				AsyncError: func(err error) {
					if !errors.Is(err, ErrClosed) {
						t.Errorf("worker: %v", err)
					}
				},
			})
			t.Cleanup(vm.Close)
			thread, err := vm.NewObject("YieldWorker", "()V")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = vm.InvokeVirtual(thread, "start", "()V"); err != nil {
				t.Fatal(err)
			}
			waitForArm := func() {
				t.Helper()
				select {
				case <-armed:
				case <-time.After(2 * time.Second):
					t.Fatal("yield did not subscribe")
				}
			}
			waitForArm()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			paused, err := vm.PauseThreads(ctx)
			if err != nil {
				t.Fatal(err)
			}
			paused.Resume()
			waitForArm()
			vm.interruptThread(thread)
			waitForArm()
			if !vm.consumeThreadInterrupt(thread) {
				t.Fatal("yield consumed interrupt")
			}
			slots, _ := thread.FieldValue("YieldWorker.slots:[I")
			switch action {
			case "field":
				err = vm.SetField(thread, "YieldWorker", "gate", "I", IntValue(7))
			case "element":
				err = slots.ref.Native.(*Array).Store(0, IntValue(7))
			case "range":
				err = SetArrayRange(slots.ref, 0, []Value{IntValue(7)})
			case "close":
				vm.Close()
			}
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-vm.threadState(thread).done:
			case <-ctx.Done():
				t.Fatal("worker did not exit")
			}
			if action != "close" {
				got, _ := thread.FieldValue("YieldWorker.completed:I")
				if got != IntValue(7) {
					t.Fatalf("completed = %v", got)
				}
			}
		})
	}
}

func TestIdleYieldRegistrationCannotMissAStore(t *testing.T) {
	machine := New(nil, Options{WorkerIdle: func(*YieldObservation, *Object, int) bool { return false }})
	defer machine.Close()
	object := &Object{ClassName: "Gate"}
	object.SetFieldValue("Gate.open:I", IntValue(0))
	signal, _ := machine.yieldNotifications()
	read := &YieldObservation{signal: signal}
	if got, _ := read.Field(object, "Gate.open:I"); got != IntValue(0) {
		t.Fatal("guard did not read the old value")
	}
	next, _ := machine.yieldNotifications()
	if next != signal {
		t.Fatal("second worker displaced the first")
	}
	object.SetFieldValue("Gate.open:I", IntValue(1))
	select {
	case <-signal.done:
	default:
		t.Fatal("subscribed readers missed a store")
	}
	fresh, _ := machine.yieldNotifications()
	if fresh == next {
		t.Fatal("next wait used an expired signal")
	}
	if got, _ := (&YieldObservation{signal: fresh}).Field(object, "Gate.open:I"); got != IntValue(1) {
		t.Fatal("arming after a store missed the new guard")
	}
	machine.SetStoreObserver(func(StoreEvent) {})
	select {
	case <-fresh.done:
	default:
		t.Fatal("debugger left a subscribed worker asleep")
	}
}

func TestIdleYieldRejectsExternallyBackedArrays(t *testing.T) {
	machine := New(nil, Options{})
	defer machine.Close()
	object, err := machine.NewArray(Type{Kind: TypeInt}, 1)
	if err != nil {
		t.Fatal(err)
	}
	array := object.Native.(*Array)
	signal, _ := machine.yieldNotifications()
	if _, err = (&YieldObservation{signal: signal}).Element(array, 0); err != nil {
		t.Fatal(err)
	}
	external := struct{ ArrayStorage }{valueStorage{IntValue(0)}}
	if err = BindArrayStorage(object, external); err != nil {
		t.Fatal(err)
	}
	select {
	case <-signal.done:
	default:
		t.Fatal("storage replacement did not release old readers")
	}
	if _, err = (&YieldObservation{}).Element(array, 0); err == nil {
		t.Fatal("observed externally mutable storage")
	}
}

func TestForegroundYieldRenewsAtTheStepLimit(t *testing.T) {
	for _, limit := range []uint64{23, 4095, 4096, 4097, 8192} {
		windows, turns := 0, 0
		vm := New(mapClassSource{"YieldWorker": yieldWorkerClass}, Options{MaxSteps: limit, RenewSteps: func() error {
			windows++
			if windows == 3 {
				return ErrStepLimit
			}
			return nil
		}})
		thread, err := vm.NewObject("YieldWorker", "()V")
		if err != nil {
			t.Fatal(err)
		}
		windows = 0
		_, err = vm.InvokeVirtualWithYield(thread, "run", "()V", func() { turns++ })
		vm.Close()
		if !errors.Is(err, ErrStepLimit) || windows != 3 || turns != 3*int((limit+4095)/4096) {
			t.Fatalf("limit=%d windows=%d turns=%d err=%v", limit, windows, turns, err)
		}
	}
}
