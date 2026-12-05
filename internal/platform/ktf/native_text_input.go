package ktf

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/movingwoo/wfeature/internal/backend"
)

type nativeTextControlState struct {
	object uint32
	limit  uint32
	area   image.Rectangle
	wide   string
}

// The interface table, live allocation and active flag are also present in
// existing quick saves. Resolve them when the Host asks for an editor.
func (p *NativePlatform) activeTextControl() (state nativeTextControlState, ok bool) {
	client := p.client
	prototype, exists := client.interfaces[nativeClassTextControl]
	if !exists {
		return state, false
	}
	table, err := client.ReadWord(prototype)
	if err != nil || table == 0 {
		return state, false
	}
	for object, size := range client.blocks {
		if size != nativeTextControlSize {
			continue
		}
		var control [nativeTextControlSize]byte
		if client.core.Memory().Read(object, control[:]) != nil {
			continue
		}
		word := binary.LittleEndian.Uint32
		if word(control[:]) != table || word(control[4:]) == 0 || word(control[nativeTextControlActive:]) == 0 {
			continue
		}
		count := word(control[nativeTextControlLength:])
		area := nativeRectangle(control[nativeTextControlRect:])
		if state.object != 0 || count > nativeTextControlMax || !area.Overlaps(p.screen.frame.Bounds()) {
			return nativeTextControlState{}, false
		}
		state = nativeTextControlState{
			object: object,
			limit:  textControlLimit(word(control[nativeTextControlLimit:])),
			area:   area,
			wide:   string(control[nativeTextControlBuffer : nativeTextControlBuffer+count*2]),
		}
	}
	return state, state.object != 0
}

// An edit cannot survive deactivation and reactivation, or a keypad change
// followed by deletion, even if the control looks identical at commit time.
func (p *NativePlatform) writeTextControl(object, offset uint32, data []byte) error {
	memory := p.client.core.Memory()
	if edit := p.textEdit; edit != nil && (edit.object == object || offset == nativeTextControlActive) {
		previous := make([]byte, len(data))
		if err := memory.Read(object+offset, previous); err != nil {
			return err
		}
		if !bytes.Equal(previous, data) {
			p.textEdit = nil
		}
	}
	return memory.Write(object+offset, data)
}

// TextInput replaces the active ITextCtl value in the buffer the applet reads
// on confirmation. Keypad input continues at the end of the committed name.
func (session *NativeSession) TextInput(ctx context.Context) (*backend.TextInput, error) {
	if session == nil {
		return nil, backend.ErrNoTextInput
	}
	session.run.Lock()
	defer session.run.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p := session.platform
	if p == nil {
		return nil, backend.ErrNoTextInput
	}
	state, ok := p.activeTextControl()
	if !ok {
		p.textEdit = nil
		return nil, backend.ErrNoTextInput
	}
	if p.textEdit == nil || *p.textEdit != state {
		p.textEdit = &state
	}
	edit := p.textEdit
	return &backend.TextInput{
		Text:      backend.DecodeEUCKR(unpadHalfwords([]byte(edit.wide))),
		MaxLength: int(edit.limit),
		InputMode: "text",
		Commit: func(ctx context.Context, text string) error {
			session.run.Lock()
			defer session.run.Unlock()
			if err := ctx.Err(); err != nil {
				return err
			}
			if session.platform != p || p.textEdit != edit {
				return backend.ErrTextInputChanged
			}
			if current, ok := p.activeTextControl(); !ok || current != *edit {
				p.textEdit = nil
				return backend.ErrTextInputChanged
			}
			if err := backend.ValidateTextInput(text); err != nil {
				return err
			}
			if utf8.RuneCountInString(text) > int(edit.limit) || strings.ContainsFunc(text, unicode.IsControl) {
				return backend.ErrInvalidTextInput
			}
			encoded, ok := backend.EncodeKSC5601(text)
			if !ok {
				return backend.ErrInvalidTextInput
			}
			wide := nativeWideCharacters(encoded, int(edit.limit)*2)
			p.textEdit = nil
			return p.setTextControlValue(edit.object, wide)
		},
	}, nil
}
