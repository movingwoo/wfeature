package ktf

import (
	"context"
	"image"
	"strings"
	"unicode"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
)

// A C card or timer can draw a UIC TextComponent itself. A field belongs
// to the displayed frame when its painter read that field and flushed it
// to the LCD. A second read of the same widget is still unambiguous.
type uicTextPaint struct {
	read, visible        uint32
	buffer, source       uint32
	drawn, bounds        image.Rectangle
	traced, mixedSources bool
	ambiguous            bool
	revision             uint64
	widgetModes          bool
	timer                *wipicrt.WIPICTimer
}

func (paint *uicTextPaint) resetReads() {
	paint.read, paint.buffer, paint.source = 0, 0, 0
	paint.ambiguous, paint.traced, paint.mixedSources = false, false, false
	paint.drawn, paint.timer = image.Rectangle{}, nil
}

func (runtime *initializationRuntime) noteUICTextRead(handle, buffer uint32) {
	timer := runtime.client.ActiveTimer
	if !runtime.RepaintServicing && timer == nil {
		return
	}
	paint := &runtime.uicText
	if paint.timer != timer {
		paint.resetReads()
		paint.timer = timer
	}
	if paint.read != 0 && paint.read != handle {
		paint.ambiguous = true
	}
	paint.read, paint.buffer = handle, buffer
}

// A card can copy or render the bytes itself. When it passes the read buffer
// straight to the graphics API, its clipped text bounds survive an unrelated
// partial LCD update. Other rendering paths still have the published region.
func (runtime *initializationRuntime) trackUICTextDraw(buffer, source uint32, text []rune) func(image.Rectangle) {
	paint := &runtime.uicText
	if buffer == 0 || buffer != paint.buffer || paint.ambiguous || paint.timer != runtime.client.ActiveTimer ||
		(!runtime.RepaintServicing && paint.timer == nil) {
		return nil
	}
	// A painter can reuse the same scratch address for an unrelated label.
	field := runtime.UICText(paint.read)
	if field == nil || string(text) != backend.DecodeEUCKR(field.Text) {
		return nil
	}
	return func(bounds image.Rectangle) {
		if paint.traced && source != paint.source {
			paint.mixedSources = true
		}
		paint.source, paint.traced = source, true
		paint.drawn = paint.drawn.Union(bounds)
	}
}

func (runtime *initializationRuntime) publishUICTextFrame(update wipicrt.LCDUpdate) {
	paint := &runtime.uicText
	defer paint.resetReads()
	timer := runtime.client.ActiveTimer
	partial := !update.Region.Empty()
	retained := partial && (update.Unchanged || !paint.bounds.Empty() && !paint.bounds.Overlaps(update.Region))
	if paint.read == 0 || paint.timer != timer || (!runtime.RepaintServicing && timer == nil) || runtime.topCard() == nil {
		if !retained {
			paint.setVisible(0)
		}
		return
	}
	paint.widgetModes = runtime.CInput.Calls == 0
	if paint.ambiguous {
		paint.setVisible(0)
		return
	}
	bounds := update.Region
	if paint.traced && !paint.mixedSources && paint.source == update.SourcePixels {
		bounds = paint.drawn
		if partial {
			bounds = bounds.Intersect(update.Region)
		}
		if bounds.Empty() {
			if !retained {
				paint.setVisible(0)
			}
			return
		}
	}
	if partial && paint.visible != 0 {
		if paint.visible != paint.read && (paint.bounds.Empty() || !paint.bounds.In(update.Region) || update.Unchanged) {
			// Both widgets may still be on screen.
			paint.setVisible(0)
			return
		}
		if paint.visible == paint.read {
			// Pixels outside the update still belong to the earlier field.
			if paint.bounds.Empty() {
				bounds = image.Rectangle{}
			} else {
				bounds = bounds.Union(paint.bounds)
			}
		}
	}
	paint.setVisible(paint.read)
	paint.bounds = bounds
}

func (paint *uicTextPaint) setVisible(handle uint32) {
	if paint.visible != handle {
		paint.visible = handle
		paint.bounds = image.Rectangle{}
		paint.revision++
	}
}

func (client *Client) uicTextInput(target textInputTarget) (*backend.TextInput, error) {
	runtime := client.runtime
	// A full-screen publication is converted lazily. Pin its pixels while the
	// editor is open so a subsequent partial update can compare against it.
	if client.FramePending {
		if err := runtime.ConvertScreen(); err != nil {
			return nil, err
		}
	}
	field := runtime.UICText(target.uicHandle)
	visibility, revision := runtime.uicText.revision, field.Revision
	return &backend.TextInput{
		Text: backend.DecodeEUCKR(field.Text), MaxLength: int(field.MaxBytes), InputMode: "text",
		Commit: func(ctx context.Context, value string) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			client.Run.Lock()
			defer client.Run.Unlock()
			if client.runtime != runtime || client.workersStopped || runtime.uicText.revision != visibility || field.Revision != revision {
				return backend.ErrTextInputChanged
			}
			current, ok := client.resolveTextInputLocked(textInputResolution{})
			if !ok || !current.identifies(target) || runtime.UICText(target.uicHandle) != field {
				return backend.ErrTextInputChanged
			}
			if err := backend.ValidateTextInput(value); err != nil {
				return err
			}
			if strings.IndexFunc(value, unicode.IsControl) >= 0 {
				return backend.ErrInvalidTextInput
			}
			data, ok := backend.EncodeKSC5601(value)
			if !ok || !field.ReplaceText(data) {
				return backend.ErrInvalidTextInput
			}
			if field.Revision != revision {
				runtime.RepaintPending = true
				runtime.PostRepaintEvent()
			}
			return nil
		},
	}, nil
}
