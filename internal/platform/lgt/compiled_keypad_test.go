package lgt

import (
	"errors"
	"testing"

	"github.com/movingwoo/wfeature/internal/backend"
)

func TestCompiledKeypadUsesTheGuestLimitAndRejectsAnOldField(t *testing.T) {
	client := fixtureClient(t)
	object, _ := client.heap.allocate(20)
	data, _ := client.heap.allocate(16)
	for off, value := range map[uint32]uint32{8: data, 12: 8, 16: 0} {
		if err := client.writeWord(object+off, value); err != nil {
			t.Fatal(err)
		}
	}
	// Store the new length and terminate at that UTF-16 index.
	setter := installThumb(t, client, 0x6101, 0x6882, 0x0049, 0x2300, 0x5253, 0x4770)
	field := compiledField{buffer: object, limit: 3, caller: 1}
	k := &compiledKeypad{setLength: setter, pending: field}
	client.compiledKeypad = k
	session := &Session{client: client}
	client.publishCompiledField()
	edit, err := k.editor(session)
	if err != nil || edit.Text != "" || edit.MaxLength != 3 || edit.Append {
		t.Fatalf("editor = %+v, %v", edit, err)
	}
	for _, invalid := range []string{"1234", "A\n", "🙂"} {
		if err := edit.Commit(t.Context(), invalid); !errors.Is(err, backend.ErrInvalidTextInput) {
			t.Fatalf("commit %q = %v", invalid, err)
		}
	}
	if err := edit.Commit(t.Context(), "\ud55c\ubcc4"); err != nil {
		t.Fatal(err)
	}
	next, err := k.editor(session)
	if err != nil || next.Text != "\ud55c\ubcc4" {
		t.Fatalf("edited field = %+v, %v", next, err)
	}
	if err := next.Commit(t.Context(), "\uac00"); err != nil {
		t.Fatal(err)
	}
	edit, err = k.editor(session)
	if err != nil || edit.Text != "\uac00" {
		t.Fatalf("replaced field = %+v, %v", edit, err)
	}
	client.publishCompiledField()
	k.pending = field
	client.publishCompiledField()
	if err := edit.Commit(t.Context(), "B"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("editor from a previous screen = %v", err)
	}
	if err := client.writeWord(object+8, fixtureTextBase); err != nil {
		t.Fatal(err)
	}
	if _, err := k.editor(session); !errors.Is(err, backend.ErrNoTextInput) {
		t.Fatalf("editor with a code pointer as its buffer = %v", err)
	}
	if err := client.writeWord(object+8, data); err != nil {
		t.Fatal(err)
	}
	client.clet.HandleEvent = installThumbAt(t, client, 64, 0x2000, 0x4770)
	for _, kind := range []uint32{EventKeyPressed, EventKeyReleased, EventKeyRepeated} {
		edit, err := session.TextInput(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		client.SendEvent(kind, '7', 0)
		if _, err := session.TextInput(t.Context()); !errors.Is(err, backend.ErrNoTextInput) {
			t.Errorf("open with queued key %d: %v", kind, err)
		}
		if err := edit.Commit(t.Context(), "X"); !errors.Is(err, backend.ErrTextInputChanged) {
			t.Errorf("commit with queued key %d: %v", kind, err)
		}
		if err := client.deliverEvents(t.Context()); err != nil {
			t.Fatal(err)
		}
		k.pending = field
		client.publishCompiledField()
		if err := edit.Commit(t.Context(), "X"); !errors.Is(err, backend.ErrTextInputChanged) {
			t.Errorf("old edit after key %d and repaint: %v", kind, err)
		}
		current, err := session.TextInput(t.Context())
		if err != nil || current.Text != "\uac00" {
			t.Fatalf("field after key %d: %+v, %v", kind, current, err)
		}
	}
	edit, err = k.editor(session)
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := edit.Commit(t.Context(), "B"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("editor from a closed session = %v", err)
	}
}
