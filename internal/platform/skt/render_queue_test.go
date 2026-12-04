package skt

import (
	"testing"
	"time"
)

func TestRepaintRequestedDuringWorkerPaintSurvivesHostDispatch(t *testing.T) {
	guest := newPlatformCheckpointRuntime(t)
	before := invokeFixtureInt(t, guest, "CanvasMIDlet", "paintCount")
	guest.screenStateMu.Lock()
	locked := true
	defer func() {
		if locked {
			guest.screenStateMu.Unlock()
		}
	}()
	done := make(chan error, 1)
	go func() {
		_, err := guest.VM.InvokeStatic("CanvasMIDlet", "requestSynchronousRepaint", "()V")
		done <- err
	}()
	// Stop the worker inside paint while the Host takes its posted callback.
	deadline := time.Now().Add(2 * time.Second)
	for {
		guest.displayMu.RLock()
		painting := guest.painting
		guest.displayMu.RUnlock()
		if painting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("worker did not enter paint")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := guest.VM.InvokeStatic("CanvasMIDlet", "requestPartialRepaint", "()V"); err != nil {
		t.Fatal(err)
	}
	if err := guest.RunPending(); err != nil {
		t.Fatal(err)
	}
	guest.screenStateMu.Unlock()
	locked = false
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := guest.RunPending(); err != nil {
		t.Fatal(err)
	}
	if after := invokeFixtureInt(t, guest, "CanvasMIDlet", "paintCount"); after != before+2 {
		t.Fatalf("completed %d paints, want the worker's paint and the pending repaint", after-before)
	}
}

func TestSynchronousRepaintsDoNotAccumulateStaleEvents(t *testing.T) {
	archive, err := Open(canvasJAR)
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := Start(archive, Options{Framebuffer: newTestFramebuffer(t, 4, 3)})
	if err != nil {
		t.Fatal(err)
	}
	// A guest worker services its own paints while the Host is waiting for
	// input. More calls than the queue limit must still leave room for input.
	for index := 0; index < 2048; index++ {
		if _, err := runtime.VM.InvokeStatic("CanvasMIDlet", "requestSynchronousRepaint", "()V"); err != nil {
			t.Fatalf("synchronous repaint %d: %v", index, err)
		}
	}
	if paints := invokeFixtureInt(t, runtime, "CanvasMIDlet", "paintCount"); paints != 2049 {
		t.Fatalf("paints = %d, want 2049", paints)
	}
	if err := runtime.SendKey(KeyPressed, KeyCodeFire); err != nil {
		t.Fatal(err)
	}
	if events := invokeFixtureInt(t, runtime, "CanvasMIDlet", "keyEvents"); events != 1 {
		t.Fatalf("input was not delivered: %d", events)
	}
	if _, err := runtime.VM.InvokeStatic("CanvasMIDlet", "requestPartialRepaint", "()V"); err != nil {
		t.Fatal(err)
	}
	before := invokeFixtureInt(t, runtime, "CanvasMIDlet", "paintCount")
	if err := runtime.RunPending(); err != nil {
		t.Fatal(err)
	}
	if after := invokeFixtureInt(t, runtime, "CanvasMIDlet", "paintCount"); after != before+1 {
		t.Fatalf("pending repaint count = %d, want %d", after, before+1)
	}
}
