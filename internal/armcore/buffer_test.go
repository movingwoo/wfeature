package armcore

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"
)

const (
	bufferPC   = 0x21080
	bufferData = 0x22100
)

func bitReaderFixture() []byte {
	var code []byte
	emit := func(ops ...uint16) {
		for _, op := range ops {
			code = binary.LittleEndian.AppendUint16(code, op)
		}
	}
	emit(0xb410, 0x6802, 0x2a00, 0xd101) // push r4, load and test count, skip refill
	emit(0x2108, 0x6001)                 // a minimal refill
	emit(0x6801, 0x2304, 0x3901, 0x6001) // read, decrement, store
	emit(0x56c0, 0xbc10, 0x4108)         // signed byte load, pop, arithmetic shift
	emit(0x07c0, 0x0fc0, 0x4770)         // extract bit zero and return
	return code
}

func halfwordFillFixture(value, cursor, limit, immediate uint32) []byte {
	var code []byte
	for _, word := range []uint32{
		0xe3a00000 | value<<12 | immediate,  // MOV or MVN
		0xe0c000b2 | cursor<<16 | value<<12, // STRH with post increment
		0xe1500000 | limit<<16 | cursor,     // CMP
		0x8afffffb,                          // BHI to MOV
	} {
		code = binary.LittleEndian.AppendUint32(code, word)
	}
	return code
}

func TestBufferPromotions(t *testing.T) {
	bit := bitReaderFixture()
	fill := halfwordFillFixture(7, 6, 9, 1<<22)
	const split = 0x21ffc
	for _, code := range [][]byte{bit, fill} {
		promoted := func(m *Memory, at uint32) bool {
			m.beginQuantum()
			defer m.endQuantum()
			if len(code) == len(bit) {
				d, err := m.decodeThumb(at)
				return err == nil && d.form == thumbBitRead
			}
			f, _, err := m.decodeARM(at)
			return err == nil && f == armHalfwordFill
		}
		m := quotientMemory(t, bufferPC, code, false)
		if !promoted(m, bufferPC) || promoted(quotientMemory(t, split, code, false), split) || promoted(quotientMemory(t, bufferPC, code, true), bufferPC) {
			t.Fatal("promotion must stay on a single page and respect refusal")
		}
		if err := m.Write(bufferPC+uint32(len(code))-1, []byte{0}); err != nil {
			t.Fatal(err)
		}
		if promoted(m, bufferPC) {
			t.Fatal("accepted rewritten return or branch")
		}
	}
	for _, regs := range [][3]uint32{{2, 2, 3}, {2, 3, 2}, {2, 3, 3}, {15, 2, 3}, {2, 15, 3}, {2, 3, 15}} {
		if matchesHalfwordFill(halfwordFillFixture(regs[0], regs[1], regs[2], 0)) {
			t.Fatalf("unsafe registers %v", regs)
		}
	}
}

func checkBuffer(t *testing.T, code []byte, in Context, count uint32, watched bool, stop, budget uint32) {
	t.Helper()
	type outcome struct {
		ctx    Context
		result RunResult
		err    string
		steps  uint64
		pc     uint32
	}
	run := func(refuse bool) (outcome, []byte) {
		m := quotientMemory(t, bufferPC, code, refuse)
		var data [8]byte
		binary.LittleEndian.PutUint32(data[:], count)
		data[4] = 0x93
		if err := m.Load(bufferData, data[:]); err != nil {
			t.Fatal(err)
		}
		if watched {
			m.watchCount = 1
		}
		c := in
		result, err := (Engine{}).Run(&c, m, stop, budget)
		buf := make([]byte, 2*memoryPageSize)
		if e := m.Read(bufferPC&^memoryPageMask, buf); e != nil {
			t.Fatal(e)
		}
		return outcome{c, result, fmt.Sprint(err), m.armSteps, m.executingPC}, buf
	}
	got, a := run(false)
	want, b := run(true)
	if got != want || !bytes.Equal(a, b) {
		t.Fatalf("stop=%x budget=%d count=%d in=%+v\ngot %+v\nwant %+v", stop, budget, count, in, got, want)
	}
}

func TestBitReadMatchesInterpreter(t *testing.T) {
	code := bitReaderFixture()
	const end = bufferPC + 0x80
	in := NewContext()
	in.CPSR |= flagThumb | flagOverflow | flagCarry
	in.Registers[RegisterPC], in.Registers[RegisterLR] = bufferPC, end|1
	in.Registers[0], in.Registers[4], in.Registers[RegisterSP] = bufferData, 0x12345678, bufferData+64
	for _, n := range []uint32{0, 1, 2, 8, 9, 32, 33, 255, 257, 0x80000000, 0xffffffff} {
		for budget := uint32(1); budget <= 16; budget++ {
			checkBuffer(t, code, in, n, false, end, budget)
		}
		checkBuffer(t, code, in, n, true, end, 20)
	}
	for i := 0; i < len(code); i += 2 {
		checkBuffer(t, code, in, 5, false, bufferPC+uint32(i), 17)
	}
	for _, sp := range []uint32{bufferData + 4, bufferData + 8, bufferPC + 4, bufferData + 1, 0x24000} {
		other := in
		other.Registers[RegisterSP] = sp
		checkBuffer(t, code, other, 5, false, end, 20)
	}
	for _, address := range []uint32{bufferData + 1, bufferPC, 0x22ffc, 0x23000} {
		other := in
		other.Registers[0] = address
		checkBuffer(t, code, other, 4, false, end, 20)
	}
}

