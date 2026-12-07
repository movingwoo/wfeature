package ktf

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"iter"
	"slices"
	"strconv"
	"time"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/jvm"
)

// A dialog called from Card.paint must return into that same call after input.
// Pull parks the entire guest stack at doModal. The client run lock orders
// each grant and the Host can read the frame between grants. The current Host
// context changes on each grant, including for nested ARM and JVM calls.
type lwcModalPaint struct {
	context.Context
	next             func() (*jvm.Object, bool)
	stop             func()
	show             func(*jvm.Object) bool
	dialog           *jvm.Object
	cardReleases     []int32
	selected, action int32
	deadline         time.Time
	painted          bool
	err              error
}

var errDialogPaintClosed = errors.New("KTF dialog paint closed")

func (rt *initializationRuntime) paintWithDialogs(ctx context.Context) (bool, error) {
	m := rt.modalPaint
	if m == nil {
		return rt.paintTopCard()
	}
	m.next, m.stop = iter.Pull(func(show func(*jvm.Object) bool) {
		m.show = show
		m.painted, m.err = rt.paintTopCard()
	})
	return rt.advanceModalPaint(m, ctx)
}

func (rt *initializationRuntime) advanceModalPaint(m *lwcModalPaint, ctx context.Context) (bool, error) {
	m.Context = ctx
	dialog, waiting := m.next()
	if waiting {
		m.dialog = dialog
		rt.client.modalOpen.Store(true)
		rt.client.DisplayUpdates++
		return true, nil
	}
	rt.modalPaint = nil
	if rt.client.modalOpen.Swap(false) {
		rt.client.DisplayUpdates++
	}
	m.stop()
	// Releases for presses made on the card waited for this paint to
	// unwind. Deliver them before the Host can send another press.
	if err := rt.client.releaseCardKeys(ctx, m.cardReleases); err != nil {
		return m.painted, errors.Join(m.err, err)
	}
	return m.painted, m.err
}

func (client *Client) releaseCardKeys(ctx context.Context, keys []int32) error {
	for _, key := range keys {
		if err := client.deliverKey(ctx, KeyReleased, key); err != nil {
			return err
		}
	}
	return nil
}

func (rt *initializationRuntime) waitForLabelDialog(dialog *jvm.Object) (jvm.Value, bool, error) {
	m := rt.modalPaint
	label, _ := dialog.Fields[runtimeDialogWorkField].Reference()
	if m == nil || m.show == nil || m.dialog != nil || label == nil || label.ClassName != runtimeLabelComponentClass || !rt.RepaintServicing || rt.client.activeWorker != nil {
		return jvm.VoidValue(), false, nil
	}
	m.selected, m.action = runtimeDialogOK, -2
	m.deadline = time.Time{}
	if millis := componentNumber(dialog, runtimeDialogTimeoutField, runtimeDialogInfinite); millis >= 0 {
		m.deadline = rt.client.WaitDeadline(time.Duration(millis) * time.Millisecond)
	}
	thread, ctx := rt.CurrentThread, rt.CurrentContext
	dialog.Fields[runtimeDialogActionField] = jvm.IntValue(-2)
	dialog.Fields["shown:Z"] = jvm.IntValue(1)
	continuing := m.show(dialog)
	rt.CurrentThread, rt.CurrentContext = thread, ctx
	m.dialog = nil
	dialog.Fields["shown:Z"] = jvm.IntValue(0)
	if !continuing {
		return jvm.VoidValue(), true, errDialogPaintClosed
	}
	dialog.Fields[runtimeDialogActionField] = jvm.IntValue(m.action)
	return jvm.IntValue(m.action), true, nil
}

// serviceModalPaint is called under Run, in place of a normal service round.
// Guest code cannot re-enter the client thread while its paint is parked.
func (client *Client) serviceModalPaint(ctx context.Context) (handled, painted bool, err error) {
	rt := client.runtime
	if rt == nil || rt.modalPaint == nil || rt.modalPaint.dialog == nil {
		return false, false, nil
	}
	m := rt.modalPaint
	if m.action == -2 {
		if m.deadline.IsZero() || client.Now().Before(m.deadline) {
			return true, false, nil
		}
		m.action = runtimeDialogTimeout
	}
	m.Context = ctx
	defer client.BeginHostService(m)()
	previousThread, previousContext := rt.CurrentThread, rt.CurrentContext
	defer func() { rt.CurrentThread, rt.CurrentContext = previousThread, previousContext }()
	painted, err = rt.advanceModalPaint(m, ctx)
	return true, painted, err
}

