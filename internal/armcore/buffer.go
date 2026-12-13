package armcore

import (
	"encoding/binary"
	"math/bits"
)

// A bit reader saves r4, tests a word counter and branches around the
// refill if bits remain. Only the taken branch is eligible. The refill
// can be any length within the forward BNE range and runs normally.
const bitReadSteps = 14

func bitReadSize(code []byte) int {
	return 10 + 2*int(code[6]) + 10*2 // BNE PC, forward displacement, tail
}

func matchesBitRead(code []byte) bool {
	if len(code) < 8 || binary.LittleEndian.Uint16(code) != 0xb410 ||
		binary.LittleEndian.Uint16(code[2:]) != 0x6802 ||
		binary.LittleEndian.Uint16(code[4:]) != 0x2a00 ||
		code[7] != 0xd1 || code[6] >= 128 {
		return false
	}
	size := bitReadSize(code)
	if len(code) < size {
		return false
	}
	tail := code[size-20 : size]
	for i, op := range [...]uint16{
		0x6801, 0x2304, 0x3901, 0x6001, // LDR, MOVS, SUBS, STR
		0x56c0, 0xbc10, 0x4108, // LDRSB, POP, ASRS
		0x07c0, 0x0fc0, 0x4770, // LSLS, LSRS, BX LR
	} {
		if binary.LittleEndian.Uint16(tail[2*i:]) != op {
			return false
		}
	}
	return true
}

func (m *Memory) runBitRead(c *Context, pc, end, budget uint32) bool {
	if budget < bitReadSteps || m.watchCount != 0 || m.standInsRefused {
		return false
	}
	code := m.codePage
	if end-pc < uint32(bitReadSize(code.data[pc&memoryPageMask:])) {
		return false
	}
	addr, save := c.Registers[0], c.Registers[RegisterSP]-4
	if (addr|save)&3 != 0 || addr&memoryPageMask > memoryPageMask-4 || save == addr || save == addr+4 {
		return false
	}
	data := m.committedDataPage(addr, PermissionReadWrite)
	if data == nil || data == code {
		return false
	}
	buf := data.data[addr&memoryPageMask:]
	count := binary.LittleEndian.Uint32(buf)
	if count == 0 {
		return false
	}
	stack := m.committedDataPage(save, PermissionReadWrite)
	if stack == nil || stack == code {
		return false
	}

	// Keep the stack word left by PUSH even though POP restores r4.
	stack.discardDecoded()
	binary.LittleEndian.PutUint32(stack.data[save&memoryPageMask:], c.Registers[4])
	data.discardDecoded()
	binary.LittleEndian.PutUint32(buf, count-1)
	bit := uint32(int32(int8(buf[4]))>>uint8(count-1)) & 1
	c.Registers[0], c.Registers[1], c.Registers[2], c.Registers[3] = bit, count-1, count, 4
	// LSRS shifts out a zero after LSLS #31. V survives from SUBS.
	c.setNZCV(bit, false, count == flagNegative)
	c.branchExchange(c.Registers[RegisterLR])
	return true
}

// MOV or MVN immediate, STRH [cursor], #2, CMP limit, cursor, BHI back.
// The value, cursor and limit must be distinct ordinary registers.
func matchesHalfwordFill(code []byte) bool {
	if len(code) < 16 {
		return false
	}
	move := binary.LittleEndian.Uint32(code)
	store := binary.LittleEndian.Uint32(code[4:])
	cmp := binary.LittleEndian.Uint32(code[8:])
	value, cursor, limit := move>>12&15, store>>16&15, cmp>>16&15
	return move&0xffbf0000 == 0xe3a00000 && store == 0xe0c000b2|cursor<<16|value<<12 &&
		cmp == 0xe1500000|limit<<16|cursor && binary.LittleEndian.Uint32(code[12:]) == 0x8afffffb &&
		value != RegisterPC && cursor != RegisterPC && limit != RegisterPC &&
		value != cursor && value != limit && cursor != limit
}

func (m *Memory) runHalfwordFill(c *Context, pc, end, budget uint32) uint32 {
	if budget < 4 || end-pc < 16 || m.watchCount != 0 || m.standInsRefused {
		return 0
	}
	code := m.codePage.data[pc&memoryPageMask:]
	move := binary.LittleEndian.Uint32(code)
	cursor := code[6] & 15
	addr, limit := c.Registers[cursor], c.Registers[code[10]&15]
	if addr&1 != 0 {
		return 0
	}
	page := m.committedDataPage(addr, PermissionWrite)
	if page == nil || page == m.codePage {
		return 0
	}
	value := bits.RotateLeft32(move&255, -2*int(move>>8&15))
	if move&(1<<22) != 0 {
		value = ^value
	}
	// Commit whole iterations on this page only. Recheck mappings on
	// the next dispatch, including a wrap through address zero.
	buf := page.data[addr&memoryPageMask:]
	n := min(budget/4, uint32(len(buf))/2)
	page.discardDecoded()
	var done uint32
	for done < n {
		binary.LittleEndian.PutUint16(buf[2*done:], uint16(value))
		addr += 2
		done++
		if limit <= addr {
			break
		}
	}
	c.Registers[move>>12&15], c.Registers[cursor] = value, addr
	result, carry, overflow := subtractWithBorrow(limit, addr, 0)
	c.setNZCV(result, carry, overflow)
	c.Registers[RegisterPC] = pc
	if limit <= addr {
		c.Registers[RegisterPC] += 16
	}
	return 4 * done
}

// committedDataPage only returns committed, uniformly permitted backing storage.
// A fallback executes the original instructions, including sparse pages,
// partial mappings and private words of the current guest thread.
func (memory *Memory) committedDataPage(address uint32, permission Permission) *memoryPage {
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
