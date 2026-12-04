package ktf

import (
	"encoding/binary"
	"image"
	"image/draw"

	"github.com/movingwoo/wfeature/internal/armcore"
	"github.com/movingwoo/wfeature/internal/platform/wipicrt"
)

// IImage carries its decoded pixels and drawing parameters in the guest arena,
// so each image has independent cropping and survives a session checkpoint.
const nativePictureObjectSize = 40

func (p *NativePlatform) installPictures() {
	c := p.client
	surface := nativeInterfaceSurface(nativeClassImage)
	c.Serve(NativeEntryObject, 0x4c, p.loadResourcePicture)
	c.Serve(surface, 0, c.interfaceRef(true, true))
	c.Serve(surface, 4, p.releasePicture)
	c.Serve(surface, 8, p.drawPicture)
	c.Serve(surface, 0x10, p.pictureInfo)
	c.Serve(surface, 0x14, p.setPictureParameter)
	c.Serve(surface, 0x20, p.setPictureStream)
}

func (p *NativePlatform) loadResourcePicture(thread *armcore.Thread) (uint32, error) {
	args, err := nativeArguments(thread, 3)
	if err != nil {
		return 0, err
	}
	name, err := p.readName(args[1])
	if err != nil {
		return 0, err
	}
	file, ok, err := p.resourceFile(name)
	if err != nil || !ok || args[2] > 0xffff {
		return 0, err
	}
	item, ok := file.item(6, uint16(args[2]))
	if !ok || len(item) < 3 {
		return 0, nil
	}
	header := int(binary.LittleEndian.Uint16(item))
	if header < 3 || header >= len(item) {
		return 0, nil
	}
	object, err := p.client.newInterfaceInstance(nativeClassImage, nativePictureObjectSize)
	if err != nil {
		return 0, err
	}
	ok, err = p.setPicture(object, item[header:])
	if !ok || err != nil {
		p.client.Free(object)
		return 0, err
	}
	return object, nil
}

func (p *NativePlatform) setPictureStream(thread *armcore.Thread) (uint32, error) {
	args, err := nativeArguments(thread, 2)
	if err != nil {
		return 1, err
	}
	object, stream := args[0], args[1]
	if p.client.blocks[object] < nativePictureObjectSize || p.client.blocks[stream] < nativeStreamObjectSize {
		return 1, nil
	}
	cursor, err := p.client.ReadFields(stream+8, 2)
	if err != nil || cursor[1] == 0 || uint64(cursor[1]) > nativeMaxTransfer {
		return 1, err
	}
	data := make([]byte, cursor[1])
	if err := p.client.core.Memory().Read(cursor[0], data); err != nil {
		return 1, err
	}
	ok, err := p.setPicture(object, data)
	if !ok || err != nil {
		return 1, err
	}
	return 0, nil
}

func (p *NativePlatform) setPicture(object uint32, encoded []byte) (bool, error) {
	if len(encoded) == 0 || uint64(len(encoded)) > nativeMaxTransfer {
		return false, nil
	}
	var frame image.Image
	var err error
	if len(encoded) >= 4 && string(encoded[:4]) == "SAF\x00" {
		var ok bool
		frame, ok = decodeNativeSAF(encoded)
		if !ok {
			return false, nil
		}
	} else {
		frame, err = wipicrt.DecodeGuestImage(encoded)
	}
	if err != nil && len(encoded) >= 54 && string(encoded[:2]) == "BM" {
		// The native bitmap reader also supports 4-bit paletted resources.
		data, allocErr := p.client.Allocate(uint32(len(encoded)))
		if allocErr != nil {
			return false, allocErr
		}
		defer p.client.Free(data)
		if writeErr := p.client.core.Memory().Write(data, encoded); writeErr != nil {
			return false, writeErr
		}
		if length, ok := nativeBitmapLength(encoded); ok && int(length) <= len(encoded) {
			frame, err = p.decodeBitmap(data)
		}
	}
	if err != nil {
		return false, nil
	}
	bounds := frame.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	size := uint64(width) * uint64(height) * 4
	if width <= 0 || height <= 0 || size > nativeMaxTransfer {
		return false, nil
	}
	rgba := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(rgba, rgba.Bounds(), frame, bounds.Min, draw.Src)
	data, err := p.client.Allocate(uint32(size))
	if err != nil {
		return false, err
	}
	old, err := p.client.ReadWord(object + 8)
	if err == nil {
		err = p.client.core.Memory().Write(data, rgba.Pix)
	}
	if err == nil {
		var fields [32]byte
		for index, value := range []uint32{data, uint32(width), uint32(height), 0, 0, uint32(width), uint32(height)} {
			binary.LittleEndian.PutUint32(fields[index*4:], value)
		}
		err = p.client.core.Memory().Write(object+8, fields[:])
	}
	if err != nil {
		p.client.Free(data)
		return false, err
	}
	p.client.Free(old)
	return true, nil
}

