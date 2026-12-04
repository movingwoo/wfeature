package ktf

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image/color"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/armcore"
	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt/wipicrttest"
)

// newTestNativePlatform builds a client over a synthetic package. The module is
// a single `bx lr`, because these tests drive the platform's own handlers
// rather than a guest: what they exercise is the contract each slot answers
// with, which is the half a real module would otherwise have to be present to
// reach.
func newTestNativePlatform(t *testing.T, files map[string][]byte) *NativePlatform {
	t.Helper()
	return newTestNativePlatformOn(t, files, wipicrt.NewManualClock(time.Time{}))
}

// newTestNativePlatformOn is the same with a clock the test drives.
func newTestNativePlatformOn(t *testing.T, files map[string][]byte, clock wipicrt.Clock) *NativePlatform {
	t.Helper()
	module := make([]byte, 4)
	// bx lr, in ARM.
	binary.LittleEndian.PutUint32(module, 0xe12fff1e)
	archive := &NativeArchive{
		Info:   NativeInfo{Sections: [][]uint32{{nativePageSize}}},
		Module: module,
		Files:  files,
	}
	client, err := LoadNativeClient(archive, armcore.CoreOptions{})
	if err != nil {
		t.Fatalf("load synthetic native client: %v", err)
	}
	platform := NewNativePlatform(client, archive, clock)
	if err := platform.Install(); err != nil {
		t.Fatalf("install: %v", err)
	}
	return platform
}

// call runs one handler with the arguments in r0 upwards.
func nativeCall(t *testing.T, handler NativeSlotHandler, arguments ...uint32) uint32 {
	t.Helper()
	thread := armcore.NewThread(armcore.NewContext())
	for index, argument := range arguments {
		if err := thread.SetRegister(index, argument); err != nil {
			t.Fatalf("set r%d: %v", index, err)
		}
	}
	result, err := handler(thread)
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	return result
}

// nativeString writes a terminated string into guest memory and returns it.
func nativeString(t *testing.T, platform *NativePlatform, text string) uint32 {
	t.Helper()
	address, err := platform.client.Allocate(uint32(len(text) + 1))
	if err != nil {
		t.Fatalf("allocate %d bytes: %v", len(text)+1, err)
	}
	if err := platform.client.core.Memory().Write(address, append([]byte(text), 0)); err != nil {
		t.Fatalf("write string: %v", err)
	}
	return address
}

func nativeRead(t *testing.T, platform *NativePlatform, address uint32, length int) []byte {
	t.Helper()
	data := make([]byte, length)
	if err := platform.client.core.Memory().Read(address, data); err != nil {
		t.Fatalf("read %d bytes at %#x: %v", length, address, err)
	}
	return data
}

// TestNativeLibrarySlots covers the C string and memory library at the bottom
// of the platform table. The module leans on it for everything it builds, so a
// slot that answers the wrong way shows up as a name it cannot open rather
// than as a failure here.
func TestNativeLibrarySlots(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	source := nativeString(t, platform, "abcdef")
	destination, err := platform.client.Allocate(32)
	if err != nil {
		t.Fatal(err)
	}

	if got := nativeCall(t, platform.memorySet, destination, 'z', 4); got != destination {
		t.Errorf("fill returned %#x, want the destination %#x", got, destination)
	}
	if got := string(nativeRead(t, platform, destination, 4)); got != "zzzz" {
		t.Errorf("fill wrote %q, want %q", got, "zzzz")
	}
	if got := nativeCall(t, platform.memoryCopy, destination, source, 3); got != destination {
		t.Errorf("copy returned %#x, want %#x", got, destination)
	}
	if got := string(nativeRead(t, platform, destination, 4)); got != "abcz" {
		t.Errorf("copy wrote %q, want %q", got, "abcz")
	}
	if got := nativeCall(t, platform.stringCopy(1), destination, source); got != destination {
		t.Errorf("string copy returned %#x, want %#x", got, destination)
	}
	if got := nativeCall(t, platform.stringSize, destination); got != 6 {
		t.Errorf("length = %d, want 6", got)
	}
	nativeCall(t, platform.stringJoin, destination, source)
	if got := string(nativeRead(t, platform, destination, 12)); got != "abcdefabcdef" {
		t.Errorf("join wrote %q, want %q", got, "abcdefabcdef")
	}

	format := nativeString(t, platform, "n=%d s=%s")
	written := nativeCall(t, platform.format, destination, format, 7, source)
	rendered := string(nativeRead(t, platform, destination, int(written)))
	if rendered != "n=7 s=abcdef" {
		t.Errorf("format wrote %q, want %q", rendered, "n=7 s=abcdef")
	}
}

// A menu reuses the resource dialog's buffer. WSTRCPY must replace its old
// contents with the source halfwords and stop at the first zero halfword.
func TestNativeLibraryCopiesWideStrings(t *testing.T) {
	platform := newLaterNativePlatform(t)
	copyWide := servedSlot(t, platform, NativePlatformTable, 0x24)
	before := bytes.Repeat([]byte{0xee}, 12)
	for _, item := range []struct {
		name   string
		source []byte
		length int
	}{
		{"mixed halfwords", []byte{'A', 0, 0, 1, 0xb0, 0xa1, 0, 0, 'X', 0}, 8},
		{"empty", []byte{0, 0, 'X', 0}, 2},
	} {
		t.Run(item.name, func(t *testing.T) {
			destination := nativeTextAt(t, platform, before)
			source := nativeTextAt(t, platform, item.source)
			if got := nativeCall(t, copyWide, destination, source); got != destination {
				t.Fatalf("WSTRCPY returned %#x, want %#x", got, destination)
			}
			want := bytes.Clone(before)
			copy(want, item.source[:item.length])
			if got := nativeRead(t, platform, destination, len(want)); !bytes.Equal(got, want) {
				t.Errorf("WSTRCPY wrote %x, want %x", got, want)
			}
		})
	}
}

func TestNativeLibraryWideCopyRefusesUnterminatedSource(t *testing.T) {
	platform := newLaterNativePlatform(t)
	copyWide := servedSlot(t, platform, NativePlatformTable, 0x24)
	source := nativeTextAt(t, platform, bytes.Repeat([]byte{'A', 0}, nativeMaxString))
	before := []byte{'B', 0, 0, 0}
	destination := nativeTextAt(t, platform, before)
	thread := armcore.NewThread(armcore.NewContext())
	if err := thread.SetRegister(0, destination); err != nil {
		t.Fatal(err)
	}
	if err := thread.SetRegister(1, source); err != nil {
		t.Fatal(err)
	}
	if _, err := copyWide(thread); err == nil {
		t.Fatal("WSTRCPY accepted a source without a terminator in range")
	}
	if got := nativeRead(t, platform, destination, len(before)); !bytes.Equal(got, before) {
		t.Errorf("failed WSTRCPY changed the destination to %x", got)
	}
}

// TestNativeLibraryRefusesUnterminatedString keeps a missing terminator a
// refusal rather than a scan of the address space.
func TestNativeLibraryRefusesUnterminatedString(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	const length = nativeMaxString + 16
	address, err := platform.client.Allocate(length)
	if err != nil {
		t.Fatal(err)
	}
	if err := platform.client.core.Memory().Write(address, []byte(strings.Repeat("x", length))); err != nil {
		t.Fatal(err)
	}
	thread := armcore.NewThread(armcore.NewContext())
	if err := thread.SetRegister(0, address); err != nil {
		t.Fatal(err)
	}
	if _, err := platform.stringSize(thread); err == nil {
		t.Fatal("a string with no terminator was measured")
	}
}

// TestNativeFileInterface covers what the title's own file wrapper asks for:
// it tests whether a name is there, creates it when it is not, opens it, and
// then reads, seeks and writes through the object it was handed.
func TestNativeFileInterface(t *testing.T) {
	platform := newTestNativePlatform(t, map[string][]byte{"a title/data.bin": []byte("0123456789")})
	name := nativeString(t, platform, "data.bin")

	if got := nativeCall(t, platform.fileExists, 0, name); got != 0 {
		t.Errorf("exists = %d, want 0 for a name the package carries", got)
	}
	missing := nativeString(t, platform, "save.dat")
	if got := nativeCall(t, platform.fileExists, 0, missing); got != nativeFileFailed {
		t.Errorf("exists = %d, want failure for a name it does not", got)
	}

	record, err := platform.client.Allocate(nativeFileRecordSize)
	if err != nil {
		t.Fatal(err)
	}
	// Zero is what worked: a later module calls this and treats any other
	// answer as a failure worth asking nativeFileLastError about.
	if got := nativeCall(t, platform.fileInformation, 0, name, record); got != 0 {
		t.Errorf("information = %d, want 0 for a name the package carries", got)
	}
	if got := nativeCall(t, platform.fileInformation, 0, missing, record); got == 0 {
		t.Error("information answered success for a name the package does not carry")
	}
	if got := nativeCall(t, platform.lastFileError, 0); got == 0 {
		t.Error("the error report named no failure after one")
	}
	if got := nativeCall(t, platform.fileInformation, 0, name, record); got != 0 {
		t.Errorf("information = %d, want 0", got)
	}
	if got := nativeCall(t, platform.lastFileError, 0); got != 0 {
		t.Errorf("the error report = %d after a call that worked, want 0", got)
	}
	if got := binary.LittleEndian.Uint32(nativeRead(t, platform, record+nativeFileLengthOffset, 4)); got != 10 {
		t.Errorf("length = %d, want 10", got)
	}

	file := nativeCall(t, platform.openFile, 0, name, nativeModeRead)
	if file == 0 {
		t.Fatal("opening a name the package carries was refused")
	}
	buffer, err := platform.client.Allocate(16)
	if err != nil {
		t.Fatal(err)
	}
	if got := nativeCall(t, platform.readFile, file, buffer, 4); got != 4 {
		t.Errorf("read %d bytes, want 4", got)
	}
	if got := string(nativeRead(t, platform, buffer, 4)); got != "0123" {
		t.Errorf("read %q, want %q", got, "0123")
	}
	if got := nativeCall(t, platform.seekFile, file, nativeSeekStart, 8); got != 0 {
		t.Errorf("seek answered %d, want 0", got)
	}
	if got := nativeCall(t, platform.readFile, file, buffer, 8); got != 2 {
		t.Errorf("read %d bytes past the end, want the 2 that are left", got)
	}
	// A read-only file refuses a write the way a short write reads.
	if got := nativeCall(t, platform.writeFile, file, buffer, 2); got != 0 {
		t.Errorf("write to a read-only file returned %d, want 0", got)
	}
	nativeCall(t, platform.closeFile, file)
	if len(platform.files) != 0 {
		t.Errorf("%d files still open after a close", len(platform.files))
	}
}

// TestNativeFileCreateThenReadWriteOpen is the gate a title's start-up depends
// on: it makes a scratch file to find out whether the handset has room, and a
// refused create is what puts "not enough file system memory" on its screen.
// The module's wrapper creates the name and then opens it to read and write,
// and that open finds the file the create made. The opens that make a file
// themselves are TestNativeReadWriteOpenDoesNotCreate's.
func TestNativeFileCreateThenReadWriteOpen(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	name := nativeString(t, platform, "scratch.dat")
	if got := nativeCall(t, platform.createFile, 0, name); got != 0 {
		t.Fatalf("create = %d, want 0", got)
	}
	file := nativeCall(t, platform.openFile, 0, name, nativeModeReadWrite)
	if file == 0 {
		t.Fatal("opening the name the title created was refused")
	}
	payload := nativeString(t, platform, "written")
	if got := nativeCall(t, platform.writeFile, file, payload, 7); got != 7 {
		t.Fatalf("wrote %d bytes, want 7", got)
	}
	nativeCall(t, platform.closeFile, file)

	if got := nativeCall(t, platform.fileExists, 0, name); got != 0 {
		t.Errorf("Test after a write = %d, want SUCCESS", got)
	}
	reopened := nativeCall(t, platform.openFile, 0, name, nativeModeRead)
	if reopened == 0 {
		t.Fatal("reopening what was written was refused")
	}
	buffer, err := platform.client.Allocate(16)
	if err != nil {
		t.Fatal(err)
	}
	if got := nativeCall(t, platform.readFile, reopened, buffer, 16); got != 7 {
		t.Fatalf("read %d bytes back, want 7", got)
	}
	if got := string(nativeRead(t, platform, buffer, 7)); got != "written" {
		t.Errorf("read back %q, want %q", got, "written")
	}
}

