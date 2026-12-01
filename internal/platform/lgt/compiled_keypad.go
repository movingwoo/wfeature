package lgt

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"unicode/utf16"

	"github.com/movingwoo/wfeature/internal/armcore"
	"github.com/movingwoo/wfeature/internal/backend"
)

// Some Clets contain a compiled Java keypad. Its paint checks the guest clock
// while it edits a UTF-16 StringBuffer. Its key handler reads a keypad table,
// checks the field limit, and appends one char with StringBuffer.insert.
type compiledKeypad struct {
	poll, reserve, setLength, bufferOffset uint32
	pending, active                        compiledField
	revision                               uint64
}

type compiledField struct {
	buffer, limit, caller uint32
}

// The distinctive loads at the append site use the first char of the selected
// key group. Follow the compiler's own literals and calls to the buffer's
// capacity and length methods, and check the associated clock poll and limit.
func recognizeCompiledKeypad(module *Module) *compiledKeypad {
	start := []byte{0x02, 0x9a, 0xe3, 0x68, 0x10, 0x68, 0x19, 0x88}
	var found *compiledKeypad
	for _, section := range module.Sections {
		if !section.Executable {
			continue
		}
		for rest := section.Data; len(rest) >= len(start); {
			i := bytes.Index(rest, start)
			if i < 0 {
				break
			}
			at := uint64(section.Address) + uint64(len(section.Data)-len(rest)+i)
			rest = rest[i+1:]
			if at < 0x320 || at > math.MaxUint32-0xb0 || at&1 != 0 {
				continue
			}
			k := compiledKeypadAt(module, uint32(at))
			if k != nil {
				if found != nil {
					return nil
				}
				found = k
			}
		}
	}
	return found
}

func compiledKeypadAt(module *Module, at uint32) *compiledKeypad {
	poll := at + 0x64
	if !matchOptionCode(module, at, []uint16{0x9a02, 0x68e3, 0x6810, 0x8819, 0x4b00, 0, 0, 0xe001}) ||
		!matchOptionCode(module, at-0x31c, []uint16{0x9c02, 0x9808, 0x6823, 0x691b, 0x4283}) ||
		!matchOptionCode(module, poll, []uint16{0x4800, 0, 0, 0x0600, 0x2800, 0xd018, 0x9a0a, 0x4c00, 0x1913, 0x6818, 0x6901}) ||
		!matchOptionCode(module, poll+0x3e, []uint16{0x4b00, 0, 0, 0x9f0e, 0x2502}) {
		return nil
	}
	appendChar, _ := optionLiteral(module, at+8)
	offset, _ := optionLiteral(module, poll+14)
	if appendChar&1 == 0 || offset&3 != 0 || offset > 64<<10 ||
		!matchOptionCode(module, appendChar-1, []uint16{0xb500, 0x1c03, 0x040a, 0x0c12, 0x6919, 0, 0, 0xbc02, 0x4708}) {
		return nil
	}
	insertChar, _ := optionCall(module, appendChar-1+10)
	if !matchOptionCode(module, insertChar, []uint16{0xb500, 0xb081, 0x466b, 0x3302, 0x801a, 0x1c1a, 0x2301, 0, 0}) {
		return nil
	}
	insert, _ := optionCall(module, insertChar+14)
	if insert > math.MaxUint32-0x62 || !matchOptionCode(module, insert+0x20, []uint16{0x6921, 0x1c20, 0x1989, 0x3101, 0, 0}) ||
		!matchOptionCode(module, insert+0x58, []uint16{0x6921, 0x1c20, 0x1989, 0, 0}) {
		return nil
	}
	reserve, ok := optionCall(module, insert+0x28)
	length, lengthOK := optionCall(module, insert+0x5e)
	if !ok || !lengthOK || reserve > math.MaxUint32-0x4c || length > math.MaxUint32-0x2a ||
		!matchOptionCode(module, reserve, []uint16{0xb570, 0x68c3, 0x1c04, 0x428b}) ||
		!matchOptionCode(module, reserve+0x48, []uint16{0x60a6, 0x60e5}) ||
		!matchOptionCode(module, length, []uint16{0xb530, 0x68c3, 0x1c04, 0x1c0d, 0x4299, 0xdb06}) ||
		!matchOptionCode(module, length+0x1a, []uint16{0x68a1, 0x006a, 0x2300, 0x6125, 0x5253, 0xbc30, 0xbc01, 0x4700}) {
		return nil
	}
	return &compiledKeypad{poll: poll, reserve: reserve | 1, setLength: length | 1, bufferOffset: offset}
}

func (k *compiledKeypad) observe(client *Client, thread *armcore.Thread) {
	var frame [0xa8]byte
	if err := client.core.Memory().Read(thread.Context().Registers[13], frame[:]); err != nil {
		return
	}
	word := func(offset int) uint32 { return binary.LittleEndian.Uint32(frame[offset:]) }
	base, limit, caller := word(0x2c), word(0x24), word(0xa4)
	if word(0) != k.poll+0x45 || word(0x30) != 1 || caller&1 == 0 || caller < 5 ||
		base&3 != 0 || !compiledHeapRange(base, uint64(k.bufferOffset)+4) ||
		limit == 0 || limit > maxCTextInputLength {
		return
	}
	method, ok := optionCall(client.module, caller-5)
	if !ok || method >= k.poll || k.poll-method > 4096 ||
		!matchOptionCode(client.module, method, []uint16{0xb5f0, 0x0600, 0xb0a4, 0x0e00, 0x0609, 0x4b00, 0x900b}) {
		return
	}
	buffer, err := client.readWord(base + k.bufferOffset)
	if err == nil && buffer&3 == 0 && compiledHeapRange(buffer, 20) {
		k.pending = compiledField{buffer: buffer, limit: limit, caller: caller}
	}
}

