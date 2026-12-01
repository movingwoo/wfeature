package armcore

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

const (
	spanTestPC      = 0x31040
	spanTestSP      = 0x32020
	spanTestZ       = 0x33080
	spanTestRGB     = 0x34120
	spanTestTexture = 0x35000
)

// Assemble a fixture with its own frame layout. Branch destinations are
// instruction indexes, independent of the address where the fixture is loaded.
func assembleDepthSpan(slots [6]uint32) []byte {
	var code []byte
	emit := func(word uint32) { code = binary.LittleEndian.AppendUint32(code, word) }
	load := func(rd, slot uint32) { emit(0xe5900000 | RegisterSP<<16 | rd<<12 | slot) }
	store := func(rd, slot uint32) { emit(0xe5800000 | RegisterSP<<16 | rd<<12 | slot) }
	op := func(opcode, flags, rd, rn, arg uint32) { emit(0xe0000000 | flags | opcode<<21 | rd<<12 | rn<<16 | arg) }
	branch := func(cond uint32, target int) { emit(cond<<28 | 0xa000000 | uint32(target-len(code)/4-2)&0xffffff) }
	const s, imm = 1 << 20, 1 << 25
	load(1, slots[0])
	load(7, slots[1])
	emit(0xe1d000b0 | 1<<16 | 3<<12)
	op(13, 0, 2, 0, 6|16<<7)
	op(10, s, 0, 6, 3|16<<7)
	op(0, 0, 12, 7, 5|32|16<<7)
	op(0, 0, 0, 11, 7|32|6<<7)
	op(13, 0, 1, 0, 6|32|16<<7)
	op(4, 0, 11, 11, 4)
	op(4, 0, 5, 5, 14)
	op(4, 0, 6, 6, 2)
	branch(2, 21)
	load(2, slots[2])
	load(7, slots[3])
	op(12, 0, 3, 12, 0|32|16|2<<8)
	op(13, 0, 3, 0, 3|1<<7)
	emit(0xe19000b0 | 3<<16 | 3<<12 | 7)
	load(0, slots[0])
	load(7, slots[4])
	emit(0xe1c000b0 | 7<<16 | 3<<12)
	emit(0xe1c000b0 | 1<<12)
	load(1, slots[4])
	load(3, slots[0])
	load(2, slots[5])
	op(4, imm, 1, 1, 2)
	op(4, imm, 3, 3, 2)
	op(10, s, 0, 2, 1)
	store(1, slots[4])
	store(3, slots[0])
	branch(8, 0)
	return code
}

var spanTestSlots = [6]uint32{0x68, 0x0c, 0x38, 0x70, 0x20, 0x04}

func TestDepthSpanRequiresEveryOperation(t *testing.T) {
	code := assembleDepthSpan(spanTestSlots)
	if !matchesDepthSpan(code) || matchesDepthSpan(code[:len(code)-1]) {
		t.Fatal("complete span recognition")
	}
	for i := 0; i < len(code); i += 4 {
		changed := bytes.Clone(code)
		changed[i+3] ^= 1 << 4 // change the instruction's ARM condition
		if matchesDepthSpan(changed) {
			t.Fatalf("accepted different condition at instruction %d", i/4)
		}
	}
	for _, i := range []int{17, 21, 22, 27, 28} {
		changed := bytes.Clone(code)
		changed[i*4] ^= 4
		if matchesDepthSpan(changed) {
			t.Fatalf("accepted changed frame reference at instruction %d", i)
		}
	}
	slots := spanTestSlots
	slots[3] = slots[4]
	if matchesDepthSpan(assembleDepthSpan(slots)) {
		t.Fatal("accepted overlapping texture base and colour cursor")
	}
}

func spanTestWord(t *testing.T, m *Memory, address, value uint32) {
	t.Helper()
	if err := m.Load(address, binary.LittleEndian.AppendUint32(nil, value)); err != nil {
		t.Fatal(err)
	}
}

func spanTestState(t *testing.T) (*Memory, Context) {
	t.Helper()
	return spanTestMapping(t, 0, PermissionReadWriteExecute)
}

