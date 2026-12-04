package ktf

import (
	"testing"

	"github.com/movingwoo/wfeature/internal/testfixture"
	"time"

	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
)

func TestNativeTimersKeepDistinctCallbacks(t *testing.T) {
	clock := wipicrt.NewManualClock(time.Time{})
	p := newTestNativePlatformOn(t, nil, clock)
	nativeCall(t, p.schedule, 0, 10, wipicrt.ImageBase, 1)
	nativeCall(t, p.schedule, 0, 30, wipicrt.ImageBase, 2)
	if d := p.UntilNextFrame(); d != 10*time.Millisecond {
		t.Fatalf("first timer due in %v", d)
	}
	nativeCall(t, p.cancelTimer, 0, 0, 1)
	if d := p.UntilNextFrame(); d != 30*time.Millisecond {
		t.Fatalf("remaining timer due in %v", d)
	}
}

func TestNativeCheckpointKeepsEveryTimer(t *testing.T) {
	archive, err := testfixture.KTFNativeCheckpointArchive()
	if err != nil {
		t.Fatal(err)
	}
	options := NativeSessionOptions{Clock: wipicrt.NewManualClock(time.Time{}), SaveStore: newNativeSaveFixtureStore(t)}
	source, err := StartNativeSession(t.Context(), archive, options)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	const fn = wipicrt.ImageBase + 0x180
	slot, err := source.Client.Allocate(4)
	if err != nil {
		t.Fatal(err)
	}
	nativeCall(t, source.platform.schedule, 0, 3, fn, slot)
	checkpoint, err := source.CaptureCheckpoint(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := PrepareNativeSessionCheckpoint(archive, checkpoint, options)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := prepared.Commit(t.Context(), nil, options.SaveStore)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	for _, session := range []*NativeSession{source, restored} {
		if len(session.platform.timers) != 2 || session.platform.timers[0].function != fn {
			t.Fatal("missing earlier timer")
		}
		if !session.SkipToNextDeadline() {
			t.Fatal("no first deadline")
		}
		if ran, err := session.Tick(t.Context()); err != nil || !ran {
			t.Fatalf("first timer %t, %v", ran, err)
		}
		if got, err := session.Client.ReadWord(slot); err != nil || got != 1 {
			t.Fatalf("first timer writes %d, %v", got, err)
		}
		if len(session.platform.timers) != 1 || session.platform.timers[0].function == fn {
			t.Fatal("one-shot timer retained or ordinary frame lost")
		}
		if !session.SkipToNextDeadline() {
			t.Fatal("no second deadline")
		}
		if ran, err := session.Tick(t.Context()); err != nil || !ran {
			t.Fatalf("ordinary frame %t, %v", ran, err)
		}
	}
}
