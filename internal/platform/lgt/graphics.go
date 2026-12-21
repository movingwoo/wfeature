package lgt

import (
	"context"
	"fmt"
	"math/bits"
	"sync"
	"time"

	"github.com/movingwoo/wfeature/internal/armcore"
	"github.com/movingwoo/wfeature/internal/curve"
	"github.com/movingwoo/wfeature/internal/glyph"
)

// framebuffer is one drawable surface. LGT games reach the LCD's pixels
// directly through the OEM framebuffer accessors, so the pixels live in guest
// memory as well as here: `address` is where the guest sees them.
type framebuffer struct {
	handle  uint32
	width   int
	height  int
	address uint32
	pixels  []uint16
	// screen marks the LCD itself, which is the only surface MC_grpFlushLcd
	// presents.
	screen bool
	// opaque is the transparency an image's encoding declared, one entry per
	// pixel, and nil when every pixel is drawn — which is every surface that
	// is not a decoded image. RGB565 has no alpha channel to carry it. See
	// wipic_image.go.
	opaque []bool
	source *imageSource
	// A unique, noncolliding encoded color key follows guest pixel edits;
	// ambiguous alpha masks retain their positional representation.
	colorKeyed     bool
	transparentKey uint16
	// drawnHere marks a surface an AOT Java `Graphics` has drawn into, which
	// makes the runtime's copy the only correct one. A Java title never
	// receives a surface's address and never writes a pixel through guest
	// memory, so re-reading one is not a refresh — it is a wipe with whatever
	// the guest happens to hold, which for a picture the title built and drew
	// into is zeros. See syncFromGuest.
	drawnHere bool
}

// bytesPerLine is what MC_grpGetFrameBufferBpl reports: RGB565 is two bytes a
// pixel.
func (buffer *framebuffer) bytesPerLine() int { return buffer.width * 2 }

// graphicsContext is the clip, colour and font state a draw call reads. It is
// not owned by this platform: MC_GrpContext is a structure the game allocates
// and hands to every draw call, so this is a view read out of guest memory for
// the duration of one call rather than a registered object.
type graphicsContext struct {
	target         *framebuffer
	offsetX        int
	offsetY        int
	callbackUnlock bool
	clipX          int
	clipY          int
	clipWidth      int
	clipHeight     int
	foreground     uint16
	background     uint16
	fontHeight     int
	transparent    bool
	// xor draws the difference between the colour and what is already there,
	// which is the mode a Java title sets with `Graphics.setXORMode`.
	xor bool
	// op is the pixel operation the game installed in this context, and the
	// three fields below are what running it needs. The specification makes
	// the drawing modes exclusive — setting one cancels the other — so xor
	// wins over an operation rather than compounding with it.
	//
	// The call's context and thread are held here rather than passed down
	// because every draw path funnels through put, and this structure already
	// lives for exactly one platform call: it is a view of guest memory read
	// on entry and discarded on return, not a registered object.
	op     pixelOp
	client *Client
	ctx    context.Context
	thread *armcore.Thread
	// err is the first failure a pixel operation reported. put has no way to
	// return one and a draw that silently kept going would write the rest of
	// its pixels unblended, so the draw slot checks this before it answers.
	err error
}

// The MC_GrpContext layout and the field identifiers MC_grpSetContext selects
// with. The identifiers are confirmed by the titles here: one sets 1 six
// hundred times while drawing (a colour, in this LCD's 16-bit pixel format), 0
// with a pointer when it changes what it is allowed to touch, and 7 once at
// startup with a font. The rest of the layout is carried along because the
// structure is the game's own and the offsets have to agree with whatever else
// it does to it.
const (
	grpContextMask        = 0
	grpContextClip        = 4 // four uint16: left, top, and the corner past right, bottom
	grpContextForeground  = 12
	grpContextBackground  = 16
	grpContextTransparent = 20
	grpContextAlpha       = 24
	grpContextOffset      = 28 // two uint16: x, y — an array of two M_Int32 to the game
	grpContextPixelOp     = 32
	grpContextParam1      = 36
	grpContextReserved    = 40
	grpContextFont        = 44
	grpContextStyle       = 48
	grpContextSize        = 52
)

