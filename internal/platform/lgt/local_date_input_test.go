package lgt

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/testlocal"
)

func TestLocalCompiledDateInput(t *testing.T) {
	paths := filepath.SplitList(testlocal.Value(t, "WFEATURE_LGT_DATE_ARCHIVES", "the two native date-entry archives"))
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		save := t.TempDir()
		for _, value := range []string{"19900228", "19880229"} {
			s, err := StartSession(t.Context(), data, SessionOptions{SaveRoot: save})
			if err != nil {
				t.Fatal(err)
			}
			wait := func(n int) {
				t.Helper()
				for range n {
					if err := s.Tick(t.Context()); err != nil {
						t.Fatal(err)
					}
				}
			}
			key := func(k int32) {
				t.Helper()
				s.SendKey(true, uint32(k))
				wait(3)
				s.SendKey(false, uint32(k))
				wait(45)
			}
			field := func(want string) *backend.TextInput {
				t.Helper()
				edit, err := s.TextInput(t.Context())
				if err != nil || edit.Text != want || edit.InputMode != "numeric" || edit.Append || edit.MaxLength != 8 {
					t.Fatalf("date editor: %+v, %v; want %q", edit, err, want)
				}
				return edit
			}
			wait(45)
			if _, err := s.TextInput(t.Context()); !errors.Is(err, backend.ErrNoTextInput) {
				t.Fatalf("title screen offered a date: %v", err)
			}
			for _, k := range []int32{-5, -5, -6, -5, -4, -5, '5', -5} {
				key(k)
			}
			old := field("")
			key('1')
			key(-16)
			if err := old.Commit(t.Context(), value); !errors.Is(err, backend.ErrTextInputChanged) {
				t.Fatalf("reused edit after typing and deleting: %v", err)
			}
			edit := field("")
			if err := edit.Commit(t.Context(), "year"); !errors.Is(err, backend.ErrInvalidTextInput) {
				t.Fatalf("accepted nondigits: %v", err)
			}
			if err := edit.Commit(t.Context(), "19901301"); !errors.Is(err, backend.ErrTextInputChanged) || !errors.Is(err, backend.ErrInvalidTextInput) {
				t.Fatalf("invalid month after a delivered prefix: %v", err)
			}
			if err := edit.Commit(t.Context(), value); !errors.Is(err, backend.ErrTextInputChanged) {
				t.Fatalf("reused partially delivered date: %v", err)
			}
			edit = field("19901")
			if err := edit.Commit(t.Context(), "19900101"); err != nil {
				t.Fatal(err)
			}
			if err := edit.Commit(t.Context(), value); !errors.Is(err, backend.ErrTextInputChanged) {
				t.Fatalf("reused completed date edit: %v", err)
			}
			edit = field("19900101")
			if err := edit.Commit(t.Context(), value); err != nil {
				t.Fatal(err)
			}
			wait(6)
			field(value)
			before := s.FrameDigest()
			key(-5)
			if _, err := s.TextInput(t.Context()); !errors.Is(err, backend.ErrNoTextInput) {
				t.Fatalf("results still offered input: %v", err)
			}
			if s.FrameDigest() == before {
				t.Fatal("OK did not draw the calculation result")
			}
			if err := s.Close(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
	}
}
