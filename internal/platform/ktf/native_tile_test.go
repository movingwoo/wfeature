package ktf

import (
	"encoding/binary"
	"testing"

	"github.com/movingwoo/wfeature/internal/armcore"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
)

func TestNativeForegroundTileBounds(t *testing.T) {
	const offset = 0x8d60
	module := make([]byte, offset+8)
	binary.LittleEndian.PutUint32(module[offset-4:], 0xe1a07002) // mov r7, r2
	binary.LittleEndian.PutUint32(module[offset:], 0xe7d10000)   // ldrb r0, [r1, r0]
	binary.LittleEndian.PutUint32(module[offset+4:], 0xe12fff1e) // bx lr
	archive := &NativeArchive{Module: module}
	client, err := LoadNativeClient(archive, armcore.CoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	const cells = nativeArenaBase + 0x200
	const descriptor = nativeArenaBase + 0x100
	memory := client.core.Memory()
	if err := memory.Write(nativeArenaBase+0xa4, binary.LittleEndian.AppendUint32(nil, descriptor)); err != nil {
		t.Fatal(err)
	}
	var header [28]byte
	binary.LittleEndian.PutUint32(header[:], 3)
	binary.LittleEndian.PutUint32(header[4:], 2)
	binary.LittleEndian.PutUint32(header[24:], cells)
	if err := memory.Write(descriptor, header[:]); err != nil {
		t.Fatal(err)
	}
	if err := memory.Write(cells-1, []byte{99, 1, 2, 3, 4, 5, 6, 99}); err != nil {
		t.Fatal(err)
	}
	read := func(row, col uint32) uint32 {
		t.Helper()
		value, err := client.CallExport(t.Context(), wipicrt.ImageBase+offset-4, []uint32{col, row, nativeArenaBase})
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	if got := read(cells, 3); got != 4 {
		t.Fatalf("ordinary module read = %d, want 4", got)
	}
	client.boundedMapTiles = true
	for range 2 { // Also accepts a restored image with the guard already installed.
		if err := client.installMapTileBounds(memory); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		row, column, want uint32
	}{
		{cells, 0, 1}, {cells + 3, 2, 6},
		{cells, 3, 0}, {cells + 3, ^uint32(0), 0},
		{cells - 3, 2, 0}, {cells + 6, 0, 0},
	} {
		if got := read(tc.row, tc.column); got != tc.want {
			t.Errorf("row %#x, column %d = %d, want %d", tc.row, int32(tc.column), got, tc.want)
		}
	}
	platform := NewNativePlatform(client, archive, nil)
	platform.AttachAudio(nil)
	if err := platform.Install(); err != nil {
		t.Fatal(err)
	}
	platform.application = nativeArenaBase
	session := &NativeSession{Client: client, platform: platform, started: platform.started}
	saved, err := session.captureNativeState(platform.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	restored, err := armcore.NewCoreFromState(saved.Core, armcore.CoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var word [4]byte
	if err := restored.Memory().Read(wipicrt.ImageBase+offset, word[:]); err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint32(word[:]) != 0xe7d10000 {
		t.Fatalf("checkpoint tile instruction = %x, want original byte read", word)
	}
	if got := read(cells, 3); got != 0 {
		t.Fatalf("live tile after checkpoint = %d, want 0", got)
	}
	if err := memory.Write(wipicrt.ImageBase+offset, make([]byte, 4)); err != nil {
		t.Fatal(err)
	}
	if err := client.installMapTileBounds(memory); err == nil {
		t.Fatal("unexpected tile instruction accepted")
	}
}
