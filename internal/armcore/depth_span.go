package armcore

import "encoding/binary"

// A depth-tested span compares a fixed-point depth at each pixel, optionally
// copies a texture halfword and writes its depth, then advances two pointers.
// The register roles and every branch, flag and shift are part of the shape.
// The six frame slots may move independently.
const depthSpanWords = 30

var depthSpanShape = func() [depthSpanWords]uint32 {
	const always = 14 << 28
	load := func(rd uint32) uint32 { return always | 0x059d0000 | rd<<12 }
	store := func(rd uint32) uint32 { return always | 0x058d0000 | rd<<12 }
	alu := func(op, rd, rn, arg uint32) uint32 { return always | op<<21 | rn<<16 | rd<<12 | arg }
	lsl := func(r, shift uint32) uint32 { return r | shift<<7 }
	lsr := func(r, shift uint32) uint32 { return r | 1<<5 | shift<<7 }
	half := func(load bool, rd, rn, offset uint32, register bool) uint32 {
		word := uint32(always|0x018000b0) | rn<<16 | rd<<12 | offset
		if load {
			word |= 1 << 20
		}
		if !register {
			word |= 1 << 22
		}
		return word
	}
	branch := func(cond uint32, from, to int) uint32 { return cond<<28 | 0x0a000000 | uint32(to-from-2)&0xffffff }
	const and, add, cmp, orr, mov = 0, 4, 10, 12, 13
	const setFlags, immediate = 1 << 20, 1 << 25
	return [depthSpanWords]uint32{
		load(1), load(7), half(true, 3, 1, 0, false),
		alu(mov, 2, 0, lsl(6, 16)), alu(cmp, 0, 6, lsl(3, 16)) | setFlags,
		alu(and, 12, 7, lsr(5, 16)), alu(and, 0, 11, lsr(7, 6)), alu(mov, 1, 0, lsr(6, 16)),
		alu(add, 11, 11, 4), alu(add, 5, 5, 14), alu(add, 6, 6, 2), branch(2, 11, 21),
		load(2), load(7), alu(orr, 3, 12, 0|1<<5|1<<4|2<<8),
		alu(mov, 3, 0, lsl(3, 1)), half(true, 3, 3, 7, true),
		load(0), load(7), half(false, 3, 7, 0, false), half(false, 1, 0, 0, false),
		load(1), load(3), load(2), alu(add, 1, 1, 2) | immediate, alu(add, 3, 3, 2) | immediate,
		alu(cmp, 0, 2, 1) | setFlags, store(1), store(3), branch(8, 29, 0),
	}
}()

func depthSlot(code []byte, word int) uint32 {
	return uint32(binary.LittleEndian.Uint16(code[word*4:])) & 0xfff
}

func matchesDepthSpan(code []byte) bool {
	if len(code) < depthSpanWords*4 {
		return false
	}
	for i, want := range depthSpanShape {
		instruction := binary.LittleEndian.Uint32(code[i*4:])
		if want&0x0f0f0000 == 0x050d0000 { // positive immediate frame load or store
			instruction &^= 0xfff
		}
		if instruction != want {
			return false
		}
	}
	depth, colour := depthSlot(code, 0), depthSlot(code, 18)
	if depth == colour || depth != depthSlot(code, 17) || depth != depthSlot(code, 22) || depth != depthSlot(code, 28) ||
		colour != depthSlot(code, 21) || colour != depthSlot(code, 27) {
		return false
	}
	// Cursor updates must not change a cached input. Aligned words with
	// different offsets cannot partly overlap.
	for _, i := range [...]int{0, 1, 12, 13, 18, 23} {
		slot := depthSlot(code, i)
		if slot&3 != 0 || (i != 0 && i != 18 && (slot == depth || slot == colour)) {
			return false
		}
	}
	return true
}

// depthDataPage only returns committed, uniformly permitted backing storage.
// A fallback executes the original instructions, including sparse pages,
// partial mappings and private words of the current guest thread.
func (memory *Memory) depthDataPage(address uint32, permission Permission) *memoryPage {
	pageStart := uint64(address &^ memoryPageMask)
	if memory.activeThreadLocal != nil && len(memory.threadLocalDefaults) != 0 &&
		pageStart <= uint64(memory.threadLocalHigh)+3 && pageStart+memoryPageSize > uint64(memory.threadLocalLow) {
		return nil
	}
	page := memory.pageAt(address)
	if page == nil || page.data == nil {
		return nil
	}
	if page.permission&permission != permission {
		memory.rememberPermission(page, address)
		if page.permission&permission != permission {
			return nil
		}
	}
	return page
}