// TestNativeReadWriteOpenDoesNotCreate covers BREW's open modes on a missing
// name: only the create and append modes make the file. A title that reads its
// settings with the read-write mode takes a refusal as "use the defaults", and
// a file made for it would be read as settings that are not there. The refusal
// is a failure the interface's error report then gives.
func TestNativeReadWriteOpenDoesNotCreate(t *testing.T) {
	store := memorySaveStore{}
	platform := newTestNativePlatform(t, nil)
	platform.AttachSaves(store)
	name := nativeString(t, platform, "option.dat")

	if got := nativeCall(t, platform.openFile, 0, name, nativeModeReadWrite); got != 0 {
		t.Fatalf("a read-write open of a missing name answered %#x, want a refusal", got)
	}
	if got := nativeCall(t, platform.lastFileError, 0); got != nativeFileFailed {
		t.Errorf("the error after a refused read-write open is %d, want %d", got, nativeFileFailed)
	}
	if _, ok, err := platform.contents("option.dat"); ok || err != nil {
		t.Fatalf("the refused open left a file: %t, %v", ok, err)
	}
	platform.FlushSaves()
	if len(store) != 0 {
		t.Fatalf("the refused open reached the store: %v", store)
	}
	if got := platform.FileOpens(); len(got) != 1 || got[0].Mode != nativeModeReadWrite || got[0].Found {
		t.Fatalf("opens = %+v, want one read-write open that found nothing", got)
	}

	for _, mode := range []uint32{nativeModeWriteTruncate, 8} {
		other := nativeString(t, platform, fmt.Sprintf("made-%d.dat", mode))
		if nativeCall(t, platform.openFile, 0, other, mode) == 0 {
			t.Errorf("an open of mode %d did not create the file", mode)
		}
	}
}

// TestNativeReadWriteOpenRefusesAnEarlierBuildsEmptyFile covers the saves
// earlier builds left: an empty file for every read-write open of a missing
// name. It is answered as missing until the title writes it, and kept in the
// store. An empty file the package carries, or one this session created or
// emptied, is the file it is.
func TestNativeReadWriteOpenRefusesAnEarlierBuildsEmptyFile(t *testing.T) {
	store := memorySaveStore{"fs/option.dat": {}, "fs/blank.dat": {}}
	platform := newTestNativePlatform(t, map[string][]byte{"a title/blank.dat": {}})
	platform.AttachSaves(store)
	option := nativeString(t, platform, "option.dat")

	if got := nativeCall(t, platform.openFile, 0, option, nativeModeReadWrite); got != 0 {
		t.Fatalf("the read-write open of the empty file left behind answered %#x, want a refusal", got)
	}
	if data, ok := store["fs/option.dat"]; !ok || len(data) != 0 {
		t.Fatalf("the store's empty file was changed: %q, %t", data, ok)
	}
	// A plain read is answered as it always was.
	if nativeCall(t, platform.openFile, 0, option, nativeModeRead) == 0 {
		t.Error("a read open of the empty file was refused")
	}
	if nativeCall(t, platform.openFile, 0, nativeString(t, platform, "blank.dat"), nativeModeReadWrite) == 0 {
		t.Error("the read-write open of an empty file the package carries was refused")
	}

	// The title's own create makes the file its own.
	nativeCall(t, platform.createFile, 0, option)
	object := nativeCall(t, platform.openFile, 0, option, nativeModeReadWrite)
	if object == 0 {
		t.Fatal("the read-write open after the title's create was refused")
	}
	if got := platform.files[object]; got == nil || len(got.data) != 0 {
		t.Fatalf("the created file opened as %+v, want it empty", got)
	}

	// So does an emptying open, and what it wrote is what the next open reads.
	again := newTestNativePlatform(t, nil)
	again.AttachSaves(memorySaveStore{"fs/option.dat": {}})
	name := nativeString(t, again, "option.dat")
	emptied := nativeCall(t, again.openFile, 0, name, nativeModeWriteTruncate)
	if emptied == 0 {
		t.Fatal("the emptying open was refused")
	}
	nativeCall(t, again.closeFile, emptied)
	if nativeCall(t, again.openFile, 0, name, nativeModeReadWrite) == 0 {
		t.Error("the read-write open of a file this session emptied was refused")
	}
}

// TestNativeScreenFill covers the colour format the title's own palette
// established, and the null rectangle its first call passes.
func TestNativeScreenFill(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	rectangle, err := platform.client.Allocate(8)
	if err != nil {
		t.Fatal(err)
	}
	record := make([]byte, 8)
	binary.LittleEndian.PutUint16(record[0:], 2)
	binary.LittleEndian.PutUint16(record[2:], 3)
	binary.LittleEndian.PutUint16(record[4:], 4)
	binary.LittleEndian.PutUint16(record[6:], 5)
	if err := platform.client.core.Memory().Write(rectangle, record); err != nil {
		t.Fatal(err)
	}
	// 0xff000000 is the blue of the title's own table.
	nativeCall(t, platform.drawRectangle, 0, rectangle, nativeNoColour, 0xff000000)
	frame, _ := platform.Frame()
	if got := frame.RGBAAt(2, 3); got.B != 0xff || got.R != 0 || got.G != 0 {
		t.Errorf("pixel inside the rectangle = %+v, want blue", got)
	}
	if got := frame.RGBAAt(6, 3); got.B != 0 {
		t.Errorf("pixel past the rectangle = %+v, want untouched", got)
	}
	if platform.Draws() != 1 {
		t.Errorf("draws = %d, want 1", platform.Draws())
	}
	nativeCall(t, platform.present, 0)
	if _, presents := platform.Frame(); presents != 1 {
		t.Errorf("presents = %d, want 1", presents)
	}
}

// buildBitmap assembles the shape the title builds in memory: a file header, a
// 40-byte information header, a palette and bottom-up rows.
func buildBitmap(width, height int, palette []color.RGBA, rows []byte) []byte {
	const informationSize = 0x28
	pixels := bitmapFileHeaderSize + informationSize + len(palette)*4
	out := make([]byte, pixels+len(rows))
	out[0], out[1] = 'B', 'M'
	binary.LittleEndian.PutUint32(out[2:], uint32(len(out)))
	binary.LittleEndian.PutUint32(out[bitmapPixelOffsetField:], uint32(pixels))
	binary.LittleEndian.PutUint32(out[bitmapInformationSize:], informationSize)
	binary.LittleEndian.PutUint32(out[bitmapWidthField:], uint32(int32(width)))
	binary.LittleEndian.PutUint32(out[bitmapHeightField:], uint32(int32(height)))
	binary.LittleEndian.PutUint16(out[0x1a:], 1)
	binary.LittleEndian.PutUint16(out[bitmapBitsPerPixelField:], 8)
	binary.LittleEndian.PutUint32(out[bitmapPaletteSizeField:], uint32(len(palette)))
	for index, entry := range palette {
		at := bitmapFileHeaderSize + informationSize + index*4
		out[at], out[at+1], out[at+2] = entry.B, entry.G, entry.R
	}
	copy(out[pixels:], rows)
	return out
}

// TestNativeImageFactoryAndBlit covers the pair that puts the title's own
// artwork on the screen: the factory decodes the bitmap the title built, and
// the blit draws a region of it, leaving the transparent colour behind.
func TestNativeImageFactoryAndBlit(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	palette := []color.RGBA{
		{R: 0xff, G: 0x00, B: 0xff, A: 0xff}, // the colour that is not drawn
		{R: 0x10, G: 0x20, B: 0x30, A: 0xff},
		{R: 0x40, G: 0x50, B: 0x60, A: 0xff},
	}
	// Two rows of two pixels, bottom-up, each row padded to four bytes.
	rows := []byte{
		1, 2, 0, 0, // the bottom row of the image
		0, 2, 0, 0, // the top row: one transparent, one solid
	}
	bitmap := buildBitmap(2, 2, palette, rows)
	address, err := platform.client.Allocate(uint32(len(bitmap)))
	if err != nil {
		t.Fatal(err)
	}
	if err := platform.client.core.Memory().Write(address, bitmap); err != nil {
		t.Fatal(err)
	}

	// A class the platform does not build is refused rather than failed.
	if got := nativeCall(t, platform.createObject, nativeClassImage+1, address); got != 0 {
		t.Errorf("an unknown class answered %#x, want 0", got)
	}
	object := nativeCall(t, platform.createObject, nativeClassImage, address)
	if object == 0 {
		t.Fatal("the factory refused a bitmap")
	}
	// The object's first word points at the bitmap, because the title reads
	// that word itself on one of its paths — at this platform's own copy of
	// it rather than at what it was handed, which the title frees. See
	// TestNativeImageKeepsItsOwnBitmap.
	kept, err := platform.client.ReadWord(object)
	if err != nil || kept == 0 || kept == address {
		t.Errorf("object word 0 = %#x (%v), want a copy of the bitmap at %#x", kept, err, address)
	}
	if got := nativeRead(t, platform, kept, len(bitmap)); !bytes.Equal(got, bitmap) {
		t.Error("the copy the object names does not hold the bitmap")
	}
	decoded := platform.images[object].frame
	if got := decoded.RGBAAt(0, 0); got != palette[0] {
		t.Errorf("top-left = %+v, want the transparent entry %+v", got, palette[0])
	}
	if got := decoded.RGBAAt(0, 1); got != palette[1] {
		t.Errorf("bottom-left = %+v, want %+v", got, palette[1])
	}

	// Blit the whole image to (5,5). The transparent pixel leaves the frame
	// as it was; the others land.
	frame, _ := platform.Frame()
	frame.SetRGBA(5, 5, color.RGBA{R: 1, G: 2, B: 3, A: 0xff})
	platform.drawImage(platform.images[object], NativeBlit{X: 5, Y: 5, Width: 2, Height: 2, Pixels: object})
	if got := frame.RGBAAt(5, 5); got != (color.RGBA{R: 1, G: 2, B: 3, A: 0xff}) {
		t.Errorf("under the transparent pixel = %+v, want what was there", got)
	}
	if got := frame.RGBAAt(6, 5); got != palette[2] {
		t.Errorf("beside it = %+v, want %+v", got, palette[2])
	}
	if got := frame.RGBAAt(5, 6); got != palette[1] {
		t.Errorf("below it = %+v, want %+v", got, palette[1])
	}
}

