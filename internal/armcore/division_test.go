package armcore

import (
	"encoding/binary"
	"math/rand/v2"
	"testing"
)

// Assemble the two register-only parts of shift-and-subtract division.
// The reference interpreter runs the same bytes with stand-ins disabled.
func quotientFixture(thumb bool) []byte {
	var code []byte
	if thumb {
		emit := func(h uint16) { code = binary.LittleEndian.AppendUint16(code, h) }
		emit(0x4288) // cmp r0, r1
		emit(0xd301) // blo next
		emit(0x1a40) // subs r0, r0, r1
		emit(0x431a) // orrs r2, r3
		for shift := uint16(1); shift <= 3; shift++ {
			emit(0x080c | shift<<6) // lsrs r4, r1, #shift
			emit(0x42a0)            // cmp r0, r4
			emit(0xd302)            // blo next
			emit(0x1b00)            // subs r0, r0, r4
			emit(0x081c | shift<<6) // lsrs r4, r3, #shift
			emit(0x4322)            // orrs r2, r4
		}
		emit(0x2800) // cmp r0, #0
	} else {
		emit := func(word uint32) { code = binary.LittleEndian.AppendUint32(code, word) }
		for shift := 2; shift >= 0; shift-- {
			argument := uint32(1 | shift<<7)
			if shift > 0 {
				argument |= 1 << 5 // LSR
			}
			emit(0xe0000000 | 3<<21 | 1<<20 | 12<<12 | argument)        // rsbs ip, r0, r1, lsr #shift
			emit(0x20000000 | 2<<21 | 1<<16 | 1<<12 | uint32(shift)<<7) // subcs r1, r1, r0, lsl #shift
			adc := uint32(0xe0000000 | 5<<21 | 2<<16 | 2<<12 | 2)
			if shift == 0 {
				adc |= 1 << 20
			}
			emit(adc)
		}
	}
	return code
}

