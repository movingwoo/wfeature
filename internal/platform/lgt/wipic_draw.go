package lgt

import (
	"context"
	"fmt"

	"github.com/movingwoo/wfeature/internal/armcore"
	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/curve"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
)

// handleDraw services the graphics slots that write pixels.
//
// Every one of them starts with the destination surface and ends with a
// pointer to the game's own MC_GrpContext — `MC_grpFillRect(dst, x, y, w, h,
// pgc)` — and the colour comes out of that context rather than from an
// argument of its own. Reading the first argument as a context and the last as
// a colour is what a title's fills looked like here before: the lookup missed,
// the call was refused, and every rectangle a game asked for went nowhere.
func (client *Client) handleDraw(ctx context.Context, thread *armcore.Thread, slot uint32) error {
	// Argument N is register N for the first four and then the stack, which is
	// the ARM procedure call standard.
	argument := func(index int) (int32, error) {
		if index < 4 {
			value, regErr := thread.Register(index)
			return int32(value), regErr
		}
		stack, regErr := thread.Register(armcore.RegisterSP)
		if regErr != nil {
			return 0, regErr
		}
		word, readErr := client.readWord(stack + uint32(index-4)*4)
		return int32(word), readErr
	}

	surface, err := argument(0)
	if err != nil {
		return err
	}
	target := client.framebuffer(uint32(surface))
	if target == nil {
		return answerCode(thread, wipiError)
	}
	values, err := readArguments(argument, drawArgumentCount(slot))
	if err != nil {
		return err
	}
	// The context is the last argument of every one of these but the pixel
	// read, which has none.
	contextPointer := uint32(0)
	if slot != slotGetRGBPixels {
		contextPointer = uint32(values[len(values)-1])
	}
	drawContext, err := client.contextFor(ctx, thread, target, contextPointer)
	if err != nil {
		return err
	}
	// A Clet may have written the surface directly since the last call, so the
	// runtime's copy is refreshed before it draws and written back after — over
	// the rows this call can reach and no more. See rowBand.
	drawContext.callbackUnlock = true
	band := drawBand(slot, drawContext, values)
	if err := client.syncRowsFromGuest(target, band); err != nil {
		return err
	}

	switch slot {
	case slotPutPixel:
		drawContext.put(int(values[1]), int(values[2]), drawContext.foreground)

	case slotDrawLine:
		drawContext.line(int(values[1]), int(values[2]), int(values[3]), int(values[4]), drawContext.foreground)

	case slotDrawRect, slotFillRect:
		if slot == slotFillRect {
			drawContext.fill(int(values[1]), int(values[2]), int(values[3]), int(values[4]), drawContext.foreground)
		} else {
			drawContext.rect(int(values[1]), int(values[2]), int(values[3]), int(values[4]), drawContext.foreground)
		}

	case slotDrawString:
		text, err := client.readString(uint32(values[3]), values[4])
		if err != nil {
			return err
		}
		drawContext.text(int(values[1]), int(values[2]), text, drawContext.foreground)

	case slotDrawUnicodeString:
		// `MC_grpDrawUnicodeString(dst, x, y, str, len, pgc)`: drawString's
		// shape over UTF-16 text, placed the way drawString places it. The
		// specification draws nothing for a length of zero or less, so unlike
		// drawString there is no terminated form.
		if values[4] > 0 {
			text, err := client.readUnicodeString(uint32(values[3]), values[4])
			if err != nil {
				return err
			}
			drawContext.text(int(values[1]), int(values[2]), text, drawContext.foreground)
		}

	case slotCopyArea:
		client.copyArea(drawContext, values[1:7])

	case slotCopyFramebuffer:
		if err := client.copyFramebuffer(drawContext, values[1:8]); err != nil {
			return err
		}

	case slotDrawImage:
		if err := client.drawImage(drawContext, values[1:8]); err != nil {
			return err
		}

	case slotDrawImageRegion:
		if err := client.drawImageRegion(drawContext, values[1:9]); err != nil {
			return err
		}

	case slotGetRGBPixels, slotSetRGBPixels:
		if err := client.transferRGBPixels(drawContext, slot, values[1:7]); err != nil {
			return err
		}

	case slotDrawPolygon, slotFillPolygon:
		xs, ys, err := client.readPolygonPoints(uint32(values[1]), uint32(values[2]), values[3])
		if err != nil {
			return err
		}
		drawContext.polygon(xs, ys, drawContext.foreground, slot == slotFillPolygon)

	case slotDrawArc, slotFillArc:
		// `MC_grpDrawArc(dst, x, y, w, h, s, e, pgc)`: the rectangle the arc is
		// inscribed in, then the start angle and the extent. Every span goes
		// through the same fill the rectangle calls use, so the context's clip
		// and pixel operation apply to a curve as they do to a rectangle.
		emit := func(span curve.Span) error {
			drawContext.fill(int(span.X), int(span.Y), int(span.Width), 1, drawContext.foreground)
			return nil
		}
		arc := curve.DrawArcWithin
		if slot == slotFillArc {
			arc = curve.FillArcWithin
		}
		if err := arc(drawContext.curveBounds(), values[1], values[2], values[3], values[4], values[5], values[6], emit); err != nil {
			return err
		}
	}

	// A pixel operation runs guest code, which can fail; put has no way to say
	// so while a draw is in flight.
	if drawContext.err != nil {
		return drawContext.err
	}
	if err := client.syncRowsToGuest(target, band); err != nil {
		return err
	}
	return answerCode(thread, wipiSuccess)
}