const (
	grpFieldClip = iota
	grpFieldForeground
	grpFieldBackground
	grpFieldTransparent
	grpFieldAlpha
	grpFieldPixelOp
	grpFieldParam1
	grpFieldFont
	grpFieldStyle
	grpFieldXorMode
	grpFieldOffset
	grpFieldOutline
)

// guestClock is the game's timeline. It advances with the session rather than
// with the wall clock, so a Host batching ticks sees the same sequence as one
// running in real time, only faster — the same decision KTF made.
//
// It also advances with the work the guest does, and that part is not a
// refinement: a title's loading screen spins on MC_knlCurrentTime waiting for
// a deadline to pass, and it does that inside one Clet call. A clock that only
// the Host moves cannot move during a call, so the wait never ends and the run
// dies on the instruction ceiling with the same timestamp on every read. Time
// that advances with instructions retired is also what the handset had.
//
// The work part is measured from the last tick rather than from the start, so
// the two do not compound over a run: a tick sets the floor and moves the
// baseline, and instructions carry the clock forward from there until the next
// one. Within a tick, a frame that does more work is a frame that took longer,
// which is the same thing a handset would have reported.
//
// **A floor is the larger of the two, not their sum.** A tick is how much time
// the Host says has passed; the work is how much of it the guest was busy for.
// A frame that spent 43ms of guest work inside a 50ms tick took 50ms — 7ms of
// it idle — and adding them made it 93. That ran every title here at about
// 1.9x speed, which is invisible in a screenshot and wrong in every animation,
// timer and cutscene. Only when the work overruns the tick does it win, which
// is the case that matters for a spin-wait: a loading screen that burns three
// seconds of instructions inside one call moves the clock three seconds.
type guestClock struct {
	mu       sync.Mutex
	elapsed  time.Duration
	origin   time.Time
	steps    func() uint64
	baseline uint64
}

// guestInstructionsPerMillisecond is the rate the work clock runs at — the
// speed of the handset this platform is standing in for. It decides two
// things: what a spin-wait costs (a game waiting 100ms spends fifteen million
// instructions on it, well inside one Clet call's three billion), and, because
// a frame's computation is charged to the guest's own clock, **whether a title
// gets the frame period it asks for**.
//
// It is a variable rather than a constant only so a local measurement can try
// another rate: `TestLocalLGTLoadCostProbe` takes one from `WFEATURE_GUEST_MIPS`
// and puts it back. Nothing in the running emulator writes it.
//
// The number is 150,000 because that is where the local corpus stops being
// held back by it — see `docs/history/lgt.md`, "What the rate has to be for a title to
// get the period it asks for".
var guestInstructionsPerMillisecond uint64 = 150_000

func newGuestClock(steps func() uint64) *guestClock {
	return &guestClock{
		origin: time.Date(2008, time.January, 1, 0, 0, 0, 0, time.UTC),
		steps:  steps,
	}
}

func (clock *guestClock) advance(delta time.Duration) time.Duration {
	clock.mu.Lock()
	// The tick is a floor rather than an addition: the guest was busy for the
	// work and idle for the rest of the tick, so the tick is what passed unless
	// the work ran past it. Taking the larger of the two is also what keeps
	// time from going backwards at the boundary, since a reader inside the tick
	// has already seen elapsed plus the work.
	applied := delta
	if work := clock.workSince(); work > delta {
		applied = work
	}
	clock.elapsed += applied
	if clock.steps != nil {
		clock.baseline = clock.steps()
	}
	clock.mu.Unlock()
	return applied
}

// advanceTo moves the clock on until now reads at least target, and answers
// how far it moved. The work since the last tick is charged as advance charges
// it and the rest of the way is idle time; a target the clock has passed moves
// it by the work alone, never back.
//
// It is what reaching a deadline takes. A wait measured from now and handed to
// advance falls short of the deadline: now is elapsed plus the work, and
// advance adds the larger of the wait and the work rather than their sum, so
// the clock lands short by the smaller of the two.
func (clock *guestClock) advanceTo(target time.Duration) time.Duration {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	before := clock.elapsed
	clock.elapsed = max(target, clock.elapsed+clock.workSince())
	if clock.steps != nil {
		clock.baseline = clock.steps()
	}
	return clock.elapsed - before
}

