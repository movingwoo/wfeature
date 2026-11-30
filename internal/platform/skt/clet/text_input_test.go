package clet

import (
	"errors"
	"testing"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/testfixture"
)

func TestTextInputPartialCompletionSpendsEdit(t *testing.T) {
	program := fixtureProgram(t, testfixture.SKTCletOptions{FieldAtStart: true, ShortCompletionBuffer: true})
	store, _ := backend.NewMemorySaveStore(nil)
	s := fixtureSession(t, program, store)
	defer s.Close()
	fixtureTicks(t, s, 1)
	field, err := s.TextInput(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := field.Commit(t.Context(), "\uac00"); !errors.Is(err, backend.ErrInvalidTextInput) || errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("rejection before delivery must allow correction: %v", err)
	}
	if err := field.Commit(t.Context(), "A\uac00"); !errors.Is(err, backend.ErrTextInputChanged) || !errors.Is(err, backend.ErrInvalidTextInput) {
		t.Fatalf("rejection after the ASCII prefix must spend the edit: %v", err)
	}
	if err := field.Commit(t.Context(), "B"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("reused a spent edit: %v", err)
	}
	var data [2]byte
	if err := s.Client.Core().Memory().Read(testfixture.SKTCletText, data[:]); err != nil || data != [2]byte{'A', 0} {
		t.Fatalf("field after partial completion = %x, error %v", data, err)
	}
}