func spanTestMapping(t *testing.T, restricted uint32, permission Permission) (*Memory, Context) {
	t.Helper()
	m := NewMemory()
	for _, page := range []uint32{spanTestPC, spanTestSP, spanTestZ, spanTestRGB, spanTestTexture} {
		p := PermissionReadWriteExecute
		if page == restricted {
			p = permission
		}
		if err := m.Map(page&^memoryPageMask, memoryPageSize, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Load(spanTestPC, assembleDepthSpan(spanTestSlots)); err != nil {
		t.Fatal(err)
	}
	for i, value := range [...]uint32{spanTestZ, 0x3ff, 2, spanTestTexture, spanTestRGB, spanTestRGB + 32} {
		spanTestWord(t, m, spanTestSP+spanTestSlots[i], value)
	}
	tex := make([]byte, memoryPageSize)
	for i := 0; i < len(tex); i += 2 {
		binary.LittleEndian.PutUint16(tex[i:], uint16(0x9357+31*i))
	}
	if err := m.Load(spanTestTexture, tex); err != nil {
		t.Fatal(err)
	}
	var depths []byte
	for i := 0; i < 16; i++ {
		depths = binary.LittleEndian.AppendUint16(depths, [...]uint16{0x1fff, 0x2000, 0xa000, 0xffff}[i%4])
	}
	if err := m.Load(spanTestZ, depths); err != nil {
		t.Fatal(err)
	}
	if err := m.Load(spanTestRGB, bytes.Repeat([]byte{0xcc}, 32)); err != nil {
		t.Fatal(err)
	}
	ctx := NewContext()
	for i := range ctx.Registers {
		ctx.Registers[i] = uint32(0xaba000 + i*67)
	}
	ctx.Registers[4], ctx.Registers[5], ctx.Registers[6] = 31, 0x05110000, 0x20000000
	ctx.Registers[11], ctx.Registers[14] = 0x4423, 0x01230001
	ctx.Registers[RegisterSP], ctx.Registers[RegisterPC] = spanTestSP, spanTestPC
	ctx.CPSR |= flagCarry | flagOverflow | flagSaturation
	return m, ctx
}

func compareDepthState(t *testing.T, m, want *Memory, got, expected Context) {
	t.Helper()
	if got != expected {
		t.Fatalf("registers or flags diverged\n got %+v\nwant %+v", got, expected)
	}
	for _, address := range [...]uint32{spanTestPC, spanTestSP, spanTestZ, spanTestRGB, spanTestTexture} {
		var a, b [memoryPageSize]byte
		if err := m.Read(address&^memoryPageMask, a[:]); err != nil {
			t.Fatal(err)
		}
		if err := want.Read(address&^memoryPageMask, b[:]); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a[:], b[:]) {
			t.Fatalf("page containing %#x diverged", address)
		}
	}
}

func TestDepthSpanMatchesARMAtEveryBudget(t *testing.T) {
	for _, budget := range []uint32{1, 20, 21, 29, 30, 31, 42, 51, 60, 79, 150, 299, 500, 16000} {
		for _, shift := range []uint32{0, 2, 31, 32, 255, 256} {
			m, c := spanTestState(t)
			ref, want := spanTestState(t)
			ref.standInsRefused = true
			for _, mem := range []*Memory{m, ref} {
				spanTestWord(t, mem, spanTestSP+spanTestSlots[2], shift)
			}
			// Direct invocation also proves the fixture uses the stand-in,
			// independently of dispatch and the decode cache.
			m.beginQuantum()
			used := m.runDepthSpan(&c, spanTestPC, spanTestPC+120, budget)
			m.endQuantum()
			if (used != 0) != (budget >= 30) || used > budget {
				t.Fatalf("budget %d charge %d", budget, used)
			}
			result, err := (Engine{}).Run(&want, ref, spanTestPC+120, used)
			if err != nil || result.Steps != used {
				t.Fatalf("baseline at %d: %+v, %v", used, result, err)
			}
			compareDepthState(t, m, ref, c, want)
		}
	}
}

func TestDepthSpanPreciseRefusalAndColourDepthAliasing(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*testing.T, *Memory, *Context)
		end   uint32
		want  uint32
	}{
		{"mid block stop", func(*testing.T, *Memory, *Context) {}, spanTestPC + 64, 0},
		{"watch", func(_ *testing.T, m *Memory, _ *Context) { m.watchCount = 1 }, spanTestPC + 120, 0},
		{"refused", func(_ *testing.T, m *Memory, _ *Context) { m.standInsRefused = true }, spanTestPC + 120, 0},
		{"colour aliases code", func(t *testing.T, m *Memory, _ *Context) { spanTestWord(t, m, spanTestSP+spanTestSlots[4], spanTestPC) }, spanTestPC + 120, 0},
		{"depth aliases stack", func(t *testing.T, m *Memory, _ *Context) { spanTestWord(t, m, spanTestSP+spanTestSlots[0], spanTestSP) }, spanTestPC + 120, 0},
		{"unaligned colour", func(t *testing.T, m *Memory, _ *Context) {
			spanTestWord(t, m, spanTestSP+spanTestSlots[4], spanTestRGB+1)
		}, spanTestPC + 120, 0},
		{"thread local depth", func(t *testing.T, m *Memory, _ *Context) {
			if err := m.registerThreadLocalWord(spanTestZ); err != nil {
				t.Fatal(err)
			}
			m.activateThreadLocal(newThreadLocalState())
		}, spanTestPC + 120, 0},
		{"colour overlaps next depth", func(t *testing.T, m *Memory, _ *Context) {
			spanTestWord(t, m, spanTestSP+spanTestSlots[4], spanTestZ+2)
			spanTestWord(t, m, spanTestSP+spanTestSlots[5], spanTestZ+34)
		}, spanTestPC + 120, 72},
		{"register shift and depth carry", func(_ *testing.T, _ *Memory, c *Context) { c.Registers[6] = 0xf98abcde }, spanTestPC + 120, 72},
		{"last halfword on page", func(t *testing.T, m *Memory, _ *Context) {
			const last = spanTestZ&^memoryPageMask + uint32(memoryPageSize) - 2
			spanTestWord(t, m, spanTestSP+spanTestSlots[0], last)
		}, spanTestPC + 120, 21},
		{"fault after valid pixel", func(t *testing.T, m *Memory, c *Context) {
			c.Registers[5], c.Registers[6], c.Registers[11], c.Registers[14] = 0, 0, 0, 1<<16
			spanTestWord(t, m, spanTestSP+spanTestSlots[3], spanTestTexture+uint32(memoryPageSize)-2)
		}, spanTestPC + 120, 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, c := spanTestState(t)
			ref, want := spanTestState(t)
			tc.setup(t, m, &c)
			tc.setup(t, ref, &want)
			ref.standInsRefused = true
			m.beginQuantum()
			used := m.runDepthSpan(&c, spanTestPC, tc.end, 90)
			m.endQuantum()
			if used != tc.want {
				t.Fatalf("charged %d, want %d", used, tc.want)
			}
			result, err := (Engine{}).Run(&want, ref, tc.end, used)
			if err != nil || result.Steps != used {
				t.Fatalf("reference: %+v, %v", result, err)
			}
			compareDepthState(t, m, ref, c, want)
		})
	}
}