// TestNativeImageRefusesWhatItCannotDecode keeps a format this platform does
// not read a refusal by name rather than a screen full of noise.
func TestNativeImageRefusesWhatItCannotDecode(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	bitmap := buildBitmap(2, 2, []color.RGBA{{}}, []byte{0, 0, 0, 0, 0, 0, 0, 0})
	binary.LittleEndian.PutUint16(bitmap[bitmapBitsPerPixelField:], 2)
	address, err := platform.client.Allocate(uint32(len(bitmap)))
	if err != nil {
		t.Fatal(err)
	}
	if err := platform.client.core.Memory().Write(address, bitmap); err != nil {
		t.Fatal(err)
	}
	thread := armcore.NewThread(armcore.NewContext())
	if err := thread.SetRegister(0, nativeClassImage); err != nil {
		t.Fatal(err)
	}
	if err := thread.SetRegister(1, address); err != nil {
		t.Fatal(err)
	}
	if _, err := platform.createObject(thread); err == nil || !strings.Contains(err.Error(), "bits per pixel") {
		t.Fatalf("error = %v, want one naming the depth", err)
	}
}

// TestNativeKeyCodesAreTheOnesTheTitleActsOn pins the translation from the
// WIPI codes every Host here already speaks to the codes this package's title
// compares against. The pad values are what driving the titles' own menus
// proved, at BREW's numbers; the digits are the block its numbered items answer
// to.
func TestNativeKeyCodesAreTheOnesTheTitleActsOn(t *testing.T) {
	for _, test := range []struct {
		from int32
		to   uint32
		what string
	}{
		{wipicrt.KeyUp, 0xe031, "up"},
		{wipicrt.KeyDown, 0xe032, "down"},
		{wipicrt.KeyLeft, 0xe033, "left"},
		{wipicrt.KeyRight, 0xe034, "right"},
		{wipicrt.KeyFire, 0xe035, "select"},
		{wipicrt.KeyClear, 0xe030, "clear"},
		{'0', 0xe021, "the zero key"},
		{'1', 0xe022, "the one key"},
		{'9', 0xe02a, "the nine key"},
		{'*', 0xe02b, "the star"},
		{'#', 0xe02c, "the hash key"},
	} {
		got, ok := nativeKeyCode(test.from)
		if !ok || got != test.to {
			t.Errorf("%s: code %d became %#x (%v), want %#x", test.what, test.from, got, ok, test.to)
		}
	}
	// A key the handset has no code for is refused rather than sent as itself:
	// an unmapped value is indistinguishable from a mapping that is wrong.
	for _, key := range []int32{wipicrt.KeyLeftSoft, wipicrt.KeyCall, wipicrt.KeyVolumeUp} {
		if _, ok := nativeKeyCode(key); ok {
			t.Errorf("code %d was translated; it has no established code here", key)
		}
	}
}

// TestNativeSavesOutliveTheSession covers the store behind the title's own
// files: what it writes is kept, and what it wrote before wins over the copy
// the package shipped.
func TestNativeSavesOutliveTheSession(t *testing.T) {
	store := memorySaveStore{}
	platform := newTestNativePlatform(t, map[string][]byte{"a title/config.dat": []byte("shipped")})
	platform.AttachSaves(store)

	name := nativeString(t, platform, "config.dat")
	file := nativeCall(t, platform.openFile, 0, name, 2)
	if file == 0 {
		t.Fatal("opening a shipped file for writing was refused")
	}
	payload := nativeString(t, platform, "written!")
	if got := nativeCall(t, platform.writeFile, file, payload, 8); got != 8 {
		t.Fatalf("wrote %d bytes, want 8", got)
	}
	nativeCall(t, platform.closeFile, file)
	if got, ok := store["fs/config.dat"]; !ok || string(got) != "written!" {
		t.Fatalf("store holds %q (%v), want the written bytes", got, ok)
	}

	// A second session over the same store reads back what the first wrote,
	// and not what the package carries.
	second := newTestNativePlatform(t, map[string][]byte{"a title/config.dat": []byte("shipped")})
	second.AttachSaves(store)
	contents, ok, readErr := second.contents("config.dat")
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !ok || string(contents) != "written!" {
		t.Fatalf("second session read %q (%v), want the save", contents, ok)
	}
	if platform.StoreFailures() != 0 {
		t.Errorf("%d writes were refused", platform.StoreFailures())
	}
}

// memorySaveStore is a SaveStore with no filesystem behind it.
type memorySaveStore map[string][]byte

func (store memorySaveStore) LoadSave(name string) ([]byte, bool) {
	data, ok := store[name]
	return data, ok
}

func (store memorySaveStore) StoreSave(name string, data []byte) error {
	store[name] = append([]byte(nil), data...)
	return nil
}

// TestNativeSoundRefusesWhatItCannotPlay covers the clip path's refusals. A
// title has no way to be told its sound did not play, so a clip this platform
// cannot read is silence and a counter rather than a stopped run.
func TestNativeSoundRefusesWhatItCannotPlay(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	platform.AttachAudio(nil)
	address, err := platform.client.Allocate(64)
	if err != nil {
		t.Fatal(err)
	}
	// Something that is not a SMAF file at all.
	if err := platform.client.core.Memory().Write(address, []byte("not a clip")); err != nil {
		t.Fatal(err)
	}
	if got := nativeCall(t, platform.setClip, 0, 0, address); got != 0 {
		t.Errorf("an unreadable clip answered %d, want 0", got)
	}
	// A SMAF header naming more than this platform will read.
	header := make([]byte, 8)
	copy(header, "MMMD")
	binary.BigEndian.PutUint32(header[4:], maxNativeClip)
	if err := platform.client.core.Memory().Write(address, header); err != nil {
		t.Fatal(err)
	}
	if got := nativeCall(t, platform.setClip, 0, 0, 0); got != 0 {
		t.Errorf("a null clip answered %d, want 0", got)
	}
	if got := nativeCall(t, platform.setClip, 0, 0, address); got != 0 {
		t.Errorf("an oversized clip answered %d, want 0", got)
	}
	// A null pointer is not a refusal — there was nothing to refuse — so the
	// two unreadable clips are what is counted.
	if platform.ClipRefusals() != 2 {
		t.Errorf("refusals = %d, want the two unreadable clips", platform.ClipRefusals())
	}
	// Playing and stopping with nothing loaded is not a failure either.
	if got := nativeCall(t, platform.playClip, 0); got != 1 {
		t.Errorf("playing nothing answered %d, want 1", got)
	}
	if got := nativeCall(t, platform.stopClip, 0); got != 1 {
		t.Errorf("stopping nothing answered %d, want 1", got)
	}
}

// TestNativeTimedServiceReportsItsEnd covers the service the title starts with
// a duration and then waits on: the flag it sets is cleared only by what its
// listener hears, so a platform that never reports the end leaves it waiting.
func TestNativeTimedServiceReportsItsEnd(t *testing.T) {
	clock := wipicrt.NewManualClock(time.Time{})
	platform := newTestNativePlatformOn(t, nil, clock)
	// A listener the module would have registered on the timed source.
	platform.listeners = append(platform.listeners, NativeListener{Source: nativeInterfaceTimed})
	if got := nativeCall(t, platform.startTimed, 0, 250); got != 1 {
		t.Fatalf("starting answered %d, want 1", got)
	}
	if _, err := platform.advanceTimed(context.Background()); err != nil {
		t.Fatalf("before the time is up: %v", err)
	}
	if !platform.timedRunning {
		t.Fatal("the service stopped before its time was up")
	}
	clock.Advance(300 * time.Millisecond)
	// The listener has no function to call, so delivering is a no-op; what is
	// under test is that the platform stops waiting exactly once.
	if _, err := platform.advanceTimed(context.Background()); err != nil {
		t.Fatalf("at the deadline: %v", err)
	}
	if platform.timedRunning {
		t.Error("the service is still running past its deadline")
	}
	if got := nativeCall(t, platform.startTimed, 0, 250); got != 1 {
		t.Fatal("restarting was refused")
	}
	if got := nativeCall(t, platform.stopTimed, 0); got != 1 || platform.timedRunning {
		t.Error("stopping did not cancel it")
	}
}

func TestNativeIdleWaitFollowsHostClock(t *testing.T) {
	for _, tc := range []struct {
		name  string
		clock wipicrt.Clock
		want  time.Duration
	}{
		{"wall", nil, 16 * time.Millisecond},
		{"manual", wipicrt.NewManualClock(time.Time{}), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			platform := newTestNativePlatformOn(t, nil, tc.clock)
			if wait := platform.UntilNextFrame(); wait != tc.want {
				t.Fatalf("empty queue wait = %v, want %v", wait, tc.want)
			}
			platform.posted = []nativePostedEvent{{}}
			if ran, err := platform.Tick(t.Context()); err != nil || ran || platform.UntilNextFrame() != tc.want {
				t.Fatalf("before application creation: ran %t, wait %v, error %v", ran, platform.UntilNextFrame(), err)
			}
			if _, ok := platform.NextFrame(); ok {
				t.Fatal("idle host wait became a guest deadline")
			}
		})
	}
}

func TestNativePostedEventIsDueBeforeNextFrame(t *testing.T) {
	clock := wipicrt.NewManualClock(time.Time{})
	platform := newTestNativePlatformOn(t, nil, clock)
	session := &NativeSession{source: clock, platform: platform}
	platform.posted = []nativePostedEvent{{}}
	platform.application = nativeRecordingApplication(t, platform)
	if wait := platform.UntilNextFrame(); wait != 0 {
		t.Fatalf("posted event wait = %v, want immediate delivery", wait)
	}
	nativeCall(t, platform.schedule, 0, 7, 0x1000, 0)
	if wait := platform.UntilNextFrame(); wait != 0 {
		t.Fatalf("posted event behind a future frame waited %v", wait)
	}
	now := clock.Now()
	if due, ok := session.NextDeadline(); !ok || !due.Equal(now) {
		t.Fatalf("posted event deadline = %v, %t; want %v", due, ok, now)
	}
	session.SkipToNextDeadline()
	if !clock.Now().Equal(now) {
		t.Fatal("skipped past a deliverable event")
	}
	platform.posted = nil
	if wait := platform.UntilNextFrame(); wait != 7*time.Millisecond {
		t.Fatalf("scheduled frame wait = %v, want 7ms", wait)
	}
	clock.Advance(8 * time.Millisecond)
	if wait := platform.UntilNextFrame(); wait != 0 {
		t.Fatalf("overdue frame waited %v", wait)
	}
}

// TestNativeSpeedMovesTheTitlesOwnClock covers the setting a Host offers a
// person. The title paces itself by reading the clock, so what a multiplier
// has to change is that clock — and what a Host waits between callbacks has to
// come back down by the same factor, or the game would be called at the rate
// it was written for however fast its clock ran.
func TestNativeSpeedMovesTheTitlesOwnClock(t *testing.T) {
	source := wipicrt.NewManualClock(time.Time{})
	platform := newTestNativePlatformOn(t, nil, source)
	// The title registers its frame: an interval, a function and a context.
	nativeCall(t, platform.schedule, 0, 50, 0x1000, 0)
	if wait := platform.UntilNextFrame(); wait != 50*time.Millisecond {
		t.Fatalf("wait at the written speed = %v, want 50ms", wait)
	}

	platform.SetSpeed(2)
	if speed := platform.Speed(); speed != 2 {
		t.Fatalf("speed = %v, want 2", speed)
	}
	if wait := platform.UntilNextFrame(); wait != 25*time.Millisecond {
		t.Errorf("wait at twice the speed = %v, want 25ms", wait)
	}

	// Ten milliseconds of the Host's time is twenty of the title's, which is
	// what a title measuring its own elapsed time reads.
	before := platform.clock.Now()
	source.Advance(10 * time.Millisecond)
	if seen := platform.clock.Now().Sub(before); seen != 20*time.Millisecond {
		t.Errorf("the title saw %v pass in 10ms, want 20ms", seen)
	}
	if wait := platform.UntilNextFrame(); wait != 15*time.Millisecond {
		t.Errorf("wait after 10ms = %v, want 15ms", wait)
	}
	source.Advance(15 * time.Millisecond)
	if wait := platform.UntilNextFrame(); wait != 0 {
		t.Errorf("wait once due = %v, want 0", wait)
	}

	// A multiplier outside the range clamps, and nothing selects the speed the
	// title was written for as surely as asking for none.
	platform.SetSpeed(0)
	if speed := platform.Speed(); speed != 1 {
		t.Errorf("speed after asking for none = %v, want 1", speed)
	}
}

