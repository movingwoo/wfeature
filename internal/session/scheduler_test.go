package session

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/platform/ktf"
	"github.com/movingwoo/wfeature/internal/testfixture"
)

func TestScheduledCallReturnsItsLiveStackToTheOwner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var order []int
		ready := false
		host := &InputContext{Context: t.Context(), Ready: func() bool { return ready }}
		done := errors.New("guest result")
		var result error
		next, stop := pullCall(host, func(ctx context.Context) {
			base, in := takeInputPoll(ctx)
			if base != host.Context {
				panic("changed game lifetime")
			}
			defer func() { order = append(order, 5) }()
			for i := 1; i <= 4; i++ {
				order = append(order, i)
				if i == 2 {
					time.Sleep(foregroundSlice)
				}
				if i == 3 {
					ready = true
				}
				in.Yield()
			}
			result = done
		})
		defer stop()
		if b, ok := next(); !ok || !b.expired || !slices.Equal(order, []int{1, 2}) || result != nil {
			t.Fatalf("first turn: %+v, %v, %v", b, order, result)
		}
		if b, ok := next(); !ok || b.expired || !slices.Equal(order, []int{1, 2, 3}) || result != nil {
			t.Fatalf("early input: %+v, %v, %v", b, order, result)
		}
		ready = false
		if _, ok := next(); ok || result != done || !slices.Equal(order, []int{1, 2, 3, 4, 5}) {
			t.Fatalf("completion: %v, %v", order, result)
		}
	})
}

