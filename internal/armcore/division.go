package armcore

import "encoding/binary"

// These register-only sequences compute a few bits of a quotient. A caller
// may enter with any register values, including a zero divisor. Reproduce
// each shift and subtraction, including the scratch register and final flags.
// Only the decode cache can promote a sequence, wholly within one executable
// page. Rewriting any instruction on the page discards the promotion.
const (
	armQuotientWords       = 3 * 3
	thumbQuotientHalfwords = 4 + 3*6 + 1
)

// Each ARM bit uses RSBS to test the remainder, SUBCS to reduce it and
// ADC to append the carry. Only the final ADC writes the flags.
func matchesARMQuotient(code []byte) bool {
	if len(code) < armQuotientWords*4 {
		return false
	}
	for i := 0; i < 3; i++ {
		shift := uint32(2-i) << 7
		test := uint32(0xe070c001) | shift
		appendBit := uint32(0xe0a22002)
		if shift != 0 {
			test |= 1 << 5 // LSR #0 would shift by 32, so the last test uses LSL #0.
		} else {
			appendBit |= 1 << 20 // ADCS
		}
		if binary.LittleEndian.Uint32(code[i*12:]) != test ||
			binary.LittleEndian.Uint32(code[i*12+4:]) != 0x20411000|shift ||
			binary.LittleEndian.Uint32(code[i*12+8:]) != appendBit {
			return false
		}
	}
	return true
}

func runARMQuotient(c *Context, pc uint32) {
	divisor, remainder, quotient := c.Registers[0], c.Registers[1], c.Registers[2]
	for shift := 2; shift > 0; shift-- {
		quotient <<= 1
		if remainder>>shift >= divisor {
			remainder -= divisor << shift
			quotient++
		}
	}
	c.Registers[12] = remainder - divisor
	if remainder >= divisor {
		c.Registers[1] = c.Registers[12]
	} else {
		c.Registers[1] = remainder
	}
	value, carry, overflow := addWithCarry(quotient, quotient, remainder >= divisor)
	c.Registers[2] = value
	c.setNZCV(value, carry, overflow)
	c.Registers[RegisterPC] = pc + armQuotientWords*4
}

// The Thumb form starts with CMP, BLO, SUBS and ORRS. Three more bits
// use successively shifted divisors and masks. Each BLO must jump exactly
// over the subtraction and mask update. CMP r0, #0 supplies the final flags.
func matchesThumbQuotient(code []byte) bool {
	if len(code) < thumbQuotientHalfwords*2 {
		return false
	}
	op := func(i int) uint16 { return binary.LittleEndian.Uint16(code[i*2:]) }
	if op(0) != 0x4288 || op(1) != 0xd301 || op(2) != 0x1a40 || op(3) != 0x431a || op(22) != 0x2800 {
		return false
	}
	for i := 0; i < 3; i++ {
		at := 4 + 6*i
		shift := uint16(i+1) << 6
		if op(at) != 0x080c|shift || op(at+1) != 0x42a0 || op(at+2) != 0xd302 ||
			op(at+3) != 0x1b00 || op(at+4) != 0x081c|shift || op(at+5) != 0x4322 {
			return false
		}
	}
	return true
}

func runThumbQuotient(c *Context, pc uint32) uint32 {
	remainder, divisor := c.Registers[0], c.Registers[1]
	quotient, mask := c.Registers[2], c.Registers[3]
	steps := uint32(thumbQuotientHalfwords)
	if remainder >= divisor {
		remainder -= divisor
		quotient |= mask
	} else {
		steps -= 2
	}
	var temp uint32
	for shift := 1; shift <= 3; shift++ {
		temp = divisor >> shift
		if remainder >= temp {
			remainder -= temp
			temp = mask >> shift
			quotient |= temp
		} else {
			steps -= 3
		}
	}
	c.Registers[0], c.Registers[2], c.Registers[4] = remainder, quotient, temp
	c.setNZCV(remainder, true, false)
	c.Registers[RegisterPC] = pc + thumbQuotientHalfwords*2
	return steps
}
