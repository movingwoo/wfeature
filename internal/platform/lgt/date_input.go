package lgt

import (
	"context"
	"fmt"
	"strings"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/platform/compatibility"
)

// This Clet keypad has no WIPI widget. Its three digit arrays contain
// unpacked decimal digits, least significant first, with 0xff for blanks.
// The dispatchers, record addresses and cursor widths differ by revision.
type dateKeypad struct {
	mode, scene, result, overlay uint32
	modeValue, sceneValue        byte
	part, cursor, key            uint32
	byteCursor                   bool
	digits                       [3]uint32
	revision                     uint64
}

func newDateKeypad(revision compatibility.NativeRevision) *dateKeypad {
	if !revision.Has(compatibility.LGTDateKeypad) {
		return nil
	}
	switch revision.Digest() {
	case "1315151d360b66cbd6a8c303b2d35e3fba6b763b98e08f5fb32c96c48baae8f0":
		return &dateKeypad{
			mode: 0x157b471, scene: 0x1578c1c, sceneValue: 3, result: 0x1579c4e,
			part: 0x157852c, cursor: 0x1578d68, key: 0xa9d1,
			digits: [3]uint32{0x157f314, 0x15784a6, 0x157f164},
		}
	case "5a0fc974f21b927e1ed9a8fd3172c5f94c7a8363e59d84642441c3b1bcb74833":
		return &dateKeypad{
			mode: 0x1632b98, modeValue: 1, scene: 0x163e94c, sceneValue: 7,
			result: 0x163e959, overlay: 0x162ed10,
			part: 0x163e95a, cursor: 0x163e968, key: 0x1db89, byteCursor: true,
			digits: [3]uint32{0x163e951, 0x163e955, 0x163e95b},
		}
	}
	return nil
}

func (k *dateKeypad) text(client *Client) (string, bool) {
	client.mu.Lock()
	queued := len(client.events) != 0
	client.mu.Unlock()
	if queued || client.exited || client.dateKeypad != k {
		return "", false
	}
	mem := client.core.Memory()
	var flag [1]byte
	if mem.Read(k.mode, flag[:]) != nil || flag[0] != k.modeValue {
		return "", false
	}
	scene, err := client.readWord(k.scene)
	if err != nil || scene != uint32(k.sceneValue) || mem.Read(k.result, flag[:]) != nil || flag[0] != 0 {
		return "", false
	}
	if k.overlay != 0 {
		if value, err := client.readWord(k.overlay); err != nil || value != 0 {
			return "", false
		}
	}
	part, err := client.readWord(k.part)
	if err != nil {
		return "", false
	}
	cursor, err := client.readWord(k.cursor)
	if err != nil {
		return "", false
	}
	if k.byteCursor {
		part, cursor = part&255, cursor&255
	}
	widths := [...]int{4, 2, 2}
	if part > 3 || part == 3 && cursor != 0 || part < 3 && cursor >= uint32(widths[part]) {
		return "", false
	}
	var text [8]byte
	n := 0
	for i, width := range widths {
		var digits [4]byte
		if mem.Read(k.digits[i], digits[:width]) != nil {
			return "", false
		}
		for j := width - 1; j >= 0; j-- {
			if uint32(i) > part || uint32(i) == part && uint32(j) <= cursor {
				if digits[j] != 0xff {
					return "", false
				}
				continue
			}
			if digits[j] > 9 {
				return "", false
			}
			text[n] = '0' + digits[j]
			n++
		}
	}
	return string(text[:n]), true
}

func (k *dateKeypad) editor(session *Session) *backend.TextInput {
	client := session.client
	text, active := k.text(client)
	if !active {
		return nil
	}
	revision := k.revision
	return &backend.TextInput{Text: text, MaxLength: 8, InputMode: "numeric", Commit: func(ctx context.Context, replacement string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		current, active := k.text(client)
		if session.client != client || k.revision != revision || !active || current != text {
			return backend.ErrTextInputChanged
		}
		if len(replacement) > 8 || strings.Trim(replacement, "0123456789") != "" {
			return backend.ErrInvalidTextInput
		}
		// CLR erases the preceding digit. Drive the same handler as a
		// keypad press so the guest enforces its date and calendar limits.
		for current != replacement {
			key := uint32(0xfffffff0)
			want := current
			if !strings.HasPrefix(replacement, current) {
				want = current[:len(current)-1]
			} else {
				key = uint32(replacement[len(current)])
				want = replacement[:len(current)+1]
			}
			if _, err := client.call(ctx, k.key, []uint32{key}); err != nil {
				k.revision++
				return fmt.Errorf("%w: %w", backend.ErrTextInputChanged, err)
			}
			next, active := k.text(client)
			if !active {
				k.revision++
				return backend.ErrTextInputChanged
			}
			if next != want {
				if current != text || next != text {
					k.revision++
					return fmt.Errorf("%w: %w", backend.ErrTextInputChanged, backend.ErrInvalidTextInput)
				}
				return backend.ErrInvalidTextInput
			}
			current = next
		}
		k.revision++
		return nil
	}}
}
