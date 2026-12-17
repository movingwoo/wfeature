package session

import (
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/testfixture"
)

func TestKeyYieldsBeforeCommittingItsGuestWrite(t *testing.T) {
	archive := sktCletArchive(t, testfixture.SKTCletOptions{LongKey: true})
	store, _ := backend.NewMemorySaveStore(nil)
	s := sktCletStart(t, archive, store)
	defer s.Close()
	count, calls := 0, 0
	ctx := s.NewInputContext(t.Context())
	ctx.Yield = func() {
		calls++
		if sktCletWord(t, s, testfixture.SKTCletLastKey) == 0 {
			count++
		}
	}
	if err := s.SendKey(ctx, KeyPress, '1'); err != nil {
		t.Fatal(err)
	}
	if count < 3 || sktCletWord(t, s, testfixture.SKTCletLastKey) != '1' {
		t.Fatalf("press yielded %d times before the write", count)
	}
	before := calls
	if err := s.SendKey(t.Context(), KeyPress, '2'); err != nil {
		t.Fatal(err)
	}
	if calls != before || sktCletWord(t, s, testfixture.SKTCletLastKey) != '2' {
		t.Fatal("the next call retained the previous input owner")
	}
}

func TestPendingInputReturnsAfterOneCompleteCletRound(t *testing.T) {
	archive := sktCletArchive(t, testfixture.SKTCletOptions{})
	store, _ := backend.NewMemorySaveStore(nil)
	s := sktCletStart(t, archive, store)
	defer s.Close()
	if !s.SkipToNextDeadline() {
		t.Fatal("timer not armed")
	}
	before := sktCletWord(t, s, testfixture.SKTCletCounter)
	checks := 0
	ctx := s.NewInputContext(t.Context())
	ctx.Pending = func() bool {
		checks++
		return true
	}
	progress, err := s.Tick(ctx, time.Second)
	if err != nil || progress.Wait != 0 || checks != 1 || sktCletWord(t, s, testfixture.SKTCletCounter) != before+1 {
		t.Fatalf("progress=%+v checks=%d err=%v", progress, checks, err)
	}
}

func TestInputDuringTimerReachesTheSameLGTTick(t *testing.T) {
	archive, err := testfixture.LGTCheckpointArchive()
	if err != nil {
		t.Fatal(err)
	}
	s, err := Start(t.Context(), archive, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var waiting, sent bool
	ctx := s.NewInputContext(t.Context())
	ctx.Yield = func() { waiting = true }
	ctx.QueueKeys = func(room int) {
		if room > 0 && waiting && !sent {
			sent = true
			if err := s.SendKey(t.Context(), KeyPress, '3'); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i := 0; i < 3 && !waiting; i++ {
		if _, err := s.Tick(ctx, time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if !sent || lgtCheckpointWord(t, s, testfixture.LGTCheckpointLastKey) != '3' {
		t.Fatalf("timer yielded=%t key sent=%t, want delivery before the tick returns", waiting, sent)
	}
}
