package sgsvm

import (
	"encoding/binary"
	"testing"
)

// The fixture includes an entry above the legacy address limit and a padded,
// initialized symbol. All offsets are relative to the header after the prefix.
func wideProgramFixture() []byte {
	const entry = 0x10080
	const symbols = entry + 2
	const words = symbols + 8
	const media = words + 4
	const pixels = media + 12
	data := make([]byte, 32+pixels+4)
	data[0], data[8] = 32, 0xc1
	b := data[32:]
	b[0], b[5] = 4, 4
	copy(b[10:26], "Word fixture")
	put := func(off, n int) { binary.LittleEndian.PutUint32(b[off:], uint32(n)) }
	put(28, entry)
	put(72, symbols)
	put(76, words)
	put(80, media)
	put(84, pixels)
	put(120, len(b))
	b[entry] = 0xff
	put(symbols, 1<<16|0x101)
	put(words, 0xfedcba98)
	put(media, 0x101)
	put(media+4, 4)
	copy(b[pixels:], "data")
	return data
}

func TestParseWideDownload(t *testing.T) {
	data := wideProgramFixture()
	p, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	clear(data)
	if p.Wide == nil || p.CodeEnd != 0x10082 || p.Wide.Entries[0] != 0x10080 || p.Name != "Word fixture" ||
		uint32(p.Wide.Variables[0][0]) != 0xfedcba98 || !p.Resources[0].Mutable || p.Resources[0].Kind != 1 ||
		string(p.Resources[0].Data) != "data" {
		t.Fatal("incorrect decoded wide program")
	}
}
func TestParseWideHeaderVariant(t *testing.T) {
	data := wideProgramFixture()[32:]
	data[5] = 1
	p, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if p.Wide.Entries[0] != 0x10080 {
		t.Fatalf("first callback = %#x", p.Wide.Entries[0])
	}
	data[5] = 0xff
	if _, err := Parse(data); err == nil {
		t.Fatal("accepted an unknown header variant")
	}
}
func TestWideFileTable(t *testing.T) {
	data := wideProgramFixture()
	base := len(data)
	// Two names, each with a size, terminator, absolute offset and byte count.
	put := func(n int) { data = binary.LittleEndian.AppendUint32(data, uint32(n)) }
	put(32)
	put(2)
	for i, name := range []string{"One", "Two"} {
		put(4)
		data = append(data, name...)
		data = append(data, 0)
		put(base - 32 + 40 + i*3)
		put(3)
	}
	data = append(data, "abcdef"...)
	p, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	data[base+40] = 'z'
	if len(p.Data) != len(data)-32 || string(p.Wide.Files["one"]) != "abc" || string(p.Wide.Files["two"]) != "def" {
		t.Fatal("file data or complete image lost")
	}
	for _, tc := range []struct {
		offset int
		value  string
	}{{0, "\xff"}, {4, "\x00"}, {4, "\xff\xff\xff\xff"}, {8, "\x00"}, {8, "\xff\xff\xff\xff"},
		{12, "../"}, {12, "x\x00y"}, {15, "x"}, {16, "\x00"}, {20, "\xff\xff\xff\xff"},
		{28, "one"}, {32, "\x01"}, {36, "\x02"}} {
		corrupt := append([]byte(nil), data...)
		copy(corrupt[base+tc.offset:], tc.value)
		if _, err := Parse(corrupt); err == nil {
			t.Fatalf("accepted corrupt file field at %d", tc.offset)
		}
	}
	for end := base + 1; end < len(data); end++ {
		if _, err := Parse(data[:end]); err == nil {
			t.Fatalf("accepted file table truncated at %d", end-base)
		}
	}
}

func TestWideEmptyMediaSlot(t *testing.T) {
	b := wideProgramFixture()[32:]
	media := int(binary.LittleEndian.Uint32(b[80:]))
	binary.LittleEndian.PutUint32(b[media:], 0x401)
	if _, err := Parse(b); err == nil {
		t.Fatal("accepted initialized type four media")
	}
	b = b[:len(b)-4]
	binary.LittleEndian.PutUint32(b[120:], uint32(len(b)))
	clear(b[media+4:])
	p, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	vm := NewWide(p, nil)
	vm.Resources[0].Data = []byte("test")
	state, err := vm.CaptureState()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := RestoreWideState(p, nil, state)
	if err != nil || string(restored.Resources[0].Data) != "test" {
		t.Fatalf("restore empty media: %v", err)
	}
	b[media] = 0
	if _, err := Parse(b); err == nil {
		t.Fatal("accepted constant type four media")
	}
}

func TestRejectMalformedWideProgram(t *testing.T) {
	for _, field := range []int{28, 72, 76, 80, 84, 120} {
		b := wideProgramFixture()
		binary.LittleEndian.PutUint32(b[32+field:], 0xfffffffe)
		if _, err := Parse(b); err == nil {
			t.Fatalf("accepted corrupt field at %d", field)
		}
	}
	b := wideProgramFixture()
	b[32+28] |= 1
	if _, err := Parse(b); err == nil {
		t.Fatal("accepted unaligned callback")
	}
	b = wideProgramFixture()
	b[32+0x10082+2]++
	if _, err := Parse(b); err == nil {
		t.Fatal("accepted overlapping symbol data")
	}
}
