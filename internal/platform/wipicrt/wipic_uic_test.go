package wipicrt_test

import (
	"bytes"
	"slices"
	"testing"
	"time"

	"github.com/movingwoo/wfeature/internal/armcore"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt/wipicrttest"
)

func uicCall(t *testing.T, rt *wipicrt.Runtime, slot uint32, args ...uint32) uint32 {
	t.Helper()
	ctx := armcore.NewContext()
	copy(ctx.Registers[:4], args)
	result, err := rt.HandleWIPICTableCall(armcore.NewThread(ctx), wipicrt.WIPICTableUIC, slot)
	if err != nil {
		t.Fatalf("UIC slot %d: %v", slot, err)
	}
	return result
}

func TestUICTextOffersOnlySuccessfulReads(t *testing.T) {
	_, rt := wipicrttest.NewRuntime(t)
	field := newUICField(t, rt)
	out, err := rt.AllocateBytes([]byte{0xff})
	if err != nil {
		t.Fatal(err)
	}
	var reads []uint32
	rt.Hooks.UICTextRead = func(handle, buffer uint32) {
		if buffer != out {
			t.Fatalf("read buffer = %#x, want %#x", buffer, out)
		}
		reads = append(reads, handle)
	}
	uicCall(t, rt, 37, field, 0, out, 1)
	uicCall(t, rt, 37, field, 0, 0, 1)
	uicCall(t, rt, 37, field, 0, 0xfffffffe, 1)
	uicCall(t, rt, 37, field, 0, out, 0xffffffff)
	uicCall(t, rt, 37, field, 1, out, 1)
	uicCall(t, rt, 37, field+1, 0, out, 1)
	if !slices.Equal(reads, []uint32{field}) {
		t.Fatalf("read fields = %v", reads)
	}
	if got := uicCall(t, rt, 32, field, 0, 0xfffffffe, 0x7fffffff); got != 0 || uicCall(t, rt, 36, field) != 0 {
		t.Fatal("invalid source changed the field")
	}
	if got := uicCall(t, rt, 35, field, 0x7fffffff); int32(got) >= 0 || rt.UICText(field).MaxBytes != 256 {
		t.Fatal("oversized byte limit accepted")
	}
	unknown, err := rt.AllocateBytes([]byte("LabelComponent\x00"))
	if err != nil {
		t.Fatal(err)
	}
	class := uicCall(t, rt, 1, unknown)
	if int32(class) >= 0 || int32(uicCall(t, rt, 2, uicCall(t, rt, 0), class)) >= 0 {
		t.Fatal("unsupported component created")
	}
}

func TestUICTextEnabledKeypadAndSnapshot(t *testing.T) {
	clock := wipicrt.NewManualClock(time.Unix(1000, 0))
	_, rt := wipicrttest.NewPacedRuntime(t, clock, 1)
	handle := newUICField(t, rt)
	field := rt.UICText(handle)
	key := func(kind, code uint32) uint32 { return uicCall(t, rt, 8, handle, kind, code, 0) }
	if field.HostEditable() || key(2, '2') != 0 {
		t.Fatal("newly created field took input before enable")
	}
	uicCall(t, rt, 11, handle, 1)
	revision := field.Revision
	uicCall(t, rt, 11, handle, 1)
	if field.Revision != revision || !field.HostEditable() || key(3, '2') != 0 || key(2, '2') != 1 || string(field.Text) != "A" {
		t.Fatalf("enabled keypad state = %+v", field)
	}
	saved := rt.SnapshotUICText()
	// A quick load keeps both the character and the part of its cycle that
	// the next press needs to produce the second letter on the same key.
	if err := rt.RestoreUICText(saved); err != nil {
		t.Fatal(err)
	}
	field = rt.UICText(handle)
	if key(2, '2') != 1 || string(field.Text) != "B" || string(saved.Fields[0].Field.Text) != "A" {
		t.Fatal("restored cycle or snapshot independence lost")
	}
	if !field.ReplaceText([]byte{'X', 0xb0, 0xa1}) || key(2, 0xfffffff0) != 1 || string(field.Text) != "X" {
		t.Fatal("CLR did not delete the complete handset character")
	}
	uicCall(t, rt, 35, handle, 1)
	if field.ReplaceText([]byte("long")) || string(field.Text) != "X" {
		t.Fatal("oversized replacement changed the value")
	}
	uicCall(t, rt, 14, handle, 4, 0x100001, 0)
	uicCall(t, rt, 15, handle, 0x100003)
	uicCall(t, rt, 14, handle, 4, 0, 0)
	if field.HostEditable() || key(2, '2') != 0 {
		t.Fatal("input bypassed an active event handler")
	}
	uicCall(t, rt, 15, handle, 0)
	if !field.HostEditable() {
		t.Fatal("clearing the last registration did not restore editability")
	}
	uicCall(t, rt, 11, handle, 0)
	if field.HostEditable() || key(2, 0xfffffff0) != 0 {
		t.Fatal("disabled field took input")
	}
	invalid := saved
	invalid.Fields = []wipicrt.UICTextRecord{saved.Fields[0], saved.Fields[0]}
	if err := rt.RestoreUICText(invalid); err == nil || rt.UICText(handle) != field {
		t.Fatal("duplicate checkpoint handles replaced live state")
	}
}