func TestDepthSpanEngineStopsInsideBlock(t *testing.T) {
	for word := 1; word <= depthSpanWords; word++ {
		m, c := spanTestState(t)
		ref, want := spanTestState(t)
		ref.standInsRefused = true
		stop := uint32(spanTestPC + 4*word)
		actual, e := (Engine{}).Run(&c, m, stop, 150)
		expected, err := (Engine{}).Run(&want, ref, stop, 150)
		if e != nil || err != nil || actual != expected || m.armSteps != ref.armSteps {
			t.Fatalf("end word %d: got %+v, %v, %d ARM steps; want %+v, %v, %d", word, actual, e, m.armSteps, expected, err, ref.armSteps)
		}
		compareDepthState(t, m, ref, c, want)
	}
}

func TestDepthSpanFaultAtOriginalInstruction(t *testing.T) {
	for _, tc := range []struct {
		name       string
		page       uint32
		permission Permission
		faultWord  int
	}{
		{"unreadable texture", spanTestTexture, PermissionWrite, 16},
		{"read-only colour", spanTestRGB, PermissionRead, 19},
		{"read-only depth", spanTestZ, PermissionRead, 20},
		{"read-only frame", spanTestSP, PermissionRead, 27},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, c := spanTestMapping(t, tc.page, tc.permission)
			ref, want := spanTestMapping(t, tc.page, tc.permission)
			c.Registers[6], want.Registers[6] = 0, 0
			ref.standInsRefused = true
			actual, e := (Engine{}).Run(&c, m, spanTestPC+120, 100)
			expected, err := (Engine{}).Run(&want, ref, spanTestPC+120, 100)
			var fault, original *InstructionError
			if !errors.As(e, &fault) || !errors.As(err, &original) || !errors.Is(e, ErrPermission) ||
				fault.PC != uint32(spanTestPC+tc.faultWord*4) || fault.PC != original.PC || actual != expected || c != want || m.armSteps != ref.armSteps {
				t.Fatalf("got %+v, %v; want %+v, %v (fault at word %d)", actual, e, expected, err, tc.faultWord)
			}
			for _, page := range []uint32{spanTestSP, spanTestRGB, spanTestZ} {
				var a, b [memoryPageSize]byte
				if e := m.Read(page&^memoryPageMask, a[:]); e != nil {
					t.Fatal(e)
				}
				if e := ref.Read(page&^memoryPageMask, b[:]); e != nil {
					t.Fatal(e)
				}
				if !bytes.Equal(a[:], b[:]) {
					t.Fatalf("stores before fault differ at page %#x", page)
				}
			}
		})
	}
}

func TestDepthSpanInvalidatesCodeAndDestinationCaches(t *testing.T) {
	m, ctx := spanTestState(t)
	decode := func(pc uint32) armForm {
		m.beginQuantum()
		defer m.endQuantum()
		form, _, err := m.decodeARM(pc)
		if err != nil {
			t.Fatal(err)
		}
		return form
	}
	if decode(spanTestPC) != armDepthSpan {
		t.Fatal("complete authored span did not reach the ARM cache")
	}
	for _, a := range []uint32{spanTestSP, spanTestRGB, spanTestZ} {
		decode(a)
	}
	ctx.Registers[6] = 0
	if r, err := (Engine{}).Run(&ctx, m, spanTestPC+120, 30); err != nil || r.Steps != 30 {
		t.Fatalf("one pixel: %+v, %v", r, err)
	}
	for _, a := range []uint32{spanTestSP, spanTestRGB, spanTestZ} {
		if m.pageAt(a).decodedARM != nil {
			t.Fatalf("stale decode cache at written page %#x", a)
		}
	}
	code := assembleDepthSpan(spanTestSlots)
	code[4*16+3] ^= 1 << 4
	if err := m.Load(spanTestPC, code); err != nil {
		t.Fatal(err)
	}
	if decode(spanTestPC) == armDepthSpan {
		t.Fatal("accepted modified texture read after guest code changed")
	}
}
