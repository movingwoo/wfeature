package armcore

import "testing"

func TestThumbConditionalBranchFlagsAndOffsets(t *testing.T) {
	const pc = 0x10200
	for flags := uint32(0); flags < 16; flags++ {
		for cond := uint32(0); cond < 14; cond++ {
			for _, disp := range []int8{-128, -1, 0, 127} {
				c := NewContext()
				c.CPSR |= flagThumb | flags<<28
				c.Registers[RegisterPC] = pc + 2
				want := c
				if conditionPassed(c.CPSR, cond) {
					want.Registers[RegisterPC] = uint32(pc + 4 + int32(disp)*2)
				}
				if cond < 2 {
					direct := c
					taken := executeThumbZeroBranch(&direct, pc, 0xd000|cond<<8|uint32(uint8(disp)))
					if direct != want || taken != conditionPassed(c.CPSR, cond) {
						t.Fatalf("direct condition=%d flags=%x displacement=%d pc=%x", cond, flags, disp, direct.PC())
					}
				}
				call, err := executeThumbConditionalBranch(&c, pc, 0xd000|cond<<8|uint32(uint8(disp)))
				if err != nil || call.raised() || c != want {
					t.Fatalf("flags=%x condition=%x displacement=%d pc=%x want %x call=%v error=%v", flags, cond, disp, c.PC(), want.PC(), call, err)
				}
			}
		}
	}
}