func (p *NativePlatform) releasePicture(thread *armcore.Thread) (uint32, error) {
	object, err := thread.Register(0)
	if err != nil || p.client.blocks[object] < nativePictureObjectSize {
		return 0, err
	}
	data, err := p.client.ReadWord(object + 8)
	if err != nil {
		return 0, err
	}
	left, err := p.client.changeReference(object, false, true)
	if err == nil && left == 0 {
		p.client.Free(data)
	}
	return left, err
}

func (p *NativePlatform) pictureInfo(thread *armcore.Thread) (uint32, error) {
	args, err := nativeArguments(thread, 2)
	if err != nil || p.client.blocks[args[0]] < nativePictureObjectSize || args[1] == 0 {
		return 0, err
	}
	fields, err := p.client.ReadFields(args[0]+12, 2)
	if err != nil {
		return 0, err
	}
	var record [nativeImageInfoSize]byte
	binary.LittleEndian.PutUint16(record[0:], uint16(fields[0]))
	binary.LittleEndian.PutUint16(record[2:], uint16(fields[1]))
	binary.LittleEndian.PutUint16(record[8:], uint16(fields[0]))
	return 0, p.client.core.Memory().Write(args[1], record[:])
}

func (p *NativePlatform) setPictureParameter(thread *armcore.Thread) (uint32, error) {
	args, err := nativeArguments(thread, 4)
	if err != nil || p.client.blocks[args[0]] < nativePictureObjectSize {
		return 1, err
	}
	var word [8]byte
	binary.LittleEndian.PutUint32(word[:4], args[2])
	binary.LittleEndian.PutUint32(word[4:], args[3])
	switch args[1] {
	case 0: // IPARM_SIZE
		return 0, p.client.core.Memory().Write(args[0]+28, word[:])
	case 1: // IPARM_OFFSET
		return 0, p.client.core.Memory().Write(args[0]+20, word[:])
	case 3: // IPARM_ROP
		return 0, p.client.core.Memory().Write(args[0]+36, word[:4])
	}
	return 1, nil
}

func (p *NativePlatform) drawPicture(thread *armcore.Thread) (uint32, error) {
	args, err := nativeArguments(thread, 3)
	if err != nil || p.client.blocks[args[0]] < nativePictureObjectSize {
		return 0, err
	}
	fields, err := p.client.ReadFields(args[0]+8, 8)
	if err != nil {
		return 0, err
	}
	data, width, height := fields[0], fields[1], fields[2]
	if width == 0 || height == 0 || uint64(width)*uint64(height) > nativeMaxTransfer/4 || p.client.blocks[data] < uint64(width)*uint64(height)*4 {
		return 0, nil
	}
	start := image.Pt(int(int16(args[1])), int(int16(args[2])))
	source := image.Pt(int(int16(fields[3])), int(int16(fields[4])))
	size := image.Pt(int(uint16(fields[5])), int(uint16(fields[6])))
	area := image.Rectangle{Min: start, Max: start.Add(size)}
	area = area.Intersect(p.screen.frame.Bounds()).Intersect(image.Rect(0, 0, int(width), int(height)).Add(start.Sub(source)))
	if area.Empty() {
		return 0, nil
	}
	line := image.NewRGBA(image.Rect(0, 0, area.Dx(), 1))
	for y := area.Min.Y; y < area.Max.Y; y++ {
		xs, ys := source.X+area.Min.X-start.X, source.Y+y-start.Y
		if err := p.client.core.Memory().Read(data+uint32(ys*int(width)+xs)*4, line.Pix); err != nil {
			return 0, err
		}
		if fields[7] == 7 {
			for x := 0; x < len(line.Pix); x += 4 {
				if line.Pix[x] == 255 && line.Pix[x+1] == 0 && line.Pix[x+2] == 255 {
					clear(line.Pix[x : x+4])
				}
			}
		}
		draw.Draw(p.screen.frame, image.Rect(area.Min.X, y, area.Max.X, y+1), line, image.Point{}, draw.Over)
	}
	p.screen.draws++
	return 0, nil
}
