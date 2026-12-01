package ktf

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
	"github.com/movingwoo/wfeature/internal/testlocal"
)

// A guest-owned non-modal form embeds its name field inside a GFormComponent.
// Its own visibility and key callbacks initialize and accept the name.
func TestLocalNestedVendorNameForm(t *testing.T) {
	data, err := os.ReadFile(testlocal.Value(t, "WFEATURE_KTF_NESTED_FORM_ARCHIVE", "local nested non-modal name form"))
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
				step(45)
			}
			closed := func() {
				t.Helper()
				if _, err := s.TextInput(ctx); !errors.Is(err, backend.ErrNoTextInput) {
					t.Fatalf("editor outside its form: %v", err)
				}
			}
			step(45)
			for _, code := range []int32{-5, -5, -6, -5, -4, -5, '5', -5, -2} {
				key(code)
			}
			closed()
			key(wipicrt.KeyFire)
			edit, err := s.TextInput(ctx)
			if err != nil || edit.MaxLength != 5 {
				t.Fatalf("editor on shown nested form: %+v, %v", edit, err)
			}
			old := edit.Text
			const name = "\ud55c\ubcc4"
			before, w, h, _ := s.Frame()
			if err := edit.Commit(ctx, name); err != nil {
				t.Fatal(err)
			}
			after, _, _, _ := s.Frame()
			if w < 236 || h < 98 {
				t.Fatalf("guest screen %dx%d", w, h)
			}
			changed := false
			for y := 81; y < 98; y++ {
				lo, hi := (y*w+110)*4, (y*w+236)*4
				changed = changed || !bytes.Equal(before[lo:hi], after[lo:hi])
			}
			if !changed {
				t.Fatal("committed name absent from the displayed field")
			}
			read, err := s.TextInput(ctx)
			if err != nil || read.Text != name {
				t.Fatalf("guest field after commit: %+v, %v", read, err)
			}
			key(wipicrt.KeyFire)
			closed()
			if err := read.Commit(ctx, old); !errors.Is(err, backend.ErrTextInputChanged) {
				t.Fatalf("closed field accepted old edit: %v", err)
			}
			key(wipicrt.KeyFire)
			again, err := s.TextInput(ctx)
			if err != nil || again.Text != name {
				t.Fatalf("guest reopened with %+v, %v; wanted accepted name %q", again, err, name)
			}
			const next = "\ubcf4\ub77c"
			if err := again.Commit(ctx, next); err != nil {
				t.Fatal(err)
			}
			key(wipicrt.KeyLeftSoft)
			still, err := s.TextInput(ctx)
			if err != nil || still.Text != next {
				t.Fatalf("field after unused soft key: %+v, %v", still, err)
			}
			key('2')
			typed, err := s.TextInput(ctx)
			if err != nil || typed.Text != next+"a" {
				t.Fatalf("field after keypad input: %+v, %v", typed, err)
			}
			key(wipicrt.KeyClear)
			if err := still.Commit(ctx, old); !errors.Is(err, backend.ErrTextInputChanged) {
				t.Fatalf("keypad edit and deletion revived a stale edit: %v", err)
			}
			key(wipicrt.KeyRightSoft)
			closed()
			key(wipicrt.KeyFire)
			accepted, err := s.TextInput(ctx)
			if err != nil || accepted.Text != next {
				t.Fatalf("guest soft-key acceptance: %+v, %v", accepted, err)
			}
		})
	}
}
