package ktf

import (
	"errors"
	"os"
	"testing"
	"time"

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
		SaveRoot: root, Clock: wipicrt.NewManualClock(time.Time{}),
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
	s := startLocalSession(t, "WFEATURE_KTF_FOCUSED_KEYPAD", t.TempDir())
	defer s.Close()
	if _, err := tickFor(s, 195); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		localSessionKey(t, s, KeyFire, 60)
	}
	localSessionKey(t, s, KeyHash, 80)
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
