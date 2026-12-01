package ktf

import (
	"context"
	"strings"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/jvm"
)

// This revision draws five character cells. Down cycles a space and A-Z,
// and Right on the last cell opens the game's confirmation. The sixth char
// in its array is padding. Only the first five belong to the player.
const pickerCells = 5

type characterPicker struct {
	letters  *jvm.Array
	cursor   int32
	value    [pickerCells]byte
	revision uint64
}

func pickerLetter(b byte) bool {
	return b == ' ' || b >= 'A' && b <= 'Z'
}

func pickerValue(text string) ([]jvm.Value, error) {
	if len(text) > pickerCells {
		return nil, backend.ErrInvalidTextInput
	}
	cells := make([]jvm.Value, pickerCells)
	for i := range cells {
		letter := byte(' ')
		if i < len(text) {
			letter = text[i]
		}
		if !pickerLetter(letter) {
			return nil, backend.ErrInvalidTextInput
		}
		cells[i] = jvm.IntValue(int32(letter))
	}
	return cells, nil
}

func (client *Client) activeCharacterPicker() (characterPicker, bool) {
	var state characterPicker
	rt := client.runtime
	card := rt.topCard()
	address, ok := client.vm.AOTObjectAddress(card)
	if !ok || card.ClassName != "k" {
		return state, false
	}
	base := address + javaInstanceSize + javaInstanceHeader
	scene, err := rt.ReadWord(base + 0xb8)
	if err != nil || scene != 5 {
		return state, false
	}
	dialog, err := rt.ReadWord(base + 0x60)
	if err != nil || dialog != ^uint32(0) {
		return state, false
	}
	cursors := client.cardArray(base, 0x12c, "[I")
	if cursors == nil {
		return state, false
	}
	slot, err := cursors.Load(3)
	if err != nil {
		return state, false
	}
	state.cursor, err = slot.Int32()
	if err != nil || state.cursor < 0 || state.cursor >= pickerCells {
		return state, false
	}
	owner, err := rt.ReadWord(base + 0x54)
	object, bound := client.vm.AOTObjectAt(owner)
	if err != nil || !bound || object.ClassName != "l" {
		return state, false
	}
	state.letters = client.cardArray(owner+javaInstanceSize+javaInstanceHeader, 0x18, "[C")
	if state.letters == nil || state.letters.Length() != pickerCells+1 {
		return state, false
	}
	chars, err := state.letters.LoadRange(0, pickerCells)
	if err != nil {
		return state, false
	}
	for i, v := range chars {
		symbol, err := v.Int32()
		if err != nil || symbol < 0 || symbol > 127 || !pickerLetter(byte(symbol)) {
			return state, false
		}
		state.value[i] = byte(symbol)
	}
	state.revision = client.pickerRevision
	return state, true
}

func (client *Client) characterPickerInput() (*backend.TextInput, error) {
	state, ok := client.activeCharacterPicker()
	if !ok {
		return nil, backend.ErrNoTextInput
	}
	rt := client.runtime
	return &backend.TextInput{
		Text: strings.TrimRight(string(state.value[:]), " "), MaxLength: pickerCells, InputMode: "text",
		Commit: func(ctx context.Context, text string) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			client.Run.Lock()
			defer client.Run.Unlock()
			if client.runtime != rt || client.workersStopped {
				return backend.ErrTextInputChanged
			}
			current, ok := client.activeCharacterPicker()
			if !ok || current != state {
				return backend.ErrTextInputChanged
			}
			cells, err := pickerValue(text)
			if err != nil {
				return err
			}
			if err := state.letters.StoreRange(0, cells); err != nil {
				return err
			}
			client.pickerRevision++
			rt.RepaintPending = true
			rt.PostRepaintEvent()
			return nil
		},
	}, nil
}
