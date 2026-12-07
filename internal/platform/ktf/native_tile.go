package ktf

import (
	"encoding/binary"
	"fmt"
	"math"

	"github.com/movingwoo/wfeature/internal/armcore"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
)

const (
	nativeMapTileAddress     = wipicrt.ImageBase + 0x8d60
	nativeMapTileCall        = 2
	nativeMapTileRead        = 0xe7d10000 // ldrb r0, [r1, r0]
	nativeMapTileCheckedRead = 0xef000000 | nativeMapTileCall
)

// Check the loaded instruction before installing the guard on start or restore.
func (client *NativeClient) installMapTileBounds(memory *armcore.Memory) error {
	if !client.boundedMapTiles {
		return nil
	}
	var word [4]byte
	if err := memory.Read(nativeMapTileAddress, word[:]); err != nil {
		return err
	}
	switch binary.LittleEndian.Uint32(word[:]) {
	case nativeMapTileCheckedRead:
		return nil
	case nativeMapTileRead:
		binary.LittleEndian.PutUint32(word[:], nativeMapTileCheckedRead)
		return memory.Load(nativeMapTileAddress, word[:])
	default:
		return fmt.Errorf("unexpected BREW foreground tile instruction at %#x", nativeMapTileAddress)
	}
}

// Store the module's own instruction in the checkpoint so older runtimes can
// resume it. CaptureState has already copied each page out of live memory.
func saveOriginalMapTileRead(pages []armcore.PageState) {
	for _, page := range pages {
		offset := nativeMapTileAddress - page.Address
		if page.Address <= nativeMapTileAddress && uint64(offset)+4 <= uint64(len(page.Data)) {
			word := page.Data[offset:]
			if binary.LittleEndian.Uint32(word) == nativeMapTileCheckedRead {
				binary.LittleEndian.PutUint32(word, nativeMapTileRead)
			}
			return
		}
	}
}

// The foreground pass supplies the column in r0 and the start of the row in
// r1. Use the same map dimensions as the background pass. Zero is an empty
// foreground cell, including where the handset extends beyond the map.
func (client *NativeClient) readMapTile(thread *armcore.Thread) error {
	r := thread.Context().Registers
	mapField := uint64(r[7]) + 0xa4
	if mapField > math.MaxUint32 {
		return armcore.ErrAddressOverflow
	}
	memory := client.core.Memory()
	var pointer [4]byte
	if err := memory.Read(uint32(mapField), pointer[:]); err != nil {
		return err
	}
	var header [28]byte
	if err := memory.Read(binary.LittleEndian.Uint32(pointer[:]), header[:]); err != nil {
		return err
	}
	width := binary.LittleEndian.Uint32(header[0:4])
	height := binary.LittleEndian.Uint32(header[4:8])
	layer := binary.LittleEndian.Uint32(header[24:28])
	column, row := r[0], r[1]
	var cell [1]byte
	if column < width && row >= layer && uint64(row-layer)+uint64(column) < uint64(width)*uint64(height) {
		address := uint64(row) + uint64(column)
		if address > math.MaxUint32 {
			return armcore.ErrAddressOverflow
		}
		if err := memory.Read(uint32(address), cell[:]); err != nil {
			return err
		}
	}
	return thread.SetRegister(0, uint32(cell[0]))
}