// workSince is how much time the instructions retired since the last tick
// stand for. The caller holds the lock.
func (clock *guestClock) workSince() time.Duration {
	if clock.steps == nil {
		return 0
	}
	steps := clock.steps()
	if steps <= clock.baseline {
		return 0
	}
	return time.Duration((steps-clock.baseline)/guestInstructionsPerMillisecond) * time.Millisecond
}

func (clock *guestClock) now() time.Duration {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	return clock.elapsed + clock.workSince()
}

func (clock *guestClock) millis() int64 {
	return clock.now().Milliseconds()
}

func (clock *guestClock) unixMillis() int64 {
	return clock.origin.Add(clock.now()).UnixMilli()
}

// timer is one MC_knlSetTimer registration.
// timer is one MCTimer. A timer is named by the address of the guest structure
// the game hands to MC_knlDefTimer, not by a handle this platform invents: the
// specification's MC_knlSetTimer and MC_knlUnsetTimer both take that same
// pointer back, and the callback is registered against it.
type timer struct {
	structure uint32
	callback  uint32
	param     uint32
	dueAt     time.Duration
	armed     bool
}

// A surface's handle is the address of a record in guest memory, because
// `MC_GrpImage` is a `void *` in the specification and one title reads it as
// one: it dereferences the handle a create wrote and stores into what it finds.
// A counter would have satisfied every accessor here and still died on that
// load — an unmapped read at the small integer the counter had reached.
//
// Word zero is what `MC_grpGetImageFrameBuffer` answers, so a title that takes
// the framebuffer out of the structure gets what the accessor would have given
// it; the three words after it are the data pointer, the bytes per line and the
// dimensions the specification says a framebuffer holds, in that order. The
// rest of the record is a vendor's business and is left zero: what matters is
// that it is mapped and the game's own, so a store into a field this platform
// never chose lands in the image rather than in whatever came after it.
const (
	surfaceRecordBytes       = 0x40
	surfaceRecordFrameBuffer = 0x00
	surfaceRecordData        = 0x04
	surfaceRecordBytesPerRow = 0x08
	surfaceRecordWidth       = 0x0c
	surfaceRecordHeight      = 0x10
)

// newFramebuffer allocates a surface and maps its pixels into guest memory so
// a Clet can write them directly.
func (client *Client) newFramebuffer(width, height int, screen bool) (*framebuffer, error) {
	if width <= 0 || height <= 0 || width > 4096 || height > 4096 {
		return nil, fmt.Errorf("LGT framebuffer %dx%d is outside the supported range", width, height)
	}
	address, err := client.allocateSurface(uint64(width) * uint64(height) * 2)
	if err != nil {
		return nil, err
	}
	buffer := &framebuffer{
		width:   width,
		height:  height,
		address: address,
		pixels:  make([]uint16, width*height),
		screen:  screen,
	}
	if err := client.mapSurface(buffer); err != nil {
		return nil, err
	}
	return buffer, nil
}

// mapSurface gives a surface the guest record its handle names, and registers
// it under that address.
func (client *Client) mapSurface(buffer *framebuffer) error {
	record, err := client.allocate(surfaceRecordBytes)
	if err != nil {
		return err
	}
	words := make([]uint32, surfaceRecordBytes/4)
	words[surfaceRecordFrameBuffer/4] = record
	words[surfaceRecordData/4] = buffer.address
	words[surfaceRecordBytesPerRow/4] = uint32(buffer.bytesPerLine())
	words[surfaceRecordWidth/4] = uint32(buffer.width)
	words[surfaceRecordHeight/4] = uint32(buffer.height)
	for index, word := range words {
		if err := client.writeWord(record+uint32(index)*4, word); err != nil {
			return err
		}
	}
	buffer.handle = record
	client.framebuffers[record] = buffer
	return nil
}

// releaseSurface drops a surface and both of the blocks it holds: the record
// its handle names and the pixels the record points at.
// A decoded C image also keeps its source until the last image using it is destroyed.
func (client *Client) releaseSurface(buffer *framebuffer) {
	if buffer == nil || buffer.screen {
		return
	}
	if source := buffer.source; source != nil && source.address != 0 {
		source.images--
		if source.images == 0 {
			client.freeHeapBlock(source.address)
		}
	}
	client.surfaces.release(buffer.address)
	client.arena.release(buffer.handle)
	delete(client.framebuffers, buffer.handle)
}

