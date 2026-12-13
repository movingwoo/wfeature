package skt

import (
	"fmt"
	"math"
	"strings"
	"sync"

	"github.com/movingwoo/wfeature/internal/api/midp"
	"github.com/movingwoo/wfeature/internal/api/wipi"
	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/curve"
	"github.com/movingwoo/wfeature/internal/jvm"
)

type paintRect struct {
	minX int
	minY int
	maxX int
	maxY int
}

func (rect paintRect) empty() bool {
	return rect.maxX <= rect.minX || rect.maxY <= rect.minY
}

func (rect paintRect) union(other paintRect) paintRect {
	if rect.empty() {
		return other
	}
	if other.empty() {
		return rect
	}
	return paintRect{
		minX: min(rect.minX, other.minX),
		minY: min(rect.minY, other.minY),
		maxX: max(rect.maxX, other.maxX),
		maxY: max(rect.maxY, other.maxY),
	}
}

func (rect paintRect) intersect(other paintRect) paintRect {
	result := paintRect{
		minX: max(rect.minX, other.minX),
		minY: max(rect.minY, other.minY),
		maxX: min(rect.maxX, other.maxX),
		maxY: min(rect.maxY, other.maxY),
	}
	if result.empty() {
		return paintRect{}
	}
	return result
}

type graphicsContext struct {
	pixels      []byte
	width       int
	height      int
	destination *imageData
	// screen is the lock a context that draws on the screen takes for one
	// drawing call, and it is set only on the long-lived screen Graphics —
	// the one object a title keeps and draws through from its own thread.
	// The Host's own screen contexts leave it nil because they are built
	// while the same lock is already held. See withDestinationWrite.
	screen     *sync.Mutex
	deviceClip paintRect
	clip       paintRect
	translateX int32
	translateY int32
	color      uint32
	dotted     bool
	font       *jvm.Object
	// alpha is the blend factor a WIPI Graphics.setAlpha keeps. It is kept
	// and reported and nothing draws with it yet — see wipi.go.
	alpha  uint8
	active bool
}

func (runtime *Runtime) getDisplayableWidth(vm *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	if _, err := runtime.displayableReceiver(vm, arguments); err != nil {
		return jvm.VoidValue(), err
	}
	return jvm.IntValue(int32(runtime.frameWidth)), nil
}

// canvasReservedRows is what this vendor's Canvas.getHeight leaves out of the
// screen it reports. It is not a guess and it is not one archive's opinion:
// **fifty-one of the seventy-eight archives in the local corpus that hold Java
// compute `Canvas.getHeight() + 16`**, and what they do with the number says
// what it is. One stores it in a field it named for being the real one; one
// makes its back buffer that tall and blits it at the origin; one builds a
// string out of `getWidth()` and it and opens a file by that name — on a
// handset with a 240x320 display that string has to read "240320". One more
// picks its artwork from a ladder of display heights it indexes with a buffer
// sixteen rows taller than the Canvas, and the rungs are handset displays.
//
// So the Canvas here reports sixteen rows fewer than the display, every title
// adds them back, and this runtime used to answer the display — which put every
// one of those fifty-one titles' bottom-anchored drawing sixteen rows too low,
// off the end of the screen. Three of them were reported that way from a phone:
// a dialogue box with its second line cut in half, a soft-key label cut through
// the middle, a border that ran off the bottom.
//
// Only the number changes. The framebuffer is still the whole display, drawing
// is not clipped to the smaller rectangle, and `XDisplay.height` and `height2`
// still answer the display — the two clears that had to agree still do, and a
// title that draws into the sixteen rows is drawn, because on the handset that
// is where the soft-key bar was and this runtime does not draw one.
const canvasReservedRows = 16

// canvasHeight is the height a Canvas reports: the framebuffer less the rows
// this vendor keeps back. A screen too short to give them up reports what it
// has rather than nothing.
func (runtime *Runtime) canvasHeight() int32 {
	if runtime.Archive != nil && runtime.Archive.Descriptor.EZJava {
		noCommands, _ := runtime.Archive.Descriptor.Property("MIDletX-No-Command")
		if strings.EqualFold(noCommands, "true") {
			return int32(runtime.frameHeight)
		}
	}
	if runtime.frameHeight <= canvasReservedRows {
		return int32(runtime.frameHeight)
	}
	return int32(runtime.frameHeight - canvasReservedRows)
}

func (runtime *Runtime) getDisplayableHeight(vm *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	if _, err := runtime.displayableReceiver(vm, arguments); err != nil {
		return jvm.VoidValue(), err
	}
	return jvm.IntValue(runtime.canvasHeight()), nil
}