func TestScheduledKeyCannotReenterOrSavePartialState(t *testing.T) {
	archive := sktCletArchive(t, testfixture.SKTCletOptions{LongKey: true})
	store, _ := backend.NewMemorySaveStore(nil)
	s := sktCletStart(t, archive, store)
	defer s.Close()
	input := s.NewInputContext(t.Context())
	calls := 0
	input.Yield = func() {
		calls++
		if calls != 1 {
			return
		}
		_, tickErr := s.Tick(t.Context(), time.Millisecond)
		_, saveErr := s.CaptureCheckpoint(t.Context())
		for _, err := range []error{tickErr, saveErr, s.SendKey(t.Context(), KeyPress, '2'), s.SendPointer(t.Context(), PointerPress, 1, 1), s.Pause(t.Context()), s.LoadCheckpoint(t.Context(), archive, nil)} {
			if !errors.Is(err, ErrCallInProgress) {
				t.Fatalf("suspended operation returned %v", err)
			}
		}
	}
	if err := s.SendKey(input, KeyPress, '1'); err != nil || calls == 0 || sktCletWord(t, s, testfixture.SKTCletLastKey) != '1' {
		t.Fatalf("send: %v, turns=%d", err, calls)
	}
	if _, err := s.CaptureCheckpoint(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestScheduledCallDropsHookAfterCancellation(t *testing.T) {
	archive := sktCletArchive(t, testfixture.SKTCletOptions{LongKey: true})
	store, _ := backend.NewMemorySaveStore(nil)
	s := sktCletStart(t, archive, store)
	defer s.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	input := s.NewInputContext(ctx)
	calls := 0
	input.Yield = func() { calls++; cancel() }
	if err := s.SendKey(input, KeyPress, '1'); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("cancelled key returned %v after %d turns", err, calls)
	}
	if err := s.SendKey(t.Context(), KeyPress, '2'); err != nil || calls != 1 || sktCletWord(t, s, testfixture.SKTCletLastKey) != '2' {
		t.Fatalf("next key returned %v after %d turns", err, calls)
	}
}

func TestScheduledCloseWaitsForTheGuestToReturn(t *testing.T) {
	s, err := Start(t.Context(), scriptArchiveFixture(t), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	host := s.NewInputContext(t.Context())
	requested := false
	host.Yield = func() {
		requested = true
		s.Close()
		if !s.Running() {
			t.Error("closed while suspended")
		}
	}
	if err := s.SendKey(host, KeyPress, '5'); err != nil || !requested || s.Running() {
		t.Fatalf("close: %v, requested=%t, running=%t", err, requested, s.Running())
	}
}

func TestScheduledSessionsAdvanceIndependently(t *testing.T) {
	var order []int
	start := func(id int) (func() (boundary, bool), func()) {
		host := &InputContext{Context: t.Context(), Ready: func() bool { return true }}
		return pullCall(host, func(ctx context.Context) {
			_, in := takeInputPoll(ctx)
			for step := range 3 {
				order = append(order, id+step)
				in.Yield()
			}
		})
	}
	a, stopA := start(10)
	defer stopA()
	b, stopB := start(20)
	defer stopB()
	for i := range 4 {
		_, moreA := a()
		_, moreB := b()
		if moreA != (i < 3) || moreB != (i < 3) {
			t.Fatalf("unexpected completion at turn %d", i)
		}
	}
	if !slices.Equal(order, []int{10, 20, 11, 21, 12, 22}) {
		t.Fatalf("turns: %v", order)
	}
}

func TestKTFGuestCallsUseTheSessionScheduler(t *testing.T) {
	for name, fixture := range map[string]func() ([]byte, error){
		"descriptor": testfixture.KTFCheckpointArchive, "native": testfixture.KTFNativeCheckpointArchive,
	} {
		t.Run(name, func(t *testing.T) {
			archive, err := fixture()
			if err != nil {
				t.Fatal(err)
			}
			store, _ := backend.NewMemorySaveStore(nil)
			s, err := Start(t.Context(), archive, Options{SaveStore: store, Clock: ktf.NewManualClock(time.Unix(1, 0))})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			host := s.NewInputContext(t.Context())
			if host == nil {
				t.Fatal("no foreground scheduling")
			}
			var yields, rounds int
			host.Yield = func() { yields++ }
			host.Pending = func() bool { rounds++; return true }
			for _, action := range []string{KeyPress, KeyRelease} {
				if err := s.SendKey(host, action, '5'); err != nil {
					t.Fatal(err)
				}
			}
			s.SkipToNextDeadline()
			if _, err := s.Tick(host, 0); err != nil {
				t.Fatal(err)
			}
			// Only the native fixture schedules a frame. The descriptor
			// fixture is idle after startApp, so only the round ends.
			if name == "native" && yields == 0 || rounds != 1 || len(s.HeldKeys()) > 0 {
				t.Fatalf("yields=%d rounds=%d holds=%v", yields, rounds, s.HeldKeys())
			}
			before := yields
			if _, err := s.Tick(t.Context(), 0); err != nil || yields != before {
				t.Fatalf("hook survived the host turn: %v", err)
			}
		})
	}
}

func TestScheduledScriptKey(t *testing.T) {
	s, err := Start(t.Context(), scriptArchiveFixture(t), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	host := s.NewInputContext(t.Context())
	if host == nil {
		t.Fatal("no script scheduling")
	}
	turns := 0
	host.Yield = func() { turns++ }
	if err := s.SendKey(host, KeyPress, '5'); err != nil || turns == 0 {
		t.Fatalf("send: %v, turns=%d", err, turns)
	}
}

func TestScheduledJ2MEKeyAndRepaint(t *testing.T) {
	s, err := Start(t.Context(), sktFixture(t), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	host := s.NewInputContext(t.Context())
	if host == nil {
		t.Fatal("no MIDlet scheduling")
	}
	turns := 0
	host.Yield = func() { turns++ }
	if err := s.SendKey(host, KeyPress, '5'); err != nil || turns < 2 {
		t.Fatalf("press and paint: %v, turns=%d", err, turns)
	}
	before := turns
	if err := s.SendKey(t.Context(), KeyRelease, '5'); err != nil || turns != before {
		t.Fatalf("ordinary release: %v, turns=%d", err, turns)
	}
	value, err := s.sktRuntime().VM.InvokeStatic("CanvasMIDlet", "keyEvents", "()I")
	if err != nil {
		t.Fatal(err)
	}
	if events, err := value.Int32(); err != nil || events != 12 {
		t.Fatalf("MIDlet saw %d: %v", events, err)
	}
}

func TestScheduledKeySlotsWaitForPendingInputOrDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pending := false
		host := &InputContext{Context: t.Context(), QueueKeys: func(int) {}, Pending: func() bool { return pending }}
		next, stop := pullCall(host, func(ctx context.Context) {
			_, input := takeInputPoll(ctx)
			input.QueueKeys(2)
			pending = true
			input.QueueKeys(3)
			pending = false
			time.Sleep(foregroundSlice)
			input.QueueKeys(4)
		})
		defer stop()
		if got, ok := next(); !ok || got != (boundary{keySlots: 3}) {
			t.Fatalf("pending input: %+v", got)
		}
		if got, ok := next(); !ok || got != (boundary{expired: true, keySlots: 4}) {
			t.Fatalf("expired slice: %+v", got)
		}
		if _, more := next(); more {
			t.Fatal("unexpected extra turn")
		}
	})
}

func BenchmarkEmptyKeySlots(b *testing.B) {
	host := &InputContext{Context: b.Context(), QueueKeys: func(int) {}, Pending: func() bool { return false }}
	s := &Session{}
	run := func(ctx context.Context) error {
		_, input := takeInputPoll(ctx)
		for range 64 {
			input.QueueKeys(2)
		}
		return nil
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := s.foreground(host, run); err != nil {
			b.Fatal(err)
		}
	}
}
