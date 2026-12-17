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

// The signed division prologue converts the arguments to magnitudes and
// tests whether three quotient bits suffice. The last RSBS overwrites all
// flags, including the carries used to negate the arguments.
const armSignWords = 6

func matchesARMSign(code []byte) bool {
	if len(code) < armSignWords*4 {
		return false
	}
	op := func(i int) uint32 { return binary.LittleEndian.Uint32(code[i*4:]) }
	return op(0) == 0xe2102480 && op(1) == 0x42600000 && // ANDS sign, RSBMI
		op(2) == 0xe0323041 && op(3) == 0x22611000 && // EORS with ASR #32, RSBCS
		op(4) == 0xe070c1a1 && op(5) == 0x3a000020 // RSBS, BLO +32
}

func runARMSign(c *Context, pc uint32) {
	d, n := c.Registers[0], c.Registers[1]
	sign := d & flagNegative
	c.Registers[2] = sign
	c.Registers[3] = sign ^ uint32(int32(n)>>31)
	if sign != 0 {
		d = -d
	}
	if int32(n) < 0 {
		n = -n
	}
	c.Registers[0], c.Registers[1] = d, n
	test, carry, overflow := addWithCarry(n>>3, ^d, true)
	c.Registers[12] = test
	c.setNZCV(test, carry, overflow)
	next := pc + armSignWords*4
	if !carry {
		next += 4 + 32*4
	}
	c.Registers[RegisterPC] = next
}

const armSignedWords = armQuotientWords + 5

// BLO in the prologue skips 33 words. Only the taken path can enter
// the verified tail directly. The intervening code is never assumed.
const armShortTarget = (armSignWords + 33) * 4

func matchesARMSignedQuotient(code []byte) bool {
	if len(code) < armSignedWords*4 || !matchesARMQuotient(code) {
		return false
	}
	op := func(i int) uint32 { return binary.LittleEndian.Uint32(code[(armQuotientWords+i)*4:]) }
	return op(0) == 0x2affffe5 && op(1) == 0xe0320fc3 && // BCS, EORS with ASR #31
		op(2) == 0xe0800fa3 && op(3) == 0x22611000 && op(4) == 0xe12fff1e // ADD, RSBCS, BX LR
}

func runARMDivision(c *Context, form armForm, pc, end, budget uint32) uint32 {
	if form == armSign || form == armShortDivision {
		if budget < armSignWords || end-pc < 4*armSignWords {
			return 0
		}
		runARMSign(c, pc)
		if form == armShortDivision && c.PC() == pc+armShortTarget &&
			end-pc >= armShortTarget+armSignedWords*4 && budget >= armSignWords+armSignedWords {
			return armSignWords + runARMSignedQuotient(c, c.PC())
		}
		return armSignWords
	}
	if budget < armQuotientWords || end-pc < 4*armQuotientWords {
		return 0
	}
	if form == armSignedQuotient && budget >= armSignedWords && end-pc >= 4*armSignedWords {
		return runARMSignedQuotient(c, pc)
	}
	runARMQuotient(c, pc)
	return armQuotientWords
}

func runARMSignedQuotient(c *Context, pc uint32) uint32 {
	runARMQuotient(c, pc)
	// A carry sends the guest back for more bits. Leave that branch at
	// the next PC, just as for a stop or quantum inside the return path.
	if c.CPSR&flagCarry != 0 {
		return armQuotientWords
	}
	signs := c.Registers[3]
	value := c.Registers[2] ^ uint32(int32(signs)>>31)
	// EORS leaves V intact. ASR #31 shifts out bit 30.
	carry := signs&(1<<30) != 0
	c.setNZC(value, carry)
	c.Registers[0] = value + (signs >> 31)
	if carry {
		c.Registers[1] = -c.Registers[1]
	}
	c.branchExchange(c.Registers[RegisterLR])
	return armSignedWords
}

const thumbScaleHalfwords = 7

func matchesThumbScale(code []byte) bool {
	return matchesThumbScaleBy(code, 4)
}

func matchesThumbScaleBy(code []byte, shift uint16) bool {
	if len(code) < thumbScaleHalfwords*2 {
		return false
	}
	op := func(i int) uint16 { return binary.LittleEndian.Uint16(code[i*2:]) }
	return op(0) == 0x42a1 && op(1) == 0xd204 && // CMP r1, r4 and BHS
		op(2) == 0x4281 && op(3) == 0xd202 && // CMP r1, r0 and BHS
		op(4) == 0x0009|shift<<6 && op(5) == 0x001b|shift<<6 && op(6) == 0xe7f8 // two LSLS and B to the head
}

// With a positive divisor and a ceiling of at most 2^28 each shift
// increases the divisor without wrapping. Seven shifts and the final
// comparisons suffice. Leave other inputs to the bounded interpreter.
func runThumbScale(c *Context, pc, budget uint32) uint32 {
	if c.Registers[1] == 0 || c.Registers[4] > 1<<28 || budget < 7*thumbScaleHalfwords+4 {
		return 0
	}
	return scaleThumbDivisor(c, pc, 4)
}

