package sgsvm

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"

	"golang.org/x/text/encoding/korean"
)

const MaxWideSize = 4 << 20

// WideProgram contains the 32-bit symbol banks and eleven event vectors of a
// version-four image. Code addresses count bytes from the start of its header.
type WideProgram struct {
	Entries       [11]int
	Variables     [][]int32
	Files         map[string][]byte // Immutable named data following the module.
	LargeMapTimer bool              // selected by the host for a recognized program
	SlotSentinel  *WideSlotSentinel
}

// WideSlotSentinel describes parallel arrays in a recognized image whose
// empty slot (-1) aliases the last word of the preceding array. Only the
// named scalar subscript can select this alias.
type WideSlotSentinel struct {
	IndexSymbol, FirstBank, LastBank, Slots int
}

func parseWide(data []byte) (*Program, error) {
	const header = 128
	if len(data) < header || len(data) > MaxWideSize || (data[5] != 1 && data[5] != 4) {
		return nil, fmt.Errorf("SGS: invalid version 4 header")
	}
	u32 := func(off int) int { return int(binary.LittleEndian.Uint32(data[off:])) }
	end := u32(120)
	if end < header || end > len(data) {
		return nil, fmt.Errorf("SGS: version 4 module length mismatch")
	}
	vd, vi, rd, ri := u32(72), u32(76), u32(80), u32(84)
	if vd < header || vd%2 != 0 || vi < vd || rd < vi || ri < rd || ri > end ||
		(vi-vd)%8 != 0 || (ri-rd)%12 != 0 || (vi-vd)/8 > 65536 || (ri-rd)/12 > 65536 {
		return nil, fmt.Errorf("SGS: invalid version 4 section boundaries")
	}
	wide := &WideProgram{}
	for i := range wide.Entries {
		entry := u32(28 + 4*i)
		if entry == 0 && i != 0 {
			continue
		}
		if entry < header || entry >= vd || entry%2 != 0 {
			return nil, fmt.Errorf("SGS: invalid version 4 callback %d at %#x", i, entry)
		}
		wide.Entries[i] = entry
	}
	title, _, _ := bytes.Cut(data[10:26], []byte{0})
	decoded, err := korean.EUCKR.NewDecoder().Bytes(title)
	if err != nil {
		return nil, fmt.Errorf("SGS: invalid title: %w", err)
	}
	p := &Program{Wide: wide, Name: strings.TrimSpace(string(decoded)), Data: bytes.Clone(data), CodeStart: header, CodeEnd: vd, Width: 240, Height: 320}
	cursor := vi
	for off := vd; off < vi; off += 8 {
		flags := binary.LittleEndian.Uint16(data[off:])
		count := int(binary.LittleEndian.Uint16(data[off+2:]))
		if flags&^0x101 != 0 || u32(off+4) != 0 || count > (rd-cursor)/4 {
			return nil, fmt.Errorf("SGS: invalid version 4 symbol at %#x", off)
		}
		values := make([]int32, count)
		for i := range values {
			values[i] = int32(binary.LittleEndian.Uint32(data[cursor:]))
			cursor += 4
		}
		wide.Variables = append(wide.Variables, values)
	}
	if cursor != rd {
		return nil, fmt.Errorf("SGS: version 4 symbol sizes do not match data")
	}
	cursor = ri
	for off := rd; off < ri; off += 12 {
		flags, size := u32(off), u32(off+4)
		if flags&^0x701 != 0 || !validWideMedia(byte(flags>>8), flags&1 != 0, size) ||
			size < 0 || size > end-cursor || u32(off+8) != 0 {
			return nil, fmt.Errorf("SGS: invalid version 4 resource at %#x", off)
		}
		next := cursor + size
		p.Resources = append(p.Resources, Resource{Mutable: flags&1 != 0, Kind: byte(flags >> 8), Data: p.Data[cursor:next:next]})
		cursor = next
	}
	if cursor != end {
		return nil, fmt.Errorf("SGS: version 4 resource sizes do not match data")
	}
	if end != len(data) {
		wide.Files = parseWideFiles(p.Data, end)
		if wide.Files == nil {
			return nil, fmt.Errorf("SGS: invalid version 4 file table")
		}
	}
	return p, nil
}

func validWideMedia(kind byte, mutable bool, size int) bool {
	return kind <= 2 || kind == 4 && mutable && size == 0
}

// The optional directory counts only its records. Each named file starts at
// an absolute offset from the script header, immediately after its predecessor.
func parseWideFiles(data []byte, start int) map[string][]byte {
	if len(data)-start < 8 {
		return nil
	}
	u32 := func(off int) int { return int(binary.LittleEndian.Uint32(data[off:])) }
	size, count := u32(start), u32(start+4)
	if size < 0 || size > len(data)-start-8 || count < 1 || count > 256 || count > size/14 {
		return nil
	}
	off, cursor := start+8, start+8+size
	end := cursor
	files := make(map[string][]byte, count)
	for range count {
		if end-off < 14 {
			return nil
		}
		n := u32(off)
		if n < 2 || n > 256 || n > end-off-12 || data[off+4+n-1] != 0 {
			return nil
		}
		raw := data[off+4 : off+4+n-1]
		for _, c := range raw {
			if c < 0x20 || c > 0x7e || c == '/' || c == '\\' || c == ':' {
				return nil
			}
		}
		name := strings.ToLower(string(raw))
		if _, exists := files[name]; exists || name == "." || name == ".." {
			return nil
		}
		off += 4 + n
		length := u32(off + 4)
		if u32(off) != cursor || length < 0 || length > len(data)-cursor {
			return nil
		}
		next := cursor + length
		files[name] = data[cursor:next:next]
		cursor = next
		off += 8
	}
	if off != end || cursor != len(data) {
		return nil
	}
	return files
}
