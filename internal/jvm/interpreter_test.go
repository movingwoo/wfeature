package jvm

import (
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