// drawBand is the rows one draw call can touch on its destination.
//
// The clip is the answer for every slot, because put refuses a pixel outside
// it; the switch only narrows that further where a slot's own arguments say
// so. A slot left out of the switch gets the clip, which is why leaving one
// out is safe and why a new slot does not have to be added here to be correct.
//
// `values` is the slot's arguments with the destination surface first, so
// values[1] is the first coordinate. The two compound slots read one rectangle
// and write another, and the band has to cover both: the source they read is
// this same surface's own pixels for a copy inside it, and a separate surface
// for a blit, which narrows itself where it syncs.
func drawBand(slot uint32, context *graphicsContext, values []int32) rowBand {
	// Keep all clipped rows when translation makes argument-space bands differ.
	clip := rowsAt(context.clipY, context.clipHeight)
	if context.offsetY != 0 {
		return rowsAt(0, context.target.height)
	}
	switch slot {
	case slotPutPixel:
		return clip.meet(rowsAt(int(values[2]), 1))
	case slotDrawLine:
		return clip.meet(rowsBetween(int(values[2]), int(values[4])))
	case slotDrawRect, slotFillRect, slotDrawArc, slotFillArc,
		slotGetRGBPixels, slotSetRGBPixels, slotDrawImage:
		return clip.meet(rowsAt(int(values[2]), int(values[4])))
	case slotCopyArea:
		// `MC_grpCopyArea(dst, x, y, w, h, sx, sy, pgc)` reads one rectangle of
		// this same surface and writes another. The write is clipped and the
		// read is not, so the band is the clipped destination joined with the
		// whole source.
		return clip.meet(rowsAt(int(values[2]), int(values[4]))).
			join(rowsAt(int(values[6]), int(values[4])))
	case slotCopyFramebuffer:
		return clip.meet(rowsAt(int(values[2]), int(values[4])))
	}
	return clip
}

// drawArgumentCount is how many arguments a draw slot takes, the destination
// surface included.
func drawArgumentCount(slot uint32) int {
	switch slot {
	case slotPutPixel:
		return 4
	case slotDrawLine, slotDrawRect, slotFillRect, slotDrawString, slotDrawUnicodeString:
		return 6
	case slotCopyArea, slotDrawArc, slotFillArc:
		return 8
	case slotCopyFramebuffer, slotDrawImage:
		return 9
	case slotDrawImageRegion:
		return 10
	case slotGetRGBPixels:
		return 7
	case slotSetRGBPixels:
		return 8
	case slotDrawPolygon, slotFillPolygon:
		return 5
	}
	return 4
}