func (rt *initializationRuntime) stopModalPaint(ctx context.Context) []int32 {
	if m := rt.modalPaint; m != nil && m.dialog != nil {
		m.Context = ctx
		thread, previousContext := rt.CurrentThread, rt.CurrentContext
		m.stop()
		rt.CurrentThread, rt.CurrentContext = thread, previousContext
		rt.modalPaint = nil
		rt.client.modalOpen.Store(false)
		return m.cardReleases
	}
	return nil
}

// Dialog-owned presses can outlive the paint that accepted them. The named
// toolkit root carries those holds through the existing JVM heap checkpoint.
const dialogKeyRoot = "lwc:dialogKeys"
const maxDialogKeys = 64 // Maximum simultaneous Host key holds.

func (rt *initializationRuntime) modalKey(event, key int32) bool {
	m := rt.modalPaint
	open := m != nil && m.dialog != nil
	keys := rt.runtimeObjects[dialogKeyRoot]
	if !open && keys == nil {
		return false
	}
	field := strconv.FormatInt(int64(key), 10)
	owned := false
	if keys != nil {
		_, owned = keys.Fields[field]
		if event == KeyReleased || event == KeyPressed && !open {
			delete(keys.Fields, field)
			if len(keys.Fields) == 0 {
				delete(rt.runtimeObjects, dialogKeyRoot)
			}
		}
	}
	if !open {
		return owned && event != KeyPressed
	}
	if event != KeyPressed {
		if event == KeyReleased && !owned && len(m.cardReleases) < maxDialogKeys && !slices.Contains(m.cardReleases, key) {
			m.cardReleases = append(m.cardReleases, key)
		}
		return true
	}
	if keys == nil {
		keys = &jvm.Object{ClassName: jvm.ObjectClass, Fields: make(map[string]jvm.Value)}
		rt.runtimeObjects[dialogKeyRoot] = keys
	}
	if len(keys.Fields) < maxDialogKeys {
		keys.Fields[field] = jvm.IntValue(1)
	}
	kind := componentNumber(m.dialog, runtimeDialogTypeField, runtimeDialogTypeNone)
	if kind == runtimeDialogTypeNone || m.action != -2 {
		return true
	}
	previous := m.selected
	switch key {
	case KeyFire:
		m.action = m.selected
	case KeyLeftSoft:
		m.action = runtimeDialogOK
	case KeyClear, KeyRightSoft:
		if kind == runtimeDialogTypeOKCancel {
			m.action = runtimeDialogCancel
		}
	case KeyLeft, KeyUp:
		m.selected = runtimeDialogOK
	case KeyRight, KeyDown:
		if kind == runtimeDialogTypeOKCancel {
			m.selected = runtimeDialogCancel
		}
	}
	if m.selected != previous {
		rt.client.DisplayUpdates++
	}
	return true
}

// A parked paint can resume on input or timeout. Private workers retain their
// own deadlines. A manual clock can skip a yielding worker to the next wake.
func (client *Client) modalDeadline(futureOnly bool) (deadline time.Time, open bool) {
	if !client.modalOpen.Load() {
		return time.Time{}, false
	}
	client.Run.Lock()
	defer client.Run.Unlock()
	rt := client.runtime
	if rt == nil || rt.modalPaint == nil || rt.modalPaint.dialog == nil {
		return time.Time{}, false
	}
	m := rt.modalPaint
	now := client.Now()
	if m.action != -2 || len(rt.pendingThreads) != 0 {
		return now, true
	}
	consider := func(at time.Time) {
		if at.Before(now) {
			at = now
		}
		if deadline.IsZero() || at.Before(deadline) {
			deadline = at
		}
	}
	if !m.deadline.IsZero() {
		consider(m.deadline)
	}
	for _, worker := range client.workers {
		if !futureOnly || !worker.started || worker.wakeAt.After(now) {
			consider(worker.wakeAt)
		}
	}
	for _, timer := range rt.PendingTimers {
		if timer.Task != nil && !client.timerTaskRunning(timer) {
			consider(timer.Due)
		}
	}
	return deadline, true
}