// TestNativeSpeedTakesEverySettingAHostOffers covers the values the browser's
// own control carries. They are inside the range every platform here clamps
// to, so what this asserts is that none of them is quietly turned into
// another: a setting a person picks and does not get is worse than no setting.
func TestNativeSpeedTakesEverySettingAHostOffers(t *testing.T) {
	for _, multiplier := range []float64{0.25, 0.5, 0.75, 1, 1.5, 2, 4} {
		source := wipicrt.NewManualClock(time.Time{})
		platform := newTestNativePlatformOn(t, nil, source)
		platform.SetSpeed(multiplier)
		if speed := platform.Speed(); speed != multiplier {
			t.Errorf("speed = %v, want the %v that was asked for", speed, multiplier)
		}
		nativeCall(t, platform.schedule, 0, 48, 0x1000, 0)
		// A frame 48ms away on the title's clock is 48ms divided by the rate
		// on the Host's, which is what decides how often the game is stepped.
		want := time.Duration(float64(48*time.Millisecond) / multiplier)
		if wait := platform.UntilNextFrame(); wait != want {
			t.Errorf("at %vx the wait is %v, want %v", multiplier, wait, want)
		}
	}
}

// TestNativeSavesReachTheStoreAtABoundary covers what a title's write burst
// costs. The local one fills a scratch file 64 bytes at a time, and a store
// call per chunk rewrites the whole file once per chunk.
func TestNativeSavesReachTheStoreAtABoundary(t *testing.T) {
	store := &countingSaveStore{saves: map[string][]byte{}}
	platform := newTestNativePlatform(t, nil)
	platform.AttachSaves(store)

	name := nativeString(t, platform, "burst.dat")
	nativeCall(t, platform.createFile, 0, name)
	object := nativeCall(t, platform.openFile, 0, name, nativeModeReadWrite)
	if object == 0 {
		t.Fatal("opening the file the title created was refused")
	}
	chunk := nativeString(t, platform, "0123456789abcdef")
	for round := 0; round < 8; round++ {
		nativeCall(t, platform.writeFile, object, chunk, 16)
	}
	if store.stores != 0 {
		t.Errorf("%d store writes during the burst, want none until a boundary", store.stores)
	}
	nativeCall(t, platform.closeFile, object)
	if store.stores != 1 {
		t.Errorf("%d store writes at the close, want 1", store.stores)
	}
	if got := len(store.saves[nativeSaveKey("burst.dat")]); got != 128 {
		t.Errorf("stored %d bytes, want the 128 the title wrote", got)
	}
}

// TestNativeTruncatingOpenEmptiesTheFile covers the mode the specification
// names MC_FILE_OPEN_WRTRUNC. A shorter save written over a longer one would
// otherwise keep the tail of the one it replaced.
func TestNativeTruncatingOpenEmptiesTheFile(t *testing.T) {
	platform := newTestNativePlatform(t, map[string][]byte{"settings.dat": []byte("a much longer previous save")})
	name := nativeString(t, platform, "settings.dat")

	object := nativeCall(t, platform.openFile, 0, name, nativeModeWriteTruncate)
	if object == 0 {
		t.Fatal("the truncating open was refused")
	}
	chunk := nativeString(t, platform, "short")
	nativeCall(t, platform.writeFile, object, chunk, 5)
	nativeCall(t, platform.closeFile, object)

	if got, _, _ := platform.contents("settings.dat"); string(got) != "short" {
		t.Errorf("file = %q, want %q", got, "short")
	}

	// An ordinary write open keeps what is there, because the mode that empties
	// a file is the one that says so.
	object = nativeCall(t, platform.openFile, 0, name, 2)
	if got := platform.files[object]; got == nil || string(got.data) != "short" {
		t.Errorf("an ordinary write open did not keep the file it opened")
	}
}

// countingSaveStore counts what reaches it as well as keeping it.
type countingSaveStore struct {
	saves  map[string][]byte
	stores int
}

func (store *countingSaveStore) StoreSave(name string, data []byte) error {
	store.stores++
	store.saves[name] = append([]byte(nil), data...)
	return nil
}

func (store *countingSaveStore) LoadSave(name string) ([]byte, bool) {
	data, ok := store.saves[name]
	return data, ok
}

// TestNativeMappedSizeIsTheModuleSOwnLength keeps the loader from asking the
// information file for a number it can compute. An earlier pass required the
// file to name the module's page-rounded length and refused a package that did
// not; the tag it matched carries the same constant in three archives whose
// modules are three different sizes, so the requirement only turned two of them
// away.
func TestNativeMappedSizeIsTheModuleSOwnLength(t *testing.T) {
	for _, testCase := range []struct {
		name   string
		length int
		want   uint32
	}{
		{name: "a module inside one page", length: 8, want: nativePageSize},
		{name: "a module over a page boundary", length: nativePageSize + 1, want: 2 * nativePageSize},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			// The header says 0x25000 whatever the module is, the way all three
			// local archives do.
			archive := &NativeArchive{
				Module: make([]byte, testCase.length),
				Info:   NativeInfo{Sections: [][]uint32{{0x25000}}},
			}
			mapped, err := nativeMappedSize(archive)
			if err != nil {
				t.Fatalf("mapped size: %v", err)
			}
			if mapped != testCase.want {
				t.Errorf("mapped = %#x, want %#x", mapped, testCase.want)
			}
		})
	}
}

// TestNativeAllocatorReusesReleasedBlocks keeps a title that allocates and
// frees for a whole session from growing the arena for ever.
func TestNativeAllocatorReusesReleasedBlocks(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	first, err := platform.client.Allocate(64)
	if err != nil {
		t.Fatal(err)
	}
	platform.client.Free(first)
	second, err := platform.client.Allocate(64)
	if err != nil {
		t.Fatal(err)
	}
	if second != first {
		t.Errorf("second allocation at %#x, want the released %#x", second, first)
	}
	// A pointer the platform never handed out is ignored rather than refused.
	platform.client.Free(0xdeadbeef)
}

// TestNativeAllocationsAreEightAligned covers what the procedure call standard
// asks of a block a module stores a double into. The arena underneath aligns
// to four, so the rounding has to happen where the platform's own allocator
// hands one out — and it has to hold for every block rather than the first,
// which is what an odd size followed by another allocation shows.
func TestNativeAllocationsAreEightAligned(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	previous := uint32(0)
	for _, size := range []uint32{1, 3, 4, 5, 12, 13, 64, 100} {
		address, err := platform.client.Allocate(size)
		if err != nil {
			t.Fatalf("allocate %d bytes: %v", size, err)
		}
		if address%nativeBlockAlignment != 0 {
			t.Errorf("allocation of %d bytes at %#x, which is not %d-aligned", size, address, nativeBlockAlignment)
		}
		if previous != 0 && address <= previous {
			t.Errorf("allocation of %d bytes at %#x overlaps the block at %#x", size, address, previous)
		}
		previous = address
	}
}

// A title calls the platform for as long as it runs, so the ordered call log
// is bounded while the per-slot counts -- the answer the summary exists to
// give -- stay whole. The two used to be the same list, which meant a session
// paid for the summary by never giving the log back.
func TestNativeCallLogIsBoundedButTheCountsAreNot(t *testing.T) {
	client := &NativeClient{}
	const beyond = maxNativeRecordedCalls + 500

	for index := 0; index < beyond; index++ {
		client.recordCall(NativeCall{
			Surface: NativePlatformTable,
			Offset:  0x40,
			Slot:    16,
			Caller:  uint32(0x1000 + index),
			Served:  true,
		}, false)
	}

	if got := len(client.Calls()); got != maxNativeRecordedCalls {
		t.Errorf("ordered log kept %d calls, want it bounded at %d", got, maxNativeRecordedCalls)
	}
	if got := client.CallCount(); got != beyond {
		t.Errorf("CallCount() = %d, want %d", got, beyond)
	}

	summary := client.SlotSummary()
	if len(summary) != 1 {
		t.Fatalf("summary has %d rows, want one", len(summary))
	}
	// The count is the whole run's, not the window's: a slot called a hundred
	// thousand times is what says implementing it matters.
	if summary[0].Count != beyond {
		t.Errorf("slot counted %d calls, want %d", summary[0].Count, beyond)
	}
	if !summary[0].Served {
		t.Error("the slot was answered every time and the summary says it was a trap")
	}
	// First names the code to disassemble, so it has to survive the window
	// scrolling past the call it came from.
	if summary[0].First != 0x1000 {
		t.Errorf("first caller = %#x, want %#x", summary[0].First, 0x1000)
	}

	// A call that failed is the one a reader opened the log for, so it is kept
	// whatever the window already holds.
	client.recordCall(NativeCall{
		Surface: NativePlatformTable,
		Offset:  0x80,
		Slot:    32,
		Caller:  0xdead,
	}, true)
	kept := client.Calls()
	if last := kept[len(kept)-1]; last.Slot != 32 || last.Caller != 0xdead {
		t.Errorf("the failed call was dropped; last kept is slot %d from %#x", last.Slot, last.Caller)
	}
}

// A route waits on what the screen is doing — settled, or changed — and asks
// that question every tick. The digest is what makes it affordable, so what it
// has to answer is that an unchanged screen keeps its value and a drawn pixel
// moves it.
func TestNativeFrameDigestTracksTheScreen(t *testing.T) {
	platform := newTestNativePlatform(t, nil)

	blank := platform.FrameDigest()
	if blank == 0 {
		t.Fatal("a started platform has a screen, and its digest should not be the zero answer")
	}
	if again := platform.FrameDigest(); again != blank {
		t.Errorf("digest of an unchanged screen moved: %#x then %#x", blank, again)
	}

	rectangle, err := platform.client.Allocate(8)
	if err != nil {
		t.Fatal(err)
	}
	record := make([]byte, 8)
	binary.LittleEndian.PutUint16(record[0:], 2)
	binary.LittleEndian.PutUint16(record[2:], 3)
	binary.LittleEndian.PutUint16(record[4:], 4)
	binary.LittleEndian.PutUint16(record[6:], 5)
	if err := platform.client.core.Memory().Write(rectangle, record); err != nil {
		t.Fatal(err)
	}
	nativeCall(t, platform.drawRectangle, 0, rectangle, nativeNoColour, 0x0000ff00)

	if drawn := platform.FrameDigest(); drawn == blank {
		t.Error("the screen was drawn into and the digest did not move; a route would wait forever")
	}
}

