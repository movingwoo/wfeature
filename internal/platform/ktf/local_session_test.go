package ktf

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
	"github.com/movingwoo/wfeature/internal/testlocal"
)

func startLocalSession(t *testing.T, env, root string) *Session {
	t.Helper()
	data, err := os.ReadFile(testlocal.Value(t, env, "the local descriptor archive"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := StartSession(t.Context(), data, SessionOptions{
		SaveStore: backend.NewDirectorySaveStore(root), Clock: wipicrt.NewManualClock(time.Time{}),
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func localSessionKey(t *testing.T, s *Session, key int32, wait int) {
	t.Helper()
	for _, action := range []int32{KeyPressed, KeyReleased} {
		if err := s.SendKey(t.Context(), action, key); err != nil {
			t.Fatal(err)
		}
		ticks := 3
		if action == KeyReleased {
			ticks = wait
		}
		if _, err := tickFor(s, ticks); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLocalImmediateDialError(t *testing.T) {
	const env = "WFEATURE_KTF_OFFLINE_CLIENT"
	root := t.TempDir()
	// The installation notice deliberately ends the first process.
	t.Run("installation", func(t *testing.T) {
		s := startLocalSession(t, env, root)
		defer s.Close()
		if _, err := tickFor(s, 120); err != nil {
			t.Fatal(err)
		}
		err := s.SendKey(t.Context(), KeyPressed, KeyFire)
		if err == nil {
			_, err = tickFor(s, 20)
		}
		if !errors.Is(err, ErrGuestExited) {
			t.Fatalf("installation exit: %v", err)
		}
	})
	s := startLocalSession(t, env, root)
	defer s.Close()
	if _, err := tickFor(s, 110); err != nil {
		t.Fatal(err)
	}
	for _, wait := range []int{75, 2250, 310, 360, 230, 320, 310} {
		localSessionKey(t, s, KeyFire, wait)
	}
	counts := s.Diagnostics().Counts
	if counts["wipic net connect refused"] != 1 || counts["wipic net close"] != 1 ||
		counts["wipic net function 2 refused"] != 0 {
		t.Fatal("expected one immediate failure, one close and no socket attempt")
	}
}

func TestLocalDrawnTextBoxKeys(t *testing.T) {
	for _, mode := range []string{"direct", "saved", "legacy"} {
		t.Run(mode, func(t *testing.T) { checkLocalDrawnTextBoxKeys(t, mode) })
	}
}

func checkLocalDrawnTextBoxKeys(t *testing.T, mode string) {
	const env = "WFEATURE_KTF_FOCUSED_KEYPAD"
	s := startLocalSession(t, env, t.TempDir())
	defer s.Close()
	if _, err := tickFor(s, 195); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		localSessionKey(t, s, KeyFire, 60)
	}
	localSessionKey(t, s, KeyHash, 80)
	if mode != "direct" {
		if mode == "legacy" {
			// Saving again before the first paint retains the older format's
			// absence of a recorded field.
			rt := s.Client.runtime
			rt.restoredTextCard = rt.topCard()
		}
		s = reloadLocalSession(t, s, env)
		defer s.Close()
		if got := s.Client.runtime.drawnTextComponent() != nil; got != (mode == "saved") {
			t.Fatalf("restored field before the first paint: %t", got)
		}
	}
	// The keypad can beat the first repaint after a load.
	localSessionKey(t, s, '2', 30)
	localSessionKey(t, s, '3', 60)
	input, err := s.TextInput(t.Context())
	if err != nil || input.Text != "ad" {
		t.Fatalf("keypad edit: %+v, %v", input, err)
	}
	localSessionKey(t, s, KeyFire, 90)
	if s.Client.runtime.drawnTextComponent() != nil {
		t.Fatal("confirmation did not leave the name field")
	}
}

func reloadLocalSession(t *testing.T, s *Session, env string) *Session {
	t.Helper()
	data, err := os.ReadFile(testlocal.Value(t, env, "the local descriptor archive"))
	if err != nil {
		t.Fatal(err)
	}
	cp, err := s.CaptureCheckpoint(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	opts := s.options
	opts.Clock = wipicrt.NewManualClock(time.Time{})
	prepared, err := PrepareSessionCheckpoint(data, cp, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.Discard()
	live, err := prepared.Commit(t.Context(), s, opts.SaveStore)
	if err != nil {
		t.Fatal(err)
	}
	return live
}

func TestLocalPendingDialCheckpoint(t *testing.T) {
	const env = "WFEATURE_KTF_OFFLINE_CLIENT"
	for _, delay := range []int{50, 3600} {
		root := t.TempDir()
		s := startLocalSession(t, env, root)
		if _, err := tickFor(s, 120); err != nil {
			t.Fatal(err)
		}
		if err := s.SendKey(t.Context(), KeyPressed, KeyFire); !errors.Is(err, ErrGuestExited) {
			t.Fatalf("installation exit: %v", err)
		}
		s.Close()
		s = startLocalSession(t, env, root)
		// Reproduce the earlier callback path, both in transit and timed out.
		s.Client.runtime.Client.Platform.ImmediateDialError = false
		if _, err := tickFor(s, 110); err != nil {
			t.Fatal(err)
		}
		for _, wait := range []int{75, 2250, 310, 360, 230, 320, delay} {
			localSessionKey(t, s, KeyFire, wait)
		}
		restored := reloadLocalSession(t, s, env)
		s.Close()
		if _, err := tickFor(restored, 350); err != nil {
			t.Fatal(err)
		}
		before := restored.Diagnostics().Counts["wipic net close"]
		request, err := restored.Client.runtime.ReadWord(0x22487c)
		if err != nil || request != 0 {
			t.Fatalf("delay %d: pending request %d after load: %v", delay, request, err)
		}
		localSessionKey(t, restored, KeyFire, 210)
		after := restored.Diagnostics().Counts["wipic net close"]
		restored.Close()
		if before != after {
			t.Fatalf("delay %d: connection closed repeatedly after load (%d to %d)", delay, before, after)
		}
	}
}