func (client *Client) takeHandle() uint32 {
	handle := client.nextHandle
	client.nextHandle++
	return handle
}

// rowBand is the band of a surface's rows one call reads and writes. It is a
// band rather than a rectangle because a surface is row-major with its width
// as the stride, so a band is one contiguous run of memory and a rectangle is
// one call per row.
//
// **It is what a draw costs.** The pair below is crossed twice per MC_grp
// call, and over the whole surface that is two screens of copying to set one
// pixel — which is what one title asking for 73,000 `MC_grpPutPixel` calls in
// forty ticks actually spent its time on. A band narrows it to the rows the
// call can touch, and what makes that safe is that every one of these
// operations writes through graphicsContext.put, which refuses a pixel outside
// the clip and outside the surface. So the clip is always a correct band, and
// an operation that knows its own rectangle names a smaller one.
type rowBand struct {
	top    int
	bottom int // exclusive
}

// rowsAt is the band a rectangle of `height` rows starting at `y` covers. A
// height of zero or less covers nothing, which is what every draw slot does
// with one.
func rowsAt(y, height int) rowBand {
	if height <= 0 {
		return rowBand{}
	}
	return rowBand{top: y, bottom: y + height}
}

// rowsBetween is the band two row coordinates span, in either order, both ends
// included — a line's endpoints.
func rowsBetween(first, second int) rowBand {
	return rowBand{top: min(first, second), bottom: max(first, second) + 1}
}

func wholeSurface(buffer *framebuffer) rowBand {
	if buffer == nil {
		return rowBand{}
	}
	return rowBand{top: 0, bottom: buffer.height}
}

// join is the band covering both, which is what an operation reading one
// rectangle and writing another needs.
func (band rowBand) join(other rowBand) rowBand {
	if band.empty() {
		return other
	}
	if other.empty() {
		return band
	}
	return rowBand{top: min(band.top, other.top), bottom: max(band.bottom, other.bottom)}
}

// meet is the band inside both, which is how the clip narrows an operation's
// own rectangle.
func (band rowBand) meet(other rowBand) rowBand {
	return rowBand{top: max(band.top, other.top), bottom: min(band.bottom, other.bottom)}
}

func (band rowBand) clamp(buffer *framebuffer) rowBand {
	return band.meet(wholeSurface(buffer))
}

func (band rowBand) empty() bool { return band.bottom <= band.top }

// syncFromGuest reads a surface's pixels back out of guest memory. A Clet that
// drew straight into the framebuffer has bypassed every MC_grp call, so the
// runtime's copy is only correct if it re-reads before it uses them.
func (client *Client) syncFromGuest(buffer *framebuffer) error {
	return client.syncRowsFromGuest(buffer, wholeSurface(buffer))
}

// syncRowsFromGuest is syncFromGuest over one band. Rows outside it keep
// whatever the runtime's copy already held, which is correct exactly while the
// caller writes back the same band: guest memory outside it is never touched,
// and the two places that read a whole surface — a flush and a present — take
// the whole surface here first.
func (client *Client) syncRowsFromGuest(buffer *framebuffer, band rowBand) error {
	if buffer == nil || buffer.address == 0 {
		return nil
	}
	// **A surface a Java title drew into is not read back.** One title paints
	// its whole frame into a picture it created and blits that picture to the
	// screen, and the blit read the picture out of guest memory first: the
	// title had never written a pixel there, so every frame it drew was
	// replaced by zeros on its way to the screen and the run ended three
	// thousand ticks of black. See javaDraw for why the Java path keeps its
	// pixels here rather than in the guest's memory.
	if buffer.drawnHere {
		return nil
	}
	// A band at a time, with no scratch buffer and no loop that rebuilds every
	// pixel out of two bytes; see armcore's bulk halfword transfers.
	band = band.clamp(buffer)
	if band.empty() {
		return nil
	}
	stride := buffer.width
	address := buffer.address + uint32(band.top*stride*2)
	if err := client.core.Memory().ReadHalfwords(
		address, buffer.pixels[band.top*stride:band.bottom*stride]); err != nil {
		return fmt.Errorf("read LGT framebuffer at %#x: %w", address, err)
	}
	return nil
}