func quotientMemory(t testing.TB, pc uint32, code []byte, refuse bool) *Memory {
	t.Helper()
	m := NewMemory()
	m.standInsRefused = refuse
	if err := m.Map(pc&^memoryPageMask, 2*memoryPageSize, PermissionReadWriteExecute); err != nil {
		t.Fatal(err)
	}
	if err := m.Load(pc, code); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestQuotientStepsMatchInterpreter(t *testing.T) {
	const pc = 0x12040
	rng := rand.New(rand.NewPCG(23, 77))
	for _, thumb := range []bool{true, false} {
		code := quotientFixture(thumb)
		m := quotientMemory(t, pc, code, false)
		ref := quotientMemory(t, pc, code, true)
		end := uint32(pc + len(code))
		stride := uint32(4)
		if thumb {
			stride = 2
		}
		check := func(input Context, stop, budget uint32) {
			t.Helper()
			got, want := input, input
			result, err := (Engine{}).Run(&got, m, stop, budget)
			control, other := (Engine{}).Run(&want, ref, stop, budget)
			if err != nil || other != nil || result != control || got != want || m.armSteps != ref.armSteps {
				t.Fatalf("Thumb=%t stop=%x budget=%d input=%+v\ngot %+v %+v %v\nwant %+v %+v %v", thumb, stop, budget, input, result, got, err, control, want, other)
			}
		}
		edges := [...]uint32{0, 1, 2, 7, 0x7fffffff, 0x80000000, 0xffffffff}
		for i := 0; i < 3000; i++ {
			in := NewContext()
			for j := range in.Registers {
				in.Registers[j] = rng.Uint32()
			}
			in.Registers[RegisterPC] = pc
			in.CPSR |= rng.Uint32() & 0xf8000000
			if thumb {
				in.CPSR |= flagThumb
			}
			if i < len(edges)*len(edges) {
				in.Registers[0], in.Registers[1] = edges[i/len(edges)], edges[i%len(edges)]
				for n := uint32(1); n <= (end-pc)/stride; n++ {
					check(in, end, n)
					// A taken branch may skip a stop inside the sequence.
					check(in, pc+n*stride, 40)
				}
			}
			check(in, end, 40)
		}
	}
}

func TestQuotientRequiresWholeCachedSequence(t *testing.T) {
	for _, thumb := range []bool{true, false} {
		code := quotientFixture(thumb)
		match := matchesARMQuotient
		if thumb {
			match = matchesThumbQuotient
		}
		if !match(code) || match(code[:len(code)-1]) {
			t.Fatalf("Thumb=%t incomplete sequence check", thumb)
		}
		for i := range code {
			for bit := byte(1); bit != 0; bit <<= 1 {
				code[i] ^= bit
				if match(code) {
					t.Fatalf("Thumb=%t accepted bit %#x changed in byte %d", thumb, bit, i)
				}
				code[i] ^= bit
			}
		}

		promoted := func(m *Memory, pc uint32) bool {
			m.beginQuantum()
			defer m.endQuantum()
			if thumb {
				d, err := m.decodeThumb(pc)
				if err != nil {
					t.Fatal(err)
				}
				return d.form == thumbQuotient
			}
			form, _, err := m.decodeARM(pc)
			if err != nil {
				t.Fatal(err)
			}
			return form == armQuotient
		}
		const pc = 0x12040
		const split = 0x12000 + uint32(memoryPageSize) - 4
		m := quotientMemory(t, pc, code, false)
		if !promoted(m, pc) || promoted(quotientMemory(t, pc, code, true), pc) || promoted(quotientMemory(t, split, code, false), split) {
			t.Fatalf("Thumb=%t unexpected promotion", thumb)
		}
		last := len(code) - 1
		if err := m.Write(pc+uint32(last), []byte{code[last] ^ 1}); err != nil {
			t.Fatal(err)
		}
		if promoted(m, pc) {
			t.Fatalf("Thumb=%t kept promotion after rewrite", thumb)
		}
	}
}

func BenchmarkQuotientSteps(b *testing.B) {
	const pc = 0x12040
	for _, kind := range []string{"ARM", "Thumb"} {
		for _, mode := range []string{"interpreted", "cached"} {
			b.Run(kind+"/"+mode, func(b *testing.B) {
				code := quotientFixture(kind == "Thumb")
				m := quotientMemory(b, pc, code, mode == "interpreted")
				c := NewContext()
				if kind == "Thumb" {
					c.CPSR |= flagThumb
				}
				for b.Loop() {
					c.Registers[0], c.Registers[1], c.Registers[RegisterPC] = 17, 31, pc
					if _, err := (Engine{}).Run(&c, m, pc+uint32(len(code)), 40); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func TestQuotientWatchRetainsEveryPC(t *testing.T) {
	const pc = 0x12040
	for _, thumb := range []bool{false, true} {
		code := quotientFixture(thumb)
		m := quotientMemory(t, pc, code, false)
		m.watchCount = 1
		c := NewContext()
		c.Registers[RegisterPC] = pc
		stride := 4
		if thumb {
			stride = 2
			c.CPSR |= flagThumb
		}
		// Equal, zero operands take every subtraction in Thumb state.
		count := uint32(len(code) / stride)
		got, err := (Engine{}).Run(&c, m, 0xffffffff, count)
		if err != nil || got.Steps != count || m.executingPC != uint32(pc+len(code)-stride) {
			t.Fatalf("Thumb=%t stopped at %#x after %+v, err=%v", thumb, m.executingPC, got, err)
		}
	}
}

// Encode the register-only parts around the quotient separately so calls
// entering part way through a division are covered as well.
type divisionStage struct {
	name  string
	code  []byte
	thumb bool
	match func([]byte) bool
}

func divisionStages() []divisionStage {
	var sign, scale []byte
	for _, word := range []uint32{
		0xe2102480, // ands r2, r0, #1<<31
		0x42600000, // rsbmi r0, r0, #0
		0xe0323041, // eors r3, r2, r1, asr #32
		0x22611000, // rsbcs r1, r1, #0
		0xe070c1a1, // rsbs ip, r0, r1, lsr #3
		0x3a000020, // blo short division
	} {
		sign = binary.LittleEndian.AppendUint32(sign, word)
	}
	signed := quotientFixture(false)
	for _, word := range []uint32{
		0x2affffe5, // bcs more bits
		0xe0320fc3, // eors r0, r2, r3, asr #31
		0xe0800fa3, // add r0, r0, r3, lsr #31
		0x22611000, // rsbcs r1, r1, #0
		0xe12fff1e, // bx lr
	} {
		signed = binary.LittleEndian.AppendUint32(signed, word)
	}
	for _, op := range []uint16{
		0x42a1, 0xd204, // cmp r1, r4; bhs exit
		0x4281, 0xd202, // cmp r1, r0; bhs exit
		0x0109, 0x011b, // lsls r1, #4; lsls r3, #4
		0xe7f8, // b loop
	} {
		scale = binary.LittleEndian.AppendUint16(scale, op)
	}
	loop := quotientFixture(true)
	for _, op := range []uint16{
		0xd003, // beq done
		0x091b, // lsrs r3, r3, #4
		0xd001, // beq done
		0x0909, // lsrs r1, r1, #4
		0xe7e3, // b quotient
	} {
		loop = binary.LittleEndian.AppendUint16(loop, op)
	}
	return []divisionStage{
		{"Loop", loop, true, matchesThumbDivision},
		{"Sign", sign, false, matchesARMSign},
		{"Return", signed, false, matchesARMSignedQuotient},
		{"Scale", scale, true, matchesThumbScale},
	}
}

func TestDivisionStagesMatchInterpreter(t *testing.T) {
	const pc = 0x12200
	rng := rand.New(rand.NewPCG(29, 61))
	for _, stage := range divisionStages() {
		t.Run(stage.name, func(t *testing.T) {
			code := stage.code
			if !stage.match(code) || stage.match(code[:len(code)-1]) {
				t.Fatal("truncated sequence")
			}
			for i := range code {
				for bit := byte(1); bit != 0; bit <<= 1 {
					code[i] ^= bit
					if stage.match(code) {
						t.Fatalf("accepted changed byte %d bit %x", i, bit)
					}
					code[i] ^= bit
				}
			}
			m, ref := quotientMemory(t, pc, code, false), quotientMemory(t, pc, code, true)
			stride := uint32(4)
			if stage.thumb {
				stride = 2
			}
			end := uint32(pc + len(code))
			check := func(in Context, stop, budget uint32) {
				t.Helper()
				got, want := in, in
				a, err := (Engine{}).Run(&got, m, stop, budget)
				b, other := (Engine{}).Run(&want, ref, stop, budget)
				if err != nil || other != nil || a != b || got != want || m.armSteps != ref.armSteps || m.watchCount != 0 && m.executingPC != ref.executingPC {
					t.Fatalf("stop=%x budget=%d in=%+v\\ngot %+v %+v %v\\nwant %+v %+v %v", stop, budget, in, a, got, err, b, want, other)
				}
			}
			edges := [...]uint32{0, 1, 2, 7, 0x7fffffff, 0x80000000, 0xffffffff}
			for i := 0; i < 3000; i++ {
				in := NewContext()
				for j := range in.Registers {
					in.Registers[j] = rng.Uint32()
				}
				in.Registers[RegisterPC] = pc
				in.Registers[RegisterLR] = end | uint32(i&1)
				in.CPSR |= rng.Uint32() & 0xf8000000
				if stage.thumb {
					in.CPSR |= flagThumb
				}
				if i < len(edges)*len(edges) {
					in.Registers[0], in.Registers[1] = edges[i/len(edges)], edges[i%len(edges)]
					in.Registers[4] = 1 << 28
					for n := uint32(1); n <= 64; n++ {
						check(in, end, n)
					}
					for stop := uint32(pc); stop <= end; stop += stride {
						check(in, stop, 64)
					}
					m.watchCount, ref.watchCount = 1, 1
					check(in, end, 64)
					m.watchCount, ref.watchCount = 0, 0
				}
				check(in, end, 256)
			}
		})
	}
}

func BenchmarkDivisionStages(b *testing.B) {
	const pc = 0x12200
	for _, st := range divisionStages() {
		for _, mode := range []string{"interpreted", "cached"} {
			b.Run(st.name+"/"+mode, func(b *testing.B) {
				m := quotientMemory(b, pc, st.code, mode == "interpreted")
				in := NewContext()
				in.Registers[RegisterPC] = pc
				in.Registers[0], in.Registers[1] = 17, 31
				in.Registers[RegisterLR] = pc + uint32(len(st.code))
				if st.thumb {
					in.CPSR |= flagThumb
					in.Registers[0], in.Registers[3], in.Registers[4] = 1<<23, 1, 1<<28
				}
				budget := uint32(len(st.code)) / 4
				if st.thumb {
					budget = 256
					if st.name == "Loop" {
						in.Registers[3] = 1 << 24
					}
				}
				for b.Loop() {
					c := in
					if _, err := (Engine{}).Run(&c, m, in.Registers[RegisterLR], budget); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func TestDivisionPromotionsRequireOneIntactPage(t *testing.T) {
	const pc = 0x12100
	const split = 0x12000 + uint32(memoryPageSize) - 4
	for _, st := range divisionStages() {
		t.Run(st.name, func(t *testing.T) {
			promoted := func(m *Memory, address uint32) bool {
				m.beginQuantum()
				defer m.endQuantum()
				if st.thumb {
					d, err := m.decodeThumb(address)
					if err != nil {
						t.Fatal(err)
					}
					return d.form == thumbScale || d.form == thumbDivision
				}
				f, _, err := m.decodeARM(address)
				if err != nil {
					t.Fatal(err)
				}
				return f == armSign || f == armSignedQuotient
			}
			m := quotientMemory(t, pc, st.code, false)
			if !promoted(m, pc) || promoted(quotientMemory(t, pc, st.code, true), pc) || promoted(quotientMemory(t, split, st.code, false), split) {
				t.Fatal("unexpected promotion")
			}
			last := len(st.code) - 1
			if err := m.Write(pc+uint32(last), []byte{st.code[last] ^ 1}); err != nil {
				t.Fatal(err)
			}
			if promoted(m, pc) {
				t.Fatal("kept promotion after rewrite")
			}
		})
	}
}

// Assemble the complete register paths out of the independently tested stages.
// The unused ARM branch contains a return so large quotients can also enter it.
func signedFixtures() (arm, thumb []byte) {
	stages := divisionStages()
	arm = make([]byte, 39*4)
	copy(arm, stages[1].code)
	binary.LittleEndian.PutUint32(arm[6*4:], 0xe12fff1e) // bx lr
	arm = append(arm, stages[2].code...)
	emit := func(ops ...uint16) {
		for _, op := range ops {
			thumb = binary.LittleEndian.AppendUint16(thumb, op)
		}
	}
	emit(0x1c04, 0x404c, 0x46a4) // copy r0 xor r1 to ip
	emit(0x2301, 0x2200)         // mask and quotient
	for _, r := range []uint16{1, 0} {
		emit(0x2800|r<<8, 0xd500, 0x4240|r<<3|r) // cmp, bpl, neg
	}
	emit(0x4288, 0xd32c, 0x2401, 0x0724) // blo finish, limit = 1 << 28
	thumb = append(thumb, stages[3].code...)
	emit(0x00e4)                                                 // limit <<= 3
	emit(0x42a1, 0xd204, 0x4281, 0xd202, 0x0049, 0x005b, 0xe7f8) // scale by one bit
	thumb = append(thumb, stages[0].code...)
	emit(0x1c10, 0x4664, 0x2c00, 0xd500, 0x4240) // apply the saved sign
	return arm, thumb
}

func TestSignedDivisionPaths(t *testing.T) {
	const pc = 0x12200
	arm, thumb := signedFixtures()
	for _, code := range [][]byte{arm, thumb} {
		isThumb := len(code) == len(thumb)
		promoted := func(m *Memory, at uint32) bool {
			m.beginQuantum()
			defer m.endQuantum()
			if isThumb {
				d, err := m.decodeThumb(at)
				return err == nil && d.form == thumbSignedDivision
			}
			f, _, err := m.decodeARM(at)
			return err == nil && f == armShortDivision
		}
		split := uint32(pc&^memoryPageMask + uint32(memoryPageSize) - 4)
		m, ref := quotientMemory(t, pc, code, false), quotientMemory(t, pc, code, true)
		if !promoted(m, pc) || promoted(ref, pc) || promoted(quotientMemory(t, split, code, false), split) {
			t.Fatalf("unexpected promotion, Thumb=%t", isThumb)
		}
		for i := range code {
			if !isThumb && i >= 6*4 && i < 39*4 {
				continue
			}
			for bit := byte(1); bit != 0; bit <<= 1 {
				if err := m.Write(pc+uint32(i), []byte{code[i] ^ bit}); err != nil {
					t.Fatal(err)
				}
				if promoted(m, pc) {
					t.Fatalf("accepted rewrite, Thumb=%t byte=%d bit=%x", isThumb, i, bit)
				}
			}
			if err := m.Write(pc+uint32(i), code[i:i+1]); err != nil {
				t.Fatal(err)
			}
		}
		end := uint32(pc + len(code))
		check := func(in Context, stop, budget uint32) {
			t.Helper()
			got, want := in, in
			a, err := (Engine{}).Run(&got, m, stop, budget)
			b, other := (Engine{}).Run(&want, ref, stop, budget)
			if err != nil || other != nil || a != b || got != want || m.armSteps != ref.armSteps || m.watchCount != 0 && m.executingPC != ref.executingPC {
				t.Fatalf("stop=%x budget=%d in=%+v\ngot %+v %+v %v\nwant %+v %+v %v", stop, budget, in, a, got, err, b, want, other)
			}
		}
		rng := rand.New(rand.NewPCG(15, 26))
		edges := []uint32{0, 1, 2, 7, 8, 31, 0x7fffffff, 0x80000000, 0xffffffff}
		for i := 0; i < 4000; i++ {
			in := NewContext()
			for j := range in.Registers {
				in.Registers[j] = rng.Uint32()
			}
			in.CPSR |= rng.Uint32() & 0xf8000000
			if isThumb {
				in.CPSR |= flagThumb
			}
			in.Registers[RegisterPC] = pc
			in.Registers[RegisterLR] = end | uint32(i&1)
			if i < len(edges)*len(edges) {
				in.Registers[0], in.Registers[1] = edges[i/len(edges)], edges[i%len(edges)]
				for n := uint32(1); n <= 350; n++ {
					check(in, end, n)
				}
				m.watchCount, ref.watchCount = 1, 1
				check(in, end, 512)
				m.watchCount, ref.watchCount = 0, 0
			}
			check(in, end, 512)
			// A branch can skip a stop. Bound those runs before they reach
			// the end of the mapped page.
			if i%len(edges) == 1 {
				check(in, pc+2*uint32(i%(len(code)/2)), 512)
			}
		}
	}
}

func BenchmarkSignedDivisionPaths(b *testing.B) {
	arm, thumb := signedFixtures()
	for name, code := range map[string][]byte{"ARM": arm, "Thumb": thumb} {
		b.Run(name, func(b *testing.B) {
			const pc = 0x12200
			m := quotientMemory(b, pc, code, false)
			end := uint32(pc + len(code))
			in := NewContext()
			in.Registers[RegisterPC], in.Registers[RegisterLR] = pc, end
			in.Registers[0], in.Registers[1] = 17, 73
			if name == "Thumb" {
				in.CPSR |= flagThumb
				in.Registers[0], in.Registers[1] = 9500, 73
			}
			for b.Loop() {
				c := in
				if _, err := (Engine{}).Run(&c, m, end, 512); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