func TestUICTextDoesNotTypeAnotherEditorsCarrier(t *testing.T) {
	_, rt := wipicrttest.NewRuntime(t)
	handle := newUICField(t, rt)
	uicCall(t, rt, 11, handle, 1)
	field := rt.UICText(handle)
	revision := field.Revision
	// A title can forward a release as a UIC key press. The C edit has
	// already cleared Pending when it sends that release. A timer can also
	// forward it after the Host has finished dispatching both key events.
	for _, state := range []wipicrt.CInputState{
		{Pending: []byte("x"), Delivering: true},
		{Delivering: true, Unreached: true},
		{DiscardCarrier: true},
		{Unreached: true},
	} {
		rt.CInput = state
		if got := uicCall(t, rt, 8, handle, 2, '0', 0); got != 1 || field.Revision != revision || len(field.Text) != 0 {
			t.Fatalf("another editor's carrier typed into the widget: handled=%d text=%q", got, field.Text)
		}
	}
	// A fresh player press clears the C input method's discard markers.
	rt.CInput = wipicrt.CInputState{}
	if got := uicCall(t, rt, 8, handle, 2, '0', 0); got != 1 || string(field.Text) != " " {
		t.Fatalf("real zero key: handled=%d text=%q", got, field.Text)
	}
}

func TestUICTextCallbackRegistrations(t *testing.T) {
	_, rt := wipicrttest.NewRuntime(t)
	handle, other := newUICField(t, rt), newUICField(t, rt)
	uicCall(t, rt, 11, handle, 1)
	set := func(widget, slot, proc uint32) uint32 {
		if slot == 0 {
			return uicCall(t, rt, 15, widget, proc)
		}
		return uicCall(t, rt, 14, widget, slot, proc, slot+100)
	}
	for _, invalid := range []uint32{0, 6} {
		if got := uicCall(t, rt, 14, handle, invalid, 0x100001, 0); got != 0 || !rt.UICText(handle).HostEditable() {
			t.Fatalf("invalid callback index %d installed a procedure", invalid)
		}
	}
	for slot := range uint32(6) {
		if old := set(handle, slot, 0x100001+slot*4); old != 0 {
			t.Fatalf("slot %d inherited %#x", slot, old)
		}
		if old := set(other, slot, 0x200001+slot*4); old != 0 {
			t.Fatalf("second widget inherited %#x at slot %d", old, slot)
		}
	}
	saved := rt.SnapshotUICText()
	for slot := range uint32(6) {
		if old := set(handle, slot, 0x300001); old != 0x100001+slot*4 {
			t.Errorf("replacing slot %d returned %#x", slot, old)
		}
	}
	// Changing the live registrations after a capture or restore must leave
	// the same snapshot available for a second load.
	for range 2 {
		if err := rt.RestoreUICText(saved); err != nil {
			t.Fatal(err)
		}
		for slot := range uint32(6) {
			if slot != 0 && rt.UICText(handle).Callbacks[slot].ClientData != slot+100 {
				t.Errorf("slot %d lost its client data", slot)
			}
			old := set(handle, slot, 0)
			if old != 0x100001+slot*4 {
				t.Errorf("clearing restored slot %d returned %#x", slot, old)
			}
			if old := set(other, slot, 0); old != 0x200001+slot*4 {
				t.Errorf("second widget slot %d returned %#x", slot, old)
			}
			if editable := rt.UICText(handle).HostEditable(); editable != (slot == 5) {
				t.Errorf("after clearing slot %d: editable=%t", slot, editable)
			}
		}
	}
	for _, invalid := range []wipicrt.UICCallback{{Proc: 1}, {ClientData: 1}} {
		entry := saved.Fields[0]
		entry.Field.CallbackMask = 0
		entry.Field.Callbacks = [6]wipicrt.UICCallback{1: invalid}
		if err := rt.RestoreUICText(wipicrt.UICTextSnapshot{LastHandle: handle, Fields: []wipicrt.UICTextRecord{entry}}); err == nil {
			t.Fatalf("accepted inconsistent callback %+v", invalid)
		}
	}
}