var dialogButtons = [...]struct {
	action      int32
	text, field string
}{
	{runtimeDialogOK, "OK", "okText:Ljava/lang/String;"},
	{runtimeDialogCancel, "Cancel", "cancelText:Ljava/lang/String;"},
}

func runtimeDialogSetButtonString(_ *initializationRuntime, _ *jvm.VM, args []jvm.Value) (jvm.Value, error) {
	dialog, err := runtimeComponentReceiver("DialogComponent.setButtonString", args, 3)
	if err != nil {
		return jvm.VoidValue(), err
	}
	if componentNumber(dialog, runtimeDialogTypeField, runtimeDialogTypeNone) == runtimeDialogTypeNone {
		return jvm.VoidValue(), nil
	}
	button, err := args[1].Int32()
	if err != nil {
		return jvm.VoidValue(), err
	}
	if button != runtimeDialogOKButton && button != runtimeDialogCancelButton {
		return jvm.VoidValue(), &jvm.GuestException{Object: &jvm.Object{ClassName: "java/lang/IllegalArgumentException"}, Message: "invalid dialog button"}
	}
	dialog.Fields[dialogButtons[button-runtimeDialogOKButton].field] = args[2]
	return jvm.VoidValue(), nil
}

func (rt *initializationRuntime) displayModalDialog(rgba []byte, w, h int) []byte {
	m := rt.modalPaint
	dialog := m.dialog
	label, _ := dialog.Fields[runtimeDialogWorkField].Reference()
	size, err := backend.RGBAByteLength(w, h)
	if err != nil || size != len(rgba) || label == nil {
		return rgba
	}
	area := image.Rect(0, 0, w, h)
	if _, explicit := dialog.Fields["width:I"]; explicit {
		area, _, _ = shellTextArea(dialog, label, w, h)
	}
	inner := area.Inset(2)
	if inner.Empty() {
		return rgba
	}
	frame := &image.RGBA{Pix: bytes.Clone(rgba), Stride: 4 * w, Rect: image.Rect(0, 0, w, h)}
	paper, ok := componentColour(dialog, "bg:I")
	if !ok {
		paper = color.RGBA{255, 255, 255, 255}
	}
	ink, ok := componentColour(dialog, "fg:I")
	if !ok {
		ink = color.RGBA{A: 255}
	}
	draw.Draw(frame, area, image.NewUniform(paper), image.Point{}, draw.Src)
	kind := componentNumber(dialog, runtimeDialogTypeField, runtimeDialogTypeNone)
	body := inner
	if kind != runtimeDialogTypeNone {
		body.Max.Y = max(body.Min.Y, inner.Max.Y-rt.FontFace().Height()-3)
		buttons := dialogButtons[:1]
		if kind == runtimeDialogTypeOKCancel {
			buttons = dialogButtons[:]
		}
		for i, button := range buttons {
			cell := image.Rect(inner.Min.X+i*inner.Dx()/len(buttons), body.Max.Y+1, inner.Min.X+(i+1)*inner.Dx()/len(buttons), inner.Max.Y)
			label := button.text
			if _, custom := dialog.Fields[button.field]; custom {
				label = widgetString(dialog, button.field)
			}
			rt.drawShellText(frame, cell, cell.Min, int32(cell.Dx()), ink, label, false, false)
			if m.selected == button.action {
				draw.Draw(frame, image.Rect(cell.Min.X, cell.Max.Y-1, cell.Max.X, cell.Max.Y).Intersect(inner), image.NewUniform(ink), image.Point{}, draw.Src)
			}
		}
	}
	y := body.Min.Y
	if title := widgetString(dialog, runtimeDialogTitleField); title != "" {
		y = rt.drawShellText(frame, body, body.Min, int32(body.Dx()), ink, title, true, false) + 2
	}
	if labelInk, custom := componentColour(label, "fg:I"); custom {
		ink = labelInk
	}
	rt.drawShellText(frame, body, image.Pt(body.Min.X, y), int32(body.Dx()), ink, widgetString(label, "m_str:Ljava/lang/String;"), true, false)
	return frame.Pix
}