func scaleThumbDivisor(c *Context, pc, shift uint32) uint32 {
	n, d, mask, limit := c.Registers[0], c.Registers[1], c.Registers[3], c.Registers[4]
	steps := uint32(2)
	for d < limit && d < n {
		d <<= shift
		mask <<= shift
		steps += thumbScaleHalfwords
	}
	if d < limit {
		limit = n
		steps += 2
	}
	result, carry, overflow := addWithCarry(d, ^limit, true)
	c.setNZCV(result, carry, overflow)
	c.Registers[1], c.Registers[3] = d, mask
	c.Registers[RegisterPC] = pc + 2*thumbScaleHalfwords
	return steps
}

// A complete quotient loop shifts both the bit mask and the divisor
// between groups of four bits. Each trip shifts the mask toward zero,
// so even an arbitrary entry state exits within eight trips.
const thumbDivisionHalfwords = thumbQuotientHalfwords + 5

func matchesThumbDivision(code []byte) bool {
	if len(code) < 2*thumbDivisionHalfwords || !matchesThumbQuotient(code) {
		return false
	}
	op := func(i int) uint16 { return binary.LittleEndian.Uint16(code[(thumbQuotientHalfwords+i)*2:]) }
	return op(0) == 0xd003 && op(1) == 0x091b && op(2) == 0xd001 && op(3) == 0x0909 && op(4) == 0xe7e3
}

func runThumbDivision(c *Context, pc, budget uint32) uint32 {
	var retired uint32
	for budget-retired >= thumbDivisionHalfwords {
		retired += runThumbQuotient(c, pc) + 1
		c.Registers[RegisterPC] = pc + 2*thumbDivisionHalfwords
		if c.Registers[0] == 0 {
			break
		}
		mask := c.Registers[3]
		c.Registers[3] = mask >> 4
		retired += 2
		// Both shifts retain V from CMP r0, #0, which clears it.
		if mask>>4 == 0 {
			c.setNZC(0, mask&8 != 0)
			break
		}
		d := c.Registers[1]
		c.Registers[1] = d >> 4
		c.setNZC(d>>4, d&8 != 0)
		c.Registers[RegisterPC] = pc
		retired += 2
	}
	return retired
}

// The signed Thumb path begins after the stack save and ends before the
// restore. Both scaling loops and the quotient must be on the same page.
const (
	thumbSignLength   = 15
	thumbFineScale    = thumbSignLength + thumbScaleHalfwords + 1
	thumbFirstBit     = thumbFineScale + thumbScaleHalfwords
	thumbFinish       = thumbFirstBit + thumbDivisionHalfwords
	thumbSignedLength = thumbFinish + 5
	// A nonzero magnitude needs at most seven four-bit shifts to reach
	// 2^28, then three single shifts to reach 2^31. Each loop exits with
	// at most four comparisons and branches. The mask then has 32 bits.
	thumbSignedBudget = thumbSignLength + 10*thumbScaleHalfwords + 8 + 1 + 8*thumbDivisionHalfwords + 5
)

func matchesThumbSignedDivision(code []byte) bool {
	if len(code) < thumbSignedLength*2 {
		return false
	}
	op := func(i int) uint16 { return binary.LittleEndian.Uint16(code[2*i:]) }
	return op(0) == 0x1c04 && op(1) == 0x404c && op(2) == 0x46a4 && // save signs in ip
		op(3) == 0x2301 && op(4) == 0x2200 && // initial mask and quotient
		op(5) == 0x2900 && op(6) == 0xd500 && op(7) == 0x4249 && // abs(r1)
		op(8) == 0x2800 && op(9) == 0xd500 && op(10) == 0x4240 && // abs(r0)
		op(11) == 0x4288 && op(12) == 0xd32c && // CMP, BLO to the finish
		op(13) == 0x2401 && op(14) == 0x0724 && matchesThumbScale(code[2*thumbSignLength:]) &&
		op(thumbFineScale-1) == 0x00e4 && matchesThumbScaleBy(code[2*thumbFineScale:], 1) &&
		matchesThumbDivision(code[2*thumbFirstBit:]) &&
		op(thumbFinish) == 0x1c10 && op(thumbFinish+1) == 0x4664 && // copy quotient and signs
		op(thumbFinish+2) == 0x2c00 && op(thumbFinish+3) == 0xd500 && op(thumbFinish+4) == 0x4240
}

func runThumbSignedDivision(c *Context, pc uint32) uint32 {
	n, d := c.Registers[0], c.Registers[1]
	signs := n ^ d
	steps := uint32(11) // through BLO, excluding conditional negations
	if int32(d) < 0 {
		d = -d
		steps++
	}
	if int32(n) < 0 {
		n = -n
		steps++
	}
	c.Registers[0], c.Registers[1], c.Registers[2], c.Registers[3] = n, d, 0, 1
	if n >= d {
		c.Registers[4] = 1 << 28
		steps += 2 + scaleThumbDivisor(c, pc+2*thumbSignLength, 4)
		c.Registers[4] = 1 << 31
		steps += 1 + scaleThumbDivisor(c, pc+2*thumbFineScale, 1)
		steps += runThumbDivision(c, pc+2*thumbFirstBit, 8*thumbDivisionHalfwords)
	}
	c.Registers[4], c.Registers[12] = signs, signs
	q := c.Registers[2]
	c.Registers[0] = q
	c.setNZCV(signs, true, false)
	if int32(signs) < 0 {
		c.Registers[0] = -q
		c.setNZCV(-q, q == 0, q == flagNegative)
		steps++
	}
	c.Registers[RegisterPC] = pc + 2*thumbSignedLength
	return steps + 4
}