// maxPolygonPoints bounds a polygon the guest describes. The count arrives as
// a word from the game and the arrays behind it are the game's own memory, so
// a wrong one has to cost a refused call rather than a read of the whole
// address space.
const maxPolygonPoints = 1024

// readPolygonPoints reads the parallel M_Int32 coordinate arrays a polygon
// call names. The specification passes the vertices as two arrays and a count
// rather than as points, which is the shape both the C and the Java sides use.
func (client *Client) readPolygonPoints(xPointer, yPointer uint32, count int32) ([]int, []int, error) {
	if count <= 0 {
		return nil, nil, nil
	}
	if count > maxPolygonPoints {
		return nil, nil, fmt.Errorf("LGT polygon point count %d exceeds %d", count, maxPolygonPoints)
	}
	xs := make([]int, count)
	ys := make([]int, count)
	for index := int32(0); index < count; index++ {
		x, err := client.readWord(xPointer + uint32(index)*4)
		if err != nil {
			return nil, nil, err
		}
		y, err := client.readWord(yPointer + uint32(index)*4)
		if err != nil {
			return nil, nil, err
		}
		xs[index], ys[index] = int(int32(x)), int(int32(y))
	}
	return xs, ys, nil
}

// readString reads the string a draw call names. A length of -1 means the
// string is terminated rather than counted, which is how the shared WIPI
// surface spells "measure it yourself".
func (client *Client) readString(pointer uint32, length int32) (string, error) {
	if pointer == 0 {
		return "", nil
	}
	if length < 0 {
		return client.readCText(pointer)
	}
	if length == 0 {
		return "", nil
	}
	// The count is the guest's own. Bound it before scanning guest memory
	// or allocating a buffer for the bytes found. A line of text drawn or
	// measured on a handset is nowhere near the bound a strlen has, so a
	// count past it is a bad argument rather than a string.
	if uint32(length) > maxCStringLength {
		return "", fmt.Errorf("LGT string of %d bytes at %#x exceeds the limit", length, pointer)
	}
	// The count caps a C string. A Clet can pass the total byte count for
	// two dialogue lines while drawing the first from a NUL-padded slot.
	text, _, err := wipicrt.ReadGuestString(client.core.Memory(), pointer, uint32(length), 1)
	if err != nil {
		return "", err
	}
	return backend.DecodeEUCKR(text), nil
}

// readCText is readCString for a run of text rather than for a name: the bytes
// a handset draws are EUC-KR, and rendering them as themselves puts a
// codepoint-marked box on the screen for every half of every syllable. One
// title's whole notice screen read that way. See backend.DecodeEUCKR for why the plain
// reader does not do this.
// maxUnicodeTextUnits bounds a terminated UTF-16 string, the same 4,096 a
// terminated C string is read to (readCString).
const maxUnicodeTextUnits = 4096

// readUnicodeString reads the UTF-16 text a unicode string call names: count
// units, or up to the terminating zero when the count is -1. Any other count
// below one is no text.
func (client *Client) readUnicodeString(pointer uint32, length int32) (string, error) {
	if pointer == 0 || length == 0 || length < -1 {
		return "", nil
	}
	memory := client.core.Memory()
	if length == -1 {
		units := make([]uint16, 0, 32)
		var unit [2]byte
		for len(units) < maxUnicodeTextUnits {
			if err := memory.Read(pointer+uint32(len(units))*2, unit[:]); err != nil {
				return "", err
			}
			if unit[0] == 0 && unit[1] == 0 {
				return javaTextOfUnits(units), nil
			}
			units = append(units, uint16(unit[0])|uint16(unit[1])<<8)
		}
		return "", fmt.Errorf("LGT unicode string at %#x has no end within %d units", pointer, maxUnicodeTextUnits)
	}
	if uint32(length) > maxCStringLength/2 {
		return "", fmt.Errorf("LGT unicode string of %d units at %#x exceeds the limit", length, pointer)
	}
	data := make([]byte, int(length)*2)
	if err := memory.Read(pointer, data); err != nil {
		return "", err
	}
	units := make([]uint16, length)
	for index := range units {
		units[index] = uint16(data[2*index]) | uint16(data[2*index+1])<<8
	}
	return javaTextOfUnits(units), nil
}

