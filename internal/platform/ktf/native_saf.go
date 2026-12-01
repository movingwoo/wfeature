package ktf

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"hash/adler32"
	"image"
	"image/color"
	"io"
)

// Single-frame SAF 2 resources use an eight-bit object the size of the canvas.
// A type-11 record holds the dynamic Huffman header separately from its zlib
// stream. The object retains the three block bits and the original checksum.
func decodeNativeSAF(data []byte) (image.Image, bool) {
	if len(data) < 12 || string(data[:5]) != "SAF\x00\x02" || int(binary.BigEndian.Uint16(data[5:])) != len(data) ||
		data[7] != 7 || binary.BigEndian.Uint16(data[8:]) != 2 {
		return nil, false
	}
	end := 12 + int(binary.BigEndian.Uint16(data[10:]))
	if end > len(data) {
		return nil, false
	}
	palette := make(color.Palette, 256)
	for i := range palette {
		palette[i] = color.NRGBA{R: uint8((i >> 5) * 255 / 7), G: uint8(((i >> 2) & 7) * 255 / 7), B: uint8((i & 3) * 85), A: 255}
	}
	width, height, objects, frames := 0, 0, 0, 0
	for offset := 12; offset < end; {
		if end-offset < 2 {
			return nil, false
		}
		tag, length := data[offset], int(data[offset+1])
		offset += 2
		if length > end-offset {
			return nil, false
		}
		fields := data[offset : offset+length]
		offset += length
		switch tag {
		case 1:
			if len(fields) < 6 || fields[2] != 8 {
				return nil, false
			}
			width, height = int(fields[0]), int(fields[1])
		case 2:
			if len(fields) < 2 {
				return nil, false
			}
			objects = int(fields[0])
			switch fields[1] >> 5 & 3 {
			case 0:
			case 1:
				if end-offset < 2 {
					return nil, false
				}
				n := int(binary.BigEndian.Uint16(data[offset:]))
				offset += 2
				if n == 0 || n > 768 || n%3 != 0 || n > end-offset {
					return nil, false
				}
				palette = palette[:n/3]
				for index := range palette {
					at := offset + index*3
					palette[index] = color.NRGBA{R: data[at], G: data[at+1], B: data[at+2], A: 255}
				}
				offset += n
			default:
				return nil, false
			}
		case 3:
			if len(fields) < 1 {
				return nil, false
			}
			frames = int(fields[0])
		}
	}
	if width == 0 || height == 0 || frames != 1 || objects != 1 {
		return nil, false
	}
	var table []byte
	var picture *image.Paletted
	var frameSeen bool
	for offset := end; offset < len(data); {
		if len(data)-offset < 3 {
			return nil, false
		}
		tag, length := data[offset], int(binary.BigEndian.Uint16(data[offset+1:]))
		offset += 3
		if length > len(data)-offset {
			return nil, false
		}
		fields := data[offset : offset+length]
		offset += length
		switch tag {
		case 11:
			if len(fields) == 0 || len(fields) > 512 {
				return nil, false
			}
			table = fields
		case 4:
			if len(fields) != 5 || fields[0]&0x7f != 0 || int(fields[1]) != width || int(fields[2]) != height || fields[3] != 1 || len(data)-offset < 2 {
				return nil, false
			}
			n := int(binary.BigEndian.Uint16(data[offset:]))
			offset += 2
			if n > len(data)-offset {
				return nil, false
			}
			pixels, ok := nativeSAFPixels(table, data[offset:offset+n], width*height)
			if !ok {
				return nil, false
			}
			offset += n
			for _, index := range pixels {
				if int(index) >= len(palette) {
					return nil, false
				}
			}
			if fields[0]&0x80 != 0 && int(fields[4]) < len(palette) {
				palette[fields[4]] = color.NRGBA{}
			}
			picture = &image.Paletted{Pix: pixels, Stride: width, Rect: image.Rect(0, 0, width, height), Palette: palette}
		case 6:
			frameSeen = len(fields) >= 2
		case 8:
			if picture == nil || !frameSeen || offset != len(data) {
				return nil, false
			}
			return picture, true
		}
	}
	return nil, false
}

func nativeSAFPixels(table, stream []byte, count int) ([]byte, bool) {
	if count <= 0 || count > 255*255 || len(table) < 2 || len(table) > 512 || len(stream) < 7 || len(stream) > 65535 ||
		stream[0]&15 != 8 || binary.BigEndian.Uint16(stream)%31 != 0 || stream[1]&32 != 0 || stream[2]&7 != 5 {
		return nil, false
	}
	raw := stream[2 : len(stream)-4]
	checksum := binary.BigEndian.Uint32(stream[len(stream)-4:])
	// The table ends in an extra byte and up to seven padding bits. SAF does
	// not give a bit count, but zlib's end-of-block and Adler-32 distinguish
	// the alignments even when several decompress to the same length.
	for padding := 8; padding < 16; padding++ {
		bits := len(table)*8 - padding
		if bits <= 0 {
			continue
		}
		joined := make([]byte, (bits+len(raw)*8+7)/8)
		joined[0] = raw[0] & 7
		for index := 0; index < bits; index++ {
			pos := index + 3
			joined[pos/8] |= ((table[index/8] >> uint(index%8)) & 1) << uint(pos%8)
		}
		for index := 3; index < len(raw)*8; index++ {
			pos := index + bits
			joined[pos/8] |= ((raw[index/8] >> uint(index%8)) & 1) << uint(pos%8)
		}
		reader := flate.NewReader(bytes.NewReader(joined))
		pixels, err := io.ReadAll(io.LimitReader(reader, int64(count)+1))
		reader.Close()
		if err == nil && len(pixels) == count && adler32.Checksum(pixels) == checksum {
			return pixels, true
		}
	}
	return nil, false
}
