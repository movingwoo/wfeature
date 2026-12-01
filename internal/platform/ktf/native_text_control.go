package ktf

import (
	"encoding/binary"
	"image"
	"image/draw"

	"github.com/movingwoo/wfeature/internal/armcore"
	"github.com/movingwoo/wfeature/internal/backend"
)

// ITextCtl owns its AECHAR buffer. Its limit, cursor and text are guest data
// so a restored editor and a restored pointer to its text agree.
const (
	nativeClassTextControl  = 0x01003009
	nativeTextControlMax    = 256
	nativeTextControlBuffer = 16
	nativeTextControlActive = (nativeTextControlBuffer + (nativeTextControlMax+1)*2 + 3) &^ 3
	nativeTextControlRect   = nativeTextControlActive + 4
	nativeTextControlSize   = nativeTextControlRect + 8
)

func (p *NativePlatform) installTextControl() {
	c := p.client
	s := nativeInterfaceSurface(nativeClassTextControl)
	c.Serve(s, 0, c.interfaceRef(true, true))
	c.Serve(s, 4, c.interfaceRef(false, true))
	c.Serve(s, 8, p.textControlEvent)
	c.Serve(s, 0x0c, func(tr *armcore.Thread) (uint32, error) {
		obj, err := tr.Register(0)
		if err != nil || c.blocks[obj] < nativeTextControlSize {
			return 0, err
		}
		return 0, p.paintTextControl(obj)
	})
	c.Serve(s, 0x10, func(tr *armcore.Thread) (uint32, error) {
		args, err := nativeArguments(tr, 2)
		if err != nil || c.blocks[args[0]] < nativeTextControlSize {
			return 0, err
		}
		var active [4]byte
		if args[1] != 0 {
			active[0] = 1
		}
		if err := c.core.Memory().Write(args[0]+nativeTextControlActive, active[:]); err != nil {
			return 0, err
		}
		return 0, p.paintTextControl(args[0])
	})
	c.Serve(s, 0x14, func(tr *armcore.Thread) (uint32, error) {
		obj, err := tr.Register(0)
		if err != nil || c.blocks[obj] < nativeTextControlSize {
			return 0, err
		}
		return c.ReadWord(obj + nativeTextControlActive)
	})
	c.Serve(s, 0x18, func(tr *armcore.Thread) (uint32, error) {
		args, err := nativeArguments(tr, 2)
		if err != nil || c.blocks[args[0]] < nativeTextControlSize || args[1] == 0 {
			return 0, err
		}
		var rect [8]byte
		if err := c.core.Memory().Read(args[1], rect[:]); err != nil {
			return 0, err
		}
		return 0, c.core.Memory().Write(args[0]+nativeTextControlRect, rect[:])
	})
	c.Serve(s, 0x28, p.textControlReset)
	c.Serve(s, 0x30, p.textControlSet)
	c.Serve(s, 0x38, func(tr *armcore.Thread) (uint32, error) {
		object, err := tr.Register(0)
		if err != nil || c.blocks[object] < nativeTextControlSize {
			return 0, err
		}
		return object + nativeTextControlBuffer, nil
	})
	c.Serve(s, 0x40, func(tr *armcore.Thread) (uint32, error) {
		args, err := nativeArguments(tr, 2)
		if err != nil || c.blocks[args[0]] < nativeTextControlSize {
			return 0, err
		}
		var data [4]byte
		binary.LittleEndian.PutUint32(data[:], min(args[1], nativeTextControlMax))
		return 0, c.core.Memory().Write(args[0]+8, data[:])
	})
	c.Serve(NativePlatformTable, 0xa0, p.textToNarrow)
}

func (p *NativePlatform) textControlReset(tr *armcore.Thread) (uint32, error) {
	obj, err := tr.Register(0)
	if err != nil || p.client.blocks[obj] < nativeTextControlSize {
		return 0, err
	}
	if err := p.client.core.Memory().Write(obj+12, make([]byte, 6)); err != nil {
		return 0, err
	}
	return 0, p.paintTextControl(obj)
}

func (p *NativePlatform) textControlSet(tr *armcore.Thread) (uint32, error) {
	args, err := nativeArguments(tr, 3)
	if err != nil || p.client.blocks[args[0]] < nativeTextControlSize {
		return 0, err
	}
	limit, err := p.client.ReadWord(args[0] + 8)
	if err != nil {
		return 0, err
	}
	if limit == 0 || limit > nativeTextControlMax {
		limit = nativeTextControlMax
	}
	limit = min(limit, args[2])
	text := make([]byte, 4, (limit+1)*2+4)
	if args[1] != 0 {
		for i := uint32(0); i < limit; i++ {
			var letter [2]byte
			if err := p.client.core.Memory().Read(args[1]+i*2, letter[:]); err != nil {
				return 0, err
			}
			if letter == [2]byte{} {
				break
			}
			text = append(text, letter[:]...)
		}
	}
	binary.LittleEndian.PutUint32(text, uint32((len(text)-4)/2))
	if err := p.client.core.Memory().Write(args[0]+12, append(text, 0, 0)); err != nil {
		return 0, err
	}
	return 0, p.paintTextControl(args[0])
}

