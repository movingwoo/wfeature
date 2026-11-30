package ktf

import (
	"context"
	"strings"
	"unicode"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
)

// A C card or timer can draw a UIC TextComponent itself. A field belongs
// to the displayed frame when its painter read that field and flushed it
// to the LCD. A second read of the same widget is still unambiguous.
type uicTextPaint struct {
	read, visible uint32
	ambiguous     bool
	revision      uint64
	widgetModes   bool
	timer         *wipicrt.WIPICTimer
}

func (paint *uicTextPaint) resetReads() {
	paint.read, paint.ambiguous, paint.timer = 0, false, nil
}

func (runtime *initializationRuntime) noteUICTextRead(handle uint32) {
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
	paint.read = handle
}

func (runtime *initializationRuntime) publishUICTextFrame() {
	paint := &runtime.uicText
	var field uint32
	timer := runtime.client.ActiveTimer
	if paint.read != 0 && paint.timer == timer && (runtime.RepaintServicing || timer != nil) && runtime.topCard() != nil {
		paint.widgetModes = runtime.CInput.Calls == 0
		if !paint.ambiguous {
			field = paint.read
		}
	}
	paint.setVisible(field)
	paint.resetReads()
}

func (paint *uicTextPaint) setVisible(handle uint32) {
	if paint.visible != handle {
		paint.visible = handle
		paint.revision++
	}
}

func (client *Client) uicTextInput(target textInputTarget) *backend.TextInput {
	runtime := client.runtime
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
	}
}