// flushToScreen puts the surface a flush names on the display. The usual case
// is the display's own framebuffer, and then the flush is the read-back a Clet
// needs because it wrote its pixels through the pointer it was handed. A title
// that names a surface of its own is double-buffering, and then the flush is a
// copy: read that surface back the same way, then put it on the screen.
//
// A handle this platform does not hold falls back to the display, because that
// is what a flush means when the surface cannot be named — and refusing one
// would end a title over the argument rather than over the frame.
func (client *Client) flushToScreen(handle uint32) error {
	source := client.framebuffer(handle)
	if source == nil || source == client.screen || source.screen {
		return client.syncFromGuest(client.screen)
	}
	if err := client.syncFromGuest(source); err != nil {
		return err
	}
	if err := client.syncFromGuest(client.screen); err != nil {
		return err
	}
	width, height := min(source.width, client.screen.width), min(source.height, client.screen.height)
	for row := 0; row < height; row++ {
		copy(client.screen.pixels[row*client.screen.width:row*client.screen.width+width],
			source.pixels[row*source.width:row*source.width+width])
	}
	// The display's own memory has to agree with what was just put on it: a
	// title that flushes a buffer of its own and then draws on the display
	// directly would otherwise draw over the frame it never saw.
	return client.syncToGuest(client.screen)
}

// present takes the copy of the display a Host reads. It is called wherever a
// frame is published — the two flush slots and the Java paint — because what a
// Host shows is what was last put on the panel rather than what the framebuffer
// holds at the moment it asks. See `presented` in client.go.
func (client *Client) present() {
	if client.screen == nil {
		return
	}
	if len(client.presented) != len(client.screen.pixels) {
		client.presented = make([]uint16, len(client.screen.pixels))
	}
	copy(client.presented, client.screen.pixels)
}

// syncToGuest writes the runtime's pixels back, which is what a draw call
// done here has to do so the guest sees its own surface change.
func (client *Client) syncToGuest(buffer *framebuffer) error {
	return client.syncRowsToGuest(buffer, wholeSurface(buffer))
}

// syncRowsToGuest is syncToGuest over one band. It has to be a band the call
// could not have drawn outside of: writing back less than was drawn leaves the
// guest a stale pixel, and writing back more hands it back a row the runtime's
// copy never refreshed.
func (client *Client) syncRowsToGuest(buffer *framebuffer, band rowBand) error {
	if buffer == nil || buffer.address == 0 {
		return nil
	}
	band = band.clamp(buffer)
	if band.empty() {
		return nil
	}
	stride := buffer.width
	address := buffer.address + uint32(band.top*stride*2)
	if err := client.core.Memory().WriteHalfwords(
		address, buffer.pixels[band.top*stride:band.bottom*stride]); err != nil {
		return fmt.Errorf("write LGT framebuffer at %#x: %w", address, err)
	}
	return nil
}

// clipped reports whether a point is inside a context's clip and the surface.
func (context *graphicsContext) clipped(x, y int) bool {
	if context.target == nil {
		return true
	}
	if x < 0 || y < 0 || x >= context.target.width || y >= context.target.height {
		return true
	}
	return x < context.clipX || y < context.clipY ||
		x >= context.clipX+context.clipWidth || y >= context.clipY+context.clipHeight
}

func (context *graphicsContext) put(x, y int, color uint16) {
	x += context.offsetX
	y += context.offsetY
	if context.clipped(x, y) {
		return
	}
	index := y*context.target.width + x
	if context.xor {
		context.target.pixels[index] ^= color
		return
	}
	if context.op.active() {
		if context.err != nil {
			return
		}
		result, err := context.client.applyPixelOp(
			context.ctx, context.thread, context.op, context.target.pixels[index], color, context.callbackUnlock)
		if err != nil {
			context.err = err
			return
		}
		context.target.pixels[index] = result
		return
	}
	context.target.pixels[index] = color
}

