package ktf

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/movingwoo/wfeature/internal/backend"
)

func nativeDatabaseWordField(t *testing.T, p *NativePlatform, value uint16) uint32 {
	t.Helper()
	field, err := p.client.Allocate(10)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte{2, 20, 2, 0, 0, 0, 0, 0, 0, 0}
	binary.LittleEndian.PutUint32(data[4:], field+8)
	binary.LittleEndian.PutUint16(data[8:], value)
	if err := p.client.core.Memory().Write(field, data); err != nil {
		t.Fatal(err)
	}
	return field
}

func nativeDatabaseWord(t *testing.T, p *NativePlatform, record uint32) uint16 {
	t.Helper()
	out, err := p.client.Allocate(12)
	if err != nil {
		t.Fatal(err)
	}
	rs := nativeInterfaceSurface(nativeDBRecord)
	if got := nativeCall(t, servedSlot(t, p, rs, 0x18), record, out, out+4); got != 2 {
		t.Fatalf("field type %d, want word", got)
	}
	if nativeCall(t, servedSlot(t, p, rs, 0x20), record, out+8) == 0 {
		t.Fatal("word value unavailable")
	}
	return binary.LittleEndian.Uint16(nativeRead(t, p, out+8, 2))
}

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
	record := nativeCall(t, servedSlot(t, p, nativeInterfaceSurface(nativeDBHandle), 0x18), db, nativeDatabaseWordField(t, p, 0x1234), 1)
	if record == 0 {
		t.Fatal("record not created")
	}
	p.FlushSaves()
	q, open, other := start()
	db = nativeCall(t, open, 0, other, 0, 0)
	record = nativeCall(t, servedSlot(t, q, nativeInterfaceSurface(nativeDBHandle), 0x10), db)
	if got := nativeDatabaseWord(t, q, record); got != 0x1234 {
		t.Fatalf("word after relaunch = %#x", got)
	}
	if nativeCall(t, servedSlot(t, q, nativeInterfaceSurface(nativeDBHandle), 0x10), db) != 0 {
		t.Fatal("record enumerated twice")
	}
}

func TestNativeDatabaseCoexistsWithAnOrdinaryFileNamedDB(t *testing.T) {
	for _, storage := range []string{"memory", "directory"} {
		for _, layout := range []string{"empty", "earlier file", "earlier databases"} {
			t.Run(storage+"/"+layout, func(t *testing.T) {
				var store backend.SaveStore
				if storage == "directory" {
					store = backend.NewDirectorySaveStore(t.TempDir())
				} else {
					store = testSaveStore(t, nil)
				}
				testNativeDatabaseFileLayout(t, store, layout)
			})
		}
	}
	for _, layout := range []string{"earlier file", "earlier databases"} {
		t.Run("without listing/"+layout, func(t *testing.T) {
			testNativeDatabaseFileLayout(t, memorySaveStore{}, layout)
		})
	}
	t.Run("empty earlier directory", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "fs", "db"), 0o755); err != nil {
			t.Fatal(err)
		}
		testNativeDatabaseFileLayout(t, backend.NewDirectorySaveStore(root), "empty earlier directory")
	})
}

