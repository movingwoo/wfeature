package skt_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/platform/skt"
	"github.com/movingwoo/wfeature/internal/session"
	"github.com/movingwoo/wfeature/internal/testlocal"
)

// The Canvas focuses its vendor field while the logo is still playing. The
// same Canvas later switches between two name fields and a date selector.
func TestLocalCanvasNameForm(t *testing.T) {
	data, err := os.ReadFile(testlocal.Value(t, "WFEATURE_SKT_CANVAS_NAME_ARCHIVE", "the local two-name Canvas"))
	if err != nil {
		t.Fatal(err)
	}
	saves := backend.NewDirectorySaveStore(t.TempDir())
	for _, phase := range []string{"first", "second"} {
		t.Run(phase, func(t *testing.T) {
			ctx := context.Background()
			s, err := session.Start(ctx, data, session.Options{SaveStore: saves})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			step := func(n int) {
				t.Helper()
				for range n {
					status, err := s.Tick(ctx, 16*time.Millisecond)
					if err != nil || status.Exited {
						t.Fatalf("tick: %+v, %v", status, err)
					}
					if status.Wait > 0 {
						time.Sleep(min(status.Wait, 8*time.Millisecond))
					}
				}
			}
			key := func(code int32) {
				t.Helper()
				if err := s.SendKey(ctx, session.KeyPress, code); err != nil {
					t.Fatal(err)
				}
				step(3)
				if err := s.SendKey(ctx, session.KeyRelease, code); err != nil {
					t.Fatal(err)
				}
				step(70)
			}
			step(45)
			closed := func() {
				t.Helper()
				if _, err := s.TextInput(ctx); !errors.Is(err, backend.ErrNoTextInput) {
					t.Fatalf("editor outside name screen: %v", err)
				}
			}
			closed()
			var first *backend.TextInput
			for range 50 {
				key(skt.KeyCodeFire)
				step(160)
				first, err = s.TextInput(ctx)
				if err == nil {
					break
				}
				if !errors.Is(err, backend.ErrNoTextInput) {
					t.Fatal(err)
				}
			}
			if first == nil || first.MaxLength != 4 {
				t.Fatalf("first field: %+v, %v", first, err)
			}
			const one, two = "\ud55c\ubcc4\uc774", "\ubcf4\ub77c\ubcc4"
			if err := first.Commit(ctx, one); err != nil {
				t.Fatal(err)
			}
			key(skt.KeyCodeDown)
			second, err := s.TextInput(ctx)
			if err != nil || second.Text == one {
				t.Fatalf("second field: %+v, %v", second, err)
			}
			if err := first.Commit(ctx, "old"); !errors.Is(err, backend.ErrTextInputChanged) {
				t.Fatalf("first field survived selection change: %v", err)
			}
			if err := second.Commit(ctx, two); err != nil {
				t.Fatal(err)
			}
			key(skt.KeyCodeUp)
			check, err := s.TextInput(ctx)
			if err != nil || check.Text != one {
				t.Fatalf("game retained first name: %+v, %v", check, err)
			}
			key(skt.KeyCodeDown)
			check, err = s.TextInput(ctx)
			if err != nil || check.Text != two {
				t.Fatalf("game retained second name: %+v, %v", check, err)
			}
			key(skt.KeyCodeFire)
			closed()
			if err := check.Commit(ctx, "old"); !errors.Is(err, backend.ErrTextInputChanged) {
				t.Fatalf("date selector accepted name edit: %v", err)
			}
		})
	}
}