func (client *Client) readCText(address uint32) (string, error) {
	text, err := client.readCString(address)
	if err != nil {
		return "", err
	}
	return backend.DecodeEUCKR([]byte(text)), nil
}

func readArguments(read func(int) (int32, error), count int) ([]int32, error) {
	values := make([]int32, count)
	for index := 0; index < count; index++ {
		value, err := read(index)
		if err != nil {
			return nil, err
		}
		values[index] = value
	}
	return values, nil
}

// copyArea moves a rectangle inside one surface. The copy goes through a
// snapshot so an overlapping move does not read pixels it has already
// written.
func (client *Client) copyArea(context *graphicsContext, values []int32) {
	destinationX, destinationY := int(values[0]), int(values[1])
	width, height := int(values[2]), int(values[3])
	sourceX, sourceY := int(values[4]), int(values[5])
	if context.target == nil || width <= 0 || height <= 0 {
		return
	}
	firstRow, lastRow, firstColumn, lastColumn, ok := context.blitSteps(context.target, values[0:4], values[4:6])
	if !ok {
		return
	}
	snapshot := append([]uint16(nil), context.target.pixels...)
	stride := context.target.width
	for row := firstRow; row < lastRow; row++ {
		for column := firstColumn; column < lastColumn; column++ {
			sx, sy := sourceX+column, sourceY+row
			if sx < 0 || sy < 0 || sx >= context.target.width || sy >= context.target.height {
				continue
			}
			context.put(destinationX+column, destinationY+row, snapshot[sy*stride+sx])
		}
	}
}

// blitSteps answers the rows and columns of a surface copy that can change a
// pixel: those whose source pixel is on the source surface and whose
// destination is drawable. rectangle is the copy's destination x, y, width and
// height, and origin its source x and y, all as the guest passed them.
//
// The loops run over these rather than over the guest's width and height,
// which nothing bounds: a copy of 0x7fffffff by 0x7fffffff is one call, run in
// host code with the platform lock held. The steps skipped are exactly the
// ones the loop body would have skipped, so the copy is the same. See drawable.
func (context *graphicsContext) blitSteps(
	source *framebuffer, rectangle []int32, origin []int32,
) (firstRow, lastRow, firstColumn, lastColumn int, ok bool) {
	left, top, right, bottom, drawable := context.drawable()
	if !drawable {
		return 0, 0, 0, 0, false
	}
	width, height := int64(rectangle[2]), int64(rectangle[3])
	readFirst, readLast := runSteps(int64(origin[1]), 1, height, 0, int64(source.height))
	drawFirst, drawLast := runSteps(int64(rectangle[1]), 1, height, top, bottom)
	firstRow, lastRow = int(max(readFirst, drawFirst)), int(min(readLast, drawLast))
	readFirst, readLast = runSteps(int64(origin[0]), 1, width, 0, int64(source.width))
	drawFirst, drawLast = runSteps(int64(rectangle[0]), 1, width, left, right)
	firstColumn, lastColumn = int(max(readFirst, drawFirst)), int(min(readLast, drawLast))
	return firstRow, lastRow, firstColumn, lastColumn, firstRow < lastRow && firstColumn < lastColumn
}