func (client *Client) publishCompiledField() {
	if k := client.compiledKeypad; k != nil {
		k.advance(k.pending)
		k.pending = compiledField{}
	}
}

func (k *compiledKeypad) advance(next compiledField) {
	if k.active != next {
		k.active = next
		k.revision++
	}
}

func (k *compiledKeypad) clear() {
	k.advance(compiledField{})
	k.pending = compiledField{}
}

type compiledBuffer struct {
	address, capacity, length uint32
}

func compiledHeapRange(address uint32, size uint64) bool {
	return address >= heapBase && uint64(address)+size <= uint64(heapBase)+heapSize
}

func (f compiledField) read(client *Client) (compiledBuffer, []byte, error) {
	if f.buffer&3 != 0 || !compiledHeapRange(f.buffer, 20) {
		return compiledBuffer{}, nil, backend.ErrNoTextInput
	}
	var words [12]byte
	if err := client.core.Memory().Read(f.buffer+8, words[:]); err != nil {
		return compiledBuffer{}, nil, err
	}
	b := compiledBuffer{binary.LittleEndian.Uint32(words[:]), binary.LittleEndian.Uint32(words[4:]), binary.LittleEndian.Uint32(words[8:])}
	if b.length > f.limit || b.capacity > backend.MaxTextInputBytes ||
		b.capacity == 0 && b.length != 0 ||
		b.capacity != 0 && (b.length >= b.capacity || b.address&1 != 0 || !compiledHeapRange(b.address, uint64(b.capacity)*2)) {
		return compiledBuffer{}, nil, backend.ErrNoTextInput
	}
	raw := make([]byte, b.length*2)
	if len(raw) != 0 {
		if err := client.core.Memory().Read(b.address, raw); err != nil {
			return compiledBuffer{}, nil, err
		}
	}
	return b, raw, nil
}

func (client *Client) hasQueuedKey() bool {
	client.mu.Lock()
	defer client.mu.Unlock()
	for _, event := range client.events {
		switch event.kind {
		case EventKeyPressed, EventKeyReleased, EventKeyRepeated:
			return true
		}
	}
	return false
}

func (k *compiledKeypad) editor(session *Session) (*backend.TextInput, error) {
	client := session.client
	if client.exited || client.hasQueuedKey() {
		return nil, backend.ErrNoTextInput
	}
	field, revision := k.active, k.revision
	_, old, err := field.read(client)
	if err != nil {
		return nil, backend.ErrNoTextInput
	}
	units := make([]uint16, len(old)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(old[i*2:])
	}
	return &backend.TextInput{Text: string(utf16.Decode(units)), MaxLength: int(field.limit), InputMode: "text",
		Commit: func(ctx context.Context, text string) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if session.client != client || client.exited || k.revision != revision || k.active != field {
				return backend.ErrTextInputChanged
			}
			if client.hasQueuedKey() {
				// Even a release that leaves this buffer on screen cannot revive
				// an edit already refused while the key was pending.
				k.revision++
				return backend.ErrTextInputChanged
			}
			b, current, err := field.read(client)
			if err != nil || !bytes.Equal(old, current) {
				return backend.ErrTextInputChanged
			}
			if err := validateJavaTextInput(text, javaTextConstraintAny, int(field.limit), false); err != nil {
				return err
			}
			next := utf16Units(text)
			body := make([]byte, 2*(len(next)+1))
			for i, u := range next {
				binary.LittleEndian.PutUint16(body[i*2:], u)
			}
			if bytes.Equal(body[:len(body)-2], current) {
				return nil
			}
			// Reserve through the guest allocator before changing the value.
			// StringBuffer owns its allocation and includes a terminating unit.
			if uint32(len(next)) >= b.capacity {
				if _, err := client.callOn(ctx, client.thread, k.reserve, []uint32{field.buffer, uint32(len(next) + 1)}); err != nil {
					return err
				}
				b, current, err = field.read(client)
				if err != nil || !bytes.Equal(current, old) || uint32(len(next)) >= b.capacity {
					return backend.ErrTextInputChanged
				}
			}
			if b.address == 0 || client.core.Memory().ValidateRange(b.address, uint64(len(body)), armcore.PermissionWrite) != nil ||
				client.core.Memory().ValidateRange(field.buffer+16, 4, armcore.PermissionWrite) != nil {
				return backend.ErrTextInputChanged
			}
			// The verified setter writes the length and the trailing zero. The
			// validated payload copy then completes the edit under the session lock.
			if err := ctx.Err(); err != nil {
				return err
			}
			if _, err := client.callOn(context.WithoutCancel(ctx), client.thread, k.setLength, []uint32{field.buffer, uint32(len(next))}); err != nil {
				return err
			}
			if err := client.core.Memory().Write(b.address, body); err != nil {
				return err
			}
			k.revision++
			return nil
		},
	}, nil
}