// drawable is the box put can draw into, in the coordinates put is handed —
// before the context's offset — with the right and bottom edges excluded: the
// clip and the surface together. ok is false when nothing can be drawn.
//
// **A draw loop is clipped to this before it iterates.** Its extents are the
// guest's and nothing bounds them: `fillRect(0, 0, MaxInt32, MaxInt32)` is one
// call, and walking it a pixel at a time and rejecting each in put is a loop
// of 2^62 steps in host code, where no instruction budget reaches. Clipping
// first skips only pixels put would have rejected, so what is drawn, and the
// order a pixel operation sees it drawn in, are the same.
func (context *graphicsContext) drawable() (left, top, right, bottom int64, ok bool) {
	if context.target == nil {
		return 0, 0, 0, 0, false
	}
	left = max(0, int64(context.clipX)) - int64(context.offsetX)
	top = max(0, int64(context.clipY)) - int64(context.offsetY)
	right = min(int64(context.target.width), int64(context.clipX)+int64(context.clipWidth)) - int64(context.offsetX)
	bottom = min(int64(context.target.height), int64(context.clipY)+int64(context.clipHeight)) - int64(context.offsetY)
	return left, top, right, bottom, left < right && top < bottom
}

// runSteps answers the steps [first, last) of a run of count positions from
// start, one apart in direction, whose position lands in [low, high). The run
// is empty when last is not past first.
func runSteps(start, direction, count, low, high int64) (first, last int64) {
	if direction < 0 {
		return max(0, start-high+1), min(count, start-low+1)
	}
	return max(0, low-start), min(count, high-start)
}

func (context *graphicsContext) fill(x, y, width, height int, color uint16) {
	left, top, right, bottom, ok := context.drawable()
	if !ok {
		return
	}
	firstRow, lastRow := runSteps(int64(y), 1, int64(height), top, bottom)
	firstColumn, lastColumn := runSteps(int64(x), 1, int64(width), left, right)
	for row := firstRow; row < lastRow; row++ {
		for column := firstColumn; column < lastColumn; column++ {
			context.put(x+int(column), y+int(row), color)
		}
	}
}

// line draws with the integer Bresenham the rest of this runtime uses, which
// moves one pixel along the longer axis on every step and puts the shorter
// axis on the row nearest the line, a tie going away from the start. That is a
// closed form (lineMinor), so only the steps whose long-axis coordinate is
// drawable are computed, rather than walked to from an endpoint the guest may
// have put two billion pixels away.
func (context *graphicsContext) line(x1, y1, x2, y2 int, color uint16) {
	left, top, right, bottom, ok := context.drawable()
	if !ok {
		return
	}
	deltaX, deltaY := int64(x2)-int64(x1), int64(y2)-int64(y1)
	stepX, stepY := int64(1), int64(1)
	if deltaX < 0 {
		deltaX, stepX = -deltaX, -1
	}
	if deltaY < 0 {
		deltaY, stepY = -deltaY, -1
	}
	if deltaX >= deltaY {
		first, last := runSteps(int64(x1), stepX, deltaX+1, left, right)
		for step := first; step < last; step++ {
			context.put(int(int64(x1)+stepX*step), int(int64(y1)+stepY*lineMinor(step, deltaX, deltaY)), color)
		}
		return
	}
	first, last := runSteps(int64(y1), stepY, deltaY+1, top, bottom)
	for step := first; step < last; step++ {
		context.put(int(int64(x1)+stepX*lineMinor(step, deltaY, deltaX)), int(int64(y1)+stepY*step), color)
	}
}

// lineMinor is how far along its shorter axis a line has moved after step
// steps along its longer one: floor((2*minor*step + major) / (2*major)), which
// is the position whose distance from the line is in (-1/2, 1/2]. The product
// is formed in 128 bits, because both factors can be as wide as the int32
// range.
func lineMinor(step, major, minor int64) int64 {
	if major == 0 {
		return 0
	}
	high, low := bits.Mul64(uint64(2*minor), uint64(step))
	low, carry := bits.Add64(low, uint64(major), 0)
	// step is at most major and minor at most major, so the quotient is at
	// most major and high is below the divisor, which Div64 requires.
	quotient, _ := bits.Div64(high+carry, low, uint64(2*major))
	return int64(quotient)
}