// maskPixel is the colour a surface copy leaves behind: pure magenta, which
// RGB565 spells 0xf81f. It is the transparent colour this API is used with,
// and it is a property of the platform rather than of a call — nothing in
// MC_grpCopyFrameBuffer's arguments or in MC_GrpContext carries one, and the
// titles here never set the context's transparency field.
//
// What settles it is what a caller has to be able to do. One engine renders
// text by clearing a strip offscreen to this colour, drawing the glyph into
// it through the framebuffer pointer, and copying the glyph's cell onto a
// background it must not erase; its outlined-text path is the same copy run
// four more times at one-pixel offsets. An opaque copy would put a magenta
// box behind every character on every screen, and the game has no other blit
// to reach for.
const maskPixel = uint16(0xf81f)

// copyFramebuffer blits a rectangle of another surface into this one, leaving
// the mask colour behind:
// `MC_grpCopyFrameBuffer(dst, dx, dy, w, h, src, sx, sy, pgc)`.
func (client *Client) copyFramebuffer(context *graphicsContext, values []int32) error {
	destinationX, destinationY := int(values[0]), int(values[1])
	width, height := int(values[2]), int(values[3])
	source := client.framebuffer(uint32(values[4]))
	sourceX, sourceY := int(values[5]), int(values[6])
	if source == nil || width <= 0 || height <= 0 {
		return nil
	}
	if err := client.syncRowsFromGuest(source, rowsAt(sourceY, height)); err != nil {
		return err
	}
	firstRow, lastRow, firstColumn, lastColumn, ok := context.blitSteps(source, values[0:4], values[5:7])
	if !ok {
		return nil
	}
	pixels := source.pixels
	if source == context.target {
		pixels = append([]uint16(nil), pixels...)
	}
	for row := firstRow; row < lastRow; row++ {
		for column := firstColumn; column < lastColumn; column++ {
			sx, sy := sourceX+column, sourceY+row
			if sx < 0 || sy < 0 || sx >= source.width || sy >= source.height {
				continue
			}
			pixel := pixels[sy*source.width+sx]
			if pixel == maskPixel {
				continue
			}
			context.put(destinationX+column, destinationY+row, pixel)
		}
	}
	return nil
}

// transferRGBPixels moves a rectangle between a guest int array and the
// surface, in the 0x00RRGGBB form the WIPI spec uses:
// `MC_grpGetRGBPixels(dst, x, y, w, h, pd, ipl)`.
func (client *Client) transferRGBPixels(context *graphicsContext, slot uint32, values []int32) error {
	x, y := int(values[0]), int(values[1])
	width, height := int(values[2]), int(values[3])
	pointer := uint32(values[4])
	bytesPerLine := int(values[5])
	if pointer == 0 || width <= 0 || height <= 0 {
		return nil
	}
	if bytesPerLine <= 0 {
		bytesPerLine = width * 4
	}
	if uint64(width)*uint64(height) > maxPixelTransfer {
		return fmt.Errorf("LGT pixel transfer of %dx%d exceeds the limit", width, height)
	}
	for row := 0; row < height; row++ {
		for column := 0; column < width; column++ {
			address := pointer + uint32(row*bytesPerLine+column*4)
			if slot == slotGetRGBPixels {
				pixel := uint16(0)
				if context.target != nil {
					sx, sy := x+column, y+row
					if sx >= 0 && sy >= 0 && sx < context.target.width && sy < context.target.height {
						pixel = context.target.pixels[sy*context.target.width+sx]
					}
				}
				red, green, blue := unpack565(pixel)
				if err := client.writeWord(address, red<<16|green<<8|blue); err != nil {
					return err
				}
				continue
			}
			word, err := client.readWord(address)
			if err != nil {
				return err
			}
			context.put(x+column, y+row, rgb565(word>>16&0xff, word>>8&0xff, word&0xff))
		}
	}
	return nil
}

const maxPixelTransfer = 1 << 22
