package skt

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/movingwoo/wfeature/internal/backend"
	"github.com/movingwoo/wfeature/internal/sgsvm"
)

func TestWidePlatformInfo(t *testing.T) {
	banks := make([][]int32, 11)
	for i := range banks {
		banks[i] = make([]int32, 1)
	}
	banks[10] = make([]int32, 3)
	p := &sgsvm.Program{Data: []byte{0xff, 0}, CodeEnd: 2,
		Wide: &sgsvm.WideProgram{Variables: banks}, Resources: []sgsvm.Resource{
			{Data: []byte("PLATFORM\x00")}, {Mutable: true}, {Data: []byte("OTHER\x00")}, {Data: []byte("VODEX\x00")},
		}}
	fb, _ := backend.NewMemoryFramebuffer(2, 1)
	store, _ := backend.NewMemorySaveStore(nil)
	s, err := StartScript(t.Context(), &Archive{Script: p}, ScriptOptions{Framebuffer: fb, SaveStore: store, Speed: 1})
	if err != nil {
		t.Fatal(err)
	}
	version := s.wide.Variables[10]
	if version[0] != 1 || version[1] < 1 {
		t.Fatalf("GNEX version = %v", version)
	}
	for _, tc := range []struct {
		key, result int32
		value       string
	}{{0, 1, "WIPI 2.0"}, {3, 1, "Not Support"}, {2, 0, "Not Support"}} {
		for _, a := range []int32{tc.key, 1} {
			if err := s.wide.Push(a); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.wideService(0x1d8, s.wide); err != nil {
			t.Fatal(err)
		}
		a, err := s.wide.Args(1)
		if err != nil || a[0] != tc.result {
			t.Fatalf("GetSysInfo(%d) = %v, %v", tc.key, a, err)
		}
		value, err := wideString(s.wide, 1)
		if err != nil || string(value) != tc.value {
			t.Fatalf("GetSysInfo(%d) destination = %q, %v", tc.key, value, err)
		}
	}
}

func TestWideSign(t *testing.T) {
	s := new(ScriptSession)
	vm := new(sgsvm.WideVM)
	for value, want := range map[int32]int32{math.MinInt32: -1, -2: -1, 0: 0, 2: 1, math.MaxInt32: 1} {
		if err := vm.Push(value); err != nil {
			t.Fatal(err)
		}
		if err := s.wideService(0xcc, vm); err != nil {
			t.Fatal(err)
		}
		if got, err := vm.Args(1); err != nil || got[0] != want {
			t.Fatalf("sign(%d) = %v, %v", value, got, err)
		}
	}
}

func TestWideRandomBounds(t *testing.T) {
	source := rand.NewPCG(1, 2)
	s := &ScriptSession{randomSource: source, random: rand.New(source)}
	vm := new(sgsvm.WideVM)
	call := func(id uint16, args ...int32) {
		t.Helper()
		for _, arg := range args {
			if err := vm.Push(arg); err != nil {
				t.Fatal(err)
			}
		}
		if handled, err := s.wideMath(id, vm); !handled || err != nil {
			t.Fatalf("math service %#x: handled %t, error %v", id, handled, err)
		}
	}
	random := func(lo, hi int32) int32 {
		t.Helper()
		call(0xc9, lo, hi)
		values, err := vm.Args(1)
		if err != nil {
			t.Fatal(err)
		}
		return values[0]
	}
	call(0xc8, -315)
	first := random(math.MinInt32, math.MaxInt32)
	call(0xc8, -315)
	if got := random(-7, -7); got != -7 {
		t.Fatalf("equal bounds returned %d", got)
	}
	if got := random(math.MaxInt32, math.MinInt32); got != first || got == math.MaxInt32 {
		t.Fatalf("reversed bounds after a constant result: got %d, want %d", got, first)
	}
	for range 100 {
		if got := random(1, -1); got != 0 && got != -1 {
			t.Fatalf("value outside [-1, 1): %d", got)
		}
	}
}
