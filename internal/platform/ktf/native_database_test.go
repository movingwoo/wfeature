package ktf

import (
	"encoding/binary"
	"testing"
)

func TestNativeDatabaseRecordSurvivesAnotherLaunch(t *testing.T) {
	store := newNativeSaveFixtureStore(t)
	start := func() (*NativePlatform, NativeSlotHandler, uint32) {
		p := newTestNativePlatform(t, nil)
		p.AttachSaves(store)
		return p, servedSlot(t, p, nativeInterfaceSurface(0x01001008), 8), nativeString(t, p, "state")
	}
	p, open, name := start()
	if nativeCall(t, open, 0, name, 0, 0) != 0 {
		t.Fatal("absent database opened")
	}
	db := nativeCall(t, open, 0, name, 1, 0)
	if db == 0 {
		t.Fatal("database not created")
	}
	field, err := p.client.Allocate(16)
	if err != nil {
		t.Fatal(err)
	}
	buf := []byte{2, 20, 2, 0, 0, 0, 0, 0, 0x34, 0x12}
	binary.LittleEndian.PutUint32(buf[4:], field+8)
	if err := p.client.core.Memory().Write(field, buf); err != nil {
		t.Fatal(err)
	}
	record := nativeCall(t, servedSlot(t, p, nativeInterfaceSurface(nativeDBHandle), 0x18), db, field, 1)
	if record == 0 {
		t.Fatal("record not created")
	}
	p.FlushSaves()
	q, open, other := start()
	db = nativeCall(t, open, 0, other, 0, 0)
	record = nativeCall(t, servedSlot(t, q, nativeInterfaceSurface(nativeDBHandle), 0x10), db)
	out, err := q.client.Allocate(12)
	if err != nil {
		t.Fatal(err)
	}
	rs := nativeInterfaceSurface(nativeDBRecord)
	if got := nativeCall(t, servedSlot(t, q, rs, 0x18), record, out, out+4); got != 2 {
		t.Fatalf("field type %d", got)
	}
	if got := nativeCall(t, servedSlot(t, q, rs, 0x20), record, out+8); got == 0 || binary.LittleEndian.Uint16(nativeRead(t, q, out+8, 2)) != 0x1234 {
		t.Fatal("word value did not survive")
	}
	if nativeCall(t, servedSlot(t, q, nativeInterfaceSurface(nativeDBHandle), 0x10), db) != 0 {
		t.Fatal("record enumerated twice")
	}
}

func TestNativeDatabaseRefusesInvalidFieldAndRecordBoundaries(t *testing.T) {
	for _, data := range [][]byte{
		{1, 0, 0}, {5, 0, 0, 0, 2, 20, 2, 0}, {4, 0, 0, 0, 2, 20, 2, 0},
	} {
		if _, ok := nativeDatabaseRecords(data); ok {
			t.Fatalf("accepted truncated store %x", data)
		}
	}
	p := newTestNativePlatform(t, nil)
	if data, err := p.collectDatabaseFields(^uint32(0)-2, 2); err != nil || data != nil {
		t.Fatalf("wrapped guest range: %x %v", data, err)
	}
	if data, err := p.collectDatabaseFields(0, nativeDBMaxFields+1); err != nil || data != nil {
		t.Fatalf("oversized field table: %x %v", data, err)
	}
}