// runDepthSpan starts at a verified, cached instruction. A zero charge leaves
// all guest state untouched, so the interpreter can expose the original fault,
// precise instruction limit or breakpoint. Successful pixels commit in guest
// order. A later pixel can refuse after the earlier ones have committed.
func (memory *Memory) runDepthSpan(context *Context, head, end, remaining uint32) uint32 {
	const bodyBytes = depthSpanWords * 4
	if remaining < depthSpanWords || end-head < bodyBytes || memory.watchCount != 0 || memory.standInsRefused {
		return 0
	}
	offset := head & memoryPageMask
	if head&3 != 0 || offset > uint32(memoryPageSize)-bodyBytes {
		return 0
	}
	codePage := memory.pageAt(head)
	if codePage == nil || codePage.data == nil {
		return 0
	}
	code := codePage.data[offset : offset+bodyBytes]
	sp := context.Registers[RegisterSP]
	frame := memory.depthDataPage(sp+depthSlot(code, 0), PermissionReadWrite)
	if frame == nil || frame == codePage || sp&3 != 0 {
		return 0
	}
	var slots [6]uint32
	frameBase := (sp + depthSlot(code, 0)) &^ memoryPageMask
	for i, word := range [...]int{0, 1, 12, 13, 18, 23} {
		address := sp + depthSlot(code, word)
		if address&^memoryPageMask != frameBase {
			return 0
		}
		slots[i] = address & memoryPageMask
	}
	depth := binary.LittleEndian.Uint32(frame.data[slots[0]:])
	mask := binary.LittleEndian.Uint32(frame.data[slots[1]:])
	shift := binary.LittleEndian.Uint32(frame.data[slots[2]:]) & 255
	texture := binary.LittleEndian.Uint32(frame.data[slots[3]:])
	colour := binary.LittleEndian.Uint32(frame.data[slots[4]:])
	limit := binary.LittleEndian.Uint32(frame.data[slots[5]:])
	if (depth|colour)&1 != 0 {
		return 0
	}
	depthPage := memory.depthDataPage(depth, PermissionReadWrite)
	colourPage := memory.depthDataPage(colour, PermissionWrite)
	if depthPage == nil || colourPage == nil || depthPage == frame || colourPage == frame || depthPage == codePage || colourPage == codePage {
		return 0
	}
	// Stop at either page edge so the next dispatch checks the new pages.
	pixels := (uint32(memoryPageSize) - max(depth&memoryPageMask, colour&memoryPageMask)) / 2
	reg := &context.Registers
	var used uint32
	var wrotePixel bool
	for ; pixels > 0 && remaining-used >= depthSpanWords; pixels-- {
		storedDepth := binary.LittleEndian.Uint16(depthPage.data[depth&memoryPageMask:])
		z := reg[6]
		u, v := mask&(reg[5]>>16), reg[11]&(mask>>6)
		cost := uint32(21)
		if z < uint32(storedDepth)<<16 {
			address := texture + (u|(v>>shift))*2
			texel, err := memory.read16(address)
			if err != nil {
				break
			}
			if !wrotePixel {
				colourPage.discardDecoded()
				depthPage.discardDecoded()
				wrotePixel = true
			}
			binary.LittleEndian.PutUint16(colourPage.data[colour&memoryPageMask:], texel)
			binary.LittleEndian.PutUint16(depthPage.data[depth&memoryPageMask:], uint16(z>>16))
			reg[0], reg[7] = depth, colour
			cost = depthSpanWords
		} else {
			reg[0], reg[7] = v, mask
		}
		if used == 0 {
			frame.discardDecoded()
		}
		used += cost
		reg[5] += reg[14]
		reg[6] += z << 16
		reg[11] += reg[4]
		reg[12] = u
		colour += 2
		depth += 2
		reg[1], reg[2], reg[3] = colour, limit, depth
		binary.LittleEndian.PutUint32(frame.data[slots[4]:], colour)
		binary.LittleEndian.PutUint32(frame.data[slots[0]:], depth)
		if limit <= colour {
			break
		}
	}
	if used != 0 {
		value, carry, overflow := subtractWithBorrow(limit, colour, 0)
		context.setNZCV(value, carry, overflow)
		reg[RegisterPC] = head
		if limit <= colour {
			reg[RegisterPC] += bodyBytes
		}
	}
	return used
}
