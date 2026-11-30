package wipicrt

import (
	"bytes"
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/movingwoo/wfeature/internal/armcore"
	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/textinput"
)

const (
	uicContext          = 1
	uicTextClass        = 2
	MaxUICFields        = 256
	maxUICBytes         = backend.MaxTextInputBytes
	uicNoMemory  uint32 = 0xffffffef // M_E_NOMEMORY (-17)
)

// UICTextField is the byte-oriented WIPI-C TextComponent. Titles can draw
// their own widget by reading its contents during paint. Each change in its
// value, limit or editability invalidates an earlier Host edit.
type UICTextField struct {
	Text     []byte
	MaxBytes uint32
	Enabled  bool
	Revision uint64
	// A mask-only checkpoint can identify a registration without its address.
	CallbackMask uint32
	Callbacks    [6]UICCallback
	Cycle        UICKeyCycle
}

// UICCallback holds a guest registration. Slot zero is the component's event
// handler. Slots one through five are callbacks with caller-supplied data.
type UICCallback struct {
	Proc, ClientData uint32
}

// UICKeyCycle identifies the final byte being cycled by an English keypad.
// Millis uses the guest timeline so its age survives a checkpoint.
type UICKeyCycle struct {
	Key, Mode, Position uint32
	Millis              int64
}

func (runtime *Runtime) UICText(handle uint32) *UICTextField {
	return runtime.uicTextFields[handle]
}

// HostEditable excludes guest callbacks and custom event handlers. An edit
// cannot be delivered to those widgets until their notifications can run.
func (field *UICTextField) HostEditable() bool {
	return field != nil && field.Enabled && field.CallbackMask == 0
}

func (field *UICTextField) changed() {
	field.Cycle = UICKeyCycle{}
	field.Revision++
}

// ReplaceText installs already encoded handset text within the field's byte
// limit. The caller checks ownership and editability under the session lock.
func (field *UICTextField) ReplaceText(text []byte) bool {
	if len(text) > int(field.MaxBytes) {
		return false
	}
	if !bytes.Equal(field.Text, text) || field.Cycle.Key != 0 {
		field.Text = bytes.Clone(text)
		field.changed()
	}
	return true
}

func (runtime *Runtime) handleUIC(thread *armcore.Thread, function uint32) uint32 {
	args := thread.Context().Registers
	handle, arg := args[0], args[1]
	switch function {
	case 0: // MC_uicCreateApplicationContext
		return uicContext
	case 1: // MC_uicGetClass
		if name, err := runtime.ReadCString(handle, 64); err == nil && name == "TextComponent" {
			return uicTextClass
		}
		return WipiErrorCode
	case 2: // MC_uicCreate
		if handle != uicContext || arg != uicTextClass {
			return WipiErrorCode
		}
		if len(runtime.uicTextFields) >= MaxUICFields || runtime.uicLastHandle >= math.MaxInt32 {
			return uicNoMemory
		}
		if runtime.uicTextFields == nil {
			runtime.uicTextFields = make(map[uint32]*UICTextField)
		}
		runtime.uicLastHandle = max(runtime.uicLastHandle, uicTextClass) + 1
		runtime.uicTextFields[runtime.uicLastHandle] = &UICTextField{MaxBytes: 256}
		return runtime.uicLastHandle
	}
	field := runtime.UICText(handle)
	if field == nil {
		return 0
	}
	switch function {
	case 3: // MC_uicDestroy
		delete(runtime.uicTextFields, handle)
	case 8: // MC_uicHandleEvent
		if arg != CInputPressed || !field.HostEditable() {
			return 0
		}
		// A card can forward another editor's carrier as a press, from
		// either key edge or a later timer.
		input := &runtime.CInput
		if args[2] == uint32(CInputCarrier) {
			if input.Delivering || len(input.Pending) != 0 || input.DiscardCarrier || input.Unreached ||
				(runtime.Hooks.UICDiscardCarrier != nil && runtime.Hooks.UICDiscardCarrier()) {
				return 1
			}
		}
		if field.key(args[2], input.Mode, runtime.GuestMillis()) {
			return 1
		}
	case 11: // MC_uicSetEnable
		if enabled := arg != 0; field.Enabled != enabled {
			field.Enabled = enabled
			field.changed()
		}
	case 14: // MC_uicSetCallback
		if arg >= 1 && arg < uint32(len(field.Callbacks)) {
			return field.setCallback(arg, args[2], args[3])
		}
	case 15: // MC_uicSetEventHandler
		return field.setCallback(0, arg, 0)
	case 32: // MC_uicInsertText
		at := min(max(int(int32(arg)), 0), len(field.Text))
		size := min(int(int32(args[3])), int(field.MaxBytes)-len(field.Text))
		if size > 0 {
			text := make([]byte, size)
			if err := runtime.Client.core.Memory().Read(args[2], text); err == nil {
				field.Text = slices.Insert(field.Text, at, text...)
				field.changed()
				return uint32(size)
			}
		}
	case 33: // MC_uicDeleteText
		at, size := int(int32(arg)), int(int32(args[2]))
		if at >= 0 && at < len(field.Text) && (size > 0 || size == -1) {
			n := len(field.Text) - at
			if size != -1 {
				n = min(n, size)
			}
			field.Text = slices.Delete(field.Text, at, at+n)
			field.changed()
		}
	case 34: // MC_uicGetMaxTextSize
		return field.MaxBytes
	case 35: // MC_uicSetMaxTextSize
		if arg > maxUICBytes {
			return uicNoMemory
		}
		old := field.MaxBytes
		if arg != old {
			field.MaxBytes = arg
			field.Text = field.Text[:min(len(field.Text), int(arg))]
			field.changed()
		}
		return old
	case 36: // MC_uicGetTextSize
		return uint32(len(field.Text))
	case 37: // MC_uicGetText
		at, size := max(int(int32(arg)), 0), int(int32(args[3]))
		if at > len(field.Text) || size <= 0 || args[2] == 0 {
			return 0
		}
		n := min(size, len(field.Text)-at)
		text := field.Text[at : at+n]
		if n < size {
			// Leave a C terminator when the caller has room for it. When
			// full, all requested bytes belong to the substring.
			terminated := make([]byte, n+1)
			copy(terminated, text)
			text = terminated
		}
		if err := runtime.Client.core.Memory().Write(args[2], text); err != nil {
			return 0
		}
		if runtime.Hooks.UICTextRead != nil {
			runtime.Hooks.UICTextRead(handle, args[2])
		}
		return uint32(n)
	default:
		runtime.CountDiagnostic(fmt.Sprintf("wipic uic function %d", function))
	}
	return 0
}

