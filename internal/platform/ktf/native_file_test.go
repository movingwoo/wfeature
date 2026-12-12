package ktf

import (
	"encoding/binary"
	"testing"

	"github.com/movingwoo/wfeature/internal/backend"
)

func checkNativeFreeSpace(t *testing.T, p *NativePlatform, want uint32) {
	t.Helper()
	query := servedSlot(t, p, nativeInterfaceSurface(nativeInterfaceFile), 0x20)
	if got := nativeCall(t, query, 0, 0); got != want {
		t.Fatalf("free space without total = %d, want %d", got, want)
	}
	out := nativeString(t, p, "xxxxxxxxxxxx")
	if got := nativeCall(t, query, 0, out+4); got != want {
		t.Fatalf("free space with total = %d, want %d", got, want)
	}
	data := nativeRead(t, p, out, 12)
	if binary.LittleEndian.Uint32(data[4:8]) != 1<<20 ||
		string(data[:4]) != "xxxx" || string(data[8:]) != "xxxx" {
		t.Fatalf("total space output = %x", data)
	}
}

func TestNativeFileFreeSpaceAcrossLaunches(t *testing.T) {
	const total = 1 << 20
	store := backend.NewDirectorySaveStore(t.TempDir())
	start := func() *NativePlatform {
		p := newTestNativePlatform(t, map[string][]byte{
			"assets/Config": []byte("abc"),
			"assets/State":  []byte("abcdefghij"),
		})
		p.AttachSaves(store)
		return p
	}
	p := start()
	checkNativeFreeSpace(t, p, total)
	file := nativeCall(t, p.openFile, 0, nativeString(t, p, "CONFIG"), nativeModeWriteTruncate)
	if n := nativeCall(t, p.writeFile, file, nativeString(t, p, "abcde"), 5); n != 5 {
		t.Fatalf("file write = %d", n)
	}
	checkNativeFreeSpace(t, p, total-2)
	db := nativeCall(t, p.openDatabase, 0, nativeString(t, p, "state"), 1, 0)
	if record := nativeCall(t, servedSlot(t, p, nativeInterfaceSurface(nativeDBHandle), 0x18), db, nativeDatabaseWordField(t, p, 42), 1); record == 0 {
		t.Fatal("database record not created")
	}
	// The database holds a four-byte record length and a six-byte word field.
	checkNativeFreeSpace(t, p, total-2-10)
	p.FlushSaves()
	checkNativeFreeSpace(t, p, total-2-10)
	p = start()
	checkNativeFreeSpace(t, p, total-2-10)
	nativeCall(t, p.openFile, 0, nativeString(t, p, "config"), nativeModeWriteTruncate)
	checkNativeFreeSpace(t, p, total-10)
	checkNativeFreeSpace(t, start(), total-10)
}

func TestNativeFileFreeSpaceEarlierSaveNames(t *testing.T) {
	store := backend.NewDirectorySaveStore(t.TempDir())
	for name, size := range map[string]int{
		"fs/db/older": 3, "fs/db/both": 90, "brew-db/both": 5,
		"brew-files/db": 7, "fs/config": 4, "rms/other": 100,
	} {
		if err := store.StoreSave(name, make([]byte, size)); err != nil {
			t.Fatal(err)
		}
	}
	p := newTestNativePlatform(t, nil)
	p.AttachSaves(store)
	checkNativeFreeSpace(t, p, (1<<20)-3-5-7-4)
}

func TestNativeFileFreeSpaceAtCapacity(t *testing.T) {
	const total = 1 << 20
	store := backend.NewDirectorySaveStore(t.TempDir())
	p := newTestNativePlatform(t, nil)
	p.AttachSaves(store)
	for _, size := range []int{total - 600, total - 599, total, total + 1} {
		if err := store.StoreSave("fs/data", make([]byte, size)); err != nil {
			t.Fatal(err)
		}
		checkNativeFreeSpace(t, p, uint32(max(0, total-size)))
	}
	file := nativeCall(t, p.openFile, 0, nativeString(t, p, "more"), nativeModeWriteTruncate)
	if n := nativeCall(t, p.writeFile, file, nativeString(t, p, "a"), 1); n != 1 {
		t.Fatalf("file write above the reported capacity = %d", n)
	}
	p.FlushSaves()
	data, found, err := backend.ReadSave(store, "fs/more")
	if err != nil || !found || string(data) != "a" {
		t.Fatalf("new save above capacity = %q, %t, %v", data, found, err)
	}
}
