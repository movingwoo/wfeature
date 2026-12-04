package ktf

import (
	"bytes"
	"testing"
)

func TestNativeSAFSharedHuffmanTable(t *testing.T) {
	// A zlib stream of 16 by 16 authored indices, with its dynamic Huffman
	// header split off as a SAF type-11 record stores it.
	table := []byte{215, 57, 168, 1, 32, 10, 97, 32, 138, 20, 164, 32, 229, 75, 65, 10, 82, 144, 130, 147, 89, 18, 170, 97, 143, 115, 232, 75, 1, 0}
	stream := []byte{120, 218, 197, 220, 35, 222, 75, 170, 186, 103, 204, 184, 206, 226, 218, 157, 235, 106, 174, 35, 184, 238, 193, 180, 39, 181, 71, 222, 130, 218, 35, 111, 65, 237, 145, 183, 160, 246, 200, 91, 240, 223, 63, 31, 124, 215, 128, 100}
	want := make([]byte, 256)
	for index := range want {
		want[index] = byte(index%16/2) * 32
		if index%9 == 0 {
			want[index] = 255
		}
	}
	got, ok := nativeSAFPixels(table, stream, 256)
	if !ok || !bytes.Equal(got, want) {
		t.Fatal("decoded indices differ")
	}
	stream[len(stream)-1] ^= 1
	if _, ok := nativeSAFPixels(table, stream, 256); ok {
		t.Fatal("accepted corrupt checksum")
	}
}
