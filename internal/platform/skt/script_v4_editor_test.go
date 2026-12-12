package skt

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/sgsvm"
)

func TestWideEditorLimitsAndCommit(t *testing.T) {
	program := &sgsvm.Program{Wide: &sgsvm.WideProgram{Variables: [][]int32{{0}, {0}, {0}, {0}}}, Resources: []sgsvm.Resource{{Data: []byte("Title")}, {Mutable: true, Data: []byte("5\x00")}}}
	vm := sgsvm.NewWide(program, nil)
	s := &ScriptSession{wide: vm, archive: &Archive{Script: program}}
	for _, v := range []int32{0, 1, 3, 1} {
		if err := vm.Push(v); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.openWideEditor(vm); err != nil {
		t.Fatal(err)
	}
	field, err := s.TextInput(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if field.Text != "5" || field.InputMode != "numeric" {
		t.Fatalf("editor %q %q", field.Text, field.InputMode)
	}
	for _, candidate := range []string{"1234", "abc", "１"} {
		if err := field.Commit(context.Background(), candidate); !errors.Is(err, backend.ErrInvalidTextInput) {
			t.Fatalf("accepted %q: %v", candidate, err)
		}
	}
	if err := field.Commit(t.Context(), "678"); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(vm.Resources[1].Data, []byte("678\x00")) || vm.Variables[0][0] != 2 {
		t.Fatal("editor result or callback parameter lost")
	}
	if err := field.Commit(t.Context(), "0"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatal("accepted stale edit")
	}
}

func TestWideEditorPreservesGuestResultBuffer(t *testing.T) {
	// The completion event copies a fixed-size record even when the player
	// enters a shorter name. Bytes beyond the field belong to the program.
	for _, tc := range []struct {
		initial, want []byte
	}{
		{[]byte{'O', 'l', 'd', 0, 1, 2, 0, 0x7f}, []byte{0xc7, 0xd1, 0xba, 0xb0, 0, 0, 0, 0x7f}},
		{[]byte{0, 0}, []byte{0xc7, 0xd1, 0xba, 0xb0, 0, 0, 0}},
	} {
		program := &sgsvm.Program{
			Wide:      &sgsvm.WideProgram{Variables: [][]int32{{0}, {0}, {0}, {0}}},
			Resources: []sgsvm.Resource{{Data: []byte("Name")}, {Mutable: true, Data: tc.initial}},
		}
		vm := sgsvm.NewWide(program, nil)
		s := &ScriptSession{wide: vm, archive: &Archive{Script: program}, wideEditor: &wideEditor{media: 1, limit: 6}}
		field, err := s.TextInput(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if err := field.Commit(t.Context(), "\ud55c\ubcc4"); err != nil {
			t.Fatal(err)
		}
		// The guest trims the returned name in place, then copies all six
		// bytes of the field into its record.
		for _, arg := range []int32{1, 1, 0, 4} {
			if err := vm.Push(arg); err != nil {
				t.Fatal(err)
			}
		}
		if handled, err := s.wideStrings(0xa2, vm); err != nil || !handled {
			t.Fatalf("guest substring: %v", err)
		}
		if _, err := wideMediaSpan(vm, 1, 0, 6, false); err != nil {
			t.Fatal(err)
		}
		if got := vm.Resources[1].Data; !bytes.Equal(got, tc.want) {
			t.Fatalf("initial %x, result %x, want %x", tc.initial, got, tc.want)
		}
	}
}

func TestWideEditorFailedCompletionSpendsEdit(t *testing.T) {
	program := &sgsvm.Program{
		Data: []byte{0, 0, 0x92, 0, 1, 0}, CodeStart: 2, CodeEnd: 6,
		Wide:      &sgsvm.WideProgram{Variables: [][]int32{{0}, {0}, {0}, {0}}},
		Resources: []sgsvm.Resource{{Mutable: true}},
	}
	program.Wide.Entries[6] = 2
	cause := errors.New("completion event failed")
	vm := sgsvm.NewWide(program, func(uint16, *sgsvm.WideVM) error { return cause })
	s := &ScriptSession{wide: vm, archive: &Archive{Script: program}, wideEditor: &wideEditor{limit: 3}}
	field, err := s.TextInput(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := field.Commit(t.Context(), "A"); !errors.Is(err, backend.ErrTextInputChanged) || !errors.Is(err, cause) {
		t.Fatalf("completion error = %v", err)
	}
	if vm.Resources[0].Data[0] != 'A' || s.wideEditor != nil {
		t.Fatal("guest did not consume the edit before the event failed")
	}
}
