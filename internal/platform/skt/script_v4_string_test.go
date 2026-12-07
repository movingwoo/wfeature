package skt

import (
	"testing"

	"github.com/movingwoo/wfeature/internal/platform/compatibility"
	"github.com/movingwoo/wfeature/internal/sgsvm"
)

func TestWideMapByteProbe(t *testing.T) {
	registered := compatibility.DigestsForFix(compatibility.SKTScriptMapProbe)
	if len(registered) != 1 {
		t.Fatalf("map probe revisions = %v", registered)
	}
	s := &ScriptSession{archive: &Archive{scriptDigest: registered[0]}}
	vm := &sgsvm.WideVM{Resources: []sgsvm.Resource{{Mutable: true, Kind: 1, Data: []byte{0x18}}}}
	call := func(id uint16, args ...int32) error {
		t.Helper()
		for _, a := range args {
			if err := vm.Push(a); err != nil {
				t.Fatal(err)
			}
		}
		_, err := s.wideStrings(id, vm)
		return err
	}
	for _, tc := range []struct{ offset, want int32 }{{0, 0x18}, {42, 0}} {
		if err := call(0xa5, 0, tc.offset); err != nil {
			t.Fatal(err)
		}
		result, err := vm.Args(1)
		if err != nil || result[0] != tc.want {
			t.Fatalf("GetChar(%d) returned %v, %v", tc.offset, result, err)
		}
	}
	if err := call(0xa6, 0, 42, 1); err == nil || vm.Resources[0].Data[0] != 0x18 {
		t.Fatal("out-of-range map write accepted")
	}
	if err := call(0xa5, 1, 0); err == nil {
		t.Fatal("invalid media handle accepted")
	}
	s.archive.scriptDigest = ""
	if err := call(0xa5, 0, 42); err == nil {
		t.Fatal("unregistered map probe accepted")
	}
}