func (p *NativePlatform) textControlEvent(thread *armcore.Thread) (uint32, error) {
	args, err := nativeArguments(thread, 3)
	if err != nil || p.client.blocks[args[0]] < nativeTextControlSize || args[1] != nativeEventKeyTyped {
		return 0, err
	}
	fields, err := p.client.ReadFields(args[0]+8, 2)
	if err != nil {
		return 0, err
	}
	limit, n := fields[0], fields[1]
	if limit == 0 || limit > nativeTextControlMax {
		limit = nativeTextControlMax
	}
	if n > nativeTextControlMax {
		return 0, nil
	}
	var letter byte
	switch key := args[2]; {
	case key >= nativeKeyDigitBase && key <= nativeKeyDigitBase+9:
		if n >= limit {
			return 1, nil
		}
		letter = byte('0' + key - nativeKeyDigitBase)
	case key == NativeKeyClear || key == NativeKeyStar:
		if n == 0 {
			return 1, nil
		}
		n--
	default:
		return 0, nil
	}
	pos := args[0] + nativeTextControlBuffer + n*2
	if err := p.client.core.Memory().Write(pos, []byte{letter, 0, 0, 0}); err != nil {
		return 0, err
	}
	if letter != 0 {
		n++
	}
	var word [4]byte
	binary.LittleEndian.PutUint32(word[:], n)
	if err := p.client.core.Memory().Write(args[0]+12, word[:]); err != nil {
		return 0, err
	}
	return 1, p.paintTextControl(args[0])
}

func (p *NativePlatform) paintTextControl(obj uint32) error {
	active, err := p.client.ReadWord(obj + nativeTextControlActive)
	if err != nil || active == 0 {
		return err
	}
	var rect [8]byte
	if err := p.client.core.Memory().Read(obj+nativeTextControlRect, rect[:]); err != nil {
		return err
	}
	area := nativeRectangle(rect[:])
	frame := p.screen.frame
	bounds := area.Intersect(frame.Bounds())
	if bounds.Empty() {
		return nil
	}
	count, err := p.client.ReadWord(obj + 12)
	if err != nil || count > nativeTextControlMax {
		return err
	}
	raw := make([]byte, count*2)
	if err := p.client.core.Memory().Read(obj+nativeTextControlBuffer, raw); err != nil {
		return err
	}
	ground, ink := nativeDefaultGround, nativeDefaultTextColour
	if packed, ok := p.colours[nativeGroundColourItem]; ok {
		ground = nativeColour(packed)
	}
	if packed, ok := p.colours[nativeTextColourItem]; ok {
		ink = nativeColour(packed)
	}
	draw.Draw(frame, bounds, &image.Uniform{C: ground}, image.Point{}, draw.Src)
	face := p.textFace()
	x, baseline := area.Min.X+1, area.Min.Y+(area.Dy()-face.Height())/2+face.Ascent
	for _, r := range backend.DecodeEUCKR(unpadHalfwords(raw)) {
		bitmap := face.Render(r)
		drawFrameGlyph(frame, bounds, x, baseline, bitmap, ink)
		x += bitmap.Advance
		if x >= bounds.Max.X {
			break
		}
	}
	p.screen.draws++
	return nil
}

// WSTRTOSTR(source, wideCount, destination, byteCapacity) preserves the
// handset's two-byte Korean units and removes padding from single-byte units.
func (p *NativePlatform) textToNarrow(thread *armcore.Thread) (uint32, error) {
	args, err := nativeArguments(thread, 4)
	if err != nil || args[0] == 0 || args[2] == 0 || args[3] == 0 {
		return 0, err
	}
	limit := min(args[1], uint32(nativeMaxString))
	capacity := min(args[3], uint32(nativeMaxString))
	text := make([]byte, 0, min(capacity, 64))
	for i := uint32(0); i < limit && len(text) < int(capacity)-1; i++ {
		var letter [2]byte
		if err := p.client.core.Memory().Read(args[0]+i*2, letter[:]); err != nil {
			return 0, err
		}
		if letter == [2]byte{} {
			break
		}
		if letter[1] == 0 {
			text = append(text, letter[0])
			continue
		}
		if len(text)+2 >= int(capacity) {
			break
		}
		text = append(text, letter[:]...)
	}
	return uint32(len(text)), p.client.core.Memory().Write(args[2], append(text, 0))
}
