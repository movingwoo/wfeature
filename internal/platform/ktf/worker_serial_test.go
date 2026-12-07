package ktf

import (
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/jvm"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
)

// A self-requeueing UI callback must not consume the worker's only grant.
func TestSerialRunnableDoesNotStarveStartedWorker(t *testing.T) {
	clock := wipicrt.NewManualClock(time.Unix(1700000000, 0))
	client, runtime := newPacedTestRuntime(t, clock, 1)
	serial := &jvm.Object{ClassName: "test/BusySerial"}
	serialRuns, workerRuns := 0, 0
	if err := client.vm.RegisterNative(serial.ClassName, "run", "()V", func(*jvm.VM, []jvm.Value) (jvm.Value, error) {
		serialRuns++
		runtime.pendingSerial = append(runtime.pendingSerial, serial)
		return jvm.VoidValue(), nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := client.vm.RegisterNative("test/ReceiverWorker", "run", "()V", func(*jvm.VM, []jvm.Value) (jvm.Value, error) {
		for i := 0; i < 3; i++ {
			workerRuns++
			if err := runtime.yieldCurrentWorker(); err != nil {
				return jvm.VoidValue(), err
			}
		}
		return jvm.VoidValue(), nil
	}); err != nil {
		t.Fatal(err)
	}
	runtime.pendingSerial = []*jvm.Object{serial}
	runtime.pendingThreads = []*jvm.Object{{ClassName: "test/ReceiverWorker"}}
	t.Cleanup(client.StopThreads)
	for i := 1; i <= 3; i++ {
		if _, err := client.ServiceThreads(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
		if serialRuns != i || workerRuns != i {
			t.Fatalf("round %d: serial=%d worker=%d", i, serialRuns, workerRuns)
		}
		clock.Advance(time.Second)
	}
	if _, err := client.ServiceThreads(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if len(client.workers) != 0 {
		t.Fatal("completed worker did not retire")
	}
}

func TestModalPaintKeepsPrivateWorkersRunningAndSerialWorkQueued(t *testing.T) {
	start := time.Unix(1700000000, 0)
	clock := wipicrt.NewManualClock(start)
	client, rt := newPacedTestRuntime(t, clock, 1)
	session := &Session{Client: client}
	t.Cleanup(session.Close)
	store := testSaveStore(t, nil)
	client.AttachSaveStore(store)
	setTimer(t, client, rt, 100)

	card, worker, serial := newWidget("test/Card"), newWidget("test/Writer"), newWidget("test/Serial")
	label, dialog := newWidget(runtimeLabelComponentClass), newWidget(runtimeDialogComponentClass)
	callShellInput(t, session, runtimeDialogConstructor, dialog, jvm.ReferenceValue(label), jvm.ReferenceValue(nil), jvm.IntValue(runtimeDialogTypeOK))
	if _, err := rt.ensureJavaClass(runtimeDialogComponentClass); err != nil {
		t.Fatal(err)
	}
	rt.displayCards = []*jvm.Object{card}
	var returned, serialRan bool
	if err := client.vm.RegisterNative(card.ClassName, "paint", "(Lorg/kwis/msp/lcdui/Graphics;)V", func(vm *jvm.VM, _ []jvm.Value) (jvm.Value, error) {
		if returned {
			return jvm.VoidValue(), nil
		}
		rt.pendingThreads = append(rt.pendingThreads, worker)
		rt.pendingSerial = append(rt.pendingSerial, serial)
		_, err := runtimeDialogDoModal(rt, vm, []jvm.Value{jvm.ReferenceValue(dialog)})
		returned = err == nil && rt.CurrentThread == client.Thread
		return jvm.VoidValue(), err
	}); err != nil {
		t.Fatal(err)
	}
	if err := client.vm.RegisterNative(worker.ClassName, "run", "()V", func(*jvm.VM, []jvm.Value) (jvm.Value, error) {
		if rt.CurrentThread == client.Thread || client.activeWorker == nil {
			t.Error("background writer entered the client thread")
		}
		if err := rt.sleepCurrentWorker(time.Second); err != nil {
			return jvm.VoidValue(), err
		}
		return jvm.VoidValue(), client.SaveStore.StoreSave("progress", []byte("saved"))
	}); err != nil {
		t.Fatal(err)
	}
	if err := client.vm.RegisterNative(serial.ClassName, "run", "()V", func(*jvm.VM, []jvm.Value) (jvm.Value, error) {
		serialRan = true
		if !returned || rt.CurrentThread != client.Thread {
			t.Error("serial Runnable entered the suspended paint")
		}
		return jvm.VoidValue(), nil
	}); err != nil {
		t.Fatal(err)
	}
	task := newWidget("test/TimerTask")
	if err := client.vm.RegisterNative(task.ClassName, "run", "()V", func(*jvm.VM, []jvm.Value) (jvm.Value, error) {
		if client.activeWorker == nil || rt.CurrentThread == client.Thread {
			t.Error("TimerTask entered the client thread")
		}
		return jvm.VoidValue(), client.SaveStore.StoreSave("timer", []byte("saved"))
	}); err != nil {
		t.Fatal(err)
	}
	owner := guestValue(newWidget("java/util/Timer"))
	rt.PendingTimers = append(rt.PendingTimers, wipicrt.WIPICTimer{Owner: owner, Task: guestValue(task), Due: start.Add(500 * time.Millisecond)})
	tick := func() {
		t.Helper()
		if _, err := session.Tick(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	if due, ok := session.NextDeadline(); !ok || !due.Equal(start) {
		t.Fatalf("new worker deadline = %v, %v, want now", due, ok)
	}
	tick()
	if wait, parked := session.waitBeforeNextRound(); !parked || wait != 500*time.Millisecond {
		t.Fatalf("TimerTask wait = %v, %v", wait, parked)
	}
	if !session.SkipToNextDeadline() || !clock.Now().Equal(start.Add(500*time.Millisecond)) {
		t.Fatalf("manual clock did not reach the TimerTask: %v", clock.Now())
	}
	tick()
	if data, ok := store.LoadSave("timer"); !ok || string(data) != "saved" || len(rt.PendingTimers) != 1 || rt.PendingTimers[0].Task != nil {
		t.Fatalf("TimerTask progress %q, remaining timers %v", data, rt.PendingTimers)
	}
	if !session.SkipToNextDeadline() || !clock.Now().Equal(start.Add(time.Second)) {
		t.Fatalf("manual clock did not reach the writer's wake: %v", clock.Now())
	}
	tick()
	if data, ok := store.LoadSave("progress"); !ok || string(data) != "saved" || returned || serialRan {
		t.Fatalf("open dialog: progress %q, paint returned %v, serial ran %v", data, returned, serialRan)
	}
	if _, due := session.NextDeadline(); due || session.SkipToNextDeadline() {
		t.Fatal("the queued serial Runnable woke the infinite dialog")
	}
	if err := session.SendKey(t.Context(), KeyPressed, KeyFire); err != nil {
		t.Fatal(err)
	}
	tick()
	tick()
	if !returned || !serialRan || len(rt.PendingTimers) != 0 {
		t.Fatalf("after confirmation: paint returned %v, serial ran %v, remaining timers %v", returned, serialRan, rt.PendingTimers)
	}
}
