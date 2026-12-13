package armcore

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func TestWorkerTurnsPreserveOneGrantAndItsInstructionLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		core := NewCore(CoreOptions{Quantum: 4, MaxSteps: 5})
		loadARM(t, core.Memory(), 0x1000, 0xef000001, 0xeafffffd) // svc, branch back
		owner, worker := NewThread(NewContext()), NewThread(NewContext())
		grants, events := make(chan context.Context), make(chan error)
		var turns []int
		calls := 0
		owner.SetYieldHook(func() { turns = append(turns, calls) })
		go func() {
			ctx := <-grants
			_, err := core.Call(ctx, worker, 0x1000, 0x2000, nil, func(context.Context, *Thread, SupervisorCall) error {
				time.Sleep(2 * time.Millisecond)
				calls++
				return nil
			})
			events <- err
		}()
		err := GrantWorker(owner, worker, grants, t.Context(), events)
		if !errors.Is(err, ErrStepLimit) || core.Steps() != 5 || !slices.Equal(turns, []int{1, 2, 3, 3}) {
			t.Fatalf("steps=%d turns=%v err=%v", core.Steps(), turns, err)
		}
		if worker.yieldHook != nil {
			t.Fatal("a parked worker retained the grant hook")
		}
	})
}

func TestWorkerCanExitAfterAnOwnerPanic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		owner, worker := NewThread(NewContext()), NewThread(NewContext())
		grants, events := make(chan int), make(chan int)
		owner.SetYieldHook(func() { panic("owner stopped") })
		go func() {
			n := <-grants
			time.Sleep(2 * time.Millisecond)
			worker.yieldHook()
			events <- n
			events <- <-grants
		}()
		func() {
			defer func() {
				if got := recover(); got != "owner stopped" {
					t.Fatalf("panic = %v", got)
				}
			}()
			GrantWorker(owner, worker, grants, 1, events)
		}()
		owner.SetYieldHook(nil)
		if n := GrantWorker(owner, worker, grants, 2, events); n != 2 || worker.yieldHook != nil {
			t.Fatalf("next grant = %d", n)
		}
	})
}
