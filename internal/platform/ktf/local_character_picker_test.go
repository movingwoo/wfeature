package ktf

import (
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

// The private name screen shares a card with its menu and confirmation dialog.
// Physical direction keys and Host entry must operate on the same five letters.
func TestLocalCharacterPicker(t *testing.T) {
	data, err := os.ReadFile(testlocal.Value(t, "WFEATURE_KTF_CHARACTER_PICKER_ARCHIVE", "the local character-picker archive"))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for _, phase := range []string{"first", "second"} {
		t.Run(phase, func(t *testing.T) {
			ctx := context.Background()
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
				step(3)
				if err := s.SendKey(ctx, KeyReleased, code); err != nil {
					t.Fatal(err)
				}
				step(45)
			}
			closed := func() {
				t.Helper()
				if _, err := s.TextInput(ctx); !errors.Is(err, backend.ErrNoTextInput) {
					t.Fatalf("outside name entry: %v", err)
				}
			}
			step(45)
			closed()
			if phase == "second" {
				for range 4 {
					key(wipicrt.KeyFire)
				}
				closed()
				cl := s.Client
				card, ok := cl.vm.AOTObjectAddress(cl.runtime.topCard())
				if !ok {
					t.Fatal("resumed card has no guest address")
				}
				owner, err := cl.runtime.ReadWord(card + javaInstanceSize + javaInstanceHeader + 0x54)
				if err != nil {
					t.Fatal(err)
				}
				letters := cl.cardArray(owner+javaInstanceSize+javaInstanceHeader, 0x18, "[C")
				if letters == nil {
					t.Fatal("resumed name buffer is missing")
				}
				want := "S AC  "
				for i := range len(want) {
					letter, err := letters.Load(i)
					if err != nil || letter != jvm.IntValue(int32(want[i])) {
						t.Fatalf("resumed name cell %d = %v, %v", i, letter, err)
					}
				}
				return
			}
			for _, k := range []int32{wipicrt.KeyFire, wipicrt.KeyFire, wipicrt.KeyLeftSoft, wipicrt.KeyFire, wipicrt.KeyRight} {
				key(k)
			}
			input, err := s.TextInput(ctx)
			if err != nil || input.MaxLength != 5 {
				t.Fatalf("name field: %+v, %v", input, err)
			}
			key(wipicrt.KeyDown)
			if err := input.Commit(ctx, "NO"); !errors.Is(err, backend.ErrTextInputChanged) {
				t.Fatalf("old field after direction key: %v", err)
			}
			input, err = s.TextInput(ctx)
			if err != nil || input.Text != "A" {
				t.Fatalf("first keypad letter: %+v, %v", input, err)
			}
			for _, bad := range []string{"ABCDEF", "a", "\ud55c", "A7"} {
				if err := input.Commit(ctx, bad); !errors.Is(err, backend.ErrInvalidTextInput) {
					t.Fatalf("value %q: %v", bad, err)
				}
			}
			if err := input.Commit(ctx, "R AC"); err != nil {
				t.Fatal(err)
			}
			step(45)
			key(wipicrt.KeyDown)
			next, err := s.TextInput(ctx)
			if err != nil || next.Text != "S AC" {
				t.Fatalf("keypad after Host entry: %+v, %v", next, err)
			}
			key(wipicrt.KeyFire)
			closed()
			if err := next.Commit(ctx, "OLD"); !errors.Is(err, backend.ErrTextInputChanged) {
				t.Fatalf("after guest confirmation: %v", err)
			}
			key('1')
			closed()
		})
	}
}