func (runtime *Runtime) repaintNewCurrentCanvas(displayable *jvm.Object) error {
	if displayable == nil {
		return nil
	}
	isCanvas, err := runtime.VM.IsSubclassOf(displayable.ClassName, midp.CanvasClass)
	if err != nil {
		return fmt.Errorf("validate current Canvas: %w", err)
	}
	if !isCanvas {
		// A Screen is drawn by the runtime, so becoming current is what
		// schedules its first paint — there is no application paint() to call.
		if runtime.isScreen(displayable) {
			return runtime.queueScreenPaint(displayable)
		}
		return nil
	}
	return runtime.queueCanvasPaint(displayable, paintRect{maxX: runtime.frameWidth, maxY: runtime.frameHeight})
}

func (runtime *Runtime) repaintCanvas(vm *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	canvas, err := runtime.canvasReceiver(vm, arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	x, err := intArgument(arguments, 1)
	if err != nil {
		return jvm.VoidValue(), err
	}
	y, err := intArgument(arguments, 2)
	if err != nil {
		return jvm.VoidValue(), err
	}
	width, err := intArgument(arguments, 3)
	if err != nil {
		return jvm.VoidValue(), err
	}
	height, err := intArgument(arguments, 4)
	if err != nil {
		return jvm.VoidValue(), err
	}
	rect := clippedPaintRect(x, y, width, height, runtime.frameWidth, runtime.frameHeight)
	if rect.empty() {
		return jvm.VoidValue(), nil
	}
	if err := runtime.queueCanvasPaint(canvas, rect); err != nil {
		return jvm.VoidValue(), err
	}
	return jvm.VoidValue(), nil
}

func (runtime *Runtime) serviceCanvasRepaints(vm *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	canvas, err := runtime.canvasReceiver(vm, arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	runtime.displayMu.RLock()
	current := runtime.currentDisplayable
	painting := runtime.painting
	runtime.displayMu.RUnlock()
	if current != canvas || painting {
		return jvm.VoidValue(), nil
	}
	if err := runtime.paintPendingCanvas(); err != nil {
		return jvm.VoidValue(), err
	}
	return jvm.VoidValue(), nil
}

func (runtime *Runtime) setCanvasFullScreenMode(vm *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	canvas, err := runtime.canvasReceiver(vm, arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	fullScreen, err := intArgument(arguments, 1)
	if err != nil {
		return jvm.VoidValue(), err
	}

	runtime.displayMu.Lock()
	next := fullScreen != 0
	if runtime.fullScreen[canvas] == next {
		runtime.displayMu.Unlock()
		return jvm.VoidValue(), nil
	}
	runtime.fullScreen[canvas] = next
	current := runtime.currentDisplayable == canvas
	runtime.displayMu.Unlock()

	if current {
		if err := runtime.queueCanvasPaint(canvas, paintRect{maxX: runtime.frameWidth, maxY: runtime.frameHeight}); err != nil {
			return jvm.VoidValue(), err
		}
	}
	return jvm.VoidValue(), nil
}

func (runtime *Runtime) queueCanvasPaint(canvas *jvm.Object, rect paintRect) error {
	runtime.displayMu.Lock()
	if runtime.currentDisplayable != canvas {
		runtime.displayMu.Unlock()
		return nil
	}
	if runtime.paintCanvas != canvas {
		runtime.pendingPaint = rect
		runtime.paintCanvas = canvas
	} else {
		runtime.pendingPaint = runtime.pendingPaint.union(rect)
	}
	if runtime.paintQueued {
		runtime.displayMu.Unlock()
		return nil
	}
	runtime.paintQueued = true
	// **A repaint asked for from inside a paint is the next frame, not this
	// one.** MIDP's repaint is a request the implementation services later,
	// and a title whose paint ends by asking for another one is describing a
	// frame loop. Posting it onto the drain that is running the paint makes
	// the loop close inside a single Host pass: the paint runs again, asks
	// again, and the pass ends on the events-per-run limit rather than on a
	// frame. One local title also queues a serial Runnable in the same breath,
	// so every one of those repeats added a Runnable nothing had taken yet and
	// the run ended on the serial queue's own limit instead — the same defect
	// the callSerially pass fixed, arriving through the other door.
	//
	// The paint stays *pending* rather than being dropped, which is what
	// serviceRepaints needs: a title that asks for its pending paint to happen
	// now still gets it, from the call it made.
	// A serial animation update also ends this repaint cycle. Leave its
	// requested paint pending so input arriving before the next Host pass
	// is consumed by paint before the following update runs.
	if runtime.painting || runtime.runningSerial {
		runtime.paintDeferred = true
		runtime.displayMu.Unlock()
		return nil
	}
	if err := runtime.postCanvasPaintLocked(); err != nil {
		runtime.pendingPaint = paintRect{}
		runtime.paintCanvas = nil
		runtime.paintQueued = false
		runtime.displayMu.Unlock()
		return fmt.Errorf("queue Canvas repaint: %w", err)
	}
	runtime.displayMu.Unlock()
	return nil
}

// postDeferredPaint hands the Host pass a repaint requested during paint or a
// serial callback. RunPending posts it before the next serial callback, so
// paint can consume input delivered between the two Host passes.
func (runtime *Runtime) postDeferredPaint() error {
	runtime.displayMu.Lock()
	defer runtime.displayMu.Unlock()
	if !runtime.paintDeferred || !runtime.paintQueued {
		runtime.paintDeferred = false
		return nil
	}
	if err := runtime.postCanvasPaintLocked(); err != nil {
		return fmt.Errorf("queue Canvas repaint: %w", err)
	}
	runtime.paintDeferred = false
	return nil
}

// A synchronous paint consumes dirty pixels, not the callback already queued
// for them. Reuse that callback until the Host actually takes it.
func (runtime *Runtime) postCanvasPaintLocked() error {
	if runtime.paintPosted {
		return nil
	}
	if err := runtime.events.Post("Canvas.repaint", func() error {
		runtime.displayMu.Lock()
		runtime.paintPosted = false
		runtime.displayMu.Unlock()
		return runtime.paintPendingCanvasWithYield(runtime.dispatchYield)
	}); err != nil {
		return err
	}
	runtime.paintPosted = true
	return nil
}

func (runtime *Runtime) paintPendingCanvas() error {
	return runtime.paintPendingCanvasWithYield(nil)
}

func (runtime *Runtime) paintPendingCanvasWithYield(yield func()) error {
	runtime.displayMu.Lock()
	if runtime.painting {
		// A worker may already be painting when the Host consumes the posted
		// callback. Any newly dirty region still needs a later Host pass.
		runtime.paintDeferred = runtime.paintQueued
		runtime.displayMu.Unlock()
		return nil
	}
	if !runtime.paintQueued || runtime.pendingPaint.empty() {
		runtime.displayMu.Unlock()
		return nil
	}
	canvas := runtime.paintCanvas
	clip := runtime.pendingPaint
	runtime.pendingPaint = paintRect{}
	runtime.paintCanvas = nil
	runtime.paintQueued = false
	runtime.paintDeferred = false
	if runtime.currentDisplayable != canvas || runtime.State() != StateActive {
		runtime.displayMu.Unlock()
		return nil
	}
	runtime.painting = true
	runtime.displayMu.Unlock()

	graphics := runtime.screenGraphics(clip)

	// **The paint runs without the render lock held.** The Graphics it is
	// handed is the screen's, and that context now takes the same lock for
	// each drawing call it makes — holding it across the call would be the
	// paint deadlocking against itself. What the lock still covers is the
	// copy: a frame is taken between drawing calls rather than through one.
	_, paintErr := runtime.VM.InvokeVirtualWithYield(canvas, "paint", "(Ljavax/microedition/lcdui/Graphics;)V", yield, jvm.ReferenceValue(graphics))

	runtime.renderMu.Lock()
	frame := backend.Frame{
		Width:  runtime.frameWidth,
		Height: runtime.frameHeight,
		RGBA:   append([]byte(nil), runtime.frameRGBA...),
	}
	runtime.renderMu.Unlock()

	runtime.displayMu.Lock()
	runtime.painting = false
	runtime.displayMu.Unlock()
	if paintErr != nil {
		// A throw nothing caught ends this paint, not the session — see
		// uncaught.go. The frame below is still presented: what the title had
		// drawn before it threw is what the handset would have shown too.
		if absorbed := runtime.absorbUncaughtCallback("paint Canvas "+canvas.ClassName, paintErr); absorbed != nil {
			return fmt.Errorf("paint Canvas %s: %w", canvas.ClassName, absorbed)
		}
	}
	if err := runtime.framebuffer.Present(frame); err != nil {
		return fmt.Errorf("present Canvas %s: %w", canvas.ClassName, err)
	}
	return nil
}

// screenGraphics answers the Graphics a Canvas paints the screen through. It is
// one object for the life of the runtime, reset to the clip of the repaint
// about to run, and it is never retired.
//
// MIDP says a Graphics is only valid inside the paint call it arrived in, and
// on this vendor that is not what a title observed. The handset runtime handed
// out one screen Graphics, so the common shape here is a Canvas whose paint
// does nothing but store the Graphics in a static field; the game then draws
// from its own thread whenever it likes and pushes the result with
// XDisplay.refresh. A title written that way paints exactly once and then draws
// forever through an object this runtime used to declare dead — which showed up
// as a game that started its thread, drew its first logo, and died inside it.
//
// **Its state is one caller's at a time** (lockingScreenGraphics). A title's
// thread drawing through it and a paint this runtime runs — the one a resume
// queues among them — used to meet in its clip and translation: the paint
// reset them while the thread was setting its own, and the race detector
// reported it on every park of two local titles. Each native handed this
// object now holds screenStateMu for its call, and the reset below takes it
// too. That makes each call whole, not a frame: a thread that sets a clip and
// then draws can still find the paint's clip between the two, as a handset's
// threads could.
func (runtime *Runtime) screenGraphics(clip paintRect) *jvm.Object {
	runtime.screenStateMu.Lock()
	defer runtime.screenStateMu.Unlock()
	if runtime.screenGraphicsObject == nil {
		context := &graphicsContext{
			pixels: runtime.frameRGBA,
			width:  runtime.frameWidth,
			height: runtime.frameHeight,
			font:   runtime.fontObject(fontSystem, fontPlain, fontMedium),
			active: true,
			screen: &runtime.renderMu,
		}
		runtime.screenGraphicsContext = context
		runtime.screenGraphicsObject = &jvm.Object{
			ClassName: runtime.graphicsClassName(),
			Fields:    make(map[string]jvm.Value),
			Native:    context,
		}
	}
	// A paint starts from the state MIDP promises it: the repaint's clip, no
	// translation, and the default font; and, as a new WIPI Graphics would,
	// XOR mode off and the solid stroke.
	context := runtime.screenGraphicsContext
	context.dotted = false
	context.deviceClip = clip
	context.clip = clip
	context.translateX = 0
	context.translateY = 0
	context.font = runtime.fontObject(fontSystem, fontPlain, fontMedium)
	wipi.StartPaint(runtime.screenGraphicsObject)
	return runtime.screenGraphicsObject
}

func (runtime *Runtime) setGraphicsColor(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	context, err := graphicsReceiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	color, err := intArgument(arguments, 1)
	if err != nil {
		return jvm.VoidValue(), err
	}
	context.color = uint32(color) & 0x00ffffff
	return jvm.VoidValue(), nil
}

// setGraphicsGrayScale is setColor with one number standing for all three
// channels. MIDP's contract is that the value is a grey level, so the colour it
// leaves behind is one a getColor after it reports back unchanged.
func (runtime *Runtime) setGraphicsGrayScale(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	context, err := graphicsReceiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	value, err := intArgument(arguments, 1)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if value < 0 || value > 255 {
		return jvm.VoidValue(), newGuestException("java/lang/IllegalArgumentException", "Graphics gray scale is outside 0..255")
	}
	context.color = uint32(value)<<16 | uint32(value)<<8 | uint32(value)
	return jvm.VoidValue(), nil
}

func (runtime *Runtime) setGraphicsStrokeStyle(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	context, err := graphicsReceiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	style, err := intArgument(arguments, 1)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if style != 0 && style != 1 {
		return jvm.VoidValue(), newGuestException("java/lang/IllegalArgumentException", "unsupported stroke style")
	}
	context.dotted = style == 1
	return jvm.VoidValue(), nil
}

func (runtime *Runtime) getGraphicsStrokeStyle(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	context, err := graphicsReceiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if context.dotted {
		return jvm.IntValue(1), nil
	}
	return jvm.IntValue(0), nil
}

func (runtime *Runtime) getGraphicsColor(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	context, err := graphicsReceiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	return jvm.IntValue(int32(context.color)), nil
}

func (runtime *Runtime) setGraphicsColorRGB(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	context, err := graphicsReceiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	red, err := intArgument(arguments, 1)
	if err != nil {
		return jvm.VoidValue(), err
	}
	green, err := intArgument(arguments, 2)
	if err != nil {
		return jvm.VoidValue(), err
	}
	blue, err := intArgument(arguments, 3)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if red < 0 || red > 255 || green < 0 || green > 255 || blue < 0 || blue > 255 {
		return jvm.VoidValue(), newGuestException("java/lang/IllegalArgumentException", "Graphics color component is outside 0..255")
	}
	context.color = uint32(red)<<16 | uint32(green)<<8 | uint32(blue)
	return jvm.VoidValue(), nil
}

func (runtime *Runtime) setGraphicsClip(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	context, err := graphicsReceiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	x, y, width, height, err := rectArguments(arguments, 1)
	if err != nil {
		return jvm.VoidValue(), err
	}
	clipWidth, clipHeight := int64(width), int64(height)
	receiver, _ := arguments[0].Reference() // Validated by graphicsReceiver.
	if runtime.legacyClip && receiver.ClassName == midp.GraphicsClass && width >= 0 && height >= 0 {
		clipWidth++
		clipHeight++
	}
	context.clip = context.translatedRect64(int64(x), int64(y), clipWidth, clipHeight).intersect(context.deviceClip)
	return jvm.VoidValue(), nil
}

// resetGraphics puts a Graphics back to the state a freshly handed-out one has:
// the whole target clipped in, no translation, and the default font. It is not
// MIDP's — see the declaration — and it exists because this vendor's titles
// keep one Graphics for the life of the MIDlet. What it does not reset is the
// colour, which the handset runtime left alone and which every caller sets
// before it draws anyway.
func (runtime *Runtime) resetGraphics(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	context, err := graphicsReceiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	context.clip = context.deviceClip
	context.dotted = false
	context.translateX = 0
	context.translateY = 0
	context.font = runtime.fontObject(fontSystem, fontPlain, fontMedium)
	return jvm.VoidValue(), nil
}

func (runtime *Runtime) clipGraphicsRect(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	context, err := graphicsReceiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	x, y, width, height, err := rectArguments(arguments, 1)
	if err != nil {
		return jvm.VoidValue(), err
	}
	context.clip = context.clip.intersect(context.translatedRect(x, y, width, height))
	return jvm.VoidValue(), nil
}

func (runtime *Runtime) getGraphicsClipX(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	context, err := graphicsReceiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	return jvm.IntValue(int32(int64(context.clip.minX) - int64(context.translateX))), nil
}

func (runtime *Runtime) getGraphicsClipY(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	context, err := graphicsReceiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	return jvm.IntValue(int32(int64(context.clip.minY) - int64(context.translateY))), nil
}

func (runtime *Runtime) getGraphicsClipWidth(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	context, err := graphicsReceiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	return jvm.IntValue(int32(max(0, context.clip.maxX-context.clip.minX))), nil
}

func (runtime *Runtime) getGraphicsClipHeight(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	context, err := graphicsReceiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	return jvm.IntValue(int32(max(0, context.clip.maxY-context.clip.minY))), nil
}

func (runtime *Runtime) translateGraphics(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	context, err := graphicsReceiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	x, err := intArgument(arguments, 1)
	if err != nil {
		return jvm.VoidValue(), err
	}
	y, err := intArgument(arguments, 2)
	if err != nil {
		return jvm.VoidValue(), err
	}
	context.translateX += x
	context.translateY += y
	return jvm.VoidValue(), nil
}

func (runtime *Runtime) getGraphicsTranslateX(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	context, err := graphicsReceiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	return jvm.IntValue(context.translateX), nil
}

func (runtime *Runtime) getGraphicsTranslateY(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	context, err := graphicsReceiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	return jvm.IntValue(context.translateY), nil
}

func (runtime *Runtime) fillGraphicsRect(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	context, err := graphicsReceiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	x, y, width, height, err := rectArguments(arguments, 1)
	if err != nil {
		return jvm.VoidValue(), err
	}
	rect := context.translatedRect(x, y, width, height).intersect(context.clip)
	if rect.empty() {
		return jvm.VoidValue(), nil
	}
	alpha := mmppAlpha(arguments)
	context.withDestinationWrite(func() {
		if alpha == mmppOpaque {
			context.fillRect(rect)
		} else if alpha > 0 {
			context.fillMMPPRect(rect, alpha)
		}
	})
	return jvm.VoidValue(), nil
}

// graphicsCurve is the shape the four curve calls share: a bounding rectangle
// and two more integers that mean corner diameters for a rounded rectangle and
// a start angle with an extent for an arc. They differ only in which geometry
// they walk, and every span goes through the same translated, clipped fill the
// rectangle calls use.
//
// The destination write wraps the whole shape rather than each span, because a
// curve is one drawing operation and a reader watching the destination should
// see it as one. The walk is bounded by what the fill can reach, because the
// box comes from the guest and can be far larger than any surface.
func (runtime *Runtime) graphicsCurve(
	walk func(bounds curve.Bounds, x, y, width, height, first, second int32, emit curve.Emit) error, outline bool,
) func(*jvm.VM, []jvm.Value) (jvm.Value, error) {
	return func(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
		context, err := graphicsReceiver(arguments)
		if err != nil {
			return jvm.VoidValue(), err
		}
		x, y, width, height, err := rectArguments(arguments, 1)
		if err != nil {
			return jvm.VoidValue(), err
		}
		first, err := intArgument(arguments, 5)
		if err != nil {
			return jvm.VoidValue(), err
		}
		second, err := intArgument(arguments, 6)
		if err != nil {
			return jvm.VoidValue(), err
		}
		var walkErr error
		context.withDestinationWrite(func() {
			walkErr = walk(context.curveBounds(), x, y, width, height, first, second, func(span curve.Span) error {
				rect := context.translatedRect(span.X, span.Y, span.Width, 1).intersect(context.clip)
				if rect.empty() {
					return nil
				}
				if outline && context.dotted {
					for x := rect.minX; x < rect.maxX; x++ {
						if (x+rect.minY)&1 == 0 {
							context.putColorPixel(int64(x), int64(rect.minY))
						}
					}
				} else {
					context.fillRect(rect)
				}
				return nil
			})
		})
		return jvm.VoidValue(), walkErr
	}
}

func (runtime *Runtime) drawGraphicsLine(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	context, err := graphicsReceiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	x1, y1, x2, y2, err := rectArguments(arguments, 1)
	if err != nil {
		return jvm.VoidValue(), err
	}
	context.withDestinationWrite(func() {
		context.drawLine(
			int64(x1)+int64(context.translateX),
			int64(y1)+int64(context.translateY),
			int64(x2)+int64(context.translateX),
			int64(y2)+int64(context.translateY),
		)
	})
	return jvm.VoidValue(), nil
}

func (runtime *Runtime) drawGraphicsRect(_ *jvm.VM, arguments []jvm.Value) (jvm.Value, error) {
	context, err := graphicsReceiver(arguments)
	if err != nil {
		return jvm.VoidValue(), err
	}
	x, y, width, height, err := rectArguments(arguments, 1)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if width < 0 || height < 0 {
		return jvm.VoidValue(), nil
	}
	minX := int64(x) + int64(context.translateX)
	minY := int64(y) + int64(context.translateY)
	maxX := minX + int64(width)
	maxY := minY + int64(height)
	context.withDestinationWrite(func() {
		context.drawLine(minX, minY, maxX, minY)
		if height != 0 {
			context.drawLine(minX, maxY, maxX, maxY)
			context.drawLine(minX, minY, minX, maxY)
			if width != 0 {
				context.drawLine(maxX, minY, maxX, maxY)
			}
		}
	})
	return jvm.VoidValue(), nil
}

// curveBounds is the part of the shape's plane the curve fill can reach: the
// clip met with the surface, moved back by the translation translatedRect adds.
func (context *graphicsContext) curveBounds() curve.Bounds {
	left, top := max(int64(context.clip.minX), 0), max(int64(context.clip.minY), 0)
	right := min(int64(context.clip.maxX), int64(context.width))
	bottom := min(int64(context.clip.maxY), int64(context.height))
	translateX, translateY := int64(context.translateX), int64(context.translateY)
	return curve.Bounds{Left: left - translateX, Top: top - translateY, Right: right - translateX, Bottom: bottom - translateY}
}

func (context *graphicsContext) translatedRect(x, y, width, height int32) paintRect {
	return context.translatedRect64(int64(x), int64(y), int64(width), int64(height))
}

func (context *graphicsContext) translatedRect64(x, y, width, height int64) paintRect {
	if width <= 0 || height <= 0 {
		return paintRect{}
	}
	minX := max(x+int64(context.translateX), 0)
	minY := max(y+int64(context.translateY), 0)
	maxX := min(x+int64(context.translateX)+width, int64(context.width))
	maxY := min(y+int64(context.translateY)+height, int64(context.height))
	if maxX <= minX || maxY <= minY {
		return paintRect{}
	}
	return paintRect{minX: int(minX), minY: int(minY), maxX: int(maxX), maxY: int(maxY)}
}

// fillClipped fills a rectangle after clipping it, which is what a caller
// that composes its own rectangles — the screen renderer — needs. fillRect
// itself trusts its argument because the Graphics natives clip before calling
// it, and a rectangle past the framebuffer would index out of range.
func (context *graphicsContext) fillClipped(rect paintRect) {
	clipped := rect.intersect(context.clip)
	if clipped.empty() {
		return
	}
	context.fillRect(clipped)
}

func (context *graphicsContext) fillRect(rect paintRect) {
	r, g, b := context.colorBytes()
	for row := rect.minY; row < rect.maxY; row++ {
		index := (row*context.width + rect.minX) * 4
		for column := rect.minX; column < rect.maxX; column++ {
			context.pixels[index] = r
			context.pixels[index+1] = g
			context.pixels[index+2] = b
			context.pixels[index+3] = 0xff
			index += 4
		}
	}
}

func (context *graphicsContext) drawLine(x1, y1, x2, y2 int64) {
	x1Clipped, y1Clipped, x2Clipped, y2Clipped, ok := clipLine(x1, y1, x2, y2, context.clip)
	if !ok {
		return
	}
	deltaX := abs(x2Clipped - x1Clipped)
	stepX := -1
	if x1Clipped < x2Clipped {
		stepX = 1
	}
	deltaY := -abs(y2Clipped - y1Clipped)
	stepY := -1
	if y1Clipped < y2Clipped {
		stepY = 1
	}
	err := deltaX + deltaY
	phase := int64(x1Clipped) - x1
	if -deltaY > deltaX {
		phase = int64(y1Clipped) - y1
	}
	for {
		if !context.dotted || phase&1 == 0 {
			context.putColorPixel(int64(x1Clipped), int64(y1Clipped))
		}
		phase++
		if x1Clipped == x2Clipped && y1Clipped == y2Clipped {
			return
		}
		twiceError := 2 * err
		if twiceError >= deltaY {
			err += deltaY
			x1Clipped += stepX
		}
		if twiceError <= deltaX {
			err += deltaX
			y1Clipped += stepY
		}
	}
}

func (context *graphicsContext) putColorPixel(x, y int64) {
	if x < int64(context.clip.minX) || x >= int64(context.clip.maxX) || y < int64(context.clip.minY) || y >= int64(context.clip.maxY) {
		return
	}
	index := (int(y)*context.width + int(x)) * 4
	r, g, b := context.colorBytes()
	context.pixels[index] = r
	context.pixels[index+1] = g
	context.pixels[index+2] = b
	context.pixels[index+3] = 0xff
}

// withDestinationWrite holds the lock that owns the pixels for the length of
// one drawing call.
//
// **The screen had no lock at all.** A context drawing into an Image locked the
// Image; a context drawing on the screen has no destination, so it locked
// nothing — and the screen Graphics is exactly the one a title keeps and draws
// through from its own thread, against a Host that copies the same bytes out
// to present a frame. The race detector reports it on a real archive, and it
// has been there since long before this was written down.
//
// A drawing call is the unit, not a frame: the pixels are one buffer, so what
// this prevents is a copy taken through the middle of a fill.
func (context *graphicsContext) withDestinationWrite(draw func()) {
	switch {
	case context.destination != nil:
		context.destination.mu.Lock()
		defer context.destination.mu.Unlock()
	case context.screen != nil:
		context.screen.Lock()
		defer context.screen.Unlock()
	}
	draw()
}

func (context *graphicsContext) colorBytes() (byte, byte, byte) {
	return byte(context.color >> 16), byte(context.color >> 8), byte(context.color)
}

func clipLine(x1, y1, x2, y2 int64, clip paintRect) (int, int, int, int, bool) {
	if clip.empty() {
		return 0, 0, 0, 0, false
	}
	deltaX := float64(x2 - x1)
	deltaY := float64(y2 - y1)
	enter, leave := 0.0, 1.0
	boundaries := [][2]float64{
		{-deltaX, float64(x1 - int64(clip.minX))},
		{deltaX, float64(int64(clip.maxX-1) - x1)},
		{-deltaY, float64(y1 - int64(clip.minY))},
		{deltaY, float64(int64(clip.maxY-1) - y1)},
	}
	for _, boundary := range boundaries {
		p, q := boundary[0], boundary[1]
		if p == 0 {
			if q < 0 {
				return 0, 0, 0, 0, false
			}
			continue
		}
		ratio := q / p
		if p < 0 {
			enter = max(enter, ratio)
		} else {
			leave = min(leave, ratio)
		}
		if enter > leave {
			return 0, 0, 0, 0, false
		}
	}
	clippedX1 := clamp(int(math.Round(float64(x1)+enter*deltaX)), clip.minX, clip.maxX-1)
	clippedY1 := clamp(int(math.Round(float64(y1)+enter*deltaY)), clip.minY, clip.maxY-1)
	clippedX2 := clamp(int(math.Round(float64(x1)+leave*deltaX)), clip.minX, clip.maxX-1)
	clippedY2 := clamp(int(math.Round(float64(y1)+leave*deltaY)), clip.minY, clip.maxY-1)
	return clippedX1, clippedY1, clippedX2, clippedY2, true
}

func rectArguments(arguments []jvm.Value, start int) (int32, int32, int32, int32, error) {
	values := [4]int32{}
	for index := range values {
		value, err := intArgument(arguments, start+index)
		if err != nil {
			return 0, 0, 0, 0, err
		}
		values[index] = value
	}
	return values[0], values[1], values[2], values[3], nil
}

func abs(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

func clamp(value, minimum, maximum int) int {
	return min(max(value, minimum), maximum)
}

func (runtime *Runtime) displayableReceiver(vm *jvm.VM, arguments []jvm.Value) (*jvm.Object, error) {
	receiver, err := referenceArgument(arguments, 0)
	if err != nil {
		return nil, err
	}
	if receiver == nil {
		return nil, newGuestException("java/lang/NullPointerException", "Displayable receiver is null")
	}
	isDisplayable, err := vm.IsSubclassOf(receiver.ClassName, midp.DisplayableClass)
	if err != nil {
		return nil, fmt.Errorf("validate Displayable receiver: %w", err)
	}
	if !isDisplayable {
		return nil, fmt.Errorf("receiver %s is not a Displayable", receiver.ClassName)
	}
	return receiver, nil
}

func (runtime *Runtime) canvasReceiver(vm *jvm.VM, arguments []jvm.Value) (*jvm.Object, error) {
	receiver, err := runtime.displayableReceiver(vm, arguments)
	if err != nil {
		return nil, err
	}
	isCanvas, err := vm.IsSubclassOf(receiver.ClassName, midp.CanvasClass)
	if err != nil {
		return nil, fmt.Errorf("validate Canvas receiver: %w", err)
	}
	if !isCanvas {
		return nil, fmt.Errorf("receiver %s is not a Canvas", receiver.ClassName)
	}
	return receiver, nil
}

// lockingScreenGraphics takes screenStateMu when a native is handed the screen
// Graphics, or a com.skt.m.Graphics2D made over it, and reports whether it
// did; the caller releases it when the call returns. A Graphics native runs no
// guest code, so no call holding the lock reaches another that wants it.
//
// A Graphics2D draws through the Graphics it was made over, at that
// Graphics' clip and translation, so one made over the screen's has the
// screen's state as much as the Graphics does. Its natives used to take no
// lock, and a title drawing through one from its own thread raced the reset a
// paint starts with, as the Graphics' own natives had.
func (runtime *Runtime) lockingScreenGraphics(arguments []jvm.Value) bool {
	for _, argument := range arguments {
		if argument.Kind() != jvm.ValueReference {
			continue
		}
		object, _ := argument.Reference()
		if object == nil {
			continue
		}
		if drawsOnTheScreen(object) {
			runtime.screenStateMu.Lock()
			return true
		}
	}
	return false
}

// drawsOnTheScreen reports whether an object is the screen Graphics or a
// Graphics2D made over it.
func drawsOnTheScreen(object *jvm.Object) bool {
	switch native := object.Native.(type) {
	case *graphicsContext:
		return native.screen != nil
	case *graphics2DData:
		if native == nil || native.graphics == nil {
			return false
		}
		context, ok := native.graphics.Native.(*graphicsContext)
		return ok && context.screen != nil
	}
	return false
}

func graphicsReceiver(arguments []jvm.Value) (*graphicsContext, error) {
	return graphicsArgument(arguments, 0)
}

// graphicsArgument reads a Graphics that is not the receiver, which is what
// the com.xce static drawing methods take.
func graphicsArgument(arguments []jvm.Value, index int) (*graphicsContext, error) {
	receiver, err := referenceArgument(arguments, index)
	if err != nil {
		return nil, err
	}
	if receiver == nil {
		return nil, newGuestException("java/lang/NullPointerException", "Graphics receiver is null")
	}
	context, ok := receiver.Native.(*graphicsContext)
	if !isGraphicsClass(receiver.ClassName) || !ok || context == nil || !context.active {
		return nil, newGuestException("java/lang/IllegalStateException", "Graphics is only valid during paint")
	}
	return context, nil
}

func intArgument(arguments []jvm.Value, index int) (int32, error) {
	if index < 0 || index >= len(arguments) {
		return 0, fmt.Errorf("argument %d is missing", index)
	}
	value, err := arguments[index].Int32()
	if err != nil {
		return 0, fmt.Errorf("argument %d: %w", index, err)
	}
	return value, nil
}

func clippedPaintRect(x, y, width, height int32, frameWidth, frameHeight int) paintRect {
	if width <= 0 || height <= 0 {
		return paintRect{}
	}
	minX := max(int64(x), 0)
	minY := max(int64(y), 0)
	maxX := min(int64(x)+int64(width), int64(frameWidth))
	maxY := min(int64(y)+int64(height), int64(frameHeight))
	if maxX <= minX || maxY <= minY {
		return paintRect{}
	}
	return paintRect{minX: int(minX), minY: int(minY), maxX: int(maxX), maxY: int(maxY)}
}