func TestHalfwordFillMatchesInterpreter(t *testing.T) {
	for _, op := range []uint32{0xabc, 1 << 22, 1<<22 | 0x5f3} {
		code := halfwordFillFixture(7, 6, 9, op)
		end := uint32(bufferPC + len(code))
		in := NewContext()
		in.Registers[RegisterPC] = bufferPC
		in.Registers[6], in.Registers[9] = bufferData, bufferData+20
		for budget := uint32(1); budget <= 41; budget++ {
			checkBuffer(t, code, in, 4, false, end, budget)
		}
		for i := 0; i < len(code); i += 4 {
			checkBuffer(t, code, in, 4, false, bufferPC+uint32(i), 41)
		}
		checkBuffer(t, code, in, 4, true, end, 48)
		for _, bounds := range [][2]uint32{{bufferData, 0}, {bufferData, bufferData + 3}, {bufferPC + 4, bufferPC + 10}, {0x22ffc, 0x23002}, {0x24000, 0x24040}, {bufferData + 1, bufferData + 5}} {
			in.Registers[6], in.Registers[9] = bounds[0], bounds[1]
			checkBuffer(t, code, in, 4, false, end, 48)
		}
	}
}

func BenchmarkBufferPaths(b *testing.B) {
	for name, code := range map[string][]byte{"Bit": bitReaderFixture(), "Fill": halfwordFillFixture(7, 6, 9, 1<<22)} {
		b.Run(name, func(b *testing.B) {
			m := quotientMemory(b, bufferPC, code, false)
			var data [8]byte
			binary.LittleEndian.PutUint32(data[:], 0x7fffffff)
			data[4] = 0x55
			if err := m.Load(bufferData, data[:]); err != nil {
				b.Fatal(err)
			}
			end := uint32(bufferPC + len(code))
			in := NewContext()
			in.Registers[RegisterPC] = bufferPC
			if name == "Bit" {
				in.CPSR |= flagThumb
				in.Registers[RegisterLR] = end | 1
				in.Registers[0], in.Registers[RegisterSP] = bufferData, bufferData+64
			} else {
				in.Registers[6], in.Registers[9] = bufferData, bufferData+480
			}
			for b.Loop() {
				c := in
				if _, err := (Engine{}).Run(&c, m, end, 1024); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestBufferPathsRejectPrivateOrReadOnlyStorage(t *testing.T) {
	for _, code := range [][]byte{bitReaderFixture(), halfwordFillFixture(7, 6, 9, 0)} {
		for _, private := range []bool{false, true} {
			m := NewMemory()
			if err := m.Map(bufferPC&^memoryPageMask, memoryPageSize, PermissionReadWriteExecute); err != nil {
				t.Fatal(err)
			}
			perm := PermissionRead
			if private {
				perm = PermissionReadWrite
			}
			if err := m.Map(bufferData&^memoryPageMask, memoryPageSize, perm); err != nil {
				t.Fatal(err)
			}
			if err := m.Load(bufferPC, code); err != nil {
				t.Fatal(err)
			}
			if err := m.Load(bufferData, []byte{4, 0, 0, 0, 0x55}); err != nil {
				t.Fatal(err)
			}
			if private {
				if err := m.registerThreadLocalWord(bufferData); err != nil {
					t.Fatal(err)
				}
				m.activateThreadLocal(newThreadLocalState())
			}
			c := NewContext()
			c.Registers[0], c.Registers[RegisterSP] = bufferData, bufferData+64
			c.Registers[6], c.Registers[9] = bufferData, bufferData+20
			c.Registers[RegisterPC] = bufferPC
			m.beginQuantum()
			var used bool
			if len(code) == 16 {
				_, _, err := m.decodeARM(bufferPC)
				if err != nil {
					m.endQuantum()
					t.Fatal(err)
				}
				used = m.runHalfwordFill(&c, bufferPC, bufferPC+16, 64) != 0
			} else {
				_, err := m.decodeThumb(bufferPC)
				if err != nil {
					m.endQuantum()
					t.Fatal(err)
				}
				used = m.runBitRead(&c, bufferPC, bufferPC+64, 64)
			}
			m.endQuantum()
			if used {
				t.Fatalf("accepted guarded storage, private=%v", private)
			}
		}
	}
}
