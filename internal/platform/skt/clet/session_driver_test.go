package clet

import (
	"encoding/binary"
	"testing"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/testfixture"
)

func TestPointerEventHandsTheGuestTwoCoordinates(t *testing.T) {
	program := fixtureProgram(t, testfixture.SKTCletOptions{})
	program.PointerEvents = true
	// A Thumb handler records r0 and the two words addressed by r1.
	offset := (len(program.Code) + 3) &^ 3
	program.Code = append(program.Code, make([]byte, offset-len(program.Code))...)
	program.Entries.Event = ImageBase + uint32(offset) + 1
	for _, op := range []uint16{0x4b03, 0x6018, 0x6808, 0x6058, 0x6848, 0x6098, 0x4770, 0x46c0} {
		program.Code = binary.LittleEndian.AppendUint16(program.Code, op)
	}
	record := program.DataAddress + 0xf0
	program.Code = binary.LittleEndian.AppendUint32(program.Code, record)
	store, _ := backend.NewMemorySaveStore(nil)
	session := fixtureSession(t, program, store)
	defer session.Close()
	if !session.HasPointer() {
		t.Fatal("the session did not offer its pointer handler")
	}
	initial := session.Client.runtime.Arena.Cursor
	for n, kind := range []int32{23, 25, 24} {
		x, y := int32(7+n), int32(21+n)
		if err := session.SendPointer(t.Context(), kind, x, y); err != nil {
			t.Fatal(err)
		}
		for i, expected := range []int32{kind, x, y} {
			got, err := session.Client.runtime.ReadWord(record + uint32(4*i))
			if err != nil || got != uint32(expected) {
				t.Fatalf("event %d word %d = %d, %v; want %d", kind, i, got, err, expected)
			}
		}
	}
	if session.Client.runtime.Arena.Cursor > initial+8 {
		t.Fatal("successive pointer callbacks leaked their temporary coordinate buffers")
	}
}
