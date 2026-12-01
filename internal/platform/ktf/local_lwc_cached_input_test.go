package ktf

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/jvm"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
	"github.com/movingwoo/wfeature/internal/testlocal"
)

// These clients give a field focus at initialization, then paint a copy of its
// string only after entering their two-field form. The copy feeds confirmation.
func TestLocalCardCachedText(t *testing.T) {
	data, err := os.ReadFile(testlocal.Value(t, "WFEATURE_KTF_CACHED_TEXT_ARCHIVE", "either local two-field revision"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	root := t.TempDir()
	for _, phase := range []string{"first", "second"} {
		t.Run(phase, func(t *testing.T) {
			s, err := StartSession(ctx, data, SessionOptions{SaveRoot: root, Clock: wipicrt.NewManualClock(time.Time{})})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			step := func(n int) {
				t.Helper()
				for range n {
					s.SkipToNextDeadline()
					if _, err := s.Tick(ctx); err != nil {
						t.Fatal(err)
					}
				}
			}
			key := func(code int32) {
				t.Helper()
				if err := s.SendKey(ctx, KeyPressed, code); err != nil {
					t.Fatal(err)
				}
				step(5)
				if err := s.SendKey(ctx, KeyReleased, code); err != nil {
					t.Fatal(err)
				}
				step(85)
			}
			closed := func() {
				t.Helper()
				if _, err := s.TextInput(ctx); !errors.Is(err, backend.ErrNoTextInput) {
					t.Fatalf("text input outside the form: %v", err)
				}
			}
			step(245)
			closed()
			for range 3 {
				key(wipicrt.KeyFire)
			}
			step(300)
			for range 7 {
				key(wipicrt.KeyFire)
			}
			key(wipicrt.KeyStar)
			for i, text := range []string{"\ud55c\ubcc4", "\ubcf4\ub77c"} {
				edit, err := s.TextInput(ctx)
				if err != nil || edit.Text != "" || edit.MaxLength != 4 {
					t.Fatalf("field %d: %v, %v", i, edit, err)
				}
				before, w, h, _ := s.Frame()
				if i == 1 {
					// A checkpoint written before the card copy was updated
					// can already contain the requested component text.
					field := s.Client.runtime.runtimeObjects["lwc:focus"]
					field.Fields[componentTextField] = jvm.ReferenceValue(s.Client.vm.NewString(text))
					edit, err = s.TextInput(ctx)
					if err != nil || edit.Text != text {
						t.Fatalf("component-only edit: %v, %v", edit, err)
					}
				}
				if err := edit.Commit(ctx, text); err != nil {
					t.Fatal(err)
				}
				step(45)
				after, _, _, _ := s.Frame()
				y := h - 200
				if w == 176 {
					y = 56
				}
				y += 36 * i
				if y < 0 || y+16 >= h || bytes.Equal(before[y*w*4:(y+16)*w*4], after[y*w*4:(y+16)*w*4]) {
					t.Fatalf("field %d did not draw its new text", i)
				}
				key(wipicrt.KeyFire)
				if err := edit.Commit(ctx, "X"); !errors.Is(err, backend.ErrTextInputChanged) {
					t.Fatalf("field %d after confirmation: %v", i, err)
				}
			}
			closed()
		})
	}
}