func testNativeDatabaseFileLayout(t *testing.T, store backend.SaveStore, layout string) {
	t.Helper()
	const oldKey, newKey = "fs/db/state", "brew-db/state"
	earlier := []byte{6, 0, 0, 0, 2, 20, 2, 0, 0x34, 0x12}
	switch layout {
	case "earlier file":
		if err := store.StoreSave("fs/db", []byte("previous file")); err != nil {
			t.Fatal(err)
		}
	case "earlier databases":
		if err := store.StoreSave(oldKey, earlier); err != nil {
			t.Fatal(err)
		}
	}
	start := func() *NativePlatform {
		p := newTestNativePlatform(t, nil)
		p.AttachSaves(store)
		return p
	}
	open := func(p *NativePlatform, mode uint32) uint32 {
		t.Helper()
		return nativeCall(t, servedSlot(t, p, nativeInterfaceSurface(nativeDBMgr), 8), 0, nativeString(t, p, "state"), mode)
	}
	next := func(p *NativePlatform, db uint32) uint32 {
		t.Helper()
		return nativeCall(t, servedSlot(t, p, nativeInterfaceSurface(nativeDBHandle), 0x10), db)
	}
	checkStored := func(key string, want []byte) {
		t.Helper()
		got, found, err := backend.ReadSave(store, key)
		if err != nil || !found || !bytes.Equal(got, want) {
			t.Fatalf("%s = %x, found %v, error %v, want %x", key, got, found, err, want)
		}
	}
	readFile := func(p *NativePlatform, want string) uint32 {
		t.Helper()
		file := nativeCall(t, p.openFile, 0, nativeString(t, p, "db"), nativeModeRead)
		if file == 0 {
			t.Fatal("ordinary file open refused")
		}
		capacity := uint32(len(want) + 1)
		out, err := p.client.Allocate(capacity)
		if err != nil {
			t.Fatal(err)
		}
		count := nativeCall(t, p.readFile, file, out, capacity)
		if count != uint32(len(want)) || string(nativeRead(t, p, out, len(want))) != want {
			t.Fatalf("ordinary file contents differ from %q", want)
		}
		return file
	}

	p := start()
	if layout == "earlier file" {
		nativeCall(t, p.closeFile, readFile(p, "previous file"))
	}
	db := open(p, 1)
	if db == 0 {
		t.Fatal("database open refused")
	}
	field := nativeDatabaseWordField(t, p, 0x5678)
	if layout == "earlier databases" {
		record := next(p, db)
		if got := nativeDatabaseWord(t, p, record); got != 0x1234 {
			t.Fatalf("earlier word = %#x", got)
		}
		if nativeCall(t, servedSlot(t, p, nativeInterfaceSurface(nativeDBRecord), 0x0c), record, field, 1) == 0 {
			t.Fatal("record update refused")
		}
	} else if nativeCall(t, servedSlot(t, p, nativeInterfaceSurface(nativeDBHandle), 0x18), db, field, 1) == 0 {
		t.Fatal("record creation refused")
	}
	if _, err := p.storePending(); err != nil {
		t.Fatal(err)
	}
	const payload = "ordinary file"
	file := nativeCall(t, p.openFile, 0, nativeString(t, p, "dir/DB"), nativeModeWriteTruncate)
	if file == 0 {
		t.Fatal("ordinary file create refused")
	}
	if nativeCall(t, p.writeFile, file, nativeString(t, p, payload), uint32(len(payload))) != uint32(len(payload)) {
		t.Fatal("ordinary file write refused")
	}
	nativeCall(t, p.closeFile, file)
	if p.StoreFailures() != 0 {
		t.Fatalf("%d save writes refused", p.StoreFailures())
	}
	checkStored(newKey, []byte{6, 0, 0, 0, 2, 20, 2, 0, 0x78, 0x56})
	if layout == "earlier databases" {
		checkStored(oldKey, earlier)
	}
	if layout == "earlier databases" || layout == "empty earlier directory" {
		checkStored("brew-files/db", []byte(payload))
	} else {
		checkStored("fs/db", []byte(payload))
	}

	q := start()
	if got := nativeDatabaseWord(t, q, next(q, open(q, 0))); got != 0x5678 {
		t.Fatalf("word after relaunch = %#x", got)
	}
	file = readFile(q, payload)
	handles := []nativeFileState{{Object: file, Name: []byte("db"), Key: []byte("db")}}
	restored, err := q.reopenFiles(store, handles, nativeStateStorageLimit)
	if err != nil || string(restored[file]) != payload {
		t.Fatalf("checkpoint file = %q, %v", restored[file], err)
	}
	if _, err := q.reopenFiles(store, handles, int64(len(payload)-1)); !errors.Is(err, backend.ErrCheckpointSaveRead) {
		t.Fatalf("oversized checkpoint file read = %v", err)
	}
	if layout == "earlier databases" {
		if err := store.StoreSave(newKey, nil); err != nil {
			t.Fatal(err)
		}
		r := start()
		if db := open(r, 0); db == 0 || next(r, db) != 0 {
			t.Fatal("empty current database reopened its earlier records")
		}
		checkStored(oldKey, earlier)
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
	if got := nativeCall(t, p.openDatabase, 0, nativeString(t, p, "///"), 1); got != 0 || len(p.written) != 0 {
		t.Fatal("slash-only name created a database at the scope root")
	}
	if data, err := p.collectDatabaseFields(^uint32(0)-2, 2); err != nil || data != nil {
		t.Fatalf("wrapped guest range: %x %v", data, err)
	}
	if data, err := p.collectDatabaseFields(0, nativeDBMaxFields+1); err != nil || data != nil {
		t.Fatalf("oversized field table: %x %v", data, err)
	}
}
