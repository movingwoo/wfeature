package jvm

import (
	"encoding/binary"
	"testing"

	"github.com/movingwoo/wfeature/internal/jvm/classfile"
)

func TestSwitchPaddingAlignsToMethodStart(t *testing.T) {
	for pc := 1; pc <= 4; pc++ {
		f := &frame{code: &classfile.Code{Bytecode: []byte{0xaa, 1, 2, 3}}, pc: pc}
		if err := skipSwitchPadding(f); err != nil || f.pc != 4 {
			t.Errorf("skip padding from %d: pc = %d, err = %v", pc, f.pc, err)
		}
	}
	f := &frame{code: &classfile.Code{Bytecode: []byte{0xab, 1}}, pc: 1}
	if err := skipSwitchPadding(f); err == nil {
		t.Fatal("truncated switch padding accepted")
	}
}

func TestTableSwitchReadsSignedOffsetsAndBounds(t *testing.T) {
	// The opcode starts at 4. The first destination is behind it.
	code := []byte{0, 0, 0, 0, 0xaa, 0, 0, 0}
	for _, n := range []int32{26, -2, -1, -4, 24} {
		code = binary.BigEndian.AppendUint32(code, uint32(n))
	}
	code = append(code, 0, 0, 0)
	check := func(key int32, data []byte, wantPC int, wantError bool, left int) {
		t.Helper()
		f := &frame{pc: 5, code: &classfile.Code{Bytecode: data, MaxStack: 1}, stack: []Value{IntValue(key)}}
		err := tableSwitch(f, 4)
		if (err != nil) != wantError || f.pc != wantPC || len(f.stack) != left {
			t.Fatalf("key %d: pc=%d stack=%d error=%v, want pc=%d stack=%d error=%t", key, f.pc, len(f.stack), err, wantPC, left, wantError)
		}
	}
	check(-2, code, 0, false, 0)
	check(-1, code, 28, false, 0)
	check(0, code, 30, false, 0)
	check(-3, code, 30, false, 0)
	check(-2, code[:27], 20, true, 1) // Missing unselected entry.
	check(0, code[:30], 28, true, 0)  // Invalid default destination.
	binary.BigEndian.PutUint32(code[24:], 0x7fffffff)
	check(-1, code, 28, true, 0)
	check(-2, code, 0, false, 0)
	binary.BigEndian.PutUint32(code[12:], 0x80000000)
	binary.BigEndian.PutUint32(code[16:], 0x7fffffff)
	check(0, code, 20, true, 1)
	binary.BigEndian.PutUint32(code[16:], 0x80000001)
	check(-1<<31, code, 0, false, 0)
}

func TestTableSwitchNeedsNoOffsetAllocation(t *testing.T) {
	const count = 256
	code := make([]byte, 16+4*count)
	code[0] = 0xaa
	binary.BigEndian.PutUint32(code[12:], count-1)
	f := &frame{code: &classfile.Code{Bytecode: code, MaxStack: 1}, stack: make([]Value, 1)}
	allocs := testing.AllocsPerRun(100, func() {
		f.pc = 1
		f.stack = f.stack[:1]
		f.stack[0] = IntValue(count - 1)
		if err := tableSwitch(f, 0); err != nil {
			t.Fatal(err)
		}
	})
	if allocs != 0 {
		t.Fatalf("tableswitch allocated %.1f objects", allocs)
	}
}

func TestInstanceFieldOperandsFollowTheirClassAndDefinition(t *testing.T) {
	vm := New(nil, Options{})
	t.Cleanup(vm.Close)
	ref := classfile.Reference{Kind: classfile.FieldReference, Class: "fixture/Child", Name: "count", Descriptor: "I"}
	owner, other := &classfile.Class{}, &classfile.Class{}
	check := func(source *classfile.Class, index uint16, r classfile.Reference, want string, kind TypeKind) {
		t.Helper()
		got, err := vm.instanceField(source, index, r)
		if err != nil || got.key != want || got.kind != kind {
			t.Fatalf("index %d got %+v, %v", index, got, err)
		}
	}
	check(owner, 7, ref, "fixture/Child.count:I", TypeInt)
	check(owner, 7, ref, "fixture/Child.count:I", TypeInt)
	if err := vm.DefineClass(ClassDefinition{Name: "fixture/Parent", SuperName: "java/lang/Object", Fields: []FieldDefinition{{Name: "count", Descriptor: "I"}}}); err != nil {
		t.Fatal(err)
	}
	if err := vm.DefineClass(ClassDefinition{Name: "fixture/Child", SuperName: "fixture/Parent"}); err != nil {
		t.Fatal(err)
	}
	check(owner, 7, ref, "fixture/Parent.count:I", TypeInt)
	second := ref
	second.Name, second.Descriptor = "time", "J"
	check(other, 7, second, "fixture/Child.time:J", TypeLong)
	check(owner, 7, ref, "fixture/Parent.count:I", TypeInt)
	check(owner, 7+uint16(len(vm.fieldOperands)), second, "fixture/Child.time:J", TypeLong)
	check(owner, 7, ref, "fixture/Parent.count:I", TypeInt)
	bad := ref
	bad.Descriptor = "V"
	if _, err := vm.instanceField(owner, 8, bad); err == nil {
		t.Fatal("invalid field type accepted")
	}
	if err := vm.SetField(&Object{}, "fixture/Child", "count", "I", LongValue(1)); err == nil {
		t.Fatal("field type check skipped")
	}
}