// TestNativeReallocateKeepsWhatFits covers the platform table's third
// allocator. The module reads a pointer out of its own structure, asks for one
// byte more than the string it is about to write, stores the answer back and
// gives up if it is null — so what this has to get right is that the bytes
// already there survive the move.
func TestNativeReallocateKeepsWhatFits(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	first, err := platform.client.Allocate(8)
	if err != nil {
		t.Fatal(err)
	}
	if err := platform.client.core.Memory().Write(first, []byte("12345678")); err != nil {
		t.Fatal(err)
	}
	grown := nativeCall(t, platform.reallocate, first, 16)
	if grown == 0 {
		t.Fatal("growing a block answered nothing")
	}
	if got := nativeRead(t, platform, grown, 8); string(got) != "12345678" {
		t.Errorf("the grown block holds %q, want what was there", got)
	}
	// Growing gives the old block back, and the tail past what was carried is
	// clear the way a fresh allocation is.
	if _, ok := platform.client.blocks[first]; ok {
		t.Error("the block that was grown was not given back")
	}
	for _, value := range nativeRead(t, platform, grown+8, 8) {
		if value != 0 {
			t.Errorf("the tail of a grown block holds %#x, want it clear", value)
			break
		}
	}
	// Shrinking keeps the front, a null pointer allocates, and a zero size is
	// a free — which is what the library it stands in for does.
	shrunk := nativeCall(t, platform.reallocate, grown, 4)
	if got := nativeRead(t, platform, shrunk, 4); string(got) != "1234" {
		t.Errorf("the shrunk block holds %q, want the front of it", got)
	}
	if fresh := nativeCall(t, platform.reallocate, 0, 8); fresh == 0 {
		t.Error("reallocating a null pointer answered nothing")
	}
	if got := nativeCall(t, platform.reallocate, shrunk, 0); got != 0 {
		t.Errorf("reallocating to nothing answered %#x, want 0", got)
	}
	if _, ok := platform.client.blocks[shrunk]; ok {
		t.Error("reallocating to nothing did not give the block back")
	}
}

// TestNativeImageDecodesFourBitsPerPixel covers the depth a later module's
// artwork is at. Two pixels share a byte and the left one is the high nibble,
// and an odd width still occupies a whole byte before the row is padded — which
// is why the padding is computed from the bits rather than from a byte count.
func TestNativeImageDecodesFourBitsPerPixel(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	palette := []color.RGBA{
		{R: 0x10, G: 0x20, B: 0x30, A: 0xff},
		{R: 0x40, G: 0x50, B: 0x60, A: 0xff},
		{R: 0x70, G: 0x80, B: 0x90, A: 0xff},
	}
	// Three pixels a row, bottom-up: the first row of the file is the bottom
	// row of the picture.
	bitmap := buildBitmap(3, 2, palette, []byte{
		0x12, 0x00, 0x00, 0x00,
		0x01, 0x20, 0x00, 0x00,
	})
	binary.LittleEndian.PutUint16(bitmap[bitmapBitsPerPixelField:], 4)

	address, err := platform.client.Allocate(uint32(len(bitmap)))
	if err != nil {
		t.Fatal(err)
	}
	if err := platform.client.core.Memory().Write(address, bitmap); err != nil {
		t.Fatal(err)
	}
	decoded, err := platform.decodeBitmap(address)
	if err != nil {
		t.Fatalf("decode a four bit bitmap: %v", err)
	}
	for _, want := range []struct {
		x, y  int
		index int
	}{
		{x: 0, y: 0, index: 0}, {x: 1, y: 0, index: 1}, {x: 2, y: 0, index: 2},
		{x: 0, y: 1, index: 1}, {x: 1, y: 1, index: 2}, {x: 2, y: 1, index: 0},
	} {
		if got := decoded.RGBAAt(want.x, want.y); got != palette[want.index] {
			t.Errorf("pixel %d,%d = %v, want palette entry %d %v", want.x, want.y, got, want.index, palette[want.index])
		}
	}
}

// TestNativeFileStatusAnswersTheOpenFile covers the record a later module asks
// an open file for. It reads the length out of the third word and then reads
// that many bytes in a loop, so a platform that leaves this unanswered does not
// fail — it loops for ever.
func TestNativeFileStatusAnswersTheOpenFile(t *testing.T) {
	platform := newTestNativePlatform(t, map[string][]byte{"a title/data.bin": []byte("0123456789")})
	name := nativeString(t, platform, "data.bin")
	file := nativeCall(t, platform.openFile, 0, name, nativeModeRead)
	if file == 0 {
		t.Fatal("opening a name the package carries was refused")
	}
	record, err := platform.client.Allocate(nativeFileRecordSize)
	if err != nil {
		t.Fatal(err)
	}
	if got := nativeCall(t, platform.fileStatus, file, record); got == 0 {
		t.Error("the status of an open file answered nothing")
	}
	if got := binary.LittleEndian.Uint32(nativeRead(t, platform, record+nativeFileLengthOffset, 4)); got != 10 {
		t.Errorf("length = %d, want 10", got)
	}
}

// TestNativeInterfaceObjectAnswersItsReferenceCount covers the two slots every
// object in this protocol carries. A module that drops an interface it is done
// with reaches the second of them, and a trap there ends the run.
func TestNativeInterfaceObjectAnswersItsReferenceCount(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	client := platform.client
	// A number nothing else serves, so what answers is what this builds.
	const identifier = 0x0103028a
	object, err := client.InterfaceObject(identifier)
	if err != nil {
		t.Fatalf("build the interface object: %v", err)
	}
	surface := nativeInterfaceSurface(identifier)
	for _, tc := range []struct{ offset, count uint32 }{
		{nativeObjectAddRef, 2}, {nativeObjectRelease, 1}, {nativeObjectRelease, 0},
	} {
		handler := servedSlot(t, platform, surface, tc.offset)
		if got := nativeCall(t, handler, object); got != tc.count {
			t.Errorf("offset %#x returned count %d, want %d", tc.offset, got, tc.count)
		}
	}
	// A slot the platform serves itself is not replaced. The file interface's
	// drop is that: it is served before any module runs.
	if _, err := client.InterfaceObject(nativeInterfaceSound); err != nil {
		t.Fatalf("build the sound interface object: %v", err)
	}
	if _, ok := client.served[nativeSlotKey{
		surface: nativeInterfaceSurface(nativeInterfaceSound),
		slot:    nativeSoundSetClip / 4,
	}]; !ok {
		t.Error("building the object took a slot the platform had already served")
	}
}

// TestNativeLoaderPlantsWhatAModuleLooksForBelowItself covers the two words
// under the image and the room above the stack pointer. All three are things a
// module reads without asking, so nothing in a run names them when they are
// wrong: a later module compares the version word against 0x10000 and returns
// without writing its out parameter when it differs, and one copies a fixed
// 0x400 bytes out of a frame it declared as 0x58.
func TestNativeLoaderPlantsWhatAModuleLooksForBelowItself(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	memory := platform.client.core.Memory()

	below := make([]byte, 8)
	if err := memory.Read(wipicrt.ImageBase-8, below); err != nil {
		t.Fatalf("read the words below the image: %v", err)
	}
	if got := binary.LittleEndian.Uint32(below); got != nativeInterfaceVersion {
		t.Errorf("the word at ImageBase-8 = %#x, want %#x", got, nativeInterfaceVersion)
	}
	if got := binary.LittleEndian.Uint32(below[4:]); got == 0 {
		t.Error("the word at ImageBase-4 names no platform table")
	}

	stack, err := platform.client.thread.Register(armcore.RegisterSP)
	if err != nil {
		t.Fatal(err)
	}
	if got := wipicrt.ThreadStackBase + uint32(wipicrt.ThreadStackSize) - stack; got != nativeStackHeadroom {
		t.Errorf("the entry stack pointer leaves %#x above it, want %#x", got, nativeStackHeadroom)
	}
	// The room has to be mapped as well as reserved: what a module does with it
	// is read it.
	if err := memory.Read(stack, make([]byte, nativeStackHeadroom)); err != nil {
		t.Errorf("read the room above the entry stack pointer: %v", err)
	}
}

// nativeGateModule is a module that opens the way the later generation opens:
// it loads the word two below its own image and compares it against the
// version this loader plants. Nothing executes it — what it is for is the
// question "which generation is asking", which is answered from the bytes.
func nativeGateModule() []byte {
	module := make([]byte, 0x40)
	for _, instruction := range []struct {
		at   int
		word uint32
	}{
		{at: 0x00, word: 0xe92d400e}, // push {r1, r2, r3, lr}
		{at: 0x04, word: 0xe1a0c002}, // mov ip, r2
		{at: 0x08, word: 0xe59f2038}, // ldr r2, [pc, #0x38]
		{at: 0x0c, word: 0xe08f2002}, // add r2, pc, r2
		{at: 0x10, word: 0xe5122008}, // ldr r2, [r2, #-8]
		{at: 0x14, word: 0xe3520b40}, // cmp r2, #0x10000
		{at: 0x18, word: 0xe12fff1e}, // bx lr
	} {
		binary.LittleEndian.PutUint32(module[instruction.at:], instruction.word)
	}
	return module
}

// TestAsksForInterfaceVersionTellsTheGenerationsApart covers the question the
// file interface's answer depends on. The two generations of this package
// disagree about what a call means, and the module that asks what AEE it is
// running on is the one that means the later thing.
func TestAsksForInterfaceVersionTellsTheGenerationsApart(t *testing.T) {
	later := &NativeArchive{Module: nativeGateModule()}
	if !later.AsksForInterfaceVersion() {
		t.Error("a module that gates on the version was read as one that does not")
	}
	// The ARM immediate can encode the same threshold with different rotations.
	word := later.Module[0x14:]
	for _, encoding := range []uint32{0xe3520801, 0xe3520904, 0xe3520a10} {
		binary.LittleEndian.PutUint32(word, encoding)
		if !later.AsksForInterfaceVersion() {
			t.Errorf("version check with compare %#x was missed", encoding)
		}
	}
	binary.LittleEndian.PutUint32(word, 0xe3530801)
	if later.AsksForInterfaceVersion() {
		t.Error("comparison read a different register from the version load")
	}
	// The 2005 module's own opening, which never reads the word.
	earlier := make([]byte, 0x40)
	for index, word := range []uint32{
		0xe92d400e, // push {r1, r2, r3, lr}
		0xe3a03000, // mov r3, #0
		0xe58d3000, // str r3, [sp]
		0xe58d3004, // str r3, [sp, #4]
		0xe1a03002, // mov r3, r2
		0xe1a02001, // mov r2, r1
		0xe1a01000, // mov r1, r0
		0xe3a00014, // mov r0, #0x14
	} {
		binary.LittleEndian.PutUint32(earlier[index*4:], word)
	}
	if (&NativeArchive{Module: earlier}).AsksForInterfaceVersion() {
		t.Error("a module that never reads the word was read as one that gates on it")
	}
	// A module too short to hold the pair is the earlier answer rather than a
	// read past its end.
	if (&NativeArchive{Module: []byte{1, 2, 3}}).AsksForInterfaceVersion() {
		t.Error("a module shorter than the pair answered as though it carried it")
	}
	if (*NativeArchive)(nil).AsksForInterfaceVersion() {
		t.Error("no archive answered as though it carried the gate")
	}
}

func TestNativeFileTestReturnsStatus(t *testing.T) {
	files := map[string][]byte{"a title/data.bin": []byte("0123456789")}
	for _, testCase := range []struct {
		name           string
		module         []byte
		there, missing uint32
	}{
		{name: "before the interface version gate", module: nil, there: 0, missing: nativeFileFailed},
		{name: "a module that asks for a version", module: nativeGateModule(), there: 0, missing: nativeFileFailed},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			platform := newTestNativePlatform(t, files)
			if testCase.module != nil {
				platform.archive.Module = testCase.module
			}
			there := nativeString(t, platform, "data.bin")
			missing := nativeString(t, platform, "nothing.bin")
			if got := nativeCall(t, platform.fileExists, 0, there); got != testCase.there {
				t.Errorf("a name the package carries answered %d, want %d", got, testCase.there)
			}
			if got := nativeCall(t, platform.fileExists, 0, missing); got != testCase.missing {
				t.Errorf("a name it does not answered %d, want %d", got, testCase.missing)
			}
		})
	}
}

