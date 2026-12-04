package ktf

import (
	"encoding/binary"

	"github.com/movingwoo/wfeature/internal/armcore"
)

// IMemAStream.Set binds a guest buffer. The pointer, remaining byte count
// and reference count live in the guest object, including across quick loads.
const (
	nativeClassMemoryStream = 0x0100100c
	nativeStreamObjectSize  = 16
)

func (client *NativeClient) newInterfaceInstance(class, size uint32) (uint32, error) {
	prototype, ok := client.interfaces[class]
	if !ok {
		var err error
		prototype, err = client.InterfaceObject(class)
		if err != nil {
			return 0, err
		}
	}
	table, err := client.ReadWord(prototype)
	if err != nil {
		return 0, err
	}
	object, err := client.Allocate(size)
	if err != nil {
		return 0, err
	}
	var header [8]byte
	binary.LittleEndian.PutUint32(header[:4], table)
	binary.LittleEndian.PutUint32(header[4:], 1)
	if err = client.core.Memory().Write(object, header[:]); err != nil {
		client.Free(object)
		return 0, err
	}
	return object, nil
}

func (platform *NativePlatform) installMemoryStream() {
	c := platform.client
	surface := nativeInterfaceSurface(nativeClassMemoryStream)
	c.Serve(surface, 0, c.interfaceRef(true, true))
	c.Serve(surface, 4, c.interfaceRef(false, true))
	c.Serve(surface, 0x0c, platform.readMemoryStream)
	c.Serve(surface, 0x14, platform.setMemoryStream)
}

func (platform *NativePlatform) setMemoryStream(thread *armcore.Thread) (uint32, error) {
	args, err := nativeArguments(thread, 4)
	if err != nil {
		return 0, err
	}
	addr, length := args[1], args[2]
	if platform.client.blocks[args[0]] < nativeStreamObjectSize || uint64(length) > nativeMaxTransfer || uint64(addr)+uint64(length) > 1<<32 || (addr == 0 && length != 0) || args[3] != 0 {
		return 1, nil
	}
	var fields [8]byte
	binary.LittleEndian.PutUint32(fields[:4], addr)
	binary.LittleEndian.PutUint32(fields[4:], length)
	return 0, platform.client.core.Memory().Write(args[0]+8, fields[:])
}

func (platform *NativePlatform) readMemoryStream(thread *armcore.Thread) (uint32, error) {
	args, err := nativeArguments(thread, 3)
	if err != nil {
		return 0, err
	}
	c := platform.client
	if c.blocks[args[0]] < nativeStreamObjectSize {
		return 0, nil
	}
	fields, err := c.ReadFields(args[0]+8, 2)
	if err != nil {
		return 0, err
	}
	addr, left := fields[0], fields[1]
	n := min(args[2], left)
	if n == 0 || uint64(n) > nativeMaxTransfer || uint64(addr)+uint64(left) > 1<<32 {
		return 0, nil
	}
	buf := make([]byte, n)
	if err := c.core.Memory().Read(addr, buf); err != nil {
		return 0, err
	}
	if err := c.core.Memory().Write(args[1], buf); err != nil {
		return 0, err
	}
	var next [8]byte
	binary.LittleEndian.PutUint32(next[:4], addr+n)
	binary.LittleEndian.PutUint32(next[4:], left-n)
	return n, c.core.Memory().Write(args[0]+8, next[:])
}
