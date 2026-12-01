package lgt

import (
	"errors"
	"testing"

	"github.com/movingwoo/wfeature/internal/armcore"
	"github.com/movingwoo/wfeature/internal/backend"
)

func TestDateKeypadChecksRecordAndPendingInput(t *testing.T) {
	client := &Client{core: armcore.NewCore(armcore.CoreOptions{})}
	s := &Session{client: client}
	k := &dateKeypad{mode: 0x2000, scene: 0x2004, sceneValue: 3, result: 0x2008,
		part: 0x200c, cursor: 0x2010, digits: [3]uint32{0x2020, 0x2024, 0x2028}}
	client.dateKeypad = k
	mem := client.core.Memory()
	if err := mem.Map(0x2000, 4096, armcore.PermissionReadWrite); err != nil {
		t.Fatal(err)
	}
	put := func(address uint32, data ...byte) {
		t.Helper()
		if err := mem.Write(address, data); err != nil {
			t.Fatal(err)
		}
	}
	put(k.scene, 3)
	put(k.cursor, 1)
	put(k.digits[0], 0xff, 0xff, 9, 1)
	put(k.digits[1], 0xff, 0xff)
	put(k.digits[2], 0xff, 0xff)
	field := k.editor(s)
	if field == nil || field.Text != "19" {
		t.Fatalf("partial date = %+v", field)
	}
	put(k.digits[1], 2)
	if k.editor(s) != nil {
		t.Fatal("offered a record containing digits after the cursor")
	}
	put(k.digits[1], 0xff)
	client.SendEvent(EventKeyPressed, '8', 0)
	if k.editor(s) != nil {
		t.Fatal("offered an edit over a queued keypad event")
	}
	if err := field.Commit(t.Context(), "19"); !errors.Is(err, backend.ErrTextInputChanged) {
		t.Fatalf("committed over a queued key: %v", err)
	}
}