func (context *graphicsContext) rect(x, y, width, height int, color uint16) {
	if width <= 0 || height <= 0 {
		return
	}
	if width <= 2 || height <= 2 {
		context.fill(x, y, width, height, color)
		return
	}
	context.fill(x, y, width, 1, color)
	context.fill(x, y+height-1, width, 1, color)
	context.fill(x, y+1, 1, height-2, color)
	context.fill(x+width-1, y+1, 1, height-2, color)
}

// polygon outlines or fills a closed polygon given as the parallel coordinate
// arrays the API passes. The fill is the KTF runtime's own, the even-odd
// scanline rule of curve.FillPolygonWithin, so a shape drawn through either
// platform covers the same pixels — including one whose vertices sit at the
// ends of int32, where an edge's crossing no longer fits the arithmetic this
// platform's copy of the rule used to do it in.
func (context *graphicsContext) polygon(xs, ys []int, color uint16, fill bool) {
	count := min(len(xs), len(ys))
	if count < 2 {
		return
	}
	if !fill {
		for index := 0; index < count; index++ {
			next := (index + 1) % count
			context.line(xs[index], ys[index], xs[next], ys[next], color)
		}
		return
	}
	// Only the drawable band is walked: a row outside it fills nothing, and a
	// span is cut to it before it is filled. See drawable.
	left, top, right, bottom, ok := context.drawable()
	if !ok {
		return
	}
	vertexXs, vertexYs := make([]int32, count), make([]int32, count)
	for index := range count {
		vertexXs[index], vertexYs[index] = int32(xs[index]), int32(ys[index])
	}
	_ = curve.FillPolygonWithin(curve.Bounds{Left: left, Top: top, Right: right, Bottom: bottom}, vertexXs, vertexYs, func(span curve.Span) error {
		context.fill(int(span.X), int(span.Y), int(span.Width), 1, color)
		return nil
	})
}

// textFace is the pixel face every LGT title's text is drawn and measured
// with, and it is the small one for the same reason KTF's is — see that
// runtime's fontFace. These titles declare 240x320 and the large face is what
// a 240x320 screen suggested, but a game reads its own layout out of the
// metrics rather than out of the screen: at 16 dots a notice box sized by its
// title for eleven syllables holds ten, and the eleventh wraps or runs off the
// right edge. The same strings fit inside the same boxes at the handset
// metrics, which is what settles it here as it did there. This is one face for
// the Clet path and the Java path alike, because both draw through here.
func textFace() *glyph.Face { return glyph.Handset() }

// text draws through the shared glyph package, so LGT, KTF and SKT render
// the same characters from the same font. The y coordinate is the top of the
// line, which is what MC_grpDrawString means, so each glyph is placed from
// its own ascent.
func (context *graphicsContext) text(x, y int, value string, color uint16) {
	face := textFace()
	cursor := x
	baseline := y + face.Ascent
	for _, symbol := range value {
		bitmap := face.Render(symbol)
		for row, bits := range bitmap.Rows {
			for column := 0; column < bitmap.Width; column++ {
				if bits&(1<<uint(bitmap.Width-1-column)) == 0 {
					continue
				}
				context.put(cursor+column, baseline-bitmap.Ascent+row, color)
			}
		}
		cursor += bitmap.Advance
	}
}

// textWidth is the advance sum, which MC_grpGetStringWidth answers with.
func textWidth(value string) int {
	face := textFace()
	total := 0
	for _, symbol := range value {
		total += face.Render(symbol).Advance
	}
	return total
}

// rgb565 packs an 8-bit-per-channel colour the way the LCD stores it.
func rgb565(red, green, blue uint32) uint16 {
	return uint16((red&0xf8)<<8 | (green&0xfc)<<3 | (blue&0xf8)>>3)
}

// unpack565 is the inverse, which MC_grpGetRGBFromPixel answers with.
func unpack565(pixel uint16) (uint32, uint32, uint32) {
	red := uint32(pixel>>11) & 0x1f
	green := uint32(pixel>>5) & 0x3f
	blue := uint32(pixel) & 0x1f
	return red<<3 | red>>2, green<<2 | green>>4, blue<<3 | blue>>2
}
