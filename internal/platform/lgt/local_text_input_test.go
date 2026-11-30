package lgt

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
	"github.com/movingwoo/wfeature/internal/testlocal"
)

func TestLocalCompiledKeypadProfile(t *testing.T) {
	data, err := os.ReadFile(testlocal.Value(t, "WFEATURE_LGT_COMPILED_KEYPAD_ARCHIVE", "a Clet with a compiled keypad profile"))
	if err != nil {
		t.Fatal(err)
	}
	options := SessionOptions{SaveRoot: t.TempDir()}
	s, err := StartSession(t.Context(), data, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	wait := func(n int) {
		t.Helper()
		for range n {
			if err := s.Tick(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
	}
	key := func(code int32, ticks int) {
		s.SendKey(true, uint32(code))
		wait(1)
		s.SendKey(false, uint32(code))
		wait(ticks + 1)
	}
	wait(100)
	for _, delay := range []int{105, 80, 60, 60, 60, 60, 60, 60, 60} {
		key(wipicrt.KeyFire, delay)
	}
	field := func(want string) *backend.TextInput {
		t.Helper()
		edit, err := s.TextInput(t.Context())
		if err != nil || edit.Append || edit.MaxLength != 10 || edit.Text != want {
			t.Fatalf("profile field = %+v, %v; want %q with a 10-character limit", edit, err, want)
		}
		return edit
	}
	first := field("")
	if err := first.Commit(t.Context(), "\uac00\ub098\ub2e4\ub77c\ub9c8\ubc14\uc0ac\uc544\uc790\ucc28"); err != nil {
		t.Fatal(err)
	}
	wait(5)
	first = field("\uac00\ub098\ub2e4\ub77c\ub9c8\ubc14\uc0ac\uc544\uc790\ucc28")
	if err := first.Commit(t.Context(), "\ud55c\ubcc4"); err != nil {
		t.Fatal(err)
	}
	wait(5)
	checkpoint, err := s.CaptureCheckpoint(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := PrepareSessionCheckpoint(data, checkpoint, options)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := prepared.Commit(t.Context(), s, s.client.saveStore)
	if err != nil {
		prepared.Discard()
		t.Fatal(err)
	}
	s = restored
	wait(5)
	first = field("\ud55c\ubcc4")
	key(wipicrt.KeyFire, 15)
	if err := first.Commit(t.Context(), "stale"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("edit after the selection moved = %v", err)
	}
	second := field("")
	if err := second.Commit(t.Context(), "\ubcf4\ub77c"); err != nil {
		t.Fatal(err)
	}
	wait(5)
	field("\ubcf4\ub77c")
	key(wipicrt.KeyFire, 15)
	if _, err := s.TextInput(t.Context()); !errors.Is(err, backend.ErrNoTextInput) {
		t.Fatalf("editor on a date selector = %v", err)
	}
}