// TestNativePostedEventsComeBackOnTheNextTick covers how the later generation
// runs at all. Its start-up ends by posting an event to itself, and a platform
// that drops the post leaves a title that has finished starting up with
// nothing to do next. Delivery is on the next tick and not inside the call:
// the module posts from inside the handler that is running.
func TestNativePostedEventsComeBackOnTheNextTick(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	thread := armcore.NewThread(armcore.NewContext())
	// The first four arguments are in registers and the last two on the stack,
	// which is where the calling standard puts them.
	stack := wipicrt.ThreadStackBase + uint32(wipicrt.ThreadStackSize) - 0x100
	for index, value := range []uint32{0, 0, 0x103267f, 0x7009} {
		if err := thread.SetRegister(index, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := thread.SetRegister(armcore.RegisterSP, stack); err != nil {
		t.Fatal(err)
	}
	spilled := make([]byte, 8)
	binary.LittleEndian.PutUint32(spilled, 1)
	binary.LittleEndian.PutUint32(spilled[4:], 0x2a)
	if err := platform.client.core.Memory().Write(stack, spilled); err != nil {
		t.Fatal(err)
	}
	if _, err := platform.postEvent(thread); err != nil {
		t.Fatalf("post an event: %v", err)
	}
	if len(platform.posted) != 1 {
		t.Fatalf("posted %d events, want 1", len(platform.posted))
	}
	want := nativePostedEvent{Class: 0x103267f, Event: 0x7009, First: 1, Secon: 0x2a}
	if platform.posted[0] != want {
		t.Errorf("posted %+v, want %+v", platform.posted[0], want)
	}
	// Delivery needs an application to deliver to, and a run that has none is
	// a run that has not created one yet rather than one to fail.
	if err := platform.deliverPosted(context.Background()); err != nil {
		t.Fatalf("deliver with no application: %v", err)
	}
	if len(platform.posted) != 1 {
		t.Error("the queue was emptied with nothing to deliver it to")
	}
	// The bound is what turns a title posting to itself for ever into a report
	// rather than memory that never comes back.
	platform.posted = make([]nativePostedEvent, maxNativePostedEvents)
	if _, err := platform.postEvent(thread); err == nil {
		t.Error("a title posting past the bound was not reported")
	}
}

// TestNativeCancelTimerCancelsTheTimerItNames covers BREW's CancelTimer. A
// title keeps its one-shot frame running by cancelling it and setting it again
// inside the frame, and a platform that read the cancel as a request to run
// the function once more ran that frame on every pass as well as when its
// timer came due.
func TestNativeCancelTimerCancelsTheTimerItNames(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	nativeCall(t, platform.schedule, 0, 50, wipicrt.ImageBase, 0x1234)
	// Another function or another context names another timer.
	for _, other := range [][2]uint32{{wipicrt.ImageBase + 4, 0x1234}, {wipicrt.ImageBase, 0x9999}} {
		if got := nativeCall(t, platform.cancelTimer, 0, other[0], other[1]); got != 0 {
			t.Fatalf("cancel answered %d, want BREW's SUCCESS", got)
		}
		if len(platform.timers) == 0 {
			t.Fatalf("cancelling %#x/%#x cancelled the frame", other[0], other[1])
		}
	}
	nativeCall(t, platform.cancelTimer, 0, wipicrt.ImageBase, 0x1234)
	if len(platform.timers) != 0 {
		t.Fatal("the frame survived the cancel that named it")
	}
	if ran, err := platform.Tick(context.Background()); err != nil || ran {
		t.Fatalf("a tick after the cancel ran %t, %v; want nothing to run", ran, err)
	}
	// No function cancels every timer of the context.
	nativeCall(t, platform.schedule, 0, 50, wipicrt.ImageBase, 0x1234)
	nativeCall(t, platform.cancelTimer, 0, 0, 0x1234)
	if len(platform.timers) != 0 {
		t.Fatal("cancelling the context's timers left the frame")
	}
	// Cancelling a timer that was never set is harmless.
	if got := nativeCall(t, platform.cancelTimer, 0, wipicrt.ImageBase, 0x1234); got != 0 {
		t.Fatalf("cancelling nothing answered %d", got)
	}
}

// TestNativeScreenColourIsRecorded covers the pair a later module sets before
// it draws its own text. Nothing draws with them yet, so what this pins is
// that the call is not silently losing them.
func TestNativeScreenColourIsRecorded(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	nativeCall(t, platform.screenColour, 0, 2, 0xffffff00)
	nativeCall(t, platform.screenColour, 0, 1, 0)
	if got := platform.Colours(); len(got) != 2 || got[2] != 0xffffff00 || got[1] != 0 {
		t.Errorf("colours = %v, want the two the title set", got)
	}
}

// nativeRecordingApplication plants an application object whose handler counts
// the events it is given and keeps the last one, so a test can ask what a key
// actually sent. The handler is the third word of the object's table, which is
// where this protocol puts an object's dispatch.
//
// It answers in the object itself: +0x10 is the last event and +0x14 is how
// many there have been.
func nativeRecordingApplication(t *testing.T, platform *NativePlatform) uint32 {
	t.Helper()
	memory := platform.client.core.Memory()
	// ldr r2, [r0, #0x14] / add r2, r2, #1 / str r2, [r0, #0x14]
	// str r1, [r0, #0x10] / bx lr
	handler := make([]byte, 0, 20)
	for _, instruction := range []uint32{0xe5902014, 0xe2822001, 0xe5802014, 0xe5801010, 0xe12fff1e} {
		word := make([]byte, 4)
		binary.LittleEndian.PutUint32(word, instruction)
		handler = append(handler, word...)
	}
	body := wipicrt.ImageBase + 0x100
	if err := memory.Write(body, handler); err != nil {
		t.Fatalf("plant the handler: %v", err)
	}
	table, err := platform.client.Allocate(12)
	if err != nil {
		t.Fatal(err)
	}
	word := make([]byte, 4)
	binary.LittleEndian.PutUint32(word, body)
	if err := memory.Write(table+8, word); err != nil {
		t.Fatalf("plant the dispatch: %v", err)
	}
	object, err := platform.client.Allocate(0x20)
	if err != nil {
		t.Fatal(err)
	}
	binary.LittleEndian.PutUint32(word, table)
	if err := memory.Write(object, word); err != nil {
		t.Fatalf("plant the object: %v", err)
	}
	return object
}

// TestNativeKeySendsTheTypedEventBesideThePress covers the third key event.
// The press and the release are not the whole contract: a later module keeps a
// separate slot for the key that was *struck*, and one local title's opening
// screen reads only that one — so a platform that sends the pair and not this
// takes every key and acts on none of them.
func TestNativeKeySendsTheTypedEventBesideThePress(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	platform.application = nativeRecordingApplication(t, platform)
	object := platform.application
	last := func() (uint32, uint32) {
		t.Helper()
		return binary.LittleEndian.Uint32(nativeRead(t, platform, object+0x10, 4)),
			binary.LittleEndian.Uint32(nativeRead(t, platform, object+0x14, 4))
	}

	if err := platform.Key(context.Background(), NativeKeySelect, true); err != nil {
		t.Fatalf("key down: %v", err)
	}
	event, count := last()
	if count != 2 {
		t.Errorf("a press sent %d events, want the down and the typed key", count)
	}
	if event != nativeEventKeyTyped {
		t.Errorf("the last event of a press was %#x, want the typed key %#x", event, nativeEventKeyTyped)
	}

	if err := platform.Key(context.Background(), NativeKeySelect, false); err != nil {
		t.Fatalf("key up: %v", err)
	}
	event, count = last()
	if count != 3 {
		t.Errorf("a release sent %d events in all, want one more", count)
	}
	if event != nativeEventKeyUp {
		t.Errorf("a release sent %#x, want the up event %#x", event, nativeEventKeyUp)
	}

	// A key before the title has an object of its own is a refusal rather than
	// a call into nothing.
	platform.application = 0
	if err := platform.Key(context.Background(), NativeKeySelect, true); err == nil {
		t.Error("a key before the application existed was not refused")
	}
}

// TestNativeImageKeepsItsOwnBitmap covers what the factory owns. The title
// builds a bitmap, hands it over and **frees it on the next call**, so an
// object left pointing at what it was handed points into the arena's next
// tenant. The picture has to be this platform's copy, and the object has to
// name that copy, because the title reads the object's first word and draws
// through it.
func TestNativeImageKeepsItsOwnBitmap(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	palette := []color.RGBA{
		{R: 0xff, G: 0x00, B: 0xff, A: 0xff}, // the colour that is not drawn
		{R: 0x10, G: 0x20, B: 0x30, A: 0xff},
		{R: 0x40, G: 0x50, B: 0x60, A: 0xff},
	}
	bitmap := buildBitmap(2, 2, palette, []byte{1, 1, 0, 0, 1, 1, 0, 0})
	handed, err := platform.client.Allocate(uint32(len(bitmap)))
	if err != nil {
		t.Fatal(err)
	}
	memory := platform.client.core.Memory()
	if err := memory.Write(handed, bitmap); err != nil {
		t.Fatal(err)
	}
	object := nativeCall(t, platform.createObject, nativeClassImage, handed)
	if object == 0 {
		t.Fatal("the factory refused a bitmap it decodes")
	}
	kept := binary.LittleEndian.Uint32(nativeRead(t, platform, object, 4))
	if kept == handed {
		t.Fatal("the object names the bitmap it was handed, which the title frees")
	}
	if got := nativeRead(t, platform, kept, len(bitmap)); !bytes.Equal(got, bitmap) {
		t.Error("the copy does not hold what was handed over")
	}

	// The title frees what it handed over, and the arena lets the block again.
	platform.client.Free(handed)
	reused, err := platform.client.Allocate(uint32(len(bitmap)))
	if err != nil {
		t.Fatal(err)
	}
	if reused != handed {
		t.Logf("the arena let a different block (%#x, was %#x); the picture is what matters", reused, handed)
	}
	if err := memory.Write(reused, make([]byte, len(bitmap))); err != nil {
		t.Fatal(err)
	}
	source := platform.images[object]
	if source == nil {
		t.Fatal("the platform kept no image for the object it built")
	}
	if err := platform.refresh(source); err != nil {
		t.Fatalf("refresh after the title freed what it handed over: %v", err)
	}
	if got := source.frame.RGBAAt(0, 0); got != palette[1] {
		t.Errorf("the picture is %v after the block it came in was re-let, want %v", got, palette[1])
	}

	// What the title draws into the copy afterwards is what a blit reads.
	pixels := binary.LittleEndian.Uint32(bitmap[bitmapPixelOffsetField:])
	if err := memory.Write(kept+pixels, []byte{2, 2, 0, 0}); err != nil {
		t.Fatal(err)
	}
	if err := platform.refresh(source); err != nil {
		t.Fatalf("refresh after the title drew: %v", err)
	}
	// The rows are bottom-up, so the row written first is the bottom one.
	if got := source.frame.RGBAAt(0, 1); got != palette[2] {
		t.Errorf("what the title drew reads as %v, want %v", got, palette[2])
	}
}

// servedSlot is the handler a slot answers with, found the way a guest call
// finds it: by the surface and byte offset BREW's tables give it.
func servedSlot(t *testing.T, platform *NativePlatform, surface NativeSurface, offset uint32) NativeSlotHandler {
	t.Helper()
	handler, ok := platform.client.served[nativeSlotKey{surface: surface, slot: offset / 4}]
	if !ok {
		t.Fatalf("%s offset %#x is still a trap", surface, offset)
	}
	return handler
}

// TestNativeLibraryOrdersAndReadsNumbers covers the comparisons and the number
// reader BREW's helper table keeps beside its copies. A trap answers each of
// them with zero, which every caller reads as "the same" or "nothing": one
// later title's resource directory matched its first entry for every name, a
// sound search matched at its first byte, and a table sized by a count read
// out of a text field came out empty.
func TestNativeLibraryOrdersAndReadsNumbers(t *testing.T) {
	platform := newLaterNativePlatform(t)
	order := servedSlot(t, platform, NativePlatformTable, nativeSlotStringOrder)
	apple, applet, banana := nativeString(t, platform, "apple"), nativeString(t, platform, "applet"), nativeString(t, platform, "banana")
	high := nativeString(t, platform, "\xb0\xa1")
	for _, test := range []struct {
		left, right uint32
		want        int32
	}{
		{apple, apple, 0}, {apple, applet, -1}, {applet, apple, 1}, {banana, apple, 1},
		// Bytes compare unsigned, so a Korean string sorts after ASCII.
		{high, apple, 1},
	} {
		if got := int32(nativeCall(t, order, test.left, test.right)); got != test.want {
			t.Errorf("strcmp(%#x, %#x) = %d, want %d", test.left, test.right, got, test.want)
		}
	}

	// memcmp runs the length it is given, through a terminator.
	memory := servedSlot(t, platform, NativePlatformTable, nativeSlotMemoryOrder)
	left := nativeString(t, platform, "ab\x00cd")
	right := nativeString(t, platform, "ab\x00ce")
	if got := nativeCall(t, memory, left, right, 4); got != 0 {
		t.Errorf("memcmp over the equal four bytes = %d, want 0", int32(got))
	}
	if got := int32(nativeCall(t, memory, left, right, 5)); got >= 0 {
		t.Errorf("memcmp past the terminator = %d, want below zero", got)
	}

	decimal := servedSlot(t, platform, NativePlatformTable, nativeSlotDecimal)
	for text, want := range map[string]int32{
		"0": 0, "7": 7, "999": 999, " \t-42x": -42, "+5": 5, "": 0, "x1": 0, "2147483648": math.MinInt32,
	} {
		if got := int32(nativeCall(t, decimal, nativeString(t, platform, text))); got != want {
			t.Errorf("atoi(%q) = %d, want %d", text, got, want)
		}
	}
}

// TestNativeAllocationOfNothingIsNull covers BREW's heap, which answers a
// request for no bytes with null rather than failing it. One later title sizes
// each of its sounds from a table whose last entry is zero, keeps what it was
// handed and reads zero bytes into it.
func TestNativeAllocationOfNothingIsNull(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	allocate := servedSlot(t, platform, NativePlatformTable, nativeSlotAllocate)
	if got := nativeCall(t, allocate, 0); got != 0 {
		t.Errorf("an allocation of nothing answered %#x, want null", got)
	}
	if got := nativeCall(t, allocate, 16); got == 0 {
		t.Error("an allocation of sixteen bytes answered null")
	}
}

// TestNativeImageFactoryDescribesTheImage covers what BREW's SetupNativeImage
// answers beside the image for a later module: a description, which one later
// title sizes every blit from, and the flag saying the image is a block of its
// own. The 2005 module passes two pointers there too and has always run with
// nothing written through them, which it still does.
func TestNativeImageFactoryDescribesTheImage(t *testing.T) {
	describe := func(platform *NativePlatform) (uint32, []byte, byte) {
		t.Helper()
		bitmap := buildBitmap(3, 2, []color.RGBA{{A: 0xff}, {R: 0xff, A: 0xff}}, []byte{1, 0, 1, 0, 0, 1, 0, 0})
		source, err := platform.client.Allocate(uint32(len(bitmap)))
		if err != nil {
			t.Fatal(err)
		}
		if err := platform.client.core.Memory().Write(source, bitmap); err != nil {
			t.Fatal(err)
		}
		out, err := platform.client.Allocate(nativeImageInfoSize + 4)
		if err != nil {
			t.Fatal(err)
		}
		if err := platform.client.core.Memory().Write(out, bytes.Repeat([]byte{0xee}, nativeImageInfoSize+4)); err != nil {
			t.Fatal(err)
		}
		info, flag := out, out+nativeImageInfoSize+2
		object := nativeCall(t, platform.createObject, nativeClassImage, source, info, flag)
		return object, nativeRead(t, platform, info, nativeImageInfoSize), nativeRead(t, platform, flag, 1)[0]
	}

	object, record, flag := describe(newLaterNativePlatform(t))
	if object == 0 {
		t.Fatal("the factory refused a bitmap")
	}
	want := []byte{3, 0, 2, 0, 2, 0, 0, 0, 3, 0}
	if !bytes.Equal(record, want) {
		t.Errorf("description = % x, want % x (width, height, colours, not animated, frame width)", record, want)
	}
	if flag != 1 {
		t.Errorf("reallocation flag = %d, want 1: the image is this platform's own copy", flag)
	}

	object, record, flag = describe(newTestNativePlatform(t, nil))
	if object == 0 {
		t.Fatal("the factory refused a bitmap for the 2005 module")
	}
	if !bytes.Equal(record, bytes.Repeat([]byte{0xee}, nativeImageInfoSize)) || flag != 0xee {
		t.Errorf("for the 2005 module the factory wrote % x and flag %#x, want both left alone", record, flag)
	}
}

func TestNativeCurrentApplicationDuringFactory(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	lookup := servedSlot(t, platform, NativePlatformTable, nativeSlotCurrentApplication)
	if got := nativeCall(t, lookup); got != 0 {
		t.Fatalf("before publication, current application = %#x", got)
	}
	var published [4]byte
	binary.LittleEndian.PutUint32(published[:], 0x30024000)
	if err := platform.client.core.Memory().Write(nativeApplicationOut, published[:]); err != nil {
		t.Fatal(err)
	}
	if got := nativeCall(t, lookup); got != 0x30024000 {
		t.Errorf("during initialization, current application = %#x", got)
	}
	platform.application = 0x30028000
	if got := nativeCall(t, lookup); got != platform.application {
		t.Errorf("after factory return, current application = %#x", got)
	}
}

// TestNativeActiveAppletIsTheTitle covers BREW's ActiveApplet. The title is
// the only applet this platform runs, and one later title compares the answer
// with its own ClassID before it reads the handset's identity.
func TestNativeActiveAppletIsTheTitle(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	platform.archive.Info.Records = [][]uint32{{0x686f, 0, 0x3e8, 0, 0x10100000}}
	if got := nativeCall(t, servedSlot(t, platform, NativeEntryObject, nativeObjectActiveApplet), 0); got != 0x686f {
		t.Errorf("active applet = %#x, want the title's ClassID 0x686f", got)
	}
}

// TestNativeSeekFromTheEndAnswersTheGenerationThatAsked covers the end-relative
// seek the two generations read differently. A later module moves back from
// the end by a negative offset, the way BREW's IFILE_Seek does: one reads the
// last byte of a file it has just read to check it, and finding nothing there
// it gave up its start-up.
func TestNativeSeekFromTheEndAnswersTheGenerationThatAsked(t *testing.T) {
	files := map[string][]byte{"a title/data.bin": []byte("0123456789")}
	for _, test := range []struct {
		name   string
		module []byte
		offset int32
	}{
		{name: "the 2005 module", module: nil, offset: 0},
		{name: "a module that asks for a version", module: nativeGateModule(), offset: -1},
	} {
		t.Run(test.name, func(t *testing.T) {
			platform := newTestNativePlatform(t, files)
			if test.module != nil {
				platform.archive.Module = test.module
			}
			file := nativeCall(t, platform.openFile, 0, nativeString(t, platform, "data.bin"), nativeModeRead)
			if file == 0 {
				t.Fatal("the package's file did not open")
			}
			if got := nativeCall(t, platform.seekFile, file, nativeSeekEnd, uint32(test.offset)); got != 0 {
				t.Fatalf("seek answered %d, want 0", got)
			}
			buffer, err := platform.client.Allocate(4)
			if err != nil {
				t.Fatal(err)
			}
			if got := nativeCall(t, platform.readFile, file, buffer, 1); got != 1 {
				t.Fatalf("read %d bytes at the end, want the last one", got)
			}
			if got := nativeRead(t, platform, buffer, 1)[0]; got != '9' {
				t.Errorf("read %q, want the last byte '9'", got)
			}
		})
	}
}

// TestNativeLibraryWidensText covers BREW's STREXPAND, which a later title
// builds the text of its message box with: each character becomes a halfword,
// a single-byte one widened with a zero and a Korean one copied whole, the way
// the display reads a run. It stops at the count, the source's terminator or
// the destination's size, and ends what it wrote when there is room.
func TestNativeLibraryWidensText(t *testing.T) {
	platform := newLaterNativePlatform(t)
	widen := servedSlot(t, platform, NativePlatformTable, nativeSlotWiden)
	source := nativeString(t, platform, "1 \xb0\xa1!")
	destination, err := platform.client.Allocate(32)
	if err != nil {
		t.Fatal(err)
	}
	clear := func() {
		t.Helper()
		if err := platform.client.core.Memory().Write(destination, bytes.Repeat([]byte{0xee}, 32)); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct {
		name        string
		count, size uint32
		want        []byte
	}{
		{name: "the whole run", count: 5, size: 32, want: []byte{'1', 0, ' ', 0, 0xb0, 0xa1, '!', 0, 0, 0, 0xee}},
		{name: "a count past the terminator", count: 99, size: 32, want: []byte{'1', 0, ' ', 0, 0xb0, 0xa1, '!', 0, 0, 0, 0xee}},
		{name: "a count inside the run", count: 2, size: 32, want: []byte{'1', 0, ' ', 0, 0, 0, 0xee}},
		{name: "a size with no room to end it", count: 5, size: 6, want: []byte{'1', 0, ' ', 0, 0xb0, 0xa1, 0xee}},
		{name: "an odd size", count: 5, size: 5, want: []byte{'1', 0, ' ', 0, 0xee}},
		{name: "nothing to widen", count: 0, size: 32, want: []byte{0, 0, 0xee}},
	} {
		clear()
		nativeCall(t, widen, source, test.count, destination, test.size)
		if got := nativeRead(t, platform, destination, len(test.want)); !bytes.Equal(got, test.want) {
			t.Errorf("%s: wrote % x, want % x", test.name, got, test.want)
		}
	}
	// The display reads the wide run back as the text it came from.
	clear()
	nativeCall(t, widen, source, 5, destination, 32)
	if raw, err := platform.readText(destination, -1); err != nil || backend.DecodeEUCKR(raw) != "1 가!" {
		t.Errorf("the widened run reads as %q (%v), want %q", backend.DecodeEUCKR(raw), err, "1 가!")
	}
}

// TestNativeEarlierModuleKeepsItsHelperAnswers covers the 2005 module, which is
// not in the local corpus: the helper slots served here for later titles
// answer it with the zero a trap gave it and write nothing, which is what it
// has always run with.
func TestNativeEarlierModuleKeepsItsHelperAnswers(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	first, second := nativeString(t, platform, "12"), nativeString(t, platform, "34")
	out, err := platform.client.Allocate(32)
	if err != nil {
		t.Fatal(err)
	}
	untouched := bytes.Repeat([]byte{0xee}, 32)
	if err := platform.client.core.Memory().Write(out, untouched); err != nil {
		t.Fatal(err)
	}
	for _, slot := range []struct {
		offset    uint32
		arguments []uint32
	}{
		{nativeSlotStringOrder, []uint32{first, second}},
		{nativeSlotDecimal, []uint32{first}},
		{nativeSlotFloatOperation, []uint32{0, 0x3ff00000, 0, 0x40000000}},
		{nativeSlotFloatCompare, []uint32{0, 0x3ff00000, 0, 0x40000000}},
		{nativeSlotSeconds, nil},
		{nativeSlotDate, []uint32{0, out}},
		{nativeSlotMemoryOrder, []uint32{first, second, 2}},
		{0x24, []uint32{out, first}},
		{nativeSlotWiden, []uint32{first, 2, out, 32}},
	} {
		if got := nativeCall(t, servedSlot(t, platform, NativePlatformTable, slot.offset), slot.arguments...); got != 0 {
			t.Errorf("helper %#x answered the 2005 module %#x, want zero", slot.offset, got)
		}
	}
	if got := nativeRead(t, platform, out, 32); !bytes.Equal(got, untouched) {
		t.Errorf("a helper wrote % x for the 2005 module, want nothing written", got)
	}
}

// nativeFloatCall runs f_op or f_cmp on two doubles, each passed low word
// first in two registers, with the operation stacked, and answers r0 and r1.
func nativeFloatCall(t *testing.T, platform *NativePlatform, handler NativeSlotHandler, left, right float64, operation uint32) (uint32, uint32) {
	t.Helper()
	thread := armcore.NewThread(armcore.NewContext())
	l, r := math.Float64bits(left), math.Float64bits(right)
	for index, value := range []uint32{uint32(l), uint32(l >> 32), uint32(r), uint32(r >> 32)} {
		if err := thread.SetRegister(index, value); err != nil {
			t.Fatal(err)
		}
	}
	stack := wipicrt.ThreadStackBase + uint32(wipicrt.ThreadStackSize) - 0x200
	if err := thread.SetRegister(armcore.RegisterSP, stack); err != nil {
		t.Fatal(err)
	}
	if err := platform.client.core.Memory().Write(stack, binary.LittleEndian.AppendUint32(nil, operation)); err != nil {
		t.Fatal(err)
	}
	low, err := handler(thread)
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	high, err := thread.Register(1)
	if err != nil {
		t.Fatal(err)
	}
	return low, high
}

// TestNativeLibraryComputesDoubles covers BREW's f_op and f_cmp, the double
// arithmetic one later title races with: tens of thousands of calls a race,
// and a trap made every result nothing.
func TestNativeLibraryComputesDoubles(t *testing.T) {
	platform := newLaterNativePlatform(t)
	operation := servedSlot(t, platform, NativePlatformTable, nativeSlotFloatOperation)
	for _, test := range []struct {
		left, right float64
		kind        uint32
		want        float64
	}{
		{1.5, 2.25, nativeFloatAdd, 3.75},
		{1.5, 2.25, nativeFloatSubtract, -0.75},
		{1.5, -2, nativeFloatMultiply, -3},
		{1, 8, nativeFloatDivide, 0.125},
		{2, 10, nativeFloatPower, 1024},
		{2, 10, 99, 0},
	} {
		low, high := nativeFloatCall(t, platform, operation, test.left, test.right, test.kind)
		if got := math.Float64frombits(uint64(high)<<32 | uint64(low)); got != test.want {
			t.Errorf("f_op(%v, %v, %d) = %v, want %v", test.left, test.right, test.kind, got, test.want)
		}
	}
	compare := servedSlot(t, platform, NativePlatformTable, nativeSlotFloatCompare)
	for _, test := range []struct {
		left, right float64
		kind, want  uint32
	}{
		{1, 2, nativeFloatLess, 1}, {2, 2, nativeFloatLess, 0},
		{2, 2, nativeFloatLessEqual, 1}, {3, 2, nativeFloatLessEqual, 0},
		{2, 2, nativeFloatEqual, 1}, {2, 3, nativeFloatEqual, 0},
		{3, 2, nativeFloatGreater, 1}, {2, 2, nativeFloatGreater, 0},
		{2, 2, nativeFloatGreaterEqual, 1}, {1, 2, nativeFloatGreaterEqual, 0},
		{1, 2, 99, 0},
	} {
		if got, _ := nativeFloatCall(t, platform, compare, test.left, test.right, test.kind); got != test.want {
			t.Errorf("f_cmp(%v, %v, %d) = %d, want %d", test.left, test.right, test.kind, got, test.want)
		}
	}
}

// TestNativeClockAnswersTheDate covers BREW's GETTIMESECONDS and GETJULIANDATE,
// which a later title reads the time of day through when a game starts. The
// seconds are local time counted from BREW's epoch, and the date is those
// seconds read back, its week starting on Monday.
func TestNativeClockAnswersTheDate(t *testing.T) {
	start := time.Date(2007, time.March, 4, 5, 6, 7, 0, time.Local)
	platform := newTestNativePlatformOn(t, nil, wipicrt.NewManualClock(start))
	platform.archive.Module = nativeGateModule()
	_, offset := start.Zone()
	want := uint32(start.Unix() - nativeEpoch.Unix() + int64(offset))
	if got := nativeCall(t, servedSlot(t, platform, NativePlatformTable, nativeSlotSeconds)); got != want {
		t.Errorf("seconds = %d, want %d", got, want)
	}
	date := servedSlot(t, platform, NativePlatformTable, nativeSlotDate)
	out, err := platform.client.Allocate(nativeDateSize)
	if err != nil {
		t.Fatal(err)
	}
	read := func() []uint16 {
		raw := nativeRead(t, platform, out, nativeDateSize)
		fields := make([]uint16, nativeDateSize/2)
		for index := range fields {
			fields[index] = binary.LittleEndian.Uint16(raw[2*index:])
		}
		return fields
	}
	// A Sunday, the last day of BREW's week.
	nativeCall(t, date, 0, out)
	if got, want := read(), []uint16{2007, 3, 4, 5, 6, 7, 6}; !slices.Equal(got, want) {
		t.Errorf("the date now = %v, want %v", got, want)
	}
	// The epoch itself, a Sunday too; one day on is a Monday.
	nativeCall(t, date, 24*60*60, out)
	if got, want := read(), []uint16{1980, 1, 7, 0, 0, 0, 0}; !slices.Equal(got, want) {
		t.Errorf("a day after the epoch = %v, want %v", got, want)
	}
	// A null date is nothing to fill.
	nativeCall(t, date, 0, 0)
}

// TestNativeTickEndsSoundAndTimedServiceWithoutAFrame covers a title that
// cancels its frame and waits: one later title stops its frame between two
// screens and starts the next when its sound or its timed service ends. The
// tick still answers both, and the Host is told when to look again.
func TestNativeTickEndsSoundAndTimedServiceWithoutAFrame(t *testing.T) {
	clock := wipicrt.NewManualClock(time.Time{})
	platform := newTestNativePlatformOn(t, nil, clock)
	platform.listeners = append(platform.listeners, NativeListener{Source: nativeInterfaceTimed})
	if _, pending := platform.NextFrame(); pending {
		t.Fatal("a platform with nothing running asks to be ticked")
	}
	nativeCall(t, platform.startTimed, 0, 250)
	due, pending := platform.NextFrame()
	if !pending || !due.Equal(clock.Now().Add(250*time.Millisecond)) {
		t.Errorf("the next look is %v (%v), want the timed service's end", due, pending)
	}
	clock.Advance(300 * time.Millisecond)
	progressed, err := platform.Tick(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !progressed || platform.timedRunning {
		t.Errorf("a tick with no frame left the timed service running (progressed %v)", progressed)
	}

	// A sounding clip is looked at every poll interval, the end of it being
	// what the platform cannot schedule.
	platform.sounding = true
	if due, pending := platform.NextFrame(); !pending || !due.Equal(clock.Now().Add(nativeSoundPoll)) {
		t.Errorf("while sounding the next look is %v (%v), want one poll away", due, pending)
	}
}

// TestNativeClipRefusedWhileSoundingEndsTheSound covers a clip the decoder
// refuses being set while another is sounding. The old clip is closed to make
// room, so nothing is sounding any more, and the end has to be reported: the
// module clears its own "sounding" flag only when it hears it, and a refusal
// that left the platform's flag set kept that end from ever being delivered.
func TestNativeClipRefusedWhileSoundingEndsTheSound(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	platform.AttachAudio(nil)
	put := func(data []byte) uint32 {
		t.Helper()
		address, err := platform.client.Allocate(uint32(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		if err := platform.client.core.Memory().Write(address, data); err != nil {
			t.Fatal(err)
		}
		return address
	}
	if got := nativeCall(t, platform.setClip, 0, 0, put(wipicrttest.OneNoteSMAF())); got != 1 {
		t.Fatalf("a playable clip answered %d", got)
	}
	nativeCall(t, platform.playClip)
	if !platform.sounding {
		t.Fatal("the fixture clip is not sounding")
	}
	// A SMAF header over a body with nothing playable in it.
	refused := []byte{'M', 'M', 'M', 'D', 0, 0, 0, 2, 0, 0}
	if got := nativeCall(t, platform.setClip, 0, 0, put(refused)); got != 0 {
		t.Fatalf("an unplayable clip answered %d, want 0", got)
	}
	if _, err := platform.advanceSound(context.Background()); err != nil {
		t.Fatal(err)
	}
	if platform.sounding {
		t.Fatal("the sound the refused clip closed still reads as sounding")
	}
}

// TestNativeRunLogsAreBounded covers the lists the platform keeps of what a
// title did — the text it drew, the files it opened, the resources nobody
// answered. Each grew by one entry a call for the whole session; like the
// ordered call log they now keep the first entries a report reads.
func TestNativeRunLogsAreBounded(t *testing.T) {
	platform := newTestNativePlatform(t, nil)
	text := nativeTextAt(t, platform, []byte("A\x00"))
	name := nativeString(t, platform, "missing.dat")
	for range maxNativeRecordedNotes + 8 {
		nativeTextCall(t, platform, 0x8000, text, -1, 0, 0)
		nativeCall(t, platform.openFile, 0, name, nativeModeRead)
		platform.note("unanswered")
	}
	if got := len(platform.Messages()); got != maxNativeRecordedNotes {
		t.Errorf("messages kept %d entries, want %d", got, maxNativeRecordedNotes)
	}
	if got := len(platform.FileOpens()); got != maxNativeRecordedNotes {
		t.Errorf("file opens kept %d entries, want %d", got, maxNativeRecordedNotes)
	}
	if got := len(platform.ResourceNotes()); got != maxNativeRecordedNotes {
		t.Errorf("resource notes kept %d entries, want %d", got, maxNativeRecordedNotes)
	}
}

func TestNativeSubstringReturnsGuestAddress(t *testing.T) {
	p := newTestNativePlatform(t, nil)
	find := servedSlot(t, p, NativePlatformTable, 0xd8)
	haystack := nativeString(t, p, "image/zlib")
	for _, tc := range []struct {
		needle string
		want   uint32
	}{{"/z", haystack + 5}, {"", haystack}, {"png", 0}} {
		if got := nativeCall(t, find, haystack, nativeString(t, p, tc.needle)); got != tc.want {
			t.Errorf("substring %q = %#x, want %#x", tc.needle, got, tc.want)
		}
	}
}

func TestNativeBusyPollOnManualClock(t *testing.T) {
	clock := wipicrt.NewManualClock(time.Unix(123456, 0))
	p := newTestNativePlatformOn(t, nil, clock)
	read := servedSlot(t, p, NativePlatformTable, nativeSlotMilliseconds)
	for range 32 {
		nativeCall(t, read)
	}
	if got := nativeCall(t, read); got != 0 {
		t.Fatalf("short burst advanced %d ms", got)
	}
	for range 300 {
		nativeCall(t, read)
	}
	if got := nativeCall(t, read); got == 0 || got > 3 {
		t.Fatalf("busy loop advanced %d ms", got)
	}
	clock.Advance(time.Second)
	if got := nativeCall(t, read); got < 1001 || got > 1003 {
		t.Fatalf("post-wait clock = %d ms", got)
	}
}