// Callback execution is unsupported. Return the previous procedure and keep
// keypad and Host edits blocked as long as any registration remains.
func (field *UICTextField) setCallback(slot, proc, data uint32) uint32 {
	old := field.Callbacks[slot]
	mask := uint32(1) << slot
	next := field.CallbackMask &^ mask
	if proc != 0 {
		next |= mask
	} else {
		data = 0
	}
	registration := UICCallback{Proc: proc, ClientData: data}
	if registration != old || next != field.CallbackMask {
		field.Callbacks[slot] = registration
		field.CallbackMask = next
		field.changed()
	}
	return old.Proc
}

func (field *UICTextField) key(key, mode uint32, now int64) bool {
	if int32(key) == KeyClear && len(field.Text) > 0 {
		// The edit cursor follows the last complete handset character.
		at := 0
		for next := 0; next < len(field.Text); {
			at = next
			next++
			if field.Text[at] >= 0x80 {
				next++
			}
		}
		field.Text = field.Text[:at]
		field.changed()
		return true
	}
	if byte(key) == CInputFlush {
		field.Cycle = UICKeyCycle{}
		return false
	}
	options, ok := textinput.Characters(rune(key))
	if !ok || mode == 2 { // KO composition belongs to the Host IME.
		return false
	}
	cycle := field.Cycle
	repeated := cycle.Key == key && cycle.Mode == mode && now >= cycle.Millis &&
		uint64(now)-uint64(cycle.Millis) < uint64(textinput.CommitDelay.Milliseconds())
	if !repeated && len(field.Text) >= int(field.MaxBytes) {
		return false
	}
	if !repeated {
		field.Text = append(field.Text, byte(key))
	}
	field.changed()
	if mode < 2 {
		pos := uint32(0)
		if repeated {
			pos = (cycle.Position + 1) % uint32(len(options))
		}
		character := options[pos]
		if mode == 0 {
			character = byte(textinput.ModeUppercase.Apply(rune(character)))
		}
		field.Text[len(field.Text)-1] = character
		field.Cycle = UICKeyCycle{Key: key, Mode: mode, Position: pos, Millis: now}
	}
	return true
}

// UICTextSnapshot retains handles the guest may still hold, including the
// high-water mark after the last widget has been destroyed.
type UICTextSnapshot struct {
	LastHandle uint32
	Fields     []UICTextRecord
}

type UICTextRecord struct {
	Handle uint32
	Field  UICTextField
}

func (runtime *Runtime) SnapshotUICText() UICTextSnapshot {
	saved := UICTextSnapshot{LastHandle: runtime.uicLastHandle}
	for _, handle := range slices.Sorted(maps.Keys(runtime.uicTextFields)) {
		field := *runtime.uicTextFields[handle]
		field.Text = bytes.Clone(field.Text)
		saved.Fields = append(saved.Fields, UICTextRecord{Handle: handle, Field: field})
	}
	return saved
}

func (runtime *Runtime) RestoreUICText(saved UICTextSnapshot) error {
	if len(saved.Fields) > MaxUICFields || saved.LastHandle != 0 && saved.LastHandle <= uicTextClass || saved.LastHandle > math.MaxInt32 {
		return fmt.Errorf("UIC text snapshot has invalid handle bounds")
	}
	fields := make(map[uint32]*UICTextField, len(saved.Fields))
	for _, entry := range saved.Fields {
		field := entry.Field
		if entry.Handle <= uicTextClass || entry.Handle > saved.LastHandle || fields[entry.Handle] != nil ||
			field.MaxBytes > maxUICBytes || len(field.Text) > int(field.MaxBytes) || field.CallbackMask&^0x3f != 0 {
			return fmt.Errorf("UIC text snapshot has an invalid component")
		}
		for slot, callback := range field.Callbacks {
			if callback.Proc != 0 && field.CallbackMask&(1<<slot) == 0 ||
				callback.ClientData != 0 && (slot == 0 || callback.Proc == 0) {
				return fmt.Errorf("UIC text snapshot has an invalid callback")
			}
		}
		cycle := field.Cycle
		if cycle != (UICKeyCycle{}) {
			options, ok := textinput.Characters(rune(cycle.Key))
			if !ok || cycle.Mode > 1 || cycle.Position >= uint32(len(options)) || len(field.Text) == 0 || !field.HostEditable() {
				return fmt.Errorf("UIC text snapshot has an invalid keypad cycle")
			}
		}
		field.Text = bytes.Clone(field.Text)
		fields[entry.Handle] = &field
	}
	runtime.uicLastHandle, runtime.uicTextFields = saved.LastHandle, fields
	return nil
}