func newUICField(t *testing.T, rt *wipicrt.Runtime) uint32 {
	t.Helper()
	context := uicCall(t, rt, 0)
	name, err := rt.AllocateBytes([]byte("TextComponent\x00"))
	if err != nil {
		t.Fatal(err)
	}
	class := uicCall(t, rt, 1, name)
	field := uicCall(t, rt, 2, context, class)
	if int32(context) <= 0 || int32(class) <= 0 || int32(field) <= 0 {
		t.Fatalf("context=%#x class=%#x field=%#x, want usable handles", context, class, field)
	}
	return field
}

func TestUICTextByteOperations(t *testing.T) {
	client, rt := wipicrttest.NewRuntime(t)
	field := newUICField(t, rt)
	data, err := rt.AllocateBytes([]byte{'A', 0xb0, 0xa1, 'Z'})
	if err != nil {
		t.Fatal(err)
	}
	out, err := rt.AllocateBytes(bytes.Repeat([]byte{0xff}, 8))
	if err != nil {
		t.Fatal(err)
	}
	if old := uicCall(t, rt, 35, field, 4); old != 256 || uicCall(t, rt, 34, field) != 4 {
		t.Fatalf("wrong byte limit, previous=%d", old)
	}
	// The caller chooses byte offsets even for a two-byte handset character.
	if got := uicCall(t, rt, 32, field, 9, data+1, 3); got != 3 {
		t.Fatalf("append copied %d bytes", got)
	}
	if got := uicCall(t, rt, 32, field, 0xffffffff, data, 4); got != 1 {
		t.Fatalf("insertion at capacity copied %d bytes", got)
	}
	if got := uicCall(t, rt, 36, field); got != 4 {
		t.Fatalf("text size = %d", got)
	}
	if got := uicCall(t, rt, 37, field, 1, out+1, 2); got != 2 {
		t.Fatalf("read copied %d bytes", got)
	}
	var check [4]byte
	if err := client.Core().Memory().Read(out, check[:]); err != nil || check != [4]byte{0xff, 0xb0, 0xa1, 0xff} {
		t.Fatalf("bounded text = %x, err=%v", check, err)
	}
	uicCall(t, rt, 33, field, 1, 0xffffffff)
	if got := uicCall(t, rt, 36, field); got != 1 {
		t.Fatalf("deleting to the end left %d bytes", got)
	}
	uicCall(t, rt, 3, field)
	next := newUICField(t, rt)
	if next == field || uicCall(t, rt, 36, field) != 0 || uicCall(t, rt, 36, next) != 0 {
		t.Fatal("destroyed handle reached a field")
	}
}
